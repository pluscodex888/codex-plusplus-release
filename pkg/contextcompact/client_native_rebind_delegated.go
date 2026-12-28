package contextcompact

import "strings"

// ClientNativeRebindDelegatedMode identifies the remote final-account check.
// It does not change the base cycle or the durable native_rebind lane identity.
const ClientNativeRebindDelegatedMode = "pool_required_domain_v1"

// ClientNativeRebindDelegatedDispatch is supplied by the host's typed prepared
// Pool offer getter, at the final local network boundary before sending. It
// proves a signed requirement has been prepared, NOT that this account has
// already been selected or that the provider has received a request.
type ClientNativeRebindDelegatedDispatch struct {
	RequestID, IngressSHA256, OfferSHA256, RequiredDomain string
}

// ClientNativeRebindDelegatedReceipt is supplied ONLY after the host joins the
// original successful paid Pool receipt with the independently verified final
// native attestation. The ingress hash includes the signed offer; PhysicalSHA256
// names the actual executor's request after its configured transformations.
// ResponseSHA256 is the exact accepted local canonical response, separately
// bound by the host to the attested provider response before model-name restore.
// This package correlates those strings; it cannot establish signatures or
// settlement itself. A target copied from an intent is not an ActualDomain.
type ClientNativeRebindDelegatedReceipt struct {
	RequestID      string `json:"request_id"`
	IngressSHA256  string `json:"ingress_sha256"`
	PhysicalSHA256 string `json:"physical_sha256"`
	OfferSHA256    string `json:"offer_sha256"`
	ActualDomain   string `json:"actual_domain"`
	ResponseSHA256 string `json:"response_sha256"`
	Model          string `json:"model"`
	Provider       string `json:"provider"`
}

func (slot ClientNativeRebind) validDispatchBinding() bool {
	inv := slot.Invocation
	if inv == nil {
		return false
	}
	if inv.DispatchMode == "" {
		return inv.RequiredDomain == "" && inv.OfferSHA256 == "" &&
			(slot.Result == nil || slot.Result.Delegated == nil && slot.Result.Native.DeliverySHA256 == inv.DeliverySHA256 &&
				slot.Result.Native.Model == inv.Model && slot.Result.Native.Provider == inv.Provider)
	}
	if inv.DispatchMode != ClientNativeRebindDelegatedMode || slot.Status == "reserved" ||
		inv.RequiredDomain != slot.Observation.NativeDomain || !validClientDigest(inv.OfferSHA256) || !validClientDigest(inv.DeliverySHA256) {
		return false
	}
	if slot.Result == nil {
		return true
	}
	p := slot.Result.Delegated
	return p != nil && p.RequestID == inv.RequestID && p.IngressSHA256 == inv.DeliverySHA256 &&
		p.OfferSHA256 == inv.OfferSHA256 && p.ActualDomain == inv.RequiredDomain && validClientDigest(p.PhysicalSHA256) &&
		p.PhysicalSHA256 == slot.Result.Native.DeliverySHA256 && p.ResponseSHA256 == slot.Result.ResponseSHA256 &&
		validClientRebindActualRoute(p.Model, p.Provider) && p.Model == slot.Result.Native.Model && p.Provider == slot.Result.Native.Provider
}

func validClientRebindActualRoute(model, provider string) bool {
	return model != "" && strings.TrimSpace(model) == model && len(model) <= 128 && !strings.ContainsAny(model, "\x00\r\n") &&
		provider != "" && strings.TrimSpace(provider) == provider && len(provider) <= 128 && !strings.ContainsAny(provider, "\x00\r\n")
}

// MarkDelegatedDispatch records the one local send of a required-domain offer.
// It must run before that HTTP send and before the host's durable dispatch mark.
// A verified remote result is still required; this never fabricates an actual
// account observation or invokes direct MarkDispatched retrospectively.
func (capture *ClientNativeRebindCapture) MarkDelegatedDispatch(cycle ClientCycle, slot ClientNativeRebind,
	dispatch ClientNativeRebindDelegatedDispatch) (ClientNativeRebind, error) {
	if capture == nil {
		return slot, ErrClientCycleConflict
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if !capture.matches(slot) || slot.ValidateFor(cycle) != nil || slot.Status != "reserved" ||
		capture.finalDeliverySHA != "" || capture.delegatedDispatch != nil || slot.Invocation.DispatchMode != "" ||
		dispatch.RequestID != slot.Invocation.RequestID || dispatch.RequiredDomain != slot.Observation.NativeDomain ||
		!validClientDigest(dispatch.IngressSHA256) || !validClientDigest(dispatch.OfferSHA256) {
		return slot, ErrClientCycleConflict
	}
	next := slot
	inv := *slot.Invocation
	inv.DeliverySHA256, inv.DispatchMode = dispatch.IngressSHA256, ClientNativeRebindDelegatedMode
	inv.RequiredDomain, inv.OfferSHA256 = dispatch.RequiredDomain, dispatch.OfferSHA256
	next.Invocation, next.Status = &inv, "dispatched"
	if err := next.ValidateFor(cycle); err != nil {
		return slot, err
	}
	bound := dispatch
	capture.delegatedDispatch, capture.finalDeliverySHA = &bound, dispatch.IngressSHA256
	return next, nil
}

// CompleteDelegated may reconcile an unknown result from this exact attempt,
// but never re-dispatch it. It requires the successful paid remote proof whose
// actual domain satisfied the signed requirement before the provider send.
func (capture *ClientNativeRebindCapture) CompleteDelegated(cycle ClientCycle, slot ClientNativeRebind, raw []byte,
	settled ClientNativeRebindDelegatedReceipt) (ClientNativeRebind, error) {
	if capture == nil {
		return slot, ErrClientCycleConflict
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	bound := capture.delegatedDispatch
	if !capture.matches(slot) || slot.ValidateFor(cycle) != nil || bound == nil ||
		slot.Invocation.DispatchMode != ClientNativeRebindDelegatedMode ||
		(slot.Status != "dispatched" && slot.Status != "unknown" && slot.Status != "ready") ||
		capture.finalDeliverySHA != bound.IngressSHA256 || slot.Invocation.DeliverySHA256 != bound.IngressSHA256 ||
		slot.Invocation.OfferSHA256 != bound.OfferSHA256 || slot.Invocation.RequiredDomain != bound.RequiredDomain ||
		settled.RequestID != bound.RequestID || settled.IngressSHA256 != bound.IngressSHA256 ||
		settled.OfferSHA256 != bound.OfferSHA256 || settled.ActualDomain != bound.RequiredDomain ||
		!validClientDigest(settled.PhysicalSHA256) || settled.ResponseSHA256 != clientBytesDigest(raw) ||
		!validClientRebindActualRoute(settled.Model, settled.Provider) {
		return slot, ErrClientCycleConflict
	}
	proof := settled
	return capture.completeLocked(cycle, slot, raw, settled.PhysicalSHA256, settled.ActualDomain, &proof)
}
