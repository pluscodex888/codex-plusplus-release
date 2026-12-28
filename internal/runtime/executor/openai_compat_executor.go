package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/clientcompat"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/translator/canonical"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/waitcompat"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	openAICompatImageHandlerType            = "openai-image"
	openAICompatImagesGenerationsPath       = "/images/generations"
	openAICompatImagesEditsPath             = "/images/edits"
	openAICompatDefaultImageEndpoint        = openAICompatImagesGenerationsPath
	openAICompatMultipartMemory       int64 = 32 << 20
)

// OpenAICompatExecutor implements a stateless executor for OpenAI-compatible providers.
// It performs request/response translation and executes against the provider base URL
// using per-auth credentials (API key) and per-auth HTTP transport (proxy) from context.
type OpenAICompatExecutor struct {
	provider string
	cfg      *config.Config
}

// NewOpenAICompatExecutor creates an executor bound to a provider key (e.g., "openrouter").
func NewOpenAICompatExecutor(provider string, cfg *config.Config) *OpenAICompatExecutor {
	return &OpenAICompatExecutor{provider: provider, cfg: cfg}
}

// Identifier implements cliproxyauth.ProviderExecutor.
func (e *OpenAICompatExecutor) Identifier() string { return e.provider }

// PrepareRequest injects OpenAI-compatible credentials into the outgoing HTTP request.
func (e *OpenAICompatExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	_, apiKey := e.resolveCredentials(auth)
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	var attrs map[string]string
	if auth != nil {
		attrs = auth.Attributes
	}
	util.ApplyCustomHeadersFromAttrs(req, attrs)
	applyOpenAICompatRequestID(req)
	return nil
}

// HttpRequest injects OpenAI-compatible credentials into the request and executes it.
func (e *OpenAICompatExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("openai compat executor: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	httpReq := req.WithContext(ctx)
	if err := e.PrepareRequest(httpReq, auth); err != nil {
		return nil, err
	}
	httpClient := helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	return httpClient.Do(httpReq)
}

func (e *OpenAICompatExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	if model := cliproxyauth.ImageResponseModel(ctx); model != "" {
		return e.executeResponsesImage(ctx, auth, req, opts, model)
	}
	if e.usesGLMNativeResponses(auth, req, opts) {
		if result, handled, nativeErr := e.executeGLMResponses(ctx, auth, req, opts); handled {
			return result, nativeErr
		}
	}
	if endpointPath := openAICompatImageEndpointPath(opts); endpointPath != "" {
		return e.executeImages(ctx, auth, req, opts, endpointPath)
	}

	baseModel := thinking.ParseSuffix(req.Model).ModelName
	waitAuthID := ""
	if auth != nil {
		waitAuthID = auth.ID
	}
	waitAttempt := helps.BeginWaitFinalAttempt(opts, req.Payload, e.Identifier(), baseModel, waitAuthID)

	reporter := helps.NewExecutorUsageReporter(ctx, e, baseModel, auth)
	defer reporter.TrackFailure(ctx, &err)

	baseURL, apiKey := e.resolveCredentials(auth)
	if baseURL == "" {
		err = statusErr{code: http.StatusUnauthorized, msg: "missing provider baseURL"}
		return
	}

	from := opts.SourceFormat
	responseFormat := cliproxyexecutor.ResponseFormatOrSource(opts)
	to := sdktranslator.FromString("openai")
	endpoint := "/chat/completions"
	if opts.Alt == "responses/compact" {
		to = sdktranslator.FromString("openai-response")
		endpoint = "/responses/compact"
	}
	originalPayloadSource := req.Payload
	if len(opts.OriginalRequest) > 0 {
		originalPayloadSource = opts.OriginalRequest
	}
	originalPayload := originalPayloadSource
	if err = helps.RequireResponsesHistoryForTranslation(ctx, from.String(), to.String(), baseModel, req.Payload); err != nil {
		return resp, err
	}
	var originalTranslated, translated []byte
	chatPayload := req.Payload
	if from == sdktranslator.FormatOpenAIResponse && to == sdktranslator.FromString("openai") {
		originalPayload, err = helps.ResponsesCustomToolHistoryForChat(originalPayload)
		if err != nil {
			return resp, err
		}
		chatPayload, err = helps.ResponsesCustomToolHistoryForChat(chatPayload)
		if err != nil {
			return resp, err
		}
	}
	if canonicalChainRequested(opts) && from == sdktranslator.FormatOpenAIResponse && to == sdktranslator.FromString("openai") {
		originalTranslated, err = canonicalChainChat(originalPayload, baseModel)
		if err != nil {
			return resp, err
		}
		translated, err = canonicalChainChat(chatPayload, baseModel)
		if err != nil {
			return resp, err
		}
	} else {
		originalTranslated = sdktranslator.TranslateRequest(from, to, baseModel, originalPayload, opts.Stream)
		translated = sdktranslator.TranslateRequest(from, to, baseModel, chatPayload, opts.Stream)
	}
	if from == sdktranslator.FormatOpenAIResponse && to == sdktranslator.FormatOpenAI {
		helps.BindWaitChatAttempt(waitAttempt, chatPayload, translated, canonicalChainRequested(opts))
	}

	thinkingModel := req.Model
	if opts.Alt != "responses/compact" && helps.HasGLMReasoningPolicy(baseModel, e.resolveCompatConfig(auth)) {
		thinkingModel = baseModel
		translated, err = helps.ApplyGLMReasoningPolicy(translated, baseModel, e.resolveCompatConfig(auth))
		if err != nil {
			return resp, err
		}
	}
	if opts.Alt != "responses/compact" && to == sdktranslator.FormatOpenAI {
		translated, thinkingModel, err = prepareDeepSeekChatEffort(translated, thinkingModel, e.resolveCompatConfig(auth))
		if err != nil {
			return resp, err
		}
	}
	translated, err = thinking.ApplyThinking(translated, thinkingModel, from.String(), to.String(), e.Identifier())
	if err != nil {
		return resp, err
	}

	requestedModel := helps.PayloadRequestedModel(opts, req.Model)
	requestPath := helps.PayloadRequestPath(opts)
	translated = helps.ApplyPayloadConfigWithRequest(e.cfg, baseModel, to.String(), from.String(), "", translated, originalTranslated, requestedModel, requestPath, opts.Headers)
	if opts.Alt != "responses/compact" {
		translated, err = helps.ApplyGLMReasoningPolicy(translated, baseModel, e.resolveCompatConfig(auth))
		if err != nil {
			return resp, err
		}
	}
	if opts.Alt == "responses/compact" {
		if updated, errDelete := sjson.DeleteBytes(translated, "stream"); errDelete == nil {
			translated = updated
		}
		translated, err = sanitizeOpenAIResponsesReasoningEncryptedContent(ctx, "openai compat executor", translated)
		if err != nil {
			return resp, err
		}
	} else {
		translated, err = applyDeepSeekChatThinkingPolicy(translated, e.resolveCompatConfig(auth))
		if err != nil {
			return resp, err
		}
	}
	if from == sdktranslator.FormatOpenAIResponse && to == sdktranslator.FormatOpenAI {
		translated = helps.ContinueWithChatTools(ctx, originalPayloadSource, translated, baseModel, e.Identifier())
	}
	reporter.SetTranslatedReasoningEffort(translated, to.String())

	url := strings.TrimSuffix(baseURL, "/") + endpoint
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(translated))
	if err != nil {
		return resp, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	httpReq.Header.Set("User-Agent", "cli-proxy-openai-compat")
	var attrs map[string]string
	if auth != nil {
		attrs = auth.Attributes
	}
	util.ApplyCustomHeadersFromAttrs(httpReq, attrs)
	applyOpenAICompatRequestID(httpReq)
	var authID, authLabel, authType, authValue string
	if auth != nil {
		authID = auth.ID
		authLabel = auth.Label
		authType, authValue = auth.AccountInfo()
	}
	helps.RecordAPIRequest(ctx, e.cfg, helps.UpstreamRequestLog{
		URL:       url,
		Method:    http.MethodPost,
		Headers:   httpReq.Header.Clone(),
		Body:      translated,
		Provider:  e.Identifier(),
		AuthID:    authID,
		AuthLabel: authLabel,
		AuthType:  authType,
		AuthValue: authValue,
	})

	httpClient := helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	httpClient = reporter.TrackAttemptHTTPClient(httpClient)
	cliproxyexecutor.RecordGLMRouteAttempt(opts)
	httpReq = waitcompat.WithFinalRequestObserver(opts.Metadata, waitAttempt, httpReq, translated, clientcompat.WaitWireChat)
	httpResp, err := httpClient.Do(httpReq)
	if err != nil {
		helps.RecordAPIResponseError(ctx, e.cfg, err)
		return resp, err
	}
	defer func() {
		finishClose := requesttrace.BeginStage(ctx, requesttrace.CloseUpstreamBody)
		errClose := httpResp.Body.Close()
		finishClose(errClose)
		if errClose != nil {
			log.Errorf("openai compat executor: close response body error: %v", errClose)
		}
	}()
	helps.RecordAPIResponseMetadata(ctx, e.cfg, httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		helps.AppendAPIResponseChunk(ctx, e.cfg, b)
		helps.LogWithRequestID(ctx).Debugf("request error, error status: %d, error message: %s", httpResp.StatusCode, helps.SummarizeErrorBodyForContext(ctx, httpResp.Header.Get("Content-Type"), b))
		err = statusErrWithHeaders{statusErr: statusErr{code: httpResp.StatusCode, msg: string(b), preserveEmptyBody: helps.HasGLMReasoningPolicy(baseModel, e.resolveCompatConfig(auth))}, headers: httpResp.Header.Clone()}
		return resp, err
	}
	body, err := io.ReadAll(httpResp.Body)
	if err != nil {
		helps.RecordAPIResponseError(ctx, e.cfg, err)
		return resp, err
	}
	finishAudit := requesttrace.BeginStage(ctx, requesttrace.AuditResponse)
	helps.AppendAPIResponseChunk(ctx, e.cfg, body)
	finishAudit(nil)
	if compat := e.resolveCompatConfig(auth); compat != nil && compat.IsGLMGateway() {
		failure := gjson.GetBytes(body, "error")
		if !gjson.ValidBytes(body) || failure.Exists() && failure.Type != gjson.Null || !gjson.GetBytes(body, "choices").IsArray() || len(gjson.GetBytes(body, "choices").Array()) == 0 {
			return resp, statusErr{code: http.StatusBadGateway, msg: string(body)}
		}
		for _, choice := range gjson.GetBytes(body, "choices").Array() {
			reason := choice.Get("finish_reason").String()
			if reason != "stop" && reason != "tool_calls" && reason != "function_call" {
				// An incomplete HTTP 200 must enter fallback before publishing
				// successful usage or translating it into a completed response.
				return resp, statusErr{code: http.StatusBadGateway, msg: string(body)}
			}
		}
	}
	finishUsage := requesttrace.BeginStage(ctx, requesttrace.PublishUsage)
	reporter.Publish(ctx, helps.ParseOpenAIUsage(body))
	// Ensure we at least record the request even if upstream doesn't return usage
	reporter.EnsurePublished(ctx)
	finishUsage(nil)
	// Translate response back to source format when needed
	var param any
	finishTranslation := requesttrace.BeginStage(ctx, requesttrace.TranslateResponse)
	out := sdktranslator.TranslateNonStream(ctx, to, responseFormat, req.Model, originalPayloadSource, translated, body, &param)
	finishTranslation(nil)
	resp = cliproxyexecutor.Response{Payload: out, Headers: httpResp.Header.Clone()}
	return resp, nil
}

func (e *OpenAICompatExecutor) executeImages(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, endpointPath string) (resp cliproxyexecutor.Response, err error) {
	var imageValidation *poolproof.ImageValidation
	if cliproxyauth.IsNativeImageRoute(ctx) || cliproxyauth.ImageResponseModel(ctx) != "" {
		ctx, imageValidation = poolproof.WithImageValidation(ctx, endpointPath == openAICompatImagesEditsPath, false, int(gjson.GetBytes(req.Payload, "n").Int()))
	}
	baseModel := thinking.ParseSuffix(req.Model).ModelName

	reporter := helps.NewExecutorUsageReporter(ctx, e, baseModel, auth)
	defer reporter.TrackFailure(ctx, &err)

	baseURL, apiKey := e.resolveCredentials(auth)
	if baseURL == "" {
		err = statusErr{code: http.StatusUnauthorized, msg: "missing provider baseURL"}
		return resp, err
	}

	payload, contentType, errPrepare := prepareOpenAICompatImagesPayload(req.Payload, baseModel, opts.Headers.Get("Content-Type"), false)
	if errPrepare != nil {
		err = errPrepare
		return resp, err
	}
	if contentType == "" {
		contentType = "application/json"
	}
	reporter.SetTranslatedReasoningEffort(payload, "openai")

	url := strings.TrimSuffix(baseURL, "/") + endpointPath
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return resp, err
	}
	httpReq.Header.Set("Content-Type", contentType)
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	httpReq.Header.Set("User-Agent", "cli-proxy-openai-compat")
	var attrs map[string]string
	if auth != nil {
		attrs = auth.Attributes
	}
	util.ApplyCustomHeadersFromAttrs(httpReq, attrs)
	applyOpenAICompatRequestID(httpReq)
	var authID, authLabel, authType, authValue string
	if auth != nil {
		authID = auth.ID
		authLabel = auth.Label
		authType, authValue = auth.AccountInfo()
	}
	helps.RecordAPIRequest(ctx, e.cfg, helps.UpstreamRequestLog{
		URL:       url,
		Method:    http.MethodPost,
		Headers:   httpReq.Header.Clone(),
		Body:      payload,
		Provider:  e.Identifier(),
		AuthID:    authID,
		AuthLabel: authLabel,
		AuthType:  authType,
		AuthValue: authValue,
	})

	httpClient := helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	httpClient = reporter.TrackAttemptHTTPClient(httpClient)
	cliproxyexecutor.RecordGLMRouteAttempt(opts)
	httpResp, err := doImageRequest(httpClient, httpReq, imageValidation)
	if err != nil {
		helps.RecordAPIResponseError(ctx, e.cfg, err)
		return resp, err
	}
	defer func() {
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("openai compat executor: close response body error: %v", errClose)
		}
	}()
	helps.RecordAPIResponseMetadata(ctx, e.cfg, httpResp.StatusCode, httpResp.Header.Clone())

	body, errRead := io.ReadAll(httpResp.Body)
	if errRead != nil {
		helps.RecordAPIResponseError(ctx, e.cfg, errRead)
		err = errRead
		return resp, err
	}
	helps.AppendAPIResponseChunk(ctx, e.cfg, body)

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		helps.LogWithRequestID(ctx).Debugf("request error, error status: %d, error message: %s", httpResp.StatusCode, helps.SummarizeErrorBodyForContext(ctx, httpResp.Header.Get("Content-Type"), body))
		err = statusErr{code: httpResp.StatusCode, msg: string(body)}
		return resp, err
	}

	if imageValidation != nil {
		imageValidation.Consume(body)
		if err := imageValidation.Finish(); err != nil {
			return resp, statusErr{code: http.StatusBadGateway, msg: err.Error()}
		}
	}
	reporter.Publish(ctx, helps.ParseOpenAIUsage(body))
	reporter.EnsurePublished(ctx)
	resp = cliproxyexecutor.Response{Payload: body, Headers: httpResp.Header.Clone()}
	return resp, nil
}

func (e *OpenAICompatExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (_ *cliproxyexecutor.StreamResult, err error) {
	if model := cliproxyauth.ImageResponseModel(ctx); model != "" {
		return e.streamResponsesImage(ctx, auth, req, opts, model)
	}
	if e.usesGLMNativeResponses(auth, req, opts) {
		if result, handled, nativeErr := e.executeGLMResponsesStream(ctx, auth, req, opts); handled {
			return result, nativeErr
		}
	}
	if endpointPath := openAICompatImageEndpointPath(opts); endpointPath != "" {
		return e.executeImagesStream(ctx, auth, req, opts, endpointPath)
	}

	baseModel := thinking.ParseSuffix(req.Model).ModelName
	waitAuthID := ""
	if auth != nil {
		waitAuthID = auth.ID
	}
	waitAttempt := helps.BeginWaitFinalAttempt(opts, req.Payload, e.Identifier(), baseModel, waitAuthID)

	reporter := helps.NewExecutorUsageReporter(ctx, e, baseModel, auth)
	defer reporter.TrackFailure(ctx, &err)

	baseURL, apiKey := e.resolveCredentials(auth)
	if baseURL == "" {
		err = statusErr{code: http.StatusUnauthorized, msg: "missing provider baseURL"}
		return nil, err
	}

	from := opts.SourceFormat
	responseFormat := cliproxyexecutor.ResponseFormatOrSource(opts)
	to := sdktranslator.FromString("openai")
	originalPayloadSource := req.Payload
	if len(opts.OriginalRequest) > 0 {
		originalPayloadSource = opts.OriginalRequest
	}
	originalPayload := originalPayloadSource
	if err = helps.RequireResponsesHistoryForTranslation(ctx, from.String(), to.String(), baseModel, req.Payload); err != nil {
		return nil, err
	}
	chatPayload := req.Payload
	if from == sdktranslator.FormatOpenAIResponse {
		originalPayload, err = helps.ResponsesCustomToolHistoryForChat(originalPayload)
		if err != nil {
			return nil, err
		}
		chatPayload, err = helps.ResponsesCustomToolHistoryForChat(chatPayload)
		if err != nil {
			return nil, err
		}
	}
	originalTranslated := sdktranslator.TranslateRequest(from, to, baseModel, originalPayload, true)
	translated := sdktranslator.TranslateRequest(from, to, baseModel, chatPayload, true)
	if from == sdktranslator.FormatOpenAIResponse {
		helps.BindWaitChatAttempt(waitAttempt, chatPayload, translated, false)
	}

	thinkingModel := req.Model
	if helps.HasGLMReasoningPolicy(baseModel, e.resolveCompatConfig(auth)) {
		thinkingModel = baseModel
		translated, err = helps.ApplyGLMReasoningPolicy(translated, baseModel, e.resolveCompatConfig(auth))
		if err != nil {
			return nil, err
		}
	}
	if to == sdktranslator.FormatOpenAI {
		translated, thinkingModel, err = prepareDeepSeekChatEffort(translated, thinkingModel, e.resolveCompatConfig(auth))
		if err != nil {
			return nil, err
		}
	}
	translated, err = thinking.ApplyThinking(translated, thinkingModel, from.String(), to.String(), e.Identifier())
	if err != nil {
		return nil, err
	}

	requestedModel := helps.PayloadRequestedModel(opts, req.Model)
	requestPath := helps.PayloadRequestPath(opts)
	translated = helps.ApplyPayloadConfigWithRequest(e.cfg, baseModel, to.String(), from.String(), "", translated, originalTranslated, requestedModel, requestPath, opts.Headers)

	translated, err = helps.ApplyGLMReasoningPolicy(translated, baseModel, e.resolveCompatConfig(auth))
	if err != nil {
		return nil, err
	}
	translated, err = applyDeepSeekChatThinkingPolicy(translated, e.resolveCompatConfig(auth))
	if err != nil {
		return nil, err
	}

	// Request usage data in the final streaming chunk so that token statistics
	// are captured even when the upstream is an OpenAI-compatible provider.
	translated, _ = sjson.SetBytes(translated, "stream_options.include_usage", true)
	if from == sdktranslator.FormatOpenAIResponse {
		translated = helps.ContinueWithChatTools(ctx, originalPayloadSource, translated, baseModel, e.Identifier())
	}
	if helps.HasGLMReasoningPolicy(baseModel, e.resolveCompatConfig(auth)) && len(gjson.GetBytes(translated, "tools").Array()) > 0 {
		translated, _ = sjson.SetBytes(translated, "tool_stream", true)
	}
	reporter.SetTranslatedReasoningEffort(translated, to.String())

	url := strings.TrimSuffix(baseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(translated))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	httpReq.Header.Set("User-Agent", "cli-proxy-openai-compat")
	var attrs map[string]string
	if auth != nil {
		attrs = auth.Attributes
	}
	util.ApplyCustomHeadersFromAttrs(httpReq, attrs)
	applyOpenAICompatRequestID(httpReq)
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Cache-Control", "no-cache")
	var authID, authLabel, authType, authValue string
	if auth != nil {
		authID = auth.ID
		authLabel = auth.Label
		authType, authValue = auth.AccountInfo()
	}
	helps.RecordAPIRequest(ctx, e.cfg, helps.UpstreamRequestLog{
		URL:       url,
		Method:    http.MethodPost,
		Headers:   httpReq.Header.Clone(),
		Body:      translated,
		Provider:  e.Identifier(),
		AuthID:    authID,
		AuthLabel: authLabel,
		AuthType:  authType,
		AuthValue: authValue,
	})

	httpClient := helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	httpClient = reporter.TrackAttemptHTTPClient(httpClient)
	cliproxyexecutor.RecordGLMRouteAttempt(opts)
	httpReq = waitcompat.WithFinalRequestObserver(opts.Metadata, waitAttempt, httpReq, translated, clientcompat.WaitWireChat)
	httpResp, err := httpClient.Do(httpReq)
	if err != nil {
		helps.RecordAPIResponseError(ctx, e.cfg, err)
		return nil, err
	}
	helps.RecordAPIResponseMetadata(ctx, e.cfg, httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		helps.AppendAPIResponseChunk(ctx, e.cfg, b)
		helps.LogWithRequestID(ctx).Debugf("request error, error status: %d, error message: %s", httpResp.StatusCode, helps.SummarizeErrorBodyForContext(ctx, httpResp.Header.Get("Content-Type"), b))
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("openai compat executor: close response body error: %v", errClose)
		}
		err = statusErrWithHeaders{statusErr: statusErr{code: httpResp.StatusCode, msg: string(b), preserveEmptyBody: helps.HasGLMReasoningPolicy(baseModel, e.resolveCompatConfig(auth))}, headers: httpResp.Header.Clone()}
		return nil, err
	}
	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		defer func() {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("openai compat executor: close response body error: %v", errClose)
			}
		}()
		if responseFormat == sdktranslator.FormatOpenAIResponse && to == sdktranslator.FormatOpenAI {
			var param any
			terminal := false
			failedTerminal := false
			var upstreamFailure error
			emit := func(chunks [][]byte) bool {
				for _, chunk := range chunks {
					select {
					case out <- cliproxyexecutor.StreamChunk{Payload: chunk}:
					case <-ctx.Done():
						return false
					}
					data, event := helps.SSEFrameData(chunk)
					kind := gjson.GetBytes(data, "type").String()
					if kind == "" {
						kind = event
					}
					switch kind {
					case "response.completed", "response.incomplete":
						terminal = true
					case "response.failed":
						terminal = true
						failedTerminal = true
						reporter.PublishFailure(ctx, statusErr{code: http.StatusBadGateway, msg: string(data), upstreamSSE: chunk})
					}
				}
				return !terminal
			}
			errRead := helps.ReadSSEFrames(httpResp.Body, func(frame []byte) bool {
				helps.AppendAPIResponseChunk(ctx, e.cfg, frame)
				data, _ := helps.SSEFrameData(frame)
				if payload := helps.OpenAIStreamErrorPayload(append([]byte("data: "), data...)); payload != nil {
					upstreamFailure = statusErr{code: http.StatusBadGateway, msg: string(payload), upstreamSSE: bytes.Clone(frame)}
					return false
				}
				if detail, ok := helps.ParseOpenAIStreamUsage(append([]byte("data: "), data...)); ok {
					reporter.Publish(ctx, detail)
				}
				return emit(sdktranslator.TranslateStream(ctx, to, responseFormat, req.Model, originalPayloadSource, translated, frame, &param))
			})
			if ctx.Err() != nil {
				return
			}
			if upstreamFailure != nil {
				helps.RecordAPIResponseError(ctx, e.cfg, upstreamFailure)
				reporter.PublishFailure(ctx, upstreamFailure)
				select {
				case out <- cliproxyexecutor.StreamChunk{Err: upstreamFailure}:
				case <-ctx.Done():
				}
				return
			}
			if failedTerminal {
				// The real failure is already emitted. Draining a failed stream
				// solely for capability observation can close a stalled HTTP/2
				// body and replace that failure with a local read error. No
				// success proof is possible here; close through the existing defer.
				return
			}
			if terminal && errRead == nil {
				errRead = poolproof.FinalizeHTTPStream(ctx, httpResp.Body)
			}
			if errRead != nil {
				helps.RecordAPIResponseError(ctx, e.cfg, errRead)
				reporter.PublishFailure(ctx, errRead)
				select {
				case out <- cliproxyexecutor.StreamChunk{Err: errRead}:
				case <-ctx.Done():
				}
				return
			}
			if !terminal {
				emit(sdktranslator.TranslateStream(ctx, to, responseFormat, req.Model, originalPayloadSource, translated, nil, &param))
			}
			reporter.EnsurePublished(ctx)
			return
		}
		scanner := bufio.NewScanner(httpResp.Body)
		scanner.Buffer(nil, 52_428_800) // 50MB
		var param any
		sawDone := false
		for scanner.Scan() {
			line := scanner.Bytes()
			helps.AppendAPIResponseChunk(ctx, e.cfg, line)
			if payload := helps.OpenAIStreamErrorPayload(line); payload != nil {
				streamErr := statusErr{code: http.StatusBadGateway, msg: string(payload), upstreamSSE: append(bytes.Clone(line), '\n', '\n')}
				helps.RecordAPIResponseError(ctx, e.cfg, streamErr)
				reporter.PublishFailure(ctx, streamErr)
				select {
				case out <- cliproxyexecutor.StreamChunk{Err: streamErr}:
				case <-ctx.Done():
				}
				return
			}
			if detail, ok := helps.ParseOpenAIStreamUsage(line); ok {
				reporter.Publish(ctx, detail)
			}
			trimmedLine := bytes.TrimSpace(line)
			if len(trimmedLine) == 0 {
				continue
			}

			if !bytes.HasPrefix(trimmedLine, []byte("data:")) {
				if bytes.HasPrefix(trimmedLine, []byte(":")) || bytes.HasPrefix(trimmedLine, []byte("event:")) ||
					bytes.HasPrefix(trimmedLine, []byte("id:")) || bytes.HasPrefix(trimmedLine, []byte("retry:")) {
					continue
				}
				if bytes.HasPrefix(trimmedLine, []byte("{")) || bytes.HasPrefix(trimmedLine, []byte("[")) {
					streamErr := statusErr{code: http.StatusBadGateway, msg: string(trimmedLine)}
					helps.RecordAPIResponseError(ctx, e.cfg, streamErr)
					reporter.PublishFailure(ctx, streamErr)
					select {
					case out <- cliproxyexecutor.StreamChunk{Err: streamErr}:
					case <-ctx.Done():
					}
					return
				}
				continue
			}

			// OpenAI-compatible streams must use SSE data lines.
			if bytes.Equal(bytes.TrimSpace(bytes.TrimPrefix(trimmedLine, []byte("data:"))), []byte("[DONE]")) {
				sawDone = true
			}
			chunks := sdktranslator.TranslateStream(ctx, to, responseFormat, req.Model, originalPayloadSource, translated, bytes.Clone(trimmedLine), &param)
			for i := range chunks {
				select {
				case out <- cliproxyexecutor.StreamChunk{Payload: chunks[i]}:
				case <-ctx.Done():
					return
				}
			}
		}
		if errScan := scanner.Err(); errScan != nil {
			helps.RecordAPIResponseError(ctx, e.cfg, errScan)
			reporter.PublishFailure(ctx, errScan)
			select {
			case out <- cliproxyexecutor.StreamChunk{Err: errScan}:
			case <-ctx.Done():
			}
		} else if !sawDone {
			helps.RecordAPIResponseError(ctx, e.cfg, io.ErrUnexpectedEOF)
			reporter.PublishFailure(ctx, io.ErrUnexpectedEOF)
			select {
			case out <- cliproxyexecutor.StreamChunk{Err: io.ErrUnexpectedEOF}:
			case <-ctx.Done():
			}
		}
		// Ensure we record the request if no usage chunk was ever seen
		reporter.EnsurePublished(ctx)
	}()
	return &cliproxyexecutor.StreamResult{Headers: httpResp.Header.Clone(), Chunks: out}, nil
}

// applyDeepSeekChatThinkingPolicy preserves the requested thinking mode at the
// provider boundary. Turning thinking off to admit old non-thinking tool history
// also turns off the user's requested reasoning on every new tool continuation.
// DeepSeek accepts an empty reasoning_content for an old assistant item with no
// reasoning; actual returned reasoning must remain byte-for-byte intact.
// Native Responses requests never enter this helper.
func applyDeepSeekChatThinkingPolicy(body []byte, compat *config.OpenAICompatibility) ([]byte, error) {
	if compat == nil || !strings.EqualFold(strings.TrimSpace(compat.ProviderType), "deepseek") {
		return body, nil
	}
	effort := strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "reasoning_effort").String()))
	if effort == "" {
		effort = strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "reasoning.effort").String()))
	}
	disabled := effort == "none" || gjson.GetBytes(body, "thinking.type").String() == "disabled"
	mode := "enabled"
	if disabled {
		mode = "disabled"
	}
	updated, err := sjson.SetBytes(body, "thinking.type", mode)
	if err != nil {
		return body, err
	}
	if disabled || effort == "" || effort == "auto" {
		updated, err = sjson.DeleteBytes(updated, "reasoning_effort")
	} else {
		// The desktop uses OpenAI effort names. DeepSeek documents these aliases
		// for Responses, but its Chat endpoint accepts low/high/max only.
		switch effort {
		case "minimal":
			effort = "low"
		case "medium", "xhigh":
			effort = "high"
		}
		updated, err = sjson.SetBytes(updated, "reasoning_effort", effort)
	}
	if err != nil {
		return body, err
	}
	updated, err = sjson.DeleteBytes(updated, "reasoning")
	if err != nil {
		return body, err
	}
	// Chat input may already have been converted by the caller, bypassing
	// Responses translation. DeepSeek has no developer role. Preserve every
	// instruction in place and leave the immutable source/tool pairs intact.
	for i, message := range gjson.GetBytes(updated, "messages").Array() {
		if message.Get("role").String() == "developer" {
			updated, err = sjson.SetBytes(updated, fmt.Sprintf("messages.%d.role", i), "system")
			if err != nil {
				return body, err
			}
		}
		if !disabled && message.Get("role").String() == "assistant" && message.Get("reasoning_content").Type == gjson.Null {
			// Empty means absent, not reconstructed thinking. This also covers
			// text-only assistant records preceding a tool call in legacy history.
			updated, err = sjson.SetBytes(updated, fmt.Sprintf("messages.%d.reasoning_content", i), "")
			if err != nil {
				return body, err
			}
		}
	}
	return updated, nil
}

func (e *OpenAICompatExecutor) executeImagesStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, endpointPath string) (_ *cliproxyexecutor.StreamResult, err error) {
	var imageValidation *poolproof.ImageValidation
	if cliproxyauth.IsNativeImageRoute(ctx) {
		ctx, imageValidation = poolproof.WithImageValidation(ctx, endpointPath == openAICompatImagesEditsPath, true, int(gjson.GetBytes(req.Payload, "n").Int()))
	}
	baseModel := thinking.ParseSuffix(req.Model).ModelName

	reporter := helps.NewExecutorUsageReporter(ctx, e, baseModel, auth)
	defer reporter.TrackFailure(ctx, &err)

	baseURL, apiKey := e.resolveCredentials(auth)
	if baseURL == "" {
		err = statusErr{code: http.StatusUnauthorized, msg: "missing provider baseURL"}
		return nil, err
	}

	payload, contentType, errPrepare := prepareOpenAICompatImagesPayload(req.Payload, baseModel, opts.Headers.Get("Content-Type"), true)
	if errPrepare != nil {
		err = errPrepare
		return nil, err
	}
	if contentType == "" {
		contentType = "application/json"
	}
	reporter.SetTranslatedReasoningEffort(payload, "openai")

	url := strings.TrimSuffix(baseURL, "/") + endpointPath
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", contentType)
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Cache-Control", "no-cache")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	httpReq.Header.Set("User-Agent", "cli-proxy-openai-compat")
	var attrs map[string]string
	if auth != nil {
		attrs = auth.Attributes
	}
	util.ApplyCustomHeadersFromAttrs(httpReq, attrs)
	applyOpenAICompatRequestID(httpReq)
	var authID, authLabel, authType, authValue string
	if auth != nil {
		authID = auth.ID
		authLabel = auth.Label
		authType, authValue = auth.AccountInfo()
	}
	helps.RecordAPIRequest(ctx, e.cfg, helps.UpstreamRequestLog{
		URL:       url,
		Method:    http.MethodPost,
		Headers:   httpReq.Header.Clone(),
		Body:      payload,
		Provider:  e.Identifier(),
		AuthID:    authID,
		AuthLabel: authLabel,
		AuthType:  authType,
		AuthValue: authValue,
	})

	httpClient := helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	httpClient = reporter.TrackAttemptHTTPClient(httpClient)
	cliproxyexecutor.RecordGLMRouteAttempt(opts)
	httpResp, err := doImageRequest(httpClient, httpReq, imageValidation)
	if err != nil {
		helps.RecordAPIResponseError(ctx, e.cfg, err)
		return nil, err
	}
	helps.RecordAPIResponseMetadata(ctx, e.cfg, httpResp.StatusCode, httpResp.Header.Clone())

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		body, errRead := io.ReadAll(httpResp.Body)
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("openai compat executor: close response body error: %v", errClose)
		}
		if errRead != nil {
			helps.RecordAPIResponseError(ctx, e.cfg, errRead)
			return nil, errRead
		}
		helps.AppendAPIResponseChunk(ctx, e.cfg, body)
		helps.LogWithRequestID(ctx).Debugf("request error, error status: %d, error message: %s", httpResp.StatusCode, helps.SummarizeErrorBodyForContext(ctx, httpResp.Header.Get("Content-Type"), body))
		return nil, statusErr{code: httpResp.StatusCode, msg: string(body)}
	}

	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		defer func() {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("openai compat executor: close response body error: %v", errClose)
			}
			reporter.EnsurePublished(ctx)
		}()
		buffer := make([]byte, 32*1024)
		if imageValidation != nil {
			streamErr := forwardValidatedImageStream(ctx, e.cfg, httpResp.Body, imageValidation, out)
			if streamErr != nil {
				reporter.PublishFailure(ctx, streamErr)
				select {
				case out <- cliproxyexecutor.StreamChunk{Err: streamErr}:
				case <-ctx.Done():
				}
			}
			return
		}
		for {
			n, errRead := httpResp.Body.Read(buffer)
			if n > 0 {
				chunk := bytes.Clone(buffer[:n])
				helps.AppendAPIResponseChunk(ctx, e.cfg, chunk)
				select {
				case out <- cliproxyexecutor.StreamChunk{Payload: chunk}:
				case <-ctx.Done():
					return
				}
			}
			if errRead != nil {
				if errRead != io.EOF {
					helps.RecordAPIResponseError(ctx, e.cfg, errRead)
					reporter.PublishFailure(ctx, errRead)
					select {
					case out <- cliproxyexecutor.StreamChunk{Err: errRead}:
					case <-ctx.Done():
					}
				}
				return
			}
		}
	}()
	return &cliproxyexecutor.StreamResult{Headers: httpResp.Header.Clone(), Chunks: out}, nil
}

func (e *OpenAICompatExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	baseModel := thinking.ParseSuffix(req.Model).ModelName

	from := opts.SourceFormat
	responseFormat := cliproxyexecutor.ResponseFormatOrSource(opts)
	to := sdktranslator.FromString("openai")
	chatPayload := req.Payload
	if from == sdktranslator.FormatOpenAIResponse {
		var err error
		chatPayload, err = helps.ResponsesCustomToolHistoryForChat(chatPayload)
		if err != nil {
			return cliproxyexecutor.Response{}, err
		}
	}
	translated := sdktranslator.TranslateRequest(from, to, baseModel, chatPayload, false)

	modelForCounting := baseModel

	translated, err := thinking.ApplyThinking(translated, req.Model, from.String(), to.String(), e.Identifier())
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}

	enc, err := helps.TokenizerForModel(modelForCounting)
	if err != nil {
		return cliproxyexecutor.Response{}, fmt.Errorf("openai compat executor: tokenizer init failed: %w", err)
	}

	count, err := helps.CountOpenAIChatTokens(enc, translated)
	if err != nil {
		return cliproxyexecutor.Response{}, fmt.Errorf("openai compat executor: token counting failed: %w", err)
	}

	usageJSON := helps.BuildOpenAIUsageJSON(count)
	translatedUsage := sdktranslator.TranslateTokenCount(ctx, to, responseFormat, count, usageJSON)
	return cliproxyexecutor.Response{Payload: translatedUsage}, nil
}

// Refresh is a no-op for API-key based compatibility providers.
func (e *OpenAICompatExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	log.Debugf("openai compat executor: refresh called")
	if refreshed, handled, err := helps.RefreshAuthViaHome(ctx, e.cfg, auth); handled {
		return refreshed, err
	}
	return auth, nil
}

func openAICompatImageEndpointPath(opts cliproxyexecutor.Options) string {
	if opts.SourceFormat.String() != openAICompatImageHandlerType {
		return ""
	}
	path := helps.PayloadRequestPath(opts)
	if strings.HasSuffix(path, "/images/edits") {
		return openAICompatImagesEditsPath
	}
	if strings.HasSuffix(path, "/images/generations") {
		return openAICompatImagesGenerationsPath
	}
	return openAICompatDefaultImageEndpoint
}

func prepareOpenAICompatImagesPayload(payload []byte, model string, contentType string, stream bool) ([]byte, string, error) {
	model = strings.TrimSpace(model)
	contentType = strings.TrimSpace(contentType)
	if json.Valid(payload) {
		if model != "" {
			payload, _ = sjson.SetBytes(payload, "model", model)
		}
		if stream {
			payload, _ = sjson.SetBytes(payload, "stream", true)
		} else {
			payload, _ = sjson.DeleteBytes(payload, "stream")
		}
		return payload, "application/json", nil
	}

	mediaType, params, errParse := mime.ParseMediaType(contentType)
	if errParse != nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(mediaType)), "multipart/") {
		return payload, contentType, nil
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return nil, "", fmt.Errorf("multipart boundary is missing")
	}
	return rewriteOpenAICompatImagesMultipartPayload(payload, model, boundary, stream)
}

func cloneOpenAICompatMIMEHeader(src textproto.MIMEHeader) textproto.MIMEHeader {
	dst := make(textproto.MIMEHeader, len(src))
	for key, values := range src {
		dst[key] = append([]string(nil), values...)
	}
	return dst
}

func rewriteOpenAICompatImagesMultipartPayload(payload []byte, model string, boundary string, stream bool) ([]byte, string, error) {
	reader := multipart.NewReader(bytes.NewReader(payload), boundary)
	form, errRead := reader.ReadForm(openAICompatMultipartMemory)
	if errRead != nil {
		return nil, "", fmt.Errorf("read multipart form failed: %w", errRead)
	}
	defer func() {
		if errRemove := form.RemoveAll(); errRemove != nil {
			log.Errorf("openai compat executor: remove multipart form files error: %v", errRemove)
		}
	}()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if model != "" {
		if errWrite := writer.WriteField("model", model); errWrite != nil {
			return nil, "", fmt.Errorf("write model field failed: %w", errWrite)
		}
	}
	if stream {
		if errWrite := writer.WriteField("stream", "true"); errWrite != nil {
			return nil, "", fmt.Errorf("write stream field failed: %w", errWrite)
		}
	}
	for key, values := range form.Value {
		if key == "model" || key == "stream" {
			continue
		}
		for _, value := range values {
			if errWrite := writer.WriteField(key, value); errWrite != nil {
				return nil, "", fmt.Errorf("write form field %s failed: %w", key, errWrite)
			}
		}
	}
	for key, files := range form.File {
		for _, fileHeader := range files {
			if fileHeader == nil {
				continue
			}
			header := cloneOpenAICompatMIMEHeader(fileHeader.Header)
			header.Set("Content-Disposition", multipart.FileContentDisposition(key, fileHeader.Filename))
			if header.Get("Content-Type") == "" {
				header.Set("Content-Type", "application/octet-stream")
			}
			part, errCreate := writer.CreatePart(header)
			if errCreate != nil {
				return nil, "", fmt.Errorf("create file field %s failed: %w", key, errCreate)
			}
			src, errOpen := fileHeader.Open()
			if errOpen != nil {
				return nil, "", fmt.Errorf("open upload file failed: %w", errOpen)
			}
			_, errCopy := io.Copy(part, src)
			if errClose := src.Close(); errClose != nil {
				log.Errorf("openai compat executor: close upload file error: %v", errClose)
				if errCopy == nil {
					errCopy = errClose
				}
			}
			if errCopy != nil {
				return nil, "", fmt.Errorf("copy upload file failed: %w", errCopy)
			}
		}
	}
	if errClose := writer.Close(); errClose != nil {
		return nil, "", fmt.Errorf("close multipart writer failed: %w", errClose)
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}

func (e *OpenAICompatExecutor) resolveCredentials(auth *cliproxyauth.Auth) (baseURL, apiKey string) {
	if auth == nil {
		return "", ""
	}
	if auth.Attributes != nil {
		baseURL = strings.TrimSpace(auth.Attributes["base_url"])
		apiKey = strings.TrimSpace(auth.Attributes["api_key"])
	}
	return
}

func (e *OpenAICompatExecutor) resolveCompatConfig(auth *cliproxyauth.Auth) *config.OpenAICompatibility {
	if auth == nil || e.cfg == nil {
		return nil
	}
	candidates := make([]string, 0, 3)
	if auth.Attributes != nil {
		if v := strings.TrimSpace(auth.Attributes["compat_name"]); v != "" {
			candidates = append(candidates, v)
		}
		if v := strings.TrimSpace(auth.Attributes["provider_key"]); v != "" {
			candidates = append(candidates, v)
		}
	}
	if v := strings.TrimSpace(auth.Provider); v != "" {
		candidates = append(candidates, v)
	}
	for i := range e.cfg.OpenAICompatibility {
		compat := &e.cfg.OpenAICompatibility[i]
		if compat.Disabled {
			continue
		}
		for _, candidate := range candidates {
			if candidate != "" && strings.EqualFold(strings.TrimSpace(candidate), compat.Name) {
				return compat
			}
		}
	}
	return nil
}

func (e *OpenAICompatExecutor) overrideModel(payload []byte, model string) []byte {
	if len(payload) == 0 || model == "" {
		return payload
	}
	payload, _ = sjson.SetBytes(payload, "model", model)
	return payload
}

func canonicalChainRequested(opts cliproxyexecutor.Options) bool {
	if opts.Metadata == nil {
		return false
	}
	value, _ := opts.Metadata["codexpp.canonical_chain"].(string)
	return strings.EqualFold(strings.TrimSpace(value), "v1")
}

// canonicalChainChat is used only at an explicitly marked hierarchy step.
// It gives every Chat-only provider the same provider-neutral snapshot and
// turns unsupported Responses state into a pre-commit capability error that
// the chain can classify and try on the next configured step.
func canonicalChainChat(raw []byte, model string) ([]byte, error) {
	body, report, err := canonicalResponsesToChat(raw, model)
	if err != nil {
		return nil, canonicalCapabilityError(report, err)
	}
	return body, nil
}

func canonicalCapabilityError(report canonical.LossReport, cause error) error {
	losses := make([]string, 0, len(report.Items))
	seen := make(map[string]struct{}, len(report.Items))
	for _, item := range report.Items {
		if item.Fatal && strings.TrimSpace(item.Path) != "" {
			if _, exists := seen[item.Path]; exists {
				continue
			}
			seen[item.Path] = struct{}{}
			losses = append(losses, item.Path)
		}
	}
	if len(losses) == 0 {
		losses = []string{"responses.unsupported_semantics"}
	}
	message := "Responses request cannot be converted to Chat without loss"
	if len(losses) > 0 {
		message += ": " + strings.Join(losses, ", ")
	}
	if cause != nil {
		// Do not include cause.Error(): it may contain provider payload values.
		message = fmt.Sprintf("%s (canonical context unavailable)", message)
	}
	return &cliproxyexecutor.CapabilityError{Code: "responses_to_chat_capability", Message: message, HTTPStatus: http.StatusConflict, Losses: losses}
}

type statusErr struct {
	code        int
	msg         string
	retryAfter  *time.Duration
	upstreamSSE []byte
	// GLM HTTP failures keep their exact body, including empty bytes. This also
	// opts the error into the SDK's narrow original-HTTP-response path.
	preserveEmptyBody bool
}

func (e statusErr) Error() string {
	if e.msg != "" || e.preserveEmptyBody {
		return e.msg
	}
	return fmt.Sprintf("status %d", e.code)
}
func (e statusErr) StatusCode() int            { return e.code }
func (e statusErr) RetryAfter() *time.Duration { return e.retryAfter }

// UpstreamSSEEvent retains the provider event independently of local scheduling
// classifications, so HTTP Responses consumers can receive the original error.
func (e statusErr) UpstreamSSEEvent() []byte { return bytes.Clone(e.upstreamSSE) }
