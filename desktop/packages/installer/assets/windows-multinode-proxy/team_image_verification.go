package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

const teamVerificationPrimitive = "windows-team-image-verification/v1"
const teamVerificationSideBudget = 16384

var errTeamVerificationBudget = errors.New("team_image_verification_budget_exceeded")
var errTeamVerificationChanged = errors.New("team_image_verification_source_changed")

// Preserve the original cause for legacy file-status classification, while
// allowing self execution to distinguish lost workspace authority from a
// missing spec or asset inside a valid workspace.
type teamVerificationRootError struct{ cause error }

func (e *teamVerificationRootError) Error() string { return e.cause.Error() }
func (e *teamVerificationRootError) Unwrap() error { return e.cause }

type teamVerificationCommand struct {
	Version         int                    `json:"version"`
	Action          string                 `json:"action"`
	OperationKey    string                 `json:"operation_key"`
	Root            string                 `json:"root"`
	RootIdentity    *teamDirectoryIdentity `json:"root_identity"`
	ExpiresAtMS     int64                  `json:"expires_at_ms"`
	RunID           string                 `json:"run_id"`
	TaskID          string                 `json:"task_id"`
	WorkspaceEpoch  string                 `json:"workspace_epoch"`
	InputSnapshotID string                 `json:"input_snapshot_id"`
	BindingBody     string                 `json:"binding_body"`
	BindingDigest   string                 `json:"binding_digest"`
	Arguments       ImageVerificationInput `json:"arguments"`
}

// The future authenticated Host must select this exact binding from its frozen
// role bundle. This Worker measures local bytes; it does not authenticate grants
// or manufacture authority from local files or a model-provided specification.
func selectTeamVerification(c teamVerificationCommand) (imageVerificationSelected, error) {
	var b imageVerificationBinding
	bad := func() (imageVerificationSelected, error) {
		return imageVerificationSelected{}, errTeamVerificationProtocol
	}
	if len(c.BindingBody) > 256*1024 || !teamImageOperationKey(c.BindingDigest) || teamNativeDigest([]byte(c.BindingBody)) != c.BindingDigest || decodeTeamVerificationStrict([]byte(c.BindingBody), &b) != nil {
		return bad()
	}
	if b.Schema != "team-image-verification-binding/v1" || b.Authority != "delegated_plan" || b.Mode != "review" || b.RunID != c.RunID || b.TaskID != c.TaskID || b.WorkspaceEpoch != c.WorkspaceEpoch || b.InputSnapshotID != c.InputSnapshotID || !teamVerificationControlID(b.RunID) || !teamVerificationControlID(b.TaskID) || !teamVerificationControlID(b.InputSnapshotID) || !teamVerificationContextID(b.WorkspaceEpoch) || b.PlanVersion < 1 {
		return bad()
	}
	if b.SpecOrigin.InputKey != "asset_specification" && b.SpecOrigin.InputKey != "visual_specification" && b.SpecOrigin.InputKey != "asset_manifest" {
		return bad()
	}
	if !teamVerificationControlID(b.SpecOrigin.ContextReceiptID) || b.SpecOrigin.InputRef != "file:"+b.Spec.Path || !validImageVerificationPath(b.Spec.Path) || !teamImageOperationKey(b.Spec.SHA256) || teamNativeDigest([]byte(b.Spec.Body)) != b.Spec.SHA256 || !teamVerificationControlID(b.Target.TaskID) || b.Target.TaskID == b.TaskID || !teamVerificationControlID(b.Target.SubmissionID) || !teamImageOperationKey(b.Target.ResultDigest) || !teamImageOperationKey(b.Target.SourceBundleDigest) {
		return bad()
	}
	if c.Arguments.SpecPath != b.Spec.Path || c.Arguments.SpecSHA256 != b.Spec.SHA256 || c.Arguments.SubmissionID != b.Target.SubmissionID {
		return bad()
	}
	s, err := parseImageVerificationSpec(b.Spec.Body)
	if err != nil {
		return bad()
	}
	if len(b.CoverageIDs) != len(s.Coverage) || len(b.Artifacts) != len(s.Assets) {
		return bad()
	}
	coverage := map[string]bool{}
	for _, id := range b.CoverageIDs {
		if !teamVerificationContextID(id) || coverage[id] {
			return bad()
		}
		coverage[id] = true
	}
	for _, item := range s.Coverage {
		if !coverage[item.AcceptanceID] {
			return bad()
		}
	}
	artifacts := map[string]bool{}
	for _, a := range b.Artifacts {
		if artifacts[a.AssetID] || !teamImageOperationKey(a.SHA256) || len(a.EvidenceRef) == 0 || len(a.EvidenceRef) > 1024 {
			return bad()
		}
		artifacts[a.AssetID] = true
		found := false
		for _, item := range s.Assets {
			if a.AssetID == item.AssetID && a.Path == item.Path {
				found = true
			}
		}
		if !found {
			return bad()
		}
	}
	return imageVerificationSelected{binding: b, spec: s, digest: c.BindingDigest}, nil
}

func teamVerificationContextID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.:", c)) {
			return false
		}
	}
	return true
}
func teamVerificationControlID(value string) bool {
	return len(value) == 32 && teamImageOperationKey(value+value)
}


func executeTeamVerification(ctx context.Context, c teamVerificationCommand) (imageVerificationFacts, error) {
	s, err := selectTeamVerification(c)
	if err != nil {
		return imageVerificationFacts{}, err
	}
	var identityFailure error
	check := func() error {
		if identityFailure != nil {
			return identityFailure
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.ExpiresAtMS <= time.Now().UnixMilli() {
			return context.DeadlineExceeded
		}
		return nil
	}
	if err = check(); err != nil {
		return imageVerificationFacts{}, err
	}
	f, err := measureImageVerification(ctx, s, func(name string, limit int64) ([]byte, []byte, error) {
		if err := check(); err != nil {
			return nil, nil, err
		}
		raw, proof, e := teamVerificationReadFile(c.Root, name, c.RootIdentity, limit)
		if e != nil && (e.Error() == "team_image_workspace_changed" || e.Error() == "team_image_identity_invalid" || e.Error() == "team_image_platform_unavailable") {
			identityFailure = e
		}
		return raw, proof, e
	}, check)
	if err != nil {
		return f, err
	}
	if err = check(); err != nil {
		return f, err
	}
	raw, err := json.Marshal(struct {
		Success bool                   `json:"success"`
		Facts   imageVerificationFacts `json:"facts"`
	}{true, f})
	if err != nil {
		return f, err
	}
	if len(raw) > ImageVerificationResultBudget {
		return f, errTeamVerificationBudget
	}
	return f, nil
}

func runTeamVerification(ctx context.Context, input io.Reader, output io.Writer) error {
	raw, err := readTeamImageLine(bufio.NewReader(input), 512*1024)
	if err != nil {
		return err
	}
	var c teamVerificationCommand
	if decodeTeamVerificationStrict(raw, &c) != nil || c.Version != 1 {
		return errTeamVerificationProtocol
	}
	e := json.NewEncoder(output)
	if c.Action == "probe" {
		return e.Encode(map[string]interface{}{"version": 1, "primitive": teamVerificationPrimitive, "state": nativeTeamImageFileCapability()})
	}
	if c.Action != "verify_image_assets" || !teamImageOperationKey(c.OperationKey) || c.RootIdentity == nil || c.ExpiresAtMS <= time.Now().UnixMilli() || c.ExpiresAtMS > time.Now().Add(30*time.Second).UnixMilli() {
		return errTeamVerificationProtocol
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(c.ExpiresAtMS))
	defer cancel()
	f, err := executeTeamVerification(ctx, c)
	if err != nil {
		return err
	}
	return e.Encode(map[string]interface{}{"version": 1, "primitive": teamVerificationPrimitive, "operation_key": c.OperationKey, "state": "completed", "result": map[string]interface{}{"success": true, "facts": f}})
}
