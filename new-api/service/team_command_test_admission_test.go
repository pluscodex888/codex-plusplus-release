package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type commandAdmissionFixture struct {
	commandJournalFixture
	plan         dto.TeamPlannedTask
	registration *teamCommandTestRuntimeRegistration
	deadline     int64
}

// The source/context/ACK journals are explicit synthetic SQL inputs. The
// actual bundle factory and admission are exercised; no native runtime or
// model runs, and the injected registration is not production evidence.
func newCommandAdmissionFixture(t *testing.T) commandAdmissionFixture {
	t.Helper()
	f := newCommandJournalFixtureHistory(t, false)
	sourceBody := `exports.run = input => input;`
	sourceSHA := TeamBytesDigest([]byte(sourceBody))
	result := commandTestContractJSON(t, map[string]any{"success": true, "artifacts": []map[string]string{{"path": f.binding.Source.Path, "digest": sourceSHA, "state": "completed"}}})
	digest, err := TeamJSONDigest(result)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.binding.Source.OperationID).Updates(map[string]any{"result_json": model.TeamDocument(result), "result_digest": digest}).Error)
	var role dto.TeamRoleResult
	require.NoError(t, common.Unmarshal([]byte(f.submission.ResultJSON), &role))
	role.Deliverables[0].Digest = sourceSHA
	raw := commandTestContractJSON(t, role)
	digest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	f.submission.ResultJSON, f.submission.ResultDigest = model.TeamDocument(raw), digest
	require.NoError(t, f.s.DB.Save(&f.submission).Error)
	require.NoError(t, f.s.DB.Model(&f.source).Update("result_digest", digest).Error)
	f.binding.Source.SHA256, f.binding.Source.ResultDigest = sourceSHA, digest
	var receipt model.TeamContextReceipt
	var envelope dto.TeamContextEnvelope
	require.NoError(t, f.s.DB.First(&receipt, "id = ?", f.run.InputSnapshotID).Error)
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
	envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: f.binding.Source.Path, State: "loaded", Body: sourceBody, Digest: sourceSHA})
	envelope.ToolsCapabilities = commandTestContractJSON(t, map[string]any{"tools": []string{TeamCommandTestTool}, "command_test": teamCommandTestCapability{
		Schema: "team-command-test-capability/v1", RunnerProfile: dto.TeamCommandTestProfile, Runtime: f.binding.Runtime, Budget: TeamCommandTestBudgetV1()}})
	envelope.CapabilitiesDigest, err = TeamJSONDigest(envelope.ToolsCapabilities)
	require.NoError(t, err)
	raw = commandTestContractJSON(t, envelope)
	digest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Model(&receipt).Updates(map[string]any{"envelope_json": model.TeamDocument(raw), "digest": digest}).Error)
	f.run.State, f.run.CapabilitiesDigest = "running", envelope.CapabilitiesDigest
	require.NoError(t, f.s.DB.Save(&f.run).Error)
	plan := dto.TeamPlannedTask{TaskKey: "review", RoleKey: f.binding.ReviewerRoleKey, Goal: "verify the committed fixed source", AcceptanceIDs: []string{"review-complete"}, AcceptanceCriteria: []string{"record independent observations"}, ActivityKind: "verification", AllowedTools: []string{TeamCommandTestTool}, MaxModelSteps: 2,
		InputRefs: []string{f.binding.Spec.InputRef, "file:" + f.binding.Source.Path}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "command_test_spec", Ref: f.binding.Spec.InputRef}, {Key: "command_test_entry", Ref: "file:" + f.binding.Source.Path}}}
	for _, key := range []string{"requirements", "candidate_artifacts", "verification_environment", "self_test_results"} {
		plan.InputBindings = append(plan.InputBindings, dto.TeamPlannedInputBinding{Key: key, Ref: f.binding.Spec.InputRef})
	}
	require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.op.TaskID).Updates(map[string]any{"state": "ready", "model": "glm-5.3-flash", "reasoning_effort": "high", "max_model_steps": 2, "next_action": "verify_source", "specification": model.TeamDocument(commandTestContractJSON(t, plan))}).Error)
	deadline := time.Now().Unix() + 180
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.op.GrantID).Updates(map[string]any{"state": "active", "expires_at": deadline}).Error)
	var task model.TeamTask
	require.NoError(t, f.s.DB.First(&task, "id = ?", f.op.TaskID).Error)
	registration := &teamCommandTestRuntimeRegistration{Scope: teamCommandTestScope(f.run, task), Runtime: f.binding.Runtime, ValidUntilMS: (deadline + 60) * 1000}
	f.s.commandTestRuntime = func(_ context.Context, _ teamCommandTestRuntimeScope) (*teamCommandTestRuntimeRegistration, error) {
		copy := *registration
		return &copy, nil
	}
	return commandAdmissionFixture{commandJournalFixture: f, plan: plan, registration: registration, deadline: deadline}
}

func (f commandAdmissionFixture) freeze(t *testing.T) (*TeamRoleBundle, []byte) {
	t.Helper()
	bundle, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.run.ID, f.op.TaskID, "synthetic-quote", f.deadline)
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.op.TaskID).Update("state", "running").Error)
	for _, input := range bundle.Inputs {
		if input.Key == "command_test_policy_"+input.Digest {
			return bundle, commandTestContractJSON(t, dto.TeamCommandTestArgs{PolicyDigest: input.Digest, SpecPath: f.binding.Spec.Path, SpecSHA256: f.binding.Spec.SHA256, SubmissionID: f.submission.ID})
		}
	}
	t.Fatal("original bundle factory did not freeze a command policy")
	return nil, nil
}

func (f commandAdmissionFixture) admit(key string, args []byte) (*model.TeamToolOperation, error) {
	return f.s.AdmitToolOperation(context.Background(), f.owner, f.op.GrantID, "review-fixture", f.run.ClientInstanceID, TeamBytesDigest([]byte(key)), TeamCommandTestTool, args)
}

func TestTeamCommandTestAdmissionOriginalLedger(t *testing.T) {
	f := newCommandAdmissionFixture(t)
	bundle, args := f.freeze(t)
	op, err := f.admit("first", args)
	require.NoError(t, err)
	binding, err := readTeamCommandTestOperation(f.s.DB, *op)
	require.NoError(t, err)
	assert.Equal(t, bundle.Digest, binding.BundleDigest)
	assert.Equal(t, f.binding.Source.SHA256, binding.Source.SHA256)
	assert.Equal(t, f.registration.Runtime, binding.Runtime)
	assert.Equal(t, int64(30000), binding.ExpiresAtMS-binding.AdmittedAtMS)
	projection := TeamCommandTestAdmissionFor(*op)
	require.NotNil(t, projection)
	assert.Equal(t, "team-command-test-admission/v1", projection.Schema)
	assert.Equal(t, string(*op.VerificationBindingJSON), projection.BindingJSON)
	assert.Equal(t, op.VerificationBindingDigest, projection.BindingSHA256)
	assert.Nil(t, TeamTaskFileAdmissionFor(*op))
	replay, err := f.admit("first", args)
	require.NoError(t, err)
	assert.Equal(t, op.ID, replay.ID)
	assert.Equal(t, *op.VerificationBindingJSON, *replay.VerificationBindingJSON)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("run_id = ? AND task_id = ?", f.run.ID, f.op.TaskID).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestTeamCommandTestAdmissionNotReady(t *testing.T) {
	for name, mutate := range map[string]func(*commandAdmissionFixture){
		"no-trusted-registration": func(f *commandAdmissionFixture) { f.s.commandTestRuntime = nil },
		"registration-reader-failed": func(f *commandAdmissionFixture) {
			f.s.commandTestRuntime = func(context.Context, teamCommandTestRuntimeScope) (*teamCommandTestRuntimeRegistration, error) {
				return nil, errors.New("offline")
			}
		},
		"wrong-client-scope":   func(f *commandAdmissionFixture) { f.registration.Scope.ClientInstanceID = "other-client" },
		"wrong-owner-scope":    func(f *commandAdmissionFixture) { f.registration.Scope.OwnerKey = TeamBytesDigest([]byte("other")) },
		"expired-registration": func(f *commandAdmissionFixture) { f.registration.ValidUntilMS = 1 },
		"missing-native-proof": func(f *commandAdmissionFixture) { f.registration.Runtime.IsolationEvidenceDigest = "" },
		"different-node":       func(f *commandAdmissionFixture) { f.registration.Runtime.NodeSHA256 = TeamBytesDigest([]byte("other")) },
		"different-platform":   func(f *commandAdmissionFixture) { f.registration.Runtime.Platform = "linux" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newCommandAdmissionFixture(t)
			mutate(&f)
			_, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.run.ID, f.op.TaskID, "synthetic", f.deadline)
			requireTeamContextError(t, err, "team_command_test_unavailable")
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", f.op.TaskID).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, f.s.DB.Model(&model.TeamGap{}).Where("task_id = ? AND gap_key = ? AND coordinator_role = ?", f.op.TaskID, "command_test_runtime", model.TeamRoleAssistant).Count(&count).Error)
			assert.Equal(t, int64(1), count)
		})
	}
	for _, missing := range []string{"command_test_spec", "command_test_entry"} {
		t.Run(missing, func(t *testing.T) {
			f := newCommandAdmissionFixture(t)
			bindings := []dto.TeamPlannedInputBinding{}
			for _, binding := range f.plan.InputBindings {
				if binding.Key != missing {
					bindings = append(bindings, binding)
				}
			}
			f.plan.InputBindings = bindings
			require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.op.TaskID).Update("specification", model.TeamDocument(commandTestContractJSON(t, f.plan))).Error)
			_, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.run.ID, f.op.TaskID, "synthetic", f.deadline)
			requireTeamContextError(t, err, "team_command_test_unavailable")
		})
	}
}

func TestTeamCommandTestAdmissionAuthorityFences(t *testing.T) {
	for name, mutate := range map[string]func(*testing.T, *commandAdmissionFixture, *TeamRoleBundle){
		"token": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.op.GrantID).Update("token_hash", TeamBytesDigest([]byte("other"))).Error)
		},
		"grant-revoked": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.op.GrantID).Update("state", "revoked").Error)
		},
		"grant-expired": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.op.GrantID).Update("expires_at", 1).Error)
		},
		"run-stopped": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&f.run).Update("state", "canceled").Error)
		},
		"worker-epoch": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&f.run).Update("worker_epoch", f.run.WorkerEpoch+1).Error)
		},
		"owner":  func(_ *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) { f.owner.AnswerUserID = "another" },
		"client": func(_ *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) { f.run.ClientInstanceID = "another" },
		"workspace-epoch": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&f.run).Update("workspace_epoch", "other-epoch").Error)
		},
		"session": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&f.run).Update("session_id", "other-session").Error)
		},
		"spec-mirror": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", f.run.InputSnapshotID).Update("envelope_json", `{}`).Error)
		},
		"source-not-acked": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&f.submission).Update("state", "proposed").Error)
		},
		"source-replaced": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.binding.Source.OperationID).Update("result_digest", TeamBytesDigest([]byte("other"))).Error)
		},
		"source-self-review": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			require.NoError(t, f.s.DB.Model(&f.source).Update("role_key", f.plan.RoleKey).Error)
		},
		"review-permission": func(t *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			f.plan.AllowedTools = []string{"read_file"}
			require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.op.TaskID).Update("specification", model.TeamDocument(commandTestContractJSON(t, f.plan))).Error)
		},
		"runtime-replaced": func(_ *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) {
			f.registration.Runtime.RunnerSHA256 = TeamBytesDigest([]byte("other"))
		},
		"missing-provider-at-admit": func(_ *testing.T, f *commandAdmissionFixture, _ *TeamRoleBundle) { f.s.commandTestRuntime = nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := newCommandAdmissionFixture(t)
			bundle, args := f.freeze(t)
			mutate(t, &f, bundle)
			op, err := f.admit("denied", args)
			require.Error(t, err)
			assert.Nil(t, op)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("task_id = ?", f.op.TaskID).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamCommandTestAdmissionClaimAndDeadline(t *testing.T) {
	for _, limit := range []string{"grant", "task", "runtime"} {
		t.Run(limit, func(t *testing.T) {
			f := newCommandAdmissionFixture(t)
			cutoff := (time.Now().Unix() + 10) * 1000
			if limit == "task" {
				f.deadline = cutoff / 1000
			}
			if limit == "runtime" {
				f.registration.ValidUntilMS = cutoff
			}
			_, args := f.freeze(t)
			if limit == "grant" {
				require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.op.GrantID).Update("expires_at", cutoff/1000).Error)
			}
			op, err := f.admit("once", args)
			require.NoError(t, err)
			binding, _, err := ParseTeamCommandTestBinding([]byte(*op.VerificationBindingJSON))
			require.NoError(t, err)
			assert.Equal(t, cutoff, binding.ExpiresAtMS)
			require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.op.GrantID).Update("expires_at", time.Now().Unix()+600).Error)
			require.NoError(t, f.s.DB.Model(op).Update("state", "unknown").Error)
			replay, err := f.admit("once", args)
			require.NoError(t, err)
			assert.Equal(t, "unknown", replay.State)
			assert.Equal(t, *op.VerificationBindingJSON, *replay.VerificationBindingJSON)
			_, err = f.admit("fresh-key", args)
			requireTeamContextError(t, err, "team_command_test_reconcile_required")
		})
	}
	for _, state := range []string{"admitted", "completed", "failed", "canceled"} {
		t.Run(state, func(t *testing.T) {
			f := newCommandAdmissionFixture(t)
			_, args := f.freeze(t)
			op, err := f.admit("first", args)
			require.NoError(t, err)
			require.NoError(t, f.s.DB.Model(op).Update("state", state).Error)
			_, err = f.admit("second", args)
			requireTeamContextError(t, err, "team_command_test_reconcile_required")
		})
	}
}

func TestTeamCommandTestAdmissionRejectsModelAuthority(t *testing.T) {
	f := newCommandAdmissionFixture(t)
	_, raw := f.freeze(t)
	for _, key := range []string{"runtime", "node_path", "argv", "expected", "expires_at_ms"} {
		t.Run(key, func(t *testing.T) {
			var args map[string]any
			require.NoError(t, common.Unmarshal(raw, &args))
			args[key] = "forged"
			_, err := f.admit(key, commandTestContractJSON(t, args))
			require.Error(t, err)
		})
	}
	for _, key := range []string{"spec_path", "spec_sha256", "submission_id", "policy_digest"} {
		t.Run(key, func(t *testing.T) {
			var args map[string]any
			require.NoError(t, common.Unmarshal(raw, &args))
			args[key] = "other"
			_, err := f.admit(key, commandTestContractJSON(t, args))
			require.Error(t, err)
		})
	}
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("task_id = ?", f.op.TaskID).Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamCommandTestAdmissionExactWireAlias(t *testing.T) {
	require.NoError(t, validateTeamRoleTools([]byte(`[{"type":"function","name":"team_command_test_v1"}]`), []string{TeamCommandTestTool}, ""))
	for _, raw := range []string{`[{"type":"function","name":"team_command_test_v1"}]`, `[{"type":"custom","name":"team_command_test_v1"}]`, `[{"type":"function","name":"team_exec"}]`, `[{"type":"namespace","name":"foreign","tools":[{"type":"function","name":"team_command_test_v1"}]}]`} {
		allowed := []string{TeamCommandTestTool}
		if raw == `[{"type":"function","name":"team_command_test_v1"}]` {
			allowed = []string{"read_file"}
		}
		require.Error(t, validateTeamRoleTools([]byte(raw), allowed, ""))
	}
}
