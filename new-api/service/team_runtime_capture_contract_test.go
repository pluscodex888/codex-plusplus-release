package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func runtimeCaptureContractCorpus(t *testing.T) (specRaw, manifestRaw []byte) {
	t.Helper()
	cases, _ := runtimeCaptureDocumentCases(t)
	for _, c := range cases {
		switch c.ID {
		case "spec-valid":
			specRaw = []byte(c.Raw)
		case "manifest-valid":
			manifestRaw = []byte(c.Raw)
		}
	}
	require.NotEmpty(t, specRaw)
	require.NotEmpty(t, manifestRaw)
	return specRaw, manifestRaw
}

func TestTeamRuntimeCaptureDocumentPairContract(t *testing.T) {
	specRaw, manifestRaw := runtimeCaptureContractCorpus(t)
	pair, err := parseTeamRuntimeCaptureDocumentPair(specRaw, manifestRaw)
	require.NoError(t, err)
	require.Equal(t, "team-runtime-capture-spec/v1", pair.Spec.Schema)
	require.Equal(t, "team-runtime-candidate/v1", pair.Manifest.Schema)
	require.NoError(t, validateTeamRuntimeCaptureDocumentPair(specRaw, manifestRaw))
}

func TestTeamRuntimeCaptureDocumentPairRejectsOutputInputAlias(t *testing.T) {
	specRaw, manifestRaw := runtimeCaptureContractCorpus(t)
	var manifest teamRuntimeCaptureManifest
	require.NoError(t, json.Unmarshal(manifestRaw, &manifest))
	manifest.Resources[1].Path = "review/state-c.png"
	mutated, err := json.Marshal(manifest)
	require.NoError(t, err)
	_, err = parseTeamRuntimeCaptureDocumentPair(specRaw, mutated)
	require.Error(t, err)
}

func TestTeamRuntimeCaptureDocumentPairRejectsStrictDocumentTokens(t *testing.T) {
	specRaw, manifestRaw := runtimeCaptureContractCorpus(t)
	tests := map[string][]byte{
		"fractional_dpr":           []byte(strings.Replace(string(specRaw), `"dpr":1`, `"dpr":1.5`, 1)),
		"duplicate_observation_id": []byte(strings.Replace(string(specRaw), `{"id":"title","test_id":"page-title","expected_text":"项目名称"}`, `{"id":"title","test_id":"page-title","expected_text":"项目名称"},{"id":"title","test_id":"other","expected_text":"项目名称"}`, 1)),
		"manifest_duplicate_id":    []byte(strings.Replace(string(manifestRaw), `{"id":"style"`, `{"id":"entry"`, 1)),
		"manifest_over_limit":      []byte(strings.Replace(string(manifestRaw), `"size_bytes":512`, `"size_bytes":16777217`, 1)),
	}
	for name, mutated := range tests {
		t.Run(name, func(t *testing.T) {
			if strings.HasPrefix(name, "manifest_") {
				_, err := parseTeamRuntimeCaptureDocumentPair(specRaw, mutated)
				require.Error(t, err)
				return
			}
			_, err := parseTeamRuntimeCaptureDocumentPair(mutated, manifestRaw)
			require.Error(t, err)
		})
	}
}
