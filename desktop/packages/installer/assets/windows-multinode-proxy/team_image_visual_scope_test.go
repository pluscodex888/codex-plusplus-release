package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTeamImageVisualScopeSharedCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "image-verification-v2", "reader-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string `json:"name"`
		OK   bool   `json:"ok"`
		Raw  string `json:"raw"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			_, err := parseImageVerificationSpec(c.Raw)
			if (err == nil) != c.OK {
				t.Fatalf("ok=%v error=%v", c.OK, err)
			}
		})
	}
}
