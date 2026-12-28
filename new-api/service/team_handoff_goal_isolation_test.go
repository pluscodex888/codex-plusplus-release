package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamPlanAckCannotReplaceCurrentGoal(t *testing.T) {
	for _, changed := range []bool{false, true} {
		name := "legacy_unchanged"
		if changed {
			name = "changed_current_goal"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, contexts, owner, _, receipt := teamRunFixture(t)
			accepted, _ := startTeamRun(t, s, owner, receipt)
			candidate, err := s.ProposePlan(ctx, owner, accepted.RunID, accepted.Version, simpleTeamPlan(receipt.SnapshotID))
			require.NoError(t, err)
			before, err := s.Read(ctx, owner, accepted.RunID)
			require.NoError(t, err)
			local := objectiveCandidateEnvelope(t, contexts, owner, candidate)
			require.Zero(t, local.Objectives.Revision)
			if changed {
				local.CurrentGoal = "Unrelated goal inserted by a plan ACK"
			}
			committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, local))
			require.NoError(t, err, "a context receipt alone is not execution authorization")
			err = s.AcceptPlan(ctx, owner, accepted.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID)
			if changed {
				requireTeamContextError(t, err, "team_handoff_conflict")
				after, readErr := s.Read(ctx, owner, accepted.RunID)
				require.NoError(t, readErr)
				require.Equal(t, *before, *after)
				var count int64
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", accepted.RunID).Count(&count).Error)
				require.Zero(t, count)
				require.NoError(t, s.DB.First(candidate, "id = ?", candidate.ID).Error)
				require.Equal(t, "proposed", candidate.State)
			} else {
				require.NoError(t, err)
				after, readErr := s.Read(ctx, owner, accepted.RunID)
				require.NoError(t, readErr)
				require.Equal(t, committed.SnapshotID, after.InputSnapshotID)
				require.Equal(t, before.GoalAnchorDigest, after.GoalAnchorDigest)
			}
		})
	}
}

// Uses the actual reserve/send/complete, tool journal and role submission paths.
// No task/result state is patched into a supposedly accepted handoff.
func goalHandoffCandidate(t *testing.T) (TeamRunService, TeamContextService, TeamOwner, *model.TeamHandoffCandidate) {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, e, receipt, accepted)
	var task model.TeamTask
	require.NoError(t, s.DB.First(&task, "run_id = ? AND task_key = ?", accepted.RunID, "code").Error)
	grant, err := s.IssueGrant(ctx, owner, accepted.RunID, task.ID, "client1")
	require.NoError(t, err)
	op := teamRecordedTestOperation(t, s, owner, grant, "original-self-test")
	prepared, err := s.ReadRoleBundle(ctx, owner, accepted.RunID, task.ID)
	require.NoError(t, err)
	bundle := prepared.Bundle
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Original completed test evidence", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	body, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, "original-role-result", body)
	candidate, err := s.SubmitRoleResult(ctx, owner, accepted.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
	require.NoError(t, err)
	return s, contexts, owner, candidate
}

func TestTeamRoleAckCannotReplaceFrozenGoals(t *testing.T) {
	for _, mutation := range []string{"legacy_unchanged", "current_goal", "objective_projection"} {
		t.Run(mutation, func(t *testing.T) {
			ctx := context.Background()
			s, contexts, owner, candidate := goalHandoffCandidate(t)
			before, err := s.Read(ctx, owner, candidate.RunID)
			require.NoError(t, err)
			var originalBundle model.TeamRoleBundleRecord
			var originalOp model.TeamToolOperation
			var originalStep model.TeamModelStep
			require.NoError(t, s.DB.First(&originalBundle, "task_id = ?", candidate.TaskID).Error)
			require.NoError(t, s.DB.First(&originalOp, "task_id = ?", candidate.TaskID).Error)
			require.NoError(t, s.DB.First(&originalStep, "task_id = ?", candidate.TaskID).Error)
			local := objectiveCandidateEnvelope(t, contexts, owner, candidate)
			if mutation == "current_goal" {
				local.CurrentGoal = "Unrelated goal inserted by role ACK"
			} else if mutation == "objective_projection" {
				local.Objectives = dto.TeamObjectiveContext{SchemaVersion: 1, Revision: 1, LongTerm: "Invented objective", MidTerm: "Unapproved milestone", ShortTerm: "Unapproved task"}
				raw, marshalErr := common.Marshal(local.Objectives)
				require.NoError(t, marshalErr)
				local.Objectives.Digest, err = TeamJSONDigest(raw)
				require.NoError(t, err)
			}
			committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, local))
			require.NoError(t, err)
			err = s.AcceptHandoff(ctx, owner, candidate.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID)
			var task model.TeamTask
			require.NoError(t, s.DB.First(&task, "id = ?", candidate.TaskID).Error)
			if mutation == "legacy_unchanged" {
				require.NoError(t, err)
				require.Equal(t, "handed_off", task.State, "ACK is not semantic acceptance")
			} else {
				requireTeamContextError(t, err, "team_handoff_conflict")
				after, readErr := s.Read(ctx, owner, candidate.RunID)
				require.NoError(t, readErr)
				require.Equal(t, *before, *after, "snapshot, anchor, version, epoch and journal stay unchanged")
				require.Equal(t, "awaiting_client_commit", task.State)
				var review model.TeamTask
				require.NoError(t, s.DB.First(&review, "run_id = ? AND task_key = ?", candidate.RunID, "test").Error)
				require.Equal(t, "pending", review.State)
				require.NoError(t, s.DB.First(candidate, "id = ?", candidate.ID).Error)
				require.Equal(t, "proposed", candidate.State)
			}
			var bundle model.TeamRoleBundleRecord
			var op model.TeamToolOperation
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&bundle, "id = ?", originalBundle.ID).Error)
			require.NoError(t, s.DB.First(&op, "id = ?", originalOp.ID).Error)
			require.NoError(t, s.DB.First(&step, "id = ?", originalStep.ID).Error)
			require.Equal(t, originalBundle, bundle)
			require.Equal(t, originalOp, op, "original tool identity, request and result are preserved")
			require.Equal(t, originalStep, step)
		})
	}
}

func TestTeamGoalAmendmentUsesNewTurnAndFencesOldHandoff(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, candidate := goalHandoffCandidate(t)
	before, err := s.Read(ctx, owner, candidate.RunID)
	require.NoError(t, err)
	base, err := contexts.Read(ctx, owner, before.InputSnapshotID)
	require.NoError(t, err)
	var local dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &local))
	local.BaseContextReceiptID, local.BaseDigest = base.ID, base.Digest
	local.IdempotencyKey, local.ClientTurnID = "actual-user-amendment-context", "actual-user-amendment"
	local.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	local.CurrentGoal = "Original project with the user's additional acceptance requirement"
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, local))
	require.NoError(t, err)
	request := dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: local.ClientTurnID, IdempotencyKey: "actual-user-amendment-start", Input: json.RawMessage(`"Also verify the additional requirement"`), MaxModelSteps: 8, MaxCostQuota: 10000}
	amended, err := s.Start(ctx, owner, request)
	require.NoError(t, err)
	require.True(t, amended.Amendment)
	require.Equal(t, candidate.RunID, amended.RunID)
	after, err := s.Read(ctx, owner, candidate.RunID)
	require.NoError(t, err)
	require.Equal(t, before.Version+1, after.Version)
	require.Equal(t, before.WorkerEpoch+1, after.WorkerEpoch)
	require.Equal(t, receipt.SnapshotID, after.InputSnapshotID)
	anchor, err := teamGoalAnchorDigest(local)
	require.NoError(t, err)
	require.Equal(t, anchor, after.GoalAnchorDigest)
	require.NotEqual(t, before.GoalAnchorDigest, after.GoalAnchorDigest)
	var turn model.TeamRunTurn
	require.NoError(t, s.DB.First(&turn, "id = ?", after.LatestTurnID).Error)
	require.Equal(t, string(request.Input), string(turn.InputJSON))
	var active int64
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", after.ID, "active").Count(&active).Error)
	require.Zero(t, active)
	err = s.AcceptHandoff(ctx, owner, candidate.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID)
	requireTeamContextError(t, err, "team_handoff_conflict")
	unchanged, err := s.Read(ctx, owner, after.ID)
	require.NoError(t, err)
	require.Equal(t, *after, *unchanged)
}
