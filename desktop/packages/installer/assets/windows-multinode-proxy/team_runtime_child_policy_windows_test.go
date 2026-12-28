//go:build windows

package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestTeamRuntimeChildPolicyFlags(t *testing.T) {
	for flags := uint32(0); flags < 16; flags++ {
		p, err := teamRuntimeDecodeChildPolicy(flags)
		want := flags == 1 || flags == 3
		if (err == nil) != want || p.Flags != flags {
			t.Fatalf("flags=%d policy=%+v error=%v", flags, p, err)
		}
	}
}

func TestTeamRuntimeChildPolicyNative(t *testing.T) {
	if _, err := queryTeamRuntimeChildPolicy(0); err == nil {
		t.Fatal("missing process accepted")
	}
	// A real ordinary native process is not a sandbox renderer. Do not change
	// its mitigation flags or turn on a global machine policy for this test.
	p, err := queryTeamRuntimeChildPolicy(windows.CurrentProcess())
	t.Logf("ordinary native process child policy=%+v error=%v", p, err)
	if err == nil || p.Flags != 0 {
		t.Fatal("unexpected ordinary runner policy", p, err)
	}
}

func TestTeamRuntimeElectronChildPolicyCapture(t *testing.T) {
	testTeamRuntimeElectronOriginalCapture(t, false)
}
