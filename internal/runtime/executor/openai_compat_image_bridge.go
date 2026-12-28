package executor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/responsescompat"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	codexchat "github.com/router-for-me/CLIProxyAPI/v7/internal/translator/codex/openai/chat-completions"
	ca "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

// A signed image request authorizes one provider endpoint. A redirected request
// would send its prompt or uploaded edit to a destination outside that grant.
func doImageRequest(client *http.Client, req *http.Request, validation *poolproof.ImageValidation) (*http.Response, error) {
	if validation == nil {
		return client.Do(req)
	}
	local := *client
	local.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := local.Do(req)
	if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_ = resp.Body.Close()
		return nil, statusErr{code: http.StatusBadGateway, msg: "the configured Images API returned a redirect"}
	}
	return resp, err
}

// Keep terminal frames until the complete native response has been validated.
// Comments and valid progress frames can still reach the client immediately.
func forwardValidatedImageStream(ctx context.Context, cfg *config.Config, body io.Reader, v *poolproof.ImageValidation, out chan<- ce.StreamChunk) error {
	var pending [][]byte
	var buffered int
	var framingErr error
	send := func(frame []byte) bool {
		select {
		case out <- ce.StreamChunk{Payload: frame}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	err := helps.ReadSSEFrames(body, func(frame []byte) bool {
		v.Consume(frame)
		helps.AppendAPIResponseChunk(ctx, cfg, frame)
		data, event := helps.SSEFrameData(frame)
		kind := gjson.GetBytes(data, "type").Str
		partial := (kind == "image_generation.partial_image" || kind == "image_edit.partial_image") && (event == "" || event == kind)
		if len(pending) == 0 && (len(data) == 0 || partial) {
			return send(frame)
		}
		// Match the existing signed stream's retained-output budget. A noisy
		// upstream must not accumulate unlimited frames after its terminal.
		if len(frame) > (50<<20)-buffered {
			framingErr = statusErr{code: http.StatusBadGateway, msg: "terminal image output exceeds stream limit"}
			return false
		}
		buffered += len(frame)
		pending = append(pending, frame)
		return ctx.Err() == nil
	})
	if err != nil {
		return err
	}
	if framingErr != nil {
		return framingErr
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = v.Finish(); err != nil {
		return statusErr{code: http.StatusBadGateway, msg: err.Error()}
	}
	for _, frame := range pending {
		if !send(frame) {
			return ctx.Err()
		}
	}
	return nil
}

func (e *OpenAICompatExecutor) fetchCompletedImage(ctx context.Context, auth *ca.Auth, req ce.Request, opts ce.Options, publicModel string) (ce.Response, error) {
	body, err := responsescompat.PrepareImageGenerationForProtocol(req.Payload, req.Model, opts.SourceFormat.String())
	if err != nil {
		return ce.Response{}, statusErr{code: http.StatusUnprocessableEntity, msg: err.Error()}
	}
	req.Payload = body
	opts.Stream = false
	opts.Headers = opts.Headers.Clone()
	if opts.Headers == nil {
		opts.Headers = make(http.Header)
	}
	opts.Headers.Set("Content-Type", "application/json")
	resp, err := e.executeImages(ctx, auth, req, opts, openAICompatImagesGenerationsPath)
	if err != nil {
		return ce.Response{}, err
	}
	resp.Payload, err = responsescompat.CompleteImageGeneration(resp.Payload, publicModel, "resp_"+uuid.NewString(), time.Now().Unix())
	if err != nil {
		return ce.Response{}, statusErr{code: http.StatusBadGateway, msg: err.Error()}
	}
	resp.Headers.Del("Content-Length")
	return resp, nil
}

func (e *OpenAICompatExecutor) executeResponsesImage(ctx context.Context, auth *ca.Auth, req ce.Request, opts ce.Options, publicModel string) (ce.Response, error) {
	resp, err := e.fetchCompletedImage(ctx, auth, req, opts, publicModel)
	if err != nil {
		return ce.Response{}, err
	}
	switch ce.ResponseFormatOrSource(opts).String() {
	case "openai":
		event, err := json.Marshal(struct {
			Type     string          `json:"type"`
			Response json.RawMessage `json:"response"`
		}{"response.completed", json.RawMessage(resp.Payload)})
		if err != nil {
			return ce.Response{}, err
		}
		resp.Payload = codexchat.ConvertCodexResponseToOpenAINonStream(ctx, publicModel, opts.OriginalRequest, req.Payload, event, nil)
	case "claude":
		resp.Payload, err = responsescompat.CompleteImageMessage(resp.Payload)
		if err != nil {
			return ce.Response{}, err
		}
	}
	return resp, nil
}

func (e *OpenAICompatExecutor) streamResponsesImage(ctx context.Context, auth *ca.Auth, req ce.Request, opts ce.Options, publicModel string) (*ce.StreamResult, error) {
	resp, err := e.fetchCompletedImage(ctx, auth, req, opts, publicModel)
	if err != nil {
		return nil, err
	}
	var events [][]byte
	protocol := ce.ResponseFormatOrSource(opts).String()
	if protocol == "claude" {
		var message []byte
		message, err = responsescompat.CompleteImageMessage(resp.Payload)
		if err == nil {
			events, err = responsescompat.ImageMessageEvents(message)
		}
	} else {
		events, err = responsescompat.ImageGenerationEvents(resp.Payload)
	}
	if err != nil {
		return nil, statusErr{code: http.StatusBadGateway, msg: err.Error()}
	}
	out := make(chan ce.StreamChunk)
	go func() {
		defer close(out)
		var conversion any
		for _, event := range events {
			wire := append([]byte("data: "), event...)
			var chunks [][]byte
			switch protocol {
			case "openai":
				chunks = codexchat.ConvertCodexResponseToOpenAI(ctx, publicModel, opts.OriginalRequest, req.Payload, wire, &conversion)
			case "claude":
				kind := gjson.GetBytes(event, "type").Str
				framed := append([]byte("event: "+kind+"\n"), wire...)
				chunks = [][]byte{append(framed, '\n', '\n')}
			default:
				chunks = [][]byte{append(wire, '\n', '\n')}
			}
			for _, chunk := range chunks {
				select {
				case <-ctx.Done():
					return
				case out <- ce.StreamChunk{Payload: chunk}:
				}
			}
		}
	}()
	resp.Headers.Set("Content-Type", "text/event-stream")
	return &ce.StreamResult{Headers: resp.Headers, Chunks: out}, nil
}
