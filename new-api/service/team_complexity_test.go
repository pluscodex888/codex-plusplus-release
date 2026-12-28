package service

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func complexityAssessment(outcome string) *dto.TeamComplexityAssessment {
	return &dto.TeamComplexityAssessment{
		Outcome:             outcome,
		FrontendBackend:     "web client plus API service, loaded from the current context",
		Coupling:            "shared protocol and persisted project state are referenced",
		TechnicalDifficulty: "permission and cross-component consistency need verification",
		KnownUnknowns:       "runtime dependency versions still need a read-only check",
		EvidenceRefs:        []string{"context:receipt", "file:src/app.go"},
		Reason:              "the routing decision is tied to loaded project evidence",
		NextAction:          "keep an owner on the next evidence or decomposition step",
	}
}

func initialDecompositionTask() dto.TeamPlannedTask {
	return dto.TeamPlannedTask{
		TaskKey:            "initial-decomposition",
		RoleKey:            model.TeamRoleTechnicalExpert,
		Purpose:            teamInitialDecomposition,
		Goal:               "produce a bounded decomposition baseline",
		ActivityKind:       "discovery",
		InputRefs:          []string{"context:receipt"},
		AcceptanceCriteria: []string{"record stable task boundaries and evidence"},
		MaxModelSteps:      2,
		EscalationReason:   "verified cross-boundary complexity",
	}
}

func complexityEnvelope(content string) dto.TeamContextEnvelope {
	return dto.TeamContextEnvelope{
		Handoff:           dto.TeamContextHandoff{Content: content},
		ToolsCapabilities: []byte(`{"tools":[]}`),
	}
}

func TestHeavyComplexityRoutingRequiresEvidenceAndExpertPurpose(t *testing.T) {
	config := model.TeamExecutionConfig{TemplateKey: model.TeamTemplateHeavy}
	available := map[string]bool{"context:receipt": true, "file:src/app.go": true}
	envelope := complexityEnvelope(`{"schema_version":1}`)

	routine := dto.TeamPlan{Version: 1, Action: "create", ComplexityAssessment: complexityAssessment(teamComplexityRoutine), Tasks: []dto.TeamPlannedTask{{TaskKey: "discover", RoleKey: model.TeamRoleAssistant, Goal: "read inputs", ActivityKind: "discovery", InputRefs: []string{"context:receipt"}, AcceptanceCriteria: []string{"record facts"}, MaxModelSteps: 1}}}
	require.NoError(t, validateTeamComplexityRouting(routine, config, envelope, "receipt", available))
	routineWithExpert := routine
	routineWithExpert.Tasks = []dto.TeamPlannedTask{initialDecompositionTask()}
	requireTeamContextError(t, validateTeamComplexityRouting(routineWithExpert, config, envelope, "receipt", available), "team_expert_not_needed")
	rogueAssessment := routine
	rogueAssessment.Tasks = append([]dto.TeamPlannedTask(nil), routine.Tasks...)
	rogueAssessment.Tasks[0].ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	requireTeamContextError(t, validateTeamComplexityRouting(rogueAssessment, config, envelope, "receipt", available), "team_plan_invalid")

	needsEvidence := routine
	needsEvidence.ComplexityAssessment = complexityAssessment(teamComplexityNeedsEvidence)
	needsEvidence.Tasks = []dto.TeamPlannedTask{{TaskKey: "collect", RoleKey: model.TeamRoleAssistant, Goal: "collect missing inputs", ActivityKind: "discovery", InputRefs: []string{"context:receipt"}, AcceptanceCriteria: []string{"record missing evidence"}, MaxModelSteps: 1}}
	require.NoError(t, validateTeamComplexityRouting(needsEvidence, config, envelope, "receipt", available))

	complex := routine
	complex.ComplexityAssessment = complexityAssessment(teamComplexityComplex)
	complex.Tasks = []dto.TeamPlannedTask{initialDecompositionTask()}
	require.NoError(t, validateTeamComplexityRouting(complex, config, envelope, "receipt", available))
	require.NoError(t, ValidateTeamPlanClosure(complex), "the bounded first expert plan is exempt from the normal final-handoff closure")
	complexWithDependentTask := complex
	complexWithDependentTask.Tasks = append(append([]dto.TeamPlannedTask(nil), complex.Tasks...), dto.TeamPlannedTask{TaskKey: "premature", RoleKey: model.TeamRoleMainProgram, Goal: "implement before blueprint", ActivityKind: "implementation", InputRefs: []string{"context:receipt"}, AcceptanceCriteria: []string{"must not dispatch"}, MaxModelSteps: 1})
	requireTeamContextError(t, validateTeamComplexityRouting(complexWithDependentTask, config, envelope, "receipt", available), "team_expert_task_invalid")
	requireTeamContextError(t, ValidateTeamPlanClosure(complexWithDependentTask), "team_plan_incomplete")

	missingEvidence := complex
	missingEvidence.ComplexityAssessment = complexityAssessment(teamComplexityComplex)
	missingEvidence.ComplexityAssessment.EvidenceRefs = []string{"file:not-loaded.go"}
	requireTeamContextError(t, validateTeamComplexityRouting(missingEvidence, config, envelope, "receipt", available), "team_complexity_evidence_required")
}

func TestHeavyComplexityRoutingDoesNotRepeatConfirmedBaseline(t *testing.T) {
	config := model.TeamExecutionConfig{TemplateKey: model.TeamTemplateHeavy}
	available := map[string]bool{"context:receipt": true}
	envelope := complexityEnvelope(`{"schema_version":1,"decomposition_baseline":{"state":"confirmed","blueprint_id":"bp-1","revision":1,"digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`)
	plan := dto.TeamPlan{Version: 1, Action: "create", ComplexityAssessment: complexityAssessment(teamComplexityComplex), Tasks: []dto.TeamPlannedTask{initialDecompositionTask()}}
	requireTeamContextError(t, validateTeamComplexityRouting(plan, config, envelope, "receipt", available), "team_decomposition_duplicate")

	plan.Tasks = nil
	plan.ComplexityAssessment = nil
	require.NoError(t, validateTeamComplexityRouting(plan, config, envelope, "receipt", available))
}

func TestInitialDecompositionIsHeavyOnly(t *testing.T) {
	config := model.TeamExecutionConfig{TemplateKey: model.TeamTemplateSmallElite}
	plan := dto.TeamPlan{Version: 1, Action: "create", ComplexityAssessment: complexityAssessment(teamComplexityComplex), Tasks: []dto.TeamPlannedTask{initialDecompositionTask()}}
	requireTeamContextError(t, validateTeamComplexityRouting(plan, config, complexityEnvelope(`{"schema_version":1}`), "receipt", map[string]bool{"context:receipt": true, "file:src/app.go": true}), "team_expert_purpose_invalid")
}
