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

// Claim owns the original run budget lock. Prepared quota is already reserved;
// the Relay may only take over this exact step, never purchase a second step.
func (s TeamRunService) ClaimFlowCheckExecution(ctx context.Context, owner TeamOwner, runID, checkID string, req dto.TeamFlowCheckClaimRequest, quote model.TeamRoleQuote, authorizationExpiresAt int64) (*dto.TeamFlowCheckClaim, error) {
	if err := ValidateTeamFlowCheckClaimRequest(req); err != nil {
		return nil, err
	}
	p, err := s.PrepareFlowCheckExecution(ctx, owner, runID, checkID, req.ClientInstanceID)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	var bundle *TeamRoleBundle
	var contract teamFlowExecutionContract
	var contractRaw, bundleRaw []byte
	if p.OriginalQuote == nil {
		priceDigest, e := TeamJSONDigest([]byte(quote.PricesJSON))
		if e != nil || priceDigest != quote.PriceDigest || quote.ID == "" || quote.OwnerKey != p.Run.OwnerKey || quote.RunID != runID || quote.TaskID != p.Task.ID || quote.Model != p.Task.Model || quote.ReasoningEffort != p.Task.ReasoningEffort || quote.InputSnapshotID != p.Run.InputSnapshotID || quote.EstimatedInputBytes < p.InputBytes || quote.EstimatedQuota < 0 || quote.MaxOutputTokens < 1 || quote.MaxOutputTokens > 65536 || quote.ExpiresAt <= now || authorizationExpiresAt <= now {
			return nil, teamFlowExecutionError("quote_invalid")
		}
		duration := int64(300)
		if p.Check.Kind == TeamExpertFlowCheck {
			duration = 600
		}
		deadline := min(now+duration, quote.ExpiresAt, authorizationExpiresAt)
		var spec dto.TeamPlannedTask
		if common.DecodeJsonStrict([]byte(p.Task.Specification), &spec) != nil {
			return nil, teamFlowExecutionError("contract_invalid")
		}
		input := TeamRoleInput{Key: "escalation_evidence", Source: "goal-patrol:" + p.report.ID, Version: p.report.ExpertInputDigest, State: "loaded", Body: string(p.report.ExpertInputJSON), Digest: p.report.ExpertInputDigest}
		bundle, err = BuildRoleBundle(TeamRoleBundleInput{Run: p.Run, Task: p.Task, Snapshot: p.snapshot, Context: p.receipt, ActivityKind: "discovery", AcceptanceIDs: spec.AcceptanceIDs, Inputs: []TeamRoleInput{input}, NextAction: "report_read_only_flow_check", PendingOperations: []string{}, QuoteRef: quote.ID, Deadline: deadline})
		if err != nil {
			return nil, err
		}
		if !bundle.Ready || len(bundle.AllowedTools) != 0 || len(bundle.WritePaths) != 0 || len(spec.Dependencies) != 0 || spec.MaxModelSteps != 1 {
			return nil, teamFlowExecutionError("contract_invalid")
		}
		outputsChanged := p.Check.Kind == TeamAssistantFlowCheck
		if p.Check.Kind == TeamAssistantFlowCheck {
			bundle.Contract.Outputs = append(bundle.Contract.Outputs, "The sole decisions entry must be a JSON string with schema=team-assistant-flow-evaluation/v1, check_id="+p.Check.ID+", report_id="+p.Check.ReportID+", input_digest="+p.Check.FrozenInputDigest+", quality=good|needs_attention|blocked, evidence_refs containing actual frozen input sources, and findings containing fact_ref/status(unresolved|unknown|observed)/owner(assistant)/next_action/resume_condition. Emit no deliverables, tests, gaps, remaining_work or decomposition. Use outer role-result/v1 outcome=delivered and next_recipient=assistant. This is an audit, not authority to execute or resolve work.")
		}
		var frozen teamPatrolCompleteInput
		if common.DecodeJsonStrict([]byte(p.report.ExpertInputJSON), &frozen) != nil {
			return nil, teamFlowExecutionError("contract_invalid")
		}
		if frozen.ProgressSnapshot != nil {
			bundle.Contract.Outputs = append(bundle.Contract.Outputs, "The progress_snapshot is bounded server evidence. coverage=partial requires quality=needs_attention or blocked, never good. Describe the unverified scope, assistant follow-up action and evidence needed to resume inspection in assistant findings or expert findings/next_actions. For assistant findings use owner=assistant and a concrete resume_condition. fact_ref and evidence_refs must reference the actual frozen input source "+input.Source+"; quote original wait/dispatch/step IDs only in explanatory text, never invent new input sources. A transport ACK is not semantic acceptance, a lease is not a send, and no observation authorizes execution or retry.")
			outputsChanged = true
		}
		if frozen.TaskResultReviewPolicy == teamTaskResultReviewPolicy {
			if p.Check.Kind == TeamExpertFlowCheck {
				bundle.Contract.Outputs = append(bundle.Contract.Outputs, teamTaskResultReviewInstruction)
			} else {
				bundle.Contract.Outputs = append(bundle.Contract.Outputs, teamTaskResultDispositionInstruction)
			}
			outputsChanged = true
		}
		if frozen.LoopReview != nil {
			if p.Check.Kind == TeamExpertFlowCheck {
				bundle.Contract.Outputs = append(bundle.Contract.Outputs, teamLoopExpertInstruction)
				if frozen.LoopReview.ExpertFollowupPolicy == teamLoopExpertFollowupPolicy {
					bundle.Contract.Outputs = append(bundle.Contract.Outputs, teamLoopExpertFollowupInstruction)
				}
			} else {
				bundle.Contract.Outputs = append(bundle.Contract.Outputs, teamLoopAssistantInstruction)
				if len(frozen.LoopReview.Followups) > 0 {
					bundle.Contract.Outputs = append(bundle.Contract.Outputs, teamLoopFollowupInstruction)
				}
			}
			outputsChanged = true
		}
		if frozen.RoleContextPolicy == teamProjectRoleContextPolicy {
			bundle.Contract.Responsibilities = append(bundle.Contract.Responsibilities, teamProjectRoleContextInstruction)
			outputsChanged = true
		}
		if outputsChanged {
			bundle.Digest = ""
			encoded, e := common.Marshal(bundle)
			if e != nil {
				return nil, e
			}
			bundle.Digest, e = TeamJSONDigest(encoded)
			if e != nil {
				return nil, e
			}
		}
		bundleRaw, err = common.Marshal(bundle)
		if err != nil {
			return nil, err
		}
		contract = teamFlowExecutionContract{WorkspaceID: p.Run.WorkspaceID, TaskRevision: p.Task.Version + 1, TaskSpecDigest: TeamBytesDigest([]byte(p.Task.Specification)), Schema: teamFlowExecutionSchema, CheckID: checkID, Kind: p.Check.Kind, ReportID: p.Check.ReportID, AttemptID: p.Check.AttemptID, TaskID: p.Task.ID, RoleKey: p.Task.RoleKey, Model: p.Task.Model, ReasoningEffort: p.Task.ReasoningEffort, InputSnapshotID: p.Run.InputSnapshotID, InputDigest: p.Check.FrozenInputDigest, CoverageDigest: p.Check.CoverageDigest, CapabilitiesDigest: p.Run.CapabilitiesDigest, BundleDigest: bundle.Digest, QuoteID: quote.ID, AllowedTools: []string{}, WritePaths: []string{}, Dependencies: []string{}, MaxModelSteps: 1, MaxOutputTokens: quote.MaxOutputTokens, DeadlineAt: deadline}
		contractRaw, err = common.Marshal(contract)
		if err != nil {
			return nil, err
		}
	}
	var result dto.TeamFlowCheckClaim
	err = teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		run, e := lockTeamExecutionRun(tx, p.Run.OwnerKey, runID)
		if e != nil {
			return e
		}
		var check model.TeamGoalPatrolCheck
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND canonical_root_id = ?", checkID, run.OwnerKey, owner.UserID, owner.AnswerUserID, runID).First(&check).Error; e != nil {
			return e
		}
		if check.ExecutionSchema != "" {
			replay, e := replayTeamFlowClaimTx(tx, *run, check, req)
			if e != nil {
				return e
			}
			result = *replay
			return nil
		}
		now = time.Now().Unix()
		if check.State == "canceled" || check.State == "failed" || check.State == "completed" {
			return teamFlowExecutionError("original_check_terminal")
		}
		if e = requireTeamPatrolActivity(tx, owner.UserID, now); e != nil {
			return e
		}
		if bundle == nil || contract.DeadlineAt <= now || !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_EXECUTION_ENABLED", false) || !teamFlowRunStateEligible(run.State) || run.ClientInstanceID != req.ClientInstanceID || run.Version != p.Run.Version || run.WorkerEpoch != p.Run.WorkerEpoch || run.SessionID != p.Run.SessionID || run.WorkspaceEpoch != p.Run.WorkspaceEpoch || run.InputSnapshotID != p.Run.InputSnapshotID || run.ConfigSnapshotDigest != p.Run.ConfigSnapshotDigest || run.CapabilitiesDigest != p.Run.CapabilitiesDigest || check.Revision != p.Check.Revision || check.FrozenInputDigest != p.Check.FrozenInputDigest || check.AttemptID != p.Check.AttemptID {
			return teamFlowExecutionError("scope_changed")
		}
		// Receipt identity is immutable; check its current acceptance under the same lock.
		var receipt model.TeamContextReceipt
		if e = tx.Where("id = ?", run.InputSnapshotID).First(&receipt).Error; e != nil {
			return e
		}
		if e = validateTeamFlowLane(*run, receipt); e != nil {
			return e
		}
		var root model.TeamGoalPatrolReport
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND run_id = ?", check.ReportID, run.OwnerKey, run.ID).First(&root).Error; e != nil {
			return e
		}
		if root.ActiveAttemptID != check.AttemptID {
			return teamFlowExecutionError("scope_changed")
		}
		report, e := effectiveTeamPatrolReport(tx, root)
		if e != nil {
			return e
		}
		if report.ExpertInputDigest != check.FrozenInputDigest || report.ExpertInputJSON != p.report.ExpertInputJSON {
			return teamFlowExecutionError("contract_invalid")
		}
		if e = validateTeamWorkstreamBudget(tx, *run, quote.EstimatedQuota); e != nil {
			return e
		}
		task := p.Task
		var existing model.TeamTask
		e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", task.ID, run.ID).First(&existing).Error
		if e == nil {
			if existing.State != "ready" || existing.StartedModelSteps != 0 || existing.Version != task.Version || existing.Specification != task.Specification || existing.Model != task.Model || existing.ReasoningEffort != task.ReasoningEffort || existing.Purpose != task.Purpose || existing.RoleKey != task.RoleKey || existing.PlanVersion != task.PlanVersion || existing.WorkerEpoch != task.WorkerEpoch || existing.MaxModelSteps != task.MaxModelSteps {
				return teamFlowExecutionError("original_execution_unresolved")
			}
			task = existing
		} else if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var count int64
		if e = tx.Model(&model.TeamGrant{}).Where("run_id = ? AND task_id = ?", run.ID, task.ID).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamFlowExecutionError("original_execution_unresolved")
		}
		if e = tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND task_id = ?", run.ID, task.ID).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamFlowExecutionError("original_execution_unresolved")
		}
		if e = tx.Model(&model.TeamRoleBundleRecord{}).Where("run_id = ? AND task_id = ?", run.ID, task.ID).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamFlowExecutionError("original_bundle_exists")
		}
		if check.Kind == TeamExpertFlowCheck {
			if _, e = teamPatrolReservedTask(tx, *run, report); e != nil {
				return e
			}
			if report.ExpertAdmittedAt == 0 {
				if e = tx.Model(&model.TeamGoalPatrolReport{}).Where("owner_key = ? AND run_id = ? AND id <> ? AND expert_admitted_at > ?", run.OwnerKey, run.ID, report.ID, now-int64(TeamGoalPatrolInterval.Seconds())).Count(&count).Error; e != nil {
					return e
				}
				if count != 0 {
					return teamFlowExecutionError("hourly_quota_unavailable")
				}
				if e = tx.Model(&model.TeamGoalPatrolReport{}).Where("id = ? AND expert_admitted_at = 0", root.ID).Update("expert_admitted_at", now).Error; e != nil {
					return e
				}
			}
			if e = updateTeamPatrolExecution(tx, report, map[string]any{"expert_queue_state": teamPatrolAdmitted, "updated_at": now}); e != nil {
				return e
			}
		} else {
			if e = tx.Model(&model.TeamGoalPatrolCheck{}).Where("owner_key = ? AND canonical_root_id = ? AND kind = ? AND id <> ? AND admitted_at > ?", run.OwnerKey, run.ID, TeamAssistantFlowCheck, check.ID, now-int64(TeamGoalPatrolInterval.Seconds())).Count(&count).Error; e != nil {
				return e
			}
			if count != 0 {
				return teamFlowExecutionError("hourly_quota_unavailable")
			}
		}
		if e = tx.Create(&quote).Error; e != nil {
			return e
		}
		dispatch := model.TeamDispatchRecord{ID: common.GetUUID(), OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, TeamID: run.TeamID, RunID: run.ID, TaskID: task.ID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, DispatchKey: "flow-" + check.ID, Revision: 1, State: TeamDispatchPending, RequestJSON: model.TeamDocument(contractRaw), RequestDigest: TeamBytesDigest(contractRaw), CreatedAt: now, UpdatedAt: now}
		if e = tx.Create(&dispatch).Error; e != nil {
			return e
		}
		if e = appendDispatchEventTx(tx, &dispatch, TeamDispatchPending, map[string]any{"check_id": check.ID}, now); e != nil {
			return e
		}
		if e = writeTeamDispatchLifecycleTx(tx, &dispatch, TeamDispatchLeased, "", map[string]any{"check_id": check.ID}); e != nil {
			return e
		}
		grant := model.TeamGrant{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, DispatchID: dispatch.ID, FlowCheckID: check.ID, TokenHash: TeamBytesDigest([]byte(req.GrantToken)), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "active", ExpiresAt: contract.DeadlineAt, CreatedAt: now}
		if e = tx.Create(&grant).Error; e != nil {
			return e
		}
		run.StartedModelSteps++
		run.ReservedQuota += quote.EstimatedQuota
		step := model.TeamModelStep{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, GrantID: grant.ID, FlowCheckID: check.ID, IdempotencyKey: "flow-" + check.ID, Sequence: run.StartedModelSteps, State: "prepared", ReservedQuota: quote.EstimatedQuota, CreatedAt: now, UpdatedAt: now}
		if e = tx.Create(&step).Error; e != nil {
			return e
		}
		task.State = "running"
		task.Version++
		task.StartedModelSteps = 1
		task.NextAction = "execute_read_only_flow_check"
		task.UpdatedAt = now
		if existing.ID == "" {
			if e = tx.Create(&task).Error; e != nil {
				return e
			}
		} else if e = tx.Save(&task).Error; e != nil {
			return e
		}
		record := model.TeamRoleBundleRecord{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, InputSnapshotID: run.InputSnapshotID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Digest: bundle.Digest, Content: model.TeamDocument(bundleRaw), CreatedAt: now}
		if e = tx.Create(&record).Error; e != nil {
			return e
		}
		if check.Kind == TeamExpertFlowCheck {
			if e = updateTeamPatrolExecution(tx, report, map[string]any{"expert_task_id": task.ID, "expert_bundle_id": record.ID, "expert_bundle_digest": record.Digest, "expert_model_step_id": step.ID, "updated_at": now}); e != nil {
				return e
			}
		}
		check.ExecutionSchema = teamFlowExecutionSchema
		check.ExecutionClaimKeyHash = TeamBytesDigest([]byte(req.ClaimKey))
		check.ExecutionClientID = req.ClientInstanceID
		check.ExecutionQuoteID = quote.ID
		check.ExecutionBundleID = record.ID
		check.ExecutionBundleDigest = bundle.Digest
		check.ExecutionContractJSON = model.TeamDocument(contractRaw)
		check.ExecutionContractDigest = TeamBytesDigest(contractRaw)
		check.ExecutionStepKey = step.IdempotencyKey
		check.ExecutionMaxOutputTokens = quote.MaxOutputTokens
		check.ExecutionReservedQuota = quote.EstimatedQuota
		check.ExecutionClaimedAt = now
		check.OriginalTaskID = task.ID
		check.OriginalDispatchID = dispatch.ID
		check.OriginalGrantID = grant.ID
		check.OriginalModelStepID = step.ID
		check.AdmittedAt = now
		check.NextDueAt = now + int64(TeamGoalPatrolInterval.Seconds())
		check.DeadlineAt = contract.DeadlineAt
		check.LeaseUntil = contract.DeadlineAt
		check.LeaseOwner = req.ClientInstanceID
		check.State = "claimed"
		check.ReasonCode = "execution_prepared"
		check.Revision++
		if e = tx.Save(&check).Error; e != nil {
			return e
		}
		if e = tx.Save(run).Error; e != nil {
			return e
		}
		result = teamFlowClaimResult(*run, task, check, grant, contract, req.GrantToken, false, false)
		return nil
	})
	return &result, err
}

func replayTeamFlowClaimTx(tx *gorm.DB, run model.TeamRun, check model.TeamGoalPatrolCheck, req dto.TeamFlowCheckClaimRequest) (*dto.TeamFlowCheckClaim, error) {
	if check.ExecutionSchema != teamFlowExecutionSchema || check.ExecutionClientID != req.ClientInstanceID || check.ExecutionClaimKeyHash != TeamBytesDigest([]byte(req.ClaimKey)) {
		return nil, teamFlowExecutionError("claim_conflict")
	}
	var grant model.TeamGrant
	var task model.TeamTask
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ? AND flow_check_id = ?", check.OriginalGrantID, run.ID, check.ID).First(&grant).Error; err != nil {
		return nil, err
	}
	if grant.TokenHash != TeamBytesDigest([]byte(req.GrantToken)) {
		return nil, teamFlowExecutionError("claim_conflict")
	}
	if err := tx.Where("id = ? AND run_id = ?", check.OriginalTaskID, run.ID).First(&task).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("id = ? AND run_id = ? AND flow_check_id = ?", check.OriginalModelStepID, run.ID, check.ID).First(&step).Error; err != nil {
		return nil, err
	}
	reconcile := step.State != "prepared" || grant.State != "active" || grant.ExpiresAt <= time.Now().Unix() || !teamFlowRunStateEligible(run.State) || run.Version != check.RunVersion || run.WorkerEpoch != check.WorkerEpoch || run.SessionID != check.SessionID || run.WorkspaceEpoch != check.WorkspaceEpoch
	var contract teamFlowExecutionContract
	if TeamBytesDigest([]byte(check.ExecutionContractJSON)) != check.ExecutionContractDigest || common.DecodeJsonStrict([]byte(check.ExecutionContractJSON), &contract) != nil || contract.CheckID != check.ID || contract.Schema != teamFlowExecutionSchema || contract.MaxOutputTokens < 1 || contract.MaxOutputTokens > 65536 || contract.MaxOutputTokens != check.ExecutionMaxOutputTokens || contract.InputSnapshotID != check.InputSnapshotID {
		return nil, teamFlowExecutionError("contract_invalid")
	}
	reconcile = reconcile || run.WorkspaceID != contract.WorkspaceID || run.CapabilitiesDigest != contract.CapabilitiesDigest
	reconcile = reconcile || task.Version != contract.TaskRevision || TeamBytesDigest([]byte(task.Specification)) != contract.TaskSpecDigest || task.Model != contract.Model || task.ReasoningEffort != contract.ReasoningEffort || task.RoleKey != contract.RoleKey || task.PlanVersion != check.RunVersion || task.WorkerEpoch != check.WorkerEpoch || task.State != "running" || task.StartedModelSteps != 1 || task.MaxModelSteps != 1
	if !reconcile {
		if err := validateTeamFlowFrozenReceipt(tx, run, check.InputSnapshotID); err != nil {
			return nil, err
		}
	}
	result := teamFlowClaimResult(run, task, check, grant, contract, req.GrantToken, true, reconcile)
	return &result, nil
}

func teamFlowClaimResult(run model.TeamRun, task model.TeamTask, check model.TeamGoalPatrolCheck, grant model.TeamGrant, contract teamFlowExecutionContract, token string, replay, reconcile bool) dto.TeamFlowCheckClaim {
	return dto.TeamFlowCheckClaim{Schema: teamFlowClaimSchema, CheckID: check.ID, StepID: check.OriginalModelStepID, ModelStepIdempotencyKey: check.ExecutionStepKey, MaxOutputTokens: contract.MaxOutputTokens, DeadlineAt: check.DeadlineAt, LeaseUntil: check.LeaseUntil, Replay: replay, ReconciliationRequired: reconcile, Grant: dto.TeamExecutionGrant{GrantID: grant.ID, DispatchID: grant.DispatchID, Token: token, RunID: grant.RunID, TaskID: grant.TaskID, RoleKey: contract.RoleKey, Model: contract.Model, ReasoningEffort: contract.ReasoningEffort, WorkerEpoch: grant.WorkerEpoch, RunVersion: grant.RunVersion, ClientInstanceID: check.ExecutionClientID, WorkspaceID: contract.WorkspaceID, WorkspaceEpoch: check.WorkspaceEpoch, CapabilitiesDigest: contract.CapabilitiesDigest, ExpiresAt: grant.ExpiresAt, AllowedTools: []string{}, WritePaths: []string{}, BundleDigest: check.ExecutionBundleDigest}}
}
