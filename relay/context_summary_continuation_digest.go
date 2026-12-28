package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

// typed-json-sha256-v1 hashes the actual measurement value, independently of
// JSON key ordering/escaping or Go/JavaScript number formatting. Numbers use
// finite IEEE754 float64 big-endian hex; negative zero is canonical zero.
// Lengths count UTF8 bytes. Object keys sort by UTF8 bytes, without Unicode
// normalization. PC verifies this digest against its retained full envelope.
func continuationFitEnvelopeDigest(raw []byte) (string, error) {
	if !continuationFitValidUnicode(raw) {
		return "", errors.New("continuation_fit_invalid_unicode")
	}
	var value any
	if err := common.DecodeJsonStrict(raw, &value); err != nil {
		return "", err
	}
	hash := sha256.New()
	if err := writeContinuationFitValue(hash, value); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func writeContinuationFitValue(out io.Writer, value any) error {
	switch value := value.(type) {
	case nil:
		_, _ = io.WriteString(out, "n")
	case bool:
		if value {
			_, _ = io.WriteString(out, "t")
		} else {
			_, _ = io.WriteString(out, "f")
		}
	case json.Number:
		number, err := strconv.ParseFloat(string(value), 64)
		if err != nil || math.IsInf(number, 0) || math.IsNaN(number) {
			return errors.New("continuation_fit_invalid_number")
		}
		if number == 0 {
			number = 0
		}
		_, _ = fmt.Fprintf(out, "d%016x", math.Float64bits(number))
	case string:
		_, _ = fmt.Fprintf(out, "s%d:", len(value))
		_, _ = io.WriteString(out, value)
	case []any:
		_, _ = fmt.Fprintf(out, "a%d:", len(value))
		for _, item := range value {
			if err := writeContinuationFitValue(out, item); err != nil {
				return err
			}
		}
	case map[string]any:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		_, _ = fmt.Fprintf(out, "o%d:", len(keys))
		for _, key := range keys {
			if err := writeContinuationFitValue(out, key); err != nil {
				return err
			}
			if err := writeContinuationFitValue(out, value[key]); err != nil {
				return err
			}
		}
	default:
		return errors.New("continuation_fit_invalid_json_type")
	}
	return nil
}

// Go's JSON decoder replaces malformed Unicode. Reject it before decoding so
// two different malformed strings cannot silently share a measurement digest.
func continuationFitValidUnicode(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	quoted := false
	for i := 0; i < len(raw); i++ {
		if raw[i] == '"' {
			quoted = !quoted
			continue
		}
		if !quoted || raw[i] != '\\' {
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
		code, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if code >= 0xdc00 && code <= 0xdfff {
			return false
		}
		if code < 0xd800 || code > 0xdbff {
			continue
		}
		if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}
