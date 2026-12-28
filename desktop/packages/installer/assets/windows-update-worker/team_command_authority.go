package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const workerTeamCommandAuthorityName = "team-command-runtime-authority.json"
const workerTeamCommandAuthorityLimit = 32 * 1024
const workerTeamCommandAuthorityDisabled = "{\"schema\":\"team-command-runtime-authority/v1\",\"status\":\"disabled\"}\n"

type workerTeamCommandAuthorityOperations struct {
	validateRoot     func(string) error
	validatePath     func(string) error
	verifyProtection func(string) error
	replaceAtomic    func(string, string) error
	remove           func(string) error
}

// Only a successful stat of the reserved ordinary file establishes presence.
// A failed lookup alone must not turn an ordinary legacy install into a new gate.
type workerTeamCommandAuthorityReadError struct{ cause error }

func (err *workerTeamCommandAuthorityReadError) Error() string { return err.cause.Error() }
func (err *workerTeamCommandAuthorityReadError) Unwrap() error { return err.cause }

func workerTeamCommandAuthorityReadBlocked(status string, err error) bool {
	var present *workerTeamCommandAuthorityReadError
	return status == "unknown" && errors.As(err, &present)
}

func readWorkerTeamCommandAuthority(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > workerTeamCommandAuthorityLimit {
		return nil, errors.New("team-command-authority-file-invalid")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, &workerTeamCommandAuthorityReadError{cause: err}
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, workerTeamCommandAuthorityLimit+1))
	if err == nil && len(data) > workerTeamCommandAuthorityLimit {
		err = errors.New("team-command-authority-file-too-large")
	}
	if err != nil {
		return data, &workerTeamCommandAuthorityReadError{cause: err}
	}
	return data, err
}

// This is a conservative revocation detector, not an eligibility validator.
// Full released tuple admission remains owned by the runtime and server.
func workerTeamCommandAuthorityReleased(data []byte) bool {
	var value map[string]json.RawMessage
	if json.Unmarshal(data, &value) != nil {
		return false
	}
	var schema, status string
	if json.Unmarshal(value["schema"], &schema) != nil || json.Unmarshal(value["status"], &status) != nil {
		return false
	}
	return schema == "team-command-runtime-authority/v1" && status == "released"
}

// The caller invokes this before taking writer ownership or stopping any old
// service. Thus a retained released declaration fails only a command-capable
// takeover without needing rollback or altering ordinary legacy installation.
func revokeWorkerTeamCommandAuthority(root string, operations workerTeamCommandAuthorityOperations) (string, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return "unknown", errors.New("team-command-authority-root-invalid")
	}
	target := filepath.Join(root, workerTeamCommandAuthorityName)
	data, err := readWorkerTeamCommandAuthority(target)
	if errors.Is(err, os.ErrNotExist) {
		return "absent", nil
	}
	if err != nil {
		return "unknown", err
	}
	if !workerTeamCommandAuthorityReleased(data) {
		return "not-released", nil
	}
	if operations.validateRoot == nil || operations.validatePath == nil || operations.verifyProtection == nil || operations.replaceAtomic == nil || operations.remove == nil {
		return "retained-released", errors.New("team-command-authority-revocation-unavailable")
	}
	if err := operations.validateRoot(root); err != nil {
		return "retained-released", err
	}
	if err := operations.validatePath(target); err != nil {
		return "retained-released", err
	}
	if err := operations.verifyProtection(root); err != nil {
		return "retained-released", err
	}
	if err := replaceWorkerTeamCommandAuthority(root, target, operations); err == nil {
		return "revoked", nil
	}
	// Removal is also a complete revocation for every historical provider.
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		return "revoked", nil
	}
	if err := operations.validatePath(target); err != nil {
		return "retained-released", err
	}
	removeErr := operations.remove(target)
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return "retained-released", removeErr
	}
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		return "revoked", nil
	}
	return "retained-released", errors.New("team-command-authority-revocation-readback-failed")
}

func replaceWorkerTeamCommandAuthority(root, target string, operations workerTeamCommandAuthorityOperations) error {
	temporary, err := os.CreateTemp(root, ".team-command-authority-revoke-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := temporary.WriteString(workerTeamCommandAuthorityDisabled); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := operations.verifyProtection(temporaryPath); err != nil {
		return err
	}
	if err := operations.validatePath(target); err != nil {
		return err
	}
	if err := operations.replaceAtomic(temporaryPath, target); err != nil {
		return err
	}
	data, err := readWorkerTeamCommandAuthority(target)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, []byte(workerTeamCommandAuthorityDisabled)) {
		return errors.New("team-command-authority-revocation-readback-failed")
	}
	return operations.verifyProtection(target)
}
