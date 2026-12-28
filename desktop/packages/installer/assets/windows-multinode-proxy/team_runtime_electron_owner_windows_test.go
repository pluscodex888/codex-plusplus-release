//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTeamRuntimeElectronOwnerRejectsBeforeLaunch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, b, s := runtimeCaptureFixture(t)
	resources, err := openTeamRuntimeResources(ctx, teamRuntimeResourcesInput{Root: c.Root, RootIdentity: c.Identity, BindingBody: c.CandidateBody, BindingDigest: b.CandidateDigest, Scope: c.Scope, ExpiresAtMS: int64(c.Expires)}, func() error { return ctx.Err() })
	if err != nil {
		t.Fatal(err)
	}
	defer resources.Close()
	for _, mode := range []string{"unregistered-profile", "closed-owner"} {
		t.Run(mode, func(t *testing.T) {
			o := &teamRuntimeCaptureElectronOwner{}
			if mode == "closed-owner" {
				if err = o.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if result, e := o.Capture(ctx, resources, c, s); e == nil || result != nil || o.process != nil || o.runner != nil {
				t.Fatal("unauthenticated host launched", result, e)
			}
			if result, e := o.Capture(ctx, resources, c, s); e == nil || result != nil {
				t.Fatal("owner reused", result, e)
			}
			if err = o.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTeamRuntimeElectronPinnedInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host.cjs")
	body := []byte("trusted single bundle")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	if file, err := pinTeamRuntimeElectronFile(path, strings.Repeat("f", 64), 1024); err == nil || file != nil {
		t.Fatal("changed bytes accepted")
	}
	file, err := pinTeamRuntimeElectronFile(path, teamNativeDigest(body), 1024)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err = os.WriteFile(path, []byte("replacement"), 0600); err == nil {
		t.Fatal("pinned executable/entry allowed write")
	}
}
