//go:build windows

package main

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

var teamDirectoryDeviceName = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])(?:\.|$)`)

func nativeTeamDirectoryCapability() string { return "available" }

func nativeTeamDirectoryBrokerCreate(command teamDirectoryCommand, ready func() error) (teamDirectoryCreation, error) {
	return nativeTeamCreateDirectoryWithHooks(command, ready, nil)
}

func nativeTeamCreateDirectory(command teamDirectoryCommand) (teamDirectoryCreation, error) {
	return nativeTeamCreateDirectoryWithHooks(command, nil, nil)
}

// Every ancestor is opened relative to its predecessor, without following any
// reparse point, and held without WRITE/DELETE sharing through creation. The
// final FILE_CREATE is an exclusive kernel operation, not an exists+mkdir CAS.
// This preserves the exact authorized directory even during external renames.
func nativeTeamCreateDirectoryWithHooks(command teamDirectoryCommand, afterParent, afterCreate func() error) (result teamDirectoryCreation, err error) {
	result = teamDirectoryCreation{Path: command.Path, Kind: "directory"}
	if !teamDirectoryPath(command.Path) || !teamDirectoryAbsolute(command.Root) || command.RootIdentity == nil || command.RootIdentity.Volume == "" || command.RootIdentity.File == "" {
		return result, errors.New("team_project_path_invalid")
	}
	target := filepath.Join(command.Root, filepath.FromSlash(command.Path))
	authorized := false
	for _, root := range command.WriteRoots {
		if !teamDirectoryAbsolute(root) {
			return result, errors.New("team_directory_grant_invalid")
		}
		if teamDirectoryWithin(command.Root, root) && teamDirectoryWithin(root, target) {
			authorized = true
		}
	}
	if !authorized {
		return result, errors.New("team_tool_permission_denied")
	}
	var handles []windows.Handle
	defer func() {
		for i := len(handles) - 1; i >= 0; i-- {
			windows.CloseHandle(handles[i])
		}
	}()
	volume := filepath.VolumeName(command.Root)
	name, _ := windows.UTF16PtrFromString(volume + `\`)
	current, openErr := windows.CreateFile(name, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if openErr != nil {
		return result, teamDirectoryError(openErr)
	}
	handles = append(handles, current)
	currentPath := volume + `\`
	if _, err = teamDirectoryHandleIdentity(current, currentPath); err != nil {
		return result, err
	}
	rootParts := strings.Split(strings.TrimPrefix(command.Root, currentPath), `\`)
	if command.Root == currentPath {
		rootParts = nil
	}
	for _, part := range rootParts {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return result, teamDirectoryError(err)
		}
		handles = append(handles, current)
		currentPath = filepath.Join(currentPath, part)
		if _, err = teamDirectoryHandleIdentity(current, currentPath); err != nil {
			return result, err
		}
	}
	identity, err := teamDirectoryHandleIdentity(current, command.Root)
	if err != nil || identity != *command.RootIdentity {
		return result, errors.New("team_directory_root_changed")
	}
	parts := strings.Split(command.Path, "/")
	for _, part := range parts[:len(parts)-1] {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return result, teamDirectoryError(err)
		}
		handles = append(handles, current)
		currentPath = filepath.Join(currentPath, part)
		if _, err = teamDirectoryHandleIdentity(current, currentPath); err != nil {
			return result, err
		}
	}
	if afterParent != nil {
		if err = afterParent(); err != nil {
			return result, err
		}
	}
	created, err := teamDirectoryOpenAt(current, parts[len(parts)-1], windows.FILE_CREATE)
	if err != nil {
		return result, teamDirectoryError(err)
	}
	handles = append(handles, created)
	result.Created = true
	if afterCreate != nil {
		if err = afterCreate(); err != nil {
			return result, err
		}
	}
	identity, err = teamDirectoryHandleIdentity(created, target)
	if err != nil {
		return result, err
	}
	if err = windows.FlushFileBuffers(created); err != nil {
		return result, errors.New("team_directory_flush_failed")
	}
	result.Identity = &identity
	return result, nil
}

func teamDirectoryOpenAt(parent windows.Handle, component string, disposition uint32) (windows.Handle, error) {
	name, err := windows.NewNTUnicodeString(component)
	if err != nil {
		return windows.InvalidHandle, err
	}
	attributes := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	// READ_ATTRIBUTES-only handles do not participate in Windows share access
	// checks. FILE_GENERIC_READ is required to make deny-WRITE/DELETE effective.
	access := uint32(windows.FILE_GENERIC_READ)
	if disposition == windows.FILE_CREATE {
		access |= windows.GENERIC_WRITE
	}
	var handle windows.Handle
	err = windows.NtCreateFile(&handle, access, &attributes, &windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_DIRECTORY,
		windows.FILE_SHARE_READ, disposition, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return handle, err
}

func teamDirectoryHandleIdentity(handle windows.Handle, expectedPath string) (teamDirectoryIdentity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return teamDirectoryIdentity{}, errors.New("team_directory_identity_unavailable")
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return teamDirectoryIdentity{}, errors.New("team_project_path_invalid")
	}
	buffer := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)
	if err != nil || n >= uint32(len(buffer)) || !strings.EqualFold(strings.TrimPrefix(windows.UTF16ToString(buffer[:n]), `\\?\`), expectedPath) {
		return teamDirectoryIdentity{}, errors.New("team_directory_path_changed")
	}
	index := uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	if index == 0 {
		return teamDirectoryIdentity{}, errors.New("team_directory_identity_unavailable")
	}
	return teamDirectoryIdentity{Volume: strconv.FormatUint(uint64(info.VolumeSerialNumber), 10), File: strconv.FormatUint(index, 10)}, nil
}

func teamDirectoryAbsolute(value string) bool {
	volume := filepath.VolumeName(value)
	return filepath.IsAbs(value) && len(volume) == 2 && volume[1] == ':' && filepath.Clean(value) == value && !strings.ContainsAny(value[2:], ":\x00*?<>|\"")
}

func teamDirectoryPath(value string) bool {
	if value == "" || len(value) > 4096 || !utf8.ValidString(value) || path.Clean(value) != value || path.IsAbs(value) || strings.ContainsAny(value, "\\:\x00*?<>|\"") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		lower := strings.ToLower(part)
		if part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || lower == ".git" || lower == ".aiopentool" || strings.HasPrefix(lower, ".team-new-") || teamDirectoryDeviceName.MatchString(part) {
			return false
		}
	}
	return true
}

func teamDirectoryWithin(root, value string) bool {
	root, value = strings.ToLower(root), strings.ToLower(value)
	return value == root || strings.HasPrefix(value, strings.TrimSuffix(root, `\`)+`\`)
}

func teamDirectoryError(err error) error {
	if status, ok := err.(windows.NTStatus); ok {
		err = status.Errno()
	}
	switch {
	case errors.Is(err, windows.ERROR_FILE_EXISTS), errors.Is(err, windows.ERROR_ALREADY_EXISTS):
		return errors.New("team_directory_exists")
	case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
		return errors.New("team_directory_parent_missing")
	case errors.Is(err, windows.ERROR_ACCESS_DENIED), errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		return errors.New("team_directory_permission_denied")
	default:
		return fmt.Errorf("team_directory_create_failed: %w", err)
	}
}
