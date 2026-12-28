package service

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func plannerBridgeProof(t *testing.T, a model.TeamPlannerAttempt, e TeamPlannerUnsentEvidence) TeamPlannerBridgePreCreateProof {
	t.Helper()
	f, zero := false, int64(0)
	digest := strings.Repeat("b", 64)
	return TeamPlannerBridgePreCreateProof{Schema: "team-planner-bridge-precreate/v1", RunID: a.RunID, AttemptID: a.ID,
		OwnerKey: a.OwnerKey, ClaimID: a.ClaimID, RunVersion: a.RunVersion, WorkerEpoch: a.WorkerEpoch,
		RequestDigest: a.RequestDigest, WireDigest: a.WireDigest, WireProtocol: a.WireProtocol,
		SentAt: e.ObservedAt, TerminalAt: e.ObservedAt, ClosedAt: e.ObservedAt,
		LocalIntentDigest: digest, ProviderWireDigest: digest, LedgerDigest: digest, ClosureDigest: digest,
		ObserverDigest: digest, RuntimeDigest: digest, TerminalDigest: digest,
		ConsumedIntentsBefore: 5, ConsumedIntentsAfter: 6, OwnerExited: true, AuthorityRevoked: true,
		Stage: "forward_failed", OriginPhase: "hello", RequestCreated: &f, SocketSendObserved: &f,
		SocketSendCount: &zero, FirstStatusObserved: &f, ResponseBytesObserved: &zero}
}

func plannerBridgeEvidence(t *testing.T, p TeamPlannerBridgePreCreateProof) TeamPlannerUnsentEvidence {
	t.Helper()
	raw, err := common.Marshal(p)
	require.NoError(t, err)
	return TeamPlannerUnsentEvidence{Source: TeamPlannerBridgePreCreateSource, EvidenceDigest: TeamBytesDigest(raw),
		BoundaryDigest: p.ObserverDigest, RejectionCode: "bridge_request_not_created", ObservedAt: p.ClosedAt, Provenance: model.TeamDocument(raw)}
}

func TestTeamPlannerBridgePreCreateReconcilesWithoutReplay(t *testing.T) {
	s, a, old := plannerUnsentFixture(t)
	var before model.TeamRun
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&before, "id = ?", a.RunID).Error)
	require.NoError(t, s.DB.First(&step, "id = ?", a.ID).Error)
	p := plannerBridgeProof(t, a, old)
	p.SentAt = step.SentAt
	e := plannerBridgeEvidence(t, p)
	ctx := context.Background()
	seq, err := s.ImportVerifiedPreSendRejection(ctx, a, e)
	require.NoError(t, err)
	r, err := s.ReconcileUnsent(ctx, a.ID, seq)
	require.NoError(t, err)
	require.EqualValues(t, 500, r.ReleasedQuota)
	var after model.TeamRun
	var preserved model.TeamPlannerAttempt
	var finished model.TeamModelStep
	require.NoError(t, s.DB.First(&after, "id = ?", a.RunID).Error)
	require.NoError(t, s.DB.First(&preserved, "id = ?", a.ID).Error)
	require.NoError(t, s.DB.First(&finished, "id = ?", a.ID).Error)
	require.Equal(t, a, preserved)
	require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	require.Zero(t, after.ReservedQuota)
	require.Equal(t, "paused", after.State)
	require.Equal(t, "failed", finished.State)
	require.Equal(t, step.SentAt, finished.SentAt)
	require.True(t, *finished.BillingConfirmed)
	for i := 0; i < 2; i++ {
		again, err := s.ImportVerifiedPreSendRejection(ctx, a, e)
		require.NoError(t, err)
		require.Equal(t, seq, again)
		reconciled, err := s.ReconcileUnsent(ctx, a.ID, seq)
		require.NoError(t, err)
		require.True(t, reconciled.AlreadyReconciled)
	}
}

func TestTeamPlannerBridgePreCreateRejectsMissingOrContradictoryProof(t *testing.T) {
	for _, name := range []string{"no_request_flag", "no_send_flag", "no_send_count", "no_status_flag", "no_byte_count",
		"request_created", "socket_sent", "send_count", "first_status", "response_bytes", "phase", "stage",
		"owner_live", "authority_live", "intent_reset", "extra_intent", "no_ledger", "no_runtime", "no_terminal",
		"terminal_before_send", "closure_before_terminal", "run", "attempt", "owner", "claim", "request", "wire", "protocol", "version", "epoch", "sent_at"} {
		t.Run(name, func(t *testing.T) {
			s, a, e := plannerUnsentFixture(t)
			var before model.TeamModelStep
			require.NoError(t, s.DB.First(&before, "id = ?", a.ID).Error)
			p := plannerBridgeProof(t, a, e)
			p.SentAt = before.SentAt
			truth, one := true, int64(1)
			switch name {
			case "no_request_flag":
				p.RequestCreated = nil
			case "no_send_flag":
				p.SocketSendObserved = nil
			case "no_send_count":
				p.SocketSendCount = nil
			case "no_status_flag":
				p.FirstStatusObserved = nil
			case "no_byte_count":
				p.ResponseBytesObserved = nil
			case "request_created":
				p.RequestCreated = &truth
			case "socket_sent":
				p.SocketSendObserved = &truth
			case "send_count":
				p.SocketSendCount = &one
			case "first_status":
				p.FirstStatusObserved = &truth
			case "response_bytes":
				p.ResponseBytesObserved = &one
			case "phase":
				p.OriginPhase = "stream"
			case "stage":
				p.Stage = "forward_started"
			case "owner_live":
				p.OwnerExited = false
			case "authority_live":
				p.AuthorityRevoked = false
			case "intent_reset":
				p.ConsumedIntentsAfter = 5
			case "extra_intent":
				p.ConsumedIntentsAfter = 7
			case "no_ledger":
				p.LedgerDigest = ""
			case "no_runtime":
				p.RuntimeDigest = ""
			case "no_terminal":
				p.TerminalDigest = ""
			case "terminal_before_send":
				p.TerminalAt = p.SentAt - 1
			case "closure_before_terminal":
				p.ClosedAt = p.TerminalAt - 1
			case "run":
				p.RunID += "other"
			case "attempt":
				p.AttemptID += "other"
			case "owner":
				p.OwnerKey += "other"
			case "claim":
				p.ClaimID += "other"
			case "request":
				p.RequestDigest = strings.Repeat("e", 64)
			case "wire":
				p.WireDigest = strings.Repeat("e", 64)
			case "protocol":
				p.WireProtocol = "chat"
			case "version":
				p.RunVersion++
			case "epoch":
				p.WorkerEpoch++
			case "sent_at":
				p.SentAt--
			}
			_, err := s.ImportVerifiedPreSendRejection(t.Context(), a, plannerBridgeEvidence(t, p))
			require.Error(t, err)
			var after model.TeamModelStep
			require.NoError(t, s.DB.First(&after, "id = ?", a.ID).Error)
			require.Equal(t, before, after)
		})
	}
}
