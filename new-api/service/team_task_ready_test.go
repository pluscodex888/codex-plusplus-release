package service

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func readyTaskFixture(t *testing.T, s TeamWaitService, run model.TeamRun, id string) (model.TeamTask, model.TeamTaskReadyFact) {
	t.Helper()
	task := model.TeamTask{ID: id, RunID: run.ID, TaskKey: id, PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Version: 1, State: "ready", CreatedAt: s.now().Unix() - 999, UpdatedAt: s.now().Unix()}
	require.NoError(t, s.DB.Create(&task).Error)
	fact := model.TeamTaskReadyFact{OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, RunID: run.ID, TaskID: id, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: 1, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, PolicyVersion: teamTaskReadyPolicy, ReadyAt: s.now().Unix() - 61, SourceKind: "semantic_acceptance", SourceID: "acceptance-original", SourceTaskID: "parent-original", ReceiptID: "receipt-original"}
	require.NoError(t, s.DB.Create(&fact).Error)
	return task, fact
}
func TestTeamTaskReadyGateOffRequiresNoNewTable(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	require.NoError(t, recordTeamTaskReadyTx(nil, model.TeamRun{}, model.TeamTask{}, teamTaskReadySource{}))
	require.NoError(t, recordTeamPlanReadyTx(nil, model.TeamRun{}, []model.TeamTask{{ID: "unused"}}, "", ""))
	require.NoError(t, (TeamWaitService{}).RecordReadyDispatchBlocks(t.Context(), TeamOwner{}, "unused", []TeamReadyDispatchBlock{{TaskID: "unused"}}))
}
func TestTeamTaskReadyOriginalTransactionAndFinalPlanState(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	s, _, run := waitFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamRunEvent{}))
	task := model.TeamTask{ID: "transaction-task", RunID: run.ID, TaskKey: "transaction", PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Version: 1, State: "pending"}
	require.NoError(t, s.DB.Create(&task).Error)
	abort := errors.New("fixture original transaction rollback")
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		task.State = "ready"
		require.NoError(t, tx.Model(&task).Update("state", "ready").Error)
		require.NoError(t, recordTeamTaskReadyTx(tx, run, task, teamTaskReadySource{Kind: "local_handoff", ID: "handoff-original"}))
		return abort
	})
	require.ErrorIs(t, err, abort)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamTaskReadyFact{}).Count(&count).Error)
	require.Zero(t, count)
	// The local plan slice still says ready, but continuation changed the stored task.
	require.NoError(t, recordTeamPlanReadyTx(s.DB, run, []model.TeamTask{task}, "candidate", "receipt"))
	require.NoError(t, s.DB.Model(&model.TeamTaskReadyFact{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Model(&task).Update("state", "ready").Error)
		require.NoError(t, appendTeamRunEvent(tx, &run, "fixture.before", map[string]any{}))
		for i := 0; i < 2; i++ {
			require.NoError(t, recordTeamTaskReadyTx(tx, run, task, teamTaskReadySource{Kind: "local_handoff", ID: "handoff-original", TaskID: "parent", ReceiptID: "receipt"}))
		}
		return appendTeamRunEvent(tx, &run, "fixture.after", map[string]any{})
	}))
	var facts []model.TeamTaskReadyFact
	require.NoError(t, s.DB.Find(&facts).Error)
	require.Len(t, facts, 1)
	var events []model.TeamRunEvent
	require.NoError(t, s.DB.Order("sequence").Find(&events).Error)
	require.Len(t, events, 2)
	assert.EqualValues(t, 1, events[0].Sequence)
	assert.EqualValues(t, 2, events[1].Sequence)
	assert.EqualValues(t, 2, run.EventSequence)
	assert.Equal(t, "handoff-original", facts[0].SourceID)
}
func TestTeamTaskReadyAcceptedPlanRecordsOnlyCommittedReady(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	s, contexts, owner, e, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamTaskReadyFact{}))
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	accepted, _ := startTeamRun(t, s, owner, receipt)
	before := time.Now().Unix()
	candidate := acceptTeamPlan(t, s, contexts, owner, e, receipt, accepted)
	var facts []model.TeamTaskReadyFact
	require.NoError(t, s.DB.Find(&facts).Error)
	require.Len(t, facts, 1)
	var task model.TeamTask
	require.NoError(t, s.DB.First(&task, "id = ?", facts[0].TaskID).Error)
	assert.Equal(t, "code", task.TaskKey)
	assert.Equal(t, "accepted_plan", facts[0].SourceKind)
	assert.Equal(t, candidate.ID, facts[0].SourceID)
	assert.GreaterOrEqual(t, facts[0].ReadyAt, before)
	assert.Equal(t, task.Version, facts[0].TaskRevision)
}
func TestTeamTaskReadyContinuationRepairKeepsSourceRelation(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	f := newContinuationReviewFixture(t, true)
	require.NoError(t, f.s.DB.AutoMigrate(&model.TeamTaskReadyFact{}))
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	require.NoError(t, f.s.DB.Model(&f.source).Update("state", "blocked").Error)
	require.NoError(t, f.s.DB.Model(&f.reviewer).Update("state", "pending").Error)
	gap := model.TeamGap{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.source.ID, GapKey: "ready-repaired", State: "resolved", ResolutionTaskID: common.GetUUID(), ResolutionAcceptanceID: common.GetUUID()}
	require.NoError(t, f.s.DB.Create(&gap).Error)
	require.NoError(t, f.s.DB.Transaction(func(tx *gorm.DB) error { return restoreTeamContinuationReviewAfterRepair(tx, f.run, []string{gap.ID}) }))
	var fact model.TeamTaskReadyFact
	require.NoError(t, f.s.DB.First(&fact, "task_id = ?", f.reviewer.ID).Error)
	assert.Equal(t, "continued_local_handoff", fact.SourceKind)
	assert.Equal(t, f.source.ID, fact.SourceTaskID)
	assert.Equal(t, f.run.Version, fact.RunVersion)
}
func TestTeamTaskReadySemanticDependencyAndReviewWakeup(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	for _, kind := range []string{"local_handoff", "semantic_acceptance"} {
		t.Run(kind, func(t *testing.T) {
			s, _, run := waitFixture(t)
			require.NoError(t, s.DB.AutoMigrate(&model.TeamTaskDependency{}, &model.TeamRunEvent{}))
			source := model.TeamTask{ID: "source", RunID: run.ID, TaskKey: "source", PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Version: 1, State: "handed_off", AcceptanceOwner: "regression_testing"}
			task := model.TeamTask{ID: "review", RunID: run.ID, TaskKey: "review", RoleKey: "regression_testing", PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Version: 1, State: "pending"}
			if kind == "semantic_acceptance" {
				source.State = "succeeded"
			}
			require.NoError(t, s.DB.Create(&source).Error)
			require.NoError(t, s.DB.Create(&task).Error)
			require.NoError(t, s.DB.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: task.ID, DependsOnID: source.ID}).Error)
			origin := teamTaskReadySource{Kind: kind, ID: "source-proof", TaskID: source.ID, ReceiptID: "receipt"}
			require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error {
				var err error
				if kind == "local_handoff" {
					err = readyTeamReviewTasks(tx, run, source, origin)
				} else {
					err = readyTeamAcceptedDependents(tx, run, origin)
				}
				if err != nil {
					return err
				}
				return appendTeamRunEvent(tx, &run, "fixture.outer", map[string]any{})
			}))
			var fact model.TeamTaskReadyFact
			require.NoError(t, s.DB.First(&fact).Error)
			assert.Equal(t, task.ID, fact.TaskID)
			assert.Equal(t, source.ID, fact.SourceTaskID)
			assert.Equal(t, kind, fact.SourceKind)
			assert.EqualValues(t, 1, run.EventSequence)
		})
	}
}
func TestTeamTaskReadyAssistantSideFirstAndContinuation(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	f := newTeamWorkstreamFixture(t)
	require.NoError(t, f.runs.DB.AutoMigrate(&model.TeamTaskReadyFact{}))
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	run, task, _ := startAssistantSideTask(t, f, "ready-facts", nil)
	grant := grantAssistantSideTask(t, f, run, task)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: "assistant", ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: run.InputSnapshotID, ActivityKind: "discovery", Outcome: "delivered", Summary: "Read remaining section", NextRecipient: "assistant", RemainingWork: []dto.TeamRoleRemainingWork{{Description: "remaining section", ResponsibilityKind: "input_missing", NextAction: "read"}}}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, f.runs, f.owner, grant, "ready-partial", raw)
	_, err = f.runs.SubmitRoleResult(t.Context(), f.owner, run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: run.ClientInstanceID, ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	var facts []model.TeamTaskReadyFact
	require.NoError(t, f.runs.DB.Where("run_id = ?", run.ID).Order("id").Find(&facts).Error)
	require.Len(t, facts, 2)
	assert.Equal(t, "assistant_intake", facts[0].SourceKind)
	assert.Equal(t, "assistant_side_result", facts[1].SourceKind)
	assert.Equal(t, task.ID, facts[1].SourceTaskID)
	f.assertPrimaryUnchanged(t)
}
func TestTeamTaskReadyPatrolProjectionIsNotAdmission(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	s, _, owner, run := newPatrolProducerFixture(t, nil)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamTaskReadyFact{}))
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	_, err := s.PatrolTeamGoals(t.Context(), 16)
	require.NoError(t, err)
	pending, err := s.PendingTeamPatrolTasks(t.Context(), owner, run.ID)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamTaskReadyFact{}).Count(&count).Error)
	require.Zero(t, count)
	before := time.Now().Unix()
	for i := 0; i < 2; i++ {
		_, err = s.AdmitTeamPatrolReservation(t.Context(), owner, run.ID, pending[0].ID, run.ClientInstanceID, func(string) error { return nil })
		require.NoError(t, err)
	}
	var facts []model.TeamTaskReadyFact
	require.NoError(t, s.DB.Find(&facts).Error)
	require.Len(t, facts, 1)
	assert.Equal(t, "patrol_admission", facts[0].SourceKind)
	assert.GreaterOrEqual(t, facts[0].ReadyAt, before)
}
func TestTeamTaskReadyDeadlineAndOriginalQueueOnly(t *testing.T) {
	s, owner, run := waitFixture(t)
	task, fact := readyTaskFixture(t, s, run, "queue-task")
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var row model.TeamWaitRecord
	require.NoError(t, s.DB.First(&row, "ready_fact_id = ?", fact.ID).Error)
	assert.Equal(t, "overdue", row.State)
	assert.Equal(t, fact.ReadyAt+60, row.DeadlineAt)
	snapshot, err := s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	for _, item := range snapshot.Items {
		if item.SubjectID == task.ID {
			assert.Equal(t, "none", item.Authorization)
			assert.Equal(t, fact.TaskRevision, item.TaskRevision)
			assert.Equal(t, "verify_original_dispatch_and_unchecked_gates", item.NextAction)
		}
	}
	dispatch := model.TeamDispatchRecord{ID: "original-queue", OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, RunID: run.ID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskID: task.ID, TaskRevision: task.Version, DispatchKey: "original-queue", State: TeamDispatchPending, CreatedAt: s.now().Unix(), Revision: 1}
	require.NoError(t, s.DB.Create(&dispatch).Error)
	now := s.now().Add(16 * time.Second)
	s.Now = func() time.Time { return now }
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&row, "ready_fact_id = ?", fact.ID).Error)
	assert.Equal(t, "resolved", row.State)
	assert.Equal(t, "original_dispatch_queue_observed", row.ReasonCode)
	assert.Equal(t, "observe_original_dispatch_execution", row.NextAction)
	assert.Equal(t, fact.ReadyAt+60, row.DeadlineAt)
	require.NoError(t, s.DB.First(&task, "id = ?", task.ID).Error)
	assert.Equal(t, "ready", task.State)
}
func TestTeamTaskReadyCurrentScopeAndBlockIdentity(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	s, owner, run := waitFixture(t)
	task, fact := readyTaskFixture(t, s, run, "scope-task")
	block := TeamReadyDispatchBlock{TaskID: task.ID, Code: "team_quote_expired", RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch}
	require.NoError(t, s.RecordReadyDispatchBlocks(t.Context(), owner, run.ID, []TeamReadyDispatchBlock{block}))
	var row model.TeamWaitRecord
	require.NoError(t, s.DB.First(&row, "ready_fact_id = ?", fact.ID).Error)
	assert.Equal(t, block.Code, row.LastBlockCode)
	assert.Equal(t, fact.ReadyAt+60, row.DeadlineAt)
	task.Version++
	require.NoError(t, s.DB.Model(&task).Update("version", task.Version).Error)
	next := fact
	next.ID = 0
	next.TaskRevision = task.Version
	require.NoError(t, s.DB.Create(&next).Error)
	block.Code = "team_worker_changed"
	require.NoError(t, s.RecordReadyDispatchBlocks(t.Context(), owner, run.ID, []TeamReadyDispatchBlock{block}))
	require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
	assert.Equal(t, "team_quote_expired", row.LastBlockCode)
	var newer int64
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Where("ready_fact_id = ?", next.ID).Count(&newer).Error)
	assert.Zero(t, newer)
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
	assert.Equal(t, "unknown", row.State)
	assert.Equal(t, "ready_scope_changed", row.ReasonCode)
	snapshot, err := s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	for _, item := range snapshot.Items {
		if item.ID == row.ID {
			assert.False(t, item.CurrentScope)
		}
	}
	other := owner
	other.AnswerUserID = "other-owner"
	require.Error(t, s.RecordReadyDispatchBlocks(t.Context(), other, run.ID, []TeamReadyDispatchBlock{block}))
}
func TestTeamTaskReadyFairCursorAndNoLegacyBackfill(t *testing.T) {
	s, _, run := waitFixture(t)
	for i := 0; i < 5; i++ {
		readyTaskFixture(t, s, run, fmt.Sprintf("fair-task-%d", i))
	}
	require.NoError(t, s.DB.Create(&model.TeamTask{ID: "legacy-ready", RunID: run.ID, TaskKey: "legacy", State: "ready", PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Version: 1, UpdatedAt: s.now().Unix() - 999}).Error)
	var after int64
	for i := 0; i < 3; i++ {
		fresh := TeamWaitService{DB: s.DB, Now: s.Now}
		result, err := fresh.Scan(t.Context(), 2)
		require.NoError(t, err)
		assert.Greater(t, result.AfterReadyID, after)
		after = result.AfterReadyID
	}
	var rows []model.TeamWaitRecord
	require.NoError(t, s.DB.Where("kind = ?", "task_ready_dispatch").Find(&rows).Error)
	require.Len(t, rows, 5)
	for _, row := range rows {
		assert.Equal(t, "overdue", row.State)
	}
	var legacy int64
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Where("subject_id = ?", "legacy-ready").Count(&legacy).Error)
	assert.Zero(t, legacy)
	var cursor model.TeamWaitScanCursor
	require.NoError(t, s.DB.First(&cursor).Error)
	assert.Equal(t, after, cursor.AfterReadyID)
}
