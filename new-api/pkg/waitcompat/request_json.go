// Request-only codec synchronized from CPA clientcompat; see the shared wait-request-v1 fixtures.
// Package clientcompat projects explicitly negotiated client protocol shapes.
// It does not execute tools, change user model selection, or own source history.
package waitcompat

import (
	"bytes"
	"encoding/json"
	"io"
	"sort"
	"unicode/utf8"
)

const maxProjectionBytes = 16 << 20

type field struct {
	start, end int
	raw        []byte
}

type edit struct {
	start, end int
	value      []byte
}

// Check decoded keys, including escaped aliases, before any field lookup.
// json.Number avoids losing integer precision during structural validation.
func uniqueJSON(raw []byte) bool {
	if len(raw) == 0 || len(raw) > maxProjectionBytes || !utf8.Valid(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !uniqueValue(d, 0) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

func uniqueValue(d *json.Decoder, depth int) bool {
	if depth > 64 {
		return false
	}
	token, err := d.Token()
	if err != nil {
		return false
	}
	delimiter, compound := token.(json.Delim)
	if !compound {
		return true
	}
	switch delimiter {
	case '{':
		seen := make(map[string]bool)
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
			if !uniqueValue(d, depth+1) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}')
	case '[':
		for d.More() {
			if !uniqueValue(d, depth+1) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim(']')
	default:
		return false
	}
}

func object(raw []byte) (map[string]field, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	begin, err := d.Token()
	if err != nil || begin != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]field)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return nil, false
		}
		if _, exists := fields[name]; exists {
			return nil, false
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, false
		}
		end := int(d.InputOffset())
		fields[name] = field{start: end - len(value), end: end, raw: value}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') {
		return nil, false
	}
	_, err = d.Token()
	return fields, err == io.EOF
}

func array(raw []byte) ([]field, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	begin, err := d.Token()
	if err != nil || begin != json.Delim('[') {
		return nil, false
	}
	var values []field
	for d.More() {
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, false
		}
		end := int(d.InputOffset())
		values = append(values, field{start: end - len(value), end: end, raw: value})
	}
	end, err := d.Token()
	if err != nil || end != json.Delim(']') {
		return nil, false
	}
	_, err = d.Token()
	return values, err == io.EOF
}

func text(value field) (string, bool) {
	var out string
	if len(value.raw) == 0 || value.raw[0] != '"' || json.Unmarshal(value.raw, &out) != nil {
		return "", false
	}
	return out, true
}

func isText(value field, expected string) bool {
	got, ok := text(value)
	return ok && got == expected
}

func splice(raw []byte, changes []edit) []byte {
	if len(changes) == 0 {
		return raw
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].start < changes[j].start })
	var out bytes.Buffer
	start := 0
	for _, change := range changes {
		if change.start < start || change.end < change.start || change.end > len(raw) {
			return raw
		}
		out.Write(raw[start:change.start])
		out.Write(change.value)
		start = change.end
	}
	out.Write(raw[start:])
	return out.Bytes()
}

func replace(value field, raw []byte) edit {
	return edit{start: value.start, end: value.end, value: raw}
}
