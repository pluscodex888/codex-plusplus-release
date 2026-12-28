package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamDispatchGrantHTTPRejectsMissingTokenBeforePreparation(t *testing.T) {
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	owner, request, dispatches := teamDispatchHTTPFixture(t)
	// This fixture deliberately has no quote, patrol or bundle tables. Invalid
	// grant input must be rejected before any of those mutation paths is used.
	for _, token := range []string{"", "invalid-token"} {
		body, err := common.Marshal(map[string]any{"task_id": request.TaskID, "client_instance_id": "", "grant_token": token})
		require.NoError(t, err)
		recorder := httptest.NewRecorder()
		httpRequest := httptest.NewRequest(http.MethodPost, "/api/team/runs/"+request.RunID+"/grants", bytes.NewReader(body))
		IssueTeamGrant(teamDispatchHTTPContext(httpRequest, recorder, owner, request.RunID, ""))
		require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
		assert.Contains(t, recorder.Body.String(), "team_grant_token_required")
	}
	var stored model.TeamTask
	require.NoError(t, dispatches.DB.First(&stored, "id = ?", request.TaskID).Error)
	assert.Equal(t, "ready", stored.State)
	assert.Equal(t, request.TaskRevision, stored.Version)
	var count int64
	require.NoError(t, dispatches.DB.Model(&model.TeamDispatchEvent{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestTeamDispatchGrantHTTPRecoveryCannotFallThroughToAdmission(t *testing.T) {
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	owner, request, dispatches := teamDispatchHTTPFixture(t)
	require.NoError(t, dispatches.DB.AutoMigrate(&model.TeamGrant{}))
	binding := dto.TeamGrantRecoveryBinding{SessionID: request.SessionID, WorkspaceEpoch: request.WorkspaceEpoch, RunVersion: request.RunVersion, WorkerEpoch: request.WorkerEpoch, TaskRevision: request.TaskRevision, BundleDigest: strings.Repeat("a", 64)}
	for _, extra := range []map[string]any{
		{}, {"renew_grant_id": "original"}, {"dispatch_key": "another-admission"}, {"dispatch_payload": map[string]any{}}, {"recover_grant": map[string]any{}}, {"recover_grant": true},
	} {
		body := map[string]any{"task_id": request.TaskID, "client_instance_id": "", "grant_token": strings.Repeat("a1", 32), "recover_grant": binding}
		for key, value := range extra {
			body[key] = value
		}
		raw, err := common.Marshal(body)
		require.NoError(t, err)
		recorder := httptest.NewRecorder()
		httpRequest := httptest.NewRequest(http.MethodPost, "/api/team/runs/"+request.RunID+"/grants", bytes.NewReader(raw))
		IssueTeamGrant(teamDispatchHTTPContext(httpRequest, recorder, owner, request.RunID, ""))
		if len(extra) == 0 {
			require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
			assert.Contains(t, recorder.Body.String(), "team_grant_recovery_unavailable")
		} else {
			require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
		}
	}
	var task model.TeamTask
	require.NoError(t, dispatches.DB.First(&task, "id = ?", request.TaskID).Error)
	assert.Equal(t, "ready", task.State)
	assert.Equal(t, request.TaskRevision, task.Version)
	var count int64
	require.NoError(t, dispatches.DB.Model(&model.TeamGrant{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, dispatches.DB.Model(&model.TeamDispatchEvent{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}
