package service

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ValidateTeamDispatchGrantToken validates the client-generated bearer secret.
// The client must journal 32 cryptographically random bytes as lowercase hex,
// with the original dispatch/request identity, before sending its first grant
// request. A retry reuses those exact bytes; it never infers worker completion.
func ValidateTeamDispatchGrantToken(token string) error {
	if len(token) != 64 {
		return teamProtocolError("team_grant_token_required", 400, "a persisted 32-byte hexadecimal grant token is required")
	}
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != 32 || hex.EncodeToString(decoded) != token {
		return teamProtocolError("team_grant_token_required", 400, "a persisted 32-byte hexadecimal grant token is required")
	}
	return nil
}

// IssueGrantWithDispatchToken creates or recovers one dispatch-bound grant.
// Only the token hash is stored. Recovery neither extends its lease nor starts
// another worker; the caller must consult its durable execution journal.
func (s TeamRunService) IssueGrantWithDispatchToken(ctx context.Context, owner TeamOwner, runID, taskID, clientID, dispatchID, token string) (*dto.TeamExecutionGrant, error) {
	if err := ValidateTeamDispatchGrantToken(token); err != nil {
		return nil, err
	}
	if dispatchID == "" {
		return nil, teamProtocolError("team_dispatch_required", 409, "a durable dispatch admission is required before issuing a grant")
	}
	return s.issueGrant(ctx, owner, runID, taskID, clientID, dispatchID, true, token)
}

// ReplayDispatchGrant runs before controller preparation/admission. An absent
// dispatch ID is supported only to find the original grant by the journaled
// token after a response containing the server-created dispatch ID was lost.
// nil, nil means no grant exists and the task is still ready for admission.
func (s TeamRunService) ReplayDispatchGrant(ctx context.Context, owner TeamOwner, runID, taskID, clientID, dispatchID, token string) (*dto.TeamExecutionGrant, error) {
	return s.replayDispatchGrant(ctx, owner, runID, taskID, clientID, dispatchID, token, nil)
}

// RecoverDispatchGrant observes the original grant even after its lease expires.
// The journaled binding must still match the current assignment. The caller
// obtains no execution authority and must explicitly RenewGrant before sending.
func (s TeamRunService) RecoverDispatchGrant(ctx context.Context, owner TeamOwner, runID, taskID, clientID, dispatchID, token string, binding dto.TeamGrantRecoveryBinding) (*dto.TeamGrantRecoveryDescriptor, error) {
	if !validTeamIdentifier(binding.SessionID) || !validTeamIdentifier(binding.WorkspaceEpoch) || binding.RunVersion < 0 || binding.WorkerEpoch < 0 || binding.TaskRevision <= 0 || !teamSHA256Digest(binding.BundleDigest) {
		return nil, teamProtocolError("team_grant_recovery_invalid", 400, "the journaled grant recovery binding is required")
	}
	grant, err := s.replayDispatchGrant(ctx, owner, runID, taskID, clientID, dispatchID, token, &binding)
	if err != nil {
		return nil, err
	}
	if grant == nil {
		return nil, teamProtocolError("team_grant_recovery_unavailable", 409, "no original dispatch grant is available")
	}
	return &dto.TeamGrantRecoveryDescriptor{Schema: "team-grant-recovery/v1", GrantID: grant.GrantID, DispatchID: grant.DispatchID, RunID: grant.RunID, TaskID: grant.TaskID, ClientInstanceID: grant.ClientInstanceID, ExpiresAt: grant.ExpiresAt, ExecutionLifetime: grant.ExecutionLifetime, ServerNow: grant.ServerNow, ExecutionAuthorized: false, RenewalRequired: grant.ExpiresAt <= time.Now().Unix(), TeamGrantRecoveryBinding: binding}, nil
}

func (s TeamRunService) replayDispatchGrant(ctx context.Context, owner TeamOwner, runID, taskID, clientID, dispatchID, token string, recovery *dto.TeamGrantRecoveryBinding) (*dto.TeamExecutionGrant, error) {
	if err := ValidateTeamDispatchGrantToken(token); err != nil {
		return nil, err
	}
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	readOnlyLifetime := false
	if recovery != nil && run.State == "paused" {
		frozen, e := s.ReadRoleBundle(ctx, owner, runID, taskID)
		if e != nil {
			return nil, e
		}
		readOnlyLifetime = frozen.Bundle.ExecutionLifetime != nil
	}
	if run.State != "running" && !readOnlyLifetime || run.ClientInstanceID != clientID {
		return nil, teamProtocolError("team_grant_denied", 409, "run is not ready for this client")
	}
	query := s.DB.WithContext(ctx).Where("run_id = ? AND task_id = ? AND dispatch_id <> ?", runID, taskID, "")
	if dispatchID != "" {
		query = query.Where("dispatch_id = ?", dispatchID)
	} else {
		query = query.Where("token_hash = ?", TeamBytesDigest([]byte(token)))
	}
	var existing []model.TeamGrant
	if err = query.Limit(2).Find(&existing).Error; err != nil {
		return nil, err
	}
	conflict := teamProtocolError("team_grant_idempotency_conflict", 409, "grant request does not match the original dispatch grant")
	if len(existing) > 1 {
		return nil, conflict
	}
	if len(existing) == 0 {
		var task model.TeamTask
		if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, teamProtocolError("team_grant_denied", 409, "task is not available for this grant request")
			}
			return nil, err
		}
		if task.State != "ready" {
			// Initial issuance may have committed between the identity query
			// and this task read. Its grant must now be visible as well.
			if err = query.Limit(2).Find(&existing).Error; err != nil {
				return nil, err
			}
			if len(existing) != 1 {
				return nil, conflict
			}
		} else {
			return nil, nil
		}
	}
	identity := existing[0]
	if subtle.ConstantTimeCompare([]byte(identity.TokenHash), []byte(TeamBytesDigest([]byte(token)))) != 1 {
		return nil, conflict
	}
	if identity.State != "active" || identity.RunVersion != run.Version || identity.WorkerEpoch != run.WorkerEpoch || recovery == nil && identity.ExpiresAt <= time.Now().Unix() {
		return nil, teamProtocolError("team_grant_denied", 409, "execution grant is invalid, expired or revoked")
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, taskID)
	if err != nil {
		return nil, err
	}
	var result *dto.TeamExecutionGrant
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lockedRun, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if err != nil {
			return err
		}
		var task model.TeamTask
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
			return err
		}
		result, err = replayTeamDispatchGrantTx(tx, owner, *lockedRun, task, identity.DispatchID, clientID, token, prepared, recovery)
		if err == nil && result == nil {
			return conflict
		}
		return err
	})
	return result, err
}

// The caller already holds run and task locks. The dispatch lock also orders
// this read against its lease/terminal events; no replay performs a write.
func replayTeamDispatchGrantTx(tx *gorm.DB, owner TeamOwner, run model.TeamRun, task model.TeamTask, dispatchID, clientID, token string, prepared *VerifiedRoleBundle, recovery *dto.TeamGrantRecoveryBinding) (*dto.TeamExecutionGrant, error) {
	var dispatch model.TeamDispatchRecord
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ?", dispatchID, teamScopeKey(owner.UserID, owner.AnswerUserID), run.ID, task.ID).First(&dispatch).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch admission does not match the current task")
		}
		return nil, err
	}
	var grants []model.TeamGrant
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND task_id = ? AND dispatch_id = ?", run.ID, task.ID, dispatchID).Limit(2).Find(&grants).Error; err != nil {
		return nil, err
	}
	if len(grants) == 0 {
		return nil, nil
	}
	conflict := teamProtocolError("team_grant_idempotency_conflict", 409, "grant request does not match the original dispatch grant")
	if len(grants) != 1 || subtle.ConstantTimeCompare([]byte(grants[0].TokenHash), []byte(TeamBytesDigest([]byte(token)))) != 1 {
		return nil, conflict
	}
	grant := grants[0]
	readOnlyLifetime := recovery != nil && prepared.Bundle.ExecutionLifetime != nil && run.State == "paused"
	if run.State != "running" && !readOnlyLifetime || run.ClientInstanceID != clientID || grant.State != "active" || recovery == nil && grant.ExpiresAt <= time.Now().Unix() || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch || task.WorkerEpoch != run.WorkerEpoch || task.PlanVersion != run.Version || task.State != "running" && task.State != "waiting_tool" {
		return nil, teamProtocolError("team_grant_denied", 409, "execution grant is invalid, expired or revoked")
	}
	if dispatch.UserID != owner.UserID || dispatch.AnswerUserID != owner.AnswerUserID || dispatch.SessionID != run.SessionID || dispatch.WorkspaceEpoch != run.WorkspaceEpoch || dispatch.RunVersion != run.Version || dispatch.WorkerEpoch != run.WorkerEpoch || task.Version != dispatch.TaskRevision+1 || dispatch.State != TeamDispatchLeased && dispatch.State != TeamDispatchSent {
		return nil, teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch admission no longer matches the grant")
	}
	if recovery != nil && (recovery.SessionID != run.SessionID || recovery.WorkspaceEpoch != run.WorkspaceEpoch || recovery.RunVersion != run.Version || recovery.WorkerEpoch != run.WorkerEpoch || recovery.TaskRevision != dispatch.TaskRevision || recovery.BundleDigest != prepared.Bundle.Digest) {
		return nil, teamProtocolError("team_grant_idempotency_conflict", 409, "grant recovery does not match its journaled assignment")
	}
	current := *prepared
	// A concurrent initial issuance changes ready -> running and increments
	// only the task version. Its immutable inputs must still match exactly.
	current.Task.Version = task.Version
	if err := current.ValidateLocked(tx, run, task); err != nil {
		return nil, err
	}
	admitted := current
	admitted.Task.Version = dispatch.TaskRevision
	if err := validateTaskDispatchBundleTx(tx, dispatchID, &admitted); err != nil {
		return nil, err
	}
	if current.Bundle.Deadline <= time.Now().Unix() && !(recovery != nil && current.Bundle.ExecutionLifetime != nil) {
		return nil, teamProtocolError("team_role_quote_expired", 409, "role execution quote or deadline has expired")
	}
	if recovery == nil {
		if err := authorizeTeamRoleLifetime(current.Bundle); err != nil {
			return nil, err
		}
	}
	if err := ValidateExpertTaskClaimLocked(tx, run, task); err != nil {
		return nil, err
	}
	bindings, err := authorizeTeamVisualTaskTx(tx, run, task, grant.ID)
	if err != nil {
		return nil, err
	}
	if len(bindings) == 0 && grant.VisualBindingDigest != "" || len(bindings) > 0 && grant.VisualBindingDigest != bindings[0].BindingDigest {
		return nil, teamVisualProtectionClosed()
	}
	var spec dto.TeamPlannedTask
	if err = common.Unmarshal([]byte(task.Specification), &spec); err != nil {
		return nil, err
	}
	result := &dto.TeamExecutionGrant{GrantID: grant.ID, DispatchID: dispatchID, Token: token, RunID: run.ID, TaskID: task.ID, RoleKey: task.RoleKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, WorkerEpoch: grant.WorkerEpoch, RunVersion: grant.RunVersion, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, CapabilitiesDigest: run.CapabilitiesDigest, ExpiresAt: grant.ExpiresAt, AllowedTools: spec.AllowedTools, WritePaths: spec.WritePaths, BundleDigest: current.Bundle.Digest}
	result.VisualExecution = teamVisualExecutionDescriptor(grant.VisualBindingDigest)
	observeTeamRoleLifetime(result, current.Bundle)
	return result, nil
}
