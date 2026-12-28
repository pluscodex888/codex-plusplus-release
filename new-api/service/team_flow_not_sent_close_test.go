package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamFlowNotSentClosesOriginalQueue(t *testing.T) {
	for _, kind := range []string{TeamExpertFlowCheck, TeamAssistantFlowCheck} {
		t.Run(kind, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, kind)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			relay, info := flowRelayFixture(t, s, owner, p, claim)
			_, err := relay.Reserve(t.Context(), info)
			require.NoError(t, err)
			require.NoError(t, relay.Finish(t.Context()))
			require.NoError(t, relay.Finish(t.Context()))
			var task model.TeamTask
			require.NoError(t, s.DB.Where("id = ?", p.Task.ID).First(&task).Error)
			require.Equal(t, "failed", task.State, "settled unsent task must not stay running")
			require.EqualValues(t, 1, task.StartedModelSteps)
			var grant model.TeamGrant
			require.NoError(t, s.DB.Where("id = ?", claim.Grant.GrantID).First(&grant).Error)
			require.Equal(t, "revoked", grant.State)
			var dispatch model.TeamDispatchRecord
			require.NoError(t, s.DB.Where("id = ?", grant.DispatchID).First(&dispatch).Error)
			require.Equal(t, TeamDispatchFailed, dispatch.State)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("id = ?", p.Check.ReportID).First(&report).Error)
			if kind == TeamAssistantFlowCheck {
				require.Equal(t, "pending", report.ExpertState, "assistant failure cannot close the expert")
				return
			}
			require.Equal(t, "failed", report.ExpertState)
			require.Empty(t, report.ExpertResultDigest)
			// A new current-hour observation must not wait on this settled report.
			now := time.Now().Unix() + 3601
			seedTeamPatrolActivity(t, s.DB, owner.UserID, now)
			newReport := flowCheckReport(t, s, &p.Run, now)
			require.NotEqual(t, report.ID, newReport.ID)
			var next model.TeamGoalPatrolCheck
			require.NoError(t, s.DB.Where("report_id = ? AND kind = ?", newReport.ID, kind).First(&next).Error)
			require.Empty(t, next.PriorCheckID)
			require.NotEqual(t, "prior_patrol_pending", newReport.ExpertQueueState)
		})
	}
}

func TestTeamFlowNotSentPreservesOriginalDispatchScope(t *testing.T) {
	s, owner, p, req, quote := flowExecutionFixture(t, TeamExpertFlowCheck)
	claim := claimFlowFixture(t, s, owner, p, req, quote)
	relay, info := flowRelayFixture(t, s, owner, p, claim)
	_, err := relay.Reserve(t.Context(), info)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Updates(map[string]any{"session_id": "new-session", "workspace_epoch": "new-workspace", "version": p.Run.Version + 1}).Error)
	require.NoError(t, relay.Finish(t.Context()))
	var run model.TeamRun
	require.NoError(t, s.DB.Where("id = ?", p.Run.ID).First(&run).Error)
	require.Equal(t, "new-session", run.SessionID)
	require.Equal(t, "new-workspace", run.WorkspaceEpoch)
	require.Equal(t, p.Run.Version+1, run.Version)
	var dispatch model.TeamDispatchRecord
	require.NoError(t, s.DB.Where("id = ?", claim.Grant.DispatchID).First(&dispatch).Error)
	require.Equal(t, TeamDispatchFailed, dispatch.State)
	require.Equal(t, p.Run.SessionID, dispatch.SessionID)
	require.Equal(t, p.Run.WorkspaceEpoch, dispatch.WorkspaceEpoch)
}

func TestTeamFlowNotSentClosureRejectsIncompleteProof(t *testing.T) {
	for _, field := range []string{"sent", "unknown", "billing", "charged", "reserved", "wire", "wire_protocol", "claim", "wrong_grant"} {
		t.Run(field, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, TeamExpertFlowCheck)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			relay, info := flowRelayFixture(t, s, owner, p, claim)
			_, err := relay.Reserve(t.Context(), info)
			require.NoError(t, err)
			var step model.TeamModelStep
			require.NoError(t, s.DB.Where("id = ?", claim.StepID).First(&step).Error)
			known := true
			step.State, step.ReservedQuota, step.BillingConfirmed = "failed", 0, &known
			var check model.TeamGoalPatrolCheck
			require.NoError(t, s.DB.Where("id = ?", p.Check.ID).First(&check).Error)
			switch field {
			case "sent":
				step.SentAt = time.Now().Unix()
			case "unknown":
				step.State = "unknown"
			case "billing":
				step.BillingConfirmed = nil
			case "charged":
				step.ActualQuota = 1
			case "reserved":
				step.ReservedQuota = 1
			case "wire", "wire_protocol", "claim":
				column, value := "wire_digest", "present"
				if field == "wire_protocol" {
					column = "wire_protocol"
				}
				if field == "claim" {
					column, value = "claim_id", ""
				}
				require.NoError(t, s.DB.Model(&model.TeamRoleRelayAttempt{}).Where("id = ?", step.ID).Update(column, value).Error)
			case "wrong_grant":
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", step.GrantID).Update("dispatch_id", "different").Error)
			}
			require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error { return closeTeamFlowNotSentQueue(tx, p.Run, check, step) }))
			var task model.TeamTask
			require.NoError(t, s.DB.Where("id = ?", p.Task.ID).First(&task).Error)
			require.Equal(t, "running", task.State)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("id = ?", p.Check.ReportID).First(&report).Error)
			require.Equal(t, "pending", report.ExpertState)
		})
	}
}

func TestTeamFlowNotSentKeepsSentUnknownQueue(t *testing.T) {
	s, owner, p, req, quote := flowExecutionFixture(t, TeamExpertFlowCheck)
	claim := claimFlowFixture(t, s, owner, p, req, quote)
	relay, info := flowRelayFixture(t, s, owner, p, claim)
	_, err := relay.Reserve(t.Context(), info)
	require.NoError(t, err)
	require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
	require.NoError(t, relay.Finish(t.Context()))
	var task model.TeamTask
	require.NoError(t, s.DB.Where("id = ?", p.Task.ID).First(&task).Error)
	require.Equal(t, "running", task.State)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("id = ?", p.Check.ReportID).First(&report).Error)
	require.Equal(t, "pending", report.ExpertState)
	var step model.TeamModelStep
	require.NoError(t, s.DB.Where("id = ?", claim.StepID).First(&step).Error)
	require.Equal(t, "unknown", step.State)
	require.Positive(t, step.SentAt)
}

func TestTeamFlowNotSentNeverClosesSuccessorAttempt(t *testing.T) {
	for _, originalAttempt := range []bool{false, true} {
		name := "original_root"
		if originalAttempt {
			name = "original_attempt"
		}
		t.Run(name, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, TeamExpertFlowCheck)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			relay, info := flowRelayFixture(t, s, owner, p, claim)
			_, err := relay.Reserve(t.Context(), info)
			require.NoError(t, err)
			successor := model.TeamGoalPatrolAttempt{ID: "new-attempt", ReportID: p.Check.ReportID, Generation: 2, ExpertState: "pending", ExpertTaskID: "new-task", ExpertModelStepID: "new-step"}
			require.NoError(t, s.DB.Create(&successor).Error)
			require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Where("id = ?", p.Check.ReportID).Update("active_attempt_id", successor.ID).Error)
			if originalAttempt {
				old := model.TeamGoalPatrolAttempt{ID: "old-attempt", ReportID: p.Check.ReportID, Generation: 1, ExpertState: "pending", ExpertTaskID: p.Task.ID, ExpertModelStepID: claim.StepID}
				require.NoError(t, s.DB.Create(&old).Error)
				require.NoError(t, s.DB.Model(&model.TeamGoalPatrolCheck{}).Where("id = ?", p.Check.ID).Update("attempt_id", old.ID).Error)
			}
			require.NoError(t, relay.Finish(t.Context()))
			var after model.TeamGoalPatrolAttempt
			require.NoError(t, s.DB.Where("id = ?", successor.ID).First(&after).Error)
			require.Equal(t, successor, after)
			if originalAttempt {
				var old model.TeamGoalPatrolAttempt
				require.NoError(t, s.DB.Where("id = ?", "old-attempt").First(&old).Error)
				require.Equal(t, "failed", old.ExpertState)
			} else {
				var root model.TeamGoalPatrolReport
				require.NoError(t, s.DB.Where("id = ?", p.Check.ReportID).First(&root).Error)
				require.Equal(t, "failed", root.ExpertState)
				require.Equal(t, successor.ID, root.ActiveAttemptID)
			}
		})
	}
}
