package auth

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// Requests without a pool are resolved against the server's model/card catalog.
// Absence is not an implicit request for the default pool. Each candidate pool
// still passes its ordinary admission, identity, disabled-card and lease checks.
func (s *authScheduler) pickWithModelPools(ctx context.Context, provider string, providers []string, model string, opts cliproxyexecutor.Options, tried map[string]struct{}, pick func(cliproxyexecutor.Options, map[string]struct{}) (*Auth, string, error)) (*Auth, string, error) {
	group, _ := opts.Metadata[cliproxyexecutor.CredentialGroupMetadataKey].(string)
	if s == nil {
		return s.pickWithAdmission(ctx, provider, opts, tried, pick)
	}
	pools := s.modelCredentialPools(providers, model, opts)
	if strings.TrimSpace(group) != "" {
		pools = []string{normalizeAdmissionPool(group)}
	}
	if len(pools) == 0 {
		return s.pickWithAdmission(ctx, provider, opts, tried, pick)
	}
	// Resolve an existing session before considering new pool capacity. A live
	// binding must not migrate just because another pool sorts first or has room.
	boundPool, err := s.boundModelPool(ctx, pools, opts)
	if err != nil {
		return nil, "", err
	}
	if boundPool != "" {
		pools = []string{boundPool}
	} else if evaluationPools := s.evaluationAssignmentPools(providers, model, opts, pools); len(evaluationPools) > 0 {
		pools = evaluationPools
		metadata := make(map[string]any, len(opts.Metadata)+1)
		for key, value := range opts.Metadata {
			metadata[key] = value
		}
		metadata[admissionEvaluationOnlyKey] = true
		opts.Metadata = metadata
	}
	var lastErr error
	for _, pool := range pools {
		metadata := make(map[string]any, len(opts.Metadata)+1)
		for key, value := range opts.Metadata {
			metadata[key] = value
		}
		metadata[cliproxyexecutor.CredentialGroupMetadataKey] = pool
		candidate := opts
		candidate.Metadata = metadata
		selected, selectedProvider, err := s.pickWithAdmission(ctx, provider, candidate, tried, pick)
		if err == nil {
			return selected, selectedProvider, nil
		}
		lastErr = err
		var authErr *Error
		if !errors.As(err, &authErr) {
			return nil, "", err
		}
		switch authErr.Code {
		case "auth_not_found", "auth_unavailable", "NO_ROUTING_CAPACITY":
			// Only candidate availability permits trying another actual pool.
		default:
			return nil, "", err
		}
	}
	return nil, "", lastErr
}

func (s *authScheduler) boundModelPool(ctx context.Context, pools []string, opts cliproxyexecutor.Options) (string, error) {
	finishWait := requesttrace.MeasureSelection(ctx, requesttrace.SelectionSchedulerLockWait)
	s.mu.Lock()
	finishWait()
	store, storeErr := s.admission, s.admissionErr
	s.mu.Unlock()
	if storeErr != nil {
		return "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing state unavailable"}
	}
	finishPolicy := requesttrace.MeasureSelection(ctx, requesttrace.SelectionPoolPolicyRead)
	policy, err := store.UserRoutingPolicy()
	finishPolicy()
	if err != nil {
		return "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing state unavailable"}
	}
	userID, _ := opts.Metadata[cliproxyexecutor.UserIDMetadataKey].(string)
	if userID == "" {
		userID = "anonymous"
	}
	sessionID := ExtractSessionID(opts.Headers, opts.OriginalRequest, opts.Metadata)
	if policy.Managed {
		sessionID = opts.Headers.Get("Session_id")
		if !validRoutingID(sessionID) {
			return "", nil
		}
	}
	if sessionID == "" {
		return "", nil
	}
	for _, pool := range pools {
		finishSnapshot := requesttrace.MeasureSelection(ctx, requesttrace.SelectionPolicySnapshot)
		_, matching, _, err := s.admissionPolicySnapshotForPool(pool)
		finishSnapshot()
		if err != nil {
			return "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing state unavailable"}
		}
		s.mu.Lock()
		_, hasOverride := s.poolAdmissionCfg[pool]
		s.mu.Unlock()
		if policy.Managed && !hasOverride {
			matching = policy.EffectivePolicy.Enabled
		}
		if !matching {
			continue
		}
		finishBinding := requesttrace.MeasureSelection(ctx, requesttrace.SelectionBindingRead)
		bound, err := store.ActiveBindingForPool(userID, sessionID, pool, time.Now())
		finishBinding()
		if err != nil {
			return "", &Error{Code: "ADMISSION_STORE_UNAVAILABLE", Message: "routing state unavailable"}
		}
		if bound.CardID != "" {
			return pool, nil
		}
	}
	return "", nil
}

func (s *authScheduler) modelCredentialPools(providers []string, model string, opts cliproxyexecutor.Options) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	wanted := make(map[string]bool, len(providers))
	for _, provider := range providers {
		wanted[strings.ToLower(strings.TrimSpace(provider))] = true
	}
	groups := make(map[string]bool)
	pin := pinnedAuthIDFromMetadata(opts.Metadata)
	for id, meta := range s.poolCatalog {
		if meta == nil || meta.auth == nil || len(wanted) > 0 && !wanted[meta.providerKey] {
			continue
		}
		if meta.supportsModel(canonicalModelKey(model)) && (pin == "" || pin == id) {
			groups[CredentialGroupForAuth(meta.auth)] = true
		}
	}
	pools := make([]string, 0, len(groups))
	for pool := range groups {
		pools = append(pools, pool)
	}
	sort.Slice(pools, func(i, j int) bool {
		if pools[i] == "default" || pools[j] == "default" {
			return pools[i] == "default"
		}
		return pools[i] < pools[j]
	})
	return pools
}

// An active evaluation assignment restricts new sessions to the matching cards.
// Include temporarily unavailable cards so capacity failures cannot silently send
// the experiment to ordinary capacity. Explicit pools and existing bindings win.
func (s *authScheduler) evaluationAssignmentPools(providers []string, model string, opts cliproxyexecutor.Options, pools []string) []string {
	verified, _ := opts.Metadata[cliproxyexecutor.RoutingIdentityVerifiedMetadataKey].(bool)
	email, _ := opts.Metadata[cliproxyexecutor.UserEmailMetadataKey].(string)
	if !verified || strings.TrimSpace(email) == "" {
		return nil
	}
	wanted := map[string]bool{}
	for _, provider := range providers {
		wanted[strings.ToLower(strings.TrimSpace(provider))] = true
	}
	matched := map[string]bool{}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, meta := range s.poolCatalog {
		if meta == nil || meta.auth == nil || len(wanted) > 0 && !wanted[meta.providerKey] {
			continue
		}
		a := meta.auth
		if EvaluationEnabled(a) && SchedulingLocked(a) && PriorityUserEmailMatches(a, email) && !TimedPoolMember(a) && meta.supportsModel(canonicalModelKey(model)) {
			matched[CredentialGroupForAuth(a)] = true
		}
	}
	result := []string{}
	for _, pool := range pools {
		if matched[pool] {
			result = append(result, pool)
		}
	}
	return result
}
