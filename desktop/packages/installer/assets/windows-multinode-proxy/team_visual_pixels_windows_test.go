//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func pixelGoldenRead(t *testing.T, name string) []byte {
	t.Helper()
	raw, e := os.ReadFile(filepath.Join("testdata", "visual-pixels", name))
	if e != nil {
		t.Fatal(e)
	}
	return raw
}
func pixelFixture(t *testing.T) (teamPixelCommand, map[string]interface{}) {
	t.Helper()
	d := teamDirectoryFixture(t)
	v, e := teamPixelParse(pixelGoldenRead(t, "contract-example.json"))
	if e != nil {
		t.Fatal(e)
	}
	b := pixelMap(pixelMap(v)["binding"])
	ref := pixelGoldenRead(t, "reference.png")
	for _, key := range []string{"reference", "actual"} {
		m := pixelMap(b[key])
		m["sha256"] = teamNativeDigest(ref)
		m["size_bytes"] = int64(len(ref))
		if key == "reference" {
			m["width"] = int64(4)
			m["height"] = int64(3)
		}
	}
	if e = os.MkdirAll(filepath.Join(d.Root, "assets"), 0700); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"reference.png", "actual.png"} {
		if e = os.WriteFile(filepath.Join(d.Root, "assets", name), ref, 0600); e != nil {
			t.Fatal(e)
		}
	}
	raw, _ := json.Marshal(b)
	body, e := teamPixelBinding(string(raw), teamNativeDigest(raw))
	if e != nil {
		t.Fatal(e)
	}
	c := teamPixelCommand{Root: d.Root, Identity: d.RootIdentity, Expires: time.Now().Add(25 * time.Second).UnixMilli(), Key: strings.Repeat("a", 64), Binding: body, Digest: teamNativeDigest(raw)}
	return c, pixelCommandWire(c)
}
func pixelCommandWire(c teamPixelCommand) map[string]interface{} {
	raw, _ := json.Marshal(c.Binding)
	digest := teamNativeDigest(raw)
	return map[string]interface{}{"version": 1, "action": "compare_image_pixels", "operation_key": c.Key, "root": c.Root, "root_identity": c.Identity, "expires_at_ms": c.Expires, "scope": c.Binding["scope"], "binding_body": string(raw), "binding_digest": digest, "arguments": map[string]interface{}{"binding_digest": digest}}
}
func TestTeamVisualPixelsWindowsGolden(t *testing.T) {
	var manifest struct {
		Files map[string]struct {
			SHA  string `json:"sha256"`
			Size int64  `json:"size_bytes"`
		} `json:"files"`
		Cases []struct {
			Name, Reference, Actual string
			Binding                 struct {
				Width, Height int
				ReferenceSHA  string `json:"reference_sha256"`
				ActualSHA     string `json:"actual_sha256"`
			}
			ExpectedError *string         `json:"expected_error"`
			Expected      json.RawMessage `json:"expected"`
		} `json:"cases"`
	}
	if json.Unmarshal(pixelGoldenRead(t, "manifest.json"), &manifest) != nil {
		t.Fatal("manifest")
	}
	for _, tc := range manifest.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			c, _ := pixelFixture(t)
			r, a := pixelGoldenRead(t, tc.Reference), pixelGoldenRead(t, tc.Actual)
			if teamNativeDigest(r) != manifest.Files[tc.Reference].SHA || teamNativeDigest(a) != manifest.Files[tc.Actual].SHA {
				t.Fatal("golden changed")
			}
			os.WriteFile(filepath.Join(c.Root, "assets", "reference.png"), r, 0600)
			os.WriteFile(filepath.Join(c.Root, "assets", "actual.png"), a, 0600)
			ref, actual := pixelMap(c.Binding["reference"]), pixelMap(c.Binding["actual"])
			ref["sha256"] = tc.Binding.ReferenceSHA
			ref["size_bytes"] = int64(len(r))
			ref["width"] = int64(tc.Binding.Width)
			ref["height"] = int64(tc.Binding.Height)
			actual["sha256"] = tc.Binding.ActualSHA
			actual["size_bytes"] = int64(len(a))
			wire := pixelCommandWire(c)
			raw, _ := json.Marshal(wire)
			var out bytes.Buffer
			if e := runTeamVisualPixels(context.Background(), bytes.NewReader(append(raw, '\n')), &out); e != nil {
				t.Fatal(e)
			}
			v, e := teamPixelParse(out.Bytes())
			if e != nil {
				t.Fatal(e)
			}
			frame := pixelMap(v)
			facts := pixelMap(pixelMap(frame["result"])["facts"])
			if frame["state"] != "completed" || pixelShape(frame["result"], "result") != nil {
				t.Fatal(out.String())
			}
			if tc.ExpectedError == nil {
				expected, e := teamPixelParse(tc.Expected)
				if e != nil || !reflect.DeepEqual(facts["comparison"], expected) {
					t.Fatalf("comparison mismatch %s", out.String())
				}
			} else {
				if facts["comparison"] != nil {
					t.Fatal("partial comparison")
				}
				want := "invalid_or_unsupported_png"
				if *tc.ExpectedError == "image_binding_mismatch" {
					want = "dimensions_mismatch"
					if facts["reference"].(map[string]interface{})["reason_code"] == "asset_changed" || facts["actual"].(map[string]interface{})["reason_code"] == "asset_changed" {
						want = "asset_changed"
					}
				}
				if facts["reason_code"] != want {
					t.Fatal(out.String())
				}
			}
			after, _ := os.ReadFile(filepath.Join(c.Root, "assets", "actual.png"))
			if !bytes.Equal(a, after) {
				t.Fatal("comparison wrote actual")
			}
		})
	}
}
func TestTeamVisualPixelsStrictBinding(t *testing.T) {
	c, _ := pixelFixture(t)
	for _, mutate := range []func(map[string]interface{}){
		func(b map[string]interface{}) { pixelMap(b["scope"])["binding_id"] = strings.Repeat("a", 32) },
		func(b map[string]interface{}) {
			pixelMap(b["spec_origin"])["context_receipt_id"] = strings.Repeat("f", 32)
		},
		func(b map[string]interface{}) { pixelMap(b["actual"])["role_key"] = "regression_testing" },
		func(b map[string]interface{}) { pixelMap(b["scope"])["workspace_id"] = "workspace\n" },
		func(b map[string]interface{}) { pixelMap(b["actual"])["path"] = "assets/\u0080.png" },
		func(b map[string]interface{}) { b["replay_origin"] = nil; b["review_target"] = nil },
		func(b map[string]interface{}) {
			b["acceptance_rules"] = append(b["acceptance_rules"].([]interface{}), b["acceptance_rules"].([]interface{})[0])
		},
	} {
		raw, _ := json.Marshal(c.Binding)
		v, _ := teamPixelParse(raw)
		b := pixelMap(v)
		mutate(b)
		raw, _ = json.Marshal(b)
		if _, e := teamPixelBinding(string(raw), teamNativeDigest(raw)); e == nil {
			t.Fatal("malformed binding accepted")
		}
	}
	for _, raw := range []string{`{"x":1,"x":2}`, `{"x":"\ud800"}`, `{"x":1.0000000000000001}`, `{"x":9007199254740993}`, `{"x":1e100}`} {
		if _, e := teamPixelParse([]byte(raw)); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, raw := range []string{`{"x":1.0}`, `{"x":1e0}`} {
		if _, e := teamPixelParse([]byte(raw)); e != nil {
			t.Fatal(e)
		}
	}
}
func TestTeamVisualPixelsLeafMissingVersusAncestor(t *testing.T) {
	c, _ := pixelFixture(t)
	if e := os.Remove(filepath.Join(c.Root, "assets", "reference.png")); e != nil {
		t.Fatal(e)
	}
	f, e := executeTeamVisualPixels(context.Background(), c)
	if e != nil || f.Reason != "asset_missing" || f.Actual.Status != "ready" {
		t.Fatalf("%+v %v", f, e)
	}
	if e = os.Remove(filepath.Join(c.Root, "assets", "actual.png")); e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(filepath.Join(c.Root, "assets")); e != nil {
		t.Fatal(e)
	}
	f, e = executeTeamVisualPixels(context.Background(), c)
	var rootError *teamVerificationRootError
	if f != nil || !errors.As(e, &rootError) {
		t.Fatalf("ancestor misclassified: %+v %v", f, e)
	}
}
func TestTeamVisualPixelsNativePinsAndZeroizes(t *testing.T) {
	c, _ := pixelFixture(t)
	l, e := teamVisualPixelOpen(c.Root, "assets/actual.png", c.Identity, 64*1024*1024)
	if e != nil {
		t.Fatal(e)
	}
	raw := l.raw
	if e = os.Rename(filepath.Join(c.Root, "assets"), filepath.Join(c.Root, "changed")); e == nil {
		l.close()
		t.Fatal("ancestor was not pinned")
	}
	if e = os.WriteFile(filepath.Join(c.Root, "assets", "actual.png"), []byte("changed"), 0600); e == nil {
		l.close()
		t.Fatal("file was writable")
	}
	if e = l.check(); e != nil {
		l.close()
		t.Fatal(e)
	}
	l.close()
	for _, v := range raw {
		if v != 0 {
			t.Fatal("unreleased image bytes")
		}
	}
}
func TestTeamVisualPixelsProbeAndCancellation(t *testing.T) {
	c, wire := pixelFixture(t)
	var out bytes.Buffer
	if e := runTeamVisualPixels(context.Background(), strings.NewReader("{\"version\":1,\"action\":\"probe\"}\n"), &out); e != nil || !bytes.Contains(out.Bytes(), []byte(teamPixelPrimitive)) {
		t.Fatal(e, out.String())
	}
	if runTeamVisualPixels(context.Background(), strings.NewReader("{\"version\":1,\"action\":\"probe\",\"root\":\"C:/\"}\n"), &out) == nil {
		t.Fatal("probe extra accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if f, e := executeTeamVisualPixels(ctx, c); f != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(f, e)
	}
	wire["expires_at_ms"] = time.Now().Add(-time.Second).UnixMilli()
	raw, _ := json.Marshal(wire)
	if runTeamVisualPixels(context.Background(), bytes.NewReader(append(raw, '\n')), &out) == nil {
		t.Fatal("expired command accepted")
	}
	wire = pixelCommandWire(c)
	wire["scope"] = map[string]interface{}{}
	raw, _ = json.Marshal(wire)
	if runTeamVisualPixels(context.Background(), bytes.NewReader(append(raw, '\n')), &out) == nil {
		t.Fatal("scope changed accepted")
	}
}
