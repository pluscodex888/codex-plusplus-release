package service

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamPlannedAcceptanceGap = "planned_acceptance"

// A model can describe pending review, but only the accepted task graph can
// assign it. Unknown or ambiguous work remains an ordinary assistant-owned gap.
func plannedTeamAcceptanceTask(tx *gorm.DB, run model.TeamRun, source model.TeamTask, result dto.TeamRoleResult, work dto.TeamRoleRemainingWork) (*model.TeamTask, error) {
	if result.Outcome != "delivered" || result.NextRecipient != source.AcceptanceOwner || work.ResponsibilityKind != teamPlannedAcceptanceGap && work.ResponsibilityKind != "independent_regression_verification" {
		return nil, nil
	}
	var candidates []model.TeamTask
	if err := tx.Where("run_id = ? AND plan_version = ? AND role_key = ?", run.ID, run.Version, source.AcceptanceOwner).Find(&candidates).Error; err != nil {
		return nil, err
	}
	var matched *model.TeamTask
	for i := range candidates {
		valid, err := validTeamPlannedAcceptanceTask(tx, run, source, candidates[i])
		if err != nil {
			return nil, err
		}
		if valid {
			if matched != nil {
				return nil, nil
			}
			matched = &candidates[i]
		}
	}
	return matched, nil
}

func validTeamPlannedAcceptanceTask(tx *gorm.DB, run model.TeamRun, source, review model.TeamTask) (bool, error) {
	if source.ID == review.ID || source.RunID != run.ID || review.RunID != run.ID || review.PlanVersion != run.Version || !teamTaskCanReview(source, review) {
		return false, nil
	}
	switch review.State {
	case "pending", "ready", "running", "waiting_tool", "awaiting_client_commit", "handed_off":
	default:
		return false, nil
	}
	var spec dto.TeamPlannedTask
	if err := common.DecodeJsonStrict([]byte(review.Specification), &spec); err != nil {
		return false, err
	}
	if source.PlanVersion != run.Version {
		if !teamStringContains(spec.InputRefs, "continuation:"+source.ID) {
			return false, nil
		}
		if _, err := authorizedTeamContinuationReview(tx, run, review.ID, source.ID); err != nil {
			return false, err
		}
	} else if !teamStringContains(spec.InputRefs, "task:"+source.TaskKey) || !teamStringContains(spec.Dependencies, source.TaskKey) {
		return false, nil
	}
	var edges int64
	err := tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, review.ID, source.ID).Count(&edges).Error
	return edges == 1, err
}

func registerTeamRemainingWork(tx *gorm.DB, run model.TeamRun, task model.TeamTask, result dto.TeamRoleResult, validation *TeamRoleResultValidation, now int64) error {
	for i, work := range validation.RemainingWork {
		gap := TeamRegisteredGap{GapKey: "remaining:" + strconv.Itoa(i), Kind: "remaining_work", MissingItem: result.RemainingWork[i].Description, Impact: "required work remains", ResolutionOwner: work.ExecutionOwner, NextAction: work.NextAction, ResumeCondition: "recorded work delivered and accepted"}
		review, err := plannedTeamAcceptanceTask(tx, run, task, result, result.RemainingWork[i])
		if err != nil {
			return err
		}
		if review != nil {
			gap.Kind, gap.ResolutionOwner = teamPlannedAcceptanceGap, review.RoleKey
			gap.Impact, gap.ResumeCondition = "delivery awaits the already assigned independent review", "assigned reviewer records an evidenced semantic decision"
			validation.RemainingWork[i].ExecutionOwner = review.RoleKey
			validation.RemainingWork[i].AcceptanceOwner = review.AcceptanceOwner
		}
		if err = registerTeamGap(tx, run, task, gap, now); err != nil {
			return err
		}
		if review != nil {
			if err = tx.Model(&model.TeamGap{}).Where("run_id = ? AND task_id = ? AND gap_key = ? AND kind = ? AND state = ?", run.ID, task.ID, gap.GapKey, teamPlannedAcceptanceGap, "open").Update("resolution_task_id", review.ID).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// Pending review is still an open obligation, not evidence of completion. It
// must not prevent its assigned reviewer from receiving the source delivery.
func blockingTeamDeliveryGaps(tx *gorm.DB, run model.TeamRun, source model.TeamTask, reviewID string) (int64, error) {
	var gaps []model.TeamGap
	if err := tx.Where("run_id = ? AND task_id = ? AND state = ?", run.ID, source.ID, "open").Find(&gaps).Error; err != nil {
		return 0, err
	}
	var blocked int64
	for _, gap := range gaps {
		if gap.Kind == teamPlannedAcceptanceGap && gap.ResolutionTaskID != "" && (reviewID == "" || reviewID == gap.ResolutionTaskID) {
			var review model.TeamTask
			if err := tx.Where("id = ? AND run_id = ?", gap.ResolutionTaskID, run.ID).First(&review).Error; err != nil {
				return 0, err
			}
			valid, err := validTeamPlannedAcceptanceTask(tx, run, source, review)
			if err != nil {
				return 0, err
			}
			if valid && gap.ResolutionOwner == review.RoleKey && gap.AcceptanceOwner == source.AcceptanceOwner {
				continue
			}
		}
		blocked++
	}
	return blocked, nil
}

func resolveTeamPlannedAcceptance(tx *gorm.DB, run model.TeamRun, source, review model.TeamTask, acceptance model.TeamSemanticAcceptance) error {
	// Both verdicts complete the review obligation. A rejection creates its own
	// acceptance_failed gap in this transaction; it never counts as a pass.
	return tx.Model(&model.TeamGap{}).Where("run_id = ? AND task_id = ? AND kind = ? AND state = ? AND resolution_task_id = ? AND resolution_owner = ?", run.ID, source.ID, teamPlannedAcceptanceGap, "open", review.ID, review.RoleKey).Updates(map[string]any{"state": "resolved", "resolution_acceptance_id": acceptance.ID, "resolved_at": acceptance.CreatedAt, "updated_at": acceptance.CreatedAt, "next_action": "none", "next_check_at": 0}).Error
}
