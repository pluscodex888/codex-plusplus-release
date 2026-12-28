package service

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// These are synthetic serialization fixtures only. They do not establish any
// database authority, file provenance, actual pixels or semantic acceptance.
func pixelWireExample(t *testing.T) (teamVisualPixelBinding, teamVisualPixelResult, []byte, string) {
	t.Helper()
	raw, err := os.ReadFile("testdata/visual-pixel-wire-v1/examples.json")
	require.NoError(t, err)
	require.Equal(t, "a07814b0c01f26819cbb4a7d1d835ea3126f9bd26e3e4e7f39172ef714d07b52", TeamBytesDigest(raw))
	var example struct {
		Binding string                `json:"binding_canonical"`
		Digest  string                `json:"binding_digest"`
		Result  teamVisualPixelResult `json:"result"`
	}
	require.NoError(t, json.Unmarshal(raw, &example))
	require.Equal(t, example.Digest, TeamBytesDigest([]byte(example.Binding)))
	parsed, err := parseTeamVisualPixelBinding([]byte(example.Binding))
	require.NoError(t, err)
	return *parsed, example.Result, []byte(example.Binding), example.Digest
}

func pixelWireJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	return raw
}

func pixelWireBindingJSON(t *testing.T, value teamVisualPixelBinding) []byte {
	t.Helper()
	raw, err := canonicalTeamVisualPixelBinding(value)
	require.NoError(t, err)
	return raw
}

func TestTeamVisualPixelsWireRawJSON(t *testing.T) {
	_, base, _, _ := pixelWireExample(t)
	raw := pixelWireJSON(t, base)
	needle := []byte(`"compared_pixels":1`)
	require.Equal(t, 1, bytes.Count(raw, needle))
	for _, token := range []string{"1", "1.0", "1e0", "10e-1"} {
		t.Run("exact_"+token, func(t *testing.T) {
			var result teamVisualPixelResult
			input := bytes.Replace(raw, needle, []byte(`"compared_pixels":`+token), 1)
			require.NoError(t, decodeTeamVisualPixelJSON(input, teamVisualPixelResultLimit, &result))
			require.Equal(t, int64(1), result.Facts.Comparison.ComparedPixels)
		})
	}
	for name, token := range map[string]string{
		"fraction_rounding": "1.0000000000000001", "unsafe_integer": "9007199254740993",
		"negative_unsafe": "-9007199254740993", "large_exponent": "1e65", "long_number": "1" + strings.Repeat("0", 128),
	} {
		t.Run(name, func(t *testing.T) {
			var result teamVisualPixelResult
			input := bytes.Replace(raw, needle, []byte(`"compared_pixels":`+token), 1)
			require.Error(t, decodeTeamVisualPixelJSON(input, teamVisualPixelResultLimit, &result))
		})
	}
	for name, input := range map[string][]byte{
		"duplicate_key": []byte(`{"value":"a","value":"a"}`),
		"unknown_field": []byte(`{"value":"a","extra":true}`),
		"missing_field": []byte(`{}`), "scalar_null": []byte(`{"value":null}`),
		"unpaired_surrogate": []byte(`{"value":"\ud800"}`),
		"invalid_utf8":       append(append([]byte(`{"value":"`), 0xff), []byte(`"}`)...),
	} {
		t.Run(name, func(t *testing.T) {
			var output struct {
				Value string `json:"value"`
			}
			require.Error(t, decodeTeamVisualPixelJSON(input, 1024, &output))
		})
	}
}

func TestTeamVisualPixelsWireBindingBranches(t *testing.T) {
	for _, branch := range []string{"direct", "lead", "replay"} {
		t.Run(branch, func(t *testing.T) {
			b, _, _, _ := pixelWireExample(t)
			switch branch {
			case "lead":
				b.Scope.RoleKey = "lead_art"
				b.Actual.Access = "accepted_dependency"
				b.ReviewTarget = nil
				b.AcceptanceRules = []teamVisualPixelAcceptanceRule{}
			case "replay":
				b.ReviewTarget.TaskID = strings.Repeat("d", 32)
				b.ReviewTarget.RoleKey = "lead_art"
				b.ReplayOrigin = &teamVisualPixelReplayOrigin{OperationID: strings.Repeat("e", 32), BindingDigest: strings.Repeat("b", 64), ResultDigest: strings.Repeat("c", 64)}
			}
			_, err := parseTeamVisualPixelBinding(pixelWireBindingJSON(t, b))
			require.NoError(t, err)
		})
	}
	for name, mutate := range map[string]func(*teamVisualPixelBinding){
		"short_workspace_binding":  func(b *teamVisualPixelBinding) { b.Scope.BindingID = strings.Repeat("a", 32) },
		"different_origin_receipt": func(b *teamVisualPixelBinding) { b.SpecOrigin.ContextReceiptID = strings.Repeat("d", 32) },
		"same_role":                func(b *teamVisualPixelBinding) { b.Actual.RoleKey = b.Scope.RoleKey },
		"same_task":                func(b *teamVisualPixelBinding) { b.Actual.TaskID = b.Scope.TaskID },
		"missing_review":           func(b *teamVisualPixelBinding) { b.ReviewTarget = nil },
		"wrong_review_role":        func(b *teamVisualPixelBinding) { b.ReviewTarget.RoleKey = "lead_art" },
		"wrong_acceptance_owner":   func(b *teamVisualPixelBinding) { b.Actual.AcceptanceOwner = "lead_art" },
		"wrong_spec_body":          func(b *teamVisualPixelBinding) { b.Spec.Body += " " },
		"extra_rule":               func(b *teamVisualPixelBinding) { b.AcceptanceRules = append(b.AcceptanceRules, b.AcceptanceRules[0]) },
		"wrong_check":              func(b *teamVisualPixelBinding) { b.AcceptanceRules[0].CheckIDs = []string{"dimensions"} },
		"nullable_array":           func(b *teamVisualPixelBinding) { b.AcceptanceRules = nil },
		"sha_trailing_lf":          func(b *teamVisualPixelBinding) { b.Reference.SHA256 += "\n" },
		"id_trailing_lf":           func(b *teamVisualPixelBinding) { b.Reference.StateID += "\n" },
		"path_c1":                  func(b *teamVisualPixelBinding) { b.Reference.Path = "assets/\u0085a.png" },
		"path_reserved":            func(b *teamVisualPixelBinding) { b.Reference.Path = "assets/CON.png" },
		"path_escape":              func(b *teamVisualPixelBinding) { b.Reference.Path = "../a.png" },
	} {
		t.Run(name, func(t *testing.T) {
			b, _, _, _ := pixelWireExample(t)
			mutate(&b)
			_, err := parseTeamVisualPixelBinding(pixelWireBindingJSON(t, b))
			require.Error(t, err)
		})
	}
}

func TestTeamVisualPixelsWireResultIntegrity(t *testing.T) {
	for name, mutate := range map[string]func(*teamVisualPixelResult){
		"wrong_binding":          func(r *teamVisualPixelResult) { r.Facts.BindingDigest = strings.Repeat("f", 64) },
		"missing_row":            func(r *teamVisualPixelResult) { r.Facts.Comparison.RowDiffPixels = []int64{} },
		"row_exceeds_width":      func(r *teamVisualPixelResult) { r.Facts.Comparison.RowDiffPixels = []int64{2} },
		"incomplete_scan":        func(r *teamVisualPixelResult) { r.Facts.Comparison.ComparedPixels = 0 },
		"inconsistent_equal":     func(r *teamVisualPixelResult) { r.Facts.Comparison.Equal = false },
		"wrong_pixels_sha":       func(r *teamVisualPixelResult) { r.Facts.Comparison.ActualPixelsSHA256 = strings.Repeat("e", 64) },
		"unobserved_ready":       func(r *teamVisualPixelResult) { r.Facts.Reference.Observed = nil },
		"expected_as_observed":   func(r *teamVisualPixelResult) { r.Facts.Actual.Observed.SHA256 = strings.Repeat("b", 64) },
		"inconsistent_max_delta": func(r *teamVisualPixelResult) { r.Facts.Comparison.MaxDelta = 1 },
		"false_truncation":       func(r *teamVisualPixelResult) { r.Facts.Comparison.SpansTruncated = true },
		"masked_difference":      func(r *teamVisualPixelResult) { r.Facts.Comparison.DiffPixels = 1 },
		"blocked_with_comparison": func(r *teamVisualPixelResult) {
			r.Facts.Actual.Status = "blocked"
			r.Facts.Actual.ReasonCode = "asset_missing"
			r.Facts.Actual.Observed = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, r, _, d := pixelWireExample(t)
			mutate(&r)
			_, err := parseTeamVisualPixelResult(pixelWireJSON(t, r), b, d)
			require.Error(t, err)
		})
	}
	for _, claim := range []string{"test_outcome", "acceptance_ids"} {
		t.Run("root_claim_"+claim, func(t *testing.T) {
			b, r, _, d := pixelWireExample(t)
			raw := pixelWireJSON(t, r)
			var fields map[string]any
			require.NoError(t, json.Unmarshal(raw, &fields))
			fields[claim] = "pass"
			_, err := parseTeamVisualPixelResult(pixelWireJSON(t, fields), b, d)
			require.Error(t, err)
		})
	}
	for _, state := range []string{"equal", "different", "blocked", "inconclusive"} {
		t.Run("complete_"+state, func(t *testing.T) {
			b, r, _, d := pixelWireExample(t)
			switch state {
			case "different":
				r.Facts.Status = "different"
				r.Facts.ReasonCode = "pixels_differ"
				c := r.Facts.Comparison
				c.DiffPixels = 1
				c.RowDiffPixels = []int64{1}
				c.MaxDelta = 1
				c.Equal = false
				c.ActualPixelsSHA256 = strings.Repeat("e", 64)
				c.Spans = []teamVisualPixelSpan{{Y: 0, StartX: 0, EndX: 0}}
			case "blocked":
				r.Facts.Status = "blocked"
				r.Facts.ReasonCode = "asset_missing"
				r.Facts.Comparison = nil
				r.Facts.Actual.Status = "blocked"
				r.Facts.Actual.ReasonCode = "asset_missing"
				r.Facts.Actual.Observed = nil
			case "inconclusive":
				r.Facts.Status = "inconclusive"
				r.Facts.ReasonCode = "invalid_or_unsupported_png"
				r.Facts.Comparison = nil
			}
			facts, err := parseTeamVisualPixelResult(pixelWireJSON(t, r), b, d)
			require.NoError(t, err)
			require.Equal(t, state, facts.Status)
		})
	}
}
