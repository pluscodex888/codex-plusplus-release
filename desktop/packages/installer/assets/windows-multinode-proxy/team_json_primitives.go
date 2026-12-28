package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"unicode/utf8"
)

var errTeamVerificationProtocol = errors.New("team_image_verification_input_invalid")

// encoding/json replaces isolated escaped UTF-16 surrogates. Reject them so
// the bytes written are exactly the content authorized by the host.
func teamFixedWriteUnicode(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) {
			return false
		}
		if raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return false
		}
		n, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if n >= 0xDC00 && n <= 0xDFFF {
			return false
		}
		if n >= 0xD800 && n <= 0xDBFF {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return false
			}
			low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if err != nil || low < 0xDC00 || low > 0xDFFF {
				return false
			}
			i += 6
		}
	}
	return true
}

// Reject duplicate decoded JSON keys before normal typed decoding. UseNumber
// ensures numeric tokens reach the exact rational integer validators unchanged.
func decodeTeamVerificationStrict(raw []byte, out interface{}) error {
	if !utf8.Valid(raw) || len(raw) == 0 {
		return errTeamVerificationProtocol
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var visit func(int) error
	visit = func(depth int) error {
		if depth > 64 {
			return errTeamVerificationProtocol
		}
		t, err := d.Token()
		if err != nil {
			return err
		}
		delim, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				k, e := d.Token()
				if e != nil {
					return e
				}
				key, ok := k.(string)
				if !ok || seen[key] {
					return errTeamVerificationProtocol
				}
				seen[key] = true
				if e = visit(depth + 1); e != nil {
					return e
				}
			}
			end, e := d.Token()
			if e != nil || end != json.Delim('}') {
				return errTeamVerificationProtocol
			}
		case '[':
			for d.More() {
				if e := visit(depth + 1); e != nil {
					return e
				}
			}
			end, e := d.Token()
			if e != nil || end != json.Delim(']') {
				return errTeamVerificationProtocol
			}
		default:
			return errTeamVerificationProtocol
		}
		return nil
	}
	if visit(0) != nil {
		return errTeamVerificationProtocol
	}
	if _, err := d.Token(); err != io.EOF {
		return errTeamVerificationProtocol
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil {
		return errTeamVerificationProtocol
	}
	return nil
}

// Shared fixed operation digest grammar; kept identical for all callers.
func teamImageOperationKey(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Shared by bridge control and native handoff CAS; wire budget is unchanged.
const bridgeTeamControlBodyLimit = 4 << 20
