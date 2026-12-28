package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func teamVerificationSpecKey(key string) bool {
	return teamStringContains([]string{"asset_specification", "visual_specification", "asset_manifest"}, key)
}

// The reviewer inherits the source's original immutable file input, not its
// own latest context. No model-supplied expected values become tool authority.
func (s TeamRunService) prepareImageVerificationInputs(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, reviews []TeamRoleReviewTarget) ([]TeamRoleInput, error) {
	if !teamStringContains(plan.AllowedTools, teamImageVerificationTool) {
		return nil, nil
	}
	inputs := []TeamRoleInput{}
	for _, target := range reviews {
		var source model.TeamTask
		if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", target.TaskID, run.ID).First(&source).Error; err != nil {
			return nil, err
		}
		bundle, _, err := readTeamReviewSourceBundle(s.DB.WithContext(ctx), run, task, source)
		if err != nil {
			return nil, err
		}
		var sourcePlan dto.TeamPlannedTask
		if common.Unmarshal([]byte(source.Specification), &sourcePlan) != nil {
			return nil, teamImageVerificationInvalid()
		}
		receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, bundle.InputSnapshotID)
		if err != nil {
			return nil, err
		}
		if receipt.ProjectID != run.ProjectID || receipt.WorkspaceEpoch != run.WorkspaceEpoch {
			return nil, teamImageVerificationInvalid()
		}
		var envelope dto.TeamContextEnvelope
		if common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil {
			return nil, teamImageVerificationInvalid()
		}
		seen := map[string]bool{}
		for _, binding := range sourcePlan.InputBindings {
			if !teamVerificationSpecKey(binding.Key) || !strings.HasPrefix(binding.Ref, "file:") {
				continue
			}
			filePath := strings.TrimPrefix(binding.Ref, "file:")
			var original *TeamRoleInput
			for i := range bundle.Inputs {
				input := &bundle.Inputs[i]
				if input.Key == binding.Key && input.Source == binding.Ref {
					if original != nil {
						return nil, teamImageVerificationInvalid()
					}
					original = input
				}
			}
			if original == nil || original.State != "loaded" || original.Digest != TeamBytesDigest([]byte(original.Body)) {
				return nil, teamImageVerificationInvalid()
			}
			var matched *dto.TeamContextFile
			for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
				if file.Path == filePath {
					if matched != nil {
						return nil, teamImageVerificationInvalid()
					}
					copy := file
					matched = &copy
				}
			}
			if matched == nil || matched.State != "loaded" || matched.Body != original.Body || matched.Digest != original.Digest {
				return nil, teamImageVerificationInvalid()
			}
			spec, err := parseTeamImageVerificationSpec([]byte(original.Body))
			if err != nil {
				return nil, err
			}
			key := filePath + ":" + original.Digest
			if seen[key] {
				continue
			}
			seen[key] = true
			b := teamImageVerificationBinding{Schema: "team-image-verification-binding/v1", Authority: "delegated_plan", Mode: "review", RunID: run.ID, TaskID: task.ID, PlanVersion: run.Version, WorkspaceEpoch: run.WorkspaceEpoch, InputSnapshotID: run.InputSnapshotID, SpecOrigin: teamImageVerificationOrigin{InputKey: binding.Key, InputRef: binding.Ref, ContextReceiptID: bundle.InputSnapshotID}, Spec: teamImageVerificationSpecFile{Path: filePath, SHA256: original.Digest, Body: original.Body}, Target: teamImageVerificationTarget{TaskID: source.ID, SubmissionID: target.SubmissionID, ResultDigest: target.ResultDigest, SourceBundleDigest: bundle.Digest}, CoverageIDs: []string{}, Artifacts: []teamImageVerificationArtifact{}}
			for _, coverage := range spec.Coverage {
				if !teamStringContains(bundle.AcceptanceIDs, coverage.AcceptanceID) {
					return nil, teamImageVerificationInvalid()
				}
				b.CoverageIDs = append(b.CoverageIDs, coverage.AcceptanceID)
			}
			for _, asset := range spec.AssetList {
				artifact, err := imageVerificationTargetArtifact(s.DB.WithContext(ctx), run, source, target, asset)
				if err != nil {
					return nil, err
				}
				b.Artifacts = append(b.Artifacts, *artifact)
			}
			raw, err := common.Marshal(b)
			if err != nil {
				return nil, err
			}
			if _, _, err = parseTeamImageVerificationBinding(raw); err != nil {
				return nil, err
			}
			digest := TeamBytesDigest(raw)
			// Different accepted paths may intentionally have identical bytes.
			// Bind the key to the full source/path/content identity without
			// changing the specification SHA or depending on input order.
			inputKey := "image_verification_" + TeamBytesDigest([]byte(source.ID+"\x00"+filePath+"\x00"+original.Digest))
			inputs = append(inputs, TeamRoleInput{Key: inputKey, Source: binding.Ref, State: "loaded", Version: digest, Digest: digest, Body: string(raw)})
		}
	}
	if len(inputs) == 0 {
		// The assistant owns missing provenance; do not grant a tool with a
		// guessed standard or require the user to hand-author a protocol.
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			current, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), run.ID)
			if err != nil {
				return err
			}
			if current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch {
				return teamImageVerificationInvalid()
			}
			return registerTeamGap(tx, *current, task, TeamRegisteredGap{GapKey: "image_verification_spec", Kind: "asset_specification", MissingItem: "accepted source specification and committed review assets", Impact: "image verification cannot use an unbound standard", ResolutionOwner: model.TeamRoleAssistant, NextAction: "coordinate a source specification file and accepted plan binding", ResumeCondition: "source task has a loaded versioned specification and acknowledged assets"}, time.Now().Unix())
		})
		if err != nil {
			return nil, err
		}
		return nil, teamProtocolError("team_image_verification_not_ready", 409, "image verification requires an accepted source specification")
	}
	return inputs, nil
}

func imageVerificationTargetArtifact(tx *gorm.DB, run model.TeamRun, source model.TeamTask, target TeamRoleReviewTarget, asset teamImageVerificationAsset) (*teamImageVerificationArtifact, error) {
	var result dto.TeamRoleResult
	if common.Unmarshal(target.Result, &result) != nil || result.TaskID != source.ID {
		return nil, teamImageVerificationInvalid()
	}
	var found *teamImageVerificationArtifact
	for _, delivery := range result.Deliverables {
		for _, fact := range target.Evidence {
			if fact.Ref != delivery.ArtifactRef || fact.Digest != delivery.Digest || fact.TaskID != source.ID || fact.Kind != "artifact" || fact.State != "completed" {
				continue
			}
			path := ""
			if len(fact.ImageFacts) > 0 {
				var image teamImageOperationFacts
				if common.Unmarshal(fact.ImageFacts, &image) != nil || !isTeamImageTransform(image.Operation) || image.Output == nil {
					continue
				}
				parts := strings.SplitN(fact.Ref, ":", 3)
				var operation model.TeamToolOperation
				var grant model.TeamGrant
				if len(parts) != 3 || parts[0] != "artifact" || tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", parts[1], run.ID, source.ID, "completed").First(&operation).Error != nil || operation.ToolName != image.Operation || tx.Where("id = ? AND run_id = ? AND task_id = ?", operation.GrantID, run.ID, source.ID).First(&grant).Error != nil || grant.RunVersion != source.PlanVersion || grant.WorkerEpoch != source.WorkerEpoch {
					return nil, teamImageVerificationInvalid()
				}
				digest, digestErr := TeamJSONDigest([]byte(operation.ResultJSON))
				stored, resultErr := validateTeamImageOperationResult(operation, []byte(operation.ResultJSON), "completed")
				if digestErr != nil || digest != operation.ResultDigest || resultErr != nil || !equalTeamVerificationJSON(fact.ImageFacts, stored) || parts[2] != image.Output.Path || fact.Digest != image.Output.SHA256 {
					return nil, teamImageVerificationInvalid()
				}
				path = image.Output.Path
			} else if len(fact.VisualComposition) > 0 {
				if _, err := teamVisualCompositionArtifactOperation(tx, run, source, fact); err != nil {
					return nil, err
				}
				parts := strings.SplitN(fact.Ref, ":", 3)
				path = parts[2]
			} else if len(fact.RuntimePageCapture) > 0 {
				// The separate JSON evidence is not an image source.
				parts := strings.SplitN(fact.Ref, ":", 3)
				if len(parts) != 3 || parts[2] != asset.Path {
					continue
				}
				capture, err := teamRuntimePageCaptureArtifactOperation(tx, run, source, fact)
				if err != nil {
					return nil, err
				}
				path = capture.Screenshot.Path
			} else if fact.Source == "image_manifest" && strings.HasPrefix(fact.Ref, "image-artifact:") {
				var image model.TeamImageArtifact
				if tx.Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ? AND state = ?", strings.TrimPrefix(fact.Ref, "image-artifact:"), run.OwnerKey, run.ID, source.ID, "staged").First(&image).Error != nil || image.LocalSHA256 != fact.Digest {
					return nil, teamImageVerificationInvalid()
				}
				var grant model.TeamGrant
				var step model.TeamModelStep
				if tx.Where("id = ? AND run_id = ? AND task_id = ?", image.GrantID, run.ID, source.ID).First(&grant).Error != nil || grant.RunVersion != source.PlanVersion || grant.WorkerEpoch != source.WorkerEpoch || tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ? AND state = ?", image.StepID, run.ID, source.ID, image.GrantID, "completed").First(&step).Error != nil {
					return nil, teamImageVerificationInvalid()
				}
				path = image.LocalPath
			}
			if path != asset.Path {
				continue
			}
			if found != nil && (found.SHA256 != fact.Digest || found.EvidenceRef != fact.Ref) {
				return nil, teamImageVerificationInvalid()
			}
			found = &teamImageVerificationArtifact{AssetID: asset.AssetID, Path: path, SHA256: fact.Digest, EvidenceRef: fact.Ref}
		}
	}
	if found == nil {
		return nil, teamImageVerificationInvalid()
	}
	return found, nil
}

func selectTeamImageVerificationBinding(bundle TeamRoleBundle, request []byte) (*TeamRoleInput, error) {
	args, err := parseTeamImageVerificationArgs(request)
	if err != nil {
		return nil, err
	}
	var selected *TeamRoleInput
	for _, input := range bundle.Inputs {
		if !strings.HasPrefix(input.Key, "image_verification_") {
			continue
		}
		var schema struct {
			Schema string `json:"schema"`
		}
		if common.Unmarshal([]byte(input.Body), &schema) != nil {
			return nil, teamImageVerificationInvalid()
		}
		if schema.Schema != "team-image-verification-binding/v1" {
			continue
		}
		b, _, err := parseTeamImageVerificationBinding([]byte(input.Body))
		if err != nil {
			return nil, err
		}
		if b.Spec.Path != args.SpecPath || b.Spec.SHA256 != args.SpecSHA256 || b.Target.SubmissionID != args.SubmissionID {
			continue
		}
		if selected != nil || input.State != "loaded" || input.Digest != TeamBytesDigest([]byte(input.Body)) || input.Version != input.Digest || b.RunID != bundle.RunID || b.TaskID != bundle.TaskID || b.WorkspaceEpoch != bundle.WorkspaceEpoch || b.InputSnapshotID != bundle.InputSnapshotID {
			return nil, teamImageVerificationInvalid()
		}
		matched := false
		for _, target := range bundle.ReviewTargets {
			if target.SubmissionID == b.Target.SubmissionID && target.TaskID == b.Target.TaskID && target.ResultDigest == b.Target.ResultDigest {
				matched = true
				for _, id := range b.CoverageIDs {
					if !teamStringContains(target.AcceptanceIDs, id) {
						return nil, teamImageVerificationInvalid()
					}
				}
				for _, artifact := range b.Artifacts {
					seen := false
					for _, fact := range target.Evidence {
						if fact.Ref == artifact.EvidenceRef && fact.Digest == artifact.SHA256 && fact.TaskID == target.TaskID && fact.Kind == "artifact" && fact.State == "completed" {
							seen = true
						}
					}
					if !seen {
						return nil, teamImageVerificationInvalid()
					}
				}
			}
		}
		if !matched {
			return nil, teamImageVerificationInvalid()
		}
		copy := input
		selected = &copy
	}
	if selected == nil {
		return nil, teamImageVerificationInvalid()
	}
	return selected, nil
}

func validateTeamImageVerificationOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (json.RawMessage, error) {
	if op.RequestJSON == nil {
		return nil, teamImageVerificationInvalid()
	}
	request := []byte(*op.RequestJSON)
	digest, err := TeamJSONDigest(request)
	if err != nil || digest != op.RequestDigest {
		return nil, teamImageVerificationInvalid()
	}
	var row model.TeamRoleBundleRecord
	var grant model.TeamGrant
	if tx.Where("task_id = ? AND run_id = ?", op.TaskID, op.RunID).First(&row).Error != nil || tx.Where("id = ? AND task_id = ? AND run_id = ?", op.GrantID, op.TaskID, op.RunID).First(&grant).Error != nil || row.RunVersion != grant.RunVersion || row.WorkerEpoch != grant.WorkerEpoch {
		return nil, teamImageVerificationInvalid()
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, err
	}
	input, err := selectTeamImageVerificationBinding(*bundle, request)
	if err != nil {
		return nil, err
	}
	b, _, err := parseTeamImageVerificationBinding([]byte(input.Body))
	if err != nil || b.PlanVersion != row.RunVersion {
		return nil, teamImageVerificationInvalid()
	}
	// Read the already frozen source record, never the current reviewer file.
	var sourceRow model.TeamRoleBundleRecord
	if tx.Where("task_id = ? AND run_id = ?", b.Target.TaskID, op.RunID).First(&sourceRow).Error != nil {
		return nil, teamImageVerificationInvalid()
	}
	source, err := decodeTeamRoleBundle(sourceRow)
	if err != nil || source.Digest != b.Target.SourceBundleDigest || source.InputSnapshotID != b.SpecOrigin.ContextReceiptID {
		return nil, teamImageVerificationInvalid()
	}
	var submission model.TeamRoleSubmission
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", b.Target.SubmissionID, op.RunID, b.Target.TaskID).First(&submission).Error != nil || submission.BundleID != sourceRow.ID || submission.ResultDigest != b.Target.ResultDigest || submission.State != "locally_committed" && submission.State != "accepted" {
		return nil, teamImageVerificationInvalid()
	}
	resultDigest, e := TeamJSONDigest([]byte(submission.ResultJSON))
	if e != nil || resultDigest != b.Target.ResultDigest {
		return nil, teamImageVerificationInvalid()
	}
	found := false
	for _, original := range source.Inputs {
		if original.Key == b.SpecOrigin.InputKey && original.Source == b.SpecOrigin.InputRef && original.Body == b.Spec.Body && original.Digest == b.Spec.SHA256 && original.State == "loaded" {
			found = true
		}
	}
	if !found {
		return nil, teamImageVerificationInvalid()
	}
	if state != "completed" {
		var fields map[string]json.RawMessage
		var success bool
		if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &fields) != nil || fields == nil {
			return nil, teamImageVerificationInvalid()
		}
		if value, ok := fields["success"]; ok {
			if common.Unmarshal(value, &success) != nil || success {
				return nil, teamImageVerificationInvalid()
			}
		}
		for _, key := range []string{"facts", "artifacts", "test_outcome", "acceptance_ids"} {
			if _, ok := fields[key]; ok {
				return nil, teamImageVerificationInvalid()
			}
		}
		return nil, nil
	}
	return validateTeamImageVerificationFacts([]byte(input.Body), raw)
}

// Preserve verified observations for ordinary consumers too. This is a data
// input, never a rewritten role result or an automatic acceptance decision.
func (s TeamRunService) prepareImageVerificationEvidenceInput(ctx context.Context, run model.TeamRun, source model.TeamTask) (*TeamRoleInput, error) {
	tx := s.DB.WithContext(ctx)
	var operations []model.TeamToolOperation
	if err := tx.Where("run_id = ? AND task_id = ? AND tool_name = ?", run.ID, source.ID, teamImageVerificationTool).Order("created_at, id").Find(&operations).Error; err != nil {
		return nil, err
	}
	if len(operations) == 0 {
		return nil, nil
	}
	if source.State != "succeeded" && source.State != "handed_off" {
		return nil, teamImageVerificationInvalid()
	}
	bundle, row, err := readTeamBundle(tx, run, source)
	if err != nil {
		return nil, err
	}
	var submission model.TeamRoleSubmission
	if tx.Where("run_id = ? AND task_id = ?", run.ID, source.ID).First(&submission).Error != nil || submission.BundleID != row.ID || submission.ResultDigest != source.ResultDigest {
		return nil, teamImageVerificationInvalid()
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != submission.ResultDigest {
		return nil, teamImageVerificationInvalid()
	}
	if source.State == "succeeded" && submission.State != "accepted" || source.State == "handed_off" && submission.State != "locally_committed" {
		return nil, teamImageVerificationInvalid()
	}
	facts, err := teamRoleFacts(tx, source, *bundle)
	if err != nil {
		return nil, err
	}
	items := []teamImageOperationInputFact{}
	for _, op := range operations {
		if op.State != "completed" {
			continue
		}
		for _, fact := range facts {
			if fact.Ref == "operation:"+op.ID && len(fact.ImageVerification) > 0 {
				items = append(items, teamImageOperationInputFact{OperationID: op.ID, ToolName: op.ToolName, GrantID: op.GrantID, RequestDigest: op.RequestDigest, ResultDigest: op.ResultDigest, Facts: fact.ImageVerification})
			}
		}
	}
	if len(items) == 0 {
		return nil, nil
	}
	body, err := common.Marshal(struct {
		Schema             string                        `json:"schema"`
		SourceTaskID       string                        `json:"source_task_id"`
		SourceResultDigest string                        `json:"source_result_digest"`
		Operations         []teamImageOperationInputFact `json:"operations"`
	}{"team-image-verification-evidence/v1", source.ID, source.ResultDigest, items})
	if err != nil {
		return nil, err
	}
	digest = TeamBytesDigest(body)
	return &TeamRoleInput{Key: "image_verification_evidence_" + source.TaskKey, Source: "task:" + source.TaskKey, Version: digest, Digest: digest, State: "loaded", Body: string(body)}, nil
}
