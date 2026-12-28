package service

import (
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamContextContinuationInstruction = `When context_continuation is present, this is an internal document-registration, expert-decomposition or gap-coordination event, not a new user request. Preserve the original goal. Return context_continuation:{id,reviews:[{source_task_id,review_task_key}],reassignments:[{source_task_id,task_key}]} in the next executable plan. Every frozen obligation needs exactly one assignment: a locally_committed submission needs an independent reviewer with its acceptance_owner role and input_ref continuation:<source_task_id>; unfinished work without a reviewable submission needs a new task of the original role preserving its goal, acceptance IDs and criteria. Assign each replaced task's open gap exactly once to an explicit task in this same plan whose role matches the gap's actual resolution_owner; the task_id where a gap was observed does not change its responsible role. Do not recreate, mark accepted, or discard source deliveries. Use the supplied committed context for new document inputs. Normal new tasks and reviewers still need the usual complete acceptance graph.`

func teamContinuationConflict() error {
	return teamProtocolError("team_context_continuation_conflict", 409, "context continuation or its acceptance obligations changed")
}

func readTeamContinuationObligations(row model.TeamContextContinuation) ([]model.TeamContextContinuationObligation, error) {
	var obligations []model.TeamContextContinuationObligation
	if len(row.ObligationsJSON) > dto.TeamContextByteBudget || common.DecodeJsonStrict([]byte(row.ObligationsJSON), &obligations) != nil || len(obligations) == 0 && (row.TriggerKind != teamDecompositionBatch || row.TriggerCauseID == "") {
		return nil, teamContinuationConflict()
	}
	seen := map[string]bool{}
	for _, o := range obligations {
		if o.TaskID == "" || seen[o.TaskID] || o.SourcePlanVersion < 1 || o.AcceptanceOwner == "" || o.RoleKey == "" || !teamSHA256Digest(o.SpecificationDigest) || len(o.AcceptanceIDs) == 0 {
			return nil, teamContinuationConflict()
		}
		if o.SubmissionID != "" && (!teamSHA256Digest(o.ResultDigest) || o.SourceBundleID == "" || !teamSHA256Digest(o.SourceBundleDigest)) {
			return nil, teamContinuationConflict()
		}
		seen[o.TaskID] = true
	}
	return obligations, nil
}

// The ACK caller holds the run lock and has authenticated the exact readback.
// In particular, this never treats a document registration as semantic review.
func queueTeamContextContinuationTx(tx *gorm.DB, run *model.TeamRun, candidate model.TeamHandoffCandidate, base, committed dto.TeamContextEnvelope, causes ...model.TeamCoordinatorTransition) error {
	additions, err := teamDocumentRegistryAdditions([]byte(base.Handoff.Content), []byte(candidate.Content))
	if err != nil {
		return err
	}
	initial, err := teamInitialDecompositionContinuationTx(tx, *run, candidate)
	if err != nil || len(additions) == 0 && len(causes) == 0 && !initial {
		return err
	}
	raw, _, err := teamDocumentRegistryFromHandoff([]byte(candidate.Content))
	if err != nil {
		return err
	}
	kind, causeID, eventKind := "document_registered", "", "context.document_registered"
	if initial {
		kind, eventKind = teamInitialDecomposition, "context.decomposition_committed"
	}
	if len(causes) != 0 {
		if len(causes) != 1 || candidate.Kind != "plan" || candidate.State != "accepted" || candidate.ID != run.AcceptedCandidateID || candidate.RunVersion != run.Version || causes[0].RunID != run.ID || causes[0].FromVersion != run.Version || causes[0].ToVersion != run.Version+1 {
			return teamContinuationConflict()
		}
		var cause model.TeamCoordinatorTransition
		if err = tx.Where("id = ? AND run_id = ? AND fingerprint = ?", causes[0].ID, run.ID, causes[0].Fingerprint).First(&cause).Error; err != nil {
			return err
		}
		if cause.FromVersion != run.Version || cause.ToVersion != run.Version+1 {
			return teamContinuationConflict()
		}
		if run.ContextContinuationID != "" {
			var previous model.TeamContextContinuation
			if err = tx.Where("id = ? AND run_id = ? AND state = ? AND target_plan_version = ?", run.ContextContinuationID, run.ID, "accepted", run.Version).First(&previous).Error; err != nil {
				return teamContinuationConflict()
			}
		}
		kind, causeID, eventKind = "gap_replan", cause.ID, "context.continuation_requested"
		raw, _, err = teamDocumentRegistryFromHandoff([]byte(committed.Handoff.Content))
		if err != nil {
			return teamContinuationConflict()
		}
		// A historical project may have no registry. Only a real gap cause
		// permits that absence; its digest is the existing hash of empty bytes.
		// Never manufacture a document registration or a client ACK.
	}
	var prior model.TeamContextContinuation
	err = tx.Where("run_id = ? AND trigger_candidate_id = ?", run.ID, candidate.ID).First(&prior).Error
	if err == nil {
		if prior.CommittedReceiptID != run.InputSnapshotID || prior.RegistryDigest != TeamBytesDigest(raw) {
			return teamContinuationConflict()
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if run.Version >= 9007199254740991 || run.State != "running" {
		return teamContinuationConflict()
	}
	var tasks []model.TeamTask
	if err = tx.Where("run_id = ? AND state NOT IN ?", run.ID, []string{"succeeded", "canceled", "failed"}).Order("plan_version, id").Find(&tasks).Error; err != nil {
		return err
	}
	if len(tasks) == 0 {
		return teamContinuationConflict()
	}
	obligations := make([]model.TeamContextContinuationObligation, 0, len(tasks))
	for _, task := range tasks {
		var spec dto.TeamPlannedTask
		if common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil {
			return teamContinuationConflict()
		}
		specDigest, e := TeamJSONDigest([]byte(task.Specification))
		if e != nil {
			return e
		}
		o := model.TeamContextContinuationObligation{TaskID: task.ID, TaskKey: task.TaskKey, RoleKey: task.RoleKey, TaskState: task.State, SpecificationDigest: specDigest, SourcePlanVersion: task.PlanVersion, AcceptanceOwner: task.AcceptanceOwner, AcceptanceIDs: append([]string{}, spec.AcceptanceIDs...)}
		if len(o.AcceptanceIDs) == 0 {
			for i := range spec.AcceptanceCriteria {
				o.AcceptanceIDs = append(o.AcceptanceIDs, task.TaskKey+":accept:"+strconv.Itoa(i+1))
			}
		}
		var submission model.TeamRoleSubmission
		e = tx.Where("run_id = ? AND task_id = ?", run.ID, task.ID).First(&submission).Error
		if task.State == "handed_off" && (errors.Is(e, gorm.ErrRecordNotFound) || e == nil && submission.State != "locally_committed") {
			return teamContinuationConflict()
		}
		// A locally committed result with open gaps is blocked, not handed_off.
		// Its delivery cannot disappear into a fresh unfinished assignment.
		if task.ResultDigest != "" && (errors.Is(e, gorm.ErrRecordNotFound) || e == nil && submission.State == "proposed") {
			return teamContinuationConflict()
		}
		if e == nil {
			var bundleRow model.TeamRoleBundleRecord
			if e = tx.Where("id = ? AND run_id = ? AND task_id = ?", submission.BundleID, run.ID, task.ID).First(&bundleRow).Error; e != nil {
				return e
			}
			bundle, e := decodeTeamRoleBundle(bundleRow)
			if e != nil {
				return e
			}
			digest, e := TeamJSONDigest([]byte(submission.ResultJSON))
			if e != nil || digest != submission.ResultDigest || digest != task.ResultDigest || bundleRow.RunVersion != task.PlanVersion {
				return teamContinuationConflict()
			}
			o.SubmissionID, o.SubmissionState, o.ResultDigest = submission.ID, submission.State, digest
			o.SourceBundleID, o.SourceBundleDigest, o.AcceptanceIDs = bundleRow.ID, bundleRow.Digest, append([]string{}, bundle.AcceptanceIDs...)
		} else if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if o.SourceBundleID == "" {
			var bundleRow model.TeamRoleBundleRecord
			e = tx.Where("run_id = ? AND task_id = ?", run.ID, task.ID).First(&bundleRow).Error
			if e == nil {
				bundle, e := decodeTeamRoleBundle(bundleRow)
				if e != nil {
					return e
				}
				if bundleRow.RunVersion != task.PlanVersion {
					return teamContinuationConflict()
				}
				o.SourceBundleID, o.SourceBundleDigest, o.AcceptanceIDs = bundleRow.ID, bundleRow.Digest, append([]string{}, bundle.AcceptanceIDs...)
			} else if !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
		}
		obligations = append(obligations, o)
	}
	body, err := common.Marshal(obligations)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	row := model.TeamContextContinuation{ID: common.GetUUID(), RunID: run.ID, TriggerCandidateID: candidate.ID, TriggerKind: kind, TriggerCauseID: causeID, CommittedReceiptID: run.InputSnapshotID, RegistryDigest: TeamBytesDigest(raw), SourcePlanVersion: run.Version, TargetPlanVersion: run.Version + 1, ObligationsJSON: model.TeamDocument(body), State: "pending_quiescence", CreatedAt: now, UpdatedAt: now}
	if _, err = readTeamContinuationObligations(row); err != nil {
		return err
	}
	if err = tx.Create(&row).Error; err != nil {
		return err
	}
	run.ContextContinuationID, run.State, run.NextAction = row.ID, "awaiting_quiescence", "reconcile_context_continuation"
	run.UpdatedAt, run.NextCheckAt = now, now
	if err = tx.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", run.ID, "active").Update("state", "revoked").Error; err != nil {
		return err
	}
	if err = tx.Save(run).Error; err != nil {
		return err
	}
	return appendTeamRunEvent(tx, run, eventKind, map[string]any{"continuation_id": row.ID, "run_id": run.ID, "candidate_id": candidate.ID, "commit_id": candidate.CommitID, "context_receipt_id": row.CommittedReceiptID, "registry_digest": row.RegistryDigest, "task_id": candidate.TaskID, "trigger_kind": kind, "trigger_cause_id": causeID, "source_plan_version": row.SourcePlanVersion, "target_plan_version": row.TargetPlanVersion, "obligations": obligations})
}

func cancelTeamContextContinuationTx(tx *gorm.DB, run *model.TeamRun) error {
	if run.ContextContinuationID == "" {
		return nil
	}
	if err := tx.Model(&model.TeamContextContinuation{}).Where("id = ? AND run_id = ? AND state IN ?", run.ContextContinuationID, run.ID, []string{"pending_quiescence", "planning"}).Updates(map[string]any{"state": "canceled", "updated_at": time.Now().Unix()}).Error; err != nil {
		return err
	}
	run.ContextContinuationID, run.NextAction = "", ""
	return nil
}

// Called after the ordinary operation journal proves quiescence. It leaves all
// source task/submission/bundle rows untouched; the accepted mapping later
// retires only unfinished assignments that have explicit replacements.
func reconcileTeamContextContinuationTx(tx *gorm.DB, run *model.TeamRun) (bool, error) {
	if run.ContextContinuationID == "" || run.State != "awaiting_quiescence" {
		return false, nil
	}
	var row model.TeamContextContinuation
	if err := tx.Where("id = ? AND run_id = ?", run.ContextContinuationID, run.ID).First(&row).Error; err != nil {
		return true, err
	}
	if row.State != "pending_quiescence" || row.SourcePlanVersion != run.Version || row.TargetPlanVersion != run.Version+1 || row.CommittedReceiptID != run.InputSnapshotID {
		return true, teamContinuationConflict()
	}
	if _, err := readTeamContinuationObligations(row); err != nil {
		return true, err
	}
	if err := validateTeamDecompositionBatchRecordTx(tx, *run, row); err != nil {
		return true, err
	}
	var binding model.TeamWorkspaceBinding
	if err := tx.Where("id = ? AND latest_receipt_id = ?", run.BindingID, row.CommittedReceiptID).First(&binding).Error; err != nil {
		return true, teamContinuationConflict()
	}
	now := time.Now().Unix()
	changed := tx.Model(&model.TeamContextContinuation{}).Where("id = ? AND state = ?", row.ID, "pending_quiescence").Updates(map[string]any{"state": "planning", "updated_at": now})
	if changed.Error != nil {
		return true, changed.Error
	}
	if changed.RowsAffected != 1 {
		return true, teamContinuationConflict()
	}
	changed = tx.Model(&model.TeamRun{}).Where("id = ? AND version = ? AND worker_epoch = ? AND state = ? AND context_continuation_id = ?", run.ID, run.Version, run.WorkerEpoch, "awaiting_quiescence", row.ID).Updates(map[string]any{"version": row.TargetPlanVersion, "worker_epoch": run.WorkerEpoch + 1, "state": "planning", "next_action": "planner_resume_required", "next_check_at": now, "updated_at": now, "reserved_quota": run.ReservedQuota})
	if changed.Error != nil {
		return true, changed.Error
	}
	if changed.RowsAffected != 1 {
		return true, teamContinuationConflict()
	}
	run.Version, run.WorkerEpoch, run.State, run.NextAction = row.TargetPlanVersion, run.WorkerEpoch+1, "planning", "planner_resume_required"
	run.UpdatedAt, run.NextCheckAt = now, now
	return true, appendTeamRunEvent(tx, run, "context.continuation_planning", map[string]any{"continuation_id": row.ID, "version": run.Version, "context_receipt_id": row.CommittedReceiptID, "next_action": run.NextAction})
}

func planningTeamContextContinuationTx(tx *gorm.DB, run model.TeamRun) (*model.TeamContextContinuation, error) {
	if run.ContextContinuationID == "" {
		return nil, nil
	}
	var row model.TeamContextContinuation
	if err := tx.Where("id = ? AND run_id = ?", run.ContextContinuationID, run.ID).First(&row).Error; err != nil {
		return nil, err
	}
	if row.State == "accepted" {
		return nil, nil
	}
	if row.State != "planning" || row.TargetPlanVersion != run.Version || row.CommittedReceiptID != run.InputSnapshotID {
		return nil, teamContinuationConflict()
	}
	if err := validateTeamDecompositionBatchRecordTx(tx, run, row); err != nil {
		return nil, err
	}
	return &row, nil
}

func validateTeamContextContinuationPlanTx(tx *gorm.DB, run model.TeamRun, plan dto.TeamPlan) (*model.TeamContextContinuation, error) {
	row, err := planningTeamContextContinuationTx(tx, run)
	if err != nil {
		return nil, err
	}
	if row == nil {
		if plan.ContextContinuation != nil {
			return nil, teamContinuationConflict()
		}
		return nil, nil
	}
	claim := plan.ContextContinuation
	if claim == nil || claim.ID != row.ID || plan.Action == "respond" || plan.Action == "clarify" {
		return nil, teamContinuationConflict()
	}
	obligations, err := readTeamContinuationObligations(*row)
	if err != nil {
		return nil, err
	}
	tasks := map[string]dto.TeamPlannedTask{}
	for _, task := range plan.Tasks {
		tasks[task.TaskKey] = task
	}
	byID := map[string]model.TeamContextContinuationObligation{}
	for _, o := range obligations {
		byID[o.TaskID] = o
	}
	assigned := map[string]bool{}
	reassignedTargets := map[string]bool{}
	for _, review := range claim.Reviews {
		o, exists := byID[review.SourceTaskID]
		task, taskExists := tasks[review.ReviewTaskKey]
		if !exists || !taskExists || assigned[o.TaskID] || o.SubmissionState != "locally_committed" || task.RoleKey != o.AcceptanceOwner || !teamStringContains(task.InputRefs, "continuation:"+o.TaskID) {
			return nil, teamContinuationConflict()
		}
		if err = validateTeamSourceAcceptanceObligation(tx, run, task, o); err != nil {
			return nil, err
		}
		assigned[o.TaskID] = true
	}
	for _, replacement := range claim.Reassignments {
		o, exists := byID[replacement.SourceTaskID]
		task, taskExists := tasks[replacement.TaskKey]
		if !exists || !taskExists || assigned[o.TaskID] || reassignedTargets[replacement.TaskKey] || o.SubmissionState == "locally_committed" || task.RoleKey != o.RoleKey {
			return nil, teamContinuationConflict()
		}
		var source model.TeamTask
		if err = tx.Where("id = ? AND run_id = ?", o.TaskID, run.ID).First(&source).Error; err != nil {
			return nil, err
		}
		var spec dto.TeamPlannedTask
		specDigest, e := TeamJSONDigest([]byte(source.Specification))
		if e != nil || specDigest != o.SpecificationDigest || common.DecodeJsonStrict([]byte(source.Specification), &spec) != nil {
			return nil, teamContinuationConflict()
		}
		before, _ := common.Marshal([]any{spec.Goal, spec.AcceptanceCriteria, o.AcceptanceIDs, spec.ImageAcceptanceRules, spec.ContextOutputs})
		after, _ := common.Marshal([]any{task.Goal, task.AcceptanceCriteria, task.AcceptanceIDs, task.ImageAcceptanceRules, task.ContextOutputs})
		if !equalTeamVerificationJSON(before, after) {
			return nil, teamContinuationConflict()
		}
		var gaps []model.TeamGap
		if err = tx.Where("run_id = ? AND task_id = ? AND state = ?", run.ID, source.ID, "open").Find(&gaps).Error; err != nil {
			return nil, err
		}
		for _, gap := range gaps {
			// A gap belongs to the task where it was observed, but may require
			// another responsible role (for example assistant input repair).
			// Preserve that authority without forcing the replacement to claim it.
			assignments := 0
			for _, resolver := range plan.Tasks {
				for _, id := range resolver.ResolvesGapIDs {
					if id != gap.ID {
						continue
					}
					if resolver.RoleKey != gap.ResolutionOwner {
						return nil, teamContinuationConflict()
					}
					assignments++
				}
			}
			if assignments != 1 {
				return nil, teamContinuationConflict()
			}
		}
		assigned[o.TaskID] = true
		reassignedTargets[replacement.TaskKey] = true
	}
	if len(assigned) != len(obligations) {
		return nil, teamContinuationConflict()
	}
	if _, _, err = validateTeamDecompositionContinuationPlanTx(tx, run, row, plan); err != nil {
		return nil, err
	}
	return row, nil
}

func acceptTeamContextContinuationPlanTx(tx *gorm.DB, run model.TeamRun, plan dto.TeamPlan, candidateID string, ids map[string]string) error {
	row, err := validateTeamContextContinuationPlanTx(tx, run, plan)
	if err != nil || row == nil {
		return err
	}
	baseline, source, err := validateTeamDecompositionContinuationPlanTx(tx, run, row, plan)
	if err != nil {
		return err
	}
	if baseline != nil {
		for _, item := range baseline.Tasks {
			id := ids[item.TaskID]
			if id == "" {
				continue // The complete original blueprint owns later batches.
			}
			// The original source is accepted by its frozen reviewer. Depending
			// on that source (not the reviewer's own later report) avoids an
			// acceptance cycle with the plan's final assistant.
			if err = tx.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: id, DependsOnID: source.ID}).Error; err != nil {
				return err
			}
			if source.State != "succeeded" {
				if err = tx.Model(&model.TeamTask{}).Where("id = ? AND run_id = ?", id, run.ID).Updates(map[string]any{"state": "pending", "waiting_reason": "semantic_acceptance_required"}).Error; err != nil {
					return err
				}
			}
		}
	}
	bindings := []model.TeamContextContinuationReviewBinding{}
	for _, review := range plan.ContextContinuation.Reviews {
		id := ids[review.ReviewTaskKey]
		if id == "" {
			return teamContinuationConflict()
		}
		bindings = append(bindings, model.TeamContextContinuationReviewBinding{SourceTaskID: review.SourceTaskID, ReviewTaskID: id})
		if err = tx.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: id, DependsOnID: review.SourceTaskID}).Error; err != nil {
			return err
		}
	}
	for _, replacement := range plan.ContextContinuation.Reassignments {
		id := ids[replacement.TaskKey]
		if id == "" {
			return teamContinuationConflict()
		}
		bindings = append(bindings, model.TeamContextContinuationReviewBinding{SourceTaskID: replacement.SourceTaskID, ReplacementTaskID: id})
		if err = tx.Model(&model.TeamTask{}).Where("id = ? AND run_id = ? AND state NOT IN ?", replacement.SourceTaskID, run.ID, []string{"succeeded", "handed_off"}).Updates(map[string]any{"state": "canceled", "next_action": "continued_by_new_assignment", "waiting_reason": "", "next_check_at": 0}).Error; err != nil {
			return err
		}
		// This accepted continuation reached planning only after operation
		// quiescence. Close only the explicitly replaced original assignment;
		// delivered sources retained for review remain sent.
		if err = cancelTeamQuiescedDispatchesTx(tx, run, replacement.SourceTaskID); err != nil {
			return err
		}
	}
	body, err := common.Marshal(bindings)
	if err != nil {
		return err
	}
	changed := tx.Model(&model.TeamContextContinuation{}).Where("id = ? AND state = ?", row.ID, "planning").Updates(map[string]any{"state": "accepted", "accepted_candidate_id": candidateID, "review_bindings_json": string(body), "updated_at": time.Now().Unix()})
	if changed.Error != nil {
		return changed.Error
	}
	if changed.RowsAffected != 1 {
		return teamContinuationConflict()
	}
	return nil
}

// Only accepted, explicit mapping grants a current reviewer access to an old
// submission. This function does not alter the immutable source's version.
func authorizedTeamContinuationReview(tx *gorm.DB, run model.TeamRun, reviewTaskID, sourceTaskID string) (*model.TeamContextContinuationObligation, error) {
	if run.ContextContinuationID == "" {
		return nil, teamContinuationConflict()
	}
	var rows []model.TeamContextContinuation
	if err := tx.Where("run_id = ? AND target_plan_version = ? AND state = ?", run.ID, run.Version, "accepted").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		var bindings []model.TeamContextContinuationReviewBinding
		if common.DecodeJsonStrict([]byte(row.ReviewBindingsJSON), &bindings) != nil {
			return nil, teamContinuationConflict()
		}
		for _, binding := range bindings {
			if binding.SourceTaskID != sourceTaskID || binding.ReviewTaskID != reviewTaskID || binding.ReplacementTaskID != "" {
				continue
			}
			obligations, err := readTeamContinuationObligations(row)
			if err != nil {
				return nil, err
			}
			for _, o := range obligations {
				if o.TaskID == sourceTaskID && o.SubmissionState == "locally_committed" {
					return &o, nil
				}
			}
			return nil, teamContinuationConflict()
		}
	}
	return nil, teamContinuationConflict()
}
