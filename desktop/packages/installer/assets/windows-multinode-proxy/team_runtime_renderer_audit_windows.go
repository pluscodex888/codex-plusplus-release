//go:build windows

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Native assembly only. Caller owns this live Job and a newly created outside
// sentinel; neither PID nor paths are accepted from a model or page message.
// Observation is not an installed capability or a complete sandbox verdict.
type teamRuntimeRendererAudit struct {
	PID                      uint32 `json:"pid"`
	Image                    string `json:"image"`
	InOwnedJob               bool   `json:"in_owned_job"`
	Integrity                string `json:"integrity"`
	AppContainer             bool   `json:"app_container"`
	RestrictingSIDs          uint32 `json:"restricting_sids"`
	SandboxInert             bool   `json:"sandbox_inert"`
	OutsideReadDenied        bool   `json:"outside_read_denied"`
	OutsideReadError         string `json:"outside_read_error"`
	RestrictiveTokenObserved bool   `json:"restrictive_token_observed"`
}

func auditTeamRuntimeRenderer(job windows.Handle, pid uint32, expectedImage, outsideSentinel string) (out teamRuntimeRendererAudit, err error) {
	out.PID = pid
	if job == 0 || pid == 0 || !teamDirectoryAbsolute(expectedImage) || !teamDirectoryAbsolute(outsideSentinel) || filepath.Clean(expectedImage) != expectedImage || filepath.Clean(outsideSentinel) != outsideSentinel {
		return out, errors.New("renderer audit requires native-owned identity")
	}
	// Pin both actual objects for the whole query/impersonation. PID reuse is
	// checked against the held Job and exact image, not accepted by a JSON claim.
	var owned windows.Handle
	if err = windows.DuplicateHandle(windows.CurrentProcess(), job, windows.CurrentProcess(), &owned, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return out, err
	}
	defer windows.CloseHandle(owned)
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return out, err
	}
	defer windows.CloseHandle(p)
	var inJob uint32
	ok, _, callErr := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(p), uintptr(owned), uintptr(unsafe.Pointer(&inJob)))
	if ok == 0 {
		return out, callErr
	}
	if inJob != 1 {
		return out, errors.New("renderer is outside owned Job")
	}
	out.InOwnedJob = true
	if state, e := windows.WaitForSingleObject(p, 0); e != nil || state != uint32(windows.WAIT_TIMEOUT) {
		return out, errors.New("renderer is not live")
	}
	var image [1024]uint16
	size := uint32(len(image))
	if err = windows.QueryFullProcessImageName(p, 0, &image[0], &size); err != nil {
		return out, err
	}
	out.Image = windows.UTF16ToString(image[:size])
	if !strings.EqualFold(out.Image, expectedImage) {
		return out, errors.New("renderer image differs from pinned executable")
	}
	var primary windows.Token
	if err = windows.OpenProcessToken(p, windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &primary); err != nil {
		return out, err
	}
	defer primary.Close()
	read := func(class uint32) ([]byte, error) {
		data := make([]byte, 8192)
		var n uint32
		if e := windows.GetTokenInformation(primary, class, &data[0], uint32(len(data)), &n); e != nil {
			return nil, e
		}
		if n < 4 || n > uint32(len(data)) {
			return nil, errors.New("renderer token field size")
		}
		return data[:n], nil
	}
	value, e := read(windows.TokenIntegrityLevel)
	if e != nil {
		return out, e
	}
	if len(value) < int(unsafe.Sizeof(windows.Tokenmandatorylabel{})) {
		return out, errors.New("renderer integrity field size")
	}
	out.Integrity = (*windows.Tokenmandatorylabel)(unsafe.Pointer(&value[0])).Label.Sid.String()
	runtime.KeepAlive(value)
	value, e = read(teamRuntimeTokenIsAppContainer)
	if e != nil {
		return out, e
	}
	out.AppContainer = *(*uint32)(unsafe.Pointer(&value[0])) == 1
	value, e = read(windows.TokenSandBoxInert)
	if e != nil {
		return out, e
	}
	out.SandboxInert = *(*uint32)(unsafe.Pointer(&value[0])) != 0
	value, e = read(windows.TokenRestrictedSids)
	if e != nil {
		return out, e
	}
	out.RestrictingSIDs = *(*uint32)(unsafe.Pointer(&value[0]))
	out.RestrictiveTokenObserved = !out.SandboxInert && (out.AppContainer || out.RestrictingSIDs > 0) && (out.Integrity == "S-1-16-4096" || out.Integrity == "S-1-16-0")
	var token windows.Token
	if err = windows.DuplicateTokenEx(primary, windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &token); err != nil {
		return out, err
	}
	defer token.Close()
	name, e := windows.UTF16PtrFromString(outsideSentinel)
	if e != nil {
		return out, e
	}
	type witness struct {
		denied        bool
		open, cleanup error
	}
	done := make(chan witness, 1)
	go func() {
		runtime.LockOSThread()
		if e := windows.SetThreadToken(nil, token); e != nil {
			runtime.UnlockOSThread()
			done <- witness{cleanup: e}
			return
		}
		h, openErr := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		var closeErr error
		if openErr == nil {
			closeErr = windows.CloseHandle(h)
		}
		revertErr := windows.RevertToSelf()
		// If revert fails, ending this locked goroutine destroys its OS thread;
		// never return a still-impersonating thread to the scheduler.
		if revertErr == nil {
			runtime.UnlockOSThread()
		}
		done <- witness{denied: errors.Is(openErr, windows.ERROR_ACCESS_DENIED), open: openErr, cleanup: errors.Join(closeErr, revertErr)}
	}()
	w := <-done
	runtime.KeepAlive(name)
	out.OutsideReadDenied = w.denied
	if w.open != nil {
		out.OutsideReadError = w.open.Error()
	}
	if w.cleanup != nil {
		return out, fmt.Errorf("renderer token audit cleanup: %w", w.cleanup)
	}
	if state, e := windows.WaitForSingleObject(p, 0); e != nil || state != uint32(windows.WAIT_TIMEOUT) {
		return out, errors.New("renderer exited during audit")
	}
	return out, nil
}
