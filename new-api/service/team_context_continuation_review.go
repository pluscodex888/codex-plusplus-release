package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Cross-plan access is read-only and must name an accepted review assignment.
// Execution continues to use readTeamBundle and its current-version fence.
func readTeamReviewSourceBundle(tx *gorm.DB, run model.TeamRun, review, source model.TeamTask) (*TeamRoleBundle, *model.TeamRoleBundleRecord, error) {
	denied := teamProtocolError("team_review_invalid", 409, "source delivery is not assigned to this review task")
	if review.RunID != run.ID || source.RunID != run.ID || review.PlanVersion != run.Version || review.WorkerEpoch != run.WorkerEpoch || review.ID == source.ID || source.AcceptanceOwner != review.RoleKey {
		return nil, nil, denied
	}
	if source.PlanVersion == run.Version {
		return readTeamBundle(tx, run, source)
	}
	obligation, err := authorizedTeamContinuationReview(tx, run, review.ID, source.ID)
	if err != nil {
		return nil, nil, err
	}
	if obligation == nil || obligation.SourcePlanVersion != source.PlanVersion || obligation.AcceptanceOwner != source.AcceptanceOwner || obligation.RoleKey != source.RoleKey || obligation.ResultDigest != source.ResultDigest || obligation.SubmissionID == "" {
		return nil, nil, denied
	}
	specDigest, err := TeamJSONDigest([]byte(source.Specification))
	if err != nil || specDigest != obligation.SpecificationDigest {
		return nil, nil, denied
	}
	var row model.TeamRoleBundleRecord
	if err = tx.Where("id = ? AND task_id = ? AND run_id = ?", obligation.SourceBundleID, source.ID, run.ID).First(&row).Error; err != nil {
		return nil, nil, err
	}
	if row.Digest != obligation.SourceBundleDigest || row.RunVersion != source.PlanVersion || row.WorkerEpoch != source.WorkerEpoch {
		return nil, nil, denied
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, nil, err
	}
	if !sameTeamImageCheckSet(bundle.AcceptanceIDs, obligation.AcceptanceIDs) {
		return nil, nil, denied
	}
	var submission model.TeamRoleSubmission
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", obligation.SubmissionID, run.ID, source.ID).First(&submission).Error; err != nil {
		return nil, nil, err
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != obligation.ResultDigest || submission.ResultDigest != digest || submission.BundleID != row.ID || submission.State != "locally_committed" && submission.State != "accepted" {
		return nil, nil, denied
	}
	return bundle, &row, nil
}

// Every frozen obligation remains part of project completion, including work
// from older continuations. A new plan with all-green tasks cannot erase it.
func teamContinuationCompletionGate(tx *gorm.DB, run model.TeamRun, finalizerID, finalizerState string) error {
	if run.ContextContinuationID == "" {
		return nil
	}
	denied := teamProtocolError("team_project_not_ready", 409, "project still has unaccepted work or unresolved execution")
	var continuations []model.TeamContextContinuation
	if err := tx.Where("run_id = ? AND state <> ?", run.ID, "canceled").Find(&continuations).Error; err != nil {
		return err
	}
	if len(continuations) == 0 {
		return denied
	}
	replacements := map[string]string{}
	for _, continuation := range continuations {
		if continuation.State != "accepted" {
			return denied
		}
		if err := validateTeamDecompositionBatchRecordTx(tx, run, continuation); err != nil {
			return err
		}
		var bindings []model.TeamContextContinuationReviewBinding
		if common.Unmarshal([]byte(continuation.ReviewBindingsJSON), &bindings) != nil {
			return denied
		}
		for _, binding := range bindings {
			if binding.ReplacementTaskID == "" {
				continue
			}
			if prior := replacements[binding.SourceTaskID]; prior != "" && prior != binding.ReplacementTaskID {
				return denied
			}
			replacements[binding.SourceTaskID] = binding.ReplacementTaskID
		}
	}
	for _, continuation := range continuations {
		obligations, err := readTeamContinuationObligations(continuation)
		if err != nil {
			return err
		}
		for _, obligation := range obligations {
			if obligation.SubmissionID != "" {
				var submission model.TeamRoleSubmission
				if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", obligation.SubmissionID, run.ID, obligation.TaskID).First(&submission).Error; err != nil {
					return err
				}
				if submission.ResultDigest != obligation.ResultDigest {
					return denied
				}
				// A review after this snapshot may have rejected the source. Its
				// original rejection remains immutable; a later accepted repair
				// discharges the obligation without rewriting that old decision.
				if submission.State == "needs_revision" {
					var rejected int64
					if err = tx.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ? AND submission_id = ? AND decision = ?", run.ID, submission.ID, "needs_revision").Count(&rejected).Error; err != nil {
						return err
					}
					if rejected != 1 {
						return denied
					}
					replacementID := replacements[obligation.TaskID]
					if replacementID == "" {
						return denied
					}
					if err = teamContinuationReplacementComplete(tx, run, replacementID, replacements, map[string]bool{obligation.TaskID: true}, finalizerID, finalizerState); err != nil {
						return err
					}
					var gaps []model.TeamGap
					if err = tx.Where("run_id = ? AND task_id = ? AND kind = ?", run.ID, obligation.TaskID, "acceptance_failed").Find(&gaps).Error; err != nil {
						return err
					}
					if len(gaps) == 0 {
						return denied
					}
					for _, gap := range gaps {
						if gap.State != "resolved" || gap.ResolutionAcceptanceID == "" || gap.ResolutionTaskID == "" {
							return denied
						}
						var accepted model.TeamSemanticAcceptance
						if err = tx.Where("id = ? AND run_id = ? AND decision = ?", gap.ResolutionAcceptanceID, run.ID, "accept").First(&accepted).Error; err != nil {
							return err
						}
						var repair int64
						if err = tx.Model(&model.TeamRoleSubmission{}).Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", accepted.SubmissionID, run.ID, gap.ResolutionTaskID, "accepted").Count(&repair).Error; err != nil {
							return err
						}
						if repair != 1 {
							return denied
						}
					}
					continue
				}
				var accepted int64
				if err = tx.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ? AND submission_id = ? AND decision = ?", run.ID, submission.ID, "accept").Count(&accepted).Error; err != nil {
					return err
				}
				if submission.State != "accepted" || submission.ResultDigest != obligation.ResultDigest || accepted != 1 {
					return denied
				}
				continue
			}
			replacementID := replacements[obligation.TaskID]
			if replacementID == "" {
				return denied
			}
			if err = teamContinuationReplacementComplete(tx, run, replacementID, replacements, map[string]bool{obligation.TaskID: true}, finalizerID, finalizerState); err != nil {
				return err
			}
		}
	}
	return nil
}

// A later internal planning cycle may explicitly reassign the replacement too.
// Follow only persisted accepted mappings; cancellation alone is never success.
func teamContinuationReplacementComplete(tx *gorm.DB, run model.TeamRun, taskID string, replacements map[string]string, seen map[string]bool, finalizerID, finalizerState string) error {
	denied := teamProtocolError("team_project_not_ready", 409, "project still has unaccepted work or unresolved execution")
	for {
		if seen[taskID] {
			return denied
		}
		seen[taskID] = true
		var task model.TeamTask
		if err := tx.Where("id = ? AND run_id = ?", taskID, run.ID).First(&task).Error; err != nil {
			return err
		}
		if task.State == "succeeded" {
			return nil
		}
		// The assistant's finalizer is checked separately by the existing
		// whole-project gate; requiring it to finish itself would deadlock.
		if task.ID == finalizerID && task.RoleKey == model.TeamRoleAssistant && task.PlanVersion == run.Version && task.State == finalizerState {
			return nil
		}
		next := replacements[task.ID]
		if next == "" {
			return denied
		}
		taskID = next
	}
}

// Closing the last independently verified input gap makes the original
// locally committed delivery reviewable again. It does not accept that source.
func restoreTeamContinuationReviewAfterRepair(tx *gorm.DB, run model.TeamRun, gapIDs []string) error {
	var gaps []model.TeamGap
	if err := tx.Where("id IN ? AND run_id = ? AND state = ?", gapIDs, run.ID, "resolved").Find(&gaps).Error; err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, gap := range gaps {
		if seen[gap.TaskID] {
			continue
		}
		seen[gap.TaskID] = true
		var source model.TeamTask
		if err := tx.Where("id = ? AND run_id = ?", gap.TaskID, run.ID).First(&source).Error; err != nil {
			return err
		}
		if source.State != "blocked" || source.PlanVersion >= run.Version {
			continue
		}
		var open, committed int64
		if err := tx.Model(&model.TeamGap{}).Where("run_id = ? AND task_id = ? AND state = ?", run.ID, source.ID, "open").Count(&open).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id = ? AND state = ?", run.ID, source.ID, "locally_committed").Count(&committed).Error; err != nil {
			return err
		}
		if open != 0 || committed != 1 {
			continue
		}
		var reviewers []model.TeamTask
		if err := tx.Where("run_id = ? AND plan_version = ? AND role_key = ?", run.ID, run.Version, source.AcceptanceOwner).Find(&reviewers).Error; err != nil {
			return err
		}
		for _, review := range reviewers {
			if _, err := authorizedTeamContinuationReview(tx, run, review.ID, source.ID); err != nil {
				var protocol *dto.TeamProtocolError
				if errors.As(err, &protocol) && protocol.Code == "team_context_continuation_conflict" {
					continue
				}
				return err
			}
			if err := tx.Model(&source).Updates(map[string]any{"state": "handed_off", "next_action": "obtain_semantic_acceptance", "waiting_reason": "semantic_acceptance_required"}).Error; err != nil {
				return err
			}
			source.State = "handed_off"
			if err := readyTeamReviewTasks(tx, run, source); err != nil {
				return err
			}
			break
		}
	}
	return nil
}
