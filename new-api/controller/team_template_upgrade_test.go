package controller

import (
	"context"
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

func templateUpgradeHTTPFixture(t *testing.T) (*model.Team, *gin.Engine, string) {
	t.Helper()
	setupTeamControllerTestDB(t)
	ctx := context.Background()
	template, _, err := model.GetTeamTemplateByKey(ctx, model.TeamTemplateHeavy)
	require.NoError(t, err)
	// Reconstruct a genuine prior template before instantiating its immutable
	// snapshot; never rewrite an existing snapshot to fabricate the fixture.
	require.NoError(t, model.DB.Where("template_id = ? AND role_key = ?", template.ID, model.TeamRoleLeadArt).Delete(&model.TeamTemplateRole{}).Error)
	require.NoError(t, model.DB.Model(&model.TeamTemplate{}).Where("id = ?", template.ID).Updates(map[string]any{"revision": 1, "contract_version": model.TeamRoleContractVersion}).Error)
	team, _, err := model.CreateTeamForUser(ctx, 994, model.TeamTemplateHeavy, "原大型团队", "用户描述")
	require.NoError(t, err)
	require.NoError(t, model.EnsureBuiltInTeamTemplates())
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) { c.Set("id", team.UserID) })
	engine.POST("/api/team/instances/:id/template-upgrade", UpgradeUserTeamTemplate)
	engine.GET("/api/team/instances/:id", GetUserTeam)
	return team, engine, fmt.Sprintf("/api/team/instances/%d", team.ID)
}

func templateUpgradeHTTPBody(team *model.Team, target int64) string {
	return fmt.Sprintf(`{"expected_template_revision":%d,"expected_execution_config_revision":%d,"expected_catalog_revision":%d,"target_template_revision":%d}`, team.TemplateRevision, team.ExecutionConfigRevision, team.CatalogRevision, target)
}

func TestTemplateUpgradeHTTPExplicitCASAndCurrentNoop(t *testing.T) {
	team, engine, path := templateUpgradeHTTPFixture(t)
	body := templateUpgradeHTTPBody(team, 2)
	for index, status := range []int{http.StatusOK, http.StatusConflict} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, path+"/template-upgrade", strings.NewReader(body)))
		require.Equal(t, status, recorder.Code, recorder.Body.String())
		if index == 0 {
			var response struct {
				Data teamResponse `json:"data"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, team.ID, response.Data.ID)
			assert.Equal(t, team.Name, response.Data.Name)
			require.Len(t, response.Data.Roles, 8)
			assert.EqualValues(t, 2, response.Data.TemplateRevision)
			assert.Equal(t, team.ExecutionConfigRevision+1, response.Data.ExecutionConfigRevision)
		}
	}
	current, _, err := model.GetTeamByIDForUser(context.Background(), team.ID, team.UserID)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, path+"/template-upgrade", strings.NewReader(templateUpgradeHTTPBody(current, 2))))
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response struct {
		Data teamResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, current.ExecutionConfigRevision, response.Data.ExecutionConfigRevision)
	assert.Equal(t, current.CatalogRevision, response.Data.CatalogRevision)
}

func TestTemplateUpgradeHTTPRejectsMissingInvalidAndForeignInput(t *testing.T) {
	team, engine, path := templateUpgradeHTTPFixture(t)
	valid := templateUpgradeHTTPBody(team, 2)
	for _, tc := range []struct{ name, body string }{
		{"empty", `{}`},
		{"null", `{"expected_template_revision":null,"expected_execution_config_revision":1,"expected_catalog_revision":1,"target_template_revision":2}`},
		{"missing_target", `{"expected_template_revision":1,"expected_execution_config_revision":1,"expected_catalog_revision":1}`},
		{"negative", strings.Replace(valid, `"expected_template_revision":1`, `"expected_template_revision":-1`, 1)},
		{"float", strings.Replace(valid, `"target_template_revision":2`, `"target_template_revision":2.5`, 1)},
		{"model_injection", strings.TrimSuffix(valid, "}") + `,"model":"injected"}`},
		{"oversized", strings.Repeat(" ", teamRequestBodyLimit) + valid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, path+"/template-upgrade", strings.NewReader(tc.body)))
			assert.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
		})
	}
	other, _, err := model.CreateTeamForUser(context.Background(), 995, model.TeamTemplateHeavy, "别人团队", "")
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/team/instances/%d/template-upgrade", other.ID), strings.NewReader(templateUpgradeHTTPBody(other, 2))))
	assert.Equal(t, http.StatusNotFound, recorder.Code)
	after, roles, err := model.GetTeamByIDForUser(context.Background(), team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, team.ExecutionConfigRevision, after.ExecutionConfigRevision)
	require.Len(t, roles, 7)
}
