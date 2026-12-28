package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

type continuationReviewFixture struct {
	s            TeamRunService
	owner        TeamOwner
	run          model.TeamRun
	source       model.TeamTask
	reviewer     model.TeamTask
	submission   model.TeamRoleSubmission
	bundle       model.TeamRoleBundleRecord
	continuation model.TeamContextContinuation
	obligation   model.TeamContextContinuationObligation
}

// Establish the source through actual submission and local ACK. The explicitly
// seeded continuation below is an authorization-boundary fixture, not evidence
// that the registry/bootstrap/planner product chain has been exercised.
func newContinuationReviewFixture(t *testing.T, advance bool) *continuationReviewFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamContextContinuation{}))
	accepted, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
	f := &continuationReviewFixture{s: s, owner: owner}
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&f.source).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "test").First(&f.reviewer).Error)
	grant, err := s.IssueGrant(ctx, owner, accepted.RunID, f.source.ID, "client1")
	require.NoError(t, err)
	op := teamRecordedTestOperation(t, s, owner, grant, "continuation-source-self-test")
	candidate := completeTeamRoleFixture(t, s, owner, grant, op, "continuation-source-delivery")
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	require.NoError(t, s.DB.First(&f.run, "id = ?", accepted.RunID).Error)
	require.NoError(t, s.DB.First(&f.source, "id = ?", f.source.ID).Error)
	require.NoError(t, s.DB.Where("task_id = ?", f.source.ID).First(&f.submission).Error)
	require.NoError(t, s.DB.Where("task_id = ?", f.source.ID).First(&f.bundle).Error)
	require.Equal(t, "handed_off", f.source.State)
	require.Equal(t, "locally_committed", f.submission.State)
	if !advance {
		require.NoError(t, s.DB.First(&f.reviewer, "id = ?", f.reviewer.ID).Error)
		return f
	}

	oldReviewerID := f.reviewer.ID
	f.run.Version++
	f.run.WorkerEpoch++
	f.run.ContextContinuationID = common.GetUUID()
	require.NoError(t, s.DB.Save(&f.run).Error)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", oldReviewerID).Update("state", "canceled").Error)
	f.reviewer.ID = common.GetUUID()
	f.reviewer.PlanVersion = f.run.Version
	f.reviewer.WorkerEpoch = f.run.WorkerEpoch
	f.reviewer.State = "ready"
	require.NoError(t, s.DB.Create(&f.reviewer).Error)
	require.NoError(t, s.DB.Create(&model.TeamTaskDependency{RunID: f.run.ID, TaskID: f.reviewer.ID, DependsOnID: f.source.ID}).Error)
	decoded, err := decodeTeamRoleBundle(f.bundle)
	require.NoError(t, err)
	specDigest, err := TeamJSONDigest([]byte(f.source.Specification))
	require.NoError(t, err)
	f.obligation = model.TeamContextContinuationObligation{
		TaskID: f.source.ID, TaskKey: f.source.TaskKey, RoleKey: f.source.RoleKey,
		TaskState: f.source.State, SpecificationDigest: specDigest,
		SourcePlanVersion: f.source.PlanVersion, SubmissionID: f.submission.ID, SubmissionState: f.submission.State,
		ResultDigest: f.submission.ResultDigest, SourceBundleID: f.bundle.ID,
		SourceBundleDigest: f.bundle.Digest, AcceptanceOwner: f.source.AcceptanceOwner,
		AcceptanceIDs: append([]string(nil), decoded.AcceptanceIDs...),
	}
	obligations, err := common.Marshal([]model.TeamContextContinuationObligation{f.obligation})
	require.NoError(t, err)
	bindings, err := common.Marshal([]model.TeamContextContinuationReviewBinding{{SourceTaskID: f.source.ID, ReviewTaskID: f.reviewer.ID}})
	require.NoError(t, err)
	f.continuation = model.TeamContextContinuation{
		ID: f.run.ContextContinuationID, RunID: f.run.ID,
		TriggerCandidateID: candidate.ID, CommittedReceiptID: f.run.InputSnapshotID,
		RegistryDigest:    TeamBytesDigest([]byte("continuation authorization fixture")),
		SourcePlanVersion: f.source.PlanVersion, TargetPlanVersion: f.run.Version,
		ObligationsJSON: model.TeamDocument(obligations), ReviewBindingsJSON: model.TeamDocument(bindings),
		State: "accepted", CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
	}
	require.NoError(t, s.DB.Create(&f.continuation).Error)
	return f
}

func TestTeamContextContinuationReviewPreservesSameVersionCompatibility(t *testing.T) {
	f := newContinuationReviewFixture(t, false)
	bundle, row, err := readTeamReviewSourceBundle(f.s.DB, f.run, f.reviewer, f.source)
	require.NoError(t, err)
	require.Equal(t, f.bundle.ID, row.ID)
	require.Equal(t, f.bundle.Digest, bundle.Digest)
	require.Empty(t, f.run.ContextContinuationID)
}

func TestTeamContextContinuationReviewReadsOnlyAcceptedOriginalSource(t *testing.T) {
	f := newContinuationReviewFixture(t, true)
	bundle, row, err := readTeamReviewSourceBundle(f.s.DB, f.run, f.reviewer, f.source)
	require.NoError(t, err)
	require.Equal(t, f.bundle.ID, row.ID)
	require.Equal(t, f.bundle.Content, row.Content)
	require.Equal(t, f.bundle.Digest, bundle.Digest)
	require.Equal(t, f.source.PlanVersion, row.RunVersion)
	require.NotEqual(t, f.run.Version, row.RunVersion)
	require.Equal(t, f.source.WorkerEpoch, row.WorkerEpoch)
	require.Equal(t, f.bundle.InputSnapshotID, bundle.InputSnapshotID)
	_, _, err = readTeamBundle(f.s.DB, f.run, f.source)
	require.Error(t, err, "review authorization must not reactivate stale execution bundles")
	var source model.TeamTask
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
	require.NoError(t, f.s.DB.First(&submission, "id = ?", f.submission.ID).Error)
	require.Equal(t, f.source, source)
	require.Equal(t, f.submission, submission)
}

func TestTeamContextContinuationReviewRejectsUnmappedOrChangedSource(t *testing.T) {
	for _, scenario := range []string{
		"no_continuation", "unaccepted", "forged_edge_only", "other_reviewer",
		"wrong_target_version", "wrong_source_version", "wrong_acceptance_owner",
		"wrong_result_digest", "wrong_bundle_digest", "wrong_specification_digest", "wrong_acceptance_ids",
	} {
		t.Run(scenario, func(t *testing.T) {
			f := newContinuationReviewFixture(t, true)
			switch scenario {
			case "no_continuation":
				f.run.ContextContinuationID = ""
			case "unaccepted":
				f.continuation.State = "planning"
			case "forged_edge_only":
				f.continuation.ReviewBindingsJSON = "[]"
			case "other_reviewer":
				f.reviewer.ID = common.GetUUID()
			case "wrong_target_version":
				f.continuation.TargetPlanVersion++
			case "wrong_source_version":
				f.obligation.SourcePlanVersion++
			case "wrong_acceptance_owner":
				f.obligation.AcceptanceOwner = model.TeamRoleAssistant
			case "wrong_result_digest":
				f.obligation.ResultDigest = TeamBytesDigest([]byte("another delivery"))
			case "wrong_bundle_digest":
				f.obligation.SourceBundleDigest = TeamBytesDigest([]byte("another bundle"))
			case "wrong_specification_digest":
				f.obligation.SpecificationDigest = TeamBytesDigest([]byte("another assignment"))
			case "wrong_acceptance_ids":
				f.obligation.AcceptanceIDs = []string{"unrelated-acceptance"}
			}
			raw, err := common.Marshal([]model.TeamContextContinuationObligation{f.obligation})
			require.NoError(t, err)
			f.continuation.ObligationsJSON = model.TeamDocument(raw)
			require.NoError(t, f.s.DB.Save(&f.continuation).Error)
			_, _, err = readTeamReviewSourceBundle(f.s.DB, f.run, f.reviewer, f.source)
			require.Error(t, err, "a dependency edge or current ownership alone must not authorize old work")
		})
	}
}

func TestTeamContextContinuationCompletionCannotOmitOldSubmission(t *testing.T) {
	f := newContinuationReviewFixture(t, true)
	finalizer := f.reviewer
	finalizer.ID, finalizer.TaskKey, finalizer.RoleKey = common.GetUUID(), "continuation-final", model.TeamRoleAssistant
	finalizer.State = "running"
	require.NoError(t, f.s.DB.Create(&finalizer).Error)
	require.NoError(t, f.s.DB.Model(&f.reviewer).Update("state", "succeeded").Error)
	requireTeamContextError(t, teamProjectCompletionGate(f.s.DB, f.run, finalizer.ID, "running"), "team_project_not_ready")
	// Changing a task flag does not create independent acceptance or complete
	// the locally committed submission retained by the continuation.
	require.NoError(t, f.s.DB.Model(&f.source).Update("state", "succeeded").Error)
	requireTeamContextError(t, teamProjectCompletionGate(f.s.DB, f.run, finalizer.ID, "running"), "team_project_not_ready")
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.First(&submission, "id = ?", f.submission.ID).Error)
	require.Equal(t, "locally_committed", submission.State)
}

func TestTeamContextContinuationCompletionFollowsExplicitReplacementChain(t *testing.T) {
	for _, scenario := range []string{"accepted_leaf", "unaccepted_leaf", "missing_mapping", "cycle", "current_finalizer", "other_running_assistant"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, owner, _, receipt := teamRunFixture(t)
			require.NoError(t, s.DB.AutoMigrate(&model.TeamContextContinuation{}))
			accepted, _ := startTeamRun(t, s, owner, receipt)
			var run model.TeamRun
			require.NoError(t, s.DB.First(&run, "id = ?", accepted.RunID).Error)
			run.Version, run.WorkerEpoch, run.State = 3, 3, "running"
			run.ContextContinuationID = common.GetUUID()
			require.NoError(t, s.DB.Save(&run).Error)
			role := model.TeamRoleMainProgram
			if scenario == "current_finalizer" || scenario == "other_running_assistant" {
				role = model.TeamRoleAssistant
			}
			tasks := []model.TeamTask{
				{ID: common.GetUUID(), RunID: run.ID, TaskKey: "original", PlanVersion: 1, WorkerEpoch: 1, RoleKey: role, State: "canceled", Specification: "{}"},
				{ID: common.GetUUID(), RunID: run.ID, TaskKey: "replacement", PlanVersion: 2, WorkerEpoch: 2, RoleKey: role, State: "canceled", Specification: "{}"},
				{ID: common.GetUUID(), RunID: run.ID, TaskKey: "final-replacement", PlanVersion: 3, WorkerEpoch: 3, RoleKey: role, State: "succeeded", Specification: "{}"},
			}
			if scenario == "unaccepted_leaf" {
				tasks[2].State = "handed_off"
			}
			if scenario == "current_finalizer" || scenario == "other_running_assistant" {
				tasks[2].State = "running"
			}
			require.NoError(t, s.DB.Create(&tasks).Error)
			finalizer := model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "finalizer", PlanVersion: 3, WorkerEpoch: 3, RoleKey: model.TeamRoleAssistant, State: "running"}
			if scenario == "current_finalizer" {
				finalizer = tasks[2]
				// The ordinary project gate still needs another accepted current
				// task; inheriting the finalizer never skips that existing rule.
				require.NoError(t, s.DB.Create(&model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "accepted-current-work", PlanVersion: 3, WorkerEpoch: 3, RoleKey: model.TeamRoleMainProgram, State: "succeeded"}).Error)
			} else {
				require.NoError(t, s.DB.Create(&finalizer).Error)
			}
			for i := 0; i < 2; i++ {
				obligation := model.TeamContextContinuationObligation{
					TaskID: tasks[i].ID, TaskKey: tasks[i].TaskKey, RoleKey: tasks[i].RoleKey,
					TaskState: "pending", SpecificationDigest: TeamBytesDigest([]byte("{}")),
					SourcePlanVersion: tasks[i].PlanVersion, AcceptanceOwner: model.TeamRoleRegressionTesting,
					AcceptanceIDs: []string{"accept-reassigned-work"},
				}
				obligations, err := common.Marshal([]model.TeamContextContinuationObligation{obligation})
				require.NoError(t, err)
				bindings := []model.TeamContextContinuationReviewBinding{{SourceTaskID: tasks[i].ID, ReplacementTaskID: tasks[i+1].ID}}
				if i == 1 && scenario == "missing_mapping" {
					bindings = nil
				}
				if i == 1 && scenario == "cycle" {
					bindings[0].ReplacementTaskID = tasks[0].ID
				}
				raw, err := common.Marshal(bindings)
				require.NoError(t, err)
				id := common.GetUUID()
				if i == 1 {
					id = run.ContextContinuationID
				}
				row := model.TeamContextContinuation{ID: id, RunID: run.ID, TriggerCandidateID: common.GetUUID(), CommittedReceiptID: run.InputSnapshotID,
					RegistryDigest: TeamBytesDigest([]byte("replacement fixture")), SourcePlanVersion: int64(i + 1), TargetPlanVersion: int64(i + 2),
					State: "accepted", ObligationsJSON: model.TeamDocument(obligations), ReviewBindingsJSON: model.TeamDocument(raw)}
				require.NoError(t, s.DB.Create(&row).Error)
			}
			err := teamProjectCompletionGate(s.DB, run, finalizer.ID, "running")
			if scenario == "accepted_leaf" || scenario == "current_finalizer" {
				require.NoError(t, err, "a completed explicit successor must resolve historical canceled assignments")
			} else {
				require.Error(t, err, "cancellation, unrelated running work, or a cyclic/missing mapping is not completion")
			}
		})
	}
}

func TestTeamContextContinuationReviewResumesOnlyAfterLastOwnedGapIsResolved(t *testing.T) {
	for _, scenario := range []string{"last_gap_resolved", "another_gap_open", "no_accepted_mapping"} {
		t.Run(scenario, func(t *testing.T) {
			f := newContinuationReviewFixture(t, true)
			require.NoError(t, f.s.DB.Model(&f.source).Update("state", "blocked").Error)
			require.NoError(t, f.s.DB.Model(&f.reviewer).Updates(map[string]any{"state": "pending", "next_action": "wait_dependencies"}).Error)
			gap := model.TeamGap{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.source.ID, GapKey: "prior-input-repaired", State: "resolved", ResolutionTaskID: common.GetUUID(), ResolutionAcceptanceID: common.GetUUID()}
			require.NoError(t, f.s.DB.Create(&gap).Error)
			if scenario == "another_gap_open" {
				require.NoError(t, f.s.DB.Create(&model.TeamGap{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.source.ID, GapKey: "remaining-input", State: "open"}).Error)
			}
			if scenario == "no_accepted_mapping" {
				require.NoError(t, f.s.DB.Model(&f.continuation).Update("review_bindings_json", "[]").Error)
			}
			require.NoError(t, restoreTeamContinuationReviewAfterRepair(f.s.DB, f.run, []string{gap.ID}))
			require.NoError(t, f.s.DB.First(&f.source, "id = ?", f.source.ID).Error)
			require.NoError(t, f.s.DB.First(&f.reviewer, "id = ?", f.reviewer.ID).Error)
			require.NoError(t, f.s.DB.First(&f.submission, "id = ?", f.submission.ID).Error)
			if scenario == "last_gap_resolved" {
				require.Equal(t, "handed_off", f.source.State)
				require.Equal(t, "ready", f.reviewer.State)
			} else {
				require.Equal(t, "blocked", f.source.State)
				require.Equal(t, "pending", f.reviewer.State)
			}
			require.Equal(t, "locally_committed", f.submission.State, "gap resolution must not accept the source delivery")
			var acceptances int64
			require.NoError(t, f.s.DB.Model(&model.TeamSemanticAcceptance{}).Where("submission_id = ?", f.submission.ID).Count(&acceptances).Error)
			require.Zero(t, acceptances)
		})
	}
}

func TestTeamContextContinuationReviewAcceptsOriginalImageWithCurrentReviewer(t *testing.T) {
	ctx := context.Background()
	f := newImageVerificationFixtureConfigured(t, true, false, true, false)
	require.NoError(t, f.s.DB.AutoMigrate(&model.TeamContextContinuation{}))
	var run model.TeamRun
	var sourceRow model.TeamRoleBundleRecord
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.source.RunID).Error)
	require.NoError(t, f.s.DB.First(&f.source, "id = ?", f.source.ID).Error)
	require.NoError(t, f.s.DB.Where("task_id = ?", f.source.ID).First(&sourceRow).Error)
	require.NoError(t, f.s.DB.Where("task_id = ?", f.source.ID).First(&submission).Error)
	sourceBundle, err := decodeTeamRoleBundle(sourceRow)
	require.NoError(t, err)
	require.Equal(t, "handed_off", f.source.State)
	oldReviewerID := f.review.ID
	run.Version++
	run.WorkerEpoch++
	run.ContextContinuationID = common.GetUUID()
	require.NoError(t, f.s.DB.Save(&run).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", run.ID, "active").Update("state", "revoked").Error)
	require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", oldReviewerID).Update("state", "canceled").Error)
	f.review.ID, f.review.TaskKey = common.GetUUID(), "continued-image-review"
	f.review.PlanVersion, f.review.WorkerEpoch, f.review.State = run.Version, run.WorkerEpoch, "ready"
	var spec dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(f.review.Specification), &spec))
	spec.TaskKey = f.review.TaskKey
	spec.InputRefs = []string{"continuation:" + f.source.ID}
	spec.InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: "continuation:" + f.source.ID}}
	spec.Dependencies = nil
	specJSON, err := common.Marshal(spec)
	require.NoError(t, err)
	f.review.Specification = model.TeamDocument(specJSON)
	require.NoError(t, f.s.DB.Create(&f.review).Error)
	require.NoError(t, f.s.DB.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: f.review.ID, DependsOnID: f.source.ID}).Error)
	sourceSpecDigest, err := TeamJSONDigest([]byte(f.source.Specification))
	require.NoError(t, err)
	obligations, err := common.Marshal([]model.TeamContextContinuationObligation{{
		TaskID: f.source.ID, TaskKey: f.source.TaskKey, RoleKey: f.source.RoleKey, TaskState: f.source.State,
		SpecificationDigest: sourceSpecDigest, SourcePlanVersion: f.source.PlanVersion,
		SubmissionID: submission.ID, SubmissionState: submission.State, ResultDigest: submission.ResultDigest,
		SourceBundleID: sourceRow.ID, SourceBundleDigest: sourceRow.Digest,
		AcceptanceOwner: f.source.AcceptanceOwner, AcceptanceIDs: sourceBundle.AcceptanceIDs,
	}})
	require.NoError(t, err)
	bindings, err := common.Marshal([]model.TeamContextContinuationReviewBinding{{SourceTaskID: f.source.ID, ReviewTaskID: f.review.ID}})
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Create(&model.TeamContextContinuation{ID: run.ContextContinuationID, RunID: run.ID,
		TriggerCandidateID: submission.CandidateID, CommittedReceiptID: run.InputSnapshotID,
		RegistryDigest:    TeamBytesDigest([]byte("image review mapping fixture")),
		SourcePlanVersion: f.source.PlanVersion, TargetPlanVersion: run.Version, State: "accepted",
		ObligationsJSON: model.TeamDocument(obligations), ReviewBindingsJSON: model.TeamDocument(bindings),
	}).Error)
	f.bundle, err = f.s.PrepareRoleBundleFromPlan(ctx, f.owner, run.ID, f.review.ID, "continued-image-review-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.Len(t, f.bundle.ReviewTargets, 1)
	var selected []TeamRoleInput
	for _, input := range f.bundle.Inputs {
		if strings.HasPrefix(input.Key, "image_verification_") {
			selected = append(selected, input)
		}
	}
	require.Len(t, selected, 1)
	f.binding = selected[0]
	binding, _, err := parseTeamImageVerificationBinding([]byte(f.binding.Body))
	require.NoError(t, err)
	require.Equal(t, run.Version, binding.PlanVersion, "the verification operation belongs to the current reviewer")
	require.Equal(t, sourceRow.InputSnapshotID, binding.SpecOrigin.ContextReceiptID)
	require.Equal(t, sourceRow.Digest, binding.Target.SourceBundleDigest)
	require.Equal(t, submission.ID, binding.Target.SubmissionID)
	require.NotEqual(t, sourceRow.RunVersion, binding.PlanVersion)
	f.request = mustImageEvidenceJSON(t, teamImageVerificationArgs{SpecPath: binding.Spec.Path, SpecSHA256: binding.Spec.SHA256, SubmissionID: submission.ID})
	var result map[string]any
	require.NoError(t, common.Unmarshal(f.result, &result))
	result["facts"].(map[string]any)["binding_digest"] = f.binding.Digest
	f.result = mustImageEvidenceJSON(t, result)
	f.grant, err = f.s.IssueGrant(ctx, f.owner, run.ID, f.review.ID, "client1")
	require.NoError(t, err)
	op := recordTypedImageVerification(t, f, "")
	facts, err := teamRoleFacts(f.s.DB, f.review, *f.bundle)
	require.NoError(t, err)
	require.Len(t, facts, 1)
	require.Equal(t, "pass", facts[0].TestOutcome)
	require.Equal(t, sourceBundle.AcceptanceIDs, facts[0].AcceptanceIDs)
	decision, step := typedImageReviewDecision(t, f, op, "accept")
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, run.ID, f.review.ID, step.ID, decision))
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, run.ID, f.review.ID, step.ID, decision))
	var committedSource model.TeamTask
	var retainedRow model.TeamRoleBundleRecord
	require.NoError(t, f.s.DB.First(&committedSource, "id = ?", f.source.ID).Error)
	require.NoError(t, f.s.DB.First(&retainedRow, "id = ?", sourceRow.ID).Error)
	require.NoError(t, f.s.DB.First(&submission, "id = ?", submission.ID).Error)
	require.Equal(t, "succeeded", committedSource.State)
	require.Equal(t, "accepted", submission.State)
	require.Equal(t, f.source.PlanVersion, committedSource.PlanVersion)
	require.Equal(t, f.source.WorkerEpoch, committedSource.WorkerEpoch)
	require.Equal(t, sourceRow, retainedRow, "acceptance cannot rewrite original source bundle or source identity")
	var accepted int64
	require.NoError(t, f.s.DB.Model(&model.TeamSemanticAcceptance{}).Where("submission_id = ?", submission.ID).Count(&accepted).Error)
	require.EqualValues(t, 1, accepted)
}

func TestTeamContextContinuationCompletionKeepsRejectedSourceUntilIndependentRepair(t *testing.T) {
	ctx := context.Background()
	f := newContinuationReviewFixture(t, true)
	freezeTeamTestBundle(t, f.s, f.owner, f.reviewer)
	grant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, f.reviewer.ID, "client1")
	require.NoError(t, err)
	failed, err := f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", "continued-regression-failed", "exec", mustImageEvidenceJSON(t, map[string]any{"cmd": "fixture regression"}))
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, failed.ID, "client1", mustImageEvidenceJSON(t, map[string]any{"stdout": "fixture discovered a defect", "exit_code": 1, "test_outcome": "fail", "acceptance_ids": []string{"accept1"}}), "completed"))
	decision := mustImageEvidenceJSON(t, TeamReviewDecision{SubmissionID: f.submission.ID, ResultDigest: f.submission.ResultDigest, Decision: "needs_revision", EvidenceRefs: []string{"operation:" + failed.ID}, Reason: "Actual independent regression found an unresolved defect"})
	step := teamCompletedJSONStep(t, f.s, f.owner, grant, "reject-original-delivery", decision)
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, f.reviewer.ID, step.ID, decision))
	var gap model.TeamGap
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_id = ? AND kind = ?", f.run.ID, f.source.ID, "acceptance_failed").First(&gap).Error)
	require.Equal(t, "open", gap.State)
	require.NoError(t, f.s.DB.First(&f.submission, "id = ?", f.submission.ID).Error)
	require.Equal(t, "needs_revision", f.submission.State)

	// The first accepted continuation remains a truthful snapshot taken before
	// rejection. A later repair must resolve that obligation as well as its own.
	require.Equal(t, "locally_committed", f.obligation.SubmissionState)
	require.NoError(t, f.s.DB.First(&f.run, "id = ?", f.run.ID).Error)
	f.run.Version++
	f.run.WorkerEpoch++
	f.run.ContextContinuationID = common.GetUUID()
	require.NoError(t, f.s.DB.Save(&f.run).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", f.run.ID, "active").Update("state", "revoked").Error)
	require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.reviewer.ID).Update("state", "canceled").Error)
	repair := f.source
	repair.ID, repair.TaskKey, repair.State = common.GetUUID(), "repair-original", "ready"
	repair.PlanVersion, repair.WorkerEpoch, repair.StartedModelSteps = f.run.Version, f.run.WorkerEpoch, 0
	repair.ResultJSON, repair.ResultDigest, repair.HandoffFailureCount = "", "", 0
	var spec dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(repair.Specification), &spec))
	spec.TaskKey, spec.ResolvesGapIDs = repair.TaskKey, []string{gap.ID}
	encoded, err := common.Marshal(spec)
	require.NoError(t, err)
	repair.Specification = model.TeamDocument(encoded)
	require.NoError(t, f.s.DB.Create(&repair).Error)
	require.NoError(t, f.s.DB.Model(&gap).Update("resolution_task_id", repair.ID).Error)
	obligation := f.obligation
	obligation.SubmissionState, obligation.TaskState = "needs_revision", "blocked"
	obligations, err := common.Marshal([]model.TeamContextContinuationObligation{obligation})
	require.NoError(t, err)
	bindings, err := common.Marshal([]model.TeamContextContinuationReviewBinding{{SourceTaskID: f.source.ID, ReplacementTaskID: repair.ID}})
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Create(&model.TeamContextContinuation{ID: f.run.ContextContinuationID, RunID: f.run.ID,
		TriggerCandidateID: common.GetUUID(), CommittedReceiptID: f.run.InputSnapshotID,
		RegistryDigest: TeamBytesDigest([]byte("explicit repair mapping fixture")), SourcePlanVersion: f.run.Version - 1, TargetPlanVersion: f.run.Version,
		State: "accepted", ObligationsJSON: model.TeamDocument(obligations), ReviewBindingsJSON: model.TeamDocument(bindings),
	}).Error)
	require.Error(t, teamContinuationCompletionGate(f.s.DB, f.run, "", ""), "an assigned repair is not accepted work")
	freezeTeamTestBundle(t, f.s, f.owner, repair)
	repairGrant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, repair.ID, "client1")
	require.NoError(t, err)
	repairOp := teamRecordedTestOperation(t, f.s, f.owner, repairGrant, "repair-self-test")
	candidate := completeTeamRoleFixture(t, f.s, f.owner, repairGrant, repairOp, "repair-delivery")
	contexts := TeamContextService{DB: f.s.DB}
	commitTeamRoleCandidate(t, f.s, contexts, f.owner, candidate)
	require.Error(t, teamContinuationCompletionGate(f.s.DB, f.run, "", ""), "a local repair ACK is not independent acceptance")
	verifier := f.reviewer
	verifier.ID, verifier.TaskKey, verifier.State = common.GetUUID(), "repair-verification", "ready"
	verifier.PlanVersion, verifier.WorkerEpoch, verifier.StartedModelSteps = f.run.Version, f.run.WorkerEpoch, 0
	require.NoError(t, f.s.DB.Create(&verifier).Error)
	require.NoError(t, f.s.DB.Create(&model.TeamTaskDependency{RunID: f.run.ID, TaskID: verifier.ID, DependsOnID: repair.ID}).Error)
	freezeTeamTestBundle(t, f.s, f.owner, verifier)
	verifierGrant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, verifier.ID, "client1")
	require.NoError(t, err)
	verification := teamRecordedTestOperation(t, f.s, f.owner, verifierGrant, "independent-repair-test")
	reviewTeamRoleFixture(t, f.s, f.owner, verifierGrant, repair.ID, verification.ID, "accept-repair")
	require.NoError(t, f.s.DB.First(&gap, "id = ?", gap.ID).Error)
	require.Equal(t, "resolved", gap.State)
	require.Equal(t, repair.ID, gap.ResolutionTaskID)
	require.NotEmpty(t, gap.ResolutionAcceptanceID)
	require.NoError(t, teamContinuationCompletionGate(f.s.DB, f.run, "", ""), "verified replacement resolves both frozen snapshots of the original rejected submission")
	require.NoError(t, f.s.DB.First(&f.submission, "id = ?", f.submission.ID).Error)
	require.Equal(t, "needs_revision", f.submission.State)
	var rejection model.TeamSemanticAcceptance
	require.NoError(t, f.s.DB.Where("submission_id = ?", f.submission.ID).First(&rejection).Error)
	require.Equal(t, "needs_revision", rejection.Decision)
	require.Equal(t, step.ID, rejection.ModelStepID)
}
