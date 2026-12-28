package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTeamRunProjectionRetainsOriginalClientWorkspaceIdentity(t *testing.T) {
	for _, state := range []string{"running", "canceled", "completed"} {
		t.Run(state, func(t *testing.T) {
			router, run := teamRunProjectionFixture(t)
			run.State = state
			run.ClientInstanceID, run.WorkspaceID, run.WorkspaceEpoch = "original-client", "original-workspace", "original-epoch"
			require.NoError(t, model.DB.Create(&run).Error)
			data := readTeamRunProjection(t, router, run.ID)
			for name, expected := range map[string]string{"client_instance_id": run.ClientInstanceID, "workspace_id": run.WorkspaceID, "workspace_epoch": run.WorkspaceEpoch} {
				require.Contains(t, data, name)
				var actual string
				require.NoError(t, common.Unmarshal(data[name], &actual))
				require.Equal(t, expected, actual, name)
			}
			require.Equal(t, "4", string(data["version"]))
			require.Equal(t, "3", string(data["worker_epoch"]))
			require.NotContains(t, data, "grant_token")
			require.NotContains(t, data, "token_hash")
		})
	}
}

func TestTeamRunProjectionIdentityRemainsOwnerIsolated(t *testing.T) {
	_, run := teamRunProjectionFixture(t)
	run.ClientInstanceID, run.WorkspaceID, run.WorkspaceEpoch = "private-original-client", "private-original-workspace", "private-original-epoch"
	require.NoError(t, model.DB.Create(&run).Error)
	for _, foreign := range []string{"new_api_user", "answer_user"} {
		t.Run(foreign, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				userID, answerID := run.UserID, run.AnswerUserID
				if foreign == "new_api_user" {
					userID++
				} else {
					answerID = "different-answer-owner"
				}
				c.Set("id", userID)
				common.SetContextKey(c, constant.ContextKeyAnswerUserID, answerID)
				c.Next()
			})
			router.GET("/runs/:run_id", GetTeamRun)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/runs/"+run.ID, nil))
			require.NotEqual(t, http.StatusOK, w.Code)
			require.NotContains(t, w.Body.String(), run.ClientInstanceID)
			require.NotContains(t, w.Body.String(), run.WorkspaceID)
			require.NotContains(t, w.Body.String(), run.WorkspaceEpoch)
		})
	}
}
