package service

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func reportSuccessorDenied() error {
	return teamProtocolError("team_report_correction_successor_denied", 409, "report successor requires the reconciled original correction and one unused current authority")
}

// ContinueReportCorrection never rewrites the old correction or its consumption.
// A signed prepare creates an inert lease; activation binds the actual native
// request, and Reserve consumes the single successor in the same transaction as
// the original task's cumulative budget. Neither phase sends a model request.
func (s TeamRunService) ContinueReportCorrection(ctx context.Context, owner TeamOwner, runID, taskID, clientID, token, bodyDigest string, q dto.TeamReportCorrectionSuccessorRequest, quote model.TeamRoleQuote) (*dto.TeamExecutionGrant, error) {
	deny := reportSuccessorDenied()
	if !reportSuccessorKindAllowed(q.Schema, q.CorrectionKind) || q.Phase != "prepare" && q.Phase != "activate" && q.Phase != "resume" && q.Phase != "retry_unsent" || !validTeamIdentifier(q.CorrectionID) || !validTeamIdentifier(q.OriginalStepID) || !validTeamIdentifier(q.OriginalGrantID) || !validTeamIdentifier(q.OriginalRequestKey) || !validTeamIdentifier(q.NewRequestKey) || q.NewRequestKey == q.OriginalRequestKey || !validTeamIdentifier(q.ClientAttemptID) || !roleTransportTurnID.MatchString(q.NativeThreadID) || !teamSHA256Digest(q.ReportDigest) || !teamSHA256Digest(q.EvidenceDigest) || q.ReceiptSequence <= 0 || ValidateTeamDispatchGrantToken(token) != nil || ValidateTeamDispatchGrantToken(q.OriginalGrantToken) != nil || token == q.OriginalGrantToken {
		return nil, deny
	}
	if q.Phase == "prepare" && (q.ActivationNonce != "" || q.NewClientCanonicalDigest != "") || q.Phase == "activate" && (!validTeamIdentifier(q.ActivationNonce) || !teamSHA256Digest(q.NewClientCanonicalDigest) || q.ResumeGrantID != "") || (q.ResumeGrantID == "") != (q.ResumeGrantToken == "") || q.ResumeGrantID != "" && (!validTeamIdentifier(q.ResumeGrantID) || ValidateTeamDispatchGrantToken(q.ResumeGrantToken) != nil || token == q.ResumeGrantToken) {
		return nil, deny
	}
	if q.Phase == "prepare" && len(q.NewClientRequest) != 0 {
		return nil, deny
	}
	if (q.Phase == "resume" || q.Phase == "retry_unsent") && (!validTeamIdentifier(q.ActivationNonce) || !teamSHA256Digest(q.NewClientCanonicalDigest) || q.ResumeGrantID == "") {
		return nil, deny
	}
	if q.Phase == "retry_unsent" {
		if !validTeamIdentifier(q.FailedStepID) || !validTeamIdentifier(q.PreviousRequestKey) || q.PreviousRequestKey == q.NewRequestKey || q.FailedStepID == q.OriginalStepID {
			return nil, deny
		}
	} else if q.FailedStepID != "" || q.PreviousRequestKey != "" {
		return nil, deny
	}
	if q.Phase == "activate" || q.Phase == "resume" || q.Phase == "retry_unsent" {
		if len(q.NewClientRequest) == 0 || len(q.NewClientRequest) > dto.TeamContextByteBudget || HasTeamRoleRelayMetadata(q.NewClientRequest) || common.ValidateJSONNoDuplicateObjectKeys(q.NewClientRequest) != nil {
			return nil, deny
		}
		digest, err := TeamJSONDigest(q.NewClientRequest)
		if err != nil || digest != q.NewClientCanonicalDigest {
			return nil, deny
		}
	}
	source, present := GetTeamCommandGatewaySource(ctx)
	current := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !present || owner.UserID <= 0 || owner.AnswerUserID == "" || source.Gateway.Version != dto.TeamCommandGatewayVersion || source.Gateway.FrameMethod != 82 || source.Gateway.UserID != owner.UserID || source.Gateway.AnswerUserID != owner.AnswerUserID || source.Gateway.BodySHA256 != bodyDigest || !teamVisualGatewayDeviceFresh(source.Device, source.Gateway.VerifiedAt, time.Now()) {
			return teamCommandGatewayRequired()
		}
		return nil
	}
	if err := current(); err != nil {
		return nil, err
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, taskID)
	if err != nil {
		return nil, err
	}
	var response *dto.TeamExecutionGrant
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := current(); err != nil {
			return err
		}
		run, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if err != nil {
			return err
		}
		var task model.TeamTask
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error != nil || run.ClientInstanceID != clientID || run.Version != q.RunVersion || run.WorkerEpoch != q.WorkerEpoch || task.Version != q.TaskRevision || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch || task.State != "running" || task.RoleKey == model.TeamRoleArt || task.Purpose == "goal_patrol" || len(prepared.Bundle.VisualDesignRefs) != 0 {
			return deny
		}
		if err = prepared.ValidateLocked(tx, *run, task); err != nil {
			return err
		}
		var binding model.TeamWorkspaceBinding
		if tx.Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error != nil || binding.ClientInstanceID != clientID || binding.SessionID != run.SessionID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch || binding.LatestReceiptID != run.InputSnapshotID {
			return deny
		}
		var correction model.TeamReportCorrection
		var old model.TeamModelStep
		var original, root model.TeamGrant
		var consumed model.TeamReportCorrectionConsumption
		if tx.Where("id = ? AND run_id = ? AND task_id = ? AND owner_key = ?", q.CorrectionID, runID, taskID, run.OwnerKey).First(&correction).Error != nil || correction.ReportDigest != q.ReportDigest || correction.BundleDigest != prepared.Bundle.Digest ||
			tx.Where("id = ? AND run_id = ? AND task_id = ?", q.OriginalStepID, runID, taskID).First(&old).Error != nil || old.GrantID != q.OriginalGrantID || old.IdempotencyKey != q.OriginalRequestKey || old.State != "failed" || old.ReservedQuota != 0 || old.ActualQuota != 0 || old.BillingConfirmed == nil || !*old.BillingConfirmed || old.ResponseDigest != "" || len(old.ResponseJSON) != 0 ||
			tx.Where("id = ? AND run_id = ? AND task_id = ?", old.GrantID, runID, taskID).First(&original).Error != nil || original.ReportCorrectionID != correction.ID || original.ReportCorrectionSuccessorID != "" || original.TransportRecoveryID != "" || original.FlowCheckID != "" || original.VisualBindingDigest != "" || original.State != "active" || original.RunVersion != run.Version || original.WorkerEpoch != run.WorkerEpoch || subtle.ConstantTimeCompare([]byte(original.TokenHash), []byte(TeamBytesDigest([]byte(q.OriginalGrantToken)))) != 1 ||
			tx.Where("id = ?", correction.OriginalGrantID).First(&root).Error != nil || root.RunID != runID || root.TaskID != taskID || root.State != "active" || root.RunVersion != run.Version || root.WorkerEpoch != run.WorkerEpoch ||
			tx.Where("id = ?", correction.ID).First(&consumed).Error != nil || consumed.ModelStepID != old.ID {
			return deny
		}
		if validateStoredReportCorrectionKind(correction) != nil ||
			q.CorrectionKind == teamReviewCorrectionKind && correction.Kind != teamReviewCorrectionKind ||
			q.CorrectionKind == "" && correction.Kind != "" && correction.Kind != "role_result" {
			return deny
		}
		if q.CorrectionKind == teamReviewCorrectionKind {
			var accepted int64
			if tx.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ? AND (review_task_id = ? OR submission_id = ?)", run.ID, task.ID, correction.SourceSubmissionID).Count(&accepted).Error != nil || accepted != 0 {
				return deny
			}
		}
		var event model.TeamRunEvent
		var receipt struct {
			Result TeamRoleNotForwardedReconciliation `json:"result"`
			Proof  model.TeamDocument                 `json:"proof"`
		}
		if tx.Where("run_id = ? AND sequence = ? AND kind = ?", runID, q.ReceiptSequence, "task.report_correction_transport_reconciled").First(&event).Error != nil || common.Unmarshal([]byte(event.Payload), &receipt) != nil || receipt.Result.Schema != reportSuccessorReceiptSchema(q.CorrectionKind) || receipt.Result.CorrectionKind != q.CorrectionKind || receipt.Result.ReportCorrectionID != correction.ID || receipt.Result.OriginalReportDigest != correction.ReportDigest || receipt.Result.OriginalReportModelStepID != correction.OriginalModelStepID || receipt.Result.RunID != runID || receipt.Result.TaskID != taskID || receipt.Result.StepID != old.ID || receipt.Result.GrantID != original.ID || receipt.Result.EvidenceDigest != q.EvidenceDigest || TeamBytesDigest([]byte(receipt.Proof)) != q.EvidenceDigest || receipt.Result.ReceiptSequence != q.ReceiptSequence || receipt.Result.State != "failed" || receipt.Result.ActualQuota != 0 {
			return deny
		}
		var claim model.TeamRoleRelayAttempt
		if tx.Where("id = ? AND run_id = ?", old.ID, runID).First(&claim).Error != nil || claim.ClaimID != receipt.Result.ClaimID || claim.WireDigest != receipt.Result.WireDigest || old.RequestDigest != receipt.Result.RequestDigest {
			return deny
		}
		var row model.TeamReportCorrectionSuccessor
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("correction_id = ?", correction.ID).First(&row).Error
		now := time.Now().Unix()
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if row.OwnerKey != run.OwnerKey || row.RunID != runID || row.TaskID != taskID || row.OriginalModelStepID != old.ID || row.OriginalGrantID != original.ID || row.OriginalRequestKey != old.IdempotencyKey || row.ReportDigest != q.ReportDigest || row.BundleDigest != prepared.Bundle.Digest || row.ReceiptSequence != q.ReceiptSequence || row.EvidenceDigest != q.EvidenceDigest || row.ClientInstanceID != clientID || row.ClientAttemptID != q.ClientAttemptID || row.NativeThreadID != q.NativeThreadID || q.Phase != "retry_unsent" && row.NewRequestKey != q.NewRequestKey || row.RunVersion != run.Version || row.WorkerEpoch != run.WorkerEpoch || row.TaskRevision != task.Version {
				return deny
			}
			var grant model.TeamGrant
			if tx.Where("id = ? AND report_correction_successor_id = ?", row.GrantID, row.ID).First(&grant).Error != nil || grant.ReportCorrectionID != correction.ID {
				return deny
			}
			if q.Phase == "retry_unsent" {
				if err = retryUnsentReportSuccessor(tx, ctx, owner, run, task, &row, &grant, correction, prepared.Bundle, q, token, bodyDigest, quote, source.Device.AuthorizationExpiresAtMS/1000); err != nil {
					return err
				}
				response = reportSuccessorGrant(*run, task, prepared.Bundle, grant, correction, row, token, []byte(event.Payload))
				return attachReportSuccessorRetryReceipt(tx, response, row)
			}
			if q.Phase == "resume" {
				if err = resumeUnreservedReportSuccessor(tx, run, task, &row, &grant, q, token, bodyDigest, quote, source.Device.AuthorizationExpiresAtMS/1000); err != nil {
					return err
				}
				response = reportSuccessorGrant(*run, task, prepared.Bundle, grant, correction, row, token, []byte(event.Payload))
				return attachReportSuccessorRetryReceipt(tx, response, row)
			}
			if q.ResumeGrantID != "" && grant.TokenHash != TeamBytesDigest([]byte(token)) {
				if row.State != "prepared" || grant.State != "prepared" || row.FirstModelStepID != "" || row.NewClientCanonicalDigest != "" || row.ActivatedAt != 0 || row.Deadline > now || row.GrantID != q.ResumeGrantID || grant.TokenHash != TeamBytesDigest([]byte(q.ResumeGrantToken)) || run.State != "paused" || run.StartedModelSteps != row.RunStartedModelSteps || task.StartedModelSteps != row.TaskStartedModelSteps {
					return deny
				}
				if err = requireRoleTransportRecoveryQuiescent(tx, runID); err != nil {
					return err
				}
				oldLease := row
				if err = prepareReportSuccessorLease(tx, *run, task, &row, &grant, token, quote, source.Device.AuthorizationExpiresAtMS/1000); err != nil {
					return err
				}
				if err = persistTeamRunEventTx(tx, run, "task.report_successor_prepared_lease_replaced", map[string]any{"successor_id": row.ID, "previous_grant_id": oldLease.GrantID, "previous_deadline": oldLease.Deadline, "previous_quote_id": oldLease.QuoteID, "previous_activation_nonce": oldLease.ActivationNonce, "previous_lease_created_at": oldLease.LeaseCreatedAt, "grant_id": row.GrantID, "deadline": row.Deadline, "tools_authorized": false, "command_body_digest": bodyDigest, "device_authorization_deadline_ms": source.Device.AuthorizationExpiresAtMS}); err != nil {
					return err
				}
			}
			if grant.TokenHash != TeamBytesDigest([]byte(token)) || row.State == "prepared" && (run.State != "paused" || grant.State != "prepared") || row.State != "prepared" && row.State != "active" && row.State != "consumed" || row.State != "prepared" && (run.State != "running" && !(row.State == "consumed" && run.State == "paused") || grant.State != "active") {
				return deny
			}
			if q.Phase == "activate" {
				if q.ActivationNonce != row.ActivationNonce || row.State != "prepared" && row.NewClientCanonicalDigest != q.NewClientCanonicalDigest {
					return deny
				}
				if row.State == "prepared" {
					if row.Deadline <= now || row.FirstModelStepID != "" || run.StartedModelSteps != row.RunStartedModelSteps || task.StartedModelSteps != row.TaskStartedModelSteps || run.ReservedQuota != 0 {
						return deny
					}
					if err = requireRoleTransportRecoveryQuiescent(tx, runID); err != nil {
						return err
					}
					used, e := teamBudgetCurrentExists(tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", runID, row.NewRequestKey))
					if e != nil {
						return e
					}
					if used {
						return deny
					}
					// Validate the exact proposed input while the claim is still inert.
					// A rejected history must leave paused/prepared state retryable.
					candidate := row
					candidate.State, candidate.NewClientCanonicalDigest = "active", q.NewClientCanonicalDigest
					lease := correction
					lease.GrantID, lease.QuoteID, lease.Deadline = row.GrantID, row.QuoteID, row.Deadline
					preview := &TeamRoleRelayAuthorization{Owner: owner, Run: *run, Task: task, Bundle: prepared.Bundle, ReportCorrection: &lease, ReportSuccessor: &candidate, Metadata: TeamRoleRelayMetadata{RunID: runID, TaskID: taskID, GrantID: grant.ID, ClientInstanceID: clientID, ModelStepIdempotencyKey: row.NewRequestKey, BundleDigest: row.BundleDigest}}
					if _, err = buildTeamRoleRelayRequest(preview, q.NewClientRequest); err != nil {
						return err
					}
					if err = validateReportSuccessorRequest(tx, preview); err != nil {
						return err
					}
					// Use the same transaction's read connection for the final budget
					// frame and byte limit, so an oversized body cannot activate first.
					if err = (TeamRunService{DB: tx}).applyRoleRequestBudget(ctx, preview); err != nil {
						return err
					}
					if len(preview.Request) > dto.TeamContextByteBudget {
						return teamProtocolError("team_step_too_large", 413, "role request plus frozen contract exceeds the byte budget; input was not truncated")
					}
					row.State, row.ActivatedAt, row.NewClientCanonicalDigest = "active", now, q.NewClientCanonicalDigest
					grant.State, run.State = "active", "running"
					if err = tx.Save(&row).Error; err != nil {
						return err
					}
					if err = tx.Save(&grant).Error; err != nil {
						return err
					}
					if err = tx.Model(&model.TeamRun{}).Where("id = ?", runID).Update("state", run.State).Error; err != nil {
						return err
					}
					if err = persistTeamRunEventTx(tx, run, "task.report_successor_activated", map[string]any{"successor_id": row.ID, "grant_id": grant.ID, "new_request_key": row.NewRequestKey, "client_canonical_digest": row.NewClientCanonicalDigest, "deadline": row.Deadline, "tools_authorized": false, "command_body_digest": bodyDigest, "device_authorization_deadline_ms": source.Device.AuthorizationExpiresAtMS}); err != nil {
						return err
					}
				}
			}
			response = reportSuccessorGrant(*run, task, prepared.Bundle, grant, correction, row, token, []byte(event.Payload))
			return attachReportSuccessorRetryReceipt(tx, response, row)
		}
		if q.Phase != "prepare" || q.ResumeGrantID != "" || run.State != "paused" || run.EventSequence != q.ReceiptSequence || run.ReservedQuota != 0 {
			return deny
		}
		if err = requireRoleTransportRecoveryQuiescent(tx, runID); err != nil {
			return err
		}
		var steps int64
		if err = teamReportCorrectionSteps(tx, correction.ID).Count(&steps).Error; err != nil {
			return err
		}
		if steps != 1 {
			return deny
		}
		used, err := teamBudgetCurrentExists(tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", runID, q.NewRequestKey))
		if err != nil {
			return err
		}
		if used {
			return deny
		}
		submitted, err := teamBudgetCurrentExists(tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id = ?", runID, taskID))
		if err != nil {
			return err
		}
		if submitted {
			return deny
		}
		row = model.TeamReportCorrectionSuccessor{ID: common.GetUUID(), CorrectionID: correction.ID, OriginalModelStepID: old.ID, OriginalGrantID: original.ID, OriginalRequestKey: old.IdempotencyKey, RunID: runID, TaskID: taskID, OwnerKey: run.OwnerKey, ReportDigest: q.ReportDigest, BundleDigest: prepared.Bundle.Digest, ReceiptSequence: q.ReceiptSequence, EvidenceDigest: q.EvidenceDigest, ClientInstanceID: clientID, ClientAttemptID: q.ClientAttemptID, NativeThreadID: q.NativeThreadID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, RunStartedModelSteps: run.StartedModelSteps, TaskStartedModelSteps: task.StartedModelSteps, NewRequestKey: q.NewRequestKey, CreatedAt: now}
		var grant model.TeamGrant
		if err = prepareReportSuccessorLease(tx, *run, task, &row, &grant, token, quote, source.Device.AuthorizationExpiresAtMS/1000); err != nil {
			return err
		}
		if err = persistTeamRunEventTx(tx, run, "task.report_successor_prepared", map[string]any{"successor_id": row.ID, "correction_id": row.CorrectionID, "original_step_id": old.ID, "grant_id": grant.ID, "receipt_sequence": row.ReceiptSequence, "deadline": row.Deadline, "tools_authorized": false, "command_body_digest": bodyDigest, "device_authorization_deadline_ms": source.Device.AuthorizationExpiresAtMS}); err != nil {
			return err
		}
		response = reportSuccessorGrant(*run, task, prepared.Bundle, grant, correction, row, token, []byte(event.Payload))
		return nil
	})
	return response, err
}

func prepareReportSuccessorLease(tx *gorm.DB, run model.TeamRun, task model.TeamTask, row *model.TeamReportCorrectionSuccessor, grant *model.TeamGrant, token string, quote model.TeamRoleQuote, deviceDeadline int64) error {
	now := time.Now().Unix()
	if quote.ID == "" || quote.RunID != run.ID || quote.TaskID != task.ID || quote.OwnerKey != run.OwnerKey || quote.Model != task.Model || quote.ReasoningEffort != task.ReasoningEffort || quote.InputSnapshotID != run.InputSnapshotID || quote.ExpiresAt <= now || quote.EstimatedQuota < 0 || quote.PriceDigest == "" {
		return reportSuccessorDenied()
	}
	if task.StartedModelSteps >= task.MaxModelSteps || run.StartedModelSteps >= run.MaxModelSteps {
		return teamProtocolError("team_budget_exhausted", 409, "team execution budget is exhausted")
	}
	if err := validateTeamWorkstreamBudget(tx, run, quote.EstimatedQuota); err != nil {
		return err
	}
	if err := ValidateExpertTaskClaimLocked(tx, run, task); err != nil {
		return err
	}
	deadline := min(now+120, quote.ExpiresAt, deviceDeadline)
	if deadline <= now {
		return reportSuccessorDenied()
	}
	used, err := teamBudgetCurrentExists(tx.Model(&model.TeamGrant{}).Where("run_id = ? AND token_hash = ?", run.ID, TeamBytesDigest([]byte(token))))
	if err != nil {
		return err
	}
	if used {
		return reportSuccessorDenied()
	}
	row.GrantID, row.QuoteID, row.ActivationNonce, row.State, row.Deadline, row.LeaseCreatedAt = common.GetUUID(), quote.ID, common.GetUUID(), "prepared", deadline, now
	*grant = model.TeamGrant{ID: row.GrantID, RunID: run.ID, TaskID: task.ID, ReportCorrectionID: row.CorrectionID, ReportCorrectionSuccessorID: row.ID, TokenHash: TeamBytesDigest([]byte(token)), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "prepared", ExpiresAt: deadline, CreatedAt: now}
	if err = tx.Create(&quote).Error; err != nil {
		return err
	}
	if err = tx.Save(row).Error; err != nil {
		return err
	}
	return tx.Create(grant).Error
}

func reportSuccessorGrant(run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, grant model.TeamGrant, correction model.TeamReportCorrection, row model.TeamReportCorrectionSuccessor, token string, receipt json.RawMessage) *dto.TeamExecutionGrant {
	correction.GrantID, correction.QuoteID, correction.Deadline = row.GrantID, row.QuoteID, row.Deadline
	result := reportCorrectionGrant(run, task, bundle, grant, correction, token)
	// v1 describes the already-consumed original correction. The separate v1
	// successor authority owns prepared/active/consumed; do not extend the old
	// client's strict state enum or imply that its old claim is reusable.
	result.ReportCorrection.State = "consumed"
	result.ReportCorrectionSuccessor = &dto.TeamReportCorrectionSuccessorAuthority{Schema: dto.TeamReportCorrectionSuccessorSchema, ID: row.ID, CorrectionID: row.CorrectionID, State: row.State, OriginalStepID: row.OriginalModelStepID, OriginalGrantID: row.OriginalGrantID, OriginalRequestKey: row.OriginalRequestKey, ReportDigest: row.ReportDigest, ReceiptSequence: row.ReceiptSequence, EvidenceDigest: row.EvidenceDigest, ReconciliationReceipt: receipt, ClientAttemptID: row.ClientAttemptID, NativeThreadID: row.NativeThreadID, NewRequestKey: row.NewRequestKey, NewClientCanonicalDigest: row.NewClientCanonicalDigest, ActivationNonce: row.ActivationNonce, Deadline: row.Deadline, LeaseCreatedAt: row.LeaseCreatedAt, RunStartedModelSteps: row.RunStartedModelSteps, TaskStartedModelSteps: row.TaskStartedModelSteps, FirstModelStepID: row.FirstModelStepID}
	if correction.Kind == teamReviewCorrectionKind {
		result.ReportCorrectionSuccessor.Schema = dto.TeamReviewCorrectionSuccessorSchema
		result.ReportCorrectionSuccessor.CorrectionKind = teamReviewCorrectionKind
	}
	return result
}
