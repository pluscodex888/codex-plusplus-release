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

type commandJournalFixture struct {
	s          TeamRunService
	owner      TeamOwner
	run        model.TeamRun
	op         model.TeamToolOperation
	binding    dto.TeamCommandTestBinding
	facts      dto.TeamCommandTestFacts
	source     model.TeamTask
	submission model.TeamRoleSubmission
}

// Explicit synthetic historical SQL authority. There is deliberately no native
// launch or enabled admission: the test exercises durable result collection,
// not the still-unimplemented command-test execution gate.
func newCommandJournalFixture(t *testing.T) commandJournalFixture {
	return newCommandJournalFixtureHistory(t, true)
}

// Admission tests initialize source history only. An immutable reviewer start
// must never be manufactured and then deleted merely to prepare a fresh test.
func newCommandJournalFixtureHistory(t *testing.T, includeReviewerHistory bool) commandJournalFixture {
	t.Helper()
	s, _, owner, e, receipt := teamRunFixture(t)
	started, _ := startTeamRun(t, s, owner, receipt)
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", started.RunID).Error)
	b, facts := commandTestContractFixture(t)
	b.RunID, b.OwnerKey, b.ProjectID = run.ID, run.OwnerKey, run.ProjectID
	b.ClientInstanceID, b.WorkspaceID, b.WorkspaceEpoch = run.ClientInstanceID, run.WorkspaceID, run.WorkspaceEpoch
	b.PlanVersion, b.WorkerEpoch = run.Version, run.WorkerEpoch
	b.InputSnapshotID, b.Spec.ContextReceiptID = receipt.SnapshotID, receipt.SnapshotID
	e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: b.Spec.Path, State: "loaded", Body: b.Spec.Body, Digest: b.Spec.SHA256})
	encoded := commandTestContractJSON(t, e)
	contextDigest, err := TeamJSONDigest(encoded)
	require.NoError(t, err)
	receipt.Digest = contextDigest
	require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", receipt.SnapshotID).Updates(map[string]any{"envelope_json": model.TeamDocument(encoded), "digest": receipt.Digest}).Error)
	plan := dto.TeamPlannedTask{TaskKey: "review", RoleKey: b.ReviewerRoleKey, AllowedTools: []string{TeamCommandTestTool}, InputRefs: []string{b.Spec.InputRef}, InputBindings: []dto.TeamPlannedInputBinding{{Key: b.Spec.InputKey, Ref: b.Spec.InputRef}}}
	review := model.TeamTask{ID: b.TaskID, RunID: run.ID, TaskKey: "review", RoleKey: b.ReviewerRoleKey, State: "running", PlanVersion: b.PlanVersion, WorkerEpoch: b.WorkerEpoch, Specification: model.TeamDocument(commandTestContractJSON(t, plan))}
	source := model.TeamTask{ID: b.Source.TaskID, RunID: run.ID, TaskKey: "source", RoleKey: b.Source.RoleKey, State: "handed_off", PlanVersion: b.PlanVersion, WorkerEpoch: b.WorkerEpoch, AcceptanceOwner: b.ReviewerRoleKey, Specification: model.TeamDocument(`{}`)}
	grant := model.TeamGrant{ID: b.GrantID, RunID: run.ID, TaskID: review.ID, RunVersion: b.PlanVersion, WorkerEpoch: b.WorkerEpoch, State: "revoked", ExpiresAt: b.GrantExpiresAtMS / 1000}
	sourceGrant := grant
	sourceGrant.ID, sourceGrant.TaskID = common.GetUUID(), source.ID
	sourceGrant.TokenHash, grant.TokenHash = TeamBytesDigest([]byte("source-fixture")), TeamBytesDigest([]byte("review-fixture"))
	sourceResult := commandTestContractJSON(t, map[string]any{"success": true, "artifacts": []map[string]string{{"path": b.Source.Path, "digest": b.Source.SHA256, "state": "completed"}}})
	sourceDigest, err := TeamJSONDigest(sourceResult)
	require.NoError(t, err)
	sourceOperation := model.TeamToolOperation{ID: b.Source.OperationID, RunID: run.ID, TaskID: source.ID, GrantID: sourceGrant.ID, OperationKey: "source", ToolName: "read_file", State: "completed", ResultJSON: model.TeamDocument(sourceResult), ResultDigest: sourceDigest}
	role := dto.TeamRoleResult{SchemaVersion: 1, TaskID: source.ID, RoleKey: source.RoleKey, Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: b.Source.ArtifactRef, Digest: b.Source.SHA256, Status: "draft", AcceptanceIDs: []string{"function"}}}}
	roleRaw := commandTestContractJSON(t, role)
	b.Source.ResultDigest, err = TeamJSONDigest(roleRaw)
	require.NoError(t, err)
	source.ResultDigest = b.Source.ResultDigest
	candidate := model.TeamHandoffCandidate{ID: common.GetUUID(), RunID: run.ID, TaskID: source.ID, Kind: "role_result", State: "accepted", CommittedReceiptID: b.Source.ReceiptID, Content: model.TeamDocument(e.Handoff.Content), FileDigest: e.Handoff.FileDigest, PayloadDigest: e.Handoff.PayloadDigest}
	var sourceReceipt model.TeamContextReceipt
	require.NoError(t, s.DB.First(&sourceReceipt, "id = ?", receipt.SnapshotID).Error)
	sourceReceipt.ID, sourceReceipt.IdempotencyKey = common.GetUUID(), "source-original-context"
	sourceBundle := TeamRoleBundle{SchemaVersion: 1, RunID: run.ID, TaskID: source.ID, ProjectID: run.ProjectID, InputSnapshotID: sourceReceipt.ID, InputDigest: receipt.Digest, WorkspaceEpoch: run.WorkspaceEpoch, Ready: true, AcceptanceIDs: []string{"function"}, RoleSnapshot: model.TeamExecutionRole{RoleKey: source.RoleKey}}
	freeze := func(bundle TeamRoleBundle) model.TeamRoleBundleRecord {
		bundle.Digest, err = TeamJSONDigest(commandTestContractJSON(t, bundle))
		require.NoError(t, err)
		return model.TeamRoleBundleRecord{ID: common.GetUUID(), RunID: run.ID, TaskID: bundle.TaskID, InputSnapshotID: bundle.InputSnapshotID, RunVersion: b.PlanVersion, WorkerEpoch: b.WorkerEpoch, Digest: bundle.Digest, Content: model.TeamDocument(commandTestContractJSON(t, bundle))}
	}
	sourceRow := freeze(sourceBundle)
	b.Source.BundleDigest = sourceRow.Digest
	submission := model.TeamRoleSubmission{ID: b.Source.SubmissionID, RunID: run.ID, TaskID: source.ID, BundleID: sourceRow.ID, ModelStepID: common.GetUUID(), ResultDigest: b.Source.ResultDigest, ResultJSON: model.TeamDocument(roleRaw), CandidateID: candidate.ID, State: "locally_committed"}
	bundle := TeamRoleBundle{SchemaVersion: 1, RunID: run.ID, TaskID: review.ID, ProjectID: run.ProjectID, InputSnapshotID: receipt.SnapshotID, InputDigest: receipt.Digest, WorkspaceEpoch: run.WorkspaceEpoch, Deadline: b.TaskDeadlineMS / 1000, Ready: true, AllowedTools: []string{TeamCommandTestTool}, RoleSnapshot: model.TeamExecutionRole{RoleKey: review.RoleKey}, Inputs: []TeamRoleInput{{Key: b.Spec.InputKey, Source: b.Spec.InputRef, State: "loaded", Version: receipt.Digest, Digest: b.Spec.SHA256, Body: b.Spec.Body}}, ReviewTargets: []TeamRoleReviewTarget{{TaskID: source.ID, SubmissionID: submission.ID, ResultDigest: submission.ResultDigest}}}
	reviewRow := freeze(bundle)
	b.BundleDigest = reviewRow.Digest
	var committed model.TeamContextReceipt
	require.NoError(t, s.DB.First(&committed, "id = ?", receipt.SnapshotID).Error)
	committed.ID, committed.IdempotencyKey = b.Source.ReceiptID, "command-source-ack"
	args := dto.TeamCommandTestArgs{PolicyDigest: b.PolicyDigest, SpecPath: b.Spec.Path, SpecSHA256: b.Spec.SHA256, SubmissionID: b.Source.SubmissionID}
	requestRaw, bindingRaw := commandTestContractJSON(t, args), commandTestContractJSON(t, b)
	request, binding := model.TeamDocument(requestRaw), model.TeamDocument(bindingRaw)
	requestDigest, err := TeamJSONDigest(requestRaw)
	require.NoError(t, err)
	op := model.TeamToolOperation{ID: b.OperationID, RunID: run.ID, TaskID: review.ID, GrantID: grant.ID, OperationKey: b.OperationKey, ToolName: TeamCommandTestTool, RequestDigest: requestDigest, RequestJSON: &request, VerificationBindingJSON: &binding, VerificationBindingDigest: TeamBytesDigest(bindingRaw), State: "admitted", CreatedAt: b.AdmittedAtMS / 1000}
	start := model.TeamToolOperationStart{OperationID: op.ID, ID: common.GetUUID(), OwnerKey: run.OwnerKey, RunID: run.ID, TaskID: review.ID, GrantID: grant.ID, ClientInstanceID: run.ClientInstanceID, RequestDigest: op.RequestDigest, BindingDigest: op.VerificationBindingDigest, StartedAtMs: b.AdmittedAtMS}
	rows := []any{&source, &review, &sourceGrant, &grant, &sourceReceipt, &sourceRow, &sourceOperation, &submission, &candidate, &committed, &model.TeamTaskDependency{RunID: run.ID, TaskID: review.ID, DependsOnID: source.ID}}
	if includeReviewerHistory {
		rows = append(rows, &reviewRow, &op, &start)
	}
	for _, row := range rows {
		require.NoError(t, s.DB.Create(row).Error)
	}
	facts.BindingDigest, facts.OperationID = op.VerificationBindingDigest, op.ID
	return commandJournalFixture{s: s, owner: owner, run: run, op: op, binding: b, facts: facts, source: source, submission: submission}
}

func (f commandJournalFixture) result(t *testing.T) []byte {
	return commandTestContractJSON(t, map[string]any{"success": f.facts.Status != "unknown", "facts": f.facts})
}

func TestTeamCommandTestJournalDurableReceipt(t *testing.T) {
	for _, outcome := range []string{"pass", "fail", "unknown"} {
		t.Run(outcome, func(t *testing.T) {
			f := newCommandJournalFixture(t)
			state := "completed"
			if outcome == "fail" {
				value := `false`
				f.facts.Cases[0].ObservedJSON = &value
				f.facts.Cases[0].OutputSHA256 = TeamBytesDigest([]byte(value))
				f.facts.Cases[0].Status = "fail"
			}
			if outcome == "unknown" {
				state = "unknown"
				f.facts.Cases = f.facts.Cases[:0]
			}
			f.facts.Status = outcome
			raw := f.result(t)
			ctx := context.Background()
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, f.run.ClientInstanceID, raw, state))
			got, err := f.s.CommandTestToolReceipt(ctx, f.owner, f.run.ID, f.op.ID, f.run.ClientInstanceID, raw, state)
			require.NoError(t, err)
			require.Equal(t, outcome, got.Status)
			require.Equal(t, f.op.VerificationBindingDigest, got.BindingDigest)
			require.Equal(t, f.op.GrantID, got.GrantID)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ?", f.run.ID).Count(&count).Error)
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, f.run.ClientInstanceID, raw, state))
			var after int64
			require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ?", f.run.ID).Count(&after).Error)
			require.Equal(t, count, after)
			_, err = f.s.ToolResultReceipt(ctx, f.owner, f.run.ID, f.op.ID, f.run.ClientInstanceID, raw, state)
			require.Error(t, err)
			_, err = f.s.ImageSelfToolReceipt(ctx, f.owner, f.op.ID, f.run.ClientInstanceID)
			require.Error(t, err)
			// Even a persisted unknown claim cannot acquire a new execution token.
			_, err = f.s.AdmitToolOperation(ctx, f.owner, f.op.GrantID, "synthetic", f.run.ClientInstanceID, f.op.OperationKey, TeamCommandTestTool, []byte(*f.op.RequestJSON))
			requireTeamContextError(t, err, "team_command_test_unavailable")
		})
	}
}

func TestTeamCommandTestJournalRejectsLostAuthority(t *testing.T) {
	for name, mutate := range map[string]func(*testing.T, *commandJournalFixture){
		"owner":  func(t *testing.T, f *commandJournalFixture) { f.owner.AnswerUserID = "foreign" },
		"client": func(t *testing.T, f *commandJournalFixture) { f.run.ClientInstanceID = "foreign" },
		"missing-binding": func(t *testing.T, f *commandJournalFixture) {
			require.NoError(t, f.s.DB.Model(&f.op).Update("verification_binding_json", nil).Error)
		},
		"changed-binding": func(t *testing.T, f *commandJournalFixture) {
			require.NoError(t, f.s.DB.Model(&f.op).Update("verification_binding_digest", TeamBytesDigest([]byte("other"))).Error)
		},
		"missing-dependency": func(t *testing.T, f *commandJournalFixture) {
			require.NoError(t, f.s.DB.Where("run_id = ? AND task_id = ?", f.run.ID, f.op.TaskID).Delete(&model.TeamTaskDependency{}).Error)
		},
		"source-not-acked": func(t *testing.T, f *commandJournalFixture) {
			require.NoError(t, f.s.DB.Model(&f.submission).Update("state", "proposed").Error)
		},
		"source-ack-replaced": func(t *testing.T, f *commandJournalFixture) {
			require.NoError(t, f.s.DB.Model(&model.TeamHandoffCandidate{}).Where("id = ?", f.submission.CandidateID).Update("committed_receipt_id", common.GetUUID()).Error)
		},
		"source-role": func(t *testing.T, f *commandJournalFixture) {
			require.NoError(t, f.s.DB.Model(&f.source).Update("role_key", f.binding.ReviewerRoleKey).Error)
		},
		"source-bytes": func(t *testing.T, f *commandJournalFixture) {
			require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.binding.Source.OperationID).Update("result_json", `{"artifacts":[]}`).Error)
		},
		"spec-input": func(t *testing.T, f *commandJournalFixture) {
			require.NoError(t, f.s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", f.binding.Spec.ContextReceiptID).Update("envelope_json", `{}`).Error)
		},
		"forged-pass": func(t *testing.T, f *commandJournalFixture) { f.facts.Cases = f.facts.Cases[:0] },
		"forged-runtime": func(t *testing.T, f *commandJournalFixture) {
			f.facts.Runtime.NodeSHA256 = TeamBytesDigest([]byte("other"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCommandJournalFixture(t)
			mutate(t, &f)
			err := f.s.RecordToolResult(context.Background(), f.owner, f.op.ID, f.run.ClientInstanceID, f.result(t), "completed")
			require.Error(t, err)
			var op model.TeamToolOperation
			require.NoError(t, f.s.DB.First(&op, "id = ?", f.op.ID).Error)
			require.Equal(t, "admitted", op.State)
			require.Empty(t, op.ResultDigest)
		})
	}
}

func TestTeamCommandTestJournalReceiptScopeAndExactFacts(t *testing.T) {
	f := newCommandJournalFixture(t)
	ctx := context.Background()
	raw := f.result(t)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, f.run.ClientInstanceID, raw, "completed"))
	for _, variant := range []string{"owner", "run", "client", "state", "result"} {
		t.Run(variant, func(t *testing.T) {
			owner, run, client, state, result := f.owner, f.run.ID, f.run.ClientInstanceID, "completed", raw
			switch variant {
			case "owner":
				owner.AnswerUserID = "other"
			case "run":
				run = common.GetUUID()
			case "client":
				client = "other"
			case "state":
				state = "unknown"
			case "result":
				result = []byte(`{"success":true}`)
			}
			receipt, err := f.s.CommandTestToolReceipt(ctx, owner, run, f.op.ID, client, result, state)
			require.Error(t, err)
			require.Nil(t, receipt)
		})
	}
	var envelope map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(raw, &envelope))
	envelope["test_outcome"] = json.RawMessage(`"pass"`)
	err := f.s.RecordToolResult(ctx, f.owner, f.op.ID, f.run.ClientInstanceID, commandTestContractJSON(t, envelope), "completed")
	require.Error(t, err)
}

func TestTeamCommandTestJournalMirrorIsolation(t *testing.T) {
	for _, origin := range []string{"spec", "source", "ack"} {
		for _, field := range []string{"history_json", "user_id", "answer_user_id", "team_id", "project_id", "binding_id", "session_id", "workspace_epoch", "envelope_client"} {
			t.Run(origin+"/"+field, func(t *testing.T) {
				f := newCommandJournalFixture(t)
				id := f.binding.Spec.ContextReceiptID
				if origin == "ack" {
					id = f.binding.Source.ReceiptID
				}
				if origin == "source" {
					var row model.TeamRoleBundleRecord
					require.NoError(t, f.s.DB.First(&row, "id = ?", f.submission.BundleID).Error)
					id = row.InputSnapshotID
				}
				var receipt model.TeamContextReceipt
				require.NoError(t, f.s.DB.First(&receipt, "id = ?", id).Error)
				if field == "envelope_client" {
					var e dto.TeamContextEnvelope
					require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &e))
					e.ClientInstanceID = "another-client"
					raw := commandTestContractJSON(t, e)
					digest, err := TeamJSONDigest(raw)
					require.NoError(t, err)
					require.NoError(t, f.s.DB.Model(&receipt).Updates(map[string]any{"envelope_json": model.TeamDocument(raw), "digest": digest}).Error)
				} else {
					var value any = "another-scope"
					if field == "user_id" || field == "team_id" {
						value = 999
					}
					if field == "history_json" {
						value = `[]`
					}
					require.NoError(t, f.s.DB.Model(&receipt).Update(field, value).Error)
				}
				err := f.s.RecordToolResult(context.Background(), f.owner, f.op.ID, f.run.ClientInstanceID, f.result(t), "completed")
				require.Error(t, err)
				var after model.TeamToolOperation
				require.NoError(t, f.s.DB.First(&after, "id = ?", f.op.ID).Error)
				require.Equal(t, "admitted", after.State)
				require.Empty(t, after.ResultDigest)
			})
		}
	}
}

func TestTeamCommandTestJournalOriginalRoleAndPermission(t *testing.T) {
	for _, variant := range []string{"role", "permissions", "bundle_role"} {
		t.Run(variant, func(t *testing.T) {
			f := newCommandJournalFixture(t)
			if variant == "bundle_role" {
				var row model.TeamRoleBundleRecord
				require.NoError(t, f.s.DB.Where("run_id = ? AND task_id = ?", f.run.ID, f.op.TaskID).First(&row).Error)
				bundle, err := decodeTeamRoleBundle(row)
				require.NoError(t, err)
				bundle.RoleSnapshot.RoleKey = "assistant"
				bundle.Digest = ""
				bundle.Digest, err = TeamJSONDigest(commandTestContractJSON(t, bundle))
				require.NoError(t, err)
				row.Digest, row.Content = bundle.Digest, model.TeamDocument(commandTestContractJSON(t, bundle))
				require.NoError(t, f.s.DB.Save(&row).Error)
				f.binding.BundleDigest = bundle.Digest
				binding := model.TeamDocument(commandTestContractJSON(t, f.binding))
				f.op.VerificationBindingJSON, f.op.VerificationBindingDigest = &binding, TeamBytesDigest([]byte(binding))
				f.facts.BindingDigest = f.op.VerificationBindingDigest
				require.NoError(t, f.s.DB.Save(&f.op).Error)
			} else {
				var task model.TeamTask
				require.NoError(t, f.s.DB.First(&task, "id = ?", f.op.TaskID).Error)
				var plan dto.TeamPlannedTask
				require.NoError(t, common.Unmarshal([]byte(task.Specification), &plan))
				if variant == "role" {
					plan.RoleKey = "assistant"
				} else {
					plan.AllowedTools = append(plan.AllowedTools, "exec")
				}
				require.NoError(t, f.s.DB.Model(&task).Update("specification", model.TeamDocument(commandTestContractJSON(t, plan))).Error)
			}
			err := f.s.RecordToolResult(context.Background(), f.owner, f.op.ID, f.run.ClientInstanceID, f.result(t), "completed")
			require.Error(t, err)
		})
	}
}
