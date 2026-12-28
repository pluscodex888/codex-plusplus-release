//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runtimeCandidateNativeFixture(t *testing.T) (candidateCommand, candidateBinding, runtimeCandidateManifest) {
	t.Helper()
	d := teamDirectoryFixture(t)
	ex := readRuntimeCandidateCorpus(t)
	b, m, e := parseCandidateBinding([]byte(ex.BindingRaw))
	if e != nil {
		t.Fatal(e)
	}
	write := func(path string, raw []byte) {
		t.Helper()
		p := filepath.Join(d.Root, filepath.FromSlash(path))
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(b.Spec.Path, []byte(b.Spec.Body))
	write(b.Manifest.Path, []byte(b.Manifest.Body))
	for _, f := range ex.FixtureFiles {
		raw, e := hex.DecodeString(f.RawHex)
		if e != nil {
			t.Fatal(e)
		}
		write(f.Path, raw)
	}
	digest := teamNativeDigest([]byte(ex.BindingRaw))
	c := candidateCommand{Version: 1, Action: "collect_runtime_candidate", OperationKey: strings.Repeat("a", 64), Root: d.Root, RootIdentity: *d.RootIdentity, Expires: runtimeCaptureInteger(time.Now().Add(25 * time.Second).UnixMilli()), Scope: b.Scope, Body: ex.BindingRaw, Digest: digest, Arguments: candidateArgs{BindingDigest: digest}, Admission: candidateAdmission{OperationID: strings.Repeat("a", 32), GrantID: strings.Repeat("b", 32)}}
	return c, b, m
}
func TestTeamRuntimeCandidateWindowsFullBytesAndFinalVerify(t *testing.T) {
	c, b, m := runtimeCandidateNativeFixture(t)
	reads := map[string]int{}
	r, e := executeTeamRuntimeCandidate(context.Background(), c, b, m, func(p string) { reads[p]++ })
	if e != nil || r == nil || !r.Success || r.Facts.BuildStatus != "not_proven" || len(r.Artifacts) != 0 {
		t.Fatalf("%+v %v", r, e)
	}
	if len(reads) != 2+len(m.Resources) {
		t.Fatal("all declared resources", reads)
	}
	for p, n := range reads {
		if n != 2 {
			t.Fatal("not full second read", p, n)
		}
	}
	raw, _ := json.Marshal(r)
	if _, e = parseCandidateResult(raw, b, c.Digest); e != nil {
		t.Fatal(e)
	}
	var output bytes.Buffer
	cmd, _ := json.Marshal(c)
	if e = runTeamRuntimeCandidate(context.Background(), bytes.NewReader(cmd), &output); e != nil {
		t.Fatal(e)
	}
	var frame struct {
		State  string          `json:"state"`
		Result candidateResult `json:"result"`
	}
	if json.Unmarshal(output.Bytes(), &frame) != nil || frame.State != "completed" || !frame.Result.Success {
		t.Fatal(output.String())
	}
	if frame.Result.Facts.OperationID != c.Admission.OperationID || frame.Result.Facts.GrantID != c.Admission.GrantID {
		t.Fatal("admission tuple")
	}
}
func TestTeamRuntimeCandidateWindowsLeafFailuresAndAuthority(t *testing.T) {
	for _, kind := range []string{"missing_optional", "size", "sha", "budget", "parent_missing", "root_identity", "physical_alias", "canceled", "expired"} {
		t.Run(kind, func(t *testing.T) {
			c, b, m := runtimeCandidateNativeFixture(t)
			f := m.Resources[len(m.Resources)-1]
			path := filepath.Join(c.Root, filepath.FromSlash(f.Path))
			ctx := context.Background()
			known := true
			reason := ""
			switch kind {
			case "missing_optional":
				if f.Required {
					t.Fatal("need optional fixture")
				}
				if e := os.Remove(path); e != nil {
					t.Fatal(e)
				}
				reason = "file_missing"
			case "size":
				if e := os.WriteFile(path, []byte("x"), 0600); e != nil {
					t.Fatal(e)
				}
				reason = "size_mismatch"
			case "sha":
				raw, e := os.ReadFile(path)
				if e != nil {
					t.Fatal(e)
				}
				raw[0] ^= 1
				if e = os.WriteFile(path, raw, 0600); e != nil {
					t.Fatal(e)
				}
				reason = "sha_mismatch"
			case "budget":
				file, e := os.OpenFile(path, os.O_WRONLY, 0600)
				if e != nil {
					t.Fatal(e)
				}
				e = file.Truncate(16777217)
				file.Close()
				if e != nil {
					t.Fatal(e)
				}
				reason = "budget_exceeded"
			case "parent_missing":
				if e := os.Rename(filepath.Dir(path), filepath.Dir(path)+"-old"); e != nil {
					t.Fatal(e)
				}
				known = false
			case "root_identity":
				c.RootIdentity.File = "0"
				known = false
			case "physical_alias":
				if e := os.Link(path, path+".alias"); e != nil {
					t.Fatal(e)
				}
				known = false
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				known = false
			case "expired":
				c.Expires = 1
				known = false
			}
			r, e := executeTeamRuntimeCandidate(ctx, c, b, m, nil)
			if known {
				if e != nil || r == nil || r.Success || r.Facts.Collection != nil || r.Facts.Failure == nil || r.Facts.Failure.ReasonCode != reason {
					t.Fatalf("%+v %v", r, e)
				}
			} else if e == nil || r != nil {
				t.Fatalf("authority became known result: %+v %v", r, e)
			}
		})
	}
}
func TestTeamRuntimeCandidateWindowsPinsRejectReplacement(t *testing.T) {
	c, b, m := runtimeCandidateNativeFixture(t)
	attempts := 0
	r, e := executeTeamRuntimeCandidate(context.Background(), c, b, m, func(path string) {
		if path != b.Spec.Path || attempts != 0 {
			return
		}
		attempts++
		p := filepath.Join(c.Root, filepath.FromSlash(path))
		if e := os.WriteFile(p, []byte(b.Spec.Body), 0600); e == nil {
			t.Error("pinned write allowed")
		}
		if e := os.Rename(filepath.Dir(p), filepath.Dir(p)+"-moved"); e == nil {
			t.Error("pinned parent rename allowed")
		}
	})
	if e != nil || r == nil || !r.Success || attempts != 1 {
		t.Fatalf("%+v %v", r, e)
	}
}
func TestTeamRuntimeCandidateWindowsCommandStrict(t *testing.T) {
	c, _, _ := runtimeCandidateNativeFixture(t)
	raw, _ := json.Marshal(c)
	var m map[string]interface{}
	json.Unmarshal(raw, &m)
	for _, kind := range []string{"extra", "wrong_scope", "wrong_admission", "missing_admission", "wrong_digest", "fraction"} {
		t.Run(kind, func(t *testing.T) {
			copy := map[string]interface{}{}
			json.Unmarshal(raw, &copy)
			switch kind {
			case "extra":
				copy["url"] = "https://unused.invalid"
			case "wrong_scope":
				copy["scope"].(map[string]interface{})["owner_key"] = strings.Repeat("f", 64)
			case "wrong_admission":
				copy["admission"].(map[string]interface{})["grant_id"] = "client-supplied"
			case "missing_admission":
				delete(copy, "admission")
			case "wrong_digest":
				copy["binding_digest"] = strings.Repeat("0", 64)
			}
			bad, _ := json.Marshal(copy)
			if kind == "fraction" {
				bad = bytes.Replace(bad, []byte(`"version":1`), []byte(`"version":1.0`), 1)
			}
			var out bytes.Buffer
			if e := runTeamRuntimeCandidate(context.Background(), bytes.NewReader(bad), &out); e == nil || out.Len() != 0 {
				t.Fatalf("invalid command produced facts %v %s", e, out.String())
			}
		})
	}
	var out bytes.Buffer
	if e := runTeamRuntimeCandidate(context.Background(), strings.NewReader(`{"version":1,"action":"probe"}`), &out); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	if e := runTeamRuntimeCandidate(ctx, bytes.NewReader(raw), &out); !errors.Is(e, context.Canceled) || out.Len() != 0 {
		t.Fatalf("%v %s", e, out.String())
	}
}

func TestTeamRuntimeCandidateWindowsCaseAliasIsNotAnotherResource(t *testing.T) {
	c, b, m := runtimeCandidateNativeFixture(t)
	alias := m.Resources[len(m.Resources)-1]
	alias.ID = "font-copy"
	alias.Path = strings.ToUpper(alias.Path)
	alias.RequestPath = "/font-copy.woff2"
	m.Resources = append(m.Resources, alias)
	raw, e := json.Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	b.Manifest.Body = string(raw)
	b.Manifest.SHA256 = teamNativeDigest(raw)
	b.Source.ManifestProducer.SHA256 = b.Manifest.SHA256
	b.Source.ManifestProducer.SizeBytes = runtimeCaptureInteger(len(raw))
	b.ResourceSetDigest, e = candidateResourceDigest(m)
	if e != nil {
		t.Fatal(e)
	}
	br, _ := json.Marshal(b)
	if _, _, e = parseCandidateBinding(br); e != nil {
		t.Fatal("legal lexical paths must reach physical check", e)
	}
	if e = os.WriteFile(filepath.Join(c.Root, filepath.FromSlash(b.Manifest.Path)), raw, 0600); e != nil {
		t.Fatal(e)
	}
	r, e := executeTeamRuntimeCandidate(context.Background(), c, b, m, nil)
	var authority *teamVerificationRootError
	if r != nil || !errors.As(e, &authority) || !strings.Contains(e.Error(), "alias") {
		t.Fatalf("physical alias accepted: %+v %v", r, e)
	}
}
