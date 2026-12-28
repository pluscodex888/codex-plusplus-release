package service

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Trusted, bounded delivery authorization. It is never accepted by a public
// controller, and grants no authority to send a model request or execute tools.
type TeamRoleOrdinaryCompletedResponseAuthorization struct {
	Schema                string                               `json:"schema"`
	RecoveryID            string                               `json:"recovery_id"`
	RunID                 string                               `json:"run_id"`
	TaskID                string                               `json:"task_id"`
	ClientInstanceID      string                               `json:"client_instance_id"`
	ClientAttemptID       string                               `json:"client_attempt_id"`
	NativeThreadID        string                               `json:"native_thread_id"`
	RunVersion            int64                                `json:"run_version"`
	WorkerEpoch           int64                                `json:"worker_epoch"`
	TaskRevision          int64                                `json:"task_revision"`
	IssuedAt              int64                                `json:"issued_at"`
	Deadline              int64                                `json:"deadline"`
	CompletedResponse     dto.TeamRoleCompletedResponseBinding `json:"completed_response"`
	ReconciliationReceipt json.RawMessage                      `json:"reconciliation_receipt"`
}

type teamRoleOrdinaryDeliveryEvent struct {
	Authorization         TeamRoleOrdinaryCompletedResponseAuthorization `json:"authorization"`
	Authority             dto.TeamRoleTransportRecoveryAuthority         `json:"authority"`
	GrantID               string                                         `json:"grant_id"`
	TokenHash             string                                         `json:"token_hash"`
	IntentDigest          string                                         `json:"intent_digest"`
	PreparedSequence      int64                                          `json:"prepared_sequence"`
	RunStartedModelSteps  int                                            `json:"run_started_model_steps"`
	TaskStartedModelSteps int                                            `json:"task_started_model_steps"`
	SettledQuota          int64                                          `json:"settled_quota"`
}

func roleOrdinaryReceipt(raw []byte) (TeamRoleHistoricalCompletionResult, error) {
	var r TeamRoleHistoricalCompletionResult
	if len(raw) == 0 || len(raw) > 8192 || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &r) != nil ||
		r.Schema != "team-role-historical-completion-reconciliation/v1" || r.State != "completed" || r.RunState != "paused" || r.AlreadyReconciled ||
		r.FinishedSequence <= 0 || r.ReceiptSequence != r.FinishedSequence+1 || r.ActualQuota < 0 || !teamSHA256Digest(r.EvidenceDigest) {
		return r, roleTransportRecoveryDenied()
	}
	return r, nil
}

func validateOrdinaryCompletedAuthorization(a TeamRoleOrdinaryCompletedResponseAuthorization) (TeamRoleHistoricalCompletionResult, error) {
	r, err := roleOrdinaryReceipt(a.ReconciliationReceipt)
	b := a.CompletedResponse
	now := time.Now().Unix()
	key, e := common.Marshal([]any{dto.TeamRoleOrdinaryCompletedResponseRecoverySchema, a.ClientAttemptID, b.StepID, r.EvidenceDigest, r.ReceiptSequence})
	if err != nil || e != nil || a.Schema != dto.TeamRoleOrdinaryCompletedResponseRecoverySchema || a.RecoveryID != TeamBytesDigest(key) ||
		!validTeamIdentifier(a.ClientAttemptID) || !roleTransportTurnID.MatchString(a.NativeThreadID) || !validRoleCompletedResponseBinding(b) ||
		a.IssuedAt <= 0 || a.IssuedAt > now || a.Deadline <= now || a.Deadline <= a.IssuedAt || a.Deadline-a.IssuedAt > 600 ||
		a.RunID != r.RunID || a.TaskID != r.TaskID || a.RunVersion != r.RunVersion || a.WorkerEpoch != r.WorkerEpoch || a.TaskRevision <= 0 ||
		b.StepID != r.StepID || b.SourceGrantID != r.GrantID || b.RequestKey != r.RequestKey || b.RequestDigest != r.RequestDigest || b.ResponseDigest != r.ResponseDigest || b.EvidenceDigest != r.EvidenceDigest {
		return r, roleTransportRecoveryDenied()
	}
	return r, nil
}

// Verify the server's own receipt and original claim, not client assertions.
func ordinaryCompletedSourceTx(tx *gorm.DB, owner TeamOwner, a TeamRoleOrdinaryCompletedResponseAuthorization, receipt TeamRoleHistoricalCompletionResult) (*model.TeamRun, model.TeamTask, model.TeamGrant, *TeamRoleBundle, error) {
	bad := roleTransportRecoveryDenied()
	run, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), a.RunID)
	var task model.TeamTask
	var source model.TeamGrant
	var bundle *TeamRoleBundle
	if err != nil {
		return nil, task, source, bundle, err
	}
	var saved model.TeamRunEvent
	var event struct {
		Result TeamRoleHistoricalCompletionResult `json:"result"`
		Proof  model.TeamDocument                 `json:"proof"`
	}
	var proof TeamRoleHistoricalCompletionProof
	var step model.TeamModelStep
	var claim model.TeamRoleRelayAttempt
	var frozen model.TeamRoleBundleRecord
	if tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, receipt.ReceiptSequence, "role.completed_response_reconciled").First(&saved).Error != nil || common.DecodeJsonStrict([]byte(saved.Payload), &event) != nil || event.Result != receipt || TeamBytesDigest([]byte(event.Proof)) != receipt.EvidenceDigest || common.DecodeJsonStrict([]byte(event.Proof), &proof) != nil ||
		tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", a.TaskID, run.ID).First(&task).Error != nil ||
		run.ClientInstanceID != a.ClientInstanceID || run.Version != a.RunVersion || run.WorkerEpoch != a.WorkerEpoch || task.State != "running" || task.Version != a.TaskRevision || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch || task.RoleKey == model.TeamRoleArt || task.Purpose == "goal_patrol" ||
		tx.Where("id = ? AND run_id = ? AND task_id = ?", receipt.GrantID, run.ID, task.ID).First(&source).Error != nil || source.State != "active" || source.RunVersion != run.Version || source.WorkerEpoch != run.WorkerEpoch || source.FlowCheckID != "" || source.TransportRecoveryID != "" || source.ReportCorrectionID != "" || source.VisualBindingDigest != "" ||
		tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", receipt.StepID, run.ID, task.ID, source.ID).First(&step).Error != nil || step.State != "completed" || step.ReservedQuota != 0 || step.ActualQuota != receipt.ActualQuota || step.BillingConfirmed == nil || !*step.BillingConfirmed || step.IdempotencyKey != receipt.RequestKey || step.RequestDigest != receipt.RequestDigest || step.ResponseDigest != receipt.ResponseDigest ||
		tx.Where("id = ? AND run_id = ?", step.ID, run.ID).First(&claim).Error != nil || claim.ClaimID != proof.ClaimID || claim.WireDigest != proof.WireDigest || claim.WireProtocol != "responses" ||
		tx.Where("run_id = ? AND task_id = ?", run.ID, task.ID).First(&frozen).Error != nil || frozen.Digest != proof.BundleDigest ||
		run.ReservedQuota != 0 || run.StartedModelSteps != proof.RunStartedModelSteps || task.StartedModelSteps != proof.TaskStartedModelSteps || run.SettledQuota != proof.SettledQuota+receipt.ActualQuota {
		return nil, task, source, bundle, bad
	}
	for _, pair := range []struct {
		raw    model.TeamDocument
		digest string
	}{{step.RequestJSON, receipt.RequestDigest}, {step.ResponseJSON, receipt.ResponseDigest}} {
		if d, e := TeamJSONDigest([]byte(pair.raw)); e != nil || d != pair.digest {
			return nil, task, source, bundle, bad
		}
	}
	bundle, err = decodeTeamRoleBundle(frozen)
	if err != nil || len(bundle.VisualDesignRefs) != 0 {
		return nil, task, source, bundle, bad
	}
	if err = requireRoleTransportRecoveryQuiescent(tx, run.ID); err != nil {
		return nil, task, source, bundle, err
	}
	return run, task, source, bundle, nil
}

// Resume only the paused reconciliation checkpoint under a fresh delivery
// permit. It preserves the original graph, counters, grants and budget.
func (s TeamRunService) ResumeVerifiedRoleCompletedDelivery(ctx context.Context, owner TeamOwner, a TeamRoleOrdinaryCompletedResponseAuthorization) error {
	receipt, err := validateOrdinaryCompletedAuthorization(a)
	if err != nil {
		return err
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, _, _, _, err := ordinaryCompletedSourceTx(tx, owner, a, receipt)
		if err != nil {
			return err
		}
		if run.State == "running" {
			var saved model.TeamRunEvent
			var event struct {
				RecoveryID      string `json:"recovery_id"`
				ReceiptSequence int64  `json:"receipt_sequence"`
				EvidenceDigest  string `json:"evidence_digest"`
			}
			if tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, receipt.ReceiptSequence+1, "role.completed_response_delivery_resumed").First(&saved).Error != nil || common.DecodeJsonStrict([]byte(saved.Payload), &event) != nil || event.RecoveryID != a.RecoveryID || event.ReceiptSequence != receipt.ReceiptSequence || event.EvidenceDigest != receipt.EvidenceDigest {
				return roleTransportRecoveryDenied()
			}
			return nil
		}
		if run.State != "paused" || run.EventSequence != receipt.ReceiptSequence {
			return roleTransportRecoveryDenied()
		}
		run.State = "running"
		run.UpdatedAt = time.Now().Unix()
		if err = tx.Model(&model.TeamRun{}).Where("id = ?", run.ID).Updates(map[string]any{"state": run.State, "updated_at": run.UpdatedAt}).Error; err != nil {
			return err
		}
		return persistTeamRunEventTx(tx, run, "role.completed_response_delivery_resumed", map[string]any{"recovery_id": a.RecoveryID, "receipt_sequence": receipt.ReceiptSequence, "evidence_digest": receipt.EvidenceDigest})
	})
}

// Uses the existing event journal for a single idempotent delivery handshake.
// The new grant deliberately remains delivery_only, which ordinary model/tool
// admission rejects. It cannot renew the old expired execution grant.
func (s TeamRunService) ContinueVerifiedOrdinaryRoleCompletedResponse(ctx context.Context, owner TeamOwner, a TeamRoleOrdinaryCompletedResponseAuthorization, request dto.TeamRoleCompletedResponseRequest, token string) (*dto.TeamExecutionGrant, error) {
	bad := roleTransportRecoveryDenied()
	receipt, err := validateOrdinaryCompletedAuthorization(a)
	rr, re := roleOrdinaryReceipt(request.ReconciliationReceipt)
	if err != nil || re != nil || rr != receipt || request.Schema != a.Schema || request.RecoveryKey != a.RecoveryID || request.CompletedResponse != a.CompletedResponse || request.ClientAttemptID != a.ClientAttemptID || request.NativeThreadID != a.NativeThreadID || request.RunVersion != a.RunVersion || request.WorkerEpoch != a.WorkerEpoch || request.TaskRevision != a.TaskRevision || request.ResumeGrantID != receipt.GrantID || request.Phase != "prepare" && request.Phase != "activate" ||
		request.DeliveredRejection != nil || request.ResumeTurnID != "" || request.ResumeProposalDigest != "" || request.ResumeInputDigest != "" || request.ResumeRequestKey != "" || request.NewClientCanonicalDigest != "" || ValidateTeamDispatchGrantToken(token) != nil || ValidateTeamDispatchGrantToken(request.ResumeGrantToken) != nil || token == request.ResumeGrantToken ||
		request.Phase == "prepare" && (request.ActivationNonce != "" || request.DeliveryTurnID != "" || request.DeliveryProposalDigest != "" || request.DeliveryInputDigest != "") || request.Phase == "activate" && (!validTeamIdentifier(request.ActivationNonce) || !roleTransportTurnID.MatchString(request.DeliveryTurnID) || !teamSHA256Digest(request.DeliveryProposalDigest) || !teamSHA256Digest(request.DeliveryInputDigest)) {
		return nil, bad
	}
	var result *dto.TeamExecutionGrant
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, task, source, bundle, err := ordinaryCompletedSourceTx(tx, owner, a, receipt)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if run.State != "running" || a.Deadline <= time.Now().Unix() || subtle.ConstantTimeCompare([]byte(source.TokenHash), []byte(TeamBytesDigest([]byte(request.ResumeGrantToken)))) != 1 {
			return bad
		}
		var prior []model.TeamRunEvent
		if err = tx.Where("run_id = ? AND sequence > ? AND kind IN ?", run.ID, receipt.ReceiptSequence, []string{"role.ordinary_completed_response_prepared", "role.ordinary_completed_response_activated"}).Order("sequence ASC").Find(&prior).Error; err != nil {
			return err
		}
		identity := a
		identity.Deadline = 0
		intentRaw, err := common.Marshal([]any{identity, source.TokenHash, TeamBytesDigest([]byte(token))})
		if err != nil {
			return err
		}
		intentDigest := TeamBytesDigest(intentRaw)
		var event teamRoleOrdinaryDeliveryEvent
		if len(prior) == 0 {
			if request.Phase != "prepare" || run.EventSequence != receipt.ReceiptSequence+1 {
				return bad
			}
			if used, e := teamBudgetCurrentExists(tx.Model(&model.TeamGrant{}).Where("token_hash = ?", TeamBytesDigest([]byte(token)))); e != nil {
				return e
			} else if used {
				return bad
			}
			event = teamRoleOrdinaryDeliveryEvent{Authorization: a, GrantID: common.GetUUID(), TokenHash: TeamBytesDigest([]byte(token)), IntentDigest: intentDigest, PreparedSequence: run.EventSequence + 1, RunStartedModelSteps: run.StartedModelSteps, TaskStartedModelSteps: task.StartedModelSteps, SettledQuota: run.SettledQuota, Authority: dto.TeamRoleTransportRecoveryAuthority{Schema: a.Schema, ID: a.RecoveryID, RecoveryKey: a.RecoveryID, State: "prepared", OriginalStepID: receipt.StepID, OriginalGrantID: source.ID, OriginalRequestKey: receipt.RequestKey, NewRequestKey: receipt.RequestKey, ReceiptSequence: receipt.ReceiptSequence, EvidenceDigest: receipt.EvidenceDigest, ClientAttemptID: a.ClientAttemptID, NativeThreadID: a.NativeThreadID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, ActivationNonce: common.GetUUID(), Deadline: a.Deadline, CompletedResponse: &a.CompletedResponse, ReconciliationReceipt: a.ReconciliationReceipt}}
			grant := model.TeamGrant{ID: event.GrantID, RunID: run.ID, TaskID: task.ID, DispatchID: source.DispatchID, TokenHash: event.TokenHash, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "delivery_only", ExpiresAt: a.Deadline, CreatedAt: time.Now().Unix()}
			if err = tx.Create(&grant).Error; err != nil {
				return err
			}
			if err = persistTeamRunEventTx(tx, run, "role.ordinary_completed_response_prepared", event); err != nil {
				return err
			}
		} else {
			if len(prior) > 2 || prior[0].Kind != "role.ordinary_completed_response_prepared" || common.DecodeJsonStrict([]byte(prior[len(prior)-1].Payload), &event) != nil || event.IntentDigest != intentDigest || event.PreparedSequence != prior[0].Sequence || prior[0].Sequence != receipt.ReceiptSequence+2 || run.EventSequence != prior[len(prior)-1].Sequence || event.Authority.Deadline > a.Deadline || event.Authority.Deadline <= time.Now().Unix() || len(prior) == 2 && prior[1].Kind != "role.ordinary_completed_response_activated" {
				return bad
			}
		}
		var grant model.TeamGrant
		if tx.Where("id = ? AND run_id = ? AND task_id = ?", event.GrantID, run.ID, task.ID).First(&grant).Error != nil || grant.State != "delivery_only" || grant.TokenHash != TeamBytesDigest([]byte(token)) || grant.ExpiresAt != event.Authority.Deadline || run.StartedModelSteps != event.RunStartedModelSteps || task.StartedModelSteps != event.TaskStartedModelSteps || run.SettledQuota != event.SettledQuota {
			return bad
		}
		if request.Phase == "activate" {
			if request.ActivationNonce != event.Authority.ActivationNonce {
				return bad
			}
			if event.Authority.State == "active" {
				if event.Authority.DeliveryTurnID != request.DeliveryTurnID || event.Authority.DeliveryProposalDigest != request.DeliveryProposalDigest || event.Authority.DeliveryInputDigest != request.DeliveryInputDigest {
					return bad
				}
			} else {
				if event.Authority.State != "prepared" || run.EventSequence != event.PreparedSequence {
					return bad
				}
				event.Authority.State = "active"
				event.Authority.DeliveryTurnID, event.Authority.DeliveryProposalDigest, event.Authority.DeliveryInputDigest = request.DeliveryTurnID, request.DeliveryProposalDigest, request.DeliveryInputDigest
				if err = persistTeamRunEventTx(tx, run, "role.ordinary_completed_response_activated", event); err != nil {
					return err
				}
			}
		}
		result = &dto.TeamExecutionGrant{TransportRecovery: &event.Authority, GrantID: grant.ID, DispatchID: grant.DispatchID, Token: token, RunID: run.ID, TaskID: task.ID, RoleKey: task.RoleKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, WorkerEpoch: run.WorkerEpoch, RunVersion: run.Version, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, CapabilitiesDigest: run.CapabilitiesDigest, ExpiresAt: grant.ExpiresAt, BundleDigest: bundle.Digest, AllowedTools: bundle.AllowedTools, WritePaths: bundle.WritePaths, ServerNow: time.Now().Unix()}
		return nil
	})
	return result, err
}
