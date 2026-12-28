package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func submitTeamTestTurn(t *testing.T, contexts TeamContextService, owner TeamOwner, baseID, turnID string) *dto.TeamContextReceipt {
	t.Helper()
	base, err := contexts.Read(context.Background(), owner, baseID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = base.ID, base.Digest
	envelope.ClientTurnID, envelope.IdempotencyKey = turnID, "context-"+turnID
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	receipt, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	return receipt
}

func TestTeamRolePreparedSiblingSurvivesActualACKButNotAmendment(t *testing.T) {
	s, contexts, owner, _, receipt := teamRunFixture(t)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	sibling := plan.Tasks[0]
	sibling.TaskKey, sibling.Goal = "independent-code", "implement the independent accepted component"
	sibling.MaxModelSteps = 2
	plan.Tasks = append(plan.Tasks, sibling)
	candidate, err := s.ProposePlan(context.Background(), owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var tasks []model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND state = ?", accepted.RunID, "ready").Order("task_key").Find(&tasks).Error)
	require.Len(t, tasks, 2)
	firstBundle := freezeTeamTestBundle(t, s, owner, tasks[0])
	secondBundle := freezeTeamTestBundle(t, s, owner, tasks[1])
	preparedBeforeACK, err := s.ReadRoleBundle(context.Background(), owner, accepted.RunID, tasks[1].ID)
	require.NoError(t, err)
	var latestReceipt *dto.TeamContextReceipt
	for i, task := range tasks {
		bundle := firstBundle
		if i == 1 {
			bundle = secondBundle
		}
		prepared, e := s.ReadRoleBundle(context.Background(), owner, accepted.RunID, task.ID)
		require.NoError(t, e)
		assert.Equal(t, bundle.Digest, prepared.Bundle.Digest)
		if i == 1 {
			assert.NotEqual(t, prepared.Run.InputSnapshotID, prepared.Bundle.InputSnapshotID)
			requireTeamContextError(t, preparedBeforeACK.ValidateLocked(s.DB, prepared.Run, prepared.Task), "team_role_bundle_conflict")
		}
		grant, e := s.IssueGrant(context.Background(), owner, accepted.RunID, task.ID, "client1")
		require.NoError(t, e)
		assert.Equal(t, bundle.Digest, grant.BundleDigest)
		renewed, e := s.RenewGrant(context.Background(), owner, accepted.RunID, grant.GrantID, grant.Token, "client1")
		require.NoError(t, e)
		assert.Equal(t, bundle.Digest, renewed.BundleDigest)
		op := teamRecordedTestOperation(t, s, owner, grant, "verify-"+task.TaskKey)
		result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "actual isolated component self-test passed", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
		body, e := common.Marshal(result)
		require.NoError(t, e)
		step := teamCompletedJSONStep(t, s, owner, grant, "report-"+task.TaskKey, body)
		candidate, e = s.SubmitRoleResult(context.Background(), owner, accepted.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
		require.NoError(t, e)
		assert.Equal(t, prepared.Run.InputSnapshotID, candidate.BaseReceiptID, "handoff merges into the current receipt while execution inputs remain frozen")
		latestReceipt = commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	}
	amendmentReceipt := submitTeamTestTurn(t, contexts, owner, latestReceipt.SnapshotID, "amend-turn")
	_, err = s.Start(context.Background(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: amendmentReceipt.SnapshotID, ClientTurnID: "amend-turn", IdempotencyKey: "amend-request", Input: json.RawMessage(`"change the accepted requirement"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	_, err = s.ReadRoleBundle(context.Background(), owner, accepted.RunID, tasks[1].ID)
	requireTeamContextError(t, err, "team_role_bundle_conflict")
}
