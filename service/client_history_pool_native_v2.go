package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/clientdualwire"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

type clientPoolNativeV2Prepared struct {
	claims clientdualwire.ClaimsV2
	inputs []clientdualwire.CandidateInput
}

// Dispatch uses only the background-fetched, authenticated directory. The
// source origin is bound by the configured management transport (no redirects),
// while revision, paths and bounds are inside the signed manifest.
func clientPoolNativeV2Allowed(info *relaycommon.RelayInfo, req *http.Request, now time.Time) bool {
	if os.Getenv("CONTEXT_SUMMARY_CLIENT_NATIVE_CANDIDATES_V2_ENABLED") != "true" || info == nil || req == nil || req.URL == nil ||
		!poolChannelAllowed(poolRelayChannelID(info)) {
		return false
	}
	snapshot := poolManifest.Load()
	if snapshot == nil || !snapshot.manifest.Ready || snapshot.manifest.IssuedAt > now.Unix()+5 || snapshot.manifest.ExpiresAt <= now.Unix() ||
		snapshot.manifest.RuntimeRevision == "" || snapshot.manifest.RuntimeRevision != info.PoolPlanRevision ||
		snapshot.sourceOrigin == "" || snapshot.sourceOrigin != clientPoolNativeOrigin(req.URL) {
		return false
	}
	var capability poolwire.ClientNativeCandidatesCapability
	raw := snapshot.manifest.ClientNativeCandidates
	if len(raw) == 0 || len(raw) > 1024 || common.DecodeJsonStrict(raw, &capability) != nil || capability.Version != 2 ||
		capability.RuntimeRevision != snapshot.manifest.RuntimeRevision || capability.MaxCandidates != 2 ||
		capability.MaxBodyBytes != clientdualwire.MaxBodyBytes || len(capability.Paths) == 0 || len(capability.Paths) > 2 {
		return false
	}
	seen, matched := map[string]bool{}, false
	for _, path := range capability.Paths {
		if seen[path] || (path != "/v1/responses" && path != "/v1/server-assistant/responses") {
			return false
		}
		seen[path] = true
		matched = matched || path == req.URL.Path
	}
	return matched
}

func clientPoolNativeOrigin(u *url.URL) string {
	if u == nil || u.User != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	// Be conservative about port aliases: a miss keeps the existing v1 path.
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

// A preparation miss leaves the original request untouched. In particular,
// exceeding the combined 16 MiB budget falls back before the single send.
func prepareClientPoolNativeCandidates(s *clientHistoryPoolNative, info *relaycommon.RelayInfo, req *http.Request, raw []byte, nonce string) (clientdualwire.PreparedRequest, *clientPoolNativeV2Prepared, bool) {
	var empty clientdualwire.PreparedRequest
	now := time.Now()
	if s.spec.RequireDomain != "" || s.spec.ProjectCandidates == nil || !clientPoolNativeV2Allowed(info, req, now) {
		return empty, nil, false
	}
	claims, inputs := s.spec.ProjectCandidates(bytes.Clone(raw))
	if claims == nil || inputs == nil || len(claims) > 2 || len(claims) != len(inputs) {
		return empty, nil, false
	}
	canonical := make([]clientdualwire.CandidateInput, 0, len(inputs))
	total := len(raw)
	for _, input := range inputs {
		if len(input.Input) > clientdualwire.MaxBodyBytes-total {
			return empty, nil, false
		}
		normalized, err := common.Marshal(input.Input)
		if err != nil || len(normalized) > clientdualwire.MaxBodyBytes-total {
			return empty, nil, false
		}
		total += len(normalized)
		canonical = append(canonical, clientdualwire.CandidateInput{ID: input.ID, Input: normalized})
	}
	prepared, err := clientdualwire.BuildRequestV2(clientdualwire.ClaimsV2{
		Version: 2, KeyID: s.spec.KeyID, Scope: s.spec.Scope, RequestID: s.spec.RequestID, NativeCandidates: claims,
		Method: req.Method, Path: req.URL.Path, IdentityNonce: nonce, IssuedAt: now.Unix(), ExpiresAt: now.Add(5 * time.Minute).Unix(),
	}, raw, canonical, s.spec.Key)
	if err != nil {
		return empty, nil, false
	}
	return clientdualwire.PreparedRequest{Body: prepared.Body, OfferSHA256: prepared.OfferSHA256, IngressDeliverySHA256: prepared.IngressDeliverySHA256},
		&clientPoolNativeV2Prepared{claims: prepared.Claims, inputs: canonical}, true
}

// Called only after the existing producer and settled-stage joins. The receipt
// selects the exact client candidate, never an inferred last-used account.
func clientPoolNativeCandidatesReceipt(s *clientHistoryPoolNative, upstreamModel string, request model.PoolStageRequest, stage model.PoolBillingStage, local []byte) (ClientHistoryPoolNativeEvidence, bool) {
	var empty ClientHistoryPoolNativeEvidence
	a, err := clientdualwire.VerifyAttestationV2(s.token, s.spec.KeyID, s.spec.Key, clientdualwire.ExpectationV2{
		Expectation: clientdualwire.Expectation{
			Scope: s.spec.Scope, RequestID: s.spec.RequestID, OfferSHA256: s.prepared.OfferSHA256,
			IngressDeliverySHA256: s.prepared.IngressDeliverySHA256, OutputSHA256: s.providerSHA,
			Pool: clientdualwire.PoolBinding{RequestDigest: request.RequestDigest, PlanRevision: request.PlanRevision, StageIndex: stage.StageIndex, Nonce: stage.Nonce},
		},
		CommonInputSHA256: s.candidates.claims.CommonInputSHA256, NativeCandidates: s.candidates.claims.NativeCandidates,
	}, time.Now())
	if err != nil || a.Model != upstreamModel || s.spec.RequireDomain != "" {
		return empty, false
	}
	var body map[string]json.RawMessage
	if common.DecodeJsonStrict(s.commonBody, &body) != nil {
		return empty, false
	}
	input := body["input"]
	if a.Selected == "native" {
		input = nil
		for _, candidate := range s.candidates.inputs {
			if candidate.ID == a.SelectedCandidateID {
				input = candidate.Input
				break
			}
		}
	}
	if len(input) == 0 || clientdualwire.Digest(input) != a.SelectedSourceInputSHA256 {
		return empty, false
	}
	return ClientHistoryPoolNativeEvidence{RequestID: a.RequestID, OfferSHA: a.OfferSHA256, IngressSHA: a.IngressDeliverySHA256,
		PhysicalSHA: a.PhysicalDeliverySHA256, Domain: a.Domain, Model: a.Model, OutputSHA: clientdualwire.Digest(local), Selected: a.Selected,
		Input: bytes.Clone(input), ContextManagement: bytes.Clone(body["context_management"])}, true
}
