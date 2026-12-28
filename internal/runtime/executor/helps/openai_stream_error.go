package helps

import (
	"bytes"

	"github.com/tidwall/gjson"
)

// OpenAIStreamErrorPayload returns the original error JSON, retaining unknown
// fields. It only recognizes protocol errors, not generated text about errors.
func OpenAIStreamErrorPayload(line []byte) []byte {
	line = bytes.TrimSpace(line)
	if !bytes.HasPrefix(line, []byte("data:")) {
		return nil
	}
	payload := bytes.TrimSpace(line[len("data:"):])
	if !gjson.ValidBytes(payload) {
		return nil
	}
	value := gjson.ParseBytes(payload)
	if !value.IsObject() {
		return nil
	}
	problem := value.Get("error")
	if value.Get("type").String() == "error" || problem.IsObject() ||
		(problem.Type == gjson.String && problem.String() != "") {
		return payload
	}
	return nil
}
