package auth

import (
	"context"
	"time"
)

const poolAdmissionRevisionBudget = 5 * time.Millisecond

// poolAdmissionBoundCard uses only an already published admission index. It
// never invokes cold snapshot loading or acquires a scheduler/writer lock.
// The sole storage operation is a bounded, read-only WAL revision check; a
// cross-process change or an unavailable reader bypasses optional prepend.
func poolAdmissionBoundCard(ctx context.Context, view *sessionBindingView, in poolAdmissionInput, now time.Time) (string, int64, int64, string) {
	if !validRoutingID(in.sessionID) {
		return "", 0, 0, "owned_assignment_unverified"
	}
	if view.store == nil || view.store.backend == nil {
		return "", 0, 0, "owned_binding_snapshot_unavailable"
	}
	db := view.store.backend
	snapshot := db.readCache.Load()
	if snapshot == nil || db.readDB == nil {
		return "", 0, 0, "owned_binding_snapshot_unavailable"
	}
	// Non-matching modes use the separate affinity authority. Its mutable cache
	// is not treated as an admission proof by this optional route.
	matching := snapshot.data.Matching
	if routing := snapshot.data.Routing; routing != nil && routing.Managed {
		matching = routing.Policy.Enabled
	}
	if !matching && len(view.poolMatching) == 0 {
		return "", snapshot.revision, snapshot.hotRevision, "owned_binding_policy_unverified"
	}
	probeCtx, cancel := context.WithTimeout(ctx, poolAdmissionRevisionBudget)
	defer cancel()
	var revision, hotRevision int64
	err := db.readDB.QueryRowContext(probeCtx, `SELECT a.revision, h.revision FROM routing_admission AS a CROSS JOIN routing_admission_hot_meta AS h WHERE a.id=1 AND h.id=1`).Scan(&revision, &hotRevision)
	if err != nil {
		return "", snapshot.revision, snapshot.hotRevision, "owned_binding_revision_unavailable"
	}
	if revision != snapshot.revision || hotRevision != snapshot.hotRevision || db.readCache.Load() != snapshot {
		return "", revision, hotRevision, "owned_binding_revision_changed"
	}
	selected := ""
	for _, email := range snapshot.emailsByUser[in.userID] {
		for _, index := range snapshot.byEmail[email][in.sessionID] {
			event := snapshot.data.Events[index]
			if event.UserID != in.userID || event.SessionID != in.sessionID || !event.Active ||
				in.pool != "" && normalizeAdmissionPool(event.Pool) != normalizeAdmissionPool(in.pool) {
				continue
			}
			poolMatching := matching
			if enabled, exists := view.poolMatching[normalizeAdmissionPool(event.Pool)]; exists {
				poolMatching = enabled
			}
			if !poolMatching {
				continue
			}
			card, exists := view.cards[event.CardID]
			if !exists || card.poolAdmission.provider != in.provider {
				continue
			}
			if _, supports := card.poolAdmission.models[in.model]; !supports {
				continue
			}
			active := now.Sub(event.LastRequestAt) < admissionIdleTimeout(event.Channel)
			if !active {
				for _, request := range event.Requests {
					if now.Sub(request.HeartbeatAt) <= 2*time.Minute {
						active = true
						break
					}
				}
			}
			if !active {
				continue
			}
			if snapshot.data.DisabledCards[event.CardID] {
				return "", revision, hotRevision, "owned_card_unavailable"
			}
			if normalizeAdmissionPool(event.Pool) != card.poolAdmission.pool {
				return "", revision, hotRevision, "owned_pool_changed"
			}
			if selected != "" && selected != event.CardID {
				return "", revision, hotRevision, "owned_binding_ambiguous"
			}
			selected = event.CardID
		}
	}
	if selected == "" {
		return "", revision, hotRevision, "owned_assignment_unverified"
	}
	return selected, revision, hotRevision, ""
}
