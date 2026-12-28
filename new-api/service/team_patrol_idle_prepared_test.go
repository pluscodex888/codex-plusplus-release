package service

import (
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamIdlePreparedClosesOriginalWithoutReserve(t *testing.T) {
	for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
		t.Run(kind, func(t *testing.T) {
			now := time.Now().Unix()
			completeTeamActivityWindow(t, now)
			s, owner, p, req, quote := flowExecutionFixture(t, kind)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			relay, info := flowRelayFixture(t, s, owner, p, claim) // Authorized, not reserved.
			require.NoError(t, s.DB.AutoMigrate(&model.TeamTaskResultReviewEpisode{}))
			slot := "original-six-hour-slot"
			episode := model.TeamTaskResultReviewEpisode{ID: "original-episode", EpisodeKey: "original-episode", ActiveSlot: &slot, OwnerKey: p.Run.OwnerKey, ProjectID: p.Run.ProjectID, RunID: p.Run.ID, TaskID: "business-task", ReportID: p.Check.ReportID, ExpertTaskID: p.Task.ID, StartedAt: now - 21601, DetectedAt: now, State: "reserved"}
			if kind == TeamExpertFlowCheck {
				require.NoError(t, s.DB.Create(&episode).Error)
			}
			require.NoError(t, s.DB.Model(&model.TeamPatrolActivity{}).Where("user_id = ?", owner.UserID).Update("accepted_at", now-3601).Error)
			_, err := s.patrolTeamGoalsAt(t.Context(), 16, now+1)
			require.NoError(t, err)
			_, err = s.patrolTeamGoalsAt(t.Context(), 16, now+2)
			require.NoError(t, err)
			after, err := s.Read(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			require.Zero(t, after.ReservedQuota)
			require.Zero(t, after.SettledQuota)
			require.EqualValues(t, 1, after.StartedModelSteps)
			require.Equal(t, p.Run.MaxModelSteps, after.MaxModelSteps)
			require.Equal(t, p.Run.State, after.State)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", p.Run.ID, "goal.patrol_idle_prepared_closed").Count(&count).Error)
			require.EqualValues(t, 1, count)
			_, err = relay.Reserve(t.Context(), info)
			requireTeamContextError(t, err, "team_grant_denied")
			require.NoError(t, s.DB.Model(&model.TeamRoleRelayAttempt{}).Where("id = ?", claim.StepID).Count(&count).Error)
			require.Zero(t, count)
			view, err := s.ListFlowChecks(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			found := false
			for _, item := range view.Items {
				if item.ID == p.Check.ID {
					require.NotNil(t, item.NotSentReceipt)
					require.Equal(t, claim.StepID, item.NotSentReceipt.StepID)
					found = true
				}
			}
			require.True(t, found)
			if kind == TeamExpertFlowCheck {
				var e model.TeamTaskResultReviewEpisode
				require.NoError(t, s.DB.Where("id = ?", episode.ID).First(&e).Error)
				require.Empty(t, e.ReportID)
				require.Equal(t, episode.StartedAt, e.StartedAt)
				require.Equal(t, episode.ActiveSlot, e.ActiveSlot)
				if path := os.Getenv("TEAM_PATROL_NOT_SENT_FIXTURE"); path != "" {
					safe := *claim
					safe.Grant.Token = ""
					raw, err := common.Marshal(map[string]any{"schema": "synthetic-team-not-sent-fixture/v1", "production": false, "snapshot": map[string]any{"success": true, "data": view}, "claim": map[string]any{"success": true, "data": safe}})
					require.NoError(t, err)
					f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
					require.NoError(t, err)
					_, err = f.Write(raw)
					require.NoError(t, err)
					require.NoError(t, f.Close())
				}
			}
		})
	}
}

func TestTeamIdlePreparedPreservesIncompleteProof(t *testing.T) {
	for _, field := range []string{"attempt", "sent", "request", "charged", "billing", "tool", "grant"} {
		t.Run(field, func(t *testing.T) {
			now := time.Now().Unix()
			completeTeamActivityWindow(t, now)
			s, owner, p, req, quote := flowExecutionFixture(t, TeamExpertFlowCheck)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			switch field {
			case "attempt":
				require.NoError(t, s.DB.Create(&model.TeamRoleRelayAttempt{ID: claim.StepID, RunID: p.Run.ID, ClaimID: "unknown-owner"}).Error)
			case "sent":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", claim.StepID).Update("sent_at", now).Error)
			case "request":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", claim.StepID).Update("request_digest", "unknown-request").Error)
			case "charged":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", claim.StepID).Update("actual_quota", 1).Error)
			case "billing":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", claim.StepID).Update("billing_confirmed", false).Error)
			case "tool":
				require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: "unexpected-tool", RunID: p.Run.ID, TaskID: p.Task.ID, GrantID: claim.Grant.GrantID, OperationKey: "unexpected-tool", State: "unknown"}).Error)
			case "grant":
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", claim.Grant.GrantID).Update("dispatch_id", "different").Error)
			}
			require.NoError(t, s.DB.Model(&model.TeamPatrolActivity{}).Where("user_id = ?", owner.UserID).Update("accepted_at", now-3601).Error)
			_, err := s.patrolTeamGoalsAt(t.Context(), 16, now+1)
			require.NoError(t, err)
			var step model.TeamModelStep
			require.NoError(t, s.DB.Where("id = ?", claim.StepID).First(&step).Error)
			require.Equal(t, "prepared", step.State)
			require.Equal(t, quote.EstimatedQuota, step.ReservedQuota)
			view, err := s.ListFlowChecks(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			for _, item := range view.Items {
				require.Nil(t, item.NotSentReceipt)
			}
		})
	}
}
