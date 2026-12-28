package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const teamCommandInhibitFileName = "team-command-runtime-inhibit.json"

// Called under the original Watcher writer mutex. Only the new Watcher can
// consume a completion written by the exact Worker owner after real handoff.
// Old Watchers leave the independent file present and new clients stay denied.
func checkTeamCommandInhibit(root string, consumeCompleted bool) error {
	path := filepath.Join(root, teamCommandInhibitFileName)
	if err := rejectWindowsReparsePathChain(path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	denied := errors.New("team-command-maintenance-inhibited")
	if !consumeCompleted {
		return denied
	}
	if err := verifyCanonicalResourceReleaseProtection(path); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.DELETE, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	var attributes windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &attributes); err != nil {
		return err
	}
	if attributes.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return denied
	}
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return err
	}
	var marker struct {
		Schema    string `json:"schema"`
		AttemptID string `json:"attempt_id"`
		Owner     string `json:"owner"`
		State     string `json:"state"`
	}
	if json.Unmarshal(data, &marker) != nil {
		return denied
	}
	canonical, _ := json.Marshal(marker)
	canonical = append(canonical, '\n')
	owner, ownerErr := hex.DecodeString(marker.Owner)
	if !bytes.Equal(data, canonical) || marker.Schema != "team-command-runtime-inhibit/v1" || marker.State != "completed" || len(marker.AttemptID) < 1 || len(marker.AttemptID) > 128 || ownerErr != nil || len(owner) != 32 || hex.EncodeToString(owner) != marker.Owner {
		return denied
	}
	// FILE_DISPOSITION_INFO targets this exact opened object. A compare followed
	// by os.Remove(path) could instead erase the next maintenance owner's file.
	deletePending := byte(1)
	if err = windows.SetFileInformationByHandle(handle, windows.FileDispositionInfo, &deletePending, 1); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return denied
	}
	return nil
}
