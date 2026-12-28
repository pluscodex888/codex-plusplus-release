//go:build windows

package main

import (
	"errors"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/windows"
)

// The original lease has already pinned every ancestor and leaf without
// WRITE/DELETE sharing. Read the same protected leaf's Windows file ID so two
// lexical paths (including case aliases) cannot count as separate resources.
func openRuntimeCandidateFile(root, name string, identity *teamDirectoryIdentity, limit int64) (*teamPixelLease, string, error) {
	l, e := teamVisualPixelOpen(root, name, identity, limit)
	if e != nil {
		return l, "", e
	}
	fail := func() (*teamPixelLease, string, error) {
		return l, "", &teamVerificationRootError{cause: errors.New("team_runtime_candidate_identity_unavailable")}
	}
	if l.check() != nil {
		return fail()
	}
	p, e := windows.UTF16PtrFromString(filepath.Join(root, filepath.FromSlash(name)))
	if e != nil {
		return fail()
	}
	h, e := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return fail()
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || info.NumberOfLinks != 1 || l.check() != nil {
		return fail()
	}
	index := uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	if index == 0 {
		return fail()
	}
	return l, strconv.FormatUint(uint64(info.VolumeSerialNumber), 10) + ":" + strconv.FormatUint(index, 10), nil
}
