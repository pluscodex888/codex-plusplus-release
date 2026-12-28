package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTeamControllerTestDB(t *testing.T) {
	t.Helper()
	previousDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TeamTemplate{}, &model.TeamTemplateRole{}, &model.Team{}, &model.TeamRole{}, &model.TeamExecutionSnapshot{}))
	model.DB = db
	require.NoError(t, model.EnsureBuiltInTeamTemplates())
	t.Cleanup(func() { model.DB = previousDB })
}

func TestListTeamTemplatesReturnsAllBuiltIns(t *testing.T) {
	setupTeamControllerTestDB(t)
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/team/templates", nil)
	context, _ := gin.CreateTestContext(recorder)
	context.Request = request

	ListTeamTemplates(context)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool `json:"success"`
		Data    []struct {
			TemplateKey string `json:"template_key"`
			Roles       []struct {
				DefaultModel string `json:"default_model"`
			} `json:"roles"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.True(t, response.Success)
	require.Len(t, response.Data, 3)
	assert.Equal(t, model.TeamTemplateSmallElite, response.Data[0].TemplateKey)
	assert.NotEmpty(t, response.Data[0].Roles)
}

func TestUpdateAssistantModelIsRejectedByTeamAPI(t *testing.T) {
	setupTeamControllerTestDB(t)
	user := model.User{Username: "team-controller-user", Password: "password"}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.EnsureDefaultTeamsForUser(user.Id))
	var team model.Team
	require.NoError(t, model.DB.Where("user_id = ? AND template_key = ?", user.Id, model.TeamTemplateMedium).First(&team).Error)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPatch, "/api/team/instances/1/roles/assistant/model", strings.NewReader(`{"model":"replacement"}`))
	context, _ := gin.CreateTestContext(recorder)
	context.Request = request
	context.Params = gin.Params{{Key: "id", Value: "1"}, {Key: "role_key", Value: model.TeamRoleAssistant}}
	context.Set("id", user.Id)

	UpdateUserTeamRoleModel(context)

	assert.Equal(t, http.StatusConflict, recorder.Code)
}
