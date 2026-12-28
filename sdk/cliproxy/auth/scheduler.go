package auth

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// schedulerStrategy identifies which built-in routing semantics the scheduler should apply.
type schedulerStrategy int

const (
	schedulerStrategyCurrent    schedulerStrategy = -1
	schedulerStrategyCustom     schedulerStrategy = 0
	schedulerStrategyRoundRobin schedulerStrategy = 1
	schedulerStrategyFillFirst  schedulerStrategy = 2
)

// scheduledState describes how an auth currently participates in a model shard.
type scheduledState int

const (
	scheduledStateReady scheduledState = iota
	scheduledStateCooldown
	scheduledStateBlocked
	scheduledStateDisabled
)

// authScheduler keeps the incremental provider/model scheduling state used by Manager.
type authScheduler struct {
	mu           sync.Mutex
	bindingView  atomic.Pointer[sessionBindingView]
	bindingCards map[string]sessionBindingCard
	affinity     *SessionAffinitySelector
	strategy     schedulerStrategy
	providers    map[string]*providerScheduler
	// Pool discovery includes disabled cards so an in-flight session remains
	// fenced to its existing pool. Only providers/model shards may select cards.
	poolCatalog   map[string]*scheduledAuthMeta
	authProviders map[string]string
	mixedCursors  map[string]int
	// sharedCursors spans lazily-created model shards. Without this, two
	// models supporting the same equal-weight cards each start at index zero.
	sharedCursors map[string]int
	// sharedLastAuthIDs records the last selected card by identity. Numeric
	// indexes are local to a model shard and cannot be carried across shards
	// whose ready-card sets are different.
	sharedLastAuthIDs map[string]string
	runtimes          map[string]*scheduledAuthRuntime
	admission         *MemoryAdmissionStore
	admissionCfg      AdmissionConfig
	userMatching      bool
	poolAdmissionCfg  map[string]AdmissionConfig
	poolUserMatching  map[string]bool
	poolStrategies    map[string]schedulerStrategy
	admissionErr      error
}

// providerScheduler stores auth metadata and model shards for a single provider.
type providerScheduler struct {
	providerKey string
	auths       map[string]*scheduledAuthMeta
	modelShards map[string]*modelScheduler
}

// scheduledAuthMeta stores the immutable scheduling fields derived from an auth snapshot.
type scheduledAuthMeta struct {
	auth              *Auth
	providerKey       string
	priority          int
	weight            int
	maxRequests       int
	websocketEnabled  bool
	supportedModelSet map[string]struct{}
	runtime           *scheduledAuthRuntime
}

type scheduledAuthRuntime struct {
	currentRequests int
}

// modelScheduler tracks ready and blocked auths for one provider/model combination.
type modelScheduler struct {
	modelKey        string
	entries         map[string]*scheduledAuth
	priorityOrder   []int
	readyByPriority map[int]*readyBucket
	blocked         cooldownQueue
}

// scheduledAuth stores the runtime scheduling state for a single auth inside a model shard.
type scheduledAuth struct {
	meta        *scheduledAuthMeta
	auth        *Auth
	state       scheduledState
	nextRetryAt time.Time
}

// readyBucket keeps the ready views for one priority level.
type readyBucket struct {
	all readyView
	ws  readyView
}

// readyView holds the selection order for flat round-robin traversal.
type readyView struct {
	flat    []*scheduledAuth
	cursor  int
	cursors map[string]int
}

// cooldownQueue is the blocked auth collection ordered by next retry time during rebuilds.
type cooldownQueue []*scheduledAuth

type readyViewCursorState struct {
	cursor  int
	cursors map[string]int
}

type readyBucketCursorState struct {
	all readyViewCursorState
	ws  readyViewCursorState
}

func snapshotReadyViewCursors(view readyView) readyViewCursorState {
	copyCursors := make(map[string]int, len(view.cursors))
	for key, value := range view.cursors {
		copyCursors[key] = value
	}
	return readyViewCursorState{cursor: view.cursor, cursors: copyCursors}
}

func restoreReadyViewCursors(view *readyView, state readyViewCursorState) {
	if view == nil {
		return
	}
	if len(view.flat) > 0 {
		view.cursor = normalizeCursor(state.cursor, len(view.flat))
		view.cursors = make(map[string]int, len(state.cursors))
		for key, value := range state.cursors {
			view.cursors[key] = normalizeCursor(value, len(view.flat))
		}
	}
}

func normalizeCursor(cursor, size int) int {
	if size <= 0 || cursor <= 0 {
		return 0
	}
	cursor = cursor % size
	if cursor < 0 {
		cursor += size
	}
	return cursor
}

// newAuthScheduler constructs an empty scheduler configured for the supplied selector strategy.
func newAuthScheduler(selector Selector) *authScheduler {
	return &authScheduler{
		affinity:          taskSessionSelector(selector),
		strategy:          selectorStrategy(selector),
		providers:         make(map[string]*providerScheduler),
		authProviders:     make(map[string]string),
		mixedCursors:      make(map[string]int),
		sharedCursors:     make(map[string]int),
		sharedLastAuthIDs: make(map[string]string),
		runtimes:          make(map[string]*scheduledAuthRuntime),
		admission:         &MemoryAdmissionStore{},
		admissionCfg:      AdmissionConfig{},
		poolAdmissionCfg:  make(map[string]AdmissionConfig),
		poolUserMatching:  make(map[string]bool),
		poolStrategies:    make(map[string]schedulerStrategy),
	}
}

func (s *authScheduler) setAdmissionConfig(cfg AdmissionConfig, enabled bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishBindingViewLocked()
	if s.userMatching != enabled {
		s.carryAllAdmissionRotationLocked(s.userMatching, enabled)
		// Admission matching changes the rotation domain.  Shared cursors are
		// intentionally not carried across the mode switch, otherwise the first
		// request after toggling matching can reuse a stale model-shard position.
		clear(s.sharedCursors)
		clear(s.sharedLastAuthIDs)
	}
	s.admissionCfg = cfg
	s.userMatching = enabled
	if s.admission != nil && s.admission.backend == nil {
		s.admission.policy = cfg.normalized()
		s.admission.matching = enabled
	}
	clear(s.poolAdmissionCfg)
	clear(s.poolUserMatching)
	clear(s.poolStrategies)
	if s.affinity != nil {
		s.affinity.setUserLevelMatching(enabled)
	}
}

func normalizeAdmissionPool(pool string) string {
	pool = strings.ToLower(strings.TrimSpace(pool))
	if pool == "" {
		return "default"
	}
	return pool
}

func (s *authScheduler) setPoolAdmissionConfig(pool string, cfg AdmissionConfig, enabled bool) {
	if s == nil {
		return
	}
	pool = normalizeAdmissionPool(pool)
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishBindingViewLocked()
	previousEnabled := s.userMatching
	if _, exists := s.poolAdmissionCfg[pool]; exists {
		previousEnabled = s.poolUserMatching[pool]
	}
	if previousEnabled != enabled {
		s.carryAdmissionRotationLocked(pool, previousEnabled, enabled)
		// Pool-local matching changes likewise invalidate the shared cursor for
		// that admission domain while preserving the legacy per-shard carryover.
		for key := range s.sharedCursors {
			if strings.Contains(key, ":"+pool+":") {
				delete(s.sharedCursors, key)
			}
		}
		for key := range s.sharedLastAuthIDs {
			if strings.Contains(key, ":"+pool+":") {
				delete(s.sharedLastAuthIDs, key)
			}
		}
	}
	if s.poolAdmissionCfg == nil {
		s.poolAdmissionCfg = make(map[string]AdmissionConfig)
	}
	if s.poolUserMatching == nil {
		s.poolUserMatching = make(map[string]bool)
	}
	s.poolAdmissionCfg[pool] = cfg.normalized()
	s.poolUserMatching[pool] = enabled
}

func (s *authScheduler) setPoolStrategy(pool, strategy string) {
	if s == nil {
		return
	}
	pool = normalizeAdmissionPool(pool)
	strategy = strings.ToLower(strings.TrimSpace(strategy))
	resolved := schedulerStrategyRoundRobin
	if strategy == "fill-first" || strategy == "fillfirst" || strategy == "ff" {
		resolved = schedulerStrategyFillFirst
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.poolStrategies == nil {
		s.poolStrategies = make(map[string]schedulerStrategy)
	}
	if strategy == "" || strategy == "round-robin" || strategy == "session-id" {
		resolved = schedulerStrategyRoundRobin
	}
	s.poolStrategies[pool] = resolved
}

func (s *authScheduler) strategyForPool(pool string) schedulerStrategy {
	if resolved, ok := s.poolStrategies[normalizeAdmissionPool(pool)]; ok {
		return resolved
	}
	return s.strategy
}

func (s *authScheduler) admissionConfigForPool(pool string) (AdmissionConfig, bool) {
	pool = normalizeAdmissionPool(pool)
	if cfg, ok := s.poolAdmissionCfg[pool]; ok {
		return cfg, s.poolUserMatching[pool]
	}
	return s.admissionCfg, s.userMatching
}

// selectorStrategy maps a selector implementation to the scheduler semantics it should emulate.
func selectorStrategy(selector Selector) schedulerStrategy {
	if taskSessionSelector(selector) != nil {
		return schedulerStrategyRoundRobin
	}
	switch selector.(type) {
	case *FillFirstSelector:
		return schedulerStrategyFillFirst
	case nil, *RoundRobinSelector:
		return schedulerStrategyRoundRobin
	default:
		return schedulerStrategyCustom
	}
}

// setSelector updates the active built-in strategy and resets mixed-provider cursors.
func (s *authScheduler) setSelector(selector Selector) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishBindingViewLocked()
	s.strategy = selectorStrategy(selector)
	s.affinity = taskSessionSelector(selector)
	if s.affinity != nil {
		s.affinity.setUserLevelMatching(s.userMatching)
	}
	clear(s.mixedCursors)
	clear(s.sharedCursors)
	clear(s.sharedLastAuthIDs)
}

// rebuild recreates the complete scheduler state from an auth snapshot.
func (s *authScheduler) rebuild(auths []*Auth) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishBindingViewLocked()
	s.providers = make(map[string]*providerScheduler)
	s.bindingCards = make(map[string]sessionBindingCard)
	s.poolCatalog = make(map[string]*scheduledAuthMeta)
	s.authProviders = make(map[string]string)
	s.mixedCursors = make(map[string]int)
	s.sharedCursors = make(map[string]int)
	s.sharedLastAuthIDs = make(map[string]string)
	now := time.Now()
	for _, auth := range auths {
		s.upsertAuthLocked(auth, now)
		if auth != nil {
			s.admission.SetCardDisabled(auth.ID, auth.Disabled || auth.Status == StatusDisabled, now)
			s.admission.SetCardSessionLimitsExempt(auth.ID, SchedulingLocked(auth), time.Now())
		}
	}
}

// upsertAuth incrementally synchronizes one auth into the scheduler.
func (s *authScheduler) upsertAuth(auth *Auth) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishBindingViewLocked()
	s.upsertAuthLocked(auth, time.Now())
	if auth != nil {
		s.admission.SetCardDisabled(auth.ID, auth.Disabled || auth.Status == StatusDisabled, time.Now())
		s.admission.SetCardSessionLimitsExempt(auth.ID, SchedulingLocked(auth), time.Now())
	}
	if s.affinity != nil && auth != nil && !taskSessionAuthUsable(auth, "", "", time.Now()) {
		s.affinity.InvalidateAuth(auth.ID)
	}
}

// removeAuth deletes one auth from every scheduler shard that references it.
func (s *authScheduler) removeAuth(authID string) {
	if s == nil {
		return
	}
	authID = strings.TrimSpace(authID)
	if authID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishBindingViewLocked()
	s.removeAuthLocked(authID)
	delete(s.bindingCards, authID)
	s.admission.SetCardDisabled(authID, true, time.Now())
}

func (s *authScheduler) releaseAuth(authID string) {
	if s == nil {
		return
	}
	authID = strings.TrimSpace(authID)
	if authID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	runtime := s.runtimes[authID]
	if runtime == nil || runtime.currentRequests <= 0 {
		return
	}
	runtime.currentRequests--
}

// pickSingle returns the next auth for a single provider/model request using scheduler state.
func (s *authScheduler) pickSingle(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, tried map[string]struct{}) (*Auth, error) {
	return s.pickSingleWithStrategy(ctx, provider, model, opts, tried, schedulerStrategyCurrent)
}

func (s *authScheduler) pickSingleRawWithStrategy(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, tried map[string]struct{}, strategy schedulerStrategy) (pickedAuth *Auth, err error) {
	if s == nil {
		return nil, &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	providerKey := strings.ToLower(strings.TrimSpace(provider))
	modelKey := canonicalModelKey(model)
	pinnedAuthID := pinnedAuthIDFromMetadata(opts.Metadata)
	excludedAuthIDs := excludedAuthIDsFromMetadata(opts.Metadata)
	credentialGroup := credentialGroupFromMetadata(opts.Metadata)
	preferWebsocket := cliproxyexecutor.DownstreamWebsocket(ctx) && providerPrefersWebsocketTransport(providerKey) && pinnedAuthID == ""

	finishWait := requesttrace.MeasureSelection(ctx, requesttrace.SelectionSchedulerLockWait)
	s.mu.Lock()
	finishWait()
	defer s.mu.Unlock()
	boundID, finishBinding := s.taskSessionBindingLocked(ctx, providerKey, modelKey, opts, tried, strategy)
	defer func() { finishBinding(pickedAuth) }()
	if strategy == schedulerStrategyCurrent {
		strategy = s.strategyForPool(credentialGroup)
	}
	providerState := s.providers[providerKey]
	if providerState == nil {
		return nil, &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	shard := providerState.ensureModelLocked(modelKey, time.Now())
	finishTrace := traceSchedulerCandidatesLocked(opts, providerState, shard, modelKey, tried, strategy, boundID)
	defer func() { finishTrace(pickedAuth) }()
	if shard == nil {
		return nil, &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	predicate := func(entry *scheduledAuth) bool {
		if entry == nil || entry.auth == nil || !poolLeafCandidateAllowed(ctx, entry.auth) {
			return false
		}
		if DisposablePoolExpired(entry.auth, time.Now()) {
			return false
		}
		if !authMatchesCredentialGroup(entry.auth, credentialGroup) || !admissionCandidateAllowed(entry.auth, opts) {
			return false
		}
		if pinnedAuthID != "" && entry.auth.ID != pinnedAuthID {
			return false
		}
		if _, excluded := excludedAuthIDs[entry.auth.ID]; excluded {
			return false
		}
		if len(tried) > 0 {
			if _, ok := tried[entry.auth.ID]; ok {
				return false
			}
		}
		return true
	}
	if picked := shard.pickBoundLocked(boundID, predicate); picked != nil {
		return picked, nil
	}
	if picked := shard.pickPriorityUserLocked(opts, strategy, predicate, admissionRotationKey(opts)); picked != nil {
		return picked, nil
	}
	if channel, _ := opts.Metadata[admissionChannelKey].(string); strings.TrimSpace(channel) != "" {
		sharedRotationKey := providerKey + ":" + admissionRotationKey(opts)
		if picked := shard.pickReadySharedLocked(preferWebsocket, strategy, predicate, sharedRotationKey, admissionRotationKey(opts), s.sharedCursors, s.sharedLastAuthIDs); picked != nil {
			return picked, nil
		}
	} else if picked := shard.pickReadyLocked(preferWebsocket, strategy, predicate, admissionRotationKey(opts)); picked != nil {
		return picked, nil
	}
	return nil, shard.unavailableErrorLocked(provider, model, predicate)
}

func userLevelFromMetadata(metadata map[string]any) string {
	if metadata == nil {
		return ""
	}
	level, _ := metadata[cliproxyexecutor.UserLevelMetadataKey].(string)
	level = strings.ToUpper(strings.TrimSpace(level))
	if level == "A" || level == "C" || level == "D" {
		return level
	}
	return ""
}

func userLevelChannelOrder(level string) []string {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "A":
		// Light, low-frequency users are restricted to the ordinary channel.
		return []string{"short"}
	case "D":
		return []string{"vip2", "short"}
	case "C":
		// Admission enforces one VIP2 and two VIP1 active sessions per
		// user and pool before falling back to ordinary capacity.
		return []string{"vip2", "vip1", "short"}
	default:
		return []string{"vip1", "short"}
	}
}

func userLevelAllowsChannel(level, channel string) bool {
	for _, allowed := range userLevelChannelOrder(level) {
		if channel == allowed {
			return true
		}
	}
	return false
}

func (s *authScheduler) releasePickedLeaseLocked(authID string) {
	if runtime := s.runtimes[authID]; runtime != nil && runtime.currentRequests > 0 {
		runtime.currentRequests--
	}
}

func (s *authScheduler) admitUserLevelLocked(auth *Auth, opts cliproxyexecutor.Options) error {
	if s == nil || !s.userMatching || s.admission == nil || auth == nil || opts.Metadata == nil {
		return nil
	}
	level, _ := opts.Metadata[cliproxyexecutor.UserLevelMetadataKey].(string)
	level = strings.ToUpper(strings.TrimSpace(level))
	if level != "A" && level != "C" && level != "D" {
		return nil
	}
	channel := RoutingChannelForAuth(auth)
	if level == "A" && channel != "short" {
		return &Error{Code: "user_level_channel_mismatch", Message: "A users can only enter the ordinary channel"}
	}
	if channel == "short" {
		return nil
	}
	userID, _ := opts.Metadata[cliproxyexecutor.UserIDMetadataKey].(string)
	userEmail, _ := opts.Metadata[cliproxyexecutor.UserEmailMetadataKey].(string)
	sessionID := ExtractSessionID(opts.Headers, opts.OriginalRequest, opts.Metadata)
	if sessionID == "" {
		return &Error{Code: "user_level_session_id_missing", Message: "session id is required for user-level matching"}
	}
	result := s.admission.Admit(AdmissionRequest{CardID: auth.ID, SessionLimitsExempt: SchedulingLocked(auth), UserID: userID, UserEmail: userEmail, UserLevel: level, SessionID: sessionID, Channel: channel}, s.admissionCfg)
	if result.Allowed {
		return nil
	}
	return &Error{Code: "user_level_admission_denied", Message: result.Reason}
}

func providerPrefersWebsocketTransport(providerKey string) bool {
	switch strings.ToLower(strings.TrimSpace(providerKey)) {
	case "xai":
		return true
	default:
		return false
	}
}

// pickMixed returns the next auth and provider for a mixed-provider request.
func (s *authScheduler) pickMixed(ctx context.Context, providers []string, model string, opts cliproxyexecutor.Options, tried map[string]struct{}) (*Auth, string, error) {
	return s.pickMixedWithStrategy(ctx, providers, model, opts, tried, schedulerStrategyCurrent)
}

func (s *authScheduler) pickMixedRawWithStrategy(ctx context.Context, providers []string, model string, opts cliproxyexecutor.Options, tried map[string]struct{}, strategy schedulerStrategy) (pickedAuth *Auth, pickedProvider string, err error) {
	if s == nil {
		return nil, "", &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	normalized := normalizeProviderKeys(providers)
	if len(normalized) == 0 {
		return nil, "", &Error{Code: "provider_not_found", Message: "no provider supplied"}
	}
	if len(normalized) == 1 {
		// When a single provider is eligible, reuse pickSingle so provider-specific preferences
		// (for example Codex websocket transport) are applied consistently.
		providerKey := normalized[0]
		picked, errPick := s.pickSingleRawWithStrategy(ctx, providerKey, model, opts, tried, strategy)
		if errPick != nil {
			return nil, "", errPick
		}
		if picked == nil {
			return nil, "", &Error{Code: "auth_not_found", Message: "no auth available"}
		}
		return picked, providerKey, nil
	}
	pinnedAuthID := pinnedAuthIDFromMetadata(opts.Metadata)
	excludedAuthIDs := excludedAuthIDsFromMetadata(opts.Metadata)
	credentialGroup := credentialGroupFromMetadata(opts.Metadata)
	modelKey := canonicalModelKey(model)

	finishWait := requesttrace.MeasureSelection(ctx, requesttrace.SelectionSchedulerLockWait)
	s.mu.Lock()
	finishWait()
	defer s.mu.Unlock()
	boundID, finishBinding := s.taskSessionBindingLocked(ctx, "mixed", modelKey, opts, tried, strategy)
	defer func() { finishBinding(pickedAuth) }()
	if strategy == schedulerStrategyCurrent {
		strategy = s.strategyForPool(credentialGroup)
	}
	if pinnedAuthID != "" {
		providerKey := s.authProviders[pinnedAuthID]
		if providerKey == "" || !containsProvider(normalized, providerKey) {
			return nil, "", &Error{Code: "auth_not_found", Message: "no auth available"}
		}
		providerState := s.providers[providerKey]
		if providerState == nil {
			return nil, "", &Error{Code: "auth_not_found", Message: "no auth available"}
		}
		shard := providerState.ensureModelLocked(modelKey, time.Now())
		finishTrace := traceSchedulerCandidatesLocked(opts, providerState, shard, modelKey, tried, strategy, boundID)
		defer func() { finishTrace(pickedAuth) }()
		predicate := func(entry *scheduledAuth) bool {
			if entry == nil || entry.auth == nil || entry.auth.ID != pinnedAuthID || !poolLeafCandidateAllowed(ctx, entry.auth) {
				return false
			}
			if DisposablePoolExpired(entry.auth, time.Now()) {
				return false
			}
			if !authMatchesCredentialGroup(entry.auth, credentialGroup) || !admissionCandidateAllowed(entry.auth, opts) {
				return false
			}
			if _, excluded := excludedAuthIDs[entry.auth.ID]; excluded {
				return false
			}
			if len(tried) == 0 {
				return true
			}
			_, ok := tried[pinnedAuthID]
			return !ok
		}
		if picked := shard.pickReadyLocked(false, strategy, predicate, admissionRotationKey(opts)); picked != nil {
			return picked, providerKey, nil
		}
		return nil, "", shard.unavailableErrorLocked("mixed", model, predicate)
	}

	predicate := func(entry *scheduledAuth) bool {
		if !triedPredicate(tried)(entry) || !poolLeafCandidateAllowed(ctx, entry.auth) {
			return false
		}
		if !authMatchesCredentialGroup(entry.auth, credentialGroup) || !admissionCandidateAllowed(entry.auth, opts) {
			return false
		}
		_, excluded := excludedAuthIDs[entry.auth.ID]
		return !excluded
	}
	candidateShards := make([]*modelScheduler, len(normalized))
	bestPriority := 0
	hasCandidate := false
	now := time.Now()
	for providerIndex, providerKey := range normalized {
		providerState := s.providers[providerKey]
		if providerState == nil {
			continue
		}
		shard := providerState.ensureModelLocked(modelKey, now)
		finishTrace := traceSchedulerCandidatesLocked(opts, providerState, shard, modelKey, tried, strategy, boundID)
		defer func() { finishTrace(pickedAuth) }()
		candidateShards[providerIndex] = shard
		if shard == nil {
			continue
		}
		if picked := shard.pickBoundLocked(boundID, predicate); picked != nil {
			return picked, providerKey, nil
		}
	}
	// Account preference is resolved across the complete provider set before
	// weight selection, so provider order cannot choose a lower-weight assigned
	// card while a higher-weight assigned peer is available.
	email, _ := opts.Metadata[cliproxyexecutor.UserEmailMetadataKey].(string)
	if strings.TrimSpace(email) != "" {
		matching := func(entry *scheduledAuth) bool {
			return predicate(entry) && PriorityUserEmailMatches(entry.auth, email)
		}
		for _, shard := range candidateShards {
			if shard == nil {
				continue
			}
			if _, ok := shard.highestReadyPriorityLocked(false, matching); ok {
				eligible := predicate
				predicate = func(entry *scheduledAuth) bool {
					return eligible(entry) && PriorityUserEmailMatches(entry.auth, email)
				}
				break
			}
		}
	}
	for _, shard := range candidateShards {
		if shard == nil {
			continue
		}
		priorityReady, okPriority := shard.highestReadyPriorityLocked(false, predicate)
		if !okPriority {
			continue
		}
		if !hasCandidate || priorityReady > bestPriority {
			bestPriority = priorityReady
			hasCandidate = true
		}
	}
	if !hasCandidate {
		return nil, "", s.mixedUnavailableErrorLocked(normalized, model, tried)
	}
	// Compare weight across providers before health or provider rotation. A
	// provider with only lower-weight cards must not receive a proportional turn.
	bestWeight := 0
	for _, shard := range candidateShards {
		if shard == nil {
			continue
		}
		if bucket := shard.readyByPriority[bestPriority]; bucket != nil {
			weight, ok := bucket.all.bestWeight(func(entry *scheduledAuth) bool {
				return entry.hasCapacityLocked() && predicate(entry)
			})
			if ok && weight > bestWeight {
				bestWeight = weight
			}
		}
	}
	eligible := predicate
	predicate = func(entry *scheduledAuth) bool {
		return eligible(entry) && scheduledEntryWeight(entry) == bestWeight
	}
	bestRank := int64(0)
	hasBestRank := false
	for _, shard := range candidateShards {
		if shard == nil {
			continue
		}
		rank, okRank := shard.bestReadyRankAtPriorityLocked(false, bestPriority, predicate)
		if !okRank {
			continue
		}
		if !hasBestRank || rank > bestRank {
			bestRank = rank
			hasBestRank = true
		}
	}
	if !hasBestRank {
		return nil, "", s.mixedUnavailableErrorLocked(normalized, model, tried)
	}

	if strategy == schedulerStrategyFillFirst {
		for providerIndex, providerKey := range normalized {
			shard := candidateShards[providerIndex]
			if shard == nil {
				continue
			}
			rank, okRank := shard.bestReadyRankAtPriorityLocked(false, bestPriority, predicate)
			if !okRank || rank != bestRank {
				continue
			}
			picked := shard.pickReadyAtPriorityLocked(false, bestPriority, strategy, predicate, admissionRotationKey(opts))
			if picked != nil {
				return picked, providerKey, nil
			}
		}
		return nil, "", s.mixedUnavailableErrorLocked(normalized, model, tried)
	}

	// Provider rotation is an outer cursor; isolate it by the same pool and
	// actual channel as the per-provider card cursors. Otherwise interleaved
	// traffic in another pool/tier consumes this pool's provider turns.
	cursorIdentity, _ := json.Marshal([]string{strings.Join(normalized, ","), modelKey, admissionRotationKey(opts)})
	cursorKey := string(cursorIdentity)
	weights := make([]int, len(normalized))
	segmentStarts := make([]int, len(normalized))
	segmentEnds := make([]int, len(normalized))
	totalWeight := 0
	for providerIndex, shard := range candidateShards {
		segmentStarts[providerIndex] = totalWeight
		if shard != nil {
			weights[providerIndex] = shard.readyCountAtPriorityRankLocked(false, bestPriority, bestRank, predicate)
		}
		totalWeight += weights[providerIndex]
		segmentEnds[providerIndex] = totalWeight
	}
	if totalWeight == 0 {
		return nil, "", s.mixedUnavailableErrorLocked(normalized, model, tried)
	}

	startSlot := s.mixedCursors[cursorKey] % totalWeight
	startProviderIndex := -1
	for providerIndex := range normalized {
		if weights[providerIndex] == 0 {
			continue
		}
		if startSlot < segmentEnds[providerIndex] {
			startProviderIndex = providerIndex
			break
		}
	}
	if startProviderIndex < 0 {
		return nil, "", s.mixedUnavailableErrorLocked(normalized, model, tried)
	}

	slot := startSlot
	for offset := 0; offset < len(normalized); offset++ {
		providerIndex := (startProviderIndex + offset) % len(normalized)
		if weights[providerIndex] == 0 {
			continue
		}
		if providerIndex != startProviderIndex {
			slot = segmentStarts[providerIndex]
		}
		providerKey := normalized[providerIndex]
		shard := candidateShards[providerIndex]
		if shard == nil {
			continue
		}
		rank, okRank := shard.bestReadyRankAtPriorityLocked(false, bestPriority, predicate)
		if !okRank || rank != bestRank {
			continue
		}
		picked := shard.pickReadyAtPriorityLocked(false, bestPriority, schedulerStrategyRoundRobin, predicate, admissionRotationKey(opts))
		if picked == nil {
			continue
		}
		s.mixedCursors[cursorKey] = slot + 1
		return picked, providerKey, nil
	}
	return nil, "", s.mixedUnavailableErrorLocked(normalized, model, tried)
}

// pickPriorityUserLocked selects an explicitly assigned card before the normal
// scheduler order. The regular predicate still enforces provider/model,
// credential-group, channel entitlement, capacity, lock, and exclusion rules.
// Admission tries the priority list before its ordinary channel-order passes. When
// the pool uses round-robin, matching priority cards share a pool cursor so a
// registered user is not pinned to the first lexicographic card forever.
func (m *modelScheduler) pickPriorityUserLocked(opts cliproxyexecutor.Options, strategy schedulerStrategy, predicate func(*scheduledAuth) bool, rotationKey string) *Auth {
	if m == nil || opts.Metadata == nil {
		return nil
	}
	email, _ := opts.Metadata[cliproxyexecutor.UserEmailMetadataKey].(string)
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil
	}
	m.promoteExpiredLocked(time.Now())
	matching := func(entry *scheduledAuth) bool {
		return entry != nil && entry.auth != nil && entry.state == scheduledStateReady &&
			PriorityUserEmailMatches(entry.auth, email) && entry.hasCapacityLocked() &&
			(predicate == nil || predicate(entry))
	}
	if strategy != schedulerStrategyFillFirst {
		for _, priority := range m.priorityOrder {
			bucket := m.readyByPriority[priority]
			if bucket == nil || bucket.all.pickFirst(matching) == nil {
				continue
			}
			key := "priority-users:" + normalizeAdmissionPool(rotationKey)
			if picked := bucket.all.pickRoundRobinForKey(key, matching); picked != nil && picked.acquireLeaseLocked() {
				return picked.auth
			}
		}
		return nil
	}
	return m.pickReadyLocked(false, strategy, matching, rotationKey)
}

func taskSessionSelector(selector Selector) *SessionAffinitySelector {
	if affinity, ok := selector.(*SessionAffinitySelector); ok && affinity.sessionIDOnly {
		return affinity
	}
	return nil
}

// Keep lookup, selection and binding atomic across native and route-aware picks.
func (s *authScheduler) taskSessionBindingLocked(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, tried map[string]struct{}, strategy schedulerStrategy) (string, func(*Auth)) {
	if poolLeafVirtual(ctx) {
		return "", func(*Auth) {}
	}
	if s.affinity == nil || strategy != schedulerStrategyCurrent {
		return "", func(*Auth) {}
	}
	key := taskSessionBindingKey(provider, opts)
	if key == "" {
		return "", func(picked *Auth) {
			s.affinity.mu.Lock()
			defer s.affinity.mu.Unlock()
			reason := "session_id_and_prompt_cache_key_missing"
			if pinnedAuthIDFromMetadata(opts.Metadata) != "" {
				reason = "explicit_card_pin"
			}
			s.affinity.auditBinding(ctx, provider, model, key, opts, sessionEntry{}, "skipped", reason, picked, false)
		}
	}
	affinity := s.affinity
	affinity.mu.Lock()
	previous, lookup := affinity.cache.lookup(key)
	boundID := ""
	if lookup == "hit" {
		boundID = previous.authID
	}
	var boundAuth *Auth
	if state := s.providers[s.authProviders[boundID]]; state != nil {
		if meta := state.auths[boundID]; meta != nil {
			boundAuth = meta.auth
		}
	}
	// Graded routing preserves its healthy anchor on temporary exclusions.
	// Ungraded routing remembers the most recent actual allocation instead.
	replaceBinding := !taskSessionAuthUsable(boundAuth, model, credentialGroupFromMetadata(opts.Metadata), time.Now())

	return boundID, func(picked *Auth) {
		defer affinity.mu.Unlock()
		persisted := picked != nil && (!s.userMatching || replaceBinding || picked.ID == boundID)
		if persisted {
			affinity.cache.Set(key, picked.ID)
		}
		reason := "first_assignment"
		switch {
		case picked == nil:
			reason = "no_available_card"
		case lookup == "expired":
			reason = "binding_expired"
		case boundID == "":
		case picked.ID == boundID:
			reason = "binding_hit"
		case replaceBinding:
			reason = "bound_card_unavailable"
		default:
			reason = "bound_card_busy_or_excluded"
			if _, retried := tried[boundID]; retried {
				reason = "request_retry"
			}
		}
		affinity.auditBinding(ctx, provider, model, key, opts, previous, lookup, reason, picked, persisted)
	}
}

func taskSessionAuthUsable(auth *Auth, model, group string, now time.Time) bool {
	if auth == nil || DisposablePoolExpired(auth, now) || (group != "" && !authMatchesCredentialGroup(auth, group)) {
		return false
	}
	blocked, _, _ := isAuthBlockedForModel(auth, model, now)
	return !blocked
}

func (m *modelScheduler) pickBoundLocked(authID string, predicate func(*scheduledAuth) bool) *Auth {
	if authID == "" || m == nil {
		return nil
	}
	m.promoteExpiredLocked(time.Now())
	entry := m.entries[authID]
	if entry == nil || entry.state != scheduledStateReady || !predicate(entry) || !entry.acquireLeaseLocked() {
		return nil
	}
	return entry.auth
}

func credentialGroupFromMetadata(metadata map[string]any) string {
	group := ""
	if metadata != nil {
		if raw, ok := metadata[cliproxyexecutor.CredentialGroupMetadataKey].(string); ok {
			group = raw
		}
	}
	return normalizeCredentialGroup(group)
}

func admissionRotationKey(opts cliproxyexecutor.Options) string {
	pool := normalizeAdmissionPool(credentialGroupFromMetadata(opts.Metadata))
	channel, _ := opts.Metadata[admissionChannelKey].(string)
	channel = strings.ToLower(strings.TrimSpace(channel))
	if channel == "" {
		channel = "compat"
	}
	// New-session rotation is independent per pool and actual channel. A shared
	// pool cursor lets rejected VIP candidates advance the ordinary fallback
	// position (and lets VIP1/VIP2 traffic advance each other), which can starve
	// otherwise ready, equal-weight cards indefinitely.
	return pool + ":" + channel
}

func (s *authScheduler) carryAllAdmissionRotationLocked(fromMatching, toMatching bool) {
	if s == nil || fromMatching == toMatching {
		return
	}
	fromChannel, toChannel := "compat", "short"
	if fromMatching {
		fromChannel, toChannel = "short", "compat"
	}
	for _, provider := range s.providers {
		for _, model := range provider.modelShards {
			for _, bucket := range model.readyByPriority {
				carryAllReadyViewCursors(&bucket.all, fromChannel, toChannel)
				carryAllReadyViewCursors(&bucket.ws, fromChannel, toChannel)
			}
		}
	}
}

func (s *authScheduler) carryAdmissionRotationLocked(pool string, fromMatching, toMatching bool) {
	if s == nil || fromMatching == toMatching {
		return
	}
	fromChannel, toChannel := "compat", "short"
	if fromMatching {
		fromChannel, toChannel = "short", "compat"
	}
	fromKey := normalizeAdmissionPool(pool) + ":" + fromChannel
	toKey := normalizeAdmissionPool(pool) + ":" + toChannel
	for _, provider := range s.providers {
		for _, model := range provider.modelShards {
			for _, bucket := range model.readyByPriority {
				carryReadyViewCursor(&bucket.all, fromKey, toKey)
				carryReadyViewCursor(&bucket.ws, fromKey, toKey)
			}
		}
	}
}

func carryAllReadyViewCursors(view *readyView, fromChannel, toChannel string) {
	if view == nil || len(view.cursors) == 0 {
		return
	}
	suffix := ":" + fromChannel
	for key, cursor := range view.cursors {
		if strings.HasSuffix(key, suffix) {
			if view.cursors == nil {
				view.cursors = make(map[string]int)
			}
			view.cursors[strings.TrimSuffix(key, suffix)+":"+toChannel] = cursor
		}
	}
}

func carryReadyViewCursor(view *readyView, fromKey, toKey string) {
	if view == nil || len(view.cursors) == 0 {
		return
	}
	if cursor, ok := view.cursors[fromKey]; ok {
		view.cursors[toKey] = cursor
	}
}

func authMatchesCredentialGroup(auth *Auth, requested string) bool {
	if auth == nil {
		return false
	}
	return CredentialGroupForAuth(auth) == normalizeCredentialGroup(requested)
}

// CredentialGroupForAuth returns the normalized card pool used by scheduler
// selection. Cards without an explicit group stay in the default pool.
func CredentialGroupForAuth(auth *Auth) string {
	if auth == nil {
		return "default"
	}
	return normalizeCredentialGroup(auth.Attributes[AttributeCredentialGroup])
}

func normalizeCredentialGroup(group string) string {
	group = strings.ToLower(strings.TrimSpace(group))
	if group == "" {
		return "default"
	}
	return group
}

// mixedUnavailableErrorLocked synthesizes the mixed-provider cooldown or unavailable error.
func (s *authScheduler) mixedUnavailableErrorLocked(providers []string, model string, tried map[string]struct{}) error {
	now := time.Now()
	total := 0
	cooldownCount := 0
	earliest := time.Time{}
	for _, providerKey := range providers {
		providerState := s.providers[providerKey]
		if providerState == nil {
			continue
		}
		shard := providerState.ensureModelLocked(canonicalModelKey(model), now)
		if shard == nil {
			continue
		}
		localTotal, localCooldownCount, localEarliest := shard.availabilitySummaryLocked(triedPredicate(tried))
		total += localTotal
		cooldownCount += localCooldownCount
		if !localEarliest.IsZero() && (earliest.IsZero() || localEarliest.Before(earliest)) {
			earliest = localEarliest
		}
	}
	if total == 0 {
		return &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	if cooldownCount == total && !earliest.IsZero() {
		resetIn := earliest.Sub(now)
		if resetIn < 0 {
			resetIn = 0
		}
		return newModelCooldownError(model, "", resetIn)
	}
	return &Error{Code: "auth_unavailable", Message: "no auth available"}
}

// triedPredicate builds a filter that excludes auths already attempted for the current request.
func triedPredicate(tried map[string]struct{}) func(*scheduledAuth) bool {
	if len(tried) == 0 {
		return func(entry *scheduledAuth) bool {
			return entry != nil && entry.auth != nil && !DisposablePoolExpired(entry.auth, time.Now())
		}
	}
	return func(entry *scheduledAuth) bool {
		if entry == nil || entry.auth == nil {
			return false
		}
		if DisposablePoolExpired(entry.auth, time.Now()) {
			return false
		}
		_, ok := tried[entry.auth.ID]
		return !ok
	}
}

// normalizeProviderKeys lowercases, trims, and de-duplicates provider keys while preserving order.
func normalizeProviderKeys(providers []string) []string {
	seen := make(map[string]struct{}, len(providers))
	out := make([]string, 0, len(providers))
	for _, provider := range providers {
		providerKey := strings.ToLower(strings.TrimSpace(provider))
		if providerKey == "" {
			continue
		}
		if _, ok := seen[providerKey]; ok {
			continue
		}
		seen[providerKey] = struct{}{}
		out = append(out, providerKey)
	}
	return out
}

// containsProvider reports whether provider is present in the normalized provider list.
func containsProvider(providers []string, provider string) bool {
	for _, candidate := range providers {
		if candidate == provider {
			return true
		}
	}
	return false
}

// upsertAuthLocked updates one auth in-place while the scheduler mutex is held.
func (s *authScheduler) upsertAuthLocked(auth *Auth, now time.Time) {
	if auth == nil {
		return
	}
	authID := strings.TrimSpace(auth.ID)
	providerKey := executorKeyFromAuth(auth)
	meta := buildScheduledAuthMeta(auth, s.runtimeForAuthLocked(authID))
	s.syncBindingCardLocked(auth, meta.supportedModelSet)
	if authID != "" && providerKey != "" {
		if s.poolCatalog == nil {
			s.poolCatalog = make(map[string]*scheduledAuthMeta)
		}
		s.poolCatalog[authID] = meta
	}
	if authID == "" || providerKey == "" || auth.Disabled {
		s.removeAuthLocked(authID)
		return
	}
	if previousProvider := s.authProviders[authID]; previousProvider != "" && previousProvider != providerKey {
		if previousState := s.providers[previousProvider]; previousState != nil {
			previousState.removeAuthLocked(authID)
		}
	}
	s.authProviders[authID] = providerKey
	s.ensureProviderLocked(providerKey).upsertAuthLocked(meta, now)
}

func (s *authScheduler) runtimeForAuthLocked(authID string) *scheduledAuthRuntime {
	if authID == "" {
		return nil
	}
	if s.runtimes == nil {
		s.runtimes = make(map[string]*scheduledAuthRuntime)
	}
	runtime := s.runtimes[authID]
	if runtime == nil {
		runtime = &scheduledAuthRuntime{}
		s.runtimes[authID] = runtime
	}
	return runtime
}

// removeAuthLocked removes one auth from the scheduler while the scheduler mutex is held.
func (s *authScheduler) removeAuthLocked(authID string) {
	if authID == "" {
		return
	}
	if providerKey := s.authProviders[authID]; providerKey != "" {
		if providerState := s.providers[providerKey]; providerState != nil {
			providerState.removeAuthLocked(authID)
		}
		delete(s.authProviders, authID)
	}
}

// ensureProviderLocked returns the provider scheduler for providerKey, creating it when needed.
func (s *authScheduler) ensureProviderLocked(providerKey string) *providerScheduler {
	if s.providers == nil {
		s.providers = make(map[string]*providerScheduler)
	}
	providerState := s.providers[providerKey]
	if providerState == nil {
		providerState = &providerScheduler{
			providerKey: providerKey,
			auths:       make(map[string]*scheduledAuthMeta),
			modelShards: make(map[string]*modelScheduler),
		}
		s.providers[providerKey] = providerState
	}
	return providerState
}

// buildScheduledAuthMeta extracts the scheduling metadata needed for shard bookkeeping.
func buildScheduledAuthMeta(auth *Auth, runtime *scheduledAuthRuntime) *scheduledAuthMeta {
	providerKey := executorKeyFromAuth(auth)
	return &scheduledAuthMeta{
		auth:              auth,
		providerKey:       providerKey,
		priority:          authPriority(auth),
		weight:            authScheduleWeight(auth),
		maxRequests:       authMaxRequests(auth),
		websocketEnabled:  authWebsocketsEnabled(auth),
		supportedModelSet: supportedModelSetForAuth(auth.ID),
		runtime:           runtime,
	}
}

// supportedModelSetForAuth snapshots the registry models currently registered for an auth.
func supportedModelSetForAuth(authID string) map[string]struct{} {
	authID = strings.TrimSpace(authID)
	if authID == "" {
		return nil
	}
	models := registry.GetGlobalRegistry().GetModelsForClient(authID)
	if len(models) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		modelKey := canonicalModelKey(model.ID)
		if modelKey == "" {
			continue
		}
		set[modelKey] = struct{}{}
	}
	return set
}

// upsertAuthLocked updates every existing model shard that can reference the auth metadata.
func (p *providerScheduler) upsertAuthLocked(meta *scheduledAuthMeta, now time.Time) {
	if p == nil || meta == nil || meta.auth == nil {
		return
	}
	p.auths[meta.auth.ID] = meta
	for modelKey, shard := range p.modelShards {
		if shard == nil {
			continue
		}
		if !meta.supportsModel(modelKey) {
			shard.removeEntryLocked(meta.auth.ID)
			continue
		}
		shard.upsertEntryLocked(meta, now)
	}
}

// removeAuthLocked removes an auth from all model shards owned by the provider scheduler.
func (p *providerScheduler) removeAuthLocked(authID string) {
	if p == nil || authID == "" {
		return
	}
	delete(p.auths, authID)
	for _, shard := range p.modelShards {
		if shard != nil {
			shard.removeEntryLocked(authID)
		}
	}
}

// ensureModelLocked returns the shard for modelKey, building it lazily from provider auths.
func (p *providerScheduler) ensureModelLocked(modelKey string, now time.Time) *modelScheduler {
	if p == nil {
		return nil
	}
	modelKey = canonicalModelKey(modelKey)
	if shard, ok := p.modelShards[modelKey]; ok && shard != nil {
		shard.promoteExpiredLocked(now)
		return shard
	}
	shard := &modelScheduler{
		modelKey:        modelKey,
		entries:         make(map[string]*scheduledAuth),
		readyByPriority: make(map[int]*readyBucket),
	}
	for _, meta := range p.auths {
		if meta == nil || !meta.supportsModel(modelKey) {
			continue
		}
		shard.upsertEntryLocked(meta, now)
	}
	p.modelShards[modelKey] = shard
	return shard
}

// supportsModel reports whether the auth metadata currently supports modelKey.
func (m *scheduledAuthMeta) supportsModel(modelKey string) bool {
	if m != nil && AuthExplicitlyExcludesModel(m.auth, modelKey) {
		return false
	}
	if m != nil && scoreBasedScheduling(m.auth) {
		// The upstream model catalogue is advisory for Codex/Pro20 and xAI cards and can
		// lag newly introduced aliases. It must not become a second automatic
		// exit path. Actual request failures are accounted by the score rule.
		return true
	}
	modelKey = canonicalModelKey(modelKey)
	if modelKey == "" {
		return true
	}
	if len(m.supportedModelSet) == 0 {
		return false
	}
	_, ok := m.supportedModelSet[modelKey]
	return ok
}

// upsertEntryLocked updates or inserts one auth entry and rebuilds indexes when ordering changes.
func (m *modelScheduler) upsertEntryLocked(meta *scheduledAuthMeta, now time.Time) {
	if m == nil || meta == nil || meta.auth == nil {
		return
	}
	entry, ok := m.entries[meta.auth.ID]
	if !ok || entry == nil {
		entry = &scheduledAuth{}
		m.entries[meta.auth.ID] = entry
	}
	previousState := entry.state
	previousNextRetryAt := entry.nextRetryAt
	previousPriority := 0
	previousWeight := 1
	previousWebsocketEnabled := false
	if entry.meta != nil {
		previousPriority = entry.meta.priority
		previousWeight = entry.meta.weight
		previousWebsocketEnabled = entry.meta.websocketEnabled
	}

	entry.meta = meta
	entry.auth = meta.auth
	entry.nextRetryAt = time.Time{}
	blocked, reason, next := isAuthBlockedForModel(meta.auth, m.modelKey, now)
	switch {
	case !blocked:
		entry.state = scheduledStateReady
	case reason == blockReasonCooldown:
		entry.state = scheduledStateCooldown
		entry.nextRetryAt = next
	case reason == blockReasonDisabled:
		entry.state = scheduledStateDisabled
	default:
		entry.state = scheduledStateBlocked
		entry.nextRetryAt = next
	}

	if ok && previousState == entry.state && previousNextRetryAt.Equal(entry.nextRetryAt) && previousPriority == meta.priority && previousWeight == meta.weight && previousWebsocketEnabled == meta.websocketEnabled {
		return
	}
	m.rebuildIndexesLocked()
}

// removeEntryLocked deletes one auth entry and rebuilds the shard indexes if needed.
func (m *modelScheduler) removeEntryLocked(authID string) {
	if m == nil || authID == "" {
		return
	}
	if _, ok := m.entries[authID]; !ok {
		return
	}
	delete(m.entries, authID)
	m.rebuildIndexesLocked()
}

// promoteExpiredLocked reevaluates blocked auths whose retry time has elapsed.
func (m *modelScheduler) promoteExpiredLocked(now time.Time) {
	if m == nil || len(m.blocked) == 0 {
		return
	}
	changed := false
	for _, entry := range m.blocked {
		if entry == nil || entry.auth == nil {
			continue
		}
		if entry.nextRetryAt.IsZero() || entry.nextRetryAt.After(now) {
			continue
		}
		blocked, reason, next := isAuthBlockedForModel(entry.auth, m.modelKey, now)
		switch {
		case !blocked:
			entry.state = scheduledStateReady
			entry.nextRetryAt = time.Time{}
		case reason == blockReasonCooldown:
			entry.state = scheduledStateCooldown
			entry.nextRetryAt = next
		case reason == blockReasonDisabled:
			entry.state = scheduledStateDisabled
			entry.nextRetryAt = time.Time{}
		default:
			entry.state = scheduledStateBlocked
			entry.nextRetryAt = next
		}
		changed = true
	}
	if changed {
		m.rebuildIndexesLocked()
	}
}

// pickReadyLocked selects the next ready auth from the highest available priority bucket.
func (m *modelScheduler) pickReadyLocked(preferWebsocket bool, strategy schedulerStrategy, predicate func(*scheduledAuth) bool, rotationKey string) *Auth {
	if m == nil {
		return nil
	}
	m.promoteExpiredLocked(time.Now())
	priorityReady, okPriority := m.highestReadyPriorityLocked(preferWebsocket, predicate)
	if !okPriority {
		return nil
	}
	return m.pickReadyAtPriorityLocked(preferWebsocket, priorityReady, strategy, predicate, rotationKey)
}

// pickReadySharedLocked uses an auth-scheduler cursor for the admission scope,
// rather than a cursor owned by this model shard. Model shards are lazy and a
// per-shard cursor makes the first new session for every model select the same
// card. Existing binding and priority-user paths remain ahead of this picker.
func (m *modelScheduler) pickReadySharedLocked(preferWebsocket bool, strategy schedulerStrategy, predicate func(*scheduledAuth) bool, rotationKey, localRotationKey string, cursors map[string]int, lastAuthIDs map[string]string) *Auth {
	if m == nil || cursors == nil || lastAuthIDs == nil {
		return m.pickReadyLocked(preferWebsocket, strategy, predicate, rotationKey)
	}
	m.promoteExpiredLocked(time.Now())
	priority, ok := m.highestReadyPriorityLocked(preferWebsocket, predicate)
	if !ok {
		return nil
	}
	bucket := m.readyByPriority[priority]
	if bucket == nil {
		return nil
	}
	view := &bucket.all
	if preferWebsocket && bucket.ws.pickFirst(func(e *scheduledAuth) bool {
		return e != nil && e.hasCapacityLocked() && (predicate == nil || predicate(e))
	}) != nil {
		view = &bucket.ws
	}
	// Admission channel scopes always rotate equal-weight cards. The outer
	// selector may be configured as fill-first, but that mode must not starve
	// cards added later to the same ordinary channel; fill-first only applies
	// when no shared admission scope is active.
	bestWeight, okWeight := view.bestWeight(func(e *scheduledAuth) bool {
		return e != nil && e.hasCapacityLocked() && (predicate == nil || predicate(e))
	})
	if !okWeight {
		return nil
	}
	bestRank, ok := m.bestReadyRankAtPriorityLocked(preferWebsocket, priority, predicate)
	if !ok {
		return nil
	}
	capacity := func(e *scheduledAuth) bool {
		return e != nil && e.hasCapacityLocked() && (predicate == nil || predicate(e)) && scheduledEntryWeight(e) == bestWeight && e.scheduleRankLocked() == bestRank
	}
	if _, ok := cursors[rotationKey]; !ok {
		cursors[rotationKey] = 0
	}
	start := cursors[rotationKey]
	if lastID := lastAuthIDs[rotationKey]; lastID != "" {
		start = 0
		for idx, entry := range view.flat {
			if entry != nil && entry.auth != nil && entry.auth.ID == lastID {
				start = idx + 1
				break
			}
		}
	}
	if len(view.flat) == 0 {
		return nil
	}
	for offset := 0; offset < len(view.flat); offset++ {
		idx := (start + offset) % len(view.flat)
		if !capacity(view.flat[idx]) {
			continue
		}
		cursors[rotationKey] = idx + 1
		lastAuthIDs[rotationKey] = view.flat[idx].auth.ID
		// Keep the shard-local cursor in step with the shared admission cursor so
		// a subsequent matching-mode switch can carry rotation to compat mode.
		view.cursors[localRotationKey] = idx + 1
		if view.flat[idx].acquireLeaseLocked() {
			return view.flat[idx].auth
		}
	}
	return nil
}

// highestReadyPriorityLocked returns the highest priority bucket that still has a matching ready auth.
// The caller must ensure expired entries are already promoted when needed.
func (m *modelScheduler) highestReadyPriorityLocked(preferWebsocket bool, predicate func(*scheduledAuth) bool) (int, bool) {
	if m == nil {
		return 0, false
	}
	capacityPredicate := func(entry *scheduledAuth) bool {
		if entry == nil || !entry.hasCapacityLocked() {
			return false
		}
		return predicate == nil || predicate(entry)
	}
	if preferWebsocket {
		// When downstream is websocket and Codex supports websocket transport, prefer websocket-enabled
		// credentials even if they are in a lower priority tier than HTTP-only credentials.
		for _, priority := range m.priorityOrder {
			bucket := m.readyByPriority[priority]
			if bucket == nil {
				continue
			}
			if bucket.ws.pickFirst(capacityPredicate) != nil {
				return priority, true
			}
		}
	}
	for _, priority := range m.priorityOrder {
		bucket := m.readyByPriority[priority]
		if bucket == nil {
			continue
		}
		if bucket.all.pickFirst(capacityPredicate) != nil {
			return priority, true
		}
	}
	return 0, false
}

// pickReadyAtPriorityLocked selects the next ready auth from a specific priority bucket.
// The caller must ensure expired entries are already promoted when needed.
func (m *modelScheduler) pickReadyAtPriorityLocked(preferWebsocket bool, priority int, strategy schedulerStrategy, predicate func(*scheduledAuth) bool, rotationKey string) *Auth {
	if m == nil {
		return nil
	}
	bucket := m.readyByPriority[priority]
	if bucket == nil {
		return nil
	}
	capacityPredicate := func(entry *scheduledAuth) bool {
		if entry == nil || !entry.hasCapacityLocked() {
			return false
		}
		return predicate == nil || predicate(entry)
	}
	view := &bucket.all
	if preferWebsocket && bucket.ws.pickFirst(capacityPredicate) != nil {
		view = &bucket.ws
	}
	var picked *scheduledAuth
	if strategy == schedulerStrategyFillFirst {
		picked = view.pickFirst(capacityPredicate)
	} else {
		picked = view.pickRoundRobinForKey(rotationKey, capacityPredicate)
	}
	if picked == nil || picked.auth == nil {
		return nil
	}
	if !picked.acquireLeaseLocked() {
		return nil
	}
	return picked.auth
}

func (m *modelScheduler) readyCountAtPriorityLocked(preferWebsocket bool, priority int) int {
	if m == nil {
		return 0
	}
	bucket := m.readyByPriority[priority]
	if bucket == nil {
		return 0
	}
	if preferWebsocket && len(bucket.ws.flat) > 0 {
		return len(bucket.ws.flat)
	}
	return len(bucket.all.flat)
}

func (m *modelScheduler) bestReadyRankAtPriorityLocked(preferWebsocket bool, priority int, predicate func(*scheduledAuth) bool) (int64, bool) {
	if m == nil {
		return 0, false
	}
	bucket := m.readyByPriority[priority]
	if bucket == nil {
		return 0, false
	}
	capacityPredicate := func(entry *scheduledAuth) bool {
		if entry == nil || !entry.hasCapacityLocked() {
			return false
		}
		return predicate == nil || predicate(entry)
	}
	view := &bucket.all
	if preferWebsocket && bucket.ws.pickFirst(capacityPredicate) != nil {
		view = &bucket.ws
	}
	return view.bestRank(capacityPredicate)
}

func (m *modelScheduler) readyCountAtPriorityRankLocked(preferWebsocket bool, priority int, rank int64, predicate func(*scheduledAuth) bool) int {
	if m == nil {
		return 0
	}
	bucket := m.readyByPriority[priority]
	if bucket == nil {
		return 0
	}
	capacityPredicate := func(entry *scheduledAuth) bool {
		if entry == nil || !entry.hasCapacityLocked() {
			return false
		}
		return predicate == nil || predicate(entry)
	}
	view := &bucket.all
	if preferWebsocket && bucket.ws.pickFirst(capacityPredicate) != nil {
		view = &bucket.ws
	}
	bestWeight, okWeight := view.bestWeight(capacityPredicate)
	if !okWeight {
		return 0
	}
	count := 0
	for _, entry := range view.flat {
		if capacityPredicate(entry) && scheduledEntryWeight(entry) == bestWeight && entry.scheduleRankLocked() == rank {
			count++
		}
	}
	return count
}

// unavailableErrorLocked returns the correct unavailable or cooldown error for the shard.
func (m *modelScheduler) unavailableErrorLocked(provider, model string, predicate func(*scheduledAuth) bool) error {
	now := time.Now()
	total, cooldownCount, earliest := m.availabilitySummaryLocked(predicate)
	if total == 0 {
		return &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	if cooldownCount == total && !earliest.IsZero() {
		providerForError := provider
		if providerForError == "mixed" {
			providerForError = ""
		}
		resetIn := earliest.Sub(now)
		if resetIn < 0 {
			resetIn = 0
		}
		return newModelCooldownError(model, providerForError, resetIn)
	}
	return &Error{Code: "auth_unavailable", Message: "no auth available"}
}

// availabilitySummaryLocked summarizes total candidates, cooldown count, and earliest retry time.
func (m *modelScheduler) availabilitySummaryLocked(predicate func(*scheduledAuth) bool) (int, int, time.Time) {
	if m == nil {
		return 0, 0, time.Time{}
	}
	total := 0
	cooldownCount := 0
	earliest := time.Time{}
	for _, entry := range m.entries {
		if predicate != nil && !predicate(entry) {
			continue
		}
		total++
		if entry == nil || entry.auth == nil {
			continue
		}
		if entry.state != scheduledStateCooldown {
			continue
		}
		cooldownCount++
		if !entry.nextRetryAt.IsZero() && (earliest.IsZero() || entry.nextRetryAt.Before(earliest)) {
			earliest = entry.nextRetryAt
		}
	}
	return total, cooldownCount, earliest
}

// rebuildIndexesLocked reconstructs ready and blocked views from the current entry map.
func (m *modelScheduler) rebuildIndexesLocked() {
	cursorStates := make(map[int]readyBucketCursorState, len(m.readyByPriority))
	for priority, bucket := range m.readyByPriority {
		if bucket == nil {
			continue
		}
		cursorStates[priority] = readyBucketCursorState{
			all: snapshotReadyViewCursors(bucket.all),
			ws:  snapshotReadyViewCursors(bucket.ws),
		}
	}

	m.readyByPriority = make(map[int]*readyBucket)
	m.priorityOrder = m.priorityOrder[:0]
	m.blocked = m.blocked[:0]
	priorityBuckets := make(map[int][]*scheduledAuth)
	for _, entry := range m.entries {
		if entry == nil || entry.auth == nil {
			continue
		}
		switch entry.state {
		case scheduledStateReady:
			priority := entry.meta.priority
			priorityBuckets[priority] = append(priorityBuckets[priority], entry)
		case scheduledStateCooldown, scheduledStateBlocked:
			m.blocked = append(m.blocked, entry)
		}
	}
	for priority, entries := range priorityBuckets {
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].auth.ID < entries[j].auth.ID
		})
		bucket := buildReadyBucket(entries)
		if cursorState, ok := cursorStates[priority]; ok && bucket != nil {
			restoreReadyViewCursors(&bucket.all, cursorState.all)
			restoreReadyViewCursors(&bucket.ws, cursorState.ws)
		}
		m.readyByPriority[priority] = bucket
		m.priorityOrder = append(m.priorityOrder, priority)
	}
	sort.Slice(m.priorityOrder, func(i, j int) bool {
		return m.priorityOrder[i] > m.priorityOrder[j]
	})
	sort.Slice(m.blocked, func(i, j int) bool {
		left := m.blocked[i]
		right := m.blocked[j]
		if left == nil || right == nil {
			return left != nil
		}
		if left.nextRetryAt.Equal(right.nextRetryAt) {
			return left.auth.ID < right.auth.ID
		}
		if left.nextRetryAt.IsZero() {
			return false
		}
		if right.nextRetryAt.IsZero() {
			return true
		}
		return left.nextRetryAt.Before(right.nextRetryAt)
	})
}

// buildReadyBucket prepares the general and websocket-only ready views for one priority bucket.
func buildReadyBucket(entries []*scheduledAuth) *readyBucket {
	bucket := &readyBucket{}
	bucket.all = buildReadyView(entries)
	wsEntries := make([]*scheduledAuth, 0, len(entries))
	for _, entry := range entries {
		if entry != nil && entry.meta != nil && entry.meta.websocketEnabled {
			wsEntries = append(wsEntries, entry)
		}
	}
	bucket.ws = buildReadyView(wsEntries)
	return bucket
}

// buildReadyView keeps one slot per card; weight selects a tier, not a share.
func buildReadyView(entries []*scheduledAuth) readyView {
	flat := append([]*scheduledAuth(nil), entries...)
	return readyView{flat: flat, cursors: make(map[string]int)}
}

// pickFirst returns the first ready entry that satisfies predicate without advancing cursors.
func (v *readyView) pickFirst(predicate func(*scheduledAuth) bool) *scheduledAuth {
	bestWeight, okWeight := v.bestWeight(predicate)
	if !okWeight {
		return nil
	}
	bestRank, ok := v.bestRank(predicate)
	if !ok {
		return nil
	}
	for _, entry := range v.flat {
		if (predicate == nil || predicate(entry)) && scheduledEntryWeight(entry) == bestWeight && entry.scheduleRankLocked() == bestRank {
			return entry
		}
	}
	return nil
}

// pickRoundRobin returns the next ready entry using flat round-robin traversal.
func (v *readyView) pickRoundRobin(predicate func(*scheduledAuth) bool) *scheduledAuth {
	return v.pickRoundRobinForKey("", predicate)
}

// pickRoundRobinForKey keeps an independent cursor for each caller-defined
// scheduling scope. Admission routing uses pool+actual-channel scopes so
// traffic in one channel cannot change another channel's next card.
func (v *readyView) pickRoundRobinForKey(key string, predicate func(*scheduledAuth) bool) *scheduledAuth {
	if len(v.flat) == 0 {
		return nil
	}
	bestWeight, okWeight := v.bestWeight(predicate)
	if !okWeight {
		return nil
	}
	bestRank, ok := v.bestRank(predicate)
	if !ok {
		return nil
	}
	start := v.cursor
	if key != "" {
		if v.cursors == nil {
			v.cursors = make(map[string]int)
		}
		start = v.cursors[key]
	}
	if len(v.flat) > 0 {
		start %= len(v.flat)
		if start < 0 {
			start += len(v.flat)
		}
	}
	for offset := 0; offset < len(v.flat); offset++ {
		index := (start + offset) % len(v.flat)
		entry := v.flat[index]
		if predicate != nil && !predicate(entry) {
			continue
		}
		if scheduledEntryWeight(entry) != bestWeight || entry.scheduleRankLocked() != bestRank {
			continue
		}
		if key == "" {
			v.cursor = index + 1
		} else {
			v.cursors[key] = index + 1
		}
		return entry
	}
	return nil
}

func (v *readyView) bestRank(predicate func(*scheduledAuth) bool) (int64, bool) {
	bestWeight, okWeight := v.bestWeight(predicate)
	if !okWeight {
		return 0, false
	}
	found := false
	var best int64
	for _, entry := range v.flat {
		if predicate != nil && !predicate(entry) || scheduledEntryWeight(entry) != bestWeight {
			continue
		}
		rank := entry.scheduleRankLocked()
		if !found || rank > best {
			best = rank
			found = true
		}
	}
	return best, found
}

// bestWeight returns the highest configured weight among entries that are
// currently eligible. Lower tiers stay invisible until every higher tier is
// unavailable under the caller's predicate (including capacity and routing
// rules).
func (v *readyView) bestWeight(predicate func(*scheduledAuth) bool) (int, bool) {
	if v == nil {
		return 0, false
	}
	best := 0
	found := false
	for _, entry := range v.flat {
		if predicate != nil && !predicate(entry) {
			continue
		}
		weight := scheduledEntryWeight(entry)
		if !found || weight > best {
			best = weight
			found = true
		}
	}
	return best, found
}

func (a *scheduledAuth) hasCapacityLocked() bool {
	if a == nil || a.meta == nil || a.meta.auth == nil {
		return false
	}
	maxRequests := a.meta.maxRequests
	if maxRequests <= 0 {
		return true
	}
	runtime := a.meta.runtime
	if runtime == nil {
		return true
	}
	return runtime.currentRequests < maxRequests
}

func (a *scheduledAuth) acquireLeaseLocked() bool {
	if a == nil || a.meta == nil || a.meta.auth == nil {
		return false
	}
	if !a.hasCapacityLocked() {
		return false
	}
	if a.meta.runtime != nil {
		a.meta.runtime.currentRequests++
	}
	return true
}

func (a *scheduledAuth) scheduleRankLocked() int64 {
	if a == nil || a.meta == nil || a.meta.auth == nil {
		return 0
	}
	// Every enabled Codex/Pro20 or xAI credential with a non-zero score belongs to
	// the same health tier. The score remains a stop threshold, not a priority;
	// weight selection is applied separately by readyView.
	if scoreBasedScheduling(a.meta.auth) {
		return 0
	}
	rank := int64(authHealthScore(a.meta.auth)) * 1000
	if a.meta.maxRequests > 0 && a.meta.runtime != nil {
		loadPenalty := int64(a.meta.runtime.currentRequests) * 1000 / int64(a.meta.maxRequests)
		rank -= loadPenalty
	}
	return rank
}

func scheduledEntryWeight(entry *scheduledAuth) int {
	if entry == nil || entry.meta == nil || entry.meta.weight <= 0 {
		return 1
	}
	return entry.meta.weight
}
