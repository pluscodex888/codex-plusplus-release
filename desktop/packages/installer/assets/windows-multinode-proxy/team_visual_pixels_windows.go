//go:build windows

package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Unlike the legacy reader, both source chains stay pinned until comparison
// and final authority checks finish. No WRITE/DELETE sharing, links or reparses.
// Ancestor failures are fatal authority loss; only the leaf can be missing.
func teamVisualPixelOpen(root, name string, identity *teamDirectoryIdentity, limit int64) (*teamPixelLease, error) {
	var handles []windows.Handle
	var file *os.File
	var expected windows.ByHandleFileInformation
	var leaf windows.Handle
	var stable bool
	l := &teamPixelLease{}
	l.close = func() {
		for i := range l.raw {
			l.raw[i] = 0
		}
		l.raw = nil
		if file != nil {
			file.Close()
			file = nil
		}
		for i := len(handles) - 1; i >= 0; i-- {
			windows.CloseHandle(handles[i])
		}
		handles = nil
	}
	type pinned struct {
		h    windows.Handle
		path string
		id   teamDirectoryIdentity
	}
	var parents []pinned
	l.check = func() error {
		for _, p := range parents {
			id, e := teamDirectoryHandleIdentity(p.h, p.path)
			if e != nil || id != p.id {
				return &teamVerificationRootError{cause: errors.New("team_image_workspace_changed")}
			}
		}
		if stable {
			var after windows.ByHandleFileInformation
			if windows.GetFileInformationByHandle(leaf, &after) != nil {
				return errTeamVerificationChanged
			}
			after.LastAccessTime = expected.LastAccessTime
			if after != expected {
				return errTeamVerificationChanged
			}
		}
		return nil
	}
	fatal := func(e error) (*teamPixelLease, error) { return l, &teamVerificationRootError{cause: e} }
	if !teamDirectoryAbsolute(root) || identity == nil || !pixelPath(name) || !teamDirectoryPath(name) || limit < 0 || limit > 64*1024*1024 {
		return fatal(errTeamPixels)
	}
	base := filepath.VolumeName(root) + `\`
	baseName, _ := windows.UTF16PtrFromString(base)
	current, e := windows.CreateFile(baseName, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return fatal(e)
	}
	handles = append(handles, current)
	pin := func(h windows.Handle, path string) error {
		id, e := teamDirectoryHandleIdentity(h, path)
		if e != nil {
			return e
		}
		parents = append(parents, pinned{h, path, id})
		return nil
	}
	if e = pin(current, base); e != nil {
		return fatal(e)
	}
	cur := base
	parts := strings.Split(strings.TrimPrefix(root, base), `\`)
	if root == base {
		parts = nil
	}
	for _, p := range parts {
		current, e = teamDirectoryOpenAt(current, p, windows.FILE_OPEN)
		if e != nil {
			return fatal(e)
		}
		handles = append(handles, current)
		cur = filepath.Join(cur, p)
		if e = pin(current, cur); e != nil {
			return fatal(e)
		}
	}
	id, e := teamDirectoryHandleIdentity(current, root)
	if e != nil || id != *identity {
		return fatal(errors.New("team_image_workspace_changed"))
	}
	parts = strings.Split(name, "/")
	for _, p := range parts[:len(parts)-1] {
		current, e = teamDirectoryOpenAt(current, p, windows.FILE_OPEN)
		if e != nil {
			return fatal(e)
		}
		handles = append(handles, current)
		cur = filepath.Join(cur, p)
		if e = pin(current, cur); e != nil {
			return fatal(e)
		}
	}
	leaf, e = teamImageOpenAt(current, parts[len(parts)-1])
	if e != nil {
		// NtCreateFile returns NTSTATUS, which os.IsNotExist/IsPermission do
		// not classify. Normalize only this leaf error; ancestors remain fatal.
		var status windows.NTStatus
		if errors.As(e, &status) {
			e = status.Errno()
		}
		return l, e
	}
	file = os.NewFile(uintptr(leaf), "visual-pixel-source")
	if windows.GetFileInformationByHandle(leaf, &expected) != nil || expected.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || expected.NumberOfLinks != 1 {
		return fatal(errors.New("team_image_source_identity_invalid"))
	}
	size := int64(uint64(expected.FileSizeHigh)<<32 | uint64(expected.FileSizeLow))
	if size < 0 || size > limit {
		return l, errTeamVerificationBudget
	}
	l.raw, e = io.ReadAll(io.LimitReader(file, limit+1))
	if e != nil {
		for i := range l.raw {
			l.raw[i] = 0
		}
		l.raw = nil
		return l, e
	}
	if int64(len(l.raw)) > limit {
		for i := range l.raw {
			l.raw[i] = 0
		}
		l.raw = nil
		return l, errTeamVerificationBudget
	}
	var after windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(leaf, &after) != nil {
		for i := range l.raw {
			l.raw[i] = 0
		}
		l.raw = nil
		return l, errTeamVerificationChanged
	}
	after.LastAccessTime = expected.LastAccessTime
	if after != expected || int64(len(l.raw)) != size {
		for i := range l.raw {
			l.raw[i] = 0
		}
		l.raw = nil
		return l, errTeamVerificationChanged
	}
	stable = true
	return l, nil
}
