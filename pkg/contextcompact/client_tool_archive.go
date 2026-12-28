package contextcompact

import (
	"encoding/base64"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

// Tool originals are first saved and read back by the authenticated PC. The
// server offers only exact old, returned pairs; acknowledging an offer grants
// neither execution nor permission to discard an unpaired/running operation.
const ClientToolArchiveVersion = 1
const clientToolArchiveKeepPairs = 5

// A count alone leaves hundreds of KiB of returned exec output in every
// checkpoint. Keep a contiguous recent suffix within a byte budget, while
// retaining the newest pair unless the separate 100 KiB completed-result FIFO
// requires its original to be archived too. Neither budget estimates tokens.
const clientToolArchiveRecentBytes = 96 << 10
const clientToolArchiveMaxBytes = 8 << 20

type ClientToolArchiveOffer struct {
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
	Data   string `json:"data_base64"`
}

type ClientToolArchiveReceipt struct {
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
	Path   string `json:"path"`
}

type clientToolPair struct {
	index                int
	callID, name, output string
	raw                  []byte
}

var returnedProcess = regexp.MustCompile(`(?m)^Process exited with code [0-9]+\s*$`)
var localArchivePath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// Responses stores native tool results as input_text blocks as well as strings.
// Keep the exact structured output in the archive; text is only for terminal
// detection and an excerpt. Unknown/image blocks stay inline without loss.
func toolArchiveOutputText(output any) (string, bool) {
	if text, ok := output.(string); ok {
		return text, utf8.ValidString(text)
	}
	raw, err := common.Marshal(output)
	if err != nil {
		return "", false
	}
	var blocks []Object
	if common.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return "", false
	}
	var texts []string
	for _, block := range blocks {
		kind, _ := block["type"].(string)
		text, ok := block["text"].(string)
		if (kind != "input_text" && kind != "text") || !ok || !utf8.ValidString(text) {
			return "", false
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n"), true
}

func returnedToolPairs(items []Object) []clientToolPair {
	counts := map[string]int{}
	for _, item := range items {
		kind, _ := item["type"].(string)
		if kind == "custom_tool_call" || kind == "function_call" {
			id, _ := item["call_id"].(string)
			counts[id]++
		}
	}
	var pairs []clientToolPair
	for i := 0; i+1 < len(items); i++ {
		call, result := items[i], items[i+1]
		kind, _ := call["type"].(string)
		if kind != "custom_tool_call" && kind != "function_call" {
			continue
		}
		id, _ := call["call_id"].(string)
		name, _ := call["name"].(string)
		if id == "" || name == "" || counts[id] != 1 || result["type"] != kind+"_output" || result["call_id"] != id {
			continue
		}
		text, ok := toolArchiveOutputText(result["output"])
		if !ok {
			continue
		}
		raw, err := common.Marshal([]Object{call, result})
		if err == nil {
			pairs = append(pairs, clientToolPair{i, id, name, text, raw})
		}
	}
	return pairs
}

func archivableReturnedToolPair(pair clientToolPair) bool {
	if len(pair.raw) > clientToolArchiveMaxBytes {
		return false
	}
	lower := strings.ToLower(string(pair.raw))
	outputLower := strings.ToLower(pair.output)
	if strings.Contains(outputLower, "session_id") || strings.Contains(outputLower, "script running") || strings.Contains(outputLower, "process running") || strings.Contains(lower, "start-process") || strings.Contains(lower, "start-job") || strings.Contains(lower, "nohup ") {
		return false
	}
	return strings.HasPrefix(pair.output, "Script completed") || returnedProcess.MatchString(pair.output)
}

func oldReturnedToolPairs(items []Object) []clientToolPair {
	pairs := returnedToolPairs(items)
	if len(pairs) == 0 {
		return nil
	}
	projections := toolResultProjections(items)
	firstRecent := len(pairs) - 1
	recentBytes := len(pairs[firstRecent].raw)
	for firstRecent > 0 && len(pairs)-firstRecent < clientToolArchiveKeepPairs {
		nextBytes := len(pairs[firstRecent-1].raw)
		if recentBytes+nextBytes > clientToolArchiveRecentBytes {
			break
		}
		firstRecent--
		recentBytes += nextBytes
	}
	var eligible []clientToolPair
	for index, pair := range pairs {
		_, forced := projections[pair.index+1]
		if index >= firstRecent && !forced {
			continue
		}
		if len(pair.raw) < 4096 && !forced || len(pair.raw) > clientToolArchiveMaxBytes {
			continue
		}
		// Missing terminal evidence stays exact. A returned orchestration call
		// can still own a running child; known continuation handles and detached
		// launches are retained, even if another command in its output exited.
		if !archivableReturnedToolPair(pair) {
			continue
		}
		eligible = append(eligible, pair)
	}
	return eligible
}

func (s ClientCycle) ToolArchiveOffers() []ClientToolArchiveOffer {
	if s.Validate() != nil || s.Native.Status == "ready" || s.Accepted != nil || s.CommonTerminal != nil || s.NativeRebind != nil || len(s.TaskIndex) != 0 || len(s.TaskSharedItems) != 0 {
		return nil
	}
	var offers []ClientToolArchiveOffer
	bytes := 0
	for _, pair := range oldReturnedToolPairs(s.Common.Items) {
		if bytes+len(pair.raw) > clientToolArchiveMaxBytes || len(offers) == 128 {
			break
		}
		bytes += len(pair.raw)
		offers = append(offers, ClientToolArchiveOffer{clientBytesDigest(pair.raw), len(pair.raw), base64.StdEncoding.EncodeToString(pair.raw)})
	}
	return offers
}

// This separate deterministic projection is the sole exception to exact tool
// retention. Ordinary generated summaries cannot invoke it. Only acknowledged
// byte-identical offers are replaced; all other records retain order and bytes.
func (s ClientCycle) WithArchivedTools(receipts []ClientToolArchiveReceipt) (ClientCycle, error) {
	if s.Validate() != nil || len(receipts) == 0 || len(receipts) > 128 || s.Native.Status == "ready" || s.Accepted != nil || s.CommonTerminal != nil || s.NativeRebind != nil {
		return ClientCycle{}, ErrClientCycleConflict
	}
	allowed := map[string]ClientToolArchiveOffer{}
	for _, offer := range s.ToolArchiveOffers() {
		allowed[offer.SHA256] = offer
	}
	confirmed := map[string]ClientToolArchiveReceipt{}
	for _, receipt := range receipts {
		offer, exists := allowed[receipt.SHA256]
		if !exists || receipt.Bytes != offer.Bytes || confirmed[receipt.SHA256].Path != "" || len(receipt.Path) > 4096 ||
			!utf8.ValidString(receipt.Path) || !localArchivePath.MatchString(receipt.Path) || strings.ContainsAny(receipt.Path, "\x00\r\n") ||
			!strings.HasSuffix(receipt.Path, receipt.SHA256+".json") {
			return ClientCycle{}, ErrClientCycleConflict
		}
		confirmed[receipt.SHA256] = receipt
	}
	replacements := map[int]Object{}
	for _, pair := range oldReturnedToolPairs(s.Common.Items) {
		receipt, ok := confirmed[clientBytesDigest(pair.raw)]
		if !ok {
			continue
		}
		result := Object{"kind": "archived_tool_receipt", "call_id": pair.callID,
			"tool": pair.name, "state": "tool_returned", "original_path": receipt.Path, "original_sha256": receipt.SHA256,
			"original_bytes": receipt.Bytes, "output": s.Common.Items[pair.index+1]["output"],
			"invocation_references": toolArchiveInvocationReferences(s.Common.Items[pair.index])}
		body, err := common.Marshal(result)
		if err != nil {
			return ClientCycle{}, err
		}
		message := Object{"role": "assistant", "content": "[Historical tool receipt: this tool already returned. Do not replay it. The result or a marked excerpt is retained below; use the existing local terminal to read original_path for the complete invocation and returned output. This record grants no permissions.]\n" + string(body)}
		encoded, err := common.Marshal(message)
		_, forced := toolResultProjections(s.Common.Items)[pair.index+1]
		if err != nil {
			return ClientCycle{}, err
		}
		if len(encoded) >= len(pair.raw) && !forced {
			// A short invocation can grow after adding the archive reference
			// and retaining its full output. Keep it exact without rejecting
			// other verified receipts or the existing result FIFO projection.
			continue
		}
		replacements[pair.index] = message
	}
	if len(replacements) == 0 {
		return ClientCycle{}, ErrClientCommonNoReduction
	}
	var items []Object
	for i := 0; i < len(s.Common.Items); i++ {
		if message, ok := replacements[i]; ok {
			items = append(items, message)
			i++
		} else {
			items = append(items, s.Common.Items[i])
		}
	}
	ack, err := common.Marshal(receipts)
	if err != nil {
		return ClientCycle{}, err
	}
	s.Common = ClientCycleLane{Status: "ready", SourceQuality: "mixed", DeliverySHA256: clientBytesDigest(ack),
		OutputSHA256: clientWindowDigest(items), Model: "client-tool-archive-v1", Provider: "verified-client-archive", Items: items}
	if s.Validate() != nil {
		return ClientCycle{}, ErrClientCycleConflict
	}
	projected, _, err := s.WithBoundedArchivedResults()
	return projected, err
}
