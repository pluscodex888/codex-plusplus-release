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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamVisualDecisionDirectoryControllerWireAndStorageFailure(t *testing.T) {
	owner, _, receipt := contextReceiptControllerFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamVisualDecisionRecord{}))
	row := model.TeamVisualDecisionRecord{ID: common.GetUUID(), OwnerKey: receipt.OwnerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, ProjectID: receipt.ProjectID,
		ScopeID: common.GetUUID(), CandidateID: common.GetUUID(), Version: 2, Decision: "revoke", CreatedAtMs: 1700000000000,
		IdempotencyKey: "PRIVATE-key", EventID: "PRIVATE-event", RequestJSON: "PRIVATE-raw", DeviceSignature: "PRIVATE-signature", InputText: "PRIVATE-text"}
	require.NoError(t, model.DB.Create(&row).Error)
	engine := visualCandidateControllerRouter(owner)
	engine.GET("/projects/:project_id/visual-design-decisions/directory", ListTeamVisualDecisions)
	path := "/projects/" + receipt.ProjectID + "/visual-design-decisions/directory"
	for _, suffix := range []string{"", "?after_decision_id="} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+suffix, nil))
		require.Equal(t, 200, w.Code, w.Body.String())
		var response struct {
			Success bool                            `json:"success"`
			Data    dto.TeamVisualDecisionDirectory `json:"data"`
		}
		require.NoError(t, common.DecodeJsonStrict(w.Body.Bytes(), &response))
		assert.True(t, response.Success)
		require.Len(t, response.Data.Decisions, 1)
		assert.Equal(t, dto.TeamVisualDecisionDirectoryEntry{DecisionID: row.ID, ScopeID: row.ScopeID, CandidateID: row.CandidateID, RecordedVersion: 2, Decision: "revoke", CreatedAtMs: row.CreatedAtMs}, response.Data.Decisions[0])
		assert.Empty(t, response.Data.NextDecisionID)
		assert.NotContains(t, w.Body.String(), "PRIVATE")
	}
	require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("decision-directory-http-error", func(tx *gorm.DB) { tx.AddError(errors.New("PRIVATE-storage-error")) }))
	t.Cleanup(func() { require.NoError(t, model.DB.Callback().Query().Remove("decision-directory-http-error")) })
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, 503, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "team_storage_unavailable")
	assert.NotContains(t, w.Body.String(), "PRIVATE")
	assert.NotContains(t, w.Body.String(), "decisions")
}

func TestTeamVisualDecisionDirectoryControllerExactQueryAndEmptyBody(t *testing.T) {
	owner, _, receipt := contextReceiptControllerFixture(t)
	engine := visualCandidateControllerRouter(owner)
	engine.GET("/projects/:project_id/visual-design-decisions/directory", ListTeamVisualDecisions)
	path := "/projects/" + receipt.ProjectID + "/visual-design-decisions/directory"
	for _, suffix := range []string{"?limit=21", "?project_id=other", "?idempotency_key=other", "?after_decision_id=a", "?after_decision_id=" + strings.Repeat("A", 32), "?after_decision_id=&after_decision_id=", "?after_decision_id=%GG", "?after_decision_id=a;b"} {
		t.Run(suffix, func(t *testing.T) {
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+suffix, nil))
			require.Equal(t, 400, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "team_visual_decision_directory_invalid")
		})
	}
	for _, length := range []int64{-1, 0, 2} {
		req := httptest.NewRequest(http.MethodGet, path, strings.NewReader("{}"))
		req.ContentLength = length
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, 400, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "team_visual_decision_directory_invalid")
	}
}
