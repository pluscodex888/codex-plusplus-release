package service

import (
	"encoding/hex"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

type runtimeCaptureDocumentCase struct {
	ID       string `json:"id"`
	Root     string `json:"root"`
	Expected string `json:"expected"`
	Phase    string `json:"phase"`
	Raw      string `json:"raw"`
	RawHex   string `json:"raw_hex"`
}

type runtimeCapturePairCase struct {
	ID               string `json:"id"`
	SpecCase         string `json:"spec_case"`
	ManifestCase     string `json:"manifest_case"`
	BaseSpecCase     string `json:"base_spec_case"`
	BaseManifestCase string `json:"base_manifest_case"`
	Mutations        []struct {
		Target string `json:"target"`
		Path   string `json:"path"`
		Value  string `json:"value"`
	} `json:"mutations"`
	Expected string `json:"expected"`
}

func runtimeCaptureDocumentCases(t *testing.T) ([]runtimeCaptureDocumentCase, []runtimeCapturePairCase) {
	t.Helper()
	raw, err := os.ReadFile("testdata/runtime-capture-documents-v1/examples.json")
	require.NoError(t, err)
	require.Equal(t, "09369d22ffe8bf0316174efd52041a662f602156e04ca80af56ae58c0645deb1", TeamBytesDigest(raw))
	var corpus struct {
		Note      string                       `json:"note"`
		Cases     []runtimeCaptureDocumentCase `json:"cases"`
		PairCases []runtimeCapturePairCase     `json:"pair_cases"`
	}
	require.NoError(t, common.DecodeJsonStrict(raw, &corpus))
	return corpus.Cases, corpus.PairCases
}

func runtimeCaptureSpecExample(t *testing.T) []byte {
	t.Helper()
	cases, _ := runtimeCaptureDocumentCases(t)
	for _, c := range cases {
		if c.ID == "spec-valid" {
			return []byte(c.Raw)
		}
	}
	t.Fatal("committed valid specification example missing")
	return nil
}

func TestTeamRuntimeCaptureDocumentWire(t *testing.T) {
	cases, pairs := runtimeCaptureDocumentCases(t)
	byID := map[string]runtimeCaptureDocumentCase{}
	for _, c := range cases {
		require.NotContains(t, byID, c.ID)
		byID[c.ID] = c
		t.Run(c.ID, func(t *testing.T) {
			raw := []byte(c.Raw)
			var err error
			if c.RawHex != "" {
				raw, err = hex.DecodeString(c.RawHex)
				require.NoError(t, err)
			}
			original := append([]byte(nil), raw...)
			switch c.Root {
			case "spec":
				_, err = parseTeamRuntimeCaptureSpec(raw)
			case "manifest":
				_, err = parseTeamRuntimeCaptureManifest(raw)
			default:
				t.Fatalf("unsupported corpus document %q", c.Root)
			}
			if c.Expected == "accept_document" {
				require.NoError(t, err)
			} else {
				require.Equal(t, "reject", c.Expected)
				var protocol *dto.TeamProtocolError
				require.ErrorAs(t, err, &protocol)
				require.Equal(t, "team_runtime_capture_document_invalid", protocol.Code)
			}
			require.Equal(t, original, raw, "raw identity cannot be normalized or repaired")
		})
	}
	for _, c := range pairs {
		t.Run(c.ID, func(t *testing.T) {
			specID, manifestID := c.SpecCase, c.ManifestCase
			if specID == "" {
				specID = c.BaseSpecCase
			}
			if manifestID == "" {
				manifestID = c.BaseManifestCase
			}
			require.Contains(t, byID, specID)
			require.Contains(t, byID, manifestID)
			specRaw := []byte(byID[specID].Raw)
			manifestRaw := []byte(byID[manifestID].Raw)
			for _, mutation := range c.Mutations {
				require.Equal(t, "manifest", mutation.Target)
				require.Equal(t, "resources[1].path", mutation.Path)
				var manifest teamRuntimeCaptureManifest
				require.NoError(t, common.Unmarshal(manifestRaw, &manifest))
				require.Greater(t, len(manifest.Resources), 1)
				manifest.Resources[1].Path = mutation.Value
				manifestRaw = mustImageEvidenceJSON(t, manifest)
			}
			err := validateTeamRuntimeCaptureDocumentPair(specRaw, manifestRaw)
			if c.Expected == "accept_document_pair" {
				require.NoError(t, err)
			} else {
				require.Equal(t, "reject_pair", c.Expected)
				require.Error(t, err)
			}
		})
	}
}
