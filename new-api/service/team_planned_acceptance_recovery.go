package service

import (
	"context"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RestoreCommittedPlannedAcceptance is an internal maintenance continuation,
// never a report rewrite or client/model permission. It repairs only a committed
// delivery whose sole blockers are misclassified, already assigned reviews.
// The caller must first explicitly reconcile and authorize the unsent planner.
func (s TeamRunService) RestoreCommittedPlannedAcceptance(ctx context.Context, owner TeamOwner, runID, submissionID, resultDigest, recoveryID string) error {
	denied := teamProtocolError("team_planned_acceptance_recovery_invalid", 409, "committed delivery does not match the authorized review recovery")
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return err
	}
	if !validTeamIdentifier(recoveryID) || !teamSHA256Digest(resultDigest) {
		return denied
	}
	var original model.TeamRoleSubmission
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", submissionID, runID).First(&original).Error; err != nil {
		return err
	}
	var source model.TeamTask
	var frozen model.TeamRoleBundleRecord
	var step model.TeamModelStep
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", original.TaskID, runID).First(&source).Error; err != nil {
		return err
	}
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND task_id = ?", original.BundleID, runID, source.ID).First(&frozen).Error; err != nil {
		return err
	}
	bundle, err := decodeTeamRoleBundle(frozen)
	if err != nil {
		return err
	}
	var report dto.TeamRoleResult
	digest, err := TeamJSONDigest([]byte(original.ResultJSON))
	if err != nil || digest != resultDigest || original.ResultDigest != digest || common.DecodeJsonStrict([]byte(original.ResultJSON), &report) != nil || report.Outcome != "delivered" || report.NextRecipient != source.AcceptanceOwner || len(report.RemainingWork) == 0 || len(report.Gaps) != 0 {
		return denied
	}
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND task_id = ?", original.ModelStepID, runID, source.ID).First(&step).Error; err != nil {
		return err
	}
	if err = validateTeamCompletedStep(s.DB.WithContext(ctx), step); err != nil {
		return err
	}
	if err = validateTeamRoleTerminal(s.DB.WithContext(ctx), *run, source, *bundle, step, []byte(original.ResultJSON)); err != nil {
		return err
	}
	versions, err := teamEvidenceVersions(s.DB.WithContext(ctx), source.ID)
	if err != nil {
		return err
	}
	facts, err := teamRoleFacts(s.DB.WithContext(ctx), source, *bundle)
	if err != nil {
		return err
	}
	if _, err = ValidateTeamRoleResult(*bundle, report, facts); err != nil {
		return err
	}
	return teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		var current model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, run.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		marker, e := readPlannerUnsentResume(tx, current)
		if e != nil || marker == nil || marker.RecoveryID != recoveryID || current.State != "planning" {
			return denied
		}
		continuation, e := planningTeamContextContinuationTx(tx, current)
		if e != nil || continuation == nil || continuation.TriggerKind != "gap_replan" || continuation.SourcePlanVersion != source.PlanVersion {
			return denied
		}
		obligations, e := readTeamContinuationObligations(*continuation)
		if e != nil {
			return e
		}
		matched := false
		for _, obligation := range obligations {
			matched = matched || obligation.TaskID == source.ID && obligation.SubmissionID == original.ID && obligation.ResultDigest == resultDigest && obligation.SubmissionState == "locally_committed" && obligation.SourceBundleID == frozen.ID && obligation.SourceBundleDigest == frozen.Digest && obligation.AcceptanceOwner == source.AcceptanceOwner
		}
		if !matched {
			return denied
		}
		var task model.TeamTask
		var submission model.TeamRoleSubmission
		var candidate model.TeamHandoffCandidate
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", source.ID, runID).First(&task).Error; e != nil {
			return e
		}
		if e = tx.Where("id = ? AND run_id = ?", submissionID, runID).First(&submission).Error; e != nil {
			return e
		}
		if e = tx.Where("id = ? AND run_id = ? AND task_id = ?", submission.CandidateID, runID, task.ID).First(&candidate).Error; e != nil {
			return e
		}
		if submission.State != "locally_committed" || submission.ResultJSON != original.ResultJSON || submission.ResultDigest != resultDigest || submission.ModelStepID != step.ID || submission.BundleID != frozen.ID || task.Specification != source.Specification || task.ResultDigest != resultDigest || task.AcceptanceOwner != source.AcceptanceOwner || task.PlanVersion != source.PlanVersion || task.State != "blocked" && task.State != "handed_off" || candidate.State != "accepted" || candidate.CommittedReceiptID != continuation.CommittedReceiptID {
			return denied
		}
		if e = validateTeamEvidenceVersions(tx, source.ID, versions); e != nil {
			return e
		}
		var active int64
		if e = tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", runID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&active).Error; e != nil {
			return e
		}
		if active != 0 {
			return denied
		}
		var gaps []model.TeamGap
		if e = tx.Where("run_id = ? AND task_id = ? AND state = ?", runID, task.ID, "open").Find(&gaps).Error; e != nil {
			return e
		}
		if len(gaps) != len(report.RemainingWork) {
			return denied
		}
		// This is an in-memory view of the original accepted graph, not a write
		// to the Run version/epoch or any original frozen bundle.
		originalPlan := current
		originalPlan.Version = task.PlanVersion
		changed := false
		for i, work := range report.RemainingWork {
			review, e := plannedTeamAcceptanceTask(tx, originalPlan, task, report, work)
			if e != nil || review == nil {
				return denied
			}
			var found *model.TeamGap
			for j := range gaps {
				if gaps[j].GapKey == "remaining:"+strconv.Itoa(i) {
					found = &gaps[j]
				}
			}
			if found == nil || found.MissingItem != model.TeamDocument(work.Description) || found.NextAction != model.TeamDocument(work.NextAction) || found.Kind != "remaining_work" && found.Kind != teamPlannedAcceptanceGap || found.ResolutionAcceptanceID != "" || found.ResolvedAt != 0 || found.ResolutionTaskID != "" && found.ResolutionTaskID != review.ID {
				return denied
			}
			if found.Kind == teamPlannedAcceptanceGap && found.ResolutionTaskID == review.ID && found.ResolutionOwner == review.RoleKey {
				continue
			}
			changed = true
			if e = tx.Model(&model.TeamGap{}).Where("id = ? AND state = ?", found.ID, "open").Updates(map[string]any{"kind": teamPlannedAcceptanceGap, "resolution_owner": review.RoleKey, "resolution_task_id": review.ID, "updated_at": time.Now().Unix()}).Error; e != nil {
				return e
			}
		}
		if !changed && task.State == "handed_off" {
			return nil
		}
		priorState := task.State
		if e = tx.Model(&task).Updates(map[string]any{"state": "handed_off", "next_action": "obtain_semantic_acceptance", "waiting_reason": "semantic_acceptance_required", "updated_at": time.Now().Unix()}).Error; e != nil {
			return e
		}
		return persistTeamRunEventTx(tx, &current, "handoff.planned_acceptance_restored", map[string]any{"recovery_id": recoveryID, "submission_id": submissionID, "result_digest": resultDigest, "source_task_id": source.ID, "source_plan_version": source.PlanVersion, "continuation_id": continuation.ID, "prior_task_state": priorState, "prior_gaps": gaps, "model_requests": 0})
	})
}
