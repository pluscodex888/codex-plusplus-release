package auth

import (
	"context"
	"maps"
	"strings"
	"time"

	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// poolAdmissionCard is part of the scheduler's immutable card publication. It
// contains no credentials and is built only at existing card mutation boundaries.
type poolAdmissionCard struct {
	revision                         uint64
	provider, pool                   string
	owned, evaluation, timed, locked bool
	models                           map[string]struct{}
	priorityEmails                   map[string]bool
}

func newPoolAdmissionCard(a *Auth, models map[string]struct{}, previous poolAdmissionCard) poolAdmissionCard {
	card := poolAdmissionCard{
		provider: executorKeyFromAuth(a), pool: CredentialGroupForAuth(a),
		owned:      poolAdmissionOwnedSource(a),
		evaluation: EvaluationEnabled(a), timed: TimedPoolMember(a), locked: SchedulingLocked(a),
		models:         models,
		priorityEmails: map[string]bool{},
	}
	for _, email := range PriorityUserEmailsForAuth(a) {
		card.priorityEmails[strings.ToLower(strings.TrimSpace(email))] = true
	}
	cloned := false
	for model := range card.models {
		if AuthExplicitlyExcludesModel(a, model) {
			if !cloned {
				card.models = maps.Clone(models)
				cloned = true
			}
			delete(card.models, model)
		}
	}
	card.revision = previous.revision
	if card.revision == 0 || card.provider != previous.provider || card.pool != previous.pool ||
		card.owned != previous.owned || card.evaluation != previous.evaluation ||
		card.timed != previous.timed || card.locked != previous.locked || !maps.Equal(card.models, previous.models) || !maps.Equal(card.priorityEmails, previous.priorityEmails) {
		card.revision++
	}
	return card
}

func poolAdmissionOwnedSource(a *Auth) bool {
	if a == nil || IsConfigAPIKeyAuth(a) || IsPluginVirtualAuth(a) {
		return false
	}
	switch a.AuthSourceKind() {
	case AuthSourceFile, AuthSourceGit, AuthSourceObjectStore, AuthSourcePostgres:
		return true
	default:
		return false
	}
}

type poolCrossPoolPermissionKey struct{}
type poolCrossPoolPermission struct{ allowed bool }

// WithPoolCrossPoolPermission must be called by the server only after verifying
// the routing assertion including allow_cross_pool. Raw headers and model/body
// metadata never grant this permission. A missing assertion fails closed.
func WithPoolCrossPoolPermission(ctx context.Context, allowed bool) context.Context {
	return context.WithValue(ctx, poolCrossPoolPermissionKey{}, poolCrossPoolPermission{allowed: allowed})
}

// PoolAdmissionDecision describes the optional cross-pool gate, not admission
// into owned capacity. Denial preserves the original owned selection/error; it
// does not return a synthetic HTTP failure or rewrite persistent bindings.
// Private fields bind rechecks to the original server-selected card and identity.
type PoolAdmissionDecision struct {
	Allowed              bool   `json:"allowed"`
	Reason               string `json:"reason"`
	CardID               string `json:"card_id,omitempty"`
	CardRevision         uint64 `json:"card_revision,omitempty"`
	AdmissionRevision    int64  `json:"admission_revision,omitempty"`
	AdmissionHotRevision int64  `json:"admission_hot_revision,omitempty"`
	RevisionChanged      bool   `json:"revision_changed"`
	owner                *Manager
	input                poolAdmissionInput
	view                 *sessionBindingView
	card                 sessionBindingCard
}

type poolAdmissionInput struct {
	provider, model, cardID, userID, pool, sessionID string
	verified                                         bool
}

// PoolAdmissionSnapshot reads only the immutable scheduler card view. The
// selectedAuthID MUST come from this request's real owned admission selection,
// never from a client pin, SelectedAuthMetadataKey, or a speculative candidate.
// No lease is acquired here. With no selected card, a published existing binding
// may prove assignment after its bounded WAL revision check. A missing, cold,
// stale, or ambiguous binding bypasses optional prepend and retains owned routing.
func (m *Manager) PoolAdmissionSnapshot(ctx context.Context, ownedProvider, ownedModel string, opts ce.Options, selectedAuthID string) PoolAdmissionDecision {
	verified, _ := opts.Metadata[ce.RoutingIdentityVerifiedMetadataKey].(bool)
	userID, _ := opts.Metadata[ce.UserIDMetadataKey].(string)
	pool, _ := opts.Metadata[ce.CredentialGroupMetadataKey].(string)
	in := poolAdmissionInput{
		provider: strings.ToLower(strings.TrimSpace(ownedProvider)), model: canonicalModelKey(ownedModel),
		cardID: strings.TrimSpace(selectedAuthID), userID: strings.TrimSpace(userID),
		pool: strings.TrimSpace(pool), verified: verified, sessionID: opts.Headers.Get("Session_id"),
	}
	return m.poolAdmissionSnapshot(ctx, in, time.Now())
}

func (m *Manager) poolAdmissionSnapshot(ctx context.Context, in poolAdmissionInput, now time.Time) PoolAdmissionDecision {
	d := PoolAdmissionDecision{owner: m, input: in, CardID: in.cardID}
	deny := func(reason string) PoolAdmissionDecision { d.Reason = reason; return d }
	if ctx == nil || ctx.Err() != nil {
		return deny("request_canceled")
	}
	permission, ok := ctx.Value(poolCrossPoolPermissionKey{}).(poolCrossPoolPermission)
	if !ok {
		return deny("cross_pool_permission_unverified")
	}
	if !permission.allowed {
		return deny("cross_pool_disabled")
	}
	// A timed claim, valid or expired, must reach the original timed selector.
	// This gate never grants timed entitlement or converts its errors to fallback.
	if strings.HasPrefix(in.pool, "timed:") {
		opts := ce.Options{Metadata: map[string]any{
			ce.RoutingIdentityVerifiedMetadataKey: in.verified,
			ce.CredentialGroupMetadataKey:         in.pool,
		}}
		if !timedPoolGrantValid(opts, now) {
			return deny("timed_entitlement_invalid")
		}
		return deny("timed_request")
	}
	if !in.verified || in.userID == "" || in.userID == "anonymous" {
		return deny("routing_identity_unverified")
	}
	if m == nil || m.scheduler == nil {
		return deny("owned_snapshot_unavailable")
	}
	view := m.scheduler.bindingView.Load()
	if view == nil || view.err != nil {
		return deny("owned_snapshot_unavailable")
	}
	d.view = view
	cardID := in.cardID
	if cardID == "" {
		var reason string
		cardID, d.AdmissionRevision, d.AdmissionHotRevision, reason = poolAdmissionBoundCard(ctx, view, in, now)
		if reason != "" {
			return deny(reason)
		}
		d.CardID = cardID
	}
	card, exists := view.cards[cardID]
	if !exists || card.poolAdmission.revision == 0 {
		return deny("owned_card_missing")
	}
	d.card, d.CardRevision = card, card.poolAdmission.revision
	if card.disabled || !card.expiresAt.IsZero() && !now.Before(card.expiresAt) {
		return deny("owned_card_unavailable")
	}
	if !card.poolAdmission.owned {
		return deny("owned_source_required")
	}
	if in.provider == "" || in.provider != card.poolAdmission.provider {
		return deny("owned_provider_changed")
	}
	if in.pool != "" && normalizeAdmissionPool(in.pool) != card.poolAdmission.pool {
		return deny("owned_pool_changed")
	}
	// Evaluation includes a scheduling lock; report the more specific fence.
	if card.poolAdmission.evaluation {
		return deny("evaluation_card")
	}
	if card.poolAdmission.timed {
		return deny("timed_card")
	}
	if card.poolAdmission.locked {
		return deny("scheduling_locked")
	}
	if _, supported := card.poolAdmission.models[in.model]; in.model == "" || !supported {
		return deny("owned_model_unverified")
	}
	d.Allowed, d.Reason = true, "owned_mode_clear"
	return d
}

// RecheckPoolAdmission must run immediately before every virtual attempt. It
// never changes the plan's visited set, retries owned work, or replays a stream.
// The bounded executor remains responsible for the no-replay/commit boundary.
func (m *Manager) RecheckPoolAdmission(ctx context.Context, previous PoolAdmissionDecision) PoolAdmissionDecision {
	if previous.owner != m || previous.owner == nil || previous.view == nil {
		return PoolAdmissionDecision{Reason: "owned_assignment_unverified"}
	}
	current := m.poolAdmissionSnapshot(ctx, previous.input, time.Now())
	current.RevisionChanged = current.card.poolAdmission.revision != previous.card.poolAdmission.revision ||
		current.card.disabled != previous.card.disabled || !current.card.expiresAt.Equal(previous.card.expiresAt) ||
		current.AdmissionRevision != previous.AdmissionRevision || current.AdmissionHotRevision != previous.AdmissionHotRevision
	if previous.CardID != "" && current.CardID != "" && current.CardID != previous.CardID {
		current.Allowed, current.Reason = false, "owned_binding_changed"
	}
	// Moving an auth ID to another pool invalidates its original admission,
	// including when the original request let the selector resolve its pool.
	if previous.card.poolAdmission.revision != 0 && current.card.poolAdmission.revision != 0 &&
		current.card.poolAdmission.pool != previous.card.poolAdmission.pool {
		current.Allowed, current.Reason = false, "owned_pool_changed"
	}
	return current
}
