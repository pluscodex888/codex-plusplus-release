//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func runtimeResourcesFixture(t *testing.T) (teamRuntimeResourcesInput, runtimeCandidateManifest) {
	t.Helper()
	c, b, m := runtimeCandidateNativeFixture(t)
	// The original corpus has HTML/CSS/JS/JSON/font bytes. Add an actual tiny
	// PNG as a sixth real file. The font fixture proves byte supply, not parsing
	// or rendering a font; actual browser/font preflight is a separate gate.
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jB3cAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	m.Resources = append(m.Resources, runtimeCandidateResource{ID: "icon", Path: "site/icon.png", RequestPath: "/icon.png", Kind: "image", MimeType: "image/png", SHA256: teamNativeDigest(png), SizeBytes: runtimeCaptureInteger(len(png)), Required: false})
	if err = os.WriteFile(filepath.Join(c.Root, "site", "icon.png"), png, 0600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	b.Manifest.Body = string(raw)
	b.Manifest.SHA256 = teamNativeDigest(raw)
	b.Source.ManifestProducer.SHA256 = b.Manifest.SHA256
	b.Source.ManifestProducer.SizeBytes = runtimeCaptureInteger(len(raw))
	b.ResourceSetDigest, err = candidateResourceDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(c.Root, filepath.FromSlash(b.Manifest.Path)), raw, 0600); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(b)
	raw, err = candidateCanonicalRaw(raw)
	if err != nil {
		t.Fatal(err)
	}
	return teamRuntimeResourcesInput{Root: c.Root, RootIdentity: c.RootIdentity, BindingBody: string(raw), BindingDigest: teamNativeDigest(raw), Scope: c.Scope, ExpiresAtMS: int64(c.Expires)}, m
}

func TestTeamRuntimeResourcesRealBytesLeaseAndCopy(t *testing.T) {
	in, m := runtimeResourcesFixture(t)
	checks := 0
	r, err := openTeamRuntimeResources(context.Background(), in, func() error { checks++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for i, resource := range m.Resources {
		got, err := r.Read(resource.RequestPath)
		if err != nil || got.Index != i || got.Resource != resource || teamNativeDigest(got.Bytes) != resource.SHA256 {
			t.Fatalf("wrong source %d %v", i, err)
		}
		expected, err := os.ReadFile(filepath.Join(in.Root, filepath.FromSlash(resource.Path)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes, expected) {
			t.Fatal("not original full file")
		}
		got.Bytes[0] ^= 255
		fresh, err := r.Read(resource.RequestPath)
		if err != nil || !bytes.Equal(fresh.Bytes, expected) {
			t.Fatal("returned slice mutates frozen source", err)
		}
	}
	if err = os.WriteFile(filepath.Join(in.Root, filepath.FromSlash(m.Resources[0].Path)), []byte("changed"), 0600); err == nil {
		t.Fatal("pinned source writable")
	}
	if err = os.Rename(filepath.Join(in.Root, "site"), filepath.Join(in.Root, "site-old")); err == nil {
		t.Fatal("pinned ancestor replaceable")
	}
	if err = r.Verify(); err != nil {
		t.Fatal(err)
	}
	if checks < 2+len(m.Resources) {
		t.Fatal("authority not checked through reads")
	}
	r.Close()
	for _, f := range r.files {
		if f.lease != nil {
			t.Fatal("close retained frozen bytes/handle")
		}
	}
	if _, err = r.Read(m.Resources[0].RequestPath); err == nil {
		t.Fatal("closed source resurrected")
	}
	if err = os.WriteFile(filepath.Join(in.Root, filepath.FromSlash(m.Resources[0].Path)), []byte("after-close"), 0600); err != nil {
		t.Fatal("close leaked file lock", err)
	}
}

func TestTeamRuntimeResourcesRejectsChangedAuthorityAndSource(t *testing.T) {
	for _, kind := range []string{"missing_optional", "sha", "size", "parent", "root", "alias", "canceled", "expired", "scope", "binding", "owner"} {
		t.Run(kind, func(t *testing.T) {
			in, m := runtimeResourcesFixture(t)
			ctx := context.Background()
			current := func() error { return nil }
			path := filepath.Join(in.Root, filepath.FromSlash(m.Resources[len(m.Resources)-1].Path))
			switch kind {
			case "missing_optional":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "sha":
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				raw[0] ^= 1
				if err = os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			case "size":
				if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
					t.Fatal(err)
				}
			case "parent":
				if err := os.Rename(filepath.Dir(path), filepath.Dir(path)+"-gone"); err != nil {
					t.Fatal(err)
				}
			case "root":
				in.RootIdentity.File = "0"
			case "alias":
				if err := os.Link(path, path+".alias"); err != nil {
					t.Fatal(err)
				}
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "expired":
				in.ExpiresAtMS = 1
			case "scope":
				in.Scope.OwnerKey = strings.Repeat("0", 64)
			case "binding":
				in.BindingDigest = strings.Repeat("0", 64)
			case "owner":
				current = func() error { return errors.New("owner changed") }
			}
			r, err := openTeamRuntimeResources(ctx, in, current)
			if err == nil || r != nil {
				if r != nil {
					r.Close()
				}
				t.Fatal("invalid source published")
			}
		})
	}
}

func TestTeamRuntimeResourcesLifetimeIsLatched(t *testing.T) {
	for _, kind := range []string{"owner", "cancel", "unknown_path"} {
		t.Run(kind, func(t *testing.T) {
			in, m := runtimeResourcesFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var changed atomic.Bool
			r, err := openTeamRuntimeResources(ctx, in, func() error {
				if changed.Load() {
					return errors.New("owner changed")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			switch kind {
			case "owner":
				changed.Store(true)
				if r.Check() == nil {
					t.Fatal("owner change accepted")
				}
				changed.Store(false)
			case "cancel":
				cancel()
			case "unknown_path":
				if _, err = r.Read("/missing"); err == nil {
					t.Fatal("unknown path")
				}
			}
			if _, err = r.Read(m.Resources[0].RequestPath); err == nil {
				t.Fatal("invalidated source resurrected")
			}
			deadline := time.Now().Add(time.Second)
			for {
				r.mu.Lock()
				cleared := true
				for _, file := range r.files {
					if file.lease != nil {
						cleared = false
					}
				}
				r.mu.Unlock()
				if cleared {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("cancel did not clear leases")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}
