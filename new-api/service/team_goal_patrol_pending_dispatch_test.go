package service

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamPatrolRequirementsReadyDispatchRecordsPendingAction(t *testing.T) {
	for _, mode := range []string{"bare_ready", "frozen_dispatch", "frozen_before_receipt_drift", "foreign_owner", "stale_epoch", "bad_digest", "terminal", "storage_error"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("TEAM_EXECUTION_ENABLED", "true")
			s, _, owner, run := newPatrolProducerFixture(t, nil)
			var task model.TeamTask
			require.NoError(t, s.DB.Where("run_id = ? AND state = ?", run.ID, "ready").First(&task).Error)
			// Isolate this requirement's one pending action; other persisted
			// task states are fixture observations, not executed work.
			require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND id <> ?", run.ID, task.ID).Updates(map[string]any{"state": "succeeded", "next_action": "none", "waiting_reason": ""}).Error)
			require.NoError(t, s.DB.Model(&task).Update("waiting_reason", "").Error)
			if mode != "bare_ready" {
				freezeTeamTestBundle(t, s, owner, task)
				dispatch, err := s.EnqueueTaskDispatch(t.Context(), owner, run.ID, task.ID, run.ClientInstanceID, "pending-proof", nil)
				require.NoError(t, err)
				switch mode {
				case "frozen_before_receipt_drift":
					driftPatrolAttemptReceipt(t, s, owner, run)
				case "foreign_owner":
					require.NoError(t, s.DB.Model(dispatch).Update("owner_key", "foreign").Error)
				case "stale_epoch":
					require.NoError(t, s.DB.Model(dispatch).Update("worker_epoch", run.WorkerEpoch+1).Error)
				case "bad_digest":
					require.NoError(t, s.DB.Model(dispatch).Update("request_digest", "invalid").Error)
				case "terminal":
					require.NoError(t, s.DB.Model(&task).Update("state", "succeeded").Error)
				case "storage_error":
					require.NoError(t, s.DB.Callback().Query().Before("gorm:query").Register("fail_evidence_bundle", func(tx *gorm.DB) {
						if tx.Statement.Table == "team_role_bundle_records" {
							tx.AddError(errors.New("fixture bundle storage error"))
						}
					}))
				}
			}
			var turn model.TeamRunTurn
			require.NoError(t, s.DB.First(&turn, "id = ?", run.LatestTurnID).Error)
			evidence, _, pending, err := readTeamPatrolTurnEvidence(s.DB, *run, *run, turn)
			if mode == "storage_error" {
				require.EqualError(t, err, "fixture bundle storage error")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, mode == "frozen_dispatch" || mode == "frozen_before_receipt_drift", pending)
			found := false
			for _, item := range evidence {
				if item.Kind == "dispatch" {
					found = true
				}
			}
			assert.Equal(t, mode == "frozen_dispatch" || mode == "frozen_before_receipt_drift", found)
		})
	}
}
