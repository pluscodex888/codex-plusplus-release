package service

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func taskReviewTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "task-review.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.TeamRun{}, &model.TeamTask{}, &model.TeamTaskDependency{}, &model.TeamModelStep{}, &model.TeamRoleSubmission{}, &model.TeamHandoffCandidate{}, &model.TeamContextReceipt{}, &model.TeamTaskResultReviewEpisode{}))
	return db
}
func taskReviewSeed(t *testing.T, db *gorm.DB, start int64) (model.TeamRun, model.TeamTask) {
	t.Helper()
	r := model.TeamRun{ID: "run", OwnerKey: "owner", ProjectID: "project", State: "running", Version: 3, WorkerEpoch: 1}
	require.NoError(t, db.Create(&r).Error)
	task := model.TeamTask{ID: "task", RunID: r.ID, TaskKey: "work", State: "running", PlanVersion: 3, RoleKey: "developer", Ordinal: 5}
	require.NoError(t, db.Create(&task).Error)
	if start > 0 {
		require.NoError(t, db.Create(&model.TeamModelStep{ID: "sent", RunID: r.ID, TaskID: task.ID, GrantID: "grant", IdempotencyKey: "sent", State: "unknown", SentAt: start}).Error)
	}
	return r, task
}
func TestTaskResultReviewFirstResultStrictBoundaryAndRestart(t *testing.T) {
	db := taskReviewTestDB(t)
	_, task := taskReviewSeed(t, db, 1000)
	s := TeamRunService{DB: db}
	r, err := s.ScanTaskResultReviews(context.Background(), 22600, 128)
	require.NoError(t, err)
	require.Zero(t, r.Created)
	r, err = s.ScanTaskResultReviews(context.Background(), 22601, 128)
	require.NoError(t, err)
	require.Equal(t, 1, r.Created)
	var episode model.TeamTaskResultReviewEpisode
	require.NoError(t, db.First(&episode).Error)
	require.Equal(t, int64(1000), episode.StartedAt)
	require.Equal(t, "dispatch_deferred", episode.State)
	require.Equal(t, "team_execution_disabled", episode.ReasonCode)
	require.NoError(t, db.Model(&task).Updates(map[string]any{"plan_version": 4, "updated_at": 23000}).Error)
	require.NoError(t, db.Create(&model.TeamModelStep{ID: "retry", RunID: "run", TaskID: task.ID, GrantID: "retry", IdempotencyKey: "retry", State: "sent", SentAt: 23000}).Error)
	require.NoError(t, db.Create(&model.TeamModelStep{ID: "other", RunID: "run", TaskID: "other", GrantID: "other", IdempotencyKey: "other", State: "completed", SentAt: 23000, UpdatedAt: 23000}).Error)
	r, err = (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 24000, 128)
	require.NoError(t, err)
	require.Zero(t, r.Created)
	var count int64
	require.NoError(t, db.Model(&model.TeamTaskResultReviewEpisode{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
	require.NoError(t, db.First(&task, "id = ?", task.ID).Error)
	require.Equal(t, int64(1000), task.FirstStartedAt)
	require.Equal(t, 2, task.AttemptCount)
}
func TestTaskResultReviewUnknownDoesNotUseCreatedOrCompletedTime(t *testing.T) {
	db := taskReviewTestDB(t)
	_, task := taskReviewSeed(t, db, 0)
	require.NoError(t, db.Model(&task).Updates(map[string]any{"created_at": 1, "updated_at": 50000}).Error)
	require.NoError(t, db.Create(&model.TeamModelStep{ID: "historical", RunID: "run", TaskID: task.ID, IdempotencyKey: "historical", State: "completed", CreatedAt: 100, UpdatedAt: 200}).Error)
	r, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 50000, 128)
	require.NoError(t, err)
	require.Equal(t, 1, r.Unknown)
	require.Zero(t, r.Created)
}
func TestTaskResultReviewPausedChildAndExpertNoRecursion(t *testing.T) {
	for _, expert := range []bool{false, true} {
		t.Run(map[bool]string{false: "paused_child", true: "expert"}[expert], func(t *testing.T) {
			db := taskReviewTestDB(t)
			run, task := taskReviewSeed(t, db, 1000)
			require.NoError(t, db.Model(&run).Updates(map[string]any{"parent_run_id": "parent", "workstream_kind": "intake", "state": "paused"}).Error)
			if expert {
				require.NoError(t, db.Model(&task).Update("role_key", model.TeamRoleTechnicalExpert).Error)
			}
			r, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 30000, 128)
			require.NoError(t, err)
			require.Equal(t, 1, r.Created)
			var e model.TeamTaskResultReviewEpisode
			require.NoError(t, db.First(&e).Error)
			require.Equal(t, "dispatch_deferred", e.State)
			if expert {
				require.Equal(t, "expert_self_timeout_no_recursion", e.ReasonCode)
			} else {
				require.Equal(t, "run_paused_or_terminal", e.ReasonCode)
			}
		})
	}
}
func TestTaskResultReviewNeighborhoodPrecedenceBoundAndIsolation(t *testing.T) {
	db := taskReviewTestDB(t)
	run, task := taskReviewSeed(t, db, 1000)
	for i := 0; i < 12; i++ {
		id := common.GetUUID()
		n := model.TeamTask{ID: id, RunID: run.ID, TaskKey: id, PlanVersion: task.PlanVersion, Ordinal: i, State: "ready"}
		require.NoError(t, db.Create(&n).Error)
		if i == 0 || i == 11 {
			require.NoError(t, db.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: task.ID, DependsOnID: id}).Error)
		}
	}
	require.NoError(t, db.Create(&model.TeamRun{ID: "foreign", OwnerKey: "other", ProjectID: "project"}).Error)
	require.NoError(t, db.Create(&model.TeamTask{ID: "foreign-task", RunID: "foreign", TaskKey: "x", PlanVersion: 3, Ordinal: 5}).Error)
	require.NoError(t, db.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: task.ID, DependsOnID: "foreign-task"}).Error)
	n, err := teamTaskReviewNeighborhood(db, run, task)
	require.NoError(t, err)
	require.Len(t, n, 6)
	require.Equal(t, "current", n[0].Reason)
	require.Equal(t, "direct_predecessor", n[1].Reason)
	require.Equal(t, "direct_predecessor", n[2].Reason)
	for _, v := range n {
		require.NotEqual(t, "foreign-task", v.TaskID)
	}
}
func TestTaskResultReviewFrozenConsumerAndAssistantDisposition(t *testing.T) {
	db := taskReviewTestDB(t)
	run, task := taskReviewSeed(t, db, 1000)
	_, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 30000, 128)
	require.NoError(t, err)
	input := teamPatrolCompleteInput{ReportID: "report"}
	require.NoError(t, freezeTeamTaskResultReviews(db, run, &input))
	require.Len(t, input.TaskResultReviews, 1)
	inputBody, err := common.Marshal(input)
	require.NoError(t, err)
	report := model.TeamGoalPatrolReport{ID: "report", RunID: run.ID, OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, ExpertInputJSON: model.TeamDocument(inputBody), ExpertScheduledTaskID: "expert", WindowEnd: 30000}
	require.NoError(t, linkTeamTaskResultReviews(db, report))
	e := input.TaskResultReviews[0]
	decision := teamTaskResultReviewDecision{EpisodeID: e.EpisodeID, NeighborhoodDigest: e.NeighborhoodDigest, Tasks: []teamTaskResultReviewTaskDecision{{TaskID: task.ID, Decision: "keep_scope", Reason: "small unit, missing dependency", NextAction: "resolve original dependency", EvidenceRefs: []string{"goal-patrol:report"}}}}
	require.Error(t, validateTeamTaskResultReviewDecisions(input, nil))
	require.NoError(t, validateTeamTaskResultReviewDecisions(input, []teamTaskResultReviewDecision{decision}))
	require.NoError(t, recordTeamTaskResultReviewDecisions(db, run, report, "expert", "step", "result", []teamTaskResultReviewDecision{decision}, 30100))
	require.NoError(t, recordTeamTaskResultReviewDecisions(db, run, report, "expert", "step", "result", []teamTaskResultReviewDecision{decision}, 30100))
	var row model.TeamTaskResultReviewEpisode
	require.NoError(t, db.First(&row, "id = ?", e.EpisodeID).Error)
	require.Equal(t, "reviewed", row.State)
	require.NotNil(t, row.ActiveSlot)
	next := teamPatrolCompleteInput{ReportID: "next"}
	require.NoError(t, freezeTeamTaskResultReviews(db, run, &next))
	require.Empty(t, next.TaskResultReviews)
	require.Len(t, next.TaskResultDispositions, 1)
	d := next.TaskResultDispositions[0]
	disposition := teamTaskResultReviewDisposition{EpisodeID: d.EpisodeID, DecisionRef: d.DecisionRef, DecisionDigest: d.DecisionDigest, Disposition: "adopt", Reason: "dependency correction accepted", NextAction: "use original authorized plan path"}
	require.Error(t, validateTeamTaskResultDispositions(next, nil))
	require.NoError(t, validateTeamTaskResultDispositions(next, []teamTaskResultReviewDisposition{disposition}))
	encoded, _ := common.Marshal(teamAssistantTaskReviewEvaluation{TaskResultDispositions: []teamTaskResultReviewDisposition{disposition}})
	nextBody, _ := common.Marshal(next)
	source := teamFlowResultSource{Check: model.TeamGoalPatrolCheck{Kind: TeamAssistantFlowCheck, CanonicalRootID: run.ID, OwnerKey: run.OwnerKey, ProjectID: run.ProjectID}, Task: model.TeamTask{ID: "assistant"}, Step: model.TeamModelStep{ID: "assistant-step"}, Report: model.TeamGoalPatrolReport{ExpertInputJSON: model.TeamDocument(nextBody)}}
	require.NoError(t, recordTeamTaskReviewFlowResult(db, &source, dto.TeamRoleResult{Decisions: []string{string(encoded)}}, model.TeamRoleSubmission{ID: "submission", ResultDigest: "digest"}, 30200))
	require.NoError(t, db.First(&row, "id = ?", e.EpisodeID).Error)
	require.Equal(t, "assistant_disposition_recorded", row.State)
	require.NotNil(t, row.ActiveSlot)
	require.NotEmpty(t, row.AssistantDispositionRef)
}
func TestTaskResultReviewNewPolicyPreservesFrozenV2(t *testing.T) {
	old := TeamRoleContract{ProgressPolicyVersion: teamAssistantLinearProgressPolicyV2, ProgressRules: append([]string(nil), teamAssistantLinearProgressRulesV2...)}
	instruction, err := teamAssistantFrozenProgressInstruction(old)
	require.NoError(t, err)
	require.Equal(t, teamAssistantLinearProgressInstructionV2, instruction)
	current := TeamRoleContract{RoleKey: model.TeamRoleAssistant}
	applyTeamAssistantLinearProgressContract(&current)
	instruction, err = teamAssistantFrozenProgressInstruction(current)
	require.NoError(t, err)
	require.NotContains(t, instruction, "five hours")
	require.Contains(t, instruction, "six hours")
	require.Equal(t, time.Minute, (teamTaskResultReviewHandler{}).Interval())
	require.True(t, (teamTaskResultReviewHandler{}).Enabled())
}

func TestTaskResultReviewConcurrentScansAndPolicySlot(t *testing.T) {
	db := taskReviewTestDB(t)
	_, task := taskReviewSeed(t, db, 1000)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 30000, 128)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	var rows []model.TeamTaskResultReviewEpisode
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	// Version-independent slot protects an unresolved prior policy invocation.
	require.NoError(t, db.Model(&rows[0]).Updates(map[string]any{"policy_version": "historical-policy", "episode_key": "historical-key", "report_id": "original-report", "state": "running"}).Error)
	require.NoError(t, db.Model(&task).Update("result_review_due_at", 0).Error)
	scan, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 31000, 128)
	require.NoError(t, err)
	require.Zero(t, scan.Created)
	rows = nil
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "historical-policy", rows[0].PolicyVersion)
	require.Equal(t, "running", rows[0].State)
}

func TestTaskResultReviewObservationFailureDoesNotStarveOtherTasks(t *testing.T) {
	db := taskReviewTestDB(t)
	run, task := taskReviewSeed(t, db, 1000)
	require.NoError(t, db.Model(&task).Updates(map[string]any{"replaces_task_id": "missing-prior"}).Error)
	other := model.TeamTask{ID: "z-other", RunID: run.ID, TaskKey: "other", State: "running", RoleKey: "developer"}
	require.NoError(t, db.Create(&other).Error)
	require.NoError(t, db.Create(&model.TeamModelStep{ID: "other-start", RunID: run.ID, TaskID: other.ID, GrantID: "other-grant", IdempotencyKey: "other-start", State: "failed", SentAt: 1000}).Error)
	scan, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 30000, 128)
	require.Error(t, err)
	require.Equal(t, 1, scan.ObservationDeferred)
	require.Equal(t, 1, scan.Created)
	var episode model.TeamTaskResultReviewEpisode
	require.NoError(t, db.First(&episode).Error)
	require.Equal(t, other.ID, episode.TaskID)
	require.NoError(t, db.First(&task, "id = ?", task.ID).Error)
	require.Equal(t, "observation_failed", task.TimingStatus)
	require.Equal(t, int64(30060), task.ResultReviewDueAt)
}

func TestTaskResultReviewDispatchFailureRetainsDueEpisode(t *testing.T) {
	db := taskReviewTestDB(t)
	run, _ := taskReviewSeed(t, db, 1000)
	// Deliberately omit patrol tables: preparing the consumer fails, while the
	// trigger and its identity must remain durably visible for recovery.
	run.UserID = 7
	run.AnswerUserID = "answer"
	run.OwnerKey = teamScopeKey(run.UserID, run.AnswerUserID)
	require.NoError(t, db.Save(&run).Error)
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
	scan, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 30000, 128)
	require.Error(t, err)
	require.Equal(t, 1, scan.Created)
	require.Equal(t, 1, scan.DispatchDeferred)
	var e model.TeamTaskResultReviewEpisode
	require.NoError(t, db.First(&e).Error)
	require.Equal(t, "original_flow_preparation_failed", e.ReasonCode)
	require.NotNil(t, e.ActiveSlot)
}

func TestTaskResultReviewPauseAndCancelPreserveEvidence(t *testing.T) {
	db := taskReviewTestDB(t)
	run, _ := taskReviewSeed(t, db, 1000)
	_, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 30000, 128)
	require.NoError(t, err)
	require.NoError(t, db.Model(&run).Update("state", "paused").Error)
	_, err = (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 30100, 128)
	require.NoError(t, err)
	var e model.TeamTaskResultReviewEpisode
	require.NoError(t, db.First(&e).Error)
	require.Equal(t, "run_paused_or_terminal", e.ReasonCode)
	require.NotNil(t, e.ActiveSlot)
	require.NoError(t, cancelTeamTaskResultReviewsTx(db, run, 30200))
	require.NoError(t, db.First(&e, "id = ?", e.ID).Error)
	require.Equal(t, "canceled", e.State)
	require.Nil(t, e.ActiveSlot)
	require.NotEmpty(t, e.NeighborhoodJSON)
}

func TestTaskResultReviewMigratedPolicyStopsNewFiveHourEpisodes(t *testing.T) {
	db := openTeamStagnationTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TeamTaskResultReviewEpisode{}))
	run := model.TeamRun{ID: "old-run", State: "running", StagnationEpisodeKey: "original-episode", StagnationEscalationState: "queued", Version: 1}
	require.NoError(t, db.Create(&run).Error)
	require.NoError(t, db.Create(&model.TeamModelStep{ID: "old-completed", RunID: run.ID, State: "completed", CreatedAt: 1000, UpdatedAt: 1000}).Error)
	view, err := (TeamRunService{DB: db}).refreshTeamStagnation(&run, 100000)
	require.NoError(t, err)
	require.False(t, view.Detected)
	require.Equal(t, "original-episode", run.StagnationEpisodeKey)
	require.Equal(t, "queued", run.StagnationEscalationState)
	var count int64
	require.NoError(t, db.Model(&model.TeamRunEvent{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestTaskResultReviewReplacementInheritsUnobservedOriginalStart(t *testing.T) {
	db := taskReviewTestDB(t)
	run, old := taskReviewSeed(t, db, 1000)
	require.NoError(t, db.Model(&old).Updates(map[string]any{"state": "canceled", "attempt_count": 2}).Error)
	current := model.TeamTask{ID: "replacement", RunID: run.ID, TaskKey: "replacement", State: "running", PlanVersion: 4, ReplacesTaskID: old.ID}
	require.NoError(t, db.Create(&current).Error)
	require.NoError(t, db.Create(&model.TeamModelStep{ID: "replacement-start", RunID: run.ID, TaskID: current.ID, GrantID: "replacement-grant", IdempotencyKey: "replacement-start", State: "sent", SentAt: 29000}).Error)
	scan, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 30000, 128)
	require.NoError(t, err)
	require.Equal(t, 1, scan.Created)
	require.NoError(t, db.First(&current, "id = ?", current.ID).Error)
	require.Equal(t, int64(1000), current.FirstStartedAt)
	require.Equal(t, old.ID, current.TaskLineageID)
	require.Equal(t, 3, current.AttemptCount)
	require.Equal(t, int64(29000), current.CurrentAttemptStartedAt)
}

func TestTaskResultReviewFreezesExactAdoptedDocumentReferences(t *testing.T) {
	db := taskReviewTestDB(t)
	run, task := taskReviewSeed(t, db, 1000)
	require.NoError(t, db.Model(&task).Updates(map[string]any{"document_version_ids_json": `["document-v1"]`, "document_binding_status": "accepted_inputs_bound"}).Error)
	_, err := (TeamRunService{DB: db}).ScanTaskResultReviews(context.Background(), 30000, 128)
	require.NoError(t, err)
	require.NoError(t, db.Model(&task).Update("document_version_ids_json", `["document-v2"]`).Error)
	input := teamPatrolCompleteInput{ReportID: "report"}
	require.NoError(t, freezeTeamTaskResultReviews(db, run, &input))
	require.Len(t, input.TaskResultReviews, 1)
	n := input.TaskResultReviews[0].Neighborhood[0]
	require.Equal(t, []string{"document-v1"}, n.DocumentVersionIDs)
	require.Equal(t, "recorded", n.DocumentReferenceStatus)
	require.Equal(t, "accepted_inputs_bound", n.DocumentBindingStatus)
	ids, status, reason := teamTaskReviewDocumentReferences(model.TeamTask{DocumentVersionIDsJSON: `["document-v1",7]`, DocumentBindingStatus: "accepted_inputs_bound"})
	require.Empty(t, ids)
	require.Equal(t, "missing", status)
	require.Equal(t, "document_version_index_invalid", reason)
	ids, status, reason = teamTaskReviewDocumentReferences(model.TeamTask{DocumentVersionIDsJSON: `["document-v1"]`, DocumentBindingStatus: "document_versions_missing"})
	require.Equal(t, []string{"document-v1"}, ids)
	require.Equal(t, "partial", status)
	require.Equal(t, "accepted_document_versions_missing", reason)
}
