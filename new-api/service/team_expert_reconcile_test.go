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

func expertReconcileFixture(t *testing.T) (expertRuntimeFixture, *dto.TeamExecutionGrant) {
	t.Helper()
	f := newExpertRuntimeFixture(t, "obtain a bounded diagnosis from actual evidence")
	var last *model.TeamIssueAttempt
	for i := 1; i <= 3; i++ {
		last = f.attempt(t, i, "repair", nil, false)
	}
	prepared, err := f.s.ReadRoleBundle(context.Background(), f.owner, f.run.ID, f.task.ID)
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "failed", Summary: "three actual repairs still fail", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: last.ResultDigest, ActualResultRef: "operation:" + last.ResultOperationID}}, Gaps: []dto.TeamRoleGapProposal{{GapKey: "defect", Kind: "bug", MissingItem: "confirmed diagnosis", Impact: "regression fails", NextAction: "obtain bounded diagnosis", ResumeCondition: "repair and regression verified"}}, NextRecipient: model.TeamRoleTechnicalExpert}
	body, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "source-report", body)
	candidate, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.run.ID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, TeamContextService{DB: f.s.DB}, f.owner, candidate)
	run, err := f.s.Read(context.Background(), f.owner, f.run.ID)
	require.NoError(t, err)
	f.run = *run
	task, _ := prepareExpertRuntimeTask(t, f, f.run)
	require.NoError(t, f.s.EnsureExpertClaimForTask(context.Background(), f.owner, f.run.ID, task.ID))
	grant, err := f.s.IssueGrant(context.Background(), f.owner, f.run.ID, task.ID, "client1")
	require.NoError(t, err)
	return f, grant
}

func TestTeamExpertReconcileRequiresActualTerminalAndKeepsUnknown(t *testing.T) {
	f, grant := expertReconcileFixture(t)
	observed, err := f.s.ReconcileExpertClaimsForRun(context.Background(), f.owner, f.run.ID)
	require.NoError(t, err)
	require.Len(t, observed, 1)
	assert.Equal(t, "claimed", observed[0].State)
	assert.Equal(t, "terminal_evidence_required", observed[0].Reason)
	request, err := common.Marshal(map[string]any{"model": grant.Model, "reasoning": map[string]string{"effort": grant.ReasoningEffort}})
	require.NoError(t, err)
	step, err := f.s.ReserveModelStep(context.Background(), f.owner, grant.GrantID, grant.Token, "client1", "expert-step", request, 100)
	require.NoError(t, err)
	require.NoError(t, f.s.BeginModelSend(context.Background(), f.owner, grant.GrantID, grant.Token, "client1", step.ID))
	require.NoError(t, f.s.FinishModelStep(context.Background(), f.owner, step.ID, nil, false, "unknown", 0))
	observed, err = f.s.ReconcileExpertClaimsForRun(context.Background(), f.owner, f.run.ID)
	require.NoError(t, err)
	require.Len(t, observed, 1)
	assert.Equal(t, "claimed", observed[0].State)
	assert.Equal(t, "operations_unresolved", observed[0].Reason)
	require.NoError(t, f.s.FinishModelStep(context.Background(), f.owner, step.ID, nil, true, "failed", 12))
	observed, err = f.s.ReconcileExpertClaimsForRun(context.Background(), f.owner, f.run.ID)
	require.NoError(t, err)
	require.Len(t, observed, 1)
	assert.Equal(t, "failed", observed[0].State)
	var claim model.TeamExpertEscalation
	require.NoError(t, f.s.DB.First(&claim, "id = ?", observed[0].EscalationID).Error)
	assert.Equal(t, step.ID, claim.ResultRef)
	issue, err := f.s.ReadIssue(context.Background(), f.owner, f.issue.ID)
	require.NoError(t, err)
	assert.Equal(t, "open", issue.State)
	assert.Empty(t, issue.ActiveEscalationID)
	_, err = f.s.ReconcileExpertClaimsForRun(context.Background(), TeamOwner{UserID: 2, AnswerUserID: "other"}, f.run.ID)
	requireTeamContextError(t, err, "team_run_not_found")
}

func TestTeamExpertReconcileCanceledOnlyAfterOperationsKnown(t *testing.T) {
	for _, amendment := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "amendment"}[amendment], func(t *testing.T) {
			f, grant := expertReconcileFixture(t)
			op, err := f.s.AdmitToolOperation(context.Background(), f.owner, grant.GrantID, grant.Token, "client1", "diagnostic-operation", "exec", []byte(`{"cmd":"inspect actual environment"}`))
			require.NoError(t, err)
			if amendment {
				receipt := submitTeamTestTurn(t, TeamContextService{DB: f.s.DB}, f.owner, f.run.InputSnapshotID, "amend-turn")
				_, err = f.s.Start(context.Background(), f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: "amend-turn", IdempotencyKey: "amend-request", Input: json.RawMessage(`"change the diagnosis requirement"`), MaxModelSteps: 8, MaxCostQuota: 10000})
			} else {
				err = f.s.Cancel(context.Background(), f.owner, f.run.ID)
			}
			require.NoError(t, err)
			observed, err := f.s.ReconcileExpertClaimsForRun(context.Background(), f.owner, f.run.ID)
			require.NoError(t, err)
			require.Len(t, observed, 1)
			assert.Equal(t, "claimed", observed[0].State)
			assert.Equal(t, "operations_unresolved", observed[0].Reason)
			require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", []byte(`{"exit_code":0,"stdout":"actual process exited"}`), "completed"))
			require.NoError(t, f.s.ReconcileQuiescence(context.Background(), f.owner, f.run.ID, "client1"))
			observed, err = f.s.ReconcileExpertClaimsForRun(context.Background(), f.owner, f.run.ID)
			require.NoError(t, err)
			require.Len(t, observed, 1)
			assert.Equal(t, "canceled", observed[0].State)
			issue, err := f.s.ReadIssue(context.Background(), f.owner, f.issue.ID)
			require.NoError(t, err)
			assert.Empty(t, issue.ActiveEscalationID)
			assert.Equal(t, "open", issue.State)
		})
	}
}
