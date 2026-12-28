package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamRunLookupHTTPDoesNotEnqueuePlanningRun(t *testing.T) {
	router, run := teamRunProjectionFixture(t)
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	t.Setenv("TEAM_PLANNER_ENABLED", "true")
	require.NoError(t, model.DB.AutoMigrate(&model.TeamContextReceipt{}, &model.TeamRunTurn{}))
	run.State = "planning"
	require.NoError(t, model.DB.Create(&run).Error)
	envelope := `{"history":{"items":[]}}`
	digest, err := service.TeamJSONDigest([]byte(envelope))
	require.NoError(t, err)
	receipt := model.TeamContextReceipt{ID: "lookup-receipt", OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, SessionID: run.SessionID, ClientTurnID: "lookup-turn", Digest: digest, EnvelopeJSON: model.TeamDocument(envelope), HistoryJSON: `[]`, HistoryBytes: 2}
	require.NoError(t, model.DB.Create(&receipt).Error)
	request := dto.TeamStartRequest{Model: "team:1", ContextReceiptID: receipt.ID, ClientTurnID: receipt.ClientTurnID, IdempotencyKey: "lookup-start", Input: json.RawMessage(`"explain this briefly"`)}
	raw, err := common.Marshal(request)
	require.NoError(t, err)
	digest, err = service.TeamJSONDigest(raw)
	require.NoError(t, err)
	turn := model.TeamRunTurn{ID: "lookup-accepted-turn", OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, SessionID: run.SessionID, ClientTurnID: request.ClientTurnID, IdempotencyKey: request.IdempotencyKey, RunID: run.ID, RunVersion: run.Version, InputSnapshotID: receipt.ID, RequestDigest: digest}
	require.NoError(t, model.DB.Create(&turn).Error)
	router.POST("/api/team/runs/lookup", LookupTeamRun)
	for i := 0; i < 2; i++ {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/team/runs/lookup", bytes.NewReader(raw)))
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var response struct {
			Success bool                `json:"success"`
			Data    dto.TeamRunAccepted `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		assert.True(t, response.Success)
		assert.Equal(t, run.ID, response.Data.RunID)
		assert.Equal(t, "planning", response.Data.State)
		assert.NotContains(t, recorder.Body.String(), "explain this briefly")
	}
	// These tables were intentionally not created: lookup cannot touch any
	// planner/model ledger even when both execution switches are enabled.
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamPlannerAttempt{}))
	teamPlannerWorkers.Lock()
	assert.Nil(t, teamPlannerWorkers.byRun[run.ID])
	teamPlannerWorkers.Unlock()
	bad := httptest.NewRecorder()
	router.ServeHTTP(bad, httptest.NewRequest(http.MethodPost, "/api/team/runs/lookup", bytes.NewBufferString(`{"owner_id":42}`)))
	assert.Equal(t, http.StatusBadRequest, bad.Code)
}
