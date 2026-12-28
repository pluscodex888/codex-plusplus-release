//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func runtimeInstalledTestManifest() teamRuntimeInstalledManifest {
	return teamRuntimeInstalledManifest{Schema: "team-runtime-electron-installed/v2", ProfileID: "fixed-v2", ExecutableSHA256: strings.Repeat("1", 64), HostSHA256: strings.Repeat("2", 64), FontSetSHA256: strings.Repeat("3", 64), SecurityEvidenceSHA256: strings.Repeat("4", 64), ElectronVersion: "42.11.11", ChromeVersion: "148.0.7778.96", NodeVersion: "24.15.0", Locale: "en-US", Timezone: "UTC", ColorScheme: "light"}
}

func TestTeamRuntimeInstalledManifestExactAuthority(t *testing.T) {
	m := runtimeInstalledTestManifest()
	raw, _ := json.Marshal(m)
	parsed, err := parseTeamRuntimeInstalledManifest(raw, teamNativeDigest(raw))
	if err != nil || parsed != m {
		t.Fatal(parsed, err)
	}
	if _, err = parseTeamRuntimeInstalledManifest(raw, strings.Repeat("0", 64)); !errors.Is(err, errTeamRuntimeCaptureUnavailable) {
		t.Fatal("digest not enforced", err)
	}
	var object map[string]any
	_ = json.Unmarshal(raw, &object)
	object["executable"] = `C:\Users\Developer\Chrome.exe`
	extra, _ := json.Marshal(object)
	if _, err = parseTeamRuntimeInstalledManifest(extra, teamNativeDigest(extra)); err == nil {
		t.Fatal("model-selected executable accepted")
	}
	m.SecurityEvidenceSHA256 = ""
	raw, _ = json.Marshal(m)
	if _, err = parseTeamRuntimeInstalledManifest(raw, teamNativeDigest(raw)); err == nil {
		t.Fatal("missing release evidence accepted")
	}
}

func TestTeamRuntimeInstalledWorkerScopeAndSingleUse(t *testing.T) {
	ctx := context.Background()
	if r, e := registeredTeamRuntimeCapture(ctx, "fixed-v2"); r != nil || !errors.Is(e, errTeamRuntimeCaptureUnavailable) {
		t.Fatal("ordinary proxy selected owner", r, e)
	}
	s := &teamRuntimeCaptureWorkerScope{pid: os.Getpid(), manifest: runtimeInstalledTestManifest()}
	ctx = context.WithValue(ctx, teamRuntimeCaptureWorkerScopeKey{}, s)
	if r, e := registeredTeamRuntimeCapture(ctx, "other"); r != nil || !errors.Is(e, errTeamRuntimeCaptureUnavailable) {
		t.Fatal("other profile", r, e)
	}
	r, e := registeredTeamRuntimeCapture(ctx, "fixed-v2")
	if e != nil || r == nil || s.runner != r {
		t.Fatal("fixed owner not selected", r, e)
	}
	if again, e := registeredTeamRuntimeCapture(ctx, "fixed-v2"); again != nil || !errors.Is(e, errTeamRuntimeCaptureUnavailable) {
		t.Fatal("worker reused", again, e)
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Capture(ctx, nil, teamRuntimeCaptureCommand{}, runtimeCaptureSpec{}); e == nil {
		t.Fatal("closed runner accepted")
	}
}

func TestTeamRuntimeInstalledProbeMissingRegistration(t *testing.T) {
	args, digest := os.Args, teamRuntimeCaptureRegistrationSHA256
	defer func() { os.Args = args; teamRuntimeCaptureRegistrationSHA256 = digest }()
	teamRuntimeCaptureRegistrationSHA256 = ""
	os.Args = []string{"worker.exe", "--team-capture-runtime-page"}
	var out bytes.Buffer
	if e := runTeamRuntimeCaptureWorker(context.Background(), strings.NewReader(`{"version":1,"action":"probe"}`), &out); e != nil {
		t.Fatal(e)
	}
	var result map[string]any
	if json.Unmarshal(out.Bytes(), &result) != nil || result["state"] != "unavailable" || result["reason_code"] != "registration_missing" {
		t.Fatal(out.String())
	}
	os.Args = append(os.Args, "--parent-pid=1")
	out.Reset()
	if e := runTeamRuntimeCaptureWorker(context.Background(), strings.NewReader(`{"version":1,"action":"probe"}`), &out); e == nil || out.Len() != 0 {
		t.Fatal("shared worker admitted", e, out.String())
	}
}

func TestTeamRuntimeInstalledLiveImageRefused(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	e = teamRuntimeDedicatedImageIdle(exe)
	if !errors.Is(e, errTeamRuntimeCaptureUnavailable) || e.Error() != "team_runtime_page_capture_unavailable:dedicated_image_in_use" {
		t.Fatal("own running image not refused", e)
	}
	if e = teamRuntimeDedicatedImageIdle("electron.exe"); !errors.Is(e, errTeamRuntimeCaptureUnavailable) {
		t.Fatal("relative image admitted", e)
	}
}

func TestTeamRuntimeInstalledOwnerFinalizerRetriesHeldHandle(t *testing.T) {
	// handleapi.h; x/sys v0.22.0 does not export this flag.
	// https://learn.microsoft.com/en-us/windows/win32/api/handleapi/nf-handleapi-sethandleinformation
	const protectFromClose = 0x00000002
	// The same actual native handle first refuses close, then becomes closable.
	// No child process, WFP rule or user desktop is created by this regression.
	h, e := windows.CreateEvent(nil, 0, 0, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		_ = windows.SetHandleInformation(h, protectFromClose, 0)
		_ = windows.CloseHandle(h)
	}()
	if e = windows.SetHandleInformation(h, protectFromClose, protectFromClose); e != nil {
		t.Fatal(e)
	}
	r := &teamRuntimeCaptureElectronRunner{rendererLease: &teamRuntimeRendererLease{process: h}}
	o := &teamRuntimeCaptureElectronOwner{runner: r, shutdownStarted: true}
	first := o.Close()
	if first == nil || o.finalized || r.rendererLease == nil || r.rendererLease.process != h {
		t.Fatal("failed close lost exact native owner", first, o.finalized)
	}
	if e = windows.SetHandleInformation(h, protectFromClose, 0); e != nil {
		t.Fatal(e)
	}
	second := o.Close()
	if second == nil || !errors.Is(second, first) || !o.finalized || r.rendererLease != nil {
		t.Fatal("retry lost first error or retained handle", first, second, o.finalized)
	}
}

func TestTeamRuntimeInstalledScopeRetainsLeaseAndFinalizesOwner(t *testing.T) {
	const protectFromClose = 0x2
	h, e := windows.CreateEvent(nil, 0, 0, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = windows.SetHandleInformation(h, protectFromClose, 0); _ = windows.CloseHandle(h) }()
	if e = windows.SetHandleInformation(h, protectFromClose, protectFromClose); e != nil {
		t.Fatal(e)
	}
	o := &teamRuntimeCaptureElectronOwner{}
	s := &teamRuntimeCaptureWorkerScope{imageLease: h, runner: &teamRuntimeRegisteredRunner{owner: o}}
	first := s.Close()
	if first == nil || s.imageLease != h || !o.finalized {
		t.Fatal("scope lost image handle or skipped owner", first, s.imageLease, o.finalized)
	}
	if e = windows.SetHandleInformation(h, protectFromClose, 0); e != nil {
		t.Fatal(e)
	}
	second := s.Close()
	if second == nil || !errors.Is(second, first) || s.imageLease != 0 {
		t.Fatal("scope failed retry/error retention", first, second, s.imageLease)
	}
}
