package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// The source is produced through real grant/tool/model-result/submission/ACK
// services. Only the model/tool bytes and a coordinator finding are fixtures;
// no continuation, submission, acceptance or receipt is inserted by this test.
func firstGapContinuationFixture(t *testing.T) (*continuationReviewFixture, model.TeamGap) {
	t.Helper()
	f := newContinuationReviewFixture(t, false)
	require.Empty(t, f.run.ContextContinuationID)
	contexts := TeamContextService{DB: f.s.DB}
	receipt, err := contexts.Read(context.Background(), f.owner, f.run.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
	registry, _, err := teamDocumentRegistryFromHandoff([]byte(envelope.Handoff.Content))
	require.NoError(t, err)
	require.Empty(t, registry, "ordinary historical projects must not need a fabricated document registry")
	require.NoError(t, registerTeamGap(f.s.DB, f.run, f.reviewer, TeamRegisteredGap{
		GapKey: "first-patrol-correction", Kind: "goal_patrol_requirement", MissingItem: "include the real user supplement in independent verification",
		Impact: "the delivered source still needs its independent acceptance", ResolutionOwner: f.reviewer.RoleKey,
		NextAction: "review the original delivery against the supplement", ResumeCondition: "independent acceptance with actual evidence",
		Evidence: []string{"submission:" + f.submission.ID},
	}, time.Now().Unix()))
	var gap model.TeamGap
	require.NoError(t, f.s.DB.Where("run_id = ? AND gap_key = ?", f.run.ID, "first-patrol-correction").First(&gap).Error)
	return f, gap
}

func TestTeamFirstGapContinuationKeepsDeliveredSourceWithoutDocumentRegistry(t *testing.T) {
	ctx := context.Background()
	f, gap := firstGapContinuationFixture(t)
	contexts := TeamContextService{DB: f.s.DB}
	transition, err := f.s.ReplanForOpenGaps(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.Equal(t, "awaiting_quiescence", transition.State)
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.run.ID, "client1"))
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
	require.Equal(t, "handed_off", source.State, "an internal gap replan must retain delivered work awaiting independent acceptance")
	current, err := f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.Equal(t, f.run.Version+1, current.Version)
	require.Equal(t, f.run.WorkerEpoch+1, current.WorkerEpoch)
	require.NotEmpty(t, current.ContextContinuationID)
	var row model.TeamContextContinuation
	require.NoError(t, f.s.DB.First(&row, "id = ?", current.ContextContinuationID).Error)
	require.Equal(t, "gap_replan", row.TriggerKind)
	require.Equal(t, "planning", row.State)
	require.Equal(t, TeamBytesDigest(nil), row.RegistryDigest)
	require.Equal(t, f.run.AcceptedCandidateID, row.TriggerCandidateID)
	require.Equal(t, f.run.InputSnapshotID, row.CommittedReceiptID)
	var savedSubmission model.TeamRoleSubmission
	var savedBundle model.TeamRoleBundleRecord
	require.NoError(t, f.s.DB.First(&savedSubmission, "id = ?", f.submission.ID).Error)
	require.NoError(t, f.s.DB.First(&savedBundle, "id = ?", f.bundle.ID).Error)
	require.Equal(t, f.submission, savedSubmission)
	require.Equal(t, f.bundle, savedBundle)
	require.Equal(t, f.source.PlanVersion, source.PlanVersion)
	require.Equal(t, f.source.ResultDigest, source.ResultDigest)
	var oldGrant model.TeamGrant
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_id = ?", current.ID, source.ID).First(&oldGrant).Error)
	require.Equal(t, "revoked", oldGrant.State)
	_, err = f.s.IssueGrant(ctx, f.owner, current.ID, source.ID, "client1")
	require.Error(t, err, "retaining a delivery cannot reactivate its old execution")
	missingMapping := simpleTeamPlan(current.InputSnapshotID)
	missingMapping.DeferredGapIDs = []string{gap.ID}
	_, err = f.s.ProposePlan(ctx, f.owner, current.ID, current.Version, missingMapping)
	requireTeamContextError(t, err, "team_context_continuation_conflict")

	plan := continuationTestPlan(t, contextOutputFixture{s: f.s, contexts: contexts, owner: f.owner, task: f.source}, row)
	for i := range plan.Tasks {
		if plan.Tasks[i].RoleKey == f.reviewer.RoleKey {
			plan.Tasks[i].ResolvesGapIDs = []string{gap.ID}
			plan.Tasks[i].MaxModelSteps = 2
		}
	}
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant,
		Goal: "confirm the original and corrected obligations", ActivityKind: "handoff", InputRefs: []string{"task:test"}, Dependencies: []string{"test"},
		AcceptanceCriteria: []string{"all deliveries independently accepted"}, MaxModelSteps: 1})
	require.NoError(t, ValidateTeamPlanClosure(plan))
	candidate, err := f.s.ProposePlan(ctx, f.owner, current.ID, current.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, contexts, f.owner, candidate)
	current, err = f.s.Read(ctx, f.owner, current.ID)
	require.NoError(t, err)
	var reviewer model.TeamTask
	require.NoError(t, f.s.DB.Where("run_id = ? AND plan_version = ? AND task_key = ?", current.ID, current.Version, "test").First(&reviewer).Error)
	_, originalBundle, err := readTeamReviewSourceBundle(f.s.DB, *current, reviewer, source)
	require.NoError(t, err)
	require.Equal(t, f.bundle, *originalBundle)
	requireTeamContextError(t, teamContinuationCompletionGate(f.s.DB, *current, "", "running"), "team_project_not_ready")
	freezeTeamTestBundle(t, f.s, f.owner, reviewer)
	grant, err := f.s.IssueGrant(ctx, f.owner, current.ID, reviewer.ID, "client1")
	require.NoError(t, err)
	op := teamRecordedTestOperation(t, f.s, f.owner, grant, "continued-source-review")
	reviewTeamRoleFixture(t, f.s, f.owner, grant, source.ID, op.ID, "continued-source-accepted")
	require.NoError(t, f.s.DB.First(&source, "id = ?", source.ID).Error)
	require.NoError(t, f.s.DB.First(&savedSubmission, "id = ?", savedSubmission.ID).Error)
	require.Equal(t, "succeeded", source.State)
	require.Equal(t, "accepted", savedSubmission.State)
	require.Equal(t, f.submission.ResultJSON, savedSubmission.ResultJSON)
	require.NoError(t, f.s.DB.First(&gap, "id = ?", gap.ID).Error)
	require.Equal(t, "open", gap.State, "the repair's own independent acceptance is still owed")
}

func TestTeamFirstGapContinuationRejectsBrokenDeliveredSubmissionWithoutCanceling(t *testing.T) {
	for _, bad := range []string{"missing", "foreign_run", "uncommitted", "changed_digest"} {
		t.Run(bad, func(t *testing.T) {
			f, _ := firstGapContinuationFixture(t)
			switch bad {
			case "missing":
				require.NoError(t, f.s.DB.Delete(&model.TeamRoleSubmission{}, "id = ?", f.submission.ID).Error)
			case "foreign_run":
				require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("id = ?", f.submission.ID).Update("run_id", common.GetUUID()).Error)
			case "uncommitted":
				require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("id = ?", f.submission.ID).Update("state", "proposed").Error)
			case "changed_digest":
				require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("id = ?", f.submission.ID).Update("result_digest", TeamBytesDigest([]byte("different result"))).Error)
			}
			_, err := f.s.ReplanForOpenGaps(context.Background(), f.owner, f.run.ID)
			requireTeamContextError(t, err, "team_context_continuation_conflict")
			current, err := f.s.Read(context.Background(), f.owner, f.run.ID)
			require.NoError(t, err)
			require.Equal(t, "running", current.State)
			require.Equal(t, f.run.Version, current.Version)
			require.Equal(t, f.run.WorkerEpoch, current.WorkerEpoch)
			require.Empty(t, current.ContextContinuationID)
			var source model.TeamTask
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
			require.Equal(t, "handed_off", source.State)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamCoordinatorTransition{}).Where("run_id = ?", current.ID).Count(&count).Error)
			require.Zero(t, count, "the failed queue rolls back its coordination claim")
		})
	}
}

func TestTeamFirstGapContinuationDoesNotAdoptAnInvalidPreviousPointer(t *testing.T) {
	for _, bad := range []string{"missing", "canceled", "foreign_run", "wrong_version"} {
		t.Run(bad, func(t *testing.T) {
			f, _ := firstGapContinuationFixture(t)
			previous := model.TeamContextContinuation{ID: common.GetUUID(), RunID: f.run.ID, TriggerCandidateID: common.GetUUID(),
				State: "accepted", TargetPlanVersion: f.run.Version}
			if bad == "canceled" {
				previous.State = "canceled"
			}
			if bad == "foreign_run" {
				previous.RunID = common.GetUUID()
			}
			if bad == "wrong_version" {
				previous.TargetPlanVersion++
			}
			if bad != "missing" {
				require.NoError(t, f.s.DB.Create(&previous).Error)
			}
			require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("context_continuation_id", previous.ID).Error)
			_, err := f.s.ReplanForOpenGaps(context.Background(), f.owner, f.run.ID)
			requireTeamContextError(t, err, "team_context_continuation_conflict")
			current, err := f.s.Read(context.Background(), f.owner, f.run.ID)
			require.NoError(t, err)
			require.Equal(t, previous.ID, current.ContextContinuationID)
			require.Equal(t, f.run.Version, current.Version)
			var source model.TeamTask
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
			require.Equal(t, "handed_off", source.State)
		})
	}
}

func TestTeamFirstGapContinuationCancelDoesNotReviveOldWork(t *testing.T) {
	f, _ := firstGapContinuationFixture(t)
	ctx := context.Background()
	_, err := f.s.ReplanForOpenGaps(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	current, err := f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	continuationID := current.ContextContinuationID
	require.NotEmpty(t, continuationID)
	require.NoError(t, f.s.Cancel(ctx, f.owner, f.run.ID))
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.run.ID, "client1"))
	current, err = f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.Equal(t, "canceled", current.State)
	require.Empty(t, current.ContextContinuationID)
	var row model.TeamContextContinuation
	require.NoError(t, f.s.DB.First(&row, "id = ?", continuationID).Error)
	require.Equal(t, "canceled", row.State)
	transition, err := f.s.ReplanForOpenGaps(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.Equal(t, "no_transition", transition.Reason)
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
	require.Equal(t, "canceled", source.State)
	_, err = f.s.IssueGrant(ctx, f.owner, f.run.ID, source.ID, "client1")
	require.Error(t, err)
}

func TestTeamFirstGapContinuationPlannerConsumesActualEmptyRegistry(t *testing.T) {
	f, _ := firstGapContinuationFixture(t)
	ctx := context.Background()
	_, err := f.s.ReplanForOpenGaps(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.run.ID, "client1"))
	require.NoError(t, f.s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	prepared, _, err := (TeamPlannerService{DB: f.s.DB}).Prepare(ctx, f.owner, f.run.ID, "first-gap-planner")
	require.NoError(t, err)
	require.Contains(t, string(prepared.RequestJSON), "context_continuation")
	require.Contains(t, string(prepared.RequestJSON), f.submission.ID)
	require.Contains(t, string(prepared.RequestJSON), f.bundle.Digest)
	require.Contains(t, string(prepared.RequestJSON), TeamBytesDigest(nil))
	var registrations, turns int64
	require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", f.run.ID, "context.document_registered").Count(&registrations).Error)
	require.Zero(t, registrations)
	require.NoError(t, f.s.DB.Model(&model.TeamRunTurn{}).Where("run_id = ?", f.run.ID).Count(&turns).Error)
	require.EqualValues(t, 1, turns, "an internal correction never invents a user turn")
}

func TestTeamFirstGapContinuationWaitsForActualUnknownWork(t *testing.T) {
	f, _ := firstGapContinuationFixture(t)
	ctx := context.Background()
	freezeTeamTestBundle(t, f.s, f.owner, f.reviewer)
	grant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, f.reviewer.ID, "client1")
	require.NoError(t, err)
	op, err := f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", "gap-unknown-review", "exec", []byte(`{"cmd":"independent verification"}`))
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", []byte(`{"state":"unknown"}`), "unknown"))
	_, err = f.s.ReplanForOpenGaps(ctx, f.owner, f.run.ID)
	requireTeamContextError(t, err, "team_operations_pending")
	current, err := f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.Equal(t, f.run.Version, current.Version)
	require.Empty(t, current.ContextContinuationID)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", []byte(`{"exit_code":1,"stderr":"original operation reconciled"}`), "failed"))
	_, err = f.s.ReplanForOpenGaps(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.run.ID, "client1"))
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
	require.Equal(t, "handed_off", source.State)
	_, err = f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", "must-not-reuse-grant", "exec", []byte(`{"cmd":"stale operation"}`))
	requireTeamContextError(t, err, "team_grant_denied")
}

func TestTeamFirstGapContinuationKeepsBlockedLocallyCommittedDelivery(t *testing.T) {
	for _, scenario := range []string{"valid", "missing", "foreign_run", "uncommitted", "changed_digest"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			s, contexts, owner, envelope, receipt := teamRunFixture(t)
			require.NoError(t, s.DB.AutoMigrate(&model.TeamContextContinuation{}))
			accepted, _ := startTeamRun(t, s, owner, receipt)
			acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
			var source model.TeamTask
			require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&source).Error)
			grant, err := s.IssueGrant(ctx, owner, accepted.RunID, source.ID, "client1")
			require.NoError(t, err)
			op := teamRecordedTestOperation(t, s, owner, grant, "partial-self-test")
			prepared, err := s.ReadRoleBundle(ctx, owner, grant.RunID, source.ID)
			require.NoError(t, err)
			result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: source.ID, RoleKey: source.RoleKey,
				ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: prepared.Bundle.InputSnapshotID,
				ActivityKind: prepared.Bundle.ActivityKind, Outcome: "delivered", Summary: "partial delivery with an unresolved requirement",
				NextRecipient: model.TeamRoleAssistant,
				Evidence:      []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}},
				TestResults:   []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + op.ID}},
				Gaps: []dto.TeamRoleGapProposal{{GapKey: "remaining-requirement", Kind: "requirements", MissingItem: "supplemental requirement",
					Impact: "partial work still needs independent verification", NextAction: "record the missing requirement", ResumeCondition: "accepted correction"}}}
			body, err := common.Marshal(result)
			require.NoError(t, err)
			step := teamCompletedJSONStep(t, s, owner, grant, "partial-delivery", body)
			candidate, err := s.SubmitRoleResult(ctx, owner, accepted.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID,
				GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
			require.NoError(t, err)
			commitTeamRoleCandidate(t, s, contexts, owner, candidate)
			require.NoError(t, s.DB.First(&source, "id = ?", source.ID).Error)
			require.Equal(t, "blocked", source.State, "the actual ACK retains open gaps")
			var submission model.TeamRoleSubmission
			require.NoError(t, s.DB.Where("task_id = ?", source.ID).First(&submission).Error)
			require.Equal(t, "locally_committed", submission.State)
			switch scenario {
			case "missing":
				require.NoError(t, s.DB.Delete(&submission).Error)
			case "foreign_run":
				require.NoError(t, s.DB.Model(&submission).Update("run_id", common.GetUUID()).Error)
			case "uncommitted":
				require.NoError(t, s.DB.Model(&submission).Update("state", "proposed").Error)
			case "changed_digest":
				require.NoError(t, s.DB.Model(&submission).Update("result_digest", TeamBytesDigest([]byte("changed"))).Error)
			}
			_, err = s.ReplanForOpenGaps(ctx, owner, accepted.RunID)
			if scenario != "valid" {
				requireTeamContextError(t, err, "team_context_continuation_conflict")
			} else {
				require.NoError(t, err)
				require.NoError(t, s.ReconcileQuiescence(ctx, owner, accepted.RunID, "client1"))
				current, err := s.Read(ctx, owner, accepted.RunID)
				require.NoError(t, err)
				var continuation model.TeamContextContinuation
				require.NoError(t, s.DB.First(&continuation, "id = ?", current.ContextContinuationID).Error)
				obligations, err := readTeamContinuationObligations(continuation)
				require.NoError(t, err)
				var retained *model.TeamContextContinuationObligation
				for i := range obligations {
					if obligations[i].TaskID == source.ID {
						retained = &obligations[i]
					}
				}
				require.NotNil(t, retained)
				require.Equal(t, submission.ID, retained.SubmissionID)
				require.Equal(t, submission.BundleID, retained.SourceBundleID)
				require.Equal(t, submission.ResultDigest, retained.ResultDigest)
				require.Equal(t, "locally_committed", retained.SubmissionState)
				requireTeamContextError(t, teamContinuationCompletionGate(s.DB, *current, "", "running"), "team_project_not_ready")
				_, err = s.IssueGrant(ctx, owner, current.ID, source.ID, "client1")
				require.Error(t, err, "preserving a partial delivery never revives its old grant")
			}
			var after model.TeamTask
			require.NoError(t, s.DB.First(&after, "id = ?", source.ID).Error)
			require.Equal(t, "blocked", after.State)
			require.Equal(t, source.ResultDigest, after.ResultDigest)
			require.Equal(t, source.PlanVersion, after.PlanVersion)
		})
	}
}
