package contextcompact

import (
	"bytes"

	"github.com/QuantumNous/new-api/common"
)

type clientNativeInlineSource struct {
	cycleID, sourceSHA string
}

// PrepareClientNativeInlineCapture binds the ordinary request's final selected
// input to an already frozen pre-response readable source. It neither freezes
// post-output history under that identity nor starts another paid invocation.
// The host authenticates the packet, actual route, final request and response.
// Adoption failure is optional: the ordinary response still belongs to the user.
func PrepareClientNativeInlineCapture(cycle ClientCycle, request ClientNativeRequest, route ClientNativeRoute) (*ClientNativeCapture, error) {
	if cycle.Validate() != nil || cycle.Common.Status != "pending" || cycle.Accepted != nil ||
		(cycle.Native.Status != "pending" && cycle.Native.Status != "unknown") {
		return nil, ErrClientCycleConflict
	}
	capture, err := PrepareClientNativeCapture(request, route, cycle.Common.Items)
	if err != nil {
		return nil, err
	}
	if capture == nil || capture.mode != ClientNativeInline || clientWindowDigest(capture.readable) != cycle.SourceSHA256 {
		return nil, ErrClientCycleConflict
	}
	capture.inline = &clientNativeInlineSource{cycleID: cycle.ID, sourceSHA: cycle.SourceSHA256}
	return capture, nil
}

// The native lane keeps every output item and checkpoint. The outward ordinary
// response can expose only its non-checkpoint items after one new v5 packet.
// Rebuild both their exact original sequence and the normalized readable tail;
// private reasoning must match its original encrypted bytes as well as summary.
func clientInlineAcceptedOutput(cycle ClientCycle) (original, readable []Object, err error) {
	a := cycle.Accepted
	if a == nil || a.Mode != ClientNativeInline || cycle.Native.Status != "ready" || cycle.Validate() != nil {
		return nil, nil, ErrClientCycleConflict
	}
	original = make([]Object, 0)
	for _, item := range cycle.Native.Items {
		if item["type"] == "compaction" {
			continue
		}
		original = append(original, item)
	}
	if len(original) != a.AppendedOutputCount {
		return nil, nil, ErrClientCycleConflict
	}
	readable = make([]Object, 0)
	if len(original) > 0 {
		projection, projectionErr := projectClientHistorySuffix(original)
		if projectionErr != nil {
			return nil, nil, projectionErr
		}
		prepared, archive, imageErr := PrepareHistoryImages(projection.common, nil)
		if imageErr != nil {
			return nil, nil, imageErr
		}
		readable, err = RestoreHistoryImages(prepared, archive)
		if err != nil {
			return nil, nil, err
		}
	}
	if clientWindowDigest(readable) != a.AppendedOutputSHA256 {
		return nil, nil, ErrClientCycleConflict
	}
	return original, readable, nil
}

// A missing, partial, edited or reordered echo does not authorize deletion.
// Compare the full original protocol objects first, then the independently
// authenticated normalized readable tail. Never match text approximately or
// strip a different private reasoning item merely because its summary matches.
func clientAcceptedOutputReplay(cycle ClientCycle, suffix []Object) (int, error) {
	if cycle.CommonTerminal != nil {
		return clientCommonTerminalReplay(cycle, suffix)
	}
	if cycle.Accepted == nil || cycle.Accepted.Mode != ClientNativeInline {
		return 0, nil
	}
	original, _, err := clientInlineAcceptedOutput(cycle)
	if err != nil {
		return 0, err
	}
	count := len(original)
	if count == 0 || len(suffix) < count || clientWindowDigest(suffix[:count]) != clientWindowDigest(original) {
		return 0, nil
	}
	return count, nil
}

// Validate an inline replacement against the input frozen BEFORE this response.
// The appended readable output has its own Accepted digest, never a replacement
// SourceSHA/cycle ID. A ready common result must still pass the same protected
// user/tool/image validator against the input plus actual accepted output.
func validClientInlineReplacement(expected, next ClientCycle) bool {
	if expected.Validate() != nil || expected.Accepted != nil || expected.Common.Status != "pending" ||
		(expected.Native.Status != "pending" && expected.Native.Status != "unknown") {
		return false
	}
	_, tail, err := clientInlineAcceptedOutput(next)
	if err != nil {
		return false
	}
	baseline, err := cloneClientCycle(expected)
	if err != nil {
		return false
	}
	baseline.Common.Items = append(append([]Object(nil), baseline.Common.Items...), tail...)
	baseline.Native, baseline.Accepted = next.Native, next.Accepted
	if baseline.Validate() != nil || clientWindowDigest(baseline.Common.Items) != next.Accepted.CommonSourceSHA256 {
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
	want, err := common.Marshal(checked)
	if err != nil {
		return false
	}
	got, err := common.Marshal(next)
	return err == nil && bytes.Equal(want, got)
}
