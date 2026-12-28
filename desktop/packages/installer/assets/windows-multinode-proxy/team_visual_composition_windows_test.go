//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	teamvisual "github.com/pluscodex888/codexpp-multinode-proxy/internal/teamvisual"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func compositionRead(t *testing.T, name string) []byte {
	t.Helper()
	raw, e := os.ReadFile(filepath.Join("testdata", "visual-composition", name))
	if e != nil {
		t.Fatal(e)
	}
	return raw
}
func compositionFixture(t *testing.T) teamCompositionCommand {
	t.Helper()
	d := teamDirectoryFixture(t)
	v, e := teamPixelParse(compositionRead(t, "examples.json"))
	if e != nil {
		t.Fatal(e)
	}
	b := pixelMap(pixelMap(v)["binding"])
	manifest, e := teamPixelParse(compositionRead(t, "manifest.json"))
	if e != nil {
		t.Fatal(e)
	}
	m := pixelMap(manifest)
	b["canvas"] = m["canvas"]
	ref := pixelMap(b["reference"])
	rf := pixelMap(pixelMap(m["files"])["reference.png"])
	for _, k := range []string{"width", "height", "size_bytes", "sha256"} {
		ref[k] = rf[k]
	}
	if e = os.Mkdir(filepath.Join(d.Root, "assets"), 0700); e != nil {
		t.Fatal(e)
	}
	template := pixelMap(b["layers"].([]interface{})[0])
	var layers, rlayers []interface{}
	for i, v := range m["layers"].([]interface{}) {
		ml := pixelMap(v)
		raw, _ := json.Marshal(template)
		copy, e := teamPixelParse(raw)
		if e != nil {
			t.Fatal(e)
		}
		l := pixelMap(copy)
		l["index"] = int64(i)
		l["layer_id"] = "layer-" + string(rune('a'+i))
		src := pixelMap(l["source"])
		name := pixelText(ml, "file")
		sf := pixelMap(pixelMap(m["files"])[name])
		src["path"] = "assets/" + name
		for _, k := range []string{"width", "height", "size_bytes", "sha256"} {
			src[k] = sf[k]
		}
		for _, k := range []string{"x", "y", "opacity", "clip"} {
			l[k] = ml[k]
		}
		layers = append(layers, l)
		rlayers = append(rlayers, map[string]interface{}{"layer_id": l["layer_id"], "source_task_key": pixelMap(src["origin"])["task_key"], "path": src["path"], "x": l["x"], "y": l["y"], "opacity": l["opacity"], "clip": l["clip"]})
		if e = os.WriteFile(filepath.Join(d.Root, filepath.FromSlash(pixelText(src, "path"))), compositionRead(t, name), 0600); e != nil {
			t.Fatal(e)
		}
	}
	b["layers"] = layers
	rv, e := teamPixelParse([]byte(pixelText(pixelMap(b["recipe"]), "body")))
	if e != nil {
		t.Fatal(e)
	}
	recipe := pixelMap(rv)
	recipe["canvas"] = b["canvas"]
	recipe["layers"] = rlayers
	raw := compositionCanonical(recipe)
	pixelMap(b["recipe"])["body"] = raw
	pixelMap(b["recipe"])["sha256"] = teamNativeDigest([]byte(raw))
	body := compositionCanonical(b)
	binding, e := teamCompositionBinding(body, teamNativeDigest([]byte(body)))
	if e != nil {
		t.Fatal(e)
	}
	execution := map[string]interface{}{"operation_id": strings.Repeat("1", 32), "grant_id": strings.Repeat("2", 32), "visual_binding_digest": strings.Repeat("3", 64), "start_id": strings.Repeat("4", 32)}
	return teamCompositionCommand{Root: d.Root, Identity: d.RootIdentity, Expires: time.Now().Add(25 * time.Second).UnixMilli(), Key: strings.Repeat("a", 64), Binding: binding, Digest: teamNativeDigest([]byte(body)), Execution: execution, WriteRoots: []string{filepath.Join(d.Root, "assets", "composed.png")}, ProofDirectory: t.TempDir()}
}
func compositionWire(c teamCompositionCommand) map[string]interface{} {
	body := compositionCanonical(c.Binding)
	digest := teamNativeDigest([]byte(body))
	return map[string]interface{}{"version": 1, "action": "compose_image_assets", "operation_key": c.Key, "root": c.Root, "root_identity": c.Identity, "write_roots": c.WriteRoots, "proof_directory": c.ProofDirectory, "expires_at_ms": c.Expires, "scope": c.Binding["scope"], "binding_body": body, "binding_digest": digest, "arguments": map[string]interface{}{"binding_digest": digest}, "execution": c.Execution}
}
func TestTeamVisualCompositionRealPublishAndSourceLeases(t *testing.T) {
	c := compositionFixture(t)
	var preview map[string]interface{}
	calls := 0
	result, e := executeTeamVisualComposition(context.Background(), c, func(r map[string]interface{}) error {
		calls++
		preview = r
		for _, v := range c.Binding["layers"].([]interface{}) {
			p := filepath.Join(c.Root, filepath.FromSlash(pixelText(pixelMap(pixelMap(v)["source"]), "path")))
			if e := os.WriteFile(p, []byte("changed"), 0600); e == nil {
				t.Fatal("source not pinned")
			}
		}
		if e := os.Rename(filepath.Join(c.Root, "assets"), filepath.Join(c.Root, "moved")); e == nil {
			t.Fatal("ancestor not pinned")
		}
		return nil
	})
	if e != nil || calls != 1 || !reflect.DeepEqual(result, preview) || result["success"] != true {
		t.Fatalf("%v %+v", e, result)
	}
	raw, e := os.ReadFile(filepath.Join(c.Root, "assets", "composed.png"))
	if e != nil {
		t.Fatal(e)
	}
	ref := compositionRead(t, "reference.png")
	cmp, e := teamvisual.Compare(context.Background(), ref, raw, teamvisual.Binding{Width: 3, Height: 2, ReferenceSHA256: teamNativeDigest(ref), ActualSHA256: teamNativeDigest(raw)})
	if e != nil || !cmp.Equal || cmp.ActualPixelsSHA256 != "eb48c96bbf3c0944a325a527fd693c1e47104e99d45f7a39aee7e4948da102c7" {
		t.Fatalf("%v %+v", e, cmp)
	}
	if _, e = os.Stat(filepath.Join(c.Root, "assets", "reference.png")); !os.IsNotExist(e) {
		t.Fatal("composition needed local A")
	}
	if e = os.WriteFile(filepath.Join(c.Root, "assets", "red-strip.png"), []byte("after close"), 0600); e != nil {
		t.Fatal("lease not released", e)
	}
}
func TestTeamVisualCompositionWireAndNoModelExecution(t *testing.T) {
	c := compositionFixture(t)
	wire := compositionWire(c)
	raw, _ := json.Marshal(wire)
	ack, _ := json.Marshal(map[string]interface{}{"version": 1, "action": "commit", "operation_key": c.Key})
	var out bytes.Buffer
	if e := runTeamVisualComposition(context.Background(), bytes.NewReader(append(append(raw, '\n'), append(ack, '\n')...)), &out); e != nil {
		t.Fatal(e)
	}
	lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte{'\n'})
	if len(lines) != 2 {
		t.Fatal(out.String())
	}
	first, _ := teamPixelParse(lines[0])
	last, _ := teamPixelParse(lines[1])
	if pixelMap(first)["phase"] != "ready" || pixelMap(last)["state"] != "completed" || !reflect.DeepEqual(pixelMap(first)["result"], pixelMap(last)["result"]) {
		t.Fatal(out.String())
	}
	for _, mutate := range []func(map[string]interface{}){func(m map[string]interface{}) { delete(m, "execution") }, func(m map[string]interface{}) { pixelMap(m["arguments"])["start_id"] = strings.Repeat("4", 32) }, func(m map[string]interface{}) { m["execution"] = nil }} {
		c := compositionFixture(t)
		m := compositionWire(c)
		mutate(m)
		raw, _ := json.Marshal(m)
		out.Reset()
		if e := runTeamVisualComposition(context.Background(), bytes.NewReader(append(raw, '\n')), &out); e == nil || out.Len() != 0 {
			t.Fatal("bad authority accepted")
		}
	}
}
func TestTeamVisualCompositionKnownInputsVersusUnknown(t *testing.T) {
	for _, mode := range []string{"missing", "changed", "dimensions", "invalid-png", "ancestor", "scope", "revoked", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			c := compositionFixture(t)
			source := pixelMap(pixelMap(c.Binding["layers"].([]interface{})[0])["source"])
			path := filepath.Join(c.Root, filepath.FromSlash(pixelText(source, "path")))
			want := ""
			ready := func(map[string]interface{}) error { return nil }
			switch mode {
			case "missing":
				os.Remove(path)
				want = "source_unavailable"
			case "changed":
				os.WriteFile(path, []byte("bad"), 0600)
				want = "source_changed"
			case "dimensions":
				source["width"] = int64(3)
				want = "source_changed"
			case "invalid-png":
				raw := []byte("not png")
				os.WriteFile(path, raw, 0600)
				source["sha256"] = teamNativeDigest(raw)
				source["size_bytes"] = int64(len(raw))
				want = "unsupported_png"
			case "ancestor":
				os.Rename(filepath.Join(c.Root, "assets"), filepath.Join(c.Root, "away"))
			case "scope":
				c.WriteRoots = []string{filepath.Join(c.Root, "other.png")}
			case "revoked":
				ready = func(map[string]interface{}) error { return errors.New("withdrawn") }
			case "conflict":
				os.WriteFile(filepath.Join(c.Root, "assets", "composed.png"), []byte("original"), 0600)
			}
			r, e := executeTeamVisualComposition(context.Background(), c, ready)
			if want != "" {
				if e != nil || r["success"] != false || pixelMap(r["facts"])["reason_code"] != want || pixelMap(r["facts"])["composition"] != nil || len(r["artifacts"].([]interface{})) != 0 {
					t.Fatalf("%v %+v", e, r)
				}
			} else if e == nil || r != nil {
				t.Fatalf("unknown converted to typed: %v %+v", e, r)
			}
			output, e := os.ReadFile(filepath.Join(c.Root, "assets", "composed.png"))
			if mode == "conflict" {
				if e != nil || string(output) != "original" {
					t.Fatal("overwrote existing output")
				}
			} else if !os.IsNotExist(e) {
				t.Fatalf("unexpected output %v", e)
			}
		})
	}
}
func TestTeamVisualCompositionStrictContract(t *testing.T) {
	c := compositionFixture(t)
	for _, mutate := range []func(map[string]interface{}){
		func(b map[string]interface{}) { pixelMap(b["reference"])["width"] = int64(4) }, func(b map[string]interface{}) { b["output_path"] = "assets/REFERENCE.png" }, func(b map[string]interface{}) {
			pixelMap(pixelMap(b["layers"].([]interface{})[0])["source"])["path"] = "assets/../bad.png"
		}, func(b map[string]interface{}) {
			pixelMap(pixelMap(pixelMap(b["layers"].([]interface{})[0])["source"])["origin"])["producer"] = map[string]interface{}{"kind": "image_operation"}
		}, func(b map[string]interface{}) {
			pixelMap(b["recipe"])["body"] = strings.Repeat(" ", 32768) + pixelText(pixelMap(b["recipe"]), "body")
		},
	} {
		raw := compositionCanonical(c.Binding)
		v, _ := teamPixelParse([]byte(raw))
		b := pixelMap(v)
		mutate(b)
		raw = compositionCanonical(b)
		if _, e := teamCompositionBinding(raw, teamNativeDigest([]byte(raw))); e == nil {
			t.Fatal("invalid binding accepted")
		}
	}
}
