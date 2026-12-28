package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func exhaustedTaskBudgetFixture(t *testing.T) (*TeamRoleRelay, *relaycommon.RelayInfo) {
	t.Helper()
	o, info := roleRelayFixture(t)
	for i := 0; i < 4; i++ {
		if i > 0 {
			o.Authorization = roleBudgetAuthorize(t, o, fmt.Sprintf("completed-%d", i), []byte(roleBudgetClientRequest))
		}
		_, err := o.Reserve(t.Context(), info)
		require.NoError(t, err)
		roleBudgetFinish(t, o)
	}
	o.Authorization = roleBudgetAuthorize(t, o, "denied-budget", []byte(roleBudgetClientRequest))
	return &TeamRoleRelay{Service: o.Service, Authorization: o.Authorization}, info
}

func TestTeamTaskBudgetWaitDenialPersistsWithoutReplay(t *testing.T) {
	o, info := exhaustedTaskBudgetFixture(t)
	// An existing completed operation is immutable recovery evidence. This is
	// a local ledger fixture; no OS command or external provider is executed.
	op := model.TeamToolOperation{ID: "original-completed-operation", RunID: o.Authorization.Run.ID, TaskID: o.Authorization.Task.ID, OperationKey: "original-tool-key", State: "completed", ResultDigest: TeamBytesDigest([]byte("original tool result")), UpdatedAt: time.Now().Unix()}
	require.NoError(t, o.Service.DB.Create(&op).Error)
	before, err := o.Service.Read(t.Context(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	var taskBefore model.TeamTask
	require.NoError(t, o.Service.DB.First(&taskBefore, "id = ?", o.Authorization.Task.ID).Error)
	var first model.TeamWaitRecord
	for i := 0; i < 3; i++ {
		_, err = o.Reserve(t.Context(), info)
		requireTeamContextError(t, err, "team_budget_exhausted")
		assert.Empty(t, o.Step.ID)
		assert.Empty(t, o.Attempt.ID)
		var row model.TeamWaitRecord
		require.NoError(t, o.Service.DB.Where("kind = ?", teamTaskBudgetWait).First(&row).Error)
		if i == 0 {
			first = row
		}
		assert.Equal(t, first.ID, row.ID)
		assert.Equal(t, first.StartedAt, row.StartedAt)
		assert.Equal(t, first.NextCheckAt, row.NextCheckAt)
		assert.EqualValues(t, 1, row.Revision, "denied requests are not actual scheduled checks")
	}
	assert.Equal(t, "deferred", first.State)
	assert.Equal(t, model.TeamRoleAssistant, first.ResponsibleRole)
	assert.Equal(t, "requires_budget_decision", first.NextAction)
	assert.EqualValues(t, 60, first.NextCheckAt-first.StartedAt)
	assert.Zero(t, first.DeadlineAt)
	var waits, attempts, steps, events int64
	require.NoError(t, o.Service.DB.Model(&model.TeamWaitRecord{}).Count(&waits).Error)
	require.NoError(t, o.Service.DB.Model(&model.TeamRoleRelayAttempt{}).Count(&attempts).Error)
	require.NoError(t, o.Service.DB.Model(&model.TeamModelStep{}).Count(&steps).Error)
	require.NoError(t, o.Service.DB.Model(&model.TeamRunEvent{}).Where("kind = ?", "task.budget_deferred").Count(&events).Error)
	assert.EqualValues(t, 1, waits)
	assert.EqualValues(t, 1, events)
	assert.EqualValues(t, 4, steps)
	assert.EqualValues(t, 4, attempts)
	after, err := o.Service.Read(t.Context(), o.Authorization.Owner, before.ID)
	require.NoError(t, err)
	assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	assert.Equal(t, before.SettledQuota, after.SettledQuota)
	assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
	assert.Equal(t, "running", after.State)
	var taskAfter model.TeamTask
	require.NoError(t, o.Service.DB.First(&taskAfter, "id = ?", taskBefore.ID).Error)
	assert.Equal(t, taskBefore, taskAfter)
	var saved model.TeamToolOperation
	require.NoError(t, o.Service.DB.First(&saved, "id = ?", op.ID).Error)
	assert.Equal(t, op, saved)
	var event model.TeamRunEvent
	require.NoError(t, o.Service.DB.First(&event, "id = ?", first.SourceEventID).Error)
	var evidence map[string]any
	require.NoError(t, common.Unmarshal([]byte(event.Payload), &evidence))
	assert.Equal(t, first.SourceID, evidence["failure_fingerprint"])
	assert.Equal(t, op.ID, evidence["operation_id"])
	assert.Equal(t, op.ResultDigest, evidence["operation_result_digest"])
	assert.Equal(t, float64(before.MaxModelSteps-before.StartedModelSteps), evidence["run_remaining"])
	snapshot, err := (TeamWaitService{DB: o.Service.DB}).List(t.Context(), o.Authorization.Owner, before.ID)
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, "none", snapshot.Items[0].Authorization)
	assert.EqualValues(t, 0, *snapshot.Items[0].CheckCount)
	assert.Equal(t, first.NextCheckAt, snapshot.Items[0].NextCheckAt)
}

func TestTeamTaskBudgetWaitChecksBoundedAndKeepOriginalObligation(t *testing.T) {
	o, info := exhaustedTaskBudgetFixture(t)
	_, err := o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_budget_exhausted")
	var row model.TeamWaitRecord
	require.NoError(t, o.Service.DB.Where("kind = ?", teamTaskBudgetWait).First(&row).Error)
	first := row
	s := TeamWaitService{DB: o.Service.DB}
	require.NoError(t, s.refreshTaskBudget(s.DB, row, row.NextCheckAt-1))
	for i := 0; i < 12; i++ {
		now := row.NextCheckAt
		require.NoError(t, s.refreshTaskBudget(s.DB, row, now))
		// Reusing a stale observation cannot count a second check.
		require.NoError(t, s.refreshTaskBudget(s.DB, row, now))
		require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
		assert.EqualValues(t, i+2, row.Revision)
		assert.Equal(t, first.StartedAt, row.StartedAt)
		assert.Equal(t, "deferred", row.State)
		assert.Equal(t, "requires_budget_decision", row.ReasonCode)
		assert.Greater(t, row.NextCheckAt, now)
		assert.LessOrEqual(t, row.NextCheckAt-now, int64(3600))
	}
	assert.EqualValues(t, 3600, row.NextCheckAt-row.ObservedAt)
	assert.Zero(t, row.ResolvedAt)
	// Changed allocation alone is not execution authorization or success.
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", row.SubjectID).Update("max_model_steps", 5).Error)
	require.NoError(t, s.refreshTaskBudget(s.DB, row, row.NextCheckAt))
	require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
	assert.Equal(t, "deferred", row.State)
	assert.Equal(t, "budget_state_changed_requires_review", row.ReasonCode)
}

func TestTeamTaskBudgetWaitScopeAndStopNeverAuthorize(t *testing.T) {
	for _, change := range []string{"session", "paused", "cancel_requested"} {
		t.Run(change, func(t *testing.T) {
			o, info := exhaustedTaskBudgetFixture(t)
			_, err := o.Reserve(t.Context(), info)
			requireTeamContextError(t, err, "team_budget_exhausted")
			s := TeamWaitService{DB: o.Service.DB}
			_, err = s.List(t.Context(), TeamOwner{UserID: 999, AnswerUserID: o.Authorization.Owner.AnswerUserID}, o.Authorization.Run.ID)
			requireTeamContextError(t, err, "team_run_not_found")
			var row model.TeamWaitRecord
			require.NoError(t, s.DB.Where("kind = ?", teamTaskBudgetWait).First(&row).Error)
			field, value := "state", change
			if change == "session" {
				field, value = "session_id", "another-session"
			}
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", row.RunID).Update(field, value).Error)
			require.NoError(t, s.refreshTaskBudget(s.DB, row, row.NextCheckAt))
			require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
			assert.Equal(t, "superseded", row.State)
			assert.Zero(t, row.ResolvedAt)
			assert.Zero(t, row.NextCheckAt)
		})
	}
}

func TestTeamTaskBudgetWaitStorageFailureCannotReportSuccess(t *testing.T) {
	o, info := exhaustedTaskBudgetFixture(t)
	require.NoError(t, o.Service.DB.Migrator().DropTable(&model.TeamWaitRecord{}))
	_, err := o.Reserve(t.Context(), info)
	require.Error(t, err)
	assert.Empty(t, o.Step.ID)
	assert.Empty(t, o.Attempt.ID)
	var count int64
	require.NoError(t, o.Service.DB.Model(&model.TeamModelStep{}).Count(&count).Error)
	assert.EqualValues(t, 4, count)
	require.NoError(t, o.Service.DB.Model(&model.TeamRunEvent{}).Where("kind = ?", "task.budget_deferred").Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamTaskBudgetWaitMaintenanceObservesOnlyItsDeferredKind(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	s, _, run := waitFixture(t)
	run.CreatedAt = s.now().Unix()
	run.MaxModelSteps, run.StartedModelSteps = 8, 3
	require.NoError(t, s.DB.Save(&run).Error)
	prior := model.DB
	model.DB = s.DB
	t.Cleanup(func() { model.DB = prior })
	// A state named deferred on an old kind does not gain a new scan lane.
	other := teamWaitBase(run, "dispatch_completion_ack", "unrelated-deferred", run.CreatedAt)
	other.State, other.NextCheckAt = "deferred", run.CreatedAt
	require.NoError(t, s.DB.Create(&other).Error)
	_, due := (teamWaitMaintenanceHandler{}).ScheduledPayload(s.now(), nil)
	assert.False(t, due)
	task := model.TeamTask{ID: "exhausted-original-task", RunID: run.ID, TaskKey: "original-work", PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Version: 1, State: "running", MaxModelSteps: 2, StartedModelSteps: 2}
	require.NoError(t, s.DB.Create(&task).Error)
	row := teamWaitBase(run, teamTaskBudgetWait, task.ID, run.CreatedAt-60)
	row.State, row.NextCheckAt, row.TaskRevision = "deferred", run.CreatedAt, task.Version
	row.SourceID = teamTaskBudgetFingerprint(run, task)
	require.NoError(t, s.DB.Create(&row).Error)
	_, due = (teamWaitMaintenanceHandler{}).ScheduledPayload(s.now(), nil)
	assert.True(t, due)
	result, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Rechecked)
	require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
	assert.Equal(t, "deferred", row.State)
	assert.EqualValues(t, 2, row.Revision)
	assert.EqualValues(t, run.CreatedAt+120, row.NextCheckAt)
	require.NoError(t, s.DB.First(&other, "id = ?", other.ID).Error)
	assert.EqualValues(t, 1, other.Revision)
	assert.Equal(t, "deferred", other.State)
	var unchanged model.TeamTask
	require.NoError(t, s.DB.First(&unchanged, "id = ?", task.ID).Error)
	assert.Equal(t, task, unchanged)
	var observed model.TeamRun
	require.NoError(t, s.DB.First(&observed, "id = ?", run.ID).Error)
	assert.Equal(t, run, observed, "execution disabled; observation never advances work or counters")
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	_, due = (teamWaitMaintenanceHandler{}).ScheduledPayload(s.now().Add(time.Hour), nil)
	assert.False(t, due)
}
