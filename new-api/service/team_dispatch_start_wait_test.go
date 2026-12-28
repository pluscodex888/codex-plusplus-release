package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dispatchStartFixture(t *testing.T) (TeamWaitService, TeamOwner, model.TeamRun, model.TeamDispatchRecord) {
	t.Helper()
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	s, owner, run := waitFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamRoleRelayAttempt{}))
	dispatch := model.TeamDispatchRecord{ID: "start-dispatch", OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, RunID: run.ID, TaskID: "queued-task", SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: 7, DispatchKey: "original-start", State: TeamDispatchPending, CreatedAt: s.now().Unix() - 61, Revision: 1}
	require.NoError(t, s.DB.Create(&dispatch).Error)
	require.NoError(t, s.DB.Create(&model.TeamDispatchEvent{DispatchID: dispatch.ID, Sequence: 1, State: TeamDispatchPending, CreatedAt: dispatch.CreatedAt}).Error)
	return s, owner, run, dispatch
}

func TestTeamDispatchStartBackfillsQueueAndPreservesDeadline(t *testing.T) {
	s, owner, run, first := dispatchStartFixture(t)
	// The old terminal cursor and already-resolved ready wait must not hide
	// pending queue events from the independent startup observation cursor.
	require.NoError(t, s.DB.Create(&model.TeamWaitScanCursor{ID: teamWaitCursorID, AfterEventID: 999}).Error)
	require.NoError(t, s.DB.Create(&model.TeamWaitRecord{ID: "old-ready", OwnerKey: run.OwnerKey, RunID: run.ID, Kind: "task_ready_dispatch", SubjectID: first.TaskID, State: "resolved", Revision: 1}).Error)
	for i := 1; i < 4; i++ {
		d := first
		d.ID, d.TaskID, d.DispatchKey = fmt.Sprintf("start-%d", i), fmt.Sprintf("task-%d", i), fmt.Sprintf("key-%d", i)
		require.NoError(t, s.DB.Create(&d).Error)
		require.NoError(t, s.DB.Create(&model.TeamDispatchEvent{DispatchID: d.ID, Sequence: 1, State: TeamDispatchPending, CreatedAt: d.CreatedAt}).Error)
	}
	for i := 0; i < 4; i++ {
		_, err := s.Scan(t.Context(), 2)
		require.NoError(t, err)
		now := s.now().Add(16 * time.Second)
		s = TeamWaitService{DB: s.DB, Now: func() time.Time { return now }}
	}
	var rows []model.TeamWaitRecord
	require.NoError(t, s.DB.Where("kind = ?", "dispatch_start").Find(&rows).Error)
	require.Len(t, rows, 4)
	for _, row := range rows {
		assert.Equal(t, "overdue", row.State)
		assert.Equal(t, "dispatch_wire_start_unconfirmed", row.ReasonCode)
		assert.Equal(t, first.CreatedAt, row.StartedAt)
		assert.Equal(t, first.CreatedAt+60, row.DeadlineAt)
		assert.Equal(t, model.TeamRoleAssistant, row.ResponsibleRole)
	}
	snapshot, err := s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	for _, item := range snapshot.Items {
		assert.Equal(t, "none", item.Authorization)
	}
	var unchanged model.TeamRun
	require.NoError(t, s.DB.First(&unchanged, "id = ?", run.ID).Error)
	assert.Equal(t, run, unchanged)
}

func TestTeamDispatchStartRequiresOriginalWireProof(t *testing.T) {
	for _, mode := range []string{"leased", "reserved", "sent-only", "wrong-grant", "flow-step", "wire-sent", "unknown", "scope-changed"} {
		t.Run(mode, func(t *testing.T) {
			s, _, run, d := dispatchStartFixture(t)
			grant := model.TeamGrant{ID: "grant-original", RunID: run.ID, TaskID: d.TaskID, DispatchID: d.ID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "active", ExpiresAt: s.now().Unix() + 120, TokenHash: "secret-hash"}
			require.NoError(t, s.DB.Create(&grant).Error)
			require.NoError(t, s.DB.Model(&d).Update("state", TeamDispatchLeased).Error)
			if mode != "leased" && mode != "scope-changed" {
				step := model.TeamModelStep{ID: "original-step", RunID: run.ID, TaskID: d.TaskID, GrantID: grant.ID, IdempotencyKey: "original-only", State: "reserved", CreatedAt: s.now().Unix() - 30}
				if mode == "wrong-grant" {
					step.GrantID = "unrelated"
				}
				if mode == "flow-step" {
					step.FlowCheckID = "independent-check"
				}
				if mode == "wire-sent" || mode == "unknown" || mode == "sent-only" {
					step.State, step.SentAt = "sent", s.now().Unix()-20
					require.NoError(t, s.DB.Model(&d).Update("state", TeamDispatchSent).Error)
				}
				if mode == "unknown" {
					step.State = "unknown"
				}
				require.NoError(t, s.DB.Create(&step).Error)
				if mode == "wire-sent" || mode == "unknown" {
					require.NoError(t, s.DB.Create(&model.TeamRoleRelayAttempt{ID: step.ID, RunID: run.ID, ClaimID: "original-claim", WireProtocol: "responses", WireDigest: strings.Repeat("a", 64)}).Error)
				}
			}
			if mode == "scope-changed" {
				require.NoError(t, s.DB.Model(&run).Update("worker_epoch", run.WorkerEpoch+1).Error)
			}
			_, err := s.Scan(t.Context(), 100)
			require.NoError(t, err)
			var row model.TeamWaitRecord
			require.NoError(t, s.DB.First(&row, "kind = ? AND subject_id = ?", "dispatch_start", d.ID).Error)
			switch mode {
			case "wire-sent":
				assert.Equal(t, "resolved", row.State)
				assert.Equal(t, "original_wire_send_intent_observed", row.ReasonCode)
			case "unknown":
				assert.Equal(t, "unknown", row.State)
				assert.Equal(t, "original_execution_unknown", row.ReasonCode)
			case "sent-only":
				assert.Equal(t, "unknown", row.State)
				assert.Equal(t, "original_wire_evidence_unavailable", row.ReasonCode)
			case "scope-changed":
				assert.Equal(t, "unknown", row.State)
				assert.Equal(t, "dispatch_start_current_scope_changed", row.ReasonCode)
			default:
				assert.Equal(t, "overdue", row.State)
				assert.Zero(t, row.ResolvedAt)
			}
			assert.NotContains(t, row.EvidenceRef, grant.TokenHash)
		})
	}
}

func TestTeamDispatchStartOtherWorkIsBlockerNotFailure(t *testing.T) {
	s, _, run, d := dispatchStartFixture(t)
	blocker := model.TeamModelStep{ID: "other-role-step", RunID: run.ID, TaskID: "other-role-task", GrantID: "other-grant", State: "sent", SentAt: s.now().Unix() - 90, IdempotencyKey: "other-original", CreatedAt: s.now().Unix() - 100}
	require.NoError(t, s.DB.Create(&model.TeamGrant{ID: blocker.GrantID, RunID: run.ID, TaskID: blocker.TaskID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "active", ExpiresAt: s.now().Unix() + 120}).Error)
	require.NoError(t, s.DB.Create(&blocker).Error)
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var row model.TeamWaitRecord
	require.NoError(t, s.DB.First(&row, "kind = ? AND subject_id = ?", "dispatch_start", d.ID).Error)
	assert.Equal(t, "overdue", row.State)
	assert.Equal(t, "ordinary_lane_occupied", row.ReasonCode)
	assert.Equal(t, "team-model-step:"+blocker.ID, row.EvidenceRef)
	assert.Zero(t, row.ResolvedAt)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", blocker.GrantID).Update("expires_at", s.now().Unix()-1).Error)
	now := s.now().Add(16 * time.Second)
	s.Now = func() time.Time { return now }
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
	assert.Equal(t, "unknown", row.State)
	assert.Equal(t, "ordinary_lane_blocker_requires_reconciliation", row.ReasonCode)
	assert.Zero(t, row.ResolvedAt)
	require.NoError(t, s.DB.Model(&blocker).Update("state", "unknown").Error)
	now = now.Add(16 * time.Second)
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
	assert.Equal(t, "unknown", row.State)
	assert.Equal(t, "ordinary_lane_blocker_unknown", row.ReasonCode)
	var untouched model.TeamDispatchRecord
	require.NoError(t, s.DB.First(&untouched, "id = ?", d.ID).Error)
	assert.Equal(t, d, untouched)
}

func TestTeamDispatchStartDisabledAddsNoProjection(t *testing.T) {
	s, _, _, _ := dispatchStartFixture(t)
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Where("kind = ?", "dispatch_start").Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, s.DB.Model(&model.TeamWaitScanCursor{}).Where("id = ?", teamDispatchStartCursor).Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamDispatchStartManyStepsKeepWireEvidenceAndUnknown(t *testing.T) {
	s, _, run, d := dispatchStartFixture(t)
	grant := model.TeamGrant{ID: "multi-grant", RunID: run.ID, TaskID: d.TaskID, DispatchID: d.ID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "active", ExpiresAt: s.now().Unix() + 120}
	require.NoError(t, s.DB.Create(&grant).Error)
	require.NoError(t, s.DB.Model(&d).Update("state", TeamDispatchSent).Error)
	for i := 0; i < 40; i++ {
		step := model.TeamModelStep{ID: fmt.Sprintf("multi-step-%02d", i), RunID: run.ID, TaskID: d.TaskID, GrantID: grant.ID, State: "completed", IdempotencyKey: fmt.Sprintf("multi-key-%02d", i), SentAt: s.now().Unix() - 50 + int64(i)}
		require.NoError(t, s.DB.Create(&step).Error)
		require.NoError(t, s.DB.Create(&model.TeamRoleRelayAttempt{ID: step.ID, RunID: run.ID, ClaimID: step.ID, WireProtocol: "responses", WireDigest: strings.Repeat("a", 64)}).Error)
	}
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var row model.TeamWaitRecord
	require.NoError(t, s.DB.First(&row, "kind = ? AND subject_id = ?", "dispatch_start", d.ID).Error)
	assert.Equal(t, "resolved", row.State)
	assert.Equal(t, "team-model-step:multi-step-39", row.EvidenceRef)
	// A fresh observation of the same large history must prefer the original
	// unknown step over a newer successful wire fact; no arbitrary row limit.
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", "multi-step-00").Update("state", "unknown").Error)
	require.NoError(t, s.refreshDispatchStart(s.DB, row, s.now().Unix()+16))
	require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
	assert.Equal(t, "unknown", row.State)
	assert.Equal(t, "original_execution_unknown", row.ReasonCode)
	assert.Equal(t, "team-model-step:multi-step-00", row.EvidenceRef)
}

func TestTeamDispatchStartActualBeginWireSend(t *testing.T) {
	s, owner, task, dispatch, token := newDispatchGrantReplayFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamWaitRecord{}, &model.TeamWaitScanCursor{}, &model.TeamTaskReadyFact{}, &model.TeamGoalPatrolReport{}))
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", dispatch.ID, token)
	require.NoError(t, err)
	relay := dispatchRoleRelay(t, s, owner, grant, "startup-observed-once")
	w := TeamWaitService{DB: s.DB}
	_, err = w.Scan(t.Context(), 100)
	require.NoError(t, err)
	var row model.TeamWaitRecord
	require.NoError(t, s.DB.First(&row, "kind = ? AND subject_id = ?", "dispatch_start", dispatch.ID).Error)
	assert.Equal(t, "original_step_reserved_not_sent", row.ReasonCode)
	require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
	now := time.Now().Add(16 * time.Second)
	w.Now = func() time.Time { return now }
	_, err = w.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&row, "id = ?", row.ID).Error)
	assert.Equal(t, "resolved", row.State)
	assert.Equal(t, "original_wire_send_intent_observed", row.ReasonCode)
	assert.Equal(t, "team-model-step:"+relay.Step.ID, row.EvidenceRef)
	assert.Equal(t, dispatch.CreatedAt+60, row.DeadlineAt)
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", relay.Step.ID).Error)
	assert.Equal(t, "sent", step.State)
	assert.Empty(t, step.ResponseDigest, "observing startup must not fabricate completion")
}
