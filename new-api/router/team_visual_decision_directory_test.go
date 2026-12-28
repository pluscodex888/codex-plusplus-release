package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualDecisionDirectoryRouteRecoveryAndStaticPrecedence(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}, &model.TeamVisualDecisionRecord{}))
	for _, key := range []string{"TEAM_CONTEXT_ENABLED", "TEAM_EXECUTION_ENABLED", "TEAM_PLANNER_ENABLED", "TEAM_ROLE_RELAY_ENABLED"} {
		t.Setenv(key, "false")
	}
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", "")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", "")
	engine := setupTeamBridgeRouter(t)
	projectID := strings.Repeat("a", 32)
	base := "/api/team/projects/" + projectID + "/visual-design-decisions"
	send := func(path, protocol, authorization string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-AiOpenTool-Team-Protocol", protocol)
		req.Header.Set("Authorization", authorization)
		req.Header.Set("X-Answer-User-Id", "forged")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	auth := "Bearer sk-" + token.Key
	assert.Equal(t, 400, send(base+"/directory", "", auth).Code)
	assert.Equal(t, 401, send(base+"/directory", "team-context/v1", "").Code)
	w := send(base+"/directory", "team-context/v1", auth)
	require.Equal(t, 401, w.Code)
	assert.Contains(t, w.Body.String(), "team_auth_required")
	answerID := "decision-directory-router-owner"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(answerID)}).Error)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Updates(map[string]any{"remain_quota": 0, "unlimited_quota": false}).Error)
	ownerRaw, err := common.Marshal([]any{owner.Id, answerID})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.TeamProject{ID: projectID, SourceKey: "directory-router", OwnerKey: service.TeamBytesDigest(ownerRaw), UserID: owner.Id, AnswerUserID: answerID}).Error)
	var before model.Token
	require.NoError(t, model.DB.First(&before, token.Id).Error)
	w = send(base+"/directory", "team-context/v1", auth)
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"decisions":[]`)
	assert.Contains(t, w.Body.String(), `"schema":"team-visual-decision-directory/v1"`)
	for _, tc := range []struct {
		suffix string
		status int
		code   string
	}{
		{"", 400, "team_visual_decision_invalid"},
		{"?idempotency_key=lost_ack", 404, "team_visual_decision_not_found"},
		{"?idempotency_key=a&idempotency_key=b", 400, "team_visual_decision_invalid"},
		{"/" + strings.Repeat("b", 32), 404, "team_visual_decision_not_found"},
		{"/directory?limit=100", 400, "team_visual_decision_directory_invalid"},
	} {
		t.Run(tc.suffix, func(t *testing.T) {
			w := send(base+tc.suffix, "team-context/v1", auth)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.code)
		})
	}
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	assert.Equal(t, before, after, "recovery read does not spend quota or mutate token use")
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamRun{}))
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamGrant{}))
}
