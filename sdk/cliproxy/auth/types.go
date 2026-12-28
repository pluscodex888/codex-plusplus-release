package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	baseauth "github.com/router-for-me/CLIProxyAPI/v7/internal/auth"
	log "github.com/sirupsen/logrus"
)

// PostAuthHook defines a function that is called after an Auth record is created
// but before it is persisted to storage. This allows for modification of the
// Auth record (e.g., injecting metadata) based on external context.
type PostAuthHook func(context.Context, *Auth) error

// RequestInfo holds information extracted from the HTTP request.
// It is injected into the context passed to PostAuthHook.
type RequestInfo struct {
	Query   url.Values
	Headers http.Header
}

type requestInfoKey struct{}

// WithRequestInfo returns a new context with the given RequestInfo attached.
func WithRequestInfo(ctx context.Context, info *RequestInfo) context.Context {
	return context.WithValue(ctx, requestInfoKey{}, info)
}

// GetRequestInfo retrieves the RequestInfo from the context, if present.
func GetRequestInfo(ctx context.Context) *RequestInfo {
	if val, ok := ctx.Value(requestInfoKey{}).(*RequestInfo); ok {
		return val
	}
	return nil
}

// Auth encapsulates the runtime state and metadata associated with a single credential.
type Auth struct {
	admissionRef *admissionReference
	// A terminal refresh rejection belongs to the credential that was refreshed,
	// not the latest model request. Keep it independent from LastError.
	refreshFailure                 *Error
	refreshFailureCredentialSHA256 string
	// Explicit access-token expiry is tied to the selected execution snapshot.
	expiredAccessCredentialSHA256 string
	// ID uniquely identifies the auth record across restarts.
	ID string `json:"id"`
	// Index is a stable runtime identifier derived from auth metadata (not persisted).
	Index string `json:"-"`
	// Provider is the upstream provider key (e.g. "gemini", "claude").
	Provider string `json:"provider"`
	// Prefix optionally namespaces models for routing (e.g., "teamA/gemini-3-pro-preview").
	Prefix string `json:"prefix,omitempty"`
	// FileName stores the relative or absolute path of the backing auth file.
	FileName string `json:"-"`
	// Storage holds the token persistence implementation used during login flows.
	Storage baseauth.TokenStorage `json:"-"`
	// Label is an optional human readable label for logging.
	Label string `json:"label,omitempty"`
	// Status is the lifecycle status managed by the AuthManager.
	Status Status `json:"status"`
	// StatusMessage holds a short description for the current status.
	StatusMessage string `json:"status_message,omitempty"`
	// Disabled indicates the auth is intentionally disabled by operator.
	Disabled bool `json:"disabled"`
	// Unavailable flags transient provider unavailability (e.g. quota exceeded).
	Unavailable bool `json:"unavailable"`
	// ProxyURL overrides the global proxy setting for this auth if provided.
	ProxyURL string `json:"proxy_url,omitempty"`
	// Attributes stores provider specific metadata needed by executors (immutable configuration).
	Attributes map[string]string `json:"attributes,omitempty"`
	// Metadata stores runtime mutable provider state (e.g. tokens, cookies).
	Metadata map[string]any `json:"metadata,omitempty"`
	// Quota captures recent quota information for load balancers.
	Quota QuotaState `json:"quota"`
	// LastError stores the last failure encountered while executing or refreshing.
	LastError *Error `json:"last_error,omitempty"`
	// CreatedAt is the creation timestamp in UTC.
	CreatedAt time.Time `json:"created_at"`
	// UpdatedAt is the last modification timestamp in UTC.
	UpdatedAt time.Time `json:"updated_at"`
	// LastRefreshedAt records the last successful refresh time in UTC.
	LastRefreshedAt time.Time `json:"last_refreshed_at"`
	// NextRefreshAfter is the earliest time a refresh should retrigger.
	NextRefreshAfter time.Time `json:"next_refresh_after"`
	// NextRetryAfter is the earliest time a retry should retrigger.
	NextRetryAfter time.Time `json:"next_retry_after"`
	// ModelStates tracks per-model runtime availability data.
	ModelStates map[string]*ModelState `json:"model_states,omitempty"`

	// Runtime carries non-serialisable data used during execution (in-memory only).
	Runtime any `json:"-"`

	Success int64 `json:"-"`
	Failed  int64 `json:"-"`
	// ModelConcurrencyLimitCount tracks provider responses that report the
	// selected model is at capacity. It is recorded in addition to the generic
	// failure total so operators can distinguish model-wide concurrency pressure
	// from credential health problems.
	ModelConcurrencyLimitCount int64 `json:"-"`

	SchedulerConsecutive429       int64 `json:"-"`
	SchedulerConsecutiveTimeout   int64 `json:"-"`
	SchedulerConsecutiveTransient int64 `json:"-"`
	// SchedulerConsecutiveFailure is the single source of truth for the
	// operator-visible Codex/Pro20 and xAI health score. Every credential-level
	// request failure costs five points; one successful request restores the score
	// to 100. It is exposed to the management panel as
	// "scheduler_consecutive_failure" (a plain counter, no credential material).
	SchedulerConsecutiveFailure int64 `json:"scheduler_consecutive_failure"`
	SchedulerConsecutiveSuccess int64 `json:"-"`
	SchedulerAvgLatencyMS       int64 `json:"-"`
	// SchedulerHealthCooldownUntil marks an explicit score-based stop. No
	// quota/model/runtime cooldown may remove an enabled credential from the
	// scheduler. The score stop is runtime-only and automatically recovers.
	SchedulerHealthCooldownUntil time.Time `json:"-"`
	// SchedulerHealthCooldownSuppressed records that this credential reached the
	// score stop threshold while the provider pool's cooling budget refused to
	// arm the cooldown. The credential keeps serving — arming is unchanged — but
	// the scheduler-visible state must not claim it is schedulable/ready while
	// its score still demands a stop.
	SchedulerHealthCooldownSuppressed bool `json:"-"`
	// SchedulerLastStop* retain the latest stop evidence for the management
	// surface. The same record is mirrored into Metadata so it survives a
	// manager restart without becoming part of the provider token payload.
	SchedulerLastStopAt         time.Time `json:"-"`
	SchedulerLastStopSource     string    `json:"-"`
	SchedulerLastStopReason     string    `json:"-"`
	SchedulerLastStopUntilAt    time.Time `json:"-"`
	SchedulerLastStopRequestID  string    `json:"-"`
	SchedulerLastStopModel      string    `json:"-"`
	SchedulerLastStopRaw        string    `json:"-"`
	SchedulerLastStopCode       string    `json:"-"`
	SchedulerLastStopHTTPStatus int       `json:"-"`
	// RateLimit429HourBucket and RateLimit429CurrentHourCount are observational
	// counters. Unlike the consecutive health counters, a successful request
	// must not clear them; the bucket rotates only at a natural hour boundary.
	RateLimit429HourBucket       int64 `json:"-"`
	RateLimit429CurrentHourCount int64 `json:"-"`

	recentRequests       recentRequestRing                                         `json:"-"`
	recentMinuteRequests [recentMinuteRequestBucketCount]recentMinuteRequestBucket `json:"-"`
	recentFailureDetails []RecentFailureDetail                                     `json:"-"`
	indexAssigned        bool                                                      `json:"-"`
	schedulerLease       bool                                                      `json:"-"`
}

// SchedulerStopEvidence is the durable explanation for the latest scheduler
// stop. Raw is copied only from the triggering upstream error; an unrelated
// Auth.LastError is never substituted.
type SchedulerStopEvidence struct {
	At         time.Time `json:"at,omitempty"`
	Source     string    `json:"source,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Until      time.Time `json:"until,omitempty"`
	RequestID  string    `json:"request_id,omitempty"`
	Model      string    `json:"model,omitempty"`
	Code       string    `json:"code,omitempty"`
	HTTPStatus int       `json:"http_status,omitempty"`
	Raw        string    `json:"raw,omitempty"`
}

const metadataSchedulerLastStop = "__cliproxy_scheduler_last_stop"

// SchedulerLastStopEvidence returns the latest stop evidence captured in the
// runtime fields. It intentionally does not inspect LastError.
func (a *Auth) SchedulerLastStopEvidence() (SchedulerStopEvidence, bool) {
	if a == nil || a.SchedulerLastStopAt.IsZero() {
		return SchedulerStopEvidence{}, false
	}
	return SchedulerStopEvidence{
		At: a.SchedulerLastStopAt, Source: a.SchedulerLastStopSource,
		Reason: a.SchedulerLastStopReason, Until: a.SchedulerLastStopUntilAt,
		RequestID: a.SchedulerLastStopRequestID, Model: a.SchedulerLastStopModel,
		Code: a.SchedulerLastStopCode, HTTPStatus: a.SchedulerLastStopHTTPStatus,
		Raw: a.SchedulerLastStopRaw,
	}, true
}

// SetSchedulerLastStopEvidence updates the runtime snapshot. PersistScheduler
// LastStopEvidence must be called (normally by Manager.persist) to mirror it
// into auth metadata.
func (a *Auth) SetSchedulerLastStopEvidence(evidence SchedulerStopEvidence) {
	if a == nil {
		return
	}
	a.SchedulerLastStopAt = evidence.At
	a.SchedulerLastStopSource = strings.TrimSpace(evidence.Source)
	a.SchedulerLastStopReason = strings.TrimSpace(evidence.Reason)
	a.SchedulerLastStopUntilAt = evidence.Until
	a.SchedulerLastStopRequestID = strings.TrimSpace(evidence.RequestID)
	a.SchedulerLastStopModel = strings.TrimSpace(evidence.Model)
	a.SchedulerLastStopRaw = evidence.Raw
	a.SchedulerLastStopCode = strings.TrimSpace(evidence.Code)
	a.SchedulerLastStopHTTPStatus = evidence.HTTPStatus
}

// RestoreSchedulerLastStopEvidence hydrates runtime stop evidence from the
// metadata persisted by an earlier manager instance.
func (a *Auth) RestoreSchedulerLastStopEvidence() bool {
	if a == nil || a.Metadata == nil {
		return false
	}
	raw, ok := a.Metadata[metadataSchedulerLastStop]
	if !ok {
		return false
	}
	encoded, errMarshal := json.Marshal(raw)
	if errMarshal != nil {
		return false
	}
	var evidence SchedulerStopEvidence
	if errUnmarshal := json.Unmarshal(encoded, &evidence); errUnmarshal != nil || evidence.At.IsZero() {
		return false
	}
	a.SetSchedulerLastStopEvidence(evidence)
	return true
}

// PersistSchedulerLastStopEvidence mirrors the runtime snapshot into the
// metadata map consumed by all auth stores. Empty evidence is not written.
func (a *Auth) PersistSchedulerLastStopEvidence() {
	if a == nil || a.Metadata == nil || a.SchedulerLastStopAt.IsZero() {
		return
	}
	evidence, ok := a.SchedulerLastStopEvidence()
	if !ok {
		return
	}
	a.Metadata[metadataSchedulerLastStop] = evidence
}

const (
	AttributeAuthIndexSeed      = "auth_index_seed"
	AttributePluginVirtual      = "plugin_virtual"
	AttributeVirtualSource      = "virtual_source"
	AttributeVirtualOrdinal     = "virtual_ordinal"
	AttributePriority           = "priority"
	AttributeWeight             = "weight"
	AttributeCredentialGroup    = "credential_group"
	AttributeRoutingChannel     = "routing_channel"
	AttributeSchedulingLevel    = "scheduling_level"
	AttributeSchedulingLock     = "scheduling_lock"
	AttributePriorityUserEmails = "priority_user_emails"
	pluginVirtualAttrEnabled    = "true"
)

// ApplySchedulingAttributesFromMetadata copies persisted scheduler settings into runtime attributes.
func ApplySchedulingAttributesFromMetadata(auth *Auth) {
	if auth == nil {
		return
	}
	if auth.Attributes == nil {
		auth.Attributes = make(map[string]string)
	}
	applySchedulingIntAttribute(auth, AttributePriority, false)
	applySchedulingIntAttribute(auth, AttributeWeight, true)
	applySchedulingStringAttribute(auth, AttributeCredentialGroup)
	applySchedulingStringAttribute(auth, AttributeRoutingChannel)
	applySchedulingStringAttribute(auth, AttributeSchedulingLevel)
	applySchedulingBoolAttribute(auth, AttributeSchedulingLock)
	applyPriorityUserEmailsAttribute(auth)
}

// SchedulingLocked reports whether an operator has fenced this card from
// ordinary scheduling. A priority user or an existing pinned session can still
// enter through admissionCandidateAllowed.
func SchedulingLocked(auth *Auth) bool {
	if auth == nil {
		return false
	}
	if EvaluationEnabled(auth) {
		return true
	}
	if raw, ok := auth.Metadata[AttributeSchedulingLock]; ok {
		switch value := raw.(type) {
		case bool:
			return value
		case string:
			return strings.EqualFold(strings.TrimSpace(value), "true") || strings.TrimSpace(value) == "1"
		}
	}
	return strings.EqualFold(strings.TrimSpace(auth.Attributes[AttributeSchedulingLock]), "true") ||
		strings.TrimSpace(auth.Attributes[AttributeSchedulingLock]) == "1"
}

// NormalizePriorityUserEmails accepts the JSON forms produced by the
// management API and returns stable, lower-case registered email identities.
func NormalizePriorityUserEmails(raw any) []string {
	var values []string
	switch value := raw.(type) {
	case string:
		values = strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == ';' })
	case []string:
		values = append(values, value...)
	case []any:
		for _, item := range value {
			if text, ok := item.(string); ok {
				values = append(values, text)
			}
		}
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" || !strings.Contains(value, "@") {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func PriorityUserEmailsForAuth(auth *Auth) []string {
	if auth == nil {
		return nil
	}
	if raw, ok := auth.Metadata[AttributePriorityUserEmails]; ok {
		return NormalizePriorityUserEmails(raw)
	}
	return NormalizePriorityUserEmails(auth.Attributes[AttributePriorityUserEmails])
}

func PriorityUserEmailMatches(auth *Auth, email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return false
	}
	for _, candidate := range PriorityUserEmailsForAuth(auth) {
		if candidate == email {
			return true
		}
	}
	return false
}

func applySchedulingBoolAttribute(auth *Auth, key string) {
	if auth == nil {
		return
	}
	enabled := SchedulingLocked(auth)
	if enabled {
		auth.Attributes[key] = "true"
	} else {
		delete(auth.Attributes, key)
	}
}

func applyPriorityUserEmailsAttribute(auth *Auth) {
	if auth == nil {
		return
	}
	values := PriorityUserEmailsForAuth(auth)
	if len(values) == 0 {
		delete(auth.Attributes, AttributePriorityUserEmails)
		return
	}
	auth.Attributes[AttributePriorityUserEmails] = strings.Join(values, ",")
}

// RoutingChannelForAuth returns the operator override or the default channel
// derived from the Codex subscription type.
var unknownRoutingTypes sync.Map

func RoutingChannelForAuth(auth *Auth) string {
	if auth == nil {
		return "short"
	}
	// Timed requests use their dedicated selector and never consult this channel.
	// Shared cards offer ordinary paid capacity regardless of their original plan;
	// keep the stored operator classification intact for when sharing is disabled.
	if TimedPoolMember(auth) && TimedPoolShareOrdinary(auth) {
		return "short"
	}
	for _, key := range []string{AttributeSchedulingLevel, AttributeRoutingChannel} {
		channel := strings.ToLower(strings.TrimSpace(auth.Attributes[key]))
		if channel == "" {
			channel, _ = auth.Metadata[key].(string)
			channel = strings.ToLower(strings.TrimSpace(channel))
		}
		if channel == "vip2" || channel == "vip1" || channel == "short" {
			return channel
		}
	}
	plan := strings.ToLower(strings.TrimSpace(auth.Attributes["plan_type"]))
	if plan == "" {
		plan, _ = auth.Metadata["plan_type"].(string)
		plan = strings.ToLower(strings.TrimSpace(plan))
	}
	if plan == "pro" || plan == "pro20x" {
		return "vip2"
	}
	if plan == "plus" && strings.EqualFold(auth.Provider, "codex") {
		return "vip1"
	}
	if _, loaded := unknownRoutingTypes.LoadOrStore(auth.ID, true); !loaded {
		log.WithFields(log.Fields{"card_hash": bindingIdentity(auth.ID), "provider": auth.Provider}).Info("unknown_card_type_fallback")
	}
	return "short"
}

func applySchedulingStringAttribute(auth *Auth, key string) {
	raw, ok := auth.Metadata[key]
	if !ok {
		delete(auth.Attributes, key)
		return
	}
	value, ok := raw.(string)
	value = strings.ToLower(strings.TrimSpace(value))
	if !ok || value == "" {
		delete(auth.Attributes, key)
		return
	}
	auth.Attributes[key] = value
}

func applySchedulingIntAttribute(auth *Auth, key string, positiveOnly bool) {
	raw, ok := auth.Metadata[key]
	if !ok {
		delete(auth.Attributes, key)
		return
	}
	value, ok := metadataInt(raw)
	if !ok || value == 0 || positiveOnly && value < 0 {
		delete(auth.Attributes, key)
		return
	}
	auth.Attributes[key] = strconv.Itoa(value)
}

func metadataInt(raw any) (int, bool) {
	switch value := raw.(type) {
	case int:
		return value, true
	case int64:
		return int(value), true
	case float64:
		return int(value), value == float64(int(value))
	case json.Number:
		parsed, err := value.Int64()
		return int(parsed), err == nil
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		return parsed, err == nil
	default:
		return 0, false
	}
}

// MarkPluginVirtualAuth marks an auth that was expanded from a plugin-owned source file.
func MarkPluginVirtualAuth(auth *Auth, sourcePath string, ordinal int) {
	if auth == nil {
		return
	}
	if auth.Attributes == nil {
		auth.Attributes = make(map[string]string)
	}
	auth.Attributes[AttributePluginVirtual] = pluginVirtualAttrEnabled
	auth.Attributes[AttributeVirtualOrdinal] = strconv.Itoa(ordinal)
	sourcePath = strings.TrimSpace(sourcePath)
	if sourcePath != "" {
		auth.Attributes[AttributeVirtualSource] = sourcePath
	}
	seedID := strings.TrimSpace(auth.ID)
	if seedID == "" {
		seedID = strings.TrimSpace(auth.FileName)
	}
	if seedID == "" {
		seedID = strconv.Itoa(ordinal)
	}
	auth.Attributes[AttributeAuthIndexSeed] = strings.Join([]string{
		strings.ToLower(strings.TrimSpace(auth.Provider)),
		sourcePath,
		seedID,
		strconv.Itoa(ordinal),
	}, "|")
}

// IsPluginVirtualAuth reports whether an auth was expanded from a plugin-owned source file.
func IsPluginVirtualAuth(auth *Auth) bool {
	if auth == nil || len(auth.Attributes) == 0 {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(auth.Attributes[AttributePluginVirtual]), pluginVirtualAttrEnabled)
}

const (
	recentRequestBucketSeconds     int64 = 10 * 60
	recentRequestBucketCount             = 20
	recentMinuteRequestBucketCount       = 600
)

type recentRequestBucket struct {
	bucketID                   int64
	success                    int64
	failed                     int64
	modelConcurrencyLimitCount int64
	rateLimit429Count          int64
}

type recentRequestRing struct {
	buckets [recentRequestBucketCount]recentRequestBucket
}

type recentMinuteRequestBucket struct {
	second  int64
	success int64
	failed  int64
}

// RecentFailureDetail is a bounded, management-only snapshot of an upstream
// failure. It complements the aggregate recent_requests counters so operators
// can identify the actual code and returned error without enabling full request
// logging. The raw response is capped and redacted before it leaves the
// process.
type RecentFailureDetail struct {
	TimestampMS int64  `json:"timestamp_ms"`
	RequestID   string `json:"request_id,omitempty"`
	Model       string `json:"model,omitempty"`
	Code        string `json:"code,omitempty"`
	RawResponse string `json:"raw_response,omitempty"`
	HTTPStatus  int    `json:"http_status,omitempty"`
	Retryable   bool   `json:"retryable,omitempty"`
}

const (
	maxRecentFailureDetails = 200
	maxRecentFailureRawSize = 4096
)

var recentFailureSecretPattern = regexp.MustCompile(`(?i)((?:"?(?:authorization|api[-_ ]?key|access[_-]?token|refresh[_-]?token)"?\s*[:=]\s*"?|bearer\s+)(?:bearer\s+)?)[A-Za-z0-9._~+/=-]+`)
var recentFailureTokenPattern = regexp.MustCompile(`(?i)\b(?:sk|AIza)[A-Za-z0-9._~+/=-]{8,}`)

func sanitizeRecentFailureRaw(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = recentFailureSecretPattern.ReplaceAllString(raw, `${1}[redacted]`)
	raw = recentFailureTokenPattern.ReplaceAllString(raw, `[redacted]`)
	if len(raw) <= maxRecentFailureRawSize {
		return raw
	}
	runes := []rune(raw)
	limit := maxRecentFailureRawSize / 2
	if limit > len(runes) {
		limit = len(runes)
	}
	return string(runes[:limit]) + "…[truncated]"
}

func (a *Auth) recordRecentFailureDetail(now time.Time, result Result, requestID string) {
	if a == nil || result.Success || now.IsZero() {
		return
	}
	detail := RecentFailureDetail{
		TimestampMS: now.UnixMilli(),
		RequestID:   strings.TrimSpace(requestID),
		Model:       strings.TrimSpace(result.Model),
		HTTPStatus:  500,
	}
	if result.Error != nil {
		detail.Code = strings.TrimSpace(result.Error.Code)
		detail.RawResponse = sanitizeRecentFailureRaw(result.Error.Message)
		detail.HTTPStatus = result.Error.HTTPStatus
		detail.Retryable = result.Error.Retryable
	}
	if detail.RawResponse == "" {
		detail.RawResponse = "request failed"
	}
	if detail.HTTPStatus <= 0 {
		detail.HTTPStatus = 500
	}
	a.recentFailureDetails = append(a.recentFailureDetails, detail)
	if excess := len(a.recentFailureDetails) - maxRecentFailureDetails; excess > 0 {
		copy(a.recentFailureDetails, a.recentFailureDetails[excess:])
		a.recentFailureDetails = a.recentFailureDetails[:maxRecentFailureDetails]
	}
}

// RecentFailureDetails returns a copy, optionally restricted to a time range.
func (a *Auth) RecentFailureDetails(from, to time.Time) []RecentFailureDetail {
	if a == nil {
		return nil
	}
	items := make([]RecentFailureDetail, 0, len(a.recentFailureDetails))
	for _, detail := range a.recentFailureDetails {
		when := time.UnixMilli(detail.TimestampMS)
		if !from.IsZero() && when.Before(from) {
			continue
		}
		if !to.IsZero() && when.After(to) {
			continue
		}
		items = append(items, detail)
	}
	return items
}

// LastErrorSnapshot returns a bounded, redacted management snapshot for the
// current credential error. It is a compatibility fallback for failures that
// happened before the in-memory failure ring was introduced or after a
// process restart; it must not be used as a request history replacement.
func (a *Auth) LastErrorSnapshot(at time.Time) (RecentFailureDetail, bool) {
	if a == nil || a.LastError == nil || at.IsZero() {
		return RecentFailureDetail{}, false
	}
	detail := RecentFailureDetail{
		TimestampMS: at.UnixMilli(),
		Code:        strings.TrimSpace(a.LastError.Code),
		RawResponse: sanitizeRecentFailureRaw(a.LastError.Message),
		HTTPStatus:  a.LastError.HTTPStatus,
		Retryable:   a.LastError.Retryable,
	}
	if detail.RawResponse == "" {
		detail.RawResponse = "request failed"
	}
	if detail.HTTPStatus <= 0 {
		detail.HTTPStatus = 500
	}
	return detail, true
}

type RecentRequestBucket struct {
	Time                       string `json:"time"`
	Success                    int64  `json:"success"`
	Failed                     int64  `json:"failed"`
	ModelConcurrencyLimitCount int64  `json:"model_concurrency_limit_count"`
	RateLimit429Count          int64  `json:"rate_limit_429_count"`
}

// QuotaState contains limiter tracking data for a credential.
type QuotaState struct {
	// Exceeded indicates the credential recently hit a quota error.
	Exceeded bool `json:"exceeded"`
	// Reason provides an optional provider specific human readable description.
	Reason string `json:"reason,omitempty"`
	// NextRecoverAt is when the credential may become available again.
	NextRecoverAt time.Time `json:"next_recover_at"`
	// BackoffLevel stores the progressive cooldown exponent used for rate limits.
	BackoffLevel int `json:"backoff_level,omitempty"`
}

// ModelState captures the execution state for a specific model under an auth entry.
type ModelState struct {
	// Status reflects the lifecycle status for this model.
	Status Status `json:"status"`
	// StatusMessage provides an optional short description of the status.
	StatusMessage string `json:"status_message,omitempty"`
	// Unavailable mirrors whether the model is temporarily blocked for retries.
	Unavailable bool `json:"unavailable"`
	// NextRetryAfter defines the per-model retry time.
	NextRetryAfter time.Time `json:"next_retry_after"`
	// LastError records the latest error observed for this model.
	LastError *Error `json:"last_error,omitempty"`
	// Quota retains quota information if this model hit rate limits.
	Quota QuotaState `json:"quota"`
	// UpdatedAt tracks the last update timestamp for this model state.
	UpdatedAt time.Time `json:"updated_at"`
	// TransientFailureStartedAt tracks when the current uninterrupted transient
	// failure streak began.
	TransientFailureStartedAt time.Time `json:"transient_failure_started_at,omitempty"`
	// ConsecutiveTransientFailures counts uninterrupted transient failures.
	ConsecutiveTransientFailures int64 `json:"consecutive_transient_failures,omitempty"`
}

func recentRequestBucketID(now time.Time) int64 {
	if now.IsZero() {
		return 0
	}
	return now.Unix() / recentRequestBucketSeconds
}

func recentRequestBucketIndex(bucketID int64) int {
	mod := bucketID % int64(recentRequestBucketCount)
	if mod < 0 {
		mod += int64(recentRequestBucketCount)
	}
	return int(mod)
}

func formatRecentRequestBucketLabel(bucketID int64) string {
	start := time.Unix(bucketID*recentRequestBucketSeconds, 0).In(time.Local)
	end := start.Add(time.Duration(recentRequestBucketSeconds) * time.Second)
	return start.Format("15:04") + "-" + end.Format("15:04")
}

func (a *Auth) recordRecentRequest(now time.Time, success bool) {
	if a == nil {
		return
	}
	bucketID := recentRequestBucketID(now)
	idx := recentRequestBucketIndex(bucketID)
	bucket := &a.recentRequests.buckets[idx]
	if bucket.bucketID != bucketID {
		bucket.bucketID = bucketID
		bucket.success = 0
		bucket.failed = 0
		bucket.modelConcurrencyLimitCount = 0
		bucket.rateLimit429Count = 0
	}
	if success {
		bucket.success++
	} else {
		bucket.failed++
	}
	second := now.Unix()
	idxMinute := int(second % recentMinuteRequestBucketCount)
	if idxMinute < 0 {
		idxMinute += recentMinuteRequestBucketCount
	}
	minute := &a.recentMinuteRequests[idxMinute]
	if minute.second != second {
		minute.second = second
		minute.success = 0
		minute.failed = 0
	}
	if success {
		minute.success++
	} else {
		minute.failed++
	}
}

// RecentRequestsLastMinute returns request outcomes recorded in the trailing
// 60 seconds. It is intentionally derived from second buckets so callers can
// expose a short-window quality signal without treating the 10-minute usage
// snapshot as a one-minute metric.
func (a *Auth) RecentRequestsLastMinute(now time.Time) (int64, int64) {
	if a == nil || now.IsZero() {
		return 0, 0
	}
	cutoff := now.Unix() - 59
	var success, failed int64
	for _, bucket := range a.recentMinuteRequests {
		if bucket.second >= cutoff && bucket.second <= now.Unix() {
			success += bucket.success
			failed += bucket.failed
		}
	}
	return success, failed
}

// RecentRequestsLastTenMinutes returns outcomes in the trailing ten minutes
// from the second-resolution request ring.
func (a *Auth) RecentRequestsLastTenMinutes(now time.Time) (int64, int64) {
	if a == nil || now.IsZero() {
		return 0, 0
	}
	cutoff := now.Unix() - 599
	var success, failed int64
	for _, bucket := range a.recentMinuteRequests {
		if bucket.second >= cutoff && bucket.second <= now.Unix() {
			success += bucket.success
			failed += bucket.failed
		}
	}
	return success, failed
}

func (a *Auth) recordRecentModelConcurrencyLimit(now time.Time) {
	if a == nil {
		return
	}
	bucketID := recentRequestBucketID(now)
	idx := recentRequestBucketIndex(bucketID)
	bucket := &a.recentRequests.buckets[idx]
	if bucket.bucketID != bucketID {
		bucket.bucketID = bucketID
		bucket.success = 0
		bucket.failed = 0
		bucket.modelConcurrencyLimitCount = 0
		bucket.rateLimit429Count = 0
	}
	bucket.modelConcurrencyLimitCount++
}

func (a *Auth) recordRecentRateLimit429(now time.Time) {
	if a == nil {
		return
	}
	bucketID := recentRequestBucketID(now)
	idx := recentRequestBucketIndex(bucketID)
	bucket := &a.recentRequests.buckets[idx]
	if bucket.bucketID != bucketID {
		bucket.bucketID = bucketID
		bucket.success = 0
		bucket.failed = 0
		bucket.modelConcurrencyLimitCount = 0
		bucket.rateLimit429Count = 0
	}
	bucket.rateLimit429Count++

	hourBucket := now.Unix() / int64(time.Hour/time.Second)
	if a.RateLimit429HourBucket != hourBucket {
		a.RateLimit429HourBucket = hourBucket
		a.RateLimit429CurrentHourCount = 0
	}
	a.RateLimit429CurrentHourCount++
}

// CurrentHourRateLimit429 returns the natural-hour total without mutating the
// auth. A stale bucket is exposed as zero until the next 429 rotates it.
func (a *Auth) CurrentHourRateLimit429(now time.Time) int64 {
	if a == nil || now.IsZero() {
		return 0
	}
	if a.RateLimit429HourBucket != now.Unix()/int64(time.Hour/time.Second) {
		return 0
	}
	return a.RateLimit429CurrentHourCount
}

func (a *Auth) RecentRequestsSnapshot(now time.Time) []RecentRequestBucket {
	out := make([]RecentRequestBucket, 0, recentRequestBucketCount)
	if a == nil {
		return out
	}

	currentBucketID := recentRequestBucketID(now)
	for i := recentRequestBucketCount - 1; i >= 0; i-- {
		bucketID := currentBucketID - int64(i)
		idx := recentRequestBucketIndex(bucketID)
		bucket := a.recentRequests.buckets[idx]
		entry := RecentRequestBucket{
			Time: formatRecentRequestBucketLabel(bucketID),
		}
		if bucket.bucketID == bucketID {
			entry.Success = bucket.success
			entry.Failed = bucket.failed
			entry.ModelConcurrencyLimitCount = bucket.modelConcurrencyLimitCount
			entry.RateLimit429Count = bucket.rateLimit429Count
		}
		out = append(out, entry)
	}

	return out
}

// Clone shallow copies the Auth structure, duplicating maps to avoid accidental mutation.
func (a *Auth) Clone() *Auth {
	if a == nil {
		return nil
	}
	copyAuth := *a
	copyAuth.refreshFailure = cloneError(a.refreshFailure)
	if len(a.Attributes) > 0 {
		copyAuth.Attributes = make(map[string]string, len(a.Attributes))
		for key, value := range a.Attributes {
			copyAuth.Attributes[key] = value
		}
	}
	if len(a.Metadata) > 0 {
		copyAuth.Metadata = make(map[string]any, len(a.Metadata))
		for key, value := range a.Metadata {
			copyAuth.Metadata[key] = value
		}
	}
	if len(a.ModelStates) > 0 {
		copyAuth.ModelStates = make(map[string]*ModelState, len(a.ModelStates))
		for key, state := range a.ModelStates {
			copyAuth.ModelStates[key] = state.Clone()
		}
	}
	if len(a.recentFailureDetails) > 0 {
		copyAuth.recentFailureDetails = append([]RecentFailureDetail(nil), a.recentFailureDetails...)
	}
	copyAuth.Runtime = a.Runtime
	return &copyAuth
}

// authRefreshCredentialDigest binds an in-flight refresh to token material.
// Scheduling flags, expiry observations and display metadata are deliberately
// excluded: changing them is neither reauthorization nor a token replacement.
func authRefreshCredentialDigest(a *Auth) string {
	if a == nil {
		return ""
	}
	values := []string{a.ID, a.Provider, a.AuthKind()}
	keys := []string{"refresh_token", "access_token", "id_token", "api_key", "token"}
	for _, key := range keys {
		value, _ := a.Metadata[key].(string)
		values = append(values, key, value)
	}
	for _, nestedKey := range []string{"token", "Token"} {
		for _, key := range keys {
			var value string
			switch nested := a.Metadata[nestedKey].(type) {
			case map[string]any:
				value, _ = nested[key].(string)
			case map[string]string:
				value = nested[key]
			}
			values = append(values, nestedKey, key, value)
		}
	}
	raw, _ := json.Marshal(values) // A string slice cannot fail JSON encoding.
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func stableAuthIndex(seed string) string {
	seed = strings.TrimSpace(seed)
	if seed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:8])
}

func (a *Auth) indexSeed() string {
	if a == nil {
		return ""
	}

	if a.Attributes != nil {
		if seed := strings.TrimSpace(a.Attributes[AttributeAuthIndexSeed]); seed != "" {
			return AttributeAuthIndexSeed + ":" + seed
		}
	}

	provider := strings.ToLower(strings.TrimSpace(a.Provider))
	compatName := ""
	baseURL := ""
	apiKey := ""
	filePath := ""
	if a.Attributes != nil {
		compatName = strings.TrimSpace(a.Attributes["compat_name"])
		baseURL = strings.TrimSpace(a.Attributes["base_url"])
		apiKey = strings.TrimSpace(a.Attributes["api_key"])
		filePath = strings.TrimSpace(a.Attributes["path"])
		if filePath == "" {
			filePath = strings.TrimSpace(a.Attributes["source"])
		}
	}

	if filePath == "" {
		filePath = strings.TrimSpace(a.FileName)
	}
	if filePath == "" {
		filePath = strings.TrimSpace(a.ID)
	}

	if filePath != "" && strings.HasSuffix(strings.ToLower(filePath), ".json") {
		abs, errAbs := filepath.Abs(filePath)
		if errAbs == nil && strings.TrimSpace(abs) != "" {
			filePath = abs
		}
		filePath = filepath.Clean(filePath)

		authType := ""
		if a.Metadata != nil {
			if rawType, ok := a.Metadata["type"].(string); ok {
				authType = strings.TrimSpace(rawType)
			}
		}
		if authType == "" {
			authType = strings.TrimSpace(provider)
		}
		authType = strings.ToLower(strings.TrimSpace(authType))
		if authType != "" {
			return authType + ":" + filePath
		}
	}

	apiPrefix := ""
	if apiKey != "" {
		switch {
		case compatName != "" || strings.EqualFold(provider, "openai-compatibility"):
			apiPrefix = "openai-compatibility"
		case strings.EqualFold(provider, "gemini"):
			apiPrefix = "gemini-api-key"
		case strings.EqualFold(provider, "codex"):
			apiPrefix = "codex-api-key"
		case strings.EqualFold(provider, "claude"):
			apiPrefix = "claude-api-key"
		}
	}
	if apiPrefix != "" {
		return apiPrefix + ":" + strings.TrimSpace(baseURL) + "+" + strings.TrimSpace(apiKey)
	}

	if id := strings.TrimSpace(a.ID); id != "" {
		return "id:" + id
	}

	return ""
}

// EnsureIndex returns a stable index derived from the auth file name or credential identity.
func (a *Auth) EnsureIndex() string {
	if a == nil {
		return ""
	}
	if existingIndex := strings.TrimSpace(a.Index); existingIndex != "" {
		a.Index = existingIndex
		a.indexAssigned = true
		return existingIndex
	}

	seed := a.indexSeed()
	if seed == "" {
		return ""
	}

	idx := stableAuthIndex(seed)
	a.Index = idx
	a.indexAssigned = true
	return idx
}

// Clone duplicates a model state including nested error details.
func (m *ModelState) Clone() *ModelState {
	if m == nil {
		return nil
	}
	copyState := *m
	if m.LastError != nil {
		copyState.LastError = &Error{
			Code:       m.LastError.Code,
			Message:    m.LastError.Message,
			Retryable:  m.LastError.Retryable,
			HTTPStatus: m.LastError.HTTPStatus,
		}
	}
	return &copyState
}

func (a *Auth) ProxyInfo() string {
	if a == nil {
		return ""
	}
	proxyStr := strings.TrimSpace(a.ProxyURL)
	if proxyStr == "" {
		return ""
	}
	if idx := strings.Index(proxyStr, "://"); idx > 0 {
		return "via " + proxyStr[:idx] + " proxy"
	}
	return "via proxy"
}

// DisableCoolingOverride returns the auth scoped disable_cooling override when present.
// The value is read from metadata key "disable_cooling" (or legacy "disable-cooling").
//
// NOTE: This override is intentionally "true-only". When the metadata value is false, it is treated
// as "not set" so the global disable-cooling flag can still take effect.
func (a *Auth) DisableCoolingOverride() (bool, bool) {
	if a == nil || a.Metadata == nil {
		return false, false
	}
	if val, ok := a.Metadata["disable_cooling"]; ok {
		if parsed, okParse := parseBoolAny(val); okParse {
			if !parsed {
				return false, false
			}
			return parsed, true
		}
	}
	if val, ok := a.Metadata["disable-cooling"]; ok {
		if parsed, okParse := parseBoolAny(val); okParse {
			if !parsed {
				return false, false
			}
			return parsed, true
		}
	}
	return false, false
}

// ToolPrefixDisabled returns whether the proxy_ tool name prefix should be
// skipped for this auth. When true, tool names are sent to Anthropic unchanged.
// The value is read from metadata key "tool_prefix_disabled" (or "tool-prefix-disabled").
func (a *Auth) ToolPrefixDisabled() bool {
	if a == nil || a.Metadata == nil {
		return false
	}
	for _, key := range []string{"tool_prefix_disabled", "tool-prefix-disabled"} {
		if val, ok := a.Metadata[key]; ok {
			if parsed, okParse := parseBoolAny(val); okParse {
				return parsed
			}
		}
	}
	return false
}

// RequestRetryOverride returns the auth-file scoped request_retry override when present.
// The value is read from metadata key "request_retry" (or legacy "request-retry").
func (a *Auth) RequestRetryOverride() (int, bool) {
	if a == nil || a.Metadata == nil {
		return 0, false
	}
	if val, ok := a.Metadata["request_retry"]; ok {
		if parsed, okParse := parseIntAny(val); okParse {
			if parsed < 0 {
				parsed = 0
			}
			return parsed, true
		}
	}
	if val, ok := a.Metadata["request-retry"]; ok {
		if parsed, okParse := parseIntAny(val); okParse {
			if parsed < 0 {
				parsed = 0
			}
			return parsed, true
		}
	}
	return 0, false
}

func parseBoolAny(val any) (bool, bool) {
	switch typed := val.(type) {
	case bool:
		return typed, true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return false, false
		}
		parsed, err := strconv.ParseBool(trimmed)
		if err != nil {
			return false, false
		}
		return parsed, true
	case float64:
		return typed != 0, true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return false, false
		}
		return parsed != 0, true
	default:
		return false, false
	}
}

func parseIntAny(val any) (int, bool) {
	switch typed := val.(type) {
	case int:
		return typed, true
	case int32:
		return int(typed), true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

func (a *Auth) AccountInfo() (string, string) {
	if a == nil {
		return "", ""
	}
	switch a.AuthKind() {
	case AuthKindOAuth:
		if a.Metadata != nil {
			if v, ok := a.Metadata["email"].(string); ok {
				email := strings.TrimSpace(v)
				if email != "" {
					return "oauth", email
				}
			}
		}
		return "oauth", ""
	case AuthKindAPIKey:
		if apiKey := authAttribute(a, AttributeAPIKey); apiKey != "" {
			return "api_key", apiKey
		}
		return "api_key", ""
	default:
		return "", ""
	}
}

// ExpirationTime attempts to extract the credential expiration timestamp from metadata.
// It inspects common keys such as "expired", "expire", "expires_at", and also
// nested "token" objects to remain compatible with legacy auth file formats.
func (a *Auth) ExpirationTime() (time.Time, bool) {
	if a == nil {
		return time.Time{}, false
	}
	if ts, ok := expirationFromMap(a.Metadata); ok {
		return ts, true
	}
	return time.Time{}, false
}

var (
	refreshLeadMu        sync.RWMutex
	refreshLeadFactories = make(map[string]func() *time.Duration)
)

func RegisterRefreshLeadProvider(provider string, factory func() *time.Duration) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" || factory == nil {
		return
	}
	refreshLeadMu.Lock()
	refreshLeadFactories[provider] = factory
	refreshLeadMu.Unlock()
}

var expireKeys = [...]string{"expired", "expire", "expires_at", "expiresAt", "expiry", "expires"}

func expirationFromMap(meta map[string]any) (time.Time, bool) {
	if meta == nil {
		return time.Time{}, false
	}
	for _, key := range expireKeys {
		if v, ok := meta[key]; ok {
			if ts, ok1 := parseTimeValue(v); ok1 {
				return ts, true
			}
		}
	}
	for _, nestedKey := range []string{"token", "Token"} {
		if nested, ok := meta[nestedKey]; ok {
			switch val := nested.(type) {
			case map[string]any:
				if ts, ok1 := expirationFromMap(val); ok1 {
					return ts, true
				}
			case map[string]string:
				temp := make(map[string]any, len(val))
				for k, v := range val {
					temp[k] = v
				}
				if ts, ok1 := expirationFromMap(temp); ok1 {
					return ts, true
				}
			}
		}
	}
	return time.Time{}, false
}

func ProviderRefreshLead(provider string, runtime any) *time.Duration {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if runtime != nil {
		if eval, ok := runtime.(interface{ RefreshLead() *time.Duration }); ok {
			if lead := eval.RefreshLead(); lead != nil && *lead > 0 {
				return lead
			}
		}
	}
	refreshLeadMu.RLock()
	factory := refreshLeadFactories[provider]
	refreshLeadMu.RUnlock()
	if factory == nil {
		return nil
	}
	if lead := factory(); lead != nil && *lead > 0 {
		return lead
	}
	return nil
}

func parseTimeValue(v any) (time.Time, bool) {
	switch value := v.(type) {
	case string:
		s := strings.TrimSpace(value)
		if s == "" {
			return time.Time{}, false
		}
		layouts := []string{
			time.RFC3339,
			time.RFC3339Nano,
			"2006-01-02 15:04:05",
			"2006-01-02 15:04",
			"2006-01-02T15:04:05Z07:00",
		}
		for _, layout := range layouts {
			if ts, err := time.Parse(layout, s); err == nil {
				return ts, true
			}
		}
		if unix, err := strconv.ParseInt(s, 10, 64); err == nil {
			return normaliseUnix(unix), true
		}
	case float64:
		return normaliseUnix(int64(value)), true
	case int64:
		return normaliseUnix(value), true
	case json.Number:
		if i, err := value.Int64(); err == nil {
			return normaliseUnix(i), true
		}
		if f, err := value.Float64(); err == nil {
			return normaliseUnix(int64(f)), true
		}
	}
	return time.Time{}, false
}

func normaliseUnix(raw int64) time.Time {
	if raw <= 0 {
		return time.Time{}
	}
	// Heuristic: treat values with millisecond precision (>1e12) accordingly.
	if raw > 1_000_000_000_000 {
		return time.UnixMilli(raw)
	}
	return time.Unix(raw, 0)
}
