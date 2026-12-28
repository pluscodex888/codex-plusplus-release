package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamUsageTargetPriceUsesTargetPoolAndRequiresEnabledRoute(t *testing.T) {
	setupTeamControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
	oldPrice := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrice)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"usage-target":0.002}`))
	channel := model.Channel{Id: 31, Name: "target", Key: "fixture", Status: common.ChannelStatusEnabled, Models: "usage-target"}
	require.NoError(t, model.DB.Create(&channel).Error)
	catalog, err := model.GetEnabledModelPoolCatalogContext(context.Background())
	require.NoError(t, err)
	resolve := teamUsagePriceResolver(context.Background(), 1, "default", catalog)
	price, group, err := resolve("usage-target", "default", "high")
	require.NoError(t, err)
	assert.Equal(t, model.VirtualRelayPoolGroup, group)
	assert.EqualValues(t, 1, price.GroupRatioInfo.GroupRatio, "target virtual pool does not inherit original default multiplier")
	_, _, err = resolve("nonexistent-target", "default", "high")
	require.Error(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = teamUsagePriceResolver(ctx, 1, "default", catalog)("usage-target", "default", "high")
	require.Error(t, err)
}

func TestTeamUsageControllerOwnedEmptyAndStrictWindow(t *testing.T) {
	setupTeamControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}, &model.TeamTask{}, &model.TeamModelStep{}, &model.TeamPlannerAttempt{}, &model.TeamRoleRelayAttempt{}))
	user := model.User{Username: "usage-owner", Password: "password"}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.EnsureDefaultTeamsForUser(user.Id))
	var team model.Team
	require.NoError(t, model.DB.Where("user_id = ?", user.Id).First(&team).Error)
	for _, tc := range []struct {
		name, query  string
		user, status int
	}{{"owned", "start=100&end=200&timezone_offset_minutes=480", user.Id, 200}, {"foreign", "start=100&end=200&timezone_offset_minutes=480", user.Id + 1, 404}, {"missing", "start=100&end=200", user.Id, 400}, {"duplicate", "start=100&start=1&end=200&timezone_offset_minutes=0", user.Id, 400}, {"oversized", "start=0&end=99999999&timezone_offset_minutes=0", user.Id, 400}, {"unknown-selector", "start=100&end=200&timezone_offset_minutes=0&user_id=10", user.Id, 400}} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/team/instances/1/usage?"+tc.query, nil)
			c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(team.ID, 10)}}
			c.Set("id", tc.user)
			GetTeamUsage(c)
			assert.Equal(t, tc.status, w.Code)
			if tc.status == 200 {
				var result map[string]any
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
				assert.Equal(t, true, result["success"])
				assert.Contains(t, w.Body.String(), `"recorded_quota":0`)
				assert.Contains(t, w.Body.String(), `"roles":[]`)
			}
		})
	}
}
