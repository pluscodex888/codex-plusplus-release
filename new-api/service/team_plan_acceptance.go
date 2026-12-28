package service

import (
	"github.com/QuantumNous/new-api/dto"
)

// Dependency acyclicity alone is insufficient. A normal consumer waits for
// semantic acceptance, while only the assigned reviewer can consume a delivery
// before acceptance (IssueGrant/readyTeamReviewTasks). Check those same waits
// without changing any runtime task state or inventing successful execution.
func validateTeamPlanAcceptance(plan dto.TeamPlan, tasks map[string]dto.TeamPlannedTask) error {
	return validateTeamPlanAcceptanceWithOwners(plan, tasks, nil)
}

func validateTeamPlanAcceptanceWithOwners(plan dto.TeamPlan, tasks map[string]dto.TeamPlannedTask, owners map[string]string) error {
	delivered, accepted := map[string]bool{}, map[string]bool{}
	for {
		progress := false
		for _, task := range plan.Tasks {
			if delivered[task.TaskKey] {
				continue
			}
			ready := true
			for _, dep := range task.Dependencies {
				if !accepted[dep] && !(delivered[dep] && teamPlanCanReview(tasks[dep], task, owners)) {
					ready = false
					break
				}
			}
			if !ready {
				continue
			}
			delivered[task.TaskKey], progress = true, true
			for _, dep := range task.Dependencies {
				if teamPlanCanReview(tasks[dep], task, owners) {
					accepted[dep] = true
				}
			}
		}
		if len(delivered) == len(tasks) {
			return nil
		}
		if !progress {
			return teamProtocolError("team_plan_acceptance_deadlock", 422, "plan acceptance waits cannot progress; schedule an independent review before dependent delivery work")
		}
	}
}
