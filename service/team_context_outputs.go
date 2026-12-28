package service

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamImageSpecContextOutput = "image_verification_spec"

const teamContextOutputPlannerInstruction = `A missing image specification is owned work, not a reason to abandon the project. Only when tools_capabilities explicitly contains context_document_registry={"schema":"document_registry/v1","write_evidence":"fixed-context-write/v1"} and the matching fixed write_file or create_file tool is available, an assistant or lead_art draft task may declare context_outputs:[{"path":"docs/image-spec.json","kind":"image_verification_spec"}]. Use an exact safe project-relative JSON path within that task's write_paths, at most eight outputs per task. Write the complete team-image-verification-spec/v1 UTF-8 document (at most 64 KiB) through the granted fixed tool. Cite the resulting artifact and actual operation version in the role deliverables/evidence. The server constructs document_registry; never ask the user or a model to edit protected HANDOFF/objectives or invent a receipt, digest or write result. Missing output evidence remains assigned to its writer and coordinated by assistant. A draft's registration does not prove semantic acceptance or any image quality. Keep independent review and remaining obligations explicit; do not cancel unfinished tasks to force another plan. Reuse an already loaded specification directly. Later image_acceptance_rules must reference the actual accepted file body and digest, never a future file. Omit context_outputs for ordinary work, unsupported clients, and the image-only art role.`

type teamContextOutputWrite struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
	kind    string  // Set only from the accepted declaration, never request JSON.
}

// Private normalized evidence, never copied from the model's role report.
// Content remains the exact admitted UTF-8 bytes for a later readback check.
type teamContextOutputArtifact struct {
	Path, Kind, Digest, Content string
	Bytes                       int
}

func teamContextOutputInvalid() error {
	return teamProtocolError("team_context_output_invalid", 409, "context document does not match the accepted fixed-write evidence")
}

func isTeamContextOutputTool(tool string) bool { return tool == "write_file" || tool == "create_file" }

func teamContextOutputPath(spec dto.TeamPlannedTask, path string) *dto.TeamContextOutput {
	for i := range spec.ContextOutputs {
		if strings.EqualFold(spec.ContextOutputs[i].Path, path) {
			return &spec.ContextOutputs[i]
		}
	}
	return nil
}

func teamContextOutputWriteAllowed(path string, roots []string) bool {
	for _, root := range roots {
		if validTeamVerificationPath(root) && (path == root || strings.HasPrefix(path, root+"/")) {
			return true
		}
	}
	return false
}

func validateTeamContextOutputsPlan(plan dto.TeamPlan, capabilities json.RawMessage) error {
	count := 0
	for _, task := range plan.Tasks {
		count += len(task.ContextOutputs)
	}
	if count == 0 {
		return nil
	} // No changes to legacy contracts or capabilities.
	invalid := teamProtocolError("team_context_outputs_plan_invalid", 422, "context document outputs require a supported client and exact granted paths")
	if count > 32 {
		return invalid
	}
	var caps struct {
		Tools    []string        `json:"tools"`
		Registry json.RawMessage `json:"context_document_registry"`
	}
	if common.Unmarshal(capabilities, &caps) != nil {
		return invalid
	}
	if _, ok := teamImageObjectFields(caps.Registry, []string{"schema", "write_evidence"}, nil); !ok {
		return invalid
	}
	var registry struct {
		Schema        string `json:"schema"`
		WriteEvidence string `json:"write_evidence"`
	}
	if common.DecodeJsonStrict(caps.Registry, &registry) != nil || registry.Schema != "document_registry/v1" || registry.WriteEvidence != "fixed-context-write/v1" {
		return invalid
	}
	seen := map[string]bool{}
	for _, task := range plan.Tasks {
		if len(task.ContextOutputs) == 0 {
			continue
		}
		if len(task.ContextOutputs) > 8 || task.RoleKey != model.TeamRoleAssistant && task.RoleKey != model.TeamRoleLeadArt {
			return invalid
		}
		fixed := false
		for _, tool := range task.AllowedTools {
			if isTeamContextOutputTool(tool) && teamStringContains(caps.Tools, tool) {
				fixed = true
			}
		}
		if !fixed {
			return invalid
		}
		for _, output := range task.ContextOutputs {
			key := strings.ToLower(output.Path)
			if !teamContextOutputKind(output.Kind) || output.Kind == teamVisualPixelSpecContextOutput && !hasTeamVisualPixelSpecRegistration(capabilities) || output.Kind == teamVisualCompositionRecipeKey && !hasTeamVisualCompositionRecipeRegistration(capabilities) || output.Kind == teamRuntimeCaptureSpecKind && !hasTeamRuntimeCaptureSpecRegistration(capabilities) || output.Kind == teamVisualDesignDraftKind && !hasTeamVisualDesignDraftRegistration(capabilities) ||
				!teamVisualPixelSpecOutputPath(output.Kind, output.Path) || len(output.Path) > 1024 || !validTeamVerificationPath(output.Path) || !strings.HasSuffix(output.Path, ".json") || seen[key] || !teamContextOutputWriteAllowed(output.Path, task.WritePaths) {
				return invalid
			}
			seen[key] = true
		}
	}
	return nil
}

// Only exact predeclared fixed writes gain the new persistent request contract.
// Other arguments/paths/tools keep their existing behavior and NULL storage.
func admitTeamContextOutputWrite(spec dto.TeamPlannedTask, tool string, raw []byte) (*teamContextOutputWrite, error) {
	if len(spec.ContextOutputs) == 0 || !isTeamContextOutputTool(tool) {
		return nil, nil
	}
	var selector struct {
		Path string `json:"path"`
	}
	if common.Unmarshal(raw, &selector) != nil {
		return nil, teamContextOutputInvalid()
	}
	output := teamContextOutputPath(spec, selector.Path)
	if output == nil {
		return nil, nil
	}
	var request teamContextOutputWrite
	if !utf8.Valid(raw) || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &request) != nil || request.Content == nil || output.Path != request.Path || !teamContextOutputKind(output.Kind) || !teamVisualPixelSpecOutputPath(output.Kind, request.Path) || !validTeamVerificationPath(request.Path) || !teamContextOutputWriteAllowed(request.Path, spec.WritePaths) || !teamStringContains(spec.AllowedTools, tool) {
		return nil, teamContextOutputInvalid()
	}
	if !validateTeamContextOutputBody(output.Kind, *request.Content) {
		return nil, teamContextOutputInvalid()
	}
	request.kind = output.Kind
	return &request, nil
}

func validateTeamContextOutputOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (*teamContextOutputArtifact, error) {
	if !isTeamContextOutputTool(op.ToolName) {
		return nil, nil
	}
	var task model.TeamTask
	if err := tx.Where("id = ? AND run_id = ?", op.TaskID, op.RunID).First(&task).Error; err != nil {
		return nil, err
	}
	var spec dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil {
		return nil, teamContextOutputInvalid()
	}
	if spec.Purpose == teamDesignDocumentPurpose {
		return validateTeamDesignWriteOperation(tx, op, raw, state)
	}
	if op.RequestJSON == nil {
		// Do not upgrade old operation rows on an idempotent retry. A model may
		// not use a NULL-request row as provenance for a declared new document.
		var envelope struct {
			Artifacts []struct {
				Path string `json:"path"`
			} `json:"artifacts"`
			Creation struct {
				Path string `json:"path"`
			} `json:"creation"`
		}
		if len(spec.ContextOutputs) > 0 && state == "completed" {
			if common.Unmarshal(raw, &envelope) != nil {
				return nil, teamContextOutputInvalid()
			}
			if teamContextOutputPath(spec, envelope.Creation.Path) != nil {
				return nil, teamContextOutputInvalid()
			}
			for _, artifact := range envelope.Artifacts {
				if teamContextOutputPath(spec, artifact.Path) != nil {
					return nil, teamContextOutputInvalid()
				}
			}
		}
		return nil, nil
	}
	requestRaw := []byte(*op.RequestJSON)
	digest, err := TeamJSONDigest(requestRaw)
	if err != nil || digest != op.RequestDigest {
		return nil, teamContextOutputInvalid()
	}
	request, err := admitTeamContextOutputWrite(spec, op.ToolName, requestRaw)
	// Protected visual writes retain their arguments without registering a
	// document. Coding-source retention is separately capability negotiated;
	// removing an assistant/lead_art document declaration still fails closed.
	if err == nil && request == nil && op.VisualBindingDigest != "" {
		return nil, nil
	}
	if err == nil && request == nil {
		retained, e := teamRuntimePageCaptureSourceWriteCapability(tx, task)
		if e != nil {
			return nil, e
		}
		if retained {
			return nil, nil
		}
	}
	if err != nil || request == nil {
		return nil, teamContextOutputInvalid()
	}
	var grant model.TeamGrant
	var row model.TeamRoleBundleRecord
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, op.RunID, op.TaskID).First(&grant).Error != nil || tx.Where("task_id = ? AND run_id = ?", op.TaskID, op.RunID).First(&row).Error != nil || grant.RunVersion != task.PlanVersion || grant.WorkerEpoch != task.WorkerEpoch || row.RunVersion != grant.RunVersion || row.WorkerEpoch != grant.WorkerEpoch {
		return nil, teamContextOutputInvalid()
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil || bundle.TaskID != task.ID || bundle.RoleSnapshot.RoleKey != spec.RoleKey || (spec.RoleKey != model.TeamRoleAssistant && spec.RoleKey != model.TeamRoleLeadArt) || !teamStringContains(bundle.AllowedTools, op.ToolName) || !teamContextOutputWriteAllowed(request.Path, bundle.WritePaths) {
		return nil, teamContextOutputInvalid()
	}
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
		return nil, teamContextOutputInvalid()
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, teamContextOutputInvalid()
	}
	if state != "completed" {
		for _, key := range []string{"artifacts", "facts", "test_outcome", "acceptance_ids"} {
			if _, ok := fields[key]; ok {
				return nil, teamContextOutputInvalid()
			}
		}
		if value, ok := fields["success"]; ok {
			var success bool
			if common.Unmarshal(value, &success) != nil || success {
				return nil, teamContextOutputInvalid()
			}
		}
		if value, ok := fields["creation"]; ok {
			var creation struct {
				Path    string `json:"path"`
				Kind    string `json:"kind"`
				Created bool   `json:"created"`
				SHA256  string `json:"sha256,omitempty"`
				Bytes   int    `json:"bytes,omitempty"`
			}
			if op.ToolName != "create_file" || common.DecodeJsonStrict(value, &creation) != nil || creation.Path != request.Path || creation.Kind != "file" || creation.SHA256 != "" || creation.Bytes != 0 || state == "failed" && creation.Created {
				return nil, teamContextOutputInvalid()
			}
		}
		return nil, nil
	}
	artifact := &teamContextOutputArtifact{Path: request.Path, Kind: teamContextOutputPath(spec, request.Path).Kind, Digest: TeamBytesDigest([]byte(*request.Content)), Content: *request.Content, Bytes: len(*request.Content)}
	if op.ToolName == "write_file" {
		var result struct {
			Success      bool            `json:"success"`
			ExitCode     *int            `json:"exit_code"`
			ContentItems json.RawMessage `json:"contentItems"`
			Artifacts    []struct {
				Path   string `json:"path"`
				Digest string `json:"digest"`
				State  string `json:"state"`
			} `json:"artifacts"`
		}
		if common.DecodeJsonStrict(raw, &result) != nil || !result.Success || result.ExitCode == nil || *result.ExitCode != 0 || common.GetJsonType(result.ContentItems) != "array" || len(result.Artifacts) != 1 {
			return nil, teamContextOutputInvalid()
		}
		a := result.Artifacts[0]
		if a.Path != artifact.Path || a.Digest != artifact.Digest || a.State != "completed" {
			return nil, teamContextOutputInvalid()
		}
	} else {
		var result struct {
			Creation struct {
				Path    string `json:"path"`
				Kind    string `json:"kind"`
				Created bool   `json:"created"`
				SHA256  string `json:"sha256"`
				Bytes   int    `json:"bytes"`
			} `json:"creation"`
		}
		if common.DecodeJsonStrict(raw, &result) != nil || result.Creation.Path != artifact.Path || result.Creation.Kind != "file" || !result.Creation.Created || result.Creation.SHA256 != artifact.Digest || result.Creation.Bytes != artifact.Bytes {
			return nil, teamContextOutputInvalid()
		}
	}
	return artifact, nil
}
