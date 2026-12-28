package service

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func teamVisualPixelSourceError(err error) error {
	var protocol *dto.TeamProtocolError
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.As(err, &protocol) {
		return teamVisualPixelError("source_unavailable")
	}
	return err
}

func teamVisualPixelScopeFor(run model.TeamRun, task model.TeamTask) teamVisualPixelScope {
	return teamVisualPixelScope{OwnerKey: run.OwnerKey, TeamID: strconv.FormatInt(int64(run.TeamID), 10), ProjectID: run.ProjectID, RunID: run.ID, TaskID: task.ID, PlanVersion: task.PlanVersion, WorkerEpoch: task.WorkerEpoch,
		BindingID: run.BindingID, SessionID: run.SessionID, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, InputSnapshotID: run.InputSnapshotID, RoleKey: task.RoleKey}
}

// Read original immutable inputs, never upgrade a historical execution bundle.
func readTeamVisualPixelSource(tx *gorm.DB, run model.TeamRun, id string) (*model.TeamTask, *model.TeamRoleSubmission, *TeamRoleBundle, error) {
	var task model.TeamTask
	var submission model.TeamRoleSubmission
	var row model.TeamRoleBundleRecord
	for _, q := range []struct {
		dest  any
		where string
		args  []any
	}{
		{&task, "id = ? AND run_id = ?", []any{id, run.ID}},
		{&submission, "task_id = ? AND run_id = ?", []any{id, run.ID}},
		{&row, "task_id = ? AND run_id = ?", []any{id, run.ID}},
	} {
		if err := tx.Where(q.where, q.args...).First(q.dest).Error; err != nil {
			return nil, nil, nil, teamVisualPixelSourceError(err)
		}
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, nil, nil, teamVisualPixelSourceError(err)
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != submission.ResultDigest || digest != task.ResultDigest || submission.BundleID != row.ID || row.RunVersion != task.PlanVersion || row.WorkerEpoch != task.WorkerEpoch || bundle.ProjectID != run.ProjectID || bundle.WorkspaceEpoch != run.WorkspaceEpoch {
		return nil, nil, nil, teamVisualPixelError("source_unavailable")
	}
	var receipt model.TeamContextReceipt
	if err = tx.Where("id = ? AND owner_key = ?", row.InputSnapshotID, run.OwnerKey).First(&receipt).Error; err != nil {
		return nil, nil, nil, teamVisualPixelSourceError(err)
	}
	var envelope dto.TeamContextEnvelope
	if verifyTeamContextMirror(receipt) != nil || common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || receipt.ProjectID != run.ProjectID || receipt.TeamID != run.TeamID || receipt.BindingID != run.BindingID || receipt.WorkspaceEpoch != run.WorkspaceEpoch || envelope.WorkspaceID != run.WorkspaceID || receipt.Digest != bundle.InputDigest {
		return nil, nil, nil, teamVisualPixelError("source_unavailable")
	}
	return &task, &submission, bundle, nil
}

func teamVisualPixelOriginalSpec(tx *gorm.DB, run model.TeamRun, source model.TeamTask, bundle TeamRoleBundle, binding dto.TeamPlannedInputBinding) (*teamVisualPixelSpecFile, error) {
	if binding.Key != teamVisualPixelSpecKey || !strings.HasPrefix(binding.Ref, "file:") {
		return nil, teamVisualPixelError("spec_invalid")
	}
	var plan dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(source.Specification), &plan) != nil {
		return nil, teamVisualPixelError("source_unavailable")
	}
	bound := 0
	for _, original := range plan.InputBindings {
		if original == binding {
			bound++
		}
	}
	if bound != 1 || !teamStringContains(plan.InputRefs, binding.Ref) {
		return nil, teamVisualPixelError("spec_missing")
	}
	var input *TeamRoleInput
	for i := range bundle.Inputs {
		if bundle.Inputs[i].Key == binding.Key && bundle.Inputs[i].Source == binding.Ref {
			if input != nil {
				return nil, teamVisualPixelError("binding_invalid")
			}
			input = &bundle.Inputs[i]
		}
	}
	if input == nil || input.State != "loaded" || input.Digest != TeamBytesDigest([]byte(input.Body)) {
		return nil, teamVisualPixelError("spec_missing")
	}
	var receipt model.TeamContextReceipt
	if err := tx.Where("id = ? AND owner_key = ?", bundle.InputSnapshotID, run.OwnerKey).First(&receipt).Error; err != nil {
		return nil, teamVisualPixelSourceError(err)
	}
	var envelope dto.TeamContextEnvelope
	if common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil {
		return nil, teamVisualPixelError("source_unavailable")
	}
	path := strings.TrimPrefix(binding.Ref, "file:")
	count := 0
	for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
		if file.Path != path {
			continue
		}
		count++
		if file.State != "loaded" || file.Digest != input.Digest || file.Body != input.Body {
			return nil, teamVisualPixelError("spec_missing")
		}
	}
	if count != 1 {
		return nil, teamVisualPixelError("spec_missing")
	}
	spec, err := parseTeamVisualPixelSpec([]byte(input.Body))
	if err != nil {
		return nil, err
	}
	if spec.Actual.SourceTaskKey != source.TaskKey {
		return nil, teamVisualPixelError("source_unavailable")
	}
	return &teamVisualPixelSpecFile{Path: path, SHA256: input.Digest, Body: input.Body}, nil
}

func readTeamVisualPixelReference(tx *gorm.DB, run model.TeamRun, spec teamVisualPixelSpec) (*teamVisualPixelReference, error) {
	owner := TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}
	reader := TeamVisualDesignCandidateService{DB: tx}
	candidate, err := reader.Read(tx.Statement.Context, owner, spec.Reference.SourceRunID, spec.Reference.CandidateID)
	if err != nil {
		return nil, teamVisualPixelSourceError(err)
	}
	sources, err := reader.ReadSources(tx.Statement.Context, owner, spec.Reference.SourceRunID, spec.Reference.CandidateID)
	if err != nil {
		return nil, teamVisualPixelSourceError(err)
	}
	if sources.Scope.ProjectID != run.ProjectID || sources.Scope.TeamID != strconv.FormatInt(int64(run.TeamID), 10) || sources.Scope.WorkspaceID != run.WorkspaceID || sources.Scope.WorkspaceEpoch != run.WorkspaceEpoch {
		return nil, teamVisualPixelError("source_unavailable")
	}
	var manifest dto.TeamVisualDesignManifest
	if common.Unmarshal([]byte(candidate.ManifestRaw), &manifest) != nil {
		return nil, teamVisualPixelError("source_unavailable")
	}
	var state *dto.TeamVisualDesignState
	for i := range manifest.States {
		if manifest.States[i].StateID == spec.Reference.StateID {
			if state != nil {
				return nil, teamVisualPixelError("source_unavailable")
			}
			state = &manifest.States[i]
		}
	}
	if state == nil {
		return nil, teamVisualPixelError("source_unavailable")
	}
	var image *dto.TeamVisualDesignSource
	for i := range sources.Images {
		if sources.Images[i].ImageID == state.ReferenceImageID {
			if image != nil {
				return nil, teamVisualPixelError("source_unavailable")
			}
			image = &sources.Images[i]
		}
	}
	if image == nil {
		return nil, teamVisualPixelError("source_unavailable")
	}
	environmentRaw, err := common.Marshal(state.Environment)
	if err != nil {
		return nil, err
	}
	environmentDigest, err := TeamJSONDigest(environmentRaw)
	if err != nil {
		return nil, err
	}
	sourceRaw, err := common.Marshal(image)
	if err != nil {
		return nil, err
	}
	sourceDigest, err := TeamJSONDigest(sourceRaw)
	if err != nil {
		return nil, err
	}
	return &teamVisualPixelReference{SourceRunID: candidate.RunID, CandidateID: candidate.CandidateID, BaselineID: candidate.BaselineID, Revision: candidate.Revision,
		ManifestRawSHA256: candidate.RawSHA256, ManifestDigest: candidate.Digest, StateID: state.StateID, ReferenceImageID: image.ImageID, EnvironmentDigest: environmentDigest, DataFixtureSHA256: state.DataFixture.SHA256,
		SourceDigest: sourceDigest, ArtifactRef: image.ArtifactRef, Path: image.Path, SHA256: image.SHA256, SizeBytes: image.SizeBytes, MimeType: image.MimeType, Width: image.ExpectedWidthPX, Height: image.ExpectedHeightPX}, nil
}

func readTeamVisualPixelActual(tx *gorm.DB, run model.TeamRun, source model.TeamTask, submission model.TeamRoleSubmission, bundle TeamRoleBundle, spec teamVisualPixelSpec, access string) (*teamVisualPixelActual, error) {
	facts, err := teamRoleFacts(tx, source, bundle)
	if err != nil {
		return nil, teamVisualPixelSourceError(err)
	}
	target := TeamRoleReviewTarget{TaskID: source.ID, RoleKey: source.RoleKey, SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Result: []byte(submission.ResultJSON), AcceptanceIDs: bundle.AcceptanceIDs, Evidence: facts}
	artifact, err := imageVerificationTargetArtifact(tx, run, source, target, teamImageVerificationAsset{AssetID: "actual", Path: spec.Actual.Path})
	if err != nil {
		return nil, teamVisualPixelSourceError(err)
	}
	var size int64
	var mime string
	if strings.HasPrefix(artifact.EvidenceRef, "image-artifact:") {
		var image model.TeamImageArtifact
		if err = tx.Where("id = ? AND run_id = ? AND task_id = ? AND owner_key = ?", strings.TrimPrefix(artifact.EvidenceRef, "image-artifact:"), run.ID, source.ID, run.OwnerKey).First(&image).Error; err != nil {
			return nil, teamVisualPixelSourceError(err)
		}
		size, mime = image.LocalSize, image.LocalMimeType
	} else {
		parts := strings.SplitN(artifact.EvidenceRef, ":", 3)
		if len(parts) != 3 || parts[0] != "artifact" {
			return nil, teamVisualPixelError("source_unavailable")
		}
		var op model.TeamToolOperation
		if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", parts[1], run.ID, source.ID).First(&op).Error; err != nil {
			return nil, teamVisualPixelSourceError(err)
		}
		if op.ToolName == teamVisualCompositionTool {
			image, e := teamVisualCompositionArtifactOperation(tx, run, source, TeamRoleEvidenceFact{Ref: artifact.EvidenceRef, Digest: artifact.SHA256})
			if e != nil {
				return nil, e
			}
			size, mime = image.Composition.PNGSize, "image/png"
		} else if op.ToolName == teamRuntimePageCaptureTool {
			capture, e := teamRuntimePageCaptureArtifactOperation(tx, run, source, TeamRoleEvidenceFact{Ref: artifact.EvidenceRef, Digest: artifact.SHA256})
			if e != nil {
				return nil, e
			}
			size, mime = capture.Screenshot.SizeBytes, "image/png"
		} else {
			raw, err := validateTeamImageOperationResult(op, []byte(op.ResultJSON), op.State)
			if err != nil {
				return nil, teamVisualPixelSourceError(err)
			}
			var image teamImageOperationFacts
			if common.Unmarshal(raw, &image) != nil || image.Output == nil {
				return nil, teamVisualPixelError("source_unavailable")
			}
			size, mime = image.Output.SizeBytes, image.Output.MimeType
		}
	}
	return &teamVisualPixelActual{TaskID: source.ID, TaskKey: source.TaskKey, RoleKey: source.RoleKey, PlanVersion: source.PlanVersion, WorkerEpoch: source.WorkerEpoch, InputSnapshotID: bundle.InputSnapshotID,
		SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, AcceptanceOwner: source.AcceptanceOwner, Access: access, ArtifactRef: artifact.EvidenceRef, Path: artifact.Path, SHA256: artifact.SHA256, SizeBytes: size, MimeType: mime}, nil
}

func teamVisualPixelReviewTargetFor(source model.TeamTask, submission model.TeamRoleSubmission, bundle TeamRoleBundle) *teamVisualPixelReviewTarget {
	return &teamVisualPixelReviewTarget{TaskID: source.ID, RoleKey: source.RoleKey, SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, SourceBundleDigest: bundle.Digest}
}

func (s TeamRunService) teamVisualPixelGap(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, kind string, sources ...string) error {
	key, responsible := "visual_pixel_source", model.TeamRoleLeadArt
	switch kind {
	case "capability_missing":
		key, responsible = "visual_pixel_capability", model.TeamRoleAssistant
	case "tool_not_assigned":
		key, responsible = "visual_pixel_tool_assignment", model.TeamRoleAssistant
	case "spec_missing", "spec_invalid":
		key = "visual_pixel_spec"
	}
	if len(sources) > 0 {
		key += ":" + TeamBytesDigest([]byte(strings.Join(sources, "\x00")))[:24]
	}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), run.ID)
		if err != nil {
			return err
		}
		if current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch || current.InputSnapshotID != run.InputSnapshotID {
			return teamVisualPixelError("source_unavailable")
		}
		return registerTeamGap(tx, *current, task, TeamRegisteredGap{GapKey: key, Kind: "input_missing", MissingItem: "frozen original pixel comparison inputs or fixed tool capability", Impact: "the assigned comparison remains unverified", ResolutionOwner: responsible, Coordinator: model.TeamRoleAssistant, NextAction: "coordinate the actual source, supported client and accepted tool assignment", ResumeCondition: "original inputs and the explicit read-only tool are available"}, time.Now().Unix())
	})
	if err != nil {
		return err
	}
	return teamVisualPixelError(kind)
}

// Direct sources are inspected from the accepted dependency graph. A current
// reviewer file with the same name never replaces an original source spec.
func (s TeamRunService) prepareTeamVisualPixelInputs(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, reviews []TeamRoleReviewTarget) ([]TeamRoleInput, error) {
	assigned := teamStringContains(plan.AllowedTools, teamVisualPixelTool)
	if task.RoleKey != model.TeamRoleLeadArt && task.RoleKey != model.TeamRoleRegressionTesting {
		if assigned {
			return nil, teamVisualPixelError("source_unavailable")
		}
		return nil, nil
	}
	var deps []model.TeamTaskDependency
	if err := s.DB.WithContext(ctx).Where("run_id = ? AND task_id = ?", run.ID, task.ID).Order("depends_on_id").Find(&deps).Error; err != nil {
		return nil, err
	}
	bindings := []teamVisualPixelBinding{}
	intent := assigned
	for _, dep := range deps {
		var source model.TeamTask
		if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", dep.DependsOnID, run.ID).First(&source).Error; err != nil {
			return nil, err
		}
		var sourcePlan dto.TeamPlannedTask
		if common.Unmarshal([]byte(source.Specification), &sourcePlan) != nil {
			if assigned {
				return nil, s.teamVisualPixelGap(ctx, owner, run, task, "source_unavailable", source.ID)
			}
			continue
		}
		hasSpec := false
		for _, input := range sourcePlan.InputBindings {
			hasSpec = hasSpec || input.Key == teamVisualPixelSpecKey
		}
		replay := task.RoleKey == model.TeamRoleRegressionTesting && source.RoleKey == model.TeamRoleLeadArt && teamStringContains(sourcePlan.AllowedTools, teamVisualPixelTool)
		if !hasSpec && !replay {
			continue
		}
		if common.DecodeJsonStrict([]byte(source.Specification), &sourcePlan) != nil {
			return nil, s.teamVisualPixelGap(ctx, owner, run, task, "source_unavailable", source.ID)
		}
		intent = true
		if err := validateTeamVisualPixelTeam(s.DB.WithContext(ctx), run); err != nil {
			return nil, err
		}
		if !hasTeamVisualPixelCapability(envelope.ToolsCapabilities) {
			return nil, s.teamVisualPixelGap(ctx, owner, run, task, "capability_missing", source.ID)
		}
		if !assigned {
			return nil, s.teamVisualPixelGap(ctx, owner, run, task, "tool_not_assigned", source.ID)
		}
		loaded, submission, sourceBundle, err := readTeamVisualPixelSource(s.DB.WithContext(ctx), run, source.ID)
		if err != nil {
			return nil, s.teamVisualPixelPrepareError(ctx, owner, run, task, err, source.ID)
		}
		source = *loaded
		access := "accepted_dependency"
		var target *teamVisualPixelReviewTarget
		if task.RoleKey == model.TeamRoleRegressionTesting {
			matched := false
			for _, review := range reviews {
				if review.TaskID == source.ID && review.SubmissionID == submission.ID && review.ResultDigest == submission.ResultDigest {
					matched = true
				}
			}
			if !matched || source.State != "handed_off" || submission.State != "locally_committed" || source.AcceptanceOwner != task.RoleKey {
				return nil, s.teamVisualPixelGap(ctx, owner, run, task, "source_unavailable", source.ID)
			}
			access = "assigned_review"
			target = teamVisualPixelReviewTargetFor(source, *submission, *sourceBundle)
		} else if source.State != "succeeded" || submission.State != "accepted" || source.PlanVersion != run.Version || source.WorkerEpoch != run.WorkerEpoch {
			return nil, s.teamVisualPixelGap(ctx, owner, run, task, "source_unavailable", source.ID)
		}
		if source.ID == task.ID || source.RoleKey == task.RoleKey {
			return nil, s.teamVisualPixelGap(ctx, owner, run, task, "source_unavailable", source.ID)
		}
		if replay {
			b, err := s.replayTeamVisualPixelBinding(ctx, run, task, source, *submission, *sourceBundle)
			if err != nil {
				return nil, s.teamVisualPixelPrepareError(ctx, owner, run, task, err, source.ID)
			}
			bindings = append(bindings, *b)
			continue
		}
		for _, input := range sourcePlan.InputBindings {
			if input.Key != teamVisualPixelSpecKey {
				continue
			}
			file, err := teamVisualPixelOriginalSpec(s.DB.WithContext(ctx), run, source, *sourceBundle, input)
			if err != nil {
				return nil, s.teamVisualPixelPrepareError(ctx, owner, run, task, err, source.ID)
			}
			spec, err := parseTeamVisualPixelSpec([]byte(file.Body))
			if err != nil {
				return nil, s.teamVisualPixelPrepareError(ctx, owner, run, task, err, source.ID)
			}
			reference, err := readTeamVisualPixelReference(s.DB.WithContext(ctx), run, *spec)
			if err != nil {
				return nil, s.teamVisualPixelPrepareError(ctx, owner, run, task, err, source.ID)
			}
			actual, err := readTeamVisualPixelActual(s.DB.WithContext(ctx), run, source, *submission, *sourceBundle, *spec, access)
			if err != nil {
				return nil, s.teamVisualPixelPrepareError(ctx, owner, run, task, err, source.ID)
			}
			b := teamVisualPixelBinding{Schema: "team-visual-pixel-binding/v1", Authority: "delegated_plan", Mode: "review", Scope: teamVisualPixelScopeFor(run, task),
				SpecOrigin: teamVisualPixelSpecOrigin{InputKey: input.Key, InputRef: input.Ref, ContextReceiptID: sourceBundle.InputSnapshotID, SourceBundleDigest: sourceBundle.Digest}, Spec: *file, Reference: *reference, Actual: *actual, DecoderProfile: teamVisualPixelProfile, ReviewTarget: target, AcceptanceRules: []teamVisualPixelAcceptanceRule{}}
			if target != nil {
				b.AcceptanceRules, err = teamVisualPixelAcceptanceRules(source, *sourceBundle, *file)
				if err != nil {
					return nil, s.teamVisualPixelPrepareError(ctx, owner, run, task, err, source.ID)
				}
			}
			bindings = append(bindings, b)
		}
	}
	if !intent {
		return nil, nil
	}
	if err := validateTeamVisualPixelTeam(s.DB.WithContext(ctx), run); err != nil {
		return nil, err
	}
	if !hasTeamVisualPixelCapability(envelope.ToolsCapabilities) {
		return nil, s.teamVisualPixelGap(ctx, owner, run, task, "capability_missing")
	}
	if len(bindings) == 0 {
		return nil, s.teamVisualPixelGap(ctx, owner, run, task, "spec_missing")
	}
	inputs := []TeamRoleInput{}
	seen := map[string]string{}
	for _, binding := range bindings {
		raw, err := canonicalTeamVisualPixelBinding(binding)
		if err != nil {
			return nil, err
		}
		if _, err = parseTeamVisualPixelBinding(raw); err != nil {
			return nil, s.teamVisualPixelPrepareError(ctx, owner, run, task, err)
		}
		digest := TeamBytesDigest(raw)
		if prior, ok := seen[digest]; ok {
			if prior != string(raw) {
				return nil, teamVisualPixelError("binding_invalid")
			}
			continue
		}
		seen[digest] = string(raw)
		inputs = append(inputs, TeamRoleInput{Key: teamVisualPixelInputPrefix + digest, Source: binding.SpecOrigin.InputRef, State: "loaded", Version: digest, Digest: digest, Body: string(raw)})
	}
	if len(inputs) > 8 {
		return nil, teamVisualPixelError("binding_invalid")
	}
	return inputs, nil
}

func (s TeamRunService) teamVisualPixelPrepareError(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, err error, sources ...string) error {
	var protocol *dto.TeamProtocolError
	if errors.As(err, &protocol) {
		for _, kind := range []string{"spec_missing", "spec_invalid", "source_unavailable", "binding_invalid"} {
			if protocol.Code == "team_visual_pixel_"+kind {
				return s.teamVisualPixelGap(ctx, owner, run, task, kind, sources...)
			}
		}
	}
	return err
}

// The server selects a single cited lead-art operation; callers cannot choose
// another operation, invent its verdict or introduce a recursive replay chain.
func (s TeamRunService) replayTeamVisualPixelBinding(ctx context.Context, run model.TeamRun, task, source model.TeamTask, submission model.TeamRoleSubmission, sourceBundle TeamRoleBundle) (*teamVisualPixelBinding, error) {
	var result dto.TeamRoleResult
	if common.Unmarshal([]byte(submission.ResultJSON), &result) != nil {
		return nil, teamVisualPixelError("source_unavailable")
	}
	var selected *teamVisualPixelBinding
	for _, citation := range result.Evidence {
		if citation.Source != "tool_journal" || !strings.HasPrefix(citation.ActualResultRef, "operation:") {
			continue
		}
		var op model.TeamToolOperation
		err := s.DB.WithContext(ctx).Where("id = ? AND task_id = ? AND run_id = ?", strings.TrimPrefix(citation.ActualResultRef, "operation:"), source.ID, run.ID).First(&op).Error
		if err != nil {
			return nil, teamVisualPixelSourceError(err)
		}
		if op.ToolName != teamVisualPixelTool {
			continue
		}
		if selected != nil || op.State != "completed" || citation.Version != op.ResultDigest {
			return nil, teamVisualPixelError("source_unavailable")
		}
		input, b, err := readTeamVisualPixelOperationBinding(s.DB.WithContext(ctx), op, false)
		if err != nil {
			return nil, err
		}
		if b.Scope.TaskID != source.ID || b.Scope.RoleKey != model.TeamRoleLeadArt || b.ReplayOrigin != nil || b.ReviewTarget != nil || b.Actual.Access != "accepted_dependency" {
			return nil, teamVisualPixelError("source_unavailable")
		}
		facts, err := parseTeamVisualPixelResult([]byte(op.ResultJSON), *b, input.Digest)
		if err != nil || facts.Status != "equal" && facts.Status != "different" {
			return nil, teamVisualPixelError("source_unavailable")
		}
		matched := 0
		for _, original := range sourceBundle.Inputs {
			if original.Key == teamVisualPixelSpecKey && original.Source == b.SpecOrigin.InputRef && original.State == "loaded" && original.Body == b.Spec.Body && original.Digest == b.Spec.SHA256 {
				matched++
			}
		}
		if matched != 1 {
			return nil, teamVisualPixelError("spec_missing")
		}
		copy := *b
		copy.Scope = teamVisualPixelScopeFor(run, task)
		copy.Actual.Access = "assigned_review"
		copy.ReviewTarget = teamVisualPixelReviewTargetFor(source, submission, sourceBundle)
		copy.ReplayOrigin = &teamVisualPixelReplayOrigin{OperationID: op.ID, BindingDigest: input.Digest, ResultDigest: op.ResultDigest}
		copy.AcceptanceRules, err = teamVisualPixelAcceptanceRules(source, sourceBundle, copy.Spec)
		if err != nil {
			return nil, err
		}
		selected = &copy
	}
	if selected == nil {
		return nil, teamVisualPixelError("source_unavailable")
	}
	return selected, nil
}

func sameTeamVisualPixelValue(a, b any) bool { return reflect.DeepEqual(a, b) }

func validateTeamVisualPixelTeam(tx *gorm.DB, run model.TeamRun) error {
	var snapshot model.TeamExecutionSnapshot
	if err := tx.Where("id = ? AND user_id = ? AND team_id = ?", run.ConfigSnapshotID, run.UserID, run.TeamID).First(&snapshot).Error; err != nil {
		return teamVisualPixelSourceError(err)
	}
	var config model.TeamExecutionConfig
	if TeamBytesDigest([]byte(snapshot.ConfigJSON)) != run.ConfigSnapshotDigest || common.Unmarshal([]byte(snapshot.ConfigJSON), &config) != nil || config.TemplateKey != model.TeamTemplateHeavy {
		return teamVisualPixelError("source_unavailable")
	}
	for _, role := range config.Roles {
		if role.RoleKey == model.TeamRoleLeadArt {
			return nil
		}
	}
	return teamVisualPixelError("source_unavailable")
}
