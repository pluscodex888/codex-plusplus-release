package service

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// These fixed wire examples prove serialization and consistency rules only.
// They cannot establish database authority, Begin, source pixels or UI fidelity.
func compositionWireExample(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("testdata/visual-composition-wire-v1/examples.json")
	require.NoError(t, err)
	require.Equal(t, "23e8f574d49d2b7e488cd55899b985967a89002dd8a3ba2ccb1e41f0bc9f2051", TeamBytesDigest(raw))
	var example map[string]any
	require.NoError(t, common.Unmarshal(raw, &example))
	return example
}

func compositionWireJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := common.Marshal(value)
	require.NoError(t, err)
	return raw
}

func compositionWireCanonical(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := canonicalTeamVisualPixelJSON(compositionWireJSON(t, value))
	require.NoError(t, err)
	return raw
}

func TestTeamVisualCompositionWireExamples(t *testing.T) {
	e := compositionWireExample(t)
	raw := []byte(e["recipe_raw"].(string))
	require.Equal(t, e["recipe_raw_sha256"], TeamBytesDigest(raw))
	_, err := parseTeamVisualCompositionRecipe(raw)
	require.NoError(t, err)
	bindingRaw := []byte(e["binding_raw"].(string))
	require.Equal(t, e["binding_digest"], TeamBytesDigest(bindingRaw))
	binding, err := parseTeamVisualCompositionBinding(bindingRaw)
	require.NoError(t, err)
	for _, key := range []string{"completed_result", "blocked_result"} {
		t.Run(key, func(t *testing.T) {
			_, err := parseTeamVisualCompositionResult(compositionWireJSON(t, e[key]), *binding, e["binding_digest"].(string))
			require.NoError(t, err)
		})
	}
	_, err = parseTeamVisualCompositionResult(compositionWireJSON(t, e["unknown_dispatch_existing_journal"]), *binding, e["binding_digest"].(string))
	require.Error(t, err, "generic unknown must never become completed composition facts")
}

func TestTeamVisualCompositionWireRecipeBoundaries(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"unapproved_claim":   func(r map[string]any) { r["approved"] = true },
		"missing_background": func(r map[string]any) { delete(r["canvas"].(map[string]any), "background_rgba") },
		"null_layers":        func(r map[string]any) { r["layers"] = nil },
		"duplicate_layer_id": func(r map[string]any) { a := r["layers"].([]any); r["layers"] = append(a, a[0]) },
		"too_many_layers": func(r map[string]any) {
			l := r["layers"].([]any)[0]
			a := make([]any, 33)
			for i := range a {
				a[i] = l
			}
			r["layers"] = a
		},
		"output_overwrites_source_casefold": func(r map[string]any) { r["output_path"] = "ASSETS/Layer.PNG" },
		"path_escape":                       func(r map[string]any) { r["output_path"] = "../out.png" },
		"reserved_device":                   func(r map[string]any) { r["output_path"] = "assets/CON.png" },
		"path_c1":                           func(r map[string]any) { r["output_path"] = "assets/\u0085.png" },
		"path_utf8_byte_budget":             func(r map[string]any) { r["output_path"] = "assets/" + strings.Repeat("图", 169) + ".png" },
		"canvas_pixel_budget":               func(r map[string]any) { c := r["canvas"].(map[string]any); c["width"], c["height"] = 8192, 8192 },
		"clip_outside_canvas":               func(r map[string]any) { r["layers"].([]any)[0].(map[string]any)["clip"].(map[string]any)["width"] = 5 },
		"fractional_position":               func(r map[string]any) { r["layers"].([]any)[0].(map[string]any)["x"] = 0.5 },
		"unsupported_transform":             func(r map[string]any) { r["layers"].([]any)[0].(map[string]any)["rotate"] = 90 },
	} {
		t.Run(name, func(t *testing.T) {
			r := compositionWireExample(t)["recipe"].(map[string]any)
			change(r)
			_, err := parseTeamVisualCompositionRecipe(compositionWireJSON(t, r))
			require.Error(t, err)
		})
	}
	raw := []byte(compositionWireExample(t)["recipe_raw"].(string))
	for name, invalid := range map[string][]byte{
		"duplicate_key":        bytes.Replace(raw, []byte(`"opacity":255`), []byte(`"opacity":255,"opacity":255`), 1),
		"rounded_fraction":     bytes.Replace(raw, []byte(`"opacity":255`), []byte(`"opacity":255.0000000000000001`), 1),
		"unsafe_integer":       bytes.Replace(raw, []byte(`"opacity":255`), []byte(`"opacity":9007199254740993`), 1),
		"unpaired_surrogate":   bytes.Replace(raw, []byte(`"background"`), []byte(`"\ud800"`), 1),
		"invalid_utf8":         append(append([]byte(nil), raw...), 0xff),
		"bom":                  append([]byte{0xef, 0xbb, 0xbf}, raw...),
		"over_raw_byte_budget": append(append([]byte(nil), raw...), bytes.Repeat([]byte(" "), 32769-len(raw))...),
	} {
		t.Run(name, func(t *testing.T) { _, err := parseTeamVisualCompositionRecipe(invalid); require.Error(t, err) })
	}
	// Budget is raw bytes, including whitespace, not map size after parsing.
	atLimit := append(append([]byte(nil), raw...), bytes.Repeat([]byte(" "), 32768-len(raw))...)
	_, err := parseTeamVisualCompositionRecipe(atLimit)
	require.NoError(t, err)
}

func TestTeamVisualCompositionWireBindingIntegrity(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"wrong_role": func(b map[string]any) { b["scope"].(map[string]any)["role_key"] = "art" },
		"wrong_receipt": func(b map[string]any) {
			b["recipe_origin"].(map[string]any)["context_receipt_id"] = strings.Repeat("a", 32)
		},
		"wrong_recipe_input":        func(b map[string]any) { b["recipe_origin"].(map[string]any)["input_ref"] = "file:docs/other.json" },
		"recipe_body_rewritten":     func(b map[string]any) { r := b["recipe"].(map[string]any); r["body"] = r["body"].(string) + "\n" },
		"wrong_reference_state":     func(b map[string]any) { b["reference"].(map[string]any)["state_id"] = "other-state" },
		"canvas_not_reference_size": func(b map[string]any) { b["reference"].(map[string]any)["width"] = 5 },
		"wrong_layer_order":         func(b map[string]any) { b["layers"].([]any)[0].(map[string]any)["index"] = 1 },
		"layer_recipe_disagrees":    func(b map[string]any) { b["layers"].([]any)[0].(map[string]any)["opacity"] = 0 },
		"source_from_current_task": func(b map[string]any) {
			b["layers"].([]any)[0].(map[string]any)["source"].(map[string]any)["origin"].(map[string]any)["task_id"] = b["scope"].(map[string]any)["task_id"]
		},
		"source_from_other_run": func(b map[string]any) {
			b["layers"].([]any)[0].(map[string]any)["source"].(map[string]any)["origin"].(map[string]any)["run_id"] = strings.Repeat("a", 32)
		},
		"source_changed_path": func(b map[string]any) {
			b["layers"].([]any)[0].(map[string]any)["source"].(map[string]any)["path"] = "assets/other.png"
		},
		"source_requires_different_reviewer": func(b map[string]any) {
			b["layers"].([]any)[0].(map[string]any)["source"].(map[string]any)["origin"].(map[string]any)["acceptance_owner"] = "regression"
		},
		"unsupported_source_producer": func(b map[string]any) {
			b["layers"].([]any)[0].(map[string]any)["source"].(map[string]any)["origin"].(map[string]any)["producer"].(map[string]any)["kind"] = "exec"
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := compositionWireExample(t)["binding"].(map[string]any)
			change(b)
			_, err := parseTeamVisualCompositionBinding(compositionWireCanonical(t, b))
			require.Error(t, err)
		})
	}
}

func TestTeamVisualCompositionWireResultIntegrity(t *testing.T) {
	for name, change := range map[string]func(map[string]any, map[string]any){
		"extra_acceptance_claim": func(r, f map[string]any) { r["acceptance_ids"] = []string{"all"} },
		"false_success":          func(r, f map[string]any) { r["success"] = false },
		"wrong_binding_digest":   func(r, f map[string]any) { f["binding_digest"] = strings.Repeat("a", 64) },
		"wrong_recipe_digest":    func(r, f map[string]any) { f["recipe_sha256"] = strings.Repeat("a", 64) },
		"other_session":          func(r, f map[string]any) { f["scope"].(map[string]any)["session_id"] = "other-session" },
		"missing_begin":          func(r, f map[string]any) { f["execution"] = nil },
		"incomplete_begin":       func(r, f map[string]any) { delete(f["execution"].(map[string]any), "start_id") },
		"null_files":             func(r, f map[string]any) { f["files"] = nil },
		"source_unobserved":      func(r, f map[string]any) { f["files"].([]any)[0].(map[string]any)["observed"] = nil },
		"source_observed_sha_differs": func(r, f map[string]any) {
			f["files"].([]any)[0].(map[string]any)["observed"].(map[string]any)["sha256"] = strings.Repeat("a", 64)
		},
		"missing_composition": func(r, f map[string]any) { f["composition"] = nil },
		"wrong_canvas":        func(r, f map[string]any) { f["composition"].(map[string]any)["width"] = 3 },
		"missing_layer":       func(r, f map[string]any) { f["composition"].(map[string]any)["layers"] = []any{} },
		"incomplete_coverage": func(r, f map[string]any) {
			f["composition"].(map[string]any)["layers"].([]any)[0].(map[string]any)["coverage"].(map[string]any)["width"] = 3
		},
		"sample_instead_of_full_traversal": func(r, f map[string]any) {
			f["composition"].(map[string]any)["layers"].([]any)[0].(map[string]any)["sampled_pixels"] = 1
		},
		"wrong_layer_source_sha": func(r, f map[string]any) {
			f["composition"].(map[string]any)["layers"].([]any)[0].(map[string]any)["source_sha256"] = strings.Repeat("a", 64)
		},
		"wrong_output_digest": func(r, f map[string]any) {
			r["artifacts"].([]any)[0].(map[string]any)["digest"] = strings.Repeat("a", 64)
		},
		"wrong_output_path": func(r, f map[string]any) { r["artifacts"].([]any)[0].(map[string]any)["path"] = "assets/other.png" },
		"duplicate_output":  func(r, f map[string]any) { a := r["artifacts"].([]any); r["artifacts"] = append(a, a[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			e := compositionWireExample(t)
			b, err := parseTeamVisualCompositionBinding([]byte(e["binding_raw"].(string)))
			require.NoError(t, err)
			r := e["completed_result"].(map[string]any)
			change(r, r["facts"].(map[string]any))
			_, err = parseTeamVisualCompositionResult(compositionWireJSON(t, r), *b, e["binding_digest"].(string))
			require.Error(t, err)
		})
	}
	for _, field := range []string{"success", "composition", "artifacts"} {
		t.Run("blocked_cannot_publish_"+field, func(t *testing.T) {
			e := compositionWireExample(t)
			b, err := parseTeamVisualCompositionBinding([]byte(e["binding_raw"].(string)))
			require.NoError(t, err)
			r, c := e["blocked_result"].(map[string]any), e["completed_result"].(map[string]any)
			if field == "composition" {
				r["facts"].(map[string]any)[field] = c["facts"].(map[string]any)[field]
			} else {
				r[field] = c[field]
			}
			_, err = parseTeamVisualCompositionResult(compositionWireJSON(t, r), *b, e["binding_digest"].(string))
			require.Error(t, err)
		})
	}
}
