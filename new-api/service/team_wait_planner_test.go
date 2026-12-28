package service

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func plannerWaitFixture(t *testing.T) (TeamPlannerService, TeamOwner, *model.TeamPlannerAttempt, TeamWaitService) {
	t.Helper()
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	s, _, owner, attempt := plannerFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamWaitRecord{}, &model.TeamWaitScanCursor{}, &model.TeamTaskReadyFact{}))
	now := time.Now().Unix()
	return s, owner, attempt, TeamWaitService{DB: s.DB, Now: func() time.Time { return time.Unix(now, 0) }}
}

func stopPlannerWait(t *testing.T, s TeamPlannerService, attempt *model.TeamPlannerAttempt, now int64) {
	t.Helper()
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.First(&run, "id = ?", attempt.RunID).Error; err != nil {
			return err
		}
		return stopTeamPlannerDeadline(tx, &run, *attempt, "attempt_deadline_expired", now)
	}))
}

func TestTeamPlannerWaitUnknownIsBoundedScopedAndNeverReplayed(t *testing.T) {
	s, owner, attempt, wait := plannerWaitFixture(t)
	claimed, err := s.Claim(t.Context(), attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(t.Context(), *attempt, 500))
	require.NoError(t, s.BeginSend(t.Context(), *attempt))
	require.NoError(t, s.Finish(t.Context(), *attempt, nil, false, false, 0))
	// Finish-generated pause is eligible, despite being paused before stop.
	now := wait.now().Unix()
	stopPlannerWait(t, s, attempt, now)
	var row model.TeamWaitRecord
	require.NoError(t, s.DB.Where("kind = ?", teamPlannerDeadlineWait).First(&row).Error)
	stopPlannerWait(t, s, attempt, now+20)
	var repeated model.TeamWaitRecord
	require.NoError(t, s.DB.First(&repeated, "id = ?", row.ID).Error)
	assert.Equal(t, row, repeated, "idempotent observation never slides deadline")
	_, err = wait.Scan(t.Context(), 100)
	require.NoError(t, err)
	snapshot, err := wait.List(t.Context(), owner, attempt.RunID)
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, "unknown", snapshot.Items[0].State)
	assert.Equal(t, "assistant", snapshot.Items[0].ResponsibleRole)
	assert.Equal(t, "none", snapshot.Items[0].Authorization)
	_, err = wait.List(t.Context(), TeamOwner{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, attempt.RunID)
	require.Error(t, err)
	later := time.Unix(now+61, 0)
	wait.Now = func() time.Time { return later }
	_, err = wait.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&repeated, "id = ?", row.ID).Error)
	assert.Equal(t, "needs_attention", repeated.State)
	assert.Zero(t, repeated.NextCheckAt)
	assert.Equal(t, row.DeadlineAt, repeated.DeadlineAt)
	later = later.Add(time.Hour)
	_, err = wait.Scan(t.Context(), 100)
	require.NoError(t, err)
	var stable model.TeamWaitRecord
	require.NoError(t, s.DB.First(&stable, "id = ?", row.ID).Error)
	assert.Equal(t, repeated, stable, "attention is not a recurring retry")
	var run model.TeamRun
	var step model.TeamModelStep
	var attempts int64
	require.NoError(t, s.DB.First(&run, "id = ?", attempt.RunID).Error)
	require.NoError(t, s.DB.First(&step, "id = ?", attempt.ID).Error)
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("run_id = ?", run.ID).Count(&attempts).Error)
	assert.EqualValues(t, 1, attempts)
	assert.Equal(t, 1, run.StartedModelSteps)
	assert.EqualValues(t, 500, run.ReservedQuota)
	assert.Zero(t, run.SettledQuota)
	assert.Equal(t, "unknown", step.State)
	assert.Equal(t, "paused", run.State)
}

func TestTeamPlannerWaitPreservesUserPauseAndRollsBackWithEvent(t *testing.T) {
	t.Run("user_pause", func(t *testing.T) {
		s, _, attempt, wait := plannerWaitFixture(t)
		require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error {
			var run model.TeamRun
			if err := tx.First(&run, "id = ?", attempt.RunID).Error; err != nil {
				return err
			}
			run.State, run.NextAction = "paused", "user_requested_pause"
			if err := tx.Save(&run).Error; err != nil {
				return err
			}
			return persistTeamRunEventTx(tx, &run, "run.paused", map[string]any{"reason": "user"})
		}))
		stopPlannerWait(t, s, attempt, wait.now().Unix())
		var run model.TeamRun
		var count int64
		require.NoError(t, s.DB.First(&run, "id = ?", attempt.RunID).Error)
		require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Count(&count).Error)
		assert.Zero(t, count)
		assert.Equal(t, "user_requested_pause", run.NextAction)
	})
	t.Run("transaction_rollback", func(t *testing.T) {
		s, _, attempt, wait := plannerWaitFixture(t)
		cause := errors.New("after wait insert")
		err := s.DB.Transaction(func(tx *gorm.DB) error {
			var run model.TeamRun
			if err := tx.First(&run, "id = ?", attempt.RunID).Error; err != nil {
				return err
			}
			if err := stopTeamPlannerDeadline(tx, &run, *attempt, "attempt_deadline_expired", wait.now().Unix()); err != nil {
				return err
			}
			return cause
		})
		require.ErrorIs(t, err, cause)
		var count int64
		var run model.TeamRun
		require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Count(&count).Error)
		assert.Zero(t, count)
		require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("kind = ?", "planner.deadline_exhausted").Count(&count).Error)
		assert.Zero(t, count)
		require.NoError(t, s.DB.First(&run, "id = ?", attempt.RunID).Error)
		assert.Equal(t, "planning", run.State)
	})
}

func TestTeamPlannerWaitClassifiesOriginalFactsWithoutAdvancing(t *testing.T) {
	for _, state := range []string{"prepared", "active_claim", "completed", "bad_completion", "scope_changed"} {
		t.Run(state, func(t *testing.T) {
			s, _, attempt, wait := plannerWaitFixture(t)
			now := wait.now().Unix()
			if state == "active_claim" {
				claimed, err := s.Claim(t.Context(), attempt)
				require.NoError(t, err)
				require.True(t, claimed)
			}
			if state == "completed" || state == "bad_completion" {
				raw := plannerSchemaResponse(t, `{"version":1,"action":"clarify","summary":"input needed","tasks":[]}`)
				digest, err := TeamJSONDigest(raw)
				require.NoError(t, err)
				known := state == "completed"
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", attempt.ID).Updates(map[string]any{"state": "completed", "response_json": model.TeamDocument(raw), "response_digest": digest, "billing_confirmed": known}).Error)
			}
			stopPlannerWait(t, s, attempt, now)
			if state == "scope_changed" {
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", attempt.RunID).Update("session_id", "different-session").Error)
			}
			_, err := wait.Scan(t.Context(), 100)
			require.NoError(t, err)
			var row model.TeamWaitRecord
			require.NoError(t, s.DB.Where("kind = ?", teamPlannerDeadlineWait).First(&row).Error)
			want := map[string]string{"prepared": "planner_unsent_deadline_exhausted", "active_claim": "planner_original_claim_active", "completed": "planner_completed_stored_deadline_exhausted", "bad_completion": "planner_completion_evidence_invalid", "scope_changed": "planner_review_scope_or_control_changed"}[state]
			assert.Equal(t, want, row.ReasonCode)
			if state == "scope_changed" {
				assert.Equal(t, "superseded", row.State)
				assert.Zero(t, row.NextCheckAt)
			}
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("run_id = ?", attempt.RunID).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}

func TestTeamPlannerWaitMissingEvidenceDoesNotStarveScanner(t *testing.T) {
	for _, source := range []string{"run", "attempt", "step", "attempt_owner_changed"} {
		t.Run(source, func(t *testing.T) {
			s, _, attempt, wait := plannerWaitFixture(t)
			now := wait.now().Unix()
			stopPlannerWait(t, s, attempt, now)
			var row model.TeamWaitRecord
			require.NoError(t, s.DB.Where("kind = ?", teamPlannerDeadlineWait).First(&row).Error)
			switch source {
			case "run":
				require.NoError(t, s.DB.Where("id = ?", attempt.RunID).Delete(&model.TeamRun{}).Error)
			case "attempt":
				require.NoError(t, s.DB.Where("id = ?", attempt.ID).Delete(&model.TeamPlannerAttempt{}).Error)
			case "step":
				require.NoError(t, s.DB.Where("id = ?", attempt.ID).Delete(&model.TeamModelStep{}).Error)
			case "attempt_owner_changed":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Update("owner_key", "different-owner").Error)
			}
			_, err := wait.Scan(t.Context(), 100)
			require.NoError(t, err, "missing source is recorded without starving the rest of the batch")
			var stopped model.TeamWaitRecord
			require.NoError(t, s.DB.First(&stopped, "id = ?", row.ID).Error)
			assert.Equal(t, "needs_attention", stopped.State)
			assert.Zero(t, stopped.NextCheckAt)
			assert.Equal(t, row.DeadlineAt, stopped.DeadlineAt)
			assert.Equal(t, row.SourceID, stopped.SourceID)
			later := time.Unix(now+3600, 0)
			wait.Now = func() time.Time { return later }
			_, err = wait.Scan(t.Context(), 100)
			require.NoError(t, err)
			var stable model.TeamWaitRecord
			require.NoError(t, s.DB.First(&stable, "id = ?", row.ID).Error)
			assert.Equal(t, stopped, stable)
		})
	}
}

func TestTeamPlannerWaitLateUnknownFinishDoesNotOwnUserPause(t *testing.T) {
	s, _, attempt, wait := plannerWaitFixture(t)
	claimed, err := s.Claim(t.Context(), attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(t.Context(), *attempt, 500))
	require.NoError(t, s.BeginSend(t.Context(), *attempt))
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.First(&run, "id = ?", attempt.RunID).Error; err != nil {
			return err
		}
		run.State, run.NextAction = "paused", "user_requested_pause"
		if err := tx.Save(&run).Error; err != nil {
			return err
		}
		return persistTeamRunEventTx(tx, &run, "run.paused", map[string]any{"reason": "user"})
	}))
	// The last event now becomes planner.finished, but did not cause the pause.
	require.NoError(t, s.Finish(t.Context(), *attempt, nil, false, false, 0))
	stopPlannerWait(t, s, attempt, wait.now().Unix())
	var run model.TeamRun
	var count int64
	require.NoError(t, s.DB.First(&run, "id = ?", attempt.RunID).Error)
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Count(&count).Error)
	assert.Zero(t, count)
	assert.Equal(t, "user_requested_pause", run.NextAction)
	assert.EqualValues(t, 500, run.ReservedQuota)
}
