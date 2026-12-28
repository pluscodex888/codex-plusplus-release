package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

const teamImageSelfPrimitive = "windows-team-image-self-verification/v1"

type teamImageSelfScope struct {
	ProjectID        string                   `json:"project_id"`
	RunID            string                   `json:"run_id"`
	TaskID           string                   `json:"task_id"`
	GrantID          string                   `json:"grant_id"`
	ClientInstanceID string                   `json:"client_instance_id"`
	WorkspaceID      string                   `json:"workspace_id"`
	WorkspaceEpoch   string                   `json:"workspace_epoch"`
	PlanVersion      imageVerificationInteger `json:"plan_version"`
	WorkerEpoch      imageVerificationInteger `json:"worker_epoch"`
	InputSnapshotID  string                   `json:"input_snapshot_id"`
	BundleDigest     string                   `json:"bundle_digest"`
}

type teamImageSelfInput struct {
	Mode         string `json:"mode"`
	SpecPath     string `json:"spec_path"`
	SpecSHA256   string `json:"spec_sha256"`
	PolicyDigest string `json:"policy_digest"`
}

type teamImageSelfCommand struct {
	Version       int                    `json:"version"`
	Action        string                 `json:"action"`
	OperationKey  string                 `json:"operation_key"`
	OperationID   string                 `json:"operation_id"`
	Root          string                 `json:"root"`
	RootIdentity  *teamDirectoryIdentity `json:"root_identity"`
	ExpiresAtMS   int64                  `json:"expires_at_ms"`
	Scope         teamImageSelfScope     `json:"scope"`
	PolicyBody    string                 `json:"policy_body"`
	PolicyDigest  string                 `json:"policy_digest"`
	BindingBody   string                 `json:"binding_body"`
	BindingDigest string                 `json:"binding_digest"`
	Arguments     teamImageSelfInput     `json:"arguments"`
}

type teamImageSelfFacts struct {
	Schema        string                         `json:"schema"`
	OperationID   string                         `json:"operation_id"`
	BindingDigest string                         `json:"binding_digest"`
	PolicyDigest  string                         `json:"policy_digest"`
	SpecPath      string                         `json:"spec_path"`
	SpecSHA256    string                         `json:"spec_sha256"`
	CoverageIDs   []string                       `json:"coverage_ids"`
	Files         []imageVerificationFileResult  `json:"files"`
	Checks        []imageVerificationCheckResult `json:"checks"`
	Status        string                         `json:"status"`
}

func selectTeamImageSelf(c teamImageSelfCommand) (imageSelfSelected, *imageSelfBinding, error) {
	s, err := parseImageSelfPolicy([]byte(c.PolicyBody))
	if err != nil {
		return s, nil, err
	}
	p, a := s.policy, c.Arguments
	if !teamImageOperationKey(c.PolicyDigest) || teamNativeDigest([]byte(c.PolicyBody)) != c.PolicyDigest || a.Mode != "self" || a.SpecPath != p.Spec.Path || a.SpecSHA256 != p.Spec.SHA256 || a.PolicyDigest != c.PolicyDigest {
		return s, nil, errTeamVerificationProtocol
	}
	b, err := parseImageSelfBinding(ImageSelfAdmission{Schema: "team-image-self-admission/v1", BindingJSON: c.BindingBody, BindingSHA256: c.BindingDigest}, s)
	if err != nil {
		return s, nil, err
	}
	v := c.Scope
	if b.OperationID != c.OperationID || b.OperationKey != c.OperationKey || b.ProjectID != v.ProjectID || b.RunID != v.RunID || b.TaskID != v.TaskID || b.GrantID != v.GrantID || b.ClientInstanceID != v.ClientInstanceID || b.WorkspaceID != v.WorkspaceID || b.WorkspaceEpoch != v.WorkspaceEpoch || b.PlanVersion != v.PlanVersion || b.WorkerEpoch != v.WorkerEpoch || b.InputSnapshotID != v.InputSnapshotID || b.BundleDigest != v.BundleDigest {
		return s, nil, errTeamVerificationProtocol
	}
	return s, b, nil
}

func measureTeamImageSelf(ctx context.Context, s imageSelfSelected, binding *imageSelfBinding, bindingDigest string, read imageVerificationRead, check func() error) (teamImageSelfFacts, error) {
	p := s.policy
	input := imageAssetMeasurementInput{SpecPath: p.Spec.Path, SpecBody: p.Spec.Body, SpecSHA256: p.Spec.SHA256}
	for _, a := range binding.Artifacts {
		input.Artifacts = append(input.Artifacts, imageAssetMeasurementSource{a.AssetID, a.SHA256})
	}
	m, err := measureImageAssets(ctx, s.spec, input, read, check)
	return teamImageSelfFacts{Schema: "team-image-self-verification/v1", OperationID: binding.OperationID, BindingDigest: bindingDigest, PolicyDigest: binding.PolicyDigest, SpecPath: p.Spec.Path, SpecSHA256: p.Spec.SHA256, CoverageIDs: append([]string(nil), p.CoverageIDs...), Files: m.Files, Checks: m.Checks, Status: m.Status}, err
}

func executeTeamImageSelf(ctx context.Context, c teamImageSelfCommand) (teamImageSelfFacts, error) {
	s, binding, err := selectTeamImageSelf(c)
	if err != nil {
		return teamImageSelfFacts{}, err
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
	f, err := measureTeamImageSelf(ctx, s, binding, c.BindingDigest, func(name string, limit int64) ([]byte, []byte, error) {
		if err := check(); err != nil {
			return nil, nil, err
		}
		raw, proof, e := teamVerificationReadFile(c.Root, name, c.RootIdentity, limit)
		var rootFailure *teamVerificationRootError
		if e != nil && (errors.As(e, &rootFailure) || e.Error() == "team_image_workspace_changed" || e.Error() == "team_image_identity_invalid" || e.Error() == "team_image_platform_unavailable") {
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
		Success bool               `json:"success"`
		Facts   teamImageSelfFacts `json:"facts"`
	}{true, f})
	if err != nil {
		return f, err
	}
	if len(raw) > ImageVerificationResultBudget {
		return f, errTeamVerificationBudget
	}
	return f, nil
}

// This separate primitive never changes the legacy review command schema.
func runTeamImageSelf(ctx context.Context, input io.Reader, output io.Writer) error {
	raw, err := readTeamImageLine(bufio.NewReader(input), 512*1024)
	if err != nil {
		return err
	}
	var header struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &header) != nil {
		return errTeamVerificationProtocol
	}
	e := json.NewEncoder(output)
	if header.Action == "probe" {
		var probe struct {
			Version int    `json:"version"`
			Action  string `json:"action"`
		}
		if decodeImageSelfStrict(raw, &probe) != nil || probe.Version != 1 {
			return errTeamVerificationProtocol
		}
		return e.Encode(map[string]any{"version": 1, "primitive": teamImageSelfPrimitive, "state": nativeTeamImageFileCapability()})
	}
	var c teamImageSelfCommand
	if decodeImageSelfStrict(raw, &c) != nil || c.Version != 1 || c.Action != "verify_image_assets" || !teamImageOperationKey(c.OperationKey) || !teamVerificationControlID(c.OperationID) || c.RootIdentity == nil || c.ExpiresAtMS <= time.Now().UnixMilli() || c.ExpiresAtMS > time.Now().Add(30*time.Second).UnixMilli() {
		return errTeamVerificationProtocol
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(c.ExpiresAtMS))
	defer cancel()
	f, err := executeTeamImageSelf(ctx, c)
	if err != nil {
		return err
	}
	return e.Encode(map[string]any{"version": 1, "primitive": teamImageSelfPrimitive, "operation_key": c.OperationKey, "state": "completed", "result": map[string]any{"success": true, "facts": f}})
}
