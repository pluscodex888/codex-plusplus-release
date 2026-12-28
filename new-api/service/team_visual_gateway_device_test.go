package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

const visualDeviceTestDigest = "630dcd2966c4336691125448bbb25b4ff412a49c732db2c8abc1b8581bd710dd"

// Independent sender list pins order without using the verifier's list/helper.
var visualDeviceTestNames = []string{"Device-Profile", "Device-Id", "Device-Auth-Version", "Device-Ownership-Revision", "Device-Credential-Version", "Device-Public-Key-Sha256", "Terminal-Gateway-Id", "Terminal-Tunnel-Generation", "Desktop-Bind-Id", "Desktop-Connection-Epoch", "Authorization-Expires-At-Ms", "Device-Observed-At-Ms", "Device-Valid-Until-Ms"}

func visualDeviceTestRequest(body []byte, stamp int64, nonce byte) *http.Request {
	r := visualGatewayTestRequest(body, stamp, nonce)
	r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Version", dto.TeamVisualGatewayDeviceVersion)
	values := []string{dto.TeamVisualGatewayDeviceProfile, "device_fixture_1", "1", "2", "3", visualDeviceTestDigest, "gateway_fixture_1", "4", "bind_fixture_1", "5", strconv.FormatInt(stamp*1000+300000, 10), strconv.FormatInt(stamp*1000, 10), strconv.FormatInt(stamp*1000+30000, 10)}
	for i, name := range visualDeviceTestNames {
		r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+name, values[i])
	}
	visualDeviceTestSign(r, body)
	return r
}

func visualDeviceTestTranscript(r *http.Request, body []byte) string {
	value := func(name string) string { return r.Header.Get(dto.TeamVisualGatewayHeaderPrefix + name) }
	lines := []string{value("Version"), r.Method, r.URL.EscapedPath(), r.URL.RawQuery, TeamBytesDigest(body), value("Key-Id"), value("Answer-User-Id"), value("Session-Id"), value("Connection-Id"), value("Frame-Request-Id"), value("Frame-Method"), value("Frame-Sequence"), value("Timestamp"), value("Nonce")}
	for _, name := range visualDeviceTestNames {
		lines = append(lines, value(name))
	}
	return strings.Join(lines, "\n")
}

func visualDeviceTestSign(r *http.Request, body []byte) {
	mac := hmac.New(sha256.New, visualGatewayTestKey)
	_, _ = mac.Write([]byte(visualDeviceTestTranscript(r, body)))
	r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Signature", base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
}

func TestTeamVisualGatewayDeviceSharedSigningVector(t *testing.T) {
	visualGatewayTestConfig(t)
	raw, err := os.ReadFile("../docs/team-visual-gateway-source-20261002/signing-vector-v2.json")
	require.NoError(t, err)
	var vector struct {
		Note       string            `json:"note"`
		Schema     string            `json:"source_schema"`
		Key        string            `json:"key_base64"`
		Body       string            `json:"raw_body"`
		Path       string            `json:"escaped_path"`
		Common     map[string]string `json:"common"`
		Device     map[string]string `json:"device_headers"`
		PublicKey  string            `json:"device_identity_public_key"`
		Transcript string            `json:"transcript"`
		Signature  string            `json:"signature"`
	}
	require.NoError(t, common.DecodeJsonStrict(raw, &vector))
	body := []byte(vector.Body)
	r := visualDeviceTestRequest(body, 1801540800, 0)
	r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Nonce", vector.Common["nonce"])
	visualDeviceTestSign(r, body)
	require.Equal(t, vector.Transcript, visualDeviceTestTranscript(r, body))
	require.Len(t, strings.Split(vector.Transcript, "\n"), 27)
	require.Equal(t, vector.Signature, r.Header.Get(dto.TeamVisualGatewayHeaderPrefix+"Signature"))
	for name, value := range vector.Device {
		require.Equal(t, value, r.Header.Get(dto.TeamVisualGatewayHeaderPrefix+name))
	}
	s := TeamVisualGatewayVerifier{DB: visualGatewayTestDB(t, ":memory:"), Now: func() time.Time { return time.Unix(1801540800, 0) }}
	source, err := s.VerifyDevice(t.Context(), TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}, r, body)
	require.NoError(t, err)
	require.Equal(t, dto.TeamVisualGatewayDeviceVersion, source.Gateway.Version)
	require.Equal(t, visualDeviceTestDigest, source.Device.PublicKeySHA256)
	require.Equal(t, "device_fixture_1", source.Device.DeviceID)
	require.Equal(t, "4", source.Device.TunnelGeneration)
	require.Equal(t, int64(1801540830000), source.Device.ValidUntilMS)
}

func TestTeamVisualGatewayDeviceRejectsSignedFieldsAndGrammar(t *testing.T) {
	visualGatewayTestConfig(t)
	const stamp int64 = 1801540800
	body := []byte(`{"device_id":"untrusted","approved":true}`)
	owner := TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}
	s := TeamVisualGatewayVerifier{DB: visualGatewayTestDB(t, ":memory:"), Now: func() time.Time { return time.Unix(stamp, 0) }}
	cases := []struct {
		name, field, value string
		resign             bool
	}{}
	for _, field := range visualDeviceTestNames {
		cases = append(cases, struct {
			name, field, value string
			resign             bool
		}{"tamper " + field, field, "altered", false})
	}
	for _, tc := range []struct{ field, value string }{
		{"Device-Profile", "desktop-principal/v2"}, {"Device-Id", strings.Repeat("x", 129)}, {"Device-Id", "device/name"}, {"Terminal-Gateway-Id", "bad space"}, {"Desktop-Bind-Id", ""},
		{"Device-Auth-Version", "0"}, {"Device-Ownership-Revision", "-1"}, {"Device-Credential-Version", "03"}, {"Terminal-Tunnel-Generation", "18446744073709551616"}, {"Desktop-Connection-Epoch", "1.0"},
		{"Device-Public-Key-Sha256", strings.ToUpper(visualDeviceTestDigest)}, {"Device-Public-Key-Sha256", strings.Repeat("g", 64)}, {"Device-Public-Key-Sha256", strings.Repeat("0", 63)},
		{"Authorization-Expires-At-Ms", "0"}, {"Device-Observed-At-Ms", "01801540800000"}, {"Device-Valid-Until-Ms", "9223372036854775808"},
		{"Answer-User-Id", "another_owner"}, {"Version", dto.TeamVisualGatewayVersion},
	} {
		cases = append(cases, struct {
			name, field, value string
			resign             bool
		}{"grammar " + tc.field + "=" + tc.value, tc.field, tc.value, true})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := visualDeviceTestRequest(body, stamp, 1)
			r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+tc.field, tc.value)
			if tc.resign {
				visualDeviceTestSign(r, body)
			}
			_, err := s.VerifyDevice(t.Context(), owner, r, body)
			visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
		})
	}
	for _, kind := range []string{"missing", "duplicate", "alias", "extension"} {
		t.Run(kind, func(t *testing.T) {
			r := visualDeviceTestRequest(body, stamp, 1)
			name := dto.TeamVisualGatewayHeaderPrefix + "Device-Id"
			switch kind {
			case "missing":
				r.Header.Del(name)
			case "duplicate":
				r.Header.Add(name, "device_fixture_1")
			case "alias":
				r.Header[strings.ToLower(name)] = []string{"device_fixture_1"}
			case "extension":
				r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Approved", "true")
			}
			_, err := s.VerifyDevice(t.Context(), owner, r, body)
			visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
		})
	}
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamVisualGatewayNonce{}).Count(&count).Error)
	require.Zero(t, count)
	r := visualDeviceTestRequest(body, stamp, 1)
	// Keep canonical uint64 precision instead of silently rounding through JSON.
	r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+"Device-Auth-Version", "18446744073709551615")
	visualDeviceTestSign(r, body)
	source, err := s.VerifyDevice(t.Context(), owner, r, body)
	require.NoError(t, err)
	require.Equal(t, "18446744073709551615", source.Device.AuthVersion)
}

func TestTeamVisualGatewayDeviceClockBoundariesAndSQLDelay(t *testing.T) {
	visualGatewayTestConfig(t)
	const stamp int64 = 1801540800
	body := []byte(`{"event":"fixture"}`)
	owner := TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}
	for _, tc := range []struct {
		name                                  string
		nowMS, observedMS, validMS, expiresMS int64
		valid                                 bool
	}{
		{"past observation boundary", 0, -60000, 30000, 300000, true},
		{"future observation boundary", 0, 60000, 90000, 300000, true},
		{"stale observation", 0, -60001, 30000, 300000, false},
		{"future observation", 0, 60001, 90000, 300000, false},
		{"signature floor rejects future millisecond", 500, 60500, 90000, 300000, false},
		{"actual clock rejects past millisecond", 500, -60000, 30000, 300000, false},
		{"actual fractional expiry", 500, 0, 500, 300000, false},
		{"valid equals observed", 0, 1000, 1000, 300000, false},
		{"authorization before valid", 0, 0, 30000, 29999, false},
		{"authorization equals valid", 0, 0, 30000, 30000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := TeamVisualGatewayVerifier{DB: visualGatewayTestDB(t, ":memory:"), Now: func() time.Time { return time.UnixMilli(stamp*1000 + tc.nowMS) }}
			r := visualDeviceTestRequest(body, stamp, 1)
			for field, offset := range map[string]int64{"Device-Observed-At-Ms": tc.observedMS, "Device-Valid-Until-Ms": tc.validMS, "Authorization-Expires-At-Ms": tc.expiresMS} {
				r.Header.Set(dto.TeamVisualGatewayHeaderPrefix+field, strconv.FormatInt(stamp*1000+offset, 10))
			}
			visualDeviceTestSign(r, body)
			_, err := s.VerifyDevice(t.Context(), owner, r, body)
			if tc.valid {
				require.NoError(t, err)
			} else {
				visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
			}
		})
	}
	t.Run("expiry while SQL consumes nonce", func(t *testing.T) {
		calls := 0
		s := TeamVisualGatewayVerifier{DB: visualGatewayTestDB(t, ":memory:"), Now: func() time.Time {
			calls++
			if calls > 1 {
				return time.Unix(stamp+30, 0)
			}
			return time.Unix(stamp, 0)
		}}
		source, err := s.VerifyDevice(t.Context(), owner, visualDeviceTestRequest(body, stamp, 1), body)
		require.Nil(t, source)
		visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
		var count int64
		require.NoError(t, s.DB.Model(&model.TeamVisualGatewayNonce{}).Count(&count).Error)
		require.Equal(t, int64(1), count, "expired after SQL still consumes nonce; fresh source required")
	})
}

func TestTeamVisualGatewayDeviceCrossVersionDurableReplayAndNoDowngrade(t *testing.T) {
	visualGatewayTestConfig(t)
	const stamp int64 = 1801540800
	body := []byte(`{"event":"fixture"}`)
	owner := TeamOwner{UserID: 17, AnswerUserID: "answer_fixture_1"}
	path := filepath.Join(t.TempDir(), "cross-version.db")
	a := TeamVisualGatewayVerifier{DB: visualGatewayTestDB(t, path), Now: func() time.Time { return time.Unix(stamp, 0) }}
	b := TeamVisualGatewayVerifier{DB: visualGatewayTestDB(t, path), Now: a.Now}
	_, err := a.VerifyDevice(t.Context(), owner, visualGatewayTestRequest(body, stamp, 1), body)
	visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
	_, err = b.Verify(t.Context(), owner, visualDeviceTestRequest(body, stamp, 1), body)
	visualGatewayTestError(t, err, "team_visual_gateway_required", 401, false)
	_, err = a.VerifyDevice(t.Context(), owner, visualDeviceTestRequest(body, stamp, 1), body)
	require.NoError(t, err)
	_, err = b.Verify(t.Context(), owner, visualGatewayTestRequest(body, stamp, 1), body)
	visualGatewayTestError(t, err, "team_visual_gateway_replayed", 409, false)
	_, err = b.VerifyDevice(t.Context(), owner, visualDeviceTestRequest(body, stamp, 1), body)
	visualGatewayTestError(t, err, "team_visual_gateway_replayed", 409, false)
	_, err = b.Verify(t.Context(), owner, visualGatewayTestRequest(body, stamp, 2), body)
	require.NoError(t, err)
	_, err = a.VerifyDevice(t.Context(), owner, visualDeviceTestRequest(body, stamp, 2), body)
	visualGatewayTestError(t, err, "team_visual_gateway_replayed", 409, false)
	_, err = (TeamVisualGatewayVerifier{Now: a.Now}).VerifyDevice(t.Context(), owner, visualDeviceTestRequest(body, stamp, 3), body)
	visualGatewayTestError(t, err, "team_storage_unavailable", 503, true)
}
