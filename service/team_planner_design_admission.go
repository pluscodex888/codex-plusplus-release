package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const teamPlannerDesignAdmissionSchema = "team-planner-design-admission/v2"
const teamPlannerDesignAdmissionLegacySchema = "team-planner-design-admission/v1"

const teamPlannerDesignAdmissionInstruction = `With plan_design_admission_policy schema team-planner-design-admission/v2, a small_elite main_program implementation, verification or handoff needs real business and technical design inputs even when objectives_update is omitted. If either design-reference set is absent, preserve the existing goals in a refine update and include the qualified assistant draft plus its direct main_program accepted_design consumer. A generic context receipt is not accepted_design; use the actual loaded design file, accepted source, or qualified draft task. Discovery can obtain missing inputs without pretending to implement. All context:<id> references must use the current input_snapshot_id in this frozen request, including on replan; older handoff plans are history, not aliases for the current receipt. The diagnostics design_document_missing_draft_coverage and context_ref_must_match_input_snapshot require a complete corrected plan, not invented bodies or rewritten receipts. Keep the original total call budget, including this planning correction, document intake, tool continuations and final reports.`

type teamPlannerDesignAdmissionPolicy struct {
	Schema string `json:"schema"`
}

// Only a new, server-frozen request opts into the additional obligation check.
// Stored requests without this marker keep their original admission behavior.
func teamPlannerFrozenDesignAdmissionPolicy(raw []byte) (bool, error) {
	version, err := teamPlannerFrozenDesignAdmissionVersion(raw)
	return version != "", err
}

func teamPlannerFrozenDesignAdmissionVersion(raw []byte) (string, error) {
	var request struct {
		Input []struct{ Role, Content string }
	}
	var view struct {
		Policy *teamPlannerDesignAdmissionPolicy `json:"plan_design_admission_policy"`
	}
	if common.Unmarshal(raw, &request) != nil || len(request.Input) != 1 || request.Input[0].Role != "user" || common.Unmarshal([]byte(request.Input[0].Content), &view) != nil {
		return "", teamProtocolError("team_planner_invalid", 409, "planner design policy is corrupt")
	}
	if view.Policy == nil {
		return "", nil
	}
	if view.Policy.Schema != teamPlannerDesignAdmissionSchema && view.Policy.Schema != teamPlannerDesignAdmissionLegacySchema {
		return "", teamProtocolError("team_planner_invalid", 409, "planner design policy version is unsupported")
	}
	return view.Policy.Schema, nil
}

// The public error remains stable. The internal type lets pinned diagnostics
// distinguish an uncovered obligation from invalid tools, roles or authority.
type teamDesignCoverageError struct{}

func (*teamDesignCoverageError) Error() string { return teamDesignInvalid().Error() }
func (*teamDesignCoverageError) Unwrap() error { return teamDesignInvalid() }

// Call only after objective projection and design-task/consumer validation.
// No document bodies, task assignments or capabilities are synthesized here.
func validateTeamPlanDesignCoverage(plan dto.TeamPlan, config model.TeamExecutionConfig, envelope dto.TeamContextEnvelope, completeAdmission ...bool) error {
	if config.TemplateKey != model.TeamTemplateSmallElite {
		return nil
	}
	complete := len(completeAdmission) > 0 && completeAdmission[0]
	if !complete && plan.ObjectivesUpdate == nil {
		return nil // Preserve the frozen v1 and ordinary validation contract.
	}
	if complete {
		requiresDesign := false
		for _, task := range plan.Tasks {
			if task.RoleKey != model.TeamRoleMainProgram || task.ActivityKind != "" && task.ActivityKind != "implementation" && task.ActivityKind != "verification" && task.ActivityKind != "handoff" {
				continue
			}
			requiresDesign = true
			for _, binding := range task.InputBindings {
				if binding.Key == "accepted_design" && strings.HasPrefix(binding.Ref, "context:") {
					return &teamDesignCoverageError{}
				}
			}
		}
		// Discovery and side responses do not yet consume accepted designs.
		if !requiresDesign && plan.ObjectivesUpdate == nil {
			return nil
		}
		if requiresDesign && (len(envelope.Objectives.BusinessDesignRefs) == 0 || len(envelope.Objectives.TechnicalDesignRefs) == 0) {
			return &teamDesignCoverageError{}
		}
	}
	files := map[string]dto.TeamContextFile{}
	for _, file := range append(append([]dto.TeamContextFile{}, envelope.FileContext...), envelope.Constraints...) {
		files[file.Path] = file
	}
	covered := map[string]bool{}
	for _, task := range plan.Tasks {
		if task.Purpose == teamDesignDocumentPurpose {
			for _, path := range task.WritePaths {
				covered[path] = true
			}
		}
	}
	for _, path := range append(append([]string{}, envelope.Objectives.BusinessDesignRefs...), envelope.Objectives.TechnicalDesignRefs...) {
		if file, ok := files[path]; ok && file.State == "loaded" {
			continue
		}
		if !covered[path] {
			return &teamDesignCoverageError{}
		}
	}
	return nil
}
