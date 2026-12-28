package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamBudgetRejectionCanonicalGolden(t *testing.T) {
	o, _ := roleRelayFixture(t)
	meta, err := common.Marshal(o.Authorization.Metadata)
	require.NoError(t, err)
	credential, err := common.Marshal(string(meta))
	require.NoError(t, err)
	raw := []byte(`{"z":-0,"n":1.0,"model":"gemini-3.1-pro","metadata":{"aiopentool_team":` + string(credential) + `,"trace":"x"},"input":[{"type":"function_call_output","output":"<ok>","call_id":"call_原"}]}`)
	_, sanitized, err := DecodeTeamRoleRelayMetadata(raw)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(sanitized)
	require.NoError(t, err)
	assert.Equal(t, "1f02f3153350787ae2900c5b4f90df3205f738eebf3829f1713fc99a94dcc52e", digest)
	assert.NotContains(t, string(sanitized), o.Authorization.Metadata.GrantToken)
	assert.NotEqual(t, TeamBytesDigest(raw), digest)
	a := roleBudgetAuthorize(t, o, "canonical-input", []byte(roleBudgetClientRequest))
	expected, err := TeamJSONDigest([]byte(roleBudgetClientRequest))
	require.NoError(t, err)
	assert.Equal(t, expected, a.clientCanonicalDigest)
	serverDigest, err := TeamJSONDigest(a.Request)
	require.NoError(t, err)
	assert.NotEqual(t, expected, serverDigest, "server instruction/budget injection is a different request")
}

func TestTeamBudgetRejectionFactIdempotentAndImmutable(t *testing.T) {
	o, info := exhaustedTaskBudgetFixture(t)
	for i := 0; i < 3; i++ {
		_, err := o.Reserve(t.Context(), info)
		requireTeamContextError(t, err, "team_budget_exhausted")
	}
	var events []model.TeamRunEvent
	require.NoError(t, o.Service.DB.Where("kind = ?", teamBudgetRejectionEvent).Find(&events).Error)
	require.Len(t, events, 1)
	var payload struct {
		Request       teamBudgetRejectedRequest `json:"request"`
		WaitID        string                    `json:"wait_id"`
		BudgetEventID int64                     `json:"budget_event_id"`
	}
	require.NoError(t, common.Unmarshal([]byte(events[0].Payload), &payload))
	assert.Equal(t, o.Authorization.clientCanonicalDigest, payload.Request.ClientCanonicalDigest)
	assert.Equal(t, TeamRoleClientCanonicalVersion, payload.Request.ClientCanonicalVersion)
	assert.Equal(t, "not_created", payload.Request.RejectedStepState)
	assert.Equal(t, "none", payload.Request.Authorization)
	assert.Equal(t, o.Authorization.Run.SessionID, payload.Request.SessionID)
	assert.NotEmpty(t, payload.WaitID)
	assert.Positive(t, payload.BudgetEventID)
	assert.NotContains(t, string(events[0].Payload), o.Authorization.Metadata.GrantToken)
	assert.NotContains(t, string(events[0].Payload), "actual original result")
	// A different rejected key is a separate request fact, not another wait.
	o.Authorization = roleBudgetAuthorize(t, o, "second-denied-key", []byte(roleBudgetClientRequest))
	_, err := o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_budget_exhausted")
	var count int64
	require.NoError(t, o.Service.DB.Model(&model.TeamWaitRecord{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, o.Service.DB.Model(&model.TeamRunEvent{}).Where("kind = ?", teamBudgetRejectionEvent).Count(&count).Error)
	assert.EqualValues(t, 2, count)
	changed := strings.Replace(roleBudgetClientRequest, "actual original result", "changed tool result", 1)
	o.Authorization = roleBudgetAuthorize(t, o, "denied-budget", []byte(changed))
	_, err = o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_rejected_request_conflict")
	var after model.TeamRunEvent
	require.NoError(t, o.Service.DB.First(&after, events[0].ID).Error)
	assert.Equal(t, events[0], after)
	require.NoError(t, o.Service.DB.Model(&model.TeamModelStep{}).Count(&count).Error)
	assert.EqualValues(t, 4, count)
}

func TestTeamBudgetRejectionDoesNotAuthorizeAfterBudgetChange(t *testing.T) {
	o, info := exhaustedTaskBudgetFixture(t)
	_, err := o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_budget_exhausted")
	require.NoError(t, o.Service.DB.Model(&model.TeamTask{}).Where("id = ?", o.Authorization.Task.ID).Update("max_model_steps", 5).Error)
	_, err = o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_budget_exhausted")
	assert.Empty(t, o.Step.ID)
	assert.Empty(t, o.Attempt.ID)
}

func TestTeamBudgetRejectionScopeAndUnknownFences(t *testing.T) {
	for _, change := range []string{"owner", "session", "unknown", "same-key-step"} {
		t.Run(change, func(t *testing.T) {
			o, info := exhaustedTaskBudgetFixture(t)
			switch change {
			case "owner":
				o.Authorization.Owner.UserID++
				info.UserId++
			case "session":
				require.NoError(t, o.Service.DB.Model(&model.TeamRun{}).Where("id = ?", o.Authorization.Run.ID).Update("session_id", "changed-session").Error)
			default:
				key := "other-unresolved-key"
				if change == "same-key-step" {
					key = o.Authorization.Metadata.ModelStepIdempotencyKey
				}
				require.NoError(t, o.Service.DB.Create(&model.TeamModelStep{ID: "unresolved", RunID: o.Authorization.Run.ID, TaskID: o.Authorization.Task.ID, IdempotencyKey: key, State: "unknown", Sequence: 99}).Error)
			}
			_, err := o.Reserve(t.Context(), info)
			require.Error(t, err)
			var count int64
			require.NoError(t, o.Service.DB.Model(&model.TeamRunEvent{}).Where("kind = ?", teamBudgetRejectionEvent).Count(&count).Error)
			assert.Zero(t, count, "invalid scope or an existing step cannot become a no-step fact")
		})
	}
}

func TestTeamBudgetRejectionWriteFailureRollsBackWait(t *testing.T) {
	o, info := exhaustedTaskBudgetFixture(t)
	require.NoError(t, o.Service.DB.Callback().Create().Before("gorm:create").Register("reject-budget-fact", func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*model.TeamRunEvent); ok && event.Kind == teamBudgetRejectionEvent {
			tx.AddError(errors.New("rejection evidence storage failed"))
		}
	}))
	t.Cleanup(func() { o.Service.DB.Callback().Create().Remove("reject-budget-fact") })
	_, err := o.Reserve(t.Context(), info)
	require.ErrorContains(t, err, "rejection evidence storage failed")
	var count int64
	require.NoError(t, o.Service.DB.Model(&model.TeamWaitRecord{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, o.Service.DB.Model(&model.TeamRunEvent{}).Where("kind IN ?", []string{teamBudgetRejectionEvent, "task.budget_deferred"}).Count(&count).Error)
	assert.Zero(t, count)
	assert.Empty(t, o.Step.ID)
}

func TestTeamBudgetRejectionLegacyMissingDigestRemainsDeferred(t *testing.T) {
	o, info := exhaustedTaskBudgetFixture(t)
	_, err := o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_budget_exhausted")
	var event model.TeamRunEvent
	require.NoError(t, o.Service.DB.Where("kind = ?", teamBudgetRejectionEvent).First(&event).Error)
	var raw map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(event.Payload), &raw))
	var request map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(raw["request"], &request))
	delete(request, "client_canonical_digest")
	raw["request"], err = common.Marshal(request)
	require.NoError(t, err)
	legacy, err := common.Marshal(raw)
	require.NoError(t, err)
	require.NoError(t, o.Service.DB.Model(&event).Update("payload", model.TeamDocument(legacy)).Error)
	_, err = o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_rejected_request_conflict")
	var saved model.TeamRunEvent
	require.NoError(t, o.Service.DB.First(&saved, event.ID).Error)
	assert.Equal(t, legacy, []byte(saved.Payload), "legacy evidence is never backfilled from a retry")
}
