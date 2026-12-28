package poolwire

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"math"
	"strings"
	"time"
)

// Claims are domain-separated from admission identity assertions. A valid
// signature proves server origin, not replay permission: the request ledger
// must also verify its current stage, nonce and committed state.
type Claims struct {
	Version                  int    `json:"version"`
	Kind                     string `json:"kind"`
	KeyID                    string `json:"key_id"`
	RequestID                string `json:"request_id"`
	RequestDigest            string `json:"request_digest"`
	PlanRevision             string `json:"plan_revision"`
	RequestedPool            Pool   `json:"requested_pool"`
	RequestedProvider        string `json:"requested_provider"`
	RequestedModel           string `json:"requested_model"`
	StageIndex               int    `json:"stage_index"`
	ActualPool               Pool   `json:"actual_pool"`
	ProviderID               string `json:"provider_id"`
	ActualModel              string `json:"actual_model"`
	UpstreamModel            string `json:"upstream_model"`
	BillingModel             string `json:"billing_model"`
	BillingReference         string `json:"billing_reference"`
	PriceRevision            string `json:"price_revision"`
	AllowCrossPool           bool   `json:"allow_cross_pool"`
	Nonce                    string `json:"nonce"`
	IssuedAt                 int64  `json:"issued_at"`
	ExpiresAt                int64  `json:"expires_at"`
	Outcome                  string `json:"outcome,omitempty"`
	UsageDigest              string `json:"usage_digest,omitempty"`
	OutputCommitted          bool   `json:"output_committed,omitempty"`
	SessionFallbackEligible  bool   `json:"session_fallback_eligible,omitempty"`
	SessionFallbackLastStage bool   `json:"session_fallback_last_stage,omitempty"`
	SessionFallbackOwnedOnly bool   `json:"session_fallback_owned_only,omitempty"`
	Usage                    *Usage `json:"usage,omitempty"`
	CorrectionOf             string `json:"correction_of,omitempty"`
	EvidenceDigest           string `json:"evidence_digest,omitempty"`
}

const wireDomain = "aiopentool/pool-routing/stage/v1\x00"

func BillingReference(requestID, planRevision string, stage int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("pool-stage-v1\x00%s\x00%s\x00%d", requestID, planRevision, stage)))
	// Subscription references must fit the existing 64-character column.
	return "pool:" + hex.EncodeToString(sum[:29])
}

func SignClaims(c Claims, key []byte) (string, error) {
	if len(key) < 32 || validateClaims(c, time.Unix(c.IssuedAt, 0)) != nil {
		return "", errors.New("pool routing: invalid signing input")
	}
	raw, err := common.Marshal(c)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(wireDomain + body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func VerifyClaims(token string, keys map[string][]byte, now time.Time) (Claims, error) {
	var c Claims
	if len(token) == 0 || len(token) > 16<<10 {
		return c, errors.New("pool routing: invalid stage assertion")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return c, errors.New("pool routing: invalid stage assertion")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return c, errors.New("pool routing: invalid stage assertion")
	}
	// Re-encoding requires the exact canonical object. It rejects duplicate and
	// unknown fields rather than letting different JSON parsers disagree.
	if common.Unmarshal(raw, &c) != nil {
		return Claims{}, errors.New("pool routing: invalid stage assertion")
	}
	canonical, err := common.Marshal(c)
	if err != nil || string(canonical) != string(raw) {
		return Claims{}, errors.New("pool routing: non-canonical stage assertion")
	}
	key := keys[c.KeyID]
	if len(key) < 32 {
		return Claims{}, errors.New("pool routing: unknown stage key")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, errors.New("pool routing: invalid stage signature")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(wireDomain + parts[0]))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return Claims{}, errors.New("pool routing: invalid stage signature")
	}
	if err := validateClaims(c, now); err != nil {
		return Claims{}, err
	}
	return c, nil
}

func validateClaims(c Claims, now time.Time) error {
	if c.Version != 1 || (c.Kind != "proposal" && c.Kind != "grant" && c.Kind != "receipt" && c.Kind != "receipt_correction") || c.KeyID == "" || c.RequestID == "" || c.RequestDigest == "" || c.PlanRevision == "" || c.RequestedModel == "" || c.ProviderID == "" || c.ActualModel == "" || c.UpstreamModel == "" || c.BillingModel == "" || c.Nonce == "" || c.StageIndex < 0 || c.StageIndex > 16 {
		return errors.New("pool routing: incomplete stage identity")
	}
	if (c.RequestedPool != Owned && c.RequestedPool != Virtual) || (c.ActualPool != Owned && c.ActualPool != Virtual) {
		return errors.New("pool routing: invalid stage pool")
	}
	if c.ActualPool == Owned && (c.RequestedPool != Owned || c.RequestedProvider != c.ProviderID || c.RequestedModel != c.ActualModel) {
		return errors.New("pool routing: owned stage identity changed")
	}
	if c.BillingReference != BillingReference(c.RequestID, c.PlanRevision, c.StageIndex) {
		return errors.New("pool routing: invalid billing stage reference")
	}
	if c.IssuedAt <= 0 || c.ExpiresAt <= c.IssuedAt || c.ExpiresAt-c.IssuedAt > 300 || now.Unix() < c.IssuedAt-5 || now.Unix() >= c.ExpiresAt {
		return errors.New("pool routing: stage assertion expired or not current")
	}
	if c.RequestedPool == Owned && c.ActualPool == Virtual && !c.AllowCrossPool {
		return errors.New("pool routing: cross-pool not authorized")
	}
	if c.Kind == "receipt_correction" {
		if c.Outcome != "failure" || c.OutputCommitted || c.Usage != nil || c.UsageDigest != "" || len(c.CorrectionOf) != sha256.Size*2 || len(c.EvidenceDigest) != sha256.Size*2 {
			return errors.New("pool routing: invalid receipt correction")
		}
		if _, err := hex.DecodeString(c.CorrectionOf); err != nil {
			return errors.New("pool routing: invalid receipt correction")
		}
		if _, err := hex.DecodeString(c.EvidenceDigest); err != nil {
			return errors.New("pool routing: invalid receipt correction")
		}
	} else if c.Kind == "receipt" {
		if c.CorrectionOf != "" || c.EvidenceDigest != "" {
			return errors.New("pool routing: correction fields on ordinary receipt")
		}
		if c.Outcome != "success" && c.Outcome != "failure" && c.Outcome != "late_failure" && c.Outcome != "canceled" {
			return errors.New("pool routing: invalid receipt outcome")
		}
		if c.Usage != nil {
			if c.Usage.WebSearch < 0 || c.Usage.WebSearch > 512 || c.Usage.WebSearchPreview < 0 || c.Usage.WebSearchPreview > 512 || c.Usage.FileSearch < 0 || c.Usage.FileSearch > 512 || len(c.Usage.Images) > 512 {
				return errors.New("pool routing: invalid receipt tool usage")
			}
			for _, image := range c.Usage.Images {
				if len(image.Quality) > 16 || len(image.Size) > 32 {
					return errors.New("pool routing: invalid receipt tool usage")
				}
			}
			if c.Usage.Input < 0 || c.Usage.Output < 0 || c.Usage.CacheRead < 0 || c.Usage.CacheWrite < 0 || (c.Usage.Cost != nil && (*c.Usage.Cost < 0 || math.IsNaN(*c.Usage.Cost) || math.IsInf(*c.Usage.Cost, 0))) {
				return errors.New("pool routing: invalid receipt usage")
			}
			raw, _ := common.Marshal(c.Usage)
			sum := sha256.Sum256(raw)
			if c.UsageDigest != hex.EncodeToString(sum[:]) {
				return errors.New("pool routing: invalid receipt usage digest")
			}
		} else if c.UsageDigest != "" {
			// Fixed-price (per-call) stages deliberately do not require token
			// counters.  Their receipt digest is checked against the signed
			// billing reference by the stage authority after it loads the frozen
			// price.  Keep the wire layer strict about shape without requiring a
			// provider to invent usage just to carry a deterministic receipt.
			if len(c.UsageDigest) != sha256.Size*2 {
				return errors.New("pool routing: invalid receipt usage digest")
			}
			if _, err := hex.DecodeString(c.UsageDigest); err != nil {
				return errors.New("pool routing: invalid receipt usage digest")
			}
		}
	} else if c.Outcome != "" || c.UsageDigest != "" || c.OutputCommitted || c.Usage != nil || c.CorrectionOf != "" || c.EvidenceDigest != "" {
		return errors.New("pool routing: premature terminal fields")
	}
	return nil
}

// MatchGrant must run after signature verification and before physical
// execution. A grant for another request/model/price/nonce is never reusable.
func MatchGrant(proposal, grant Claims) error {
	if proposal.Kind != "proposal" || grant.Kind != "grant" {
		return errors.New("pool routing: stage assertion kind mismatch")
	}
	proposal.Kind, grant.Kind = "", ""
	proposal.KeyID, grant.KeyID = "", ""
	proposal.IssuedAt, grant.IssuedAt = 0, 0
	proposal.ExpiresAt, grant.ExpiresAt = 0, 0
	// Only the billing authority may fill an unquoted exact-stage price.
	if proposal.PriceRevision == "" && grant.PriceRevision != "" {
		proposal.PriceRevision = grant.PriceRevision
	}
	a, _ := common.Marshal(proposal)
	b, _ := common.Marshal(grant)
	if !bytes.Equal(a, b) {
		return errors.New("pool routing: stage grant mismatch")
	}
	return nil
}
