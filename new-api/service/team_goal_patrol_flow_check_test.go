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

func flowCheckFixture(t *testing.T) (TeamRunService, TeamOwner, *model.TeamRun) {
	t.Helper()
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	s, _, owner, run := newPatrolProducerFixture(t, nil)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamGoalPatrolCheck{}))
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
	return s, owner, run
}
func flowCheckReport(t *testing.T, s TeamRunService, run *model.TeamRun, now int64) model.TeamGoalPatrolReport {
	t.Helper()
	_, err := s.patrolTeamGoalsAt(t.Context(), 16, now)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).Order("created_at DESC,id DESC").First(&report).Error)
	return report
}
func TestTeamFlowCheckGateOffRequiresNoNewTable(t *testing.T) {
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	require.NoError(t, attachTeamGoalPatrolFlowChecksTx(nil, model.TeamRun{}, model.TeamGoalPatrolReport{}, 0))
	s, _, _, run := newPatrolProducerFixture(t, nil)
	result, err := s.PatrolTeamGoals(t.Context(), 16)
	require.NoError(t, err)
	assert.Equal(t, 1, result.ReportsCreated)
	assert.False(t, s.DB.Migrator().HasTable(&model.TeamGoalPatrolCheck{}))
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Where("run_id = ?", run.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}
func TestTeamFlowCheckDueReusesFrozenReportWithoutExecution(t *testing.T) {
	s, owner, run := flowCheckFixture(t)
	now := time.Now().Unix()
	var beforeTasks, beforeEvents int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Count(&beforeTasks).Error)
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Count(&beforeEvents).Error)
	report := flowCheckReport(t, s, run, now)
	var rows []model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.Order("kind").Find(&rows).Error)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Equal(t, report.ID, row.ReportID)
		assert.Equal(t, report.ExpertInputDigest, row.FrozenInputDigest)
		assert.Equal(t, report.ExpertCoverageDigest, row.CoverageDigest)
		assert.Equal(t, "available", row.FrozenInputState)
		assert.Equal(t, "unavailable", row.CoverageCursorState)
		assert.Empty(t, row.FrozenInputJSON)
		assert.Empty(t, row.FrozenCoverageJSON)
		assert.Empty(t, row.LeaseOwner)
		assert.Empty(t, row.OriginalGrantID)
		assert.Empty(t, row.ResultDigest)
		assert.Zero(t, row.AdmittedAt)
		assert.Equal(t, run.CreatedAt+3600, row.ClaimDueAt)
		assert.Equal(t, row.ClaimDueAt+60, row.ClaimDeadlineAt)
		assert.Zero(t, row.DeadlineAt)
	}
	assert.Empty(t, rows[0].OriginalTaskID)
	assert.Equal(t, report.ExpertScheduledTaskID, rows[1].OriginalTaskID)
	before := append([]model.TeamGoalPatrolCheck{}, rows...)
	_, err := s.patrolTeamGoalsAt(t.Context(), 16, now+30)
	require.NoError(t, err)
	require.NoError(t, s.DB.Order("kind").Find(&rows).Error)
	assert.Equal(t, before, rows, "retry does not renew deadlines or frozen observations")
	view, err := s.ListFlowChecks(t.Context(), owner, run.ID)
	require.NoError(t, err)
	require.Len(t, view.Items, 2)
	for _, item := range view.Items {
		assert.False(t, item.CheckPerformed)
		assert.Equal(t, "none", item.Authorization)
	}
	for _, table := range []any{&model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamRoleRelayAttempt{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Count(&count).Error)
		assert.Zero(t, count)
	}
	var afterTasks, afterEvents int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Count(&afterTasks).Error)
	assert.Equal(t, beforeTasks, afterTasks)
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Count(&afterEvents).Error)
	assert.Equal(t, beforeEvents+2, afterEvents, "only the two original patrol events, no new check events")
	_, err = s.IssueGrant(t.Context(), owner, run.ID, rows[0].ID, run.ClientInstanceID)
	require.Error(t, err, "diagnostic ID cannot become a task/grant")
}
func TestTeamFlowCheckFirstHourAndOfflineCollapse(t *testing.T) {
	s, _, run := flowCheckFixture(t)
	now := time.Now().Unix()
	require.NoError(t, s.DB.Model(run).Update("created_at", now-3599).Error)
	result, err := s.patrolTeamGoalsAt(t.Context(), 16, now)
	require.NoError(t, err)
	assert.Zero(t, result.ReportsCreated)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolCheck{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, s.DB.Model(run).Update("created_at", now-8*3600).Error)
	result, err = s.patrolTeamGoalsAt(t.Context(), 16, now)
	require.NoError(t, err)
	assert.Equal(t, 1, result.ReportsCreated)
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolCheck{}).Count(&count).Error)
	assert.EqualValues(t, 2, count, "offline hours collapse into the existing single report")
}
func TestTeamFlowCheckOriginalReportTransactionRollback(t *testing.T) {
	s, _, run := flowCheckFixture(t)
	failure := errors.New("fixture flow check storage failure")
	require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register("fixture:flow_fail", func(db *gorm.DB) {
		if db.Statement.Schema != nil && db.Statement.Schema.Table == "team_goal_patrol_checks" {
			db.AddError(failure)
		}
	}))
	t.Cleanup(func() { s.DB.Callback().Create().Remove("fixture:flow_fail") })
	_, err := s.PatrolTeamGoals(t.Context(), 16)
	require.ErrorIs(t, err, failure)
	for _, table := range []any{&model.TeamGoalPatrolReport{}, &model.TeamGoalPatrolCheck{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Count(&count).Error)
		assert.Zero(t, count)
	}
	var current model.TeamRun
	require.NoError(t, s.DB.First(&current, "id = ?", run.ID).Error)
	assert.Equal(t, run.EventSequence, current.EventSequence)
}
func TestTeamFlowCheckNewHoursLinkOriginalPendingIdentity(t *testing.T) {
	s, _, run := flowCheckFixture(t)
	now := time.Now().Unix()
	first := flowCheckReport(t, s, run, now)
	for i := 1; i <= 2; i++ {
		// This scenario models continued business in each later hour. Merely
		// moving the patrol clock no longer qualifies an idle customer.
		seedTeamPatrolActivity(t, s.DB, run.UserID, now+int64(i)*3601)
		next := flowCheckReport(t, s, run, now+int64(i)*3601)
		require.NotEqual(t, first.ID, next.ID)
		var rows []model.TeamGoalPatrolCheck
		require.NoError(t, s.DB.Where("report_id = ?", next.ID).Find(&rows).Error)
		require.Len(t, rows, 2)
		for _, row := range rows {
			assert.Equal(t, first.ID, row.PriorReportID)
			assert.Equal(t, teamScopeKey(TeamFlowCheckSchema, first.ID, row.Kind), row.PriorCheckID)
			assert.Equal(t, "awaiting_prior_check", row.State)
			assert.Equal(t, "missing", row.FrozenInputState)
			assert.Empty(t, row.FrozenInputDigest)
			assert.Zero(t, row.CoverageCount)
			assert.Empty(t, row.OriginalTaskID, "a linked report must not mint a second expert identity")
			assert.Equal(t, run.CreatedAt+3600, row.ClaimDueAt)
		}
	}
	var admitted int64
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Where("expert_admitted_at > 0").Count(&admitted).Error)
	assert.Zero(t, admitted)
}
func TestTeamFlowCheckEnableAfterOriginalReservation(t *testing.T) {
	s, _, run := flowCheckFixture(t)
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	now := time.Now().Unix()
	first := flowCheckReport(t, s, run, now)
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
	seedTeamPatrolActivity(t, s.DB, run.UserID, now+3601)
	second := flowCheckReport(t, s, run, now+3601)
	var expert model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.First(&expert, "report_id = ? AND kind = ?", second.ID, TeamExpertFlowCheck).Error)
	assert.Equal(t, first.ID, expert.PriorReportID)
	var original model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.First(&original, "id = ?", expert.PriorCheckID).Error)
	assert.Equal(t, first.ExpertScheduledTaskID, original.OriginalTaskID)
	assert.Equal(t, first.ExpertInputDigest, original.FrozenInputDigest)
}
func TestTeamFlowCheckMissingOrCorruptInputNeverBecomesReady(t *testing.T) {
	s, _, run := flowCheckFixture(t)
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	now := time.Now().Unix()
	report := flowCheckReport(t, s, run, now)
	for _, scenario := range []string{"missing", "digest", "scope"} {
		t.Run(scenario, func(t *testing.T) {
			changed := report
			switch scenario {
			case "missing":
				changed.ExpertInputJSON = ""
			case "digest":
				changed.ExpertInputDigest = "invalid"
			case "scope":
				var input teamPatrolCompleteInput
				require.NoError(t, common.Unmarshal([]byte(changed.ExpertInputJSON), &input))
				input.RunID = "foreign"
				raw, err := common.Marshal(input)
				require.NoError(t, err)
				changed.ExpertInputJSON = model.TeamDocument(raw)
				changed.ExpertInputDigest = TeamBytesDigest(raw)
			}
			row, err := newTeamFlowCheck(*run, changed, TeamAssistantFlowCheck, model.TeamGoalPatrolCheck{}, now)
			require.NoError(t, err)
			assert.Contains(t, []string{"input_missing", "unknown"}, row.State)
			assert.Empty(t, row.FrozenInputDigest)
			assert.Empty(t, row.OriginalTaskID)
		})
	}
}
func TestTeamFlowCheckLiveOriginalAdmissionAndAttemptFence(t *testing.T) {
	s, owner, run := flowCheckFixture(t)
	now := time.Now().Unix()
	report := flowCheckReport(t, s, run, now)
	_, err := s.AdmitTeamPatrolReservation(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
	require.NoError(t, err)
	view, err := s.ListFlowChecks(t.Context(), owner, run.ID)
	require.NoError(t, err)
	for _, item := range view.Items {
		if item.Kind == TeamExpertFlowCheck {
			assert.Greater(t, item.AdmittedAt, int64(0))
			assert.Equal(t, item.AdmittedAt+3600, item.NextDueAt)
			assert.Equal(t, report.ExpertScheduledTaskID, item.OriginalTaskID)
			assert.False(t, item.CheckPerformed)
		} else {
			assert.Zero(t, item.AdmittedAt)
		}
	}
	require.NoError(t, s.DB.Model(&report).Update("active_attempt_id", "replacement-fixture").Error)
	view, err = s.ListFlowChecks(t.Context(), owner, run.ID)
	require.NoError(t, err)
	for _, item := range view.Items {
		if item.Kind == TeamExpertFlowCheck {
			assert.True(t, item.OriginalAttemptChanged)
			assert.Equal(t, "unknown", item.State)
			assert.Equal(t, "original_attempt_changed", item.ReasonCode)
		}
	}
}
func TestTeamFlowCheckClosedRunsAndSideRunsDoNotCreate(t *testing.T) {
	s, _, run := flowCheckFixture(t)
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	report := flowCheckReport(t, s, run, time.Now().Unix())
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
	for _, state := range []string{"paused", "canceled", "completed"} {
		changed := *run
		changed.State = state
		require.NoError(t, attachTeamGoalPatrolFlowChecksTx(s.DB, changed, report, time.Now().Unix()))
	}
	changed := *run
	changed.ParentRunID = "parent"
	require.NoError(t, attachTeamGoalPatrolFlowChecksTx(s.DB, changed, report, time.Now().Unix()))
	changed = *run
	changed.WorkstreamKind = "intake"
	require.NoError(t, attachTeamGoalPatrolFlowChecksTx(s.DB, changed, report, time.Now().Unix()))
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolCheck{}).Count(&count).Error)
	assert.Zero(t, count)
}
func TestTeamFlowCheckOriginalAttemptLiveMetadataIsNotRootFallback(t *testing.T) {
	s, owner, run := flowCheckFixture(t)
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	report := flowCheckReport(t, s, run, time.Now().Unix())
	driftPatrolAttemptReceipt(t, s, owner, run)
	require.NoError(t, s.RefreshTeamPatrolReservation(t.Context(), owner, run.ID, run.ClientInstanceID, func(string) error { return nil }))
	var root model.TeamGoalPatrolReport
	require.NoError(t, s.DB.First(&root, "id = ?", report.ID).Error)
	require.NotEmpty(t, root.ActiveAttemptID)
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error { return attachTeamGoalPatrolFlowChecksTx(tx, *run, root, time.Now().Unix()) }))
	_, err := s.AdmitTeamPatrolReservation(t.Context(), owner, run.ID, root.ActiveAttemptID, run.ClientInstanceID, func(string) error { return nil })
	require.NoError(t, err)
	view, err := s.ListFlowChecks(t.Context(), owner, run.ID)
	require.NoError(t, err)
	for _, item := range view.Items {
		if item.Kind == TeamExpertFlowCheck {
			assert.Equal(t, root.ActiveAttemptID, item.AttemptID)
			assert.Equal(t, root.ActiveAttemptID, item.OriginalTaskID)
			assert.Greater(t, item.AdmittedAt, int64(0))
			assert.False(t, item.OriginalAttemptChanged)
			assert.False(t, item.CheckPerformed)
		}
	}
	var frozen model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.First(&frozen, "report_id = ? AND kind = ?", root.ID, TeamExpertFlowCheck).Error)
	assert.Zero(t, frozen.AdmittedAt, "read only projection cannot rewrite original persisted observation")
}

func TestTeamFlowCheckListIsBoundedOwnerScopedAndReadOnly(t *testing.T) {
	s, owner, run := flowCheckFixture(t)
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	for i := 0; i < 101; i++ {
		row := model.TeamGoalPatrolCheck{ID: fmt.Sprintf("check-%03d", i), ReportID: fmt.Sprintf("report-%03d", i), Kind: TeamAssistantFlowCheck, OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, ProjectID: run.ProjectID, CanonicalRootID: run.ID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, ObservedAt: 123, CreatedAt: int64(i), FrozenInputJSON: "PRIVATE-FROZEN-CONTENT", LeaseOwner: "PRIVATE-LEASE", OriginalGrantID: "PRIVATE-GRANT"}
		require.NoError(t, s.DB.Create(&row).Error)
	}
	var before []model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.Order("id").Find(&before).Error)
	view, err := s.ListFlowChecks(t.Context(), owner, run.ID)
	require.NoError(t, err)
	assert.True(t, view.Truncated)
	require.Len(t, view.Items, 100)
	assert.EqualValues(t, 123, view.ObservedAt)
	raw, err := common.Marshal(view)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "PRIVATE-")
	for _, item := range view.Items {
		assert.False(t, item.CheckPerformed)
		assert.Equal(t, "none", item.Authorization)
	}
	other := owner
	other.AnswerUserID = "different"
	_, err = s.ListFlowChecks(t.Context(), other, run.ID)
	requireTeamContextError(t, err, "team_run_not_found")
	var after []model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.Order("id").Find(&after).Error)
	assert.Equal(t, before, after)
	// Only the DTO uses json; keeping this compile-time assertion also prevents
	// accidentally returning internal model rows from the public method.
	var _ *dto.TeamFlowCheckSnapshot = view
}
