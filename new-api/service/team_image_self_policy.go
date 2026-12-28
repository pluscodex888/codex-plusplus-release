package service

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func teamImageSelfPolicyKey(taskID, path, digest string) string {
	return "image_self_policy_" + TeamBytesDigest([]byte(taskID+"\x00"+path+"\x00"+digest))
}

// Only accepted rules on this task authorize self verification. Review-only
// tasks retain their independent submission-based protocol.
func (s TeamRunService) prepareImageSelfVerificationInputs(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, inputs []TeamRoleInput, reviews []TeamRoleReviewTarget) ([]TeamRoleInput, error) {
	if len(plan.ImageAcceptanceRules) == 0 || !teamStringContains(plan.AllowedTools, teamImageVerificationTool) || task.RoleKey == model.TeamRoleArt {
		return nil, nil
	}
	if task.RunID != run.ID || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch || run.OwnerKey != teamScopeKey(owner.UserID, owner.AnswerUserID) {
		return nil, teamImageSelfPolicyInvalid()
	}
	var accepted dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &accepted) != nil {
		return nil, teamImageSelfPolicyInvalid()
	}
	planRaw, err := common.Marshal(plan)
	if err != nil {
		return nil, teamImageSelfPolicyInvalid()
	}
	planDigest, planErr := TeamJSONDigest(planRaw)
	acceptedDigest, acceptedErr := TeamJSONDigest([]byte(task.Specification))
	if planErr != nil || acceptedErr != nil || planDigest != acceptedDigest {
		return nil, teamImageSelfPolicyInvalid()
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	envelopeRaw, err := common.Marshal(envelope)
	if err != nil {
		return nil, teamImageSelfPolicyInvalid()
	}
	envelopeDigest, envelopeErr := TeamJSONDigest(envelopeRaw)
	if envelopeErr != nil || envelopeDigest != receipt.Digest || receipt.ProjectID != run.ProjectID || receipt.WorkspaceEpoch != run.WorkspaceEpoch {
		return nil, teamImageSelfPolicyInvalid()
	}
	if !hasTeamImageSelfCapability(envelope.ToolsCapabilities) {
		if len(reviews) != 0 {
			return nil, nil
		}
		return nil, s.registerImageSelfCapabilityGap(ctx, owner, run, task)
	}
	if validateTeamImageAcceptancePlan(accepted, envelope) != nil {
		return nil, teamImageSelfPolicyInvalid()
	}
	added := []TeamRoleInput{}
	seen := map[string]bool{}
	for _, binding := range accepted.InputBindings {
		if !teamVerificationSpecKey(binding.Key) || !strings.HasPrefix(binding.Ref, "file:") || seen[binding.Ref] {
			continue
		}
		uses := false
		for _, rule := range accepted.ImageAcceptanceRules {
			uses = uses || rule.Kind == "machine_image_v1" && rule.SpecRef == binding.Ref
		}
		if !uses {
			continue
		}
		seen[binding.Ref] = true
		var original *TeamRoleInput
		for i := range inputs {
			if inputs[i].Key == binding.Key && inputs[i].Source == binding.Ref {
				if original != nil {
					return nil, teamImageSelfPolicyInvalid()
				}
				original = &inputs[i]
			}
		}
		if original == nil || original.State != "loaded" || original.Version != receipt.Digest || original.Digest != TeamBytesDigest([]byte(original.Body)) {
			return nil, teamImageSelfPolicyInvalid()
		}
		spec, err := parseTeamImageVerificationSpec([]byte(original.Body))
		if err != nil {
			return nil, err
		}
		policy := teamImageSelfPolicy{Schema: "team-image-self-policy/v1", Authority: "delegated_plan", Mode: "self", RunID: run.ID, TaskID: task.ID, PlanVersion: task.PlanVersion, WorkspaceEpoch: run.WorkspaceEpoch, InputSnapshotID: receipt.ID, SpecOrigin: teamImageVerificationOrigin{InputKey: binding.Key, InputRef: binding.Ref, ContextReceiptID: receipt.ID}, Spec: teamImageVerificationSpecFile{Path: strings.TrimPrefix(binding.Ref, "file:"), SHA256: original.Digest, Body: original.Body}, MachineRules: []dto.TeamImageAcceptanceRule{}, CoverageIDs: []string{}}
		for _, coverage := range spec.Coverage {
			for _, rule := range accepted.ImageAcceptanceRules {
				if rule.Kind == "machine_image_v1" && rule.SpecRef == binding.Ref && rule.AcceptanceID == coverage.AcceptanceID {
					policy.MachineRules = append(policy.MachineRules, rule)
					policy.CoverageIDs = append(policy.CoverageIDs, coverage.AcceptanceID)
				}
			}
		}
		raw, err := common.Marshal(policy)
		if err != nil {
			return nil, err
		}
		if _, _, err = parseTeamImageSelfPolicy(raw); err != nil {
			return nil, err
		}
		bundle := TeamRoleBundle{RunID: run.ID, TaskID: task.ID, ProjectID: run.ProjectID, InputSnapshotID: receipt.ID, InputDigest: receipt.Digest, WorkspaceEpoch: run.WorkspaceEpoch, Inputs: inputs, AcceptanceIDs: accepted.AcceptanceIDs, AllowedTools: accepted.AllowedTools}
		if err = validateTeamImageSelfPolicyAuthority(s.DB.WithContext(ctx), run, task, bundle, policy); err != nil {
			return nil, err
		}
		digest := TeamBytesDigest(raw)
		added = append(added, TeamRoleInput{Key: teamImageSelfPolicyKey(task.ID, policy.Spec.Path, policy.Spec.SHA256), Source: binding.Ref, Version: digest, Digest: digest, State: "loaded", Body: string(raw)})
	}
	if len(added) == 0 {
		return nil, teamImageSelfPolicyInvalid()
	}
	return added, nil
}

func (s TeamRunService) registerImageSelfCapabilityGap(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask) error {
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), run.ID)
		if err != nil {
			return err
		}
		if current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch || current.InputSnapshotID != run.InputSnapshotID {
			return teamImageSelfPolicyInvalid()
		}
		var snapshot model.TeamExecutionSnapshot
		if err = tx.Where("id = ? AND user_id = ? AND team_id = ?", run.ConfigSnapshotID, run.UserID, run.TeamID).First(&snapshot).Error; err != nil {
			return err
		}
		var config model.TeamExecutionConfig
		if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil || config.TeamID != run.TeamID {
			return teamImageSelfPolicyInvalid()
		}
		action := "coordinate a client with the image self verification admission capability and resume the assigned self check"
		responsibility, err := ResolveTeamResponsibility(config, "asset_self_check", action)
		if err != nil {
			return err
		}
		return registerTeamGap(tx, *current, task, TeamRegisteredGap{GapKey: "image_self_verification_capability", Kind: "asset_self_check", MissingItem: "team-image-self-verification/v1 with team-image-self-admission/v1", Impact: "accepted image self checks cannot execute with this frozen client capability", AffectedTaskID: task.ID, ResolutionOwner: responsibility.ExecutionOwner, Coordinator: responsibility.CoordinatorRole, NextAction: action, ResumeCondition: "a new accepted context advertises the exact read-only self verification capability"}, time.Now().Unix())
	})
	if err != nil {
		return err
	}
	return teamProtocolError("team_image_self_capability_missing", 409, "image self verification requires its declared client capability")
}

func selectTeamImageSelfPolicy(bundle TeamRoleBundle, request []byte) (*teamImageSelfPolicy, *teamImageVerificationSpec, error) {
	args, err := parseTeamImageSelfArgs(request)
	if err != nil || bundle.RoleSnapshot.RoleKey == model.TeamRoleArt || !teamStringContains(bundle.AllowedTools, teamImageVerificationTool) {
		return nil, nil, teamImageSelfPolicyInvalid()
	}
	var selected *teamImageSelfPolicy
	var selectedSpec *teamImageVerificationSpec
	for _, input := range bundle.Inputs {
		if !strings.HasPrefix(input.Key, "image_self_policy_") {
			continue
		}
		policy, spec, err := parseTeamImageSelfPolicy([]byte(input.Body))
		if err != nil || input.State != "loaded" || input.Digest != TeamBytesDigest([]byte(input.Body)) || input.Version != input.Digest || input.Key != teamImageSelfPolicyKey(bundle.TaskID, policy.Spec.Path, policy.Spec.SHA256) || input.Source != policy.SpecOrigin.InputRef || policy.RunID != bundle.RunID || policy.TaskID != bundle.TaskID || policy.WorkspaceEpoch != bundle.WorkspaceEpoch || policy.InputSnapshotID != bundle.InputSnapshotID {
			return nil, nil, teamImageSelfPolicyInvalid()
		}
		for _, id := range policy.CoverageIDs {
			if !teamStringContains(bundle.AcceptanceIDs, id) {
				return nil, nil, teamImageSelfPolicyInvalid()
			}
		}
		if policy.Spec.Path == args.SpecPath && policy.Spec.SHA256 == args.SpecSHA256 && input.Digest == args.PolicyDigest {
			if selected != nil {
				return nil, nil, teamImageSelfPolicyInvalid()
			}
			selected, selectedSpec = policy, spec
		}
	}
	if selected == nil {
		return nil, nil, teamImageSelfPolicyInvalid()
	}
	return selected, selectedSpec, nil
}

// Historical result recovery uses the task's real accepted version and original
// receipt. It never substitutes a newer context or synthesizes a submission.
func validateTeamImageSelfPolicyAuthority(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, policy teamImageSelfPolicy) error {
	invalid := teamImageSelfPolicyInvalid()
	if task.RoleKey == model.TeamRoleArt || task.RunID != run.ID || policy.RunID != run.ID || policy.TaskID != task.ID || policy.PlanVersion != task.PlanVersion || policy.WorkspaceEpoch != run.WorkspaceEpoch || bundle.TaskID != task.ID || bundle.RunID != run.ID || bundle.ProjectID != run.ProjectID || bundle.InputSnapshotID != policy.InputSnapshotID || bundle.WorkspaceEpoch != policy.WorkspaceEpoch || policy.SpecOrigin.ContextReceiptID != bundle.InputSnapshotID {
		return invalid
	}
	var plan dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &plan) != nil || plan.RoleKey != task.RoleKey || len(plan.ImageAcceptanceRules) == 0 || !teamStringContains(plan.AllowedTools, teamImageVerificationTool) || !teamStringContains(bundle.AllowedTools, teamImageVerificationTool) {
		return invalid
	}
	var receipt model.TeamContextReceipt
	if tx.Where("id = ? AND owner_key = ? AND project_id = ?", policy.SpecOrigin.ContextReceiptID, run.OwnerKey, run.ProjectID).First(&receipt).Error != nil || receipt.WorkspaceEpoch != run.WorkspaceEpoch || receipt.BindingID != run.BindingID || receipt.TeamID != run.TeamID || receipt.Digest != bundle.InputDigest || verifyTeamContextMirror(receipt) != nil {
		return invalid
	}
	var envelope dto.TeamContextEnvelope
	if common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || !hasTeamImageSelfCapability(envelope.ToolsCapabilities) || validateTeamImageAcceptancePlan(plan, envelope) != nil {
		return invalid
	}
	raw, err := common.Marshal(policy)
	if err != nil {
		return invalid
	}
	if _, _, err = parseTeamImageSelfPolicy(raw); err != nil {
		return invalid
	}
	matchedInput := false
	for _, binding := range plan.InputBindings {
		if binding.Key == policy.SpecOrigin.InputKey && binding.Ref == policy.SpecOrigin.InputRef {
			matchedInput = true
		}
	}
	if !matchedInput {
		return invalid
	}
	loaded := 0
	for _, input := range bundle.Inputs {
		if input.Key == policy.SpecOrigin.InputKey && input.Source == policy.SpecOrigin.InputRef {
			if input.State != "loaded" || input.Version != receipt.Digest || input.Digest != policy.Spec.SHA256 || input.Body != policy.Spec.Body {
				return invalid
			}
			loaded++
		}
	}
	if loaded != 1 {
		return invalid
	}
	for _, rule := range policy.MachineRules {
		found := 0
		for _, accepted := range plan.ImageAcceptanceRules {
			if accepted.AcceptanceID == rule.AcceptanceID && accepted.Kind == rule.Kind && accepted.SpecRef == rule.SpecRef && accepted.SpecSHA256 == rule.SpecSHA256 && sameTeamImageCheckSet(accepted.CheckIDs, rule.CheckIDs) {
				found++
			}
		}
		if found != 1 || !teamStringContains(bundle.AcceptanceIDs, rule.AcceptanceID) {
			return invalid
		}
	}
	return nil
}
