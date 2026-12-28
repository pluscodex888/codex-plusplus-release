// Package openai provides HTTP handlers for OpenAIResponses API endpoints.
// This package implements the OpenAIResponses-compatible API interface, including model listing
// and chat completion functionality. It supports both streaming and non-streaming responses,
// and manages a pool of clients to interact with backend services.
// The handlers translate OpenAIResponses API requests to the appropriate backend format and
// convert responses back to OpenAIResponses-compatible format.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	. "github.com/router-for-me/CLIProxyAPI/v7/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/api/handlers"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func writeResponsesSSEChunk(w io.Writer, chunk []byte) {
	if w == nil || len(chunk) == 0 {
		return
	}
	if _, err := w.Write(chunk); err != nil {
		return
	}
	if bytes.HasSuffix(chunk, []byte("\n\n")) || bytes.HasSuffix(chunk, []byte("\r\n\r\n")) {
		return
	}
	suffix := []byte("\n\n")
	if bytes.HasSuffix(chunk, []byte("\r\n")) {
		suffix = []byte("\r\n")
	} else if bytes.HasSuffix(chunk, []byte("\n")) {
		suffix = []byte("\n")
	}
	if _, err := w.Write(suffix); err != nil {
		return
	}
}

type responsesSSEFramer struct {
	pending              []byte
	response             []byte
	sequenceNumber       int64
	terminal             bool
	outputItems          map[int][]byte
	outputOrder          []int
	unindexedOutputItems [][]byte
}

func (f *responsesSSEFramer) WriteChunk(w io.Writer, chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	if responsesSSENeedsLineBreak(f.pending, chunk) {
		f.pending = append(f.pending, '\n')
	}
	f.pending = append(f.pending, chunk...)
	for {
		frameLen := responsesSSEFrameLen(f.pending)
		if frameLen == 0 {
			break
		}
		f.writeFrame(w, f.pending[:frameLen])
		copy(f.pending, f.pending[frameLen:])
		f.pending = f.pending[:len(f.pending)-frameLen]
	}
	if len(bytes.TrimSpace(f.pending)) == 0 {
		f.pending = f.pending[:0]
		return
	}
	if len(f.pending) == 0 || !responsesSSECanEmitWithoutDelimiter(f.pending) {
		return
	}
	f.writeFrame(w, f.pending)
	f.pending = f.pending[:0]
}

func (f *responsesSSEFramer) Flush(w io.Writer) {
	if len(f.pending) == 0 {
		return
	}
	if len(bytes.TrimSpace(f.pending)) == 0 {
		f.pending = f.pending[:0]
		return
	}
	if !responsesSSECanEmitWithoutDelimiter(f.pending) {
		f.pending = f.pending[:0]
		return
	}
	f.writeFrame(w, f.pending)
	f.pending = f.pending[:0]
}

func (f *responsesSSEFramer) writeFrame(w io.Writer, frame []byte) {
	writeResponsesSSEChunk(w, f.repairFrame(frame))
	payload, ok := responsesSSEDataPayload(frame)
	if !ok || !json.Valid(payload) || f.terminal {
		return
	}
	switch gjson.GetBytes(payload, "type").String() {
	case "error", "response.error":
		f.writeFailedResponse(w, payload)
	}
}

func (f *responsesSSEFramer) repairFrame(frame []byte) []byte {
	payload, ok := responsesSSEDataPayload(frame)
	if !ok || len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) || !json.Valid(payload) {
		return frame
	}
	if sequence := gjson.GetBytes(payload, "sequence_number"); sequence.Exists() && sequence.Int() > f.sequenceNumber {
		f.sequenceNumber = sequence.Int()
	}
	if response := gjson.GetBytes(payload, "response"); response.IsObject() {
		f.response = append(f.response[:0], response.Raw...)
	}

	switch gjson.GetBytes(payload, "type").String() {
	case "response.failed", "response.incomplete":
		f.terminal = true
	case "response.output_item.done":
		f.recordOutputItem(payload)
	case "response.completed":
		f.terminal = true
		repaired := f.repairCompletedPayload(payload)
		if !bytes.Equal(repaired, payload) {
			return responsesSSEFrameWithData(frame, repaired)
		}
	}
	return frame
}

// Codex's Responses HTTP consumer recognizes response.failed as a terminal
// provider failure. A bare event:error is ignored and becomes a retryable EOF,
// hiding capacity and other upstream errors behind repeated reconnects.
func (f *responsesSSEFramer) writeTerminalError(w io.Writer, status int, errText string, upstreamEvent []byte) {
	f.Flush(w)
	if f.terminal {
		return
	}
	payload := upstreamEvent
	if !gjson.ParseBytes(payload).IsObject() {
		payload = []byte(errText)
		if !gjson.ParseBytes(payload).IsObject() {
			payload = handlers.BuildOpenAIResponsesStreamErrorChunk(status, errText, int(f.sequenceNumber+1))
		}
	}
	eventType := gjson.GetBytes(payload, "type").String()
	if eventType == "" {
		eventType = "error"
	}
	// Preserve the original event before supplementing its terminal semantics.
	frame := append([]byte("event: "+eventType+"\ndata: "), payload...)
	f.writeFrame(w, append(frame, '\n', '\n'))
	if !f.terminal {
		f.writeFailedResponse(w, payload)
	}
}

func (f *responsesSSEFramer) writeFailedResponse(w io.Writer, payload []byte) {
	if f.terminal {
		return
	}
	providerError := json.RawMessage(payload)
	for _, path := range []string{"response.error", "error"} {
		original := gjson.GetBytes(payload, path)
		if original.IsObject() {
			providerError = json.RawMessage(original.Raw)
			break
		}
	}
	response := map[string]json.RawMessage{}
	_ = json.Unmarshal(f.response, &response)
	if len(response["id"]) == 0 || string(response["id"]) == `""` || string(response["id"]) == "null" {
		response["id"], _ = json.Marshal("resp_proxy_error_" + uuid.NewString())
	}
	response["object"] = json.RawMessage(`"response"`)
	response["status"] = json.RawMessage(`"failed"`)
	response["error"] = providerError
	if response["output"] == nil {
		response["output"] = json.RawMessage(`[]`)
	}
	if response["created_at"] == nil {
		response["created_at"] = json.RawMessage(`0`)
	}
	failed, err := json.Marshal(map[string]any{
		"type": "response.failed", "response": response, "sequence_number": f.sequenceNumber + 1,
	})
	if err != nil {
		return
	}
	writeResponsesSSEChunk(w, append(append([]byte("event: response.failed\ndata: "), failed...), '\n', '\n'))
	f.terminal = true
}

func responsesSSEDataPayload(frame []byte) ([]byte, bool) {
	var payload []byte
	found := false
	for _, line := range bytes.Split(frame, []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		trimmed := bytes.TrimSpace(line)
		if !bytes.HasPrefix(trimmed, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(trimmed[len("data:"):])
		if found {
			payload = append(payload, '\n')
		}
		payload = append(payload, data...)
		found = true
	}
	return payload, found
}

func responsesSSEFrameWithData(frame, payload []byte) []byte {
	var out bytes.Buffer
	for _, line := range bytes.Split(frame, []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || bytes.HasPrefix(trimmed, []byte("data:")) {
			continue
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	for _, line := range bytes.Split(payload, []byte("\n")) {
		out.WriteString("data: ")
		out.Write(line)
		out.WriteByte('\n')
	}
	out.WriteByte('\n')
	return out.Bytes()
}

func (f *responsesSSEFramer) recordOutputItem(payload []byte) {
	item := gjson.GetBytes(payload, "item")
	if !item.Exists() || !item.IsObject() || item.Get("type").String() == "" {
		return
	}

	if outputIndex := gjson.GetBytes(payload, "output_index"); outputIndex.Exists() {
		index := int(outputIndex.Int())
		if f.outputItems == nil {
			f.outputItems = make(map[int][]byte)
		}
		if _, exists := f.outputItems[index]; !exists {
			f.outputOrder = append(f.outputOrder, index)
		}
		f.outputItems[index] = append([]byte(nil), item.Raw...)
		return
	}

	f.unindexedOutputItems = append(f.unindexedOutputItems, append([]byte(nil), item.Raw...))
}

func (f *responsesSSEFramer) repairCompletedPayload(payload []byte) []byte {
	if len(f.outputOrder) == 0 && len(f.unindexedOutputItems) == 0 {
		return payload
	}
	output := gjson.GetBytes(payload, "response.output")
	if output.Exists() && (!output.IsArray() || len(output.Array()) > 0) {
		return payload
	}

	var outputJSON bytes.Buffer
	outputJSON.WriteByte('[')
	indexes := append([]int(nil), f.outputOrder...)
	sort.Ints(indexes)
	written := 0
	for _, index := range indexes {
		item, ok := f.outputItems[index]
		if !ok {
			continue
		}
		if written > 0 {
			outputJSON.WriteByte(',')
		}
		outputJSON.Write(item)
		written++
	}
	for _, item := range f.unindexedOutputItems {
		if written > 0 {
			outputJSON.WriteByte(',')
		}
		outputJSON.Write(item)
		written++
	}
	outputJSON.WriteByte(']')

	repaired, err := sjson.SetRawBytes(payload, "response.output", outputJSON.Bytes())
	if err != nil {
		return payload
	}
	return repaired
}

func responsesSSEFrameLen(chunk []byte) int {
	if len(chunk) == 0 {
		return 0
	}
	lf := bytes.Index(chunk, []byte("\n\n"))
	crlf := bytes.Index(chunk, []byte("\r\n\r\n"))
	switch {
	case lf < 0:
		if crlf < 0 {
			return 0
		}
		return crlf + 4
	case crlf < 0:
		return lf + 2
	case lf < crlf:
		return lf + 2
	default:
		return crlf + 4
	}
}

func responsesSSENeedsMoreData(chunk []byte) bool {
	trimmed := bytes.TrimSpace(chunk)
	if len(trimmed) == 0 {
		return false
	}
	return responsesSSEHasField(trimmed, []byte("event:")) && !responsesSSEHasField(trimmed, []byte("data:"))
}

func responsesSSEHasField(chunk []byte, prefix []byte) bool {
	s := chunk
	for len(s) > 0 {
		line := s
		if i := bytes.IndexByte(s, '\n'); i >= 0 {
			line = s[:i]
			s = s[i+1:]
		} else {
			s = nil
		}
		line = bytes.TrimSpace(line)
		if bytes.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func responsesSSECanEmitWithoutDelimiter(chunk []byte) bool {
	trimmed := bytes.TrimSpace(chunk)
	if len(trimmed) == 0 || responsesSSENeedsMoreData(trimmed) || !responsesSSEHasField(trimmed, []byte("data:")) {
		return false
	}
	return responsesSSEDataLinesValid(trimmed)
}

func responsesSSEDataLinesValid(chunk []byte) bool {
	s := chunk
	for len(s) > 0 {
		line := s
		if i := bytes.IndexByte(s, '\n'); i >= 0 {
			line = s[:i]
			s = s[i+1:]
		} else {
			s = nil
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 || !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(line[len("data:"):])
		if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
			continue
		}
		if !json.Valid(data) {
			return false
		}
	}
	return true
}

func responsesSSENeedsLineBreak(pending, chunk []byte) bool {
	if len(pending) == 0 || len(chunk) == 0 {
		return false
	}
	if bytes.HasSuffix(pending, []byte("\n")) || bytes.HasSuffix(pending, []byte("\r")) {
		return false
	}
	if chunk[0] == '\n' || chunk[0] == '\r' {
		return false
	}
	trimmed := bytes.TrimLeft(chunk, " \t")
	if len(trimmed) == 0 {
		return false
	}
	for _, prefix := range [][]byte{[]byte("data:"), []byte("event:"), []byte("id:"), []byte("retry:"), []byte(":")} {
		if bytes.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

// OpenAIResponsesAPIHandler contains the handlers for OpenAIResponses API endpoints.
// It holds a pool of clients to interact with the backend service.
type OpenAIResponsesAPIHandler struct {
	*handlers.BaseAPIHandler
}

// NewOpenAIResponsesAPIHandler creates a new OpenAIResponses API handlers instance.
// It takes an BaseAPIHandler instance as input and returns an OpenAIResponsesAPIHandler.
//
// Parameters:
//   - apiHandlers: The base API handlers instance
//
// Returns:
//   - *OpenAIResponsesAPIHandler: A new OpenAIResponses API handlers instance
func NewOpenAIResponsesAPIHandler(apiHandlers *handlers.BaseAPIHandler) *OpenAIResponsesAPIHandler {
	return &OpenAIResponsesAPIHandler{
		BaseAPIHandler: apiHandlers,
	}
}

// HandlerType returns the identifier for this handler implementation.
func (h *OpenAIResponsesAPIHandler) HandlerType() string {
	return OpenaiResponse
}

// Models returns the OpenAIResponses-compatible model metadata supported by this handler.
func (h *OpenAIResponsesAPIHandler) Models() []map[string]any {
	// Get dynamic models from the global registry
	modelRegistry := registry.GetGlobalRegistry()
	models := modelRegistry.GetAvailableModels("openai")
	if h.BaseAPIHandler != nil && h.AuthManager != nil {
		return h.AuthManager.PoolPublicModels(h.AuthManager.DirectCallPublicModels(models), "openai")
	}
	return models
}

// OpenAIResponsesModels handles the /v1/models endpoint.
// It returns a list of available AI models with their capabilities
// and specifications in OpenAIResponses-compatible format.
func (h *OpenAIResponsesAPIHandler) OpenAIResponsesModels(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"object": "list",
		"data":   h.Models(),
	})
}

// Responses handles the /v1/responses endpoint.
// It determines whether the request is for a streaming or non-streaming response
// and calls the appropriate handler based on the model provider.
//
// Parameters:
//   - c: The Gin context containing the HTTP request and response
func (h *OpenAIResponsesAPIHandler) Responses(c *gin.Context) {
	rawJSON, err := handlers.ReadRequestBody(c)
	// If data retrieval fails, return a 400 Bad Request error.
	if err != nil {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: fmt.Sprintf("Invalid request: %v", err),
				Type:    "invalid_request_error",
			},
		})
		return
	}

	if normalized, adapted, errNormalize := normalizeImageOnlyResponsesRequest(rawJSON); errNormalize != nil {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: fmt.Sprintf("Invalid request: %v", errNormalize),
				Type:    "invalid_request_error",
			},
		})
		return
	} else if adapted {
		rawJSON = normalized
	}

	// Check if the client requested a streaming response.
	streamResult := gjson.GetBytes(rawJSON, "stream")
	if streamResult.Type == gjson.True {
		h.handleStreamingResponse(c, rawJSON)
	} else {
		h.handleNonStreamingResponse(c, rawJSON)
	}

}

func normalizeImageOnlyResponsesRequest(rawJSON []byte) ([]byte, bool, error) {
	imageModel := strings.TrimSpace(gjson.GetBytes(rawJSON, "model").String())
	if !isCodexImagesToolModel(imageModel) {
		return rawJSON, false, nil
	}
	if !json.Valid(rawJSON) {
		return nil, false, fmt.Errorf("body must be valid JSON")
	}

	prefix, _ := imagesModelParts(imageModel)
	mainModel := defaultImagesMainModel
	if prefix != "" {
		mainModel = prefix + "/" + defaultImagesMainModel
	}

	action := "generate"
	if responsesRequestHasInputImage(rawJSON) {
		action = "edit"
	}

	out, errSet := sjson.SetBytes(rawJSON, "model", mainModel)
	if errSet != nil {
		return nil, false, fmt.Errorf("normalize image model: %w", errSet)
	}

	imageToolIndex := -1
	tools := gjson.GetBytes(out, "tools")
	if tools.IsArray() {
		for index, tool := range tools.Array() {
			if tool.Get("type").String() == "image_generation" {
				imageToolIndex = index
				break
			}
		}
	}
	if imageToolIndex < 0 {
		imageTool := []byte(`{"type":"image_generation"}`)
		imageTool, _ = sjson.SetBytes(imageTool, "model", imageModel)
		imageTool, _ = sjson.SetBytes(imageTool, "action", action)
		out, errSet = sjson.SetRawBytes(out, "tools.-1", imageTool)
	} else {
		out, errSet = sjson.SetBytes(out, fmt.Sprintf("tools.%d.model", imageToolIndex), imageModel)
		if errSet == nil {
			out, errSet = sjson.SetBytes(out, fmt.Sprintf("tools.%d.action", imageToolIndex), action)
		}
	}
	if errSet != nil {
		return nil, false, fmt.Errorf("normalize image tool: %w", errSet)
	}

	out, errSet = sjson.SetRawBytes(out, "tool_choice", []byte(`{"type":"image_generation"}`))
	if errSet != nil {
		return nil, false, fmt.Errorf("normalize image tool choice: %w", errSet)
	}
	return out, true, nil
}

func responsesRequestHasInputImage(rawJSON []byte) bool {
	input := gjson.GetBytes(rawJSON, "input")
	items := input.Array()
	if !input.IsArray() {
		items = []gjson.Result{input}
	}
	for _, item := range items {
		if responsesContentHasInputImage(item) {
			return true
		}
		content := item.Get("content")
		if content.IsArray() {
			for _, part := range content.Array() {
				if responsesContentHasInputImage(part) {
					return true
				}
			}
		}
	}
	return false
}

func responsesContentHasInputImage(value gjson.Result) bool {
	switch strings.ToLower(strings.TrimSpace(value.Get("type").String())) {
	case "input_image", "image_url":
		return value.Get("image_url").Exists() || value.Get("file_id").Exists() || value.Get("url").Exists()
	default:
		return false
	}
}

func (h *OpenAIResponsesAPIHandler) Compact(c *gin.Context) {
	rawJSON, err := handlers.ReadRequestBody(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: fmt.Sprintf("Invalid request: %v", err),
				Type:    "invalid_request_error",
			},
		})
		return
	}

	streamResult := gjson.GetBytes(rawJSON, "stream")
	if streamResult.Type == gjson.True {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Streaming not supported for compact responses",
				Type:    "invalid_request_error",
			},
		})
		return
	}
	if streamResult.Exists() {
		if updated, err := sjson.DeleteBytes(rawJSON, "stream"); err == nil {
			rawJSON = updated
		}
	}

	c.Header("Content-Type", "application/json")
	modelName := gjson.GetBytes(rawJSON, "model").String()
	cliCtx, cliCancel := h.GetContextWithCancel(h, c, context.Background())
	stopKeepAlive := h.StartNonStreamingKeepAlive(c, cliCtx)
	resp, upstreamHeaders, errMsg := h.ExecuteWithAuthManager(cliCtx, h.HandlerType(), modelName, rawJSON, "responses/compact")
	stopKeepAlive()
	if errMsg != nil {
		h.WriteErrorResponse(c, errMsg)
		cliCancel(errMsg.Error)
		return
	}
	handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
	_, _ = c.Writer.Write(resp)
	cliCancel()
}

// handleNonStreamingResponse handles non-streaming chat completion responses
// for Gemini models. It selects a client from the pool, sends the request, and
// aggregates the response before sending it back to the client in OpenAIResponses format.
//
// Parameters:
//   - c: The Gin context containing the HTTP request and response
//   - rawJSON: The raw JSON bytes of the OpenAIResponses-compatible request
func (h *OpenAIResponsesAPIHandler) handleNonStreamingResponse(c *gin.Context, rawJSON []byte) {
	c.Header("Content-Type", "application/json")
	// Responses image_generation_call results use the same base64 payload as
	// /v1/images. Negotiate delivery here as well so a client that advertises
	// CDN delivery receives the same asset-id metadata on the Responses path.
	if _, ok := negotiateImageDelivery(c, "b64_json", false); !ok {
		return
	}

	modelName := gjson.GetBytes(rawJSON, "model").String()
	cliCtx, cliCancel := h.GetContextWithCancel(h, c, context.Background())
	stopKeepAlive := h.StartNonStreamingKeepAlive(c, cliCtx)

	resp, upstreamHeaders, errMsg := h.ExecuteWithAuthManager(cliCtx, h.HandlerType(), modelName, rawJSON, "")
	stopKeepAlive()
	if errMsg != nil {
		h.WriteErrorResponse(c, errMsg)
		cliCancel(errMsg.Error)
		return
	}
	handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
	if imageDeliveryForContext(c) != nil {
		decorated, errDecorate := decorateResponsesImageJSONResponse(c, resp)
		if errDecorate != nil {
			h.WriteErrorResponse(c, &interfaces.ErrorMessage{StatusCode: http.StatusBadGateway, Error: errDecorate})
			cliCancel(errDecorate)
			return
		}
		resp = decorated
	}
	_, _ = c.Writer.Write(resp)
	cliCancel()
}

// handleStreamingResponse handles streaming responses for Gemini models.
// It establishes a streaming connection with the backend service and forwards
// the response chunks to the client in real-time using Server-Sent Events.
//
// Parameters:
//   - c: The Gin context containing the HTTP request and response
//   - rawJSON: The raw JSON bytes of the OpenAIResponses-compatible request
func (h *OpenAIResponsesAPIHandler) handleStreamingResponse(c *gin.Context, rawJSON []byte) {
	// Get the http.Flusher interface to manually flush the response.
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Streaming not supported",
				Type:    "server_error",
			},
		})
		return
	}

	// New core execution path
	modelName := gjson.GetBytes(rawJSON, "model").String()
	cliCtx, cliCancel := h.GetContextWithCancel(h, c, context.Background())
	dataChan, upstreamHeaders, errChan := h.ExecuteStreamWithAuthManager(cliCtx, h.HandlerType(), modelName, rawJSON, "")

	setSSEHeaders := func() {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
		c.Header("Access-Control-Allow-Origin", "*")
	}
	framer := &responsesSSEFramer{}

	// Peek at the first chunk
	for {
		if dataChan == nil && errChan == nil {
			setSSEHeaders()
			handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
			_, _ = c.Writer.Write([]byte("\n"))
			flusher.Flush()
			cliCancel(nil)
			return
		}
		select {
		case <-c.Request.Context().Done():
			cliCancel(c.Request.Context().Err())
			return
		case errMsg, ok := <-errChan:
			if !ok {
				// Err channel closed cleanly; wait for data channel.
				errChan = nil
				continue
			}
			// An upstream SSE failure still came from an established HTTP 200
			// stream, even when it preceded the first output chunk. Preserve that
			// protocol rather than returning the scheduler's local error status.
			var source interface{ UpstreamSSEEvent() []byte }
			if errMsg != nil && errors.As(errMsg.Error, &source) && len(source.UpstreamSSEEvent()) != 0 {
				setSSEHeaders()
				handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
				if handlers.PassthroughHeadersEnabled(h.Cfg) {
					handlers.WriteUpstreamHeaders(c.Writer.Header(), handlers.FilterUpstreamHeaders(errMsg.Addon))
				}
				framer.writeTerminalError(c.Writer, errMsg.StatusCode, errMsg.Error.Error(), source.UpstreamSSEEvent())
				flusher.Flush()
				cliCancel(errMsg.Error)
				return
			}
			// Actual HTTP rejections retain their original status and JSON.
			h.WriteErrorResponse(c, errMsg)
			if errMsg != nil {
				cliCancel(errMsg.Error)
			} else {
				cliCancel(nil)
			}
			return
		case chunk, ok := <-dataChan:
			if !ok {
				// The producer may close data while a terminal error is queued.
				// Drain that error channel before treating an empty stream as EOF.
				dataChan = nil
				continue
			}

			// Success! Set headers.
			setSSEHeaders()
			handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)

			// Write first chunk logic (matching forwardResponsesStream)
			framer.WriteChunk(c.Writer, chunk)
			flusher.Flush()

			// Continue
			h.forwardResponsesStream(c, flusher, func(err error) { cliCancel(err) }, dataChan, errChan, framer)
			return
		}
	}
}

func (h *OpenAIResponsesAPIHandler) forwardResponsesStream(c *gin.Context, flusher http.Flusher, cancel func(error), data <-chan []byte, errs <-chan *interfaces.ErrorMessage, framer *responsesSSEFramer) {
	if framer == nil {
		framer = &responsesSSEFramer{}
	}
	h.ForwardStream(c, flusher, cancel, data, errs, handlers.StreamForwardOptions{
		WriteChunk: func(chunk []byte) {
			framer.WriteChunk(c.Writer, chunk)
		},
		WriteTerminalError: func(errMsg *interfaces.ErrorMessage) {
			framer.Flush(c.Writer)
			if errMsg == nil {
				return
			}
			status := http.StatusInternalServerError
			if errMsg.StatusCode > 0 {
				status = errMsg.StatusCode
			}
			errText := http.StatusText(status)
			if errMsg.Error != nil && errMsg.Error.Error() != "" {
				errText = handlers.ErrorResponseText(status, errMsg.Error)
			}
			var source interface{ UpstreamSSEEvent() []byte }
			var upstreamEvent []byte
			if errors.As(errMsg.Error, &source) {
				upstreamEvent = source.UpstreamSSEEvent()
			}
			framer.writeTerminalError(c.Writer, status, errText, upstreamEvent)
		},
		WriteDone: func() {
			framer.Flush(c.Writer)
			_, _ = c.Writer.Write([]byte("\n"))
		},
	})
}
