package controller

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTeamCapturedProgressHTTPFixedTaskAndAccess(t *testing.T) {
	setupTeamControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}, &model.TeamProjectRepositoryBinding{}, &model.TeamRun{}, &model.TeamTask{}, &model.TeamTaskDependency{}, &model.TeamExecutionSnapshot{}, &model.TeamRoleSubmission{}, &model.TeamSemanticAcceptance{}, &model.TeamTaskResultReviewEpisode{}, &model.TeamGap{}, &model.TeamToolOperation{}, &model.TeamModelStep{}, &model.TeamExpertEscalation{}, &model.TeamProjectDocumentVersion{}, &model.TeamRunEvent{}, &model.TeamProjectFactCapture{}, &model.TeamProjectFactCaptureSource{}, &model.TeamProjectFactCaptureHead{}, &model.TeamProjectExecutionIndex{}))
	require.NoError(t, model.DB.AutoMigrate(model.TeamProjectFactStagingModels()...))
	identity, err := common.Marshal([]any{1, ""})
	require.NoError(t, err)
	p := model.TeamProject{ID: "fixed-progress-project", SourceKey: "fixed-progress-source", UserID: 1, OwnerKey: service.TeamBytesDigest(identity), RepositoryBindingID: "progress-binding", AIEnabled: true}
	require.NoError(t, model.DB.Create(&p).Error)
	require.NoError(t, model.DB.Create(&model.TeamProjectRepositoryBinding{ID: p.RepositoryBindingID, OwnerKey: p.OwnerKey, ProjectID: p.ID, Private: true, AuthorizationRef: "fixture", State: "authorized", Revision: 1, NormalizedRemote: "https://example.test/owner/repo.git", Branch: "main"}).Error)
	require.NoError(t, model.DB.Create(&model.TeamRun{ID: "fixed-run", OwnerKey: p.OwnerKey, ProjectID: p.ID, UserID: 1, Version: 1}).Error)
	require.NoError(t, model.DB.Create(&model.TeamTask{ID: "fixed-task", RunID: "fixed-run", TaskKey: "frozen-key", RoleKey: "programmer", PlanVersion: 1, State: "running", ResultJSON: `{"secret":"never in HTTP"}`}).Error)
	facts := service.TeamProjectFactCaptureService{DB: model.DB}
	cut, err := facts.EnsureCurrent(context.Background(), p.UserID, p.ID)
	require.NoError(t, err)
	require.NoError(t, model.DB.Where("id = ?", "fixed-task").Delete(&model.TeamTask{}).Error)
	version := "fact-progress-v1:" + cut.Capture.ID
	for _, tc := range []struct {
		version      string
		user, status int
		detail       bool
	}{
		{"progress-current", 1, 200, false}, {version, 1, 200, true}, {version, 2, 404, true}, {version, 2, 404, false}, {"fact-progress-v1:unknown", 1, 404, true},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/?data_version="+tc.version, nil)
		c.Set("id", tc.user)
		c.Params = gin.Params{{Key: "project_id", Value: p.ID}, {Key: "task_id", Value: "fixed-task"}}
		if tc.detail {
			GetTeamDashboardTask(c)
		} else {
			GetTeamDashboardProgress(c)
		}
		require.Equal(t, tc.status, w.Code, w.Body.String())
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		require.NotContains(t, w.Body.String(), "never in HTTP")
		if tc.status == 200 {
			require.Contains(t, w.Body.String(), version)
			require.Contains(t, w.Body.String(), "frozen-key")
		}
	}
}
