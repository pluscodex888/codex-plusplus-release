package service

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type teamRuntimeCandidateCorpus struct {
	BindingRaw  string            `json:"binding_raw"`
	SpecRaw     string            `json:"spec_raw"`
	ManifestRaw string            `json:"manifest_raw"`
	Digests     map[string]string `json:"digests"`
	Cases       []struct {
		Name   string `json:"name"`
		Kind   string `json:"kind"`
		Valid  bool   `json:"valid"`
		Raw    string `json:"raw"`
		RawHex string `json:"raw_hex"`
	} `json:"cases"`
}

func runtimeCandidateCorpus(t *testing.T) teamRuntimeCandidateCorpus {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "runtime-candidate-collection-v1", "examples.json"))
	require.NoError(t, err)
	var corpus teamRuntimeCandidateCorpus
	require.NoError(t, common.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Cases)
	return corpus
}

func TestTeamRuntimeCandidateSharedContract(t *testing.T) {
	corpus := runtimeCandidateCorpus(t)
	binding, err := parseTeamRuntimeCandidateBinding([]byte(corpus.BindingRaw))
	require.NoError(t, err)
	assert.Equal(t, corpus.Digests["binding_raw_sha256"], TeamBytesDigest([]byte(corpus.BindingRaw)))
	assert.Equal(t, corpus.Digests["spec_raw_sha256"], TeamBytesDigest([]byte(corpus.SpecRaw)))
	assert.Equal(t, corpus.Digests["manifest_raw_sha256"], TeamBytesDigest([]byte(corpus.ManifestRaw)))
	assert.Equal(t, corpus.Digests["resource_set_digest"], binding.ResourceSetDigest)
	for _, tc := range corpus.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			raw := []byte(tc.Raw)
			if tc.RawHex != "" {
				raw, err = hex.DecodeString(tc.RawHex)
				require.NoError(t, err)
			}
			var valid bool
			switch tc.Kind {
			case "binding":
				_, parseErr := parseTeamRuntimeCandidateBinding(raw)
				valid = parseErr == nil
			case "args":
				_, parseErr := parseTeamRuntimeCandidateArgs(raw)
				valid = parseErr == nil
			case "result":
				facts, parseErr := parseTeamRuntimeCandidateResult(raw, *binding, corpus.Digests["binding_raw_sha256"])
				valid = parseErr == nil
				if valid && facts.Status == "collected" {
					assert.Equal(t, corpus.Digests["collection_digest"], *facts.CollectionDigest)
				}
			case "capability":
				wrapped := []byte(`{"tools":["collect_runtime_candidate"],"runtime_candidate_collection":` + string(raw) + `}`)
				valid = hasTeamRuntimeCandidateCapability(wrapped)
			default:
				t.Fatalf("unhandled frozen case kind %q", tc.Kind)
			}
			assert.Equal(t, tc.Valid, valid)
		})
	}
}

func TestTeamRuntimeCandidateBindingIsolation(t *testing.T) {
	corpus := runtimeCandidateCorpus(t)
	for _, tc := range []struct {
		name   string
		mutate func(*teamRuntimeCandidateBinding)
	}{
		{"different_document_receipts", func(b *teamRuntimeCandidateBinding) { b.ManifestOrigin.ContextDigest = strings.Repeat("f", 64) }},
		{"role_is_assistant", func(b *teamRuntimeCandidateBinding) { b.Scope.RoleKey = "assistant" }},
		{"different_run", func(b *teamRuntimeCandidateBinding) { b.Source.RunID = strings.Repeat("f", 32) }},
		{"wrong_task_reference", func(b *teamRuntimeCandidateBinding) { b.Source.InputRef = "task:unrelated" }},
		{"wrong_operation", func(b *teamRuntimeCandidateBinding) { b.Source.ManifestProducer.OperationID = strings.Repeat("f", 32) }},
		{"unsafe_spec_path", func(b *teamRuntimeCandidateBinding) {
			b.Spec.Path = "../spec.json"
			b.SpecOrigin.InputRef = "file:" + b.Spec.Path
		}},
		{"noncanonical_team_id", func(b *teamRuntimeCandidateBinding) { b.Scope.TeamID = "01" }},
		{"plan_version_over_safe_integer", func(b *teamRuntimeCandidateBinding) { b.Scope.PlanVersion = 9007199254740992 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := parseTeamRuntimeCandidateBinding([]byte(corpus.BindingRaw))
			require.NoError(t, err)
			tc.mutate(b)
			raw, err := teamRuntimeCandidateCanonical(b)
			require.NoError(t, err)
			_, err = parseTeamRuntimeCandidateBinding(raw)
			require.Error(t, err)
		})
	}
}

func TestTeamRuntimeCandidateRawWireAndCapability(t *testing.T) {
	corpus := runtimeCandidateCorpus(t)
	for name, raw := range map[string][]byte{
		"bom":                  append([]byte{0xef, 0xbb, 0xbf}, []byte(corpus.BindingRaw)...),
		"trailing_value":       []byte(corpus.BindingRaw + `{}`),
		"over_budget":          []byte(strings.Repeat(" ", teamRuntimeCandidateBindingLimit) + corpus.BindingRaw),
		"noncanonical_binding": []byte(" " + corpus.BindingRaw),
		"negative_zero":        []byte(strings.Replace(corpus.BindingRaw, `"worker_epoch":2`, `"worker_epoch":-0`, 1)),
	} {
		t.Run(name, func(t *testing.T) { _, err := parseTeamRuntimeCandidateBinding(raw); require.Error(t, err) })
	}
	var capRaw []byte
	for _, tc := range corpus.Cases {
		if tc.Kind == "capability" && tc.Valid {
			capRaw = []byte(tc.Raw)
			break
		}
	}
	require.NotEmpty(t, capRaw)
	for name, raw := range map[string][]byte{
		"missing_tool":       []byte(`{"tools":["read_file"],"runtime_candidate_collection":` + string(capRaw) + `}`),
		"missing_capability": []byte(`{"tools":["collect_runtime_candidate"]}`),
		"weakened_limit":     []byte(`{"tools":["collect_runtime_candidate"],"runtime_candidate_collection":` + strings.Replace(string(capRaw), `"max_resources":128`, `"max_resources":129`, 1) + `}`),
	} {
		t.Run(name, func(t *testing.T) { assert.False(t, hasTeamRuntimeCandidateCapability(raw)) })
	}
	// A complete observation is still not acceptance, a build, or a write artifact.
	var success teamRuntimeCandidateResult
	for _, tc := range corpus.Cases {
		if tc.Name == "complete_raw_collection" {
			require.NoError(t, common.Unmarshal([]byte(tc.Raw), &success))
		}
	}
	require.NotNil(t, success.Facts.Collection)
	binding, err := parseTeamRuntimeCandidateBinding([]byte(corpus.BindingRaw))
	require.NoError(t, err)
	for _, field := range []string{"acceptance_ids", "test_outcome", "browser"} {
		t.Run("reject_"+field, func(t *testing.T) {
			raw, err := common.Marshal(success)
			require.NoError(t, err)
			var fields map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(raw, &fields))
			fields[field] = json.RawMessage(`[]`)
			raw, err = common.Marshal(fields)
			require.NoError(t, err)
			_, err = parseTeamRuntimeCandidateResult(raw, *binding, corpus.Digests["binding_raw_sha256"])
			require.Error(t, err)
		})
	}
}
