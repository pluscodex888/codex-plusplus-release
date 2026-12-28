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

// Completion consumes the finalizer's delivered result and existing independent
// reviews. It never issues a grant, repeats tests or asks for a self-review.
func (s TeamRunService) ReconcileCommittedAssistantCompletion(ctx context.Context, owner TeamOwner, runID string) (*model.TeamHandoffCandidate, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if run.State != "running" {
		return nil, nil
	}
	var prior model.TeamHandoffCandidate
	if e := s.DB.WithContext(ctx).Where("run_id = ? AND run_version = ? AND kind = ? AND state = ?", run.ID, run.Version, "project_result", "proposed").First(&prior).Error; e == nil {
		return &prior, nil
	} else if !errors.Is(e, gorm.ErrRecordNotFound) {
		return nil, e
	}
	var tasks []model.TeamTask
	if err = s.DB.WithContext(ctx).Where("run_id = ? AND plan_version = ? AND role_key = ? AND state = ?", runID, run.Version, model.TeamRoleAssistant, "handed_off").Find(&tasks).Error; err != nil {
		return nil, err
	}
	var final *model.TeamTask
	for i := range tasks {
		var spec dto.TeamPlannedTask
		if common.DecodeJsonStrict([]byte(tasks[i].Specification), &spec) != nil {
			return nil, teamProtocolError("team_project_not_ready", 409, "finalizer specification is invalid")
		}
		if spec.ActivityKind != "handoff" {
			continue
		}
		if final != nil {
			return nil, teamProtocolError("team_project_not_ready", 409, "project has multiple finalizers")
		}
		final = &tasks[i]
	}
	if final == nil {
		return nil, nil
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, final.ID)
	if err != nil {
		return nil, err
	}
	var review model.TeamSemanticAcceptance
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, run.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		var task model.TeamTask
		if e := tx.Where("id = ? AND run_id = ?", final.ID, runID).First(&task).Error; e != nil {
			return e
		}
		if e := prepared.ValidateLocked(tx, current, task); e != nil {
			return e
		}
		if e := validateTeamCommittedFinalReport(tx, current, task); e != nil {
			return e
		}
		facts, _, e := teamAssistantAcceptedReportEvidence(tx, task, prepared.Bundle)
		if e != nil {
			return e
		}
		if len(facts) == 0 {
			return teamProtocolError("team_project_not_ready", 409, "finalizer has no accepted independent evidence")
		}
		if e = tx.Where("run_id = ? AND review_task_id = ? AND decision = ?", runID, task.ID, "accept").Order("created_at DESC, id DESC").First(&review).Error; e != nil {
			return e
		}
		return resolveTeamAcceptedReplacementEvidenceGaps(tx, &current, task, prepared.Bundle)
	})
	if err != nil {
		return nil, err
	}
	return s.ProposeProjectCompletion(ctx, owner, runID, final.ID, review.ModelStepID)
}

func validateTeamCommittedFinalReport(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	denied := teamProtocolError("team_project_not_ready", 409, "final assistant report is not durably committed")
	if run.State != "running" || task.State != "handed_off" || task.RoleKey != model.TeamRoleAssistant || task.PlanVersion != run.Version {
		return denied
	}
	var submission model.TeamRoleSubmission
	if err := tx.Where("run_id = ? AND task_id = ? AND state = ? AND result_digest = ?", run.ID, task.ID, "locally_committed", task.ResultDigest).First(&submission).Error; err != nil {
		return denied
	}
	var candidate model.TeamHandoffCandidate
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND kind = ? AND state = ?", submission.CandidateID, run.ID, task.ID, "role_result", "accepted").First(&candidate).Error; err != nil {
		return denied
	}
	if candidate.RunVersion != run.Version || candidate.CommittedReceiptID == "" || candidate.CommittedReceiptID != run.InputSnapshotID {
		return denied
	}
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ?", submission.ModelStepID, run.ID, task.ID).First(&step).Error; err != nil {
		return denied
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != submission.ResultDigest || !teamStepContainsJSON(step, []byte(submission.ResultJSON)) {
		return denied
	}
	return validateTeamCompletedStep(tx, step)
}

// A canceled verification assignment is discharged by its explicitly accepted
// replacement's review, not by recursively reviewing the assistant's report.
func resolveTeamAcceptedReplacementEvidenceGaps(tx *gorm.DB, run *model.TeamRun, final model.TeamTask, bundle TeamRoleBundle) error {
	var gaps []model.TeamGap
	if err := tx.Where("run_id = ? AND state = ? AND kind = ? AND resolution_task_id = ? AND resolution_owner = ? AND acceptance_owner = ?", run.ID, "open", "verification_evidence", final.ID, model.TeamRoleAssistant, model.TeamRoleAssistant).Find(&gaps).Error; err != nil {
		return err
	}
	if len(gaps) == 0 {
		return nil
	}
	var continuations []model.TeamContextContinuation
	if err := tx.Where("run_id = ? AND state = ?", run.ID, "accepted").Find(&continuations).Error; err != nil {
		return err
	}
	replacements := map[string]string{}
	for _, c := range continuations {
		var bindings []model.TeamContextContinuationReviewBinding
		if common.Unmarshal([]byte(c.ReviewBindingsJSON), &bindings) != nil {
			return teamProtocolError("team_project_not_ready", 409, "continuation mapping is invalid")
		}
		for _, b := range bindings {
			if b.ReplacementTaskID != "" {
				if old := replacements[b.SourceTaskID]; old != "" && old != b.ReplacementTaskID {
					return teamProtocolError("team_project_not_ready", 409, "continuation mapping conflicts")
				}
				replacements[b.SourceTaskID] = b.ReplacementTaskID
			}
		}
	}
	for _, gap := range gaps {
		var source model.TeamTask
		if err := tx.Where("id = ? AND run_id = ?", gap.TaskID, run.ID).First(&source).Error; err != nil {
			return err
		}
		if source.RoleKey != model.TeamRoleRegressionTesting || source.State != "canceled" || source.PlanVersion >= run.Version {
			continue
		}
		replacement := source.ID
		seen := map[string]bool{}
		for replacements[replacement] != "" && !seen[replacement] {
			seen[replacement] = true
			replacement = replacements[replacement]
		}
		if seen[replacement] || replacement == source.ID {
			continue
		}
		var target model.TeamTask
		if err := tx.Where("id = ? AND run_id = ? AND plan_version = ? AND role_key = ? AND state = ?", replacement, run.ID, run.Version, model.TeamRoleRegressionTesting, "succeeded").First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return err
		}
		for _, frozen := range bundle.ReviewTargets {
			if frozen.TaskID != target.ID {
				continue
			}
			var receipt model.TeamSemanticAcceptance
			if err := tx.Where("run_id = ? AND review_task_id = ? AND submission_id = ? AND decision = ?", run.ID, final.ID, frozen.SubmissionID, "accept").First(&receipt).Error; err != nil {
				return err
			}
			now := time.Now().Unix()
			change := tx.Model(&model.TeamGap{}).Where("id = ? AND state = ? AND resolution_task_id = ?", gap.ID, "open", final.ID).Updates(map[string]any{"state": "resolved", "resolution_acceptance_id": receipt.ID, "resolved_at": now, "updated_at": now, "next_action": "none", "next_check_at": 0})
			if change.Error != nil {
				return change.Error
			}
			if change.RowsAffected != 1 {
				return teamProtocolError("team_gap_assignment_invalid", 409, "gap ownership changed")
			}
			if err := appendTeamRunEvent(tx, run, "gap.resolved_by_accepted_replacement", map[string]any{"gap_id": gap.ID, "source_task_id": source.ID, "replacement_task_id": target.ID, "review_task_id": final.ID, "acceptance_id": receipt.ID}); err != nil {
				return err
			}
			break
		}
	}
	return nil
}
