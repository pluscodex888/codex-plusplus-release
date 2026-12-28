package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const (
	teamComplexityRoutine       = "routine"
	teamComplexityComplex       = "complex"
	teamComplexityNeedsEvidence = "needs_evidence"
	teamInitialDecomposition    = "initial_decomposition"
)

// teamDecompositionBaseline is intentionally read from the client's HANDOFF
// bytes.  The server may index it for routing, but the client commit remains
// the source of truth for the project workspace.
type teamDecompositionBaseline struct {
	State       string `json:"state"`
	Status      string `json:"status"`
	Blueprint   string `json:"blueprint_id"`
	Revision    int64  `json:"revision"`
	Digest      string `json:"digest"`
	ScopeDigest string `json:"scope_digest"`
}

func confirmedTeamDecompositionBaseline(content, projectID string) (bool, error) {
	var handoff map[string]json.RawMessage
	if common.DecodeJsonStrict([]byte(content), &handoff) != nil {
		return false, teamProtocolError("team_context_invalid", 409, "handoff content is not valid JSON")
	}
	raw, ok := handoff["decomposition_baseline"]
	if !ok || string(raw) == "null" {
		return false, nil
	}
	var baseline teamDecompositionBaseline
	var shape map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &shape) != nil {
		return false, teamProtocolError("team_decomposition_baseline_invalid", 409, "decomposition baseline is not valid JSON")
	}
	if _, full := shape["schema_version"]; full {
		// Role handoff stores the complete wire DTO, not the historical six-field
		// summary. Decode into that authoritative shape without changing its bytes
		// or promoting a candidate to confirmed. Nested unknown fields stay invalid.
		var candidate dto.TeamDecompositionBaseline
		if common.DecodeJsonStrict(raw, &candidate) != nil || candidate.SchemaVersion != 1 || projectID == "" || candidate.ProjectID != projectID {
			return false, teamProtocolError("team_decomposition_baseline_invalid", 409, "decomposition baseline does not match the project schema")
		}
		baseline.State, baseline.Blueprint, baseline.Revision = candidate.State, candidate.BlueprintID, candidate.Revision
		baseline.Digest, baseline.ScopeDigest = candidate.Digest, candidate.ScopeDigest
	} else if common.DecodeJsonStrict(raw, &baseline) != nil {
		return false, teamProtocolError("team_decomposition_baseline_invalid", 409, "decomposition baseline is not valid JSON")
	}
	state := strings.TrimSpace(baseline.State)
	if state == "" {
		state = strings.TrimSpace(baseline.Status)
	}
	if state != "confirmed" {
		// A local candidate is not semantic approval. Only a separately
		// authenticated continuation can route its independent review.
		return false, nil
	}
	if baseline.Revision < 1 || strings.TrimSpace(baseline.Blueprint) == "" || !teamSHA256Digest(baseline.Digest) {
		return false, teamProtocolError("team_decomposition_baseline_invalid", 409, "confirmed decomposition baseline is incomplete")
	}
	return true, nil
}

func complexityTextValid(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 4000
}

func teamSHA256Digest(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func initialDecompositionTaskCount(plan dto.TeamPlan) int {
	count := 0
	for _, task := range plan.Tasks {
		if task.Purpose == teamInitialDecomposition {
			count++
		}
	}
	return count
}

// validateTeamComplexityRouting is a deterministic gate around the
// assistant's first heavy-team assessment. It never calls a model and it does
// not affect direct model requests or non-heavy team templates.
func validateTeamComplexityRouting(plan dto.TeamPlan, config model.TeamExecutionConfig, envelope dto.TeamContextEnvelope, contextID string, availableInputs map[string]bool, decompositionContinuation ...bool) error {
	initialTasks := initialDecompositionTaskCount(plan)
	for _, task := range plan.Tasks {
		if task.ComplexityAssessment != nil && task.Purpose != teamInitialDecomposition {
			return teamProtocolError("team_plan_invalid", 422, "complexity assessment belongs to the plan or initial decomposition expert")
		}
		if task.Purpose == "" {
			continue
		}
		if task.Purpose == teamDesignDocumentPurpose {
			if config.TemplateKey != model.TeamTemplateSmallElite || task.RoleKey != model.TeamRoleAssistant || task.ActivityKind != "draft" {
				return teamDesignInvalid()
			}
			// ProposePlan checks exact paths against the server-projected
			// objective update before persisting any candidate.
			continue
		}
		if task.Purpose != teamInitialDecomposition && task.Purpose != "issue_debug" {
			return teamProtocolError("team_plan_invalid", 422, "unknown team task purpose")
		}
		if task.Purpose == teamInitialDecomposition && task.RoleKey != model.TeamRoleTechnicalExpert {
			return teamProtocolError("team_expert_purpose_invalid", 422, "initial decomposition belongs to technical expert")
		}
		if task.Purpose == "issue_debug" && task.RoleKey != model.TeamRoleTechnicalExpert {
			return teamProtocolError("team_expert_purpose_invalid", 422, "issue debug belongs to technical expert")
		}
	}
	if config.TemplateKey != model.TeamTemplateHeavy {
		if initialTasks > 0 {
			return teamProtocolError("team_expert_purpose_invalid", 422, "initial decomposition requires the heavy team template")
		}
		return nil
	}
	// A status answer or a clarification can be returned before a project plan
	// exists; it must not force an expensive decomposition call.
	if plan.Action == "respond" || plan.Action == "clarify" {
		if initialTasks > 0 {
			return teamProtocolError("team_expert_purpose_invalid", 422, "initial decomposition cannot be attached to a status response")
		}
		return nil
	}
	confirmed, err := confirmedTeamDecompositionBaseline(envelope.Handoff.Content, envelope.ProjectID)
	if err != nil {
		return err
	}
	assessment := plan.ComplexityAssessment
	if len(decompositionContinuation) == 1 && decompositionContinuation[0] {
		if initialTasks != 0 {
			return teamProtocolError("team_decomposition_duplicate", 409, "committed initial decomposition must be reviewed, not repeated")
		}
		return nil
	}
	if confirmed {
		if assessment != nil && assessment.Outcome == teamComplexityComplex && initialTasks > 0 {
			return teamProtocolError("team_decomposition_duplicate", 409, "a confirmed decomposition baseline already exists")
		}
		if initialTasks > 0 {
			return teamProtocolError("team_decomposition_duplicate", 409, "initial decomposition cannot be repeated for a confirmed baseline")
		}
		return nil
	}
	if assessment == nil {
		return teamProtocolError("team_complexity_assessment_required", 422, "heavy project requires an evidence-based first complexity assessment")
	}
	if assessment.Outcome != teamComplexityRoutine && assessment.Outcome != teamComplexityComplex && assessment.Outcome != teamComplexityNeedsEvidence {
		return teamProtocolError("team_complexity_assessment_invalid", 422, "complexity outcome is invalid")
	}
	for _, field := range []string{assessment.FrontendBackend, assessment.Coupling, assessment.TechnicalDifficulty, assessment.KnownUnknowns, assessment.Reason, assessment.NextAction} {
		if !complexityTextValid(field) {
			return teamProtocolError("team_complexity_assessment_invalid", 422, "complexity assessment is missing required factual fields")
		}
	}
	if len(assessment.EvidenceRefs) == 0 || len(assessment.EvidenceRefs) > 32 {
		return teamProtocolError("team_complexity_evidence_required", 422, "complexity assessment needs loaded evidence references")
	}
	seen := map[string]bool{}
	for _, ref := range assessment.EvidenceRefs {
		if seen[ref] || !availableInputs[ref] || !(strings.HasPrefix(ref, "context:") || strings.HasPrefix(ref, "file:")) {
			return teamProtocolError("team_complexity_evidence_required", 422, "complexity evidence must reference loaded context or files")
		}
		seen[ref] = true
	}
	if assessment.ScopeDigest != "" && !validTeamIdentifier(assessment.ScopeDigest) {
		return teamProtocolError("team_complexity_assessment_invalid", 422, "complexity scope digest is invalid")
	}
	if assessment.Outcome == teamComplexityComplex {
		if initialTasks != 1 {
			return teamProtocolError("team_expert_required", 422, "complex assessment requires exactly one initial decomposition expert task")
		}
		if len(plan.Tasks) != 1 {
			return teamProtocolError("team_expert_task_invalid", 422, "initial decomposition must complete before dependent tasks are dispatched")
		}
		for _, task := range plan.Tasks {
			if task.Purpose != teamInitialDecomposition {
				continue
			}
			if task.ActivityKind != "discovery" && task.ActivityKind != "draft" || len(task.WritePaths) != 0 || strings.TrimSpace(task.EscalationReason) == "" || task.EscalationIssueID != "" || len(task.EscalationFeedback) != 0 {
				return teamProtocolError("team_expert_task_invalid", 422, "initial decomposition expert must be bounded and read-only")
			}
			for _, binding := range task.InputBindings {
				if binding.Key == "escalation_evidence" {
					return teamProtocolError("team_expert_task_invalid", 422, "initial decomposition evidence is server-bound")
				}
			}
		}
	} else if initialTasks != 0 {
		return teamProtocolError("team_expert_not_needed", 422, "routine or evidence collection must not call initial decomposition expert")
	}
	if assessment.Outcome == teamComplexityNeedsEvidence {
		ownedReadOnly := false
		for _, task := range plan.Tasks {
			if task.RoleKey == model.TeamRoleAssistant && (task.ActivityKind == "discovery" || task.ActivityKind == "draft") && len(task.WritePaths) == 0 {
				ownedReadOnly = true
				break
			}
		}
		if !ownedReadOnly {
			return teamProtocolError("team_complexity_evidence_owner_required", 422, "missing evidence needs an assistant-owned read-only task")
		}
	}
	_ = contextID // retained in the signature to make the context binding explicit
	return nil
}

// validateInitialDecompositionUniqueness prevents a reconnect/new turn from
// charging a second first-pass expert before the client has committed the
// baseline.  TeamProject permits only one active run, while the owner/project
// query also covers a terminal run that is being resumed after a crash.
func (s TeamRunService) validateInitialDecompositionUniqueness(ctx context.Context, run model.TeamRun, plan dto.TeamPlan, envelope dto.TeamContextEnvelope) error {
	if plan.ComplexityAssessment == nil || plan.ComplexityAssessment.Outcome != teamComplexityComplex || initialDecompositionTaskCount(plan) == 0 {
		return nil
	}
	confirmed, err := confirmedTeamDecompositionBaseline(envelope.Handoff.Content, run.ProjectID)
	if err != nil || confirmed {
		return err
	}
	var count int64
	if err = s.DB.WithContext(ctx).Model(&model.TeamTask{}).
		Joins("JOIN team_runs ON team_runs.id = team_tasks.run_id").
		Where("team_runs.owner_key = ? AND team_runs.project_id = ? AND team_tasks.purpose = ?", run.OwnerKey, run.ProjectID, teamInitialDecomposition).
		Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return teamProtocolError("team_decomposition_duplicate", 409, "an initial decomposition expert task already exists for this project")
	}
	return nil
}
