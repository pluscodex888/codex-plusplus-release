package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// This produces explicit synthetic native observations for the operation that
// was actually admitted in this test. It never inserts or changes an operation,
// result, start or ACK row. Native execution remains a separate missing gate.
func commandAdmissionObservedFacts(t *testing.T, op model.TeamToolOperation, outcome string, startMS int64) dto.TeamCommandTestFacts {
	t.Helper()
	b, spec, err := ParseTeamCommandTestBinding([]byte(*op.VerificationBindingJSON))
	require.NoError(t, err)
	facts := dto.TeamCommandTestFacts{Schema: "team-command-test-facts/v1", OperationID: op.ID, BindingDigest: op.VerificationBindingDigest,
		SpecSHA256: b.Spec.SHA256, SourceSHA256: b.Source.SHA256, SnapshotSHA256: b.Source.SHA256, SourceFileIdentity: "synthetic-native-observation",
		Runtime: b.Runtime, SourceRevalidated: true, RuntimeRevalidated: true, Status: outcome, Cases: []dto.TeamCommandTestCaseFact{}}
	if outcome == "unknown" {
		return facts
	}
	for i, testCase := range spec.Cases {
		observed := string(testCase.Expected)
		status := "pass"
		if outcome == "fail" && i == 0 {
			observed, status = "false", "fail"
		}
		facts.Cases = append(facts.Cases, dto.TeamCommandTestCaseFact{CaseID: testCase.CaseID, InputSHA256: TeamBytesDigest(testCase.Input), ObservedJSON: &observed,
			OutputSHA256: TeamBytesDigest([]byte(observed)), ReplyKind: "value", StartedAtMS: startMS + int64(i) + 1, DurationMS: 1, Status: status,
			Windows: &dto.TeamCommandTestWindowsProcess{Started: &dto.TeamCommandTestWindowsStarted{PID: int64(100 + i), ProcessCreatedAt100ns: "134000000000000001", SID: "S-1-15-2-1-2-3-4-5-6-7", FilterIDs: []string{"1", "2", "3", "4"}},
				Exit: &dto.TeamCommandTestWindowsExit{PID: int64(100 + i), ExitCode: 0, ActiveProcesses: 0, NetworkRulesRemoved: true}}})
	}
	return facts
}

func TestTeamCommandTestBeginRechecksAuthority(t *testing.T) {
	for _, change := range []string{"provider", "runtime", "expired-runtime", "grant-revoked", "run-stopped", "worker", "request", "binding", "owner", "client"} {
		t.Run(change, func(t *testing.T) {
			f := newCommandAdmissionFixture(t)
			_, args := f.freeze(t)
			op, err := f.admit("before-change", args)
			require.NoError(t, err)
			switch change {
			case "provider":
				f.s.commandTestRuntime = nil
			case "runtime":
				f.registration.Runtime.WorkerSHA256 = TeamBytesDigest([]byte("other"))
			case "expired-runtime":
				f.registration.ValidUntilMS = 1
			case "grant-revoked":
				require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", op.GrantID).Update("state", "revoked").Error)
			case "run-stopped":
				require.NoError(t, f.s.DB.Model(&f.run).Update("state", "canceled").Error)
			case "worker":
				require.NoError(t, f.s.DB.Model(&f.run).Update("worker_epoch", f.run.WorkerEpoch+1).Error)
			case "request":
				op.RequestDigest = TeamBytesDigest([]byte("other"))
			case "binding":
				op.VerificationBindingDigest = TeamBytesDigest([]byte("other"))
			case "owner":
				f.owner.AnswerUserID = "other"
			case "client":
				f.run.ClientInstanceID = "other"
			}
			got, err := f.begin(*op)
			require.Error(t, err)
			assert.Nil(t, got)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamToolOperationStart{}).Where("operation_id = ?", op.ID).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
	// Expire the original binding without sleeping or changing its identities.
	// This deliberately simulates elapsed time in the persisted test record;
	// it does not replace the successful admission or manufacture a start.
	t.Run("original-deadline-after-renewal", func(t *testing.T) {
		f := newCommandAdmissionFixture(t)
		_, args := f.freeze(t)
		op, err := f.admit("expired", args)
		require.NoError(t, err)
		binding, _, err := ParseTeamCommandTestBinding([]byte(*op.VerificationBindingJSON))
		require.NoError(t, err)
		expired := time.Now().UnixMilli() - 1000
		binding.AdmittedAtMS, binding.ExpiresAtMS = expired-30000, expired
		raw := commandTestContractJSON(t, binding)
		require.NoError(t, f.s.DB.Model(op).Updates(map[string]any{"created_at": binding.AdmittedAtMS / 1000, "verification_binding_json": model.TeamDocument(raw), "verification_binding_digest": TeamBytesDigest(raw)}).Error)
		require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", op.GrantID).Update("expires_at", time.Now().Unix()+600).Error)
		require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
		_, err = f.begin(*op)
		requireTeamContextError(t, err, "team_command_test_unavailable")
	})
}

func TestTeamCommandTestResultRequiresOriginalStart(t *testing.T) {
	f := newCommandAdmissionFixture(t)
	_, args := f.freeze(t)
	op, err := f.admit("no-start", args)
	require.NoError(t, err)
	binding, _, err := ParseTeamCommandTestBinding([]byte(*op.VerificationBindingJSON))
	require.NoError(t, err)
	facts := commandAdmissionObservedFacts(t, *op, "pass", binding.AdmittedAtMS)
	raw := commandTestContractJSON(t, map[string]any{"success": true, "facts": facts})
	requireTeamContextError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, f.run.ClientInstanceID, raw, "completed"), "team_operation_not_started")
	start, err := f.begin(*op)
	require.NoError(t, err)
	facts = commandAdmissionObservedFacts(t, *op, "pass", start.StartedAtMs)
	raw = commandTestContractJSON(t, map[string]any{"success": true, "facts": facts})
	var original model.TeamToolOperationStart
	require.NoError(t, f.s.DB.First(&original, "operation_id = ?", op.ID).Error)
	originalFields := map[string]string{"binding_digest": original.BindingDigest, "request_digest": original.RequestDigest,
		"client_instance_id": original.ClientInstanceID, "owner_key": original.OwnerKey, "run_id": original.RunID, "task_id": original.TaskID, "grant_id": original.GrantID}
	require.ErrorIs(t, f.s.DB.Model(&original).Update("binding_digest", "other").Error, model.ErrTeamVisualAuthorityRetained)
	require.NoError(t, f.s.DB.First(&original, "operation_id = ?", op.ID).Error)
	require.Equal(t, op.VerificationBindingDigest, original.BindingDigest)
	for _, field := range []string{"binding_digest", "request_digest", "client_instance_id", "owner_key", "run_id", "task_id", "grant_id"} {
		t.Run(field, func(t *testing.T) {
			// Explicit storage-corruption fixture, after proving model writes are
			// rejected. Table updates intentionally bypass model hooks only here.
			require.NoError(t, f.s.DB.Table("team_tool_operation_starts").Where("operation_id = ?", op.ID).Update(field, "other").Error)
			require.Error(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, f.run.ClientInstanceID, raw, "completed"))
			_, err := f.s.ReadToolOperationStart(context.Background(), f.owner, f.run.ID, op.ID)
			require.Error(t, err)
			require.NoError(t, f.s.DB.Table("team_tool_operation_starts").Where("operation_id = ?", op.ID).Update(field, originalFields[field]).Error)
		})
	}
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, f.run.ClientInstanceID, raw, "completed"))
	_, err = f.s.CommandTestToolReceipt(context.Background(), f.owner, f.run.ID, op.ID, f.run.ClientInstanceID, raw, "completed")
	require.NoError(t, err)
}

func TestTeamCommandTestNoLaunchUnknownCannotBegin(t *testing.T) {
	f := newCommandAdmissionFixture(t)
	_, args := f.freeze(t)
	op, err := f.admit("no-launch", args)
	require.NoError(t, err)
	facts := commandAdmissionObservedFacts(t, *op, "unknown", 0)
	raw := commandTestContractJSON(t, map[string]any{"success": false, "facts": facts})
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, f.run.ClientInstanceID, raw, "unknown"))
	_, err = f.s.CommandTestToolReceipt(context.Background(), f.owner, f.run.ID, op.ID, f.run.ClientInstanceID, raw, "unknown")
	require.NoError(t, err)
	_, err = f.begin(*op)
	require.Error(t, err)
	read, err := f.s.ReadToolOperationStart(context.Background(), f.owner, f.run.ID, op.ID)
	require.NoError(t, err)
	assert.False(t, read.MayExecute)
	assert.Equal(t, "not_started", read.State)
	_, err = f.admit("new-key", args)
	requireTeamContextError(t, err, "team_command_test_reconcile_required")
}

func (f commandAdmissionFixture) begin(op model.TeamToolOperation) (*dto.TeamToolOperationBeginResponse, error) {
	return f.s.BeginToolOperation(context.Background(), f.owner, f.run.ID, dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID,
		GrantToken: "review-fixture", ClientInstanceID: f.run.ClientInstanceID, RequestDigest: op.RequestDigest, BindingDigest: op.VerificationBindingDigest})
}

func TestTeamCommandTestAdmitBeginRecordReceiptFlow(t *testing.T) {
	for _, outcome := range []string{"pass", "fail", "unknown"} {
		t.Run(outcome, func(t *testing.T) {
			f := newCommandAdmissionFixture(t)
			_, args := f.freeze(t)
			op, err := f.admit("full-flow", args)
			require.NoError(t, err)
			beforeStart, err := f.s.ReadToolOperationStart(context.Background(), f.owner, f.run.ID, op.ID)
			require.NoError(t, err)
			assert.Equal(t, "not_started", beforeStart.State)
			assert.False(t, beforeStart.MayExecute)
			start, err := f.begin(*op)
			require.NoError(t, err)
			require.True(t, start.MayExecute)
			_, err = f.begin(*op)
			requireTeamContextError(t, err, "team_operation_already_begun")
			readStart, err := f.s.ReadToolOperationStart(context.Background(), f.owner, f.run.ID, op.ID)
			require.NoError(t, err)
			assert.Equal(t, start.StartID, readStart.StartID)
			assert.False(t, readStart.MayExecute)
			facts := commandAdmissionObservedFacts(t, *op, outcome, start.StartedAtMs)
			state := "completed"
			if outcome == "unknown" {
				state = "unknown"
			}
			raw := commandTestContractJSON(t, map[string]any{"success": outcome != "unknown", "facts": facts})
			ctx := context.Background()
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, f.run.ClientInstanceID, raw, state))
			receipt, err := f.s.CommandTestToolReceipt(ctx, f.owner, f.run.ID, op.ID, f.run.ClientInstanceID, raw, state)
			require.NoError(t, err)
			want, err := TeamJSONDigest(raw)
			require.NoError(t, err)
			assert.Equal(t, op.ID, receipt.OperationID)
			assert.Equal(t, op.OperationKey, receipt.OperationKey)
			assert.Equal(t, op.VerificationBindingDigest, receipt.BindingDigest)
			assert.Equal(t, want, receipt.ResultDigest)
			assert.Equal(t, outcome, receipt.Status)
			assert.Equal(t, state, receipt.State)
			var stored model.TeamToolOperation
			require.NoError(t, f.s.DB.First(&stored, "id = ?", op.ID).Error)
			assert.Equal(t, model.TeamDocument(raw), stored.ResultJSON)
			assert.Equal(t, want, stored.ResultDigest)
			var before, after int64
			require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ?", f.run.ID).Count(&before).Error)
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, f.run.ClientInstanceID, raw, state))
			repeated, err := f.s.CommandTestToolReceipt(ctx, f.owner, f.run.ID, op.ID, f.run.ClientInstanceID, raw, state)
			require.NoError(t, err)
			assert.Equal(t, receipt, repeated)
			require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ?", f.run.ID).Count(&after).Error)
			assert.Equal(t, before, after)
			_, err = f.s.ToolResultReceipt(ctx, f.owner, f.run.ID, op.ID, f.run.ClientInstanceID, raw, state)
			require.Error(t, err)
			_, err = f.admit("replacement-call", args)
			requireTeamContextError(t, err, "team_command_test_reconcile_required")
		})
	}
}

func TestTeamCommandTestAdmitRecordRejectsUnboundFacts(t *testing.T) {
	for _, change := range []string{"operation", "binding", "runtime", "spec", "source", "owner", "client", "missing-terminal", "wrong-state"} {
		t.Run(change, func(t *testing.T) {
			f := newCommandAdmissionFixture(t)
			_, args := f.freeze(t)
			op, err := f.admit("negative-flow", args)
			require.NoError(t, err)
			start, err := f.begin(*op)
			require.NoError(t, err)
			facts := commandAdmissionObservedFacts(t, *op, "pass", start.StartedAtMs)
			owner, client, state := f.owner, f.run.ClientInstanceID, "completed"
			switch change {
			case "operation":
				facts.OperationID = common.GetUUID()
			case "binding":
				facts.BindingDigest = TeamBytesDigest([]byte("other"))
			case "runtime":
				facts.Runtime.NodeSHA256 = TeamBytesDigest([]byte("other"))
			case "spec":
				facts.SpecSHA256 = TeamBytesDigest([]byte("other"))
			case "source":
				facts.SourceSHA256 = TeamBytesDigest([]byte("other"))
			case "owner":
				owner.AnswerUserID = "other"
			case "client":
				client = "other"
			case "missing-terminal":
				facts.Cases[0].Windows.Exit = nil
			case "wrong-state":
				state = "failed"
			}
			raw := commandTestContractJSON(t, map[string]any{"success": true, "facts": facts})
			require.Error(t, f.s.RecordToolResult(context.Background(), owner, op.ID, client, raw, state))
			var stored model.TeamToolOperation
			require.NoError(t, f.s.DB.First(&stored, "id = ?", op.ID).Error)
			assert.Equal(t, "admitted", stored.State)
			assert.Empty(t, stored.ResultJSON)
			assert.Empty(t, stored.ResultDigest)
			_, err = f.s.CommandTestToolReceipt(context.Background(), f.owner, f.run.ID, op.ID, f.run.ClientInstanceID, raw, state)
			require.Error(t, err)
		})
	}
}
