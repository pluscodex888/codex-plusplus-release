package router

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/logger"
)

// Uses the registered public routes and actual token/linked-owner middleware.
// The database and renderer result are synthetic. This does not claim a new
// native screenshot or a live user approval, nor does it replace those gates.
func TestTeamCaptureAuthenticatedHTTPEntry(t *testing.T) {
	dir := os.Getenv("TEAM_CAPTURE_HTTP_FIXTURE")
	if dir == "" {
		t.Skip("explicit exported local fixture required")
	}
	require.True(t, filepath.IsAbs(dir) && strings.HasPrefix(strings.ToLower(dir), `D:\team-scratch\`))
	raw, err := os.ReadFile(filepath.Join(dir, "fixture.json"))
	require.NoError(t, err)
	var fixture struct {
		RunID         string `json:"run_id"`
		GrantID       string `json:"grant_id"`
		GrantToken    string `json:"grant_token"`
		BindingDigest string `json:"binding_digest"`
		ClientID      string `json:"client_instance_id"`
		Synthetic     bool   `json:"synthetic"`
	}
	require.NoError(t, common.Unmarshal(raw, &fixture))
	require.True(t, fixture.Synthetic)
	beforeDB, beforePath := model.DB, common.SQLitePath
	beforeRedis, beforeMaster := common.RedisEnabled, common.IsMasterNode
	beforeMain, beforeLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		model.DB, common.SQLitePath = beforeDB, beforePath
		common.RedisEnabled, common.IsMasterNode = beforeRedis, beforeMaster
		common.SetMainDatabaseType(beforeMain)
		common.SetLogDatabaseType(beforeLog)
	})
	for key, value := range map[string]string{"SQL_DSN": "", "LOG_SQL_DSN": "", "ANSWER_AUTH_DSN": "", "ANSWER_AUTH_ENABLED": "false", "SQL_MAX_OPEN_CONNS": "1", "TEAM_CONTEXT_ENABLED": "true", "TEAM_EXECUTION_ENABLED": "true", "TEAM_PLANNER_ENABLED": "true", "TEAM_ROLE_RELAY_ENABLED": "true"} {
		t.Setenv(key, value)
	}
	common.SQLitePath = filepath.Join(dir, "fixture.db")
	common.RedisEnabled, common.IsMasterNode = false, false
	require.NoError(t, model.InitDB())
	model.DB.Logger = model.DB.Logger.LogMode(logger.Silent)
	db, err := model.DB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	engine := setupTeamBridgeRouter(t)
	server := httptest.NewServer(engine)
	defer server.Close()
	requestURL := teamCaptureGatewayURL(t, server.URL)
	client := &http.Client{Timeout: 5 * time.Second}
	base := "/api/team/runs/" + fixture.RunID
	encode := func(value any) []byte { raw, err := common.Marshal(value); require.NoError(t, err); return raw }
	call := func(path, token string, value any, want int) []byte {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, requestURL+path, bytes.NewReader(encode(value)))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		if token != "" {
			req.Header.Set("Authorization", "Bearer sk-"+token)
		}
		// Client-supplied identity must neither grant another owner access nor
		// invalidate the legitimate token's database-linked identity.
		req.Header.Set("X-Answer-User-Id", "forged-owner")
		req.Header.Set("New-Api-User", "902")
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		require.NoError(t, err)
		require.Equal(t, want, resp.StatusCode, string(body))
		require.NotContains(t, string(body), fixture.GrantToken)
		t.Logf("HTTP %s -> %d", path, resp.StatusCode)
		return body
	}
	owner, other := "syntheticcaptureowner", "syntheticcaptureother"
	args := map[string]any{"binding_digest": fixture.BindingDigest}
	admit := map[string]any{"grant_id": fixture.GrantID, "grant_token": fixture.GrantToken, "client_instance_id": fixture.ClientID, "operation_key": "http-capture-once", "tool_name": "capture_runtime_page", "arguments": args}
	call(base+"/operations/admit", "", admit, 401)
	call(base+"/operations/admit", other, admit, 404)
	var count int64
	require.NoError(t, model.DB.Model(&model.TeamToolOperation{}).Where("run_id = ? AND tool_name = ?", fixture.RunID, "capture_runtime_page").Count(&count).Error)
	require.Zero(t, count)
	var admitted struct {
		Data struct {
			OperationID string                  `json:"operation_id"`
			Visual      dto.TeamVisualExecution `json:"visual_execution"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(call(base+"/operations/admit", owner, admit, 200), &admitted))
	require.NotEmpty(t, admitted.Data.OperationID)
	require.True(t, admitted.Data.Visual.BeginRequired)
	var duplicate struct {
		Data struct {
			OperationID string `json:"operation_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(call(base+"/operations/admit", owner, admit, 200), &duplicate))
	require.Equal(t, admitted.Data.OperationID, duplicate.Data.OperationID)
	digest, err := service.TeamJSONDigest(encode(args))
	require.NoError(t, err)
	begin := dto.TeamToolOperationBeginRequest{OperationID: admitted.Data.OperationID, GrantID: fixture.GrantID, GrantToken: fixture.GrantToken, ClientInstanceID: fixture.ClientID, RequestDigest: digest, BindingDigest: admitted.Data.Visual.BindingDigest}
	call(base+"/operations/begin", other, begin, 404)
	wrong := begin
	wrong.ClientInstanceID = "wrong-client"
	call(base+"/operations/begin", owner, wrong, 409)
	require.NoError(t, model.DB.Model(&model.TeamToolOperationStart{}).Where("operation_id = ?", begin.OperationID).Count(&count).Error)
	require.Zero(t, count)
	var started struct {
		Data dto.TeamToolOperationBeginResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(call(base+"/operations/begin", owner, begin, 200), &started))
	require.True(t, started.Data.MayExecute)
	call(base+"/operations/begin", owner, begin, 409)
	raw, err = os.ReadFile(filepath.Join(dir, "result-template.json"))
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, common.Unmarshal(raw, &result))
	facts := result["facts"].(map[string]any)
	facts["execution"] = map[string]any{"operation_id": begin.OperationID, "grant_id": fixture.GrantID, "visual_binding_digest": begin.BindingDigest, "start_id": started.Data.StartID}
	record := map[string]any{"operation_id": begin.OperationID, "client_instance_id": fixture.ClientID, "state": "completed", "result": result}
	call(base+"/operations/result", other, record, 404)
	facts["execution"].(map[string]any)["start_id"] = strings.Repeat("f", 32)
	require.Contains(t, string(call(base+"/operations/result", owner, record, 400)), "team_runtime_page_capture_result_invalid")
	var rejected model.TeamToolOperation
	require.NoError(t, model.DB.First(&rejected, "id = ?", begin.OperationID).Error)
	require.Equal(t, "admitted", rejected.State)
	require.Empty(t, rejected.ResultJSON)
	facts["execution"].(map[string]any)["start_id"] = started.Data.StartID
	// Closing new execution must not strand the already-started operation.
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	call(base+"/operations/begin", owner, begin, 503)
	call(base+"/operations/result", owner, record, 200)
	call(base+"/operations/result", owner, record, 200)
	var operation model.TeamToolOperation
	require.NoError(t, model.DB.First(&operation, "id = ?", begin.OperationID).Error)
	require.Equal(t, "completed", operation.State)
	require.NoError(t, model.DB.Model(&model.TeamToolOperationStart{}).Where("operation_id = ?", begin.OperationID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, model.DB.Model(&model.TeamToolOperation{}).Where("run_id = ? AND tool_name = ?", fixture.RunID, "capture_runtime_page").Count(&count).Error)
	require.EqualValues(t, 1, count)
	t.Log("real HTTP auth and owner/Begin/ACK boundaries passed; synthetic renderer facts only; zero external model requests")
}
