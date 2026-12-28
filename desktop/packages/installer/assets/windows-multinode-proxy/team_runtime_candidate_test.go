package main

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type runtimeCandidateCorpus struct {
	BindingRaw   string `json:"binding_raw"`
	FixtureFiles []struct {
		Path   string `json:"path"`
		RawHex string `json:"raw_hex"`
	} `json:"fixture_files"`
	Cases []struct {
		Name   string `json:"name"`
		Kind   string `json:"kind"`
		Valid  bool   `json:"valid"`
		Raw    string `json:"raw"`
		RawHex string `json:"raw_hex"`
	} `json:"cases"`
}

func readRuntimeCandidateCorpus(t *testing.T) runtimeCandidateCorpus {
	t.Helper()
	raw, e := os.ReadFile(filepath.Join("testdata", "runtime-candidate-collection-v1", "examples.json"))
	if e != nil {
		t.Fatal(e)
	}
	var c runtimeCandidateCorpus
	if e = json.Unmarshal(raw, &c); e != nil {
		t.Fatal(e)
	}
	return c
}
func TestTeamRuntimeCandidateSharedContract(t *testing.T) {
	c := readRuntimeCandidateCorpus(t)
	b, _, e := parseCandidateBinding([]byte(c.BindingRaw))
	if e != nil {
		t.Fatal(e)
	}
	digest := teamNativeDigest([]byte(c.BindingRaw))
	if len(c.Cases) != 33 {
		t.Fatal("corpus size")
	}
	for _, v := range c.Cases {
		t.Run(v.Name, func(t *testing.T) {
			raw := []byte(v.Raw)
			if v.RawHex != "" {
				var e error
				raw, e = hex.DecodeString(v.RawHex)
				if e != nil {
					t.Fatal(e)
				}
			}
			valid := false
			switch v.Kind {
			case "binding":
				_, _, e := parseCandidateBinding(raw)
				valid = e == nil
			case "result":
				_, e := parseCandidateResult(raw, b, digest)
				valid = e == nil
			case "args":
				var a candidateArgs
				valid = decodeRuntimeCandidate(raw, &a, 256) == nil && a.BindingDigest == digest
			case "capability":
				valid = candidateExactCapability(raw)
			default:
				t.Fatal(v.Kind)
			}
			if valid != v.Valid {
				t.Fatalf("accepted=%v want=%v", valid, v.Valid)
			}
		})
	}
}
