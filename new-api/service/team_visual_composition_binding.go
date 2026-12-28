package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gowebpki/jcs"
	"gorm.io/gorm"
)

// Resolve only the accepted graph and explicit input reference. A task key is
// never resolved by choosing the newest historical task with the same name.
func teamVisualCompositionSourceTask(tx *gorm.DB, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, key string) (*model.TeamTask, error) {
	var selected *model.TeamTask
	for _, binding := range plan.InputBindings {
		if !teamStringContains(plan.InputRefs, binding.Ref) {
			continue
		}
		var source model.TeamTask
		q := tx.Where("run_id = ?", run.ID)
		switch {
		case strings.HasPrefix(binding.Ref, "task:"):
			if strings.TrimPrefix(binding.Ref, "task:") != key {
				continue
			}
			q = q.Where("task_key = ? AND plan_version = ?", key, task.PlanVersion)
		case strings.HasPrefix(binding.Ref, "continuation:"):
			q = q.Where("id = ?", strings.TrimPrefix(binding.Ref, "continuation:"))
		case strings.HasPrefix(binding.Ref, "accepted:"):
			q = q.Where("id = ?", strings.TrimPrefix(binding.Ref, "accepted:"))
		default:
			continue
		}
		if err := q.First(&source).Error; err != nil {
			return nil, teamVisualPixelSourceError(err)
		}
		if source.TaskKey != key {
			continue
		}
		if source.ID == task.ID {
			return nil, teamVisualCompositionError("source_unavailable")
		}
		if selected != nil && selected.ID != source.ID {
			return nil, teamVisualCompositionError("source_unavailable")
		}
		var count int64
		if err := tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, task.ID, source.ID).Count(&count).Error; err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, teamVisualCompositionError("source_unavailable")
		}
		if strings.HasPrefix(binding.Ref, "continuation:") {
			if source.PlanVersion == task.PlanVersion {
				return nil, teamVisualCompositionError("source_unavailable")
			}
			if _, _, err := readTeamReviewSourceBundle(tx, run, task, source); err != nil {
				return nil, err
			}
		} else if strings.HasPrefix(binding.Ref, "accepted:") {
			if _, _, err := readTeamAcceptedSourceBundle(tx, run, task, source); err != nil {
				return nil, err
			}
		} else if source.WorkerEpoch != task.WorkerEpoch {
			return nil, teamVisualCompositionError("source_unavailable")
		}
		copy := source
		selected = &copy
	}
	if selected == nil {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	return selected, nil
}

func readTeamVisualCompositionSource(tx *gorm.DB, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, reviews []TeamRoleReviewTarget, layer teamVisualCompositionLayer, admission bool) (*teamVisualCompositionSource, error) {
	source, err := teamVisualCompositionSourceTask(tx, run, task, plan, layer.SourceTaskKey)
	if err != nil {
		return nil, err
	}
	source, submission, bundle, err := readTeamVisualPixelSource(tx, run, source.ID)
	if err != nil {
		return nil, err
	}
	access := "accepted_dependency"
	matched := false
	for _, target := range reviews {
		if target.TaskID == source.ID && target.SubmissionID == submission.ID && target.ResultDigest == submission.ResultDigest && target.RoleKey == source.RoleKey {
			matched = true
		}
	}
	if matched {
		access = "assigned_review"
		if source.AcceptanceOwner != task.RoleKey || admission && (source.State != "handed_off" || submission.State != "locally_committed") {
			return nil, teamVisualCompositionError("source_unavailable")
		}
	} else if source.State != "succeeded" || submission.State != "accepted" {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	facts, err := teamRoleFacts(tx, *source, *bundle)
	if err != nil {
		return nil, err
	}
	target := TeamRoleReviewTarget{TaskID: source.ID, RoleKey: source.RoleKey, SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Result: []byte(submission.ResultJSON), AcceptanceIDs: bundle.AcceptanceIDs, Evidence: facts}
	artifact, err := imageVerificationTargetArtifact(tx, run, *source, target, teamImageVerificationAsset{AssetID: layer.LayerID, Path: layer.Path})
	if err != nil {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	if strings.HasPrefix(artifact.EvidenceRef, "image-artifact:") {
		observed, manifest, e := readTeamVisualCompositionManifest(tx, run, *source, *submission, *bundle, *artifact)
		var protocol *dto.TeamProtocolError
		if errors.As(e, &protocol) && protocol.Code == "team_visual_composition_source_dimensions_missing" {
			observed, manifest, e = readTeamVisualCompositionSupplement(tx, run, task, plan, *source, *artifact)
		}
		if e != nil {
			return nil, e
		}
		producer, e := common.Marshal(manifest)
		if e != nil {
			return nil, e
		}
		return &teamVisualCompositionSource{Path: layer.Path, SHA256: artifact.SHA256, SizeBytes: observed.SizeBytes, MimeType: observed.MimeType, Width: int64(observed.Width), Height: int64(observed.Height),
			Origin: teamVisualCompositionSourceOrigin{RunID: run.ID, TaskID: source.ID, TaskKey: source.TaskKey, RoleKey: source.RoleKey, PlanVersion: source.PlanVersion, WorkerEpoch: source.WorkerEpoch, InputSnapshotID: bundle.InputSnapshotID, SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, SourceBundleDigest: bundle.Digest, AcceptanceOwner: source.AcceptanceOwner, Access: access, ArtifactRef: artifact.EvidenceRef, Producer: producer}}, nil
	}
	parts := strings.SplitN(artifact.EvidenceRef, ":", 3)
	if len(parts) != 3 || parts[0] != "artifact" {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	var operation model.TeamToolOperation
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", parts[1], run.ID, source.ID, "completed").First(&operation).Error; err != nil {
		return nil, teamVisualPixelSourceError(err)
	}
	if !isTeamImageTransform(operation.ToolName) {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	raw, err := validateTeamImageOperationResult(operation, []byte(operation.ResultJSON), operation.State)
	if err != nil {
		return nil, err
	}
	var image teamImageOperationFacts
	if common.Unmarshal(raw, &image) != nil || image.Output == nil || image.Output.Path != layer.Path || image.Output.SHA256 != artifact.SHA256 {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	producer, err := common.Marshal(teamVisualCompositionImageOperationProducer{Kind: "image_operation", OperationID: operation.ID, ToolName: operation.ToolName, GrantID: operation.GrantID, RequestDigest: operation.RequestDigest, ResultDigest: operation.ResultDigest})
	if err != nil {
		return nil, err
	}
	return &teamVisualCompositionSource{Path: layer.Path, SHA256: artifact.SHA256, SizeBytes: image.Output.SizeBytes, MimeType: image.Output.MimeType, Width: int64(image.Output.Width), Height: int64(image.Output.Height),
		Origin: teamVisualCompositionSourceOrigin{RunID: run.ID, TaskID: source.ID, TaskKey: source.TaskKey, RoleKey: source.RoleKey, PlanVersion: source.PlanVersion, WorkerEpoch: source.WorkerEpoch, InputSnapshotID: bundle.InputSnapshotID, SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, SourceBundleDigest: bundle.Digest, AcceptanceOwner: source.AcceptanceOwner, Access: access, ArtifactRef: artifact.EvidenceRef, Producer: producer}}, nil
}

func buildTeamVisualCompositionBinding(tx *gorm.DB, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, reviews []TeamRoleReviewTarget, admission bool) (*teamVisualCompositionBinding, error) {
	if task.RoleKey != model.TeamRoleLeadArt || !teamStringContains(plan.AllowedTools, teamVisualCompositionTool) || teamStringContains(plan.AllowedTools, teamVisualPixelTool) {
		return nil, teamVisualCompositionError("tool_not_assigned")
	}
	if err := validateTeamVisualPixelTeam(tx, run); err != nil {
		return nil, err
	}
	if !hasTeamVisualCompositionCapability(envelope.ToolsCapabilities) {
		return nil, teamVisualCompositionError("capability_missing")
	}
	var selected *dto.TeamPlannedInputBinding
	for _, input := range plan.InputBindings {
		if strings.HasPrefix(input.Key, teamVisualCompositionInputPrefix) {
			return nil, teamVisualCompositionError("binding_invalid")
		}
		if input.Key != teamVisualCompositionRecipeKey {
			continue
		}
		if selected != nil || !strings.HasPrefix(input.Ref, "file:") || !teamStringContains(plan.InputRefs, input.Ref) {
			return nil, teamVisualCompositionError("recipe_invalid")
		}
		copy := input
		selected = &copy
	}
	if selected == nil {
		return nil, teamVisualCompositionError("recipe_missing")
	}
	path := strings.TrimPrefix(selected.Ref, "file:")
	var file *dto.TeamContextFile
	for _, f := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
		if f.Path != path {
			continue
		}
		if file != nil || f.State != "loaded" || f.Digest != TeamBytesDigest([]byte(f.Body)) {
			return nil, teamVisualCompositionError("recipe_missing")
		}
		copy := f
		file = &copy
	}
	if file == nil {
		return nil, teamVisualCompositionError("recipe_missing")
	}
	recipe, err := parseTeamVisualCompositionRecipe([]byte(file.Body))
	if err != nil {
		return nil, err
	}
	boundA := false
	for _, ref := range plan.VisualDesignRefs {
		if ref.SourceRunID == recipe.Reference.SourceRunID && ref.CandidateID == recipe.Reference.CandidateID && teamStringContains(ref.StateIDs, recipe.Reference.StateID) {
			boundA = true
		}
	}
	if !boundA {
		return nil, teamVisualCompositionError("visual_authority_missing")
	}
	covered := false
	for _, root := range plan.WritePaths {
		covered = covered || teamVisualPathCovers(root, recipe.OutputPath)
	}
	if !covered {
		return nil, teamVisualCompositionError("visual_authority_missing")
	}
	pixelSpec := teamVisualPixelSpec{}
	pixelSpec.Reference.SourceRunID = recipe.Reference.SourceRunID
	pixelSpec.Reference.CandidateID = recipe.Reference.CandidateID
	pixelSpec.Reference.StateID = recipe.Reference.StateID
	reference, err := readTeamVisualPixelReference(tx, run, pixelSpec)
	if err != nil {
		return nil, err
	}
	var receipt model.TeamContextReceipt
	if err = tx.Where("id = ? AND owner_key = ?", run.InputSnapshotID, run.OwnerKey).First(&receipt).Error; err != nil {
		return nil, err
	}
	b := teamVisualCompositionBinding{Schema: "team-visual-asset-composition-binding/v1", Authority: "delegated_plan", Mode: "compose", Scope: teamVisualPixelScopeFor(run, task), RecipeOrigin: teamVisualCompositionRecipeOrigin{InputKey: teamVisualCompositionRecipeKey, InputRef: selected.Ref, ContextReceiptID: run.InputSnapshotID, ContextDigest: receipt.Digest}, Recipe: teamVisualCompositionRecipeFile{Path: path, SHA256: file.Digest, Body: file.Body}, Reference: *reference, Canvas: recipe.Canvas, OutputPath: recipe.OutputPath, Layers: []teamVisualCompositionBoundLayer{}, DecoderProfile: teamVisualPixelProfile, CompositionProfile: teamVisualCompositionProfile}
	for i, layer := range recipe.Layers {
		source, err := readTeamVisualCompositionSource(tx, run, task, plan, reviews, layer, admission)
		if err != nil {
			return nil, err
		}
		b.Layers = append(b.Layers, teamVisualCompositionBoundLayer{Index: int64(i), LayerID: layer.LayerID, Source: *source, X: layer.X, Y: layer.Y, Opacity: layer.Opacity, Clip: layer.Clip})
	}
	raw, err := teamVisualCompositionCanonical(b)
	if err != nil {
		return nil, err
	}
	return parseTeamVisualCompositionBinding(raw)
}

func teamVisualCompositionCanonical(v any) ([]byte, error) {
	raw, err := common.Marshal(v)
	if err != nil {
		return nil, err
	}
	return jcs.Transform(raw)
}

func (s TeamRunService) prepareTeamVisualCompositionInputs(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, reviews []TeamRoleReviewTarget) ([]TeamRoleInput, error) {
	if !teamStringContains(plan.AllowedTools, teamVisualCompositionTool) {
		return nil, nil
	}
	b, err := buildTeamVisualCompositionBinding(s.DB.WithContext(ctx), run, task, plan, envelope, reviews, true)
	if err != nil {
		var protocol *dto.TeamProtocolError
		if !errors.As(err, &protocol) {
			return nil, err
		}
		gapErr := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			current, e := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), run.ID)
			if e != nil {
				return e
			}
			if current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch || current.InputSnapshotID != run.InputSnapshotID {
				return teamVisualCompositionError("source_unavailable")
			}
			responsible := model.TeamRoleLeadArt
			if protocol.Code == "team_visual_composition_capability_missing" {
				responsible = model.TeamRoleAssistant
			}
			gap := TeamRegisteredGap{GapKey: "visual_composition:" + task.ID, Kind: "input_missing", MissingItem: "frozen PNG composition recipe, original asset facts or protected write capability", Impact: "the PNG composition remains unavailable and is not complete visual restoration", ResolutionOwner: responsible, Coordinator: model.TeamRoleAssistant, NextAction: "supply authenticated recipe and source evidence or a supported controlled client", ResumeCondition: "accepted source inputs and original A write authorization are available"}
			if protocol.Code == "team_visual_composition_source_dimensions_missing" {
				gap.MissingItem = "measured dimensions for the committed image_manifest source"
				gap.NextAction = "preserve the accepted original asset; assign a separate verify_image_assets self measurement task with its own frozen MIME standard and explicit accepted:<original-task-id> dependency, independently accept its report, then bind asset_measurements to that task in the composition plan"
				gap.ResumeCondition = "the explicit accepted measurement report contains a completed fixed self measurement bound to the original artifact identity, path, SHA and size; an uncited operation or expected dimensions cannot resolve this gap"
			}
			return registerTeamGap(tx, *current, task, gap, time.Now().Unix())
		})
		if gapErr != nil {
			return nil, gapErr
		}
		return nil, err
	}
	raw, err := teamVisualCompositionCanonical(b)
	if err != nil {
		return nil, err
	}
	digest := TeamBytesDigest(raw)
	return []TeamRoleInput{{Key: teamVisualCompositionInputPrefix + digest, Source: b.RecipeOrigin.InputRef, State: "loaded", Version: digest, Digest: digest, Body: string(raw)}}, nil
}
