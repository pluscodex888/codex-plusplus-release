package main

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Test-host command transport only; never enables model or role dispatch.
type sidecarCandidateCommandBinding struct {
	Schema              string `json:"schema"`
	ScopeID             string `json:"scope_id"`
	ScopeSHA256         string `json:"scope_sha256"`
	SourceEventSequence int64  `json:"source_event_sequence"`
	TaskID              string `json:"task_id"`
	CandidateID         string `json:"candidate_id"`
	CommitID            string `json:"commit_id"`
	RunVersion          int64  `json:"run_version"`
	WorkerEpoch         int64  `json:"worker_epoch"`
}

func sidecarCandidateCommandScope(root, readyPath, profile string, ready sidecarNativeFixtureReady, digest string, now int64) error {
	b := ready.CandidateCommit
	if b == nil || b.Schema != "team-live-candidate-commit-binding/v1" || !regexp.MustCompile(`^[a-z0-9-]{1,80}$`).MatchString(b.ScopeID) || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(digest) || b.ScopeSHA256 != digest || b.SourceEventSequence != 102 || b.TaskID != "cd29362d47a0eda9fc34e52d9550aca2" || b.CandidateID != "d6ac91477350836026c69ebaea43e5b1" || b.CommitID != "1ca7db9c4f241682aa779d23bf4d89a7" || b.RunVersion != 2 || b.WorkerEpoch != 2 || ready.CaseID != "file-delivery-existing-20261010-v2" || ready.HardDeadlineAtMS <= now || ready.HardDeadlineAtMS-now > 600000 || sidecarFixtureMode(ready, root, "ORIGINAL_CANDIDATE_COMMAND_ONLY") != nil {
		return errors.New("fixture_candidate_command_scope")
	}
	base := filepath.Join(sidecarFixtureLocalRuntimeRoot, "candidate-ack-r76", b.ScopeID)
	if !strings.EqualFold(filepath.Clean(readyPath), filepath.Join(base, "gateway", "ready.json")) || !strings.EqualFold(filepath.Clean(profile), filepath.Join(base, "worker-profile")) {
		return errors.New("fixture_candidate_command_scope")
	}
	return nil
}

func TestTeamSidecarCandidateCommandScope(t *testing.T) {
	now := int64(1000)
	digest := strings.Repeat("a", 64)
	ready := sidecarNativeFixtureReady{CaseID: "file-delivery-existing-20261010-v2", ACKOnly: true, HardDeadlineAtMS: now + 600000, CandidateCommit: &sidecarCandidateCommandBinding{Schema: "team-live-candidate-commit-binding/v1", ScopeID: "local-r1", ScopeSHA256: digest, SourceEventSequence: 102, TaskID: "cd29362d47a0eda9fc34e52d9550aca2", CandidateID: "d6ac91477350836026c69ebaea43e5b1", CommitID: "1ca7db9c4f241682aa779d23bf4d89a7", RunVersion: 2, WorkerEpoch: 2}}
	base := filepath.Join(sidecarFixtureLocalRuntimeRoot, "candidate-ack-r76", "local-r1")
	path, profile := filepath.Join(base, "gateway", "ready.json"), filepath.Join(base, "worker-profile")
	check := func(r sidecarNativeFixtureReady, p string, n int64) error {
		return sidecarCandidateCommandScope(sidecarFixtureLocalRuntimeRoot, path, p, r, digest, n)
	}
	if err := check(ready, profile, now); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*sidecarNativeFixtureReady){func(r *sidecarNativeFixtureReady) { r.ModelWireEnabled = true }, func(r *sidecarNativeFixtureReady) { r.DispatchEnabled = true }, func(r *sidecarNativeFixtureReady) { r.LiveProviderEnabled = true }, func(r *sidecarNativeFixtureReady) { r.HardDeadlineAtMS++ }, func(r *sidecarNativeFixtureReady) { r.CandidateCommit.ScopeSHA256 = strings.Repeat("b", 64) }, func(r *sidecarNativeFixtureReady) { r.CandidateCommit.SourceEventSequence-- }, func(r *sidecarNativeFixtureReady) { r.CandidateCommit.CommitID = "changed" }} {
		r := ready
		b := *ready.CandidateCommit
		r.CandidateCommit = &b
		mutate(&r)
		if check(r, profile, now) == nil {
			t.Fatal("invalid candidate command accepted")
		}
	}
	if check(ready, profile+"-other", now) == nil || check(ready, profile, ready.HardDeadlineAtMS) == nil {
		t.Fatal("path or expiry accepted")
	}
	if sidecarFixtureMode(ready, sidecarFixtureLocalRuntimeRoot, "IMMUTABLE_ORIGINAL_LOCAL_CLONE_ONLY") == nil {
		t.Fatal("clone permission used for original command")
	}
	if sidecarFixtureR74Scope("", sidecarFixtureLocalRuntimeRoot, path, profile, ready) == nil {
		t.Fatal("implicit candidate scope accepted")
	}
}
