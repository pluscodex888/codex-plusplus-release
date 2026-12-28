package helps

import (
	"bytes"

	"github.com/tidwall/gjson"
)

// ClaudeStreamErrorPayload identifies a real upstream SSE error and returns its
// original JSON, including provider codes, retry hints and correlation IDs.
// Text containing the word "error" is not an error event.
func ClaudeStreamErrorPayload(line []byte) []byte {
	line = bytes.TrimSpace(line)
	if !bytes.HasPrefix(line, []byte("data:")) {
		return nil
	}
	payload := bytes.TrimSpace(line[len("data:"):])
	if !gjson.ValidBytes(payload) || gjson.GetBytes(payload, "type").String() != "error" {
		return nil
	}
	return payload
}
