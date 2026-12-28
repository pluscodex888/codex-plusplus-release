package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamVisualDirectoryControllerExactProjectionAndStorageError(t *testing.T) {
	owner, run, raw := visualCandidateControllerFixture(t)
	candidate, err := (service.TeamVisualDesignCandidateService{DB: model.DB}).Register(t.Context(), owner, run.ID, "directory-http", raw)
	require.NoError(t, err)
	engine := visualCandidateControllerRouter(owner)
	engine.GET("/runs/:run_id/visual-design-candidates", ListTeamVisualDesignCandidates)
	path := "/runs/" + run.ID + "/visual-design-candidates"
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, 200, w.Code, w.Body.String())
	var response struct {
		Success bool                                   `json:"success"`
		Data    dto.TeamVisualDesignCandidateDirectory `json:"data"`
	}
	require.NoError(t, common.DecodeJsonStrict(w.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Len(t, response.Data.Candidates, 1)
	entry := response.Data.Candidates[0]
	assert.Equal(t, candidate.CandidateID, entry.CandidateID)
	assert.Equal(t, candidate.RawSHA256, entry.RawSHA256)
	assert.Equal(t, candidate.Digest, entry.Digest)
	assert.Equal(t, run.InputSnapshotID, entry.Source.InputSnapshotID)
	assert.Equal(t, run.GoalAnchorDigest, entry.Source.GoalAnchorDigest)
	assert.Empty(t, response.Data.NextCandidateID)
	for _, forbidden := range []string{"manifest_raw", "approved", "grant_token", "source_url"} {
		assert.NotContains(t, w.Body.String(), forbidden)
	}
	read := httptest.NewRecorder()
	engine.ServeHTTP(read, httptest.NewRequest(http.MethodGet, path+"/"+candidate.CandidateID, nil))
	require.Equal(t, 200, read.Code, read.Body.String())
	var full struct {
		Success bool                          `json:"success"`
		Data    dto.TeamVisualDesignCandidate `json:"data"`
	}
	require.NoError(t, common.DecodeJsonStrict(read.Body.Bytes(), &full))
	assert.Equal(t, string(raw), full.Data.ManifestRaw, "old exact GET retains its original body contract")
	require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("directory-http-db-error", func(query *gorm.DB) {
		if query.Statement.Table == "team_context_receipts" {
			query.AddError(errors.New("PRIVATE-directory-storage-detail"))
		}
	}))
	t.Cleanup(func() { require.NoError(t, model.DB.Callback().Query().Remove("directory-http-db-error")) })
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, 503, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "team_storage_unavailable")
	assert.NotContains(t, w.Body.String(), "PRIVATE")
	assert.NotContains(t, w.Body.String(), "candidates")
}

func TestTeamVisualDirectoryControllerRejectsQueryAndBodyOverrides(t *testing.T) {
	owner := service.TeamOwner{UserID: 1, AnswerUserID: "directory-owner"}
	engine := visualCandidateControllerRouter(owner)
	engine.GET("/runs/:run_id/visual-design-candidates", ListTeamVisualDesignCandidates)
	path := "/runs/" + strings.Repeat("1", 32) + "/visual-design-candidates"
	for _, query := range []string{"?project_id=forged", "?source={}", "?limit=100", "?after_candidate_id=", "?after_candidate_id=a", "?after_candidate_id=" + strings.Repeat("A", 32), "?after_candidate_id=" + strings.Repeat("a", 32) + "&after_candidate_id=" + strings.Repeat("b", 32), "?after_candidate_id=%GG", "?after_candidate_id=a;b"} {
		t.Run(query, func(t *testing.T) {
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+query, nil))
			require.Equal(t, 400, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "team_visual_design_directory_invalid")
		})
	}
	for _, length := range []int64{-1, 0, 2} {
		req := httptest.NewRequest(http.MethodGet, path, strings.NewReader("{}"))
		req.ContentLength = length
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, 400, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "team_visual_design_directory_invalid")
	}
}
