package contextcompact

import (
	"encoding/base64"
	"errors"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

var ErrTrimCurrentInputTooLarge = errors.New("context_trim_current_input_too_large")

// TrimHistory is a local, deterministic replacement, never a generated summary.
// It preserves active instructions, the latest task/round and complete tool
// dependencies. Older rounds are removed together, without executing anything.
// maxBytes bounds the serialized text/structure plus optional history. Inline
// image bytes in the indispensable current view use the existing checkpoint
// carrier allowance instead; base64 transport size is not a text-token budget.
// The full serialized checkpoint still cannot exceed maxCheckpointBytes.
func TrimHistory(input []Object, maxBytes int) ([]Object, error) {
	return trimHistory(input, maxBytes, false)
}

// TrimHistoryForContinuation uses targetBytes for optional history, never as
// permission to discard indispensable current instructions or tool receipts.
// An unavoidable larger current view is returned alone, within the existing
// checkpoint carrier bound. The actual destination still checks its window.
func TrimHistoryForContinuation(input []Object, targetBytes int) ([]Object, error) {
	return trimHistory(input, targetBytes, true)
}

func trimHistory(input []Object, maxBytes int, keepRequired bool) ([]Object, error) {
	if maxBytes < 2 {
		return nil, ErrTrimCurrentInputTooLarge
	}
	values := make([]any, len(input))
	for i := range input {
		values[i] = input[i]
	}
	clean, _, err := recoverPlanInput(values)
	if err != nil {
		return nil, err
	}
	items := make([]Object, 0, len(clean))
	for _, item := range clean {
		// No opaque reasoning/checkpoint recovery is needed for this fallback.
		if item["type"] != "reasoning" && item["type"] != "compaction" && item["type"] != "compaction_trigger" {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return []Object{}, nil
	}
	parents := make([]int, len(items))
	for i := range parents {
		parents[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		if parents[i] != i {
			parents[i] = find(parents[i])
		}
		return parents[i]
	}
	join := func(a, b int) { parents[find(b)] = find(a) }
	activeInstruction := func(item Object) bool {
		return item["role"] == "system" || item["role"] == "developer" ||
			keepRequired && item["role"] == "user" && clientNativeReconstructionPlacement(item) == "context"
	}
	anchor, round, task := len(items)-1, -1, -1
	afterResult := false
	tasks := make([]int, len(items))
	toolGroups := map[string][]int{}
	toolResults := map[string]bool{}
	for i, item := range items {
		kind, _ := item["type"].(string)
		call, result := toolItemKind(kind)
		if item["role"] == "user" && !activeInstruction(item) {
			anchor, task, round, afterResult = i, i, -1, false
		}
		tasks[i] = task
		if !activeInstruction(item) && item["role"] != "user" {
			if round < 0 || afterResult && !result {
				round, afterResult = i, false
			}
			join(round, i)
			if result {
				afterResult = true
			}
		}
		if call || result {
			id, _ := item["call_id"].(string)
			toolGroups[id] = append(toolGroups[id], i)
			toolResults[id] = toolResults[id] || result
		}
	}
	for _, indexes := range toolGroups {
		for _, i := range indexes[1:] {
			join(indexes[0], i)
		}
	}
	required := map[int]bool{}
	last := map[int]int{}
	lastCurrent := len(items) - 1
	if keepRequired {
		for lastCurrent >= 0 && activeInstruction(items[lastCurrent]) {
			lastCurrent--
		}
	}
	for i, item := range items {
		group := find(i)
		last[group] = i
		kind, _ := item["type"].(string)
		call, _ := toolItemKind(kind)
		id, _ := item["call_id"].(string)
		status, _ := item["status"].(string)
		if i == anchor || i == lastCurrent || activeInstruction(item) || call && (!toolResults[id] || status != "" && status != "completed") {
			required[group] = true
		}
	}
	selected := map[int]bool{}
	for group := range required {
		selected[group] = true
	}
	view := func() []Object {
		// A retained round carries its initiating user instruction without
		// making every completed round in a long-running task inseparable.
		users := map[int]bool{}
		for i := range items {
			if selected[find(i)] && tasks[i] >= 0 && !activeInstruction(items[i]) {
				users[tasks[i]] = true
			}
		}
		out := make([]Object, 0, len(items))
		for i, item := range items {
			if selected[find(i)] || users[i] {
				out = append(out, item)
			}
		}
		return out
	}
	// Only the initial indispensable view receives an image allowance. Older
	// optional screenshots still consume the ordinary history budget, so adding
	// one required image cannot retain an unbounded amount of older text/media.
	imageAllowance := 0
	for _, item := range view() {
		imageAllowance += trimRequiredInlineImageBytes(item)
	}
	fits := func() (bool, error) {
		raw, err := common.Marshal(view())
		return len(raw) <= maxCheckpointBytes && len(raw)-imageAllowance <= maxBytes, err
	}
	indispensable := view()
	indispensableRaw, err := common.Marshal(indispensable)
	if err != nil {
		return nil, err
	}
	if len(indispensableRaw) > maxCheckpointBytes {
		return nil, ErrTrimCurrentInputTooLarge
	}
	if len(indispensableRaw)-imageAllowance > maxBytes {
		if keepRequired {
			return indispensable, nil
		}
		return nil, ErrTrimCurrentInputTooLarge
	}
	var optional []int
	for group := range last {
		if !required[group] {
			optional = append(optional, group)
		}
	}
	sort.Slice(optional, func(i, j int) bool { return last[optional[i]] > last[optional[j]] })
	for _, group := range optional {
		selected[group] = true
		ok, err := fits()
		if err != nil {
			return nil, err
		}
		if !ok {
			delete(selected, group)
			break
		}
	}
	return view(), nil
}

func trimRequiredInlineImageBytes(item Object) int {
	parts, ok := item["content"].([]any)
	if !ok {
		parts, _ = item["output"].([]any)
	}
	total := 0
	for _, part := range parts {
		image, ok := part.(map[string]any)
		if !ok || image["type"] != "input_image" && image["type"] != "image_url" {
			continue
		}
		url := image["image_url"]
		if object, ok := url.(map[string]any); ok {
			url = object["url"]
		}
		text, ok := url.(string)
		if !ok || len(text) > maxCheckpointBytes {
			continue
		}
		header, payload, ok := strings.Cut(text, ",")
		if !ok || len(header) > 80 || len(payload) == 0 {
			continue
		}
		switch strings.ToLower(header) {
		case "data:image/png;base64", "data:image/jpeg;base64", "data:image/webp;base64", "data:image/gif;base64", "data:image/avif;base64":
		default:
			continue
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(payload)
		if err != nil {
			decoded, err = base64.RawStdEncoding.Strict().DecodeString(payload)
		}
		if err == nil && len(decoded) > 0 {
			total += len(payload)
		}
	}
	return total
}
