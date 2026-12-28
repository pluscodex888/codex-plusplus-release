package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type teamVisualGatewayCredential struct {
	keyID string
	key   []byte
}

// TeamVisualGatewayVerifier only proves gateway provenance for an exact POST.
// The opt-in route gate supplies the independent method/registered-path check.
type TeamVisualGatewayVerifier struct {
	DB  *gorm.DB
	Now func() time.Time
}

func teamVisualGatewayRequired() error {
	return teamProtocolError("team_visual_gateway_required", http.StatusUnauthorized, "authenticated visual gateway source is required")
}

func loadTeamVisualGatewayCredential() (*teamVisualGatewayCredential, error) {
	const prefix = "TEAM_VISUAL_GATEWAY_"
	keyID := os.Getenv(prefix + "KEY_ID")
	rawEncoded := os.Getenv(prefix + "HMAC_KEY_BASE64")
	file := os.Getenv(prefix + "HMAC_KEY_FILE")
	unavailable := func() (*teamVisualGatewayCredential, error) {
		return nil, teamProtocolError("team_visual_gateway_unavailable", http.StatusServiceUnavailable, "visual gateway authentication is unavailable")
	}
	if !teamVisualGatewayIdentifier(keyID, 1, 64, true) || (rawEncoded == "") == (file == "") || len(rawEncoded) > 4096 {
		return unavailable()
	}
	encoded := strings.TrimSpace(rawEncoded)
	if file != "" {
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			return unavailable()
		}
		reader, err := os.Open(file)
		if err != nil {
			return unavailable()
		}
		opened, statErr := reader.Stat()
		if statErr != nil || !opened.Mode().IsRegular() || opened.Size() > 4096 || !os.SameFile(info, opened) {
			_ = reader.Close()
			return unavailable()
		}
		data, readErr := io.ReadAll(io.LimitReader(reader, 4097))
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || len(data) > 4096 {
			clear(data)
			return unavailable()
		}
		encoded = strings.TrimSpace(string(data))
		clear(data)
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 || base64.StdEncoding.EncodeToString(key) != encoded {
		clear(key)
		return unavailable()
	}
	return &teamVisualGatewayCredential{keyID: keyID, key: key}, nil
}

func teamVisualGatewayIdentifier(value string, min, max int, keyID bool) bool {
	if len(value) < min || len(value) > max {
		return false
	}
	for _, c := range value {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			continue
		}
		if !keyID && (c == '.' || c == ':') {
			continue
		}
		return false
	}
	return true
}

func teamVisualGatewayHeader(headers http.Header, suffix string) (string, error) {
	name := dto.TeamVisualGatewayHeaderPrefix + suffix
	var found []string
	matches := 0
	// Header.Get/Values alone can miss noncanonical casing aliases in an
	// in-process request. HTTP on the wire canonicalizes them to a duplicate.
	for key, values := range headers {
		if strings.EqualFold(key, name) {
			matches++
			found = append(found, values...)
		}
	}
	if matches != 1 || len(found) != 1 || found[0] == "" || strings.TrimSpace(found[0]) != found[0] || strings.Contains(found[0], ",") {
		return "", teamVisualGatewayRequired()
	}
	for _, c := range found[0] {
		if c < 0x20 || c == 0x7f {
			return "", teamVisualGatewayRequired()
		}
	}
	return found[0], nil
}

func teamVisualGatewayTranscript(request *http.Request, body []byte, fields map[string]string) (string, error) {
	return teamVisualGatewayVersionedTranscript(request, body, fields, dto.TeamVisualGatewayVersion)
}

func teamVisualGatewayVersionedTranscript(request *http.Request, body []byte, fields map[string]string, version string) (string, error) {
	if version != dto.TeamVisualGatewayVersion && version != dto.TeamVisualGatewayDeviceVersion {
		return "", teamVisualGatewayRequired()
	}
	if request == nil || request.URL == nil || request.Method != http.MethodPost || request.URL.RawQuery != "" || request.URL.ForceQuery || request.URL.Opaque != "" || request.URL.User != nil || request.URL.Fragment != "" || request.URL.RawFragment != "" {
		return "", teamVisualGatewayRequired()
	}
	escaped := request.URL.EscapedPath()
	if request.URL.RawPath != "" && request.URL.RawPath != escaped {
		return "", teamVisualGatewayRequired()
	}
	if escaped == "" || len(escaped) > 2048 || escaped[0] != '/' || strings.Contains(escaped, "\\") || strings.Contains(escaped, "//") {
		return "", teamVisualGatewayRequired()
	}
	lower := strings.ToLower(escaped)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return "", teamVisualGatewayRequired()
	}
	decoded, err := url.PathUnescape(escaped)
	if err != nil || !utf8.ValidString(decoded) || !strings.HasPrefix(decoded, "/api/team/") {
		return "", teamVisualGatewayRequired()
	}
	for _, c := range decoded {
		if c < 0x20 || c == 0x7f {
			return "", teamVisualGatewayRequired()
		}
	}
	for _, part := range strings.Split(decoded, "/") {
		if part == "." || part == ".." {
			return "", teamVisualGatewayRequired()
		}
	}
	lines := []string{version, request.Method, escaped, request.URL.RawQuery, TeamBytesDigest(body), fields["Key-Id"], fields["Answer-User-Id"], fields["Session-Id"], fields["Connection-Id"], fields["Frame-Request-Id"], fields["Frame-Method"], fields["Frame-Sequence"], fields["Timestamp"], fields["Nonce"]}
	if version == dto.TeamVisualGatewayDeviceVersion {
		for _, name := range teamVisualGatewayDeviceHeaders {
			lines = append(lines, fields[name])
		}
	}
	return strings.Join(lines, "\n"), nil
}

func (s TeamVisualGatewayVerifier) Verify(ctx context.Context, owner TeamOwner, request *http.Request, body []byte) (*dto.TeamVisualGatewaySource, error) {
	verified, err := s.verifyVersion(ctx, owner, request, body, dto.TeamVisualGatewayVersion)
	if err != nil {
		return nil, err
	}
	return &verified.Gateway, nil
}

// VerifyDevice is an explicit server-selected v2 gate. It never accepts or
// downgrades to v1 and never treats a service signature as a human approval.
func (s TeamVisualGatewayVerifier) VerifyDevice(ctx context.Context, owner TeamOwner, request *http.Request, body []byte) (*dto.TeamVisualGatewayDeviceSource, error) {
	return s.verifyVersion(ctx, owner, request, body, dto.TeamVisualGatewayDeviceVersion)
}

func (s TeamVisualGatewayVerifier) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s TeamVisualGatewayVerifier) verifyVersion(ctx context.Context, owner TeamOwner, request *http.Request, body []byte, version string) (*dto.TeamVisualGatewayDeviceSource, error) {
	credential, err := loadTeamVisualGatewayCredential()
	if err != nil {
		return nil, err
	}
	defer clear(credential.key)
	if owner.UserID <= 0 || !teamVisualGatewayIdentifier(owner.AnswerUserID, 1, 128, false) || request == nil {
		return nil, teamVisualGatewayRequired()
	}
	if len(body) == 0 {
		return nil, teamVisualGatewayRequired()
	}
	if len(body) > dto.TeamVisualGatewayBodyLimit {
		return nil, teamProtocolError("team_visual_gateway_body_too_large", 413, "visual gateway request exceeds the byte budget")
	}
	fields := make(map[string]string, 11)
	names := []string{"Version", "Key-Id", "Answer-User-Id", "Session-Id", "Connection-Id", "Frame-Request-Id", "Frame-Method", "Frame-Sequence", "Timestamp", "Nonce", "Signature"}
	if version == dto.TeamVisualGatewayDeviceVersion {
		names = append(names, teamVisualGatewayDeviceHeaders[:]...)
	}
	for _, name := range names {
		value, err := teamVisualGatewayHeader(request.Header, name)
		if err != nil {
			return nil, err
		}
		fields[name] = value
	}
	for name := range request.Header {
		if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(dto.TeamVisualGatewayHeaderPrefix)) {
			continue
		}
		known := false
		for suffix := range fields {
			if strings.EqualFold(name, dto.TeamVisualGatewayHeaderPrefix+suffix) {
				known = true
				break
			}
		}
		if !known {
			return nil, teamVisualGatewayRequired()
		}
	}
	if fields["Version"] != version || fields["Key-Id"] != credential.keyID || fields["Answer-User-Id"] != owner.AnswerUserID || fields["Frame-Method"] != "82" {
		return nil, teamVisualGatewayRequired()
	}
	for _, name := range []string{"Session-Id", "Connection-Id", "Frame-Request-Id"} {
		if !teamVisualGatewayIdentifier(fields[name], 8, 128, false) {
			return nil, teamVisualGatewayRequired()
		}
	}
	sequence, err := strconv.ParseUint(fields["Frame-Sequence"], 10, 64)
	if err != nil || sequence == 0 || strconv.FormatUint(sequence, 10) != fields["Frame-Sequence"] {
		return nil, teamVisualGatewayRequired()
	}
	now := s.now()
	timestamp, err := strconv.ParseInt(fields["Timestamp"], 10, 64)
	if err != nil || strconv.FormatInt(timestamp, 10) != fields["Timestamp"] || time.Unix(timestamp, 0).Sub(now).Abs() > 60*time.Second {
		return nil, teamVisualGatewayRequired()
	}
	var device dto.TeamVisualGatewayDeviceBinding
	if version == dto.TeamVisualGatewayDeviceVersion {
		device, err = teamVisualGatewayParseDevice(fields, timestamp, now)
		if err != nil {
			return nil, err
		}
	}
	nonce, err := base64.RawURLEncoding.DecodeString(fields["Nonce"])
	if err != nil || len(nonce) != 18 || base64.RawURLEncoding.EncodeToString(nonce) != fields["Nonce"] {
		return nil, teamVisualGatewayRequired()
	}
	signature, err := base64.RawURLEncoding.DecodeString(fields["Signature"])
	if err != nil || len(signature) != sha256.Size || base64.RawURLEncoding.EncodeToString(signature) != fields["Signature"] {
		return nil, teamVisualGatewayRequired()
	}
	transcript, err := teamVisualGatewayVersionedTranscript(request, body, fields, version)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, credential.key)
	_, _ = mac.Write([]byte(transcript))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return nil, teamVisualGatewayRequired()
	}
	replayHash := sha256.Sum256([]byte(dto.TeamVisualGatewayVersion + "\x00" + credential.keyID + "\x00" + fields["Nonce"]))
	consumed, err := model.ConsumeTeamVisualGatewayNonce(ctx, s.DB, hex.EncodeToString(replayHash[:]), now)
	if err != nil {
		return nil, &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: 503, Retryable: true}
	}
	if !consumed {
		return nil, teamProtocolError("team_visual_gateway_replayed", 409, "visual gateway request has already been received")
	}
	if version == dto.TeamVisualGatewayDeviceVersion {
		// SQL may wait. Do not return a device fact that expired while consuming
		// the nonce; a fresh gateway observation/nonce is required to retry.
		now = s.now()
		if time.Unix(timestamp, 0).Sub(now).Abs() > 60*time.Second || !teamVisualGatewayDeviceFresh(device, timestamp, now) {
			return nil, teamVisualGatewayRequired()
		}
	}
	return &dto.TeamVisualGatewayDeviceSource{Gateway: dto.TeamVisualGatewaySource{Version: version, KeyID: credential.keyID, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, BridgeSessionID: fields["Session-Id"], BridgeConnectionID: fields["Connection-Id"], FrameRequestID: fields["Frame-Request-Id"], FrameMethod: 82, FrameSequence: sequence, BodySHA256: TeamBytesDigest(body), VerifiedAt: now.Unix()}, Device: device}, nil
}
