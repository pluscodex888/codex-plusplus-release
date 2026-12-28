package router

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualGatewayDeviceOriginalTokenAndSeparateContext(t *testing.T) {
	owner, other, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamVisualGatewayNonce{}))
	for id, answer := range map[int]string{owner.Id: "answer_fixture_1", other.Id: "other_owner"} {
		require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(answer)}).Error)
	}
	otherToken := model.Token{Id: 903, UserId: other.Id, Key: "visualdeviceothertoken", Status: common.TokenStatusEnabled, RemainQuota: 37}
	require.NoError(t, model.DB.Create(&otherToken).Error)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	t.Setenv("TEAM_VISUAL_GATEWAY_KEY_ID", "visual-fixture-key")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", base64.StdEncoding.EncodeToString(key))
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", "")
	const route = "/api/team/runs/:run_id/visual-device-sentinel"
	const legacyRoute = "/api/team/runs/:run_id/visual-v1-sentinel"
	path := "/api/team/runs/run_fixture_1/visual-device-sentinel"
	body := []byte(`{"device_id":"forged-device","approved":true,"answer_user_id":"untrusted"}`)
	engine := setupTeamBridgeRouter(t)
	hits := 0
	var received dto.TeamVisualGatewayDeviceSource
	engine.POST(route, middleware.TeamControlProtocolGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), middleware.TeamVisualGatewayDeviceSource(route), func(c *gin.Context) {
		var ok bool
		received, ok = middleware.GetTeamVisualGatewayDeviceSource(c)
		require.True(t, ok)
		_, ok = middleware.GetTeamVisualGatewaySource(c)
		require.False(t, ok)
		copy, ok := middleware.GetTeamVisualGatewayDeviceSource(c)
		require.True(t, ok)
		copy.Device.DeviceID = "mutated-copy"
		again, _ := middleware.GetTeamVisualGatewayDeviceSource(c)
		require.Equal(t, "device_fixture_1", again.Device.DeviceID)
		raw, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		require.Equal(t, body, raw)
		hits++
		c.Status(204)
	})
	engine.POST(legacyRoute, middleware.TeamControlProtocolGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), middleware.TeamVisualGatewaySource(legacyRoute), func(c *gin.Context) {
		_, ok := middleware.GetTeamVisualGatewayDeviceSource(c)
		require.False(t, ok)
		_, ok = middleware.GetTeamVisualGatewaySource(c)
		require.True(t, ok)
		c.Status(204)
	})
	request := func(auth, version string, nonce byte, target string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
		r.Header.Set("Authorization", auth)
		r.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		r.Header.Set("X-Answer-User-ID", "forged-owner")
		if version == "" {
			return r
		}
		now := time.Now()
		fields := map[string]string{"Version": version, "Key-Id": "visual-fixture-key", "Answer-User-Id": "answer_fixture_1", "Session-Id": "session_fixture_1", "Connection-Id": "connection_fixture_1", "Frame-Request-Id": "request_fixture_1", "Frame-Method": "82", "Frame-Sequence": "7", "Timestamp": strconv.FormatInt(now.Unix(), 10), "Nonce": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{nonce}, 18))}
		sum := sha256.Sum256(body)
		lines := []string{version, r.Method, r.URL.EscapedPath(), r.URL.RawQuery, hex.EncodeToString(sum[:]), fields["Key-Id"], fields["Answer-User-Id"], fields["Session-Id"], fields["Connection-Id"], fields["Frame-Request-Id"], fields["Frame-Method"], fields["Frame-Sequence"], fields["Timestamp"], fields["Nonce"]}
		if version == dto.TeamVisualGatewayDeviceVersion {
			names := []string{"Device-Profile", "Device-Id", "Device-Auth-Version", "Device-Ownership-Revision", "Device-Credential-Version", "Device-Public-Key-Sha256", "Terminal-Gateway-Id", "Terminal-Tunnel-Generation", "Desktop-Bind-Id", "Desktop-Connection-Epoch", "Authorization-Expires-At-Ms", "Device-Observed-At-Ms", "Device-Valid-Until-Ms"}
			values := []string{dto.TeamVisualGatewayDeviceProfile, "device_fixture_1", "1", "2", "3", "630dcd2966c4336691125448bbb25b4ff412a49c732db2c8abc1b8581bd710dd", "gateway_fixture_1", "4", "bind_fixture_1", "5", strconv.FormatInt(now.Add(5*time.Minute).UnixMilli(), 10), strconv.FormatInt(now.UnixMilli(), 10), strconv.FormatInt(now.Add(30*time.Second).UnixMilli(), 10)}
			for i, name := range names {
				fields[name] = values[i]
			}
			lines = append(lines, values...)
		}
		for name, value := range fields {
			r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+name, value)
		}
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write([]byte(strings.Join(lines, "\n")))
		r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Signature", base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
		return r
	}
	send := func(r *http.Request, status int, code string) {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
		if code != "" {
			require.Contains(t, w.Body.String(), code)
			require.Contains(t, w.Body.String(), "request_id")
		}
	}
	auth := "Bearer sk-" + token.Key
	send(request("", dto.TeamVisualGatewayDeviceVersion, 1, path), 401, "")
	send(request(auth, "", 1, path), 401, "team_visual_gateway_required")
	send(request(auth, dto.TeamVisualGatewayVersion, 1, path), 401, "team_visual_gateway_required")
	send(request("Bearer sk-"+otherToken.Key, dto.TeamVisualGatewayDeviceVersion, 1, path), 401, "team_visual_gateway_required")
	forged := request(auth, dto.TeamVisualGatewayDeviceVersion, 1, path)
	forged.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Device-Id", "forged-device")
	send(forged, 401, "team_visual_gateway_required")
	require.Zero(t, hits)
	send(request(auth, dto.TeamVisualGatewayDeviceVersion, 1, path), 204, "")
	require.Equal(t, owner.Id, received.Gateway.UserID)
	require.Equal(t, "answer_fixture_1", received.Gateway.AnswerUserID)
	require.Equal(t, "connection_fixture_1", received.Gateway.BridgeConnectionID)
	require.Equal(t, "device_fixture_1", received.Device.DeviceID)
	send(request(auth, dto.TeamVisualGatewayDeviceVersion, 1, path), 409, "team_visual_gateway_replayed")
	legacyPath := "/api/team/runs/run_fixture_1/visual-v1-sentinel"
	send(request(auth, dto.TeamVisualGatewayDeviceVersion, 2, legacyPath), 401, "team_visual_gateway_required")
	send(request(auth, dto.TeamVisualGatewayVersion, 2, legacyPath), 204, "")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", "")
	send(request(auth, dto.TeamVisualGatewayDeviceVersion, 3, path), 503, "team_visual_gateway_unavailable")
	require.Equal(t, 1, hits)
	require.False(t, model.DB.Migrator().HasTable(&model.TeamVisualDesignCandidate{}))
	require.False(t, model.DB.Migrator().HasTable(&model.TeamGrant{}))
}
