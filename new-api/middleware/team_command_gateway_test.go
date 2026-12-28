package middleware

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type commandGatewayUntouchedBody struct{ reads, closes int }

func (b *commandGatewayUntouchedBody) Read([]byte) (int, error) { b.reads++; return 0, io.EOF }
func (b *commandGatewayUntouchedBody) Close() error             { b.closes++; return nil }

func TestTeamCommandGatewayOptionalAbsentPreservesOldRequest(t *testing.T) {
	t.Setenv("TEAM_COMMAND_GATEWAY_KEY_ID", "")
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_BASE64", "")
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_FILE", "")
	for _, visual := range []bool{false, true} {
		body := &commandGatewayUntouchedBody{}
		r := httptest.NewRequest(http.MethodPost, "/api/team/runs", nil)
		r.Body = body
		if visual {
			r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Signature", "visual-proof-is-not-command-proof")
		}
		original := r
		router := gin.New()
		router.POST("/api/team/runs", TeamCommandGatewaySource(false), func(c *gin.Context) {
			require.Same(t, original, c.Request)
			require.Same(t, body, c.Request.Body)
			_, ok := GetTeamCommandGatewaySource(c)
			require.False(t, ok)
			c.Status(204)
		})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, 204, w.Code)
		require.Zero(t, body.reads)
		require.Zero(t, body.closes)
	}
}

func commandGatewayMiddlewareConfig(t *testing.T) []byte {
	t.Helper()
	key := bytes.Repeat([]byte{42}, 32)
	t.Setenv("TEAM_COMMAND_GATEWAY_KEY_ID", "command-test-key")
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_BASE64", base64.StdEncoding.EncodeToString(key))
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_FILE", "")
	return key
}

func TestTeamCommandGatewayOptionalInvalidDoesNotDowngrade(t *testing.T) {
	commandGatewayMiddlewareConfig(t)
	for _, suffix := range []string{"Version", "Unknown", "Signature"} {
		router := gin.New()
		router.POST("/api/team/runs", TeamCommandGatewaySource(false), func(c *gin.Context) { t.Error("invalid proof reached handler") })
		r := httptest.NewRequest(http.MethodPost, "/api/team/runs", strings.NewReader(`{}`))
		r.Header.Set(dto.TeamCommandGatewayHeaderPrefix+suffix, "invalid")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, 401, w.Code)
		require.Contains(t, w.Body.String(), "team_command_gateway_required")
	}
}

func TestTeamCommandGatewayFixedRoutesAndBodyLimit(t *testing.T) {
	commandGatewayMiddlewareConfig(t)
	for _, tc := range []struct {
		method, path string
		required     bool
	}{
		{http.MethodGet, "/api/team/command-runtime-registrations", true},
		{http.MethodPost, "/api/team/other", false},
		{http.MethodPost, "/api/team/runs", true},
		{http.MethodPost, "/api/team/command-runtime-registrations", false},
	} {
		router := gin.New()
		router.Handle(tc.method, tc.path, TeamCommandGatewaySource(tc.required), func(c *gin.Context) { t.Error("wrong route reached handler") })
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		r.Header.Set(dto.TeamCommandGatewayHeaderPrefix+"Version", dto.TeamCommandGatewayVersion)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, 401, w.Code)
	}
	for _, path := range []string{"/api/team/runs", "/api/team/runs/:run_id/grants", "/api/team/runs/:run_id/flow-checks/:check_id/claim", "/api/team/runs/:run_id/operations/admit", "/api/team/runs/:run_id/operations/begin", "/api/team/runs/:run_id/results", "/api/team/runs/:run_id/reconcile"} {
		require.True(t, teamCommandGatewayRoute(path, false))
		require.False(t, teamCommandGatewayRoute(path, true))
	}
	for _, tc := range []struct {
		name, path string
		required   bool
		bodyBytes  int
	}{
		{"registration_32KiB_plus_one", "/api/team/command-runtime-registrations", true, 32*1024 + 1},
		{"optional_4MiB_plus_one", "/api/team/runs", false, 4*1024*1024 + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.POST(tc.path, TeamCommandGatewaySource(tc.required), func(c *gin.Context) { t.Error("oversize reached handler") })
			r := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(bytes.Repeat([]byte{'a'}, tc.bodyBytes)))
			r.Header.Set(dto.TeamCommandGatewayHeaderPrefix+"Version", dto.TeamCommandGatewayVersion)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			require.Equal(t, 413, w.Code)
			require.Contains(t, w.Body.String(), "team_command_gateway_body_too_large")
		})
	}
}

func TestTeamCommandGatewayVerifiedBodyAndTypedSource(t *testing.T) {
	key := commandGatewayMiddlewareConfig(t)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.TeamVisualGatewayNonce{}))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	previous := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previous; require.NoError(t, pool.Close()) })
	for index, tc := range []struct {
		name, route, path string
		required          bool
		bodyBytes         int
	}{
		{"registration_small", "/api/team/command-runtime-registrations", "/api/team/command-runtime-registrations", true, 0},
		{"optional_small", "/api/team/runs/:run_id/operations/begin", "/api/team/runs/run_fixture_1/operations/begin", false, 0},
		{"flow_claim_signed", "/api/team/runs/:run_id/flow-checks/:check_id/claim", "/api/team/runs/run_fixture_1/flow-checks/check_fixture_1/claim", false, 0},
		{"registration_exact_32KiB", "/api/team/command-runtime-registrations", "/api/team/command-runtime-registrations", true, 32 * 1024},
		{"optional_32KiB_plus_one", "/api/team/runs/:run_id/operations/begin", "/api/team/runs/run_fixture_1/operations/begin", false, 32*1024 + 1},
		{"optional_exact_4MiB", "/api/team/runs/:run_id/operations/begin", "/api/team/runs/run_fixture_1/operations/begin", false, 4 * 1024 * 1024},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte("{ \"raw\": true }\n")
			if tc.bodyBytes > 0 {
				body = append(body, bytes.Repeat([]byte{' '}, tc.bodyBytes-len(body))...)
			}
			r := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(body))
			now := time.Now().Unix()
			fields := map[string]string{"Version": dto.TeamCommandGatewayVersion, "Key-Id": "command-test-key", "Answer-User-Id": "answer_fixture_1", "Session-Id": "session_fixture_1", "Connection-Id": "connection_fixture_1", "Frame-Request-Id": "request_fixture_1", "Frame-Method": "82", "Frame-Sequence": "18446744073709551615", "Timestamp": strconv.FormatInt(now, 10), "Nonce": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(index + 1)}, 18)), "Device-Profile": "desktop-principal/v1", "Device-Id": "device_fixture_1", "Device-Auth-Version": "1", "Device-Ownership-Revision": "2", "Device-Credential-Version": "3", "Device-Public-Key-Sha256": strings.Repeat("a", 64), "Terminal-Gateway-Id": "gateway_fixture_1", "Terminal-Tunnel-Generation": "4", "Desktop-Bind-Id": "bind_fixture_1", "Desktop-Connection-Epoch": "5", "Authorization-Expires-At-Ms": strconv.FormatInt((now+300)*1000, 10), "Device-Observed-At-Ms": strconv.FormatInt(now*1000, 10), "Device-Valid-Until-Ms": strconv.FormatInt((now+30)*1000, 10)}
			lines := []string{dto.TeamCommandGatewayVersion, http.MethodPost, tc.path, "", service.TeamBytesDigest(body)}
			for _, name := range []string{"Key-Id", "Answer-User-Id", "Session-Id", "Connection-Id", "Frame-Request-Id", "Frame-Method", "Frame-Sequence", "Timestamp", "Nonce", "Device-Profile", "Device-Id", "Device-Auth-Version", "Device-Ownership-Revision", "Device-Credential-Version", "Device-Public-Key-Sha256", "Terminal-Gateway-Id", "Terminal-Tunnel-Generation", "Desktop-Bind-Id", "Desktop-Connection-Epoch", "Authorization-Expires-At-Ms", "Device-Observed-At-Ms", "Device-Valid-Until-Ms"} {
				lines = append(lines, fields[name])
			}
			mac := hmac.New(sha256.New, key)
			_, _ = mac.Write([]byte(strings.Join(lines, "\n")))
			fields["Signature"] = base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
			for name, value := range fields {
				r.Header.Set(dto.TeamCommandGatewayHeaderPrefix+name, value)
			}
			router := gin.New()
			router.POST(tc.route, func(c *gin.Context) {
				c.Set("id", 17)
				common.SetContextKey(c, constant.ContextKeyAnswerUserID, "answer_fixture_1")
				c.Next()
			}, TeamCommandGatewaySource(tc.required), func(c *gin.Context) {
				got, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, body, got)
				source, ok := GetTeamCommandGatewaySource(c)
				require.True(t, ok)
				require.Equal(t, "device_fixture_1", source.Device.DeviceID)
				require.Equal(t, uint64(18446744073709551615), source.Gateway.FrameSequence)
				_, ok = GetTeamVisualGatewayDeviceSource(c)
				require.False(t, ok)
				fromRequest, ok := service.GetTeamCommandGatewaySource(c.Request.Context())
				require.True(t, ok)
				require.Equal(t, source, fromRequest)
				c.Status(204)
			})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			require.Equal(t, 204, w.Code, w.Body.String())
		})
	}
}
