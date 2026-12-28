package service

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func teamImageSelfResultInvalid() error {
	return teamProtocolError("team_image_self_result_invalid", 409, "image self verification result does not match its frozen operation")
}

// Re-read immutable admission authority, never an active lease or the latest
// project files. An expired grant can still report its already admitted facts.
func readTeamImageSelfOperation(tx *gorm.DB, op model.TeamToolOperation) (*teamImageSelfBinding, *teamImageSelfPolicy, *teamImageVerificationSpec, *TeamRoleBundle, error) {
	invalid := teamImageSelfResultInvalid()
	if op.ToolName != teamImageVerificationTool || op.RequestJSON == nil || op.VerificationBindingJSON == nil || !teamSHA256Digest(op.VerificationBindingDigest) {
		return nil, nil, nil, nil, invalid
	}
	request := []byte(*op.RequestJSON)
	digest, err := TeamJSONDigest(request)
	if err != nil || digest != op.RequestDigest {
		return nil, nil, nil, nil, invalid
	}
	args, err := parseTeamImageSelfArgs(request)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	bindingRaw := []byte(*op.VerificationBindingJSON)
	if TeamBytesDigest(bindingRaw) != op.VerificationBindingDigest {
		return nil, nil, nil, nil, invalid
	}
	binding, err := parseTeamImageSelfBinding(bindingRaw)
	if err != nil || binding.OperationID != op.ID || binding.OperationKey != op.OperationKey || binding.RunID != op.RunID || binding.TaskID != op.TaskID || binding.GrantID != op.GrantID || binding.PolicyDigest != args.PolicyDigest {
		return nil, nil, nil, nil, invalid
	}
	var run model.TeamRun
	var task model.TeamTask
	var grant model.TeamGrant
	var row model.TeamRoleBundleRecord
	if tx.Where("id = ?", op.RunID).First(&run).Error != nil ||
		tx.Where("id = ? AND run_id = ?", op.TaskID, op.RunID).First(&task).Error != nil ||
		tx.Where("id = ? AND task_id = ? AND run_id = ?", op.GrantID, op.TaskID, op.RunID).First(&grant).Error != nil ||
		tx.Where("task_id = ? AND run_id = ?", op.TaskID, op.RunID).First(&row).Error != nil {
		return nil, nil, nil, nil, invalid
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil || binding.BundleDigest != bundle.Digest || binding.ProjectID != bundle.ProjectID || binding.ProjectID != run.ProjectID ||
		binding.ClientInstanceID != run.ClientInstanceID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != bundle.WorkspaceEpoch ||
		binding.InputSnapshotID != bundle.InputSnapshotID || binding.PlanVersion != row.RunVersion || binding.PlanVersion != grant.RunVersion || binding.PlanVersion != task.PlanVersion ||
		binding.WorkerEpoch != row.WorkerEpoch || binding.WorkerEpoch != grant.WorkerEpoch || task.RoleKey != bundle.RoleSnapshot.RoleKey {
		return nil, nil, nil, nil, invalid
	}
	policy, spec, err := selectTeamImageSelfPolicy(*bundle, request)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err = validateTeamImageSelfBindingPolicy(binding, policy, spec); err != nil {
		return nil, nil, nil, nil, err
	}
	if err = validateTeamImageSelfPolicyAuthority(tx, run, task, *bundle, *policy); err != nil {
		return nil, nil, nil, nil, err
	}
	if err = validateTeamImageSelfBindingSources(tx, run, task, *bundle, *binding); err != nil {
		return nil, nil, nil, nil, err
	}
	return binding, policy, spec, bundle, nil
}

func validateTeamImageSelfOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (json.RawMessage, error) {
	if state != "completed" && state != "failed" && state != "unknown" && state != "canceled" && state != "admitted" {
		return nil, teamImageSelfResultInvalid()
	}
	binding, policy, spec, _, err := readTeamImageSelfOperation(tx, op)
	if err != nil {
		return nil, err
	}
	if len(raw) > teamImageVerificationResultLimit || !utf8.Valid(raw) {
		return nil, teamImageSelfResultInvalid()
	}
	if state != "completed" {
		// Failure/reconciliation transport metadata is not measurement evidence.
		// Keep the existing fixed-tool failure envelope compatible, but forbid
		// every field that could manufacture a passed test or an artifact.
		var fields map[string]json.RawMessage
		var success bool
		if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &fields) != nil || fields == nil {
			return nil, teamImageSelfResultInvalid()
		}
		for key, value := range fields {
			switch strings.ToLower(key) {
			case "success":
				if common.Unmarshal(value, &success) != nil || success {
					return nil, teamImageSelfResultInvalid()
				}
			case "facts", "artifacts", "test_outcome", "acceptance_ids", "self_receipt":
				return nil, teamImageSelfResultInvalid()
			}
		}
		return nil, nil
	}
	return validateTeamImageSelfFacts(binding, policy, spec, op.VerificationBindingDigest, raw)
}

func validateTeamImageSelfFacts(binding *teamImageSelfBinding, policy *teamImageSelfPolicy, spec *teamImageVerificationSpec, bindingDigest string, raw []byte) (json.RawMessage, error) {
	invalid := teamImageSelfResultInvalid()
	if validateTeamImageSelfBindingPolicy(binding, policy, spec) != nil || !teamSHA256Digest(bindingDigest) || len(raw) > teamImageVerificationResultLimit || !utf8.Valid(raw) {
		return nil, invalid
	}
	var result struct {
		Success bool            `json:"success"`
		Facts   json.RawMessage `json:"facts"`
	}
	if decodeTeamVerificationJSON(raw, &result) != nil || !result.Success {
		return nil, invalid
	}
	var facts teamImageSelfFacts
	if decodeTeamVerificationJSON(result.Facts, &facts) != nil || facts.Schema != "team-image-self-verification/v1" ||
		facts.OperationID != binding.OperationID || facts.BindingDigest != bindingDigest || facts.PolicyDigest != binding.PolicyDigest ||
		facts.SpecPath != policy.Spec.Path || facts.SpecSHA256 != policy.Spec.SHA256 || len(facts.CoverageIDs) != len(policy.CoverageIDs) {
		return nil, invalid
	}
	for i, id := range policy.CoverageIDs {
		if facts.CoverageIDs[i] != id {
			return nil, invalid
		}
	}
	artifacts := make([]teamImageVerificationArtifact, len(binding.Artifacts))
	for i, artifact := range binding.Artifacts {
		artifacts[i] = teamImageVerificationArtifact{AssetID: artifact.AssetID, Path: artifact.Path, SHA256: artifact.SHA256, EvidenceRef: artifact.EvidenceRef}
	}
	if validateTeamImageMeasurements(spec, artifacts, facts.Files, facts.Checks, facts.Status) != nil {
		return nil, invalid
	}
	return append(json.RawMessage(nil), result.Facts...), nil
}

// This yields only the acting task's declared machine self-test IDs. It never
// supplies another task's independent review or changes task/project state.
func deriveTeamImageSelfTestEvidence(tx *gorm.DB, task model.TeamTask, bundle TeamRoleBundle, op model.TeamToolOperation, verifiedFacts json.RawMessage) (string, []string, error) {
	if op.State != "completed" || len(verifiedFacts) == 0 {
		return "", nil, nil
	}
	if op.TaskID != task.ID || op.RunID != task.RunID || bundle.TaskID != task.ID || bundle.RunID != task.RunID || bundle.RoleSnapshot.RoleKey != task.RoleKey {
		return "", nil, teamImageSelfResultInvalid()
	}
	if digest, err := TeamJSONDigest([]byte(op.ResultJSON)); err != nil || digest != op.ResultDigest {
		return "", nil, teamImageSelfResultInvalid()
	}
	actual, err := validateTeamImageSelfOperation(tx, op, []byte(op.ResultJSON), op.State)
	if err != nil {
		return "", nil, err
	}
	if !bytes.Equal(actual, verifiedFacts) {
		return "", nil, teamImageSelfResultInvalid()
	}
	binding, err := parseTeamImageSelfBinding([]byte(*op.VerificationBindingJSON))
	if err != nil || bundle.Digest != binding.BundleDigest || task.PlanVersion != binding.PlanVersion {
		return "", nil, teamImageSelfResultInvalid()
	}
	var facts teamImageSelfFacts
	if decodeTeamVerificationJSON(actual, &facts) != nil {
		return "", nil, teamImageSelfResultInvalid()
	}
	if facts.Status != "pass" && facts.Status != "fail" {
		return "", nil, nil
	}
	policy, _, err := selectTeamImageSelfPolicy(bundle, []byte(*op.RequestJSON))
	if err != nil {
		return "", nil, err
	}
	for _, id := range policy.CoverageIDs {
		if !teamStringContains(bundle.AcceptanceIDs, id) {
			return "", nil, teamImageSelfResultInvalid()
		}
	}
	return facts.Status, append([]string(nil), policy.CoverageIDs...), nil
}
