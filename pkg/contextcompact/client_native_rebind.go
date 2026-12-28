package contextcompact

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

// ClientNativeRebind is one bounded derivative of a ready common result. It
// never replaces the original Native, Accepted or SourceSHA256. These records
// are client-carried data, not authority to dispatch or charge a request. The
// host's unique native_rebind invocation lane must independently prevent replay,
// including replay of an older packet with no slot or an earlier slot status.
type ClientNativeRebind struct {
	Version                    int                           `json:"version"`
	Status                     string                        `json:"status"`
	CycleID                    string                        `json:"cycle_id"`
	SourceSHA256               string                        `json:"source_sha256"`
	BaseSHA256                 string                        `json:"base_sha256"`
	OriginalNativeOutputSHA256 string                        `json:"original_native_output_sha256"`
	OriginalAcceptedSHA256     string                        `json:"original_accepted_sha256"`
	CommonOutputSHA256         string                        `json:"common_output_sha256"`
	MaterialSHA256             string                        `json:"material_sha256"`
	SourceQuality              string                        `json:"source_quality"`
	Observation                ClientNativeRebindObservation `json:"observation"`
	Invocation                 *ClientNativeRebindInvocation `json:"invocation,omitempty"`
	Result                     *ClientNativeRebindResult     `json:"result,omitempty"`
}

// Observation must come from the host's verified completed ordinary request.
// A final credential fingerprint alone does not prove completion or settlement.
type ClientNativeRebindObservation struct {
	RequestID      string `json:"request_id"`
	DeliverySHA256 string `json:"delivery_sha256"`
	NativeDomain   string `json:"native_domain"`
}

type ClientNativeRebindInvocation struct {
	RequestID            string `json:"request_id"`
	PlannedRequestSHA256 string `json:"planned_request_sha256"`
	DeliverySHA256       string `json:"delivery_sha256,omitempty"`
	Model                string `json:"model"`
	Provider             string `json:"provider"`
	// Empty means the original direct final-account contract. Delegated mode
	// records only the signed ingress requirement, not an observed account.
	DispatchMode   string `json:"dispatch_mode,omitempty"`
	RequiredDomain string `json:"required_domain,omitempty"`
	OfferSHA256    string `json:"offer_sha256,omitempty"`
}

// Result preserves the entire standalone canonical window, including every
// checkpoint. Input is the ready common derivative, never the original source.
type ClientNativeRebindResult struct {
	InputSHA256    string                              `json:"input_sha256"`
	ResponseSHA256 string                              `json:"response_sha256"`
	Native         ClientCycleLane                     `json:"native"`
	Delegated      *ClientNativeRebindDelegatedReceipt `json:"delegated,omitempty"`
}

// Settlement is an assertion supplied ONLY after the host verifies the actual
// invocation, final account proof and successful billing receipt. Its strings
// are correlated here; this package cannot establish settlement on its own.
type ClientNativeRebindSettlement struct {
	RequestID, DeliverySHA256, NativeDomain, ResponseSHA256 string
}

// Capture is process-local. Neither a packet status nor this parser grants a
// dispatch lease. MarkDispatched belongs at the final network boundary, after
// the real target account is known and before any model request is sent.
type ClientNativeRebindCapture struct {
	parser            *ClientNativeCapture
	bound             ClientNativeRebind
	mu                sync.Mutex
	finalDeliverySHA  string
	delegatedDispatch *ClientNativeRebindDelegatedDispatch
}

// Canonicalize only transport representation: an opened packet has already
// restored JPEG references, but Open validates before clearing HistoryImages.
// Common.Items therefore binds all image bytes; the transport archive is not a
// second identity. Removing the slot before Validate avoids recursive validation
// and automatically includes future base fields such as CommonTerminal.
func clientNativeRebindBase(cycle ClientCycle) (ClientCycle, string, bool, error) {
	raw, err := common.Marshal(cycle)
	if err != nil || len(raw) > maxCheckpointBytes {
		return ClientCycle{}, "", false, ErrClientCycleConflict
	}
	var fields map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &fields) != nil {
		return ClientCycle{}, "", false, ErrClientCycleConflict
	}
	slot, present := fields["native_rebind"]
	present = present && string(slot) != "null"
	delete(fields, "native_rebind")
	delete(fields, "history_images")
	raw, err = common.Marshal(fields)
	if err != nil {
		return ClientCycle{}, "", false, ErrClientCycleConflict
	}
	var base ClientCycle
	if common.DecodeJsonStrict(raw, &base) != nil || base.Validate() != nil {
		return ClientCycle{}, "", false, ErrClientCycleConflict
	}
	canonical, err := common.Marshal(base)
	if err != nil {
		return ClientCycle{}, "", false, ErrClientCycleConflict
	}
	return base, clientBytesDigest(canonical), present, nil
}

func validClientRebindRequestID(id string) bool {
	return strings.TrimSpace(id) == id && id != "" && len(id) <= 256 && !strings.ContainsAny(id, "\x00\r\n")
}

// NewClientNativeRebind does not send anything and refuses a second slot. The
// constructor needs a ready common lane and an existing native result whose
// domain differs or is missing. Same-domain material needs no paid rebind.
func NewClientNativeRebind(cycle ClientCycle, observation ClientNativeRebindObservation) (ClientNativeRebind, error) {
	base, digest, present, err := clientNativeRebindBase(cycle)
	if err != nil || present || base.Common.Status != "ready" || base.Native.Status != "ready" ||
		!validClientRebindRequestID(observation.RequestID) || !validClientDigest(observation.DeliverySHA256) ||
		!validClientDigest(observation.NativeDomain) || observation.NativeDomain == base.Native.NativeDomain {
		return ClientNativeRebind{}, ErrClientCycleConflict
	}
	accepted, err := common.Marshal(base.Accepted)
	if err != nil {
		return ClientNativeRebind{}, ErrClientCycleConflict
	}
	slot := ClientNativeRebind{Version: 1, Status: "intent", CycleID: base.ID, SourceSHA256: base.SourceSHA256,
		BaseSHA256: digest, OriginalNativeOutputSHA256: base.Native.OutputSHA256,
		OriginalAcceptedSHA256: clientBytesDigest(accepted), CommonOutputSHA256: base.Common.OutputSHA256,
		MaterialSHA256: clientWindowDigest(base.Common.Items), SourceQuality: "summary_only", Observation: observation}
	if err = slot.ValidateFor(base); err != nil {
		return ClientNativeRebind{}, err
	}
	return slot, nil
}

// ValidateFor checks the complete immutable base, not merely the cycle ID or a
// timestamp. The original lanes and accepted boundary may not be edited to fit
// a derived result. A host should abandon optional rebind work if its base moves.
func (slot ClientNativeRebind) ValidateFor(cycle ClientCycle) error {
	base, digest, _, err := clientNativeRebindBase(cycle)
	if err != nil || base.Common.Status != "ready" || base.Native.Status != "ready" {
		return ErrClientCycleConflict
	}
	accepted, err := common.Marshal(base.Accepted)
	if err != nil || slot.Version != 1 || slot.CycleID != base.ID || slot.SourceSHA256 != base.SourceSHA256 ||
		slot.BaseSHA256 != digest || slot.OriginalNativeOutputSHA256 != base.Native.OutputSHA256 ||
		slot.OriginalAcceptedSHA256 != clientBytesDigest(accepted) || slot.CommonOutputSHA256 != base.Common.OutputSHA256 ||
		slot.MaterialSHA256 != base.Common.OutputSHA256 || slot.SourceQuality != "summary_only" ||
		!validClientRebindRequestID(slot.Observation.RequestID) || !validClientDigest(slot.Observation.DeliverySHA256) ||
		!validClientDigest(slot.Observation.NativeDomain) || slot.Observation.NativeDomain == base.Native.NativeDomain {
		return ErrClientCycleConflict
	}
	if slot.Status == "intent" {
		if slot.Invocation != nil || slot.Result != nil {
			return ErrClientCycleConflict
		}
	} else {
		inv := slot.Invocation
		if inv == nil || !validClientRebindRequestID(inv.RequestID) || inv.RequestID == slot.Observation.RequestID ||
			!validClientDigest(inv.PlannedRequestSHA256) || strings.TrimSpace(inv.Model) == "" || len(inv.Model) > 128 ||
			strings.TrimSpace(inv.Provider) == "" || len(inv.Provider) > 128 ||
			(inv.DeliverySHA256 != "" && !validClientDigest(inv.DeliverySHA256)) {
			return ErrClientCycleConflict
		}
		if !slot.validDispatchBinding() {
			return ErrClientCycleConflict
		}
		switch slot.Status {
		case "reserved":
			if inv.DeliverySHA256 != "" || slot.Result != nil {
				return ErrClientCycleConflict
			}
		case "dispatched", "unknown":
			if inv.DeliverySHA256 == "" || slot.Result != nil {
				return ErrClientCycleConflict
			}
		case "failed":
			if slot.Result != nil {
				return ErrClientCycleConflict
			}
		case "ready":
			result := slot.Result
			if inv.DeliverySHA256 == "" || result == nil || result.InputSHA256 != slot.MaterialSHA256 ||
				!validClientDigest(result.ResponseSHA256) || !validClientLane(result.Native, true, slot.MaterialSHA256) ||
				result.Native.Status != "ready" || result.Native.SourceQuality != "summary_only" ||
				result.Native.NativeDomain != slot.Observation.NativeDomain {
				return ErrClientCycleConflict
			}
		default:
			return ErrClientCycleConflict
		}
	}
	// Enforce the existing whole client packet budget, not a second 16 MiB lane.
	raw, err := common.Marshal(base)
	if err != nil {
		return ErrClientCycleConflict
	}
	var fields map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &fields) != nil {
		return ErrClientCycleConflict
	}
	fields["native_rebind"], err = common.Marshal(slot)
	if err != nil {
		return ErrClientCycleConflict
	}
	raw, err = common.Marshal(fields)
	if err != nil || len(raw) > maxCheckpointBytes {
		return ErrClientCycleConflict
	}
	return nil
}

// PrepareClientNativeRebindCapture only accepts the exact ready Common.Items
// as standalone input. A reserved/dispatched/unknown/failed/ready slot cannot be
// prepared again. Durable uniqueness still belongs to the host's ledger.
func PrepareClientNativeRebindCapture(cycle ClientCycle, slot ClientNativeRebind, request ClientNativeRequest,
	route ClientNativeRoute, requestID, plannedRequestSHA string) (*ClientNativeRebindCapture, ClientNativeRebind, error) {
	if slot.ValidateFor(cycle) != nil || slot.Status != "intent" || !request.Standalone ||
		clientWindowDigest(request.Input) != slot.MaterialSHA256 {
		return nil, slot, ErrClientCycleConflict
	}
	parser, err := PrepareClientNativeCapture(request, route, cycle.Common.Items)
	if err != nil || parser == nil || parser.mode != ClientNativeStandalone ||
		clientWindowDigest(parser.input) != slot.MaterialSHA256 || clientWindowDigest(parser.readable) != slot.MaterialSHA256 {
		return nil, slot, ErrClientCycleConflict
	}
	next := slot
	next.Status = "reserved"
	next.Invocation = &ClientNativeRebindInvocation{RequestID: requestID, PlannedRequestSHA256: plannedRequestSHA,
		Model: route.Model, Provider: route.Provider}
	if err = next.ValidateFor(cycle); err != nil {
		return nil, slot, err
	}
	bound := next
	inv := *next.Invocation
	bound.Invocation = &inv
	return &ClientNativeRebindCapture{parser: parser, bound: bound}, next, nil
}

func (capture *ClientNativeRebindCapture) matches(slot ClientNativeRebind) bool {
	if capture == nil || capture.parser == nil || slot.Invocation == nil {
		return false
	}
	comparable := slot
	comparable.Status, comparable.Result = "reserved", nil
	inv := *slot.Invocation
	inv.DeliverySHA256 = ""
	inv.DispatchMode, inv.RequiredDomain, inv.OfferSHA256 = "", "", ""
	comparable.Invocation = &inv
	want, e1 := common.Marshal(capture.bound)
	got, e2 := common.Marshal(comparable)
	return e1 == nil && e2 == nil && string(want) == string(got)
}

// MarkDispatched must run BEFORE the actual HTTP send using the final account's
// verified domain. A mismatch returns the unchanged slot; it must not send a
// probe or reset the slot for another account. This method does not replace the
// host's durable final dispatch claim or prove that HTTP bytes were delivered.
func (capture *ClientNativeRebindCapture) MarkDispatched(cycle ClientCycle, slot ClientNativeRebind,
	deliverySHA, actualDomain string) (ClientNativeRebind, error) {
	if capture == nil {
		return slot, ErrClientCycleConflict
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if !capture.matches(slot) || slot.ValidateFor(cycle) != nil || slot.Status != "reserved" ||
		capture.finalDeliverySHA != "" || capture.delegatedDispatch != nil || slot.Invocation.DispatchMode != "" ||
		!validClientDigest(deliverySHA) || actualDomain != slot.Observation.NativeDomain {
		return slot, ErrClientCycleConflict
	}
	next := slot
	inv := *slot.Invocation
	inv.DeliverySHA256 = deliverySHA
	next.Invocation, next.Status = &inv, "dispatched"
	if err := next.ValidateFor(cycle); err != nil {
		return slot, err
	}
	capture.finalDeliverySHA = deliverySHA
	return next, nil
}

// WithFailure never resets dispatch identity. Unknown is sticky until the same
// capture receives a separately verified terminal result; it cannot be prepared
// or marked for another send. Failure before dispatch is distinct from unknown.
func (slot ClientNativeRebind) WithFailure(cycle ClientCycle, unknown bool) (ClientNativeRebind, error) {
	if slot.ValidateFor(cycle) != nil || (slot.Status != "reserved" && slot.Status != "dispatched") ||
		(unknown && slot.Status != "dispatched") {
		return slot, ErrClientCycleConflict
	}
	next := slot
	next.Status = "failed"
	if unknown {
		next.Status = "unknown"
	}
	return next, nil
}

// Complete correlates a host-verified settled response from this very attempt.
// It stores only the derivative; original lanes and accepted output stay intact.
// Unknown may reconcile, never redispatch. An identical ready result is idempotent.
func (capture *ClientNativeRebindCapture) Complete(cycle ClientCycle, slot ClientNativeRebind, raw []byte,
	settled ClientNativeRebindSettlement) (ClientNativeRebind, error) {
	if capture == nil {
		return slot, ErrClientCycleConflict
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if !capture.matches(slot) || slot.ValidateFor(cycle) != nil ||
		capture.delegatedDispatch != nil || slot.Invocation.DispatchMode != "" ||
		(slot.Status != "dispatched" && slot.Status != "unknown" && slot.Status != "ready") ||
		capture.finalDeliverySHA == "" || capture.finalDeliverySHA != slot.Invocation.DeliverySHA256 ||
		settled.RequestID != slot.Invocation.RequestID || settled.DeliverySHA256 != slot.Invocation.DeliverySHA256 ||
		settled.NativeDomain != slot.Observation.NativeDomain || settled.ResponseSHA256 != clientBytesDigest(raw) {
		return slot, ErrClientCycleConflict
	}
	return capture.completeLocked(cycle, slot, raw, settled.DeliverySHA256, settled.NativeDomain, nil)
}

func (capture *ClientNativeRebindCapture) completeLocked(cycle ClientCycle, slot ClientNativeRebind, raw []byte,
	physicalSHA, actualDomain string, delegated *ClientNativeRebindDelegatedReceipt) (ClientNativeRebind, error) {
	window, err := capture.parser.CollectAccepted(raw)
	if err != nil || window.Mode != ClientNativeStandalone || !window.NativeAvailable || !window.CommonComplete ||
		window.InputSHA256 != slot.MaterialSHA256 || window.ReadableInputSHA256 != slot.MaterialSHA256 {
		return slot, ErrClientNativeProtocol
	}
	if delegated != nil {
		// The remote signed receipt resolves a planned pool route. Never label
		// its output with a placeholder or pretend the plan was an observation.
		window.Model, window.Provider = delegated.Model, delegated.Provider
	}
	result := &ClientNativeRebindResult{InputSHA256: window.InputSHA256, ResponseSHA256: window.ResponseSHA256,
		Delegated: delegated,
		Native: ClientCycleLane{Status: "ready", SourceQuality: "summary_only", DeliverySHA256: physicalSHA,
			OutputSHA256: window.OutputSHA256, Model: window.Model, Provider: window.Provider,
			NativeDomain: actualDomain, Items: window.Output}}
	if slot.Status == "ready" {
		previous, e1 := common.Marshal(slot.Result)
		current, e2 := common.Marshal(result)
		if e1 != nil || e2 != nil || string(previous) != string(current) {
			return slot, ErrClientCycleConflict
		}
	}
	next := slot
	next.Status, next.Result = "ready", result
	if err = next.ValidateFor(cycle); err != nil {
		return slot, err
	}
	return next, nil
}
