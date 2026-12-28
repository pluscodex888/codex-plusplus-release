//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type teamRuntimeOwnedDesktop struct{ station, desktop windows.Handle }

func (d *teamRuntimeOwnedDesktop) Close() error {
	if d == nil {
		return nil
	}
	u := windows.NewLazySystemDLL("user32.dll")
	var result error
	if d.desktop != 0 {
		ok, _, e := u.NewProc("CloseDesktop").Call(uintptr(d.desktop))
		if ok == 0 {
			result = errors.Join(result, e)
		} else {
			d.desktop = 0
		}
	}
	if d.station != 0 {
		ok, _, e := u.NewProc("CloseWindowStation").Call(uintptr(d.station))
		if ok == 0 {
			result = errors.Join(result, e)
		} else {
			d.station = 0
		}
	}
	return result
}

// Dedicated native capture Worker only. Creates unique USER objects, launches
// through the original suspended-process/Job owner, then restores this thread.
// No existing station/desktop DACL is read-modified-written. Handles remain
// owned until the child's Job is actually empty. This never enables a factory.
func startTeamRuntimeCaptureDesktop(ctx context.Context, spec teamRuntimePipeLaunch) (process *teamRuntimePipeProcess, owned *teamRuntimeOwnedDesktop, err error) {
	if ctx == nil || ctx.Err() != nil || spec.PrivateDesktop != nil || spec.Isolation != nil || !spec.StandardIO {
		return nil, nil, errors.New("capture desktop requires a fixed native host")
	}
	runtime.LockOSThread()
	releaseThread := true
	defer func() {
		if releaseThread {
			runtime.UnlockOSThread()
		}
	}()
	u := windows.NewLazySystemDLL("user32.dll")
	call := func(name string, args ...uintptr) (uintptr, error) {
		v, _, e := u.NewProc(name).Call(args...)
		if v == 0 {
			return 0, fmt.Errorf("%s: %w", name, e)
		}
		return v, nil
	}
	oldStation, e := call("GetProcessWindowStation")
	if e != nil {
		return nil, nil, e
	}
	oldDesktop, e := call("GetThreadDesktop", uintptr(windows.GetCurrentThreadId()))
	if e != nil {
		return nil, nil, e
	}
	user, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return nil, nil, e
	}
	sd, e := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;" + user.User.Sid.String() + ")S:(ML;;NW;;;ME)")
	if e != nil {
		return nil, nil, e
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	id, e := windows.GenerateGUID()
	if e != nil {
		return nil, nil, e
	}
	name := fmt.Sprintf("TeamRuntimePrivate_%d_%s", os.Getpid(), strings.ReplaceAll(strings.Trim(id.String(), "{}"), "-", ""))
	stationName, e := windows.UTF16PtrFromString(name)
	if e != nil {
		return nil, nil, e
	}
	s, e := call("CreateWindowStationW", uintptr(unsafe.Pointer(stationName)), 1, windows.GENERIC_ALL, uintptr(unsafe.Pointer(&sa)))
	runtime.KeepAlive(stationName)
	runtime.KeepAlive(sd)
	if e != nil {
		return nil, nil, e
	}
	owned = &teamRuntimeOwnedDesktop{station: windows.Handle(s)}
	switched, threadChanged := false, false
	defer func() {
		var restored error
		if switched {
			_, e = call("SetProcessWindowStation", oldStation)
			restored = errors.Join(restored, e)
		}
		if threadChanged {
			_, e = call("SetThreadDesktop", oldDesktop)
			restored = errors.Join(restored, e)
		}
		err = errors.Join(err, restored)
		if restored != nil {
			// This goroutine may only finish the dedicated one-shot Worker. Never
			// return a thread still bound to our private USER object to Go's pool.
			releaseThread = false
		}
		if err != nil {
			if process != nil {
				err = errors.Join(err, process.Close())
				exit, waitErr := process.Wait()
				err = errors.Join(err, waitErr)
				if waitErr != nil || exit.ActiveProcesses != 0 {
					return
				}
			}
			err = errors.Join(err, owned.Close())
		}
	}()
	if _, err = call("SetProcessWindowStation", s); err != nil {
		return
	}
	switched = true
	desktopName, _ := windows.UTF16PtrFromString("Private")
	d, err := call("CreateDesktopW", uintptr(unsafe.Pointer(desktopName)), 0, 0, 0, windows.GENERIC_ALL, uintptr(unsafe.Pointer(&sa)))
	runtime.KeepAlive(desktopName)
	runtime.KeepAlive(sd)
	if err != nil {
		return
	}
	owned.desktop = windows.Handle(d)
	if _, err = call("SetThreadDesktop", d); err != nil {
		return
	}
	threadChanged = true
	spec.PrivateDesktop, err = newTeamRuntimePrivateDesktop(owned.station, owned.desktop)
	if err != nil {
		return
	}
	process, err = startTeamRuntimePipeProcess(ctx, spec)
	return
}
