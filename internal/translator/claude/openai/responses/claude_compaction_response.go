package responses

import (
	"sort"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/claudeprotocol"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// finishClaudeCompactionResponse preserves the native payload and terminal.
// A 200/message_stop without a usable compaction result is not a successful
// compaction. Existing non-compaction response semantics stay unchanged.
func finishClaudeCompactionResponse(response []byte, prefix string, request []byte, reason, details string, blocks map[int][]byte, usage claudeResponsesUsageTokens, terminal bool) ([]byte, string) {
	path := func(field string) string { return prefix + field }
	if reason != "" {
		response, _ = sjson.SetBytes(response, path("stop_reason"), reason)
	}
	if details != "" {
		response, _ = sjson.SetRawBytes(response, path("stop_details"), []byte(details))
	}
	if usage.Iterations != "" {
		response, _ = sjson.SetRawBytes(response, path("usage.iterations"), []byte(usage.Iterations))
	}
	indices := make([]int, 0, len(blocks))
	for index := range blocks {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		response, _ = sjson.SetRawBytes(response, path("output.-1"), blocks[index])
	}
	if !gjson.GetBytes(request, "compaction").Exists() {
		return response, "response.completed"
	}
	valid := terminal && reason == "compaction" && len(blocks) == 1 && gjson.GetBytes(response, path("output.#")).Int() == 1
	for _, block := range blocks {
		valid = valid && claudeprotocol.IsCompactionBlock(gjson.ParseBytes(block))
	}
	if valid {
		return response, "response.completed"
	}
	response, _ = sjson.SetBytes(response, path("status"), "incomplete")
	failure := reason
	if !terminal {
		failure = "claude_message_stop_missing"
	} else if failure == "" || failure == "compaction" {
		failure = "claude_compaction_result_missing"
	}
	response, _ = sjson.SetBytes(response, path("incomplete_details.reason"), failure)
	return response, "response.incomplete"
}
