package executor

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/claudeprotocol"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type claudePreparedPayload struct {
	translated, upstream []byte
	betas                []string
	reverseTools         map[string]string
}

// Ordinary callers retain the existing translator behavior. Only a verified
// dual-history attempt moves the exact translator-created instruction wrapper
// to system, identically for its common and signed native alternatives.
func normalizeClaudeDualInstructions(source, body []byte) []byte {
	if gjson.GetBytes(body, "system").Exists() {
		return body
	}
	root := gjson.ParseBytes(source)
	instructions := root.Get("instructions").String()
	if instructions == "" {
		for _, item := range root.Get("input").Array() {
			if !strings.EqualFold(item.Get("role").String(), "system") {
				continue
			}
			content := item.Get("content")
			if content.Type == gjson.String {
				instructions = content.String()
			} else if content.IsArray() {
				var text strings.Builder
				for _, part := range content.Array() {
					value := part.Get("text").String()
					if text.Len() > 0 && value != "" {
						text.WriteByte('\n')
					}
					text.WriteString(value)
				}
				instructions = text.String()
			}
			if instructions != "" {
				break
			}
		}
	}
	first := gjson.GetBytes(body, "messages.0")
	var fields map[string]json.RawMessage
	if instructions == "" || first.Get("role").String() != "user" || first.Get("content").Type != gjson.String ||
		first.Get("content").String() != instructions || json.Unmarshal([]byte(first.Raw), &fields) != nil || len(fields) != 2 {
		return body
	}
	out, err := sjson.DeleteBytes(body, "messages.0")
	if err != nil {
		return body
	}
	out, err = sjson.SetBytes(out, "system", instructions)
	if err != nil {
		return body
	}
	return out
}

// Keep the ordinary executor transformations in one place so every alternative
// receives the same tool, payload, sampling, cache and OAuth handling.
func (e *ClaudeExecutor) prepareClaudePayload(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, stream bool) (claudePreparedPayload, error) {
	var result claudePreparedPayload
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	apiKey, _ := claudeCreds(auth)
	from, to := opts.SourceFormat, sdktranslator.FromString("claude")
	original := req.Payload
	if len(opts.OriginalRequest) > 0 {
		original = opts.OriginalRequest
	}
	translate := func(raw []byte) ([]byte, error) {
		body := sdktranslator.TranslateRequest(from, to, baseModel, raw, stream)
		body, err := helps.ApplyClaudeOutputSchema(from.String(), raw, body)
		if err != nil {
			return nil, err
		}
		if nativehistory.HasClientDualAttempt(ctx) && (from == sdktranslator.FormatOpenAIResponse || from == sdktranslator.FormatCodex) {
			body = normalizeClaudeDualInstructions(raw, body)
		}
		return body, nil
	}
	originalTranslated, err := translate(original)
	if err != nil {
		return result, err
	}
	body, err := translate(req.Payload)
	if err != nil {
		return result, err
	}
	body, _ = sjson.SetBytes(body, "model", baseModel)
	body, err = thinking.ApplyThinking(body, req.Model, from.String(), to.String(), e.Identifier())
	if err != nil {
		return result, err
	}
	if rebuildMidSystemMessageEnabled(e.cfg, auth) {
		body = rebuildMidSystemMessagesToTopLevel(body)
	}
	body, err = applyCloaking(ctx, e.cfg, auth, body, baseModel, apiKey)
	if err != nil {
		return result, err
	}
	body = helps.ApplyPayloadConfigWithRequest(e.cfg, baseModel, to.String(), from.String(), "", body, originalTranslated,
		helps.PayloadRequestedModel(opts, req.Model), helps.PayloadRequestPath(opts), opts.Headers)
	body = ensureModelMaxTokens(body, baseModel)
	body = disableThinkingIfToolChoiceForced(body)
	if claudePhysicalProviderType(auth, e.cfg) == "kiro" && gjson.GetBytes(body, "tool_choice.type").String() == "none" {
		// Kiro's tool catalog can remain active despite an explicit Claude
		// tool_choice:none. Withhold this round's declarations as well; retain
		// all historical tool calls/results and the caller's immutable body.
		body, err = sjson.DeleteBytes(body, "tools")
		if err == nil {
			body, err = sjson.DeleteBytes(body, "tool_choice")
		}
		if err != nil {
			return result, err
		}
	}
	body = normalizeClaudeSamplingForUpstream(body)
	if countCacheControls(body) == 0 {
		body = ensureCacheControl(body)
	}
	body = enforceCacheControlLimit(body, 4)
	body = normalizeCacheControlTTL(body)
	if claudePhysicalProviderType(auth, e.cfg) == "kiro" && !nativehistory.HasClientDualAttempt(ctx) {
		body, err = projectKiroClaudeCompactionHistory(body)
		if err != nil {
			return result, err
		}
	}
	result.betas, body = extractAndRemoveBetas(body)
	result.translated, result.upstream = body, body
	if isClaudeOAuthToken(apiKey) {
		result.upstream, result.reverseTools = prepareClaudeOAuthToolNamesForUpstream(body, claudeToolPrefix, auth.ToolPrefixDisabled())
	}
	result.upstream = sanitizeClaudeMessagesForClaudeUpstreamWithDebug(ctx, result.upstream, baseModel)
	if isClaudeOAuthToken(apiKey) || experimentalCCHSigningEnabled(e.cfg, auth) {
		result.upstream = signAnthropicMessagesBody(result.upstream)
	}
	return result, nil
}

func (e *ClaudeExecutor) deriveClaudeClientDual(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, prepared claudePreparedPayload, stream bool) {
	if !nativehistory.HasClientDualAttempt(ctx) {
		return
	}
	nativehistory.DeriveClientDualClaudeInput(ctx, req.Payload, prepared.upstream, func(raw []byte) []byte {
		alternate := req
		alternate.Payload = raw
		candidate, err := e.prepareClaudePayload(ctx, auth, alternate, opts, stream)
		if err != nil {
			return nil
		}
		return candidate.upstream
	})
}

func prepareClaudeClientDualFinal(ctx context.Context, req *http.Request, auth *cliproxyauth.Auth, body []byte, configs ...*config.Config) ([]byte, bool, error) {
	provider, id := "claude", ""
	if auth != nil {
		id = auth.ID
		if value := auth.Attributes["pool_provider_id"]; value != "" {
			provider = value
		}
	}
	wire, prepared := nativehistory.ApplyClientDualClaudeAttempt(ctx, req, provider, id, claudePhysicalProviderType(auth, configs...) != "kiro")
	if err := nativehistory.CheckClientDualRequiredDomain(ctx); err != nil {
		return body, false, err
	}
	if !prepared {
		return body, false, nil
	}
	// Selection happens after final credentials are known. Merge only the
	// required standard beta; preserve custom flags and the original order.
	if claudeprotocol.NeedsCompactionBeta(wire) && !containsBetaToken(req.Header.Get("Anthropic-Beta"), claudeprotocol.CompactionBeta) {
		value := req.Header.Get("Anthropic-Beta")
		if value != "" {
			value += ","
		}
		req.Header.Set("Anthropic-Beta", value+claudeprotocol.CompactionBeta)
	}
	return wire, true, nil
}

func containsBetaToken(value, token string) bool {
	for _, entry := range strings.Split(value, ",") {
		if strings.TrimSpace(entry) == token {
			return true
		}
	}
	return false
}

func (e *ClaudeExecutor) SupportsClientDualRequiredDomain(_ context.Context, auth *cliproxyauth.Auth, opts cliproxyexecutor.Options) bool {
	return e != nil && auth != nil && auth.ID != "" && opts.Alt != "responses/compact" &&
		(opts.SourceFormat == sdktranslator.FormatOpenAIResponse || opts.SourceFormat == sdktranslator.FormatCodex)
}
