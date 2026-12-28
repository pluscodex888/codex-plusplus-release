package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This is constructed only after the maintenance adapter verifies its current
// signed permit and executor closure. It must never be decoded from HTTP input.
type TeamRoleTransportRecoveryAuthorization struct {
	PreReservationRejection bool `json:"pre_reservation_rejection,omitempty"`
	// Trusted adapter attests executor closure; the transaction independently
	// checks that the predecessor never reserved any request. Not client input.
	UnreservedPredecessor    bool   `json:"unreserved_predecessor,omitempty"`
	Schema                   string `json:"schema"`
	RecoveryID               string `json:"recovery_id"`
	PermitDigest             string `json:"permit_digest"`
	RunID                    string `json:"run_id"`
	TaskID                   string `json:"task_id"`
	OriginalStepID           string `json:"original_step_id"`
	ReceiptSequence          int64  `json:"receipt_sequence"`
	EvidenceDigest           string `json:"evidence_digest"`
	ClientInstanceID         string `json:"client_instance_id"`
	ClientAttemptID          string `json:"client_attempt_id"`
	NativeThreadID           string `json:"native_thread_id"`
	RunVersion               int64  `json:"run_version"`
	WorkerEpoch              int64  `json:"worker_epoch"`
	TaskRevision             int64  `json:"task_revision"`
	IssuedAt                 int64  `json:"issued_at"`
	Deadline                 int64  `json:"deadline"`
	PredecessorGrantID       string `json:"predecessor_grant_id,omitempty"`
	PredecessorPermitDigest  string `json:"predecessor_permit_digest,omitempty"`
	PredecessorDeadline      int64  `json:"predecessor_deadline,omitempty"`
	PredecessorEventSequence int64  `json:"predecessor_event_sequence,omitempty"`
}

func roleTransportRecoveryDenied() error {
	return teamProtocolError("team_role_transport_recovery_denied", 409, "role continuation requires a reconciled rejection and current successor authority")
}

// Prepare creates an inert new grant; activation is a separate current-permit,
// token and nonce CAS. Neither phase sends a model request or resets a counter.
func (s TeamRunService) ContinueVerifiedRoleNotForwarded(ctx context.Context, owner TeamOwner, a TeamRoleTransportRecoveryAuthorization, request dto.TeamRoleTransportRecoveryRequest, token string, quote model.TeamRoleQuote) (*dto.TeamExecutionGrant, error) {
	return s.continueVerifiedRole(ctx, owner, a, request, token, quote, false)
}

// The failed request was sent. Its server-held refund receipt is a distinct
// authority; never route it through the not-forwarded proof contract.
func (s TeamRunService) ContinueVerifiedRoleFailure(ctx context.Context, owner TeamOwner, a TeamRoleTransportRecoveryAuthorization, request dto.TeamRoleTransportRecoveryRequest, token string, quote model.TeamRoleQuote) (*dto.TeamExecutionGrant, error) {
	if a.PreReservationRejection {
		return nil, roleTransportRecoveryDenied()
	}
	return s.continueVerifiedRole(ctx, owner, a, request, token, quote, true)
}

func (s TeamRunService) continueVerifiedRole(ctx context.Context, owner TeamOwner, a TeamRoleTransportRecoveryAuthorization, request dto.TeamRoleTransportRecoveryRequest, token string, quote model.TeamRoleQuote, verifiedFailure bool) (*dto.TeamExecutionGrant, error) {
	denied := roleTransportRecoveryDenied()
	now := time.Now().Unix()
	schema, eventKind, receiptSchema, receiptState := dto.TeamRoleTransportRecoverySchema, "role.transport_rejection_reconciled", "team-role-not-forwarded-reconciliation/v1", "failed"
	if verifiedFailure {
		schema, eventKind = dto.TeamRoleVerifiedFailureRecoverySchema, "role.failure_reconciled"
	}
	if a.PreReservationRejection {
		schema, eventKind, receiptSchema, receiptState = dto.TeamRolePreReservationRecoverySchema, teamPreReservationEvent, teamPreReservationReceipt, "not_created"
		if a.OriginalStepID != "" || request.OriginalStepID != "" {
			return nil, denied
		}
	}
	if a.Schema != "team-role-transport-recovery-authorization/v1" || !validTeamIdentifier(a.RecoveryID) || !teamSHA256Digest(a.PermitDigest) ||
		a.IssuedAt <= 0 || a.IssuedAt > now || a.Deadline <= now || a.Deadline-a.IssuedAt > 600 ||
		request.Schema != schema || request.Phase != "prepare" && request.Phase != "activate" || request.RecoveryKey != a.RecoveryID ||
		request.OriginalStepID != a.OriginalStepID || request.ReceiptSequence != a.ReceiptSequence || request.EvidenceDigest != a.EvidenceDigest ||
		request.ClientAttemptID != a.ClientAttemptID || request.NativeThreadID != a.NativeThreadID || request.RunVersion != a.RunVersion || request.WorkerEpoch != a.WorkerEpoch || request.TaskRevision != a.TaskRevision ||
		!validTeamIdentifier(request.NewRequestKey) || request.NewRequestKey == request.OriginalRequestKey || !validTeamIdentifier(request.OriginalGrantID) ||
		ValidateTeamDispatchGrantToken(token) != nil || !validTeamIdentifier(a.ClientAttemptID) || !validTeamIdentifier(a.NativeThreadID) {
		return nil, denied
	}
	if request.Phase == "prepare" && (request.ActivationNonce != "" || request.NewClientCanonicalDigest != "") ||
		request.Phase == "activate" && (request.ActivationNonce == "" || !teamSHA256Digest(request.NewClientCanonicalDigest)) {
		return nil, denied
	}
	if request.ResumeGrantID == "" {
		if request.ResumeGrantToken != "" || a.PredecessorGrantID != "" || a.PredecessorPermitDigest != "" || a.PredecessorDeadline != 0 || a.PredecessorEventSequence != 0 || a.UnreservedPredecessor {
			return nil, denied
		}
	} else if !validTeamIdentifier(request.ResumeGrantID) || request.ResumeGrantID != a.PredecessorGrantID || !teamSHA256Digest(a.PredecessorPermitDigest) || a.PredecessorDeadline <= 0 || a.PredecessorEventSequence <= a.ReceiptSequence || ValidateTeamDispatchGrantToken(request.ResumeGrantToken) != nil {
		return nil, denied
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, a.RunID, a.TaskID)
	if err != nil {
		return nil, err
	}
	var response *dto.TeamExecutionGrant
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if a.Deadline <= time.Now().Unix() {
			return denied
		}
		run, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), a.RunID)
		if err != nil {
			return err
		}
		var task model.TeamTask
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", a.TaskID, a.RunID).First(&task).Error != nil ||
			run.ClientInstanceID != a.ClientInstanceID || run.Version != a.RunVersion || run.WorkerEpoch != a.WorkerEpoch || task.PlanVersion != a.RunVersion || task.WorkerEpoch != a.WorkerEpoch || task.Version != a.TaskRevision || task.State != "running" ||
			task.RoleKey == model.TeamRoleArt || task.Purpose == "goal_patrol" || len(prepared.Bundle.VisualDesignRefs) != 0 {
			return denied
		}
		if err = prepared.ValidateLocked(tx, *run, task); err != nil {
			return err
		}
		var event model.TeamRunEvent
		var receipt struct {
			Result TeamRoleNotForwardedReconciliation `json:"result"`
			Proof  model.TeamDocument                 `json:"proof"`
		}
		if tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, a.ReceiptSequence, eventKind).First(&event).Error != nil {
			return denied
		}
		if verifiedFailure {
			bound, err := verifiedRoleFailureContinuationReceipt(event, *run, task, a)
			if err != nil {
				return err
			}
			receipt.Result = *bound
		} else if common.Unmarshal([]byte(event.Payload), &receipt) != nil ||
			receipt.Result.RunID != run.ID || receipt.Result.TaskID != task.ID || receipt.Result.StepID != a.OriginalStepID || receipt.Result.EvidenceDigest != a.EvidenceDigest || TeamBytesDigest([]byte(receipt.Proof)) != a.EvidenceDigest || receipt.Result.ReceiptSequence != a.ReceiptSequence || receipt.Result.State != receiptState || receipt.Result.Schema != receiptSchema {
			return denied
		}
		var old model.TeamModelStep
		var original model.TeamGrant
		var claim model.TeamRoleRelayAttempt
		if a.PreReservationRejection {
			var proof TeamRolePreReservationProof
			if common.DecodeJsonStrict([]byte(receipt.Proof), &proof) != nil || proof.GrantID != request.OriginalGrantID || proof.RequestKey != request.OriginalRequestKey || proof.ClientAttemptID != a.ClientAttemptID || proof.NativeThreadID != a.NativeThreadID || proof.ClientInstanceID != a.ClientInstanceID || proof.TaskRevision != task.Version || receipt.Result.ClaimID != "" {
				return denied
			}
			if err = requireTeamPreReservationUnconsumed(tx, run.ID, task.ID, proof.GrantID, proof.RequestKey); err != nil {
				return err
			}
			// This value carries only lookup fields. No model step is created or saved.
			old.GrantID, old.IdempotencyKey = proof.GrantID, proof.RequestKey
		} else if tx.Where("id = ? AND run_id = ? AND task_id = ?", a.OriginalStepID, run.ID, task.ID).First(&old).Error != nil || old.State != "failed" || old.ReservedQuota != 0 || old.ActualQuota != 0 || old.BillingConfirmed == nil || !*old.BillingConfirmed || old.ResponseDigest != "" || len(old.ResponseJSON) != 0 || old.IdempotencyKey != request.OriginalRequestKey || old.GrantID != request.OriginalGrantID {
			return denied
		}
		if tx.Where("id = ? AND run_id = ? AND task_id = ?", old.GrantID, run.ID, task.ID).First(&original).Error != nil || (original.State != "active" && !(verifiedFailure && original.State == "revoked")) || original.FlowCheckID != "" || original.ReportCorrectionID != "" || original.TransportRecoveryID != "" && !verifiedFailure || original.VisualBindingDigest != "" || original.RunVersion != run.Version || original.WorkerEpoch != run.WorkerEpoch || original.TokenHash == TeamBytesDigest([]byte(token)) {
			return denied
		}
		if verifiedFailure {
			if err = validateVerifiedFailureSourceTx(tx, event, *run, task, old, original); err != nil {
				return err
			}
		}
		if !a.PreReservationRejection && (tx.Where("id = ? AND run_id = ?", old.ID, run.ID).First(&claim).Error != nil || claim.ClaimID != receipt.Result.ClaimID || claim.WireDigest != receipt.Result.WireDigest) {
			return denied
		}
		var row model.TeamRoleTransportRecovery
		lookup := tx.Clauses(clause.Locking{Strength: "UPDATE"})
		if a.PreReservationRejection {
			lookup = lookup.Where("pre_reservation_rejection = ? AND original_grant_id = ? AND original_request_key = ?", true, original.ID, request.OriginalRequestKey)
		} else {
			lookup = lookup.Where("original_model_step_id = ?", old.ID)
		}
		err = lookup.First(&row).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			var grant model.TeamGrant
			if row.VerifiedFailure != verifiedFailure || row.PreReservationRejection != a.PreReservationRejection || row.ID != a.RecoveryID || row.OwnerKey != run.OwnerKey || row.TaskID != task.ID || row.ReceiptSequence != a.ReceiptSequence || row.EvidenceDigest != a.EvidenceDigest || row.ClientAttemptID != a.ClientAttemptID || row.NativeThreadID != a.NativeThreadID || row.NewRequestKey != request.NewRequestKey || row.BundleDigest != prepared.Bundle.Digest {
				return denied
			}
			if request.ResumeGrantID != "" {
				if err = prepareRoleTransportRecoverySuccessorTx(tx, run, task, &row, a, request, token, quote); err != nil {
					return err
				}
			} else if err = resolveRoleTransportRecoveryLeaseTx(tx, &row, row.GrantID, true); err != nil {
				return err
			}
			if row.PermitDigest != a.PermitDigest || row.Deadline > a.Deadline || row.Deadline <= time.Now().Unix() ||
				tx.Where("id = ? AND transport_recovery_id = ?", row.GrantID, row.ID).First(&grant).Error != nil || grant.TokenHash != TeamBytesDigest([]byte(token)) {
				return denied
			}
			if row.State == "prepared" && run.State != "paused" && !(row.UnreservedPredecessor && run.State == "running") || row.State == "active" && run.State != "running" {
				return denied
			}
			if request.Phase == "activate" {
				if row.ActivationNonce != request.ActivationNonce || row.State != "prepared" && row.State != "active" ||
					row.State == "active" && row.NewClientCanonicalDigest != request.NewClientCanonicalDigest {
					return denied
				}
				if row.State == "prepared" {
					if (run.State != "paused" && !(row.UnreservedPredecessor && run.State == "running")) || grant.State != "prepared" || row.FirstModelStepID != "" || run.StartedModelSteps != row.RunStartedModelSteps || task.StartedModelSteps != row.TaskStartedModelSteps || run.ReservedQuota != 0 {
						return denied
					}
					if err = requireRoleTransportRecoveryQuiescent(tx, run.ID); err != nil {
						return err
					}
					var used int64
					if err = tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", run.ID, row.NewRequestKey).Count(&used).Error; err != nil {
						return err
					}
					if used != 0 {
						return denied
					}
					row.State, row.ActivatedAt, row.NewClientCanonicalDigest = "active", time.Now().Unix(), request.NewClientCanonicalDigest
					if verifiedFailure {
						// Expired ordinary grants must not be renewed after this new
						// attempt activates. Retain every historical grant and revoke
						// only execution authority for this same task.
						if err = tx.Model(&model.TeamGrant{}).Where("run_id = ? AND task_id = ? AND id <> ? AND state IN ?", run.ID, task.ID, grant.ID, []string{"active", "prepared"}).Update("state", "revoked").Error; err != nil {
							return err
						}
					}
					grant.State, run.State = "active", "running"
					if err = activateRoleTransportRecoveryLeaseTx(tx, row); err != nil {
						return err
					}
					if err = tx.Save(&grant).Error; err != nil {
						return err
					}
					if err = tx.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("state", run.State).Error; err != nil {
						return err
					}
					if err = persistTeamRunEventTx(tx, run, "role.transport_continuation_activated", map[string]any{"recovery_id": row.ID, "grant_id": grant.ID, "task_id": task.ID, "new_request_key": row.NewRequestKey, "new_client_canonical_digest": row.NewClientCanonicalDigest, "deadline": row.Deadline}); err != nil {
						return err
					}
				}
			}
			response = roleTransportRecoveryGrant(*run, task, prepared.Bundle, grant, row, token)
			return nil
		}
		if request.ResumeGrantID != "" || request.Phase != "prepare" || run.State != "paused" || run.EventSequence != a.ReceiptSequence || run.ReservedQuota != 0 || original.ExpiresAt > now || original.State != "active" {
			return denied
		}
		if err = requireRoleTransportRecoveryQuiescent(tx, run.ID); err != nil {
			return err
		}
		var used int64
		if err = tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", run.ID, request.NewRequestKey).Count(&used).Error; err != nil {
			return err
		}
		if used != 0 {
			return denied
		}
		if task.StartedModelSteps >= task.MaxModelSteps || run.StartedModelSteps >= run.MaxModelSteps {
			return teamProtocolError("team_budget_exhausted", 409, "team execution budget is exhausted")
		}
		if quote.ID == "" || quote.RunID != run.ID || quote.TaskID != task.ID || quote.OwnerKey != run.OwnerKey || quote.Model != task.Model || quote.ReasoningEffort != task.ReasoningEffort || quote.InputSnapshotID != run.InputSnapshotID || quote.ExpiresAt <= now || quote.EstimatedQuota < 0 || quote.PriceDigest == "" {
			return denied
		}
		if err = validateTeamWorkstreamBudget(tx, *run, quote.EstimatedQuota); err != nil {
			return err
		}
		if err = ValidateExpertTaskClaimLocked(tx, *run, task); err != nil {
			return err
		}
		var binding model.TeamWorkspaceBinding
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error != nil || binding.ClientInstanceID != run.ClientInstanceID || binding.SessionID != run.SessionID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch || binding.LatestReceiptID != run.InputSnapshotID {
			return denied
		}
		row = model.TeamRoleTransportRecovery{ID: a.RecoveryID, RunID: run.ID, TaskID: task.ID, OwnerKey: run.OwnerKey, OriginalModelStepID: old.ID, PreReservationRejection: a.PreReservationRejection, OriginalGrantID: original.ID, OriginalRequestKey: old.IdempotencyKey, OriginalClaimID: receipt.Result.ClaimID, ReceiptSequence: a.ReceiptSequence, EvidenceDigest: a.EvidenceDigest, PermitDigest: a.PermitDigest, ClientInstanceID: run.ClientInstanceID, ClientAttemptID: a.ClientAttemptID, NativeThreadID: a.NativeThreadID, BundleDigest: prepared.Bundle.Digest, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, RunStartedModelSteps: run.StartedModelSteps, TaskStartedModelSteps: task.StartedModelSteps, GrantID: common.GetUUID(), QuoteID: quote.ID, NewRequestKey: request.NewRequestKey, ActivationNonce: common.GetUUID(), State: "prepared", Deadline: min(a.Deadline, quote.ExpiresAt), CreatedAt: now}
		row.VerifiedFailure = verifiedFailure
		grant := model.TeamGrant{ID: row.GrantID, RunID: run.ID, TaskID: task.ID, DispatchID: original.DispatchID, TransportRecoveryID: row.ID, TokenHash: TeamBytesDigest([]byte(token)), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "prepared", ExpiresAt: row.Deadline, CreatedAt: now}
		for _, value := range []any{&quote, &row, &grant} {
			if err = tx.Create(value).Error; err != nil {
				return err
			}
		}
		if err = persistTeamRunEventTx(tx, run, "role.transport_continuation_prepared", map[string]any{"recovery_id": row.ID, "task_id": task.ID, "original_step_id": old.ID, "grant_id": grant.ID, "receipt_sequence": row.ReceiptSequence, "deadline": row.Deadline}); err != nil {
			return err
		}
		response = roleTransportRecoveryGrant(*run, task, prepared.Bundle, grant, row, token)
		return nil
	})
	return response, err
}

func requireRoleTransportRecoveryQuiescent(tx *gorm.DB, runID string) error {
	for _, query := range []*gorm.DB{tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", runID, []string{"prepared", "reserved", "sent", "unknown"}), tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", runID, []string{"admitted", "unknown"})} {
		var count int64
		if err := query.Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return roleTransportRecoveryDenied()
		}
	}
	return nil
}

func roleTransportRecoveryGrant(run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, grant model.TeamGrant, row model.TeamRoleTransportRecovery, token string) *dto.TeamExecutionGrant {
	result := &dto.TeamExecutionGrant{GrantID: grant.ID, DispatchID: grant.DispatchID, Token: token, RunID: run.ID, TaskID: task.ID, RoleKey: task.RoleKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, WorkerEpoch: run.WorkerEpoch, RunVersion: run.Version, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, CapabilitiesDigest: run.CapabilitiesDigest, ExpiresAt: grant.ExpiresAt, BundleDigest: bundle.Digest, AllowedTools: bundle.AllowedTools, WritePaths: bundle.WritePaths, ServerNow: time.Now().Unix(), TransportRecovery: &dto.TeamRoleTransportRecoveryAuthority{Schema: dto.TeamRoleTransportRecoverySchema, ID: row.ID, RecoveryKey: row.ID, ClaimID: row.OriginalClaimID, State: row.State, OriginalStepID: row.OriginalModelStepID, OriginalGrantID: row.OriginalGrantID, OriginalRequestKey: row.OriginalRequestKey, ReceiptSequence: row.ReceiptSequence, EvidenceDigest: row.EvidenceDigest, ClientAttemptID: row.ClientAttemptID, NativeThreadID: row.NativeThreadID, NewRequestKey: row.NewRequestKey, NewClientCanonicalDigest: row.NewClientCanonicalDigest, RunVersion: row.RunVersion, WorkerEpoch: row.WorkerEpoch, TaskRevision: row.TaskRevision, ActivationNonce: row.ActivationNonce, Deadline: row.Deadline, PredecessorGrantID: row.LeasePreviousGrantID, PredecessorDeadline: row.LeasePreviousDeadline, PredecessorEventSequence: row.LeasePreviousEvent}}
	result.TransportRecovery.UnreservedPredecessor = row.UnreservedPredecessor
	if row.VerifiedFailure {
		result.TransportRecovery.Schema = dto.TeamRoleVerifiedFailureRecoverySchema
	}
	if row.PreReservationRejection {
		result.TransportRecovery.Schema = dto.TeamRolePreReservationRecoverySchema
	}
	if row.CompletedResponseJSON != "" {
		var binding dto.TeamRoleCompletedResponseBinding
		_ = common.Unmarshal([]byte(row.CompletedResponseJSON), &binding) // Validated when resolving the lease.
		result.TransportRecovery.Schema = dto.TeamRoleCompletedResponseRecoverySchema
		result.TransportRecovery.CompletedResponse = &binding
		result.TransportRecovery.DeliveryTurnID, result.TransportRecovery.DeliveryProposalDigest, result.TransportRecovery.DeliveryInputDigest = row.DeliveryTurnID, row.DeliveryProposalDigest, row.DeliveryInputDigest
	}
	if row.DeliveredRejectionJSON != "" {
		var rejection dto.TeamRoleDeliveredRejectionBinding
		_ = common.Unmarshal([]byte(row.DeliveredRejectionJSON), &rejection)
		result.TransportRecovery.Schema = dto.TeamRoleDeliveredRejectionRecoverySchema
		result.TransportRecovery.DeliveredRejection = &rejection
		result.TransportRecovery.ResumeTurnID, result.TransportRecovery.ResumeProposalDigest, result.TransportRecovery.ResumeInputDigest, result.TransportRecovery.ResumeRequestKey = row.ResumeTurnID, row.ResumeProposalDigest, row.ResumeInputDigest, row.ResumeRequestKey
	}
	return result
}

func readTeamRoleTransportRecoveryTx(tx *gorm.DB, grant model.TeamGrant, run model.TeamRun, task model.TeamTask, current bool) (*model.TeamRoleTransportRecovery, error) {
	if grant.TransportRecoveryID == "" {
		return nil, nil
	}
	var row model.TeamRoleTransportRecovery
	if tx.Where("id = ? AND run_id = ? AND task_id = ? AND owner_key = ?", grant.TransportRecoveryID, run.ID, task.ID, run.OwnerKey).First(&row).Error != nil {
		return nil, roleTransportRecoveryDenied()
	}
	if err := resolveRoleTransportRecoveryLeaseTx(tx, &row, grant.ID, current); err != nil {
		return nil, err
	}
	if row.GrantID != grant.ID || row.State != "active" || row.ClientInstanceID != run.ClientInstanceID || row.RunVersion != run.Version || row.WorkerEpoch != run.WorkerEpoch || row.TaskRevision != task.Version || grant.ExpiresAt != row.Deadline || current && row.Deadline <= time.Now().Unix() {
		return nil, roleTransportRecoveryDenied()
	}
	var old model.TeamGrant
	// Failure activation revokes the old send capability. It remains immutable
	// provenance; requiring it active here would reject every successful activation.
	oldState := "active"
	if row.VerifiedFailure {
		oldState = "revoked"
	}
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", row.OriginalGrantID, run.ID, task.ID).First(&old).Error != nil || old.State != oldState || old.RunVersion != run.Version || old.WorkerEpoch != run.WorkerEpoch || old.VisualBindingDigest != "" || old.DispatchID != grant.DispatchID {
		return nil, roleTransportRecoveryDenied()
	}
	return &row, nil
}

func consumeTeamRoleTransportRecoveryTx(tx *gorm.DB, a *TeamRoleRelayAuthorization, stepID string) error {
	if a.TransportRecovery == nil {
		return nil
	}
	var row model.TeamRoleTransportRecovery
	if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", a.TransportRecovery.ID).First(&row).Error != nil {
		return roleTransportRecoveryDenied()
	}
	if err := resolveRoleTransportRecoveryLeaseTx(tx, &row, a.Metadata.GrantID, true); err != nil {
		return err
	}
	if row.State != "active" || row.Deadline <= time.Now().Unix() {
		return roleTransportRecoveryDenied()
	}
	if row.FirstModelStepID == "" {
		if a.Metadata.ModelStepIdempotencyKey != row.NewRequestKey || a.clientCanonicalDigest != row.NewClientCanonicalDigest {
			return roleTransportRecoveryDenied()
		}
		changed := tx.Model(&model.TeamRoleTransportRecovery{}).Where("id = ? AND first_model_step_id = ?", row.ID, "").Update("first_model_step_id", stepID)
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return roleTransportRecoveryDenied()
		}
		return nil
	}
	if a.Metadata.ModelStepIdempotencyKey == row.NewRequestKey {
		return roleTransportRecoveryDenied()
	}
	if err := validateRoleDeliveredRejectionFirstRequest(tx, row, a); err != nil {
		return err
	}
	return nil // Later tool-result rounds use the original remaining task budget.
}

// Both admission and locked reservation bind the first new request to the
// native capture. The original completed key and accounting remain on root.
func validateRoleDeliveredRejectionFirstRequest(tx *gorm.DB, row model.TeamRoleTransportRecovery, a *TeamRoleRelayAuthorization) error {
	if row.DeliveredRejectionJSON == "" {
		return nil
	}
	var count int64
	if err := tx.Model(&model.TeamModelStep{}).Where("grant_id = ?", row.GrantID).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 && (a.Metadata.ModelStepIdempotencyKey != row.ResumeRequestKey || a.clientCanonicalDigest != row.NewClientCanonicalDigest) {
		return roleTransportRecoveryDenied()
	}
	return nil
}
