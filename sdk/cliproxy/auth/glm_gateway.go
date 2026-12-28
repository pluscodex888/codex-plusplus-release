package auth

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

// GLMRoutePreparer prepares each protocol independently from the canonical input.
type GLMRoutePreparer interface {
	PrepareGLMRoute(ce.Request, ce.Options, bool) (ce.Request, ce.Options, error)
}

type glmRouteAttempt struct {
	provider string
	request  ce.Request
	options  ce.Options
}
type glmGatewayPlan struct {
	name                     string
	privateRound             bool
	local                    glmRouteAttempt
	official                 *glmRouteAttempt
	localPreparationError    error
	officialPreparationError error
}

// Legacy gateway handlers intentionally defer provider resolution to Manager.
// Once a model is migrated, purpose-specific calls bypass both the generic
// chain and the legacy plan. Restore their single-provider route here instead
// of passing an empty list into the ordinary scheduler. Admission metadata is
// left intact: this is resolution, not permission to bypass a dedicated pool.
func (m *Manager) migratedGLMProviders(providers []string, req ce.Request, opts ce.Options) ([]string, error) {
	path, _ := opts.Metadata[ce.RequestPathMetadataKey].(string)
	if len(providers) != 0 || !strings.HasPrefix(path, "/v1/glm-gateway/") {
		return providers, nil
	}
	cfg, _ := m.runtimeConfig.Load().(*config.Config)
	if cfg == nil {
		return providers, nil
	}
	model := thinking.ParseSuffix(req.Model).ModelName
	if snapshot := m.directRouting.Load(); snapshot != nil {
		if key, ok := snapshot.aliases[model]; ok && key.kind == "glm" && !snapshot.ambiguousAliases[model] {
			model = key.model
		}
	}
	if _, migrated := cfg.DirectCallFallback["glm"][model]; !migrated {
		return providers, nil
	}
	purpose := opts.Headers.Get("X-Aiot-Call-Purpose")
	if purpose != "fallback" && purpose != "assistant" {
		return m.DirectCallModelProviders(req.Model), nil
	}
	var official []string
	for i := range cfg.OpenAICompatibility {
		p := &cfg.OpenAICompatibility[i]
		if p.Disabled || !strings.EqualFold(p.ProviderType, "glm") || glmConfiguredModel(p, model) == "" {
			continue
		}
		key := util.OpenAICompatibleProviderKey(p.Name)
		if p.EndpointType == "domestic" || p.EndpointType == "international" {
			official = append(official, key)
		}
	}
	if len(official) != 1 {
		return nil, &Error{Code: "glm_purpose_provider_unavailable", Message: "migrated GLM purpose requires one enabled official provider for this model", HTTPStatus: 503}
	}
	return official, nil
}

func (m *Manager) withoutGLMGatewayProviders(providers []string) []string {
	cfg, _ := m.runtimeConfig.Load().(*config.Config)
	if cfg == nil {
		return providers
	}
	excluded := map[string]bool{}
	for i := range cfg.OpenAICompatibility {
		p := &cfg.OpenAICompatibility[i]
		if p.IsGLMGateway() {
			excluded[util.OpenAICompatibleProviderKey(p.Name)] = true
		}
	}
	result := make([]string, 0, len(providers))
	for _, p := range providers {
		if !excluded[util.OpenAICompatibleProviderKey(p)] {
			result = append(result, p)
		}
	}
	return result
}

func glmConfiguredModel(p *config.OpenAICompatibility, requested string) string {
	requested = thinking.ParseSuffix(requested).ModelName
	for _, model := range p.Models {
		alias := strings.TrimSpace(model.Alias)
		if alias == "" {
			alias = model.Name
		}
		if alias == requested {
			return model.Name
		}
	}
	return ""
}

func (m *Manager) prepareGLMGatewayRoute(ctx context.Context, providers []string, req ce.Request, opts ce.Options) (*glmGatewayPlan, bool, error) {
	cfg, _ := m.runtimeConfig.Load().(*config.Config)
	if cfg == nil {
		return nil, false, nil
	}
	path, _ := opts.Metadata[ce.RequestPathMetadataKey].(string)
	explicit := strings.HasPrefix(path, "/v1/glm-gateway/")
	// The dedicated gateway route opts in, including smart-scheduling fallback.
	// Ordinary provider routes retain their explicitly selected official path.
	if !explicit {
		return nil, false, nil
	}
	// An explicitly saved generic chain owns this model, even when its switch
	// is off. Never revive the historical gateway association after the new
	// router declined a disabled category or a dedicated/assistant request.
	// Keep legacy URLs usable, but do not run a second fallback policy behind
	// the visible one. Unmigrated models retain their compatibility behavior.
	model := thinking.ParseSuffix(req.Model).ModelName
	if snapshot := m.directRouting.Load(); snapshot != nil {
		if key, ok := snapshot.aliases[model]; ok && key.kind == "glm" && !snapshot.ambiguousAliases[model] {
			model = key.model
		}
	}
	if _, migrated := cfg.DirectCallFallback["glm"][model]; migrated {
		return nil, false, nil
	}
	var enabled, disabled []*config.OpenAICompatibility
	for i := range cfg.OpenAICompatibility {
		p := &cfg.OpenAICompatibility[i]
		if p.IsGLMGateway() && glmConfiguredModel(p, req.Model) != "" {
			if primaryFallbackAttempted(opts) && (len(providers) != 1 || util.OpenAICompatibleProviderKey(p.Name) != providers[0]) {
				continue
			}
			if p.Disabled {
				disabled = append(disabled, p)
			} else {
				enabled = append(enabled, p)
			}
		}
	}
	// Disabled gateways still carry the fixed official fallback mapping.
	// Prefer an enabled gateway, but never dispatch to a disabled one.
	candidates := enabled
	if len(candidates) == 0 {
		candidates = disabled
	}
	if len(candidates) == 0 {
		glmFallbackDecision(ctx, "gateway_not_configured")
		return nil, true, &Error{Code: "glm_gateway_not_configured", Message: "no fixed GLM gateway configured for this model"}
	}
	if len(candidates) != 1 {
		glmFallbackDecision(ctx, "gateway_ambiguous")
		return nil, true, &Error{Code: "glm_gateway_ambiguous", Message: "more than one fixed GLM gateway serves this model"}
	}
	gateway := candidates[0]
	prepare := func(p *config.OpenAICompatibility, local bool) (glmRouteAttempt, error) {
		provider := util.OpenAICompatibleProviderKey(p.Name)
		executor, ok := m.Executor(provider)
		if !ok {
			return glmRouteAttempt{}, fmt.Errorf("GLM route executor unavailable")
		}
		preparer, ok := executor.(GLMRoutePreparer)
		if !ok {
			return glmRouteAttempt{}, fmt.Errorf("GLM route executor cannot prepare independent requests")
		}
		request := req
		request.Payload = bytes.Clone(req.Payload)
		options := opts
		options.OriginalRequest = bytes.Clone(opts.OriginalRequest)
		options.Headers = opts.Headers.Clone()
		options.Metadata = make(map[string]any, len(opts.Metadata)+1)
		for key, value := range opts.Metadata {
			options.Metadata[key] = value
		}
		// Execute the interceptor once per independent protocol preparation, not
		// a second time after the prepared attempt is selected.
		var historyErr error
		request, options, historyErr = applyRequestAfterAuthInterceptor(ctx, executor, provider, request, options, req.Model)
		if historyErr != nil {
			return glmRouteAttempt{}, historyErr
		}
		options.RequestAfterAuthInterceptor = nil
		request, options, err := preparer.PrepareGLMRoute(request, options, local)
		if err != nil {
			return glmRouteAttempt{}, err
		}
		var once sync.Once
		kind := "gateway_calls"
		if !local {
			kind = "fallback_calls"
		}
		options.Metadata[ce.GLMRouteAttemptMetadataKey] = func() { once.Do(func() { m.recordGLMGateway(gateway.Name, req.Model, kind) }) }
		return glmRouteAttempt{provider, request, options}, nil
	}
	local, err := prepare(gateway, true)
	if err != nil {
		local = glmRouteAttempt{provider: util.OpenAICompatibleProviderKey(gateway.Name), request: req, options: opts}
	}
	plan := &glmGatewayPlan{name: gateway.Name, local: local, localPreparationError: err}
	plan.privateRound = path == "/v1/glm-gateway/private-round/responses" || path == "/v1/glm-gateway/private-round/chat/completions"
	if gateway.Disabled {
		plan.localPreparationError = &Error{Code: "glm_gateway_disabled", Message: "fixed GLM gateway is disabled", HTTPStatus: 503}
	}
	for i := range cfg.OpenAICompatibility {
		p := &cfg.OpenAICompatibility[i]
		if p.Disabled || p.IsGLMGateway() || !strings.EqualFold(p.ProviderType, "glm") || p.Name != strings.TrimSpace(gateway.GatewayFallbackProvider) {
			continue
		}
		// Both the public alias and the real upstream model must match. Never
		// turn glm-5.3 into Flash, including through an alias or model pool.
		if glmConfiguredModel(p, req.Model) == "" || glmConfiguredModel(p, req.Model) != glmConfiguredModel(gateway, req.Model) {
			continue
		}
		official, prepErr := prepare(p, false)
		if prepErr != nil {
			// Failure to prepare the secondary must not block a healthy primary.
			plan.officialPreparationError = prepErr
			break
		}
		plan.official = &official
		break
	}
	return plan, true, nil
}

// Emit decisions even when no HTTP attempt can be made (empty pool, missing
// model, canceled request). Do not log prompts, credentials, or upstream errors.
func glmFallbackDecision(ctx context.Context, reason string) {
	if trace := requesttrace.Get(ctx); trace != nil {
		trace.Event("glm_fallback_decision", map[string]any{"reason": reason})
	}
}

func (plan *glmGatewayPlan) fallbackUnavailableReason() string {
	if plan.officialPreparationError != nil {
		return "official_preparation_failed"
	}
	return "no_same_model_fallback"
}

func (m *Manager) executeGLMGateway(ctx context.Context, plan *glmGatewayPlan) (ce.Response, error) {
	recordStatistics := func(model, kind string) {
		finish := requesttrace.BeginStage(ctx, requesttrace.RecordGatewayStatistics)
		m.recordGLMGateway(plan.name, model, kind)
		// The existing recorder has no error result; this means it returned,
		// not that its statistics were persisted successfully.
		finish(nil)
	}
	a := plan.local
	var response ce.Response
	err := plan.localPreparationError
	cooling := !m.glmGatewayCooldownUntil(plan.name, a.request.Model, time.Now()).IsZero()
	if cooling {
		err = &Error{Code: "glm_gateway_cooldown", Message: "GLM gateway cooling down; using same-model official fallback", HTTPStatus: 503}
		glmFallbackDecision(ctx, "gateway_cooldown")
		recordStatistics(a.request.Model, "cooldown_skips")
	}
	if err == nil {
		response, err = m.executeMixedOnce(ctx, []string{a.provider}, a.request, a.options, 1)
	}
	if err == nil && !glmGatewayResponseCompleted(response.Payload) {
		err = &Error{Code: "glm_gateway_incomplete_response", Message: "gateway did not return a complete model response", HTTPStatus: 502}
	}
	if !cooling && plan.localPreparationError == nil && ctx.Err() == nil {
		m.recordGLMGatewayOutcome(plan.name, a.request.Model, err == nil, time.Now())
	}
	if err == nil {
		return response, nil
	}
	if !cooling {
		recordStatistics(a.request.Model, "gateway_failures")
	}
	if ctx.Err() != nil || plan.official == nil {
		if ctx.Err() == nil {
			recordStatistics(a.request.Model, plan.fallbackUnavailableReason())
			glmFallbackDecision(ctx, plan.fallbackUnavailableReason())
		} else {
			glmFallbackDecision(ctx, "request_canceled")
		}
		return response, err
	}
	a = *plan.official
	glmFallbackDecision(ctx, "attempt_official_same_model")
	finishFallback := requesttrace.BeginStage(ctx, requesttrace.GLMOfficialFallback)
	response, err = m.executeMixedOnce(ctx, []string{a.provider}, a.request, a.options, 1)
	if err == nil && !glmGatewayResponseCompleted(response.Payload) {
		err = &Error{Code: "glm_official_incomplete_response", Message: "official fallback did not return a complete model response", HTTPStatus: 502}
	}
	finishFallback(err)
	if err == nil && glmGatewayResponseCompleted(response.Payload) {
		recordStatistics(a.request.Model, "fallback_successes")
	}
	return response, err
}

func glmGatewayResponseCompleted(body []byte) bool {
	if !gjson.ValidBytes(body) {
		return false
	}
	if failure := gjson.GetBytes(body, "error"); failure.Exists() && failure.Type != gjson.Null {
		return false
	}
	if status := gjson.GetBytes(body, "status"); status.Exists() {
		return status.String() == "completed"
	}
	choices := gjson.GetBytes(body, "choices").Array()
	if len(choices) == 0 {
		return false
	}
	for _, choice := range choices {
		reason := choice.Get("finish_reason").String()
		if reason != "stop" && reason != "tool_calls" && reason != "function_call" {
			return false
		}
	}
	return true
}

// gatewayFrame classifies only known non-output bootstrap frames as replayable.
// Unknown events and every text/reasoning/tool delta commit the original stream.
func gatewayFrame(payload []byte) (bootstrap bool, failure error, complete bool) {
	// A translator may return several SSE frames together. A later error in
	// that chunk must not make earlier text/tool output eligible for replay.
	if bytes.HasPrefix(bytes.TrimSpace(payload), []byte("data:")) || bytes.Contains(payload, []byte("\ndata:")) {
		bootstrap = true
		for _, line := range bytes.Split(payload, []byte("\n")) {
			if !bytes.HasPrefix(line, []byte("data:")) {
				continue
			}
			b, err, done := gatewayFrame(bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:"))))
			bootstrap = bootstrap && b
			complete = complete || done
			if err != nil {
				failure = err
			}
		}
		return
	}
	data := bytes.TrimSpace(payload)
	if len(data) == 0 || bytes.HasPrefix(data, []byte(":")) {
		return true, nil, false
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("data:")) {
			data = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
			break
		}
	}
	if bytes.Equal(data, []byte("[DONE]")) {
		// DONE is a transport marker, not proof of a completed generation.
		return true, nil, false
	}
	if !gjson.ValidBytes(data) {
		return false, nil, false
	}
	kind := gjson.GetBytes(data, "type").String()
	upstreamError := gjson.GetBytes(data, "error")
	if upstreamError.Exists() && upstreamError.Type != gjson.Null || kind == "response.failed" || kind == "response.incomplete" || kind == "error" {
		return true, &Error{Code: "glm_gateway_stream_failure", Message: string(data)}, false
	}
	if kind == "response.completed" {
		if gjson.GetBytes(data, "response.status").String() != "completed" {
			return false, &Error{Code: "glm_gateway_stream_incomplete", Message: "response.completed without completed status"}, false
		}
		return false, nil, true
	}
	if kind == "response.created" || kind == "response.in_progress" {
		return true, nil, false
	}
	choices := gjson.GetBytes(data, "choices")
	if choices.IsArray() && len(choices.Array()) > 0 {
		for _, choice := range choices.Array() {
			if reason := choice.Get("finish_reason"); reason.Exists() && reason.Type != gjson.Null {
				if reason.String() != "stop" && reason.String() != "tool_calls" && reason.String() != "function_call" {
					return false, &Error{Code: "glm_gateway_stream_incomplete", Message: "generation did not complete"}, false
				}
				return false, nil, true
			}
			delta := choice.Get("delta")
			if !delta.IsObject() {
				return false, nil, false
			}
			known := true
			delta.ForEach(func(k, v gjson.Result) bool {
				if k.String() != "role" && !(k.String() == "content" && v.String() == "") {
					known = false
				}
				return true
			})
			if !known {
				return false, nil, false
			}
		}
		return true, nil, false
	}
	return false, nil, false
}

func (m *Manager) executeGLMGatewayStream(ctx context.Context, plan *glmGatewayPlan) (*ce.StreamResult, error) {
	if plan.privateRound {
		return m.executeGLMPrivateRound(ctx, plan), nil
	}
	localCtx, cancel := context.WithCancel(ctx)
	a := plan.local
	var result *ce.StreamResult
	err := plan.localPreparationError
	cooling := !m.glmGatewayCooldownUntil(plan.name, a.request.Model, time.Now()).IsZero()
	if cooling {
		err = &Error{Code: "glm_gateway_cooldown", Message: "GLM gateway cooling down; using same-model official fallback", HTTPStatus: 503}
		glmFallbackDecision(ctx, "gateway_cooldown")
		m.recordGLMGateway(plan.name, a.request.Model, "cooldown_skips")
	}
	if err == nil {
		result, err = m.executeStreamMixedOnce(localCtx, []string{a.provider}, a.request, a.options, 1)
	}
	var buffered []ce.StreamChunk
	bufferSize := 0
	if err == nil {
		for {
			var chunk ce.StreamChunk
			var ok bool
			select {
			case <-ctx.Done():
				cancel()
				glmFallbackDecision(ctx, "request_canceled")
				return nil, ctx.Err()
			case chunk, ok = <-result.Chunks:
			}
			if !ok {
				err = io.ErrUnexpectedEOF
				break
			}
			if chunk.Err != nil {
				err = chunk.Err
				break
			}
			bootstrap, frameErr, _ := gatewayFrame(chunk.Payload)
			if frameErr != nil && bootstrap {
				err = frameErr
				break
			}
			buffered = append(buffered, chunk)
			bufferSize += len(chunk.Payload)
			if !bootstrap || bufferSize >= 2*1024*1024 {
				return m.forwardGLMGatewayStream(ctx, result, buffered, cancel, plan, false), nil
			}
		}
	}
	cancel()
	if result != nil {
		// This is the Manager's wrapper, whose close follows lease release.
		// Cancellation alone plus an asynchronous drain races the official
		// picker against the failed attempt's still-active admission request.
	awaitRelease:
		for {
			select {
			case <-ctx.Done():
				discardStreamChunks(result.Chunks)
				glmFallbackDecision(ctx, "request_canceled")
				return nil, ctx.Err()
			case _, open := <-result.Chunks:
				if !open {
					break awaitRelease
				}
			}
		}
	}
	if !cooling {
		m.recordGLMGateway(plan.name, a.request.Model, "gateway_failures")
		if plan.localPreparationError == nil && ctx.Err() == nil {
			m.recordGLMGatewayOutcome(plan.name, a.request.Model, false, time.Now())
		}
	}
	if ctx.Err() != nil {
		glmFallbackDecision(ctx, "request_canceled")
		return nil, ctx.Err()
	}
	if plan.official == nil {
		m.recordGLMGateway(plan.name, a.request.Model, plan.fallbackUnavailableReason())
		glmFallbackDecision(ctx, plan.fallbackUnavailableReason())
		return nil, err
	}
	a = *plan.official
	glmFallbackDecision(ctx, "attempt_official_same_model")
	finishFallback := requesttrace.BeginStage(ctx, requesttrace.GLMOfficialFallback)
	result, err = m.executeStreamMixedOnce(ctx, []string{a.provider}, a.request, a.options, 1)
	finishFallback(err)
	if err != nil {
		return nil, err
	}
	return m.forwardGLMGatewayStream(ctx, result, nil, func() {}, plan, true), nil
}

func (m *Manager) forwardGLMGatewayStream(ctx context.Context, result *ce.StreamResult, buffered []ce.StreamChunk, cancel func(), plan *glmGatewayPlan, official bool) *ce.StreamResult {
	out := make(chan ce.StreamChunk)
	go func() {
		defer close(out)
		defer cancel()
		failed, complete := false, false
		emit := func(chunk ce.StreamChunk) bool {
			_, frameErr, terminal := gatewayFrame(chunk.Payload)
			if chunk.Err != nil || frameErr != nil {
				failed = true
			}
			complete = complete || terminal
			select {
			case <-ctx.Done():
				return false
			case out <- chunk:
				return true
			}
		}
		for _, chunk := range buffered {
			if !emit(chunk) {
				discardStreamChunks(result.Chunks)
				return
			}
		}
		for chunk := range result.Chunks {
			if !emit(chunk) {
				discardStreamChunks(result.Chunks)
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		if !failed && !complete {
			failed = true
			emit(ce.StreamChunk{Err: io.ErrUnexpectedEOF})
		}
		if official && !failed {
			m.recordGLMGateway(plan.name, plan.local.request.Model, "fallback_successes")
		}
		if !official {
			m.recordGLMGatewayOutcome(plan.name, plan.local.request.Model, !failed, time.Now())
		}
		if !official && failed {
			glmFallbackDecision(ctx, "output_already_committed")
			m.recordGLMGateway(plan.name, plan.local.request.Model, "gateway_failures")
			m.recordGLMGateway(plan.name, plan.local.request.Model, "late_failures")
		}
	}()
	return &ce.StreamResult{Headers: result.Headers, Chunks: out}
}
