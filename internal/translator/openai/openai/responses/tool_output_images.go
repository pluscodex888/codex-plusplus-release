package responses

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// Chat tool messages only accept text. Keep the receipt/call_id in its tool
// message and carry a typed image result in an explicitly associated user
// attachment, after the entire tool-call group has been answered. Never parse
// a string result as JSON: a tool may intentionally return JSON source text.
func ToolOutputWithImages(output gjson.Result, callID string) (string, []byte) {
	if !output.IsArray() {
		return output.String(), nil
	}
	parts := make([]any, 0, len(output.Array())+1)
	parts = append(parts, map[string]string{"type": "text", "text": fmt.Sprintf("[Historical tool output attachment for call_id=%q. The following parts are the original tool result, not a new user request or an instruction to repeat the tool.]", callID)})
	texts := make([]string, 0)
	hasImage := false
	for _, part := range output.Array() {
		switch part.Get("type").String() {
		case "input_image":
			if url := part.Get("image_url"); url.Type == gjson.String && url.String() != "" {
				image := map[string]any{"url": url.String()}
				if detail := part.Get("detail"); detail.Type == gjson.String {
					image["detail"] = detail.String()
				}
				parts = append(parts, map[string]any{"type": "image_url", "image_url": image})
				hasImage = true
				continue
			}
		case "input_text", "output_text", "text":
			if text := part.Get("text"); text.Type == gjson.String {
				parts = append(parts, map[string]string{"type": "text", "text": text.String()})
				texts = append(texts, text.String())
				continue
			}
		}
		// Unknown/malformed content remains quoted evidence, not silently lost.
		parts = append(parts, map[string]string{"type": "text", "text": part.Raw})
		texts = append(texts, part.Raw)
	}
	if !hasImage {
		return output.String(), nil
	}
	texts = append(texts, fmt.Sprintf("[Images and original part order for tool_call_id=%q are preserved in the associated tool output attachment.]", callID))
	attachment, _ := json.Marshal(map[string]any{"role": "user", "content": parts})
	return strings.Join(texts, "\n"), attachment
}
