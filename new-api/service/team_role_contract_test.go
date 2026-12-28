package service

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func roleBundleFixture(t *testing.T) TeamRoleBundleInput {
	t.Helper()
	roles := []model.TeamExecutionRole{}
	for _, key := range []string{model.TeamRoleAssistant, model.TeamRoleMainProgram, model.TeamRoleArt, model.TeamRoleRegressionTesting, model.TeamRoleTechnicalExpert} {
		roles = append(roles, model.TeamExecutionRole{RoleKey: key, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "fixture-model", ReasoningEffort: "high"})
	}
	config := model.TeamExecutionConfig{SchemaVersion: 1, TeamID: 1, TemplateID: 2, TemplateKey: "small_elite", TemplateRevision: 1, ExecutionConfigRevision: 1, Roles: roles}
	configJSON, err := common.Marshal(config)
	require.NoError(t, err)
	snapshot := model.TeamExecutionSnapshot{ID: 3, TeamID: 1, UserID: 4, ExecutionConfigRevision: 1, TemplateRevision: 1, ConfigJSON: string(configJSON), Digest: TeamBytesDigest(configJSON)}
	e := dto.TeamContextEnvelope{ProtocolVersion: 1, ClientInstanceID: "client", WorkspaceID: "workspace", WorkspaceEpoch: "epoch", ProjectID: "project", ProjectKey: "project-key", TeamID: "1", SessionID: "session", BranchID: "branch", ClientTurnID: "turn", IdempotencyKey: "context-key", History: dto.TeamContextHistory{Mode: "full", Items: []json.RawMessage{}}, ToolsCapabilities: json.RawMessage(`{"tools":["exec","apply_patch"]}`), WorkspaceManifest: json.RawMessage(`{}`), CurrentGoal: "implement a bounded fix"}
	e.CapabilitiesDigest, err = TeamJSONDigest(e.ToolsCapabilities)
	require.NoError(t, err)
	body, err := common.Marshal(e)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(body)
	require.NoError(t, err)
	receipt := model.TeamContextReceipt{ID: "receipt", OwnerKey: "owner", UserID: 4, AnswerUserID: "answer-user", TeamID: 1, ProjectID: "project", BindingID: "binding", SessionID: "session", WorkspaceEpoch: "epoch", EnvelopeJSON: model.TeamDocument(body), Digest: digest, HistoryJSON: "[]", HistoryBytes: 2}
	run := model.TeamRun{ID: "run", OwnerKey: "owner", UserID: 4, AnswerUserID: "answer-user", TeamID: 1, ProjectID: "project", BindingID: "binding", SessionID: "session", ClientInstanceID: "client", WorkspaceID: "workspace", WorkspaceEpoch: "epoch", CapabilitiesDigest: e.CapabilitiesDigest, InputSnapshotID: "receipt", ConfigSnapshotID: 3, ConfigSnapshotDigest: snapshot.Digest, Version: 1, WorkerEpoch: 1, MaxModelSteps: 10, MaxCostQuota: 1000}
	spec := dto.TeamPlannedTask{TaskKey: "fix", RoleKey: model.TeamRoleMainProgram, Goal: "fix the failing acceptance", AcceptanceCriteria: []string{"regression passes"}, MaxModelSteps: 3, AllowedTools: []string{"exec", "apply_patch"}, WritePaths: []string{"src"}}
	specJSON, err := common.Marshal(spec)
	require.NoError(t, err)
	task := model.TeamTask{ID: "task", RunID: "run", PlanVersion: 1, WorkerEpoch: 1, RoleKey: model.TeamRoleMainProgram, Model: "fixture-model", ReasoningEffort: "high", Specification: model.TeamDocument(specJSON), MaxModelSteps: 3}
	return TeamRoleBundleInput{Run: run, Task: task, Snapshot: snapshot, Context: receipt, ActivityKind: "discovery", AcceptanceIDs: []string{"acceptance1"}, NextAction: "read the relevant source", QuoteRef: "quote1", Deadline: 123456}
}

func TestTeamRoleContractsPreserveAllRoleBoundaries(t *testing.T) {
	for _, key := range []string{model.TeamRoleAssistant, model.TeamRoleMainProgram, model.TeamRoleArt, model.TeamRoleRegressionTesting, model.TeamRoleBusinessArchitecture, model.TeamRoleTechnicalArchitecture, model.TeamRoleTechnicalExpert} {
		contract, err := GetTeamRoleContract(key, model.TeamRoleContractVersion)
		require.NoError(t, err)
		assert.NotEmpty(t, contract.Responsibilities)
		assert.NotEmpty(t, contract.Admission)
		assert.NotEmpty(t, contract.Outputs)
		assert.NotEmpty(t, contract.Prohibitions)
		assert.NotEmpty(t, contract.Acceptance)
		assert.NotEmpty(t, contract.ExitConditions)
	}
	_, err := GetTeamRoleContract(model.TeamRoleMainProgram, "latest")
	require.Error(t, err)
	_, err = GetTeamRoleContract("invented_architect", model.TeamRoleContractVersion)
	require.Error(t, err)
	first, err := GetTeamRoleContract(model.TeamRoleArt, model.TeamRoleContractVersion)
	require.NoError(t, err)
	first.Prohibitions[0] = "tampered"
	second, err := GetTeamRoleContract(model.TeamRoleArt, model.TeamRoleContractVersion)
	require.NoError(t, err)
	assert.NotEqual(t, first.Prohibitions, second.Prohibitions, "callers cannot mutate the versioned registry")
}

func TestTeamRoleBundleMissingImplementationInputsDoesNotBlockDiscovery(t *testing.T) {
	input := roleBundleFixture(t)
	discovery, err := BuildRoleBundle(input)
	require.NoError(t, err)
	assert.True(t, discovery.Ready)
	assert.Equal(t, 3, discovery.RemainingModelSteps)
	input.ActivityKind = "implementation"
	implementation, err := BuildRoleBundle(input)
	require.NoError(t, err)
	assert.False(t, implementation.Ready)
	require.Len(t, implementation.Gaps, 2)
	for _, gap := range implementation.Gaps {
		assert.Equal(t, "assistant", gap.Coordinator)
		assert.Equal(t, "main_program", gap.ResolutionOwner)
		assert.NotEmpty(t, gap.NextAction)
	}
	for _, key := range []string{"accepted_design", "source_code"} {
		input.Inputs = append(input.Inputs, TeamRoleInput{Key: key, Source: key + ".md", Version: "v1", State: "loaded", Body: key, Digest: TeamBytesDigest([]byte(key))})
	}
	ready, err := BuildRoleBundle(input)
	require.NoError(t, err)
	assert.True(t, ready.Ready)
	assert.NotEqual(t, implementation.Digest, ready.Digest)
	input.Inputs[1].Body = "new bytes with old digest"
	_, err = BuildRoleBundle(input)
	require.Error(t, err)
}

func TestTeamAssistantAcceptsIncompleteContextAndOwnsGaps(t *testing.T) {
	input := roleBundleFixture(t)
	input.Task.RoleKey = model.TeamRoleAssistant
	input.Task.Specification = `{"role_key":"assistant"}`
	input.ActivityKind = "implementation"
	input.PendingOperations = []string{"operation:unreconciled"}
	input.AssistantSubstitutionReason = "bounded_assist"
	input.AssistantSubstitutionEvidence = "assistant owns the coordination gap"
	bundle, err := BuildRoleBundle(input)
	require.NoError(t, err)
	assert.True(t, bundle.Ready, "assistant must accept a coordination assignment while context is incomplete")
	gapKeys := map[string]bool{}
	for _, gap := range bundle.Gaps {
		gapKeys[gap.GapKey] = true
		assert.Equal(t, model.TeamRoleAssistant, gap.Coordinator)
		assert.NotEmpty(t, gap.NextAction)
		assert.NotEmpty(t, gap.ResumeCondition)
	}
	assert.True(t, gapKeys["input:project_state"], "missing project state remains an owned gap")
	assert.True(t, gapKeys["input:in_flight_operations"], "missing operation snapshot remains an owned gap")
	assert.True(t, gapKeys["execution_operations"], "in-flight work remains an owned gap")
}

func TestNonAssistantPendingOperationsKeepTheHardExecutionGate(t *testing.T) {
	input := roleBundleFixture(t)
	input.PendingOperations = []string{"operation:unreconciled"}
	bundle, err := BuildRoleBundle(input)
	require.NoError(t, err)
	assert.False(t, bundle.Ready)
	var found bool
	for _, gap := range bundle.Gaps {
		if gap.GapKey == "execution_readiness" {
			found = true
		}
	}
	assert.True(t, found, "non-assistant behavior keeps the existing hard readiness gap")
}

func TestTeamRoleBundleRejectsStaleForeignAndExpandedInputs(t *testing.T) {
	for _, change := range []func(*TeamRoleBundleInput){
		func(i *TeamRoleBundleInput) { i.Context.OwnerKey = "other-owner" },
		func(i *TeamRoleBundleInput) { i.Context.BindingID = "other-workspace" },
		func(i *TeamRoleBundleInput) { i.Task.WorkerEpoch++ },
		func(i *TeamRoleBundleInput) { i.Snapshot.ConfigJSON += " " },
		func(i *TeamRoleBundleInput) { i.Task.Model = "more-expensive-model" },
		func(i *TeamRoleBundleInput) { i.Task.ReasoningEffort = "max" },
		func(i *TeamRoleBundleInput) {
			i.Task.Specification = `{"role_key":"main_program","allowed_tools":["production_admin"]}`
		},
	} {
		input := roleBundleFixture(t)
		change(&input)
		_, err := BuildRoleBundle(input)
		require.Error(t, err)
	}
	input := roleBundleFixture(t)
	input.Task.RoleKey = model.TeamRoleArt
	input.Task.Specification = `{"role_key":"art","allowed_tools":["exec"]}`
	_, err := BuildRoleBundle(input)
	requireTeamContextError(t, err, "team_role_tool_denied")
	input = roleBundleFixture(t)
	input.Task.RoleKey = model.TeamRoleAssistant
	input.Task.Specification = `{"role_key":"assistant"}`
	input.ActivityKind = "implementation"
	_, err = BuildRoleBundle(input)
	requireTeamContextError(t, err, "team_assistant_substitution_denied")
}

func TestTeamRoleResultNeedsRealToolEvidenceAndNeverCompletesProject(t *testing.T) {
	bundle, err := BuildRoleBundle(roleBundleFixture(t))
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: bundle.TaskID, RoleKey: bundle.RoleSnapshot.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "actual regression executed", Evidence: []dto.TeamRoleEvidence{{Source: "tool-journal", Version: "commit1", ActualResultRef: "operation1"}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "acceptance1", Status: "pass", EvidenceRef: "operation1"}}, NextRecipient: "regression_testing"}
	_, err = ValidateTeamRoleResult(*bundle, result, nil)
	require.Error(t, err, "model citation cannot manufacture a journal record")
	fact := TeamRoleEvidenceFact{TaskID: bundle.TaskID, InputSnapshotID: bundle.InputSnapshotID, Ref: "operation1", Source: "tool-journal", Version: "commit1", Kind: "tool_result", State: "unknown", AcceptanceIDs: []string{"acceptance1"}}
	_, err = ValidateTeamRoleResult(*bundle, result, []TeamRoleEvidenceFact{fact})
	require.Error(t, err, "unknown tool outcome cannot pass")
	fact.State = "completed"
	_, err = ValidateTeamRoleResult(*bundle, result, []TeamRoleEvidenceFact{fact})
	require.Error(t, err, "tool process completion alone is not an acceptance pass")
	fact.TestOutcome = "pass"
	accepted, err := ValidateTeamRoleResult(*bundle, result, []TeamRoleEvidenceFact{fact})
	require.NoError(t, err)
	assert.True(t, accepted.DeliveryAccepted)
	assert.False(t, accepted.TaskComplete)
	assert.False(t, accepted.ProjectComplete)
	assert.Equal(t, "main_program", accepted.Responsibility.ExecutionOwner, "report never transfers ownership")
	_, err = DecodeTeamRoleResult([]byte(`{"schema_version":1,"owner":"technical_expert","state":"completed"}`))
	require.Error(t, err)
}

func TestTeamRoleResultGapsKeepAssistantAndRealFallbackOwner(t *testing.T) {
	bundle, err := BuildRoleBundle(roleBundleFixture(t))
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: bundle.TaskID, RoleKey: bundle.RoleSnapshot.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "needs_decision", Summary: "interface mismatch needs a single accepted contract", Gaps: []dto.TeamRoleGapProposal{{GapKey: "interface1", Kind: "interface", MissingItem: "accepted API contract", Impact: "integration cannot be accepted", ProposedResolutionOwner: "imaginary_admin", NextAction: "compare both implementations and publish the accepted interface", ResumeCondition: "both consumers accept the same interface"}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "acceptance1", Status: "blocked", Reason: "interface is undecided"}}}
	accepted, err := ValidateTeamRoleResult(*bundle, result, nil)
	require.NoError(t, err)
	require.Len(t, accepted.Gaps, 1)
	assert.Equal(t, "assistant", accepted.Gaps[0].Coordinator)
	assert.Equal(t, "main_program", accepted.Gaps[0].ResolutionOwner)
	assert.Equal(t, "open", accepted.Gaps[0].State)
	assert.False(t, accepted.ProjectComplete)
	owner, err := ResolveTeamResponsibility(model.TeamExecutionConfig{Roles: []model.TeamExecutionRole{{RoleKey: "assistant"}, {RoleKey: "main_program"}, {RoleKey: "regression_testing"}}}, "interface", "resolve the API version")
	require.NoError(t, err)
	assert.Equal(t, "technical_architecture", owner.ActingFor)
	assert.Equal(t, "main_program", owner.ExecutionOwner)
	result.Gaps[0].NextAction = ""
	_, err = ValidateTeamRoleResult(*bundle, result, nil)
	require.Error(t, err, "no unowned or actionless exit")
}

func TestInitialDecompositionResultRequiresValidatedBlueprintCandidate(t *testing.T) {
	base, err := BuildRoleBundle(roleBundleFixture(t))
	require.NoError(t, err)
	bundle := *base
	bundle.Purpose = teamInitialDecomposition
	bundle.RoleSnapshot.RoleKey = model.TeamRoleTechnicalExpert
	bundle.Contract, err = GetTeamRoleContract(model.TeamRoleTechnicalExpert, model.TeamRoleContractVersion)
	require.NoError(t, err)
	bundle.AvailableRoles = []string{model.TeamRoleAssistant, model.TeamRoleMainProgram, model.TeamRoleRegressionTesting, model.TeamRoleTechnicalExpert}
	bundle.Digest = ""
	bundleBytes, err := common.Marshal(bundle)
	require.NoError(t, err)
	bundle.Digest, err = TeamJSONDigest(bundleBytes)
	require.NoError(t, err)

	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: bundle.TaskID, RoleKey: model.TeamRoleTechnicalExpert, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "initial decomposition", NextRecipient: model.TeamRoleAssistant, Evidence: []dto.TeamRoleEvidence{{Source: "tool-journal", Version: "commit1", ActualResultRef: "operation1"}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "acceptance1", Status: "pass", EvidenceRef: "operation1"}}}
	fact := TeamRoleEvidenceFact{TaskID: bundle.TaskID, InputSnapshotID: bundle.InputSnapshotID, Ref: "operation1", Source: "tool-journal", Version: "commit1", Kind: "tool_result", State: "completed", TestOutcome: "pass", AcceptanceIDs: []string{"acceptance1"}}
	_, err = ValidateTeamRoleResult(bundle, result, []TeamRoleEvidenceFact{fact})
	requireTeamContextError(t, err, "team_decomposition_baseline_invalid")

	candidate := dto.TeamDecompositionBaseline{SchemaVersion: 1, State: "candidate", ProjectID: bundle.ProjectID, BlueprintID: "blueprint-1", Revision: 1, Boundaries: []dto.TeamDecompositionBoundary{{BoundaryID: "boundary-1", Name: "web and API", Surfaces: []string{"web", "api"}, Scope: "shared request contract"}}, Tasks: []dto.TeamDecompositionTask{{TaskID: "task-1", Goal: "define the initial implementation boundary", ExecutionOwner: model.TeamRoleTechnicalExpert, AcceptanceOwner: model.TeamRoleAssistant, InputRefs: []string{"context:receipt"}, OutputRefs: []string{"blueprint"}, InterfaceContract: "versioned handoff contract", AcceptanceIDs: []string{"acceptance1"}, NextAction: "return to assistant"}}, BudgetEstimate: "bounded expert pass", NextAction: "assistant submits the normal closure-complete plan"}
	digestCandidate := candidate
	digestCandidate.Digest = ""
	digestBytes, err := common.Marshal(digestCandidate)
	require.NoError(t, err)
	candidate.Digest, err = TeamJSONDigest(digestBytes)
	require.NoError(t, err)
	result.DecompositionBaseline = &candidate
	accepted, err := ValidateTeamRoleResult(bundle, result, []TeamRoleEvidenceFact{fact})
	require.NoError(t, err)
	assert.True(t, accepted.DeliveryAccepted)
}
