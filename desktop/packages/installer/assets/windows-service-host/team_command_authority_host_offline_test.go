//go:build ignore

package main

import (
	"bytes"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func authorityHostFixture(t *testing.T, data []byte) {
	t.Helper()
	authorityStubRoot = t.TempDir()
	authorityStubRootError = nil
	authorityStubWriterOwned = false
	authorityStubWriterReleases = 0
	authorityStubEvents = nil
	b := authorityTestBinding()
	authorityStubManifest = embeddedResourceReleaseManifest{
		SchemaVersion: 1, Kind: "codex-plusplus-service-embedded-resource-release", ResourceSetSchemaVersion: 1, ResourceSetSHA256: b.resourceSetSHA256,
		Resources: []embeddedResourceReleaseManifestEntry{{"node", "runtime/node/node.exe", b.nodeVersion, b.nodeSHA256}, {"multinode-proxy", "codexpp-multinode-proxy.exe", "2.1.1", b.workerSHA256}},
	}
	embeddedFiles = fstest.MapFS{}
	if data != nil {
		embeddedFiles[embeddedTeamCommandAuthorityPath] = &fstest.MapFile{Data: data}
	}
}

func TestTeamCommandAuthorityHostBindingRejectsMissingDuplicateOrWrongResources(t *testing.T) {
	for _, kind := range []string{"node_missing", "node_duplicate", "worker_missing", "worker_duplicate", "node_path", "worker_path", "resource_digest"} {
		t.Run(kind, func(t *testing.T) {
			authorityHostFixture(t, nil)
			switch kind {
			case "node_missing":
				authorityStubManifest.Resources = authorityStubManifest.Resources[1:]
			case "worker_missing":
				authorityStubManifest.Resources = authorityStubManifest.Resources[:1]
			case "node_duplicate":
				authorityStubManifest.Resources = append(authorityStubManifest.Resources, authorityStubManifest.Resources[0])
			case "worker_duplicate":
				authorityStubManifest.Resources = append(authorityStubManifest.Resources, authorityStubManifest.Resources[1])
			case "node_path":
				authorityStubManifest.Resources[0].FileName = "other/node.exe"
			case "worker_path":
				authorityStubManifest.Resources[1].FileName = "other/worker.exe"
			case "resource_digest":
				authorityStubManifest.ResourceSetSHA256 = strings.Repeat("f", 64)
			}
			if _, err := embeddedTeamCommandAuthorityBinding(); err == nil {
				t.Fatal("invalid binding accepted")
			}
		})
	}
}

func TestTeamCommandAuthorityHostRevokesInvalidAndLegacyMetadata(t *testing.T) {
	for _, kind := range []string{"absent", "pending", "expired", "invalid", "disabled"} {
		t.Run(kind, func(t *testing.T) {
			value := authorityTestDeclaration()
			var data []byte
			switch kind {
			case "pending":
				value["status"] = "pending"
				data = authorityTestBytes(t, value)
			case "expired":
				value["valid_until_ms"] = 1
				data = authorityTestBytes(t, value)
			case "invalid":
				data = []byte(`{bad`)
			case "disabled":
				data = []byte(disabledTeamCommandAuthority)
			}
			authorityHostFixture(t, data)
			target := filepath.Join(authorityStubRoot, teamCommandAuthorityFileName)
			if err := os.WriteFile(target, authorityTestBytes(t, authorityTestDeclaration()), 0600); err != nil {
				t.Fatal(err)
			}
			if !prepareTeamCommandAuthorityForResourceUpdate("offline") {
				t.Fatal("revocation failed")
			}
			ensureEmbeddedTeamCommandAuthority("offline")
			actual, err := os.ReadFile(target)
			if err != nil || string(actual) != disabledTeamCommandAuthority {
				t.Fatalf("stale authority retained: %v", err)
			}
			if kind == "absent" {
				if err := verifyEmbeddedTeamCommandAuthority(); err != nil {
					t.Fatal("legacy absent metadata failed self-check")
				}
			}
			if kind == "pending" || kind == "expired" || kind == "invalid" {
				if err := verifyEmbeddedTeamCommandAuthority(); err == nil {
					t.Fatal("packaging accepted invalid metadata")
				}
			}
		})
	}
}

func TestTeamCommandAuthorityHostPublishesAndReusesCurrentDeclaration(t *testing.T) {
	data := authorityTestBytes(t, authorityTestDeclaration())
	authorityHostFixture(t, data)
	if !prepareTeamCommandAuthorityForResourceUpdate("offline") {
		t.Fatal("initial revoke failed")
	}
	release := filepath.Join(authorityStubRoot, serviceResourceReleaseFileName)
	if err := os.WriteFile(release, authorityTestBytes(t, authorityStubManifest), 0600); err != nil {
		t.Fatal(err)
	}
	ensureEmbeddedTeamCommandAuthority("offline")
	target := filepath.Join(authorityStubRoot, teamCommandAuthorityFileName)
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !currentEmbeddedTeamCommandAuthorityIsPublished() || !prepareTeamCommandAuthorityForResourceUpdate("offline") {
		t.Fatal("current authority not reused")
	}
	ensureEmbeddedTeamCommandAuthority("offline")
	after, _ := os.Stat(target)
	actual, _ := os.ReadFile(target)
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || !bytes.Equal(actual, data) {
		t.Fatal("routine checks rewrote active authority")
	}
	value := authorityTestDeclaration()
	value["runtime"].(map[string]any)["candidate_id"] = "new.candidate"
	embeddedFiles[embeddedTeamCommandAuthorityPath].Data = authorityTestBytes(t, value)
	if !prepareTeamCommandAuthorityForResourceUpdate("offline") {
		t.Fatal("new candidate revoke failed")
	}
	actual, _ = os.ReadFile(target)
	if string(actual) != disabledTeamCommandAuthority {
		t.Fatal("new candidate retained predecessor")
	}
}

func TestTeamCommandAuthorityHostDoesNotClaimRevocationWhenWritesAreUnavailable(t *testing.T) {
	authorityHostFixture(t, authorityTestBytes(t, authorityTestDeclaration()))
	authorityStubRootError = errors.New("offline protected root unavailable")
	t.Cleanup(func() { authorityStubRootError = nil })
	ensureEmbeddedTeamCommandAuthority("offline")
	if len(authorityStubEvents) != 1 || !strings.HasSuffix(authorityStubEvents[0], ":skipped:publication-deferred") {
		t.Fatalf("missing diagnostics: %v", authorityStubEvents)
	}
	if revokeTeamCommandAuthority("offline") || len(authorityStubEvents) != 2 || !strings.HasSuffix(authorityStubEvents[1], ":failed:revocation-failed") {
		t.Fatalf("unavailable revocation claimed closed: %v", authorityStubEvents)
	}
}

func TestTeamCommandAuthorityHostCannotRepublishWhileWorkerOwnsWriter(t *testing.T) {
	authorityHostFixture(t, authorityTestBytes(t, authorityTestDeclaration()))
	if !revokeTeamCommandAuthority("offline") {
		t.Fatal("fixture revocation failed")
	}
	authorityStubWriterOwned = true // Existing Worker writer ownership, not a new lease.
	ensureEmbeddedTeamCommandAuthority("offline")
	data, err := os.ReadFile(filepath.Join(authorityStubRoot, teamCommandAuthorityFileName))
	if err != nil || string(data) != disabledTeamCommandAuthority || !authorityStubWriterOwned || authorityStubWriterReleases != 0 {
		t.Fatal("old Watcher republished or released the Worker's guard")
	}
	if len(authorityStubEvents) != 1 || !strings.HasSuffix(authorityStubEvents[0], ":skipped:publication-deferred") {
		t.Fatalf("missing nonblocking contention diagnostic: %v", authorityStubEvents)
	}
	authorityStubWriterOwned = false
	ensureEmbeddedTeamCommandAuthority("offline")
	data, _ = os.ReadFile(filepath.Join(authorityStubRoot, teamCommandAuthorityFileName))
	if authorityStubWriterOwned || authorityStubWriterReleases != 1 || bytes.Equal(data, []byte(disabledTeamCommandAuthority)) {
		t.Fatal("eligible publication did not hold and release the existing guard")
	}
}

func TestTeamCommandAuthorityMainWiring(t *testing.T) {
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	start := strings.Index(source, "func ensureEmbeddedServiceResources(stage string) error {")
	end := strings.Index(source[start:], "\nfunc ensureEmbeddedResourceReleaseFile()")
	if start < 0 || end < 0 {
		t.Fatal("resource entry missing")
	}
	body := source[start : start+end]
	prepare := strings.Index(body, "prepareTeamCommandAuthorityForResourceUpdate(stage)")
	verify := strings.Index(body, "verifyEmbeddedResourceManifest()")
	commit := strings.Index(body, "ensureEmbeddedResourceReleaseFile()")
	publish := strings.Index(body, "ensureEmbeddedTeamCommandAuthority(stage)")
	if prepare < 0 || prepare >= verify || publish <= commit {
		t.Fatal("revoke/release/publish ordering is invalid")
	}
	if strings.Contains(body, "return ensureEmbeddedTeamCommandAuthority") {
		t.Fatal("optional capability blocks ordinary service")
	}
	flagStart := strings.Index(source, "if *verifyEmbeddedManifest {")
	flagEnd := strings.Index(source[flagStart:], "if handled, exitCode")
	if flagStart < 0 || flagEnd < 0 || strings.Count(source[flagStart:flagStart+flagEnd], "verifyEmbeddedTeamCommandAuthority()") != 1 {
		t.Fatal("pure self-check must validate authority exactly once")
	}
}
