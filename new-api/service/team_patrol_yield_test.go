package service

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamPatrolYieldOnlyFirstDocumentACKCreatesOpportunity(t *testing.T) {
	f, result := patrolRoleResultFixture(t, "needs_attention")
	request := finishPatrolRoleResult(t, f, result)
	candidate, err := f.s.SubmitRoleResult(t.Context(), f.owner, f.run.ID, request)
	require.NoError(t, err)
	run, err := f.s.Read(t.Context(), f.owner, f.run.ID)
	require.NoError(t, err)
	assert.False(t, run.PatrolOrdinaryYieldPending, "a model result is not a committed patrol document")
	receipt := commitTeamRoleCandidate(t, f.s, TeamContextService{DB: f.s.DB}, f.owner, candidate)
	run, err = f.s.Read(t.Context(), f.owner, f.run.ID)
	require.NoError(t, err)
	assert.True(t, run.PatrolOrdinaryYieldPending)
	// The real ordinary-grant consumption is checked in the HTTP regression.
	// A delayed duplicate of this ACK must not restore a consumed opportunity.
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("patrol_ordinary_yield_pending", false).Error)
	require.NoError(t, f.s.AcceptHandoff(t.Context(), f.owner, run.ID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	current, err := f.s.Read(t.Context(), f.owner, run.ID)
	require.NoError(t, err)
	assert.False(t, current.PatrolOrdinaryYieldPending)
	assert.Equal(t, run.EventSequence, current.EventSequence)
}

func TestTeamPatrolYieldOpportunityUsesCurrentGrantChecksWithoutMutation(t *testing.T) {
	for _, mode := range []string{"valid", "legacy_null_purpose", "token_denied", "missing_bundle", "closed_visual", "old_plan", "leased_dispatch", "storage_error", "sibling_receipt"} {
		t.Run(mode, func(t *testing.T) {
			s, contexts, owner, envelope, receipt := teamRunFixture(t)
			accepted, _ := startTeamRun(t, s, owner, receipt)
			acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
			var task model.TeamTask
			require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
			run, err := s.Read(t.Context(), owner, accepted.RunID)
			require.NoError(t, err)
			dispatch, err := s.EnqueueTaskDispatch(t.Context(), owner, run.ID, task.ID, run.ClientInstanceID, "yield-ordinary", nil)
			require.NoError(t, err)
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("patrol_ordinary_yield_pending", true).Error)
			authorize := func(string) error { return nil }
			switch mode {
			case "legacy_null_purpose":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", task.ID).Update("purpose", nil).Error)
			case "token_denied":
				authorize = func(string) error {
					return teamProtocolError("team_model_access_denied", 403, "fixture actual token cannot use this model")
				}
			case "missing_bundle":
				require.NoError(t, s.DB.Delete(&model.TeamRoleBundleRecord{}, "task_id = ?", task.ID).Error)
			case "closed_visual":
				persistVisualProtectionFixture(t, s, *run, 1, []string{"src"})
			case "old_plan":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", task.ID).Update("plan_version", run.Version+1).Error)
			case "leased_dispatch":
				require.NoError(t, s.DB.Model(&model.TeamDispatchRecord{}).Where("id = ?", dispatch.ID).Update("state", TeamDispatchLeased).Error)
			case "storage_error":
				require.NoError(t, s.DB.Callback().Query().Before("gorm:query").Register("yield_storage_failure", func(tx *gorm.DB) {
					if tx.Statement.Table == "team_role_bundle_records" {
						tx.AddError(errors.New("fixture yield storage unavailable"))
					}
				}))
			case "sibling_receipt":
				// Submit authentic next context; this projects the post-sibling
				// ACK pointer. Actual sibling ACK coverage lives in prepared tests.
				driftPatrolAttemptReceipt(t, s, owner, run)
			}
			var before model.TeamDispatchRecord
			require.NoError(t, s.DB.First(&before, "id = ?", dispatch.ID).Error)
			var eventCount int64
			require.NoError(t, s.DB.Model(&model.TeamDispatchEvent{}).Count(&eventCount).Error)
			eligible, err := s.HasTeamPatrolOrdinaryOpportunity(t.Context(), owner, run.ID, authorize)
			if mode == "storage_error" {
				require.ErrorContains(t, err, "fixture yield storage unavailable")
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, mode == "valid" || mode == "sibling_receipt" || mode == "legacy_null_purpose", eligible)
			var after model.TeamDispatchRecord
			require.NoError(t, s.DB.First(&after, "id = ?", dispatch.ID).Error)
			assert.Equal(t, before, after)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamDispatchEvent{}).Count(&count).Error)
			assert.Equal(t, eventCount, count)
			require.NoError(t, s.DB.Model(&model.TeamGrant{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}
