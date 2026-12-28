package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func plannedAcceptanceRecoveryFixture(t *testing.T) (TeamRunService, TeamOwner, model.TeamRoleSubmission) {
	t.Helper()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	accepted, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
	var source model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&source).Error)
	grant, err := s.IssueGrant(t.Context(), owner, source.RunID, source.ID, "client1")
	require.NoError(t, err)
	op := teamRecordedTestOperation(t, s, owner, grant, "recorded-source")
	prepared, err := s.ReadRoleBundle(t.Context(), owner, source.RunID, source.ID)
	require.NoError(t, err)
	report := dto.TeamRoleResult{SchemaVersion: 1, TaskID: source.ID, RoleKey: source.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "delivered", Summary: "Original delivered source with pending independent review", NextRecipient: model.TeamRoleRegressionTesting, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, RemainingWork: []dto.TeamRoleRemainingWork{{Description: "Existing independent review", ResponsibilityKind: "independent_regression_verification", NextAction: "Run the existing verification and report its real decision"}}}
	body, err := common.Marshal(report)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, "original-report", body)
	candidate, err := s.SubmitRoleResult(t.Context(), owner, source.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	// Test-only historical import: recreate the pre-fix misclassification, then
	// use actual coordination/planner services for every version/accounting step.
	require.NoError(t, s.DB.Model(&model.TeamGap{}).Where("task_id = ?", source.ID).Updates(map[string]any{"kind": "remaining_work", "resolution_owner": model.TeamRoleMainProgram, "resolution_task_id": ""}).Error)
	require.NoError(t, s.DB.Model(&source).Updates(map[string]any{"state": "blocked", "waiting_reason": "open_gaps"}).Error)
	_, err = s.ReplanForOpenGaps(t.Context(), owner, source.RunID)
	require.NoError(t, err)
	require.NoError(t, s.ReconcileQuiescence(t.Context(), owner, source.RunID, "client1"))
	planner := TeamPlannerService{DB: s.DB}
	attempt, _, err := planner.Prepare(t.Context(), owner, source.RunID, "historical-planner")
	require.NoError(t, err)
	claimed, err := planner.Claim(t.Context(), attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, planner.Reserve(t.Context(), *attempt, 500))
	require.NoError(t, planner.BeginSend(t.Context(), *attempt, "responses", strings.Repeat("a", 64)))
	require.NoError(t, s.DB.First(attempt, "id = ?", attempt.ID).Error)
	require.NoError(t, planner.Finish(t.Context(), *attempt, nil, false, true, 0))
	provenance := model.TeamDocument(`{"schema":"team-planner-presend-evidence/v1","source":"fixture original pre-network rejection"}`)
	seq, err := planner.ImportVerifiedPreSendRejection(t.Context(), *attempt, TeamPlannerUnsentEvidence{Source: "verified_historical_transport", EvidenceDigest: TeamBytesDigest([]byte(provenance)), BoundaryDigest: strings.Repeat("b", 64), RejectionCode: "scope_stopped", ObservedAt: time.Now().Unix(), Provenance: provenance})
	require.NoError(t, err)
	_, err = planner.ReconcileUnsent(t.Context(), attempt.ID, seq)
	require.NoError(t, err)
	_, err = planner.ResumeReconciledPlanner(t.Context(), owner, source.RunID, attempt.ID, seq, "fixture-recovery")
	require.NoError(t, err)
	var submission model.TeamRoleSubmission
	require.NoError(t, s.DB.Where("task_id = ?", source.ID).First(&submission).Error)
	return s, owner, submission
}

func TestTeamPlannedAcceptanceRecoveryPreservesCommittedSourceAndAccounting(t *testing.T) {
	s, owner, submission := plannedAcceptanceRecoveryFixture(t)
	before, err := s.Read(t.Context(), owner, submission.RunID)
	require.NoError(t, err)
	require.NoError(t, s.RestoreCommittedPlannedAcceptance(t.Context(), owner, submission.RunID, submission.ID, submission.ResultDigest, "fixture-recovery"))
	require.NoError(t, s.RestoreCommittedPlannedAcceptance(t.Context(), owner, submission.RunID, submission.ID, submission.ResultDigest, "fixture-recovery"))
	var same model.TeamRoleSubmission
	require.NoError(t, s.DB.First(&same, "id = ?", submission.ID).Error)
	assert.Equal(t, submission, same, "original successful report is not rewritten")
	after, err := s.Read(t.Context(), owner, submission.RunID)
	require.NoError(t, err)
	assert.Equal(t, before.Version, after.Version)
	assert.Equal(t, before.WorkerEpoch, after.WorkerEpoch)
	assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, before.SettledQuota, after.SettledQuota)
	assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
	var task model.TeamTask
	var gap model.TeamGap
	require.NoError(t, s.DB.First(&task, "id = ?", submission.TaskID).Error)
	require.NoError(t, s.DB.Where("task_id = ?", task.ID).First(&gap).Error)
	assert.Equal(t, "handed_off", task.State)
	assert.Equal(t, "open", gap.State)
	assert.Equal(t, teamPlannedAcceptanceGap, gap.Kind)
	assert.Equal(t, model.TeamRoleRegressionTesting, gap.ResolutionOwner)
	assert.NotEmpty(t, gap.ResolutionTaskID)
	assert.Empty(t, gap.ResolutionAcceptanceID)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", submission.RunID, "handoff.planned_acceptance_restored").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	var event model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", submission.RunID, "handoff.planned_acceptance_restored").First(&event).Error)
	var audit struct {
		PriorState string          `json:"prior_task_state"`
		PriorGaps  []model.TeamGap `json:"prior_gaps"`
	}
	require.NoError(t, common.Unmarshal([]byte(event.Payload), &audit))
	assert.Equal(t, "blocked", audit.PriorState)
	require.Len(t, audit.PriorGaps, 1)
	assert.Equal(t, "remaining_work", audit.PriorGaps[0].Kind)
	assert.Equal(t, model.TeamRoleMainProgram, audit.PriorGaps[0].ResolutionOwner)
}

func TestTeamPlannedAcceptanceRecoveryCannotBypassOriginalEvidenceOrStops(t *testing.T) {
	for _, mode := range []string{"owner", "digest", "recovery", "user_pause", "real_gap", "report_changed", "missing_original_reviewer"} {
		t.Run(mode, func(t *testing.T) {
			s, owner, submission := plannedAcceptanceRecoveryFixture(t)
			digest, recovery := submission.ResultDigest, "fixture-recovery"
			switch mode {
			case "owner":
				owner.UserID++
			case "digest":
				digest = strings.Repeat("0", 64)
			case "recovery":
				recovery = "other-recovery"
			case "user_pause":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", submission.RunID).Update("state", "paused").Error)
			case "real_gap":
				require.NoError(t, s.DB.Create(&model.TeamGap{ID: common.GetUUID(), RunID: submission.RunID, TaskID: submission.TaskID, GapKey: "actual-defect", Kind: "implementation", State: "open"}).Error)
			case "report_changed":
				require.NoError(t, s.DB.Model(&model.TeamRoleSubmission{}).Where("id = ?", submission.ID).Update("result_json", `{}`).Error)
			case "missing_original_reviewer":
				require.NoError(t, s.DB.Where("run_id = ? AND depends_on_id = ?", submission.RunID, submission.TaskID).Delete(&model.TeamTaskDependency{}).Error)
			}
			require.Error(t, s.RestoreCommittedPlannedAcceptance(t.Context(), owner, submission.RunID, submission.ID, digest, recovery))
			var source model.TeamTask
			require.NoError(t, s.DB.First(&source, "id = ?", submission.TaskID).Error)
			assert.Equal(t, "blocked", source.State)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", submission.RunID, "handoff.planned_acceptance_restored").Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}
