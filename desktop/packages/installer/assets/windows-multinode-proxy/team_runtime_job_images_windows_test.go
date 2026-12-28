//go:build windows

package main

import (
	"path/filepath"
	"testing"
)

func TestTeamRuntimeJobImageAudit(t *testing.T) {
	spec, ctx, _ := teamRuntimeTestLaunch(t, "echo", 0)
	p, err := startTeamRuntimePipeProcess(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	teamRuntimeReadReady(t, p)
	rows, err := auditTeamRuntimeJobImages(p.job, []string{spec.Executable})
	t.Logf("owned helper expected=%s observed=%+v", spec.Executable, rows)
	if err != nil || len(rows) != 1 || rows[0].PID != p.pid {
		t.Fatal("native Job identity", rows, err)
	}
	if _, err = auditTeamRuntimeJobImages(p.job, []string{filepath.Join(spec.Directory, "different.exe")}); err == nil {
		t.Fatal("unknown image accepted")
	}
	if _, err = auditTeamRuntimeJobImages(0, []string{spec.Executable}); err == nil {
		t.Fatal("ambient Job accepted")
	}
	if _, err = auditTeamRuntimeJobImages(p.job, []string{"relative.exe"}); err == nil {
		t.Fatal("relative image accepted")
	}
	if err = p.WriteMessage([]byte(`{"quit":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = p.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	exit, err := p.Wait()
	if err != nil || exit.ExitCode != 0 || exit.ActiveProcesses != 0 {
		t.Fatal(exit, err)
	}
	if _, err = auditTeamRuntimeJobImages(p.job, []string{spec.Executable}); err == nil {
		t.Fatal("empty completed Job accepted as live")
	}
}
