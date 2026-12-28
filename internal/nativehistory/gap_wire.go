package nativehistory

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/errorregression"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const GapField = "_codexpp_native_gap"
const GapMetadataKey = "__verified_native_history_gap"
const GapDomain = "aiopentool/native-history/gap/v1\x00"

// Distinct from completed portable history: these claims authorize only exact
// archived omissions and do not attest completion, plaintext or tool execution.
type GapClaims struct {
	Version              int    `json:"version"`
	KeyID                string `json:"key_id"`
	Provenance           string `json:"provenance"`
	ArchiveID            string `json:"archive_id"`
	OwnerID              string `json:"owner_id"`
	SessionID            string `json:"session_id"`
	Branch               string `json:"branch"`
	Epoch                int64  `json:"epoch"`
	SourceRevision       int64  `json:"source_revision"`
	SourceDigest         string `json:"source_digest"`
	OriginalInputDigest  string `json:"original_input_digest"`
	ProjectedInputDigest string `json:"projected_input_digest"`
	DecisionsDigest      string `json:"decisions_digest"`
	Method               string `json:"method"`
	Path                 string `json:"path"`
	IssuedAt             int64  `json:"issued_at"`
	ExpiresAt            int64  `json:"expires_at"`
	IdentityNonce        string `json:"identity_nonce"`
	RecoveredInputDigest string `json:"recovered_input_digest,omitempty"`
}

type GapEnvelope struct {
	Token          string             `json:"token"`
	Input          json.RawMessage    `json:"input"`
	Gaps           []NativeHistoryGap `json:"gaps"`
	RecoveredInput json.RawMessage    `json:"recovered_input,omitempty"`
}

type VerifiedGap struct {
	claims         GapClaims
	gaps           []NativeHistoryGap
	input          []byte
	recoveredInput []byte
	tokenDigest    string
	rejectionKey   []byte
}

func (*VerifiedGap) String() string     { return "[verified archived native gaps redacted]" }
func (v *VerifiedGap) GoString() string { return v.String() }
func (*VerifiedGap) MarshalJSON() ([]byte, error) {
	return []byte(`"[verified archived native gaps redacted]"`), nil
}

func HasGapField(body []byte) bool {
	found := !gjson.ValidBytes(body) && bytes.Contains(body, []byte(GapField))
	gjson.ParseBytes(body).ForEach(func(k, v gjson.Result) bool {
		if k.String() == GapField {
			found = true
		}
		return true
	})
	return found
}

func ExtractGap(body []byte) ([]byte, *GapEnvelope, error) {
	if !HasGapField(body) {
		return body, nil, nil
	}
	if validateGapJSON(body) != nil || !gjson.ParseBytes(body).IsObject() || HasField(body) {
		return nil, nil, ErrRejected
	}
	var envelope GapEnvelope
	if decodeGapJSON([]byte(gjson.GetBytes(body, GapField).Raw), &envelope) != nil || len(envelope.Token) > MaxTokenBytes || len(envelope.Input) > MaxInputBytes || len(envelope.RecoveredInput) > MaxInputBytes || len(envelope.Gaps) == 0 || len(envelope.Gaps) > 4096 {
		return nil, nil, ErrRejected
	}
	clean, err := sjson.DeleteBytes(body, GapField)
	if err != nil || HasGapField(clean) {
		return nil, nil, ErrRejected
	}
	return clean, &envelope, nil
}

func SignGap(claims GapClaims, key []byte) (string, error) {
	if len(key) < 32 || len(key) > 4096 {
		return "", ErrRejected
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(GapDomain + encoded))
	token := encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if len(token) > MaxTokenBytes {
		return "", ErrRejected
	}
	return token, nil
}

func VerifyGap(envelope *GapEnvelope, originalInput []byte, id Identity, keyID string, key []byte, now time.Time) (*VerifiedGap, error) {
	if envelope == nil || !id.Verified || len(envelope.Token) > MaxTokenBytes || len(envelope.Input) == 0 || len(envelope.Input) > MaxInputBytes || len(originalInput) == 0 || len(originalInput) > MaxInputBytes || len(envelope.Gaps) == 0 || len(envelope.Gaps) > 4096 || len(key) < 32 || len(key) > 4096 {
		return nil, ErrRejected
	}
	if validateGapJSON(originalInput) != nil || !gjson.ParseBytes(originalInput).IsArray() {
		return nil, ErrRejected
	}
	parts := strings.Split(envelope.Token, ".")
	if len(parts) != 2 {
		return nil, ErrRejected
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(parts[0])
	if err != nil {
		return nil, ErrRejected
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil {
		return nil, ErrRejected
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(GapDomain + parts[0]))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return nil, ErrRejected
	}
	var claims GapClaims
	if decodeGapJSON(raw, &claims) != nil {
		return nil, ErrRejected
	}
	canonical, _ := json.Marshal(claims)
	if !bytes.Equal(raw, canonical) {
		return nil, ErrRejected
	}
	owner, err := strconv.ParseInt(claims.OwnerID, 10, 64)
	if err != nil || owner <= 0 || strconv.FormatInt(owner, 10) != claims.OwnerID || claims.OwnerID != id.OwnerID || claims.SessionID != id.SessionID || claims.IdentityNonce != id.Nonce || claims.KeyID != keyID || claims.Provenance != "archived_native_gap" || claims.Epoch < 1 || claims.SourceRevision < 1 || !validText(claims.KeyID, 128) || !validText(claims.SessionID, 128) || !validText(claims.Branch, 128) || !validText(claims.IdentityNonce, 128) {
		return nil, ErrRejected
	}
	if !gapHex(claims.ArchiveID, 16) || claims.Method != http.MethodPost || claims.Method != id.Method || claims.Path != id.Path || !(allowedPath(claims.Path) || claims.Path == "/v1/server-assistant/responses") || claims.ExpiresAt <= now.Unix() || claims.IssuedAt > now.Unix()+5 || claims.ExpiresAt <= claims.IssuedAt || claims.ExpiresAt-claims.IssuedAt > 60 {
		return nil, ErrRejected
	}
	for _, d := range []string{claims.SourceDigest, claims.OriginalInputDigest, claims.ProjectedInputDigest, claims.DecisionsDigest} {
		if !gapHex(d, sha256.Size) {
			return nil, ErrRejected
		}
	}
	decisions, _ := json.Marshal(envelope.Gaps)
	if claims.OriginalInputDigest != Digest(originalInput) || claims.ProjectedInputDigest != Digest(envelope.Input) || claims.DecisionsDigest != Digest(decisions) {
		return nil, ErrRejected
	}
	// V2 carries an authenticated partial restoration, never a completed-history
	// claim for the missing pieces. V1 bytes/canonical claims remain unchanged.
	projectionInput := originalInput
	switch claims.Version {
	case 1:
		if claims.RecoveredInputDigest != "" || len(envelope.RecoveredInput) != 0 {
			return nil, ErrRejected
		}
	case 2:
		if len(envelope.RecoveredInput) == 0 || len(envelope.RecoveredInput) > MaxInputBytes ||
			!gapHex(claims.RecoveredInputDigest, sha256.Size) || claims.RecoveredInputDigest != Digest(envelope.RecoveredInput) ||
			!gjson.ParseBytes(envelope.RecoveredInput).IsArray() {
			return nil, ErrRejected
		}
		projectionInput = envelope.RecoveredInput
	default:
		return nil, ErrRejected
	}
	body := append(append([]byte(`{"input":`), projectionInput...), '}')
	projected, err := ProjectNativeHistoryGaps(body, envelope.Gaps)
	if err != nil || !bytes.Equal([]byte(gjson.GetBytes(projected.Body, "input").Raw), envelope.Input) {
		return nil, ErrRejected
	}
	return &VerifiedGap{claims: claims, gaps: append([]NativeHistoryGap(nil), envelope.Gaps...), input: bytes.Clone(envelope.Input), recoveredInput: bytes.Clone(envelope.RecoveredInput), tokenDigest: Digest([]byte(envelope.Token)), rejectionKey: bytes.Clone(key)}, nil
}

func gapHex(value string, n int) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == n && value == strings.ToLower(value)
}

// ProjectAndArchive is invoked separately for each physical target. The signer
// authorizes no other edit. Audit storage does not gate an authorized projection.
func (v *VerifiedGap) ProjectAndArchive(ctx context.Context, body []byte, model, provider, stage string) ([]byte, error) {
	if v == nil || Digest([]byte(gjson.GetBytes(body, "input").Raw)) != v.claims.OriginalInputDigest {
		return body, v.LocalRejection(ErrContractMismatch)
	}
	view := body
	if len(v.recoveredInput) != 0 {
		var err error
		view, err = sjson.SetRawBytes(body, "input", v.recoveredInput)
		if err != nil {
			return body, v.LocalRejection(ErrContractMismatch)
		}
	}
	projected, err := ProjectNativeHistoryGaps(view, v.gaps)
	if err != nil || !bytes.Equal([]byte(gjson.GetBytes(projected.Body, "input").Raw), v.input) {
		return body, v.LocalRejection(ErrContractMismatch)
	}
	identity, _ := json.Marshal([]string{v.claims.OwnerID, v.claims.SessionID, v.claims.Branch})
	_, err = errorregression.RecordDegradation(ctx, "context_native_history_degraded", body, projected.Body, errorregression.DegradationMetadata{RequestID: logging.GetRequestID(ctx), Model: model, Provider: provider, Stage: stage, Reason: "archived_native_gap", Scope: Digest(identity), SourceRevision: v.claims.SourceRevision, SourceEpoch: v.claims.Epoch, RemovedIndexes: projected.Indexes, Fragments: projected.Fragments})
	if err != nil {
		log.WithFields(log.Fields{
			"event": "context_history_degradation_audit_deferred", "projection": "native_gap",
			"request_id_sha256": Digest([]byte(logging.GetRequestID(ctx))), "removed_count": len(projected.Indexes),
		}).Warn("history degradation audit unavailable")
	}
	return projected.Body, nil
}

func (v *VerifiedGap) LocalRejection(err error) error {
	if v == nil {
		return err
	}
	return signLocalHistoryRejection(err, v.claims.KeyID, v.rejectionKey, v.tokenDigest, v.claims.IssuedAt, v.claims.ExpiresAt, time.Now())
}
