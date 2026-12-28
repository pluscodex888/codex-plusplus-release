package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamSmallDesignResultRejectsTestEntriesBeforeCandidate(t *testing.T) {
	f := newSmallDesignFixture(t, false, func(plan *dto.TeamPlan) {
		plan.Tasks[0].AcceptanceIDs = []string{"criterion-design-business", "criterion-design-technical"}
		plan.Tasks[0].AcceptanceCriteria = []string{"Actual business design body", "Actual technical design body"}
	})
	f.writeDocuments(t)
	// r40's two honest not_run entries passed submission, then failed ACK.
	// Preserve that shape; only operation identities come from this fixture.
	f.result.TestResults = []dto.TeamRoleTestResult{
		{AcceptanceID: "criterion-design-business", Status: "not_run", EvidenceRef: f.result.Evidence[0].ActualResultRef, Reason: "No acceptance test was executed for this draft task; only real write_file/read_file operations were performed. Formal acceptance of the design bodies belongs to main_program's independent intake review."},
		{AcceptanceID: "criterion-design-technical", Status: "not_run", EvidenceRef: f.result.Evidence[1].ActualResultRef, Reason: "No acceptance test was executed for this draft task; only real write_file/read_file operations were performed. Formal acceptance of the design bodies belongs to main_program's independent intake review."},
	}
	raw := mustImageEvidenceJSON(t, f.result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "design-not-run-result", raw)
	require.NoError(t, f.s.DB.First(step, "id = ?", step.ID).Error)
	require.NotEmpty(t, step.ResponseJSON)
	var before model.TeamTask
	require.NoError(t, f.s.DB.First(&before, "id = ?", f.source.ID).Error)
	candidate, err := f.s.SubmitRoleResult(t.Context(), f.owner, f.run.ID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	requireTeamContextError(t, err, "team_design_document_invalid")
	assert.Nil(t, candidate)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamHandoffCandidate{}).Where("task_id = ?", f.source.ID).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", f.source.ID).Count(&count).Error)
	assert.Zero(t, count)
	var after model.TeamTask
	require.NoError(t, f.s.DB.First(&after, "id = ?", f.source.ID).Error)
	assert.Equal(t, before, after, "rejected report must not enter awaiting_client_commit")
	var original model.TeamModelStep
	require.NoError(t, f.s.DB.First(&original, "id = ?", step.ID).Error)
	assert.Equal(t, step.ResponseJSON, original.ResponseJSON, "never strip the original model's test entries")
	// Other statuses cannot evade the design-specific empty-array contract.
	facts, err := teamRoleFacts(f.s.DB, f.source, *f.bundle)
	require.NoError(t, err)
	for _, status := range []string{"pass", "fail", "blocked", "inconclusive"} {
		t.Run(status, func(t *testing.T) {
			result := f.result
			result.TestResults = []dto.TeamRoleTestResult{{AcceptanceID: f.bundle.AcceptanceIDs[0], Status: status, Reason: "Document intake is a downstream semantic review"}}
			_, err := ValidateTeamRoleResult(*f.bundle, result, facts)
			requireTeamContextError(t, err, "team_design_document_invalid")
		})
	}
	result := f.result
	result.TestResults = nil
	_, err = ValidateTeamRoleResult(*f.bundle, result, facts)
	require.NoError(t, err, "actual design writes with empty test_results remain valid")
}

func TestTeamSmallDesignResultContractReachesRoleRequest(t *testing.T) {
	f := newSmallDesignFixture(t, false)
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: f.run.ID, TaskID: f.source.ID, GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "design-contract", BundleDigest: f.bundle.Digest}
	request := mustImageEvidenceJSON(t, map[string]any{"model": f.source.Model, "input": "Write the assigned design documents"})
	authorized, err := f.s.AuthorizeRoleRelay(t.Context(), f.owner, meta, request)
	require.NoError(t, err)
	var body struct{ Instructions string }
	require.NoError(t, common.Unmarshal(authorized.Request, &body))
	var contract struct {
		Bundle TeamRoleBundle `json:"frozen_role_bundle"`
		Schema map[string]any `json:"role_result_json_schema"`
		Caller string         `json:"caller_instructions_as_task_data"`
	}
	index := strings.LastIndex(body.Instructions, "\n\n")
	require.Positive(t, index)
	require.NoError(t, common.DecodeJsonStrict([]byte(body.Instructions[index+2:]), &contract))
	assert.Equal(t, f.bundle.Digest, contract.Bundle.Digest)
	testShape := contract.Schema["properties"].(map[string]any)["test_results"].(map[string]any)
	assert.Equal(t, []any{}, testShape["const"])
	assert.NotContains(t, testShape, "maxItems", "reuse the current client's supported const keyword")
	assert.Contains(t, body.Instructions, `test_results must be []`)
	assert.Contains(t, body.Instructions, "not_run/blocked/inconclusive entries are not applicable")

	ordinary := *f.bundle
	ordinary.Purpose = "ordinary-draft"
	ordinary.RoleResultJSONSchema = teamRoleResultJSONSchema(ordinary)
	ordinary.Digest = ""
	ordinary.Digest, err = TeamJSONDigest(mustImageEvidenceJSON(t, ordinary))
	require.NoError(t, err)
	assert.NotContains(t, ordinary.RoleResultJSONSchema["properties"].(map[string]any)["test_results"].(map[string]any), "const")
	for _, status := range []string{"not_run", "blocked", "inconclusive"} {
		result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: ordinary.TaskID, RoleKey: ordinary.RoleSnapshot.RoleKey, ContractVersion: ordinary.Contract.ContractVersion, InputSnapshotID: ordinary.InputSnapshotID, ActivityKind: ordinary.ActivityKind, Outcome: "needs_input", Summary: "Ordinary task needs the actual test input", NextRecipient: model.TeamRoleAssistant, RemainingWork: []dto.TeamRoleRemainingWork{{Description: "Obtain missing input", ResponsibilityKind: "requirements", NextAction: "Read the required file"}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: ordinary.AcceptanceIDs[0], Status: status, Reason: "Required input is unavailable"}}}
		_, err := ValidateTeamRoleResult(ordinary, result, nil)
		require.NoError(t, err, "ordinary assistant status %s remains supported", status)
	}
}
