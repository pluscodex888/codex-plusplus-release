package nativehistory

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// Bounds and decoded-key uniqueness match the independent New API projector.
// Unknown members are checked by each typed decoder, not silently discarded.
func validateGapJSON(raw []byte) error {
	return validateGapJSONBounded(raw, MaxBodyBytes)
}

func validateGapJSONBounded(raw []byte, maxBytes int) error {
	if len(raw) > maxBytes || !utf8.Valid(raw) {
		return ErrRejected
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 64 {
			return ErrRejected
		}
		token, err := d.Token()
		if err != nil {
			return ErrRejected
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				key, err := d.Token()
				if err != nil {
					return ErrRejected
				}
				name, ok := key.(string)
				if !ok || seen[name] {
					return ErrRejected
				}
				seen[name] = true
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for d.More() {
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
		default:
			return ErrRejected
		}
		end, err := d.Token()
		if err != nil || (delim == '{' && end != json.Delim('}')) || (delim == '[' && end != json.Delim(']')) {
			return ErrRejected
		}
		return nil
	}
	if err := walk(0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrRejected
	}
	return nil
}

func decodeGapJSON(raw []byte, target any) error {
	if err := validateGapJSON(raw); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return ErrRejected
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return ErrRejected
	}
	return nil
}
