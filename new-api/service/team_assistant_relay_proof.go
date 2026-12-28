package service

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"gorm.io/gorm"
)

const TeamAssistantRelayProofMetadataKey = "aiopentool_assistant_relay_proof"
const TeamAssistantRelayProofVersion = "team-assistant-relay-proof-v1"
const TeamAssistantRelayAuthorityDefaultPath = "/data/team-assistant-relay-authorities.json"

type TeamAssistantRelayOwner struct {
	UserID       int
	TokenID      int
	AnswerUserID string
}

type TeamAssistantRelayProofClaims struct {
	Version      string `json:"version"`
	KeyID        string `json:"key_id"`
	UserID       int    `json:"user_id"`
	TokenID      int    `json:"token_id"`
	AnswerUserID string `json:"answer_user_id"`
	SessionID    string `json:"session_id"`
	RunID        string `json:"run_id"`
	TeamRunID    string `json:"team_run_id"`
	StepID       string `json:"step_id"`
	Model        string `json:"model"`
	Reasoning    string `json:"reasoning"`
	Method       string `json:"method"`
	Path         string `json:"path"`
	BodySHA256   string `json:"body_sha256"`
	IssuedAt     int64  `json:"issued_at"`
	ExpiresAt    int64  `json:"expires_at"`
	Nonce        string `json:"nonce"`
}

// Registration grants only one maintenance producer's official-model route.
// It is not a team grant, Bridge connection attestation or token permission.
type TeamAssistantRelayAuthority struct {
	KeyID        string `json:"key_id"`
	PublicKey    string `json:"public_key"`
	UserID       int    `json:"user_id"`
	TokenID      int    `json:"token_id"`
	AnswerUserID string `json:"answer_user_id"`
	SessionID    string `json:"session_id"`
	RunID        string `json:"run_id"`
	NotBefore    int64  `json:"not_before"`
	ExpiresAt    int64  `json:"expires_at"`
}

type TeamAssistantRelayAuthorities struct {
	Schema      int                           `json:"schema"`
	Authorities []TeamAssistantRelayAuthority `json:"authorities"`
}

// Source omits signatures and tokens. Its private verified bit cannot be
// constructed by another package from request metadata.
type TeamAssistantRelayProofSource struct {
	KeyID, SessionID, RunID, TeamRunID, StepID, Model string
	UserID, TokenID                                   int
	AnswerUserID, BodySHA256, NonceSHA256             string
	VerifiedAt, ExpiresAt                             int64
	verified                                          bool
}

type TeamAssistantRelayProofVerifier struct {
	DB            *gorm.DB
	Now           func() time.Time
	AuthorityPath string
}

func assistantRelayProofError(code string, status int) error {
	return teamProtocolError("team_assistant_relay_proof_"+code, status, "assistant relay authorization "+code)
}

func assistantRelayProofField(raw []byte) (gjson.Result, int) {
	var proof gjson.Result
	count := 0
	gjson.ParseBytes(raw).ForEach(func(key, value gjson.Result) bool {
		if key.String() == "metadata" && value.IsObject() {
			value.ForEach(func(k, v gjson.Result) bool {
				if k.String() == TeamAssistantRelayProofMetadataKey {
					proof, count = v, count+1
				}
				return true
			})
		}
		return true
	})
	return proof, count
}

func TeamAssistantRelayProofPresent(raw []byte) bool {
	_, count := assistantRelayProofField(raw)
	return count > 0
}

// Template replaces exactly the proof JSON string token with two bytes, "".
// Every other byte, including numbers, whitespace and escaped text, is signed.
func TeamAssistantRelayProofTemplate(raw []byte) ([]byte, error) {
	proof, count := assistantRelayProofField(raw)
	if len(raw) > 2<<20 || count != 1 || proof.Type != gjson.String || !utf8.Valid(raw) ||
		!gjson.ParseBytes(raw).IsObject() || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil ||
		proof.Index < 0 || proof.Index+len(proof.Raw) > len(raw) ||
		string(raw[proof.Index:proof.Index+len(proof.Raw)]) != proof.Raw {
		return nil, assistantRelayProofError("invalid", http.StatusForbidden)
	}
	template := make([]byte, 0, len(raw)-len(proof.Raw)+2)
	template = append(template, raw[:proof.Index]...)
	template = append(template, '"', '"')
	template = append(template, raw[proof.Index+len(proof.Raw):]...)
	return template, nil
}

func TeamAssistantRelayProofSigningMessage(payload []byte) []byte {
	message := make([]byte, 0, len(TeamAssistantRelayProofVersion)+1+len(payload))
	message = append(message, TeamAssistantRelayProofVersion...)
	message = append(message, '\n')
	return append(message, payload...)
}

// Even errors return a proof-free body. Ambiguous/malformed controls discard
// the whole body rather than leaving a second hidden proof in body caches.
func StripTeamAssistantRelayProof(raw []byte) ([]byte, bool, error) {
	if !TeamAssistantRelayProofPresent(raw) {
		return raw, false, nil
	}
	if _, err := TeamAssistantRelayProofTemplate(raw); err != nil {
		return []byte("{}"), true, err
	}
	cleaned, err := sjson.DeleteBytes(raw, "metadata."+TeamAssistantRelayProofMetadataKey)
	if err == nil && len(gjson.GetBytes(cleaned, "metadata").Map()) == 0 {
		cleaned, err = sjson.DeleteBytes(cleaned, "metadata")
	}
	if err != nil || TeamAssistantRelayProofPresent(cleaned) {
		return []byte("{}"), true, assistantRelayProofError("invalid", http.StatusForbidden)
	}
	return cleaned, true, nil
}

func (v TeamAssistantRelayProofVerifier) now() time.Time {
	if v.Now != nil {
		return v.Now().UTC()
	}
	return time.Now().UTC()
}

func (v TeamAssistantRelayProofVerifier) authorities() (*TeamAssistantRelayAuthorities, error) {
	path := v.AuthorityPath
	if path == "" {
		path = os.Getenv("TEAM_ASSISTANT_RELAY_AUTHORITY_FILE")
	}
	if path == "" {
		path = TeamAssistantRelayAuthorityDefaultPath
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, assistantRelayProofError("unavailable", http.StatusServiceUnavailable)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<10 {
		return nil, assistantRelayProofError("unavailable", http.StatusServiceUnavailable)
	}
	raw, err := io.ReadAll(io.LimitReader(file, (32<<10)+1))
	var registry TeamAssistantRelayAuthorities
	if err != nil || len(raw) > 32<<10 || !utf8.Valid(raw) || common.DecodeJsonStrict(raw, &registry) != nil ||
		registry.Schema != 1 || len(registry.Authorities) == 0 || len(registry.Authorities) > 8 {
		return nil, assistantRelayProofError("unavailable", http.StatusServiceUnavailable)
	}
	seen := make(map[string]bool, len(registry.Authorities))
	for _, a := range registry.Authorities {
		key, decodeErr := base64.RawURLEncoding.DecodeString(a.PublicKey)
		if !teamVisualGatewayIdentifier(a.KeyID, 1, 64, true) || seen[a.KeyID] || decodeErr != nil || len(key) != ed25519.PublicKeySize ||
			base64.RawURLEncoding.EncodeToString(key) != a.PublicKey || a.UserID <= 0 || a.TokenID <= 0 ||
			!teamVisualGatewayIdentifier(a.AnswerUserID, 1, 128, false) || !teamVisualGatewayIdentifier(a.SessionID, 8, 128, false) ||
			!teamVisualGatewayIdentifier(a.RunID, 1, 128, false) || a.NotBefore <= 0 || a.ExpiresAt <= a.NotBefore || a.ExpiresAt-a.NotBefore > 1800 {
			return nil, assistantRelayProofError("unavailable", http.StatusServiceUnavailable)
		}
		seen[a.KeyID] = true
	}
	return &registry, nil
}

func assistantRelayProofTimeValid(c TeamAssistantRelayProofClaims, a TeamAssistantRelayAuthority, now int64) bool {
	return c.IssuedAt >= now-60 && c.IssuedAt <= now+5 && c.ExpiresAt > now &&
		c.ExpiresAt > c.IssuedAt && c.ExpiresAt <= c.IssuedAt+60 &&
		c.IssuedAt >= a.NotBefore && c.ExpiresAt <= a.ExpiresAt && now >= a.NotBefore && now < a.ExpiresAt
}

// Verify runs once after ordinary TokenAuth, before routing or body sanitation.
// It never grants roles, changes quota, retries a request or contacts providers.
func (v TeamAssistantRelayProofVerifier) Verify(ctx context.Context, owner TeamAssistantRelayOwner, request *http.Request, raw []byte) (cleaned []byte, source *TeamAssistantRelayProofSource, present bool, err error) {
	cleaned, present, err = StripTeamAssistantRelayProof(raw)
	if err != nil || !present {
		return
	}
	invalid := func() ([]byte, *TeamAssistantRelayProofSource, bool, error) {
		return cleaned, nil, true, assistantRelayProofError("invalid", http.StatusForbidden)
	}
	if ctx == nil || request == nil || request.URL == nil || request.Method != http.MethodPost || request.URL.Path != "/v1/responses" ||
		(request.URL.RawPath != "" && request.URL.RawPath != "/v1/responses") || request.URL.RawQuery != "" || request.URL.ForceQuery ||
		request.URL.Fragment != "" || request.URL.RawFragment != "" || request.URL.Opaque != "" || request.URL.User != nil ||
		owner.UserID <= 0 || owner.TokenID <= 0 || owner.AnswerUserID == "" {
		return invalid()
	}
	metadata := gjson.GetBytes(raw, "metadata")
	conflict := false
	metadata.ForEach(func(key, _ gjson.Result) bool {
		switch key.String() {
		case "aiopentool_provider_route", "aiopentool_team", "aiopentool_team_role", "grant_token":
			conflict = true
		}
		return true
	})
	modelName, reasoning := gjson.GetBytes(raw, "model"), gjson.GetBytes(raw, "reasoning.effort")
	if conflict || modelName.Type != gjson.String || modelName.String() != "glm-5.3-flash" || reasoning.Type != gjson.String || reasoning.String() != "high" {
		return invalid()
	}
	proof, _ := assistantRelayProofField(raw)
	envelope := proof.String()
	if len(envelope) > 8192 || strings.Count(envelope, ".") != 1 {
		return invalid()
	}
	parts := strings.SplitN(envelope, ".", 2)
	payload, payloadErr := base64.RawURLEncoding.DecodeString(parts[0])
	signature, signatureErr := base64.RawURLEncoding.DecodeString(parts[1])
	if payloadErr != nil || signatureErr != nil || len(payload) > 4096 || !utf8.Valid(payload) || len(signature) != ed25519.SignatureSize ||
		base64.RawURLEncoding.EncodeToString(payload) != parts[0] || base64.RawURLEncoding.EncodeToString(signature) != parts[1] {
		return invalid()
	}
	var claims TeamAssistantRelayProofClaims
	if common.DecodeJsonStrict(payload, &claims) != nil || claims.Version != TeamAssistantRelayProofVersion ||
		claims.UserID != owner.UserID || claims.TokenID != owner.TokenID || claims.AnswerUserID != owner.AnswerUserID ||
		claims.Model != "glm-5.3-flash" || claims.Reasoning != "high" || claims.Method != http.MethodPost || claims.Path != "/v1/responses" ||
		!teamVisualGatewayIdentifier(claims.TeamRunID, 1, 128, false) || !teamVisualGatewayIdentifier(claims.StepID, 1, 128, false) {
		return invalid()
	}
	nonce, decodeErr := base64.RawURLEncoding.DecodeString(claims.Nonce)
	if decodeErr != nil || len(nonce) != 18 || base64.RawURLEncoding.EncodeToString(nonce) != claims.Nonce {
		return invalid()
	}
	template, templateErr := TeamAssistantRelayProofTemplate(raw)
	if templateErr != nil || claims.BodySHA256 != TeamBytesDigest(template) {
		return invalid()
	}
	registry, loadErr := v.authorities()
	if loadErr != nil {
		return cleaned, nil, true, loadErr
	}
	var authority *TeamAssistantRelayAuthority
	for i := range registry.Authorities {
		a := &registry.Authorities[i]
		if a.KeyID == claims.KeyID {
			authority = a
			break
		}
	}
	if authority == nil || authority.UserID != owner.UserID || authority.TokenID != owner.TokenID || authority.AnswerUserID != owner.AnswerUserID ||
		authority.SessionID != claims.SessionID || authority.RunID != claims.RunID || !assistantRelayProofTimeValid(claims, *authority, v.now().Unix()) {
		return invalid()
	}
	key, _ := base64.RawURLEncoding.DecodeString(authority.PublicKey)
	if !ed25519.Verify(ed25519.PublicKey(key), TeamAssistantRelayProofSigningMessage(payload), signature) {
		return invalid()
	}
	now := v.now()
	replay := sha256.Sum256([]byte(TeamAssistantRelayProofVersion + "\x00" + claims.KeyID + "\x00" + claims.Nonce))
	consumed, consumeErr := model.ConsumeTeamVisualGatewayNonce(ctx, v.DB, hex.EncodeToString(replay[:]), now)
	if consumeErr != nil {
		return cleaned, nil, true, assistantRelayProofError("storage_unavailable", http.StatusServiceUnavailable)
	}
	if !consumed {
		return cleaned, nil, true, assistantRelayProofError("replayed", http.StatusConflict)
	}
	now = v.now()
	if !assistantRelayProofTimeValid(claims, *authority, now.Unix()) {
		return invalid()
	}
	return cleaned, &TeamAssistantRelayProofSource{KeyID: claims.KeyID, SessionID: claims.SessionID, RunID: claims.RunID, TeamRunID: claims.TeamRunID,
		StepID: claims.StepID, Model: claims.Model, UserID: owner.UserID, TokenID: owner.TokenID, AnswerUserID: owner.AnswerUserID,
		BodySHA256: claims.BodySHA256, NonceSHA256: TeamBytesDigest(nonce), VerifiedAt: now.Unix(), ExpiresAt: claims.ExpiresAt, verified: true}, true, nil
}

type teamAssistantRelayProofContextKey struct{}

func WithTeamAssistantRelayProof(ctx context.Context, source *TeamAssistantRelayProofSource) context.Context {
	if source == nil || !source.verified {
		return ctx
	}
	return context.WithValue(ctx, teamAssistantRelayProofContextKey{}, *source)
}

func TeamAssistantRelayProofAllowsOfficial(ctx context.Context, modelName string) bool {
	if ctx == nil || modelName != "glm-5.3-flash" {
		return false
	}
	source, ok := ctx.Value(teamAssistantRelayProofContextKey{}).(TeamAssistantRelayProofSource)
	return ok && source.verified && source.Model == modelName
}
