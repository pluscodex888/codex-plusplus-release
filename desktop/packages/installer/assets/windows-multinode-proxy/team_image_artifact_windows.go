//go:build windows

package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var teamImageArtifactID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var teamImageSHA = regexp.MustCompile(`^[a-f0-9]{64}$`)

func nativeTeamImageFileCapability() string { return "available" }

// All workspace ancestors stay kernel-pinned through the transaction/readback.
// Existing files without this exact transaction proof are never adopted.
func nativeTeamImageFile(c teamImageFileCommand, body []byte, ready func() error) (fact teamImageFileFact, err error) {
	return nativeTeamImageFileWithCommitGuard(c, body, ready, nil)
}
func nativeTeamImageFileWithCommitGuard(c teamImageFileCommand, body []byte, ready, beforeCommit func() error) (fact teamImageFileFact, err error) {
	return nativeTeamArtifactFileWithContentGuard(c, body, ready, beforeCommit, func(raw []byte) bool { return http.DetectContentType(raw) == c.MimeType })
}

// Private capture-only JSON publication reuses the image transaction, pinned
// ancestors, create-new proof and readback. The public image wire is unchanged.
func nativeTeamRuntimeEvidenceFile(c teamImageFileCommand, body []byte, ready, beforeCommit func() error) (teamImageFileFact, error) {
	if c.MimeType != "application/json" || !strings.HasSuffix(c.Path, ".json") || c.SizeBytes > 131072 { return teamImageFileFact{}, errors.New("team_runtime_evidence_invalid") }
	return nativeTeamArtifactFileWithContentGuard(c, body, ready, beforeCommit, teamRuntimePipeJSON)
}
func nativeTeamArtifactFileWithContentGuard(c teamImageFileCommand, body []byte, ready, beforeCommit func() error, contentValid func([]byte) bool) (fact teamImageFileFact, err error) {
	if !teamDirectoryPath(c.Path) || !teamDirectoryAbsolute(c.Root) || c.RootIdentity == nil || !teamImageArtifactID.MatchString(c.ArtifactID) ||
		c.CommitID != "image-"+c.ArtifactID || !teamImageSHA.MatchString(c.SHA256) || c.SizeBytes < 1 || c.SizeBytes > teamImageFileLimit ||
		!teamDirectoryAbsolute(c.ProofDirectory) {
		return fact, errors.New("team_image_identity_invalid")
	}
	target := filepath.Join(c.Root, filepath.FromSlash(c.Path))
	authorized := false
	for _, root := range c.WriteRoots {
		if !teamDirectoryAbsolute(root) || !teamDirectoryWithin(c.Root, root) {
			return fact, errors.New("team_image_grant_invalid")
		}
		if teamDirectoryWithin(root, target) {
			authorized = true
		}
	}
	if !authorized {
		return fact, errors.New("team_image_write_denied")
	}
	var handles []windows.Handle
	defer func() {
		for i := len(handles) - 1; i >= 0; i-- {
			windows.CloseHandle(handles[i])
		}
	}()
	volume := filepath.VolumeName(c.Root)
	base := volume + `\`
	name, _ := windows.UTF16PtrFromString(base)
	current, err := windows.CreateFile(name, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fact, err
	}
	handles = append(handles, current)
	if _, err = teamDirectoryHandleIdentity(current, base); err != nil {
		return fact, err
	}
	rootParts := strings.Split(strings.TrimPrefix(c.Root, base), `\`)
	if c.Root == base {
		rootParts = nil
	}
	currentPath := base
	for _, part := range rootParts {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return fact, err
		}
		handles = append(handles, current)
		currentPath = filepath.Join(currentPath, part)
		if _, err = teamDirectoryHandleIdentity(current, currentPath); err != nil {
			return fact, err
		}
	}
	identity, err := teamDirectoryHandleIdentity(current, c.Root)
	if err != nil || identity != *c.RootIdentity {
		return fact, errors.New("team_image_workspace_changed")
	}
	parts := strings.Split(c.Path, "/")
	for _, part := range parts[:len(parts)-1] {
		current, err = teamDirectoryOpenAt(current, part, windows.FILE_OPEN)
		if err != nil {
			return fact, err
		}
		handles = append(handles, current)
		currentPath = filepath.Join(currentPath, part)
		if _, err = teamDirectoryHandleIdentity(current, currentPath); err != nil {
			return fact, err
		}
	}
	if c.Action == "commit" {
		if teamNativeDigest(body) != c.SHA256 || !contentValid(body) {
			return fact, errors.New("team_image_bytes_changed")
		}
		if err = ready(); err != nil {
			return fact, err
		}
		proof := inspectNativeTeamFileCommitWithLimit(target, c.ProofDirectory, c.CommitID, teamImageFileLimit)
		if proof != "durably_applied" {
			if proof != "not_started" {
				return fact, errors.New("team_image_commit_unknown")
			}
			state, err := nativeTeamFileCASWithLimit(teamHandoffCASRequest{Path: target, ProofDirectory: c.ProofDirectory, CommitID: c.CommitID, ExpectedAbsent: true, CandidateRaw: string(body)}, teamImageFileLimit, nil, beforeCommit)
			if err != nil || state != "applied" {
				return fact, errors.New("team_image_commit_unknown")
			}
		}
	}
	leaf, err := teamImageOpenAt(current, parts[len(parts)-1])
	if err != nil {
		return fact, err
	}
	file := os.NewFile(uintptr(leaf), target)
	defer file.Close()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(leaf, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || info.NumberOfLinks != 1 {
		return fact, errors.New("team_image_file_identity_invalid")
	}
	if inspectNativeTeamFileCommitWithLimit(target, c.ProofDirectory, c.CommitID, teamImageFileLimit) != "durably_applied" {
		return fact, errors.New("team_image_commit_unconfirmed")
	}
	actual, err := io.ReadAll(io.LimitReader(file, teamImageFileLimit+1))
	if err != nil || int64(len(actual)) != c.SizeBytes || teamNativeDigest(actual) != c.SHA256 || !contentValid(actual) {
		return fact, errors.New("team_image_file_changed")
	}
	return teamImageFileFact{ArtifactID: c.ArtifactID, CommitID: c.CommitID, Path: c.Path, SHA256: c.SHA256, SizeBytes: c.SizeBytes, MimeType: c.MimeType}, nil
}

func teamImageOpenAt(parent windows.Handle, component string) (windows.Handle, error) {
	name, err := windows.NewNTUnicodeString(component)
	if err != nil {
		return windows.InvalidHandle, err
	}
	attributes := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	var handle windows.Handle
	err = windows.NtCreateFile(&handle, windows.FILE_GENERIC_READ, &attributes, &windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return handle, err
}
