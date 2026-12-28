package responsescompat

import (
	"crypto/sha256"
	"encoding/hex"
	"github.com/QuantumNous/new-api/common"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// These exact local runtime frames were verified in the 2026-11-05 native
// archive and the 2026-11-09 installed-client/native archive match. No user code is included in the fingerprints. Do not identify an
// envelope by its marker alone: an edited/unknown frame must remain untouched.
var execHistoryFrames = []struct {
	bytes       int
	sha, suffix string
}{
	{17078, "672d3f2f2fe81f24976db3d8fc7ffea513e00e895b309a62d4215480c4e99298", "\n}, text, typeof image === \"function\" ? image : undefined);"},
	{11832, "d1dbce4aa8fb80024749541d5fe281d8f4021ae7ae0306413f99d454608ae8d9", "\n}).then((result) => { if (result !== undefined) text(result); });"},
	{18170, "7dedf90b9b7faf6cdadd505dd330102db9265826898d611074db88084503f819", "\n}, text, typeof image === \"function\" ? image : undefined);"},
}

var execHistoryDirective = regexp.MustCompile(`^(\s*//\s*@exec:[^\r\n]*\r?\n)`)

// Recover authored bytes without parsing or executing the callback. A historical
// SyntaxError is part of the real tool history, not a reason to leak our helper.
func unwrapExecHistory(input string) (string, bool) {
	current := input
	for depth := 0; depth < 8; depth++ {
		directive := execHistoryDirective.FindString(current)
		script := current[len(directive):]
		if !strings.HasPrefix(script, "/* codexpp-glm-cancellation-v") {
			return current, current != input
		}
		trimmed := strings.TrimRightFunc(script, unicode.IsSpace)
		matched := false
		for _, frame := range execHistoryFrames {
			if len(trimmed) < frame.bytes+len(frame.suffix) || !strings.HasSuffix(trimmed, frame.suffix) {
				continue
			}
			digest := sha256.Sum256([]byte(trimmed[:frame.bytes]))
			if hex.EncodeToString(digest[:]) != frame.sha {
				continue
			}
			current = directive + trimmed[frame.bytes:len(trimmed)-len(frame.suffix)]
			matched = true
			break
		}
		if !matched {
			return input, false
		}
	}
	// Do not partly unwrap a deeper or unrecognized nested envelope.
	return input, false
}

// ProjectExecHistoryForGPT changes only a delivery copy of known local exec
// frames. Call IDs, names, namespaces, schemas and real receipts are untouched.
// Non-GPT destinations and ordinary strings mentioning our brand are unchanged.
func ProjectExecHistoryForGPT(body []byte, models ...string) ([]byte, error) {
	if responsesHistoryTargetFamily(models) != "gpt" {
		return body, nil
	}
	return projectExecHistory(body)
}

func projectExecHistory(body []byte) ([]byte, error) {
	original := body
	validated := false
	for i, item := range gjson.GetBytes(original, "input").Array() {
		switch item.Get("name").String() {
		case "exec", "functions.exec", "functions__exec", "client__exec":
		default:
			continue
		}
		field := "input"
		switch item.Get("type").String() {
		case "custom_tool_call":
		case "function_call":
			field = "arguments"
		default:
			continue
		}
		value := item.Get(field)
		if value.Type != gjson.String {
			continue
		}
		projected, changed := unwrapExecHistory(value.String())
		if !changed && field == "arguments" && gjson.Valid(value.String()) {
			args := gjson.Parse(value.String())
			if args.IsObject() && args.Get("input").Type == gjson.String {
				var inner string
				inner, changed = unwrapExecHistory(args.Get("input").String())
				if changed {
					if err := common.ValidateJSONNoDuplicateObjectKeys([]byte(value.String())); err != nil {
						return nil, err
					}
					var err error
					projected, err = sjson.Set(value.String(), "input", inner)
					if err != nil {
						return nil, err
					}
				}
			}
		}
		if !changed {
			continue
		}
		if !validated {
			if err := common.ValidateJSONNoDuplicateObjectKeys(original); err != nil {
				return nil, err
			}
			validated = true
		}
		var err error
		body, err = sjson.SetBytes(body, "input."+strconv.Itoa(i)+"."+field, projected)
		if err != nil {
			return nil, err
		}
	}
	return body, nil
}
