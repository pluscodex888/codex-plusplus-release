//go:build windows

package main

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestTeamRuntimeRendererTokenRejectsAmbient(t *testing.T) {
	if err := (*teamRuntimeRendererLease)(nil).RestrictedToken(); err == nil {
		t.Fatal("nil lease accepted")
	}
	if err := (&teamRuntimeRendererLease{}).RestrictedToken(); err == nil {
		t.Fatal("closed lease accepted")
	}
	// The current native test runner's ordinary primary token must not be
	// promoted into renderer authority. Never close this pseudo process handle.
	l := &teamRuntimeRendererLease{process: windows.CurrentProcess()}
	if err := l.RestrictedToken(); err == nil {
		t.Fatal("ambient native owner admitted as sandbox renderer")
	}
}

func TestTeamRuntimeSharedOperationGrammar(t *testing.T) {
	for _, s := range []string{"", strings.Repeat("a", 63), strings.Repeat("a", 65), strings.Repeat("A", 64), strings.Repeat("g", 64), strings.Repeat("0", 63) + "\n"} {
		if teamImageOperationKey(s) {
			t.Fatal("invalid operation digest accepted", s)
		}
	}
	if !teamImageOperationKey(strings.Repeat("f", 64)) || !teamImageOperationKey(strings.Repeat("0", 64)) || bridgeTeamControlBodyLimit != 4<<20 {
		t.Fatal("shared grammar or body budget changed")
	}
}
