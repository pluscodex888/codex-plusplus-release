package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamGapPlannerInstruction = `Open gaps are durable obligations. Each task may have resolves_gap_ids: [actual gap IDs assigned to that role]. The plan may have deferred_gap_ids: [actual gap IDs that genuinely require unavailable input]. Every open gap must occur in exactly one of these sets unless the whole plan is clarify/respond. Include the gap's actual missing input, responsibility, resume condition and independent acceptance in its task. For acceptance_failed repairs, copy the rejected source's frozen acceptance IDs, criteria, image and command rules, visual references and context outputs. Keep or narrow its write paths to the actual defective files; do not replace exact pixel checks with adaptation/readability checks or expand authority to unrelated directories. Preserve separately passed obligations and historical failures. An accepted repair task may resolve its assigned gaps; a report, reconnect or new plan cannot clear them. A needs_revision review routes work back through the assistant; do not leave blocked work unassigned. If new input is genuinely unavailable, clarify what is missing and retain the responsible owner. Never declare the project complete with an open gap.`

func validateTeamPlanGapAssignments(tx *gorm.DB, runID string, plan dto.TeamPlan) error {
	seen := map[string]bool{}
	for _, task := range plan.Tasks {
		if len(task.ResolvesGapIDs) > 32 {
			return teamProtocolError("team_gap_assignment_invalid", 422, "too many gap assignments")
		}
		for _, id := range task.ResolvesGapIDs {
			if !validTeamIdentifier(id) || seen[id] {
				return teamProtocolError("team_gap_assignment_invalid", 422, "duplicate or invalid gap assignment")
			}
			seen[id] = true
			var count int64
			if err := tx.Model(&model.TeamGap{}).Where("id = ? AND run_id = ? AND state = ? AND resolution_owner = ?", id, runID, "open", task.RoleKey).Count(&count).Error; err != nil {
				return err
			}
			if count != 1 {
				return teamProtocolError("team_gap_assignment_invalid", 422, "gap does not belong to this run or responsible role")
			}
			var gap model.TeamGap
			if err := tx.Where("id = ? AND run_id = ?", id, runID).First(&gap).Error; err != nil {
				return err
			}
			if gap.Kind == "acceptance_failed" {
				if err := validateTeamRejectedRepairContract(tx, runID, gap, task); err != nil {
					return err
				}
			}
		}
	}
	for _, id := range plan.DeferredGapIDs {
		if !validTeamIdentifier(id) || seen[id] {
			return teamProtocolError("team_gap_assignment_invalid", 422, "duplicate or invalid deferred gap")
		}
		seen[id] = true
		var count int64
		if err := tx.Model(&model.TeamGap{}).Where("id = ? AND run_id = ? AND state = ?", id, runID, "open").Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return teamProtocolError("team_gap_assignment_invalid", 422, "deferred gap does not belong to this run")
		}
	}
	if plan.Action != "clarify" && plan.Action != "respond" {
		var gaps []struct{ ID string }
		if err := tx.Model(&model.TeamGap{}).Select("id").Where("run_id = ? AND state = ?", runID, "open").Find(&gaps).Error; err != nil {
			return err
		}
		for _, gap := range gaps {
			if !seen[gap.ID] {
				return teamProtocolError("team_gap_assignment_missing", 422, "every open gap needs a resolution task or explicit deferral")
			}
		}
	}
	return nil
}

// A gap resolver may be a separate same-role task, not the original task's
// continuation replacement. Validate its own contract here; the outer
// continuation check alone cannot protect that independently assigned resolver.
func loadTeamRejectedRepairContract(tx *gorm.DB, runID string, gap model.TeamGap) (dto.TeamPlannedTask, error) {
	var spec dto.TeamPlannedTask
	var source model.TeamTask
	if err := tx.Where("run_id = ? AND id = ?", runID, gap.TaskID).First(&source).Error; err != nil {
		return spec, err
	}
	var submission model.TeamRoleSubmission
	if err := tx.Where("run_id = ? AND task_id = ? AND state = ?", runID, source.ID, "needs_revision").First(&submission).Error; err != nil {
		return spec, err
	}
	var row model.TeamRoleBundleRecord
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ?", submission.BundleID, runID, source.ID).First(&row).Error; err != nil {
		return spec, err
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return spec, err
	}
	if err = common.DecodeJsonStrict([]byte(source.Specification), &spec); err != nil {
		return spec, err
	}
	spec.AcceptanceIDs, spec.AcceptanceCriteria, spec.WritePaths = bundle.AcceptanceIDs, bundle.AcceptanceCriteria, bundle.WritePaths
	return spec, nil
}

func validateTeamRejectedRepairContract(tx *gorm.DB, runID string, gap model.TeamGap, repair dto.TeamPlannedTask) error {
	spec, err := loadTeamRejectedRepairContract(tx, runID, gap)
	if err != nil {
		return err
	}
	before, err := common.Marshal([]any{spec.AcceptanceIDs, spec.AcceptanceCriteria, spec.ImageAcceptanceRules, spec.CommandAcceptanceRules, spec.VisualDesignRefs, spec.ContextOutputs})
	if err != nil {
		return err
	}
	after, err := common.Marshal([]any{repair.AcceptanceIDs, repair.AcceptanceCriteria, repair.ImageAcceptanceRules, repair.CommandAcceptanceRules, repair.VisualDesignRefs, repair.ContextOutputs})
	if err != nil {
		return err
	}
	if !equalTeamVerificationJSON(before, after) {
		return teamProtocolError("team_repair_contract_invalid", 422, "repair must preserve the rejected source's frozen acceptance IDs, criteria, rules, visual references and outputs")
	}
	for _, path := range repair.WritePaths {
		if path != "." && !validTeamVerificationPath(path) {
			return teamProtocolError("team_repair_scope_invalid", 422, "repair write path must be a safe relative path")
		}
		covered := false
		for _, root := range spec.WritePaths {
			if root == "." || path == root || strings.HasPrefix(path, root+"/") {
				covered = true
				break
			}
		}
		if !covered {
			return teamProtocolError("team_repair_scope_invalid", 422, "repair may narrow but not expand the rejected source's write scope")
		}
	}
	return nil
}

// Planner-only compact contracts: the assistant receives the same values the
// assignment validator enforces, without copying evidence bodies into polling.
func projectTeamRejectedRepairContracts(tx *gorm.DB, runID string) ([]map[string]any, error) {
	var gaps []model.TeamGap
	if err := tx.Where("run_id = ? AND state = ? AND kind = ?", runID, "open", "acceptance_failed").Order("id").Find(&gaps).Error; err != nil {
		return nil, err
	}
	contracts := make([]map[string]any, 0, len(gaps))
	for _, gap := range gaps {
		spec, err := loadTeamRejectedRepairContract(tx, runID, gap)
		if err != nil {
			return nil, err
		}
		contracts = append(contracts, map[string]any{"gap_id": gap.ID, "source_task_id": gap.TaskID, "responsible_role": gap.ResolutionOwner,
			"acceptance_ids": spec.AcceptanceIDs, "acceptance_criteria": spec.AcceptanceCriteria, "image_acceptance_rules": spec.ImageAcceptanceRules,
			"command_acceptance_rules": spec.CommandAcceptanceRules, "visual_design_refs": spec.VisualDesignRefs, "context_outputs": spec.ContextOutputs,
			"maximum_write_paths": spec.WritePaths, "policy": "preserve acceptance; narrow writes; independently review before resolving"})
	}
	return contracts, nil
}

func assignTeamResolutionTasks(tx *gorm.DB, run model.TeamRun, plan dto.TeamPlan, ids map[string]string) error {
	if err := validateTeamPlanGapAssignments(tx, run.ID, plan); err != nil {
		return err
	}
	for _, task := range plan.Tasks {
		for _, id := range task.ResolvesGapIDs {
			if err := tx.Model(&model.TeamGap{}).Where("id = ? AND run_id = ? AND state = ?", id, run.ID, "open").Updates(map[string]any{"resolution_task_id": ids[task.TaskKey], "next_action": "execute_assigned_resolution", "next_check_at": time.Now().Unix() + 30}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveTeamAcceptedGaps(tx *gorm.DB, run model.TeamRun, task model.TeamTask, acceptance model.TeamSemanticAcceptance) error {
	var spec dto.TeamPlannedTask
	if err := common.DecodeJsonStrict([]byte(task.Specification), &spec); err != nil {
		return err
	}
	for _, id := range spec.ResolvesGapIDs {
		var recorded model.TeamGap
		if err := tx.Where("id = ? AND run_id = ?", id, run.ID).First(&recorded).Error; err != nil {
			return err
		}
		if recorded.Kind == teamPlannedAcceptanceGap && recorded.State == "resolved" && recorded.ResolutionOwner == task.RoleKey && recorded.ResolutionTaskID == task.ID && recorded.ResolutionAcceptanceID != "" {
			// A continuation reviewer may both review the retained source and
			// deliver its own report. Its real source-review decision already
			// discharged this obligation; accepting its own report is separate.
			var decision model.TeamSemanticAcceptance
			if err := tx.Where("id = ? AND run_id = ? AND review_task_id = ?", recorded.ResolutionAcceptanceID, run.ID, task.ID).First(&decision).Error; err != nil {
				return err
			}
			var source model.TeamRoleSubmission
			if err := tx.Where("id = ? AND run_id = ? AND task_id = ?", decision.SubmissionID, run.ID, recorded.TaskID).First(&source).Error; err != nil {
				return err
			}
			if decision.Decision != "accept" && decision.Decision != "needs_revision" {
				return teamProtocolError("team_gap_assignment_invalid", 409, "review obligation has no actual decision")
			}
			continue
		}
		changed := tx.Model(&model.TeamGap{}).Where("id = ? AND run_id = ? AND state = ? AND resolution_owner = ? AND resolution_task_id = ?", id, run.ID, "open", task.RoleKey, task.ID).Updates(map[string]any{"state": "resolved", "resolution_acceptance_id": acceptance.ID, "resolved_at": acceptance.CreatedAt, "updated_at": acceptance.CreatedAt, "next_action": "none", "next_check_at": 0})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamProtocolError("team_gap_assignment_invalid", 409, "accepted repair no longer owns this gap")
		}
	}
	if len(spec.ResolvesGapIDs) > 0 && run.ContextContinuationID != "" {
		return restoreTeamContinuationReviewAfterRepair(tx, run, spec.ResolvesGapIDs)
	}
	return nil
}

type TeamCoordinatorResult struct {
	State   string `json:"state"`
	Version int64  `json:"version"`
	Reason  string `json:"reason"`
}

// ReplanForOpenGaps consumes actual persisted gaps, never client/model counters.
// It fences the old assignment first; the ordinary quiescence path reconciles
// its real operations before the authenticated caller can enqueue a new plan.
func (s TeamRunService) ReplanForOpenGaps(ctx context.Context, owner TeamOwner, runID string) (*TeamCoordinatorResult, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if run.WorkstreamKind == "intake" {
		return &TeamCoordinatorResult{State: run.State, Version: run.Version, Reason: "assistant_side_request_owned"}, nil
	}
	if run.State != "running" {
		return &TeamCoordinatorResult{State: run.State, Version: run.Version, Reason: "no_transition"}, nil
	}
	var gaps []model.TeamGap
	if err = s.DB.WithContext(ctx).Where("run_id = ? AND state = ?", runID, "open").Order("id").Find(&gaps).Error; err != nil {
		return nil, err
	}
	if len(gaps) == 0 {
		return &TeamCoordinatorResult{State: run.State, Version: run.Version, Reason: "no_open_gaps"}, nil
	}
	// An assigned repair with executable work is already owned. Do not fence
	// it merely because the gap stays open until independent acceptance.
	activePlannedReviews := 0
	for _, gap := range gaps {
		if gap.ResolutionTaskID == "" {
			continue
		}
		var active int64
		if err = s.DB.WithContext(ctx).Model(&model.TeamTask{}).Where("id = ? AND run_id = ? AND plan_version = ? AND state IN ?", gap.ResolutionTaskID, runID, run.Version, []string{"ready", "pending", "running", "waiting_tool", "awaiting_client_commit", "handed_off"}).Count(&active).Error; err != nil {
			return nil, err
		}
		if active > 0 {
			if gap.Kind == teamPlannedAcceptanceGap {
				activePlannedReviews++
				continue
			}
			return &TeamCoordinatorResult{State: run.State, Version: run.Version, Reason: "resolution_in_progress"}, nil
		}
	}
	if activePlannedReviews == len(gaps) {
		return &TeamCoordinatorResult{State: run.State, Version: run.Version, Reason: "resolution_in_progress"}, nil
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	var envelope dto.TeamContextEnvelope
	if err = common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope); err != nil {
		return nil, err
	}
	// Handoff revisions/task names are coordinator bookkeeping, not progress.
	causes := make([]string, 0, len(gaps))
	ids := make([]string, 0, len(gaps))
	for _, gap := range gaps {
		body, e := common.Marshal([]any{gap.Kind, string(gap.MissingItem), gap.ResolutionOwner, string(gap.ResumeCondition)})
		if e != nil {
			return nil, e
		}
		causes = append(causes, string(body))
		ids = append(ids, gap.ID)
	}
	sort.Strings(causes)
	unique := causes[:0]
	for _, cause := range causes {
		if len(unique) == 0 || unique[len(unique)-1] != cause {
			unique = append(unique, cause)
		}
	}
	var accepted []struct {
		ID           string
		ResultDigest string
	}
	if err = s.DB.WithContext(ctx).Model(&model.TeamTask{}).Select("id, result_digest").Where("run_id = ? AND state = ?", runID, "succeeded").Order("id").Find(&accepted).Error; err != nil {
		return nil, err
	}
	body, err := common.Marshal(map[string]any{"turn": run.LatestTurnID, "causes": unique, "constraints": envelope.Constraints, "files": envelope.FileContext, "workspace": envelope.WorkspaceManifest, "accepted": accepted})
	if err != nil {
		return nil, err
	}
	fingerprint, err := TeamJSONDigest(body)
	if err != nil {
		return nil, err
	}
	result := &TeamCoordinatorResult{}
	err = teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		var current model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, run.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		if current.State != "running" || current.Version != run.Version || current.InputSnapshotID != run.InputSnapshotID {
			return teamProtocolError("team_run_conflict", 409, "run changed before coordinator transition")
		}
		var count int64
		if e := tx.Model(&model.TeamGap{}).Where("run_id = ? AND state = ?", runID, "open").Count(&count).Error; e != nil {
			return e
		}
		if int(count) != len(ids) {
			return teamProtocolError("team_gap_conflict", 409, "open gaps changed before planning")
		}
		if e := tx.Model(&model.TeamGap{}).Where("id IN ? AND run_id = ? AND state = ?", ids, runID, "open").Count(&count).Error; e != nil {
			return e
		}
		if int(count) != len(ids) {
			return teamProtocolError("team_gap_conflict", 409, "open gaps changed before planning")
		}
		// Do not discard work that can still proceed. The active reviewer may
		// finish its evidence/report before coordination fences it.
		if e := teamOrdinarySteps(tx, current).Where("run_id = ? AND state IN ?", runID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamProtocolError("team_operations_pending", 409, "model operations must settle before gap coordination")
		}
		if e := tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", runID, []string{"admitted", "unknown"}).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamProtocolError("team_operations_pending", 409, "tool operations must settle before gap coordination")
		}
		if e := tx.Model(&model.TeamHandoffCandidate{}).Where("run_id = ? AND run_version = ? AND state = ?", runID, current.Version, "proposed").Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamProtocolError("team_handoff_pending", 409, "local handoff must settle before gap coordination")
		}
		if e := tx.Model(&model.TeamCoordinatorTransition{}).Where("run_id = ? AND fingerprint = ?", runID, fingerprint).Count(&count).Error; e != nil {
			return e
		}
		reason := "gap_replan"
		continuationQueued := false
		if count > 0 || current.StartedModelSteps >= current.MaxModelSteps || current.SettledQuota+current.ReservedQuota >= current.MaxCostQuota {
			reason = "gap_requires_new_evidence_or_budget"
			current.State = "awaiting_user"
		} else {
			transition := model.TeamCoordinatorTransition{ID: common.GetUUID(), RunID: runID, Fingerprint: fingerprint, FromVersion: current.Version, ToVersion: current.Version + 1, CauseJSON: model.TeamDocument(body), CreatedAt: time.Now().Unix()}
			if e := tx.Create(&transition).Error; e != nil {
				return e
			}
			// A first gap can arrive after an ordinary delivery, without any
			// document registration. Preserve that source's independent review
			// obligation as well. Count the task first: a missing/corrupt
			// submission must conflict inside the queue, never select the old
			// cancellation path by disappearing from a join.
			var delivered int64
			if e := tx.Model(&model.TeamTask{}).Where("run_id = ? AND state NOT IN ? AND (state = ? OR result_digest <> ?)", runID, []string{"succeeded", "canceled", "failed"}, "handed_off", "").Count(&delivered).Error; e != nil {
				return e
			}
			if current.ContextContinuationID != "" || delivered > 0 {
				var candidate model.TeamHandoffCandidate
				if e := tx.Where("id = ? AND run_id = ?", current.AcceptedCandidateID, current.ID).First(&candidate).Error; e != nil {
					return e
				}
				if e := queueTeamContextContinuationTx(tx, &current, candidate, envelope, envelope, transition); e != nil {
					return e
				}
				continuationQueued = true
			}
			current.State = "awaiting_quiescence"
		}
		if !continuationQueued {
			current.Version++
			current.WorkerEpoch++
		}
		current.UpdatedAt = time.Now().Unix()
		if e := tx.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", runID, "active").Update("state", "revoked").Error; e != nil {
			return e
		}
		if e := tx.Model(&model.TeamTask{}).Where("run_id = ? AND state NOT IN ?", runID, []string{"succeeded", "failed", "canceled"}).Updates(map[string]any{"next_action": "coordinator_replan", "waiting_reason": reason, "next_check_at": time.Now().Unix() + 30}).Error; e != nil {
			return e
		}
		if e := tx.Save(&current).Error; e != nil {
			return e
		}
		result.State, result.Version, result.Reason = current.State, current.Version, reason
		return appendTeamRunEvent(tx, &current, "coordinator.gaps", map[string]any{"state": current.State, "reason": reason, "gap_ids": ids})
	})
	return result, err
}

// Stable, explicit projection consumed by the planner and the authenticated
// client. Large evidence bodies are not copied into every status poll.
func projectTeamGaps(gaps []model.TeamGap) []map[string]any {
	result := make([]map[string]any, 0, len(gaps))
	for _, gap := range gaps {
		result = append(result, map[string]any{"id": gap.ID, "task_id": gap.TaskID, "kind": gap.Kind, "missing_item": string(gap.MissingItem), "impact": string(gap.Impact), "coordinator_role": gap.CoordinatorRole, "resolution_owner": gap.ResolutionOwner, "acceptance_owner": gap.AcceptanceOwner, "next_action": string(gap.NextAction), "resume_condition": string(gap.ResumeCondition), "resolution_task_id": gap.ResolutionTaskID, "state": gap.State})
	}
	return result
}

func (s TeamRunService) OpenGapProjection(ctx context.Context, owner TeamOwner, runID string) ([]map[string]any, error) {
	if _, err := s.Read(ctx, owner, runID); err != nil {
		return nil, err
	}
	var gaps []model.TeamGap
	if err := s.DB.WithContext(ctx).Where("run_id = ? AND state = ?", runID, "open").Order("created_at,id").Find(&gaps).Error; err != nil {
		return nil, err
	}
	return projectTeamGaps(gaps), nil
}
