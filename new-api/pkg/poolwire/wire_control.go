package poolwire

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"strings"
	"time"
)

const RequestHeader = "X-Aiopentool-Pool-Request"
const ReceiptHeader = "X-Aiopentool-Pool-Receipt"
const RequestDomain = "aiopentool/pool-routing/request/v1\x00"
const ManifestDomain = "aiopentool/pool-routing/manifest/v1\x00"

// RequestClaims binds the actual outbound CPA bytes and the original user
// request separately. Translation legitimately changes the former, never the
// original identity retained by the New API billing owner.
type RequestClaims struct {
	SessionFallback   *SessionFallback `json:"session_fallback,omitempty"`
	SessionKey        string           `json:"session_key,omitempty"`
	Version           int              `json:"version"`
	KeyID             string           `json:"key_id"`
	RequestID         string           `json:"request_id"`
	RequestDigest     string           `json:"request_digest"`
	OriginalDigest    string           `json:"original_digest"`
	PlanRevision      string           `json:"plan_revision"`
	RequestedPool     Pool             `json:"requested_pool"`
	RequestedProvider string           `json:"requested_provider"`
	RequestedModel    string           `json:"requested_model"`
	AllowCrossPool    bool             `json:"allow_cross_pool"`
	Method            string           `json:"method"`
	Path              string           `json:"path"`
	Nonce             string           `json:"nonce"`
	IssuedAt          int64            `json:"issued_at"`
	ExpiresAt         int64            `json:"expires_at"`
	ExactTarget       *ExactTarget     `json:"exact_target,omitempty"`
}

// Signed by New API from its authenticated session failure state. It only
// skips prior indexes in the already configured plan; it supplies no target.
type SessionFallback struct {
	NextStage int   `json:"next_stage"`
	RetryAt   int64 `json:"retry_at"`
}

// ExactTarget narrows an existing virtual plan; it never supplies a provider
// definition, credentials, or permission to create a new route.
type ExactTarget struct {
	ProviderID    string `json:"provider_id"`
	UpstreamModel string `json:"upstream_model"`
}

const PurposeTeamAssistantOfficial = "team_assistant_official"

type PurposeTarget struct {
	Purpose       string `json:"purpose"`
	Model         string `json:"model"`
	ProviderID    string `json:"provider_id"`
	UpstreamModel string `json:"upstream_model"`
}

type ManifestEntry struct {
	Pool     Pool   `json:"pool"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// BillingModel and PriceRevision are optional in the v1 manifest for
	// backwards compatibility.  When present they are an explicit, signed
	// canonical-to-billing mapping proof; the receiver must never infer a
	// billing alias from a model name alone.
	BillingModel  string `json:"billing_model,omitempty"`
	PriceRevision string `json:"price_revision,omitempty"`
}

type Manifest struct {
	Version                int             `json:"version"`
	KeyID                  string          `json:"key_id"`
	RuntimeRevision        string          `json:"runtime_revision"`
	Ready                  bool            `json:"ready"`
	Entries                []ManifestEntry `json:"entries"`
	AdmissionRoutes        []ManifestEntry `json:"admission_routes,omitempty"`
	IssuedAt               int64           `json:"issued_at"`
	ExpiresAt              int64           `json:"expires_at"`
	AssistantEnvelope      bool            `json:"assistant_envelope,omitempty"`
	PurposeTargets         []PurposeTarget `json:"purpose_targets,omitempty"`
	ModelCapacity          json.RawMessage `json:"model_capacity,omitempty"`
	ClientNativeCandidates json.RawMessage `json:"client_native_candidates,omitempty"`
	ClaudeProviderTypes    json.RawMessage `json:"claude_provider_types,omitempty"`
}

func signControl(domain string, value any, key []byte) (string, error) {
	if len(key) < 32 {
		return "", errors.New("pool routing: control key too short")
	}
	raw, err := common.Marshal(value)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func verifyControl(domain, token string, keys map[string][]byte, target any) error {
	if len(token) == 0 || len(token) > 1<<20 {
		return errors.New("pool routing: invalid control assertion")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return errors.New("pool routing: invalid control assertion")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || common.Unmarshal(raw, target) != nil {
		return errors.New("pool routing: invalid control assertion")
	}
	canonical, err := common.Marshal(target)
	if err != nil || string(canonical) != string(raw) {
		return errors.New("pool routing: non-canonical control assertion")
	}
	var identity struct {
		KeyID string `json:"key_id"`
	}
	if common.Unmarshal(raw, &identity) != nil {
		return errors.New("pool routing: missing control key")
	}
	key := keys[identity.KeyID]
	if len(key) < 32 {
		return errors.New("pool routing: unknown control key")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return errors.New("pool routing: invalid control signature")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + parts[0]))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return errors.New("pool routing: invalid control signature")
	}
	return nil
}

func controlCurrent(issued, expires int64, now time.Time, maxSeconds int64) bool {
	return issued > 0 && expires > issued && expires-issued <= maxSeconds && now.Unix() >= issued-5 && now.Unix() < expires
}

func validateRequest(c RequestClaims, now time.Time) error {
	if f := c.SessionFallback; f != nil {
		if c.SessionKey == "" || !c.AllowCrossPool || c.ExactTarget != nil || f.NextStage < 0 || f.NextStage > 17 ||
			f.RetryAt < 0 || f.RetryAt > c.IssuedAt+600 || (f.NextStage == 0) != (f.RetryAt == 0) {
			return errors.New("pool routing: invalid session fallback")
		}
	}
	if c.Version != 1 || c.KeyID == "" || c.RequestID == "" || c.RequestDigest == "" || c.OriginalDigest == "" || c.PlanRevision == "" || c.RequestedModel == "" || c.Nonce == "" || c.Method != "POST" || !strings.HasPrefix(c.Path, "/") || (c.RequestedPool != Owned && c.RequestedPool != Virtual) || (c.RequestedPool == Owned && c.RequestedProvider == "") || !controlCurrent(c.IssuedAt, c.ExpiresAt, now, 300) {
		return errors.New("pool routing: invalid request control")
	}
	if c.ExactTarget != nil && (strings.TrimSpace(c.ExactTarget.ProviderID) == "" || strings.TrimSpace(c.ExactTarget.UpstreamModel) == "" ||
		strings.TrimSpace(c.ExactTarget.ProviderID) != c.ExactTarget.ProviderID || strings.TrimSpace(c.ExactTarget.UpstreamModel) != c.ExactTarget.UpstreamModel || c.RequestedPool != Virtual || c.AllowCrossPool) {
		return errors.New("pool routing: invalid exact target")
	}
	return nil
}

func SignRequest(c RequestClaims, key []byte) (string, error) {
	if err := validateRequest(c, time.Unix(c.IssuedAt, 0)); err != nil {
		return "", err
	}
	return signControl(RequestDomain, c, key)
}
func VerifyRequest(token string, keys map[string][]byte, now time.Time) (RequestClaims, error) {
	var c RequestClaims
	if err := verifyControl(RequestDomain, token, keys, &c); err != nil {
		return c, err
	}
	return c, validateRequest(c, now)
}

func validateManifest(m Manifest, now time.Time) error {
	if err := validateAdmissionRoutes(m.AdmissionRoutes); err != nil {
		return err
	}
	if m.Version != 1 || m.KeyID == "" || !controlCurrent(m.IssuedAt, m.ExpiresAt, now, 600) || len(m.Entries) > 8192 || m.Ready && m.RuntimeRevision == "" {
		return errors.New("pool routing: invalid manifest")
	}
	seen := map[ManifestEntry]bool{}
	for _, e := range m.Entries {
		if e.Model == "" || (e.Pool != Owned && e.Pool != Virtual) || (e.Pool == Owned && e.Provider == "") || seen[e] {
			return errors.New("pool routing: invalid manifest entry")
		}
		if (e.BillingModel == "") != (e.PriceRevision == "") {
			return errors.New("pool routing: incomplete manifest billing mapping")
		}
		seen[e] = true
	}
	if len(m.PurposeTargets) > 32 {
		return errors.New("pool routing: invalid purpose targets")
	}
	seenTargets := map[string]bool{}
	for _, target := range m.PurposeTargets {
		identity := target.Purpose + "\x00" + target.Model
		virtualModel := false
		for _, entry := range m.Entries {
			virtualModel = virtualModel || entry.Pool == Virtual && entry.Model == target.Model
		}
		if target.Purpose != PurposeTeamAssistantOfficial || strings.TrimSpace(target.Model) == "" || strings.TrimSpace(target.ProviderID) == "" || strings.TrimSpace(target.UpstreamModel) == "" ||
			strings.TrimSpace(target.ProviderID) != target.ProviderID || strings.TrimSpace(target.UpstreamModel) != target.UpstreamModel || seenTargets[identity] || !virtualModel {
			return errors.New("pool routing: invalid purpose target")
		}
		seenTargets[identity] = true
	}
	return nil
}
func SignManifest(m Manifest, key []byte) (string, error) {
	if err := validateManifest(m, time.Unix(m.IssuedAt, 0)); err != nil {
		return "", err
	}
	return signControl(ManifestDomain, m, key)
}
func VerifyManifest(token string, keys map[string][]byte, now time.Time) (Manifest, error) {
	var m Manifest
	if err := verifyControl(ManifestDomain, token, keys, &m); err != nil {
		return m, err
	}
	return m, validateManifest(m, now)
}
