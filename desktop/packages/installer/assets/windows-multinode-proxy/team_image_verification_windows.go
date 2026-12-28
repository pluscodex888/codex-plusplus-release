//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Reuses fixed image handle-relative opens; stat applies the remaining total
// budget before allocating. No WRITE/DELETE sharing or reparse/hardlink source.
func teamVerificationReadFile(root, name string, identity *teamDirectoryIdentity, limit int64) ([]byte, []byte, error) {
	c := teamImageOperationCommand{Root: root, RootIdentity: identity, Arguments: teamImageArguments{Path: name}}
	if limit < 0 || limit > teamImageFileLimit || !validImageVerificationPath(name) {
		return nil, nil, errTeamVerificationProtocol
	}
	if !teamDirectoryAbsolute(c.Root) || c.RootIdentity == nil || !teamDirectoryPath(c.Arguments.Path) {
		return nil, nil, &teamVerificationRootError{cause: errors.New("team_image_identity_invalid")}
	}
	var handles []windows.Handle
	defer func() {
		for i := len(handles) - 1; i >= 0; i-- {
			windows.CloseHandle(handles[i])
		}
	}()
	base := filepath.VolumeName(c.Root) + `\`
	baseName, _ := windows.UTF16PtrFromString(base)
	current, err := windows.CreateFile(baseName, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, nil, &teamVerificationRootError{cause: err}
	}
	handles = append(handles, current)
	if _, err = teamDirectoryHandleIdentity(current, base); err != nil {
		return nil, nil, &teamVerificationRootError{cause: err}
	}
	parts := strings.Split(strings.TrimPrefix(c.Root, base), `\`)
	if c.Root == base {
		parts = nil
	}
	cur := base
	for _, part := range parts {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return nil, nil, &teamVerificationRootError{cause: err}
		}
		handles = append(handles, current)
		cur = filepath.Join(cur, part)
		if _, err = teamDirectoryHandleIdentity(current, cur); err != nil {
			return nil, nil, &teamVerificationRootError{cause: err}
		}
	}
	id, err := teamDirectoryHandleIdentity(current, c.Root)
	if err != nil || id != *c.RootIdentity {
		return nil, nil, &teamVerificationRootError{cause: errors.New("team_image_workspace_changed")}
	}
	parts = strings.Split(c.Arguments.Path, "/")
	for _, part := range parts[:len(parts)-1] {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return nil, nil, err
		}
		handles = append(handles, current)
		cur = filepath.Join(cur, part)
		if _, err = teamDirectoryHandleIdentity(current, cur); err != nil {
			return nil, nil, err
		}
	}
	leaf, err := teamImageOpenAt(current, parts[len(parts)-1])
	if err != nil {
		return nil, nil, err
	}
	file := os.NewFile(uintptr(leaf), "image-source")
	defer file.Close()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(leaf, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || info.NumberOfLinks != 1 {
		return nil, nil, errors.New("team_image_source_identity_invalid")
	}
	size := int64(uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow))
	if size < 0 || size > limit {
		return nil, nil, errTeamVerificationBudget
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(raw)) > limit {
		return nil, nil, errTeamVerificationBudget
	}
	var after windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(leaf, &after) != nil {
		return nil, nil, errTeamVerificationChanged
	}
	after.LastAccessTime = info.LastAccessTime
	if after != info || int64(len(raw)) != size {
		return nil, nil, errTeamVerificationChanged
	}
	info.LastAccessTime = windows.Filetime{}
	proof, _ := json.Marshal(info)
	return raw, proof, nil
}
