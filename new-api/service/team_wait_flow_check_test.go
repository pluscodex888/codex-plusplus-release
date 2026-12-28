package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamWaitFlowAdmissionExecutionAndDocumentACK(t *testing.T) {
	for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
			s, owner, run := waitFixture(t)
			require.NoError(t, s.DB.AutoMigrate(&model.TeamGoalPatrolCheck{}))
			now := s.now()
			_, err := s.Scan(t.Context(), 100)
			require.NoError(t, err)
			waitKind, executionKind := "assistant_hourly_check", "assistant_hourly_execution"
			if kind == TeamExpertFlowCheck {
				waitKind, executionKind = "expert_hourly_check", "expert_hourly_execution"
			}
			var admission model.TeamWaitRecord
			require.NoError(t, s.DB.Where("kind = ?", waitKind).First(&admission).Error)
			check := model.TeamGoalPatrolCheck{ID: "original-check", ReportID: "original-report", Schema: TeamFlowCheckSchema, ExecutionSchema: teamFlowExecutionSchema, Kind: kind, OwnerKey: run.OwnerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, ProjectID: run.ProjectID, CanonicalRootID: run.ID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "claimed", AdmittedAt: now.Unix() - 10, DeadlineAt: now.Unix() + 290}
			require.NoError(t, s.DB.Create(&check).Error)
			_, err = s.Scan(t.Context(), 100)
			require.NoError(t, err)
			var admitted, execution model.TeamWaitRecord
			require.NoError(t, s.DB.First(&admitted, "id = ?", admission.ID).Error)
			assert.Equal(t, "resolved", admitted.State)
			assert.Equal(t, "original_flow_admission_observed", admitted.ReasonCode)
			assert.Equal(t, admission.DeadlineAt, admitted.DeadlineAt)
			require.NoError(t, s.DB.Where("kind = ?", executionKind).First(&execution).Error)
			assert.Equal(t, "pending", execution.State)
			assert.Zero(t, execution.ResolvedAt)
			assert.Equal(t, check.DeadlineAt, execution.DeadlineAt)
			// Complete model output is still not document acceptance.
			require.NoError(t, s.DB.Model(&check).Updates(map[string]any{"state": "awaiting_document_commit", "result_validated_at": now.Unix()}).Error)
			now = now.Add(300 * time.Second)
			s.Now = func() time.Time { return now }
			_, err = s.Scan(t.Context(), 100)
			require.NoError(t, err)
			require.NoError(t, s.DB.First(&execution, "id = ?", execution.ID).Error)
			assert.Equal(t, "overdue", execution.State)
			assert.Equal(t, "flow_document_ack_pending", execution.ReasonCode)
			assert.Equal(t, "commit_original_audit_without_model_replay", execution.NextAction)
			// Even an erroneous completed label cannot conceal the missing ACK.
			require.NoError(t, s.DB.Model(&check).Update("state", "completed").Error)
			_, err = s.Scan(t.Context(), 100)
			require.NoError(t, err)
			require.NoError(t, s.DB.First(&execution, "id = ?", execution.ID).Error)
			assert.Equal(t, "unknown", execution.State)
			require.NoError(t, s.DB.Model(&check).Updates(map[string]any{"document_acknowledged_at": now.Unix(), "document_receipt_id": "original-receipt"}).Error)
			_, err = s.Scan(t.Context(), 100)
			require.NoError(t, err)
			require.NoError(t, s.DB.First(&execution, "id = ?", execution.ID).Error)
			assert.Equal(t, "resolved", execution.State)
			assert.Equal(t, now.Unix(), execution.ResolvedAt)
			assert.Zero(t, execution.NextCheckAt)
			// The next hour is measured from real admission, not report creation,
			// scan time or document ACK. No model or dispatch is created here.
			now = time.Unix(check.AdmittedAt+3600, 0)
			_, err = s.Scan(t.Context(), 100)
			require.NoError(t, err)
			var next model.TeamWaitRecord
			require.NoError(t, s.DB.Where("kind = ? AND state <> ?", waitKind, "resolved").First(&next).Error)
			assert.Equal(t, check.AdmittedAt+3660, next.DeadlineAt)
			assert.Equal(t, "hourly_check_pending", next.ReasonCode)
			snapshot, err := s.List(t.Context(), owner, run.ID)
			require.NoError(t, err)
			for _, item := range snapshot.Items {
				assert.Equal(t, "none", item.Authorization)
			}
			var current model.TeamRun
			require.NoError(t, s.DB.First(&current, "id = ?", run.ID).Error)
			assert.Equal(t, run, current)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamDispatchRecord{}).Count(&count).Error)
			assert.Zero(t, count)
			assert.False(t, s.DB.Migrator().HasTable(&model.TeamModelStep{}))
		})
	}
}

func TestTeamWaitFlowOriginalScopeDeadlineAndOwner(t *testing.T) {
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
	s, owner, run := waitFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamGoalPatrolCheck{}))
	now := s.now()
	check := model.TeamGoalPatrolCheck{ID: "original-check", ReportID: "original-report", Schema: TeamFlowCheckSchema, ExecutionSchema: teamFlowExecutionSchema, Kind: TeamAssistantFlowCheck, OwnerKey: run.OwnerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, ProjectID: run.ProjectID, CanonicalRootID: run.ID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "sent", AdmittedAt: now.Unix() - 10, DeadlineAt: now.Unix() + 290}
	require.NoError(t, s.DB.Create(&check).Error)
	foreign := check
	foreign.ID, foreign.ReportID, foreign.AnswerUserID, foreign.AdmittedAt = "other-check", "other-report", "another-answer-user", now.Unix()
	require.NoError(t, s.DB.Create(&foreign).Error)
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var original model.TeamWaitRecord
	require.NoError(t, s.DB.Where("kind = ?", "assistant_hourly_execution").First(&original).Error)
	assert.Equal(t, check.ID, original.SubjectID)
	require.NoError(t, s.DB.Model(&check).Update("deadline_at", check.DeadlineAt+999).Error)
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var observed model.TeamWaitRecord
	require.NoError(t, s.DB.First(&observed, "id = ?", original.ID).Error)
	assert.Equal(t, "unknown", observed.State)
	assert.Equal(t, original.DeadlineAt, observed.DeadlineAt)
	// Original ACK can settle the old record even after this run pauses and
	// changes version. The due-wait lane must keep reconciling original facts.
	require.NoError(t, s.DB.Model(&check).Updates(map[string]any{"deadline_at": original.DeadlineAt, "state": "completed", "result_validated_at": now.Unix(), "document_acknowledged_at": now.Unix(), "document_receipt_id": "original-receipt"}).Error)
	require.NoError(t, s.DB.Model(&run).Updates(map[string]any{"state": "paused", "version": run.Version + 1}).Error)
	now = now.Add(16 * time.Second)
	s.Now = func() time.Time { return now }
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	snapshot, err := s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	var executions int
	for _, item := range snapshot.Items {
		if item.Kind == "assistant_hourly_execution" {
			executions++
			assert.Equal(t, "resolved", item.State)
			assert.False(t, item.CurrentScope)
			assert.Equal(t, check.ID, item.SubjectID)
		}
	}
	assert.Equal(t, 1, executions)
}

func TestTeamWaitFlowColdGateNeedsNoCheckTable(t *testing.T) {
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	s, _, _ := waitFixture(t)
	assert.False(t, s.DB.Migrator().HasTable(&model.TeamGoalPatrolCheck{}))
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	assert.False(t, s.DB.Migrator().HasTable(&model.TeamGoalPatrolCheck{}))
}

func TestTeamWaitFlowAdmissionBeforeFirstScanOfInactiveRun(t *testing.T) {
	for _, state := range []string{"paused", "cancel_requested", "canceled", "completed", "failed"} {
		t.Run(state, func(t *testing.T) {
			t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
			s, _, run := waitFixture(t)
			require.NoError(t, s.DB.AutoMigrate(&model.TeamGoalPatrolCheck{}))
			_, err := s.Scan(t.Context(), 100)
			require.NoError(t, err)
			var initial []model.TeamWaitRecord
			require.NoError(t, s.DB.Find(&initial).Error)
			require.Len(t, initial, 2)
			now := s.now().Unix()
			for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
				check := model.TeamGoalPatrolCheck{ID: kind, ReportID: "original-report", Schema: TeamFlowCheckSchema, ExecutionSchema: teamFlowExecutionSchema, Kind: kind, OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, ProjectID: run.ProjectID, CanonicalRootID: run.ID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "completed", AdmittedAt: now - 10, DeadlineAt: now + 290, ResultValidatedAt: now - 2, DocumentAcknowledgedAt: now - 1, DocumentReceiptID: "original-receipt"}
				require.NoError(t, s.DB.Create(&check).Error)
			}
			require.NoError(t, s.DB.Model(&run).Updates(map[string]any{"state": state, "version": run.Version + 1}).Error)
			first, err := s.Scan(t.Context(), 100)
			require.NoError(t, err)
			assert.Equal(t, 1, first.Runs)
			var observed []model.TeamWaitRecord
			require.NoError(t, s.DB.Find(&observed).Error)
			require.Len(t, observed, 4)
			for _, row := range observed {
				assert.Equal(t, "resolved", row.State)
				assert.Equal(t, int64(1), row.RunVersion)
			}
			// No new hourly waits, and inactive resolved runs do not remain in
			// the periodic run scan just because historical checks exist.
			second, err := s.Scan(t.Context(), 100)
			require.NoError(t, err)
			assert.Zero(t, second.Runs)
		})
	}
}
