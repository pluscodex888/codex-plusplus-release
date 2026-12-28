package executor

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/summarywire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/translator/canonical"
	responses "github.com/router-for-me/CLIProxyAPI/v7/internal/translator/openai/openai/responses"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/waitcompat"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// PrepareGLMRoute builds an independent wire request before either upstream is
// contacted. It never reuses a gateway-transformed history for the official API.
func (e *OpenAICompatExecutor) PrepareGLMRoute(req cliproxyexecutor.Request, opts cliproxyexecutor.Options, gateway bool) (cliproxyexecutor.Request, cliproxyexecutor.Options, error) {
	if e.cfg == nil {
		return req, opts, fmt.Errorf("GLM route provider configuration missing")
	}
	var index = -1
	for i := range e.cfg.OpenAICompatibility {
		if util.OpenAICompatibleProviderKey(e.cfg.OpenAICompatibility[i].Name) == e.provider {
			index = i
			break
		}
	}
	if index < 0 {
		return req, opts, fmt.Errorf("GLM route provider configuration missing")
	}
	compat := &e.cfg.OpenAICompatibility[index]
	if opts.Alt != "" {
		return req, opts, statusErr{code: 400, msg: "GLM gateway supports chat completions and Responses requests"}
	}
	model := thinking.ParseSuffix(req.Model).ModelName
	to := sdktranslator.FormatOpenAI
	// OpenAI-compatible providers speak Chat by default.  A provider may opt
	// into its native Responses endpoint explicitly, but the fallback chain
	// must never infer that capability from its brand or jump to a special
	// official-provider route.
	legacyGatewayPath := false
	if opts.Metadata != nil {
		if path, _ := opts.Metadata[cliproxyexecutor.RequestPathMetadataKey].(string); strings.HasPrefix(path, "/v1/glm-gateway/") {
			legacyGatewayPath = true
		}
	}
	if !gateway && opts.SourceFormat == sdktranslator.FormatOpenAIResponse && (strings.EqualFold(strings.TrimSpace(compat.Protocol), "responses") || (legacyGatewayPath && !canonicalChainRequested(opts))) {
		to = sdktranslator.FormatOpenAIResponse
	}
	original := bytes.Clone(req.Payload)
	waitOriginal := original
	var waitReceipt waitcompat.RequestReceipt
	if opts.SourceFormat == sdktranslator.FormatOpenAIResponse && to == sdktranslator.FormatOpenAI && opts.Headers.Get(summarywire.RequestHeader) == "" {
		original, waitReceipt = waitcompat.ProjectRequest(original, waitcompat.FromMetadata(opts.Metadata), opts.SourceFormat.String())
	}
	if gateway && opts.SourceFormat == sdktranslator.FormatOpenAIResponse {
		// Decode once into the provider-neutral document before preparing the
		// gateway request.  This prevents opaque Responses IDs, encrypted
		// reasoning and vendor tools from being silently dropped.  The returned
		// capability error is pre-commit, so the generic chain can try its next
		// configured layer from the immutable original request.
		body, report, decodeErr := canonicalResponsesToChat(original, model)
		if decodeErr != nil {
			losses := make([]string, 0, len(report.Items))
			seenLoss := make(map[string]struct{}, len(report.Items))
			for _, item := range report.Items {
				if item.Fatal && item.Path != "" {
					if _, exists := seenLoss[item.Path]; exists {
						continue
					}
					seenLoss[item.Path] = struct{}{}
					losses = append(losses, item.Path)
				}
			}
			if len(losses) == 0 {
				if safe, fallbackLosses := helps.ResponsesToChatCapability(original); !safe {
					for _, loss := range fallbackLosses {
						if _, exists := seenLoss[loss]; exists {
							continue
						}
						seenLoss[loss] = struct{}{}
						losses = append(losses, loss)
					}
				}
			}
			return req, opts, &cliproxyexecutor.CapabilityError{
				Code:       "responses_to_chat_capability",
				Message:    fmt.Sprintf("Responses request cannot be converted to Chat without loss: %s", strings.Join(losses, ", ")),
				HTTPStatus: http.StatusConflict,
				Losses:     losses,
			}
		}
		// The canonical encoder already sets the resolved model.  Keep the
		// encoded body in a local value so the common policy path below does not
		// run the legacy raw converter a second time.
		var err error
		body, err = sjson.SetBytes(body, "model", model)
		if err != nil {
			return req, opts, err
		}
		body, err = sjson.SetBytes(body, "stream", opts.Stream)
		if err != nil {
			return req, opts, err
		}
		if gateway {
			for _, key := range []string{"tool_stream", "stream_options"} {
				body, _ = sjson.DeleteBytes(body, key)
			}
			body, _ = sjson.SetBytes(body, "thinking", true)
			effort := strings.ToLower(gjson.GetBytes(body, "reasoning_effort").String())
			if effort != "low" && effort != "high" && effort != "max" {
				effort = "high"
			}
			if compat.HighReasoning != nil && !*compat.HighReasoning {
				effort = "low"
			}
			body, err = sjson.SetBytes(body, "reasoning_effort", effort)
			if err != nil {
				return req, opts, err
			}
			opts.ResponseFormat = cliproxyexecutor.ResponseFormatOrSource(opts)
			opts.SourceFormat = sdktranslator.FormatOpenAI
			if len(opts.OriginalRequest) == 0 {
				opts.OriginalRequest = original
			} else {
				opts.OriginalRequest = bytes.Clone(opts.OriginalRequest)
			}
			opts.Headers = opts.Headers.Clone()
			req.Payload = bytes.Clone(body)
			opts.Metadata = waitcompat.WithPreparedChat(opts.Metadata, req.Payload, waitReceipt)
			if waitReceipt.SchemaAccepted {
				opts.Metadata = helps.PreparedWaitFinalMetadata(opts.Metadata, waitOriginal, req.Payload)
			}
			return req, opts, nil
		}
	}
	var body []byte
	var err error
	if opts.SourceFormat == sdktranslator.FormatOpenAIResponse && to == sdktranslator.FormatOpenAI {
		var report canonical.LossReport
		var convertErr error
		body, report, convertErr = canonicalResponsesToChat(original, model)
		if convertErr != nil {
			losses := make([]string, 0, len(report.Items))
			seenLoss := make(map[string]struct{}, len(report.Items))
			for _, item := range report.Items {
				if item.Fatal && item.Path != "" {
					if _, exists := seenLoss[item.Path]; exists {
						continue
					}
					seenLoss[item.Path] = struct{}{}
					losses = append(losses, item.Path)
				}
			}
			return req, opts, &cliproxyexecutor.CapabilityError{
				Code:       "responses_to_chat_capability",
				Message:    fmt.Sprintf("Responses request cannot be converted to Chat without loss: %s", strings.Join(losses, ", ")),
				HTTPStatus: http.StatusConflict,
				Losses:     losses,
			}
		}
	} else {
		body = sdktranslator.TranslateRequest(opts.SourceFormat, to, model, bytes.Clone(original), opts.Stream)
	}
	body, err = sjson.SetBytes(body, "model", model)
	if err != nil {
		return req, opts, err
	}
	body, err = sjson.SetBytes(body, "stream", opts.Stream)
	if err != nil {
		return req, opts, err
	}
	if gateway {
		// The web gateway owns conversion of the ordered OpenAI tool history to
		// its external-tool envelope. Do not inject the official tool_stream flag
		// or rewrite tool IDs, arguments, result order or message roles here.
		if !gjson.GetBytes(body, "messages").IsArray() {
			return req, opts, statusErr{code: 400, msg: "GLM gateway requires a complete message history"}
		}
		for _, key := range []string{"tool_stream", "stream_options"} {
			body, _ = sjson.DeleteBytes(body, key)
		}
		body, _ = sjson.SetBytes(body, "thinking", true)
		effort := strings.ToLower(gjson.GetBytes(body, "reasoning_effort").String())
		if effort != "low" && effort != "high" && effort != "max" {
			effort = "high"
		}
		if compat.HighReasoning != nil && !*compat.HighReasoning {
			effort = "low"
		}
		body, err = sjson.SetBytes(body, "reasoning_effort", effort)
	} else if to == sdktranslator.FormatOpenAIResponse {
		body, err = helps.ApplyGLMNativeReasoningPolicy(body, model, compat)
	} else {
		body, err = helps.ApplyGLMReasoningPolicy(body, model, compat)
		if opts.Stream && len(gjson.GetBytes(body, "tools").Array()) > 0 {
			body, _ = sjson.SetBytes(body, "tool_stream", true)
		}
	}
	if err != nil {
		return req, opts, err
	}
	opts.ResponseFormat = cliproxyexecutor.ResponseFormatOrSource(opts)
	opts.SourceFormat = to
	if len(opts.OriginalRequest) == 0 {
		opts.OriginalRequest = original
	} else {
		opts.OriginalRequest = bytes.Clone(opts.OriginalRequest)
	}
	opts.Headers = opts.Headers.Clone()
	req.Payload = bytes.Clone(body)
	opts.Metadata = waitcompat.WithPreparedChat(opts.Metadata, req.Payload, waitReceipt)
	if waitReceipt.SchemaAccepted {
		opts.Metadata = helps.PreparedWaitFinalMetadata(opts.Metadata, waitOriginal, req.Payload)
	}
	return req, opts, nil
}

// canonicalResponsesToChat is the protocol boundary for a Chat-only chain
// step.  It deliberately returns the loss report alongside the error so the
// scheduler can record why this step was skipped without exposing request
// values or pretending that the next provider is a vendor-specific fallback.
func canonicalResponsesToChat(raw []byte, model string) ([]byte, canonical.LossReport, error) {
	responseFormat, err := responses.ChatOutputFormat(raw)
	if err != nil {
		return nil, canonical.LossReport{}, err
	}
	projected, err := helps.ProjectCustomHistoryForChat(raw)
	if err != nil {
		var report canonical.LossReport
		report.Add("input", "invalid_custom_tool_history", "custom tool history cannot be represented in Chat", true)
		return nil, report, err
	}
	if len(responseFormat) > 0 {
		// Keep every other text control visible to the canonical loss checker.
		projected, err = sjson.DeleteBytes(projected, "text.format")
		if err != nil {
			return nil, canonical.LossReport{}, err
		}
	}
	doc, report, err := canonical.Decode(canonical.FormatResponses, projected)
	if err != nil {
		return nil, report, err
	}
	doc.Model = model
	body, encodeReport, encodeErr := canonical.Encode(doc, canonical.ChatProfile("openai-compatible-chat"))
	for _, item := range encodeReport.Items {
		report.Items = append(report.Items, item)
	}
	if encodeErr != nil {
		return body, report, encodeErr
	}
	if len(responseFormat) > 0 {
		body, err = sjson.SetRawBytes(body, "response_format", responseFormat)
		if err != nil {
			return nil, report, err
		}
	}
	return body, report, nil
}
