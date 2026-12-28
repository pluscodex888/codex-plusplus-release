package common

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

const historyDiagnosticLimit = 16 << 10

// HistoryDiagnostic is a bounded, credential-redacted copy for regression logs.
// The original byte count/digest identify the dropped value; Text is never raw.
type HistoryDiagnostic struct {
	Source    string `json:"source"`
	Available bool   `json:"available"`
	Bytes     int    `json:"original_bytes"`
	SHA256    string `json:"original_sha256,omitempty"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated"`
}

var historyPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
var historyAuth = regexp.MustCompile(`(?i)\b(?:Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+`)
var historySecretText = regexp.MustCompile(`(?i)(\b(?:authorization|proxy-authorization|cookie|set-cookie|password|passwd|api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|secret|token)\b["']?\s*[:=]\s*)(?:"(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*'|[^\s,;}&]+)`)
var historyToken = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{8,}|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)\b`)
var historyCookie = regexp.MustCompile(`(?im)(\b(?:set-cookie|cookie)\s*:\s*)[^\r\n]+`)

func historySecretField(key string) bool {
	key = strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
	switch key {
	case "authorization", "proxyauthorization", "cookie", "setcookie", "password", "passwd", "apikey", "key", "accesstoken", "refreshtoken", "idtoken", "token", "secret", "clientsecret", "privatekey", "credential", "credentials":
		return true
	}
	return false
}

func historyRedactText(value string) string {
	value = historyPrivateKey.ReplaceAllString(value, "[PRIVATE_KEY_REDACTED]")
	value = historyCookie.ReplaceAllString(value, "${1}[REDACTED]")
	value = historyAuth.ReplaceAllString(value, "[AUTH_REDACTED]")
	value = historySecretText.ReplaceAllString(value, "${1}[REDACTED]")
	return historyToken.ReplaceAllString(value, "[TOKEN_REDACTED]")
}

// Walk JSON tokens instead of decoding into a map: duplicate keys and exact
// numbers are useful when reproducing malformed history. Each duplicate secret
// field is redacted, including JSON encoded inside tool arguments/results.
func historyRedactJSON(raw []byte, depth int) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var out bytes.Buffer
	if err := historyWriteValue(decoder, &out, depth, false); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing diagnostic JSON")
	}
	return out.Bytes(), nil
}

func historyWriteValue(d *json.Decoder, out *bytes.Buffer, depth int, secret bool) error {
	if depth > 64 {
		return fmt.Errorf("diagnostic nesting limit")
	}
	if secret {
		// Consume tokens without materializing a second copy of a secret value.
		level := 0
		for {
			token, err := d.Token()
			if err != nil {
				return err
			}
			if delimiter, ok := token.(json.Delim); ok {
				if delimiter == '{' || delimiter == '[' {
					level++
				} else {
					level--
				}
			}
			if level == 0 {
				break
			}
		}
		out.WriteString(`"[REDACTED]"`)
		return nil
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	switch value := token.(type) {
	case json.Delim:
		out.WriteByte(byte(value))
		first := true
		for d.More() {
			if !first {
				out.WriteByte(',')
			}
			first = false
			isSecret := false
			if value == '{' {
				key, e := d.Token()
				if e != nil {
					return e
				}
				name, ok := key.(string)
				if !ok {
					return fmt.Errorf("invalid diagnostic key")
				}
				encoded, _ := Marshal(historyRedactText(name))
				out.Write(encoded)
				out.WriteByte(':')
				isSecret = historySecretField(name)
			}
			if err := historyWriteValue(d, out, depth+1, isSecret); err != nil {
				return err
			}
		}
		close, err := d.Token()
		if err != nil {
			return err
		}
		out.WriteByte(byte(close.(json.Delim)))
	case string:
		if json.Valid([]byte(value)) && (strings.HasPrefix(strings.TrimSpace(value), "{") || strings.HasPrefix(strings.TrimSpace(value), "[")) {
			nested, e := historyRedactJSON([]byte(value), depth+1)
			if e != nil {
				value = "[NESTED_DIAGNOSTIC_REDACTED]"
			} else {
				value = string(nested)
			}
		} else {
			value = historyRedactText(value)
		}
		encoded, _ := Marshal(value)
		out.Write(encoded)
	default:
		encoded, err := Marshal(value)
		if err != nil {
			return err
		}
		out.Write(encoded)
	}
	return nil
}

func NewHistoryDiagnostic(raw []byte, source string) HistoryDiagnostic {
	result := HistoryDiagnostic{Source: source, Available: raw != nil, Bytes: len(raw)}
	if raw == nil {
		return result
	}
	result.SHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	redacted, err := historyRedactJSON(raw, 0)
	if err != nil {
		// Non-JSON receipt contents can contain credentials too. A parse failure
		// must never fall back to logging its unvalidated original bytes.
		redacted = []byte(historyRedactText(string(raw)))
		if json.Valid(raw) {
			redacted = []byte("[DIAGNOSTIC_REDACTED: nesting limit]")
		}
	}
	if len(redacted) > historyDiagnosticLimit {
		redacted = redacted[:historyDiagnosticLimit]
		for !utf8.Valid(redacted) {
			redacted = redacted[:len(redacted)-1]
		}
		result.Truncated = true
	}
	result.Text = strings.ToValidUTF8(string(redacted), "�")
	return result
}

func NewHistoryFieldDiagnostic(raw []byte, field string) HistoryDiagnostic {
	result := NewHistoryDiagnostic(raw, "input_field")
	if historySecretField(field) && result.Available {
		result.Text = `"[REDACTED]"`
		result.Truncated = false
	}
	return result
}
