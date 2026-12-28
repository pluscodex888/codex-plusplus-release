package contextcompact

import (
	"github.com/QuantumNous/new-api/common"
	"regexp"
	"strings"
	"unicode/utf8"
)

const ClientToolResultSoftBytes = 50 << 10

var resultKeyLine = regexp.MustCompile(`(?i)(error|exception|failed|failure|exit.?code|exited|return.?code|status|result|sha256|checksum|完成|失败|错误|结果|结论|退出码)`)
var resultKeyField = regexp.MustCompile(`(?i)"(?:error|message|code|exit_code|return_code|http_status|status|result|sha256|checksum)"\s*:\s*(?:"(?:[^"\\]|\\.){0,512}"|true|false|null|-?[0-9]+(?:\.[0-9]+)?)`)

// Secondary compression is extractive: selected verbatim lines plus an explicit
// omission marker, never invented conclusions or a new model/tool invocation.
func secondaryToolResult(output any) (any, bool) {
	raw, err := common.Marshal(output)
	if err != nil || len(raw) <= 2048 {
		return output, false
	}
	text, ok := toolArchiveOutputText(output)
	if !ok {
		return output, false
	}
	lines := strings.Split(text, "\n")
	selected := map[int]bool{}
	budget := 3600
	// Long single-line JSON can put the actual error between huge log fields.
	// Keep exact scalar fields before taking line head/tail excerpts.
	var fields []string
	fieldBudget := 1200
	fieldSeen := map[string]bool{}
	for _, field := range resultKeyField.FindAllString(text, -1) {
		if fieldSeen[field] || len(field)+1 > fieldBudget {
			continue
		}
		fields = append(fields, field)
		fieldSeen[field] = true
		fieldBudget -= len(field) + 1
		budget -= len(field) + 1
	}
	shorten := func(line string, n int) string {
		if len(line) <= n {
			return line
		}
		head := []byte(line)[:n/2]
		tail := []byte(line)[len(line)-n/2:]
		for !utf8.Valid(head) {
			head = head[:len(head)-1]
		}
		for !utf8.Valid(tail) {
			tail = tail[1:]
		}
		return string(head) + " [line excerpt; original_path has complete line] " + string(tail)
	}
	content := map[int]string{}
	add := func(i int) {
		if i < 0 || i >= len(lines) || selected[i] || budget < 128 {
			return
		}
		line := shorten(lines[i], min(768, budget-64))
		selected[i] = true
		content[i] = line
		budget -= len(line) + 1
	}
	// Reserve the terminal wrapper and newest outcome before older progress.
	for i := 0; i < min(3, len(lines)); i++ {
		add(i)
	}
	for i := max(0, len(lines)-4); i < len(lines); i++ {
		add(i)
	}
	for i, line := range lines {
		if resultKeyLine.MatchString(line) {
			add(i)
		}
	}
	kept := append([]string(nil), fields...)
	seen := map[string]bool{}
	for i := range lines {
		if selected[i] && !seen[content[i]] {
			kept = append(kept, content[i])
			seen[content[i]] = true
		}
	}
	result := "[Further compressed completed tool result: verbatim selected lines; omitted content remains at original_path.]\n" + strings.Join(kept, "\n")
	after, err := common.Marshal(result)
	if err != nil || len(after) >= len(raw) {
		return output, false
	}
	return result, true
}

type toolResultProjection struct {
	output any
	fifo   bool
}

func toolResultProjections(items []Object) map[int]toolResultProjection {
	outputs := map[int]any{}
	sizes := map[int]int{}
	secondary := map[int]bool{}
	total := 0
	for _, pair := range returnedToolPairs(items) {
		if archivableReturnedToolPair(pair) {
			outputs[pair.index+1] = items[pair.index+1]["output"]
		}
	}
	for i, item := range items {
		body, ok := archivedToolBody(item)
		if !ok || body["output_carried"] == false {
			continue
		}
		outputs[i] = body["output"]
		secondary[i] = body["result_retention"] == "50KiB-secondary"
	}
	for i, output := range outputs {
		raw, err := common.Marshal(output)
		if err == nil {
			sizes[i] = len(raw)
			total += len(raw)
		}
	}
	plans := map[int]toolResultProjection{}
	for i := range items {
		if total <= ClientToolResultBudgetBytes {
			break
		}
		if n, ok := sizes[i]; ok {
			plans[i] = toolResultProjection{output: "", fifo: true}
			total -= n
		}
	}
	if total <= ClientToolResultSoftBytes {
		return plans
	}
	for i := range items {
		if total <= ClientToolResultSoftBytes {
			break
		}
		if _, removed := plans[i]; removed || secondary[i] {
			continue
		}
		output, exists := outputs[i]
		if !exists {
			continue
		}
		summary, changed := secondaryToolResult(output)
		if !changed {
			continue
		}
		raw, err := common.Marshal(summary)
		if err != nil {
			continue
		}
		plans[i] = toolResultProjection{output: summary}
		total -= sizes[i] - len(raw)
	}
	return plans
}
