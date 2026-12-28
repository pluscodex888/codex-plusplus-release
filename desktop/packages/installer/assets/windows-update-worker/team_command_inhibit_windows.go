package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

const workerTeamCommandInhibitName = "team-command-runtime-inhibit.json"

func validateWorkerTeamCommandInhibitPath(root, path string, operations workerTeamCommandAuthorityOperations) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		// The existing validator rejects missing files. Only this fixed new
		// leaf may be absent; retain its full existing parent-chain check.
		return operations.validatePath(root)
	}
	return operations.validatePath(path)
}

type workerTeamCommandInhibit struct {
	Schema    string `json:"schema"`
	AttemptID string `json:"attempt_id"`
	Owner     string `json:"owner"`
	State     string `json:"state"`
}

// This deny-only file is independent of authority readability. Never infer
// revocation from a failed write; callers preserve ordinary update behavior.
func beginWorkerTeamCommandInhibit(root, attempt string, operations workerTeamCommandAuthorityOperations) (*workerTeamCommandInhibit, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || len(attempt) < 1 || len(attempt) > 128 ||
		operations.validateRoot == nil || operations.validatePath == nil || operations.verifyProtection == nil || operations.replaceAtomic == nil {
		return nil, errors.New("team-command-inhibit-unavailable")
	}
	if err := operations.validateRoot(root); err != nil {
		return nil, err
	}
	if err := operations.verifyProtection(root); err != nil {
		return nil, err
	}
	path := filepath.Join(root, workerTeamCommandInhibitName)
	if err := validateWorkerTeamCommandInhibitPath(root, path, operations); err != nil {
		return nil, err
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	marker := &workerTeamCommandInhibit{Schema: "team-command-runtime-inhibit/v1", AttemptID: attempt, Owner: hex.EncodeToString(nonce), State: "active"}
	data, _ := json.Marshal(marker)
	data = append(data, '\n')
	temporary, err := os.CreateTemp(root, ".team-command-inhibit-*")
	if err != nil {
		return nil, err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err = temporary.Write(data); err != nil {
		temporary.Close()
		return nil, err
	}
	if err = temporary.Sync(); err != nil {
		temporary.Close()
		return nil, err
	}
	if err = temporary.Close(); err != nil {
		return nil, err
	}
	if err = operations.verifyProtection(temporaryPath); err != nil {
		return nil, err
	}
	if err = validateWorkerTeamCommandInhibitPath(root, path, operations); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(100 * time.Millisecond)
	for {
		err = operations.replaceAtomic(temporaryPath, path)
		if err == nil {
			break
		}
		if (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_LOCK_VIOLATION)) || !time.Now().Before(deadline) {
			return nil, err
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err = operations.verifyProtection(path); err != nil {
		return nil, err
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(current, data) {
		return nil, errors.New("team-command-inhibit-readback-failed")
	}
	return marker, nil
}

// The original writer mutex must be owned by the caller. Denying write/delete
// sharing binds the owner comparison and state transition to one file object.
// A later Worker's marker can never be completed by this owner. Partial writes
// remain present and therefore deny command; no failure removes the marker.
func completeWorkerTeamCommandInhibit(root string, marker *workerTeamCommandInhibit, operations workerTeamCommandAuthorityOperations) error {
	if marker == nil || marker.State != "active" || operations.validateRoot == nil || operations.validatePath == nil || operations.verifyProtection == nil {
		return errors.New("team-command-inhibit-owner-unavailable")
	}
	if err := operations.validateRoot(root); err != nil {
		return err
	}
	path := filepath.Join(root, workerTeamCommandInhibitName)
	if err := operations.validatePath(path); err != nil {
		return err
	}
	if err := operations.verifyProtection(path); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	if err = operations.verifyProtection(path); err != nil {
		return err
	}
	var attributes windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &attributes); err != nil {
		return err
	}
	if attributes.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return errors.New("team-command-inhibit-path-invalid")
	}
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return err
	}
	expected, _ := json.Marshal(marker)
	expected = append(expected, '\n')
	if !bytes.Equal(data, expected) {
		return errors.New("team-command-inhibit-owner-changed")
	}
	completed := *marker
	completed.State = "completed"
	output, _ := json.Marshal(completed)
	output = append(output, '\n')
	if _, err = file.Seek(0, 0); err != nil {
		return err
	}
	if _, err = file.Write(output); err != nil {
		return err
	}
	if err = file.Truncate(int64(len(output))); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if _, err = file.Seek(0, 0); err != nil {
		return err
	}
	data, err = io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return err
	}
	if !bytes.Equal(data, output) {
		return errors.New("team-command-inhibit-completion-readback-failed")
	}
	return nil
}
