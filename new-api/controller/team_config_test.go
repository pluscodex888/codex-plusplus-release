package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamConfigurationAPIKeepsNamesSeparateFromExecution(t *testing.T) {
	setupTeamControllerTestDB(t)
	owner := model.User{Username: "team-config-owner", AffCode: "config-owner"}
	require.NoError(t, model.DB.Create(&owner).Error)
	require.NoError(t, model.EnsureDefaultTeamsForUser(owner.Id))
	var team model.Team
	require.NoError(t, model.DB.Where("user_id = ?", owner.Id).First(&team).Error)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) { c.Set("id", owner.Id) })
	engine.GET("/api/team/instances/:id/configuration-snapshot", GetUserTeamExecutionSnapshot)
	engine.PATCH("/api/team/instances/:id/roles/:role_key/display-name", UpdateUserTeamRoleDisplayName)
	engine.GET("/api/team/instances/:id", GetUserTeam)
	path := fmt.Sprintf("/api/team/instances/%d", team.ID)
	before := httptest.NewRecorder()
	engine.ServeHTTP(before, httptest.NewRequest(http.MethodGet, path+"/configuration-snapshot", nil))
	require.Equal(t, http.StatusOK, before.Code, before.Body.String())
	for _, tc := range []struct {
		body    string
		status  int
		display string
	}{
		{`{"display_name":"小林"}`, 200, "助手·小林"},
		{`{"display_name":" "}`, 200, "助手"},
		{`{}`, 400, ""},
		{`{"display_name":null}`, 400, ""},
		{`{"display_name":"x","model":"other"}`, 400, ""},
		{`{"display_name":"a\nb"}`, 400, ""},
	} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPatch, path+"/roles/assistant/display-name", strings.NewReader(tc.body)))
		require.Equal(t, tc.status, recorder.Code, recorder.Body.String())
		if tc.status == 200 {
			var response struct {
				Data teamRole `json:"data"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, tc.display, response.Data.DisplayName)
			assert.Equal(t, "助手", response.Data.Name)
			assert.Equal(t, "glm-5.3-flash", response.Data.EffectiveModel)
			assert.False(t, response.Data.ModelChangeable)
		}
	}
	after := httptest.NewRecorder()
	engine.ServeHTTP(after, httptest.NewRequest(http.MethodGet, path+"/configuration-snapshot", nil))
	assert.JSONEq(t, before.Body.String(), after.Body.String())
	detail := httptest.NewRecorder()
	engine.ServeHTTP(detail, httptest.NewRequest(http.MethodGet, path, nil))
	var response struct {
		Data teamResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(detail.Body.Bytes(), &response))
	assert.Equal(t, team.ExecutionConfigRevision, response.Data.ExecutionConfigRevision)
	assert.Equal(t, team.CatalogRevision+2, response.Data.CatalogRevision)
	assert.Equal(t, team.DefaultName, response.Data.DefaultName)
	require.Len(t, response.Data.Roles, 5)
	for _, forbidden := range []string{`"user_id"`, `"config_json"`, `"role_name_override"`} {
		assert.NotContains(t, after.Body.String(), forbidden)
	}
}
