package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamRuntimePageCapturePlannerInstruction = `Only an explicitly advertised runtime_page_capture capability with visual_operation_begin permits capture_runtime_page in a heavy team, for lead_art or regression_testing. Bind runtime_capture_spec, candidate_manifest and candidate_assets to the exact original delivered source, as for static collection. Every text resource, including optional ones, needs an actual fixed write_file/create_file operation with frozen original content and an ACKed/accepted source deliverable. PNG image resources may use completed crop_image/resize_image deliverables owned by that source, or an accepted direct dependency explicitly present in its frozen inputs; exact path, digest, MIME, size and original authority are verified internally. Do not repeat image processing or rewrite binary PNG as text to obtain provenance. A manifest or collected/build_status=not_proven is not build provenance. Directly delivered resources can be observed without claiming compilation; other compiled or binary resources without supported original provenance remain owned candidate_build_provenance_missing work. Bind the original approved A in visual_design_refs and both exact output paths in write_paths. Use only the server binding_digest; never supply a URL, script, environment or browser path. Capture produces PNG and evidence facts, never acceptance_ids, a pass, compilation proof or functional acceptance. Keep independent comparison, layout/readability/function and unsupported source obligations explicit.`

// Only the coding producer on an explicitly capture-capable heavy client
// retains ordinary fixed-write content. Old clients keep their original
// journal shape; this never creates document-registry authority for coding.
func teamRuntimePageCaptureSourceWriteCapability(tx *gorm.DB, task model.TeamTask) (bool, error) {
	if task.RoleKey != model.TeamRoleMainProgram {
		return false, nil
	}
	var run model.TeamRun
	var row model.TeamRoleBundleRecord
	if err := tx.Where("id = ?", task.RunID).First(&run).Error; err != nil {
		return false, err
	}
	if err := tx.Where("task_id = ? AND run_id = ?", task.ID, task.RunID).First(&row).Error; err != nil {
		return false, err
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return false, err
	}
	envelope, err := teamVisualExecutionEnvelope(tx, run, bundle.InputSnapshotID)
	if err != nil {
		return false, err
	}
	if !hasTeamRuntimePageCaptureCapability(envelope.ToolsCapabilities) {
		return false, nil
	}
	var snapshot model.TeamExecutionSnapshot
	if err = tx.Where("id = ? AND user_id = ? AND team_id = ?", run.ConfigSnapshotID, run.UserID, run.TeamID).First(&snapshot).Error; err != nil {
		return false, err
	}
	var config model.TeamExecutionConfig
	if TeamBytesDigest([]byte(snapshot.ConfigJSON)) != run.ConfigSnapshotDigest || common.Unmarshal([]byte(snapshot.ConfigJSON), &config) != nil {
		return false, teamVisualPixelError("source_unavailable")
	}
	// Client tools are advertised independently of the chosen team template.
	// A small/medium team's ordinary writer must retain its original contract.
	if config.TemplateKey != model.TeamTemplateHeavy {
		return false, nil
	}
	if err = validateTeamVisualPixelTeam(tx, run); err != nil {
		return false, err
	}
	return true, nil
}

// A directly authored candidate needs no compiler, but every served byte still
// needs authenticated production provenance. This verifies the original fixed
// writes and source submission; collection alone cannot satisfy this boundary.
// Compiled/binary artifacts require a separate supported producer and remain a
// precise gap until that producer's evidence can be verified.
func validateTeamRuntimePageCaptureResources(tx *gorm.DB, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, reviews []TeamRoleReviewTarget, b teamRuntimeCandidateBinding, admission bool) error {
	invalid := teamRuntimePageCaptureError("candidate_build_provenance_missing")
	manifest, err := parseTeamRuntimeCaptureManifest([]byte(b.Manifest.Body))
	if err != nil {
		return err
	}
	var submission model.TeamRoleSubmission
	if err = tx.Where("id = ? AND task_id = ?", b.Source.SubmissionID, b.Source.TaskID).First(&submission).Error; err != nil {
		return err
	}
	var report dto.TeamRoleResult
	if common.DecodeJsonStrict([]byte(submission.ResultJSON), &report) != nil {
		return invalid
	}
	for _, resource := range manifest.Resources {
		if resource.Kind == "image" {
			if err = validateTeamRuntimePageCaptureImageSource(tx, run, task, plan, reviews, b, report, resource, admission); err != nil {
				return err
			}
			continue
		}
		var content *string
		for _, delivery := range report.Deliverables {
			parts := strings.SplitN(delivery.ArtifactRef, ":", 3)
			if len(parts) != 3 || parts[0] != "artifact" || parts[2] != resource.Path {
				continue
			}
			if content != nil || delivery.Digest != resource.SHA256 {
				return invalid
			}
			var op model.TeamToolOperation
			if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", parts[1], run.ID, b.Source.TaskID).First(&op).Error; err != nil {
				return err
			}
			var request teamContextOutputWrite
			if op.RequestJSON == nil || !isTeamContextOutputTool(op.ToolName) || common.DecodeJsonStrict([]byte(*op.RequestJSON), &request) != nil || request.Content == nil || request.Path != resource.Path || int64(len(*request.Content)) != resource.SizeBytes || TeamBytesDigest([]byte(*request.Content)) != resource.SHA256 {
				return invalid
			}
			content = request.Content
		}
		if content == nil {
			return invalid
		}
		proof, e := readTeamRuntimeCandidateSource(tx, run, task, plan, reviews, dto.TeamPlannedInputBinding{Key: b.Source.InputKey, Ref: b.Source.InputRef}, b.Source.TaskKey, teamVisualPixelSpecFile{Path: resource.Path, SHA256: resource.SHA256, Body: *content}, admission)
		if e != nil {
			return e
		}
		if proof.TaskID != b.Source.TaskID || proof.SubmissionID != b.Source.SubmissionID || proof.ResultDigest != b.Source.ResultDigest || proof.SourceBundleDigest != b.Source.SourceBundleDigest {
			return invalid
		}
	}
	return nil
}

func buildTeamRuntimePageCaptureInputs(tx *gorm.DB, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, reviews []TeamRoleReviewTarget, admission bool) ([]TeamRoleInput, error) {
	candidate, err := buildTeamRuntimeCandidateSourceBinding(tx, run, task, plan, envelope, reviews, admission, teamRuntimePageCaptureTool)
	if err != nil {
		return nil, err
	}
	if err = validateTeamRuntimePageCaptureResources(tx, run, task, plan, reviews, *candidate, admission); err != nil {
		return nil, err
	}
	b, err := buildTeamRuntimePageCaptureBinding(*candidate)
	if err != nil {
		return nil, err
	}
	spec, err := parseTeamRuntimeCaptureSpec([]byte(b.Spec.Body))
	if err != nil {
		return nil, err
	}
	bound := false
	for _, ref := range plan.VisualDesignRefs {
		bound = bound || ref.SourceRunID == spec.Reference.SourceRunID && ref.CandidateID == spec.Reference.CandidateID && teamStringContains(ref.StateIDs, spec.Reference.StateID)
	}
	if !bound || !teamContextOutputWriteAllowed(spec.Output.PNGPath, plan.WritePaths) || !teamContextOutputWriteAllowed(spec.Output.EvidencePath, plan.WritePaths) {
		return nil, teamRuntimePageCaptureError("visual_authority_missing")
	}
	pixelSpec := teamVisualPixelSpec{}
	pixelSpec.Reference.SourceRunID, pixelSpec.Reference.CandidateID, pixelSpec.Reference.StateID = spec.Reference.SourceRunID, spec.Reference.CandidateID, spec.Reference.StateID
	reference, err := readTeamVisualPixelReference(tx, run, pixelSpec)
	if err != nil {
		return nil, err
	}
	if reference.Width != spec.Viewport.WidthCSS*spec.Viewport.DPR || reference.Height != spec.Viewport.HeightCSS*spec.Viewport.DPR {
		return nil, teamRuntimePageCaptureError("viewport_mismatch")
	}
	candidateRaw, err := teamRuntimeCandidateCanonical(candidate)
	if err != nil {
		return nil, err
	}
	raw, err := teamRuntimePageCaptureBindingCanonical(*b)
	if err != nil {
		return nil, err
	}
	digest := TeamBytesDigest(raw)
	return []TeamRoleInput{
		{Key: teamRuntimeCandidateInputPrefix + b.CandidateBindingSHA256, Source: candidate.SpecOrigin.InputRef, State: "loaded", Version: b.CandidateBindingSHA256, Digest: b.CandidateBindingSHA256, Body: string(candidateRaw)},
		{Key: teamRuntimePageCaptureInputPrefix + digest, Source: candidate.SpecOrigin.InputRef, State: "loaded", Version: digest, Digest: digest, Body: string(raw)},
	}, nil
}

func (s TeamRunService) prepareTeamRuntimePageCaptureInputs(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, reviews []TeamRoleReviewTarget) ([]TeamRoleInput, error) {
	if !teamStringContains(plan.AllowedTools, teamRuntimePageCaptureTool) {
		return nil, nil
	}
	inputs, err := buildTeamRuntimePageCaptureInputs(s.DB.WithContext(ctx), run, task, plan, envelope, reviews, true)
	if err == nil {
		return inputs, nil
	}
	var protocol *dto.TeamProtocolError
	if !errors.As(err, &protocol) && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	gapErr := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, e := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), run.ID)
		if e != nil {
			return e
		}
		if current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch || current.InputSnapshotID != run.InputSnapshotID {
			return teamRuntimePageCaptureError("source_unavailable")
		}
		return registerTeamGap(tx, *current, task, TeamRegisteredGap{GapKey: "runtime_page_capture:" + task.ID, Kind: "input_missing", MissingItem: "authenticated original resource producers, capture capability, approved reference and exact output scope", Impact: "runtime capture cannot execute; static collection remains build_status=not_proven", ResolutionOwner: model.TeamRoleMainProgram, Coordinator: model.TeamRoleAssistant, NextAction: "supply original fixed-write resource delivery and independent source intake; lead_art supplies exact approved state/spec and installed client supplies verified browser capability", ResumeCondition: "all original resource bytes/producers, capture inputs and protected output authority verify without treating collection as build proof"}, time.Now().Unix())
	})
	if gapErr != nil {
		return nil, gapErr
	}
	return nil, err
}
