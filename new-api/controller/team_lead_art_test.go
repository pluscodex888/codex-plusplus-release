package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLeadArtTemplateAndInstanceHTTPContracts(t *testing.T) {
	setupTeamControllerTestDB(t)
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/team/templates/heavy", nil)
	c.Params = gin.Params{{Key: "template_key", Value: model.TeamTemplateHeavy}}
	GetTeamTemplate(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	var template struct {
		Success bool                 `json:"success"`
		Data    teamTemplateResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &template))
	require.True(t, template.Success)
	assert.EqualValues(t, 2, template.Data.Revision)
	assert.Equal(t, model.TeamHeavyLeadArtTemplateContract, template.Data.ContractVersion)
	require.Len(t, template.Data.Roles, 8)
	for _, role := range template.Data.Roles {
		if role.RoleKey == model.TeamRoleLeadArt {
			assert.Equal(t, model.TeamLeadArtContractVersion, role.ContractVersion)
			assert.Equal(t, "gpt-5.6-sol", role.DefaultModel)
			assert.Equal(t, "high", role.DefaultReasoningEffort)
		} else {
			assert.Equal(t, model.TeamRoleContractVersion, role.ContractVersion)
		}
	}
	team, _, err := model.CreateTeamForUser(context.Background(), 991, model.TeamTemplateHeavy, "自己的大型团队", "")
	require.NoError(t, err)
	for _, userID := range []int{991, 992} {
		recorder = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/team/instances/"+strconv.FormatInt(team.ID, 10), nil)
		c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(team.ID, 10)}}
		c.Set("id", userID)
		GetUserTeam(c)
		if userID == 992 {
			assert.Equal(t, http.StatusNotFound, recorder.Code)
			continue
		}
		require.Equal(t, http.StatusOK, recorder.Code)
		var response struct {
			Data teamResponse `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		require.Len(t, response.Data.Roles, 8)
		for _, role := range response.Data.Roles {
			if role.RoleKey == model.TeamRoleLeadArt {
				assert.Equal(t, model.TeamLeadArtContractVersion, role.ContractVersion)
				assert.Equal(t, "gpt-5.6-sol", role.EffectiveModel)
			}
		}
	}
}
