package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func teamImageSelfAssetsNotReady() error {
	return teamProtocolError("team_image_self_assets_not_ready", 409, "complete authorized image assets are not ready")
}

// Historical identity permits reading an existing claim after retirement. It
// does not grant permission to measure again or create another binding.
func (s TeamRunService) admitTeamImageSelfOperation(ctx context.Context, owner TeamOwner, grantID, token, clientID, operationKey, toolName string, request []byte) (*model.TeamToolOperation, error) {
	if !teamSHA256Digest(operationKey) || toolName != teamImageVerificationTool || len(request) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_operation_invalid", 400, "invalid tool operation")
	}
	digest, err := TeamJSONDigest(request)
	if err != nil {
		return nil, err
	}
	args, err := parseTeamImageSelfArgs(request)
	if err != nil {
		return nil, err
	}
	denied := teamProtocolError("team_grant_denied", 409, "execution grant identity is invalid")
	conflict := teamProtocolError("team_image_self_binding_conflict", 409, "image self verification claim has different input")
	// Resolve identity without a transaction snapshot. SQLite must reserve its
	// write lock before the first authoritative read, as in image artifact ACK.
	var identity model.TeamGrant
	if err = s.DB.WithContext(ctx).Where("id = ?", grantID).First(&identity).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, denied
		}
		return nil, err
	}
	hash := TeamBytesDigest([]byte(token))
	if subtle.ConstantTimeCompare([]byte(hash), []byte(identity.TokenHash)) != 1 {
		return nil, denied
	}
	var operation model.TeamToolOperation
	assetsNotReady := false
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "sqlite" {
			if e := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ?", identity.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID)).UpdateColumn("event_sequence", gorm.Expr("event_sequence")).Error; e != nil {
				return e
			}
		}
		run, _, e := lockTeamWorkstreamRunScope(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), identity.RunID)
		if e != nil {
			return e
		}
		if run.ClientInstanceID != clientID {
			return denied
		}
		var grant model.TeamGrant
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grantID, run.ID).First(&grant).Error; e != nil {
			return e
		}
		if subtle.ConstantTimeCompare([]byte(hash), []byte(grant.TokenHash)) != 1 {
			return denied
		}
		var task model.TeamTask
		if e = tx.Where("id = ? AND run_id = ?", grant.TaskID, run.ID).First(&task).Error; e != nil {
			return e
		}
		var row model.TeamRoleBundleRecord
		if e = tx.Where("task_id = ? AND run_id = ?", task.ID, run.ID).First(&row).Error; e != nil {
			return e
		}
		bundle, e := decodeTeamRoleBundle(row)
		if e != nil {
			return e
		}
		policy, spec, e := selectTeamImageSelfPolicy(*bundle, request)
		if e != nil {
			return e
		}
		if row.RunVersion != grant.RunVersion || row.WorkerEpoch != grant.WorkerEpoch || task.PlanVersion != grant.RunVersion || task.WorkerEpoch != grant.WorkerEpoch || policy.PlanVersion != grant.RunVersion || bundle.ProjectID != run.ProjectID || bundle.WorkspaceEpoch != run.WorkspaceEpoch {
			return denied
		}
		// MySQL REPEATABLE READ may already have a snapshot from workstream
		// identity lookup before waiting for the run lock. A current locking read
		// must see the original claim committed by that lock's previous holder.
		// Do not retry creation or replace its frozen binding on a duplicate key.
		e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND operation_key = ?", run.ID, operationKey).First(&operation).Error
		if e == nil {
			if operation.TaskID != task.ID || operation.GrantID != grantID || operation.ToolName != toolName || operation.RequestDigest != digest || operation.RequestJSON == nil || operation.VerificationBindingJSON == nil {
				return conflict
			}
			originalDigest, digestErr := TeamJSONDigest([]byte(*operation.RequestJSON))
			if digestErr != nil || originalDigest != digest || TeamBytesDigest([]byte(*operation.VerificationBindingJSON)) != operation.VerificationBindingDigest {
				return conflict
			}
			binding, parseErr := parseTeamImageSelfBinding([]byte(*operation.VerificationBindingJSON))
			if parseErr != nil {
				return conflict
			}
			if binding.OperationID != operation.ID || binding.OperationKey != operationKey || binding.RunID != run.ID || binding.TaskID != task.ID || binding.GrantID != grantID || binding.ClientInstanceID != clientID || binding.ProjectID != run.ProjectID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch || binding.BundleDigest != bundle.Digest || binding.PolicyDigest != args.PolicyDigest || binding.PlanVersion != grant.RunVersion || binding.WorkerEpoch != grant.WorkerEpoch {
				return conflict
			}
			return validateTeamImageSelfBindingPolicy(binding, policy, spec)
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		// Only the absent-claim branch crosses the current execution fence.
		_, current, activeTask, e := validateTeamGrantTx(tx, owner, grantID, token, clientID)
		if e != nil {
			return e
		}
		if _, _, e = readTeamBundle(tx, *current, *activeTask); e != nil {
			return e
		}
		if e = validateTeamImageSelfPolicyAuthority(tx, *current, *activeTask, *bundle, *policy); e != nil {
			return e
		}
		var planned dto.TeamPlannedTask
		if common.DecodeJsonStrict([]byte(task.Specification), &planned) != nil || !teamStringContains(planned.AllowedTools, toolName) || !teamStringContains(bundle.AllowedTools, toolName) {
			return teamProtocolError("team_tool_denied", 403, "tool is outside the execution grant")
		}
		var receipt model.TeamContextReceipt
		if e = tx.Where("id = ? AND owner_key = ? AND project_id = ? AND workspace_epoch = ?", bundle.InputSnapshotID, run.OwnerKey, run.ProjectID, run.WorkspaceEpoch).First(&receipt).Error; e != nil {
			return e
		}
		var envelope dto.TeamContextEnvelope
		if common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || !hasTeamImageSelfCapability(envelope.ToolsCapabilities) {
			return teamProtocolError("team_image_self_capability_missing", 409, "image self verification capability is unavailable")
		}
		var pending []model.TeamToolOperation
		if e = tx.Where("run_id = ? AND task_id = ? AND state IN ?", run.ID, task.ID, []string{"admitted", "executing", "unknown"}).Find(&pending).Error; e != nil {
			return e
		}
		for _, other := range pending {
			if other.ToolName == teamImageVerificationTool {
				if other.State == "unknown" && other.VerificationBindingJSON != nil {
					old, parseErr := parseTeamImageSelfBinding([]byte(*other.VerificationBindingJSON))
					if parseErr != nil || old.PolicyDigest == args.PolicyDigest {
						return teamProtocolError("team_image_self_reconcile_required", 409, "previous image verification must be reconciled")
					}
				}
				continue
			}
			if !teamStringContains([]string{"read_file", "inspect_image"}, other.ToolName) {
				return teamProtocolError("team_image_self_reconcile_required", 409, "source-changing operations must be reconciled")
			}
		}
		artifacts, e := collectTeamImageSelfArtifacts(tx, *run, task, *bundle, *spec, grantID)
		if e != nil {
			var protocol *dto.TeamProtocolError
			assetsNotReady = errors.As(e, &protocol) && protocol.Code == "team_image_self_assets_not_ready"
			return e
		}
		operation = model.TeamToolOperation{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, GrantID: grantID, OperationKey: operationKey, ToolName: toolName, RequestDigest: digest, State: "admitted", CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix()}
		binding := teamImageSelfBinding{Schema: "team-image-self-binding/v1", Mode: "self", OperationID: operation.ID, OperationKey: operationKey, ProjectID: run.ProjectID, RunID: run.ID, TaskID: task.ID, GrantID: grantID, ClientInstanceID: clientID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, PlanVersion: grant.RunVersion, WorkerEpoch: grant.WorkerEpoch, InputSnapshotID: bundle.InputSnapshotID, BundleDigest: bundle.Digest, PolicyDigest: args.PolicyDigest, SpecSHA256: policy.Spec.SHA256, Artifacts: artifacts}
		if e = validateTeamImageSelfBindingPolicy(&binding, policy, spec); e != nil {
			return e
		}
		body, e := common.Marshal(binding)
		if e != nil {
			return e
		}
		if _, e = parseTeamImageSelfBinding(body); e != nil {
			return e
		}
		frozenRequest, frozenBinding := model.TeamDocument(request), model.TeamDocument(body)
		operation.RequestJSON, operation.VerificationBindingJSON, operation.VerificationBindingDigest = &frozenRequest, &frozenBinding, TeamBytesDigest(body)
		if e = tx.Create(&operation).Error; e != nil {
			return e
		}
		// This closes only our technical availability gap, not an assigned
		// independent repair or any semantic acceptance requirement.
		evidence, e := common.Marshal([]string{"image-self-policy:" + args.PolicyDigest, "operation:" + operation.ID, "image-self-binding:" + operation.VerificationBindingDigest})
		if e != nil {
			return e
		}
		return tx.Model(&model.TeamGap{}).Where("run_id = ? AND task_id = ? AND gap_key = ? AND kind = ? AND state = ? AND resolution_task_id = ? AND resolution_acceptance_id = ?", run.ID, task.ID, "image_self_assets:"+args.PolicyDigest, "asset_self_check", "open", "", "").Updates(map[string]any{"state": "resolved", "resolved_at": operation.CreatedAt, "updated_at": operation.CreatedAt, "next_action": "none", "next_check_at": 0, "evidence_json": model.TeamDocument(evidence)}).Error
	})
	if err != nil {
		if assetsNotReady {
			if gapErr := s.registerImageSelfAssetsGap(ctx, owner, identity.RunID, grantID, token, clientID, args.PolicyDigest, request); gapErr != nil {
				return nil, gapErr
			}
		}
		return nil, err
	}
	return &operation, nil
}

// Failed collection rolls its claim transaction back. Record the owned repair
// separately, after rechecking the current grant, so failure never strands the
// task and stale or unauthenticated requests cannot manufacture gaps.
func (s TeamRunService) registerImageSelfAssetsGap(ctx context.Context, owner TeamOwner, runID, grantID, token, clientID, policyDigest string, request []byte) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "sqlite" {
			if err := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).UpdateColumn("event_sequence", gorm.Expr("event_sequence")).Error; err != nil {
				return err
			}
		}
		_, run, task, err := validateTeamGrantTx(tx, owner, grantID, token, clientID)
		if err != nil {
			return err
		}
		bundle, _, err := readTeamBundle(tx, *run, *task)
		if err != nil {
			return err
		}
		_, spec, err := selectTeamImageSelfPolicy(*bundle, request)
		if err != nil {
			return err
		}
		// Another authentic request can finish the crop between transactions.
		// Do not add a stale gap after its successful admission.
		if _, err = collectTeamImageSelfArtifacts(tx, *run, *task, *bundle, *spec, grantID); err == nil {
			return nil
		}
		var protocol *dto.TeamProtocolError
		if !errors.As(err, &protocol) || protocol.Code != "team_image_self_assets_not_ready" {
			return err
		}
		var snapshot model.TeamExecutionSnapshot
		if err = tx.Where("id = ? AND user_id = ? AND team_id = ?", run.ConfigSnapshotID, run.UserID, run.TeamID).First(&snapshot).Error; err != nil {
			return err
		}
		var config model.TeamExecutionConfig
		if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil || config.TeamID != run.TeamID {
			return teamImageSelfPolicyInvalid()
		}
		action := "complete or reconcile the authorized image assets and retry this task's frozen self check"
		responsibility, err := ResolveTeamResponsibility(config, "asset_self_check", action)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		key := "image_self_assets:" + policyDigest
		if err = registerTeamGap(tx, *run, *task, TeamRegisteredGap{GapKey: key, Kind: "asset_self_check", MissingItem: "complete unambiguous image assets with authorized producer evidence", Impact: "the accepted self check cannot measure missing or unauthorized assets", AffectedTaskID: task.ID, ResolutionOwner: responsibility.ExecutionOwner, Coordinator: model.TeamRoleAssistant, NextAction: action, ResumeCondition: "all frozen specification assets have complete authorized provenance recorded in a new self admission", Evidence: []string{"image-self-policy:" + policyDigest}}, now); err != nil {
			return err
		}
		return tx.Model(&model.TeamGap{}).Where("run_id = ? AND task_id = ? AND gap_key = ? AND kind = ? AND state = ? AND resolution_task_id = ? AND resolution_acceptance_id = ?", run.ID, task.ID, key, "asset_self_check", "resolved", "", "").Updates(map[string]any{"state": "open", "resolved_at": 0, "updated_at": now, "next_action": action, "next_check_at": now + 30}).Error
	})
}

type teamImageSelfOperationInput struct {
	Schema             string                        `json:"schema"`
	RunID              string                        `json:"run_id"`
	SourceTaskID       string                        `json:"source_task_id"`
	SourceResultDigest string                        `json:"source_result_digest"`
	InputSnapshotID    string                        `json:"input_snapshot_id"`
	Operations         []teamImageOperationInputFact `json:"operations"`
}

func teamImageSelfDependency(tx *gorm.DB, run model.TeamRun, consumer model.TeamTask, bundle TeamRoleBundle, sourceID string) (*model.TeamTask, *TeamRoleBundle, error) {
	invalid := teamImageSelfAssetsNotReady()
	var source model.TeamTask
	if err := tx.Where("id = ? AND run_id = ?", sourceID, run.ID).First(&source).Error; err != nil {
		return nil, nil, err
	}
	var edges int64
	if err := tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, consumer.ID, source.ID).Count(&edges).Error; err != nil {
		return nil, nil, err
	}
	if source.ID == consumer.ID || edges != 1 {
		return nil, nil, invalid
	}
	var row model.TeamRoleBundleRecord
	if err := tx.Where("run_id = ? AND task_id = ?", run.ID, source.ID).First(&row).Error; err != nil {
		return nil, nil, err
	}
	sourceBundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, nil, err
	}
	if row.RunVersion != source.PlanVersion || row.WorkerEpoch != source.WorkerEpoch || sourceBundle.ProjectID != bundle.ProjectID || sourceBundle.WorkspaceEpoch != bundle.WorkspaceEpoch {
		return nil, nil, invalid
	}
	var submission model.TeamRoleSubmission
	if err = tx.Where("run_id = ? AND task_id = ? AND bundle_id = ?", run.ID, source.ID, row.ID).First(&submission).Error; err != nil {
		return nil, nil, err
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != submission.ResultDigest || digest != source.ResultDigest || submission.State != "accepted" && submission.State != "locally_committed" {
		return nil, nil, invalid
	}
	found := false
	for _, input := range bundle.Inputs {
		accepted := input.Source == "accepted:"+source.ID
		if (input.Source == "task:"+source.TaskKey || input.Source == "continuation:"+source.ID || accepted) && input.State == "loaded" && input.Version == digest && input.Digest == TeamBytesDigest([]byte(input.Body)) {
			if accepted {
				// A terminal result may be read after the consumer itself became
				// historical. Authenticate its original accepted declaration and
				// source proof without projecting a different current run version.
				var declaration dto.TeamPlannedTask
				if source.PlanVersion >= consumer.PlanVersion || common.DecodeJsonStrict([]byte(consumer.Specification), &declaration) != nil || !teamStringContains(declaration.InputRefs, input.Source) {
					return nil, nil, invalid
				}
				declared := false
				for _, binding := range declaration.InputBindings {
					declared = declared || binding.Key == input.Key && binding.Ref == input.Source
				}
				if !declared {
					return nil, nil, invalid
				}
				_, original, _, e := readTeamAcceptedSourceProof(tx, run, source.ID)
				if e != nil {
					return nil, nil, e
				}
				if original.Digest != sourceBundle.Digest {
					return nil, nil, invalid
				}
			}
			inputDigest, e := TeamJSONDigest([]byte(input.Body))
			if e == nil && inputDigest == digest {
				found = true
			}
		}
	}
	if !found {
		return nil, nil, invalid
	}
	return &source, sourceBundle, nil
}

func teamImageSelfCropArtifact(tx *gorm.DB, run model.TeamRun, source model.TeamTask, op model.TeamToolOperation) (*teamImageSelfArtifact, error) {
	invalid := teamImageSelfAssetsNotReady()
	if !isTeamImageTransform(op.ToolName) || op.State != "completed" || op.RunID != run.ID || op.TaskID != source.ID {
		return nil, invalid
	}
	digest, err := TeamJSONDigest([]byte(op.ResultJSON))
	if err != nil || digest != op.ResultDigest {
		return nil, invalid
	}
	raw, err := validateTeamImageOperationResult(op, []byte(op.ResultJSON), "completed")
	if err != nil {
		return nil, err
	}
	var facts teamImageOperationFacts
	if common.Unmarshal(raw, &facts) != nil || facts.Output == nil {
		return nil, invalid
	}
	var grant model.TeamGrant
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, run.ID, source.ID).First(&grant).Error; err != nil {
		return nil, err
	}
	if grant.RunVersion != source.PlanVersion || grant.WorkerEpoch != source.WorkerEpoch {
		return nil, invalid
	}
	kind := "crop_operation"
	if op.ToolName == "resize_image" {
		kind = "resize_operation"
	}
	return &teamImageSelfArtifact{Path: facts.Output.Path, SHA256: facts.Output.SHA256, EvidenceRef: "operation:" + op.ID, Producer: teamImageSelfProducer{Kind: kind, TaskID: source.ID, OperationID: op.ID, GrantID: op.GrantID, ResultDigest: op.ResultDigest}}, nil
}

// A dependency must already be represented by the consumer's frozen input;
// querying all images in the run would bypass the accepted handoff boundary.
func teamImageSelfFrozenArtifacts(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle) ([]teamImageSelfArtifact, error) {
	items := []teamImageSelfArtifact{}
	for _, input := range bundle.Inputs {
		cropInput, imageInput := strings.HasPrefix(input.Key, "image_operations_"), strings.HasPrefix(input.Key, "image_delivery_")
		if !cropInput && !imageInput {
			continue
		}
		if input.State != "loaded" || input.Digest != TeamBytesDigest([]byte(input.Body)) {
			return nil, teamImageSelfAssetsNotReady()
		}
		if cropInput {
			var frozen teamImageSelfOperationInput
			if common.DecodeJsonStrict([]byte(input.Body), &frozen) != nil || frozen.Schema != "team-image-operation-input/v1" || frozen.RunID != run.ID || input.Version != input.Digest {
				return nil, teamImageSelfAssetsNotReady()
			}
			source, sourceBundle, err := teamImageSelfDependency(tx, run, task, bundle, frozen.SourceTaskID)
			if err != nil {
				return nil, err
			}
			if frozen.SourceResultDigest != source.ResultDigest || frozen.InputSnapshotID != sourceBundle.InputSnapshotID || input.Source != "task:"+source.TaskKey {
				return nil, teamImageSelfAssetsNotReady()
			}
			for _, item := range frozen.Operations {
				if !isTeamImageTransform(item.ToolName) {
					continue
				}
				var op model.TeamToolOperation
				if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", item.OperationID, run.ID, source.ID).First(&op).Error; err != nil {
					return nil, err
				}
				artifact, err := teamImageSelfCropArtifact(tx, run, *source, op)
				if err != nil {
					return nil, err
				}
				facts, err := validateTeamImageOperationResult(op, []byte(op.ResultJSON), "completed")
				if err != nil || item.ToolName != op.ToolName || item.GrantID != op.GrantID || item.RequestDigest != op.RequestDigest || item.ResultDigest != op.ResultDigest || !equalTeamVerificationJSON(item.Facts, facts) {
					return nil, teamImageSelfAssetsNotReady()
				}
				items = append(items, *artifact)
			}
			continue
		}
		if !strings.HasPrefix(input.Source, "task:") {
			return nil, teamImageSelfAssetsNotReady()
		}
		var sources []model.TeamTask
		if err := tx.Where("run_id = ? AND task_key = ?", run.ID, strings.TrimPrefix(input.Source, "task:")).Find(&sources).Error; err != nil {
			return nil, err
		}
		matched := false
		for _, source := range sources {
			// A task key may recur after continuation. Only the exact frozen
			// result plus persisted dependency can disambiguate its identity.
			_, sourceBundle, err := teamImageSelfDependency(tx, run, task, bundle, source.ID)
			if err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					continue
				}
				var protocol *dto.TeamProtocolError
				if errors.As(err, &protocol) {
					continue
				}
				return nil, err
			}
			var submission model.TeamRoleSubmission
			if err = tx.Where("run_id = ? AND task_id = ?", run.ID, source.ID).First(&submission).Error; err != nil {
				return nil, err
			}
			var step model.TeamModelStep
			if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", submission.ModelStepID, run.ID, source.ID).First(&step).Error; err != nil {
				return nil, err
			}
			view, err := teamImageRoleResult(tx, run, source, *sourceBundle, step)
			if err != nil {
				return nil, err
			}
			if view == nil || input.Version != step.ResponseDigest || string(view.HistoryItem) != input.Body {
				continue
			}
			if matched {
				return nil, teamImageSelfAssetsNotReady()
			}
			matched = true
			rows, err := readTeamImageStepArtifacts(tx, run, source, step)
			if err != nil {
				return nil, err
			}
			var grant model.TeamGrant
			if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", step.GrantID, run.ID, source.ID).First(&grant).Error; err != nil {
				return nil, err
			}
			if grant.RunVersion != source.PlanVersion || grant.WorkerEpoch != source.WorkerEpoch {
				return nil, teamImageSelfAssetsNotReady()
			}
			for _, row := range rows {
				if row.State != "staged" {
					return nil, teamImageSelfAssetsNotReady()
				}
				items = append(items, teamImageSelfArtifact{Path: row.LocalPath, SHA256: row.LocalSHA256, EvidenceRef: "image-artifact:" + row.ID, Producer: teamImageSelfProducer{Kind: "image_artifact", TaskID: source.ID, ArtifactID: row.ID, ModelStepID: row.StepID, SourceDigest: row.SourceDigest, LocalCommitID: row.LocalCommitID}})
			}
		}
		if !matched {
			return nil, teamImageSelfAssetsNotReady()
		}
	}
	return items, nil
}

func collectTeamImageSelfArtifacts(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, spec teamImageVerificationSpec, grantID string) ([]teamImageSelfArtifact, error) {
	items, err := teamImageSelfFrozenArtifacts(tx, run, task, bundle)
	if err != nil {
		return nil, err
	}
	var operations []model.TeamToolOperation
	if err = tx.Where("run_id = ? AND task_id = ? AND grant_id = ? AND tool_name IN ? AND state = ?", run.ID, task.ID, grantID, []string{"crop_image", "resize_image"}, "completed").Find(&operations).Error; err != nil {
		return nil, err
	}
	for _, op := range operations {
		artifact, e := teamImageSelfCropArtifact(tx, run, task, op)
		if e != nil {
			return nil, e
		}
		items = append(items, *artifact)
	}
	artifacts := make([]teamImageSelfArtifact, 0, len(spec.AssetList))
	for _, asset := range spec.AssetList {
		var selected *teamImageSelfArtifact
		for _, item := range items {
			if item.Path != asset.Path {
				continue
			}
			if selected != nil && *selected != item {
				return nil, teamImageSelfAssetsNotReady()
			}
			copy := item
			selected = &copy
		}
		if selected == nil {
			return nil, teamImageSelfAssetsNotReady()
		}
		selected.AssetID = asset.AssetID
		artifacts = append(artifacts, *selected)
	}
	return artifacts, nil
}

// Revalidate only the persisted source identities for terminal reporting. New
// same-path crops cannot replace this claim and expired grants stay historical.
func validateTeamImageSelfBindingSources(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, binding teamImageSelfBinding) error {
	dependencies, err := teamImageSelfFrozenArtifacts(tx, run, task, bundle)
	if err != nil {
		return err
	}
	for _, artifact := range binding.Artifacts {
		want := artifact
		want.AssetID = ""
		if (artifact.Producer.Kind == "crop_operation" || artifact.Producer.Kind == "resize_operation") && artifact.Producer.TaskID == task.ID {
			if artifact.Producer.GrantID != binding.GrantID {
				return teamImageSelfAssetsNotReady()
			}
			var op model.TeamToolOperation
			if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", artifact.Producer.OperationID, run.ID, task.ID).First(&op).Error; err != nil {
				return err
			}
			actual, e := teamImageSelfCropArtifact(tx, run, task, op)
			if e != nil {
				return e
			}
			if *actual != want || task.PlanVersion != binding.PlanVersion || task.WorkerEpoch != binding.WorkerEpoch {
				return teamImageSelfAssetsNotReady()
			}
			continue
		}
		found := false
		for _, actual := range dependencies {
			if actual == want {
				found = true
			}
		}
		if !found {
			return teamImageSelfAssetsNotReady()
		}
	}
	return nil
}
