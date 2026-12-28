package service

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Existing patrol execution fixtures explicitly represent an active customer.
// This only seeds isolated synthetic databases; no production bypass exists.
func seedTeamPatrolActivity(t *testing.T, db *gorm.DB, userID int, now int64) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.TeamPatrolActivity{}))
	for i := 0; i < 10; i++ {
		require.NoError(t, RecordTeamBusinessActivity(t.Context(), db, userID, fmt.Sprintf("synthetic-business-%d-%d", now, i), now))
	}
}

func completeTeamActivityWindow(t *testing.T, now int64) {
	t.Helper()
	old := teamPatrolActivityCoverageStart.Swap(now - 3600)
	t.Cleanup(func() { teamPatrolActivityCoverageStart.Store(old) })
}

func TestTeamPatrolActivityThresholdAndIsolation(t *testing.T) {
	s, _, owner, _, _ := teamRunFixture(t)
	now := time.Now().Unix()
	completeTeamActivityWindow(t, now)
	require.Equal(t, "activity_unknown", ReadTeamPatrolActivity(s.DB, owner.UserID, now).State)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPatrolActivity{}))
	status := ReadTeamPatrolActivity(s.DB, owner.UserID, now)
	require.Equal(t, "idle_skipped", status.State)
	require.Equal(t, 0, *status.ObservedRequests)
	for i := 0; i < 9; i++ {
		require.NoError(t, RecordTeamBusinessActivity(t.Context(), s.DB, owner.UserID, fmt.Sprint(i), now))
	}
	seedTeamPatrolActivity(t, s.DB, owner.UserID+1, now)
	status = ReadTeamPatrolActivity(s.DB, owner.UserID, now)
	require.Equal(t, 9, *status.ObservedRequests)
	require.False(t, status.AllowModelReview)
	require.NoError(t, RecordTeamBusinessActivity(t.Context(), s.DB, owner.UserID, "tenth", now))
	status = ReadTeamPatrolActivity(s.DB, owner.UserID, now)
	require.True(t, status.AllowModelReview)
	require.True(t, status.CountCapped)
	require.Equal(t, "active", status.State)
}

func TestTeamPatrolActivityRetryDoesNotRefreshWindow(t *testing.T) {
	s, _, owner, _, _ := teamRunFixture(t)
	now := time.Now().Unix()
	seedTeamPatrolActivity(t, s.DB, owner.UserID, now-3600)
	require.NoError(t, RecordTeamBusinessActivity(t.Context(), s.DB, owner.UserID, fmt.Sprintf("synthetic-business-%d-0", now-3600), now))
	require.False(t, ReadTeamPatrolActivity(s.DB, owner.UserID, now).AllowModelReview)
	require.True(t, ReadTeamPatrolActivity(s.DB, owner.UserID, now-1).AllowModelReview)
	require.NoError(t, RecordTeamBusinessActivity(t.Context(), s.DB, owner.UserID, "future", now+1))
	require.Equal(t, 0, *ReadTeamPatrolActivity(s.DB, owner.UserID, now).ObservedRequests)
}

func TestTeamPatrolActivityMaintenanceCannotWakeItself(t *testing.T) {
	s, _, owner, _, _ := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPatrolActivity{}))
	a := &TeamRoleRelayAuthorization{Owner: owner, Task: model.TeamTask{Purpose: teamGoalPatrolTask}}
	ctx := WithTeamRoleRelay(t.Context(), &TeamRoleRelay{Authorization: a})
	for i := 0; i < 12; i++ {
		require.NoError(t, CaptureTeamBusinessActivity(ctx, s.DB, owner.UserID, fmt.Sprint(i), false))
		require.NoError(t, CaptureTeamBusinessActivity(t.Context(), s.DB, owner.UserID, fmt.Sprint(i), true))
	}
	require.Equal(t, 0, *ReadTeamPatrolActivity(s.DB, owner.UserID, time.Now().Unix()).ObservedRequests)
	a.Task.Purpose = "implementation"
	require.NoError(t, CaptureTeamBusinessActivity(ctx, s.DB, owner.UserID, "normal-work", false))
	require.Equal(t, 1, *ReadTeamPatrolActivity(s.DB, owner.UserID, time.Now().Unix()).ObservedRequests)
	require.Error(t, CaptureTeamBusinessActivity(ctx, s.DB, owner.UserID+1, "other-owner", false))
}

func TestTeamPatrolActivityRechecksClaimAfterPreparation(t *testing.T) {
	completeTeamActivityWindow(t, time.Now().Unix())
	s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
	// A queued claim cannot spend after the activity window has expired.
	require.NoError(t, s.DB.Model(&model.TeamPatrolActivity{}).Where("user_id = ?", owner.UserID).Update("accepted_at", time.Now().Unix()-3601).Error)
	_, err := s.ClaimFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, req, quote, time.Now().Unix()+600)
	requireTeamContextError(t, err, "team_patrol_idle_skipped")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("flow_check_id = ?", p.Check.ID).Count(&count).Error)
	require.Zero(t, count)
	view, err := s.ListFlowChecks(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	require.Equal(t, "idle_skipped", view.Activity.State)
}

func TestTeamPatrolActivityRechecksBeforeActualModelSend(t *testing.T) {
	completeTeamActivityWindow(t, time.Now().Unix())
	s, owner, p, req, quote := flowExecutionFixture(t, TeamExpertFlowCheck)
	claim := claimFlowFixture(t, s, owner, p, req, quote)
	relay, info := flowRelayFixture(t, s, owner, p, claim)
	_, err := relay.Reserve(t.Context(), info)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamPatrolActivity{}).Where("user_id = ?", owner.UserID).Update("accepted_at", time.Now().Unix()-3601).Error)
	err = relay.BeginWireSend(t.Context(), "responses", []byte(`{"model":"synthetic"}`))
	requireTeamContextError(t, err, "team_patrol_idle_skipped")
	var step model.TeamModelStep
	require.NoError(t, s.DB.Where("id = ?", claim.StepID).First(&step).Error)
	require.Equal(t, "reserved", step.State)
	require.Zero(t, step.SentAt)
	view, err := s.ListFlowChecks(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	for _, item := range view.Items {
		require.Nil(t, item.NotSentReceipt)
	}
	// The ordinary billing observer has not started charging this synthetic
	// request. Finish settles the original zero-charge reservation exactly once.
	require.NoError(t, relay.Finish(t.Context()))
	require.NoError(t, relay.Finish(t.Context()))
	view, err = s.ListFlowChecks(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	var receiptFound bool
	for _, item := range view.Items {
		if item.ID != p.Check.ID {
			continue
		}
		require.NotNil(t, item.NotSentReceipt)
		require.Equal(t, claim.StepID, item.NotSentReceipt.StepID)
		require.Equal(t, claim.Grant.GrantID, item.NotSentReceipt.GrantID)
		require.Zero(t, item.NotSentReceipt.ActualQuota)
		require.Zero(t, item.NotSentReceipt.ReservedQuota)
		receiptFound = true
	}
	require.True(t, receiptFound)
	after, err := s.Read(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	require.Zero(t, after.ReservedQuota)
	require.Zero(t, after.SettledQuota)
	require.EqualValues(t, 1, after.StartedModelSteps, "never reset the original step budget")
	if path := os.Getenv("TEAM_PATROL_NOT_SENT_FIXTURE"); path != "" {
		// Export this actual in-process producer result for the PC consumer.
		// This is synthetic DB execution, not a production or HTTP receipt.
		safeClaim := *claim
		safeClaim.Grant.Token = ""
		raw, err := common.Marshal(map[string]any{"schema": "synthetic-team-not-sent-fixture/v1", "production": false,
			"snapshot": map[string]any{"success": true, "data": view}, "claim": map[string]any{"success": true, "data": safeClaim}})
		require.NoError(t, err)
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		require.NoError(t, err)
		_, err = file.Write(raw)
		require.NoError(t, err)
		require.NoError(t, file.Close())
	}
}

func TestTeamFlowNotSentReceiptRejectsUnsettledOrSentFacts(t *testing.T) {
	for _, field := range []string{"sent", "wire", "unknown_billing", "charged", "reserved", "wrong_key", "wrong_grant"} {
		t.Run(field, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			relay, info := flowRelayFixture(t, s, owner, p, claim)
			_, err := relay.Reserve(t.Context(), info)
			require.NoError(t, err)
			require.NoError(t, relay.Finish(t.Context()))
			switch field {
			case "sent":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", claim.StepID).Update("sent_at", time.Now().Unix()).Error)
			case "wire":
				require.NoError(t, s.DB.Model(&model.TeamRoleRelayAttempt{}).Where("id = ?", claim.StepID).Update("wire_digest", "actual-send-proof").Error)
			case "unknown_billing":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", claim.StepID).Update("billing_confirmed", nil).Error)
			case "charged":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", claim.StepID).Update("actual_quota", 1).Error)
			case "reserved":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", claim.StepID).Update("reserved_quota", 1).Error)
			case "wrong_key":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", claim.StepID).Update("idempotency_key", "another-step").Error)
			case "wrong_grant":
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", claim.Grant.GrantID).Update("dispatch_id", "another-dispatch").Error)
			}
			view, err := s.ListFlowChecks(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			for _, item := range view.Items {
				require.Nil(t, item.NotSentReceipt)
			}
		})
	}
}

func TestTeamPatrolActivityIncompleteWindowIsUnknown(t *testing.T) {
	s, _, owner, _, _ := teamRunFixture(t)
	now := time.Now().Unix()
	old := teamPatrolActivityCoverageStart.Swap(now)
	t.Cleanup(func() { teamPatrolActivityCoverageStart.Store(old) })
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPatrolActivity{}))
	status := ReadTeamPatrolActivity(s.DB, owner.UserID, now)
	require.Equal(t, "activity_unknown", status.State)
	require.False(t, status.WindowComplete)
	seedTeamPatrolActivity(t, s.DB, owner.UserID, now)
	require.True(t, ReadTeamPatrolActivity(s.DB, owner.UserID, now).AllowModelReview)
	completeTeamActivityWindow(t, now)
	require.Error(t, CaptureTeamBusinessActivity(t.Context(), nil, owner.UserID, "storage-down", false))
	require.False(t, ReadTeamPatrolActivity(s.DB, owner.UserID, now).WindowComplete)
}
