package contextcompact

import "github.com/QuantumNous/new-api/common"

// The cycle ID and SourceSHA256 identify the input frozen before dispatch.
// Inline/trigger output is a second, immutable terminal boundary in that same
// cycle, not a new guessed input range or a timestamp-based pairing. No body is
// duplicated here: readable output stays in Common.Items, native whole output
// stays in Native.Items. These digests do not authorize billing or dispatch.
type ClientCycleAccepted struct {
	Mode                 ClientNativeMode `json:"mode"`
	ResponseSHA256       string           `json:"response_sha256"`
	NativeInputSHA256    string           `json:"native_input_sha256"`
	NativeOutputSHA256   string           `json:"native_output_sha256"`
	CommonSourceSHA256   string           `json:"common_source_sha256"`
	AppendedOutputCount  int              `json:"appended_output_count"`
	AppendedOutputSHA256 string           `json:"appended_output_sha256"`
}

func validClientAcceptedCycle(cycle ClientCycle) bool {
	a := cycle.Accepted
	if a == nil {
		return true
	}
	if (a.Mode != ClientNativeStandalone && a.Mode != ClientNativeTrigger && a.Mode != ClientNativeInline) ||
		!validClientDigest(a.ResponseSHA256) || !validClientDigest(a.NativeInputSHA256) ||
		!validClientDigest(a.NativeOutputSHA256) || !validClientDigest(a.CommonSourceSHA256) ||
		!validClientDigest(a.AppendedOutputSHA256) || a.AppendedOutputCount < 0 || a.AppendedOutputCount > 32768 ||
		cycle.Native.Status != "ready" || cycle.Native.OutputSHA256 != a.NativeOutputSHA256 {
		return false
	}
	if a.Mode == ClientNativeStandalone && (a.AppendedOutputCount != 0 || a.CommonSourceSHA256 != cycle.SourceSHA256) {
		return false
	}
	if cycle.Common.Status != "ready" {
		cut := len(cycle.Common.Items) - a.AppendedOutputCount
		if cut <= 0 || clientWindowDigest(cycle.Common.Items[:cut]) != cycle.SourceSHA256 ||
			clientWindowDigest(cycle.Common.Items[cut:]) != a.AppendedOutputSHA256 {
			return false
		}
	}
	return true
}

// CompleteCycle must receive the actual accepted response from this capture's
// dispatched attempt. The host independently checks that attempt's lease,
// authorization, actual route, final-wire digest and billing. Unknown opaque
// coverage keeps the original native response available to the host; it never
// publishes a falsely complete common checkpoint or cancels an ordinary answer.
// available=false is a normal inline response below its compaction threshold.
func (capture *ClientNativeCapture) CompleteCycle(cycle ClientCycle, raw []byte, deliverySHA, quality string) (updated ClientCycle, available bool, err error) {
	if capture == nil || cycle.Validate() != nil || !validClientDigest(deliverySHA) ||
		!capture.matchesCycleSource(cycle, quality) {
		return cycle, false, ErrClientCycleConflict
	}
	if cycle.Accepted != nil && cycle.Accepted.ResponseSHA256 != clientBytesDigest(raw) {
		return cycle, false, ErrClientCycleConflict
	}
	window, err := capture.CollectAccepted(raw)
	if err != nil {
		return cycle, false, err
	}
	if !window.NativeAvailable {
		return cycle, false, nil
	}
	if !window.CommonComplete {
		return cycle, false, failure("context_compaction_native_coverage_gap", "Keep the accepted native response and existing readable history; this output has no complete common projection")
	}
	if cycle.CommonTerminal != nil {
		return capture.completeCommonTerminalNative(cycle, window, deliverySHA, quality)
	}
	if cycle.Accepted != nil {
		if cycle.Accepted.Mode != window.Mode || cycle.Accepted.ResponseSHA256 != window.ResponseSHA256 ||
			cycle.Accepted.NativeInputSHA256 != window.InputSHA256 || cycle.Accepted.NativeOutputSHA256 != window.OutputSHA256 ||
			cycle.Native.DeliverySHA256 != deliverySHA || cycle.Native.SourceQuality != quality ||
			cycle.Native.Model != window.Model || cycle.Native.Provider != window.Provider {
			return cycle, false, ErrClientCycleConflict
		}
		cloned, cloneErr := cloneClientCycle(cycle)
		return cloned, true, cloneErr
	}
	if cycle.Native.Status != "pending" && cycle.Native.Status != "unknown" {
		return cycle, false, ErrClientCycleConflict
	}
	// A common plan for an inline response is built AFTER observing its accepted
	// readable output. An earlier completed/pending-paid plan may not overwrite
	// a window that gained new assistant messages or tool calls.
	if capture.mode != ClientNativeStandalone && cycle.Common.Status != "pending" {
		return cycle, false, ErrClientCycleConflict
	}
	next, err := cycle.WithResult(true, ClientCycleResult{CycleID: cycle.ID, SourceSHA256: cycle.SourceSHA256,
		DeliverySHA256: deliverySHA, SourceQuality: quality, Model: window.Model, Provider: window.Provider, Items: window.Output})
	if err != nil {
		return cycle, false, err
	}
	tail := make([]Object, 0)
	if capture.mode != ClientNativeStandalone && len(window.ReadableOutput) > 0 {
		prepared, archive, imageErr := PrepareHistoryImages(window.ReadableOutput, nil)
		if imageErr != nil {
			return cycle, false, imageErr
		}
		tail, imageErr = RestoreHistoryImages(prepared, archive)
		if imageErr != nil {
			return cycle, false, imageErr
		}
		next.Common.Items = append(append([]Object(nil), next.Common.Items...), tail...)
	}
	commonSource := cycle.SourceSHA256
	if next.Common.Status != "ready" {
		commonSource = clientWindowDigest(next.Common.Items)
	}
	next.Accepted = &ClientCycleAccepted{Mode: window.Mode, ResponseSHA256: window.ResponseSHA256,
		NativeInputSHA256: window.InputSHA256, NativeOutputSHA256: window.OutputSHA256,
		CommonSourceSHA256: commonSource, AppendedOutputCount: len(tail), AppendedOutputSHA256: clientWindowDigest(tail)}
	if err = next.Validate(); err != nil {
		return cycle, false, err
	}
	cloned, err := cloneClientCycle(next)
	return cloned, true, err
}

func cloneClientCycle(cycle ClientCycle) (ClientCycle, error) {
	raw, err := common.Marshal(cycle)
	if err != nil || len(raw) > maxCheckpointBytes {
		return ClientCycle{}, ErrClientCycleConflict
	}
	var cloned ClientCycle
	if common.DecodeJsonStrict(raw, &cloned) != nil || cloned.Validate() != nil {
		return ClientCycle{}, ErrClientCycleConflict
	}
	return cloned, nil
}
