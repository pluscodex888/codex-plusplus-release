package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamRuntimeCandidatePlannerInstruction = `The fixed collect_runtime_candidate tool observes a static delivery; it never builds or captures a page. Assign only lead_art or regression_testing with exact runtime_capture_spec and candidate_manifest file inputs plus candidate_assets bound to the uniquely authorized original delivery (task:/accepted:/assigned continuation:). The manifest must be an actual fixed write_file/create_file artifact cited by that delivery and its raw body must be loaded in the current authenticated context. Preserve required=false resources too. Use only the server binding_digest. Missing evidence is assistant/lead_art owned work; never guess a latest path, ask the user to edit protocol data, or turn collected/build_status=not_proven into build, visual or functional acceptance. Keep independent review, build provenance and browser work pending.`

func buildTeamRuntimeCandidateBinding(tx *gorm.DB, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, reviews []TeamRoleReviewTarget, admission bool) (*teamRuntimeCandidateBinding, error) {
	return buildTeamRuntimeCandidateSourceBinding(tx, run, task, plan, envelope, reviews, admission, teamRuntimeCandidateTool)
}

func buildTeamRuntimeCandidateSourceBinding(tx *gorm.DB, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, reviews []TeamRoleReviewTarget, admission bool, tool string) (*teamRuntimeCandidateBinding, error) {
	if !teamStringContains(plan.AllowedTools, tool) || task.RoleKey != model.TeamRoleLeadArt && task.RoleKey != model.TeamRoleRegressionTesting {
		return nil, teamRuntimeCandidateError("tool_not_assigned")
	}
	if err := validateTeamVisualPixelTeam(tx, run); err != nil {
		return nil, err
	}
	if tool == teamRuntimeCandidateTool && !hasTeamRuntimeCandidateCapability(envelope.ToolsCapabilities) || tool == teamRuntimePageCaptureTool && !hasTeamRuntimePageCaptureCapability(envelope.ToolsCapabilities) {
		return nil, teamRuntimeCandidateError("capability_missing")
	}
	selected := map[string]dto.TeamPlannedInputBinding{}
	for _, input := range plan.InputBindings {
		if teamRuntimeCandidateBindingReserved(input.Key) {
			return nil, teamRuntimeCandidateError("binding_invalid")
		}
		if input.Key != teamRuntimeCandidateSpecKey && input.Key != teamRuntimeCandidateManifestKey && input.Key != teamRuntimeCandidateSourceKey {
			continue
		}
		if _, exists := selected[input.Key]; exists || !teamStringContains(plan.InputRefs, input.Ref) {
			return nil, teamRuntimeCandidateError("input_missing")
		}
		selected[input.Key] = input
	}
	if len(selected) != 3 {
		return nil, teamRuntimeCandidateError("input_missing")
	}
	files := map[string]teamVisualPixelSpecFile{}
	for _, key := range []string{teamRuntimeCandidateSpecKey, teamRuntimeCandidateManifestKey} {
		ref := selected[key].Ref
		if !strings.HasPrefix(ref, "file:") || !teamVisualPixelPath(strings.TrimPrefix(ref, "file:")) {
			return nil, teamRuntimeCandidateError("input_missing")
		}
		var found *dto.TeamContextFile
		for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
			if !strings.EqualFold(file.Path, strings.TrimPrefix(ref, "file:")) {
				continue
			}
			if found != nil || file.Path != strings.TrimPrefix(ref, "file:") || file.State != "loaded" || file.Digest != TeamBytesDigest([]byte(file.Body)) {
				return nil, teamRuntimeCandidateError("input_missing")
			}
			copy := file
			found = &copy
		}
		if found == nil {
			return nil, teamRuntimeCandidateError("input_missing")
		}
		files[key] = teamVisualPixelSpecFile{Path: found.Path, SHA256: found.Digest, Body: found.Body}
	}
	pair, err := parseTeamRuntimeCaptureDocumentPair([]byte(files[teamRuntimeCandidateSpecKey].Body), []byte(files[teamRuntimeCandidateManifestKey].Body))
	if err != nil {
		return nil, err
	}
	spec, manifest := pair.Spec, pair.Manifest
	source, err := readTeamRuntimeCandidateSource(tx, run, task, plan, reviews, selected[teamRuntimeCandidateSourceKey], spec.Candidate.SourceTaskKey, files[teamRuntimeCandidateManifestKey], admission)
	if err != nil {
		return nil, err
	}
	var receipt model.TeamContextReceipt
	if err = tx.Where("id = ? AND owner_key = ?", run.InputSnapshotID, run.OwnerKey).First(&receipt).Error; err != nil {
		return nil, err
	}
	resourceDigest, err := teamRuntimeCandidateResourceSetDigest(*manifest)
	if err != nil {
		return nil, err
	}
	b := teamRuntimeCandidateBinding{Schema: "team-runtime-candidate-binding/v1", Authority: "delegated_plan", OriginKind: "static_delivery", Scope: teamVisualPixelScopeFor(run, task), Spec: files[teamRuntimeCandidateSpecKey], Manifest: files[teamRuntimeCandidateManifestKey], Source: *source, ResourceSetDigest: resourceDigest}
	b.SpecOrigin = teamRuntimeCandidateOrigin{InputKey: teamRuntimeCandidateSpecKey, InputRef: selected[teamRuntimeCandidateSpecKey].Ref, ContextReceiptID: run.InputSnapshotID, ContextDigest: receipt.Digest}
	b.ManifestOrigin = teamRuntimeCandidateOrigin{InputKey: teamRuntimeCandidateManifestKey, InputRef: selected[teamRuntimeCandidateManifestKey].Ref, ContextReceiptID: run.InputSnapshotID, ContextDigest: receipt.Digest}
	raw, err := teamRuntimeCandidateCanonical(b)
	if err != nil {
		return nil, err
	}
	return parseTeamRuntimeCandidateBinding(raw)
}

func (s TeamRunService) prepareTeamRuntimeCandidateInputs(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, reviews []TeamRoleReviewTarget) ([]TeamRoleInput, error) {
	if !teamStringContains(plan.AllowedTools, teamRuntimeCandidateTool) || teamStringContains(plan.AllowedTools, teamRuntimePageCaptureTool) {
		return nil, nil
	}
	b, err := buildTeamRuntimeCandidateBinding(s.DB.WithContext(ctx), run, task, plan, envelope, reviews, true)
	if err != nil {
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
				return teamRuntimeCandidateError("source_unavailable")
			}
			return registerTeamGap(tx, *current, task, TeamRegisteredGap{GapKey: "runtime_candidate:" + task.ID, Kind: "input_missing", MissingItem: "authenticated candidate spec, manifest and original fixed-write delivery or installed collection capability", Impact: "static delivery collection cannot proceed; build and browser capture remain unproven", ResolutionOwner: model.TeamRoleLeadArt, Coordinator: model.TeamRoleAssistant, NextAction: "coordinate the exact original delivered manifest and current file bodies, explicit source assignment and a client with fixed collection support", ResumeCondition: "the delegated plan resolves all original source proofs and current document bytes without guessing or rebuilding accepted work"}, time.Now().Unix())
		})
		if gapErr != nil {
			return nil, gapErr
		}
		return nil, err
	}
	raw, err := teamRuntimeCandidateCanonical(b)
	if err != nil {
		return nil, err
	}
	digest := TeamBytesDigest(raw)
	return []TeamRoleInput{{Key: teamRuntimeCandidateInputPrefix + digest, Source: b.SpecOrigin.InputRef, State: "loaded", Version: digest, Digest: digest, Body: string(raw)}}, nil
}
