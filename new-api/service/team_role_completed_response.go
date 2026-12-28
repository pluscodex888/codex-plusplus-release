package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Built by the trusted adapter after verifying the signed, closed window and
// preserved undelivered response evidence. Never decode this from HTTP input.
type TeamRoleCompletedResponseAuthorization struct {
	Schema                  string                                   `json:"schema"`
	RecoveryID              string                                   `json:"recovery_id"`
	PermitDigest            string                                   `json:"permit_digest"`
	RunID                   string                                   `json:"run_id"`
	TaskID                  string                                   `json:"task_id"`
	ClientInstanceID        string                                   `json:"client_instance_id"`
	ClientAttemptID         string                                   `json:"client_attempt_id"`
	NativeThreadID          string                                   `json:"native_thread_id"`
	RunVersion              int64                                    `json:"run_version"`
	WorkerEpoch             int64                                    `json:"worker_epoch"`
	TaskRevision            int64                                    `json:"task_revision"`
	IssuedAt                int64                                    `json:"issued_at"`
	Deadline                int64                                    `json:"deadline"`
	PredecessorGrantID      string                                   `json:"predecessor_grant_id"`
	PredecessorPermitDigest string                                   `json:"predecessor_permit_digest"`
	PredecessorDeadline     int64                                    `json:"predecessor_deadline"`
	SourceEventSequence     int64                                    `json:"source_event_sequence"`
	CompletedResponse       dto.TeamRoleCompletedResponseBinding     `json:"completed_response"`
	CompletedClaimID        string                                   `json:"completed_claim_id"`
	CompletedWireDigest     string                                   `json:"completed_wire_digest"`
	ClosureEvidenceDigest   string                                   `json:"closure_evidence_digest"`
	DeliveredRejection      *dto.TeamRoleDeliveredRejectionBinding   `json:"delivered_rejection,omitempty"`
	PreparedPredecessor     *TeamRolePreparedContinuationPredecessor `json:"prepared_predecessor,omitempty"`
}

// A closed, expired, never activated lease may have one fresh successor. The
// original completed-response and delivered-rejection anchors remain unchanged.
type TeamRolePreparedContinuationPredecessor struct {
	GrantID       string `json:"grant_id"`
	PermitDigest  string `json:"permit_digest"`
	Deadline      int64  `json:"deadline"`
	EventSequence int64  `json:"event_sequence"`
}

const roleCompletedResponseLeaseKind = "completed_response"
const roleDeliveredRejectionLeaseKind = "delivered_rejection"

// Stored only in a delivered_rejection lease's existing JSON column. The old
// completed_response JSON shape and delivery fields retain their meaning.
type roleDeliveredRejectionLeaseBinding struct {
	Schema               string                                `json:"schema"`
	CompletedResponse    dto.TeamRoleCompletedResponseBinding  `json:"completed_response"`
	DeliveredRejection   dto.TeamRoleDeliveredRejectionBinding `json:"delivered_rejection"`
	ResumeTurnID         string                                `json:"resume_turn_id,omitempty"`
	ResumeProposalDigest string                                `json:"resume_proposal_digest,omitempty"`
	ResumeInputDigest    string                                `json:"resume_input_digest,omitempty"`
	ResumeRequestKey     string                                `json:"resume_request_key,omitempty"`
}

func validRoleDeliveredRejectionBinding(b dto.TeamRoleDeliveredRejectionBinding) bool {
	if b.Schema != dto.TeamRoleDeliveredRejectionBindingSchema || b.PredecessorEventSequence <= 0 || !roleTransportTurnID.MatchString(b.DeliveryTurnID) || !validTeamIdentifier(b.ToolCallID) || b.ToolName != "team_verify_task_files" {
		return false
	}
	for _, digest := range []string{b.DeliveryProposalDigest, b.DeliveryInputDigest, b.ArgumentsSHA256, b.RejectionOutputSHA256, b.EvidenceDigest} {
		if !teamSHA256Digest(digest) {
			return false
		}
	}
	return true
}

func validRoleCompletedResponseBinding(b dto.TeamRoleCompletedResponseBinding) bool {
	if b.Schema != dto.TeamRoleCompletedResponseBindingSchema || !validTeamIdentifier(b.SourceGrantID) || !validTeamIdentifier(b.StepID) || !validTeamIdentifier(b.RequestKey) {
		return false
	}
	for _, digest := range []string{b.RequestDigest, b.ResponseDigest, b.TransportSHA256, b.DeliverySSESHA256, b.EvidenceDigest} {
		if !teamSHA256Digest(digest) {
			return false
		}
	}
	return true
}

// This authorizes local delivery of a completed response, never another send of
// that response's request. Later tool-result rounds use ordinary remaining
// budget and fresh request keys. The root recovery and old lease are immutable.
func (s TeamRunService) ContinueVerifiedRoleCompletedResponse(ctx context.Context, owner TeamOwner, a TeamRoleCompletedResponseAuthorization, request dto.TeamRoleCompletedResponseRequest, token string, quote model.TeamRoleQuote) (*dto.TeamExecutionGrant, error) {
	denied := roleTransportRecoveryDenied()
	if len(request.ReconciliationReceipt) != 0 {
		return nil, denied
	}
	now := time.Now().Unix()
	b := a.CompletedResponse
	delivered := a.DeliveredRejection != nil
	authSchema, requestSchema, leaseKind := "team-role-completed-response-authorization/v1", dto.TeamRoleCompletedResponseRecoverySchema, roleCompletedResponseLeaseKind
	predecessorEvent := a.SourceEventSequence
	if delivered {
		authSchema, requestSchema, leaseKind = "team-role-delivered-rejection-authorization/v1", dto.TeamRoleDeliveredRejectionRecoverySchema, roleDeliveredRejectionLeaseKind
		if !validRoleDeliveredRejectionBinding(*a.DeliveredRejection) || request.DeliveredRejection == nil || *request.DeliveredRejection != *a.DeliveredRejection || a.DeliveredRejection.PredecessorEventSequence != a.SourceEventSequence+2 {
			return nil, denied
		}
		predecessorEvent = a.DeliveredRejection.PredecessorEventSequence
	} else if request.DeliveredRejection != nil {
		return nil, denied
	}
	resumeGrantID := a.PredecessorGrantID
	if p := a.PreparedPredecessor; p != nil {
		if !delivered || !validTeamIdentifier(p.GrantID) || p.GrantID == a.PredecessorGrantID || !teamSHA256Digest(p.PermitDigest) || p.PermitDigest == a.PermitDigest || p.Deadline <= 0 || p.Deadline > now || p.EventSequence <= predecessorEvent {
			return nil, denied
		}
		resumeGrantID = p.GrantID
	}
	if a.Schema != authSchema || !validTeamIdentifier(a.RecoveryID) || !teamSHA256Digest(a.PermitDigest) || !teamSHA256Digest(a.PredecessorPermitDigest) || a.PermitDigest == a.PredecessorPermitDigest ||
		a.IssuedAt <= 0 || a.IssuedAt > now || a.Deadline <= now || a.Deadline-a.IssuedAt > 600 || a.PredecessorDeadline <= 0 || a.PredecessorDeadline > now || a.SourceEventSequence <= 0 ||
		!validRoleCompletedResponseBinding(b) || !validTeamIdentifier(a.CompletedClaimID) || !teamSHA256Digest(a.CompletedWireDigest) || !teamSHA256Digest(a.ClosureEvidenceDigest) ||
		!validTeamIdentifier(a.ClientAttemptID) || !roleTransportTurnID.MatchString(a.NativeThreadID) || !validTeamIdentifier(a.PredecessorGrantID) || !delivered && b.SourceGrantID != a.PredecessorGrantID || delivered && b.SourceGrantID == a.PredecessorGrantID ||
		request.Schema != requestSchema || request.Phase != "prepare" && request.Phase != "activate" || request.RecoveryKey != a.RecoveryID || request.CompletedResponse != b ||
		request.ClientAttemptID != a.ClientAttemptID || request.NativeThreadID != a.NativeThreadID || request.RunVersion != a.RunVersion || request.WorkerEpoch != a.WorkerEpoch || request.TaskRevision != a.TaskRevision || request.ResumeGrantID != resumeGrantID ||
		ValidateTeamDispatchGrantToken(token) != nil || ValidateTeamDispatchGrantToken(request.ResumeGrantToken) != nil || token == request.ResumeGrantToken {
		return nil, denied
	}
	if !delivered && (request.ResumeTurnID != "" || request.ResumeProposalDigest != "" || request.ResumeInputDigest != "" || request.ResumeRequestKey != "" || request.NewClientCanonicalDigest != "") ||
		delivered && (request.DeliveryTurnID != "" || request.DeliveryProposalDigest != "" || request.DeliveryInputDigest != "") ||
		request.Phase == "prepare" && (request.ActivationNonce != "" || request.DeliveryTurnID != "" || request.DeliveryProposalDigest != "" || request.DeliveryInputDigest != "" || request.ResumeTurnID != "" || request.ResumeProposalDigest != "" || request.ResumeInputDigest != "" || request.ResumeRequestKey != "" || request.NewClientCanonicalDigest != "") ||
		request.Phase == "activate" && (!validTeamIdentifier(request.ActivationNonce) || !delivered && (!roleTransportTurnID.MatchString(request.DeliveryTurnID) || !teamSHA256Digest(request.DeliveryProposalDigest) || !teamSHA256Digest(request.DeliveryInputDigest)) || delivered && (!roleTransportTurnID.MatchString(request.ResumeTurnID) || request.ResumeTurnID == a.DeliveredRejection.DeliveryTurnID || !teamSHA256Digest(request.ResumeProposalDigest) || !teamSHA256Digest(request.ResumeInputDigest) || !teamSHA256Digest(request.NewClientCanonicalDigest) || !validTeamIdentifier(request.ResumeRequestKey) || request.ResumeRequestKey == b.RequestKey)) {
		return nil, denied
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, a.RunID, a.TaskID)
	if err != nil {
		return nil, err
	}
	var result *dto.TeamExecutionGrant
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
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", a.TaskID, run.ID).First(&task).Error != nil ||
			run.State != "running" || run.ClientInstanceID != a.ClientInstanceID || run.Version != a.RunVersion || run.WorkerEpoch != a.WorkerEpoch ||
			task.State != "running" || task.Version != a.TaskRevision || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch || task.RoleKey == model.TeamRoleArt || task.Purpose == "goal_patrol" || len(prepared.Bundle.VisualDesignRefs) != 0 {
			return denied
		}
		if err = prepared.ValidateLocked(tx, *run, task); err != nil {
			return err
		}
		var root model.TeamRoleTransportRecovery
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ? AND owner_key = ?", a.RecoveryID, run.ID, task.ID, run.OwnerKey).First(&root).Error != nil ||
			root.ClientInstanceID != a.ClientInstanceID || root.ClientAttemptID != a.ClientAttemptID || root.NativeThreadID != a.NativeThreadID || root.BundleDigest != prepared.Bundle.Digest || root.RunVersion != run.Version || root.WorkerEpoch != run.WorkerEpoch || root.TaskRevision != task.Version {
			return denied
		}
		laterCompleted := !delivered && b.StepID != root.FirstModelStepID
		if !laterCompleted && (root.FirstModelStepID != b.StepID || root.FirstWireDigest != a.CompletedWireDigest || root.NewRequestKey != b.RequestKey) {
			return denied
		}
		expectedRunSteps, expectedTaskSteps := root.RunStartedModelSteps+1, root.TaskStartedModelSteps+1
		previousView := root
		if err = resolveRoleTransportRecoveryLeaseTx(tx, &previousView, a.PredecessorGrantID, false); err != nil {
			return err
		}
		var previous model.TeamGrant
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ? AND transport_recovery_id = ?", a.PredecessorGrantID, run.ID, task.ID, root.ID).First(&previous).Error != nil ||
			previous.State != "active" || previousView.State != "active" || previousView.ActivatedAt <= 0 || !delivered && !laterCompleted && previousView.CompletedResponseJSON != "" || previous.FlowCheckID != "" || previous.ReportCorrectionID != "" || previous.VisualBindingDigest != "" ||
			previous.RunVersion != run.Version || previous.WorkerEpoch != run.WorkerEpoch || previousView.PermitDigest != a.PredecessorPermitDigest || previousView.Deadline != a.PredecessorDeadline || previous.ExpiresAt != a.PredecessorDeadline ||
			a.PreparedPredecessor == nil && subtle.ConstantTimeCompare([]byte(previous.TokenHash), []byte(TeamBytesDigest([]byte(request.ResumeGrantToken)))) != 1 {
			return denied
		}
		if _, err = readTeamRoleTransportRecoveryTx(tx, previous, *run, task, false); err != nil {
			return err
		}
		if laterCompleted {
			prior, e := validateRoleCompletedCorrectionSourceTx(tx, root, b, a.SourceEventSequence)
			if e != nil {
				return e
			}
			expectedRunSteps, expectedTaskSteps = prior.RunStartedModelSteps+1, prior.TaskStartedModelSteps+1
		}
		if delivered {
			var priorBinding dto.TeamRoleCompletedResponseBinding
			var activated model.TeamRunEvent
			var payload struct {
				GrantID                string `json:"grant_id"`
				TaskID                 string `json:"task_id"`
				CompletedStepID        string `json:"completed_step_id"`
				DeliveryTurnID         string `json:"delivery_turn_id"`
				DeliveryProposalDigest string `json:"delivery_proposal_digest"`
				DeliveryInputDigest    string `json:"delivery_input_digest"`
			}
			d := a.DeliveredRejection
			if previousView.DeliveredRejectionJSON != "" || common.Unmarshal([]byte(previousView.CompletedResponseJSON), &priorBinding) != nil || priorBinding != b || previousView.DeliveryTurnID != d.DeliveryTurnID || previousView.DeliveryProposalDigest != d.DeliveryProposalDigest || previousView.DeliveryInputDigest != d.DeliveryInputDigest ||
				tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, predecessorEvent, "role.completed_response_continuation_activated").First(&activated).Error != nil || common.Unmarshal([]byte(activated.Payload), &payload) != nil || payload.GrantID != previous.ID || payload.TaskID != task.ID || payload.CompletedStepID != b.StepID || payload.DeliveryTurnID != d.DeliveryTurnID || payload.DeliveryProposalDigest != d.DeliveryProposalDigest || payload.DeliveryInputDigest != d.DeliveryInputDigest {
				return denied
			}
		}
		var step model.TeamModelStep
		var claim model.TeamRoleRelayAttempt
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", b.StepID, run.ID, task.ID, b.SourceGrantID).First(&step).Error != nil ||
			step.State != "completed" || step.ReservedQuota != 0 || step.ActualQuota < 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed || step.IdempotencyKey != b.RequestKey || step.RequestDigest != b.RequestDigest || step.ResponseDigest != b.ResponseDigest ||
			tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", step.ID, run.ID).First(&claim).Error != nil || claim.ClaimID != a.CompletedClaimID || claim.WireDigest != a.CompletedWireDigest || claim.WireProtocol != "responses" {
			return denied
		}
		for _, pair := range []struct {
			raw    model.TeamDocument
			digest string
		}{{step.RequestJSON, b.RequestDigest}, {step.ResponseJSON, b.ResponseDigest}} {
			d, e := TeamJSONDigest([]byte(pair.raw))
			if e != nil || d != pair.digest {
				return denied
			}
		}
		var finished model.TeamRunEvent
		var finish struct {
			StepID       string `json:"step_id"`
			TaskID       string `json:"task_id"`
			Outcome      string `json:"outcome"`
			ChargedQuota int64  `json:"charged_quota"`
		}
		if tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, a.SourceEventSequence, "model_step.finished").First(&finished).Error != nil || common.Unmarshal([]byte(finished.Payload), &finish) != nil || finish.StepID != step.ID || finish.TaskID != task.ID || finish.Outcome != "completed" || finish.ChargedQuota != step.ActualQuota {
			return denied
		}
		if p := a.PreparedPredecessor; p != nil {
			view := root
			if err = resolveRoleTransportRecoveryLeaseTx(tx, &view, p.GrantID, false); err != nil {
				return err
			}
			var grant model.TeamGrant
			var saved model.TeamRunEvent
			var event struct {
				GrantID                  string `json:"grant_id"`
				RecoveryID               string `json:"recovery_id"`
				TaskID                   string `json:"task_id"`
				PredecessorEventSequence int64  `json:"predecessor_event_sequence"`
			}
			var completed dto.TeamRoleCompletedResponseBinding
			var rejection dto.TeamRoleDeliveredRejectionBinding
			if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ? AND transport_recovery_id = ?", p.GrantID, run.ID, task.ID, root.ID).First(&grant).Error != nil ||
				grant.State != "prepared" || grant.DispatchID != previous.DispatchID || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch || grant.ExpiresAt != p.Deadline ||
				grant.FlowCheckID != "" || grant.ReportCorrectionID != "" || grant.VisualBindingDigest != "" ||
				subtle.ConstantTimeCompare([]byte(grant.TokenHash), []byte(TeamBytesDigest([]byte(request.ResumeGrantToken)))) != 1 ||
				view.State != "prepared" || view.ActivatedAt != 0 || view.PermitDigest != p.PermitDigest || view.Deadline != p.Deadline || view.NewClientCanonicalDigest != "" || view.ResumeTurnID != "" || view.ResumeProposalDigest != "" || view.ResumeInputDigest != "" || view.ResumeRequestKey != "" ||
				common.Unmarshal([]byte(view.CompletedResponseJSON), &completed) != nil || completed != b || common.Unmarshal([]byte(view.DeliveredRejectionJSON), &rejection) != nil || rejection != *a.DeliveredRejection ||
				p.EventSequence != view.LeasePreviousEvent+1 || tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, p.EventSequence, "role.delivered_rejection_continuation_prepared").First(&saved).Error != nil ||
				common.Unmarshal([]byte(saved.Payload), &event) != nil || event.GrantID != grant.ID || event.RecoveryID != root.ID || event.TaskID != task.ID || event.PredecessorEventSequence != view.LeasePreviousEvent {
				return denied
			}
			previous, previousView, predecessorEvent = grant, view, p.EventSequence
		}
		identity := a
		identity.Deadline = 0 // A current device clipping bound is not a new intent.
		rawIntent, err := common.Marshal([]any{identity, previous.TokenHash, TeamBytesDigest([]byte(token))})
		if err != nil {
			return err
		}
		intentDigest := TeamBytesDigest(rawIntent)
		var lease model.TeamRoleTransportRecoveryLease
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("previous_grant_id = ?", previous.ID).First(&lease).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if request.Phase != "prepare" || run.EventSequence != predecessorEvent || run.ReservedQuota != 0 || run.StartedModelSteps != expectedRunSteps || task.StartedModelSteps != expectedTaskSteps {
				return denied
			}
			if err = requireRoleTransportRecoveryQuiescent(tx, run.ID); err != nil {
				return err
			}
			for _, q := range []*gorm.DB{tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id = ?", run.ID, task.ID), tx.Model(&model.TeamGrant{}).Where("token_hash = ?", TeamBytesDigest([]byte(token))), tx.Model(&model.TeamToolOperation{}).Where("grant_id = ?", previous.ID), tx.Model(&model.TeamModelStep{}).Where("grant_id = ? AND id <> ?", previous.ID, step.ID)} {
				exists, e := teamBudgetCurrentExists(q)
				if e != nil {
					return e
				}
				if exists {
					return denied
				}
			}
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
			bound, e := common.Marshal(b)
			if e != nil {
				return e
			}
			if delivered {
				bound, e = common.Marshal(roleDeliveredRejectionLeaseBinding{Schema: dto.TeamRoleDeliveredRejectionRecoverySchema, CompletedResponse: b, DeliveredRejection: *a.DeliveredRejection})
				if e != nil {
					return e
				}
			}
			lease = model.TeamRoleTransportRecoveryLease{ID: common.GetUUID(), RecoveryID: root.ID, PreviousGrantID: previous.ID, PreviousDeadline: previousView.Deadline, PredecessorEventSequence: predecessorEvent, GrantID: common.GetUUID(), PermitDigest: a.PermitDigest, RequestDigest: intentDigest, QuoteID: quote.ID, ActivationNonce: common.GetUUID(), State: "prepared", Deadline: min(a.Deadline, quote.ExpiresAt), CreatedAt: now, ContinuationKind: leaseKind, CompletedResponseJSON: model.TeamDocument(bound), ClosureEvidenceDigest: a.ClosureEvidenceDigest, RunStartedModelSteps: run.StartedModelSteps, TaskStartedModelSteps: task.StartedModelSteps}
			grant := model.TeamGrant{ID: lease.GrantID, RunID: run.ID, TaskID: task.ID, DispatchID: previous.DispatchID, TransportRecoveryID: root.ID, TokenHash: TeamBytesDigest([]byte(token)), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "prepared", ExpiresAt: lease.Deadline, CreatedAt: now}
			for _, v := range []any{&quote, &lease, &grant} {
				if err = tx.Create(v).Error; err != nil {
					return err
				}
			}
			kind := "role.completed_response_continuation_prepared"
			payload := map[string]any{"recovery_id": root.ID, "task_id": task.ID, "grant_id": grant.ID, "previous_grant_id": previous.ID, "source_event_sequence": a.SourceEventSequence, "completed_response": b, "closure_evidence_digest": a.ClosureEvidenceDigest, "deadline": lease.Deadline}
			if delivered {
				kind = "role.delivered_rejection_continuation_prepared"
				payload["predecessor_event_sequence"], payload["delivered_rejection"] = predecessorEvent, a.DeliveredRejection
			}
			if err = persistTeamRunEventTx(tx, run, kind, payload); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if lease.ContinuationKind != leaseKind || lease.RecoveryID != root.ID || lease.RequestDigest != intentDigest || lease.PermitDigest != a.PermitDigest || lease.Deadline > a.Deadline || lease.Deadline <= time.Now().Unix() {
			return denied
		}
		// Re-entry is idempotent only before this delivery has led to further
		// business execution. Never return a delivery authorization over a new
		// pending model request or a submitted role result.
		if run.StartedModelSteps != lease.RunStartedModelSteps || task.StartedModelSteps != lease.TaskStartedModelSteps || run.ReservedQuota != 0 {
			return denied
		}
		if err = requireRoleTransportRecoveryQuiescent(tx, run.ID); err != nil {
			return err
		}
		if submitted, e := teamBudgetCurrentExists(tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id = ?", run.ID, task.ID)); e != nil {
			return e
		} else if submitted {
			return denied
		}
		view := root
		if err = resolveRoleTransportRecoveryLeaseTx(tx, &view, lease.GrantID, true); err != nil {
			return err
		}
		var grant model.TeamGrant
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND transport_recovery_id = ?", lease.GrantID, root.ID).First(&grant).Error != nil || grant.TokenHash != TeamBytesDigest([]byte(token)) || grant.State != lease.State || grant.ExpiresAt != lease.Deadline {
			return denied
		}
		if request.Phase == "activate" {
			if request.ActivationNonce != lease.ActivationNonce || lease.State != "prepared" && lease.State != "active" {
				return denied
			}
			if lease.State == "active" {
				if !delivered && (lease.DeliveryTurnID != request.DeliveryTurnID || lease.DeliveryProposalDigest != request.DeliveryProposalDigest || lease.DeliveryInputDigest != request.DeliveryInputDigest) || delivered && (view.ResumeTurnID != request.ResumeTurnID || view.ResumeProposalDigest != request.ResumeProposalDigest || view.ResumeInputDigest != request.ResumeInputDigest || view.ResumeRequestKey != request.ResumeRequestKey || view.NewClientCanonicalDigest != request.NewClientCanonicalDigest) {
					return denied
				}
			} else {
				if run.EventSequence != predecessorEvent+1 || run.ReservedQuota != 0 || run.StartedModelSteps != lease.RunStartedModelSteps || task.StartedModelSteps != lease.TaskStartedModelSteps {
					return denied
				}
				if err = requireRoleTransportRecoveryQuiescent(tx, run.ID); err != nil {
					return err
				}
				values := map[string]any{"state": "active", "activated_at": time.Now().Unix(), "delivery_turn_id": request.DeliveryTurnID, "delivery_proposal_digest": request.DeliveryProposalDigest, "delivery_input_digest": request.DeliveryInputDigest}
				if delivered {
					if used, e := teamBudgetCurrentExists(tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", run.ID, request.ResumeRequestKey)); e != nil {
						return e
					} else if used || request.ResumeRequestKey == root.OriginalRequestKey {
						return denied
					}
					bound, e := common.Marshal(roleDeliveredRejectionLeaseBinding{Schema: dto.TeamRoleDeliveredRejectionRecoverySchema, CompletedResponse: b, DeliveredRejection: *a.DeliveredRejection, ResumeTurnID: request.ResumeTurnID, ResumeProposalDigest: request.ResumeProposalDigest, ResumeInputDigest: request.ResumeInputDigest, ResumeRequestKey: request.ResumeRequestKey})
					if e != nil {
						return e
					}
					values = map[string]any{"state": "active", "activated_at": time.Now().Unix(), "completed_response_json": model.TeamDocument(bound), "new_client_canonical_digest": request.NewClientCanonicalDigest}
				}
				changed := tx.Model(&model.TeamRoleTransportRecoveryLease{}).Where("id = ? AND state = ?", lease.ID, "prepared").Updates(values)
				if changed.Error != nil {
					return changed.Error
				}
				if changed.RowsAffected != 1 {
					return denied
				}
				grant.State = "active"
				if err = tx.Save(&grant).Error; err != nil {
					return err
				}
				kind := "role.completed_response_continuation_activated"
				payload := map[string]any{"recovery_id": root.ID, "grant_id": grant.ID, "task_id": task.ID, "completed_step_id": step.ID, "delivery_turn_id": request.DeliveryTurnID, "delivery_proposal_digest": request.DeliveryProposalDigest, "delivery_input_digest": request.DeliveryInputDigest, "deadline": lease.Deadline}
				if delivered {
					kind = "role.delivered_rejection_continuation_activated"
					payload = map[string]any{"recovery_id": root.ID, "grant_id": grant.ID, "task_id": task.ID, "completed_step_id": step.ID, "delivered_rejection": a.DeliveredRejection, "resume_turn_id": request.ResumeTurnID, "resume_proposal_digest": request.ResumeProposalDigest, "resume_input_digest": request.ResumeInputDigest, "resume_request_key": request.ResumeRequestKey, "new_client_canonical_digest": request.NewClientCanonicalDigest, "deadline": lease.Deadline}
				}
				if err = persistTeamRunEventTx(tx, run, kind, payload); err != nil {
					return err
				}
				view = root
				if err = resolveRoleTransportRecoveryLeaseTx(tx, &view, lease.GrantID, true); err != nil {
					return err
				}
			}
		}
		result = roleTransportRecoveryGrant(*run, task, prepared.Bundle, grant, view, token)
		return nil
	})
	return result, err
}
