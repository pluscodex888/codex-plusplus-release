package service

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var visualGatewayTestKey = []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31}

const visualGatewayTestPath = "/api/team/runs/run_fixture_1/visual-design-candidates/candidate_fixture_1/display-challenges"

func visualGatewayTestConfig(t *testing.T) {
	t.Helper()
	t.Setenv("TEAM_VISUAL_GATEWAY_KEY_ID", "visual-fixture-key")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", base64.StdEncoding.EncodeToString(visualGatewayTestKey))
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", "")
}

func visualGatewayTestDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec("PRAGMA busy_timeout=5000").Error)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&model.TeamVisualGatewayNonce{}))
	return db
}

func visualGatewayTestRequest(body []byte, stamp int64, nonceByte byte) *http.Request {
	r := httptest.NewRequest(http.MethodPost, visualGatewayTestPath, bytes.NewReader(body))
	fields := map[string]string{"Version": dto.TeamVisualGatewayVersion, "Key-Id": "visual-fixture-key", "Answer-User-Id": "answer_fixture_1", "Session-Id": "session_fixture_1", "Connection-Id": "connection_fixture_1", "Frame-Request-Id": "request_fixture_1", "Frame-Method": "82", "Frame-Sequence": "7", "Timestamp": strconv.FormatInt(stamp, 10), "Nonce": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{nonceByte}, 18))}
	for name, value := range fields {
		r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+name, value)
	}
	visualGatewayTestSign(r, body)
	return r
}

// Independent sender transcript deliberately does not call the verifier's
// canonicalization helper; the cross-repository golden pins its exact bytes.
func visualGatewayTestSign(r *http.Request, body []byte) {
	value := func(name string) string { return r.Header.Get(dto.TeamVisualGatewayHeaderPrefix + name) }
	lines := []string{value("Version"), r.Method, r.URL.EscapedPath(), r.URL.RawQuery, TeamBytesDigest(body), value("Key-Id"), value("Answer-User-Id"), value("Session-Id"), value("Connection-Id"), value("Frame-Request-Id"), value("Frame-Method"), value("Frame-Sequence"), value("Timestamp"), value("Nonce")}
	mac := hmac.New(sha256.New, visualGatewayTestKey)
	_, _ = mac.Write([]byte(strings.Join(lines, "\n")))
	r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Signature", base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
}

func visualGatewayTestError(t *testing.T, err error, code string, status int, retryable bool) {
	t.Helper()
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	require.Equal(t, code, protocol.Code)
	require.Equal(t, status, protocol.HTTPStatus)
	require.Equal(t, retryable, protocol.Retryable)
}

func TestTeamVisualGatewaySharedSigningVector(t *testing.T) {
	visualGatewayTestConfig(t)
	raw, err := os.ReadFile("../docs/team-visual-gateway-source-20261002/signing-vector.json")
	require.NoError(t, err)
	var vector map[string]string
	require.NoError(t, common.DecodeJsonStrict(raw, &vector))
	body := []byte(vector["raw_body"])
	r := visualGatewayTestRequest(body, 1801540800, 0)
	r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Nonce", vector["nonce"])
	visualGatewayTestSign(r, body)
	require.Equal(t, vector["signature"], r.Header.Get(dto.TeamVisualGatewayHeaderPrefix+"Signature"))
	require.Equal(t, vector["body_sha256"], TeamBytesDigest(body))
	fields := make(map[string]string)
	for _, suffix := range []string{"Key-Id", "Answer-User-Id", "Session-Id", "Connection-Id", "Frame-Request-Id", "Frame-Method", "Frame-Sequence", "Timestamp", "Nonce"} {
		fields[suffix] = r.Header.Get(dto.TeamVisualGatewayHeaderPrefix + suffix)
	}
	transcript, err := teamVisualGatewayTranscript(r, body, fields)
	require.NoError(t, err)
	require.Equal(t, vector["transcript"], transcript)
	require.Len(t, strings.Split(transcript, "\n"), 14)
	s := TeamVisualGatewayVerifier{DB: visualGatewayTestDB(t, ":memory:"), Now: func() time.Time { return time.Unix(1801540800, 0) }}
	source, err := s.Verify(t.Context(), TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}, r, body)
	require.NoError(t, err)
	require.Equal(t, uint64(7), source.FrameSequence)
	require.Equal(t, "connection_fixture_1", source.BridgeConnectionID)
	require.Equal(t, 17, source.UserID)
	require.Equal(t, dto.TeamVisualGatewayBodyLimit, teamVisualDecisionLimit)
	_, err = s.Verify(t.Context(), TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}, r, body)
	visualGatewayTestError(t, err, "team_visual_gateway_replayed", 409, false)
}

func TestTeamVisualGatewayRejectsForgedInputsWithoutConsumingNonce(t *testing.T) {
	visualGatewayTestConfig(t)
	const stamp = int64(1801540800)
	body := []byte(`{"event":"original"}`)
	owner := TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}
	s := TeamVisualGatewayVerifier{DB: visualGatewayTestDB(t, ":memory:"), Now: func() time.Time { return time.Unix(stamp, 0) }}
	cases := []struct {
		name   string
		mutate func(*http.Request)
		resign bool
	}{
		{"missing source", func(r *http.Request) { r.Header = make(http.Header) }, false},
		{"unknown source extension", func(r *http.Request) { r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Device-Verified", "true") }, false},
		{"duplicate signature", func(r *http.Request) {
			r.Header.Add(dto.TeamVisualGatewayHeaderPrefix+"Signature", r.Header.Get(dto.TeamVisualGatewayHeaderPrefix+"Signature"))
		}, false},
		{"casing alias", func(r *http.Request) {
			r.Header[strings.ToLower(dto.TeamVisualGatewayHeaderPrefix+"Signature")] = []string{r.Header.Get(dto.TeamVisualGatewayHeaderPrefix + "Signature")}
		}, false},
		{"different method", func(r *http.Request) { r.Method = http.MethodPut }, true},
		{"different path", func(r *http.Request) { r.URL.Path += "/other" }, false},
		{"query", func(r *http.Request) { r.URL.RawQuery = "owner=other" }, true},
		{"empty query marker", func(r *http.Request) { r.URL.ForceQuery = true }, true},
		{"dot path", func(r *http.Request) { r.URL.Path += "/../decisions" }, true},
		{"double slash", func(r *http.Request) { r.URL.Path += "//decisions" }, true},
		{"encoded slash", func(r *http.Request) { r.URL.Path += "/a/b"; r.URL.RawPath = visualGatewayTestPath + "/a%2fb" }, true},
		{"encoded control", func(r *http.Request) { r.URL.Path += "/\x00" }, true},
		{"nil URL", func(r *http.Request) { r.URL = nil }, false},
		{"opaque URL", func(r *http.Request) { r.URL.Opaque = "opaque-target" }, false},
		{"userinfo URL", func(r *http.Request) { r.URL.User = url.User("ignored-user") }, false},
		{"fragment URL", func(r *http.Request) { r.URL.Fragment = "ignored-fragment" }, false},
		{"raw fragment URL", func(r *http.Request) { r.URL.RawFragment = "ignored-fragment" }, false},
		{"invalid raw path fallback", func(r *http.Request) { r.URL.RawPath = "/bad%gg" }, false},
		{"other route prefix", func(r *http.Request) { r.URL.Path = "/api/other/visual" }, true},
		{"escaped path byte limit", func(r *http.Request) { r.URL.Path = "/api/team/" + strings.Repeat("a", 2048) }, true},
	}
	for _, field := range []string{"Version", "Key-Id", "Answer-User-Id", "Session-Id", "Connection-Id", "Frame-Request-Id", "Frame-Method", "Frame-Sequence", "Timestamp", "Nonce", "Signature"} {
		field := field
		cases = append(cases, struct {
			name   string
			mutate func(*http.Request)
			resign bool
		}{"alter " + field, func(r *http.Request) {
			r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+field, r.Header.Get(dto.TeamVisualGatewayHeaderPrefix+field)+"x")
		}, false})
	}
	for _, change := range []struct{ name, field, value string }{
		{"unsigned owner", "Answer-User-Id", "other_owner"}, {"negative sequence", "Frame-Sequence", "-1"}, {"zero sequence", "Frame-Sequence", "0"}, {"padded sequence", "Frame-Sequence", "07"}, {"overflow sequence", "Frame-Sequence", "18446744073709551616"}, {"timestamp leading zero", "Timestamp", "01801540800"}, {"timestamp stale", "Timestamp", strconv.FormatInt(stamp-61, 10)}, {"timestamp future", "Timestamp", strconv.FormatInt(stamp+61, 10)}, {"newline connection", "Connection-Id", "connection\nother"}, {"short session", "Session-Id", "short"}, {"long session", "Session-Id", strings.Repeat("a", 129)}, {"comma request id", "Frame-Request-Id", "request_fixture_1,x"}, {"space request id", "Frame-Request-Id", " request_fixture_1"}, {"v2 not v1", "Version", "team-visual-gateway/v2"}, {"wrong frame method", "Frame-Method", "30"}, {"nonce padding", "Nonce", base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 18)) + "="},
	} {
		change := change
		cases = append(cases, struct {
			name   string
			mutate func(*http.Request)
			resign bool
		}{change.name, func(r *http.Request) { r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+change.field, change.value) }, true})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := visualGatewayTestRequest(body, stamp, 1)
			tc.mutate(r)
			if tc.resign {
				visualGatewayTestSign(r, body)
			}
			source, err := s.Verify(t.Context(), owner, r, body)
			require.Nil(t, source)
			visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
		})
	}
	r := visualGatewayTestRequest(body, stamp, 1)
	_, err := s.Verify(t.Context(), owner, visualGatewayTestRequest(nil, stamp, 1), nil)
	visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
	_, err = s.Verify(t.Context(), owner, r, append(body, ' '))
	visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
	_, err = s.Verify(t.Context(), TeamOwner{UserID: 99, AnswerUserID: "another_owner"}, r, body)
	visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
	_, err = s.Verify(t.Context(), TeamOwner{}, r, body)
	visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamVisualGatewayNonce{}).Count(&count).Error)
	require.Zero(t, count)
	source, err := s.Verify(t.Context(), owner, r, body)
	require.NoError(t, err)
	require.NotNil(t, source)
	for i, delta := range []int64{-60, 60} {
		_, err = s.Verify(t.Context(), owner, visualGatewayTestRequest(body, stamp+delta, byte(i+2)), body)
		require.NoError(t, err)
	}
}

func TestTeamVisualGatewayConfigurationAndStorageFailClosed(t *testing.T) {
	visualGatewayTestConfig(t)
	body := []byte(`{}`)
	s := TeamVisualGatewayVerifier{DB: visualGatewayTestDB(t, ":memory:"), Now: func() time.Time { return time.Unix(1801540800, 0) }}
	owner := TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}
	fixture := filepath.Join(t.TempDir(), "synthetic-public-fixture-key.txt")
	require.NoError(t, os.WriteFile(fixture, []byte(base64.StdEncoding.EncodeToString(visualGatewayTestKey)), 0600))
	for _, tc := range []struct{ name, keyID, encoded, file string }{
		{"absent", "", "", ""}, {"partial", "visual-fixture-key", "", ""}, {"bad key id", "contains.space", base64.StdEncoding.EncodeToString(visualGatewayTestKey), ""}, {"invalid base64", "visual-fixture-key", "not-base64", ""}, {"short key", "visual-fixture-key", base64.StdEncoding.EncodeToString([]byte("short")), ""}, {"long key", "visual-fixture-key", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 33)), ""}, {"dual sources", "visual-fixture-key", base64.StdEncoding.EncodeToString(visualGatewayTestKey), fixture}, {"missing file", "visual-fixture-key", "", fixture + "-missing"},
		{"key id whitespace", " visual-fixture-key", base64.StdEncoding.EncodeToString(visualGatewayTestKey), ""}, {"dual sources with whitespace", "visual-fixture-key", " ", fixture}, {"oversize inline key", "visual-fixture-key", strings.Repeat(" ", 4097), ""}, {"directory instead of key", "visual-fixture-key", "", filepath.Dir(fixture)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEAM_VISUAL_GATEWAY_KEY_ID", tc.keyID)
			t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", tc.encoded)
			t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", tc.file)
			_, err := s.Verify(t.Context(), owner, visualGatewayTestRequest(body, 1801540800, 3), body)
			visualGatewayTestError(t, err, "team_visual_gateway_unavailable", 503, false)
			require.NotContains(t, err.Error(), fixture)
		})
	}
	t.Run("file source", func(t *testing.T) {
		t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", "")
		t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", fixture)
		_, err := s.Verify(t.Context(), owner, visualGatewayTestRequest(body, 1801540800, 4), body)
		require.NoError(t, err)
	})
	t.Run("bounded file", func(t *testing.T) {
		large := filepath.Join(t.TempDir(), "oversize-key.txt")
		require.NoError(t, os.WriteFile(large, bytes.Repeat([]byte{'x'}, 4097), 0600))
		t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", "")
		t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", large)
		_, err := s.Verify(t.Context(), owner, visualGatewayTestRequest(body, 1801540800, 5), body)
		visualGatewayTestError(t, err, "team_visual_gateway_unavailable", 503, false)
	})
	_, err := s.Verify(t.Context(), owner, visualGatewayTestRequest(body, 1801540800, 6), bytes.Repeat([]byte{'x'}, dto.TeamVisualGatewayBodyLimit+1))
	visualGatewayTestError(t, err, "team_visual_gateway_body_too_large", 413, false)
	require.NoError(t, s.DB.Migrator().DropTable(&model.TeamVisualGatewayNonce{}))
	_, err = s.Verify(t.Context(), owner, visualGatewayTestRequest(body, 1801540800, 6), body)
	visualGatewayTestError(t, err, "team_storage_unavailable", 503, true)
	require.NotContains(t, err.Error(), "table")
}

func TestTeamVisualGatewayDurableReplayAcrossInstancesAndBoundedExpiry(t *testing.T) {
	visualGatewayTestConfig(t)
	path := filepath.Join(t.TempDir(), "shared-nonces.db")
	db1 := visualGatewayTestDB(t, path)
	require.NoError(t, db1.Exec("PRAGMA journal_mode=WAL").Error)
	db2 := visualGatewayTestDB(t, path)
	now := time.Unix(1801540800, 0)
	instances := []TeamVisualGatewayVerifier{{DB: db1, Now: func() time.Time { return now }}, {DB: db2, Now: func() time.Time { return now }}}
	body := []byte(`{"source":"fixture"}`)
	owner := TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}
	var workers sync.WaitGroup
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, instance := range instances {
		instance := instance
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			_, err := instance.Verify(t.Context(), owner, visualGatewayTestRequest(body, now.Unix(), 9), body)
			results <- err
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	success, replay := 0, 0
	for err := range results {
		if err == nil {
			success++
			continue
		}
		var protocol *dto.TeamProtocolError
		require.True(t, errors.As(err, &protocol))
		require.Equal(t, "team_visual_gateway_replayed", protocol.Code)
		replay++
	}
	require.Equal(t, 1, success)
	require.Equal(t, 1, replay)
	var row model.TeamVisualGatewayNonce
	require.NoError(t, db2.Take(&row).Error)
	require.Equal(t, now.Add(180*time.Second).Unix(), row.ExpiresAt)
	deleted, err := model.PruneTeamVisualGatewayNonces(t.Context(), db2, now.Add(179*time.Second), 256)
	require.NoError(t, err)
	require.Zero(t, deleted)
	for i := 0; i < 3; i++ {
		require.NoError(t, db1.Create(&model.TeamVisualGatewayNonce{ReplayKey: strings.Repeat(string(rune('a'+i)), 64), CreatedAt: now.Add(-time.Hour).Unix(), ExpiresAt: now.Add(-time.Minute).Unix()}).Error)
	}
	deleted, err = model.PruneTeamVisualGatewayNonces(t.Context(), db2, now, 2)
	require.NoError(t, err)
	require.Equal(t, int64(2), deleted)
	var count int64
	require.NoError(t, db1.Model(&model.TeamVisualGatewayNonce{}).Count(&count).Error)
	require.Equal(t, int64(2), count)
	_, err = instances[1].Verify(t.Context(), owner, visualGatewayTestRequest(body, now.Unix(), 9), body)
	visualGatewayTestError(t, err, "team_visual_gateway_replayed", 409, false)
	_, err = model.PruneTeamVisualGatewayNonces(t.Context(), db2, now, 257)
	require.Error(t, err)
}
