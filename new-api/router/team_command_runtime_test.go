package router

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestTeamCommandRuntimeRegistrationRouteGates(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamCommandRuntimeRegistration{}, &model.TeamVisualGatewayNonce{}, &model.TeamRun{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("command-runtime-owner")}).Error)
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	t.Setenv("TEAM_COMMAND_GATEWAY_KEY_ID", "command-route-fixture")
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_BASE64", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32)))
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_FILE", "")
	t.Setenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE", "")
	engine := setupTeamBridgeRouter(t)
	const path = "/api/team/command-runtime-registrations"
	auth := "Bearer sk-" + token.Key
	send := func(protocol, authorization, body, fakeVersion string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", authorization)
		req.Header.Set("X-AiOpenTool-Team-Protocol", protocol)
		if fakeVersion != "" {
			req.Header.Set(dto.TeamCommandGatewayHeaderPrefix+"Version", fakeVersion)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	w := send("team-context/v1", auth, `{}`, "")
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "team_context_disabled")
	t.Setenv("TEAM_CONTEXT_ENABLED", "true")
	for _, tc := range []struct {
		name, protocol, authorization, body, fakeVersion string
		status                                           int
		code                                             string
	}{
		{"requires protocol", "", auth, `{}`, "", 400, "team_client_upgrade_required"},
		{"requires token", "team-context/v1", "", `{}`, "", 401, ""},
		{"requires gateway proof", "team-context/v1", auth, `{}`, "", 401, "team_command_gateway_required"},
		{"partial proof cannot downgrade", "team-context/v1", auth, `{}`, dto.TeamCommandGatewayVersion, 401, "team_command_gateway_required"},
		{"bounded before proof parsing", "team-context/v1", auth, strings.Repeat(" ", 32*1024+1), "", 413, "team_command_gateway_body_too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := send(tc.protocol, tc.authorization, tc.body, tc.fakeVersion)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.code != "" {
				require.Contains(t, w.Body.String(), tc.code)
			}
		})
	}
	// The new optional proof must not become a prerequisite for old control
	// and execution-gated requests; they retain their original failure stage.
	runID := strings.Repeat("1", 32)
	for _, tc := range []struct {
		method, path, body, code string
		status                   int
	}{
		{http.MethodPost, "/api/team/runs/" + runID + "/operations/begin", `{}`, "team_execution_disabled", 503},
		{http.MethodGet, "/api/team/runs/" + runID + "/operations/" + runID + "/start", "", "team_run_not_found", 404},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), tc.code)
	}
	var count int64
	require.NoError(t, model.DB.Model(&model.TeamCommandRuntimeRegistration{}).Count(&count).Error)
	require.Zero(t, count)
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	require.Equal(t, token, after)
}

// This uses the actual router, authenticated token owner, gateway HMAC,
// device signature and SQL registration; no trusted context is injected.
func TestTeamCommandRuntimeRegistrationHTTPRoundTrip(t *testing.T) {
	owner, other, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamCommandRuntimeRegistration{}, &model.TeamVisualGatewayNonce{}))
	const answerID = "command-runtime-owner"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(answerID)}).Error)
	var team, otherTeam model.Team
	require.NoError(t, model.DB.Where("user_id = ?", owner.Id).First(&team).Error)
	require.NoError(t, model.DB.Where("user_id = ?", other.Id).First(&otherTeam).Error)
	t.Setenv("TEAM_CONTEXT_ENABLED", "true")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	t.Setenv("TEAM_COMMAND_GATEWAY_KEY_ID", "command-http-fixture")
	key := bytes.Repeat([]byte{9}, 32)
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_BASE64", base64.StdEncoding.EncodeToString(key))
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_FILE", "")
	now := time.Now().UTC()
	deviceKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	publicKey := deviceKey.Public().(ed25519.PublicKey)
	runtime := dto.TeamCommandTestRuntime{Platform: "windows", CandidateID: "synthetic-http-candidate", NodeVersion: "v22.0.0", NodeSHA256: strings.Repeat("a", 64), RunnerSHA256: strings.Repeat("b", 64), WorkerSHA256: strings.Repeat("c", 64), IsolationEvidenceDigest: strings.Repeat("d", 64)}
	candidateBytes, err := common.Marshal(map[string]any{"schema": dto.TeamCommandRuntimeCandidatesSchema, "candidates": []dto.TeamCommandRuntimeCandidate{{Runtime: runtime, RunnerProfile: dto.TeamCommandTestProfile, ValidUntilMS: now.Add(time.Hour).UnixMilli()}}})
	require.NoError(t, err)
	candidateFile := filepath.Join(t.TempDir(), "synthetic-command-candidates.json")
	require.NoError(t, os.WriteFile(candidateFile, candidateBytes, 0600))
	t.Setenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE", candidateFile)
	principal := dto.TeamCommandRuntimePrincipal{Profile: dto.TeamVisualGatewayDeviceProfile, DeviceID: "device-http", AuthVersion: "1", OwnershipRevision: "1", CredentialVersion: "1", PublicKeySHA256: service.TeamBytesDigest(publicKey), TerminalGatewayID: "gateway-http", TunnelGeneration: "1", DesktopBindID: "bind-http", ConnectionEpoch: "1"}
	registration := dto.TeamCommandRuntimeRegistrationRequest{
		Schema: dto.TeamCommandRuntimeRegisterSchema, IdempotencyKey: "http-registration-1",
		Scope:        dto.TeamCommandRuntimeScope{TeamID: strconv.FormatInt(team.ID, 10), ClientInstanceID: "client-http", WorkspaceID: "workspace-http", WorkspaceEpoch: "epoch-http", ProjectKey: "project-http", SessionID: "session-http", BranchID: "main"},
		Runtime:      runtime,
		DeviceID:     principal.DeviceID,
		ObservedAtMS: now.UnixMilli(), ProofExpiresAtMS: now.Add(4 * time.Minute).UnixMilli(), DevicePublicKey: base64.StdEncoding.EncodeToString(publicKey),
	}
	engine := setupTeamBridgeRouter(t)
	sequence := 0
	send := func(input dto.TeamCommandRuntimeRegistrationRequest) *httptest.ResponseRecorder {
		sequence++
		digest, err := service.TeamCommandRuntimeHostProofDigest(input)
		require.NoError(t, err)
		input.DeviceSignature = base64.StdEncoding.EncodeToString(ed25519.Sign(deviceKey, []byte(dto.TeamCommandRuntimeHostProofDomain+"\n"+digest)))
		body, err := common.Marshal(input)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/team/command-runtime-registrations", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		// Connection generations are supplied by the authenticated gateway,
		// independently of the device's signed registration payload.
		p := principal
		fields := map[string]string{
			"Version": dto.TeamCommandGatewayVersion, "Key-Id": "command-http-fixture", "Answer-User-Id": answerID,
			"Session-Id": "bridge-session-http", "Connection-Id": "bridge-connection-http", "Frame-Request-Id": "request-http-" + strconv.Itoa(sequence), "Frame-Method": "82", "Frame-Sequence": strconv.Itoa(sequence),
			"Timestamp": strconv.FormatInt(now.Unix(), 10), "Nonce": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(sequence)}, 18)),
			"Device-Profile": p.Profile, "Device-Id": p.DeviceID, "Device-Auth-Version": p.AuthVersion, "Device-Ownership-Revision": p.OwnershipRevision, "Device-Credential-Version": p.CredentialVersion, "Device-Public-Key-Sha256": p.PublicKeySHA256,
			"Terminal-Gateway-Id": p.TerminalGatewayID, "Terminal-Tunnel-Generation": p.TunnelGeneration, "Desktop-Bind-Id": p.DesktopBindID, "Desktop-Connection-Epoch": p.ConnectionEpoch,
			"Authorization-Expires-At-Ms": strconv.FormatInt(now.Add(time.Hour).UnixMilli(), 10), "Device-Observed-At-Ms": strconv.FormatInt(now.UnixMilli(), 10), "Device-Valid-Until-Ms": strconv.FormatInt(now.Add(time.Minute).UnixMilli(), 10),
		}
		lines := []string{dto.TeamCommandGatewayVersion, req.Method, req.URL.EscapedPath(), "", service.TeamBytesDigest(body)}
		for _, suffix := range []string{"Key-Id", "Answer-User-Id", "Session-Id", "Connection-Id", "Frame-Request-Id", "Frame-Method", "Frame-Sequence", "Timestamp", "Nonce", "Device-Profile", "Device-Id", "Device-Auth-Version", "Device-Ownership-Revision", "Device-Credential-Version", "Device-Public-Key-Sha256", "Terminal-Gateway-Id", "Terminal-Tunnel-Generation", "Desktop-Bind-Id", "Desktop-Connection-Epoch", "Authorization-Expires-At-Ms", "Device-Observed-At-Ms", "Device-Valid-Until-Ms"} {
			lines = append(lines, fields[suffix])
		}
		mac := hmac.New(sha256.New, key)
		_, err = mac.Write([]byte(strings.Join(lines, "\n")))
		require.NoError(t, err)
		fields["Signature"] = base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		for suffix, value := range fields {
			req.Header.Set(dto.TeamCommandGatewayHeaderPrefix+suffix, value)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	first := send(registration)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	var response struct {
		Success bool                               `json:"success"`
		Data    dto.TeamCommandRuntimeRegistration `json:"data"`
	}
	require.NoError(t, common.Unmarshal(first.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.NotEmpty(t, response.Data.RegistrationID)
	require.Equal(t, registration.Scope, response.Data.Scope)
	require.Equal(t, runtime, response.Data.Runtime)
	require.Equal(t, registration.ProofExpiresAtMS, response.Data.ValidUntilMS)
	require.Equal(t, service.TeamBytesDigest(candidateBytes), response.Data.CandidateFileSHA256)
	replayed := send(registration)
	require.Equal(t, http.StatusOK, replayed.Code, replayed.Body.String())
	require.JSONEq(t, first.Body.String(), replayed.Body.String(), "idempotent registration must not slide validity or issue a replacement ID")
	changed := registration
	changed.Scope.SessionID = "another-session"
	w := send(changed)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "team_command_runtime_idempotency_conflict")
	changed.IdempotencyKey = "http-registration-other-team"
	changed.Scope.TeamID = strconv.FormatInt(otherTeam.ID, 10)
	w = send(changed)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "team_command_runtime_scope_unavailable")
	var count int64
	require.NoError(t, model.DB.Model(&model.TeamCommandRuntimeRegistration{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	require.Equal(t, token, after, "registration does not execute models or consume quota")
}
