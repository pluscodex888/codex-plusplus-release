package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// Only real, pre-send selection exhaustion can establish this admission.
// It is not an upstream status classifier or permission to bypass a bound turn.
func poolOwnedSelectionExhausted(err error) bool {
	var e *Error
	if !errors.As(err, &e) {
		return false
	}
	if e.Code == "NO_ROUTING_CAPACITY" {
		switch e.Message {
		case "short_unavailable", "vip1_unavailable", "vip2_unavailable", "no_available_card":
			return true
		}
	}
	return e.HTTPStatus == 0 && (e.Code == "auth_not_found" || e.Code == "auth_unavailable")
}

// Exhaustion has no selected card to inspect. Recheck the immutable scheduler
// policy instead, retaining explicit pools, pins and dedicated assignments.
// Called again after billing and immediately before the physical virtual send.
func (m *Manager) poolCapacityAdmission(ctx context.Context, provider, model string, opts ce.Options) PoolAdmissionDecision {
	d := m.PoolAdmissionSnapshot(ctx, provider, model, opts, "")
	switch d.Reason {
	case "owned_mode_clear", "owned_assignment_unverified", "owned_binding_snapshot_unavailable", "owned_binding_policy_unverified", "owned_binding_revision_unavailable", "owned_binding_revision_changed", "owned_card_unavailable":
	default:
		return d
	}
	d.Allowed = false
	if pinnedAuthIDFromMetadata(opts.Metadata) != "" {
		d.Reason = "owned_pin_required"
		return d
	}
	pool, _ := opts.Metadata[ce.CredentialGroupMetadataKey].(string)
	pool = normalizeAdmissionPool(pool)
	switch pool {
	case "default", "welfare", "gemini-3.1":
		// Public card pools may use their own explicitly configured supplier
		// chain after exhaustion. Never borrow cards from another pool.
	default:
		d.Reason = "dedicated_pool"
		return d
	}
	view := m.scheduler.bindingView.Load()
	if view == nil || view.err != nil {
		d.Reason = "owned_snapshot_unavailable"
		return d
	}
	// Disabled/expired dedicated cards remain fences. Missing model registry
	// entries must not turn their isolation into ordinary fallback permission.
	email, _ := opts.Metadata[ce.UserEmailMetadataKey].(string)
	for _, card := range view.cards {
		p := card.poolAdmission
		if !p.owned || p.provider != strings.ToLower(strings.TrimSpace(provider)) || p.pool != pool {
			continue
		}
		if (p.evaluation || p.timed || p.locked) && (len(p.priorityEmails) == 0 && strings.TrimSpace(email) == "" || p.priorityEmails[strings.ToLower(strings.TrimSpace(email))]) {
			d.Reason = "owned_protected_capacity"
			return d
		}
	}
	if view.store != nil {
		user, _ := opts.Metadata[ce.UserIDMetadataKey].(string)
		session := ExtractSessionID(opts.Headers, opts.OriginalRequest, opts.Metadata)
		if session != "" {
			bound, err := view.store.ActiveBindingForPool(user, session, pool, time.Now())
			if err != nil {
				d.Reason = "owned_binding_revision_unavailable"
				return d
			}
			if bound.CardID != "" {
				card, exists := view.cards[bound.CardID]
				if bound.InFlight > 0 || !exists || card.poolAdmission.locked || card.poolAdmission.timed || card.poolAdmission.evaluation {
					d.Reason = "owned_binding_protected"
					return d
				}
			}
		}
	}
	d.Allowed, d.Reason = true, "owned_capacity_exhausted"
	d.CardID = ""
	return d
}
