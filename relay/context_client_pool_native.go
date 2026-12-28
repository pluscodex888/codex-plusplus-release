package relay

import (
	"encoding/json"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/clientdualwire"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func clientPoolNativeSpec(owner int, session, requestID string, cycle contextcompact.ClientCycle) *service.ClientHistoryPoolNativeSpec {
	id, key, err := nativePortableSigningKey()
	if err != nil {
		return nil
	}
	return &service.ClientHistoryPoolNativeSpec{RequestID: requestID, SessionID: session, KeyID: id, Key: key,
		Scope: clientdualwire.Scope{OwnerID: strconv.Itoa(owner), SessionSHA256: cycle.Scope.SessionSHA256, Branch: cycle.Scope.Branch, Epoch: cycle.Scope.Epoch, CycleID: cycle.ID, SourceSHA256: cycle.SourceSHA256}}
}

func installClientPoolNativeSelection(c *gin.Context, info *relaycommon.RelayInfo, readable, native []contextcompact.Object, domain string) {
	admission := clientHistoryState(c)
	if admission == nil {
		return
	}
	cycle, ok, err := admission.view.CarriedCycle()
	if inline := clientInlineState(c, info); inline != nil {
		cycle, ok, err = inline.cycle, true, nil
	}
	if err != nil || !ok {
		return
	}
	spec := clientPoolNativeSpec(admission.ownerID, admission.sessionID, info.RequestId, cycle)
	if spec == nil {
		return
	}
	spec.ProjectCandidates = func(raw []byte) ([]clientdualwire.CandidateClaim, []clientdualwire.CandidateInput) {
		claims := []clientdualwire.CandidateClaim{}
		inputs := []clientdualwire.CandidateInput{}
		original, _ := admission.view.NativeDomain()
		for _, candidateDomain := range admission.view.NativeDomains() {
			candidate, matched, readErr := admission.view.HistoryForNativeDomain(candidateDomain)
			if readErr != nil || !matched || len(claims) == 2 {
				return nil, nil
			}
			projected := projectClientNativeWindow(c, info, raw, readable, candidate)
			var body map[string]json.RawMessage
			if len(projected) == 0 || common.DecodeJsonStrict(projected, &body) != nil {
				return nil, nil
			}
			id := "rebind"
			if candidateDomain == original {
				id = "original"
			}
			claims = append(claims, clientdualwire.CandidateClaim{ID: id, Domain: candidateDomain})
			inputs = append(inputs, clientdualwire.CandidateInput{ID: id, Input: body["input"]})
		}
		return claims, inputs
	}
	// The v1 wire can offer only one native alternative. Prefer the latest
	// authenticated, settled derivative without assuming this Pool attempt
	// will use its account: the remote executor must still match ExpectedDomain
	// against the actual final credential, otherwise it keeps common input.
	if domains := admission.view.NativeDomains(); len(domains) > 0 {
		candidateDomain := domains[len(domains)-1]
		candidate, matched, readErr := admission.view.HistoryForNativeDomain(candidateDomain)
		if readErr == nil && matched {
			native, domain = candidate, candidateDomain
		}
	}
	if domain != "" && len(native) > 0 {
		spec.ProjectNative = func(raw []byte) ([]byte, string) {
			projected := projectClientNativeWindow(c, info, raw, readable, native)
			var body map[string]json.RawMessage
			if len(projected) == 0 || common.DecodeJsonStrict(projected, &body) != nil {
				return nil, ""
			}
			return body["input"], domain
		}
	}
	_ = service.InstallClientHistoryPoolNative(c, *spec)
}

// The remote final-account proof is joined to the already settled parent.
// Reconstruct capture from the exact offered alternative, never a server mirror.
func clientInlinePoolCapture(c *gin.Context, info *relaycommon.RelayInfo, state *clientInlineHost, raw []byte) (*contextcompact.ClientNativeCapture, service.ClientHistoryNativeEvidence, bool) {
	evidence, ok := service.ClientHistoryPoolNativeReceipt(c, info, raw)
	if !ok {
		return nil, service.ClientHistoryNativeEvidence{}, false
	}
	var input []contextcompact.Object
	if common.DecodeJsonStrict(evidence.Input, &input) != nil {
		return nil, service.ClientHistoryNativeEvidence{}, false
	}
	route := clientHistoryNativeRoute(info, state.template)
	route.Model, route.Standalone, route.Inline = evidence.Model, false, true
	if producer, err := service.ContextSummaryProducerIdentityForRelay(info); err == nil {
		route.Provider = producer.ProviderID
	}
	capture, err := contextcompact.PrepareClientNativeInlineCapture(state.cycle, contextcompact.ClientNativeRequest{Input: input, ContextManagement: evidence.ContextManagement}, route)
	return capture, service.ClientHistoryNativeEvidence{RequestID: evidence.RequestID, DeliverySHA: evidence.IngressSHA, Domain: evidence.Domain}, err == nil && capture != nil
}
