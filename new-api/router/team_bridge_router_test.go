package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/logger"
)

func setupTeamBridgeRouter(t *testing.T) *gin.Engine {
	t.Helper()
	t.Setenv("TEAM_DEFAULT_MAX_MODEL_STEPS", "")
	t.Setenv("TEAM_DEFAULT_MAX_COST_QUOTA", "")
	gin.SetMode(gin.TestMode)
	previousRateLimit := common.GlobalApiRateLimitEnable
	common.GlobalApiRateLimitEnable = false
	t.Cleanup(func() { common.GlobalApiRateLimitEnable = previousRateLimit })
	engine := gin.New()
	engine.Use(middleware.RequestId())
	engine.Use(sessions.Sessions("team-test", cookie.NewStore([]byte("team-bridge-test-session-key"))))
	SetApiRouter(engine)
	return engine
}

func setupTeamBridgeDB(t *testing.T) (model.User, model.User, model.Token) {
	t.Helper()
	previousDB, previousPath := model.DB, common.SQLitePath
	previousRedis, previousMaster := common.RedisEnabled, common.IsMasterNode
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	t.Setenv("SQL_DSN", "")
	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("ANSWER_AUTH_DSN", "")
	t.Setenv("ANSWER_AUTH_ENABLED", "false")
	t.Setenv("SQL_MAX_OPEN_CONNS", "1")
	common.SQLitePath = ":memory:"
	common.RedisEnabled, common.IsMasterNode = false, false
	t.Cleanup(func() {
		model.DB, common.SQLitePath = previousDB, previousPath
		common.RedisEnabled, common.IsMasterNode = previousRedis, previousMaster
		common.SetMainDatabaseType(previousMainType)
		common.SetLogDatabaseType(previousLogType)
	})
	// Use production initialization to establish dialect-specific token lookup
	// columns, with identity sync, external databases and migrations disabled.
	require.NoError(t, model.InitDB())
	model.DB.Logger = model.DB.Logger.LogMode(logger.Silent)
	sqlDB, err := model.DB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.CyberRiskUserState{}, &model.TeamTemplate{}, &model.TeamTemplateRole{}, &model.Team{}, &model.TeamRole{}, &model.TeamExecutionSnapshot{}))
	require.NoError(t, model.EnsureBuiltInTeamTemplates())
	owner := model.User{Id: 101, Username: "team-owner", AffCode: "owner101", Password: "test-only", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	other := model.User{Id: 202, Username: "other-owner", AffCode: "owner202", Password: "test-only", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&owner).Error)
	require.NoError(t, model.DB.Create(&other).Error)
	require.NoError(t, model.EnsureDefaultTeamsForUser(owner.Id))
	require.NoError(t, model.EnsureDefaultTeamsForUser(other.Id))
	// Token ID deliberately differs from owner ID; token_id must never scope teams.
	token := model.Token{Id: 901, UserId: owner.Id, Key: "teamreadtestkey", Status: common.TokenStatusEnabled, RemainQuota: 37, UsedQuota: 19}
	require.NoError(t, model.DB.Create(&token).Error)
	return owner, other, token
}

func TestTeamBridgeDisabledByDefault(t *testing.T) {
	t.Setenv("TEAM_BRIDGE_READ_ENABLED", "")
	engine := setupTeamBridgeRouter(t)
	for _, path := range []string{"/capabilities", "/instances", "/instances/1"} {
		t.Run(path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/team/bridge/v1"+path, nil))
			require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			var body map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
			assert.Equal(t, map[string]any{"error": map[string]any{
				"code": "team_bridge_disabled", "message": "team read bridge is disabled",
				"request_id": recorder.Header().Get(common.RequestIdKey), "retryable": false,
			}}, body)
			assert.NotEmpty(t, recorder.Header().Get(common.RequestIdKey))
		})
	}
}

func TestTeamBridgeCapabilitiesOwnerScopeUsesAuthenticatedIdentity(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	t.Setenv("TEAM_BRIDGE_READ_ENABLED", "true")
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("answer-linked-owner")}).Error)
	engine := setupTeamBridgeRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/api/team/bridge/v1/capabilities?user_id=202", nil)
	req.Header.Set("Authorization", "Bearer sk-"+token.Key)
	req.Header.Set("New-Api-User", "202")
	req.Header.Set("X-Answer-User-Id", "injected")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, req)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var body struct {
		Data struct {
			OwnerScope map[string]string `json:"owner_scope"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, map[string]string{"answer_user_id": "answer-linked-owner", "relay_user_id": "101"}, body.Data.OwnerScope)
	assert.NotContains(t, response.Body.String(), token.Key)
}

func TestTeamBridgeTokenOwnerIsolationAndReadOnlyProjection(t *testing.T) {
	t.Setenv("TEAM_BRIDGE_READ_ENABLED", "true")
	owner, other, token := setupTeamBridgeDB(t)
	engine := setupTeamBridgeRouter(t)
	var ownTeams, otherTeams []model.Team
	require.NoError(t, model.DB.Where("user_id = ?", owner.Id).Order("id").Find(&ownTeams).Error)
	require.NoError(t, model.DB.Where("user_id = ?", other.Id).Order("id").Find(&otherTeams).Error)
	require.Len(t, ownTeams, 3)
	require.Len(t, otherTeams, 3)
	request := httptest.NewRequest(http.MethodGet, "/api/team/bridge/v1/instances?user_id=202&owner_id=202&id=202", strings.NewReader(`{"user_id":202,"owner_id":202}`))
	request.Header.Set("Authorization", "Bearer sk-"+token.Key)
	request.Header.Set("New-Api-User", "202")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var body struct {
		Success bool `json:"success"`
		Data    struct {
			Instances []struct {
				ID    int64            `json:"id"`
				Roles []map[string]any `json:"roles"`
			} `json:"instances"`
			Templates []map[string]any `json:"templates"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
	assert.True(t, body.Success)
	require.Len(t, body.Data.Instances, len(ownTeams))
	assert.Len(t, body.Data.Templates, 3)
	for i, instance := range body.Data.Instances {
		assert.Equal(t, ownTeams[i].ID, instance.ID)
		assert.NotEmpty(t, instance.Roles)
	}
	for _, forbidden := range []string{`"user_id"`, `"token_key"`, `"password"`, `"created_at"`, token.Key} {
		assert.NotContains(t, recorder.Body.String(), forbidden)
	}
	for _, tc := range []struct {
		name   string
		id     string
		status int
	}{
		{"own", fmt.Sprint(ownTeams[0].ID), http.StatusOK},
		{"other", fmt.Sprint(otherTeams[0].ID), http.StatusNotFound},
		{"absent", "999999", http.StatusNotFound},
		{"invalid", "0", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/team/bridge/v1/instances/"+tc.id+"?owner_id=202", nil)
			req.Header.Set("Authorization", "Bearer sk-"+token.Key)
			req.Header.Set("New-Api-User", "202")
			result := httptest.NewRecorder()
			engine.ServeHTTP(result, req)
			assert.Equal(t, tc.status, result.Code, result.Body.String())
			if tc.status == http.StatusNotFound {
				assert.JSONEq(t, `{"success":false,"message":"team resource not found"}`, result.Body.String())
			}
		})
	}
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	assert.Equal(t, token, after, "team reads must not consume quota or update token access time")
	var count int64
	require.NoError(t, model.DB.Model(&model.Team{}).Count(&count).Error)
	assert.EqualValues(t, 6, count, "discovery must not provision extra teams")

	emptyOwner := model.User{Id: 303, Username: "empty-owner", AffCode: "owner303", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&emptyOwner).Error)
	emptyToken := model.Token{UserId: emptyOwner.Id, Key: "emptyteamowner", Status: common.TokenStatusEnabled}
	require.NoError(t, model.DB.Create(&emptyToken).Error)
	emptyRequest := httptest.NewRequest(http.MethodGet, "/api/team/bridge/v1/instances", nil)
	emptyRequest.Header.Set("Authorization", "Bearer sk-"+emptyToken.Key)
	emptyResult := httptest.NewRecorder()
	engine.ServeHTTP(emptyResult, emptyRequest)
	require.Equal(t, http.StatusOK, emptyResult.Code, emptyResult.Body.String())
	var emptyBody struct {
		Data struct {
			Instances []any `json:"instances"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(emptyResult.Body.Bytes(), &emptyBody))
	assert.NotNil(t, emptyBody.Data.Instances)
	assert.Empty(t, emptyBody.Data.Instances)
	require.NoError(t, model.DB.Model(&model.Team{}).Where("user_id = ?", emptyOwner.Id).Count(&count).Error)
	assert.Zero(t, count, "reading an unprovisioned owner must not create default teams")
}

func TestTeamBridgeCapabilitiesAndAuthentication(t *testing.T) {
	t.Setenv("TEAM_BRIDGE_READ_ENABLED", "true")
	owner, _, token := setupTeamBridgeDB(t)
	engine := setupTeamBridgeRouter(t)
	for _, tc := range []struct {
		name, authorization           string
		tokenStatus, userStatus, want int
	}{
		{"valid", "Bearer sk-" + token.Key, common.TokenStatusEnabled, common.UserStatusEnabled, http.StatusOK},
		{"missing", "", common.TokenStatusEnabled, common.UserStatusEnabled, http.StatusUnauthorized},
		{"unknown", "Bearer sk-unknown", common.TokenStatusEnabled, common.UserStatusEnabled, http.StatusUnauthorized},
		{"revoked", "Bearer sk-" + token.Key, common.TokenStatusDisabled, common.UserStatusEnabled, http.StatusUnauthorized},
		{"disabled user", "Bearer sk-" + token.Key, common.TokenStatusEnabled, common.UserStatusDisabled, http.StatusForbidden},
		{"expired read allowed", "Bearer sk-" + token.Key, common.TokenStatusExpired, common.UserStatusEnabled, http.StatusOK},
		{"exhausted read allowed", "Bearer sk-" + token.Key, common.TokenStatusExhausted, common.UserStatusEnabled, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Update("status", tc.tokenStatus).Error)
			require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Update("status", tc.userStatus).Error)
			request := httptest.NewRequest(http.MethodGet, "/api/team/bridge/v1/capabilities", nil)
			request.Header.Set("Authorization", tc.authorization)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)
			require.Equal(t, tc.want, recorder.Code, recorder.Body.String())
			if tc.want == http.StatusOK {
				assert.JSONEq(t, `{"success":true,"message":"","data":{"protocol":"team-read/v1","read_enabled":true,"execution_enabled":false,"context_execution":{"protocol":"team-context/v1","enabled":false},"default_budget":{"configured":false,"source":"server_default"}}}`, recorder.Body.String())
			}
		})
	}
	require.NoError(t, model.DB.Delete(&model.Token{}, token.Id).Error)
	deletedRequest := httptest.NewRequest(http.MethodGet, "/api/team/bridge/v1/instances", nil)
	deletedRequest.Header.Set("Authorization", "Bearer sk-"+token.Key)
	deletedResult := httptest.NewRecorder()
	engine.ServeHTTP(deletedResult, deletedRequest)
	assert.Equal(t, http.StatusUnauthorized, deletedResult.Code, deletedResult.Body.String())
}

func TestTeamBridgeHasNoWriteOrExecutionRoutesAndLeavesPanelAuthIntact(t *testing.T) {
	t.Setenv("TEAM_BRIDGE_READ_ENABLED", "true")
	owner, _, token := setupTeamBridgeDB(t)
	engine := setupTeamBridgeRouter(t)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		for _, path := range []string{"/capabilities", "/instances", "/instances/1", "/instances/1/roles/assistant/model", "/dispatch", "/submit"} {
			req := httptest.NewRequest(method, "/api/team/bridge/v1"+path, strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer sk-"+token.Key)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			assert.Equal(t, http.StatusNotFound, recorder.Code, method+" "+path)
		}
	}
	panelAccessToken := "panel-access-test-token"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Update("access_token", panelAccessToken).Error)
	for _, enabled := range []string{"false", "true"} {
		t.Setenv("TEAM_BRIDGE_READ_ENABLED", enabled)
		for _, path := range []string{"/api/team/templates", "/api/team/instances"} {
			for _, tc := range []struct {
				authorization string
				success       bool
				status        int
			}{
				{"", false, http.StatusUnauthorized},
				{"Bearer sk-" + token.Key, false, http.StatusOK},
				{"Bearer " + panelAccessToken, true, http.StatusOK},
			} {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.Header.Set("Authorization", tc.authorization)
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, req)
				require.Equal(t, tc.status, recorder.Code, recorder.Body.String())
				var body struct {
					Success bool `json:"success"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
				assert.Equal(t, tc.success, body.Success, path+" bridge enabled="+enabled)
			}
		}
	}
}
