package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamWaitRouteIsOwnerScopedReadOnlyWhenExecutionDisabled(t *testing.T) {
	owner, other, token := setupTeamBridgeDB(t)
	const answerID = "wait-owner"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{
		IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(answerID),
	}).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}, &model.TeamWaitRecord{}, &model.TeamWaitScanCursor{}))
	ownerBytes, err := common.Marshal([]any{owner.Id, answerID})
	require.NoError(t, err)
	otherBytes, err := common.Marshal([]any{other.Id, answerID})
	require.NoError(t, err)
	changedAnswerBytes, err := common.Marshal([]any{owner.Id, "different-answer-owner"})
	require.NoError(t, err)
	run := model.TeamRun{ID: strings.Repeat("1", 32), OwnerKey: service.TeamBytesDigest(ownerBytes), UserID: owner.Id, AnswerUserID: answerID, State: "running", Version: 1, WorkerEpoch: 1, SessionID: "wait-session", CreatedAt: 10, UpdatedAt: 20}
	otherRun := model.TeamRun{ID: strings.Repeat("2", 32), OwnerKey: service.TeamBytesDigest(otherBytes), UserID: other.Id, AnswerUserID: answerID, State: "running"}
	changedAnswerRun := model.TeamRun{ID: strings.Repeat("3", 32), OwnerKey: service.TeamBytesDigest(changedAnswerBytes), UserID: owner.Id, AnswerUserID: "different-answer-owner", State: "running"}
	require.NoError(t, model.DB.Create(&run).Error)
	require.NoError(t, model.DB.Create(&otherRun).Error)
	require.NoError(t, model.DB.Create(&changedAnswerRun).Error)
	for _, key := range []string{"TEAM_EXECUTION_ENABLED", "TEAM_CONTEXT_ENABLED", "TEAM_PLANNER_ENABLED", "TEAM_ROLE_RELAY_ENABLED", "TEAM_WAIT_SUPERVISOR_ENABLED"} {
		t.Setenv(key, "false")
	}
	engine := setupTeamBridgeRouter(t)
	for _, tc := range []struct {
		name, runID, protocol, auth string
		status                      int
	}{
		{"protocol required", run.ID, "", "Bearer sk-" + token.Key, http.StatusBadRequest},
		{"authentication required", run.ID, "team-context/v1", "", http.StatusUnauthorized},
		{"owner can read with gates off", run.ID, "team-context/v1", "Bearer sk-" + token.Key, http.StatusOK},
		{"different newapi owner", otherRun.ID, "team-context/v1", "Bearer sk-" + token.Key, http.StatusNotFound},
		{"different answer owner", changedAnswerRun.ID, "team-context/v1", "Bearer sk-" + token.Key, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/team/runs/"+tc.runID+"/waits?user_id=202&answer_user_id=forged", nil)
			request.Header.Set("Authorization", tc.auth)
			request.Header.Set("X-AiOpenTool-Team-Protocol", tc.protocol)
			request.Header.Set("X-Answer-User-Id", "forged")
			request.Header.Set("New-Api-User", "202")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			require.Equal(t, tc.status, response.Code, response.Body.String())
			if tc.status == http.StatusOK {
				var body struct {
					Success bool                 `json:"success"`
					Data    dto.TeamWaitSnapshot `json:"data"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
				assert.True(t, body.Success)
				assert.Equal(t, run.ID, body.Data.RunID)
				assert.Zero(t, body.Data.ObservedAt, "an unobserved run is not a successful scan")
				assert.Positive(t, body.Data.AsOf, "time of the read is distinct from the last observation")
				assert.Empty(t, body.Data.Items)
				assert.False(t, body.Data.Truncated)
			}
		})
	}
	var afterToken model.Token
	var afterRun model.TeamRun
	require.NoError(t, model.DB.First(&afterToken, token.Id).Error)
	require.NoError(t, model.DB.Where("id = ?", run.ID).First(&afterRun).Error)
	assert.Equal(t, token, afterToken, "status reads cannot charge quota or update token access")
	assert.Equal(t, run, afterRun, "status reads cannot advance, cancel or renew the run")
	for _, table := range []any{&model.TeamWaitRecord{}, &model.TeamWaitScanCursor{}} {
		var count int64
		require.NoError(t, model.DB.Model(table).Count(&count).Error)
		assert.Zero(t, count, "GET cannot create scans, cursors or observations")
	}
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamModelStep{}))
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamGrant{}))
}
