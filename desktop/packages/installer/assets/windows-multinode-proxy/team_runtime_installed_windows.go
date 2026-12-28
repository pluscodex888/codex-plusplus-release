//go:build windows

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Release tooling may bind this digest only after the dedicated environment's
// pre-install environment gates pass; installation is checked afterwards. It is never read
// from a model argument, environment variable, workspace or user preference.
var teamRuntimeCaptureRegistrationSHA256 string

type teamRuntimeInstalledManifest struct {
	Schema                 string `json:"schema"`
	ProfileID              string `json:"profile_id"`
	ExecutableSHA256       string `json:"executable_sha256"`
	HostSHA256             string `json:"host_sha256"`
	FontSetSHA256          string `json:"font_set_sha256"`
	SecurityEvidenceSHA256 string `json:"security_evidence_sha256"`
	ElectronVersion        string `json:"electron_version"`
	ChromeVersion          string `json:"chrome_version"`
	NodeVersion            string `json:"node_version"`
	Locale                 string `json:"locale"`
	Timezone               string `json:"timezone"`
	ColorScheme            string `json:"color_scheme"`
}

type teamRuntimeUnavailableReason string

func (e teamRuntimeUnavailableReason) Error() string {
	return "team_runtime_page_capture_unavailable:" + string(e)
}
func (e teamRuntimeUnavailableReason) Is(target error) bool {
	return target == errTeamRuntimeCaptureUnavailable
}

type teamRuntimeCaptureWorkerScope struct {
	pid               int
	manifest          teamRuntimeInstalledManifest
	executable, entry string
	pins              []*os.File
	imageLease        windows.Handle
	reason            error
	used              atomic.Bool
	runner            *teamRuntimeRegisteredRunner
	closeErr          error
}
type teamRuntimeCaptureWorkerScopeKey struct{}

// Called only by main's exclusive early-return branch, before proxy/services
// or any concurrent USER work. LockOSThread alone cannot provide this boundary.
func runTeamRuntimeCaptureWorker(ctx context.Context, input io.Reader, output io.Writer) (err error) {
	if len(os.Args) != 2 || os.Args[1] != "--team-capture-runtime-page" {
		return errTeamRuntimeCapture
	}
	scope := &teamRuntimeCaptureWorkerScope{pid: os.Getpid()}
	defer func() { err = errors.Join(err, scope.Close()) }()
	scope.reason = scope.load()
	return runTeamRuntimeCapture(context.WithValue(ctx, teamRuntimeCaptureWorkerScopeKey{}, scope), input, output)
}

func (s *teamRuntimeCaptureWorkerScope) Close() error {
	if s.runner != nil {
		s.closeErr = errors.Join(s.closeErr, s.runner.Close())
	}
	if s.runner != nil && s.runner.owner != nil && s.runner.owner.process != nil {
		exit, e := s.runner.owner.process.Wait()
		if e != nil || exit.ActiveProcesses != 0 {
			// Retain image lease and pinned bytes until this one-shot Worker exits.
			// An unknown child exit never authorizes another host on the same path.
			s.closeErr = errors.Join(s.closeErr, e, errTeamRuntimePipeExit)
			return s.closeErr
		}
	}
	if s.runner != nil && s.runner.owner != nil && !s.runner.owner.finalized {
		s.closeErr = errors.Join(s.closeErr, errors.New("team_runtime_capture_cleanup_pending"))
		return s.closeErr
	}
	retained := s.pins[:0]
	for _, f := range s.pins {
		err := f.Close()
		if err != nil && !errors.Is(err, os.ErrClosed) {
			retained = append(retained, f)
			s.closeErr = errors.Join(s.closeErr, err)
		}
	}
	s.pins = retained
	if s.imageLease != 0 {
		err := windows.CloseHandle(s.imageLease)
		s.closeErr = errors.Join(s.closeErr, err)
		if err == nil {
			s.imageLease = 0
		}
	}
	return s.closeErr
}

func parseTeamRuntimeInstalledManifest(raw []byte, digest string) (teamRuntimeInstalledManifest, error) {
	var m teamRuntimeInstalledManifest
	if !teamImageOperationKey(digest) || teamNativeDigest(raw) != digest || decodeTeamVerificationStrict(raw, &m) != nil || len(raw) > 16384 ||
		m.Schema != "team-runtime-electron-installed/v2" || !candidateIdentifier(m.ProfileID) ||
		!teamImageOperationKey(m.ExecutableSHA256) || !teamImageOperationKey(m.HostSHA256) || !teamImageOperationKey(m.FontSetSHA256) || !teamImageOperationKey(m.SecurityEvidenceSHA256) {
		return m, teamRuntimeUnavailableReason("registration_invalid")
	}
	for _, v := range []string{m.ElectronVersion, m.ChromeVersion, m.NodeVersion, m.Locale, m.Timezone} {
		if !candidateIdentifier(v) {
			return m, teamRuntimeUnavailableReason("registration_invalid")
		}
	}
	if m.ColorScheme != "light" && m.ColorScheme != "dark" && m.ColorScheme != "no-preference" {
		return m, teamRuntimeUnavailableReason("registration_invalid")
	}
	return m, nil
}

func (s *teamRuntimeCaptureWorkerScope) load() error {
	if !teamImageOperationKey(teamRuntimeCaptureRegistrationSHA256) {
		return teamRuntimeUnavailableReason("registration_missing")
	}
	// The current TS caller spawns this Worker as the caller. There is no hidden
	// elevation or reuse of the unrelated LocalSystem proxy service. Delegated
	// WFP service authorization is not implemented/advertised by this version.
	if !windows.GetCurrentProcessToken().IsElevated() {
		return teamRuntimeUnavailableReason("network_fence_privilege_missing")
	}
	worker, err := os.Executable()
	if err != nil || !teamDirectoryAbsolute(worker) {
		return teamRuntimeUnavailableReason("worker_identity_invalid")
	}
	base := filepath.Join(filepath.Dir(worker), "team-runtime-capture")
	manifestFile, err := pinTeamRuntimeElectronFile(filepath.Join(base, "environment.json"), teamRuntimeCaptureRegistrationSHA256, 16384)
	if err != nil {
		return teamRuntimeUnavailableReason("registration_unreadable")
	}
	s.pins = append(s.pins, manifestFile)
	if _, err = manifestFile.Seek(0, io.SeekStart); err != nil {
		return teamRuntimeUnavailableReason("registration_unreadable")
	}
	raw, err := io.ReadAll(io.LimitReader(manifestFile, 16385))
	if err != nil {
		return teamRuntimeUnavailableReason("registration_unreadable")
	}
	if s.manifest, err = parseTeamRuntimeInstalledManifest(raw, teamRuntimeCaptureRegistrationSHA256); err != nil {
		return err
	}
	if err = s.loadFonts(base); err != nil {
		return err
	}
	security, err := pinTeamRuntimeElectronFile(filepath.Join(base, "security-evidence.json"), s.manifest.SecurityEvidenceSHA256, 1<<20)
	if err != nil {
		return teamRuntimeUnavailableReason("security_evidence_unreadable")
	}
	s.pins = append(s.pins, security)
	// Dedicated sibling layout is a release input, never a selected user Chrome
	// or Codex path. AppID filters affect every process sharing this exact image.
	s.executable, s.entry = filepath.Join(base, "browser", "electron.exe"), filepath.Join(base, "host.cjs")
	for _, f := range []struct {
		path, digest string
		limit        int64
	}{{s.executable, s.manifest.ExecutableSHA256, 256 << 20}, {s.entry, s.manifest.HostSHA256, 4 << 20}} {
		pin, e := pinTeamRuntimeElectronFile(f.path, f.digest, f.limit)
		if e != nil {
			return teamRuntimeUnavailableReason("registered_input_invalid")
		}
		s.pins = append(s.pins, pin)
	}
	name, err := windows.UTF16PtrFromString(`Global\TeamRuntimeCapture_` + teamNativeDigest([]byte(strings.ToLower(s.executable))))
	if err != nil {
		return teamRuntimeUnavailableReason("image_lease_invalid")
	}
	s.imageLease, err = windows.CreateMutex(nil, false, name)
	if err != nil {
		return teamRuntimeUnavailableReason("image_lease_busy")
	}
	if err = teamRuntimeDedicatedImageIdle(s.executable); err != nil {
		return err
	}
	return nil
}

// A known image-path fence must not accidentally isolate an already-running
// process. Unknown access to any same-basename process is a conservative refusal.
func teamRuntimeDedicatedImageIdle(executable string) error {
	if !teamDirectoryAbsolute(executable) || filepath.Clean(executable) != executable {
		return teamRuntimeUnavailableReason("dedicated_image_invalid")
	}
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return teamRuntimeUnavailableReason("process_inventory_unavailable")
	}
	defer windows.CloseHandle(h)
	var row windows.ProcessEntry32
	row.Size = uint32(unsafe.Sizeof(row))
	err = windows.Process32First(h, &row)
	for err == nil {
		if strings.EqualFold(windows.UTF16ToString(row.ExeFile[:]), filepath.Base(executable)) {
			p, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, row.ProcessID)
			if e != nil {
				return teamRuntimeUnavailableReason("same_name_process_unverifiable")
			}
			buf := make([]uint16, 32768)
			n := uint32(len(buf))
			e = windows.QueryFullProcessImageName(p, 0, &buf[0], &n)
			_ = windows.CloseHandle(p)
			if e != nil {
				return teamRuntimeUnavailableReason("same_name_process_unverifiable")
			}
			if strings.EqualFold(windows.UTF16ToString(buf[:n]), executable) {
				return teamRuntimeUnavailableReason("dedicated_image_in_use")
			}
		}
		err = windows.Process32Next(h, &row)
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return teamRuntimeUnavailableReason("process_inventory_unavailable")
	}
	return nil
}

func teamRuntimeInstalledStatus(ctx context.Context) (string, string) {
	if ctx == nil {
		return "unavailable", "dedicated_worker_required"
	}
	s, _ := ctx.Value(teamRuntimeCaptureWorkerScopeKey{}).(*teamRuntimeCaptureWorkerScope)
	if s == nil || s.pid != os.Getpid() {
		return "unavailable", "dedicated_worker_required"
	}
	if s.reason != nil {
		var r teamRuntimeUnavailableReason
		if errors.As(s.reason, &r) {
			return "unavailable", string(r)
		}
		return "unavailable", "registration_unavailable"
	}
	return "available", ""
}

func registeredTeamRuntimeCapture(ctx context.Context, profile string) (teamRuntimeCaptureRunner, error) {
	if state, reason := teamRuntimeInstalledStatus(ctx); state != "available" {
		return nil, teamRuntimeUnavailableReason(reason)
	}
	s, _ := ctx.Value(teamRuntimeCaptureWorkerScopeKey{}).(*teamRuntimeCaptureWorkerScope)
	if profile != s.manifest.ProfileID {
		return nil, teamRuntimeUnavailableReason("profile_not_registered")
	}
	if !s.used.CompareAndSwap(false, true) {
		return nil, teamRuntimeUnavailableReason("worker_already_used")
	}
	s.runner = &teamRuntimeRegisteredRunner{scope: s}
	return s.runner, nil
}

type teamRuntimeRegisteredRunner struct {
	scope      *teamRuntimeCaptureWorkerScope
	owner      *teamRuntimeCaptureElectronOwner
	diagnostic *os.File
	closed     bool
	closeErr   error
}

func (r *teamRuntimeRegisteredRunner) Capture(ctx context.Context, resources *teamRuntimeResources, c teamRuntimeCaptureCommand, spec runtimeCaptureSpec) (*teamRuntimeCaptureOutput, error) {
	if r.closed || r.scope == nil || r.scope.pid != os.Getpid() || r.owner != nil || ctx == nil || ctx.Err() != nil || spec.EnvironmentProfileID != r.scope.manifest.ProfileID {
		return nil, errTeamRuntimeCapture
	}
	if err := teamRuntimeDedicatedImageIdle(r.scope.executable); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "team-runtime-capture-")
	if err != nil {
		return nil, err
	}
	r.diagnostic, err = os.OpenFile(filepath.Join(dir, "host-stderr.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	windowsDir, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil, err
	}
	m := r.scope.manifest
	r.owner = &teamRuntimeCaptureElectronOwner{profile: teamRuntimeElectronHostProfile{
		Executable: r.scope.executable, ExecutableSHA256: m.ExecutableSHA256, HostEntry: r.scope.entry, HostSHA256: m.HostSHA256,
		Directory: dir, ElectronVersion: m.ElectronVersion, ChromeVersion: m.ChromeVersion, NodeVersion: m.NodeVersion, Diagnostic: r.diagnostic, ObserveText: true,
		Environment:        []string{"SystemRoot=" + windowsDir, "WINDIR=" + windowsDir, "TEMP=" + dir, "TMP=" + dir, "LOCALAPPDATA=" + dir, "APPDATA=" + dir, "USERPROFILE=" + dir, "ELECTRON_NO_ATTACH_CONSOLE=1"},
		CaptureEnvironment: teamRuntimeCaptureEnvironment{ProfileID: m.ProfileID, Browser: "electron-" + m.ElectronVersion, BrowserSHA256: m.ExecutableSHA256, Runner: "electron-private-host-v2", RunnerSHA256: m.HostSHA256, FontSetSHA256: m.FontSetSHA256, OS: "windows", RenderBackend: "electron-offscreen-software", CDPProtocol: "1.3", Locale: m.Locale, Timezone: m.Timezone, ColorScheme: m.ColorScheme, WidthCSS: spec.Viewport.WidthCSS, HeightCSS: spec.Viewport.HeightCSS, DPR: spec.Viewport.DPR},
	}}
	return r.owner.Capture(ctx, resources, c, spec)
}
func (r *teamRuntimeRegisteredRunner) Close() error {
	r.closed = true
	if r.owner != nil {
		r.closeErr = errors.Join(r.closeErr, r.owner.Close())
	}
	if r.diagnostic != nil {
		err := r.diagnostic.Close()
		if err == nil || errors.Is(err, os.ErrClosed) {
			r.diagnostic = nil
		} else {
			r.closeErr = errors.Join(r.closeErr, err)
		}
	}
	return r.closeErr
}
