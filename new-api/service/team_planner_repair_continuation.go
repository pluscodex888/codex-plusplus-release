package service

import (
	"encoding/json"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// A correction may retain historical effects only through the same committed
// continuation frozen in its parent. It creates no task, grant or handoff and
// does not relax the ordinary validation/ACK of the eventual corrected plan.
func validateTeamPlannerRepairHistoryTx(tx *gorm.DB, run model.TeamRun, view map[string]json.RawMessage) error {
	denied := teamProtocolError("team_planner_repair_denied", 409, "planner correction history or continuation changed")
	frozen, present := view["context_continuation"]
	if !present {
		if run.ContextContinuationID != "" {
			return denied
		}
		for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamHandoffCandidate{}, &model.TeamDispatchRecord{}} {
			var count int64
			if err := tx.Model(table).Where("run_id = ?", run.ID).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return denied
			}
		}
		return nil
	}
	row, err := planningTeamContextContinuationTx(tx, run)
	if err != nil {
		return err
	}
	if row == nil || row.SourcePlanVersion >= run.Version || row.AcceptedCandidateID != "" {
		return denied
	}
	obligations, err := readTeamContinuationObligations(*row)
	if err != nil {
		return err
	}
	var tasks []model.TeamTask
	if err := tx.Where("run_id = ?", run.ID).Order("plan_version, task_key").Find(&tasks).Error; err != nil {
		return err
	}
	specs := map[string]json.RawMessage{}
	byID := map[string]model.TeamTask{}
	progress := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		if task.PlanVersion >= run.Version {
			return denied
		}
		specs[task.ID] = json.RawMessage(task.Specification)
		byID[task.ID] = task
		progress = append(progress, map[string]any{"task_id": task.ID, "task_key": task.TaskKey, "role_key": task.RoleKey, "purpose": task.Purpose, "state": task.State, "result_digest": task.ResultDigest, "handoff_failure_count": task.HandoffFailureCount, "expert_diagnosis_recommended": task.HandoffFailureCount >= 3})
	}
	current, err := common.Marshal(map[string]any{"id": row.ID, "trigger_kind": row.TriggerKind, "trigger_candidate_id": row.TriggerCandidateID, "context_receipt_id": row.CommittedReceiptID, "registry_digest": row.RegistryDigest, "obligations": obligations, "source_specifications": specs})
	if err != nil {
		return err
	}
	progressJSON, err := common.Marshal(progress)
	if err != nil {
		return err
	}
	if !equalTeamVerificationJSON(frozen, current) || !equalTeamVerificationJSON(view["progress"], progressJSON) {
		return teamProtocolError("team_planner_repair_denied", 409, "planner continuation projection changed")
	}
	delivered := map[string]bool{}
	for _, obligation := range obligations {
		task, exists := byID[obligation.TaskID]
		digest, err := TeamJSONDigest([]byte(task.Specification))
		// Registration can freeze the obligation before the same ACK closes
		// the source gap. Prepare's frozen progress above must already contain
		// handed_off; this exception cannot admit a state change after Prepare.
		stateMatches := task.State == obligation.TaskState || obligation.TaskState == "blocked" && task.State == "handed_off" && obligation.SubmissionState == "locally_committed"
		if !exists || err != nil || digest != obligation.SpecificationDigest || task.PlanVersion != obligation.SourcePlanVersion || !stateMatches || task.RoleKey != obligation.RoleKey || task.AcceptanceOwner != obligation.AcceptanceOwner {
			return teamProtocolError("team_planner_repair_denied", 409, "planner continuation source task changed")
		}
		if obligation.SourceBundleID != "" {
			var record model.TeamRoleBundleRecord
			if err := tx.Where("id = ? AND run_id = ? AND task_id = ?", obligation.SourceBundleID, run.ID, task.ID).First(&record).Error; err != nil {
				return err
			}
			bundle, err := decodeTeamRoleBundle(record)
			if err != nil || record.Digest != obligation.SourceBundleDigest || record.RunVersion != task.PlanVersion || !sameTeamImageCheckSet(bundle.AcceptanceIDs, obligation.AcceptanceIDs) {
				return teamProtocolError("team_planner_repair_denied", 409, "planner continuation source bundle changed")
			}
		}
		var submissions []model.TeamRoleSubmission
		if err := tx.Where("run_id = ? AND task_id = ?", run.ID, task.ID).Find(&submissions).Error; err != nil {
			return err
		}
		if obligation.SubmissionID == "" {
			if len(submissions) != 0 || task.ResultDigest != "" {
				return denied
			}
			continue
		}
		if len(submissions) != 1 {
			return denied
		}
		submission := submissions[0]
		resultDigest, err := TeamJSONDigest([]byte(submission.ResultJSON))
		if err != nil || submission.ID != obligation.SubmissionID || submission.State != obligation.SubmissionState || submission.BundleID != obligation.SourceBundleID || resultDigest != obligation.ResultDigest || submission.ResultDigest != resultDigest || task.ResultDigest != resultDigest {
			return teamProtocolError("team_planner_repair_denied", 409, "planner continuation source submission changed")
		}
		delivered[task.ID] = submission.State == "locally_committed"
	}
	steps, pending, err := readTeamOperationQuiescenceTx(tx, run.ID)
	if err != nil {
		return err
	}
	if pending || len(steps) != 0 || run.ReservedQuota != 0 {
		return denied
	}
	// A dispatch remains sent until semantic acceptance. A committed delivery
	// awaiting its independent review is therefore not an active network send.
	// Require its exact old assignment and revoked grant, leaving sent intact.
	var dispatches []model.TeamDispatchRecord
	if err := tx.Where("run_id = ? AND state IN ?", run.ID, []string{TeamDispatchPending, TeamDispatchLeased, TeamDispatchSent}).Find(&dispatches).Error; err != nil {
		return err
	}
	for _, dispatch := range dispatches {
		task, exists := byID[dispatch.TaskID]
		if !exists || !delivered[task.ID] || dispatch.State != TeamDispatchSent || dispatch.OwnerKey != run.OwnerKey || dispatch.UserID != run.UserID || dispatch.AnswerUserID != run.AnswerUserID || dispatch.SessionID != run.SessionID || dispatch.WorkspaceEpoch != run.WorkspaceEpoch || dispatch.RunVersion != task.PlanVersion || dispatch.WorkerEpoch != task.WorkerEpoch || dispatch.TaskRevision != task.Version-1 {
			return teamProtocolError("team_planner_repair_denied", 409, "planner continuation dispatch binding changed")
		}
		var grants int64
		if err := tx.Model(&model.TeamGrant{}).Where("dispatch_id = ? AND run_id = ? AND task_id = ? AND run_version = ? AND worker_epoch = ? AND state = ?", dispatch.ID, run.ID, task.ID, dispatch.RunVersion, dispatch.WorkerEpoch, "revoked").Count(&grants).Error; err != nil {
			return err
		}
		if grants == 0 {
			return denied
		}
	}
	// Quiescence cannot be inferred merely from an old plan version.
	for _, query := range []*gorm.DB{
		tx.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", run.ID, "active"),
		tx.Model(&model.TeamHandoffCandidate{}).Where("run_id = ? AND (run_version >= ? OR state = ?)", run.ID, run.Version, "pending"),
	} {
		var count int64
		if err := query.Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return denied
		}
	}
	return nil
}

// Report all proven frozen-source differences in the one correction rather
// than spending that correction on ID syntax and rejecting changed goals next.
// These diagnostics never copy fields into, or accept, the model's plan.
func teamPlannerContinuationDiagnostics(plan dto.TeamPlan, raw json.RawMessage) []teamPlannerDiagnostic {
	var frozen struct {
		ID             string                                    `json:"id"`
		Obligations    []model.TeamContextContinuationObligation `json:"obligations"`
		Specifications map[string]dto.TeamPlannedTask            `json:"source_specifications"`
	}
	if len(raw) == 0 || common.Unmarshal(raw, &frozen) != nil || plan.ContextContinuation == nil || plan.ContextContinuation.ID != frozen.ID {
		return nil
	}
	result := []teamPlannerDiagnostic{}
	for _, assignment := range plan.ContextContinuation.Reassignments {
		source, exists := frozen.Specifications[assignment.SourceTaskID]
		if !exists {
			continue
		}
		var obligation *model.TeamContextContinuationObligation
		for i := range frozen.Obligations {
			if frozen.Obligations[i].TaskID == assignment.SourceTaskID {
				obligation = &frozen.Obligations[i]
			}
		}
		if obligation == nil || obligation.SubmissionState == "locally_committed" {
			continue
		}
		for i, task := range plan.Tasks {
			if task.TaskKey != assignment.TaskKey {
				continue
			}
			for _, field := range []struct {
				name          string
				before, after any
			}{
				{"goal", source.Goal, task.Goal},
				{"acceptance_criteria", source.AcceptanceCriteria, task.AcceptanceCriteria},
				{"acceptance_ids", obligation.AcceptanceIDs, task.AcceptanceIDs},
				{"image_acceptance_rules", source.ImageAcceptanceRules, task.ImageAcceptanceRules},
				{"context_outputs", source.ContextOutputs, task.ContextOutputs},
			} {
				before, e1 := common.Marshal(field.before)
				after, e2 := common.Marshal(field.after)
				if e1 == nil && e2 == nil && !equalTeamVerificationJSON(before, after) && len(result) < 8 {
					result = append(result, teamPlannerDiagnostic{Path: fmt.Sprintf("$.tasks[%d].%s", i, field.name), Reason: "continuation_requires_original_" + field.name})
				}
			}
		}
	}
	return result
}
