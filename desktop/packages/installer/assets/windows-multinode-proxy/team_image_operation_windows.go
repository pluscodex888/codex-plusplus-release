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

// Source directories and the leaf remain kernel-pinned without WRITE/DELETE
// sharing until decode, optional publication and result emission have finished.
func nativeTeamImageSource(c teamImageOperationCommand, use func([]byte) error) error {
	if !teamDirectoryAbsolute(c.Root) || c.RootIdentity == nil || !teamDirectoryPath(c.Arguments.Path) {
		return errors.New("team_image_identity_invalid")
	}
	var handles []windows.Handle
	defer func() {
		for i := len(handles) - 1; i >= 0; i-- {
			windows.CloseHandle(handles[i])
		}
	}()
	base := filepath.VolumeName(c.Root) + `\`
	name, _ := windows.UTF16PtrFromString(base)
	current, err := windows.CreateFile(name, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	handles = append(handles, current)
	if _, err = teamDirectoryHandleIdentity(current, base); err != nil {
		return err
	}
	parts := strings.Split(strings.TrimPrefix(c.Root, base), `\`)
	if c.Root == base {
		parts = nil
	}
	cur := base
	for _, part := range parts {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return err
		}
		handles = append(handles, current)
		cur = filepath.Join(cur, part)
		if _, err = teamDirectoryHandleIdentity(current, cur); err != nil {
			return err
		}
	}
	id, err := teamDirectoryHandleIdentity(current, c.Root)
	if err != nil || id != *c.RootIdentity {
		return errors.New("team_image_workspace_changed")
	}
	parts = strings.Split(c.Arguments.Path, "/")
	for _, part := range parts[:len(parts)-1] {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return err
		}
		handles = append(handles, current)
		cur = filepath.Join(cur, part)
		if _, err = teamDirectoryHandleIdentity(current, cur); err != nil {
			return err
		}
	}
	leaf, err := teamImageOpenAt(current, parts[len(parts)-1])
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(leaf), "image-source")
	defer file.Close()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(leaf, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || info.NumberOfLinks != 1 {
		return errors.New("team_image_source_identity_invalid")
	}
	raw, err := io.ReadAll(io.LimitReader(file, teamImageFileLimit+1))
	if err != nil || len(raw) > teamImageFileLimit {
		return errors.New("team_image_bytes_limit")
	}
	return use(raw)
}
