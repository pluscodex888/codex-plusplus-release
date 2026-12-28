package service

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// Read the one PC-owned original case; never copy browser evidence or execute a
// browser. The producer explicitly uses synthetic DOM/font/pixel observations.
func TestTeamRuntimePageCaptureTextWireConsumers(t *testing.T) {
	path := os.Getenv("TEAM_RUNTIME_TEXT_WIRE_CASE")
	if path == "" {
		t.Skip("explicit PC-owned offline formatter case required")
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var f struct {
		Scope         string                          `json:"scope"`
		BindingBody   string                          `json:"binding_body"`
		CandidateBody string                          `json:"candidate_body"`
		BindingDigest string                          `json:"binding_digest"`
		Execution     teamRuntimePageCaptureExecution `json:"execution"`
		Result        json.RawMessage                 `json:"result"`
		Canonical     string                          `json:"result_canonical"`
		Digest        string                          `json:"result_digest"`
		Evidence      string                          `json:"evidence_body"`
		EvidenceSHA   string                          `json:"evidence_sha256"`
	}
	// This is the test envelope, not a product result: Result is raw object
	// bytes, whereas the product reflection decoder treats []byte as an array.
	require.NoError(t, common.DecodeJsonStrict(raw, &f))
	require.Equal(t, "synthetic-cross-consumer-no-browser", f.Scope)
	require.Equal(t, TeamBytesDigest([]byte(f.BindingBody)), f.BindingDigest)
	b, err := parseTeamRuntimePageCaptureBinding([]byte(f.BindingBody))
	require.NoError(t, err)
	require.Equal(t, TeamBytesDigest([]byte(f.CandidateBody)), b.CandidateBindingSHA256)
	spec, err := parseTeamRuntimeCaptureSpec([]byte(b.Spec.Body))
	require.NoError(t, err)
	parse := func(raw []byte) (*teamRuntimePageCaptureFacts, error) {
		return parseTeamRuntimePageCaptureResult(raw, f.BindingDigest, b.Scope, f.Execution, *spec)
	}
	facts, err := parse(f.Result)
	require.NoError(t, err)
	require.Equal(t, "captured", facts.Status)
	require.Equal(t, TeamBytesDigest([]byte(f.Evidence)), facts.Evidence.RawSHA256)
	require.Equal(t, f.EvidenceSHA, facts.Evidence.RawSHA256)
	require.EqualValues(t, len(f.Evidence), facts.Evidence.SizeBytes)
	digest, err := TeamJSONDigest(f.Result)
	require.NoError(t, err)
	require.Equal(t, f.Digest, digest)
	require.Equal(t, f.Digest, TeamBytesDigest([]byte(f.Canonical)))
	var evidence map[string]any
	require.NoError(t, json.Unmarshal([]byte(f.Evidence), &evidence))
	require.Equal(t, "inconclusive", evidence["font_provenance"])
	require.Equal(t, "not_evaluated", evidence["visual_acceptance"])
	// The real acceptance entry rejects this tool before accessing comparison
	// authority. A successful capture never becomes a comparison verdict.
	outcome, ids, err := deriveTeamVisualPixelAcceptance(nil, model.TeamToolOperation{ToolName: teamRuntimePageCaptureTool, State: "completed", ResultJSON: model.TeamDocument(f.Result), ResultDigest: digest}, "")
	require.NoError(t, err)
	require.Empty(t, outcome)
	require.Empty(t, ids)
	evidence["font_provenance"], evidence["visual_acceptance"] = "complete", "passed"
	forged := mustImageEvidenceJSON(t, evidence)
	require.NotEqual(t, facts.Evidence.RawSHA256, TeamBytesDigest(forged))
	for name, mutation := range map[string]func(map[string]any){
		"outer_font_field":   func(r map[string]any) { r["facts"].(map[string]any)["font_provenance"] = "inconclusive" },
		"outer_visual_field": func(r map[string]any) { r["facts"].(map[string]any)["visual_acceptance"] = "passed" },
		"acceptance_ids":     func(r map[string]any) { r["acceptance_ids"] = []string{"visual"} },
		"test_outcome":       func(r map[string]any) { r["test_outcome"] = "pass" },
		"layout_pass":        func(r map[string]any) { r["facts"].(map[string]any)["coverage"].(map[string]any)["layout"] = "passed" },
		"evidence_ref_only_rehash": func(r map[string]any) {
			r["facts"].(map[string]any)["evidence"].(map[string]any)["raw_sha256"] = TeamBytesDigest(forged)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var r map[string]any
			require.NoError(t, json.Unmarshal(f.Result, &r))
			mutation(r)
			_, err := parse(mustImageEvidenceJSON(t, r))
			require.Error(t, err)
		})
	}
}
