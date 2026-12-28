// Rules shared with Linux c25ad788 / image_verification_codec.go.
// Windows uses the existing fixed PNG/JPEG codec and native bounded reads.
package main

import (
	"bytes"
	"encoding/json"
	"math/big"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

const ImageVerificationSpecBudget = 64 * 1024
const ImageVerificationResultBudget = 256 * 1024
const imageVerificationTotalBytes = 256 * 1024 * 1024
const imageVerificationTotalPixels = 64 * 1024 * 1024

// Numbers have the same mathematical-integer meaning on the Go and JS ports.
// In particular 1e0 is accepted, but null, fractions and unsafe integers are not.
type imageVerificationInteger int64

func (n *imageVerificationInteger) UnmarshalJSON(raw []byte) error {
	if len(raw) == 0 || len(raw) > 128 || raw[0] == '"' || bytes.Equal(raw, []byte("null")) {
		return errTeamVerificationProtocol
	}
	if at := bytes.IndexAny(raw, "eE"); at >= 0 {
		exponent, err := strconv.Atoi(string(raw[at+1:]))
		if err != nil || exponent < -64 || exponent > 64 {
			return errTeamVerificationProtocol
		}
	}
	v, ok := new(big.Rat).SetString(string(raw))
	if !ok || !v.IsInt() || !v.Num().IsInt64() {
		return errTeamVerificationProtocol
	}
	value := v.Num().Int64()
	if value < -9007199254740991 || value > 9007199254740991 {
		return errTeamVerificationProtocol
	}
	*n = imageVerificationInteger(value)
	return nil
}

type imageVerificationAsset struct {
	AssetID string `json:"asset_id"`
	Path    string `json:"path"`
}
type imageVerificationRule struct {
	CheckID  string          `json:"check_id"`
	AssetID  string          `json:"asset_id"`
	Kind     string          `json:"kind"`
	Expected json.RawMessage `json:"expected"`
}
type imageVerificationCoverage struct {
	AcceptanceID string   `json:"acceptance_id"`
	Kind         string   `json:"kind"`
	CheckIDs     []string `json:"check_ids"`
}
type imageVerificationSpec struct {
	Schema      string                      `json:"schema"`
	Assets      []imageVerificationAsset    `json:"asset_list"`
	Checks      []imageVerificationRule     `json:"checks"`
	Coverage    []imageVerificationCoverage `json:"coverage"`
	VisualScope json.RawMessage             `json:"visual_scope,omitempty"`
}
type imageVerificationExpected struct {
	Width    imageVerificationInteger `json:"width"`
	Height   imageVerificationInteger `json:"height"`
	MimeType string                   `json:"mime_type"`
	MaxBytes imageVerificationInteger `json:"max_bytes"`
	Mode     string                   `json:"mode"`
}

// This common path subset deliberately does not change existing tool paths.
func validImageVerificationPath(value string) bool {
	if !utf8.ValidString(value) || len(value) == 0 || len(value) > 512 || path.Clean(value) != value || strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\\:\x00*?<>|\"") {
		return false
	}
	for _, r := range value {
		if r < 32 || r == 127 {
			return false
		}
	}
	for _, part := range strings.Split(value, "/") {
		lower := strings.ToLower(part)
		if part == "." || part == ".." || part == "" || strings.TrimRight(part, " .") != part || lower == ".git" || lower == ".aiopentool" || strings.HasPrefix(lower, ".team-") {
			return false
		}
		stem := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
			return false
		}
	}
	return true
}

func parseImageVerificationExpected(rule imageVerificationRule) (imageVerificationExpected, error) {
	var v imageVerificationExpected
	var fields map[string]json.RawMessage
	if decodeTeamVerificationStrict(rule.Expected, &v) != nil || json.Unmarshal(rule.Expected, &fields) != nil || fields == nil {
		return v, errTeamVerificationProtocol
	}
	keys := []string{}
	switch rule.Kind {
	case "dimensions":
		keys = []string{"width", "height"}
		if v.Width < 1 || v.Height < 1 || v.Width > teamVerificationSideBudget || v.Height > teamVerificationSideBudget || int64(v.Width)*int64(v.Height) > teamImagePixelLimit {
			return v, errTeamVerificationProtocol
		}
	case "mime":
		keys = []string{"mime_type"}
		if v.MimeType != "image/png" && v.MimeType != "image/jpeg" {
			return v, errTeamVerificationProtocol
		}
	case "max_bytes":
		keys = []string{"max_bytes"}
		if v.MaxBytes < 1 || v.MaxBytes > teamImageFileLimit {
			return v, errTeamVerificationProtocol
		}
	case "alpha":
		keys = []string{"mode"}
		if v.Mode != "opaque" && v.Mode != "has_transparency" {
			return v, errTeamVerificationProtocol
		}
	default:
		return v, errTeamVerificationProtocol
	}
	if len(fields) != len(keys) {
		return v, errTeamVerificationProtocol
	}
	for _, key := range keys {
		if fields[key] == nil || bytes.Equal(fields[key], []byte("null")) {
			return v, errTeamVerificationProtocol
		}
	}
	return v, nil
}

func parseImageVerificationSpec(body string) (imageVerificationSpec, error) {
	var s imageVerificationSpec
	if len(body) == 0 || len(body) > ImageVerificationSpecBudget || decodeTeamVerificationStrict([]byte(body), &s) != nil || validateImageVerificationSpecVersion([]byte(body), s) != nil || len(s.Assets) < 1 || len(s.Assets) > 32 || len(s.Checks) < 1 || len(s.Checks) > 128 || len(s.Coverage) < 1 || len(s.Coverage) > 128 {
		return s, errTeamVerificationProtocol
	}
	assets, paths, checks, covered, ids := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, a := range s.Assets {
		if !teamVerificationContextID(a.AssetID) || !validImageVerificationPath(a.Path) || assets[a.AssetID] || paths[strings.ToLower(a.Path)] {
			return s, errTeamVerificationProtocol
		}
		assets[a.AssetID], paths[strings.ToLower(a.Path)] = true, true
	}
	used := map[string]bool{}
	for _, c := range s.Checks {
		if !teamVerificationContextID(c.CheckID) || checks[c.CheckID] || !assets[c.AssetID] {
			return s, errTeamVerificationProtocol
		}
		if _, err := parseImageVerificationExpected(c); err != nil {
			return s, err
		}
		checks[c.CheckID], used[c.AssetID] = true, true
	}
	if len(used) != len(assets) {
		return s, errTeamVerificationProtocol
	}
	for _, c := range s.Coverage {
		if !teamVerificationContextID(c.AcceptanceID) || ids[c.AcceptanceID] || c.Kind != "machine_image_v1" || len(c.CheckIDs) < 1 || len(c.CheckIDs) > len(checks) {
			return s, errTeamVerificationProtocol
		}
		ids[c.AcceptanceID] = true
		seen := map[string]bool{}
		for _, id := range c.CheckIDs {
			if !checks[id] || seen[id] {
				return s, errTeamVerificationProtocol
			}
			seen[id], covered[id] = true, true
		}
	}
	if len(covered) != len(checks) {
		return s, errTeamVerificationProtocol
	}
	return s, nil
}

type imageVerificationFileResult struct {
	AssetID  string                `json:"asset_id"`
	Path     string                `json:"path"`
	Status   string                `json:"status"`
	Reason   string                `json:"reason_code"`
	Observed *teamImageDecodedFact `json:"observed"`
}
type imageVerificationCheckResult struct {
	CheckID  string          `json:"check_id"`
	AssetID  string          `json:"asset_id"`
	Kind     string          `json:"kind"`
	Expected json.RawMessage `json:"expected"`
	Actual   json.RawMessage `json:"actual"`
	Status   string          `json:"status"`
	Reason   string          `json:"reason_code"`
}
type imageVerificationFacts struct {
	Schema        string                         `json:"schema"`
	BindingDigest string                         `json:"binding_digest"`
	SpecPath      string                         `json:"spec_path"`
	SpecSHA256    string                         `json:"spec_sha256"`
	SubmissionID  string                         `json:"submission_id"`
	CoverageIDs   []string                       `json:"coverage_ids"`
	Files         []imageVerificationFileResult  `json:"files"`
	Checks        []imageVerificationCheckResult `json:"checks"`
	Status        string                         `json:"status"`
}

func imageVerificationCompare(rule imageVerificationRule, file imageVerificationFileResult) imageVerificationCheckResult {
	c := imageVerificationCheckResult{CheckID: rule.CheckID, AssetID: rule.AssetID, Kind: rule.Kind, Expected: bytes.Clone(rule.Expected), Status: file.Status, Reason: file.Reason}
	if file.Status != "pass" || file.Observed == nil {
		return c
	}
	v, _ := parseImageVerificationExpected(rule)
	f, pass := file.Observed, false
	var actual any
	switch rule.Kind {
	case "dimensions":
		actual = map[string]int{"width": f.Width, "height": f.Height}
		pass = int64(v.Width) == int64(f.Width) && int64(v.Height) == int64(f.Height)
	case "mime":
		actual = map[string]string{"mime_type": f.MIME}
		pass = v.MimeType == f.MIME
	case "max_bytes":
		actual = map[string]int{"max_bytes": f.Size}
		pass = int64(f.Size) <= int64(v.MaxBytes)
	case "alpha":
		mode := "opaque"
		if f.Transparent {
			mode = "has_transparency"
		}
		actual = map[string]string{"mode": mode}
		pass = v.Mode == mode
	}
	c.Actual, _ = json.Marshal(actual)
	if !pass {
		c.Status, c.Reason = "fail", "rule_mismatch"
	}
	return c
}

func imageVerificationWorse(a, b string) string {
	rank := map[string]int{"pass": 0, "inconclusive": 1, "blocked": 2, "fail": 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}
