package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func unsentSuccessorFixture(t *testing.T, testBudget ...int) (reportCorrectionFixture, dto.TeamReportCorrectionSuccessorRequest, *dto.TeamExecutionGrant, []byte, *TeamRoleRelay) {
	t.Helper()
	f, q, token := successorFixture(t)
	if len(testBudget) == 1 {
		// Seed this isolated synthetic task before creating its successor. The
		// default fixture only has room for one retry; production budgets are
		// never changed by the retry operation or by this test setup.
		require.NoError(t, f.o.Service.DB.Model(&model.TeamTask{}).Where("id=?", f.grant.TaskID).Update("max_model_steps", testBudget[0]).Error)
	}
	g, q, raw := activateSuccessor(t, f, q, token)
	relay, err := successorRelay(t, f, g, raw)
	require.NoError(t, err)
	_, err = relay.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	// A real reservation followed by known zero billing, without BeginWireSend.
	relay.Billing.recordBilling(0, nil)
	require.NoError(t, relay.Finish(t.Context()))
	q.Phase, q.ResumeGrantID, q.ResumeGrantToken = "retry_unsent", g.GrantID, token
	q.FailedStepID, q.PreviousRequestKey = relay.Step.ID, q.NewRequestKey
	q.NewRequestKey = "same-review-next-transport"
	return f, q, g, raw, relay
}

func TestTeamReportSuccessorUnsentRetryCompletesWithoutErasingFailure(t *testing.T) {
	f, q, g, raw, old := unsentSuccessorFixture(t)
	db := f.o.Service.DB
	var prior model.TeamRun
	var failed model.TeamModelStep
	require.NoError(t, db.First(&prior, "id=?", g.RunID).Error)
	require.NoError(t, db.First(&failed, "id=?", old.Step.ID).Error)
	require.Equal(t, "paused", prior.State)
	require.Equal(t, "failed", failed.State)
	require.Zero(t, failed.SentAt)
	token := strings.Repeat("e5", 32)
	next, err := callSuccessor(t, f, q, token)
	require.NoError(t, err)
	require.NotNil(t, next.ReportCorrectionSuccessor.UnsentRetry)
	require.Equal(t, old.Step.ID, next.ReportCorrectionSuccessor.UnsentRetry.FailedStepID)
	require.Equal(t, prior.StartedModelSteps, next.ReportCorrectionSuccessor.UnsentRetry.RunStartedModelSteps)
	require.NotEqual(t, g.GrantID, next.GrantID)
	require.Equal(t, g.ReportCorrectionSuccessor.ID, next.ReportCorrectionSuccessor.ID)
	require.Equal(t, q.NewRequestKey, next.ReportCorrectionSuccessor.NewRequestKey)
	require.Empty(t, next.AllowedTools)
	require.Empty(t, next.WritePaths)
	duplicate, err := callSuccessor(t, f, q, token)
	require.NoError(t, err)
	require.Equal(t, next.GrantID, duplicate.GrantID)
	var events int64
	require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id=? AND kind=?", g.RunID, reportSuccessorUnsentRetried).Count(&events).Error)
	require.EqualValues(t, 1, events)
	var resumed model.TeamRun
	require.NoError(t, db.First(&resumed, "id=?", g.RunID).Error)
	require.Equal(t, prior.StartedModelSteps, resumed.StartedModelSteps)
	require.Equal(t, prior.SettledQuota, resumed.SettledQuota)
	require.Equal(t, prior.MaxModelSteps, resumed.MaxModelSteps)
	require.Equal(t, prior.LastBusinessAcceptanceAt, resumed.LastBusinessAcceptanceAt)
	_, err = successorRelay(t, f, g, raw)
	require.Error(t, err, "old grant must not regain write or send rights")
	current, err := successorRelay(t, f, next, raw)
	require.NoError(t, err)
	_, err = current.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	require.NoError(t, current.BeginWireSend(t.Context(), "responses", current.Authorization.Request))
	f.result.TestResults = []dto.TeamRoleTestResult{}
	good, err := common.Marshal(f.result)
	require.NoError(t, err)
	terminal, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(good)}}}}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 10, "total_tokens": 20}})
	require.NoError(t, err)
	current.ObserveResponse(terminal)
	current.Billing.recordBilling(25, nil)
	require.NoError(t, current.Finish(t.Context()))
	_, err = f.o.Service.SubmitRoleResult(t.Context(), f.o.Authorization.Owner, next.RunID, TeamRoleSubmitRequest{GrantID: next.GrantID, GrantToken: next.Token, ClientInstanceID: next.ClientInstanceID, ModelStepID: current.Step.ID, Result: good})
	require.NoError(t, err)
	var after model.TeamModelStep
	require.NoError(t, db.First(&after, "id=?", failed.ID).Error)
	require.Equal(t, failed, after, "failed receipt is immutable")
	var final model.TeamRun
	require.NoError(t, db.First(&final, "id=?", g.RunID).Error)
	require.Equal(t, prior.StartedModelSteps+1, final.StartedModelSteps)
	require.Equal(t, prior.SettledQuota+25, final.SettledQuota)
}

func TestTeamReportSuccessorUnsentRetryLostReplyAfterExpiry(t *testing.T) {
	f, q, _, raw, _ := unsentSuccessorFixture(t)
	token := strings.Repeat("e5", 32)
	next, err := callSuccessor(t, f, q, token)
	require.NoError(t, err)
	db := f.o.Service.DB
	expired := time.Now().Unix() - 1
	require.NoError(t, db.Model(&model.TeamGrant{}).Where("id=?", next.GrantID).Update("expires_at", expired).Error)
	require.NoError(t, db.Model(&model.TeamReportCorrectionSuccessor{}).Where("id=?", next.ReportCorrectionSuccessor.ID).Updates(map[string]any{"deadline": expired, "lease_created_at": expired - 120}).Error)
	again, err := callSuccessor(t, f, q, token)
	require.NoError(t, err)
	require.Equal(t, next.GrantID, again.GrantID)
	require.Equal(t, next.ReportCorrectionSuccessor.UnsentRetry, again.ReportCorrectionSuccessor.UnsentRetry)
	_, err = successorRelay(t, f, again, raw)
	require.Error(t, err, "recovering an expired receipt cannot permit model execution")
	resume := q
	resume.Phase, resume.ResumeGrantID, resume.ResumeGrantToken = "resume", again.GrantID, token
	resume.FailedStepID, resume.PreviousRequestKey = "", ""
	renewed, err := callSuccessor(t, f, resume, strings.Repeat("f6", 32))
	require.NoError(t, err)
	require.NotEqual(t, again.GrantID, renewed.GrantID)
	require.Equal(t, again.ReportCorrectionSuccessor.UnsentRetry, renewed.ReportCorrectionSuccessor.UnsentRetry)
	var count int64
	require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id=? AND kind=?", again.RunID, reportSuccessorUnsentRetried).Count(&count).Error)
	require.EqualValues(t, 1, count, "control recovery must not create a second retry or refund the failed attempt")
}

func TestTeamReportSuccessorUnsentRetryRepeatedFailureRetainsEveryAttempt(t *testing.T) {
	f, q, grant, raw, failed := unsentSuccessorFixture(t, 6)
	for i := 0; i < 2; i++ {
		token := strings.Repeat([]string{"e5", "f6"}[i], 32)
		next, err := callSuccessor(t, f, q, token)
		require.NoError(t, err)
		require.NotNil(t, next.ReportCorrectionSuccessor.UnsentRetry)
		require.Equal(t, q.FailedStepID, next.ReportCorrectionSuccessor.UnsentRetry.FailedStepID)
		bad := q
		bad.PreviousRequestKey = "different-predecessor"
		_, err = callSuccessor(t, f, bad, token)
		require.Error(t, err, "lost reply must still match the exact previous request")
		again, err := callSuccessor(t, f, q, token)
		require.NoError(t, err)
		require.Equal(t, next.GrantID, again.GrantID)
		relay, err := successorRelay(t, f, next, raw)
		require.NoError(t, err)
		_, err = relay.Reserve(t.Context(), f.info)
		require.NoError(t, err)
		relay.Billing.recordBilling(0, nil)
		require.NoError(t, relay.Finish(t.Context()))
		var original model.TeamModelStep
		require.NoError(t, f.o.Service.DB.First(&original, "id=?", failed.Step.ID).Error)
		require.Equal(t, "failed", original.State)
		require.Zero(t, original.SentAt)
		q.ResumeGrantID, q.ResumeGrantToken = next.GrantID, token
		q.PreviousRequestKey, q.NewRequestKey = q.NewRequestKey, "same-review-final-transport"
		q.FailedStepID = relay.Step.ID
		grant = next
	}
	var count int64
	require.NoError(t, f.o.Service.DB.Model(&model.TeamRunEvent{}).Where("run_id=? AND kind=?", grant.RunID, reportSuccessorUnsentRetried).Count(&count).Error)
	require.EqualValues(t, 2, count)
}

func TestTeamReportSuccessorUnsentRetryRejectsUnprovenOrChangedState(t *testing.T) {
	for _, name := range []string{"sent", "unknown", "fee", "unsettled", "wire_claim", "tool", "cancelled", "budget", "content", "previous_key", "different_failed_step", "spent_key"} {
		t.Run(name, func(t *testing.T) {
			f, q, g, _, old := unsentSuccessorFixture(t)
			db := f.o.Service.DB
			switch name {
			case "sent":
				require.NoError(t, db.Model(&model.TeamModelStep{}).Where("id=?", old.Step.ID).Update("sent_at", 1).Error)
			case "unknown":
				require.NoError(t, db.Model(&model.TeamModelStep{}).Where("id=?", old.Step.ID).Update("state", "unknown").Error)
			case "fee":
				require.NoError(t, db.Model(&model.TeamModelStep{}).Where("id=?", old.Step.ID).Update("actual_quota", 1).Error)
			case "unsettled":
				require.NoError(t, db.Model(&model.TeamModelStep{}).Where("id=?", old.Step.ID).Update("billing_confirmed", nil).Error)
			case "wire_claim":
				require.NoError(t, db.Model(&model.TeamRoleRelayAttempt{}).Where("id=?", old.Step.ID).Update("wire_digest", strings.Repeat("a", 64)).Error)
			case "tool":
				require.NoError(t, db.Create(&model.TeamToolOperation{ID: "unexpected-tool", RunID: g.RunID, TaskID: g.TaskID, GrantID: g.GrantID, OperationKey: "unexpected-tool", State: "completed"}).Error)
			case "cancelled":
				require.NoError(t, db.Model(&model.TeamRun{}).Where("id=?", g.RunID).Update("state", "cancelled").Error)
			case "budget":
				require.NoError(t, db.Model(&model.TeamTask{}).Where("id=?", g.TaskID).Update("max_model_steps", 0).Error)
			case "content":
				q.NewClientRequest = []byte(`{"model":"gemini-3.1-pro","input":"changed"}`)
				q.NewClientCanonicalDigest, _ = TeamJSONDigest(q.NewClientRequest)
			case "previous_key":
				q.PreviousRequestKey = "not-the-failed-request"
			case "different_failed_step":
				q.FailedStepID = "not-the-failed-step"
			case "spent_key":
				q.NewRequestKey = q.OriginalRequestKey
			}
			var before model.TeamReportCorrectionSuccessor
			require.NoError(t, db.First(&before, "id=?", g.ReportCorrectionSuccessor.ID).Error)
			_, err := callSuccessor(t, f, q, strings.Repeat("e5", 32))
			require.Error(t, err)
			var after model.TeamReportCorrectionSuccessor
			require.NoError(t, db.First(&after, "id=?", before.ID).Error)
			require.Equal(t, before, after)
		})
	}
}
