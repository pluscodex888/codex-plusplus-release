package clientdualwire

import (
	"encoding/json"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/sjson"
)

// V2 is an explicit API only. No capability or production writer is enabled by
// adding these types. Never add fields to the signed v1 structs.
const (
	CapabilityV2    = "client-native-dual-v2"
	offerDomainV2   = "aiopentool/client-native-dual/offer/v2\x00"
	receiptDomainV2 = "aiopentool/client-native-dual/attestation/v2\x00"
)

type CandidateClaim struct {
	ID          string `json:"id"`
	Domain      string `json:"domain"`
	InputSHA256 string `json:"input_sha256"`
}

type CandidateInput struct {
	ID    string          `json:"id"`
	Input json.RawMessage `json:"input"`
}

type ClaimsV2 struct {
	Version           int              `json:"version"`
	KeyID             string           `json:"key_id"`
	Scope             Scope            `json:"scope"`
	RequestID         string           `json:"request_id"`
	CommonInputSHA256 string           `json:"common_input_sha256"`
	NativeCandidates  []CandidateClaim `json:"native_candidates"`
	RequireDomain     string           `json:"require_domain,omitempty"`
	NonInputSHA256    string           `json:"non_input_sha256"`
	Method            string           `json:"method"`
	Path              string           `json:"path"`
	IdentityNonce     string           `json:"identity_nonce"`
	IssuedAt          int64            `json:"issued_at"`
	ExpiresAt         int64            `json:"expires_at"`
}

type envelopeV2 struct {
	Token            string           `json:"token"`
	NativeCandidates []CandidateInput `json:"native_candidates"`
}

type PreparedRequestV2 struct {
	Body                  []byte
	Claims                ClaimsV2
	OfferSHA256           string
	IngressDeliverySHA256 string
}

func (PreparedRequestV2) String() string     { return "[prepared client native alternatives v2 redacted]" }
func (p PreparedRequestV2) GoString() string { return p.String() }
func (PreparedRequestV2) MarshalJSON() ([]byte, error) {
	return []byte(`"[prepared client native alternatives v2 redacted]"`), nil
}

// BuildRequestV2 requires both an explicitly enabled writer and negotiated v2
// support; the writer is disabled by default. A failure never authorizes replay.
func BuildRequestV2(c ClaimsV2, commonBody []byte, inputs []CandidateInput, key []byte) (PreparedRequestV2, error) {
	var empty PreparedRequestV2
	fields, ok := responseJSON(commonBody)
	if !ok || !readableInput(fields["input"]) || len(inputs) > 2 || len(inputs) != len(c.NativeCandidates) {
		return empty, ErrContract
	}
	// Enforce the aggregate bound before allocating canonical candidate copies.
	total := len(commonBody)
	for _, input := range inputs {
		if len(input.Input) > MaxBodyBytes-total {
			return empty, ErrContract
		}
		total += len(input.Input)
	}
	c.NativeCandidates = append([]CandidateClaim{}, c.NativeCandidates...)
	normalized := make([]CandidateInput, 0, len(inputs))
	for i, input := range inputs {
		if input.ID != c.NativeCandidates[i].ID || !validInput(input.Input) {
			return empty, ErrContract
		}
		raw, err := common.Marshal(input.Input)
		if err != nil {
			return empty, ErrContract
		}
		c.NativeCandidates[i].InputSHA256 = Digest(raw)
		normalized = append(normalized, CandidateInput{ID: input.ID, Input: raw})
	}
	c.CommonInputSHA256, c.NonInputSHA256 = Digest(fields["input"]), nonInputDigest(fields)
	if !validClaimsV2(c, time.Unix(c.IssuedAt, 0)) {
		return empty, ErrContract
	}
	token, err := sign(c, offerDomainV2, key)
	if err != nil {
		return empty, err
	}
	raw, err := common.Marshal(envelopeV2{Token: token, NativeCandidates: normalized})
	if err != nil {
		return empty, ErrContract
	}
	body, err := sjson.SetRawBytes(commonBody, Field, raw)
	if err != nil || len(body) > MaxBodyBytes {
		return empty, ErrContract
	}
	return PreparedRequestV2{Body: body, Claims: c, OfferSHA256: Digest([]byte(token)), IngressDeliverySHA256: Digest(body)}, nil
}

// The v1 base validation is reused without changing its wire or domain. This
// projection is internal only; it is never serialized as an authenticated offer.
func (c ClaimsV2) base() Claims {
	return Claims{Version: 1, KeyID: c.KeyID, Scope: c.Scope, RequestID: c.RequestID,
		CommonInputSHA256: c.CommonInputSHA256, RequireDomain: c.RequireDomain,
		NonInputSHA256: c.NonInputSHA256, Method: c.Method, Path: c.Path,
		IdentityNonce: c.IdentityNonce, IssuedAt: c.IssuedAt, ExpiresAt: c.ExpiresAt}
}

func validCandidates(c []CandidateClaim) bool {
	if c == nil || len(c) > 2 {
		return false
	}
	previous := 0
	domains := make(map[string]bool, len(c))
	for _, candidate := range c {
		rank := 0
		switch candidate.ID {
		case "original":
			rank = 1
		case "rebind":
			rank = 2
		}
		if rank <= previous || !validDigest(candidate.Domain) || !validDigest(candidate.InputSHA256) || domains[candidate.Domain] {
			return false
		}
		previous, domains[candidate.Domain] = rank, true
	}
	return true
}

func validClaimsV2(c ClaimsV2, now time.Time) bool {
	return c.Version == 2 && validClaims(c.base(), now) && validCandidates(c.NativeCandidates) &&
		(c.Path != "/v1/responses/compact" || len(c.NativeCandidates) == 0)
}

type AttestationV2 struct {
	Version                   int         `json:"version"`
	KeyID                     string      `json:"key_id"`
	Scope                     Scope       `json:"scope"`
	RequestID                 string      `json:"request_id"`
	OfferSHA256               string      `json:"offer_sha256"`
	IngressDeliverySHA256     string      `json:"ingress_delivery_sha256"`
	PhysicalDeliverySHA256    string      `json:"physical_delivery_sha256"`
	Domain                    string      `json:"domain"`
	Model                     string      `json:"model"`
	EndpointFamily            string      `json:"endpoint_family"`
	Selected                  string      `json:"selected"`
	SelectedCandidateID       string      `json:"selected_candidate_id"`
	SelectedSourceInputSHA256 string      `json:"selected_source_input_sha256"`
	PhysicalInputSHA256       string      `json:"physical_input_sha256"`
	OutputSHA256              string      `json:"output_sha256"`
	Pool                      PoolBinding `json:"pool"`
	IssuedAt                  int64       `json:"issued_at"`
	ExpiresAt                 int64       `json:"expires_at"`
}

type ExpectationV2 struct {
	Expectation
	CommonInputSHA256 string
	NativeCandidates  []CandidateClaim
}

func VerifyAttestationV2(token, keyID string, key []byte, expected ExpectationV2, now time.Time) (AttestationV2, error) {
	var c AttestationV2
	if verify(token, receiptDomainV2, key, &c) != nil || c.Version != 2 || c.KeyID != keyID || !validTime(c.IssuedAt, c.ExpiresAt, now) || !validScope(c.Scope) || !validPool(c.Pool) ||
		!validDigest(c.IngressDeliverySHA256) || !validDigest(c.PhysicalDeliverySHA256) || !validDigest(c.OfferSHA256) || !validDigest(c.Domain) || !validDigest(c.OutputSHA256) || !validText(c.Model, 256) ||
		!validEndpointFamily(c.EndpointFamily) ||
		c.Scope != expected.Scope || c.RequestID != expected.RequestID || c.OfferSHA256 != expected.OfferSHA256 || c.IngressDeliverySHA256 != expected.IngressDeliverySHA256 ||
		c.OutputSHA256 != expected.OutputSHA256 || c.Pool != expected.Pool || c.Pool.RequestDigest != c.IngressDeliverySHA256 ||
		!validDigest(c.PhysicalInputSHA256) || !validDigest(expected.CommonInputSHA256) || !validCandidates(expected.NativeCandidates) {
		return AttestationV2{}, ErrContract
	}
	if c.Selected == "common" && c.SelectedCandidateID == "" && c.SelectedSourceInputSHA256 == expected.CommonInputSHA256 {
		return c, nil
	}
	if c.Selected == "native" {
		for _, candidate := range expected.NativeCandidates {
			if c.SelectedCandidateID == candidate.ID && c.Domain == candidate.Domain && c.SelectedSourceInputSHA256 == candidate.InputSHA256 {
				return c, nil
			}
		}
	}
	return AttestationV2{}, ErrContract
}
