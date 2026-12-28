package contextcompact

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const clientCommonTerminalKind = "ordinary_common_only_v1"

// ClientCommonTerminal preserves an accepted ordinary response without granting
// native credential compatibility. The readable tail lives exactly once, at
// the end of Common.Items. A later common rewrite retains this whole tail; a
// real new input cycle can classify it again. Enable the reader before writing
// this optional v5 field: older strict readers cannot consume it.
type ClientCommonTerminal struct {
	Kind                 string `json:"kind"`
	ResponseSHA256       string `json:"response_sha256"`
	OriginalOutputCount  int    `json:"original_output_count"`
	OriginalOutputSHA256 string `json:"original_output_sha256"`
	ReadableOutputCount  int    `json:"readable_output_count"`
	ReadableOutputSHA256 string `json:"readable_output_sha256"`
	CommonSourceSHA256   string `json:"common_source_sha256"`
	ReasonCode           string `json:"reason_code"`
}

// ClientCommonInlineCapture is process-local source binding, not a dispatch or
// settlement capability. The host must independently authenticate the current
// scope, accepted attempt and ordinary billing before publication.
type ClientCommonInlineCapture struct{ frozen ClientCycle }

func PrepareClientCommonInlineCapture(cycle ClientCycle) (*ClientCommonInlineCapture, error) {
	if cycle.Validate() != nil || cycle.Common.Status != "pending" || cycle.Accepted != nil ||
		cycle.CommonTerminal != nil || cycle.NativeRebind != nil ||
		(cycle.Native.Status != "pending" && cycle.Native.Status != "unknown") {
		return nil, ErrClientCycleConflict
	}
	frozen, err := cloneClientCycle(cycle)
	if err != nil {
		return nil, err
	}
	return &ClientCommonInlineCapture{frozen: frozen}, nil
}

// CompleteCycle consumes this ordinary attempt's exact accepted terminal. It
// never dispatches, summarizes, stores a native cache, or reads a body mirror.
// Every error returns the unchanged caller cycle. Metadata records preservation,
// not a completed common model invocation or a claim that ciphertext decrypted.
func (capture *ClientCommonInlineCapture) CompleteCycle(cycle ClientCycle, raw []byte) (ClientCycle, error) {
	original, readable, err := capture.validateReadableTerminal(cycle, raw)
	if err != nil {
		return cycle, err
	}
	if cycle.CommonTerminal != nil {
		cloned, err := cloneClientCycle(cycle)
		if err != nil {
			return cycle, err
		}
		return cloned, nil
	}
	next, err := cloneClientCycle(capture.frozen)
	if err != nil {
		return cycle, err
	}
	next.Common.Items = append(next.Common.Items, readable...)
	if next.Native.Status == "pending" {
		// No independent native child was dispatched by this ordinary capture.
		// Future backfill keeps the same cycle and must still acquire its ledger
		// lease; an existing unknown state is never made retryable here.
		next.Native.Status = "not_requested"
	}
	next.CommonTerminal = &ClientCommonTerminal{Kind: clientCommonTerminalKind,
		ResponseSHA256: clientBytesDigest(raw), OriginalOutputCount: len(original), OriginalOutputSHA256: clientWindowDigest(original),
		ReadableOutputCount: len(readable), ReadableOutputSHA256: clientWindowDigest(readable),
		CommonSourceSHA256: clientWindowDigest(next.Common.Items), ReasonCode: "native_domain_unproven"}
	cloned, err := cloneClientCycle(next)
	if err != nil {
		return cycle, err
	}
	return cloned, nil
}

// ValidateReadableTerminal proves the same frozen input and complete readable
// projection without requiring input+output to fit a new packet. The host may
// use it to return ordinary non-checkpoint output on a capacity miss, retaining
// the client's original history. It grants no native adoption or new dispatch.
func (capture *ClientCommonInlineCapture) ValidateReadableTerminal(cycle ClientCycle, raw []byte) error {
	_, _, err := capture.validateReadableTerminal(cycle, raw)
	return err
}

func (capture *ClientCommonInlineCapture) validateReadableTerminal(cycle ClientCycle, raw []byte) ([]Object, []Object, error) {
	if capture == nil || cycle.Validate() != nil {
		return nil, nil, ErrClientCycleConflict
	}
	if cycle.CommonTerminal == nil {
		before, err := common.Marshal(cycle)
		frozen, frozenErr := common.Marshal(capture.frozen)
		if err != nil || frozenErr != nil || !bytes.Equal(before, frozen) {
			return nil, nil, ErrClientCycleConflict
		}
	} else if cycle.CommonTerminal.ResponseSHA256 != clientBytesDigest(raw) || !validClientCommonInlineReplacement(capture.frozen, cycle) {
		return nil, nil, ErrClientCycleConflict
	}
	original, readable, err := clientCommonTerminalOutput(raw)
	if err != nil {
		return nil, nil, err
	}
	if t := cycle.CommonTerminal; t != nil &&
		(t.OriginalOutputCount != len(original) || t.OriginalOutputSHA256 != clientWindowDigest(original) ||
			t.ReadableOutputCount != len(readable) || t.ReadableOutputSHA256 != clientWindowDigest(readable)) {
		return nil, nil, ErrClientCycleConflict
	}
	return original, readable, nil
}

func clientCommonTerminalOutput(raw []byte) ([]Object, []Object, error) {
	if len(raw) == 0 || len(raw) > maxCheckpointBytes {
		return nil, nil, ErrClientNativeProtocol
	}
	var response Object
	if common.DecodeJsonStrict(raw, &response) != nil || response == nil || response["object"] != "response" ||
		response["status"] != "completed" || response["error"] != nil || response["incomplete_details"] != nil {
		return nil, nil, ErrClientNativeProtocol
	}
	values, ok := response["output"].([]any)
	if !ok || len(values) == 0 || len(values) > 32768 {
		return nil, nil, ErrClientNativeProtocol
	}
	original := make([]Object, 0, len(values))
	checkpoints := 0
	for _, value := range values {
		item, ok := value.(map[string]any)
		if !ok || len(item) == 0 {
			return nil, nil, ErrClientNativeProtocol
		}
		if item["type"] == "compaction" {
			content, ok := item["encrypted_content"].(string)
			if !ok || strings.TrimSpace(content) == "" || IsOwned(item) || IsClientCycle(item) {
				return nil, nil, ErrClientNativeProtocol
			}
			for name := range item {
				if name != "type" && name != "id" && name != "encrypted_content" {
					return nil, nil, ErrClientNativeProtocol
				}
			}
			if id, exists := item["id"]; exists {
				if text, valid := id.(string); !valid || text == "" {
					return nil, nil, ErrClientNativeProtocol
				}
			}
			checkpoints++
			continue
		}
		if !clientNativeKnownReadableItem(item) {
			return nil, nil, ErrClientNativeProtocol
		}
		original = append(original, item)
	}
	if checkpoints == 0 {
		return nil, nil, ErrClientNativeProtocol
	}
	readable, err := clientCommonTerminalReadable(original)
	return original, readable, err
}

func clientCommonTerminalReadable(original []Object) ([]Object, error) {
	if len(original) == 0 {
		return []Object{}, nil
	}
	projection, err := projectClientHistorySuffix(original)
	if err != nil {
		return nil, err
	}
	prepared, archive, err := PrepareHistoryImages(projection.common, nil)
	if err != nil {
		return nil, err
	}
	return RestoreHistoryImages(prepared, archive)
}

func validClientCommonTerminal(cycle ClientCycle) bool {
	t := cycle.CommonTerminal
	if t == nil {
		return true
	}
	if t.Kind != clientCommonTerminalKind || t.ReasonCode != "native_domain_unproven" ||
		!validClientDigest(t.ResponseSHA256) || !validClientDigest(t.OriginalOutputSHA256) ||
		!validClientDigest(t.ReadableOutputSHA256) || !validClientDigest(t.CommonSourceSHA256) ||
		t.OriginalOutputCount != t.ReadableOutputCount || t.ReadableOutputCount < 0 || t.ReadableOutputCount > 32768 {
		return false
	}
	if cycle.Native.Status == "ready" {
		// Only a real later standalone capture from this exact ready common
		// result can coexist. Its zero appended output does not replace the
		// original ordinary terminal's independent echo/coverage boundary.
		a := cycle.Accepted
		if cycle.Common.Status != "ready" || cycle.Native.SourceQuality != "summary_only" || a == nil || a.Mode != ClientNativeStandalone ||
			!compactionInputDigestMatchesCommon(a.NativeInputSHA256, cycle.Common.Items) || a.AppendedOutputCount != 0 {
			return false
		}
	} else if cycle.Accepted != nil || len(cycle.Native.Items) != 0 || cycle.Native.NativeDomain != "" {
		return false
	}
	cut := len(cycle.Common.Items) - t.ReadableOutputCount
	if cut <= 0 || clientWindowDigest(cycle.Common.Items[cut:]) != t.ReadableOutputSHA256 {
		return false
	}
	if t.ReadableOutputCount == 0 && t.OriginalOutputSHA256 != clientWindowDigest([]Object{}) {
		return false
	}
	if cycle.Common.Status != "ready" &&
		(clientWindowDigest(cycle.Common.Items[:cut]) != cycle.SourceSHA256 || clientWindowDigest(cycle.Common.Items) != t.CommonSourceSHA256) {
		return false
	}
	return true
}

// This branch is reachable only from the typed ready-common summary capture.
// The ordinary acceptance remains the source of its own output echo; this
// later standalone acceptance records no appended output and grants no claim
// that the original pre-summary plaintext was recovered.
func (capture *ClientNativeCapture) completeCommonTerminalNative(cycle ClientCycle, window ClientNativeWindow, deliverySHA, quality string) (ClientCycle, bool, error) {
	if capture.summary == nil || capture.mode != ClientNativeStandalone || window.Mode != ClientNativeStandalone ||
		quality != "summary_only" || cycle.Common.Status != "ready" || cycle.NativeRebind != nil ||
		!compactionInputDigestMatchesCommon(window.InputSHA256, cycle.Common.Items) || window.ReadableInputSHA256 != cycle.Common.OutputSHA256 {
		return cycle, false, ErrClientCycleConflict
	}
	if cycle.Accepted != nil {
		a := cycle.Accepted
		if a.Mode != window.Mode || a.ResponseSHA256 != window.ResponseSHA256 || a.NativeInputSHA256 != window.InputSHA256 ||
			a.NativeOutputSHA256 != window.OutputSHA256 || cycle.Native.DeliverySHA256 != deliverySHA ||
			cycle.Native.SourceQuality != quality || cycle.Native.Model != window.Model || cycle.Native.Provider != window.Provider {
			return cycle, false, ErrClientCycleConflict
		}
		copy, err := cloneClientCycle(cycle)
		if err != nil {
			return cycle, false, err
		}
		return copy, true, nil
	}
	if cycle.Native.Status != "pending" && cycle.Native.Status != "unknown" {
		return cycle, false, ErrClientCycleConflict
	}
	next := cycle
	next.Native = ClientCycleLane{Status: "ready", SourceQuality: quality, DeliverySHA256: deliverySHA,
		OutputSHA256: window.OutputSHA256, Model: window.Model, Provider: window.Provider, Items: window.Output}
	next.Accepted = &ClientCycleAccepted{Mode: ClientNativeStandalone, ResponseSHA256: window.ResponseSHA256,
		NativeInputSHA256: window.InputSHA256, NativeOutputSHA256: window.OutputSHA256, CommonSourceSHA256: cycle.SourceSHA256,
		AppendedOutputCount: 0, AppendedOutputSHA256: clientWindowDigest([]Object{})}
	copy, err := cloneClientCycle(next)
	if err != nil {
		return cycle, false, err
	}
	return copy, true, nil
}

func clientCommonTerminalReplay(cycle ClientCycle, suffix []Object) (int, error) {
	if cycle.Validate() != nil || cycle.CommonTerminal == nil {
		return 0, ErrClientCycleConflict
	}
	t := cycle.CommonTerminal
	count := t.OriginalOutputCount
	if count == 0 || len(suffix) < count || clientWindowDigest(suffix[:count]) != t.OriginalOutputSHA256 {
		return 0, nil
	}
	readable, err := clientCommonTerminalReadable(suffix[:count])
	if err != nil || len(readable) != t.ReadableOutputCount || clientWindowDigest(readable) != t.ReadableOutputSHA256 {
		return 0, ErrClientCycleConflict
	}
	return count, nil
}

func validClientCommonInlineReplacement(expected, next ClientCycle) bool {
	if expected.Validate() != nil || next.Validate() != nil || next.CommonTerminal == nil ||
		expected.CommonTerminal != nil || expected.Accepted != nil || expected.NativeRebind != nil ||
		expected.Common.Status != "pending" || (expected.Native.Status != "pending" && expected.Native.Status != "unknown") {
		return false
	}
	baseline, err := cloneClientCycle(expected)
	if err != nil {
		return false
	}
	t := next.CommonTerminal
	cut := len(next.Common.Items) - t.ReadableOutputCount
	baseline.Common.Items = append(baseline.Common.Items, next.Common.Items[cut:]...)
	baseline.CommonTerminal = t
	if baseline.Native.Status == "pending" {
		baseline.Native.Status = "not_requested"
	}
	if baseline.Validate() != nil {
		return false
	}
	checked := baseline
	switch next.Common.Status {
	case "ready":
		checked, err = baseline.WithResult(false, ClientCycleResult{CycleID: next.ID, SourceSHA256: next.SourceSHA256,
			DeliverySHA256: next.Common.DeliverySHA256, SourceQuality: next.Common.SourceQuality,
			Model: next.Common.Model, Provider: next.Common.Provider, Items: next.Common.Items})
	case "failed", "unknown":
		checked, err = baseline.WithFailure(false, next.Common.Status == "unknown")
	case "pending":
	default:
		return false
	}
	if err != nil {
		return false
	}
	if next.Accepted != nil && next.Accepted.Mode == ClientNativeStandalone && next.Native.Status == "ready" {
		if checked.Common.Status != "ready" || !compactionInputDigestMatchesCommon(next.Accepted.NativeInputSHA256, checked.Common.Items) {
			return false
		}
		checked.Native, checked.Accepted = next.Native, next.Accepted
	} else if checked.Native.Status == "not_requested" && next.Native.Status == "pending" {
		checked.Native.Status = "pending"
	}
	if checked.Validate() != nil {
		return false
	}
	want, err := common.Marshal(checked)
	got, gotErr := common.Marshal(next)
	return err == nil && gotErr == nil && bytes.Equal(want, got)
}
