//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unsafe"
)

var teamCreateTransaction = windows.NewLazySystemDLL("KtmW32.dll").NewProc("CreateTransaction")
var teamCommitTransaction = windows.NewLazySystemDLL("KtmW32.dll").NewProc("CommitTransaction")
var teamRollbackTransaction = windows.NewLazySystemDLL("KtmW32.dll").NewProc("RollbackTransaction")
var teamCreateFileTransacted = windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateFileTransactedW")
var teamCommitIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var errTeamNativeCASUnavailable = errors.New("team_native_cas_unavailable")

type teamHandoffCASRequest struct {
	Path           string `json:"path"`
	ProofDirectory string `json:"proof_directory"`
	CommitID       string `json:"commit_id"`
	ExpectedRaw    string `json:"expected_raw"`
	CandidateRaw   string `json:"candidate_raw"`
	ExpectedAbsent bool   `json:"expected_absent"`
}
type teamHandoffCommitProof struct {
	Version         int    `json:"version"`
	Primitive       string `json:"primitive"`
	CommitID        string `json:"commit_id"`
	Path            string `json:"path"`
	ExpectedDigest  string `json:"expected_digest"`
	CandidateDigest string `json:"candidate_digest"`
}

// TxF holds a transactional writer lock through compare, write and commit.
// Both normal writes and inode-replacing renames conflict with that lock. The
// proof and HANDOFF change are one filesystem transaction, not separate renames.
// TxF is optional/deprecated: unavailable filesystems fail closed, never fall
// back to release-handle-then-ReplaceFile or an advisory lock.
func nativeTeamHandoffCAS(request teamHandoffCASRequest) (string, error) {
	return nativeTeamHandoffCASWithHooks(request, nil, nil)
}

func nativeTeamHandoffCASWithHooks(request teamHandoffCASRequest, afterLock, beforeCommit func() error) (string, error) {
	return nativeTeamFileCASWithLimit(request, bridgeTeamControlBodyLimit, afterLock, beforeCommit)
}

// The image caller separately pins every workspace ancestor and permits only
// create-new. The existing HANDOFF caller keeps its original byte ceiling.
func nativeTeamFileCASWithLimit(request teamHandoffCASRequest, limit int, afterLock, beforeCommit func() error) (string, error) {
	return nativeTeamFileCASWithLeafGuard(request, limit, afterLock, beforeCommit, nil)
}

// Only the fixed writer opts into the no-follow leaf guard. Original HANDOFF
// and image call semantics remain unchanged.
func nativeTeamFileCASWithLeafGuard(request teamHandoffCASRequest, limit int, afterLock, beforeCommit func() error, leafGuard func(*os.File) error) (string, error) {
	if !filepath.IsAbs(request.Path) || !filepath.IsAbs(request.ProofDirectory) || !teamCommitIDPattern.MatchString(request.CommitID) || len(request.ExpectedRaw) > limit || len(request.CandidateRaw) > limit {
		return "unknown", errors.New("team_handoff_cas_invalid")
	}
	for _, proc := range []*windows.LazyProc{teamCreateTransaction, teamCommitTransaction, teamRollbackTransaction, teamCreateFileTransacted} {
		if err := proc.Find(); err != nil {
			return "unknown", fmt.Errorf("%w: %v", errTeamNativeCASUnavailable, err)
		}
	}
	if err := os.MkdirAll(request.ProofDirectory, 0700); err != nil {
		return "unknown", err
	}
	transaction, _, callErr := teamCreateTransaction.Call(0, 0, 0, 0, 0, 15000, 0)
	if transaction == uintptr(windows.InvalidHandle) || transaction == 0 {
		return "unknown", fmt.Errorf("%w: %v", errTeamNativeCASUnavailable, callErr)
	}
	defer windows.CloseHandle(windows.Handle(transaction))
	committed := false
	defer func() {
		if !committed {
			teamRollbackTransaction.Call(transaction)
		}
	}()
	disposition := uint32(windows.OPEN_EXISTING)
	if request.ExpectedAbsent {
		if request.ExpectedRaw != "" {
			return "unknown", errors.New("team_handoff_cas_invalid")
		}
		disposition = windows.CREATE_NEW
	}
	file, err := openTeamTransactedFileGuarded(request.Path, transaction, disposition, leafGuard != nil)
	if err != nil {
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_TRANSACTIONAL_CONFLICT) || (request.ExpectedAbsent && (errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS))) {
			return "conflict", nil
		}
		return "unknown", fmt.Errorf("%w: %v", errTeamNativeCASUnavailable, err)
	}
	defer file.Close()
	if leafGuard != nil {
		if err := leafGuard(file); err != nil {
			return "unknown", err
		}
	}
	current, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return "unknown", err
	}
	if !bytes.Equal(current, []byte(request.ExpectedRaw)) {
		return "conflict", nil
	}
	if afterLock != nil {
		if err = afterLock(); err != nil {
			return "unknown", err
		}
	}
	proof := teamHandoffCommitProof{Version: 1, Primitive: "windows-txf/v1", CommitID: request.CommitID, Path: filepath.Clean(request.Path), ExpectedDigest: teamNativeDigest([]byte(request.ExpectedRaw)), CandidateDigest: teamNativeDigest([]byte(request.CandidateRaw))}
	proofBytes, _ := json.Marshal(proof)
	proofFile, err := openTeamTransactedFile(filepath.Join(request.ProofDirectory, request.CommitID+".json"), transaction, windows.CREATE_NEW)
	if err != nil {
		return "unknown", err
	}
	defer proofFile.Close()
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return "unknown", err
	}
	if _, err = file.WriteString(request.CandidateRaw); err != nil {
		return "unknown", err
	}
	if err = file.Truncate(int64(len(request.CandidateRaw))); err != nil {
		return "unknown", err
	}
	if _, err = proofFile.Write(proofBytes); err != nil {
		return "unknown", err
	}
	if err = file.Sync(); err != nil {
		return "unknown", err
	}
	if err = proofFile.Sync(); err != nil {
		return "unknown", err
	}
	// Closing file handles does not release the transaction's writer lock.
	if err = file.Close(); err != nil {
		return "unknown", err
	}
	if err = proofFile.Close(); err != nil {
		return "unknown", err
	}
	if beforeCommit != nil {
		if err = beforeCommit(); err != nil {
			return "unknown", err
		}
	}
	ok, _, callErr := teamCommitTransaction.Call(transaction)
	if ok == 0 {
		return "unknown", callErr
	}
	committed = true
	if inspectNativeTeamFileCommitWithLimit(request.Path, request.ProofDirectory, request.CommitID, limit) != "durably_applied" {
		return "unknown", nil
	}
	return "applied", nil
}

func openTeamTransactedFile(path string, transaction uintptr, disposition uint32) (*os.File, error) {
	return openTeamTransactedFileGuarded(path, transaction, disposition, false)
}
func openTeamTransactedFileGuarded(path string, transaction uintptr, disposition uint32, noFollow bool) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	flags := uintptr(windows.FILE_ATTRIBUTE_NORMAL)
	if noFollow {
		flags |= windows.FILE_FLAG_OPEN_REPARSE_POINT
	}
	handle, _, callErr := teamCreateFileTransacted.Call(uintptr(unsafe.Pointer(name)), windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ, 0, uintptr(disposition), flags, 0, transaction, 0, 0)
	if handle == uintptr(windows.InvalidHandle) {
		return nil, callErr
	}
	return os.NewFile(handle, path), nil
}

func inspectNativeTeamHandoffCommit(path, proofDirectory, commitID string) string {
	return inspectNativeTeamFileCommitWithLimit(path, proofDirectory, commitID, bridgeTeamControlBodyLimit)
}
func inspectNativeTeamFileCommitWithLimit(path, proofDirectory, commitID string, limit int) string {
	if !filepath.IsAbs(path) || !filepath.IsAbs(proofDirectory) || !teamCommitIDPattern.MatchString(commitID) {
		return "unknown"
	}
	proofBytes, err := os.ReadFile(filepath.Join(proofDirectory, commitID+".json"))
	if os.IsNotExist(err) {
		return "not_started"
	}
	if err != nil || len(proofBytes) > 8192 {
		return "unknown"
	}
	var proof teamHandoffCommitProof
	if json.Unmarshal(proofBytes, &proof) != nil || proof.Version != 1 || proof.Primitive != "windows-txf/v1" || proof.CommitID != commitID || !strings.EqualFold(proof.Path, filepath.Clean(path)) {
		return "unknown"
	}
	file, err := os.Open(path)
	if err != nil {
		return "unknown"
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(body) > limit || teamNativeDigest(body) != proof.CandidateDigest {
		return "unknown"
	}
	return "durably_applied"
}
func teamNativeDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}
