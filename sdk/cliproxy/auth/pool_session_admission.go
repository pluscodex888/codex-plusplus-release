package auth

import (
	"context"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
)

// A signed held window must not run the failed owned model just to discover
// its card's mode. When the optional published binding is unavailable, use the
// real owned selector once, with all normal identity/pool/lease restrictions,
// and inspect that server-selected card. No provider, preparation/refresh,
// billing grant or tool is invoked. Real dedicated-mode denials stay denials.
func (m *Manager) poolSessionAdmission(ctx context.Context, plan poolrouting.Plan, opts ce.Options, current PoolAdmissionDecision) (PoolAdmissionDecision, error) {
	if current.Allowed {
		return current, nil
	}
	switch current.Reason {
	case "owned_assignment_unverified", "owned_binding_snapshot_unavailable", "owned_binding_policy_unverified", "owned_binding_revision_unavailable", "owned_binding_revision_changed", "owned_binding_ambiguous":
	default:
		return current, nil
	}
	if len(plan.Stages) == 0 || plan.Stages[0].Pool != poolrouting.Owned {
		return current, poolrouting.ErrInvalidPlan
	}
	stage := plan.Stages[0]
	selectionCtx := context.WithValue(ctx, poolLeafScopeKey{}, &poolLeafScope{stage: stage, executor: stage.ProviderID})
	selectionOpts := poolLeafOptions(opts, stage)
	// This is only an admission selection, not the actual executing provider.
	delete(selectionOpts.Metadata, ce.SelectedAuthCallbackMetadataKey)
	card, _, provider, err := m.pickNextMixed(selectionCtx, []string{stage.ProviderID}, stage.UpstreamModel, selectionOpts, nil)
	if card != nil {
		defer m.schedulerLeaseReleaser(card)()
	}
	if err != nil {
		return current, err
	}
	if card == nil || provider != stage.ProviderID || !poolLeafCandidateAllowed(selectionCtx, card) {
		return current, &Error{Code: "pool_scope_mismatch", Message: "owned admission selection did not match the signed entry"}
	}
	return m.PoolAdmissionSnapshot(ctx, plan.RequestedProvider, plan.RequestedModel, selectionOpts, card.ID), nil
}

// One safe record per held request. The message retains these fields even in
// the production formatter, without logging session IDs, card IDs or payloads.
func logPoolSessionAdmission(ingress *poolIngress, initial, decision PoolAdmissionDecision, selectionFailed bool) {
	hold := ingress.claims.SessionFallback
	log.WithField("request_id", poolObservationValue(ingress.claims.RequestID)).Infof(
		"pool_session_fallback provider_id=%q requested_model=%q next_stage=%d retry_at=%d initial_reason=%q admission_reason=%q allowed=%t selection_failed=%t",
		poolObservationValue(ingress.claims.RequestedProvider), poolObservationValue(ingress.claims.RequestedModel), hold.NextStage, hold.RetryAt,
		poolObservationValue(initial.Reason), poolObservationValue(decision.Reason), decision.Allowed, selectionFailed)
}
