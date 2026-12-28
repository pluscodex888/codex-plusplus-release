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

// A test-only sentinel verifies the production original token owner and new
// source gate. It does not install a business decision, challenge or grant API.
func TestTeamVisualGatewayOriginalTokenOwnerSentinel(t *testing.T) {
	owner, other, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamVisualGatewayNonce{}, &model.TeamRun{}))
	for id, answer := range map[int]string{owner.Id: "answer_fixture_1", other.Id: "another_owner"} {
		require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(answer)}).Error)
	}
	otherToken := model.Token{Id: 902, UserId: other.Id, Key: "visualsourceothertoken", Status: common.TokenStatusEnabled, RemainQuota: 37}
	require.NoError(t, model.DB.Create(&otherToken).Error)
	t.Setenv("TEAM_VISUAL_GATEWAY_KEY_ID", "")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", "")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", "")
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "false")
	const route = "/api/team/runs/:run_id/visual-source-sentinel"
	path := "/api/team/runs/run_fixture_1/visual-source-sentinel"
	engine := setupTeamBridgeRouter(t)
	hits := 0
	var source dto.TeamVisualGatewaySource
	var received []byte
	engine.POST(route, middleware.TeamControlProtocolGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), middleware.TeamVisualGatewaySource(route), func(c *gin.Context) {
		var ok bool
		source, ok = middleware.GetTeamVisualGatewaySource(c)
		require.True(t, ok)
		var err error
		received, err = io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		hits++
		c.Status(http.StatusNoContent)
	})
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	body := []byte(`{"answer_user_id":"untrusted_body_owner","approved":true}`)
	sign := func(req *http.Request, nonceByte byte) {
		fields := map[string]string{"Version": dto.TeamVisualGatewayVersion, "Key-Id": "visual-fixture-key", "Answer-User-Id": "answer_fixture_1", "Session-Id": "session_fixture_1", "Connection-Id": "connection_fixture_1", "Frame-Request-Id": "request_fixture_1", "Frame-Method": "82", "Frame-Sequence": "7", "Timestamp": strconv.FormatInt(time.Now().Unix(), 10), "Nonce": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{nonceByte}, 18))}
		for suffix, value := range fields {
			req.Header.Set(dto.TeamVisualGatewayHeaderPrefix+suffix, value)
		}
		sum := sha256.Sum256(body)
		transcript := strings.Join([]string{dto.TeamVisualGatewayVersion, req.Method, req.URL.EscapedPath(), req.URL.RawQuery, hex.EncodeToString(sum[:]), fields["Key-Id"], fields["Answer-User-Id"], fields["Session-Id"], fields["Connection-Id"], fields["Frame-Request-Id"], fields["Frame-Method"], fields["Frame-Sequence"], fields["Timestamp"], fields["Nonce"]}, "\n")
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write([]byte(transcript))
		req.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Signature", base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
	}
	request := func(auth string, signed bool, nonce byte) *http.Request {
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		r.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		r.Header.Set("Authorization", auth)
		r.Header.Set("X-Answer-User-ID", "forged-owner")
		if signed {
			sign(r, nonce)
		}
		return r
	}
	send := func(req *http.Request, status int, code string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		if code != "" {
			require.Contains(t, w.Body.String(), code)
			require.Contains(t, w.Body.String(), "request_id")
			require.NotContains(t, w.Body.String(), "synthetic-public-fixture-key")
		}
		return w
	}
	auth := "Bearer sk-" + token.Key
	send(request(auth, true, 1), 503, "team_visual_gateway_unavailable")
	// Original historical read has no new key/source requirement.
	legacy := httptest.NewRequest(http.MethodGet, "/api/team/runs/"+strings.Repeat("1", 32)+"/visual-design-candidates/"+strings.Repeat("2", 32)+"/sources", nil)
	legacy.Header.Set("Authorization", auth)
	legacy.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
	send(legacy, 404, "team_visual_design_candidate_not_found")
	t.Setenv("TEAM_VISUAL_GATEWAY_KEY_ID", "visual-fixture-key")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", base64.StdEncoding.EncodeToString(key))
	send(request("", true, 1), 401, "")
	send(request(auth, false, 1), 401, "team_visual_gateway_required")
	forged := request(auth, true, 1)
	forged.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Signature", base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0}, 32)))
	send(forged, 401, "team_visual_gateway_required")
	send(request("Bearer sk-"+otherToken.Key, true, 1), 401, "team_visual_gateway_required")
	require.Zero(t, hits)
	var count int64
	require.NoError(t, model.DB.Model(&model.TeamVisualGatewayNonce{}).Count(&count).Error)
	require.Zero(t, count)
	send(request(auth, true, 1), 204, "")
	require.Equal(t, 1, hits)
	require.Equal(t, owner.Id, source.UserID)
	require.Equal(t, "answer_fixture_1", source.AnswerUserID)
	require.Equal(t, "session_fixture_1", source.BridgeSessionID)
	require.Equal(t, body, received)
	send(request(auth, true, 1), 409, "team_visual_gateway_replayed")
	oversized := request(auth, true, 2)
	oversized.Body = io.NopCloser(bytes.NewReader(bytes.Repeat([]byte{'x'}, dto.TeamVisualGatewayBodyLimit+1)))
	send(oversized, 413, "team_visual_gateway_body_too_large")
	require.NoError(t, model.DB.Migrator().DropTable(&model.TeamVisualGatewayNonce{}))
	w := send(request(auth, true, 3), 503, "team_storage_unavailable")
	require.Contains(t, w.Body.String(), `"retryable":true`)
	require.NotContains(t, w.Body.String(), "table")
	require.Equal(t, 1, hits)
	require.False(t, model.DB.Migrator().HasTable(&model.TeamVisualDesignCandidate{}))
	require.False(t, model.DB.Migrator().HasTable(&model.TeamGrant{}))
}

func TestTeamVisualGatewayRejectsMismatchedRegisteredRoute(t *testing.T) {
	engine := gin.New()
	engine.Use(middleware.RequestId())
	engine.POST("/actual", middleware.TeamVisualGatewaySource("/not-actual"), func(c *gin.Context) { t.Fatal("mismatched gate reached handler") })
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/actual", nil))
	require.Equal(t, 401, w.Code)
	require.Contains(t, w.Body.String(), "team_visual_gateway_required")
}
