//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// The installed registry must supply this immutable configuration. No command,
// model argument, environment variable or directory discovery selects it.
// Keeping the owner lazy is essential: the original capture dispatcher creates
// its durable start marker and resource lease before Capture can launch a host.
type teamRuntimeElectronHostProfile struct {
	Executable, ExecutableSHA256, HostEntry, HostSHA256, Directory string
	ElectronVersion, ChromeVersion, NodeVersion                    string
	Environment                                                    []string
	Diagnostic                                                     *os.File
	CaptureEnvironment                                             teamRuntimeCaptureEnvironment
	ObserveFonts                                                   func(context.Context, *teamRuntimeCDP, string) (string, error)
	// Trusted assembly only. This records generic text/font facts but cannot
	// establish an available installed environment or complete font provenance.
	ObserveText bool
}

type teamRuntimeCaptureElectronOwner struct {
	profile         teamRuntimeElectronHostProfile
	attempted       bool
	closed          bool
	process         *teamRuntimePipeProcess
	runner          *teamRuntimeCaptureElectronRunner
	pins            []*os.File
	ready           json.RawMessage
	closeMu         sync.Mutex
	closeErr        error
	shutdownStarted bool
	finalized       bool
	fenceFinalized  bool
	imageFence      *teamRuntimeImageFence
	desktop         *teamRuntimeOwnedDesktop
}

func pinTeamRuntimeElectronFile(path, digest string, budget int64) (*os.File, error) {
	if !teamDirectoryAbsolute(path) || filepath.Clean(path) != path || !teamImageOperationKey(digest) {
		return nil, errTeamRuntimeCapture
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), "team-electron-pinned-input")
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > budget {
		f.Close()
		return nil, errTeamRuntimeCapture
	}
	raw, err := io.ReadAll(io.LimitReader(f, budget+1))
	if err != nil || int64(len(raw)) > budget || teamNativeDigest(raw) != digest {
		f.Close()
		return nil, errTeamRuntimeCapture
	}
	return f, nil
}

func (o *teamRuntimeCaptureElectronOwner) Capture(ctx context.Context, resources *teamRuntimeResources, c teamRuntimeCaptureCommand, s runtimeCaptureSpec) (_ *teamRuntimeCaptureOutput, err error) {
	if o == nil || o.closed || o.attempted || resources == nil || ctx == nil || ctx.Err() != nil {
		return nil, errTeamRuntimeCapture
	}
	o.attempted = true
	defer func() {
		if err != nil {
			err = errors.Join(err, o.Close())
		}
	}()
	p := o.profile
	if !p.ObserveText && p.ObserveFonts == nil || p.Diagnostic == nil || !validTeamRuntimeCaptureEnvironment(p.CaptureEnvironment, s) ||
		p.CaptureEnvironment.RenderBackend != "electron-offscreen-software" || p.CaptureEnvironment.Browser != "electron-"+p.ElectronVersion ||
		p.CaptureEnvironment.BrowserSHA256 != p.ExecutableSHA256 || p.CaptureEnvironment.RunnerSHA256 != p.HostSHA256 ||
		resources.input.BindingBody != c.CandidateBody || resources.input.Root != c.Root || resources.input.RootIdentity != c.Identity {
		return nil, errTeamRuntimeCapture
	}
	if err = resources.Verify(); err != nil {
		return nil, err
	}
	for _, item := range []struct {
		path, digest string
		budget       int64
	}{{p.Executable, p.ExecutableSHA256, 256 * 1024 * 1024}, {p.HostEntry, p.HostSHA256, 4 * 1024 * 1024}} {
		file, e := pinTeamRuntimeElectronFile(item.path, item.digest, item.budget)
		if e != nil {
			return nil, e
		}
		o.pins = append(o.pins, file)
	}
	deadline, bounded := ctx.Deadline()
	if !bounded || time.Until(deadline) <= 0 || time.Until(deadline) > 120*time.Second {
		return nil, errTeamRuntimeCapture
	}
	// The native owner pins the only executable before installing exact-image
	// network filters. No page/model-selected path reaches this constructor.
	o.imageFence, err = newTeamRuntimeImageFence(p.Executable)
	if err != nil {
		return nil, err
	}
	o.process, o.desktop, err = startTeamRuntimeCaptureDesktop(ctx, teamRuntimePipeLaunch{Executable: p.Executable, Directory: p.Directory, Environment: append([]string{}, p.Environment...), Diagnostic: p.Diagnostic, StandardIO: true,
		Limits:    teamRuntimePipeLimits{MessageBytes: 90 * 1024 * 1024, TotalBytes: 512 * 1024 * 1024, Processes: 16, JobMemoryBytes: 2 * 1024 * 1024 * 1024},
		Arguments: func(uint32, uint32) ([]string, error) { return []string{p.HostEntry, p.Directory}, nil }})
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(resources.manifest.Resources))
	entry := ""
	for _, r := range resources.manifest.Resources {
		rows = append(rows, map[string]any{"path": r.RequestPath, "sha256": r.SHA256, "size": r.SizeBytes, "mime": r.MimeType})
		if r.ID == resources.manifest.EntryResourceID {
			entry = r.RequestPath
		}
	}
	init, _ := json.Marshal(map[string]any{"schema": "team-runtime-electron-init/v1", "operation_key": c.Key, "input": map[string]any{"deadline": deadline.UnixMilli(), "entryPath": entry,
		"viewport": map[string]any{"width": s.Viewport.WidthCSS, "height": s.Viewport.HeightCSS, "dpr": s.Viewport.DPR}, "environment": map[string]string{"locale": p.CaptureEnvironment.Locale, "timezone": p.CaptureEnvironment.Timezone, "colorScheme": p.CaptureEnvironment.ColorScheme}, "resources": rows}})
	// The same original Job bounds a stalled pipe write/read. The narrower
	// startup deadline closes that exact owned process, not an arbitrary PID.
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	stop := context.AfterFunc(startup, func() { _ = o.process.Close() })
	defer func() { stop(); cancel() }()
	if err = o.process.WriteMessage(init); err != nil {
		return nil, err
	}
	ready, err := o.process.ReadMessage()
	if err != nil {
		return nil, err
	}
	if !stop() || startup.Err() != nil {
		return nil, runtimeElectronError("startup_deadline")
	}
	cancel()
	var hello struct {
		Schema   string `json:"schema"`
		Key      string `json:"operation_key"`
		Identity struct {
			Profile       string `json:"profile"`
			Partition     string `json:"partition"`
			WebContentsID int    `json:"webContentsId"`
			TargetID      string `json:"targetId"`
			ContextID     string `json:"browserContextId"`
			SessionID     string `json:"sessionId"`
			FrameID       string `json:"frameId"`
			Backend       string `json:"captureBackend"`
		} `json:"identity"`
		Versions struct {
			Electron string `json:"electron"`
			Chrome   string `json:"chrome"`
			Node     string `json:"node"`
		} `json:"versions"`
	}
	if len(ready) > 8192 || decodeTeamVerificationStrict(ready, &hello) != nil || hello.Schema != "team-runtime-electron-ready/v1" || hello.Key != c.Key || hello.Identity.WebContentsID < 1 || hello.Identity.Backend != "electron-offscreen-paint" || hello.Versions.Electron != p.ElectronVersion || hello.Versions.Chrome != p.ChromeVersion || hello.Versions.Node != p.NodeVersion {
		return nil, runtimeElectronError("ready_identity")
	}
	o.ready = append(json.RawMessage(nil), ready...)
	a := teamRuntimeElectronAttachment{Profile: hello.Identity.Profile, Partition: hello.Identity.Partition, ContextID: hello.Identity.ContextID, TargetID: hello.Identity.TargetID, SessionID: hello.Identity.SessionID, FrameID: hello.Identity.FrameID}
	transport, err := newTeamRuntimeElectronTransport(ctx, o.process, c.Key, a)
	if err != nil {
		return nil, err
	}
	cdp, err := newTeamRuntimeCDP(ctx, transport)
	if err != nil {
		_ = transport.Close()
		return nil, err
	}
	o.runner = &teamRuntimeCaptureElectronRunner{process: o.process, transport: transport, cdp: cdp, environment: p.CaptureEnvironment, observeText: p.ObserveText,
		rendererImage: p.Executable, webContentsID: hello.Identity.WebContentsID}
	if p.ObserveFonts != nil {
		o.runner.fonts = func(ctx context.Context, session string) (string, error) { return p.ObserveFonts(ctx, cdp, session) }
	}
	return o.runner.Capture(ctx, resources, c, s)
}

func (o *teamRuntimeCaptureElectronOwner) Close() error {
	if o == nil {
		return errTeamRuntimeCapture
	}
	o.closeMu.Lock()
	defer o.closeMu.Unlock()
	if o.finalized {
		return o.closeErr
	}
	o.closed = true
	if !o.shutdownStarted {
		o.shutdownStarted = true
		if o.runner != nil {
			o.closeErr = errors.Join(o.closeErr, o.runner.Close())
		} else if o.process != nil {
			o.closeErr = errors.Join(o.closeErr, o.process.Close())
		}
	}
	// A failed finalizer retains its exact handles and can be retried. The
	// original failure remains observable even when subsequent cleanup succeeds.
	if o.runner != nil {
		o.closeErr = errors.Join(o.closeErr, o.runner.closeRendererLease())
	}
	// Fence/USER handles cannot be released while an owned descendant lives.
	if o.process != nil {
		exit, err := o.process.Wait()
		if err != nil || exit.ActiveProcesses != 0 {
			o.closeErr = errors.Join(o.closeErr, err, errTeamRuntimePipeExit)
			return o.closeErr
		}
	}
	if o.imageFence != nil && !o.fenceFinalized {
		err := errors.Join(o.imageFence.Close(), o.imageFence.verifyRemoved())
		o.closeErr = errors.Join(o.closeErr, err)
		o.fenceFinalized = err == nil
	}
	o.closeErr = errors.Join(o.closeErr, o.desktop.Close())
	retained := o.pins[:0]
	for _, pin := range o.pins {
		err := pin.Close()
		if err != nil && !errors.Is(err, os.ErrClosed) {
			retained = append(retained, pin)
			o.closeErr = errors.Join(o.closeErr, err)
		}
	}
	o.pins = retained
	o.finalized = (o.imageFence == nil || o.fenceFinalized) && (o.desktop == nil || o.desktop.station == 0 && o.desktop.desktop == 0) && len(o.pins) == 0 && (o.runner == nil || o.runner.rendererLease == nil)
	return o.closeErr
}
