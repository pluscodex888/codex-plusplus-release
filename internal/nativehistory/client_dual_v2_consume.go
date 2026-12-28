package nativehistory

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/tidwall/sjson"
)

// v2 proves consumption of an existing candidate as well as creation of a new
// checkpoint. A completed ordinary answer does not need a compaction item.
// v1 keeps its original compaction-only terminal contract.
func clientDualCompletedV2(raw []byte) bool {
	if len(raw) == 0 || len(raw) > MaxBodyBytes {
		return false
	}
	var body map[string]json.RawMessage
	if decodeGapJSON(raw, &body) != nil || body == nil {
		return false
	}
	var object, status string
	if json.Unmarshal(body["object"], &object) != nil {
		return false
	}
	if object == "response.compaction" {
		return clientDualCompleted(raw)
	}
	if object != "response" || json.Unmarshal(body["status"], &status) != nil || status != "completed" {
		return false
	}
	for _, key := range []string{"error", "incomplete_details"} {
		if value, exists := body[key]; exists && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false
		}
	}
	var output []map[string]json.RawMessage
	if json.Unmarshal(body["output"], &output) != nil || len(output) == 0 || len(output) > 32768 {
		return false
	}
	for _, item := range output {
		var kind string
		if json.Unmarshal(item["type"], &kind) != nil || !clientDualText(kind, 128) {
			return false
		}
		if kind == "compaction" {
			var cipher string
			if json.Unmarshal(item["encrypted_content"], &cipher) != nil || len(bytes.TrimSpace([]byte(cipher))) == 0 {
				return false
			}
		}
	}
	return true
}

func consumeClientDualV2(body, raw []byte, id ClientDualIdentity, keyID string, key []byte, now time.Time) ([]byte, *VerifiedClientDual, error) {
	var envelope clientDualEnvelopeV2
	var claims ClientDualClaimsV2
	if len(body) > MaxBodyBytes || decodeGapJSON(raw, &envelope) != nil || envelope.NativeCandidates == nil ||
		clientDualVerify(envelope.Token, clientDualOfferDomainV2, key, &claims) != nil || claims.KeyID != keyID || !validClientDualClaimsV2(claims, now) ||
		len(envelope.NativeCandidates) != len(claims.NativeCandidates) {
		return nil, nil, ErrClientDual
	}
	if !id.Verified || claims.Scope.OwnerID != id.OwnerID || claims.Scope.SessionSHA256 != id.SessionSHA256 || claims.RequestID != id.RequestID || claims.IdentityNonce != id.Nonce || claims.Method != id.Method || claims.Path != id.Path {
		return nil, nil, ErrClientDual
	}
	clean, err := sjson.DeleteBytes(body, ClientDualField)
	common, _, ok := clientDualResponseJSON(clean)
	if err != nil || !ok || !clientDualReadable(common["input"]) || Digest(common["input"]) != claims.CommonInputSHA256 || clientDualNonInputDigest(common) != claims.NonInputSHA256 {
		return nil, nil, ErrClientDual
	}
	inputs := make([]ClientDualCandidateInput, 0, len(claims.NativeCandidates))
	overhead := len(body) - len(clean)
	for i, candidate := range claims.NativeCandidates {
		input := envelope.NativeCandidates[i]
		if input.ID != candidate.ID || !clientDualInput(input.Input) || Digest(input.Input) != candidate.InputSHA256 {
			return nil, nil, ErrClientDual
		}
		inputs = append(inputs, ClientDualCandidateInput{ID: input.ID, Input: bytes.Clone(input.Input)})
		overhead -= len(input.Input)
	}
	v := &VerifiedClientDual{claims: claims.base(), claimsV2: &claims, candidates: inputs, candidateOverhead: overhead, offerSHA: Digest([]byte(envelope.Token)), ingressSHA: Digest(body), key: bytes.Clone(key)}
	if clientDualInlineManagement(common["context_management"]) {
		v.commonManagement = bytes.Clone(common["context_management"])
	}
	return clean, v, nil
}

// The caller already checked completed output, final-attempt ownership and the
// stage binding. Validate the candidate join again before signing any v2 proof.
func attestClientDualCompletedV2(v *VerifiedClientDual, final *ClientDualFinal, pool ClientDualPoolBinding, output []byte, now time.Time) (string, error) {
	m := final.meta
	c := ClientDualAttestationV2{Version: 2, KeyID: v.claims.KeyID, Scope: v.claims.Scope,
		RequestID: m.RequestID, OfferSHA256: v.offerSHA, IngressDeliverySHA256: m.IngressDeliverySHA256,
		PhysicalDeliverySHA256: m.PhysicalDeliverySHA256, Domain: m.Domain, Model: m.Model,
		EndpointFamily: m.EndpointFamily, Selected: m.Selected, SelectedCandidateID: m.SelectedCandidateID,
		SelectedSourceInputSHA256: m.SelectedSourceInputSHA256, PhysicalInputSHA256: m.PhysicalInputSHA256,
		OutputSHA256: Digest(output), Pool: pool, IssuedAt: now.Unix(), ExpiresAt: now.Unix() + 60}
	token, err := clientDualSign(c, clientDualReceiptDomainV2, v.key)
	if err != nil {
		return "", err
	}
	expected := ClientDualAttestationExpectationV2{ClientDualAttestationExpectation: ClientDualAttestationExpectation{
		Scope: v.claims.Scope, RequestID: v.claims.RequestID, OfferSHA256: v.offerSHA, IngressDeliverySHA256: v.ingressSHA,
		OutputSHA256: Digest(output), Pool: pool}, CommonInputSHA256: v.claims.CommonInputSHA256, NativeCandidates: v.claimsV2.NativeCandidates}
	if _, err = VerifyClientDualAttestationV2(token, v.claims.KeyID, v.key, expected, now); err != nil {
		return "", err
	}
	return token, nil
}
