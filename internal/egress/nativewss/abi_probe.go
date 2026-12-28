package nativewss

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

var (
	ErrProbePath      = errors.New("nativewss: probe requires an absolute library path")
	ErrProbeIntegrity = errors.New("nativewss: probe library integrity mismatch")
	ErrProbeContract  = errors.New("nativewss: probe library contract violation")
	ErrProbeReload    = errors.New("nativewss: resident probe library changed; process restart required")
)

// ProbeInfo records ABI observations, not transport availability. Even a valid
// ABI and successful engine creation do not qualify a native WSS implementation.
type ProbeInfo struct {
	SHA256        string
	ABI           ABIVersion
	EngineStatus  int32
	EngineCreated bool
}

type probeLibrary interface {
	version() (ABIVersion, error)
	verifyExports() error
	createEngine() (int32, uintptr, error)
	destroyEngine(uintptr)
	close() error
}

type residentProbe struct {
	library probeLibrary // Own the module for the remaining process lifetime.
	info    ProbeInfo
	err     error
}

// Probe creation is a startup operation with no Go callbacks. Serialize it
// with lookup so concurrent probes cannot load or initialize the same module
// twice. Entries are never removed, including failed engine attempts.
var residentProbes = struct {
	sync.Mutex
	byPath map[string]*residentProbe
}{byPath: make(map[string]*residentProbe)}

var probeExports = [...]string{
	"gptws_abi_major", "gptws_abi_minor",
	"gptws_engine_create", "gptws_engine_destroy",
	"gptws_connection_connect", "gptws_connection_destroy",
	"gptws_connection_wait_open", "gptws_connection_cancel",
	"gptws_connection_close", "gptws_connection_state_of",
	"gptws_connection_send_message", "gptws_connection_read_message",
	"gptws_connection_last_error", "gptws_status_name",
}

// These are required in addition to the 14 scalar ABI exports before a Go
// adapter may bind message or close calls. The by-value forms are retained for
// C callers but are not a portable purego contract.
var probeMessageExports = [...]string{
	"gptws_connection_close_ptr",
	"gptws_connection_send_message_ptr",
}

// ProbeLibrary checks a caller-pinned native artifact and exercises only its
// ABI and engine creation boundary. It never dials a socket, selects a
// transport or falls back to a Go implementation. Once engine creation is
// attempted, the module is intentionally kept resident until process exit:
// Chromium process globals and worker code can outlive a null/failed engine,
// so FreeLibrary/Dlclose at that point is unsafe. Upgrade by restarting the
// process. Loading a library executes native initializers, so expectedSHA256
// must come from a trusted artifact record. The file must not be replaced
// during this synchronous call. Repeated calls recheck the file's hash and
// reuse the first engine observation, including errors; they do not reload or
// recreate the engine. A changed resident path requires a process restart.
func ProbeLibrary(path, expectedSHA256 string) (ProbeInfo, error) {
	return probeLibraryWithLoader(path, expectedSHA256, openProbeLibrary)
}

func probeLibraryWithLoader(path, expectedSHA256 string, open func(string) (probeLibrary, error)) (info ProbeInfo, err error) {
	if !filepath.IsAbs(path) {
		return info, ErrProbePath
	}
	expected, decodeErr := hex.DecodeString(expectedSHA256)
	if decodeErr != nil || len(expected) != sha256.Size {
		return info, ErrProbeIntegrity
	}
	file, err := os.Open(path)
	if err != nil {
		return info, fmt.Errorf("nativewss: open probe artifact: %w", err)
	}
	stat, statErr := file.Stat()
	if statErr != nil || !stat.Mode().IsRegular() {
		_ = file.Close()
		return info, ErrProbeIntegrity
	}
	hash := sha256.New()
	_, readErr := io.Copy(hash, file)
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		return info, fmt.Errorf("nativewss: read probe artifact: %w", errors.Join(readErr, closeErr))
	}
	info.SHA256 = hex.EncodeToString(hash.Sum(nil))
	if info.SHA256 != strings.ToLower(expectedSHA256) {
		return info, ErrProbeIntegrity
	}
	path = filepath.Clean(path)
	key := path
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	residentProbes.Lock()
	defer residentProbes.Unlock()
	if cached := residentProbes.byPath[key]; cached != nil {
		if cached.info.SHA256 != info.SHA256 {
			return info, fmt.Errorf("%w: %s: loaded SHA256=%s, requested SHA256=%s", ErrProbeReload, path, cached.info.SHA256, info.SHA256)
		}
		return cached.info, cached.err
	}
	library, err := open(path)
	if err != nil {
		return info, err
	}
	closeLibrary := true
	defer func() {
		if closeLibrary {
			err = errors.Join(err, library.close())
		}
	}()
	info.ABI, err = library.version()
	if err != nil {
		return info, err
	}
	if err = info.ABI.Validate(ABIVersion{Major: ABIMajor, Minor: ABIMinor}); err != nil {
		return info, err
	}
	if err = library.verifyExports(); err != nil {
		return info, err
	}
	// Retain BEFORE the call: even a failed/null engine can have started
	// process-global workers. Destroying an engine does not stop those workers.
	// An interrupted call also leaves a diagnostic cached failure, never an
	// apparent success or permission to unload/retry the same module.
	cached := &residentProbe{
		library: library,
		info:    info,
		err:     fmt.Errorf("%w: engine probe did not complete; process restart required", ErrProbeContract),
	}
	residentProbes.byPath[key] = cached
	closeLibrary = false
	info, err = observeProbeEngine(library, info)
	cached.info, cached.err = info, err
	return info, err
}

func observeProbeEngine(library probeLibrary, info ProbeInfo) (ProbeInfo, error) {
	status, engine, err := library.createEngine()
	if engine != 0 {
		defer library.destroyEngine(engine)
	}
	info.EngineStatus, info.EngineCreated = status, engine != 0
	if err != nil {
		return info, err
	}
	// Engine creation is synchronous: PENDING and successful null handles are
	// invalid here. An error must not hand ownership of a live engine to callers.
	if status > 0 || (status == 0) != (engine != 0) {
		return info, ErrProbeContract
	}
	return info, nil
}
