package management

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
)

// Only safe metadata is retained. Probe bodies never contain customer history,
// execute tools, enter user billing, or pass through the fallback scheduler.
type poolValidationResult struct {
	Model          string `json:"model"`
	State          string `json:"state"`
	ErrorCode      string `json:"error_code,omitempty"`
	UpstreamStatus int    `json:"upstream_status,omitempty"`
}

func (h *Handler) validatePoolCatalog(ctx context.Context, cfg *config.Config, job poolRefreshJob, targets []poolcatalog.DiscoveryTarget, evidence []poolcatalog.ModelEvidence) ([]poolcatalog.ModelEvidence, []poolValidationResult) {
	configured := map[string]bool{}
	for _, p := range poolcatalog.Build(cfg, nil, nil, time.Now()).Providers {
		if p.ID == job.ProviderID && !p.Disabled {
			for _, m := range p.Models {
				if m.Reason != "model_excluded" && (len(job.Models) == 0 || poolHasString(job.Models, m.UpstreamModel)) {
					configured[m.UpstreamModel] = true
				}
			}
		}
	}
	results := []poolValidationResult{}
	seen := map[string]bool{}
	probes := 0
	for i := range evidence {
		e := &evidence[i]
		if !configured[e.UpstreamModel] {
			continue
		}
		seen[e.UpstreamModel] = true
		r := poolValidationResult{Model: e.UpstreamModel, State: "failed"}
		switch {
		case !e.Available || !e.Complete:
			r.ErrorCode = "validation_inventory_unavailable"
		case e.CanonicalModel == "" || e.Brand == "":
			r.ErrorCode = "validation_identity_unknown"
		case !e.PriceKnown:
			r.ErrorCode = "validation_price_unknown"
		case !e.ExpiresAt.After(time.Now()):
			r.ErrorCode = "validation_evidence_expired"
		case (e.Source == "explicit_validation" || e.Source == "successful_request") && poolHasString(e.Capabilities, "text") && poolHasString(e.Capabilities, "tools"):
			r.State = "reused"
		case !poolHasString(e.Capabilities, "text"):
			r.ErrorCode = "validation_task_unsupported"
		case probes+2*len(targets) > 32:
			r.ErrorCode = "validation_probe_limit"
		case ctx.Err() != nil:
			r.ErrorCode = "validation_deadline"
		default:
			job.Phase = "validating"
			job.Results = append(append([]poolValidationResult(nil), results...), poolValidationResult{Model: e.UpstreamModel, State: "running"})
			h.mu.Lock()
			h.poolRefresh.jobs[job.ProviderID] = job
			h.mu.Unlock()
			modelCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
			for _, target := range targets {
				for _, capability := range []string{"text", "tools"} {
					probes++
					code, status := poolValidateCompletion(modelCtx, target, e.UpstreamModel, capability)
					if code != "" {
						r.ErrorCode, r.UpstreamStatus = code, status
						break
					}
				}
				if r.ErrorCode != "" {
					break
				}
			}
			cancel()
			if len(targets) == 0 {
				r.ErrorCode = "validation_credential_missing"
			}
			if r.ErrorCode == "" {
				r.State = "verified"
				e.Source, e.Capabilities = "explicit_validation", []string{"text", "tools"}
				e.ObservedAt = time.Now().UTC()
				if expiry := e.ObservedAt.Add(10 * time.Minute); expiry.Before(e.ExpiresAt) {
					e.ExpiresAt = expiry
				}
				raw, _ := json.Marshal(e)
				sum := sha256.Sum256(raw)
				e.Revision = hex.EncodeToString(sum[:])
			}
		}
		results = append(results, r)
	}
	for model := range configured {
		if !seen[model] {
			results = append(results, poolValidationResult{Model: model, State: "failed", ErrorCode: "validation_inventory_missing"})
		}
	}
	return evidence, results
}

// Management-only, bounded, standard native protocol probes. No retry and no
// channel-name/host special cases. A tool description is never executable here.
func poolValidateCompletion(ctx context.Context, target poolcatalog.DiscoveryTarget, model, capability string) (string, int) {
	if ctx.Err() != nil {
		return "validation_deadline", 0
	}
	base, err := url.Parse(target.Endpoint)
	if err != nil || !strings.HasSuffix(base.Path, "/models") || target.CredentialID == "" {
		return "validation_target_invalid", 0
	}
	base.Path = strings.TrimSuffix(base.Path, "/models")
	baseURL := base.String()
	endpoint, body, ok := poolValidationRequest(base, target.WireProtocol, model, capability)
	if !ok {
		return "validation_protocol_unsupported", 0
	}
	key := strings.TrimPrefix(target.Headers.Get("Authorization"), "Bearer ")
	if key == "" {
		key = target.Headers.Get("x-api-key")
	}
	if key == "" {
		key = target.Headers.Get("x-goog-api-key")
	}
	if key == "" {
		return "validation_credential_missing", 0
	}
	client := *http.DefaultClient
	if target.Client != nil {
		client = *target.Client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Timeout = 25 * time.Second
	binding := poolproof.Binding{ProviderID: target.ProviderID, Fingerprint: target.Fingerprint, CredentialID: target.CredentialID, Protocol: target.WireProtocol}
	// Collector-only: two independent probes are joined only after every key
	// succeeds. A partial probe must not overwrite real traffic's proof/health.
	client.Transport = poolproof.WrapAttemptTransport(client.Transport, binding, key, baseURL)
	probeCtx, collector := poolproof.WithCollector(ctx)
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "validation_target_invalid", 0
	}
	req.Header = target.Headers.Clone()
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "validation_deadline", 0
		}
		return "validation_transport_failed", 0
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "validation_upstream_http", response.StatusCode
	}
	n, err := io.Copy(io.Discard, io.LimitReader(response.Body, (2<<20)+1))
	if ctx.Err() != nil {
		return "validation_deadline", response.StatusCode
	}
	if err != nil || n > 2<<20 {
		return "validation_body_incomplete", response.StatusCode
	}
	completion := collector.Snapshot()
	if !completion.Complete || completion.Failed || completion.UpstreamModel != model {
		return "validation_missing_terminal", response.StatusCode
	}
	if !poolHasString(completion.Capabilities, capability) {
		return "validation_capability_missing", response.StatusCode
	}
	return "", response.StatusCode
}

func poolValidationRequest(base *url.URL, protocol, model, capability string) (string, map[string]any, bool) {
	tool := capability == "tools"
	prompt := "Reply with exactly OK."
	if tool {
		prompt = "Call pool_validation_probe with value OK. Do not perform any other action."
	}
	parameters := map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string"}}, "required": []string{"value"}, "additionalProperties": false}
	function := map[string]any{"name": "pool_validation_probe", "description": "Return a validation marker; no external action will be executed.", "parameters": parameters}
	body := map[string]any{"model": model, "stream": false}
	switch protocol {
	case "openai-chat":
		base.Path += "/chat/completions"
		body["messages"] = []any{map[string]any{"role": "user", "content": prompt}}
		body["max_tokens"] = 2048
		if tool {
			body["tools"] = []any{map[string]any{"type": "function", "function": function}}
			body["tool_choice"] = "auto"
		}
	case "openai-responses":
		base.Path += "/responses"
		body["input"], body["max_output_tokens"] = prompt, 2048
		if tool {
			function["type"] = "function"
			body["tools"] = []any{function}
			body["tool_choice"] = map[string]any{"type": "function", "name": "pool_validation_probe"}
		}
	case "anthropic":
		base.Path += "/messages"
		body["messages"], body["max_tokens"] = []any{map[string]any{"role": "user", "content": prompt}}, 2048
		if tool {
			body["tools"] = []any{map[string]any{"name": "pool_validation_probe", "description": function["description"], "input_schema": parameters}}
			body["tool_choice"] = map[string]any{"type": "tool", "name": "pool_validation_probe"}
		}
	case "gemini":
		base.Path += "/models/" + model + ":generateContent"
		delete(body, "model")
		delete(body, "stream")
		body["contents"] = []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": prompt}}}}
		body["generationConfig"] = map[string]any{"maxOutputTokens": 2048}
		if tool {
			delete(parameters, "additionalProperties")
			body["tools"] = []any{map[string]any{"functionDeclarations": []any{function}}}
			body["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY", "allowedFunctionNames": []string{"pool_validation_probe"}}}
		}
	default:
		return "", nil, false
	}
	return base.String(), body, true
}
