package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// RoundRobinSelector provides a simple provider scoped round-robin selection strategy.
type RoundRobinSelector struct {
	mu      sync.Mutex
	cursors map[string]int
	maxKeys int
}

// FillFirstSelector selects the first available credential (deterministic ordering).
// This "burns" one account before moving to the next, which can help stagger
// rolling-window subscription caps (e.g. chat message limits).
type FillFirstSelector struct{}

type blockReason int

const (
	blockReasonNone blockReason = iota
	blockReasonCooldown
	blockReasonDisabled
	blockReasonOther
)

type modelCooldownError struct {
	model    string
	resetIn  time.Duration
	provider string
}

func newModelCooldownError(model, provider string, resetIn time.Duration) *modelCooldownError {
	if resetIn < 0 {
		resetIn = 0
	}
	return &modelCooldownError{
		model:    model,
		provider: provider,
		resetIn:  resetIn,
	}
}

func (e *modelCooldownError) Error() string {
	modelName := e.model
	if modelName == "" {
		modelName = "requested model"
	}
	message := fmt.Sprintf("All credentials for model %s are cooling down", modelName)
	if e.provider != "" {
		message = fmt.Sprintf("%s via provider %s", message, e.provider)
	}
	resetSeconds := int(math.Ceil(e.resetIn.Seconds()))
	if resetSeconds < 0 {
		resetSeconds = 0
	}
	displayDuration := e.resetIn
	if displayDuration > 0 && displayDuration < time.Second {
		displayDuration = time.Second
	} else {
		displayDuration = displayDuration.Round(time.Second)
	}
	errorBody := map[string]any{
		"code":          "model_cooldown",
		"message":       message,
		"model":         e.model,
		"reset_time":    displayDuration.String(),
		"reset_seconds": resetSeconds,
	}
	if e.provider != "" {
		errorBody["provider"] = e.provider
	}
	payload := map[string]any{"error": errorBody}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Sprintf(`{"error":{"code":"model_cooldown","message":"%s"}}`, message)
	}
	return string(data)
}

func (e *modelCooldownError) StatusCode() int {
	return http.StatusTooManyRequests
}

func (e *modelCooldownError) Headers() http.Header {
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	resetSeconds := int(math.Ceil(e.resetIn.Seconds()))
	if resetSeconds < 0 {
		resetSeconds = 0
	}
	headers.Set("Retry-After", strconv.Itoa(resetSeconds))
	return headers
}

func authPriority(auth *Auth) int {
	// Codex/Pro20 and xAI cards stay in one scheduling tier. Their only automatic
	// removal rule is the shared health score reaching zero; honoring a
	// configured priority here would silently starve an enabled, non-zero-score
	// card without changing its visible work state. Operator-disabled cards are
	// still rejected by isAuthBlockedForModel before selection.
	if scoreBasedScheduling(auth) {
		return 0
	}
	if auth == nil || auth.Attributes == nil {
		return 0
	}
	raw := strings.TrimSpace(auth.Attributes["priority"])
	if raw == "" {
		return 0
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return 0
	}
	return parsed
}

const schedulerMaxAuthWeight = 100

const schedulerMaxLatencyPenalty int64 = 15

func scoreOnlyScheduling(auth *Auth) bool {
	return auth != nil && strings.EqualFold(strings.TrimSpace(auth.Provider), "codex")
}

func scoreBasedScheduling(auth *Auth) bool {
	return scoreOnlyScheduling(auth) || isXAIScheduling(auth)
}

func isXAIScheduling(auth *Auth) bool {
	return auth != nil && strings.EqualFold(strings.TrimSpace(auth.Provider), "xai")
}

func authScheduleWeight(auth *Auth) int {
	// Weight is a strict availability tier. The scheduler selects only the
	// highest-weight cards that are currently ready, then falls back when that
	// tier has no usable card. A missing or invalid value keeps the default tier.
	weight, ok := authSchedulerIntSetting(auth, "weight", "scheduler_weight", "provider_weight")
	if !ok || weight <= 0 {
		return 1
	}
	if weight > schedulerMaxAuthWeight {
		return schedulerMaxAuthWeight
	}
	return weight
}

func authMaxRequests(auth *Auth) int {
	// Keep the Codex and xAI pools in the same single eligibility lane. Per-card
	// concurrency metadata was historically another hidden exclusion path;
	// user-level throttling is enforced outside credential selection.
	if scoreBasedScheduling(auth) {
		return 0
	}
	maxRequests, ok := authSchedulerIntSetting(
		auth,
		"max_request",
		"max_requests",
		"max_concurrent_request",
		"max_concurrent_requests",
		"max_concurrency",
		"scheduler_max_request",
	)
	if !ok || maxRequests <= 0 {
		return 0
	}
	return maxRequests
}

func authHealthScore(auth *Auth) int {
	if auth == nil {
		return 0
	}
	var score int64
	if cyberPolicyCardStopped(auth) {
		return 0
	}
	if confirmedQuotaExhausted(auth, time.Now()) {
		return 0
	}
	if scoreBasedScheduling(auth) {
		score = int64(100) - auth.SchedulerConsecutiveFailure*5
	} else {
		latencyPenalty := auth.SchedulerAvgLatencyMS / 1000
		if latencyPenalty > schedulerMaxLatencyPenalty {
			latencyPenalty = schedulerMaxLatencyPenalty
		}
		score = int64(100) -
			auth.SchedulerConsecutive429*15 -
			auth.SchedulerConsecutiveTimeout*10 -
			auth.SchedulerConsecutiveTransient*12 -
			latencyPenalty
	}
	if score < 0 {
		return 0
	}
	if score > 100 {
		return 100
	}
	return int(score)
}

// SchedulerHealthScore returns the credential's effective runtime health
// score for management status displays.
func SchedulerHealthScore(auth *Auth) int { return authHealthScore(auth) }

// SchedulerWorkState is the final scheduler-visible state shown by management
// tooling. Recoverable is false for an operator-disabled credential.
type SchedulerWorkState struct {
	Status      string
	Reason      string
	Until       time.Time
	Recoverable bool
}

const (
	// A credential is stopped only when the score reaches zero. A successful
	// request restores it immediately; an automatic stop recovers after two
	// hours so the credential can be read and scheduled again.
	schedulerHealthCooldownThreshold = 0
	schedulerHealthCooldown          = 2 * time.Hour
	legacySchedulerHealthCooldown    = 30 * time.Minute
)

func schedulerHealthStopDuration(auth *Auth) time.Duration {
	if scoreOnlyScheduling(auth) {
		return schedulerHealthCooldown
	}
	return legacySchedulerHealthCooldown
}

func schedulerHealthCooling(auth *Auth, now time.Time) (bool, time.Time) {
	if auth == nil || auth.SchedulerHealthCooldownUntil.IsZero() {
		return false, time.Time{}
	}
	if auth.SchedulerHealthCooldownUntil.After(now) {
		return true, auth.SchedulerHealthCooldownUntil
	}
	return false, time.Time{}
}

// SchedulerWorkStatus returns the credential's final scheduler-visible state.
// It uses the same blocking decision as selection, so the management panel
// cannot disagree with the scheduler about whether a credential can work.
func SchedulerWorkStatus(auth *Auth, now time.Time) string {
	return SchedulerWorkStateForAuth(auth, now).Status
}

// SchedulerWorkStateForAuth reports why a credential is not currently usable
// and whether the operator can safely restore an automatic cooldown.
func SchedulerWorkStateForAuth(auth *Auth, now time.Time) SchedulerWorkState {
	if auth == nil {
		return SchedulerWorkState{Status: "unavailable", Reason: "auth_missing"}
	}
	if cyberPolicyCardStopped(auth) {
		return SchedulerWorkState{Status: "disabled", Reason: "cyber_policy", Recoverable: false}
	}
	if auth.Disabled || auth.Status == StatusDisabled || DisposablePoolExpired(auth, now) {
		if DisposablePoolExpired(auth, now) {
			return SchedulerWorkState{Status: "disabled", Reason: "disposable_expired", Recoverable: false}
		}
		return SchedulerWorkState{Status: "disabled", Reason: "operator_disabled", Recoverable: false}
	}
	if confirmedQuotaExhausted(auth, now) {
		return SchedulerWorkState{Status: "stopped", Reason: "quota_exceeded", Until: auth.Quota.NextRecoverAt, Recoverable: true}
	}
	if SchedulerHealthControlEnabled() {
		if cooling, until := schedulerHealthCooling(auth, now); cooling {
			return SchedulerWorkState{Status: "stopped", Reason: "health_score_zero", Until: until, Recoverable: true}
		}
		// The pool budget refuses automatic stops once half of the provider's
		// enabled credentials are cooling. The credential keeps serving — the
		// budget is not bypassed — but reporting it as schedulable/ready would
		// hide that its score still demands a stop.
		if scoreBasedScheduling(auth) &&
			authHealthScore(auth) <= schedulerHealthCooldownThreshold &&
			auth.SchedulerHealthCooldownSuppressed {
			return SchedulerWorkState{Status: "stopped", Reason: "health_score_budget_exhausted", Recoverable: true}
		}
	}
	if scoreBasedScheduling(auth) {
		return SchedulerWorkState{Status: "schedulable", Reason: "ready"}
	}
	for model, state := range auth.ModelStates {
		if state != nil && state.Unavailable && state.NextRetryAfter.After(now) {
			reason := strings.TrimSpace(state.StatusMessage)
			if reason == "" {
				reason = strings.TrimSpace(state.Quota.Reason)
			}
			if reason == "" {
				reason = "model_cooldown"
			}
			return SchedulerWorkState{Status: "model_cooling", Reason: model + ":" + reason, Until: state.NextRetryAfter, Recoverable: true}
		}
	}
	if auth.Unavailable {
		allModelsDisabled := len(auth.ModelStates) > 0
		for _, state := range auth.ModelStates {
			if state == nil || state.Status != StatusDisabled {
				allModelsDisabled = false
			}
		}
		if allModelsDisabled {
			return SchedulerWorkState{Status: "model_disabled", Reason: "model_disabled", Recoverable: false}
		}
		reason := strings.TrimSpace(auth.StatusMessage)
		if reason == "" {
			reason = strings.TrimSpace(auth.Quota.Reason)
		}
		if reason == "" {
			reason = "auth_cooldown"
		}
		return SchedulerWorkState{Status: "unavailable", Reason: reason, Until: auth.NextRetryAfter, Recoverable: !auth.NextRetryAfter.IsZero()}
	}
	return SchedulerWorkState{Status: "schedulable", Reason: "ready"}
}

func authSchedulerIntSetting(auth *Auth, keys ...string) (int, bool) {
	if auth == nil {
		return 0, false
	}
	if len(auth.Attributes) > 0 {
		for _, key := range keys {
			raw, ok := auth.Attributes[key]
			if !ok {
				continue
			}
			parsed, err := strconv.Atoi(strings.TrimSpace(raw))
			if err == nil {
				return parsed, true
			}
		}
	}
	if len(auth.Metadata) > 0 {
		for _, key := range keys {
			raw, ok := auth.Metadata[key]
			if !ok {
				continue
			}
			if parsed, ok := parseIntAny(raw); ok {
				return parsed, true
			}
		}
	}
	return 0, false
}

func canonicalModelKey(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	parsed := thinking.ParseSuffix(model)
	modelName := strings.TrimSpace(parsed.ModelName)
	if modelName == "" {
		return model
	}
	return modelName
}

func authWebsocketsEnabled(auth *Auth) bool {
	if auth == nil {
		return false
	}
	if len(auth.Attributes) > 0 {
		if raw := strings.TrimSpace(auth.Attributes["websockets"]); raw != "" {
			parsed, errParse := strconv.ParseBool(raw)
			if errParse == nil {
				return parsed
			}
		}
	}
	if len(auth.Metadata) == 0 {
		return false
	}
	raw, ok := auth.Metadata["websockets"]
	if !ok || raw == nil {
		return false
	}
	switch v := raw.(type) {
	case bool:
		return v
	case string:
		parsed, errParse := strconv.ParseBool(strings.TrimSpace(v))
		if errParse == nil {
			return parsed
		}
	default:
	}
	return false
}

func preferWebsocketAuths(ctx context.Context, provider string, available []*Auth) []*Auth {
	if len(available) == 0 {
		return available
	}
	// Codex/Pro20 credentials must remain in the rotation until the shared
	// score rule explicitly stops them. A downstream websocket request can
	// still fall back to the HTTP upstream executor, so preferring the
	// websocket-enabled subset here silently starves otherwise healthy cards
	// without changing their score or work state.
	if strings.EqualFold(strings.TrimSpace(provider), "codex") {
		return available
	}
	if !cliproxyexecutor.DownstreamWebsocket(ctx) {
		return available
	}
	if !strings.EqualFold(strings.TrimSpace(provider), "xai") {
		return available
	}

	wsEnabled := make([]*Auth, 0, len(available))
	for i := 0; i < len(available); i++ {
		candidate := available[i]
		if authWebsocketsEnabled(candidate) {
			wsEnabled = append(wsEnabled, candidate)
		}
	}
	if len(wsEnabled) > 0 {
		return wsEnabled
	}
	return available
}

func collectAvailableByPriority(auths []*Auth, model string, now time.Time) (available map[int][]*Auth, cooldownCount int, earliest time.Time) {
	available = make(map[int][]*Auth)
	for i := 0; i < len(auths); i++ {
		candidate := auths[i]
		blocked, reason, next := isAuthBlockedForModel(candidate, model, now)
		if !blocked {
			priority := authPriority(candidate)
			available[priority] = append(available[priority], candidate)
			continue
		}
		if reason == blockReasonCooldown {
			cooldownCount++
			if !next.IsZero() && (earliest.IsZero() || next.Before(earliest)) {
				earliest = next
			}
		}
	}
	return available, cooldownCount, earliest
}

func getAvailableAuths(auths []*Auth, provider, model string, now time.Time) ([]*Auth, error) {
	if len(auths) == 0 {
		return nil, &Error{Code: "auth_not_found", Message: "no auth candidates"}
	}

	availableByPriority, cooldownCount, earliest := collectAvailableByPriority(auths, model, now)
	if len(availableByPriority) == 0 {
		if cooldownCount == len(auths) && !earliest.IsZero() {
			providerForError := provider
			if providerForError == "mixed" {
				providerForError = ""
			}
			resetIn := earliest.Sub(now)
			if resetIn < 0 {
				resetIn = 0
			}
			return nil, newModelCooldownError(model, providerForError, resetIn)
		}
		return nil, &Error{Code: "auth_unavailable", Message: "no auth available"}
	}

	bestPriority := 0
	found := false
	for priority := range availableByPriority {
		if !found || priority > bestPriority {
			bestPriority = priority
			found = true
		}
	}

	available := availableByPriority[bestPriority]
	if len(available) > 1 {
		sort.Slice(available, func(i, j int) bool { return available[i].ID < available[j].ID })
	}
	return available, nil
}

// Pick selects the next available auth for the provider in a round-robin manner.
func (s *RoundRobinSelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	_ = opts
	now := time.Now()
	available, err := getAvailableAuths(auths, provider, model, now)
	if err != nil {
		return nil, err
	}
	available = preferWebsocketAuths(ctx, provider, available)
	available = highestWeightAuths(available)
	key := provider + ":" + canonicalModelKey(model)
	s.mu.Lock()
	if s.cursors == nil {
		s.cursors = make(map[string]int)
	}
	limit := s.maxKeys
	if limit <= 0 {
		limit = 4096
	}

	s.ensureCursorKey(key, limit)
	index := s.cursors[key]
	if index >= 2_147_483_640 {
		index = 0
	}
	s.cursors[key] = index + 1
	s.mu.Unlock()
	return available[index%len(available)], nil
}

// ensureCursorKey ensures the cursor map has capacity for the given key.
// Must be called with s.mu held.
func (s *RoundRobinSelector) ensureCursorKey(key string, limit int) {
	if _, ok := s.cursors[key]; !ok && len(s.cursors) >= limit {
		s.cursors = make(map[string]int)
	}
}

// Pick selects the first available auth for the provider in a deterministic manner.
func (s *FillFirstSelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	_ = opts
	now := time.Now()
	available, err := getAvailableAuths(auths, provider, model, now)
	if err != nil {
		return nil, err
	}
	available = preferWebsocketAuths(ctx, provider, available)
	available = highestWeightAuths(available)
	return available[0], nil
}

func highestWeightAuths(auths []*Auth) []*Auth {
	var selected []*Auth
	best := 0
	for _, candidate := range auths {
		weight := authScheduleWeight(candidate)
		if weight > best {
			best = weight
			selected = selected[:0]
		}
		if weight == best {
			selected = append(selected, candidate)
		}
	}
	return selected
}

func isAuthBlockedForModel(auth *Auth, model string, now time.Time) (bool, blockReason, time.Time) {
	if auth == nil {
		return true, blockReasonOther, time.Time{}
	}
	if auth.Disabled || auth.Status == StatusDisabled {
		return true, blockReasonDisabled, time.Time{}
	}
	if DisposablePoolExpired(auth, now) {
		return true, blockReasonDisabled, time.Time{}
	}
	if AuthExplicitlyExcludesModel(auth, model) {
		return true, blockReasonOther, time.Time{}
	}
	if confirmedQuotaExhausted(auth, now) {
		return true, blockReasonCooldown, auth.Quota.NextRecoverAt
	}
	if SchedulerHealthControlEnabled() {
		if cooling, until := schedulerHealthCooling(auth, now); cooling {
			return true, blockReasonCooldown, until
		}
	}
	if scoreBasedScheduling(auth) {
		// Generic failures feed the score. Explicit quota exhaustion above
		// remains a separate card-wide stop until the quota resets.
		return false, blockReasonNone, time.Time{}
	}
	if model != "" {
		if len(auth.ModelStates) > 0 {
			state, ok := auth.ModelStates[model]
			if (!ok || state == nil) && model != "" {
				baseModel := canonicalModelKey(model)
				if baseModel != "" && baseModel != model {
					state, ok = auth.ModelStates[baseModel]
				}
			}
			if ok && state != nil {
				if state.Status == StatusDisabled {
					return true, blockReasonDisabled, time.Time{}
				}
				if state.Unavailable {
					if state.NextRetryAfter.IsZero() {
						return false, blockReasonNone, time.Time{}
					}
					if state.NextRetryAfter.After(now) {
						next := state.NextRetryAfter
						if !state.Quota.NextRecoverAt.IsZero() && state.Quota.NextRecoverAt.After(now) {
							next = state.Quota.NextRecoverAt
						}
						if next.Before(now) {
							next = now
						}
						if state.Quota.Exceeded {
							return true, blockReasonCooldown, next
						}
						return true, blockReasonOther, next
					}
				}
				return false, blockReasonNone, time.Time{}
			}
		}
		return false, blockReasonNone, time.Time{}
	}
	if auth.Unavailable && auth.NextRetryAfter.After(now) {
		next := auth.NextRetryAfter
		if !auth.Quota.NextRecoverAt.IsZero() && auth.Quota.NextRecoverAt.After(now) {
			next = auth.Quota.NextRecoverAt
		}
		if next.Before(now) {
			next = now
		}
		if auth.Quota.Exceeded {
			return true, blockReasonCooldown, next
		}
		return true, blockReasonOther, next
	}
	// Runtime provider/model errors remain observable, but cannot silently
	// remove an operator-enabled credential. They feed the score in MarkResult;
	// only the explicit zero-score stop above may remove it from scheduling.
	return false, blockReasonNone, time.Time{}
}

// sessionPattern matches Claude Code user_id format:
// user_{hash}_account__session_{uuid}
var sessionPattern = regexp.MustCompile(`_session_([a-f0-9-]+)$`)

// SessionAffinitySelector wraps another selector with session-sticky behavior.
// It extracts session ID from multiple sources and maintains session-to-auth
// mappings with automatic failover when the bound auth becomes unavailable.
type SessionAffinitySelector struct {
	mu                  sync.Mutex
	fallback            Selector
	cache               *SessionCache
	sessionIDOnly       bool
	userLevelMatching   bool
	poolAffinity        map[string]bool
	poolSessionIDOnly   map[string]bool
	poolUserLevelMatch  map[string]bool
	assignmentEpoch     uint64
	nextBindingSnapshot time.Time
}

// SessionAffinityConfig configures the session affinity selector.
type SessionAffinityConfig struct {
	Fallback Selector
	TTL      time.Duration
	// SessionIDOnly uses Session_id, then prompt_cache_key.
	SessionIDOnly     bool
	UserLevelMatching bool
	// PoolAffinity and PoolSessionIDOnly allow the management plane to scope
	// stickiness to a credential group without changing legacy global fields.
	PoolAffinity       map[string]bool
	PoolSessionIDOnly  map[string]bool
	PoolUserLevelMatch map[string]bool
}

const taskSessionReuseWindow = 3 * time.Hour

// NewSessionAffinitySelector creates a new session-aware selector.
func NewSessionAffinitySelector(fallback Selector) *SessionAffinitySelector {
	return NewSessionAffinitySelectorWithConfig(SessionAffinityConfig{
		Fallback: fallback,
		TTL:      time.Hour,
	})
}

// NewSessionAffinitySelectorWithConfig creates a selector with custom configuration.
func NewSessionAffinitySelectorWithConfig(cfg SessionAffinityConfig) *SessionAffinitySelector {
	if cfg.Fallback == nil {
		cfg.Fallback = &RoundRobinSelector{}
	}
	if cfg.TTL <= 0 {
		cfg.TTL = time.Hour
	}
	var cache *SessionCache
	if cfg.SessionIDOnly {
		cache = NewSessionCache(taskSessionReuseWindow)
		if cfg.UserLevelMatching {
			cache.setTTL(0)
		}
	} else {
		cache = NewSessionCache(cfg.TTL)
	}
	return &SessionAffinitySelector{
		fallback:           cfg.Fallback,
		cache:              cache,
		sessionIDOnly:      cfg.SessionIDOnly,
		userLevelMatching:  cfg.UserLevelMatching,
		poolAffinity:       cloneBoolMap(cfg.PoolAffinity),
		poolSessionIDOnly:  cloneBoolMap(cfg.PoolSessionIDOnly),
		poolUserLevelMatch: cloneBoolMap(cfg.PoolUserLevelMatch),
	}
}

func cloneBoolMap(values map[string]bool) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	result := make(map[string]bool, len(values))
	for key, value := range values {
		result[normalizeAdmissionPool(key)] = value
	}
	return result
}

func (s *SessionAffinitySelector) setUserLevelMatching(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.userLevelMatching != enabled {
		removed := s.cache.clear()
		log.WithFields(log.Fields{"event": "session_binding_reset", "reason": "user_level_matching_changed", "previous_matching": s.userLevelMatching, "user_level_matching": enabled, "removed_bindings": removed}).Info("session bindings reset")
	}
	s.userLevelMatching = enabled
	if s.sessionIDOnly {
		ttl := taskSessionReuseWindow
		if enabled {
			ttl = 0
		}
		s.cache.setTTL(ttl)
	}
}

func (s *SessionAffinitySelector) setAssignmentEpoch(epoch uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.assignmentEpoch != epoch {
		removed := s.cache.clear()
		log.WithFields(log.Fields{"event": "session_binding_reset", "reason": "assignment_epoch_changed", "previous_epoch": s.assignmentEpoch, "assignment_epoch": epoch, "removed_bindings": removed}).Info("session bindings reset")
		s.assignmentEpoch = epoch
	}
}

// Pick selects an auth with session affinity when possible.
// Priority for session ID extraction:
//  1. metadata.user_id (Claude Code format with _session_{uuid}) - highest priority
//  2. X-Session-ID header
//  3. Session_id header (Codex)
//  4. X-Client-Request-Id header (PI)
//  5. metadata.user_id (non-Claude Code format)
//  6. conversation_id field in request body
//  7. Stable hash from first few messages content (fallback)
//
// Note: The cache key includes provider, session ID, and model to handle cases where
// a session uses multiple models (e.g., gemini-2.5-pro and gemini-3-flash-preview)
// that may be supported by different auth credentials, and to avoid cross-provider conflicts.
func (s *SessionAffinitySelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	// Serialize cache misses with selection so concurrent first requests bind once.
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := selectorLogEntry(ctx)
	pool := normalizeAdmissionPool(credentialGroupFromMetadata(opts.Metadata))
	if enabled, ok := s.poolAffinity[pool]; ok && !enabled {
		return s.fallback.Pick(ctx, provider, model, opts, auths)
	}
	sessionIDOnly := s.sessionIDOnly
	if configured, ok := s.poolSessionIDOnly[pool]; ok {
		sessionIDOnly = configured
	}
	userLevelMatching := s.userLevelMatching
	if configured, ok := s.poolUserLevelMatch[pool]; ok {
		userLevelMatching = configured
	}
	var primaryID, fallbackID string
	if sessionIDOnly {
		primaryID = taskSessionID(opts.Headers, opts.OriginalRequest)
		group := credentialGroupFromMetadata(opts.Metadata)
		filtered := make([]*Auth, 0, len(auths))
		for _, auth := range auths {
			if authMatchesCredentialGroup(auth, group) {
				filtered = append(filtered, auth)
			}
		}
		auths = filtered
	} else {
		primaryID, fallbackID = extractSessionIDs(opts.Headers, opts.OriginalRequest, opts.Metadata)
	}
	if primaryID == "" {
		entry.Debugf("session-affinity: no session ID extracted, falling back to default selector | provider=%s model=%s", provider, model)
		return s.fallback.Pick(ctx, provider, model, opts, auths)
	}

	now := time.Now()
	available, err := getAvailableAuths(auths, provider, model, now)
	if err != nil {
		return nil, err
	}

	cacheKey := provider + "::" + primaryID + "::" + model
	if sessionIDOnly {
		// A model change should keep the same card when it remains eligible.
		cacheKey = taskSessionBindingKey(provider, opts)
	}

	cachedAuthID, cached := s.cache.Get(cacheKey)
	if !sessionIDOnly {
		cachedAuthID, cached = s.cache.GetAndRefresh(cacheKey)
	}
	if cached {
		for _, auth := range available {
			if auth.ID == cachedAuthID {
				if sessionIDOnly {
					s.cache.Set(cacheKey, auth.ID)
				}
				entry.Infof("session-affinity: cache hit | session=%s auth=%s provider=%s model=%s", truncateSessionID(primaryID), auth.ID, provider, model)
				return auth, nil
			}
		}
		// Cached auth not available, reselect via fallback selector for even distribution
		auth, err := s.fallback.Pick(ctx, provider, model, opts, auths)
		if err != nil {
			return nil, err
		}
		replaceBinding := !sessionIDOnly || !userLevelMatching
		if sessionIDOnly && userLevelMatching {
			for _, candidate := range auths {
				if candidate != nil && candidate.ID == cachedAuthID {
					replaceBinding = !taskSessionAuthUsable(candidate, model, "", now)
					break
				}
			}
		}
		if replaceBinding {
			s.cache.Set(cacheKey, auth.ID)
		}
		entry.Infof("session-affinity: cache hit but auth unavailable, reselected | session=%s auth=%s provider=%s model=%s", truncateSessionID(primaryID), auth.ID, provider, model)
		return auth, nil
	}

	if fallbackID != "" && fallbackID != primaryID {
		fallbackKey := provider + "::" + fallbackID + "::" + model
		if cachedAuthID, ok := s.cache.Get(fallbackKey); ok {
			for _, auth := range available {
				if auth.ID == cachedAuthID {
					s.cache.Set(cacheKey, auth.ID)
					entry.Infof("session-affinity: fallback cache hit | session=%s fallback=%s auth=%s provider=%s model=%s", truncateSessionID(primaryID), truncateSessionID(fallbackID), auth.ID, provider, model)
					return auth, nil
				}
			}
		}
	}

	auth, err := s.fallback.Pick(ctx, provider, model, opts, auths)
	if err != nil {
		return nil, err
	}
	s.cache.Set(cacheKey, auth.ID)
	entry.Infof("session-affinity: cache miss, new binding | session=%s auth=%s provider=%s model=%s", truncateSessionID(primaryID), auth.ID, provider, model)
	return auth, nil
}

func selectorLogEntry(ctx context.Context) *log.Entry {
	if ctx == nil {
		return log.NewEntry(log.StandardLogger())
	}
	if reqID := logging.GetRequestID(ctx); reqID != "" {
		return log.WithField("request_id", reqID)
	}
	return log.NewEntry(log.StandardLogger())
}

// truncateSessionID shortens session ID for logging (first 8 chars + "...")
func truncateSessionID(id string) string {
	if len(id) <= 20 {
		return id
	}
	return id[:8] + "..."
}

// Stop releases resources held by the selector.
func (s *SessionAffinitySelector) Stop() {
	if s.cache != nil {
		s.cache.Stop()
	}
}

// InvalidateAuth removes all session bindings for a specific auth.
// Called when an auth becomes rate-limited or unavailable.
func (s *SessionAffinitySelector) InvalidateAuth(authID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache != nil {
		removed := s.cache.InvalidateAuth(authID)
		if removed > 0 {
			log.WithFields(log.Fields{"event": "session_binding_invalidation", "reason": "card_removed_or_unavailable", "card_hash": bindingIdentity(authID), "removed_bindings": removed}).Info("session bindings invalidated")
		}
	}
}

// ClearAuthBindings removes all process-local session bindings for a card and
// returns the number removed. Unlike InvalidateAuth it is also used by the
// operator-facing clear-card operation, so callers can report an exact count.
func (s *SessionAffinitySelector) ClearAuthBindings(authID string) int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache == nil {
		return 0
	}
	return s.cache.InvalidateAuth(authID)
}

func taskSessionID(headers http.Header, payload []byte) string {
	for _, name := range []string{"Session_id", "Session-Id"} {
		for key, values := range headers {
			if !strings.EqualFold(key, name) {
				continue
			}
			for _, value := range values {
				if value = strings.TrimSpace(value); value != "" {
					return value
				}
			}
		}
	}
	return bodyTaskSessionID(payload)
}

// These are stable client conversation identities, unlike a transport request
// ID. Keep task affinity and admission on the same identity when an internal
// relay supplies a fresh X-Client-Request-Id for every tool continuation.
func bodyTaskSessionID(payload []byte) string {
	// Native child turns retain their parent's session/cache ID. Match the
	// desktop resolver's explicit collab_spawn case without inventing a thread
	// from a turn or window ID.
	metadata := gjson.GetBytes(payload, "client_metadata")
	thread := metadata.Get("thread_id")
	parent := metadata.Get("x-codex-parent-thread-id")
	session := metadata.Get("session_id")
	if metadata.Get("x-openai-subagent").String() == "collab_spawn" &&
		thread.Type == gjson.String && parent.Type == gjson.String && session.Type == gjson.String &&
		validRoutingID(thread.String()) && validRoutingID(parent.String()) &&
		thread.String() != parent.String() && session.String() == parent.String() {
		return thread.String()
	}
	for _, path := range []string{"client_metadata.session_id", "client_metadata.thread_id", "prompt_cache_key"} {
		value := gjson.GetBytes(payload, path)
		sid := value.String()
		if path == "prompt_cache_key" {
			sid = strings.TrimSpace(sid) // Preserve the existing task-affinity fallback.
		}
		if value.Type == gjson.String && validRoutingID(sid) {
			return sid
		}
	}
	return ""
}

func taskSessionBindingKey(provider string, opts cliproxyexecutor.Options) string {
	sessionID := taskSessionID(opts.Headers, opts.OriginalRequest)
	if sessionID == "" || pinnedAuthIDFromMetadata(opts.Metadata) != "" {
		return ""
	}
	userID, _ := opts.Metadata[cliproxyexecutor.UserIDMetadataKey].(string)
	key, _ := json.Marshal([]string{provider, credentialGroupFromMetadata(opts.Metadata), strings.TrimSpace(userID), sessionID})
	return fmt.Sprintf("%x", sha256.Sum256(key))
}

// ExtractSessionID extracts session identifier from multiple sources.
// Priority order:
//  1. metadata.user_id (Claude Code format with _session_{uuid}) - highest priority for Claude Code clients
//  2. X-Session-ID header
//  3. Session_id header (Codex)
//  4. Stable Codex client_metadata session/thread or prompt_cache_key
//  5. X-Client-Request-Id header (legacy PI)
//  5. metadata.user_id (non-Claude Code format)
//  6. conversation_id field in request body
//  7. Stable hash from first few messages content (fallback)
func ExtractSessionID(headers http.Header, payload []byte, metadata map[string]any) string {
	primary, _ := extractSessionIDs(headers, payload, metadata)
	return primary
}

// extractSessionIDs returns (primaryID, fallbackID) for session affinity.
// primaryID: full hash including assistant response (stable after first turn)
// fallbackID: short hash without assistant (used to inherit binding from first turn)
func extractSessionIDs(headers http.Header, payload []byte, metadata map[string]any) (string, string) {
	// 1. metadata.user_id with Claude Code session format (highest priority)
	if len(payload) > 0 {
		userID := gjson.GetBytes(payload, "metadata.user_id").String()
		if userID != "" {
			// Old format: user_{hash}_account__session_{uuid}
			if matches := sessionPattern.FindStringSubmatch(userID); len(matches) >= 2 {
				id := "claude:" + matches[1]
				return id, ""
			}
			// New format: JSON object with session_id field
			// e.g. {"device_id":"...","account_uuid":"...","session_id":"uuid"}
			if len(userID) > 0 && userID[0] == '{' {
				if sid := gjson.Get(userID, "session_id").String(); sid != "" {
					return "claude:" + sid, ""
				}
			}
		}
	}

	// 2. X-Session-ID header
	if headers != nil {
		if sid := headers.Get("X-Session-ID"); sid != "" {
			return "header:" + sid, ""
		}
	}

	// 3. Session_id header (Codex)
	if headers != nil {
		if sid := headers.Get("Session-Id"); sid != "" {
			return "codex:" + sid, ""
		}
		if sid := headers.Get("Session_id"); sid != "" {
			return "codex:" + sid, ""
		}
	}

	// 4. Body conversation identity must win over per-request correlation IDs.
	if sid := bodyTaskSessionID(payload); sid != "" {
		return "codex:" + sid, ""
	}

	// 5. X-Client-Request-Id header (legacy PI)
	if headers != nil {
		if rid := headers.Get("X-Client-Request-Id"); rid != "" {
			return "clientreq:" + rid, ""
		}
	}

	if len(payload) == 0 {
		return "", ""
	}

	// 6. metadata.user_id (non-Claude Code format)
	userID := gjson.GetBytes(payload, "metadata.user_id").String()
	if userID != "" {
		return "user:" + userID, ""
	}

	// 7. conversation_id field
	if convID := gjson.GetBytes(payload, "conversation_id").String(); convID != "" {
		return "conv:" + convID, ""
	}

	// 8. Hash-based fallback from message content
	return extractMessageHashIDs(payload)
}

func extractMessageHashIDs(payload []byte) (primaryID, fallbackID string) {
	var systemPrompt, firstUserMsg, firstAssistantMsg string

	// OpenAI/Claude messages format
	messages := gjson.GetBytes(payload, "messages")
	if messages.Exists() && messages.IsArray() {
		messages.ForEach(func(_, msg gjson.Result) bool {
			role := msg.Get("role").String()
			content := extractMessageContent(msg.Get("content"))
			if content == "" {
				return true
			}

			switch role {
			case "system":
				if systemPrompt == "" {
					systemPrompt = truncateString(content, 100)
				}
			case "user":
				if firstUserMsg == "" {
					firstUserMsg = truncateString(content, 100)
				}
			case "assistant":
				if firstAssistantMsg == "" {
					firstAssistantMsg = truncateString(content, 100)
				}
			}

			if systemPrompt != "" && firstUserMsg != "" && firstAssistantMsg != "" {
				return false
			}
			return true
		})
	}

	// Claude API: top-level "system" field (array or string)
	if systemPrompt == "" {
		topSystem := gjson.GetBytes(payload, "system")
		if topSystem.Exists() {
			if topSystem.IsArray() {
				topSystem.ForEach(func(_, part gjson.Result) bool {
					if text := part.Get("text").String(); text != "" && systemPrompt == "" {
						systemPrompt = truncateString(text, 100)
						return false
					}
					return true
				})
			} else if topSystem.Type == gjson.String {
				systemPrompt = truncateString(topSystem.String(), 100)
			}
		}
	}

	// Gemini format
	if systemPrompt == "" && firstUserMsg == "" {
		sysInstr := gjson.GetBytes(payload, "systemInstruction.parts")
		if sysInstr.Exists() && sysInstr.IsArray() {
			sysInstr.ForEach(func(_, part gjson.Result) bool {
				if text := part.Get("text").String(); text != "" && systemPrompt == "" {
					systemPrompt = truncateString(text, 100)
					return false
				}
				return true
			})
		}

		contents := gjson.GetBytes(payload, "contents")
		if contents.Exists() && contents.IsArray() {
			contents.ForEach(func(_, msg gjson.Result) bool {
				role := msg.Get("role").String()
				msg.Get("parts").ForEach(func(_, part gjson.Result) bool {
					text := part.Get("text").String()
					if text == "" {
						return true
					}
					switch role {
					case "user":
						if firstUserMsg == "" {
							firstUserMsg = truncateString(text, 100)
						}
					case "model":
						if firstAssistantMsg == "" {
							firstAssistantMsg = truncateString(text, 100)
						}
					}
					return false
				})
				if firstUserMsg != "" && firstAssistantMsg != "" {
					return false
				}
				return true
			})
		}
	}

	// OpenAI Responses API format (v1/responses)
	if systemPrompt == "" && firstUserMsg == "" {
		if instr := gjson.GetBytes(payload, "instructions").String(); instr != "" {
			systemPrompt = truncateString(instr, 100)
		}

		input := gjson.GetBytes(payload, "input")
		if input.Exists() && input.IsArray() {
			input.ForEach(func(_, item gjson.Result) bool {
				itemType := item.Get("type").String()
				if itemType == "reasoning" {
					return true
				}
				// Skip non-message typed items (function_call, function_call_output, etc.)
				// but allow items with no type that have a role (inline message format).
				if itemType != "" && itemType != "message" {
					return true
				}

				role := item.Get("role").String()
				if itemType == "" && role == "" {
					return true
				}

				// Handle both string content and array content (multimodal).
				content := item.Get("content")
				var text string
				if content.Type == gjson.String {
					text = content.String()
				} else {
					text = extractResponsesAPIContent(content)
				}
				if text == "" {
					return true
				}

				switch role {
				case "developer", "system":
					if systemPrompt == "" {
						systemPrompt = truncateString(text, 100)
					}
				case "user":
					if firstUserMsg == "" {
						firstUserMsg = truncateString(text, 100)
					}
				case "assistant":
					if firstAssistantMsg == "" {
						firstAssistantMsg = truncateString(text, 100)
					}
				}

				if firstUserMsg != "" && firstAssistantMsg != "" {
					return false
				}
				return true
			})
		}
	}

	if systemPrompt == "" && firstUserMsg == "" {
		return "", ""
	}

	shortHash := computeSessionHash(systemPrompt, firstUserMsg, "")
	if firstAssistantMsg == "" {
		return shortHash, ""
	}

	fullHash := computeSessionHash(systemPrompt, firstUserMsg, firstAssistantMsg)
	return fullHash, shortHash
}

func computeSessionHash(systemPrompt, userMsg, assistantMsg string) string {
	h := fnv.New64a()
	if systemPrompt != "" {
		h.Write([]byte("sys:" + systemPrompt + "\n"))
	}
	if userMsg != "" {
		h.Write([]byte("usr:" + userMsg + "\n"))
	}
	if assistantMsg != "" {
		h.Write([]byte("ast:" + assistantMsg + "\n"))
	}
	return fmt.Sprintf("msg:%016x", h.Sum64())
}

func truncateString(s string, maxLen int) string {
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

// extractMessageContent extracts text content from a message content field.
// Handles both string content and array content (multimodal messages).
// For array content, extracts text from all text-type elements.
func extractMessageContent(content gjson.Result) string {
	// String content: "Hello world"
	if content.Type == gjson.String {
		return content.String()
	}

	// Array content: [{"type":"text","text":"Hello"},{"type":"image",...}]
	if content.IsArray() {
		var texts []string
		content.ForEach(func(_, part gjson.Result) bool {
			// Handle Claude format: {"type":"text","text":"content"}
			if part.Get("type").String() == "text" {
				if text := part.Get("text").String(); text != "" {
					texts = append(texts, text)
				}
			}
			// Handle OpenAI format: {"type":"text","text":"content"}
			// Same structure as Claude, already handled above
			return true
		})
		if len(texts) > 0 {
			return strings.Join(texts, " ")
		}
	}

	return ""
}

func extractResponsesAPIContent(content gjson.Result) string {
	if !content.IsArray() {
		return ""
	}
	var texts []string
	content.ForEach(func(_, part gjson.Result) bool {
		partType := part.Get("type").String()
		if partType == "input_text" || partType == "output_text" || partType == "text" {
			if text := part.Get("text").String(); text != "" {
				texts = append(texts, text)
			}
		}
		return true
	})
	if len(texts) > 0 {
		return strings.Join(texts, " ")
	}
	return ""
}

// extractSessionID is kept for backward compatibility.
// Deprecated: Use ExtractSessionID instead.
func extractSessionID(payload []byte) string {
	return ExtractSessionID(nil, payload, nil)
}
