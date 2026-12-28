//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTeamImageVisualScopeNativeBytesAndReadback(t *testing.T) {
	c, _ := verificationFixture(t)
	raw, err := os.ReadFile(filepath.Join("testdata", "image-verification-v2", "spec-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	if teamNativeDigest(raw) != "b9deecccb3c7acc9b8c1dfbc9572b7fad1c8d02918ded95e375996dfe75dd176" {
		t.Fatal("shared source changed")
	}
	c = rewriteVerificationBinding(t, c, func(b *imageVerificationBinding) { b.Spec.Body = string(raw); b.Spec.SHA256 = teamNativeDigest(raw) })
	if err := os.WriteFile(filepath.Join(c.Root, c.Arguments.SpecPath), raw, 0600); err != nil {
		t.Fatal(err)
	}
	selected, err := selectTeamVerification(c)
	if err != nil {
		t.Fatal(err)
	}
	if selected.binding.Spec.Body != string(raw) {
		t.Fatal("scope bytes rewritten")
	}
	command, _ := json.Marshal(c)
	var out bytes.Buffer
	if err := runTeamVerification(context.Background(), bytes.NewReader(append(command, '\n')), &out); err != nil {
		t.Fatal(err)
	}
	var frame struct {
		State  string `json:"state"`
		Result struct {
			Facts imageVerificationFacts `json:"facts"`
		} `json:"result"`
	}
	if json.Unmarshal(out.Bytes(), &frame) != nil || frame.State != "completed" || frame.Result.Facts.Status != "pass" || frame.Result.Facts.SpecSHA256 != c.Arguments.SpecSHA256 {
		t.Fatalf("unexpected native result: %s", out.Bytes())
	}
	actual, err := os.ReadFile(filepath.Join(c.Root, c.Arguments.SpecPath))
	if err != nil || !bytes.Equal(actual, raw) {
		t.Fatal("native verification changed spec")
	}
	if err := os.WriteFile(filepath.Join(c.Root, c.Arguments.SpecPath), append(raw, ' '), 0600); err != nil {
		t.Fatal(err)
	}
	facts, err := executeTeamVerification(context.Background(), c)
	if err != nil || facts.Status != "blocked" {
		t.Fatalf("altered original SHA must block readback: %s %v", facts.Status, err)
	}
}
