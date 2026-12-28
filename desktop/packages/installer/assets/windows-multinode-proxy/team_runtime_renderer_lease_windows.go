//go:build windows

package main

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Native owner only. Keep the actual process and Job objects alive throughout a
// capture, rather than accepting a second independently opened process by PID.
// This is not authority to register a model tool or to enable installed capture.
type teamRuntimeRendererLease struct {
	mu           sync.Mutex
	process, job windows.Handle
	pid          uint32
	image        string
	created      windows.Filetime
}

type teamRuntimeRendererLeaseWitness struct {
	PID          uint32                 `json:"pid"`
	Image        string                 `json:"image"`
	CreationTime windows.Filetime       `json:"creation_time"`
	Live         bool                   `json:"live"`
	InOwnedJob   bool                   `json:"in_owned_job"`
	ChildPolicy  teamRuntimeChildPolicy `json:"child_policy"`
}

func openTeamRuntimeRendererLease(job windows.Handle, pid uint32, image string) (*teamRuntimeRendererLease, error) {
	if job == 0 || pid == 0 || !teamDirectoryAbsolute(image) || filepath.Clean(image) != image {
		return nil, errors.New("native renderer lease identity required")
	}
	l := &teamRuntimeRendererLease{pid: pid, image: image}
	err := windows.DuplicateHandle(windows.CurrentProcess(), job, windows.CurrentProcess(), &l.job, 0, false, windows.DUPLICATE_SAME_ACCESS)
	if err == nil {
		l.process, err = windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.SYNCHRONIZE, false, pid)
	}
	if err == nil {
		var exit, kernel, user windows.Filetime
		err = windows.GetProcessTimes(l.process, &l.created, &exit, &kernel, &user)
	}
	if err == nil {
		_, err = l.Check(pid, image)
	}
	if err != nil {
		if closeErr := l.Close(); closeErr != nil {
			return l, errors.Join(err, closeErr)
		}
		return nil, err
	}
	return l, nil
}

func (l *teamRuntimeRendererLease) Check(pid uint32, image string) (out teamRuntimeRendererLeaseWitness, err error) {
	if l == nil {
		return out, errors.New("missing renderer lease")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.process == 0 || l.job == 0 || pid != l.pid || !strings.EqualFold(image, l.image) {
		return out, errors.New("renderer lease changed or closed")
	}
	out.PID = l.pid
	out.CreationTime = l.created
	state, e := windows.WaitForSingleObject(l.process, 0)
	if e != nil || state != uint32(windows.WAIT_TIMEOUT) {
		return out, errors.New("held renderer is no longer live")
	}
	out.Live = true
	var inJob uint32
	ok, _, callErr := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(l.process), uintptr(l.job), uintptr(unsafe.Pointer(&inJob)))
	if ok == 0 {
		return out, callErr
	}
	if inJob != 1 {
		return out, errors.New("held renderer is not in owned Job")
	}
	out.InOwnedJob = true
	var actual [1024]uint16
	size := uint32(len(actual))
	if err = windows.QueryFullProcessImageName(l.process, 0, &actual[0], &size); err != nil {
		return out, err
	}
	out.Image = windows.UTF16ToString(actual[:size])
	if !strings.EqualFold(out.Image, l.image) {
		return out, errors.New("held renderer image differs")
	}
	var created, exit, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(l.process, &created, &exit, &kernel, &user); err != nil {
		return out, err
	}
	if created != l.created {
		return out, errors.New("held renderer creation identity changed")
	}
	if out.ChildPolicy, err = queryTeamRuntimeChildPolicy(l.process); err != nil {
		return out, err
	}
	return out, nil
}

func (l *teamRuntimeRendererLease) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var err error
	if l.process != 0 {
		e := windows.CloseHandle(l.process)
		err = errors.Join(err, e)
		if e == nil {
			l.process = 0
		}
	}
	if l.job != 0 {
		e := windows.CloseHandle(l.job)
		err = errors.Join(err, e)
		if e == nil {
			l.job = 0
		}
	}
	return err
}
