package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamDashboardControllerScopesOwnerAndRejectsCallerIdentity(t *testing.T) {
	setupTeamControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}, &model.TeamProjectRepositoryBinding{}, &model.TeamProjectProgressSnapshot{}, &model.TeamTaskResultReviewEpisode{}, &model.TeamProjectDocumentVersion{}, &model.TeamRun{}))
	// Same canonical identity algorithm as existing team runtime ownership.
	identity, err := common.Marshal([]any{1, "answer-a"})
	require.NoError(t, err)
	sum := sha256.Sum256(identity)
	p := model.TeamProject{ID: "owned-project", OwnerKey: hex.EncodeToString(sum[:]), UserID: 1, AnswerUserID: "answer-a", TeamID: 11, ProjectKey: "owned"}
	require.NoError(t, model.DB.Create(&p).Error)
	require.NoError(t, model.DB.Create(&model.Team{ID: 11, UserID: 1, TemplateID: 1, Name: "Owned"}).Error)
	for _, test := range []struct {
		name, query  string
		user, status int
	}{{"owned", "", 1, 200}, {"foreign", "", 2, 404}, {"owner-in-query", "?user_id=1", 2, 400}, {"duplicate-page", "?limit=1&limit=2", 1, 400}, {"invalid-page", "?limit=101", 1, 400}} {
		t.Run(test.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/team/dashboard/projects/owned-project/documents"+test.query, nil)
			c.Params = gin.Params{{Key: "project_id", Value: p.ID}}
			c.Set("id", test.user)
			ListTeamDashboardDocuments(c)
			assert.Equal(t, test.status, w.Code, fmt.Sprintf("response: %s", w.Body.String()))
			if test.status == 200 {
				assert.Contains(t, w.Body.String(), "document_catalog_not_received")
				assert.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestTeamDashboardRecordStatusControllerReadOnlyOwnerAndQuery(t *testing.T) {
	setupTeamControllerTestDB(t)
	t.Setenv("TEAM_PROJECT_REPOSITORY_REGISTRY", "")
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}, &model.TeamProjectRepositoryBinding{}))
	identity, err := common.Marshal([]any{1, "answer-a"})
	require.NoError(t, err)
	sum := sha256.Sum256(identity)
	p := model.TeamProject{ID: "record-project", OwnerKey: hex.EncodeToString(sum[:]), UserID: 1, AnswerUserID: "answer-a", TeamID: 11, ProjectKey: "record"}
	require.NoError(t, model.DB.Create(&p).Error)
	require.NoError(t, model.DB.Create(&model.Team{ID: 11, UserID: 1, TemplateID: 1, Name: "Owned"}).Error)
	for _, tc := range []struct {
		user, status int
		query        string
	}{{1, 200, ""}, {2, 404, ""}, {1, 400, "?start=true"}, {1, 400, "?user_id=2"}} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/team/dashboard/projects/record-project/record-status"+tc.query, nil)
		c.Params = gin.Params{{Key: "project_id", Value: p.ID}}
		c.Set("id", tc.user)
		GetTeamProjectRecordStatus(c)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		if tc.status == 200 {
			require.Contains(t, w.Body.String(), `"stage":"unavailable"`)
			require.Contains(t, w.Body.String(), `"git_commit":null`)
			require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		}
	}
	var after model.TeamProject
	require.NoError(t, model.DB.First(&after, "id = ?", p.ID).Error)
	require.Equal(t, p, after)
}
