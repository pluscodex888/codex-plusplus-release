package router

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Synthetic transport provenance exercises the actual business routes' auth
// chain. It is deliberately not a real device, display report or approval.
func signTeamVisualConfirmationRequest(request *http.Request, body, key []byte, version string, nonce byte) {
	now := time.Now()
	fields := map[string]string{
		"Version": version, "Key-Id": "visual-confirmation-key", "Answer-User-Id": "visual_confirmation_owner",
		"Session-Id": "session_confirmation", "Connection-Id": "connection_confirmation", "Frame-Request-Id": "request_confirmation",
		"Frame-Method": "82", "Frame-Sequence": "7", "Timestamp": strconv.FormatInt(now.Unix(), 10),
		"Nonce": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{nonce}, 18)),
	}
	sum := sha256.Sum256(body)
	lines := []string{version, request.Method, request.URL.EscapedPath(), request.URL.RawQuery, hex.EncodeToString(sum[:]), fields["Key-Id"], fields["Answer-User-Id"], fields["Session-Id"], fields["Connection-Id"], fields["Frame-Request-Id"], fields["Frame-Method"], fields["Frame-Sequence"], fields["Timestamp"], fields["Nonce"]}
	if version == dto.TeamVisualGatewayDeviceVersion {
		names := []string{"Device-Profile", "Device-Id", "Device-Auth-Version", "Device-Ownership-Revision", "Device-Credential-Version", "Device-Public-Key-Sha256", "Terminal-Gateway-Id", "Terminal-Tunnel-Generation", "Desktop-Bind-Id", "Desktop-Connection-Epoch", "Authorization-Expires-At-Ms", "Device-Observed-At-Ms", "Device-Valid-Until-Ms"}
		values := []string{dto.TeamVisualGatewayDeviceProfile, "device_confirmation", "1", "2", "3", "630dcd2966c4336691125448bbb25b4ff412a49c732db2c8abc1b8581bd710dd", "gateway_confirmation", "4", "bind_confirmation", "5", strconv.FormatInt(now.Add(5*time.Minute).UnixMilli(), 10), strconv.FormatInt(now.UnixMilli(), 10), strconv.FormatInt(now.Add(30*time.Second).UnixMilli(), 10)}
		for i, name := range names {
			fields[name] = values[i]
		}
		lines = append(lines, values...)
	}
	for name, value := range fields {
		request.Header.Set(dto.TeamVisualGatewayHeaderPrefix+name, value)
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(strings.Join(lines, "\n")))
	request.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Signature", base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
}

func TestTeamVisualConfirmationRoutesRequireCurrentDeviceSource(t *testing.T) {
	owner, other, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamVisualGatewayNonce{}, &model.TeamRun{}))
	for id, answer := range map[int]string{owner.Id: "visual_confirmation_owner", other.Id: "visual_other_owner"} {
		require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(answer)}).Error)
	}
	otherToken := model.Token{Id: 904, UserId: other.Id, Key: "visualconfirmationothertoken", Status: common.TokenStatusEnabled, RemainQuota: 37}
	require.NoError(t, model.DB.Create(&otherToken).Error)
	t.Setenv("TEAM_VISUAL_GATEWAY_KEY_ID", "visual-confirmation-key")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", "")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", "")
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "false")
	engine := setupTeamBridgeRouter(t)
	key := bytes.Repeat([]byte{0x25}, 32)
	auth := "Bearer sk-" + token.Key
	// Deliberately invalid business shape. A valid source may reach strict
	// validation, but these body identity/approval claims can never authorize it.
	body := []byte("{\n  \"user_id\":202,\"answer_user_id\":\"forged-owner\",\"approved\":true\n}")
	paths := []struct{ name, path string }{
		{"challenge", "/api/team/runs/" + strings.Repeat("1", 32) + "/visual-design-candidates/" + strings.Repeat("2", 32) + "/display-challenges"},
		{"receipt", "/api/team/visual-display-challenges/" + strings.Repeat("3", 32) + "/receipts"},
	}
	for index, route := range paths {
		t.Run(route.name, func(t *testing.T) {
			request := func(authorization, version string, nonce byte) *http.Request {
				req := httptest.NewRequest(http.MethodPost, route.path, bytes.NewReader(body))
				req.Header.Set("Authorization", authorization)
				req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
				req.Header.Set("X-Answer-User-Id", "forged-owner")
				req.Header.Set("New-Api-User", strconv.Itoa(other.Id))
				if version != "" {
					signTeamVisualConfirmationRequest(req, body, key, version, nonce)
				}
				return req
			}
			send := func(req *http.Request, status int, code string) {
				w := httptest.NewRecorder()
				engine.ServeHTTP(w, req)
				require.Equal(t, status, w.Code, w.Body.String())
				if code != "" {
					assert.Contains(t, w.Body.String(), code)
					// Preserve the original protocol gate's existing envelope;
					// only the new source/business errors require request_id.
					if code != "team_client_upgrade_required" {
						assert.Contains(t, w.Body.String(), "request_id")
					}
				}
				assert.NotContains(t, w.Body.String(), `"success":true`)
			}
			nonce := byte(index + 1)
			t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", "")
			send(request(auth, dto.TeamVisualGatewayDeviceVersion, nonce), 503, "team_visual_gateway_unavailable")
			t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", base64.StdEncoding.EncodeToString(key))
			missingProtocol := request(auth, dto.TeamVisualGatewayDeviceVersion, nonce)
			missingProtocol.Header.Del("X-AiOpenTool-Team-Protocol")
			send(missingProtocol, 400, "team_client_upgrade_required")
			send(request("", dto.TeamVisualGatewayDeviceVersion, nonce), 401, "")
			send(request(auth, "", nonce), 401, "team_visual_gateway_required")
			send(request(auth, dto.TeamVisualGatewayVersion, nonce), 401, "team_visual_gateway_required")
			send(request("Bearer sk-"+otherToken.Key, dto.TeamVisualGatewayDeviceVersion, nonce), 401, "team_visual_gateway_required")
			forged := request(auth, dto.TeamVisualGatewayDeviceVersion, nonce)
			forged.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Device-Id", "forged-device")
			send(forged, 401, "team_visual_gateway_required")
			oversized := httptest.NewRequest(http.MethodPost, route.path, bytes.NewReader(bytes.Repeat([]byte{'x'}, dto.TeamVisualGatewayBodyLimit+1)))
			oversized.Header.Set("Authorization", auth)
			oversized.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
			send(oversized, 413, "team_visual_gateway_body_too_large")
			// Only this correct bearer + v2 source reaches business validation.
			send(request(auth, dto.TeamVisualGatewayDeviceVersion, nonce), 422, "team_visual_display_invalid")
			send(request(auth, dto.TeamVisualGatewayDeviceVersion, nonce), 409, "team_visual_gateway_replayed")
		})
	}
	var nonceCount int64
	require.NoError(t, model.DB.Model(&model.TeamVisualGatewayNonce{}).Count(&nonceCount).Error)
	assert.EqualValues(t, len(paths), nonceCount)
	// New write gates do not attach themselves to either historical GET.
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", "")
	for _, suffix := range []string{"", "/sources"} {
		req := httptest.NewRequest(http.MethodGet, "/api/team/runs/"+strings.Repeat("1", 32)+"/visual-design-candidates/"+strings.Repeat("2", 32)+suffix, nil)
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, 404, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "team_visual_design_candidate_not_found")
	}
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamVisualDisplayChallenge{}))
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamGrant{}))
}

func TestTeamVisualConfirmationControllersRejectMissingTypedDeviceSource(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(middleware.RequestId())
	// A misplaced handler cannot infer trusted device authority from headers
	// or a client JSON body if the dedicated middleware was omitted.
	engine.POST("/challenge", controller.CreateTeamVisualDisplayChallenge)
	engine.POST("/receipt", controller.RecordTeamVisualDisplayReceipt)
	for _, path := range []string{"/challenge", "/receipt"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"device_id":"forged","approved":true}`))
		req.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Version", dto.TeamVisualGatewayDeviceVersion)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, 401, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "team_visual_gateway_required")
	}
}
