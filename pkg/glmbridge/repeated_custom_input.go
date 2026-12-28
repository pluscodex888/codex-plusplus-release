package glmbridge

import (
	"encoding/json"
	"io"
	"strings"
)

func (c *Codec) acceptsRepeatedCustomInput(wire, arguments string) bool {
	if c == nil {
		return false
	}
	record, known := c.byWire[wire]
	if !known || record.Kind != "custom" {
		return false
	}
	_, identical := repeatedCustomInput(arguments)
	return identical
}

// repeatedCustomInput accepts only an otherwise valid object consisting entirely
// of repeated input strings with identical decoded bytes. It must never choose
// between conflicting commands or relax validation of arbitrary JSON objects.
func repeatedCustomInput(arguments string) (string, bool) {
	decoder := json.NewDecoder(strings.NewReader(arguments))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return "", false
	}
	var input string
	count := 0
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil || key != "input" {
			return "", false
		}
		value, err := decoder.Token()
		text, ok := value.(string)
		if err != nil || !ok || count > 0 && text != input {
			return "", false
		}
		input = text
		count++
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') || count < 2 {
		return "", false
	}
	_, err = decoder.Token()
	return input, err == io.EOF
}
