package service

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/samber/hot"
	"github.com/tidwall/gjson"
)

const SmartSchedulingCooldown = 5 * time.Minute

// IsSmartSchedulingSourceModel identifies the existing GPT text models and
// the Codex approval-review alias. The alias is sent unchanged to Codex and
// returns the same structured capacity errors, despite lacking a gpt- prefix.
// Do not infer eligibility for arbitrary aliases or other providers.
func IsSmartSchedulingSourceModel(model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(name, "gpt-") || name == "codex-auto-review"
}

// Responses startup events echo instructions and the entire tool catalog.
// Two ordinary PC startup frames can already exceed 64 KiB. Keep those frames
// private until either an error selects fallback or real output commits GPT.
// This is a bounded transport buffer, independent of canonical history storage.
const smartSchedulingStartupBytes = 2 << 20

var smartSchedulingCooldownOnce sync.Once
var smartSchedulingCooldowns *cachex.HybridCache[time.Time]

func getSmartSchedulingCooldowns() *cachex.HybridCache[time.Time] {
	smartSchedulingCooldownOnce.Do(func() {
		smartSchedulingCooldowns = cachex.NewHybridCache(cachex.HybridCacheConfig[time.Time]{
			Namespace:    cachex.Namespace("smart_scheduling:cooldown"),
			Redis:        common.RDB,
			RedisEnabled: func() bool { return common.RedisEnabled && common.RDB != nil },
			RedisCodec:   cachex.JSONCodec[time.Time]{},
			Memory: func() *hot.HotCache[string, time.Time] {
				return hot.NewHotCache[string, time.Time](hot.LRU, 100_000).
					WithTTL(SmartSchedulingCooldown).WithJanitor().Build()
			},
		})
	})
	return smartSchedulingCooldowns
}

func smartSchedulingCooldownKey(userID int, email, model string) string {
	identity := strings.TrimSpace(strings.ToLower(email))
	if userID > 0 {
		identity = fmt.Sprintf("id:%d", userID)
	}
	if identity == "" || strings.TrimSpace(model) == "" {
		return ""
	}
	// The window is user-scoped, not model-scoped: a card that just hit the
	// GPT limit should not immediately retry a different GPT alias.
	return identity
}

// MarkSmartSchedulingCooldown keeps the GPT card on the GLM route for a bounded
// window shared through the configured Redis, or bounded local TTL cache when
// Redis is disabled. Expiry retries GPT; another limit starts a fresh window.
func MarkSmartSchedulingCooldown(userID int, email, model string, now time.Time) {
	key := smartSchedulingCooldownKey(userID, email, model)
	if key == "" {
		return
	}
	if err := getSmartSchedulingCooldowns().SetWithTTL(key, now.Add(SmartSchedulingCooldown), SmartSchedulingCooldown); err != nil {
		common.SysLog("smart scheduling cooldown write failed: " + err.Error())
	}
}

func SmartSchedulingCooldownActive(userID int, email, model string, now time.Time) bool {
	key := smartSchedulingCooldownKey(userID, email, model)
	if key == "" {
		return false
	}
	until, ok, err := getSmartSchedulingCooldowns().Get(key)
	return err == nil && ok && now.Before(until)
}

// smartSchedulingSessionCooldownKey scopes a fallback window to one
// conversation and the model selected for that conversation. The user and
// answer identity remain part of the digest to prevent a session identifier
// reused by another authenticated principal from inheriting a route state.
func smartSchedulingSessionCooldownKey(userID int, answerUserID, sessionID, model string) string {
	sessionID = strings.TrimSpace(sessionID)
	model = strings.ToLower(strings.TrimSpace(model))
	if sessionID == "" || model == "" {
		return ""
	}
	seed := fmt.Sprintf("%d\x00%s\x00%s\x00%s", userID, strings.TrimSpace(answerUserID), sessionID, model)
	digest := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("session:%x", digest[:])
}

// MarkSmartSchedulingCooldownForSession arms the bounded replacement window
// for one conversation/model pair. A missing session never creates a sticky
// entry; callers without a stable conversation remain per-request only.
func MarkSmartSchedulingCooldownForSession(userID int, answerUserID, sessionID, model string, now time.Time) {
	key := smartSchedulingSessionCooldownKey(userID, answerUserID, sessionID, model)
	if key == "" {
		return
	}
	if err := getSmartSchedulingCooldowns().SetWithTTL(key, now.Add(SmartSchedulingCooldown), SmartSchedulingCooldown); err != nil {
		common.SysLog("smart scheduling session cooldown write failed: " + err.Error())
	}
}

// SmartSchedulingCooldownActiveForSession reports whether a conversation/model
// pair is still pinned to its configured replacement route.
func SmartSchedulingCooldownActiveForSession(userID int, answerUserID, sessionID, model string, now time.Time) bool {
	key := smartSchedulingSessionCooldownKey(userID, answerUserID, sessionID, model)
	if key == "" {
		return false
	}
	until, ok, err := getSmartSchedulingCooldowns().Get(key)
	return err == nil && ok && now.Before(until)
}

// SmartSchedulingStreamRateLimitError extracts a structured capacity/rate or
// server-assistant technical error from a terminal SSE payload. The historical
// name remains for existing consumers; technical failures retain their status.
// It is intentionally exported so the
// relay can return the error to the controller without exposing the upstream
// failure event to a client whose response is still transactionally buffered.
func SmartSchedulingStreamRateLimitError(payload string) *types.NewAPIError {
	err := smartSSEError(payload)
	if err == nil || (!IsSmartSchedulingRateLimit(err) && !IsServerAssistantTechnicalFailure(err)) {
		return nil
	}
	return err
}

// ObserveSmartSchedulingStreamRateLimit records a future cooldown after an
// already-started GPT stream fails. The controller may additionally use the
// parsed error to replace the current generation while its response is still
// buffered.
func ObserveSmartSchedulingStreamRateLimit(payload string, userID int, email, model string, now time.Time) bool {
	return observeSmartSchedulingStreamRateLimit(payload, userID, email, "", model, now, false)
}

// ObserveSmartSchedulingStreamRateLimitForSession is the session-scoped form
// used by the relay's streaming path. It shares the same eligibility checks as
// the legacy helper while keeping the cooldown isolated by conversation.
func ObserveSmartSchedulingStreamRateLimitForSession(payload string, userID int, answerUserID, sessionID, model string, now time.Time) bool {
	return observeSmartSchedulingStreamRateLimit(payload, userID, answerUserID, sessionID, model, now, true)
}

func observeSmartSchedulingStreamRateLimit(payload string, userID int, answerUserID, sessionID, model string, now time.Time, sessionScoped bool) bool {
	settings := operation_setting.GetSmartSchedulingSetting()
	if !settings.Enabled || !settings.GLMDefaultPoolEnabled {
		return false
	}
	if !IsSmartSchedulingSourceModel(model) || SmartSchedulingStreamRateLimitError(payload) == nil {
		return false
	}
	if sessionScoped {
		if strings.TrimSpace(sessionID) != "" {
			MarkSmartSchedulingCooldownForSession(userID, answerUserID, sessionID, model, now)
		}
	} else {
		MarkSmartSchedulingCooldown(userID, answerUserID, model, now)
	}
	return true
}

// IsSmartSchedulingRateLimit only examines structured upstream errors, never
// prompt text or successful assistant output. Policy, billing and auth denials
// must not be routed around even if a provider labels them HTTP 429.
func IsSmartSchedulingRateLimit(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	e := err.ToOpenAIError()
	if strings.EqualFold(common.Interface2String(e.Code), string(types.ErrorCodeInsufficientUserQuota)) {
		return false
	}
	// A user-account quota denial is produced before the provider request by
	// PreConsumeBilling and must never be routed around. A provider/card quota
	// denial is carried in the authenticated server-assistant envelope and is
	// safe to classify as a model-attempt limit because the replacement uses a
	// different configured provider/card.
	if serverAssistantProviderLimit(e.ServerAssistant) {
		return true
	}
	if smartSchedulingDenied(err) {
		return false
	}
	code := strings.ToLower(common.Interface2String(e.Code))
	typ := strings.ToLower(e.Type)
	if err.StatusCode == http.StatusTooManyRequests {
		return true
	}
	// The server-assistant bridge reports the provider status inside its
	// authenticated failure envelope while the outer relay status is 502.
	// Promote only an explicit nested 429; do not infer throttling from the
	// generic bridge code or message.
	if serverAssistantUpstreamStatus(e.ServerAssistant) == http.StatusTooManyRequests {
		return true
	}
	for _, value := range []string{code, typ} {
		switch value {
		case "rate_limit_exceeded", "rate_limit_error", "rate_limited", "too_many_requests", "usage_limit_reached",
			"model_at_capacity", "server_is_overloaded":
			return true
		}
	}
	return false
}

// serverAssistantProviderLimit recognizes quota/balance failures from the
// selected upstream card. The raw value is already scoped to the
// server-assistant failure envelope; we additionally require an upstream,
// provider, card or pc_error path so a future envelope field describing the
// authenticated user cannot accidentally enable fallback. The user-account
// quota path never supplies this envelope and is therefore left untouched.
func serverAssistantProviderLimit(raw []byte) bool {
	if len(raw) == 0 || !gjson.ValidBytes(raw) {
		return false
	}
	var walk func(gjson.Result, string) bool
	walk = func(value gjson.Result, path string) bool {
		providerScope := strings.Contains(path, "upstream") ||
			strings.Contains(path, "provider") ||
			strings.Contains(path, "pc_error") ||
			strings.Contains(path, "card")
		if providerScope && strings.EqualFold(lastJSONPathKey(path), "status") && value.Type == gjson.Number && int(value.Int()) == http.StatusTooManyRequests {
			return true
		}
		if value.Type == gjson.String {
			if providerScope && providerLimitText(value.String()) {
				return true
			}
			// Upstream bodies are frequently JSON encoded inside a string. Parse
			// them without treating arbitrary free-form bridge text as a match.
			if providerScope && gjson.Valid(value.String()) && walk(gjson.Parse(value.String()), path+".body") {
				return true
			}
			return false
		}
		if value.IsArray() || value.IsObject() {
			matched := false
			value.ForEach(func(key, child gjson.Result) bool {
				childPath := path
				if value.IsArray() {
					childPath += "[" + key.String() + "]"
				} else if childPath == "" {
					childPath = key.String()
				} else {
					childPath += "." + key.String()
				}
				if walk(child, childPath) {
					matched = true
					return false
				}
				return true
			})
			return matched
		}
		return false
	}
	return walk(gjson.ParseBytes(raw), "")
}

func lastJSONPathKey(path string) string {
	if index := strings.LastIndexByte(path, '.'); index >= 0 {
		path = path[index+1:]
	}
	path = strings.TrimSuffix(path, "]")
	if index := strings.LastIndexByte(path, '['); index >= 0 {
		path = path[:index]
	}
	return strings.ToLower(path)
}

func providerLimitText(value string) bool {
	text := strings.ToLower(strings.TrimSpace(value))
	if text == "" || strings.Contains(text, "insufficient_user_quota") || strings.Contains(text, "user quota") || strings.Contains(text, "account quota") {
		return false
	}
	for _, code := range []string{
		"insufficient_quota", "quota_exceeded", "quota_exhausted", "billing_hard_limit",
		"billing_limit_reached", "credit_exhausted", "credit_limit_reached", "balance_insufficient",
		"insufficient_balance", "insufficient_funds", "payment_required",
	} {
		if text == code || strings.Contains(text, code) {
			return true
		}
	}
	for _, phrase := range []string{
		"quota exceeded", "quota exhausted", "billing hard limit", "billing limit reached",
		"credit exhausted", "credit limit reached", "balance is insufficient", "insufficient balance",
		"insufficient funds", "payment required", "card balance", "credit balance",
	} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

func serverAssistantUpstreamStatus(raw []byte) int {
	if len(raw) == 0 || !gjson.ValidBytes(raw) {
		return 0
	}
	for _, path := range []string{"upstream_http.status", "pc_error.upstream_http.status", "upstream_event.upstream_http.status"} {
		if status := int(gjson.GetBytes(raw, path).Int()); status >= 100 && status <= 599 {
			return status
		}
	}
	return 0
}

// IsServerAssistantTechnicalFailure recognizes a stable producer envelope,
// including new compatibility codes. It neither changes the HTTP status nor
// bypasses the existing fallback switch, admission or output-commit fences.
func IsServerAssistantTechnicalFailure(err *types.NewAPIError) bool {
	if err == nil || smartSchedulingDenied(err) {
		return false
	}
	e := err.ToOpenAIError()
	switch strings.ToLower(common.Interface2String(e.Code)) {
	case "model_price_not_configured", "invalid_request", "invalid_request_error", "invalid_parameter", "invalid_tool_call", "convert_request_failed", "content_filter":
		return false
	}
	return gjson.GetBytes(e.ServerAssistant, "family").String() == "server_assistant_failure"
}

func smartSchedulingDenied(err *types.NewAPIError) bool {
	e := err.ToOpenAIError()
	code := strings.ToLower(common.Interface2String(e.Code))
	typ := strings.ToLower(e.Type)
	if types.IsNonRetryablePolicyCode(code) {
		return true
	}
	message := strings.ToLower(e.Message)
	// Some upstreams put the real denial only in the message while using a
	// rate-limit code. Match denial phrases, not bare "policy" or "API key",
	// because those can also appear in genuine throttling messages.
	for _, denied := range []string{
		"rejected by policy", "denied by policy", "blocked by policy",
		"policy refusal", "policy denial", "policy violation", "policy denied", "policy: denied",
		"safety refusal", "safety violation", "safety check failed",
		"authentication failed", "authentication error", "authorization failed", "authorization error",
		"unauthorized", "not authorized", "not permitted", "permission denied", "insufficient permissions",
		"access denied", "access_denied",
		"invalid api key", "invalid api_key", "invalid api-key", "invalid_api_key",
		"incorrect api key", "missing api key", "expired api key", "revoked api key",
	} {
		if strings.Contains(message, denied) {
			return true
		}
	}
	for _, denied := range []string{"cybersecurity risk", "security risk", "content policy", "safety policy", "insufficient_quota", "insufficient quota", "insufficient balance", "account suspended", "account banned", "安全风险", "账户冻结", "账号冻结", "余额不足"} {
		if strings.Contains(message, denied) {
			return true
		}
	}
	for _, denied := range []string{"policy", "safety", "content_filter", "risk_", "quota", "billing", "auth", "permission", "access_denied", "violation"} {
		if strings.Contains(code, denied) || strings.Contains(typ, denied) {
			return true
		}
	}
	return false
}

type replaySSEBody struct {
	io.Reader
	io.Closer
}

// ProbeSmartSchedulingStream withholds only bounded startup events. On the first
// content/tool/unknown event it replays the original bytes and never probes again.
// This prevents splicing two generations or repeating already delivered tools.
func ProbeSmartSchedulingStream(resp *http.Response) *types.NewAPIError {
	if resp == nil || resp.Body == nil || resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return nil
	}
	original := resp.Body
	reader := bufio.NewReader(io.LimitReader(original, smartSchedulingStartupBytes))
	var prefix bytes.Buffer
	timeout := time.Duration(constant.StreamingTimeout) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	timer := time.AfterFunc(timeout, func() { _ = original.Close() })
	defer timer.Stop()
	defer func() {
		resp.Body = &replaySSEBody{Reader: io.MultiReader(bytes.NewReader(prefix.Bytes()), reader, original), Closer: original}
	}()
	var data []string
	var event string
	for events := 0; events < 128; {
		line, err := reader.ReadString('\n')
		prefix.WriteString(line)
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
		if line == "" && len(data) > 0 {
			events++
			payload := strings.Join(data, "\n")
			data = nil
			if rateErr := smartSSEError(payload, event); rateErr != nil && (IsSmartSchedulingRateLimit(rateErr) || IsServerAssistantTechnicalFailure(rateErr)) {
				_ = original.Close()
				return rateErr
			}
			if !smartSSEStartup(payload) {
				return nil
			}
			event = ""
		}
		if line == "" {
			event = ""
		}
		if err != nil {
			return nil
		}
	}
	return nil
}

func smartSSEError(payload string, frameEvent ...string) *types.NewAPIError {
	if !gjson.Valid(payload) {
		return nil
	}
	root := gjson.Parse(payload)
	typ := root.Get("type").String()
	errorJSON := root.Get("error")
	if !errorJSON.IsObject() && (typ == "response.failed" || typ == "response.error" || typ == "response.incomplete") {
		errorJSON = root.Get("response.error")
	}
	if !errorJSON.IsObject() && (typ == "error" || len(frameEvent) > 0 && frameEvent[0] == "error") {
		errorJSON = root
	}
	if !errorJSON.IsObject() {
		return nil
	}
	var upstream types.OpenAIError
	if common.UnmarshalJsonStr(errorJSON.Raw, &upstream) != nil {
		return nil
	}
	if upstream.Type == "" {
		upstream.Type = "upstream_error"
	}
	err := types.WithOpenAIError(upstream, http.StatusBadGateway)
	if IsSmartSchedulingRateLimit(err) || serverAssistantUpstreamStatus(upstream.ServerAssistant) == http.StatusTooManyRequests {
		err.StatusCode = http.StatusTooManyRequests
	}
	return err
}

func smartSSEStartup(payload string) bool {
	if !gjson.Valid(payload) {
		return false
	}
	root := gjson.Parse(payload)
	switch root.Get("type").String() {
	case "response.created", "response.in_progress":
		return len(root.Get("response.output").Array()) == 0 && !root.Get("response.error").IsObject()
	case "":
		choices := root.Get("choices")
		if !choices.IsArray() || len(choices.Array()) == 0 || root.Get("error").Exists() {
			return false
		}
		for _, choice := range choices.Array() {
			if choice.Get("finish_reason").String() != "" {
				return false
			}
			for key, value := range choice.Get("delta").Map() {
				if key != "role" && value.Type != gjson.Null && value.String() != "" {
					return false
				}
			}
		}
		return true
	}
	return false
}

// IsServerAssistantHistoryConflict identifies an authenticated external-history
// conflict. It is a client/session admission failure and must not trigger a
// transparent model fallback or be rewritten as a gateway error.
func IsServerAssistantHistoryConflict(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	code := strings.ToLower(common.Interface2String(err.ToOpenAIError().Code))
	return code == "external_history_conflict" ||
		code == "invalid_external_conversation" ||
		strings.Contains(code, "history_conflict")
}
