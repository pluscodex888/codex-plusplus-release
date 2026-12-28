package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	syntheticCommandRegistrationA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	syntheticCommandRegistrationB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// Only the acknowledged context fixture and its synthetic trusted registration
// are prepared here, before the real bundle factory runs. This is not a
// production registry or evidence of a native runtime. Operation/start rows
// are created exclusively by the original admission and Begin services.
func newCommandRuntimeIdentityFixture(t *testing.T, registrationID string) commandAdmissionFixture {
	t.Helper()
	f := newCommandAdmissionFixture(t)
	var receipt model.TeamContextReceipt
	var envelope dto.TeamContextEnvelope
	require.NoError(t, f.s.DB.First(&receipt, "id = ?", f.run.InputSnapshotID).Error)
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
	envelope.ToolsCapabilities = commandTestContractJSON(t, map[string]any{
		"tools": []string{TeamCommandTestTool},
		"command_test": teamCommandTestCapability{
			Schema: "team-command-test-capability/v1", RegistrationID: registrationID,
			RunnerProfile: dto.TeamCommandTestProfile, Runtime: f.registration.Runtime, Budget: TeamCommandTestBudgetV1(),
		},
	})
	var err error
	envelope.CapabilitiesDigest, err = TeamJSONDigest(envelope.ToolsCapabilities)
	require.NoError(t, err)
	raw := commandTestContractJSON(t, envelope)
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Model(&receipt).Updates(map[string]any{
		"envelope_json": model.TeamDocument(raw), "digest": digest,
	}).Error)
	f.run.CapabilitiesDigest = envelope.CapabilitiesDigest
	require.NoError(t, f.s.DB.Save(&f.run).Error)
	f.registration.Scope.CapabilitiesDigest = envelope.CapabilitiesDigest
	f.registration.Scope.RegistrationID = registrationID
	return f
}

func TestTeamCommandRuntimeIdentityKeepsFrozenRegistration(t *testing.T) {
	f := newCommandRuntimeIdentityFixture(t, syntheticCommandRegistrationA)
	// A has the limiting lease, so the actual admitted deadline proves that a
	// newly available B cannot silently renew the original command policy.
	f.registration.ValidUntilMS = time.Now().Add(20 * time.Second).UnixMilli()
	original := *f.registration
	registrations := map[string]teamCommandTestRuntimeRegistration{syntheticCommandRegistrationA: original}
	var observed []teamCommandTestRuntimeScope
	f.s.commandTestRuntime = func(_ context.Context, scope teamCommandTestRuntimeScope) (*teamCommandTestRuntimeRegistration, error) {
		observed = append(observed, scope)
		registration, ok := registrations[scope.RegistrationID]
		if !ok {
			return nil, teamCommandTestUnavailable()
		}
		return &registration, nil
	}
	bundle, rawArgs := f.freeze(t)
	args, err := ParseTeamCommandTestArgs(rawArgs)
	require.NoError(t, err)
	policy, err := selectTeamCommandTestPolicy(*bundle, *args)
	require.NoError(t, err)
	assert.Equal(t, syntheticCommandRegistrationA, policy.Scope.RegistrationID)
	assert.Equal(t, original.ValidUntilMS, policy.RuntimeValidUntilMS)
	originalPolicy := commandTestContractJSON(t, policy)

	renewed := original
	renewed.Scope.RegistrationID = syntheticCommandRegistrationB
	renewed.ValidUntilMS += 60000
	registrations[syntheticCommandRegistrationB] = renewed

	op, err := f.admit("synthetic-registration-renewal", rawArgs)
	require.NoError(t, err)
	verificationJSON, verificationDigest := *op.VerificationBindingJSON, op.VerificationBindingDigest
	binding, err := readTeamCommandTestOperation(f.s.DB, *op)
	require.NoError(t, err)
	assert.Equal(t, args.PolicyDigest, binding.PolicyDigest)
	assert.Equal(t, original.ValidUntilMS, binding.ExpiresAtMS)
	start, err := f.begin(*op)
	require.NoError(t, err)
	require.True(t, start.MayExecute)
	repeated, err := f.begin(*op)
	requireTeamContextError(t, err, "team_operation_already_begun")
	assert.Nil(t, repeated)
	read, err := f.s.ReadToolOperationStart(context.Background(), f.owner, f.run.ID, op.ID)
	require.NoError(t, err)
	assert.False(t, read.MayExecute)
	assert.Equal(t, start.StartID, read.StartID)

	// Read the persisted bundle and operation after Begin, rather than only
	// inspecting the pre-admission in-memory policy.
	var currentRun model.TeamRun
	var task model.TeamTask
	require.NoError(t, f.s.DB.First(&currentRun, "id = ?", f.run.ID).Error)
	require.NoError(t, f.s.DB.First(&task, "id = ?", f.op.TaskID).Error)
	persistedBundle, _, err := readTeamBundle(f.s.DB, currentRun, task)
	require.NoError(t, err)
	persistedPolicy, err := selectTeamCommandTestPolicy(*persistedBundle, *args)
	require.NoError(t, err)
	assert.Equal(t, originalPolicy, commandTestContractJSON(t, persistedPolicy))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	assert.Equal(t, verificationJSON, *op.VerificationBindingJSON)
	assert.Equal(t, verificationDigest, op.VerificationBindingDigest)
	require.GreaterOrEqual(t, len(observed), 3, "Prepare, Admit and Begin must each resolve the selected registration")
	for _, scope := range observed {
		assert.Equal(t, original.Scope, scope)
	}
	var starts int64
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperationStart{}).Where("operation_id = ?", op.ID).Count(&starts).Error)
	assert.Equal(t, int64(1), starts)
}

func TestTeamCommandRuntimeIdentityRejectsDifferentRegistration(t *testing.T) {
	for _, stage := range []string{"prepare", "admit", "begin"} {
		t.Run(stage, func(t *testing.T) {
			f := newCommandRuntimeIdentityFixture(t, syntheticCommandRegistrationA)
			var rawArgs []byte
			var op *model.TeamToolOperation
			if stage != "prepare" {
				_, rawArgs = f.freeze(t)
			}
			if stage == "begin" {
				var err error
				op, err = f.admit("before-wrong-registration", rawArgs)
				require.NoError(t, err)
			}
			wrong := *f.registration
			wrong.Scope.RegistrationID = syntheticCommandRegistrationB
			called := false
			f.s.commandTestRuntime = func(_ context.Context, scope teamCommandTestRuntimeScope) (*teamCommandTestRuntimeRegistration, error) {
				called = true
				assert.Equal(t, syntheticCommandRegistrationA, scope.RegistrationID)
				return &wrong, nil
			}
			var err error
			switch stage {
			case "prepare":
				_, err = f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.run.ID, f.op.TaskID, "synthetic-identity", f.deadline)
			case "admit":
				op, err = f.admit("wrong-registration", rawArgs)
				assert.Nil(t, op)
			case "begin":
				start, beginErr := f.begin(*op)
				err = beginErr
				assert.Nil(t, start)
			}
			requireTeamContextError(t, err, "team_command_test_unavailable")
			assert.True(t, called)
			var starts int64
			require.NoError(t, f.s.DB.Model(&model.TeamToolOperationStart{}).Where("task_id = ?", f.op.TaskID).Count(&starts).Error)
			assert.Zero(t, starts)
		})
	}
}

func TestTeamCommandRuntimeIdentityRejectsChangedFrozenRegistration(t *testing.T) {
	for _, stage := range []string{"admit", "begin"} {
		for _, change := range []string{"lease-extended", "lease-shortened", "runtime"} {
			t.Run(stage+"/"+change, func(t *testing.T) {
				f := newCommandRuntimeIdentityFixture(t, syntheticCommandRegistrationA)
				_, rawArgs := f.freeze(t)
				var op *model.TeamToolOperation
				if stage == "begin" {
					var err error
					op, err = f.admit("before-registration-change", rawArgs)
					require.NoError(t, err)
				}
				switch change {
				case "lease-extended":
					f.registration.ValidUntilMS += 60000
				case "lease-shortened":
					f.registration.ValidUntilMS -= 1000
				case "runtime":
					f.registration.Runtime.WorkerSHA256 = TeamBytesDigest([]byte("synthetic-replacement-worker"))
				}
				var err error
				if stage == "admit" {
					op, err = f.admit("changed-registration", rawArgs)
					assert.Nil(t, op)
				} else {
					start, beginErr := f.begin(*op)
					err = beginErr
					assert.Nil(t, start)
				}
				require.Error(t, err)
				var starts int64
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperationStart{}).Where("task_id = ?", f.op.TaskID).Count(&starts).Error)
				assert.Zero(t, starts)
			})
		}
	}
}

func TestTeamCommandRuntimeIdentityRejectsMalformedSelectorBeforeResolver(t *testing.T) {
	for name, id := range map[string]string{
		"short": strings.Repeat("a", 31), "long": strings.Repeat("a", 33),
		"uppercase": strings.Repeat("A", 32), "non-hex": strings.Repeat("g", 32),
		"whitespace": " " + syntheticCommandRegistrationA, "path": "../" + syntheticCommandRegistrationA,
	} {
		t.Run(name, func(t *testing.T) {
			f := newCommandRuntimeIdentityFixture(t, id)
			calls := 0
			f.s.commandTestRuntime = func(context.Context, teamCommandTestRuntimeScope) (*teamCommandTestRuntimeRegistration, error) {
				calls++
				return f.registration, nil
			}
			_, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.run.ID, f.op.TaskID, "synthetic-invalid-selector", f.deadline)
			requireTeamContextError(t, err, "team_command_test_unavailable")
			assert.Zero(t, calls, "malformed capability must be rejected before consulting runtime authority")
			var bundles int64
			require.NoError(t, f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", f.op.TaskID).Count(&bundles).Error)
			assert.Zero(t, bundles)
		})
	}
}
