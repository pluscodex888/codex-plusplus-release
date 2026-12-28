package claudeprotocol

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const CompactionBeta = "compact-2026-09-04"

// IsCompactionBlock recognizes the Claude shape only. The upstream remains
// responsible for authenticating the signature against its exact content.
func IsCompactionBlock(block gjson.Result) bool {
	content, signature := block.Get("content"), block.Get("signature")
	return block.IsObject() && block.Get("type").String() == "compaction" &&
		content.Type == gjson.String && strings.TrimSpace(content.String()) != "" &&
		signature.Type == gjson.String && strings.TrimSpace(signature.String()) != "" &&
		!block.Get("encrypted_content").Exists() && !block.Get("encrypted_reasoning").Exists()
}

// ValidateCompactionInput only validates identifiable Claude candidates. GPT
// encrypted checkpoints and unrelated unknown history formats keep their own
// validation contracts. No signature is authenticated or generated here.
func ValidateCompactionInput(body []byte) error {
	for _, block := range gjson.GetBytes(body, "input").Array() {
		if block.Get("type").String() != "compaction" {
			continue
		}
		candidate := block.Get("signature").Exists() || block.Get("content").Exists() && !block.Get("encrypted_content").Exists() && !block.Get("encrypted_reasoning").Exists()
		if candidate && !IsCompactionBlock(block) {
			return fmt.Errorf("claude_compaction_block_invalid")
		}
	}
	return nil
}

// ProjectReadableCompactions derives foreign-provider history from the actual
// readable content already supplied by the caller. It reads no body mirror and
// grants no source/permission authority. Other items remain byte-preserved.
func ProjectReadableCompactions(body []byte) ([]byte, error) {
	if err := ValidateCompactionInput(body); err != nil {
		return body, err
	}
	out := body
	for index, block := range gjson.GetBytes(body, "input").Array() {
		if !IsCompactionBlock(block) {
			continue
		}
		message := []byte(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":""}]}`)
		message, err := sjson.SetBytes(message, "content.0.text", block.Get("content").String())
		if err != nil {
			return body, err
		}
		out, err = sjson.SetRawBytes(out, fmt.Sprintf("input.%d", index), message)
		if err != nil {
			return body, err
		}
	}
	return out, nil
}

func NeedsCompactionBeta(body []byte) bool {
	root := gjson.ParseBytes(body)
	if root.Get("compaction").Exists() {
		return true
	}
	for _, message := range root.Get("messages").Array() {
		for _, block := range message.Get("content").Array() {
			if block.Get("type").String() == "compaction" {
				return true
			}
		}
	}
	return false
}
