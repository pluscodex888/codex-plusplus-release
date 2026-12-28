package executor

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/responsescompat"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// UpstreamHTTPResponse is deliberately opt-in. Native Responses rejections
// carry this marker; local errors keep the SDK's existing format.
func (e statusErrWithHeaders) UpstreamHTTPResponse() (int, http.Header, []byte, bool) {
	if !e.preserveEmptyBody {
		return 0, nil, nil, false
	}
	return e.code, e.Headers(), []byte(e.msg), true
}

func (e *OpenAICompatExecutor) usesGLMNativeResponses(auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) bool {
	// Pool catalog proof and billing are bound to the declared wire protocol.
	// A Chat-verified channel must use the normal Responses-to-Chat adapter;
	// opportunistically probing /responses would execute an unobserved request.
	if auth != nil && auth.Attributes["pool_wire_protocol"] == "openai-chat" {
		return false
	}
	compat := e.resolveCompatConfig(auth)
	// The saved wire protocol is authoritative for every compatible provider,
	// including third-party GPT. Do not infer support from a model or brand.
	configuredNative := compat != nil && strings.EqualFold(strings.TrimSpace(compat.Protocol), "responses")
	if configuredNative {
		return opts.SourceFormat == sdktranslator.FormatOpenAIResponse &&
			cliproxyexecutor.ResponseFormatOrSource(opts) == sdktranslator.FormatOpenAIResponse && opts.Alt == ""
	}
	return opts.SourceFormat == sdktranslator.FormatOpenAIResponse &&
		cliproxyexecutor.ResponseFormatOrSource(opts) == sdktranslator.FormatOpenAIResponse && opts.Alt == "" &&
		helps.HasGLMReasoningPolicy(thinking.ParseSuffix(req.Model).ModelName, e.resolveCompatConfig(auth))
}

// openGLMResponses returns handled=false only after a definitive endpoint
// rejection, before output. Both callers then enter the existing Chat path.
func (e *OpenAICompatExecutor) openGLMResponses(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, stream bool, reporter *helps.UsageReporter) (_ *http.Response, handled bool, err error) {
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	baseURL, _ := e.resolveCredentials(auth)
	if baseURL == "" {
		return nil, true, statusErr{code: http.StatusUnauthorized, msg: "missing provider baseURL"}
	}
	endpoint, err := helps.GLMResponsesURL(baseURL)
	if err != nil {
		return nil, true, err
	}
	body, err := sjson.SetBytes(req.Payload, "model", baseModel)
	if err != nil {
		return nil, true, err
	}
	body, err = sjson.SetBytes(body, "stream", stream)
	if err != nil {
		return nil, true, err
	}
	original := opts.OriginalRequest
	if len(original) == 0 {
		original = req.Payload
	}
	body = helps.ApplyPayloadConfigWithRequest(e.cfg, baseModel, "openai-response", opts.SourceFormat.String(), "", body, original, helps.PayloadRequestedModel(opts, req.Model), helps.PayloadRequestPath(opts), opts.Headers)
	body, err = helps.ApplyGLMNativeReasoningPolicy(body, baseModel, e.resolveCompatConfig(auth))
	if err != nil {
		return nil, true, err
	}
	// Native transport must consume the same established per-destination GPT
	// history projection as the other GPT entry points. Keep valid native items,
	// stateless flags, call IDs and receipts; never mutate canonical history.
	body, err = responsescompat.ProjectHistoryForGPT(body, baseModel)
	if err != nil {
		return nil, true, err
	}
	reporter.SetTranslatedReasoningEffort(body, "openai-response")
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, true, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "cli-proxy-openai-compat")
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	if err = e.PrepareRequest(httpReq, auth); err != nil {
		return nil, true, err
	}
	requestLog := helps.UpstreamRequestLog{URL: endpoint, Method: http.MethodPost, Headers: httpReq.Header.Clone(), Body: body, Provider: e.Identifier()}
	if auth != nil {
		requestLog.AuthID = auth.ID
		requestLog.AuthLabel = auth.Label
		requestLog.AuthType, requestLog.AuthValue = auth.AccountInfo()
	}
	helps.RecordAPIRequest(ctx, e.cfg, requestLog)
	client := reporter.TrackHTTPClient(helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0))
	cliproxyexecutor.RecordGLMRouteAttempt(opts)
	response, err := client.Do(httpReq)
	if err != nil {
		helps.RecordAPIResponseError(ctx, e.cfg, err)
		return nil, true, err
	}
	helps.RecordAPIResponseMetadata(ctx, e.cfg, response.StatusCode, response.Header.Clone())
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, true, nil
	}
	errorBody, readErr := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if readErr != nil {
		return nil, true, readErr
	}
	helps.AppendAPIResponseChunk(ctx, e.cfg, errorBody)
	compat := e.resolveCompatConfig(auth)
	configuredNative := compat != nil && strings.EqualFold(strings.TrimSpace(compat.Protocol), "responses")
	legacyNative := compat != nil && (strings.EqualFold(strings.TrimSpace(compat.ProviderType), "deepseek") || helps.HasGLMReasoningPolicy(baseModel, compat))
	// Preserve the established narrowly guarded GLM/DeepSeek downgrade. Newly
	// enabled generic Responses channels must not invent a protocol fallback.
	// Native-only history/tools and business failures still cannot downgrade.
	if (!configuredNative || legacyNative) && helps.GLMResponsesUnsupported(response.StatusCode, errorBody) && helps.GLMCanFallbackToChat(body) && helps.GLMCanFallbackToChat(req.Payload) && helps.GLMCanFallbackToChat(original) {
		return nil, false, nil
	}
	return nil, true, statusErrWithHeaders{statusErr: statusErr{code: response.StatusCode, msg: string(errorBody), preserveEmptyBody: true}, headers: response.Header.Clone()}
}

func (e *OpenAICompatExecutor) executeGLMResponses(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (result cliproxyexecutor.Response, handled bool, err error) {
	reporter := helps.NewExecutorUsageReporter(ctx, e, thinking.ParseSuffix(req.Model).ModelName, auth)
	defer reporter.TrackFailure(ctx, &err)
	response, handled, err := e.openGLMResponses(ctx, auth, req, opts, false, reporter)
	if err != nil || !handled {
		return result, handled, err
	}
	defer func() {
		if closeErr := response.Body.Close(); closeErr != nil {
			log.Errorf("GLM Responses: close response body: %v", closeErr)
		}
	}()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return result, true, err
	}
	helps.AppendAPIResponseChunk(ctx, e.cfg, body)
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return result, true, statusErr{code: http.StatusBadGateway, msg: string(body)}
	}
	if gjson.GetBytes(body, "error").Exists() && gjson.GetBytes(body, "error").Type != gjson.Null || gjson.GetBytes(body, "status").String() == "failed" {
		// Preserve the actual HTTP-success envelope and its business error. A
		// local scheduling classification must not replace the provider response.
		reporter.PublishFailure(ctx, statusErr{code: http.StatusBadGateway, msg: string(body)})
		return cliproxyexecutor.Response{Payload: body, Headers: response.Header.Clone()}, true, nil
	}
	if gjson.GetBytes(body, "object").String() != "response" {
		return result, true, statusErr{code: http.StatusBadGateway, msg: string(body)}
	}
	reporter.Publish(ctx, helps.ParseOpenAIUsage(body))
	reporter.EnsurePublished(ctx)
	return cliproxyexecutor.Response{Payload: body, Headers: response.Header.Clone()}, true, nil
}

func (e *OpenAICompatExecutor) executeGLMResponsesStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (_ *cliproxyexecutor.StreamResult, handled bool, err error) {
	reporter := helps.NewExecutorUsageReporter(ctx, e, thinking.ParseSuffix(req.Model).ModelName, auth)
	defer reporter.TrackFailure(ctx, &err)
	response, handled, err := e.openGLMResponses(ctx, auth, req, opts, true, reporter)
	if err != nil || !handled {
		return nil, handled, err
	}
	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		defer func() {
			if closeErr := response.Body.Close(); closeErr != nil {
				log.Errorf("GLM Responses stream: close response body: %v", closeErr)
			}
		}()
		fail := func(streamErr error) {
			helps.RecordAPIResponseError(ctx, e.cfg, streamErr)
			reporter.PublishFailure(ctx, streamErr)
			select {
			case out <- cliproxyexecutor.StreamChunk{Err: streamErr}:
			case <-ctx.Done():
			}
		}
		terminal := false
		errRead := helps.ReadSSEFrames(response.Body, func(payload []byte) bool {
			helps.AppendAPIResponseChunk(ctx, e.cfg, payload)
			event, eventName := helps.SSEFrameData(payload)
			select {
			case out <- cliproxyexecutor.StreamChunk{Payload: payload}:
			case <-ctx.Done():
				return false
			}
			kind := gjson.GetBytes(event, "type").String()
			if kind == "" || eventName == "error" || eventName == "response.error" || eventName == "response.failed" || eventName == "response.incomplete" || eventName == "response.completed" {
				kind = eventName
			}
			if providerError := gjson.GetBytes(event, "error"); providerError.Exists() && providerError.Type != gjson.Null {
				kind = "error"
			}
			switch kind {
			case "response.completed", "response.incomplete":
				terminal = true
				if usage, ok := helps.ParseCodexUsage(event); ok {
					reporter.Publish(ctx, usage)
				}
				reporter.EnsurePublished(ctx)
				return false
			case "error", "response.failed", "response.error":
				terminal = true
				reporter.PublishFailure(ctx, statusErr{code: http.StatusBadGateway, msg: string(event), upstreamSSE: payload})
				return false
			}
			return true
		})
		if ctx.Err() != nil {
			return
		}
		if terminal {
			if err := poolproof.FinalizeHTTPStream(ctx, response.Body); err != nil {
				helps.RecordAPIResponseError(ctx, e.cfg, err)
			}
			return
		}
		if errRead != nil {
			fail(errRead)
		} else {
			fail(io.ErrUnexpectedEOF)
		}
	}()
	return &cliproxyexecutor.StreamResult{Headers: response.Header.Clone(), Chunks: out}, true, nil
}
