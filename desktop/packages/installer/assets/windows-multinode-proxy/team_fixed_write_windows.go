//go:build windows

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/windows"
)

// Root, all ancestors and destination parents are held without WRITE/DELETE
// sharing. The transactional destination is opened without following reparse
// points; its exact identity and single-link regular-file status are checked.
func nativeTeamFixedWrite(c teamFixedWriteCommand, ready, beforeCommit func() error) (teamFixedWriteResult, error) {
	fail := func(err error) (teamFixedWriteResult, error) { return teamFixedWriteResult{}, err }
	if !teamDirectoryPath(c.Arguments.Path) || !teamDirectoryAbsolute(c.Root) || c.RootIdentity == nil || !teamDirectoryAbsolute(c.ProofDirectory) || !teamImageOperationKey(c.OperationKey) || !utf8.ValidString(c.Arguments.Content) || len(c.Arguments.Content) > teamFixedWriteLimit {
		return fail(errors.New("team_fixed_write_input_invalid"))
	}
	target := filepath.Join(c.Root, filepath.FromSlash(c.Arguments.Path))
	authorized := false
	for _, root := range c.WriteRoots {
		if !teamDirectoryAbsolute(root) || !teamDirectoryWithin(c.Root, root) {
			return fail(errors.New("team_fixed_write_grant_invalid"))
		}
		if teamDirectoryWithin(root, target) {
			authorized = true
		}
	}
	if !authorized {
		return fail(errors.New("team_fixed_write_denied"))
	}
	parent, closePins, err := pinTeamFixedWriteParent(c)
	if err != nil {
		return fail(err)
	}
	defer closePins()
	leafName := filepath.Base(target)
	commitID := "write-" + c.OperationKey
	proof := inspectNativeTeamFileCommitWithLimit(target, c.ProofDirectory, commitID, teamFixedWriteLimit)
	if proof != "not_started" && proof != "durably_applied" {
		return fail(errors.New("team_fixed_write_commit_unknown"))
	}
	var expected []byte
	var original *windows.ByHandleFileInformation
	absent := false
	file, info, err := readTeamFixedWriteLeaf(parent, leafName)
	if err != nil {
		var status windows.NTStatus
		if errors.As(err, &status) {
			err = status.Errno()
		}
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			absent = true
		} else {
			return fail(err)
		}
	} else {
		expected, err = io.ReadAll(io.LimitReader(file, teamFixedWriteLimit+1))
		file.Close()
		if err != nil || len(expected) > teamFixedWriteLimit {
			return fail(errors.New("team_fixed_write_existing_limit"))
		}
		original = &info
	}
	if ready == nil {
		return fail(errors.New("team_fixed_write_authority_missing"))
	}
	if err = ready(); err != nil {
		return fail(err)
	}
	if proof == "not_started" {
		leafGuard := func(file *os.File) error {
			info, err := teamFixedWriteLeafInfo(windows.Handle(file.Fd()))
			if err != nil {
				return err
			}
			if original != nil && (info.VolumeSerialNumber != original.VolumeSerialNumber || info.FileIndexHigh != original.FileIndexHigh || info.FileIndexLow != original.FileIndexLow) {
				return errors.New("team_fixed_write_file_changed")
			}
			return nil
		}
		state, err := nativeTeamFileCASWithLeafGuard(teamHandoffCASRequest{Path: target, ProofDirectory: c.ProofDirectory, CommitID: commitID, ExpectedRaw: string(expected), ExpectedAbsent: absent, CandidateRaw: c.Arguments.Content}, teamFixedWriteLimit, nil, beforeCommit, leafGuard)
		if err != nil {
			return fail(err)
		}
		if state != "applied" {
			return fail(errors.New("team_fixed_write_conflict"))
		}
	}
	file, _, err = readTeamFixedWriteLeaf(parent, leafName)
	if err != nil {
		return fail(err)
	}
	defer file.Close()
	actual, err := io.ReadAll(io.LimitReader(file, teamFixedWriteLimit+1))
	if err != nil || !bytes.Equal(actual, []byte(c.Arguments.Content)) || inspectNativeTeamFileCommitWithLimit(target, c.ProofDirectory, commitID, teamFixedWriteLimit) != "durably_applied" {
		return fail(errors.New("team_fixed_write_readback_changed"))
	}
	if beforeCommit != nil {
		if err = beforeCommit(); err != nil {
			return fail(err)
		}
	}
	return teamFixedWriteResultFor(c), nil
}

func teamFixedWriteLeafInfo(h windows.Handle) (windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return info, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || info.NumberOfLinks != 1 {
		return info, errors.New("team_fixed_write_leaf_invalid")
	}
	return info, nil
}
func readTeamFixedWriteLeaf(parent windows.Handle, name string) (*os.File, windows.ByHandleFileInformation, error) {
	h, err := teamImageOpenAt(parent, name)
	if err != nil {
		return nil, windows.ByHandleFileInformation{}, err
	}
	info, err := teamFixedWriteLeafInfo(h)
	if err != nil {
		windows.CloseHandle(h)
		return nil, info, err
	}
	return os.NewFile(uintptr(h), name), info, nil
}

func pinTeamFixedWriteParent(c teamFixedWriteCommand) (windows.Handle, func(), error) {
	var handles []windows.Handle
	closeAll := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			windows.CloseHandle(handles[i])
		}
	}
	fail := func(err error) (windows.Handle, func(), error) {
		closeAll()
		return windows.InvalidHandle, func() {}, err
	}
	base := filepath.VolumeName(c.Root) + `\`
	name, _ := windows.UTF16PtrFromString(base)
	current, err := windows.CreateFile(name, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fail(err)
	}
	handles = append(handles, current)
	if _, err = teamDirectoryHandleIdentity(current, base); err != nil {
		return fail(err)
	}
	parts := strings.Split(strings.TrimPrefix(c.Root, base), `\`)
	if c.Root == base {
		parts = nil
	}
	currentPath := base
	for _, part := range parts {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return fail(err)
		}
		handles = append(handles, current)
		currentPath = filepath.Join(currentPath, part)
		if _, err = teamDirectoryHandleIdentity(current, currentPath); err != nil {
			return fail(err)
		}
	}
	identity, err := teamDirectoryHandleIdentity(current, c.Root)
	if err != nil || identity != *c.RootIdentity {
		return fail(errors.New("team_fixed_write_root_changed"))
	}
	parts = strings.Split(c.Arguments.Path, "/")
	for _, part := range parts[:len(parts)-1] {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return fail(err)
		}
		handles = append(handles, current)
		currentPath = filepath.Join(currentPath, part)
		if _, err = teamDirectoryHandleIdentity(current, currentPath); err != nil {
			return fail(err)
		}
	}
	return current, closeAll, nil
}

// Capability is a real bounded create/CAS/readback, not presence of a DLL or flag.
func nativeTeamFixedWriteProbe() error {
	root, err := os.MkdirTemp("", "team-fixed-write-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	name, _ := windows.UTF16PtrFromString(root)
	h, err := windows.CreateFile(name, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	identity, err := teamDirectoryHandleIdentity(h, root)
	windows.CloseHandle(h)
	if err != nil {
		return err
	}
	c := teamFixedWriteCommand{Version: 1, Action: "write_file", Root: root, RootIdentity: &identity, OperationKey: strings.Repeat("a", 64), ProofDirectory: filepath.Join(root, "proof"), ExpiresAtMS: time.Now().Add(time.Minute).UnixMilli()}
	c.Arguments.Path = "probe.txt"
	c.Arguments.Content = "fixed write probe\n"
	c.WriteRoots = []string{filepath.Join(root, "probe.txt")}
	_, err = nativeTeamFixedWrite(c, func() error { return nil }, func() error { return nil })
	return err
}
