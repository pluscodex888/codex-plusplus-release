package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func reportCorrectionNotForwardedFixture(t *testing.T, nativeRequest ...[]byte) (reportCorrectionFixture, *dto.TeamExecutionGrant, *TeamRoleRelay, TeamRoleNotForwardedProof) {
	t.Helper()
	f := makeReportCorrectionFixture(t)
	grant, err := f.correct(t)
	require.NoError(t, err)
	o := correctionRelayFixture(t, f, grant, "report-local-rejection")
	if len(nativeRequest) == 1 {
		a, e := f.o.Service.AuthorizeRoleRelay(t.Context(), f.o.Authorization.Owner, o.Authorization.Metadata, nativeRequest[0])
		require.NoError(t, e)
		o.Authorization = a
		f.info.IsStream = a.Stream
	}
	_, err = o.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
	o.Billing.recordBilling(0, nil)
	require.NoError(t, o.Finish(t.Context()))
	s, a := f.o.Service, f.o.Authorization
	var run model.TeamRun
	var task model.TeamTask
	var step model.TeamModelStep
	var claim model.TeamRoleRelayAttempt
	var storedGrant model.TeamGrant
	require.NoError(t, s.DB.First(&run, "id = ?", a.Run.ID).Error)
	require.NoError(t, s.DB.First(&task, "id = ?", a.Task.ID).Error)
	require.NoError(t, s.DB.First(&step, "id = ?", o.Step.ID).Error)
	require.NoError(t, s.DB.First(&claim, "id = ?", step.ID).Error)
	require.NoError(t, s.DB.First(&storedGrant, "id = ?", grant.GrantID).Error)
	require.Equal(t, "paused", run.State)
	require.Equal(t, "unknown", step.State)
	var sent, finished model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ? AND sequence = ?", run.ID, run.EventSequence-1).First(&sent).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND sequence = ?", run.ID, run.EventSequence).First(&finished).Error)
	// Synthetic trusted-adapter evidence; this unit test makes no claim about a
	// real provider. The r69 adapter separately binds actual files and source.
	digest := func(label string) string { return TeamBytesDigest([]byte(label)) }
	p := TeamRoleNotForwardedProof{Schema: "team-report-correction-not-forwarded-evidence/v1", Boundary: "provider-report-shape-before-transport/v1",
		ReportCorrectionID: grant.ReportCorrection.ID, OriginalReportDigest: f.request.ReportDigest, OriginalReportModelStepID: f.request.OriginalModelStepID,
		RunID: run.ID, TaskID: task.ID, StepID: step.ID, ClaimID: claim.ClaimID, GrantID: grant.GrantID, DispatchID: storedGrant.DispatchID,
		ClientInstanceID: run.ClientInstanceID, RoleKey: task.RoleKey, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskVersion: task.Version,
		SourceEventSequence: run.EventSequence, FinishPayloadSHA256: TeamBytesDigest([]byte(finished.Payload)), SentPayloadSHA256: TeamBytesDigest([]byte(sent.Payload)),
		RequestDigest: step.RequestDigest, WireDigest: claim.WireDigest, WireProtocol: claim.WireProtocol, IdempotencyKey: step.IdempotencyKey,
		SentAt: step.SentAt, ObservedAt: time.Now().Unix(), StartedModelSteps: run.StartedModelSteps, TaskStartedModelSteps: task.StartedModelSteps,
		MaxModelSteps: run.MaxModelSteps, TaskMaxModelSteps: task.MaxModelSteps, ReservedQuota: run.ReservedQuota, SettledQuota: run.SettledQuota, MaxCostQuota: run.MaxCostQuota,
		SendIntentRequestSHA256: digest("saved request"), ResponseSHA256: digest("saved local rejection"), ExecutedSourceSHA256: digest("executed wrapper"),
		TerminalSHA256: digest("closed executor and revoked authority"), IdentitySnapshotSHA256: digest("original frozen identity"), RejectionCode: "live_w02_report_request_invalid"}
	return f, grant, o, p
}

func TestTeamReportCorrectionNotForwardedReconcilePreservesConsumptionAndPause(t *testing.T) {
	f, grant, o, p := reportCorrectionNotForwardedFixture(t)
	s, owner := f.o.Service, f.o.Authorization.Owner
	raw, err := common.Marshal(p)
	require.NoError(t, err)
	var consumptionBefore model.TeamReportCorrectionConsumption
	var originalBefore model.TeamModelStep
	var correctionBefore model.TeamReportCorrection
	require.NoError(t, s.DB.First(&consumptionBefore, "id = ?", grant.ReportCorrection.ID).Error)
	require.NoError(t, s.DB.First(&originalBefore, "id = ?", f.request.OriginalModelStepID).Error)
	require.NoError(t, s.DB.First(&correctionBefore, "id = ?", grant.ReportCorrection.ID).Error)
	_, err = s.ReconcileVerifiedRoleNotForwarded(t.Context(), owner, model.TeamDocument(raw), TeamBytesDigest(raw))
	require.Error(t, err, "ordinary pre-intent proof cannot consume report-correction evidence")
	result, err := s.ReconcileVerifiedReportCorrectionNotForwarded(t.Context(), owner, model.TeamDocument(raw), TeamBytesDigest(raw))
	require.NoError(t, err)
	require.Equal(t, "team-report-correction-not-forwarded-reconciliation/v1", result.Schema)
	require.Equal(t, grant.ReportCorrection.ID, result.ReportCorrectionID)
	require.Equal(t, "await_explicit_report_only_successor", result.NextAction)
	repeat, err := s.ReconcileVerifiedReportCorrectionNotForwarded(t.Context(), owner, model.TeamDocument(raw), TeamBytesDigest(raw))
	require.NoError(t, err)
	require.True(t, repeat.AlreadyReconciled)
	require.Equal(t, result.ReceiptSequence, repeat.ReceiptSequence)
	var run model.TeamRun
	var step model.TeamModelStep
	var consumptionAfter model.TeamReportCorrectionConsumption
	var originalAfter model.TeamModelStep
	var correctionAfter model.TeamReportCorrection
	require.NoError(t, s.DB.First(&run, "id = ?", p.RunID).Error)
	require.NoError(t, s.DB.First(&step, "id = ?", o.Step.ID).Error)
	require.NoError(t, s.DB.First(&consumptionAfter, "id = ?", grant.ReportCorrection.ID).Error)
	require.NoError(t, s.DB.First(&originalAfter, "id = ?", f.request.OriginalModelStepID).Error)
	require.NoError(t, s.DB.First(&correctionAfter, "id = ?", grant.ReportCorrection.ID).Error)
	require.Equal(t, "paused", run.State)
	require.Equal(t, p.StartedModelSteps, run.StartedModelSteps)
	require.Equal(t, p.SettledQuota, run.SettledQuota)
	require.Zero(t, run.ReservedQuota)
	require.Equal(t, "failed", step.State)
	require.Equal(t, consumptionBefore, consumptionAfter)
	require.Equal(t, originalBefore, originalAfter)
	require.Equal(t, correctionBefore, correctionAfter)
	var events []model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ? AND sequence >= ?", run.ID, p.SourceEventSequence-1).Order("sequence").Find(&events).Error)
	require.Len(t, events, 3)
	require.Equal(t, p.FinishPayloadSHA256, TeamBytesDigest([]byte(events[1].Payload)))
	require.Equal(t, "task.report_correction_transport_reconciled", events[2].Kind)
	consumed, err := teamReportCorrectionConsumedTx(s.DB, grant.ReportCorrection.ID)
	require.NoError(t, err)
	require.True(t, consumed, "reconciliation cannot restore ordinary renewal permission")
	_, err = resumeCorrectionFixture(f, grant, strings.Repeat("e5", 32), designAckValidationContext(t, owner, f.body))
	require.Error(t, err)
}

func TestTeamReportCorrectionNotForwardedRejectsConflictingEvidence(t *testing.T) {
	for _, name := range []string{"wrong_owner", "wrong_correction", "changed_report", "changed_original", "changed_request", "wrong_boundary", "wrong_hash", "known_response", "other_unknown", "unknown_tool", "changed_consumption", "different_repeat"} {
		t.Run(name, func(t *testing.T) {
			f, grant, o, p := reportCorrectionNotForwardedFixture(t)
			s, owner := f.o.Service, f.o.Authorization.Owner
			switch name {
			case "wrong_owner":
				owner.UserID++
			case "wrong_correction":
				p.ReportCorrectionID = "foreign-correction"
			case "changed_report":
				p.OriginalReportDigest = strings.Repeat("a", 64)
			case "changed_original":
				p.OriginalReportModelStepID = "foreign-original"
			case "changed_request":
				p.RequestDigest = strings.Repeat("b", 64)
			case "wrong_boundary":
				p.Boundary = "provider-role-proof-before-intent-and-forward/v1"
			case "known_response":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", o.Step.ID).Update("response_json", `{}`).Error)
			case "other_unknown":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: p.RunID, TaskID: "other", Sequence: 99, State: "unknown", IdempotencyKey: "other-unknown"}).Error)
			case "unknown_tool":
				require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: common.GetUUID(), RunID: p.RunID, TaskID: p.TaskID, GrantID: grant.GrantID, State: "unknown"}).Error)
			case "changed_consumption":
				require.NoError(t, s.DB.Model(&model.TeamReportCorrectionConsumption{}).Where("id = ?", grant.ReportCorrection.ID).Update("model_step_id", "foreign-step").Error)
			case "different_repeat":
				raw, e := common.Marshal(p)
				require.NoError(t, e)
				_, e = s.ReconcileVerifiedReportCorrectionNotForwarded(t.Context(), owner, model.TeamDocument(raw), TeamBytesDigest(raw))
				require.NoError(t, e)
				p.ExecutedSourceSHA256 = strings.Repeat("c", 64)
			}
			raw, err := common.Marshal(p)
			require.NoError(t, err)
			digest := TeamBytesDigest(raw)
			if name == "wrong_hash" {
				digest = strings.Repeat("d", 64)
			}
			_, err = s.ReconcileVerifiedReportCorrectionNotForwarded(t.Context(), owner, model.TeamDocument(raw), digest)
			require.Error(t, err)
		})
	}
}
