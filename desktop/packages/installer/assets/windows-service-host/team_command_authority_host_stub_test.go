//go:build ignore

// Explicit-file offline harness only. These bounded stubs do not exercise SCM,
// Windows ACLs, reparse detection or the pre-existing resource digest verifier.
package main

import (
	"errors"
	"os"
	"testing/fstest"
	"time"
)

type embeddedResourceReleaseManifestEntry struct {
	Name             string `json:"name"`
	FileName         string `json:"fileName"`
	ComponentVersion string `json:"componentVersion"`
	SHA256           string `json:"sha256"`
}
type embeddedResourceReleaseManifest struct {
	SchemaVersion            int                                    `json:"schemaVersion"`
	Kind                     string                                 `json:"kind"`
	ResourceSetSchemaVersion int                                    `json:"resourceSetSchemaVersion"`
	ResourceSetSHA256        string                                 `json:"resourceSetSha256"`
	Resources                []embeddedResourceReleaseManifestEntry `json:"resources"`
}

const serviceResourceReleaseFileName = "resource-release.json"

var embeddedFiles fstest.MapFS
var authorityStubManifest embeddedResourceReleaseManifest
var authorityStubRoot string
var authorityStubRootError error
var authorityStubWriterOwned bool
var authorityStubWriterReleases int
var authorityStubEvents []string

func readEmbeddedResourceReleaseManifest() (embeddedResourceReleaseManifest, error) {
	return authorityStubManifest, nil
}
func validateEmbeddedResourceSetDigest(manifest embeddedResourceReleaseManifest) error {
	if manifest.ResourceSetSchemaVersion != 1 || manifest.ResourceSetSHA256 != authorityTestBinding().resourceSetSHA256 {
		return errors.New("fixture resource set invalid")
	}
	return nil
}
func requireServiceResourceRoot() (string, error)           { return authorityStubRoot, authorityStubRootError }
func rejectWindowsReparsePathChain(string) error            { return nil }
func verifyCanonicalResourceReleaseProtection(string) error { return nil }
func moveFileReplaceAtomic(from, to string) error {
	data, _ := os.ReadFile(from)
	if status, err := validateTeamCommandAuthority(data, authorityTestBinding(), 1900000000000); err == nil && status == "released" && !authorityStubWriterOwned {
		return errors.New("released publication bypassed writer ownership")
	}
	return os.Rename(from, to)
}

const watcherCycleMutexName = `Global\AiOpenTool.CodexPlusPlus.WatcherCycle`

type watcherCycleLock struct{}

func acquireWatcherCycleLock(name string, wait time.Duration) (*watcherCycleLock, error) {
	if name != watcherCycleMutexName || wait != 0 || authorityStubWriterOwned {
		return nil, errors.New("offline contended writer")
	}
	authorityStubWriterOwned = true
	return &watcherCycleLock{}, nil
}
func (*watcherCycleLock) Release() { authorityStubWriterOwned = false; authorityStubWriterReleases++ }
func writeDiagnosticEvent(stage, status string, fields map[string]any) {
	commandStatus, _ := fields["status"].(string)
	authorityStubEvents = append(authorityStubEvents, stage+":"+status+":"+commandStatus)
}
