package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamPatrolIdleRetiresUnclaimedAndRetainsReviewEpisode(t *testing.T) {
	now := time.Now().Unix()
	completeTeamActivityWindow(t, now)
	s, owner, p, _, _ := flowExecutionFixture(t, TeamExpertFlowCheck)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamTaskResultReviewEpisode{}))
	slot := "original-episode-slot"
	body, err := common.Marshal([]teamTaskReviewNeighbor{{TaskID: "original-business-task"}})
	require.NoError(t, err)
	episode := model.TeamTaskResultReviewEpisode{ID: "original-six-hour-episode", EpisodeKey: "original-six-hour-episode", ActiveSlot: &slot, OwnerKey: p.Run.OwnerKey, ProjectID: p.Run.ProjectID, RunID: p.Run.ID, TaskID: "original-business-task", PolicyVersion: teamTaskResultReviewPolicy, StartedAt: now - 21601, DetectedAt: now, State: "reserved", ReportID: p.Check.ReportID, ExpertTaskID: p.Task.ID, NeighborhoodJSON: model.TeamDocument(body), NeighborhoodDigest: TeamBytesDigest(body), Revision: 1}
	require.NoError(t, s.DB.Create(&episode).Error)
	require.NoError(t, s.DB.Model(&model.TeamPatrolActivity{}).Where("user_id = ?", owner.UserID).Update("accepted_at", now-3601).Error)
	_, err = s.patrolTeamGoalsAt(t.Context(), 16, now+1)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("id = ?", p.Check.ReportID).First(&report).Error)
	require.Equal(t, "canceled", report.ExpertState)
	var rows []model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.Where("report_id = ?", report.ID).Find(&rows).Error)
	for _, row := range rows {
		require.Equal(t, "canceled", row.State)
	}
	var after model.TeamTaskResultReviewEpisode
	require.NoError(t, s.DB.Where("id = ?", episode.ID).First(&after).Error)
	require.Empty(t, after.ReportID)
	require.Equal(t, episode.StartedAt, after.StartedAt)
	require.Equal(t, episode.DetectedAt, after.DetectedAt)
	require.Equal(t, episode.ActiveSlot, after.ActiveSlot)
	require.Equal(t, episode.NeighborhoodJSON, after.NeighborhoodJSON)
	require.Equal(t, "dispatch_deferred", after.State)
	// Repeated idle scans do not emit duplicate detach events or mint tasks.
	_, err = s.patrolTeamGoalsAt(t.Context(), 16, now+2)
	require.NoError(t, err)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", p.Run.ID, "goal.patrol_idle_retired").Count(&count).Error)
	require.EqualValues(t, 1, count)
	// Distinct business request IDs: retrying the old request must not refresh
	// its activity timestamp and make an idle account appear active.
	seedTeamPatrolActivity(t, s.DB, owner.UserID, now-1)
	_, err = s.PrepareFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, p.Run.ClientInstanceID)
	requireTeamContextError(t, err, "team_flow_original_check_terminal")
	seedTeamPatrolActivity(t, s.DB, owner.UserID, now+3602)
	next := flowCheckReport(t, s, &p.Run, now+3602)
	require.NotEqual(t, report.ID, next.ID)
	require.NoError(t, s.DB.Where("id = ?", episode.ID).First(&after).Error)
	require.Equal(t, next.ID, after.ReportID)
	require.Equal(t, episode.StartedAt, after.StartedAt)
	require.NoError(t, s.DB.Model(&model.TeamTaskResultReviewEpisode{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestTeamPatrolIdleKeepsIssuedAndUnknownActivity(t *testing.T) {
	for _, mode := range []string{"issued_expert", "issued_assistant", "activity_unknown"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Now().Unix()
			completeTeamActivityWindow(t, now)
			kind := TeamExpertFlowCheck
			if mode == "issued_assistant" {
				kind = TeamAssistantFlowCheck
			}
			s, owner, p, req, quote := flowExecutionFixture(t, kind)
			if mode != "activity_unknown" {
				claim := claimFlowFixture(t, s, owner, p, req, quote)
				relay, info := flowRelayFixture(t, s, owner, p, claim)
				_, err := relay.Reserve(t.Context(), info)
				require.NoError(t, err)
			} else {
				teamPatrolActivityCoverageStart.Store(now)
			}
			require.NoError(t, s.DB.Model(&model.TeamPatrolActivity{}).Where("user_id = ?", owner.UserID).Update("accepted_at", now-3601).Error)
			before, err := s.Read(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			_, err = s.patrolTeamGoalsAt(t.Context(), 16, now+1)
			require.NoError(t, err)
			var check model.TeamGoalPatrolCheck
			require.NoError(t, s.DB.Where("id = ?", p.Check.ID).First(&check).Error)
			if mode == "activity_unknown" {
				require.Equal(t, p.Check.State, check.State)
			} else {
				require.Equal(t, "reserved", check.State)
				var grant model.TeamGrant
				require.NoError(t, s.DB.Where("id = ?", check.OriginalGrantID).First(&grant).Error)
				require.Equal(t, "active", grant.State)
			}
			after, err := s.Read(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			require.Equal(t, before.ReservedQuota, after.ReservedQuota)
			require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
			require.Equal(t, before.Version, after.Version)
		})
	}
}

func TestTeamPatrolIdleTaskReviewSchedulerRetiresWithoutModels(t *testing.T) {
	now := time.Now().Unix()
	completeTeamActivityWindow(t, now)
	s, owner, p, _, _ := flowExecutionFixture(t, TeamExpertFlowCheck)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamTaskResultReviewEpisode{}))
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	require.NoError(t, s.DB.Model(&model.TeamPatrolActivity{}).Where("user_id = ?", owner.UserID).Update("accepted_at", now-3601).Error)
	require.NoError(t, teamLifecycleTransaction(t.Context(), s.DB, p.Run.ID, func(tx *gorm.DB) error {
		run, err := lockTeamExecutionRun(tx, p.Run.OwnerKey, p.Run.ID)
		if err != nil {
			return err
		}
		return scheduleTeamTaskResultReview(tx, run, now+1)
	}))
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("id = ?", p.Check.ReportID).First(&report).Error)
	require.Equal(t, "canceled", report.ExpertState)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("run_id = ?", p.Run.ID).Count(&count).Error)
	require.Zero(t, count)
}
