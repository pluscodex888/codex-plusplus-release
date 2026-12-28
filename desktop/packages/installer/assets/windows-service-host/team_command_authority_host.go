package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func prepareTeamCommandAuthorityForResourceUpdate(stage string) bool {
	if currentEmbeddedTeamCommandAuthorityIsPublished() {
		// Routine recovery checks must not revoke unchanged in-flight turns.
		// The provider already fences changes to Node, worker and both metadata
		// files by their measured identity; actual replacement revokes them.
		return true
	}
	return revokeTeamCommandAuthority(stage)
}

func currentEmbeddedTeamCommandAuthorityIsPublished() bool {
	data, err := embeddedFiles.ReadFile(embeddedTeamCommandAuthorityPath)
	if err != nil {
		return false
	}
	binding, err := embeddedTeamCommandAuthorityBinding()
	if err != nil {
		return false
	}
	if status, err := validateTeamCommandAuthority(data, binding, time.Now().UnixMilli()); err != nil || status != "released" {
		return false
	}
	root, err := requireServiceResourceRoot()
	if err != nil {
		return false
	}
	authorityPath := filepath.Join(root, teamCommandAuthorityFileName)
	releasePath := filepath.Join(root, serviceResourceReleaseFileName)
	for _, path := range []string{root, authorityPath, releasePath} {
		if rejectWindowsReparsePathChain(path) != nil || verifyCanonicalResourceReleaseProtection(path) != nil {
			return false
		}
	}
	current, err := readTeamCommandAuthorityFile(authorityPath, teamCommandAuthorityMaxBytes)
	if err != nil || !bytes.Equal(data, current) {
		return false
	}
	releaseBytes, err := readTeamCommandAuthorityFile(releasePath, 64*1024)
	if err != nil {
		return false
	}
	var release embeddedResourceReleaseManifest
	if json.Unmarshal(releaseBytes, &release) != nil || release.SchemaVersion != 1 ||
		release.Kind != "codex-plusplus-service-embedded-resource-release" ||
		release.ResourceSetSHA256 != binding.resourceSetSHA256 || validateEmbeddedResourceSetDigest(release) != nil {
		return false
	}
	return true
}

func embeddedTeamCommandAuthorityBinding() (teamCommandAuthorityBinding, error) {
	manifest, err := readEmbeddedResourceReleaseManifest()
	if err != nil {
		return teamCommandAuthorityBinding{}, err
	}
	if err := validateEmbeddedResourceSetDigest(manifest); err != nil {
		return teamCommandAuthorityBinding{}, err
	}
	binding := teamCommandAuthorityBinding{resourceSetSHA256: manifest.ResourceSetSHA256}
	nodes, workers := 0, 0
	for _, resource := range manifest.Resources {
		switch resource.Name {
		case "node":
			nodes++
			if resource.FileName != "runtime/node/node.exe" {
				return teamCommandAuthorityBinding{}, errors.New("team command node resource path is invalid")
			}
			binding.nodeVersion, binding.nodeSHA256 = resource.ComponentVersion, resource.SHA256
		case "multinode-proxy":
			workers++
			if resource.FileName != "codexpp-multinode-proxy.exe" {
				return teamCommandAuthorityBinding{}, errors.New("team command worker resource path is invalid")
			}
			binding.workerSHA256 = resource.SHA256
		}
	}
	if nodes != 1 || workers != 1 {
		return teamCommandAuthorityBinding{}, errors.New("team command resources are missing or duplicated")
	}
	return binding, nil
}

// Packaging self-check only. An absent declaration keeps old packages usable;
// present declarations must match their exact embedded bytes and resources.
func verifyEmbeddedTeamCommandAuthority() error {
	data, err := embeddedFiles.ReadFile(embeddedTeamCommandAuthorityPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	binding, err := embeddedTeamCommandAuthorityBinding()
	if err != nil {
		return err
	}
	status, err := validateTeamCommandAuthority(data, binding, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, teamCommandAuthorityProof(data, status))
	return err
}

func publishProtectedTeamCommandAuthority(data []byte) error {
	root, err := requireServiceResourceRoot()
	if err != nil {
		return err
	}
	return publishTeamCommandAuthority(root, data, teamCommandAuthorityFileOperations{
		validatePath:     rejectWindowsReparsePathChain,
		verifyProtection: verifyCanonicalResourceReleaseProtection,
		replaceAtomic:    moveFileReplaceAtomic,
	})
}

func revokeTeamCommandAuthority(stage string) bool {
	err := publishProtectedTeamCommandAuthority([]byte(disabledTeamCommandAuthority))
	if err != nil {
		// A sharing violation during replacement may still permit removal. Stay
		// within the same protected fixed file; never block ordinary resources.
		if root, rootErr := requireServiceResourceRoot(); rootErr == nil && verifyCanonicalResourceReleaseProtection(root) == nil {
			target := filepath.Join(root, teamCommandAuthorityFileName)
			if rejectWindowsReparsePathChain(target) == nil {
				if removeErr := os.Remove(target); removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
					err = nil
				}
			}
		}
	}
	if err != nil {
		writeDiagnosticEvent(stage+".team-command-authority", "failed", map[string]any{
			"status": "revocation-failed", "error": err.Error(),
		})
		return false
	}
	return true
}

// This optional capability never changes ordinary service availability. A
// previous declaration was revoked before any resource takeover; only a valid
// declaration from this Watcher may be published after the release commit.
func ensureEmbeddedTeamCommandAuthority(stage string) {
	data, err := embeddedFiles.ReadFile(embeddedTeamCommandAuthorityPath)
	status := "disabled"
	if err == nil {
		var binding teamCommandAuthorityBinding
		binding, err = embeddedTeamCommandAuthorityBinding()
		if err == nil {
			status, err = validateTeamCommandAuthority(data, binding, time.Now().UnixMilli())
		}
	}
	if err != nil {
		data, status = []byte(disabledTeamCommandAuthority), "disabled"
		if !errors.Is(err, os.ErrNotExist) {
			writeDiagnosticEvent(stage+".team-command-authority", "skipped", map[string]any{
				"status": status, "reason": "embedded-authority-unavailable", "error": err.Error(),
			})
		}
	}
	if status == "released" {
		// Share the existing update ownership guard. A Worker retains this
		// mutex from its final revocation through stopping the old Watcher.
		// Never wait or block ordinary service startup for this optional tool.
		lock, lockErr := acquireWatcherCycleLock(watcherCycleMutexName, 0)
		if lockErr != nil {
			writeDiagnosticEvent(stage+".team-command-authority", "skipped", map[string]any{
				"status": "publication-deferred", "reason": "writer-ownership-unavailable",
			})
			return
		}
		defer lock.Release()
		root, rootErr := requireServiceResourceRoot()
		if rootErr != nil || checkTeamCommandInhibit(root, true) != nil {
			writeDiagnosticEvent(stage+".team-command-authority", "skipped", map[string]any{
				"status": "publication-deferred", "reason": "maintenance-inhibited",
			})
			return
		}
	}
	if err := publishProtectedTeamCommandAuthority(data); err != nil {
		status := "disabled"
		if !revokeTeamCommandAuthority(stage) {
			status = "revocation-failed"
		}
		writeDiagnosticEvent(stage+".team-command-authority", "failed", map[string]any{
			"status": status, "reason": "publication-failed", "error": err.Error(),
		})
		return
	}
	if status == "released" {
		root, rootErr := requireServiceResourceRoot()
		if rootErr != nil || checkTeamCommandInhibit(root, false) != nil {
			// A Worker may begin inhibition before it obtains our mutex. Clients
			// also check the independent marker before and after each use.
			revokeTeamCommandAuthority(stage)
			writeDiagnosticEvent(stage+".team-command-authority", "skipped", map[string]any{
				"status": "publication-deferred", "reason": "maintenance-started-during-publication",
			})
			return
		}
	}
	writeDiagnosticEvent(stage+".team-command-authority", "ok", map[string]any{"status": status})
}
