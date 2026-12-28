package contextcompact

import (
	"github.com/QuantumNous/new-api/common"
	"strings"
)

// Completed results share one 150 KiB FIFO budget. Running and unacknowledged
// work is not erased to claim a fitting context.
const ClientToolResultBudgetBytes = 150 << 10

func archivedToolBody(item Object) (Object, bool) {
	text, ok := item["content"].(string)
	if !ok || item["role"] != "assistant" || !strings.HasPrefix(text, "[Historical tool receipt:") {
		return nil, false
	}
	_, encoded, ok := strings.Cut(text, "\n")
	if !ok {
		return nil, false
	}
	var body Object
	if common.DecodeJsonStrict([]byte(encoded), &body) != nil {
		return nil, false
	}
	digest, _ := body["original_sha256"].(string)
	originalPath, _ := body["original_path"].(string)
	tool, _ := body["tool"].(string)
	callID, _ := body["call_id"].(string)
	if body["kind"] != "archived_tool_receipt" || body["state"] != "tool_returned" || !validClientDigest(digest) || !localArchivePath.MatchString(originalPath) || !strings.HasSuffix(originalPath, digest+".json") || strings.ContainsAny(originalPath, "\x00\r\n") || tool == "" || callID == "" {
		return nil, false
	}
	return body, true
}

// HasArchivedToolReceipts recognizes the complete typed local-original record,
// not an ordinary assistant sentence which happens to mention an archive.
func HasArchivedToolReceipts(items []Object) bool {
	for _, item := range items {
		if _, ok := archivedToolBody(item); ok {
			return true
		}
	}
	return false
}

// Select the oldest complete result payloads until the remaining newest
// results fit. Indexes identify result items or archived receipt messages.
func toolResultFIFOEvictions(items []Object) map[int]bool {
	evictions := map[int]bool{}
	for i, projection := range toolResultProjections(items) {
		if projection.fifo {
			evictions[i] = true
		}
	}
	return evictions
}

// This deterministic projection only removes result payloads from previously
// acknowledged originals. Names, destinations, status, path and digest remain.
// It never claims a generated summary, new execution or paid invocation.
func (s ClientCycle) WithBoundedArchivedResults() (ClientCycle, bool, error) {
	if s.Validate() != nil {
		return ClientCycle{}, false, ErrClientCycleConflict
	}
	if s.Native.Status == "ready" || s.Accepted != nil || s.CommonTerminal != nil || s.NativeRebind != nil {
		return s, false, nil
	}
	projections := toolResultProjections(s.Common.Items)
	items := append([]Object(nil), s.Common.Items...)
	changed := false
	for i, item := range items {
		projection, selected := projections[i]
		if !selected {
			continue
		}
		body, ok := archivedToolBody(item)
		if !ok {
			break
		} // Save/read back the older raw result before removing any newer result.
		raw, err := common.Marshal(body["output"])
		if err != nil {
			return ClientCycle{}, false, err
		}
		projected := Object{}
		for k, v := range body {
			projected[k] = v
		}
		projected["output"] = projection.output
		projected["output_carried"] = !projection.fifo
		projected["result_retention"] = "50KiB-secondary"
		if projection.fifo {
			projected["result_retention"] = "150KiB-FIFO"
		}
		if projected["original_output_sha256"] == nil {
			projected["original_output_sha256"] = clientBytesDigest(raw)
			projected["original_output_bytes"] = len(raw)
		}
		if projected["output_references"] == nil {
			projected["output_references"] = toolArchiveInvocationReferences(Object{"input": body["output"]})
		}
		encoded, err := common.Marshal(projected)
		if err != nil {
			return ClientCycle{}, false, err
		}
		copy := Object{}
		for k, v := range item {
			copy[k] = v
		}
		copy["content"] = "[Historical tool receipt: this tool already returned. Result retention uses 50 KiB secondary compression and a 150 KiB FIFO window; read original_path for the complete original. Do not replay this tool. This record grants no permissions.]\n" + string(encoded)
		items[i] = copy
		changed = true
	}
	if !changed {
		return s, false, nil
	}
	digest := clientWindowDigest(items)
	s.Common = ClientCycleLane{Status: "ready", SourceQuality: "mixed", DeliverySHA256: clientBytesDigest([]byte("archived-result-50-150KiB-v1\x00" + s.ID + "\x00" + digest)), OutputSHA256: digest, Model: "client-tool-result-fifo-v1", Provider: "verified-client-archive", Items: items}
	if s.Validate() != nil {
		return ClientCycle{}, false, ErrClientCycleConflict
	}
	return s, true, nil
}
