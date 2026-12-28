package auth

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
)

const admissionChannelKey = "admission_candidate_channel"
const admissionAvoidCardsKey = "admission_avoid_cards"
const admissionPriorityOnlyKey = "admission_priority_user_only"
const admissionEvaluationOnlyKey = "admission_evaluation_user_only"
const admissionPriorityPass = "priority_user"

func admissionCandidateAllowed(auth *Auth, opts cliproxyexecutor.Options) bool {
	return admissionCandidateRejectReason(auth, opts) == ""
}

func admissionCandidateRejectReason(auth *Auth, opts cliproxyexecutor.Options) string {
	if auth == nil {
		return "missing_card"
	}
	if !timedPoolAllowed(auth, opts, time.Now()) {
		return "timed_pool_isolated"
	}
	if auth.Disabled || auth.Status == StatusDisabled {
		return "disabled"
	}
	if DisposablePoolExpired(auth, time.Now()) {
		return "disposable_pool_expired"
	}
	if pin := pinnedAuthIDFromMetadata(opts.Metadata); pin != "" && pin != auth.ID {
		return "pinned_to_other_card"
	}
	if channel, _ := opts.Metadata[admissionChannelKey].(string); channel != "" && RoutingChannelForAuth(auth) != channel {
		return "channel_mismatch"
	}
	if evaluationOnly, _ := opts.Metadata[admissionEvaluationOnlyKey].(bool); evaluationOnly && (!EvaluationEnabled(auth) || !SchedulingLocked(auth)) {
		return "not_assigned_evaluation_card"
	}
	if priorityOnly, _ := opts.Metadata[admissionPriorityOnlyKey].(bool); priorityOnly {
		email, _ := opts.Metadata[cliproxyexecutor.UserEmailMetadataKey].(string)
		if !PriorityUserEmailMatches(auth, email) {
			return "not_in_priority_user_list"
		}
		// Preference changes ordering, never the user's channel entitlement.
		if !userLevelAllowsChannel(userLevelFromMetadata(opts.Metadata), RoutingChannelForAuth(auth)) {
			return "level_not_eligible"
		}
	}
	if SchedulingLocked(auth) {
		email, _ := opts.Metadata[cliproxyexecutor.UserEmailMetadataKey].(string)
		// A locked card is still valid for an already pinned session and for
		// the registered users explicitly assigned to this card. All other
		// requests must continue through the ordinary pool.
		if pinnedAuthIDFromMetadata(opts.Metadata) != auth.ID && !PriorityUserEmailMatches(auth, email) {
			return "scheduling_locked_for_other_user"
		}
	}
	if avoided, _ := opts.Metadata[admissionAvoidCardsKey].(map[string]bool); avoided[auth.ID] {
		return "user_vip2_card_avoidance_first_pass"
	}
	return ""
}

func (s *authScheduler) pickSingleWithStrategy(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, tried map[string]struct{}, strategy schedulerStrategy) (*Auth, error) {
	selected, _, err := s.pickWithModelPools(ctx, provider, []string{provider}, model, opts, tried, func(options cliproxyexecutor.Options, excluded map[string]struct{}) (*Auth, string, error) {
		auth, err := s.pickSingleRawWithStrategy(ctx, provider, model, options, excluded, strategy)
		return auth, provider, err
	})
	return selected, err
}

func (s *authScheduler) pickMixedWithStrategy(ctx context.Context, providers []string, model string, opts cliproxyexecutor.Options, tried map[string]struct{}, strategy schedulerStrategy) (*Auth, string, error) {
	return s.pickWithModelPools(ctx, "mixed", providers, model, opts, tried, func(options cliproxyexecutor.Options, excluded map[string]struct{}) (*Auth, string, error) {
		return s.pickMixedRawWithStrategy(ctx, providers, model, options, excluded, strategy)
	})
}

// pickWithAdmission preserves the existing candidate selection algorithm, adding
// a shared atomic lease after selection for every mode, including mixed and pinned.
func (s *authScheduler) pickWithAdmission(ctx context.Context, provider string, opts cliproxyexecutor.Options, tried map[string]struct{}, pick func(cliproxyexecutor.Options, map[string]struct{}) (*Auth, string, error)) (finalAuth *Auth, finalProvider string, finalErr error) {
	if s == nil {
		return nil, "", &Error{Code: "auth_not_found", Message: "scheduler unavailable"}
	}
	pool := normalizeAdmissionPool(credentialGroupFromMetadata(opts.Metadata))
	trace := newRoutingTrace(ctx, pool, provider)
	defer func() {
		fields := log.Fields{"error_code": traceErrorCode(finalErr), "selected": finalAuth != nil}
		if finalAuth != nil {
			fields["card_hash"] = bindingIdentity(finalAuth.ID)
			fields["auth_index"] = finalAuth.Index
			fields["actual_channel"] = RoutingChannelForAuth(finalAuth)
		}
		trace.add("complete", fields)
		finishFlush := requesttrace.MeasureSelection(ctx, requesttrace.SelectionRoutingTraceFlush)
		trace.flush()
		finishFlush()
	}()
	finishWait := requesttrace.MeasureSelection(ctx, requesttrace.SelectionSchedulerLockWait)
	s.mu.Lock()
	finishWait()
	store, storeErr := s.admission, s.admissionErr
	s.mu.Unlock()
	if storeErr != nil {
		return nil, "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing state unavailable"}
	}
	finishSnapshot := requesttrace.MeasureSelection(ctx, requesttrace.SelectionPolicySnapshot)
	cfg, matching, assignmentEpoch, storeErr := s.admissionPolicySnapshotForPool(pool)
	finishSnapshot()
	if storeErr != nil {
		return nil, "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing state unavailable"}
	}
	finishPolicy := requesttrace.MeasureSelection(ctx, requesttrace.SelectionAdmissionPolicyRead)
	userPolicy, storeErr := store.UserRoutingPolicy()
	finishPolicy()
	if storeErr != nil {
		return nil, "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing state unavailable"}
	}
	// A pool override owns the matching switch for that pool. The persisted
	// global policy remains the source of personal limits, but it must not turn
	// matching on in a pool that explicitly disabled it.
	s.mu.Lock()
	_, hasPoolOverride := s.poolAdmissionCfg[pool]
	s.mu.Unlock()
	if userPolicy.Managed && !hasPoolOverride {
		matching = userPolicy.EffectivePolicy.Enabled
	}
	// Observe mode resets made through either API or another pool process before
	// selecting a card. A per-request stale assertion must not reset global state.
	s.mu.Lock()
	if !hasPoolOverride {
		if s.userMatching != matching {
			s.carryAdmissionRotationLocked(pool, s.userMatching, matching)
		}
		s.userMatching = matching
	}
	if s.affinity != nil {
		if !hasPoolOverride {
			s.affinity.setUserLevelMatching(matching)
		}
		s.affinity.setAssignmentEpoch(assignmentEpoch)
	}
	s.mu.Unlock()
	metadata := make(map[string]any, len(opts.Metadata)+2)
	for key, value := range opts.Metadata {
		metadata[key] = value
	}
	opts.Metadata = metadata
	metadata[routingTraceMetadataKey] = trace
	expired, _ := metadata[cliproxyexecutor.UserLevelExpiredMetadataKey].(bool)
	verified, _ := metadata[cliproxyexecutor.RoutingIdentityVerifiedMetadataKey].(bool)
	// An expired grade may fall back to ordinary capacity; it must never turn
	// one request into unrestricted compatibility-mode access to VIP cards.
	forceOrdinary := matching && expired
	level := userLevelFromMetadata(metadata)
	if level == "" {
		level = "A"
	}
	userID, _ := metadata[cliproxyexecutor.UserIDMetadataKey].(string)
	if userID == "" {
		userID = "anonymous"
	}
	email, _ := metadata[cliproxyexecutor.UserEmailMetadataKey].(string)
	sessionID := ExtractSessionID(opts.Headers, opts.OriginalRequest, metadata)
	if userPolicy.Managed {
		// The v2 API and signed model path share the real Codex thread ID.
		// Body hashes and transport request IDs are not stable thread claims.
		sessionID = opts.Headers.Get("Session_id")
		if !validRoutingID(sessionID) {
			sessionID = ""
		}
		if verified && userID != "anonymous" && sessionID != "" {
			needsAdoption, err := store.routingIdentityNeedsAdoption(ctx, userID, sessionID)
			if err != nil {
				return nil, "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing session identity unavailable"}
			}
			if needsAdoption {
				finishIdentity := requesttrace.MeasureSelection(ctx, requesttrace.SelectionIdentityTransaction)
				err := store.routingTransaction(time.Now(), cfg, func(state *admissionState) error {
					adoptRoutingThreadIdentity(state, userID, sessionID)
					return nil
				})
				finishIdentity()
				if err != nil {
					return nil, "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing session identity unavailable"}
				}
			}
		}
	}
	ephemeral := sessionID == ""
	trustedIdentity := verified && userID != "anonymous" && !ephemeral
	if ephemeral {
		sessionID = "request-" + uuid.NewString()
	}
	trace.base["session_hash"] = bindingIdentity(sessionID)
	trace.base["user_hash"] = bindingIdentity(userID)
	trace.base["user_level"] = level
	trace.add("identity_policy", log.Fields{"session_source": traceSessionSource(sessionID, userPolicy.Managed, ephemeral), "identity_verified": verified, "grade_expired": expired, "matching": matching, "managed": userPolicy.Managed, "pool_override": hasPoolOverride, "assignment_epoch": assignmentEpoch, "vip2_hourly_limit": cfg.Vip2NewSessionsPerHour, "vip1_hourly_limit": cfg.Vip1NewSessionsPerHour, "vip2_concurrent_limit": cfg.Vip2MaxConcurrent, "vip1_concurrent_limit": cfg.Vip1MaxConcurrent})
	requestID := uuid.NewString()
	excluded := make(map[string]struct{}, len(tried))
	for id := range tried {
		excluded[id] = struct{}{}
	}
	finishBinding := requesttrace.MeasureSelection(ctx, requesttrace.SelectionBindingRead)
	bound, err := store.ActiveBindingForPool(userID, sessionID, pool, time.Now())
	finishBinding()
	if err != nil {
		return nil, "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing state unavailable"}
	}
	originalPin := pinnedAuthIDFromMetadata(metadata)
	trace.add("binding_lookup", log.Fields{"hit": bound.CardID != "", "card_hash": bindingIdentity(bound.CardID), "channel": bound.Channel, "in_flight": bound.InFlight, "admission_kind": bound.Kind, "pinned_card_hash": bindingIdentity(originalPin)})
	// Trusted sessions keep a durable single-card binding even when level
	// matching is disabled. Retain it here so the existing drain/release path
	// can safely move a failed card instead of rejecting every alternative.
	if !matching && !trustedIdentity {
		bound = AdmissionLease{}
	}
	if forceOrdinary && bound.CardID != "" && bound.Channel != "short" {
		if err := store.routingTransaction(time.Now(), cfg, func(state *admissionState) error {
			for i := range state.Events {
				event := &state.Events[i]
				if event.Active && normalizeAdmissionPool(event.Pool) == pool && event.UserID == userID && event.SessionID == sessionID && event.Channel != "short" {
					if len(event.Requests) > 0 {
						return routingError(409, "USER_LEVEL_SNAPSHOT_EXPIRED")
					}
					event.Active, event.ReleaseReason, event.ReleasedAt = false, "level_snapshot_expired", time.Now().UTC()
				}
			}
			return nil
		}); err != nil {
			return nil, "", &Error{Code: RoutingHTTPError(err).Code, Message: "previous VIP channel cannot be released while the grade is expired"}
		}
		bound = AdmissionLease{}
	}
	if bound.CardID != "" && bound.Channel == "vip1" && level == "D" {
		if err := store.routingTransaction(time.Now(), cfg, func(state *admissionState) error {
			return releaseHeavyUserVip1ForPool(state, userID, sessionID, pool, time.Now())
		}); err != nil {
			return nil, "", &Error{Code: RoutingHTTPError(err).Code, Message: "previous channel transition is pending"}
		}
		bound = AdmissionLease{}
	}
	if bound.CardID != "" && originalPin != "" && originalPin != bound.CardID && s.admissionProviderChanged(bound.CardID, originalPin) {
		// A physical GPT image turn must not pin the next Claude request to a
		// GPT-only card. Move only the exact drained lease, using the ordinary
		// admission authority; never clear an executing or changed binding.
		released, releaseErr := store.releaseDrainedProviderBinding(bound, pool, cfg, time.Now())
		if releaseErr != nil {
			return nil, "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing state unavailable"}
		}
		if !released {
			return nil, "", &Error{Code: "NO_ROUTING_CAPACITY", Message: "existing_binding_in_flight", Retryable: true, HTTPStatus: http.StatusServiceUnavailable}
		}
		trace.add("binding_release", log.Fields{"card_hash": bindingIdentity(bound.CardID), "reason": "provider_transition"})
		bound = AdmissionLease{}
	}
	if bound.CardID != "" {
		if originalPin != "" && originalPin != bound.CardID {
			return nil, "", &Error{Code: "SESSION_CARD_BIND_CONFLICT", Message: "session already bound to another card"}
		}
		metadata[cliproxyexecutor.PinnedAuthMetadataKey] = bound.CardID
		// A shared timed card can move between ordinary and its stored VIP
		// channel. Reuse only a binding for the card's current effective channel;
		// the existing drain/release path handles a changed channel safely.
		previousChannel, hadChannel := metadata[admissionChannelKey]
		metadata[admissionChannelKey] = bound.Channel
		finishPick := requesttrace.MeasureSelection(ctx, requesttrace.SelectionPicker)
		selected, selectedProvider, pickErr := pick(opts, excluded)
		finishPick()
		if hadChannel {
			metadata[admissionChannelKey] = previousChannel
		} else {
			delete(metadata, admissionChannelKey)
		}
		if pickErr == nil && selected != nil && selected.ID == bound.CardID && admissionCandidateAllowed(selected, opts) {
			finishAdmit := requesttrace.MeasureSelection(ctx, requesttrace.SelectionAdmission)
			result := store.Admit(AdmissionRequest{DecisionReason: "existing_binding", CardID: selected.ID, SessionLimitsExempt: SchedulingLocked(selected), SmartScheduling: matching, Pool: pool, UserID: userID, UserEmail: email, UserLevel: level, SessionID: sessionID, Channel: bound.Channel, RequestID: requestID, Streaming: opts.Stream, CompatibilityMode: !matching, TrustedIdentity: trustedIdentity, LevelSnapshotFresh: verified && !expired}, cfg)
			finishAdmit()
			trace.admission("existing_binding_admission", selected, result)
			if result.Allowed {
				trace.add("channel_short_circuit", log.Fields{"reason": "existing_binding_accepted", "actual_channel": result.Channel, "ordinary_fallback_evaluated": false})
				s.reportAdmissionDecision(ctx, opts, selected, result, "existing_binding", matching, level, sessionID)
				return s.withAdmissionReference(selected, result, userID, sessionID, requestID, ephemeral), selectedProvider, nil
			}
			s.releaseAuth(selected.ID)
			if result.Reason == "USER_CONCURRENCY_DRAINING" {
				return nil, "", &Error{Code: result.Reason, Message: "excess VIP sessions are still in flight"}
			}
			if result.Reason == "ADMISSION_STORE_UNAVAILABLE" {
				return nil, "", &Error{Code: result.Reason, Message: "routing state unavailable"}
			}
		}
		// Never release a binding while one of its requests is still in flight.
		// Releasing here would allow the fallback loop to acquire another card
		// for the same trusted session before the old request has completed.
		// Preserve the single-card invariant and let the client retry after the
		// existing request naturally drains.
		if bound.InFlight > 0 {
			return nil, "", &Error{
				Code:       "NO_ROUTING_CAPACITY",
				Message:    "existing_binding_in_flight",
				Retryable:  true,
				HTTPStatus: http.StatusServiceUnavailable,
			}
		}
		store.ReleaseForPool(bound.CardID, userID, sessionID, bound.Channel, pool, "card_unavailable", time.Now())
		trace.add("binding_release", log.Fields{"card_hash": bindingIdentity(bound.CardID), "reason": "card_unavailable"})
		if originalPin == "" {
			delete(metadata, cliproxyexecutor.PinnedAuthMetadataKey)
		} else {
			metadata[cliproxyexecutor.PinnedAuthMetadataKey] = originalPin
		}
	}
	channels := []string{""}
	if matching {
		channels = userLevelChannelOrder(level)
	}
	if forceOrdinary {
		channels = []string{"short"}
	}
	preferredChannel := channels[0]
	// Existing durable bindings remain authoritative. For a new assignment,
	// try the administrator's priority list before the usual channel order.
	// The normal picker and atomic admission still enforce all safety limits.
	evaluationOnly, _ := metadata[admissionEvaluationOnlyKey].(bool)
	if evaluationOnly {
		channels = []string{admissionPriorityPass}
	} else if matching && email != "" {
		channels = append([]string{admissionPriorityPass}, channels...)
	}
	trace.add("channel_order", log.Fields{"channels": channels, "force_ordinary": forceOrdinary})
	lastReason := "no_available_card"
	var lastErr error
	var rateLimited *AdmissionResult
	for _, channel := range channels {
		// Keep the preceding channel's reason for a successful fallback, but
		// never report it as the cause of this channel's failure. An empty or
		// unavailable candidate set is not evidence of exhausted session caps.
		channelReason := "no_available_card"
		priorityOnly := channel == admissionPriorityPass
		metadata[admissionPriorityOnlyKey] = priorityOnly
		metadata[admissionChannelKey] = channel
		if priorityOnly {
			metadata[admissionChannelKey] = ""
			if forceOrdinary {
				metadata[admissionChannelKey] = "short"
			}
		}
		trace.add("channel_enter", log.Fields{"candidate_channel": channel, "previous_reason": lastReason, "rotation_key": traceLabel(admissionRotationKey(opts))})
		used := map[string]bool{}
		if matching && (level == "D" || userPolicy.Managed && level == "C") && channel == "vip2" {
			used = store.UserVip2CardsForPool(userID, pool, time.Now())
		}
		passes := 1
		if len(used) > 0 {
			passes = 2
		}
		for pass := 0; pass < passes; pass++ {
			trace.add("candidate_pass", log.Fields{"candidate_channel": channel, "pass": pass + 1, "passes": passes, "user_previously_used_cards": len(used)})
			if pass == 0 {
				metadata[admissionAvoidCardsKey] = used
			} else {
				delete(metadata, admissionAvoidCardsKey)
			}
			for {
				if err := ctx.Err(); err != nil {
					return nil, "", err
				}
				finishPick := requesttrace.MeasureSelection(ctx, requesttrace.SelectionPicker)
				selected, selectedProvider, pickErr := pick(opts, excluded)
				finishPick()
				if pickErr == nil && selected != nil {
					if _, repeated := excluded[selected.ID]; repeated {
						s.releaseAuth(selected.ID)
						break
					}
				}
				if pickErr == nil && selected != nil && !admissionCandidateAllowed(selected, opts) {
					s.releaseAuth(selected.ID)
					excluded[selected.ID] = struct{}{}
					continue
				}
				if pickErr != nil || selected == nil {
					trace.add("candidate_unavailable", log.Fields{"candidate_channel": channel, "error_code": traceErrorCode(pickErr), "excluded_count": len(excluded)})
					lastErr = pickErr
					break
				}
				reason := lastReason
				if evaluationOnly {
					reason = "evaluation_user"
				} else if !matching {
					reason = "compatibility_mode"
				} else if priorityOnly {
					reason = "priority_user"
				} else if RoutingChannelForAuth(selected) == preferredChannel {
					reason = "matched_user_level"
				}
				finishAdmit := requesttrace.MeasureSelection(ctx, requesttrace.SelectionAdmission)
				result := store.Admit(AdmissionRequest{DecisionReason: reason, CardID: selected.ID, SessionLimitsExempt: SchedulingLocked(selected), SmartScheduling: matching, Pool: pool, UserID: userID, UserEmail: email, UserLevel: level, SessionID: sessionID, Channel: RoutingChannelForAuth(selected), RequestID: requestID, Streaming: opts.Stream, CompatibilityMode: !matching, TrustedIdentity: trustedIdentity, LevelSnapshotFresh: verified && !expired}, cfg)
				finishAdmit()
				trace.admission("candidate_admission", selected, result)
				if result.Allowed {
					trace.add("channel_short_circuit", log.Fields{"reason": "candidate_admitted", "actual_channel": result.Channel, "ordinary_fallback_evaluated": channel == "short", "remaining_channels_skipped": channel != "short" && matching})
					s.reportAdmissionDecision(ctx, opts, selected, result, reason, matching, level, sessionID)
					return s.withAdmissionReference(selected, result, userID, sessionID, requestID, ephemeral), selectedProvider, nil
				}
				s.releaseAuth(selected.ID)
				s.mu.Lock()
				if s.affinity != nil {
					s.affinity.cache.Invalidate(taskSessionBindingKey(provider, opts))
				}
				s.mu.Unlock()
				channelReason = result.Reason
				if result.RetryAfterSeconds > 0 && (rateLimited == nil || result.RetryAfterSeconds < rateLimited.RetryAfterSeconds) {
					copyResult := result
					copyResult.Channel = RoutingChannelForAuth(selected)
					rateLimited = &copyResult
				}
				if result.Reason == "SESSION_CARD_BIND_CONFLICT" {
					// A trusted session is fenced to one card, but the picker can
					// legitimately hand us another card first while rotating. Skip
					// only this candidate and keep trying the pool; do not turn a
					// transient rotation order into a user-facing request failure.
					excluded[selected.ID] = struct{}{}
					continue
				}
				if result.Reason == "ADMISSION_STORE_UNAVAILABLE" || result.Reason == "USER_CONCURRENCY_DRAINING" {
					return nil, "", &Error{Code: result.Reason, Message: "routing lease admission failed"}
				}
				excluded[selected.ID] = struct{}{}
			}
		}
		if channelReason == "no_available_card" && channel != "" && !priorityOnly {
			channelReason = channel + "_unavailable"
		}
		lastReason = channelReason
		trace.add("channel_exhausted", log.Fields{"candidate_channel": channel, "reason": lastReason, "last_picker_error": traceErrorCode(lastErr)})
	}
	if rateLimited != nil {
		return nil, "", &Error{
			Code:       "card_new_session_rate_limit",
			Message:    fmt.Sprintf("%s card exceeded %d new sessions per rolling hour; retry a new session in %d seconds; existing sessions remain available", rateLimited.Channel, rateLimited.HourlyLimit, rateLimited.RetryAfterSeconds),
			HTTPStatus: http.StatusTooManyRequests,
		}
	}
	if !matching && lastErr != nil && lastReason == "no_available_card" {
		return nil, "", lastErr
	}
	return nil, "", &Error{
		Code:       "NO_ROUTING_CAPACITY",
		Message:    lastReason,
		Retryable:  true,
		HTTPStatus: http.StatusServiceUnavailable,
	}
}

func (s *authScheduler) withAdmissionReference(selected *Auth, result AdmissionResult, userID, sessionID, requestID string, ephemeral bool) *Auth {
	clone := selected.Clone()
	clone.admissionRef = &admissionReference{CardID: clone.ID, UserID: userID, SessionID: sessionID, RequestID: requestID, Version: result.LeaseVersion, Ephemeral: ephemeral}
	return clone
}

func (s *authScheduler) reportAdmissionDecision(ctx context.Context, opts cliproxyexecutor.Options, selected *Auth, result AdmissionResult, reason string, matching bool, level, sessionID string) {
	// Kind describes how the retained lease was created, not whether this request
	// created it. Keep reuse explicit even when the channel matches the user level.
	allocationAction := "first_assignment"
	if result.ReusedBinding {
		allocationAction = "existing_binding"
		reason = "existing_binding"
	} else if reason == "existing_binding" {
		// The observed lease can expire or be released before admission commits.
		reason = "binding_reassigned"
	}
	fallback := matching && result.Channel != userLevelChannelOrder(level)[0]
	if !fallback && allocationAction != "existing_binding" && reason != "priority_user" && reason != "evaluation_user" {
		reason = "matched_user_level"
		if !matching {
			reason = "compatibility_mode"
		}
	}
	selectorLogEntry(ctx).WithFields(log.Fields{"event": "routing_decision", "stage": "admitted", "user_level": level,
		"session_hash": bindingIdentity(sessionID), "card_hash": bindingIdentity(selected.ID),
		"auth_index": selected.Index, "user_level_matching": matching, "candidate_channel": opts.Metadata[admissionChannelKey],
		"actual_channel": result.Channel, "reason": reason, "admission_kind": result.Kind, "allocation_action": allocationAction}).Info("routing allocation")
	if callback, ok := opts.Metadata["routing_decision_callback"].(func(string, string, string)); ok {
		callback(result.Channel, reason, result.Kind)
	}
}
