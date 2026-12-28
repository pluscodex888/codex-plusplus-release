//go:build windows

package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"
)

type teamRuntimeJobImage struct {
	PID   uint32 `json:"pid"`
	Image string `json:"image"`
}

// Native-owned Job only. Never enumerate or authorize by a page-supplied PID.
func teamRuntimeJobPIDs(job windows.Handle) ([]uint32, error) {
	if job == 0 {
		return nil, errors.New("missing capture Job")
	}
	var list struct {
		Assigned, Count uint32
		PIDs            [64]uintptr
	}
	if err := windows.QueryInformationJobObject(job, 3, uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil); err != nil {
		return nil, err
	}
	if list.Count == 0 || list.Count > 64 || list.Assigned != list.Count {
		return nil, errors.New("capture Job list incomplete")
	}
	result := make([]uint32, 0, list.Count)
	seen := map[uint32]bool{}
	for _, raw := range list.PIDs[:list.Count] {
		pid := uint32(raw)
		if raw == 0 || uintptr(pid) != raw || seen[pid] {
			return nil, errors.New("capture Job PID invalid")
		}
		seen[pid] = true
		result = append(result, pid)
	}
	slices.Sort(result)
	return result, nil
}

func auditTeamRuntimeJobImages(job windows.Handle, images []string) ([]teamRuntimeJobImage, error) {
	if len(images) < 1 || len(images) > 2 {
		return nil, errors.New("fixed capture images required")
	}
	allowed := map[string]bool{}
	for _, path := range images {
		if !teamDirectoryAbsolute(path) || filepath.Clean(path) != path {
			return nil, errors.New("fixed capture image invalid")
		}
		allowed[strings.ToLower(path)] = true
	}
	pids, err := teamRuntimeJobPIDs(job)
	if err != nil {
		return nil, err
	}
	handles := []windows.Handle{}
	defer func() {
		for _, h := range handles {
			_ = windows.CloseHandle(h)
		}
	}()
	result := make([]teamRuntimeJobImage, 0, len(pids))
	for _, pid := range pids {
		h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
		if e != nil {
			return nil, e
		}
		handles = append(handles, h)
		var member uint32
		ok, _, e := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(h), uintptr(job), uintptr(unsafe.Pointer(&member)))
		if ok == 0 {
			return nil, e
		}
		if member != 1 {
			return nil, errors.New("capture Job membership changed")
		}
		state, e := windows.WaitForSingleObject(h, 0)
		if e != nil || state != uint32(windows.WAIT_TIMEOUT) {
			return nil, errors.New("capture Job member exited")
		}
		var buf [1024]uint16
		size := uint32(len(buf))
		if e = windows.QueryFullProcessImageName(h, 0, &buf[0], &size); e != nil {
			return nil, e
		}
		image := windows.UTF16ToString(buf[:size])
		result = append(result, teamRuntimeJobImage{PID: pid, Image: image})
		if !allowed[strings.ToLower(image)] {
			return result, errors.New("capture Job contains unregistered image")
		}
	}
	after, err := teamRuntimeJobPIDs(job)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(pids, after) {
		return nil, errors.New("capture Job members changed during audit")
	}
	return result, nil
}
