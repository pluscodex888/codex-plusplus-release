package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/sjson"
)

// primaryFallbackAttemptedMetadataKey is deliberately internal. It prevents a
// fallback execution from re-entering the same fallback rule if a provider
// adapter invokes the manager again.
const primaryFallbackAttemptedMetadataKey = "__primary_fallback_attempted"

const primaryFallbackCooldown = 5 * time.Minute

type primaryFallbackPlan struct {
	provider string
	model    string
	gateway  bool
}

// primaryFallbackSessionID is deliberately taken from the stable execution
// session, never from the authenticated user. A user may have several active
// conversations that must not inherit one another's failed-model state.
func primaryFallbackSessionID(opts cliproxyexecutor.Options) string {
	if opts.Metadata != nil {
		if value, ok := opts.Metadata[cliproxyexecutor.ExecutionSessionMetadataKey].(string); ok {
			if value = strings.TrimSpace(value); value != "" {
				return value
			}
		}
	}
	for _, name := range []string{"X-CodexPP-Session-Id", "Session_id", "Session-Id"} {
		if value := strings.TrimSpace(opts.Headers.Get(name)); value != "" && len(value) <= 256 {
			return value
		}
	}
	return ""
}

func primaryFallbackCooldownKey(model string, opts cliproxyexecutor.Options) string {
	session := primaryFallbackSessionID(opts)
	model = strings.ToLower(strings.TrimSpace(model))
	if session == "" || model == "" {
		return ""
	}
	return session + "\x00" + model
}

func (m *Manager) markPrimaryFallbackCooldown(model string, opts cliproxyexecutor.Options, now time.Time) {
	key := primaryFallbackCooldownKey(model, opts)
	if m == nil || key == "" {
		return
	}
	m.primaryFallbackCooldownMu.Lock()
	if m.primaryFallbackCooldowns == nil {
		m.primaryFallbackCooldowns = make(map[string]time.Time)
	}
	m.primaryFallbackCooldowns[key] = now.Add(primaryFallbackCooldown)
	m.primaryFallbackCooldownMu.Unlock()
}

func (m *Manager) primaryFallbackCooldownActive(model string, opts cliproxyexecutor.Options, now time.Time) bool {
	key := primaryFallbackCooldownKey(model, opts)
	if m == nil || key == "" {
		return false
	}
	m.primaryFallbackCooldownMu.Lock()
	defer m.primaryFallbackCooldownMu.Unlock()
	until, ok := m.primaryFallbackCooldowns[key]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(m.primaryFallbackCooldowns, key)
		return false
	}
	return true
}

func primaryFallbackAttempted(opts cliproxyexecutor.Options) bool {
	if opts.Metadata == nil {
		return false
	}
	value, _ := opts.Metadata[primaryFallbackAttemptedMetadataKey].(bool)
	return value
}

func withPrimaryFallbackAttempted(opts cliproxyexecutor.Options) cliproxyexecutor.Options {
	meta := make(map[string]any, len(opts.Metadata)+1)
	for key, value := range opts.Metadata {
		meta[key] = value
	}
	meta[primaryFallbackAttemptedMetadataKey] = true
	opts.Metadata = meta
	return opts
}

func isGPTPrimaryFallbackModel(model string) bool {
	base := strings.ToLower(strings.TrimSpace(thinking.ParseSuffix(model).ModelName))
	return base == "gpt" || strings.HasPrefix(base, "gpt-")
}

func resolvePrimaryFallbackModel(provider *internalconfig.OpenAICompatibility, configured string) string {
	if provider == nil {
		return ""
	}
	want := strings.TrimSpace(thinking.ParseSuffix(configured).ModelName)
	if want == "" {
		return ""
	}
	for _, model := range provider.Models {
		name := strings.TrimSpace(model.Name)
		alias := strings.TrimSpace(model.Alias)
		if name != "" && (strings.EqualFold(name, want) || strings.EqualFold(alias, want)) {
			return name
		}
	}
	return ""
}

func (m *Manager) primaryFallbackPlan(requestedModel string, opts cliproxyexecutor.Options) (primaryFallbackPlan, bool) {
	if m == nil || primaryFallbackAttempted(opts) || !isGPTPrimaryFallbackModel(requestedModel) {
		return primaryFallbackPlan{}, false
	}
	cfg, _ := m.runtimeConfig.Load().(*internalconfig.Config)
	if cfg == nil {
		return primaryFallbackPlan{}, false
	}
	for i := range cfg.OpenAICompatibility {
		provider := &cfg.OpenAICompatibility[i]
		if provider.Disabled || !strings.EqualFold(strings.TrimSpace(provider.ProviderType), "glm") {
			continue
		}
		if !provider.PrimaryFallbackEnabled {
			continue
		}
		model := resolvePrimaryFallbackModel(provider, provider.PrimaryFallbackModel)
		if model == "" {
			continue
		}
		return primaryFallbackPlan{provider: util.OpenAICompatibleProviderKey(provider.Name), model: model, gateway: provider.IsGLMGateway()}, true
	}
	return primaryFallbackPlan{}, false
}

func primaryFallbackRequest(req cliproxyexecutor.Request, opts cliproxyexecutor.Options, plan primaryFallbackPlan) (cliproxyexecutor.Request, cliproxyexecutor.Options, error) {
	req.Model = plan.model
	opts = withPrimaryFallbackAttempted(opts)
	if len(req.Payload) == 0 {
		return req, opts, nil
	}
	updated, err := sjson.SetBytes(req.Payload, "model", plan.model)
	if err != nil {
		return req, opts, err
	}
	req.Payload = updated
	// Downstream translators and response interceptors must see the same model
	// that was actually sent to the fallback provider.
	if len(opts.OriginalRequest) > 0 {
		opts.OriginalRequest, err = sjson.SetBytes(bytes.Clone(opts.OriginalRequest), "model", plan.model)
		if err != nil {
			return req, opts, err
		}
	} else {
		opts.OriginalRequest = bytes.Clone(updated)
	}
	return req, opts, nil
}

func (m *Manager) yieldToPrimaryFallback(ctx context.Context, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, err error) bool {
	if !primaryFallbackAllowed(ctx, err) {
		return false
	}
	_, ok := m.primaryFallbackPlan(req.Model, opts)
	return ok
}

func primaryFallbackAllowed(ctx context.Context, err error) bool {
	if err == nil || ctx == nil || ctx.Err() != nil {
		return false
	}
	// A malformed client request must not be disguised as a provider fallback.
	return !isRequestInvalidError(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func (m *Manager) tryPrimaryFallback(ctx context.Context, requestedModel string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, cause error, stream bool) (cliproxyexecutor.Response, *cliproxyexecutor.StreamResult, error, bool) {
	// Explicit bindings replace the old wildcard only after runtime opt-in.
	if m != nil && m.poolFence.Load() != nil {
		return cliproxyexecutor.Response{}, nil, nil, false
	}
	if !primaryFallbackAllowed(ctx, cause) {
		return cliproxyexecutor.Response{}, nil, nil, false
	}
	plan, ok := m.primaryFallbackPlan(requestedModel, opts)
	if !ok {
		return cliproxyexecutor.Response{}, nil, nil, false
	}
	fallbackReq, fallbackOpts, errRewrite := primaryFallbackRequest(req, opts, plan)
	if errRewrite != nil {
		log.WithError(errRewrite).WithFields(log.Fields{"requested_model": requestedModel, "fallback_provider": plan.provider, "fallback_model": plan.model}).Warn("primary_fallback_request_rewrite_failed")
		return cliproxyexecutor.Response{}, nil, errRewrite, true
	}
	// Arm the session/model window only when this is the first replacement
	// after a primary probe. Requests already inside the window must not renew
	// it indefinitely just because the backup continues to succeed.
	if !m.primaryFallbackCooldownActive(requestedModel, opts, time.Now()) {
		m.markPrimaryFallbackCooldown(requestedModel, opts, time.Now())
	}
	log.WithFields(log.Fields{"requested_model": requestedModel, "fallback_provider": plan.provider, "fallback_model": plan.model, "stream": stream}).Info("primary_fallback_attempt")
	if plan.gateway {
		// Preserve the existing custom-gateway -> same-model official contract.
		fallbackOpts.Metadata[cliproxyexecutor.RequestPathMetadataKey] = "/v1/glm-gateway/responses"
		gatewayPlan, handled, gatewayErr := m.prepareGLMGatewayRoute(ctx, []string{plan.provider}, fallbackReq, fallbackOpts)
		if gatewayErr != nil {
			return cliproxyexecutor.Response{}, nil, gatewayErr, true
		}
		if !handled {
			return cliproxyexecutor.Response{}, nil, &Error{Code: "glm_gateway_not_configured", Message: "primary fallback gateway unavailable"}, true
		}
		if stream {
			result, err := m.executeGLMGatewayStream(ctx, gatewayPlan)
			return cliproxyexecutor.Response{}, result, err, true
		}
		resp, err := m.executeGLMGateway(ctx, gatewayPlan)
		return resp, nil, err, true
	}
	_, maxRetryCredentials, _ := m.retrySettings()
	if stream {
		result, fallbackErr := m.executeStreamMixedOnce(ctx, []string{plan.provider}, fallbackReq, fallbackOpts, maxRetryCredentials)
		if fallbackErr != nil {
			log.WithError(fallbackErr).WithFields(log.Fields{"requested_model": requestedModel, "fallback_provider": plan.provider, "fallback_model": plan.model}).Warn("primary_fallback_failed")
		}
		return cliproxyexecutor.Response{}, result, fallbackErr, true
	}
	resp, fallbackErr := m.executeMixedOnce(ctx, []string{plan.provider}, fallbackReq, fallbackOpts, maxRetryCredentials)
	if fallbackErr != nil {
		log.WithError(fallbackErr).WithFields(log.Fields{"requested_model": requestedModel, "fallback_provider": plan.provider, "fallback_model": plan.model}).Warn("primary_fallback_failed")
	}
	return resp, nil, fallbackErr, true
}
