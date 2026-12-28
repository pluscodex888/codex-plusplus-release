package service

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"testing"
)

func unbilledRoleProof(p TeamVerifiedRoleFailure) TeamVerifiedRoleFailure {
	p.Schema = "team-verified-role-unbilled-failure/v1"
	p.BillingState = "not_charged"
	p.BillingReceiptSHA256 = ""
	p.Unbilled = &TeamRoleUnbilledEvidence{ExternalRequestID: p.ExternalRequestID, OriginalDigest: p.WireDigest, BoundWireDigest: p.WireDigest, ProjectionSHA256: TeamBytesDigest([]byte("identity projection")), RequestState: "canceled", CurrentStage: -1, SnapshotSHA256: TeamBytesDigest([]byte("authenticated exact empty ledger"))}
	return p
}

func TestUnbilledRoleFailurePreservesBudgetAndNormalizesContinuation(t *testing.T) {
	o, old, before := verifiedRoleFailureFixture(t)
	p := unbilledRoleProof(old)
	result, err := o.Service.ReconcileVerifiedRoleFailure(t.Context(), o.Authorization.Owner, p)
	require.NoError(t, err)
	var after model.TeamRun
	var task model.TeamTask
	var event model.TeamRunEvent
	require.NoError(t, o.Service.DB.First(&after, "id = ?", before.ID).Error)
	require.NoError(t, o.Service.DB.First(&task, "id = ?", o.Authorization.Task.ID).Error)
	require.NoError(t, o.Service.DB.First(&event, "run_id = ? AND sequence = ?", before.ID, result.ReceiptSequence).Error)
	require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	require.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	require.Equal(t, before.MaxCostQuota, after.MaxCostQuota)
	require.Equal(t, "paused", after.State)
	require.Zero(t, after.ReservedQuota)
	a := TeamRoleTransportRecoveryAuthorization{OriginalStepID: p.StepID, ReceiptSequence: result.ReceiptSequence, EvidenceDigest: result.EvidenceDigest}
	_, err = verifiedRoleFailureContinuationReceipt(event, after, task, a)
	require.NoError(t, err)
	again, err := o.Service.ReconcileVerifiedRoleFailure(t.Context(), o.Authorization.Owner, p)
	require.NoError(t, err)
	require.True(t, again.AlreadyReconciled)
	p.Unbilled.SnapshotSHA256 = TeamBytesDigest([]byte("different audit"))
	_, err = o.Service.ReconcileVerifiedRoleFailure(t.Context(), o.Authorization.Owner, p)
	require.Error(t, err)
}

func TestUnbilledRoleFailureRejectsUnknownOrConflictingAccounting(t *testing.T) {
	edits := map[string]func(*TeamVerifiedRoleFailure){
		"missing audit":           func(p *TeamVerifiedRoleFailure) { p.Unbilled = nil },
		"missing snapshot":        func(p *TeamVerifiedRoleFailure) { p.Unbilled.SnapshotSHA256 = "" },
		"wrong request":           func(p *TeamVerifiedRoleFailure) { p.Unbilled.ExternalRequestID = "other" },
		"wrong body":              func(p *TeamVerifiedRoleFailure) { p.Unbilled.BoundWireDigest = TeamBytesDigest([]byte("other")) },
		"missing original digest": func(p *TeamVerifiedRoleFailure) { p.Unbilled.OriginalDigest = "" },
		"missing projection":      func(p *TeamVerifiedRoleFailure) { p.Unbilled.ProjectionSHA256 = "" },
		"active request":          func(p *TeamVerifiedRoleFailure) { p.Unbilled.RequestState = "active" },
		"stage started":           func(p *TeamVerifiedRoleFailure) { p.Unbilled.CurrentStage = 0 },
		"stage present":           func(p *TeamVerifiedRoleFailure) { p.Unbilled.StageCount = 1 },
		"money operation":         func(p *TeamVerifiedRoleFailure) { p.Unbilled.AmountOperationCount = 1 },
		"debit present":           func(p *TeamVerifiedRoleFailure) { p.Unbilled.DebitCount = 1 },
		"fake refund":             func(p *TeamVerifiedRoleFailure) { p.BillingState = "refunded" },
		"mixed evidence":          func(p *TeamVerifiedRoleFailure) { p.BillingReceiptSHA256 = TeamBytesDigest([]byte("refund")) },
		"unknown usage":           func(p *TeamVerifiedRoleFailure) { p.UsagePending = true },
		"charged":                 func(p *TeamVerifiedRoleFailure) { p.ActualQuota = 1 },
		"server failure":          func(p *TeamVerifiedRoleFailure) { p.HTTPStatus = 502 },
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			o, old, before := verifiedRoleFailureFixture(t)
			p := unbilledRoleProof(old)
			edit(&p)
			_, err := o.Service.ReconcileVerifiedRoleFailure(t.Context(), o.Authorization.Owner, p)
			require.Error(t, err)
			var after model.TeamRun
			require.NoError(t, o.Service.DB.First(&after, "id = ?", before.ID).Error)
			require.Equal(t, before, after)
		})
	}
}

func TestUnbilledRoleFailurePreservesLegacyRefundProofBytes(t *testing.T) {
	_, p, _ := verifiedRoleFailureFixture(t)
	raw, err := common.Marshal(p)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &fields))
	_, hasNewField := fields["Unbilled"]
	require.False(t, hasNewField)
	var reopened TeamVerifiedRoleFailure
	require.NoError(t, common.DecodeJsonStrict(raw, &reopened))
	require.True(t, verifiedRoleFailureBilling(reopened))
	next, err := common.Marshal(reopened)
	require.NoError(t, err)
	require.Equal(t, raw, next)
}
