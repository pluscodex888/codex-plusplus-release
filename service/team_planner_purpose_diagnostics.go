package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Diagnostics do not accept or rewrite a plan. Derive them from the same
// durable response and original context for both the event and one repair.
func teamPlannerPinnedDiagnostics(tx *gorm.DB, run model.TeamRun, attempt model.TeamPlannerAttempt) ([]teamPlannerDiagnostic, error) {
	denied := teamProtocolError("team_planner_repair_denied", 409, "planner diagnostics do not match the frozen response and context")
	var saved model.TeamPlannerAttempt
	if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", attempt.ID, run.ID, run.OwnerKey).First(&saved).Error; err != nil {
		return nil, err
	}
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ?", saved.ID, run.ID).First(&step).Error; err != nil {
		return nil, err
	}
	requestDigest, requestErr := TeamJSONDigest([]byte(saved.RequestJSON))
	responseDigest, responseErr := TeamJSONDigest([]byte(step.ResponseJSON))
	if requestErr != nil || responseErr != nil || step.State != "completed" || !TeamPlannerResponseComplete([]byte(step.ResponseJSON)) || requestDigest != saved.RequestDigest || saved.RequestDigest != step.RequestDigest || saved.RequestJSON != step.RequestJSON || responseDigest != step.ResponseDigest || saved.InputSnapshotID != run.InputSnapshotID || saved.RunVersion != run.Version || saved.WorkerEpoch != run.WorkerEpoch || saved.OwnerKey != attempt.OwnerKey {
		return nil, denied
	}
	var receipt model.TeamContextReceipt
	if err := tx.Where("id = ? AND owner_key = ?", saved.InputSnapshotID, run.OwnerKey).First(&receipt).Error; err != nil {
		return nil, err
	}
	if verifyTeamContextMirror(receipt) != nil || receipt.ProjectID != run.ProjectID || receipt.BindingID != run.BindingID || receipt.TeamID != run.TeamID || receipt.UserID != run.UserID || receipt.AnswerUserID != run.AnswerUserID || receipt.SessionID != run.SessionID || receipt.WorkspaceEpoch != run.WorkspaceEpoch {
		return nil, denied
	}
	var request struct {
		Input []struct{ Role, Content string }
	}
	var view struct {
		RemainingModelSteps *int            `json:"remaining_model_steps"`
		Context             json.RawMessage `json:"context"`
		Continuation        json.RawMessage `json:"context_continuation"`
		SnapshotID          string          `json:"input_snapshot_id"`
		Digest              string          `json:"input_digest"`
		TurnID              string          `json:"current_turn_id"`
	}
	if common.Unmarshal([]byte(saved.RequestJSON), &request) != nil || len(request.Input) != 1 || request.Input[0].Role != "user" || common.Unmarshal([]byte(request.Input[0].Content), &view) != nil || view.SnapshotID != receipt.ID || view.Digest != receipt.Digest || saved.TurnID != "" && saved.TurnID != view.TurnID {
		return nil, denied
	}
	viewDigest, viewErr := TeamJSONDigest(view.Context)
	mirrorDigest, mirrorErr := TeamJSONDigest([]byte(receipt.EnvelopeJSON))
	var envelope dto.TeamContextEnvelope
	if viewErr != nil || mirrorErr != nil || viewDigest != mirrorDigest || common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.ClientInstanceID != run.ClientInstanceID || envelope.WorkspaceID != run.WorkspaceID {
		return nil, denied
	}
	var response struct {
		Output []struct {
			Type    string
			Content []struct{ Type, Text string }
		}
	}
	if common.Unmarshal([]byte(step.ResponseJSON), &response) != nil {
		return nil, denied
	}
	var text strings.Builder
	for _, item := range response.Output {
		if item.Type == "message" {
			for _, content := range item.Content {
				if content.Type == "output_text" {
					text.WriteString(content.Text)
				}
			}
		}
	}
	diagnostics := teamPlannerContextDiagnostics([]byte(text.String()), envelope)
	plan, parseErr := ParseTeamPlannerResponse([]byte(step.ResponseJSON))
	if parseErr != nil {
		return diagnostics, nil
	}
	for _, diagnostic := range teamPlannerBudgetDiagnostics(*plan, view.RemainingModelSteps, run.MaxModelSteps-run.StartedModelSteps) {
		if len(diagnostics) < 8 {
			diagnostics = append(diagnostics, diagnostic)
		}
	}
	for _, diagnostic := range teamPlannerContinuationDiagnostics(*plan, view.Continuation) {
		if len(diagnostics) < 8 {
			diagnostics = append(diagnostics, diagnostic)
		}
	}
	policy, err := teamPlannerFrozenInputEdgePolicy([]byte(saved.RequestJSON))
	if err != nil {
		return nil, err
	}
	designVersion, err := teamPlannerFrozenDesignAdmissionVersion([]byte(saved.RequestJSON))
	if err != nil {
		return nil, err
	}
	designPolicy, completeAdmission := designVersion != "", designVersion == teamPlannerDesignAdmissionSchema
	if completeAdmission {
		for _, diagnostic := range teamPlannerContextRefDiagnostics(*plan, saved.InputSnapshotID) {
			if len(diagnostics) < 8 {
				diagnostics = append(diagnostics, diagnostic)
			}
		}
	}
	var snapshot model.TeamExecutionSnapshot
	if err := tx.Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, run.UserID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil {
		return nil, model.ErrTeamSnapshotInvalid
	}
	if policy {
		for _, diagnostic := range teamPlannerRoleInputDiagnostics(*plan, config) {
			if len(diagnostics) < 8 {
				diagnostics = append(diagnostics, diagnostic)
			}
		}
	}
	if designPolicy {
		service := TeamRunService{DB: tx}
		owner := TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}
		closureErr := service.validatePlanClosure(tx.Statement.Context, owner, run.ID, *plan, true, completeAdmission)
		// Context-reference drift and missing design coverage are independent
		// omissions in a frozen v2 request.  The closure validator returns the
		// first one it encounters, so project only the stale context references
		// for a read-only ordinary validation and retain the second diagnostic as
		// well.  This projection is never persisted or used to accept a plan.
		if completeAdmission && len(teamPlannerContextRefDiagnostics(*plan, receipt.ID)) > 0 {
			encoded, err := common.Marshal(plan)
			if err != nil {
				return nil, err
			}
			var projected dto.TeamPlan
			if err = common.Unmarshal(encoded, &projected); err != nil {
				return nil, err
			}
			for i := range projected.Tasks {
				task := &projected.Tasks[i]
				for j, ref := range task.InputRefs {
					if strings.HasPrefix(ref, "context:") {
						task.InputRefs[j] = "context:" + receipt.ID
					}
				}
				for j, binding := range task.InputBindings {
					if strings.HasPrefix(binding.Ref, "context:") {
						task.InputBindings[j].Ref = "context:" + receipt.ID
					}
				}
			}
			ordinaryErr := validateTeamPlanWithOptions(projected, config, envelope, receipt.ID, run.MaxModelSteps-run.StartedModelSteps, nil, false, true)
			if ordinaryErr == nil {
				var projectedCoverage *teamDesignCoverageError
				if coverageErr := validateTeamPlanDesignCoverage(projected, config, envelope, true); errors.As(coverageErr, &projectedCoverage) && len(diagnostics) < 8 {
					diagnostics = append(diagnostics, teamPlannerDiagnostic{Path: "$.tasks", Reason: "design_document_missing_draft_coverage"})
				}
			}
		}
		var uncovered *teamDesignCoverageError
		if errors.As(closureErr, &uncovered) {
			// Prove the original plan passes its other ordinary validators. Do
			// not invent a writer, consumer or file body in order to prove it.
			otherErr := service.ValidatePlanClosure(tx.Statement.Context, owner, run.ID, *plan)
			if otherErr == nil {
				validationPlan := *plan
				if completeAdmission && len(teamPlannerContextRefDiagnostics(*plan, receipt.ID)) > 0 {
					// Diagnose both independent omissions in the one correction.
					// This local copy only proves the remaining syntax/input rules;
					// it never turns context into accepted_design, saves a response,
					// creates a candidate, or supplies a missing document body.
					encoded, err := common.Marshal(plan)
					if err != nil {
						return nil, err
					}
					if err = common.Unmarshal(encoded, &validationPlan); err != nil {
						return nil, err
					}
					for i := range validationPlan.Tasks {
						task := &validationPlan.Tasks[i]
						for j, ref := range task.InputRefs {
							if strings.HasPrefix(ref, "context:") {
								task.InputRefs[j] = "context:" + receipt.ID
							}
						}
						for j, binding := range task.InputBindings {
							if strings.HasPrefix(binding.Ref, "context:") {
								task.InputBindings[j].Ref = "context:" + receipt.ID
							}
						}
					}
				}
				otherErr = validateTeamPlanWithOptions(validationPlan, config, envelope, receipt.ID, run.MaxModelSteps-run.StartedModelSteps, nil, false, true)
			}
			if otherErr == nil {
				if len(diagnostics) > 7 {
					diagnostics = diagnostics[:7]
				}
				diagnostics = append(diagnostics, teamPlannerDiagnostic{Path: "$.tasks", Reason: "design_document_missing_draft_coverage"})
			} else {
				var protocol *dto.TeamProtocolError
				if !errors.As(otherErr, &protocol) {
					return nil, otherErr
				}
			}
			return diagnostics, nil
		}
		if closureErr != nil {
			var protocol *dto.TeamProtocolError
			if !errors.As(closureErr, &protocol) {
				return nil, closureErr
			}
		}
	}
	hasDesignTask := false
	for _, task := range plan.Tasks {
		hasDesignTask = hasDesignTask || task.Purpose == teamDesignDocumentPurpose
	}
	if !hasDesignTask {
		return diagnostics, nil
	}
	// A read-only projection proves that the omitted ordinary objective update
	// resolves the document intake failure against the actual frozen snapshot.
	// Never save this projection or change the captured response/context. Wrong
	// templates, paths, capabilities, provenance and acceptance owners still fail.
	missingDesignRefs := plan.ObjectivesUpdate == nil && envelope.Objectives.Revision >= 1 && (len(envelope.Objectives.BusinessDesignRefs) == 0 || len(envelope.Objectives.TechnicalDesignRefs) == 0)
	if missingDesignRefs {
		plan.ObjectivesUpdate = &dto.TeamObjectivesUpdate{Mode: "refine", BaseRevision: envelope.Objectives.Revision, BaseDigest: envelope.Objectives.Digest, MidTerm: envelope.Objectives.MidTerm, ShortTerm: envelope.Objectives.ShortTerm}
	}
	dependencyLinks := projectTeamPlannerDependencyLinks(plan)
	missingActivity := false
	for i := range plan.Tasks {
		task := &plan.Tasks[i]
		if task.Purpose == teamDesignDocumentPurpose && task.RoleKey == model.TeamRoleAssistant && task.ActivityKind == "" {
			// Diagnosis only; both validators must still prove all remaining
			// authority. Never persist or propose this projected draft.
			task.ActivityKind = "draft"
			missingActivity = true
		}
	}
	// A redundant, unavailable fixed writer may be diagnosed only when this
	// same design task still has a negotiated writer. This read-only projection
	// never accepts/rewrites the stored response or grants an alternative tool.
	var capabilities struct {
		Tools []string `json:"tools"`
	}
	if common.Unmarshal(envelope.ToolsCapabilities, &capabilities) != nil {
		return nil, denied
	}
	writerAlternatives := false
	for i := range plan.Tasks {
		task := &plan.Tasks[i]
		if task.Purpose != teamDesignDocumentPurpose || task.RoleKey != model.TeamRoleAssistant {
			continue
		}
		hasWriter := false
		for _, tool := range task.AllowedTools {
			hasWriter = hasWriter || isTeamContextOutputTool(tool) && teamStringContains(capabilities.Tools, tool)
		}
		if !hasWriter {
			continue
		}
		tools := make([]string, 0, len(task.AllowedTools))
		for _, tool := range task.AllowedTools {
			if isTeamContextOutputTool(tool) && !teamStringContains(capabilities.Tools, tool) {
				writerAlternatives = true
				continue
			}
			tools = append(tools, tool)
		}
		task.AllowedTools = tools
	}
	if !missingDesignRefs && !dependencyLinks && !writerAlternatives && !missingActivity {
		return diagnostics, nil
	}
	err = (TeamRunService{DB: tx}).validatePlanClosure(tx.Statement.Context, TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}, run.ID, *plan, designPolicy, completeAdmission)
	if err == nil && (dependencyLinks || writerAlternatives || missingActivity) {
		// Closure proves acceptance ownership, but the ordinary syntax/input
		// validator separately rejects self references and invalid bindings.
		// A link correction must pass both before it can buy one model repair.
		err = ValidateTeamPlan(*plan, config, envelope, receipt.ID, run.MaxModelSteps-run.StartedModelSteps)
	}
	if err == nil {
		proven := []teamPlannerDiagnostic{}
		if missingDesignRefs {
			proven = append(proven, teamPlannerDiagnostic{Path: "$.objectives_update", Reason: "design_document_refs_require_objectives_update"})
		}
		if dependencyLinks {
			proven = append(proven, teamPlannerDiagnostic{Path: "$.tasks", Reason: "design_document_dependency_links_require_correction"})
		}
		if writerAlternatives {
			proven = append(proven, teamPlannerDiagnostic{Path: "$.tasks", Reason: "design_document_unavailable_writer_alternative"})
		}
		if missingActivity {
			proven = append(proven, teamPlannerDiagnostic{Path: "$.tasks", Reason: "design_document_missing_activity_kind"})
		}
		// Eligibility proved by both validators must not disappear when the
		// display-detail budget is full. Reserve marker slots within the same
		// eight-entry bound; this does not make an unproven plan repairable.
		if len(diagnostics) > 8-len(proven) {
			diagnostics = diagnostics[:8-len(proven)]
		}
		diagnostics = append(diagnostics, proven...)
	} else {
		var protocol *dto.TeamProtocolError
		if !errors.As(err, &protocol) {
			return nil, err // Storage/snapshot failures are not model corrections.
		}
	}
	return diagnostics, nil
}

// This projection is only a diagnosis over a freshly parsed, complete response.
// Never store or propose it. Strip a reference prefix only when the resulting
// literal task key actually exists; drop only an impossible self binding that
// is already absent from input_refs. Ordinary closure validation must still
// prove all roles, permissions, source relationships and acceptance boundaries.
func projectTeamPlannerDependencyLinks(plan *dto.TeamPlan) bool {
	keys := map[string]bool{}
	for _, task := range plan.Tasks {
		keys[task.TaskKey] = true
	}
	changed := false
	for i := range plan.Tasks {
		task := &plan.Tasks[i]
		for j, dependency := range task.Dependencies {
			key := strings.TrimPrefix(dependency, "task:")
			if !keys[dependency] && dependency != key && keys[key] && key != task.TaskKey {
				task.Dependencies[j] = key
				changed = true
			}
		}
		bindings := task.InputBindings[:0]
		for _, binding := range task.InputBindings {
			if binding.Ref == "task:"+task.TaskKey && !teamStringContains(task.InputRefs, binding.Ref) {
				changed = true
				continue
			}
			bindings = append(bindings, binding)
		}
		task.InputBindings = bindings
	}
	return changed
}

func teamPlannerContextDiagnostics(raw []byte, envelope dto.TeamContextEnvelope) []teamPlannerDiagnostic {
	diagnostics := []teamPlannerDiagnostic{}
	if len(raw) == 0 || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
		return []teamPlannerDiagnostic{{Path: "$", Reason: "invalid_plan_json"}}
	}
	collectTeamPlannerSchemaDiagnostics(raw, reflect.TypeOf(dto.TeamPlan{}), "$", &diagnostics)
	var plan dto.TeamPlan
	if common.Unmarshal(raw, &plan) != nil {
		return diagnostics
	}
	appendDiagnostic := func(path, reason string) {
		if len(diagnostics) < 8 {
			diagnostics = append(diagnostics, teamPlannerDiagnostic{Path: path, Reason: reason})
		}
	}
	keys := map[string]bool{}
	var capabilities struct {
		Tools []string `json:"tools"`
	}
	capabilitiesKnown := common.Unmarshal(envelope.ToolsCapabilities, &capabilities) == nil
	for _, task := range plan.Tasks {
		keys[task.TaskKey] = true
	}
	for i, task := range plan.Tasks {
		if len(task.AcceptanceIDs) != 0 && len(task.AcceptanceIDs) != len(task.AcceptanceCriteria) {
			appendDiagnostic(fmt.Sprintf("$.tasks[%d].acceptance_ids", i), "acceptance_id_count_must_match_criteria")
		}
		if task.Purpose == teamDesignDocumentPurpose && task.ActivityKind != "draft" {
			appendDiagnostic(fmt.Sprintf("$.tasks[%d].activity_kind", i), "design_document_activity_kind_requires_draft")
		}
		for j, ref := range task.InputRefs {
			if strings.HasPrefix(ref, "task:") && !teamStringContains(task.Dependencies, strings.TrimPrefix(ref, "task:")) {
				appendDiagnostic(fmt.Sprintf("$.tasks[%d].input_refs[%d]", i, j), "task_input_requires_direct_dependency")
			}
		}
		for j, tool := range task.AllowedTools {
			if capabilitiesKnown && !teamStringContains(capabilities.Tools, tool) {
				appendDiagnostic(fmt.Sprintf("$.tasks[%d].allowed_tools[%d]", i, j), "tool_not_in_frozen_capabilities")
			}
		}
		for j, dependency := range task.Dependencies {
			key := strings.TrimPrefix(dependency, "task:")
			if !keys[dependency] && key != dependency && keys[key] {
				appendDiagnostic(fmt.Sprintf("$.tasks[%d].dependencies[%d]", i, j), "dependency_requires_literal_task_key")
			}
		}
		for j, binding := range task.InputBindings {
			if binding.Ref == "task:"+task.TaskKey {
				appendDiagnostic(fmt.Sprintf("$.tasks[%d].input_bindings[%d].ref", i, j), "task_cannot_bind_its_own_future_output")
			} else if !teamStringContains(task.InputRefs, binding.Ref) {
				appendDiagnostic(fmt.Sprintf("$.tasks[%d].input_bindings[%d].ref", i, j), "binding_ref_missing_from_input_refs")
			}
		}
		if task.Purpose != "" && task.Purpose != teamInitialDecomposition && task.Purpose != "issue_debug" && task.Purpose != teamDesignDocumentPurpose {
			appendDiagnostic(fmt.Sprintf("$.tasks[%d].purpose", i), "unknown_task_purpose")
		}
		if teamTaskFileMissingSourceDependency(plan, task) {
			appendDiagnostic(fmt.Sprintf("$.tasks[%d].dependencies", i), "missing_source_delivery_dependency")
		}
		for j, rule := range task.FileAcceptanceRules {
			var loaded *dto.TeamContextFile
			for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
				if "file:"+file.Path == rule.SpecRef && file.State == "loaded" && file.Digest == rule.SpecSHA256 && TeamBytesDigest([]byte(file.Body)) == file.Digest {
					copy := file
					loaded = &copy
				}
			}
			if loaded == nil {
				continue
			}
			spec, err := parseTeamTaskFileSpec([]byte(loaded.Body))
			if err != nil {
				continue
			}
			for _, coverage := range spec.Coverage {
				if coverage.CoverageID == rule.CoverageID && !sameTeamImageCheckSet(rule.CheckIDs, coverage.CheckIDs) {
					appendDiagnostic(fmt.Sprintf("$.tasks[%d].file_acceptance_rules[%d].check_ids", i, j), "coverage_checks_must_match_declared_set")
					break
				}
			}
		}
	}
	return diagnostics
}

// Only reject the proven empty-source case. Existing task dependencies may
// carry direct or intermediate deliveries; accepted/continuation inputs are
// authorized by their existing durable-source validators, never by this test.
func teamTaskFileMissingSourceDependency(plan dto.TeamPlan, task dto.TeamPlannedTask) bool {
	if !teamStringContains(task.AllowedTools, teamTaskFileTool) || len(task.Dependencies) != 0 {
		return false
	}
	for _, ref := range task.InputRefs {
		if teamAcceptedSourceID(ref) != "" || strings.HasPrefix(ref, "continuation:") {
			return false
		}
	}
	if plan.ContextContinuation != nil {
		for _, review := range plan.ContextContinuation.Reviews {
			if review.ReviewTaskKey == task.TaskKey {
				return false
			}
		}
	}
	return true
}

func validateTeamTaskFileSourceDependencies(plan dto.TeamPlan) error {
	for _, task := range plan.Tasks {
		if teamTaskFileMissingSourceDependency(plan, task) {
			return teamProtocolError("team_task_file_invalid", 422, "fixed file verification requires a declared source delivery dependency")
		}
	}
	return nil
}

func teamPlannerDiagnosticCode(cause error) bool {
	var protocol *dto.TeamProtocolError
	if !errors.As(cause, &protocol) {
		return false
	}
	switch protocol.Code {
	case "team_planner_invalid", "team_plan_invalid", "team_plan_incomplete", "team_plan_acceptance_deadlock", "team_task_file_invalid", "team_design_document_invalid":
		return true
	}
	return false
}
