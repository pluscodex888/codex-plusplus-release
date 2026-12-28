package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestVerifiedRoleFailureContinuationOriginalCopy(t *testing.T) {
	output := os.Getenv("TEAM_FAILURE_CONTINUATION_COPY_RESULT")
	if output == "" {
		t.Skip("explicit local database copy test only")
	}
	const source = "D:/team-scratch/team-default-delivery-20261114-entry7/newapi/live-state.sqlite"
	before, err := os.ReadFile(source)
	require.NoError(t, err)
	require.Equal(t, "7317e0d7ed7aa69a0928c443dbcf5fdd08853a27effec7960047259a8109e8c0", TeamBytesDigest(before))
	t.Cleanup(func() { after, e := os.ReadFile(source); require.NoError(t, e); require.Equal(t, before, after) })
	dir := t.TempDir()
	require.True(t, strings.HasPrefix(strings.ToLower(dir), "D:\\team-scratch\\"))
	copyPath := filepath.Join(dir, "failure-continuation-copy.sqlite")
	require.NoError(t, os.WriteFile(copyPath, before, 0600))
	db, err := gorm.Open(sqlite.Open(copyPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	defer sql.Close()
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	previous, previousLog := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	defer func() { model.DB, model.LOG_DB = previous, previousLog }()
	require.NoError(t, db.AutoMigrate(&model.TeamRoleTransportRecovery{}))
	var run model.TeamRun
	var task model.TeamTask
	var step model.TeamModelStep
	var receiptEvent model.TeamRunEvent
	require.NoError(t, db.First(&run, "id = ?", "a60160c921efc59a072291ee0aee6700").Error)
	require.NoError(t, db.First(&step, "id = ?", "4a8623b3993ba7f61ce2ed33fa98861a").Error)
	require.NoError(t, db.First(&task, "id = ?", step.TaskID).Error)
	var originalRequest map[string]json.RawMessage
	var originalInstructions string
	require.NoError(t, common.Unmarshal([]byte(step.RequestJSON), &originalRequest))
	require.NoError(t, common.Unmarshal(originalRequest["instructions"], &originalInstructions))
	_, withoutBudget, err := splitTeamRoleRequestBudget(originalInstructions)
	require.NoError(t, err)
	withoutOldLease, err := stripVerifiedFailurePreviousLease(db, step, withoutBudget)
	require.NoError(t, err)
	require.NotEmpty(t, withoutOldLease)
	require.Less(t, len(withoutOldLease), len(withoutBudget))
	require.True(t, strings.HasPrefix(withoutBudget, withoutOldLease))
	_, err = stripVerifiedFailurePreviousLease(db, step, withoutBudget+" changed suffix")
	require.Error(t, err)
	require.NoError(t, db.First(&receiptEvent, "run_id = ? AND sequence = ?", run.ID, 30).Error)
	var receipt verifiedRoleFailureEvent
	require.NoError(t, common.DecodeJsonStrict([]byte(receiptEvent.Payload), &receipt))
	now := time.Now().Unix()
	a := TeamRoleTransportRecoveryAuthorization{Schema: "team-role-transport-recovery-authorization/v1", RecoveryID: common.GetUUID(), PermitDigest: TeamBytesDigest([]byte("copy test synthetic permit")), RunID: run.ID, TaskID: task.ID, OriginalStepID: step.ID, ReceiptSequence: 30, EvidenceDigest: receipt.Result.EvidenceDigest, ClientInstanceID: run.ClientInstanceID, ClientAttemptID: "803c7fac-92ed-43de-bf2b-3a8e7ba159c9", NativeThreadID: "1436a87a-1d30-4190-bf14-c79d8c5cb8b2", RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, IssuedAt: now, Deadline: now + 300}
	r := dto.TeamRoleTransportRecoveryRequest{Schema: dto.TeamRoleVerifiedFailureRecoverySchema, Phase: "prepare", RecoveryKey: a.RecoveryID, OriginalStepID: step.ID, ReceiptSequence: 30, EvidenceDigest: a.EvidenceDigest, OriginalGrantID: step.GrantID, OriginalRequestKey: step.IdempotencyKey, ClientAttemptID: a.ClientAttemptID, NativeThreadID: a.NativeThreadID, RunVersion: a.RunVersion, WorkerEpoch: a.WorkerEpoch, TaskRevision: a.TaskRevision, NewRequestKey: common.GetUUID()}
	q := model.TeamRoleQuote{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, OwnerKey: run.OwnerKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, InputSnapshotID: run.InputSnapshotID, ExpiresAt: now + 300, EstimatedQuota: 700, PriceDigest: TeamBytesDigest([]byte("copy only synthetic quote"))}
	s := TeamRunService{DB: db}
	owner := TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}
	clientReceipt, err := s.ReadVerifiedRoleFailureReceipt(t.Context(), owner, run.ID, step.ID, 30)
	require.NoError(t, err)
	require.Equal(t, "team-role-verified-failure-reconciliation/v1", clientReceipt["schema"])
	_, err = s.ReadVerifiedRoleFailureReceipt(t.Context(), TeamOwner{UserID: 999, AnswerUserID: "other"}, run.ID, step.ID, 30)
	require.Error(t, err)
	_, err = s.ReadVerifiedRoleFailureReceipt(t.Context(), owner, run.ID, step.ID, 29)
	require.Error(t, err)
	token := strings.Repeat("b", 64)
	grant, err := s.ContinueVerifiedRoleFailure(t.Context(), owner, a, r, token, q)
	require.NoError(t, err)
	r.Phase, r.ActivationNonce, r.NewClientCanonicalDigest = "activate", grant.TransportRecovery.ActivationNonce, TeamBytesDigest([]byte("copy-only canonical body"))
	_, err = s.ContinueVerifiedRoleFailure(t.Context(), owner, a, r, token, q)
	require.NoError(t, err)
	_, err = s.ContinueVerifiedRoleFailure(t.Context(), owner, a, r, token, q)
	require.NoError(t, err)
	var after model.TeamRun
	var taskAfter model.TeamTask
	var stepAfter model.TeamModelStep
	require.NoError(t, db.First(&after, "id = ?", run.ID).Error)
	require.NoError(t, db.First(&taskAfter, "id = ?", task.ID).Error)
	require.NoError(t, db.First(&stepAfter, "id = ?", step.ID).Error)
	require.Equal(t, task, taskAfter)
	require.Equal(t, step, stepAfter)
	require.Equal(t, 5, after.StartedModelSteps)
	require.Equal(t, 20, after.MaxModelSteps)
	require.Zero(t, after.ReservedQuota)
	require.Equal(t, run.SettledQuota, after.SettledQuota)
	require.Equal(t, "running", after.State)
	require.EqualValues(t, 32, after.EventSequence)
	var activeGrant model.TeamGrant
	require.NoError(t, db.First(&activeGrant, "id = ?", grant.GrantID).Error)
	bound, err := readTeamRoleTransportRecoveryTx(db, activeGrant, after, taskAfter, true)
	require.NoError(t, err, "activated failure recovery must be consumable with its revoked predecessor")
	require.True(t, bound.VerifiedFailure)
	require.NoError(t, db.Model(&model.TeamGrant{}).Where("id = ?", step.GrantID).Update("state", "active").Error)
	_, err = readTeamRoleTransportRecoveryTx(db, activeGrant, after, taskAfter, true)
	require.Error(t, err, "reactivated historical authority is not a valid recovery")
	require.NoError(t, db.Model(&model.TeamGrant{}).Where("id = ?", step.GrantID).Update("state", "revoked").Error)
	raw, err := json.MarshalIndent(map[string]any{"client_receipt": clientReceipt, "source_sha256": TeamBytesDigest(before), "original_unchanged": true, "copy_event_before": 30, "copy_event_after": after.EventSequence, "copy_state": after.State, "model_requests": 0, "model_steps": after.StartedModelSteps, "max_model_steps": after.MaxModelSteps, "task_steps": taskAfter.StartedModelSteps, "task_unchanged": true, "old_step_unchanged": true, "duplicate_activation_idempotent": true, "synthetic_permit_and_quote": true}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(output, raw, 0600))
}

func failureContinuationFixture(t *testing.T, recovered bool) (*TeamRoleRelay, TeamRoleTransportRecoveryAuthorization, dto.TeamRoleTransportRecoveryRequest, model.TeamRoleQuote) {
	t.Helper()
	o, p, run := verifiedRoleFailureFixture(t)
	s := o.Service
	require.NoError(t, s.DB.AutoMigrate(&model.TeamRoleTransportRecovery{}, &model.TeamRoleTransportRecoveryLease{}, &model.TeamRoleQuote{}))
	receipt, err := s.ReconcileVerifiedRoleFailure(t.Context(), o.Authorization.Owner, p)
	require.NoError(t, err)
	var task model.TeamTask
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&task, "id = ?", o.Authorization.Task.ID).Error)
	require.NoError(t, s.DB.First(&step, "id = ?", p.StepID).Error)
	now := time.Now().Unix()
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", step.GrantID).Update("expires_at", now-30).Error)
	if recovered {
		prior := model.TeamRoleTransportRecovery{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, OwnerKey: run.OwnerKey, GrantID: step.GrantID, State: "active", FirstModelStepID: step.ID, NewRequestKey: step.IdempotencyKey, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Deadline: now - 30}
		require.NoError(t, s.DB.Create(&prior).Error)
		require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", step.GrantID).Update("transport_recovery_id", prior.ID).Error)
	}
	a := TeamRoleTransportRecoveryAuthorization{Schema: "team-role-transport-recovery-authorization/v1", RecoveryID: common.GetUUID(), PermitDigest: TeamBytesDigest([]byte("trusted fresh permit")), RunID: run.ID, TaskID: task.ID, OriginalStepID: step.ID, ReceiptSequence: receipt.ReceiptSequence, EvidenceDigest: receipt.EvidenceDigest, ClientInstanceID: run.ClientInstanceID, ClientAttemptID: common.GetUUID(), NativeThreadID: common.GetUUID(), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, IssuedAt: now, Deadline: now + 300}
	r := dto.TeamRoleTransportRecoveryRequest{Schema: dto.TeamRoleVerifiedFailureRecoverySchema, Phase: "prepare", RecoveryKey: a.RecoveryID, OriginalStepID: step.ID, ReceiptSequence: a.ReceiptSequence, EvidenceDigest: a.EvidenceDigest, OriginalGrantID: step.GrantID, OriginalRequestKey: step.IdempotencyKey, ClientAttemptID: a.ClientAttemptID, NativeThreadID: a.NativeThreadID, RunVersion: a.RunVersion, WorkerEpoch: a.WorkerEpoch, TaskRevision: a.TaskRevision, NewRequestKey: common.GetUUID()}
	quote := model.TeamRoleQuote{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, OwnerKey: run.OwnerKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, InputSnapshotID: run.InputSnapshotID, ExpiresAt: now + 300, EstimatedQuota: 1, PriceDigest: TeamBytesDigest([]byte("synthetic quote"))}
	return o, a, r, quote
}

func TestVerifiedRoleFailureContinuationPreparesActivatesWithoutReset(t *testing.T) {
	for _, recovered := range []bool{false, true} {
		name := "ordinary request"
		if recovered {
			name = "request from previous recovery"
		}
		t.Run(name, func(t *testing.T) {
			o, a, r, q := failureContinuationFixture(t, recovered)
			s, owner, token := o.Service, o.Authorization.Owner, strings.Repeat("a", 64)
			before := dispatchGrantRecoveryState(t, s, a.RunID)
			grant, err := s.ContinueVerifiedRoleFailure(t.Context(), owner, a, r, token, q)
			require.NoError(t, err)
			require.Equal(t, dto.TeamRoleVerifiedFailureRecoverySchema, grant.TransportRecovery.Schema)
			require.Equal(t, "prepared", grant.TransportRecovery.State)
			again, err := s.ContinueVerifiedRoleFailure(t.Context(), owner, a, r, token, q)
			require.NoError(t, err)
			require.Equal(t, grant.GrantID, again.GrantID)
			r.Phase, r.ActivationNonce, r.NewClientCanonicalDigest = "activate", grant.TransportRecovery.ActivationNonce, TeamBytesDigest([]byte("new canonical request"))
			active, err := s.ContinueVerifiedRoleFailure(t.Context(), owner, a, r, token, q)
			require.NoError(t, err)
			require.Equal(t, "active", active.TransportRecovery.State)
			again, err = s.ContinueVerifiedRoleFailure(t.Context(), owner, a, r, token, q)
			require.NoError(t, err)
			require.Equal(t, active.GrantID, again.GrantID)
			after := dispatchGrantRecoveryState(t, s, a.RunID)
			for _, table := range []string{"team_tasks", "team_model_steps", "team_tool_operations", "team_role_bundle_records"} {
				require.Equal(t, before[table], after[table], table)
			}
			for _, key := range []string{"started_model_steps", "max_model_steps", "reserved_quota", "settled_quota", "max_cost_quota"} {
				require.Equal(t, before["team_runs"][0][key], after["team_runs"][0][key], key)
			}
			var old model.TeamGrant
			require.NoError(t, s.DB.First(&old, "id = ?", r.OriginalGrantID).Error)
			require.Equal(t, "revoked", old.State)
			_, err = s.RenewGrant(t.Context(), owner, a.RunID, old.ID, o.Authorization.Metadata.GrantToken, a.ClientInstanceID)
			require.Error(t, err)
		})
	}
}

func TestVerifiedRoleFailureContinuationRejectsWrongAuthorityAndUnknownWork(t *testing.T) {
	for _, name := range []string{"wrong schema", "wrong evidence", "old request key", "unknown work", "old grant live", "wrong prior recovery", "old not-forwarded entry"} {
		t.Run(name, func(t *testing.T) {
			o, a, r, q := failureContinuationFixture(t, true)
			s := o.Service
			switch name {
			case "wrong schema":
				r.Schema = dto.TeamRoleTransportRecoverySchema
			case "wrong evidence":
				a.EvidenceDigest = TeamBytesDigest([]byte("foreign"))
				r.EvidenceDigest = a.EvidenceDigest
			case "old request key":
				r.NewRequestKey = r.OriginalRequestKey
			case "unknown work":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: a.RunID, State: "unknown", IdempotencyKey: "unresolved"}).Error)
			case "old grant live":
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", r.OriginalGrantID).Update("expires_at", time.Now().Unix()+500).Error)
			case "wrong prior recovery":
				require.NoError(t, s.DB.Model(&model.TeamRoleTransportRecovery{}).Where("run_id = ?", a.RunID).Update("first_model_step_id", "other").Error)
			}
			before := dispatchGrantRecoveryState(t, s, a.RunID)
			var err error
			if name == "old not-forwarded entry" {
				_, err = s.ContinueVerifiedRoleNotForwarded(t.Context(), o.Authorization.Owner, a, r, strings.Repeat("a", 64), q)
			} else {
				_, err = s.ContinueVerifiedRoleFailure(t.Context(), o.Authorization.Owner, a, r, strings.Repeat("a", 64), q)
			}
			require.Error(t, err)
			require.Equal(t, before, dispatchGrantRecoveryState(t, s, a.RunID))
		})
	}
}
