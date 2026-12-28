package service

import (
	"crypto/subtle"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const roleUnreservedPredecessorLeaseKind = "unreserved_predecessor"

// Only the request-local view changes. Never Save this view over the original
// recovery: its first grant, permit, nonce, quote and deadline are historical.
func resolveRoleTransportRecoveryLeaseTx(tx *gorm.DB, row *model.TeamRoleTransportRecovery, grantID string, current bool) error {
	if row.GrantID != grantID {
		var lease model.TeamRoleTransportRecoveryLease
		if err := tx.Where("recovery_id = ? AND grant_id = ?", row.ID, grantID).First(&lease).Error; err != nil {
			return roleTransportRecoveryDenied()
		}
		row.GrantID, row.QuoteID, row.PermitDigest = lease.GrantID, lease.QuoteID, lease.PermitDigest
		row.ActivationNonce, row.State, row.Deadline = lease.ActivationNonce, lease.State, lease.Deadline
		row.NewClientCanonicalDigest, row.ActivatedAt = lease.NewClientCanonicalDigest, lease.ActivatedAt
		row.LeasePreviousGrantID, row.LeasePreviousDeadline, row.LeasePreviousEvent = lease.PreviousGrantID, lease.PreviousDeadline, lease.PredecessorEventSequence
		row.EnvironmentEarliestAt, row.CreatedAt = row.CreatedAt, lease.CreatedAt
		row.UnreservedPredecessor = lease.ContinuationKind == roleUnreservedPredecessorLeaseKind
		if lease.ContinuationKind != "" && lease.ContinuationKind != roleCompletedResponseLeaseKind && lease.ContinuationKind != roleDeliveredRejectionLeaseKind && !row.UnreservedPredecessor {
			return roleTransportRecoveryDenied()
		}
		if lease.ContinuationKind == roleCompletedResponseLeaseKind {
			var completed dto.TeamRoleCompletedResponseBinding
			if common.Unmarshal([]byte(lease.CompletedResponseJSON), &completed) != nil || !validRoleCompletedResponseBinding(completed) || completed.SourceGrantID != lease.PreviousGrantID {
				return roleTransportRecoveryDenied()
			}
			if completed.StepID == row.FirstModelStepID {
				if completed.RequestKey != row.NewRequestKey {
					return roleTransportRecoveryDenied()
				}
			} else {
				prior, err := validateRoleCompletedCorrectionSourceTx(tx, *row, completed, lease.PredecessorEventSequence)
				if err != nil {
					return err
				}
				if lease.PreviousDeadline != prior.Deadline || lease.RunStartedModelSteps != prior.RunStartedModelSteps+1 || lease.TaskStartedModelSteps != prior.TaskStartedModelSteps+1 {
					return roleTransportRecoveryDenied()
				}
			}
			row.CompletedResponseJSON = lease.CompletedResponseJSON
			row.DeliveryTurnID, row.DeliveryProposalDigest, row.DeliveryInputDigest = lease.DeliveryTurnID, lease.DeliveryProposalDigest, lease.DeliveryInputDigest
		}
		if lease.ContinuationKind == roleDeliveredRejectionLeaseKind {
			var bound roleDeliveredRejectionLeaseBinding
			if common.ValidateJSONNoDuplicateObjectKeys([]byte(lease.CompletedResponseJSON)) != nil || common.Unmarshal([]byte(lease.CompletedResponseJSON), &bound) != nil || bound.Schema != dto.TeamRoleDeliveredRejectionRecoverySchema || !validRoleCompletedResponseBinding(bound.CompletedResponse) || !validRoleDeliveredRejectionBinding(bound.DeliveredRejection) || bound.CompletedResponse.StepID != row.FirstModelStepID || bound.CompletedResponse.RequestKey != row.NewRequestKey {
				return roleTransportRecoveryDenied()
			}
			if err := validateRoleDeliveredRejectionLeaseLineageTx(tx, lease, bound); err != nil {
				return err
			}
			if lease.State == "prepared" && (bound.ResumeTurnID != "" || bound.ResumeProposalDigest != "" || bound.ResumeInputDigest != "" || bound.ResumeRequestKey != "" || lease.NewClientCanonicalDigest != "") || lease.State == "active" && (!roleTransportTurnID.MatchString(bound.ResumeTurnID) || bound.ResumeTurnID == bound.DeliveredRejection.DeliveryTurnID || !teamSHA256Digest(bound.ResumeProposalDigest) || !teamSHA256Digest(bound.ResumeInputDigest) || !validTeamIdentifier(bound.ResumeRequestKey) || bound.ResumeRequestKey == row.NewRequestKey || bound.ResumeRequestKey == row.OriginalRequestKey || !teamSHA256Digest(lease.NewClientCanonicalDigest)) {
				return roleTransportRecoveryDenied()
			}
			completed, err := common.Marshal(bound.CompletedResponse)
			if err != nil {
				return err
			}
			rejection, err := common.Marshal(bound.DeliveredRejection)
			if err != nil {
				return err
			}
			row.CompletedResponseJSON, row.DeliveredRejectionJSON = model.TeamDocument(completed), model.TeamDocument(rejection)
			row.ResumeTurnID, row.ResumeProposalDigest, row.ResumeInputDigest, row.ResumeRequestKey = bound.ResumeTurnID, bound.ResumeProposalDigest, bound.ResumeInputDigest, bound.ResumeRequestKey
		}
	}
	if current {
		exists, err := teamBudgetCurrentExists(tx.Model(&model.TeamRoleTransportRecoveryLease{}).Where("previous_grant_id = ?", grantID))
		if err != nil {
			return err
		}
		if exists {
			return roleTransportRecoveryDenied()
		}
	}
	return nil
}

// A correction response belongs to its actual active correction lease, not to
// the immutable root's first completed step. Only an already completed, billed
// first correction request is eligible for local delivery. Root fields and all
// previous delivery bindings remain historical and are never overwritten.
func validateRoleCompletedCorrectionSourceTx(tx *gorm.DB, root model.TeamRoleTransportRecovery, b dto.TeamRoleCompletedResponseBinding, eventSequence int64) (*model.TeamRoleTransportRecoveryLease, error) {
	denied := roleTransportRecoveryDenied()
	var prior model.TeamRoleTransportRecoveryLease
	var bound roleDeliveredRejectionLeaseBinding
	if b.StepID == root.FirstModelStepID || b.RequestKey == root.NewRequestKey || b.RequestKey == root.OriginalRequestKey ||
		tx.Where("recovery_id = ? AND grant_id = ?", root.ID, b.SourceGrantID).First(&prior).Error != nil ||
		prior.ContinuationKind != roleDeliveredRejectionLeaseKind || prior.State != "active" || prior.ActivatedAt <= 0 || !teamSHA256Digest(prior.NewClientCanonicalDigest) ||
		common.ValidateJSONNoDuplicateObjectKeys([]byte(prior.CompletedResponseJSON)) != nil || common.Unmarshal([]byte(prior.CompletedResponseJSON), &bound) != nil || bound.Schema != dto.TeamRoleDeliveredRejectionRecoverySchema ||
		!validRoleCompletedResponseBinding(bound.CompletedResponse) || !validRoleDeliveredRejectionBinding(bound.DeliveredRejection) ||
		bound.CompletedResponse.StepID != root.FirstModelStepID || bound.CompletedResponse.RequestKey != root.NewRequestKey ||
		bound.ResumeRequestKey != b.RequestKey || !roleTransportTurnID.MatchString(bound.ResumeTurnID) || bound.ResumeTurnID == bound.DeliveredRejection.DeliveryTurnID || !teamSHA256Digest(bound.ResumeProposalDigest) || !teamSHA256Digest(bound.ResumeInputDigest) {
		return nil, denied
	}
	if err := validateRoleDeliveredRejectionLeaseLineageTx(tx, prior, bound); err != nil {
		return nil, err
	}
	var grant model.TeamGrant
	var step model.TeamModelStep
	var claim model.TeamRoleRelayAttempt
	if tx.Where("id = ? AND run_id = ? AND task_id = ? AND transport_recovery_id = ?", b.SourceGrantID, root.RunID, root.TaskID, root.ID).First(&grant).Error != nil || grant.State != "active" || grant.ExpiresAt != prior.Deadline || grant.RunVersion != root.RunVersion || grant.WorkerEpoch != root.WorkerEpoch ||
		tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", b.StepID, root.RunID, root.TaskID, b.SourceGrantID).First(&step).Error != nil ||
		step.State != "completed" || step.ReservedQuota != 0 || step.ActualQuota < 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed || step.IdempotencyKey != b.RequestKey || step.RequestDigest != b.RequestDigest || step.ResponseDigest != b.ResponseDigest ||
		tx.Where("id = ? AND run_id = ?", step.ID, root.RunID).First(&claim).Error != nil || !validTeamIdentifier(claim.ClaimID) || claim.WireProtocol != "responses" || !teamSHA256Digest(claim.WireDigest) {
		return nil, denied
	}
	for _, pair := range []struct {
		raw    model.TeamDocument
		digest string
	}{{step.RequestJSON, b.RequestDigest}, {step.ResponseJSON, b.ResponseDigest}} {
		digest, err := TeamJSONDigest([]byte(pair.raw))
		if err != nil || digest != pair.digest {
			return nil, denied
		}
	}
	var activated, finished model.TeamRunEvent
	var activation struct {
		GrantID                  string `json:"grant_id"`
		TaskID                   string `json:"task_id"`
		ResumeTurnID             string `json:"resume_turn_id"`
		ResumeProposalDigest     string `json:"resume_proposal_digest"`
		ResumeInputDigest        string `json:"resume_input_digest"`
		ResumeRequestKey         string `json:"resume_request_key"`
		NewClientCanonicalDigest string `json:"new_client_canonical_digest"`
	}
	var finish struct {
		StepID       string `json:"step_id"`
		TaskID       string `json:"task_id"`
		Outcome      string `json:"outcome"`
		ChargedQuota int64  `json:"charged_quota"`
	}
	if eventSequence <= prior.PredecessorEventSequence+2 || tx.Where("run_id = ? AND sequence = ? AND kind = ?", root.RunID, prior.PredecessorEventSequence+2, "role.delivered_rejection_continuation_activated").First(&activated).Error != nil ||
		common.Unmarshal([]byte(activated.Payload), &activation) != nil || activation.GrantID != grant.ID || activation.TaskID != root.TaskID || activation.ResumeTurnID != bound.ResumeTurnID || activation.ResumeProposalDigest != bound.ResumeProposalDigest || activation.ResumeInputDigest != bound.ResumeInputDigest || activation.ResumeRequestKey != bound.ResumeRequestKey || activation.NewClientCanonicalDigest != prior.NewClientCanonicalDigest ||
		tx.Where("run_id = ? AND sequence = ? AND kind = ?", root.RunID, eventSequence, "model_step.finished").First(&finished).Error != nil || common.Unmarshal([]byte(finished.Payload), &finish) != nil || finish.StepID != step.ID || finish.TaskID != root.TaskID || finish.Outcome != "completed" || finish.ChargedQuota != step.ActualQuota {
		return nil, denied
	}
	return &prior, nil
}

// A later prepared lease preserves the same completed response and real denial.
// Walk only immutable, unactivated predecessors back to the original delivery;
// an active correction lease, changed binding or a cycle can never be skipped.
func validateRoleDeliveredRejectionLeaseLineageTx(tx *gorm.DB, lease model.TeamRoleTransportRecoveryLease, bound roleDeliveredRejectionLeaseBinding) error {
	denied := roleTransportRecoveryDenied()
	seen := map[string]bool{lease.GrantID: true}
	for {
		if seen[lease.PreviousGrantID] {
			return denied
		}
		seen[lease.PreviousGrantID] = true
		var previous model.TeamRoleTransportRecoveryLease
		if tx.Where("recovery_id = ? AND grant_id = ?", lease.RecoveryID, lease.PreviousGrantID).First(&previous).Error != nil || previous.Deadline != lease.PreviousDeadline {
			return denied
		}
		if previous.ContinuationKind == roleCompletedResponseLeaseKind {
			var original dto.TeamRoleCompletedResponseBinding
			if previous.State != "active" || lease.PredecessorEventSequence != bound.DeliveredRejection.PredecessorEventSequence || common.Unmarshal([]byte(previous.CompletedResponseJSON), &original) != nil || original != bound.CompletedResponse || original.SourceGrantID != previous.PreviousGrantID || previous.DeliveryTurnID != bound.DeliveredRejection.DeliveryTurnID || previous.DeliveryProposalDigest != bound.DeliveredRejection.DeliveryProposalDigest || previous.DeliveryInputDigest != bound.DeliveredRejection.DeliveryInputDigest {
				return denied
			}
			return nil
		}
		var prior roleDeliveredRejectionLeaseBinding
		var grant model.TeamGrant
		if previous.ContinuationKind != roleDeliveredRejectionLeaseKind || previous.State != "prepared" || previous.ActivatedAt != 0 || previous.NewClientCanonicalDigest != "" ||
			previous.DeliveryTurnID != "" || previous.DeliveryProposalDigest != "" || previous.DeliveryInputDigest != "" ||
			lease.PredecessorEventSequence != previous.PredecessorEventSequence+1 || lease.PermitDigest == previous.PermitDigest || previous.Deadline > lease.CreatedAt ||
			previous.RunStartedModelSteps != lease.RunStartedModelSteps || previous.TaskStartedModelSteps != lease.TaskStartedModelSteps ||
			common.ValidateJSONNoDuplicateObjectKeys([]byte(previous.CompletedResponseJSON)) != nil || common.Unmarshal([]byte(previous.CompletedResponseJSON), &prior) != nil || prior.Schema != bound.Schema || prior.CompletedResponse != bound.CompletedResponse || prior.DeliveredRejection != bound.DeliveredRejection ||
			prior.ResumeTurnID != "" || prior.ResumeProposalDigest != "" || prior.ResumeInputDigest != "" || prior.ResumeRequestKey != "" ||
			tx.Where("id = ? AND transport_recovery_id = ?", previous.GrantID, previous.RecoveryID).First(&grant).Error != nil || grant.State != "prepared" || grant.ExpiresAt != previous.Deadline {
			return denied
		}
		lease = previous
	}
}

func activateRoleTransportRecoveryLeaseTx(tx *gorm.DB, view model.TeamRoleTransportRecovery) error {
	var root model.TeamRoleTransportRecovery
	if err := tx.Where("id = ?", view.ID).First(&root).Error; err != nil {
		return err
	}
	values := map[string]any{"state": view.State, "activated_at": view.ActivatedAt, "new_client_canonical_digest": view.NewClientCanonicalDigest}
	var result *gorm.DB
	if root.GrantID == view.GrantID {
		result = tx.Model(&model.TeamRoleTransportRecovery{}).Where("id = ? AND state = ?", root.ID, "prepared").Updates(values)
	} else {
		result = tx.Model(&model.TeamRoleTransportRecoveryLease{}).Where("recovery_id = ? AND grant_id = ? AND state = ?", root.ID, view.GrantID, "prepared").Updates(values)
	}
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return roleTransportRecoveryDenied()
	}
	return nil
}

// The caller holds the run lock shared with Reserve. A signed, closed predecessor
// plus its protected client token can create one inert successor, never extend
// an old lease or replay a step. All consumption remains on the logical root.
func prepareRoleTransportRecoverySuccessorTx(tx *gorm.DB, run *model.TeamRun, task model.TeamTask, row *model.TeamRoleTransportRecovery, a TeamRoleTransportRecoveryAuthorization, request dto.TeamRoleTransportRecoveryRequest, token string, quote model.TeamRoleQuote) error {
	denied := roleTransportRecoveryDenied()
	previousView := *row
	if err := resolveRoleTransportRecoveryLeaseTx(tx, &previousView, request.ResumeGrantID, false); err != nil {
		return err
	}
	var previous model.TeamGrant
	var original model.TeamGrant
	previousState := "prepared"
	if a.UnreservedPredecessor {
		previousState = "active"
	}
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", row.OriginalGrantID, run.ID, task.ID).First(&original).Error != nil {
		return denied
	}
	if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ? AND transport_recovery_id = ?", request.ResumeGrantID, run.ID, task.ID, row.ID).First(&previous).Error != nil ||
		previous.State != previousState || previous.RunVersion != run.Version || previous.WorkerEpoch != run.WorkerEpoch || previous.DispatchID != original.DispatchID ||
		subtle.ConstantTimeCompare([]byte(previous.TokenHash), []byte(TeamBytesDigest([]byte(request.ResumeGrantToken)))) != 1 ||
		previous.TokenHash == TeamBytesDigest([]byte(token)) || previousView.PermitDigest != a.PredecessorPermitDigest || previousView.PermitDigest == a.PermitDigest ||
		previousView.Deadline != a.PredecessorDeadline || previous.ExpiresAt != previousView.Deadline || previousView.Deadline > time.Now().Unix() ||
		previousView.State != previousState || previousView.CompletedResponseJSON != "" || previousView.DeliveredRejectionJSON != "" ||
		(a.UnreservedPredecessor && (previousView.ActivatedAt <= 0 || !teamSHA256Digest(previousView.NewClientCanonicalDigest))) ||
		(!a.UnreservedPredecessor && (previousView.ActivatedAt != 0 || previousView.NewClientCanonicalDigest != "")) {
		return denied
	}
	// Device authorization clips the deadline separately on each HTTP request.
	// It is a current admission bound, not a new logical intent. The immutable
	// permit digest still binds its signed deadline, and the caller rechecks the
	// stored lease against every current clipped deadline after resolving it.
	identityAuthorization := a
	identityAuthorization.Deadline = 0
	intent, err := common.Marshal([]any{row.ID, request.ResumeGrantID, previous.TokenHash, TeamBytesDigest([]byte(token)), identityAuthorization, row.NewRequestKey})
	if err != nil {
		return err
	}
	digest := TeamBytesDigest(intent)
	var successor model.TeamRoleTransportRecoveryLease
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("previous_grant_id = ?", previous.ID).First(&successor).Error
	if err == nil {
		if successor.RecoveryID != row.ID || successor.RequestDigest != digest || successor.PermitDigest != a.PermitDigest {
			return denied
		}
		return resolveRoleTransportRecoveryLeaseTx(tx, row, successor.GrantID, true)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	expectedRunState := "paused"
	if a.UnreservedPredecessor || previousView.UnreservedPredecessor {
		expectedRunState = "running"
	}
	if request.Phase != "prepare" || run.State != expectedRunState || run.EventSequence != a.PredecessorEventSequence || run.ReservedQuota != 0 ||
		row.FirstModelStepID != "" || row.FirstWireDigest != "" ||
		run.StartedModelSteps != row.RunStartedModelSteps || task.StartedModelSteps != row.TaskStartedModelSteps {
		return denied
	}
	if err = requireRoleTransportRecoveryQuiescent(tx, run.ID); err != nil {
		return err
	}
	grants := tx.Model(&model.TeamGrant{}).Select("id").Where("transport_recovery_id = ?", row.ID)
	for _, query := range []*gorm.DB{
		tx.Model(&model.TeamModelStep{}).Where("grant_id IN (?)", grants),
		tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", run.ID, row.NewRequestKey),
		tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id = ?", run.ID, task.ID),
		tx.Model(&model.TeamGrant{}).Where("transport_recovery_id = ? AND token_hash = ?", row.ID, TeamBytesDigest([]byte(token))),
	} {
		exists, e := teamBudgetCurrentExists(query)
		if e != nil {
			return e
		}
		if exists {
			return denied
		}
	}
	now := time.Now().Unix()
	if quote.ID == "" || quote.RunID != run.ID || quote.TaskID != task.ID || quote.OwnerKey != run.OwnerKey || quote.Model != task.Model || quote.ReasoningEffort != task.ReasoningEffort || quote.InputSnapshotID != run.InputSnapshotID || quote.ExpiresAt <= now || quote.EstimatedQuota < 0 || quote.PriceDigest == "" {
		return denied
	}
	if run.StartedModelSteps >= run.MaxModelSteps || task.StartedModelSteps >= task.MaxModelSteps {
		return teamProtocolError("team_budget_exhausted", 409, "team execution budget is exhausted")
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
	deadline := min(a.Deadline, quote.ExpiresAt)
	if deadline <= now {
		return denied
	}
	successor = model.TeamRoleTransportRecoveryLease{ID: common.GetUUID(), RecoveryID: row.ID, PreviousGrantID: previous.ID, PreviousDeadline: previousView.Deadline, PredecessorEventSequence: a.PredecessorEventSequence, GrantID: common.GetUUID(), PermitDigest: a.PermitDigest, RequestDigest: digest, QuoteID: quote.ID, ActivationNonce: common.GetUUID(), State: "prepared", Deadline: deadline, CreatedAt: now}
	if expectedRunState == "running" {
		successor.ContinuationKind = roleUnreservedPredecessorLeaseKind
	}
	grant := model.TeamGrant{ID: successor.GrantID, RunID: run.ID, TaskID: task.ID, DispatchID: previous.DispatchID, TransportRecoveryID: row.ID, TokenHash: TeamBytesDigest([]byte(token)), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "prepared", ExpiresAt: deadline, CreatedAt: now}
	for _, value := range []any{&quote, &successor, &grant} {
		if err = tx.Create(value).Error; err != nil {
			return err
		}
	}
	if err = persistTeamRunEventTx(tx, run, "role.transport_continuation_lease_prepared", map[string]any{"recovery_id": row.ID, "task_id": task.ID, "receipt_sequence": row.ReceiptSequence, "predecessor_event_sequence": a.PredecessorEventSequence, "previous_grant_id": previous.ID, "previous_permit_digest": previousView.PermitDigest, "previous_deadline": previousView.Deadline, "grant_id": grant.ID, "permit_digest": a.PermitDigest, "deadline": deadline}); err != nil {
		return err
	}
	return resolveRoleTransportRecoveryLeaseTx(tx, row, grant.ID, true)
}
