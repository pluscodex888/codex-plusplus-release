package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type commandGatewayVector struct {
	Key        string            `json:"key_base64"`
	Body       string            `json:"body"`
	Digest     string            `json:"body_sha256"`
	URL        string            `json:"url"`
	Transcript string            `json:"transcript"`
	Signature  string            `json:"signature"`
	Headers    map[string]string `json:"headers"`
}

func commandGatewayFixture(t *testing.T) (commandGatewayVector, *http.Request, []byte) {
	t.Helper()
	var v commandGatewayVector
	require.NoError(t, common.Unmarshal([]byte(commandGatewaySharedVector), &v))
	t.Setenv("TEAM_COMMAND_GATEWAY_KEY_ID", "command-fixture-key")
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_BASE64", v.Key)
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_FILE", "")
	body := []byte(v.Body)
	r := httptest.NewRequest(http.MethodPost, v.URL, bytes.NewReader(body))
	for k, val := range v.Headers {
		r.Header.Set(k, val)
	}
	return v, r, body
}

// Sender order is independent of the verifier and pinned to the gateway's
// committed synthetic wire vector below. It never calls the verifier helper.
func commandGatewaySign(t *testing.T, r *http.Request, body []byte, keyBase64 string) {
	t.Helper()
	get := func(k string) string { return r.Header.Get(dto.TeamCommandGatewayHeaderPrefix + k) }
	lines := []string{get("Version"), r.Method, r.URL.EscapedPath(), r.URL.RawQuery, TeamBytesDigest(body)}
	for _, k := range []string{"Key-Id", "Answer-User-Id", "Session-Id", "Connection-Id", "Frame-Request-Id", "Frame-Method", "Frame-Sequence", "Timestamp", "Nonce", "Device-Profile", "Device-Id", "Device-Auth-Version", "Device-Ownership-Revision", "Device-Credential-Version", "Device-Public-Key-Sha256", "Terminal-Gateway-Id", "Terminal-Tunnel-Generation", "Desktop-Bind-Id", "Desktop-Connection-Epoch", "Authorization-Expires-At-Ms", "Device-Observed-At-Ms", "Device-Valid-Until-Ms"} {
		lines = append(lines, get(k))
	}
	key, err := base64.StdEncoding.DecodeString(keyBase64)
	require.NoError(t, err)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(strings.Join(lines, "\n")))
	r.Header.Set(dto.TeamCommandGatewayHeaderPrefix+"Signature", base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
}

func commandGatewayVerifier(t *testing.T) TeamCommandGatewayVerifier {
	return TeamCommandGatewayVerifier{DB: visualGatewayTestDB(t, ":memory:"), Now: func() time.Time { return time.Unix(1801540800, 0) }}
}

var commandGatewayOwner = TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}

func TestTeamCommandGatewaySharedVectorAndReplay(t *testing.T) {
	v, r, body := commandGatewayFixture(t)
	fields := map[string]string{}
	for k, val := range v.Headers {
		fields[strings.TrimPrefix(k, dto.TeamCommandGatewayHeaderPrefix)] = val
	}
	transcript, err := teamCommandGatewayTranscript(r, body, fields)
	require.NoError(t, err)
	require.Equal(t, v.Transcript, transcript)
	require.Len(t, strings.Split(transcript, "\n"), 27)
	require.Equal(t, v.Digest, TeamBytesDigest(body))
	commandGatewaySign(t, r, body, v.Key)
	require.Equal(t, v.Signature, r.Header.Get(dto.TeamCommandGatewayHeaderPrefix+"Signature"))
	s := commandGatewayVerifier(t)
	source, err := s.Verify(t.Context(), commandGatewayOwner, r, body)
	require.NoError(t, err)
	require.Equal(t, dto.TeamCommandGatewayVersion, source.Gateway.Version)
	require.Equal(t, 17, source.Gateway.UserID)
	require.Equal(t, "device_fixture_1", source.Device.DeviceID)
	require.Equal(t, "3", source.Device.CredentialVersion)
	_, err = s.Verify(t.Context(), commandGatewayOwner, r, body)
	visualGatewayTestError(t, err, "team_command_gateway_replayed", 409, false)
}

func TestTeamCommandGatewayRejectsTamperingWithoutNonceConsumption(t *testing.T) {
	v, original, body := commandGatewayFixture(t)
	s := commandGatewayVerifier(t)
	for name := range v.Headers {
		t.Run(name, func(t *testing.T) {
			r := original.Clone(t.Context())
			r.Header.Set(name, r.Header.Get(name)+"x")
			_, err := s.Verify(t.Context(), commandGatewayOwner, r, body)
			visualGatewayTestError(t, err, "team_command_gateway_required", 401, false)
		})
	}
	tests := []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"duplicate", func(r *http.Request) {
			r.Header.Add(dto.TeamCommandGatewayHeaderPrefix+"Nonce", r.Header.Get(dto.TeamCommandGatewayHeaderPrefix+"Nonce"))
		}},
		{"casing_alias", func(r *http.Request) {
			r.Header[strings.ToLower(dto.TeamCommandGatewayHeaderPrefix+"Nonce")] = []string{r.Header.Get(dto.TeamCommandGatewayHeaderPrefix + "Nonce")}
		}},
		{"unknown", func(r *http.Request) { r.Header.Set(dto.TeamCommandGatewayHeaderPrefix+"Ready", "true") }},
		{"missing", func(r *http.Request) { r.Header.Del(dto.TeamCommandGatewayHeaderPrefix + "Device-Id") }},
		{"query", func(r *http.Request) { r.URL.RawQuery = "x=1" }},
		{"force_query", func(r *http.Request) { r.URL.ForceQuery = true }},
		{"fragment", func(r *http.Request) { r.URL.Fragment = "x" }},
		{"method", func(r *http.Request) { r.Method = http.MethodGet }},
		{"encoded_slash", func(r *http.Request) { r.URL.Path = "/api/team/runs/x"; r.URL.RawPath = "/api/team/runs%2Fx" }},
		{"dot_segment", func(r *http.Request) { r.URL.Path = "/api/team/../runs" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := original.Clone(t.Context())
			tc.mutate(r)
			_, err := s.Verify(t.Context(), commandGatewayOwner, r, body)
			visualGatewayTestError(t, err, "team_command_gateway_required", 401, false)
		})
	}
	_, err := s.Verify(t.Context(), commandGatewayOwner, original, append(body, ' '))
	visualGatewayTestError(t, err, "team_command_gateway_required", 401, false)
	_, err = s.Verify(t.Context(), TeamOwner{UserID: 17, AnswerUserID: "wrong_owner"}, original, body)
	visualGatewayTestError(t, err, "team_command_gateway_required", 401, false)
	_, err = s.Verify(t.Context(), TeamOwner{AnswerUserID: commandGatewayOwner.AnswerUserID}, original, body)
	visualGatewayTestError(t, err, "team_command_gateway_required", 401, false)
	_, err = s.Verify(t.Context(), commandGatewayOwner, original, body)
	require.NoError(t, err, "rejected inputs must not consume the valid nonce")
}

func TestTeamCommandGatewayRejectsSignedInvalidFields(t *testing.T) {
	v, original, body := commandGatewayFixture(t)
	s := commandGatewayVerifier(t)
	invalid := map[string]string{"Version": dto.TeamVisualGatewayDeviceVersion, "Frame-Method": "81", "Frame-Sequence": "01", "Timestamp": "1801540739", "Nonce": "bad", "Device-Profile": "other/v1", "Device-Id": "bad/id", "Device-Auth-Version": "0", "Device-Ownership-Revision": "01", "Device-Credential-Version": "18446744073709551616", "Device-Public-Key-Sha256": strings.Repeat("A", 64), "Terminal-Tunnel-Generation": "-1", "Desktop-Connection-Epoch": "1.0", "Authorization-Expires-At-Ms": "1801540829999", "Device-Observed-At-Ms": "1801540861000", "Device-Valid-Until-Ms": "1801540800000"}
	for k, val := range invalid {
		t.Run(k, func(t *testing.T) {
			r := original.Clone(t.Context())
			r.Header.Set(dto.TeamCommandGatewayHeaderPrefix+k, val)
			commandGatewaySign(t, r, body, v.Key)
			_, err := s.Verify(t.Context(), commandGatewayOwner, r, body)
			visualGatewayTestError(t, err, "team_command_gateway_required", 401, false)
		})
	}
	_, err := s.Verify(t.Context(), commandGatewayOwner, original, body)
	require.NoError(t, err)
}

func TestTeamCommandGatewayIndependentSecretsDomainAndContext(t *testing.T) {
	v, r, body := commandGatewayFixture(t)
	s := commandGatewayVerifier(t)
	visualGatewayTestConfig(t)
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_BASE64", "")
	_, err := s.Verify(t.Context(), commandGatewayOwner, r, body)
	visualGatewayTestError(t, err, "team_command_gateway_unavailable", 503, false)
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_BASE64", v.Key)
	// Even the same key ID and nonce consumed in the visual replay domain do
	// not authorize or block the separate command request.
	hash := sha256.Sum256([]byte(dto.TeamVisualGatewayVersion + "\x00command-fixture-key\x00" + r.Header.Get(dto.TeamCommandGatewayHeaderPrefix+"Nonce")))
	ok, err := model.ConsumeTeamVisualGatewayNonce(t.Context(), s.DB, hex.EncodeToString(hash[:]), s.now())
	require.NoError(t, err)
	require.True(t, ok)
	wrong := r.Clone(t.Context())
	commandGatewaySign(t, wrong, body, base64.StdEncoding.EncodeToString(visualGatewayTestKey))
	_, err = s.Verify(t.Context(), commandGatewayOwner, wrong, body)
	visualGatewayTestError(t, err, "team_command_gateway_required", 401, false)
	source, err := s.Verify(t.Context(), commandGatewayOwner, r, body)
	require.NoError(t, err)
	_, ok = GetTeamCommandGatewaySource(context.WithValue(t.Context(), "private.team.visual.gateway.source.v2", dto.TeamVisualGatewayDeviceSource{Gateway: source.Gateway, Device: source.Device}))
	require.False(t, ok)
	ctx := WithTeamCommandGatewaySource(t.Context(), *source)
	copy, ok := GetTeamCommandGatewaySource(ctx)
	require.True(t, ok)
	require.Equal(t, *source, copy)
	copy.Device.DeviceID = "changed"
	again, _ := GetTeamCommandGatewaySource(ctx)
	require.Equal(t, "device_fixture_1", again.Device.DeviceID)
}

func TestTeamCommandGatewayKeyFileLimitsAndAvailability(t *testing.T) {
	v, r, body := commandGatewayFixture(t)
	s := commandGatewayVerifier(t)
	path := filepath.Join(t.TempDir(), "synthetic-key")
	require.NoError(t, os.WriteFile(path, []byte(v.Key+"\n"), 0600))
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_FILE", path)
	_, err := s.Verify(t.Context(), commandGatewayOwner, r, body)
	visualGatewayTestError(t, err, "team_command_gateway_unavailable", 503, false)
	t.Setenv("TEAM_COMMAND_GATEWAY_HMAC_KEY_BASE64", "")
	_, err = s.Verify(t.Context(), commandGatewayOwner, r, body)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte{'a'}, 4097), 0600))
	_, err = s.Verify(t.Context(), commandGatewayOwner, r, body)
	visualGatewayTestError(t, err, "team_command_gateway_unavailable", 503, false)
}

func TestTeamCommandGatewayBodyAndPostStorageExpiry(t *testing.T) {
	v, r, body := commandGatewayFixture(t)
	s := commandGatewayVerifier(t)
	_, err := s.Verify(t.Context(), commandGatewayOwner, r, nil)
	visualGatewayTestError(t, err, "team_command_gateway_required", 401, false)
	large := bytes.Repeat([]byte{'a'}, dto.TeamCommandGatewayBodyLimit+1)
	_, err = s.Verify(t.Context(), commandGatewayOwner, r, large)
	visualGatewayTestError(t, err, "team_command_gateway_body_too_large", 413, false)
	large = large[:dto.TeamCommandGatewayBodyLimit]
	commandGatewaySign(t, r, large, v.Key)
	_, err = s.Verify(t.Context(), commandGatewayOwner, r, large)
	require.NoError(t, err)
	_, r, body = commandGatewayFixture(t)
	s = commandGatewayVerifier(t)
	calls := 0
	s.Now = func() time.Time {
		calls++
		if calls > 1 {
			return time.Unix(1801540830, 0)
		}
		return time.Unix(1801540800, 0)
	}
	_, err = s.Verify(t.Context(), commandGatewayOwner, r, body)
	visualGatewayTestError(t, err, "team_command_gateway_required", 401, false)
	s.Now = func() time.Time { return time.Unix(1801540800, 0) }
	_, err = s.Verify(t.Context(), commandGatewayOwner, r, body)
	visualGatewayTestError(t, err, "team_command_gateway_replayed", 409, false)
	s.DB = nil
	_, err = s.Verify(t.Context(), commandGatewayOwner, r, body)
	visualGatewayTestError(t, err, "team_storage_unavailable", 503, true)
}

func TestTeamCommandGatewayConcurrentReplay(t *testing.T) {
	_, r, body := commandGatewayFixture(t)
	s := commandGatewayVerifier(t)
	var wg sync.WaitGroup
	errors := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := s.Verify(t.Context(), commandGatewayOwner, r, body); errors <- err }()
	}
	wg.Wait()
	close(errors)
	succeeded := 0
	for err := range errors {
		if err == nil {
			succeeded++
		} else {
			visualGatewayTestError(t, err, "team_command_gateway_replayed", 409, false)
		}
	}
	assert.Equal(t, 1, succeeded)
}

// Exact synthetic sender fixture, copied from answergata maintenance/
// team-command-runtime-20261006/wire-vector.json; never production credentials.
const commandGatewaySharedVector = `{
  "schema": "team-command-gateway-wire-vector/v1",
  "synthetic": true,
  "key_base64": "KioqKioqKioqKioqKioqKioqKioqKioqKioqKioqKio=",
  "public_key_base64": "QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8=",
  "nonce_hex": "000102030405060708090a0b0c0d0e0f1011",
  "now_unix": 1801540800,
  "method": "POST",
  "url": "https://fixture.invalid/api/team/command-runtime-registrations",
  "path": "/api/team/command-runtime-registrations",
  "raw_query": "",
  "body": "{\"schema\":\"team-command-runtime-register/v1\",\"fixture\":\"synthetic\"}",
  "body_sha256": "b3d8a7e8bc63adb18f2c00d4ed53685a408e13b5861c52a001975adfd25d2a11",
  "transcript_lines": [
    "team-command-gateway/v1",
    "POST",
    "/api/team/command-runtime-registrations",
    "",
    "b3d8a7e8bc63adb18f2c00d4ed53685a408e13b5861c52a001975adfd25d2a11",
    "command-fixture-key",
    "answer_fixture_1",
    "session_fixture_1",
    "connection_fixture_1",
    "request_fixture_1",
    "82",
    "7",
    "1801540800",
    "AAECAwQFBgcICQoLDA0ODxAR",
    "desktop-principal/v1",
    "device_fixture_1",
    "1",
    "2",
    "3",
    "ca2a4fe727faaecf16ecd130a86e0885c5540c05375340445071c0657555fd42",
    "gateway_fixture_1",
    "4",
    "bind_fixture_1",
    "5",
    "1801541100000",
    "1801540800000",
    "1801540830000"
  ],
  "transcript": "team-command-gateway/v1\nPOST\n/api/team/command-runtime-registrations\n\nb3d8a7e8bc63adb18f2c00d4ed53685a408e13b5861c52a001975adfd25d2a11\ncommand-fixture-key\nanswer_fixture_1\nsession_fixture_1\nconnection_fixture_1\nrequest_fixture_1\n82\n7\n1801540800\nAAECAwQFBgcICQoLDA0ODxAR\ndesktop-principal/v1\ndevice_fixture_1\n1\n2\n3\nca2a4fe727faaecf16ecd130a86e0885c5540c05375340445071c0657555fd42\ngateway_fixture_1\n4\nbind_fixture_1\n5\n1801541100000\n1801540800000\n1801540830000",
  "signature": "meCKOL-js0nRt21Yh6rHZCgE9H3KkAKYEpVt_aTJlXI",
  "headers": {
    "X-AiOpenTool-Command-Gateway-Version": "team-command-gateway/v1",
    "X-AiOpenTool-Command-Gateway-Key-Id": "command-fixture-key",
    "X-AiOpenTool-Command-Gateway-Answer-User-Id": "answer_fixture_1",
    "X-AiOpenTool-Command-Gateway-Session-Id": "session_fixture_1",
    "X-AiOpenTool-Command-Gateway-Connection-Id": "connection_fixture_1",
    "X-AiOpenTool-Command-Gateway-Frame-Request-Id": "request_fixture_1",
    "X-AiOpenTool-Command-Gateway-Frame-Method": "82",
    "X-AiOpenTool-Command-Gateway-Frame-Sequence": "7",
    "X-AiOpenTool-Command-Gateway-Timestamp": "1801540800",
    "X-AiOpenTool-Command-Gateway-Nonce": "AAECAwQFBgcICQoLDA0ODxAR",
    "X-AiOpenTool-Command-Gateway-Device-Profile": "desktop-principal/v1",
    "X-AiOpenTool-Command-Gateway-Device-Id": "device_fixture_1",
    "X-AiOpenTool-Command-Gateway-Device-Auth-Version": "1",
    "X-AiOpenTool-Command-Gateway-Device-Ownership-Revision": "2",
    "X-AiOpenTool-Command-Gateway-Device-Credential-Version": "3",
    "X-AiOpenTool-Command-Gateway-Device-Public-Key-Sha256": "ca2a4fe727faaecf16ecd130a86e0885c5540c05375340445071c0657555fd42",
    "X-AiOpenTool-Command-Gateway-Terminal-Gateway-Id": "gateway_fixture_1",
    "X-AiOpenTool-Command-Gateway-Terminal-Tunnel-Generation": "4",
    "X-AiOpenTool-Command-Gateway-Desktop-Bind-Id": "bind_fixture_1",
    "X-AiOpenTool-Command-Gateway-Desktop-Connection-Epoch": "5",
    "X-AiOpenTool-Command-Gateway-Authorization-Expires-At-Ms": "1801541100000",
    "X-AiOpenTool-Command-Gateway-Device-Observed-At-Ms": "1801540800000",
    "X-AiOpenTool-Command-Gateway-Device-Valid-Until-Ms": "1801540830000",
    "X-AiOpenTool-Command-Gateway-Signature": "meCKOL-js0nRt21Yh6rHZCgE9H3KkAKYEpVt_aTJlXI"
  }
}
`
