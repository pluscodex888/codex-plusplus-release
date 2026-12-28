package service

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const teamVisualDesignDraftKind = "visual_design_candidate_draft"

const teamVisualDesignDraftInstruction = `For heavy-team interface work, visual_design_candidate_registration permits an assistant or lead_art draft task to declare a visual_design_candidate_draft context output. Write the complete team-visual-design-candidate-draft/v1 JSON (at most 65536 UTF-8 bytes) through the existing fixed write_file/create_file tool. Its exact fields are schema, baseline_id, revision, requirement_ids, images and states, using the existing visual design image/state contract. Preserve actual image artifacts, dimensions, hashes and all environment/data/layout/layer document references. The draft contains no scope, input_snapshot_id, goal_anchor_digest, user decision, approval or execution grant. The Host derives identity from the authenticated current run and acknowledged context, retaining original draft bytes. Registration follows real write evidence, readback and handoff ACK; it is only a candidate, never display, user approval, pixel equality or acceptance. Missing images/documents stay owned work coordinated by assistant. Keep independent review and remaining work; never ask a user/model to manufacture receipt IDs or edit protected HANDOFF.`

// Output instructions travel inside the existing immutable role contract, so
// the executing model receives the declared path and schema, not just planner
// prose. No bundle field or client protocol version changes are required.
func teamVisualDesignDraftRoleOutputs(spec dto.TeamPlannedTask) []string {
	var outputs []string
	for _, output := range spec.ContextOutputs {
		if output.Kind != teamVisualDesignDraftKind {
			continue
		}
		outputs = append(outputs, "Declared fixed output path="+strconv.Quote(output.Path)+"; kind=visual_design_candidate_draft. "+teamVisualDesignDraftInstruction,
			`Use these exact nested fields: images[] has image_id, artifact_ref, sha256, width_px, height_px; states[] has state_id, page_id, requirement_ids, reference_image_id, environment, data_fixture, data_layout_contract, layer_specification. Every document reference has only ref (file: plus exact project path) and sha256 of its actual UTF-8 body. environment has document, os_build, browser_build, font_set_sha256, viewport_width, viewport_height, dpr, zoom, color_profile (srgb), locale, theme. Use actual image artifact identities and measured dimensions, existing requirement IDs, unique state/image IDs, positive revision, and complete coverage of every requirement and image. Each state's reference_image_id must name its supplied image. Do not invent hashes, images, documents, source receipts or user approval; if a needed input is missing, keep a concrete owned gap and next action instead of claiming a finished candidate. After writing, cite the actual operation and artifact in the original role-result/v1; the draft JSON is a file, not a replacement role result.`)
	}
	return outputs
}

func hasTeamVisualDesignDraftRegistration(raw []byte) bool {
	var caps map[string]json.RawMessage
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &caps) != nil {
		return false
	}
	var tools []string
	if common.Unmarshal(caps["tools"], &tools) != nil || !teamStringContains(tools, "write_file") && !teamStringContains(tools, "create_file") {
		return false
	}
	var registry struct {
		Schema        string `json:"schema"`
		WriteEvidence string `json:"write_evidence"`
	}
	if _, err := decodeTeamVisualDesign(caps["context_document_registry"], 4096, &registry); err != nil || registry.Schema != "document_registry/v1" || registry.WriteEvidence != "fixed-context-write/v1" {
		return false
	}
	var descriptor struct {
		Schema       string `json:"schema"`
		Kind         string `json:"kind"`
		DraftSchema  string `json:"draft_schema"`
		MaxSpecBytes int64  `json:"max_spec_bytes"`
	}
	_, err := decodeTeamVisualDesign(caps["visual_design_candidate_registration"], 4096, &descriptor)
	return err == nil && descriptor.Schema == "team-visual-design-candidate-registration/v1" && descriptor.Kind == teamVisualDesignDraftKind && descriptor.DraftSchema == dto.TeamVisualDesignCandidateDraftSchema && descriptor.MaxSpecBytes == teamVisualManifestLimit
}

// This proves only the closed content contract. Actual bytes, source ownership,
// candidate registration and user approval retain their existing validators.
func ValidateTeamVisualDesignCandidateDraft(raw []byte) (*dto.TeamVisualDesignCandidateDraft, error) {
	var draft dto.TeamVisualDesignCandidateDraft
	if _, err := decodeTeamVisualDesign(raw, teamVisualManifestLimit, &draft); err != nil || draft.Schema != dto.TeamVisualDesignCandidateDraftSchema {
		return nil, teamVisualDesignInvalid()
	}
	content := dto.TeamVisualDesignManifest{BaselineID: draft.BaselineID, Revision: draft.Revision, RequirementIDs: draft.RequirementIDs, Images: draft.Images, States: draft.States}
	if err := validateTeamVisualDesignContent(content); err != nil {
		return nil, err
	}
	return &draft, nil
}

func validateTeamVisualDesignDraftTasks(plan dto.TeamPlan, template string) error {
	for _, task := range plan.Tasks {
		for _, output := range task.ContextOutputs {
			if output.Kind == teamVisualDesignDraftKind && (template != model.TeamTemplateHeavy || task.ActivityKind != "draft" || task.RoleKey != model.TeamRoleAssistant && task.RoleKey != model.TeamRoleLeadArt) {
				return teamProtocolError("team_context_outputs_plan_invalid", 422, "visual design drafts require a heavy-team assistant or lead-art draft task")
			}
		}
	}
	return nil
}

// RegistrationSource projects current frozen identity only for the new
// negotiated producer. Ordinary and legacy run views gain no fields. The run
// must already be authenticated through TeamRunService.Read by the caller.
func (s TeamVisualDesignCandidateService) RegistrationSource(ctx context.Context, run model.TeamRun) (*dto.TeamVisualDesignCandidateSource, error) {
	switch run.State {
	case "planning", "running", "awaiting_user", "awaiting_client_commit":
	default:
		return nil, nil // Match Register; transition/terminal views offer no new intent.
	}
	var labels map[string]string
	if common.Unmarshal([]byte(run.LabelsJSON), &labels) != nil || labels[model.TeamRoleLeadArt] == "" {
		return nil, nil
	}
	var receipt model.TeamContextReceipt
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND binding_id = ?", run.InputSnapshotID, run.OwnerKey, run.BindingID).First(&receipt).Error; err != nil {
		return nil, err
	}
	if err := verifyTeamContextMirror(receipt); err != nil {
		return nil, err
	}
	var envelope dto.TeamContextEnvelope
	if common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil {
		return nil, teamVisualCandidateConflict()
	}
	if !hasTeamVisualDesignDraftRegistration(envelope.ToolsCapabilities) {
		return nil, nil
	}
	var snapshot model.TeamExecutionSnapshot
	if err := s.DB.WithContext(ctx).Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, run.UserID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil || config.SchemaVersion != 1 || config.TeamID != run.TeamID || config.TemplateRevision != snapshot.TemplateRevision || config.ExecutionConfigRevision != snapshot.ExecutionConfigRevision {
		return nil, teamVisualCandidateConflict()
	}
	if config.TemplateKey != model.TeamTemplateHeavy {
		return nil, nil
	}
	leads := 0
	for _, role := range config.Roles {
		if role.RoleKey == model.TeamRoleLeadArt && role.EffectiveModel != "" && role.ContractVersion == model.TeamRoleContractFor(model.TeamRoleLeadArt) {
			leads++
		}
	}
	if leads != 1 {
		return nil, nil
	}
	anchor, err := teamGoalAnchorDigest(envelope)
	if err != nil || anchor != run.GoalAnchorDigest || envelope.TeamID != strconv.FormatInt(run.TeamID, 10) || envelope.ProjectID != run.ProjectID || envelope.SessionID != run.SessionID || envelope.ClientInstanceID != run.ClientInstanceID || envelope.WorkspaceID != run.WorkspaceID || envelope.WorkspaceEpoch != run.WorkspaceEpoch || envelope.CapabilitiesDigest != run.CapabilitiesDigest {
		return nil, teamVisualCandidateConflict()
	}
	return &dto.TeamVisualDesignCandidateSource{RunID: run.ID, ProjectID: run.ProjectID, SessionID: run.SessionID, TeamID: strconv.FormatInt(run.TeamID, 10), ConfigSnapshotDigest: run.ConfigSnapshotDigest, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, InputSnapshotID: run.InputSnapshotID, GoalAnchorDigest: run.GoalAnchorDigest}, nil
}
