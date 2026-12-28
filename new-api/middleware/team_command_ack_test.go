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
)

// ACK can prepare the next command reviewer, but proof remains optional for
// ordinary ACKs. Invalid supplied proof never reaches the ACK mutation.
func TestTeamCommandHandoffAckProofIsolation(t *testing.T) {
	key := bytes.Repeat([]byte{42}, 32)
	t.Setenv("TEAM_COMMAND_GATEWAY_KEY_ID", "command-test-key")
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_BASE64", base64.StdEncoding.EncodeToString(key))
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_FILE", "")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.TeamVisualGatewayNonce{}))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	previous := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previous; require.NoError(t, pool.Close()) })
	const path = "/api/team/runs/11111111111111111111111111111111/handoffs/22222222222222222222222222222222/ack"
	body := []byte("{ \"commit_id\": \"original\", \"context_receipt_id\": \"original-receipt\" }\n")
	for index, mode := range []string{"signed", "missing", "partial", "tampered", "foreign_owner"} {
		t.Run(mode, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
			now := time.Now().Unix()
			fields := map[string]string{"Version": dto.TeamCommandGatewayVersion, "Key-Id": "command-test-key", "Answer-User-Id": "answer_fixture_1", "Session-Id": "session_fixture_1", "Connection-Id": "connection_fixture_1", "Frame-Request-Id": "request_fixture_1", "Frame-Method": "82", "Frame-Sequence": "19", "Timestamp": strconv.FormatInt(now, 10), "Nonce": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(index + 1)}, 18)), "Device-Profile": "desktop-principal/v1", "Device-Id": "device_fixture_1", "Device-Auth-Version": "1", "Device-Ownership-Revision": "2", "Device-Credential-Version": "3", "Device-Public-Key-Sha256": strings.Repeat("a", 64), "Terminal-Gateway-Id": "gateway_fixture_1", "Terminal-Tunnel-Generation": "4", "Desktop-Bind-Id": "bind_fixture_1", "Desktop-Connection-Epoch": "5", "Authorization-Expires-At-Ms": strconv.FormatInt((now+300)*1000, 10), "Device-Observed-At-Ms": strconv.FormatInt(now*1000, 10), "Device-Valid-Until-Ms": strconv.FormatInt((now+30)*1000, 10)}
			if mode == "foreign_owner" {
				fields["Answer-User-Id"] = "another-owner"
			}
			lines := []string{dto.TeamCommandGatewayVersion, http.MethodPost, path, "", service.TeamBytesDigest(body)}
			for _, name := range []string{"Key-Id", "Answer-User-Id", "Session-Id", "Connection-Id", "Frame-Request-Id", "Frame-Method", "Frame-Sequence", "Timestamp", "Nonce", "Device-Profile", "Device-Id", "Device-Auth-Version", "Device-Ownership-Revision", "Device-Credential-Version", "Device-Public-Key-Sha256", "Terminal-Gateway-Id", "Terminal-Tunnel-Generation", "Desktop-Bind-Id", "Desktop-Connection-Epoch", "Authorization-Expires-At-Ms", "Device-Observed-At-Ms", "Device-Valid-Until-Ms"} {
				lines = append(lines, fields[name])
			}
			mac := hmac.New(sha256.New, key)
			_, _ = mac.Write([]byte(strings.Join(lines, "\n")))
			fields["Signature"] = base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
			if mode == "tampered" {
				fields["Device-Id"] = "different-device"
			}
			if mode != "missing" {
				for name, value := range fields {
					if mode != "partial" || name == "Version" {
						r.Header.Set(dto.TeamCommandGatewayHeaderPrefix+name, value)
					}
				}
			}
			calls := 0
			router := gin.New()
			router.POST("/api/team/runs/:run_id/handoffs/:candidate_id/ack", func(c *gin.Context) {
				c.Set("id", 17)
				common.SetContextKey(c, constant.ContextKeyAnswerUserID, "answer_fixture_1")
				c.Next()
			}, TeamCommandGatewaySource(false), func(c *gin.Context) {
				calls++
				raw, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, body, raw)
				_, present := service.GetTeamCommandGatewaySource(c.Request.Context())
				require.Equal(t, mode == "signed", present)
				c.Status(http.StatusNoContent)
			})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if mode == "signed" || mode == "missing" {
				require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
				require.Equal(t, 1, calls)
			} else {
				require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
				require.Zero(t, calls)
			}
		})
	}
}
