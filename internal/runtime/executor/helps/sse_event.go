package helps

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// SSEEventDecoder joins data fields and preserves event names. It never searches
// request prompts or assistant text for errors, and ignores incomplete JSON.
type SSEEventDecoder struct {
	event string
	data  []byte
}

func (d *SSEEventDecoder) Push(line []byte) []byte {
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) == 0 {
		d.event, d.data = "", nil
		return nil
	}
	if bytes.HasPrefix(line, []byte("event:")) {
		d.event = strings.TrimSpace(string(line[6:]))
		return nil
	}
	if !bytes.HasPrefix(line, []byte("data:")) {
		return nil
	}
	part := bytes.TrimPrefix(line[5:], []byte(" "))
	// Preserve the legacy proxy retry wrapper, never arbitrary assistant text.
	if len(d.data) == 0 && bytes.HasPrefix(part, []byte("exceeded retry limit, last status:")) {
		return part
	}
	if len(d.data) > 0 {
		d.data = append(d.data, '\n')
	}
	d.data = append(d.data, part...)
	if !gjson.ValidBytes(d.data) {
		return nil
	}
	data := d.data
	d.data = nil
	if d.event != "" {
		kind := gjson.GetBytes(data, "type").String()
		if (d.event == "error" || d.event == "response.failed" || d.event == "response.error") && kind != "" && kind != "error" && !strings.HasPrefix(kind, "response.") && !gjson.GetBytes(data, "error_type").Exists() {
			data, _ = sjson.SetBytes(data, "error_type", kind)
		}
		data, _ = sjson.SetBytes(data, "type", d.event)
	}
	return data
}
