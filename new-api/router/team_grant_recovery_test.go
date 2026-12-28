package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamGrantRecoveryRouteKeepsAuthenticationAndOriginalExpiredGrant(t *testing.T) {
	owner, other, token := setupTeamBridgeDB(t)
	for id, answer := range map[int]string{owner.Id: "grant-recovery-owner", other.Id: "grant-recovery-other"} {
		require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(answer)}).Error)
	}
	otherToken := model.Token{Id: 902, UserId: other.Id, Key: "grantrecoveryotherfixture", Status: common.TokenStatusEnabled, RemainQuota: 37}
	require.NoError(t, model.DB.Create(&otherToken).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}, &model.TeamTask{}, &model.TeamGrant{}, &model.TeamRoleBundleRecord{}, &model.TeamProject{}, &model.TeamVisualProtectionPath{}, &model.TeamDispatchRecord{}, &model.TeamDispatchEvent{}, &model.TeamRunEvent{}))
	ownerBytes, err := common.Marshal([]any{owner.Id, "grant-recovery-owner"})
	require.NoError(t, err)
	ownerKey := service.TeamBytesDigest(ownerBytes)
	run := model.TeamRun{ID: strings.Repeat("1", 32), OwnerKey: ownerKey, UserID: owner.Id, AnswerUserID: "grant-recovery-owner", TeamID: 1, ProjectID: "recovery-project", SessionID: "recovery-session", ClientInstanceID: "recovery-client", WorkspaceID: "recovery-workspace", WorkspaceEpoch: "workspace-epoch", State: "running", Version: 9007199254740993, WorkerEpoch: 7, InputSnapshotID: "original-receipt", ConfigSnapshotDigest: strings.Repeat("c", 64), GoalAnchorDigest: strings.Repeat("d", 64), ReservedQuota: 125, SettledQuota: 19}
	task := model.TeamTask{ID: strings.Repeat("2", 32), RunID: run.ID, TaskKey: "role", RoleKey: "coding", Model: "fixture-model", PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Version: 2, State: "running", Specification: `{}`}
	// An already persisted assignment is the fixture input. The HTTP request
	// below must observe it through the real router/auth/controller/service.
	bundle := service.TeamRoleBundle{RunID: run.ID, TaskID: task.ID, InputSnapshotID: run.InputSnapshotID, Ready: true, Deadline: time.Now().Unix() + 3600}
	encoded, err := common.Marshal(bundle)
	require.NoError(t, err)
	bundle.Digest, err = service.TeamJSONDigest(encoded)
	require.NoError(t, err)
	encoded, err = common.Marshal(bundle)
	require.NoError(t, err)
	frozen := model.TeamRoleBundleRecord{ID: "original-bundle", RunID: run.ID, TaskID: task.ID, InputSnapshotID: run.InputSnapshotID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Digest: bundle.Digest, Content: model.TeamDocument(encoded)}
	envelope := service.TeamDispatchEnvelope{ProtocolVersion: 1, RunID: run.ID, TaskID: task.ID, ClientInstanceID: run.ClientInstanceID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: 1, RoleKey: task.RoleKey, Model: task.Model, BundleID: frozen.ID, BundleDigest: frozen.Digest, InputSnapshotID: run.InputSnapshotID, ConfigSnapshotDigest: run.ConfigSnapshotDigest, GoalAnchorDigest: run.GoalAnchorDigest}
	payload, err := common.Marshal(envelope)
	require.NoError(t, err)
	payloadDigest, err := service.TeamJSONDigest(payload)
	require.NoError(t, err)
	dispatch := model.TeamDispatchRecord{ID: strings.Repeat("3", 32), OwnerKey: ownerKey, UserID: owner.Id, AnswerUserID: run.AnswerUserID, TeamID: run.TeamID, RunID: run.ID, TaskID: task.ID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: 1, Revision: 2, State: "leased", DispatchKey: "original-dispatch", RequestJSON: model.TeamDocument(payload), RequestDigest: payloadDigest, EventSequence: 2}
	secret := strings.Repeat("a1", 32)
	grant := model.TeamGrant{ID: strings.Repeat("4", 32), RunID: run.ID, TaskID: task.ID, DispatchID: dispatch.ID, TokenHash: service.TeamBytesDigest([]byte(secret)), State: "active", RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, ExpiresAt: time.Now().Unix() - 180}
	project := model.TeamProject{ID: run.ProjectID, OwnerKey: ownerKey, UserID: owner.Id, AnswerUserID: run.AnswerUserID, TeamID: run.TeamID}
	for _, row := range []any{&project, &run, &task, &frozen, &dispatch, &grant} {
		require.NoError(t, model.DB.Create(row).Error)
	}
	binding := dto.TeamGrantRecoveryBinding{SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: dispatch.TaskRevision, BundleDigest: bundle.Digest}
	body, err := common.Marshal(map[string]any{"task_id": task.ID, "client_instance_id": run.ClientInstanceID, "grant_token": secret, "recover_grant": binding})
	require.NoError(t, err)
	for _, key := range []string{"TEAM_EXECUTION_ENABLED", "TEAM_PLANNER_ENABLED", "TEAM_ROLE_RELAY_ENABLED", "TEAM_CONTEXT_ENABLED"} {
		t.Setenv(key, "false")
	}
	engine := setupTeamBridgeRouter(t)
	path := "/api/team/runs/" + run.ID + "/grants"
	send := func(raw []byte, auth, protocol string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		request.Header.Set("Authorization", auth)
		request.Header.Set("X-AiOpenTool-Team-Protocol", protocol)
		request.Header.Set("X-Answer-User-Id", "forged-owner")
		request.Header.Set("New-Api-User", "202")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		assert.NotContains(t, response.Body.String(), secret)
		return response
	}
	auth := "Bearer sk-" + token.Key
	for _, item := range []struct {
		name, auth, protocol string
		status               int
		code                 string
	}{
		{"missing_auth", "", "team-context/v1", 401, ""},
		{"protocol", auth, "", 400, "team_client_upgrade_required"},
		{"different_owner", "Bearer sk-" + otherToken.Key, "team-context/v1", 404, "team_run_not_found"},
	} {
		t.Run(item.name, func(t *testing.T) {
			response := send(body, item.auth, item.protocol)
			require.Equal(t, item.status, response.Code, response.Body.String())
			if item.code != "" {
				assert.Contains(t, response.Body.String(), item.code)
			}
		})
	}
	response := send(body, auth, "team-context/v1")
	require.Equal(t, 200, response.Code, response.Body.String())
	var recovered struct {
		Success bool                            `json:"success"`
		Data    dto.TeamGrantRecoveryDescriptor `json:"data"`
	}
	require.NoError(t, common.DecodeJsonStrict(response.Body.Bytes(), &recovered))
	assert.True(t, recovered.Success)
	assert.Equal(t, "team-grant-recovery/v1", recovered.Data.Schema)
	assert.Equal(t, grant.ID, recovered.Data.GrantID)
	assert.Equal(t, dispatch.ID, recovered.Data.DispatchID)
	assert.Equal(t, grant.ExpiresAt, recovered.Data.ExpiresAt)
	assert.Equal(t, binding, recovered.Data.TeamGrantRecoveryBinding)
	assert.False(t, recovered.Data.ExecutionAuthorized)
	assert.True(t, recovered.Data.RenewalRequired)
	assert.NotContains(t, response.Body.String(), `"token"`)
	assert.NotContains(t, response.Body.String(), `"allowed_tools"`)
	for name, raw := range map[string][]byte{
		"issue": []byte(`{"task_id":"` + task.ID + `","client_instance_id":"recovery-client","grant_token":"` + secret + `"}`),
		"renew": []byte(`{"renew_grant_id":"` + grant.ID + `","client_instance_id":"recovery-client","grant_token":"` + secret + `"}`),
		"mixed": []byte(strings.TrimSuffix(string(body), "}") + `,"renew_grant_id":"` + grant.ID + `"}`),
	} {
		t.Run(name, func(t *testing.T) {
			r := send(raw, auth, "team-context/v1")
			require.Equal(t, 503, r.Code)
			assert.Contains(t, r.Body.String(), "team_execution_disabled")
		})
	}
	// With gates on, malformed mixed input retains the controller's 400.
	for _, key := range []string{"TEAM_EXECUTION_ENABLED", "TEAM_PLANNER_ENABLED", "TEAM_ROLE_RELAY_ENABLED"} {
		t.Setenv(key, "true")
	}
	mixed := []byte(strings.TrimSuffix(string(body), "}") + `,"dispatch_key":"replacement"}`)
	response = send(mixed, auth, "team-context/v1")
	require.Equal(t, 400, response.Code)
	assert.Contains(t, response.Body.String(), "team_control_invalid")
	var afterRun model.TeamRun
	var afterTask model.TeamTask
	var afterGrant model.TeamGrant
	var afterDispatch model.TeamDispatchRecord
	var afterBundle model.TeamRoleBundleRecord
	for _, row := range []any{&afterRun, &afterTask, &afterGrant, &afterDispatch, &afterBundle} {
		require.NoError(t, model.DB.First(row).Error)
	}
	assert.Equal(t, run, afterRun)
	assert.Equal(t, task, afterTask)
	assert.Equal(t, grant, afterGrant)
	assert.Equal(t, dispatch, afterDispatch)
	assert.Equal(t, frozen, afterBundle)
	var count int64
	require.NoError(t, model.DB.Model(&model.TeamGrant{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	for _, row := range []any{&model.TeamRunEvent{}, &model.TeamDispatchEvent{}} {
		require.NoError(t, model.DB.Model(row).Count(&count).Error)
		assert.Zero(t, count)
	}
}
