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

type teamCommandGatewayCredential struct {
	keyID string
	key   []byte
}

// TeamCommandGatewayVerifier only proves gateway provenance for an exact POST.
// The opt-in route gate supplies the independent method/registered-path check.
type TeamCommandGatewayVerifier struct {
	DB  *gorm.DB
	Now func() time.Time
}

func teamCommandGatewayRequired() error {
	return teamProtocolError("team_command_gateway_required", http.StatusUnauthorized, "authenticated command gateway source is required")
}

func loadTeamCommandGatewayCredential() (*teamCommandGatewayCredential, error) {
	const prefix = "TEAM_COMMAND_GATEWAY_"
	keyID := os.Getenv(prefix + "KEY_ID")
	rawEncoded := os.Getenv(prefix + "HMAC_KEY_BASE64")
	file := os.Getenv(prefix + "HMAC_KEY_FILE")
	unavailable := func() (*teamCommandGatewayCredential, error) {
		return nil, teamProtocolError("team_command_gateway_unavailable", http.StatusServiceUnavailable, "command gateway authentication is unavailable")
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
	return &teamCommandGatewayCredential{keyID: keyID, key: key}, nil
}

func teamCommandGatewayHeader(headers http.Header, suffix string) (string, error) {
	name := dto.TeamCommandGatewayHeaderPrefix + suffix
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
		return "", teamCommandGatewayRequired()
	}
	for _, c := range found[0] {
		if c < 0x20 || c == 0x7f {
			return "", teamCommandGatewayRequired()
		}
	}
	return found[0], nil
}

func teamCommandGatewayTranscript(request *http.Request, body []byte, fields map[string]string) (string, error) {
	if request == nil || request.URL == nil || request.Method != http.MethodPost || request.URL.RawQuery != "" || request.URL.ForceQuery || request.URL.Opaque != "" || request.URL.User != nil || request.URL.Fragment != "" || request.URL.RawFragment != "" {
		return "", teamCommandGatewayRequired()
	}
	escaped := request.URL.EscapedPath()
	if request.URL.RawPath != "" && request.URL.RawPath != escaped {
		return "", teamCommandGatewayRequired()
	}
	if escaped == "" || len(escaped) > 2048 || escaped[0] != '/' || strings.Contains(escaped, "\\") || strings.Contains(escaped, "//") {
		return "", teamCommandGatewayRequired()
	}
	lower := strings.ToLower(escaped)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return "", teamCommandGatewayRequired()
	}
	decoded, err := url.PathUnescape(escaped)
	if err != nil || !utf8.ValidString(decoded) || !strings.HasPrefix(decoded, "/api/team/") {
		return "", teamCommandGatewayRequired()
	}
	for _, c := range decoded {
		if c < 0x20 || c == 0x7f {
			return "", teamCommandGatewayRequired()
		}
	}
	for _, part := range strings.Split(decoded, "/") {
		if part == "." || part == ".." {
			return "", teamCommandGatewayRequired()
		}
	}
	lines := []string{dto.TeamCommandGatewayVersion, request.Method, escaped, request.URL.RawQuery, TeamBytesDigest(body), fields["Key-Id"], fields["Answer-User-Id"], fields["Session-Id"], fields["Connection-Id"], fields["Frame-Request-Id"], fields["Frame-Method"], fields["Frame-Sequence"], fields["Timestamp"], fields["Nonce"]}
	for _, name := range teamVisualGatewayDeviceHeaders {
		lines = append(lines, fields[name])
	}
	return strings.Join(lines, "\n"), nil
}

func (s TeamCommandGatewayVerifier) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s TeamCommandGatewayVerifier) Verify(ctx context.Context, owner TeamOwner, request *http.Request, body []byte) (*dto.TeamCommandGatewaySource, error) {
	credential, err := loadTeamCommandGatewayCredential()
	if err != nil {
		return nil, err
	}
	defer clear(credential.key)
	if owner.UserID <= 0 || !teamVisualGatewayIdentifier(owner.AnswerUserID, 1, 128, false) || request == nil {
		return nil, teamCommandGatewayRequired()
	}
	if len(body) == 0 {
		return nil, teamCommandGatewayRequired()
	}
	if len(body) > dto.TeamCommandGatewayBodyLimit {
		return nil, teamProtocolError("team_command_gateway_body_too_large", 413, "command gateway request exceeds the byte budget")
	}
	fields := make(map[string]string, 24)
	names := []string{"Version", "Key-Id", "Answer-User-Id", "Session-Id", "Connection-Id", "Frame-Request-Id", "Frame-Method", "Frame-Sequence", "Timestamp", "Nonce", "Signature"}
	names = append(names, teamVisualGatewayDeviceHeaders[:]...)
	for _, name := range names {
		value, err := teamCommandGatewayHeader(request.Header, name)
		if err != nil {
			return nil, err
		}
		fields[name] = value
	}
	for name := range request.Header {
		if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(dto.TeamCommandGatewayHeaderPrefix)) {
			continue
		}
		known := false
		for suffix := range fields {
			if strings.EqualFold(name, dto.TeamCommandGatewayHeaderPrefix+suffix) {
				known = true
				break
			}
		}
		if !known {
			return nil, teamCommandGatewayRequired()
		}
	}
	if fields["Version"] != dto.TeamCommandGatewayVersion || fields["Key-Id"] != credential.keyID || fields["Answer-User-Id"] != owner.AnswerUserID || fields["Frame-Method"] != "82" {
		return nil, teamCommandGatewayRequired()
	}
	for _, name := range []string{"Session-Id", "Connection-Id", "Frame-Request-Id"} {
		if !teamVisualGatewayIdentifier(fields[name], 8, 128, false) {
			return nil, teamCommandGatewayRequired()
		}
	}
	sequence, err := strconv.ParseUint(fields["Frame-Sequence"], 10, 64)
	if err != nil || sequence == 0 || strconv.FormatUint(sequence, 10) != fields["Frame-Sequence"] {
		return nil, teamCommandGatewayRequired()
	}
	now := s.now()
	timestamp, err := strconv.ParseInt(fields["Timestamp"], 10, 64)
	if err != nil || strconv.FormatInt(timestamp, 10) != fields["Timestamp"] || time.Unix(timestamp, 0).Sub(now).Abs() > 60*time.Second {
		return nil, teamCommandGatewayRequired()
	}
	device, err := teamVisualGatewayParseDevice(fields, timestamp, now)
	if err != nil {
		return nil, teamCommandGatewayRequired()
	}
	nonce, err := base64.RawURLEncoding.DecodeString(fields["Nonce"])
	if err != nil || len(nonce) != 18 || base64.RawURLEncoding.EncodeToString(nonce) != fields["Nonce"] {
		return nil, teamCommandGatewayRequired()
	}
	signature, err := base64.RawURLEncoding.DecodeString(fields["Signature"])
	if err != nil || len(signature) != sha256.Size || base64.RawURLEncoding.EncodeToString(signature) != fields["Signature"] {
		return nil, teamCommandGatewayRequired()
	}
	transcript, err := teamCommandGatewayTranscript(request, body, fields)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, credential.key)
	_, _ = mac.Write([]byte(transcript))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return nil, teamCommandGatewayRequired()
	}
	replayHash := sha256.Sum256([]byte(dto.TeamCommandGatewayVersion + "\x00" + credential.keyID + "\x00" + fields["Nonce"]))
	consumed, err := model.ConsumeTeamVisualGatewayNonce(ctx, s.DB, hex.EncodeToString(replayHash[:]), now)
	if err != nil {
		return nil, &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: 503, Retryable: true}
	}
	if !consumed {
		return nil, teamProtocolError("team_command_gateway_replayed", 409, "command gateway request has already been received")
	}
	// SQL may wait. Do not return a device fact that expired while consuming
	// the nonce; a fresh gateway observation/nonce is required to retry.
	now = s.now()
	if time.Unix(timestamp, 0).Sub(now).Abs() > 60*time.Second || !teamVisualGatewayDeviceFresh(device, timestamp, now) {
		return nil, teamCommandGatewayRequired()
	}
	return &dto.TeamCommandGatewaySource{Gateway: dto.TeamVisualGatewaySource{Version: dto.TeamCommandGatewayVersion, KeyID: credential.keyID, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, BridgeSessionID: fields["Session-Id"], BridgeConnectionID: fields["Connection-Id"], FrameRequestID: fields["Frame-Request-Id"], FrameMethod: 82, FrameSequence: sequence, BodySHA256: TeamBytesDigest(body), VerifiedAt: now.Unix()}, Device: device}, nil
}

// The context key and source type are separate from every visual gateway slot.
type teamCommandGatewaySourceContextKey struct{}

// WithTeamCommandGatewaySource is for trusted server code after verification.
// It does not decode, convert or inherit any client or visual authorization.
func WithTeamCommandGatewaySource(ctx context.Context, source dto.TeamCommandGatewaySource) context.Context {
	return context.WithValue(ctx, teamCommandGatewaySourceContextKey{}, source)
}

func GetTeamCommandGatewaySource(ctx context.Context) (dto.TeamCommandGatewaySource, bool) {
	source, ok := ctx.Value(teamCommandGatewaySourceContextKey{}).(dto.TeamCommandGatewaySource)
	return source, ok
}
