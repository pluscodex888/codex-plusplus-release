package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamDecompositionContinuationInstruction = `The full candidate blueprint in the committed context came from the original expert; local ACK is not semantic approval. Do not reassess complexity or call another initial decomposition. Select a nonempty bounded batch of pending blueprint tasks, preserving their task_id as task_key, goal, execution/acceptance owners, acceptance IDs and write scope. The entire execution graph, including independent reviewers and final assistant, must fit 32 tasks and the remaining run budget. Every dependency must be in this batch or referenced by its exact verified accepted:<task_id> source in input_refs and input_bindings. For initial_decomposition also schedule the original source's independent acceptance_owner via continuation:<source_task_id>; implementation remains held until that source is independently accepted. Leave the complete original blueprint in context, including unscheduled responsibilities and interface contracts. A batch, review-only plan or budget exhaustion is never project completion. The assistant remains responsible for all pending blueprint tasks across batches; do not repeat already accepted work or invent new budget.`

// Only a real role submission, committed candidate and owner-bound receipt can
// authorize continuing an unapproved blueprint. No client flag grants this.
func committedTeamInitialDecompositionTx(tx *gorm.DB, run model.TeamRun, candidateID, receiptID string) (*dto.TeamDecompositionBaseline, *model.TeamTask, error) {
	return readCommittedTeamInitialDecompositionTx(tx, run, candidateID, receiptID, false)
}

func readCommittedTeamInitialDecompositionTx(tx *gorm.DB, run model.TeamRun, candidateID, receiptID string, semanticAccepted bool) (*dto.TeamDecompositionBaseline, *model.TeamTask, error) {
	var candidate model.TeamHandoffCandidate
	if err := tx.Where("id = ? AND run_id = ? AND kind = ? AND state = ? AND committed_receipt_id = ?", candidateID, run.ID, "role_result", "accepted", receiptID).First(&candidate).Error; err != nil {
		return nil, nil, teamContinuationConflict()
	}
	var source model.TeamTask
	if err := tx.Where("id = ? AND run_id = ? AND purpose = ? AND plan_version = ?", candidate.TaskID, run.ID, teamInitialDecomposition, candidate.RunVersion).First(&source).Error; err != nil {
		return nil, nil, teamContinuationConflict()
	}
	sourceState, submissionState := "handed_off", "locally_committed"
	if semanticAccepted {
		sourceState, submissionState = "succeeded", "accepted"
	}
	if source.RoleKey != model.TeamRoleTechnicalExpert || source.State != sourceState {
		return nil, nil, teamContinuationConflict()
	}
	var submission model.TeamRoleSubmission
	if err := tx.Where("candidate_id = ? AND run_id = ? AND task_id = ? AND state = ?", candidate.ID, run.ID, source.ID, submissionState).First(&submission).Error; err != nil {
		return nil, nil, teamContinuationConflict()
	}
	if semanticAccepted {
		var acceptance model.TeamSemanticAcceptance
		if err := tx.Where("run_id = ? AND submission_id = ? AND decision = ?", run.ID, submission.ID, "accept").First(&acceptance).Error; err != nil {
			return nil, nil, teamContinuationConflict()
		}
	}
	var bundleRow model.TeamRoleBundleRecord
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND run_version = ?", submission.BundleID, run.ID, source.ID, source.PlanVersion).First(&bundleRow).Error; err != nil {
		return nil, nil, teamContinuationConflict()
	}
	bundle, err := decodeTeamRoleBundle(bundleRow)
	if err != nil {
		return nil, nil, err
	}
	var result dto.TeamRoleResult
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != source.ResultDigest || digest != submission.ResultDigest || common.DecodeJsonStrict([]byte(submission.ResultJSON), &result) != nil || result.TaskID != source.ID || result.RoleKey != source.RoleKey || validateInitialDecompositionBaseline(*bundle, result.DecompositionBaseline) != nil {
		return nil, nil, teamContinuationConflict()
	}
	var receipt model.TeamContextReceipt
	if err := tx.Where("id = ? AND owner_key = ? AND binding_id = ? AND project_id = ?", receiptID, run.OwnerKey, run.BindingID, run.ProjectID).First(&receipt).Error; err != nil {
		return nil, nil, teamContinuationConflict()
	}
	var envelope dto.TeamContextEnvelope
	var handoff map[string]json.RawMessage
	if common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.Handoff.Content != string(candidate.Content) || common.DecodeJsonStrict([]byte(envelope.Handoff.Content), &handoff) != nil {
		return nil, nil, teamContinuationConflict()
	}
	baselineBytes, _ := common.Marshal(result.DecompositionBaseline)
	if !equalTeamVerificationJSON(handoff["decomposition_baseline"], baselineBytes) {
		return nil, nil, teamContinuationConflict()
	}
	return result.DecompositionBaseline, &source, nil
}

func teamInitialDecompositionContinuationTx(tx *gorm.DB, run model.TeamRun, candidate model.TeamHandoffCandidate) (bool, error) {
	if candidate.Kind != "role_result" {
		return false, nil
	}
	var source model.TeamTask
	if err := tx.Where("id = ? AND run_id = ?", candidate.TaskID, run.ID).First(&source).Error; err != nil {
		return false, err
	}
	if source.Purpose != teamInitialDecomposition {
		return false, nil
	}
	// Failure/missing-input handoffs are still valid ACKs. Their existing gaps
	// own recovery; they must not manufacture a completed blueprint wakeup.
	var result dto.TeamRoleResult
	if common.DecodeJsonStrict([]byte(source.ResultJSON), &result) != nil {
		return false, teamContinuationConflict()
	}
	if result.Outcome != "delivered" || result.DecompositionBaseline == nil || source.State != "handed_off" {
		return false, nil
	}
	_, _, err := committedTeamInitialDecompositionTx(tx, run, candidate.ID, run.InputSnapshotID)
	return err == nil, err
}

// Semantic acceptance is durable independently of the one-shot wakeup row.
// Later user turns and gap replans may reuse it only for the exact original
// blueprint in this owner's project. The client document remains candidate;
// neither local ACK nor an arbitrary copied baseline counts as this proof.
func acceptedTeamDecompositionRoutingTx(tx *gorm.DB, run model.TeamRun, envelope dto.TeamContextEnvelope) (bool, error) {
	var handoff map[string]json.RawMessage
	if common.DecodeJsonStrict([]byte(envelope.Handoff.Content), &handoff) != nil {
		return false, teamContinuationConflict()
	}
	raw := handoff["decomposition_baseline"]
	if len(raw) == 0 || string(raw) == "null" {
		return false, nil
	}
	var sources []model.TeamTask
	if err := tx.Model(&model.TeamTask{}).Select("team_tasks.*").Joins("JOIN team_runs ON team_runs.id = team_tasks.run_id").Where("team_runs.owner_key = ? AND team_runs.project_id = ? AND team_tasks.purpose = ? AND team_tasks.state = ?", run.OwnerKey, run.ProjectID, teamInitialDecomposition, "succeeded").Find(&sources).Error; err != nil {
		return false, err
	}
	for _, source := range sources {
		var original model.TeamRun
		var candidate model.TeamHandoffCandidate
		if err := tx.Where("id = ? AND owner_key = ? AND project_id = ?", source.RunID, run.OwnerKey, run.ProjectID).First(&original).Error; err != nil {
			return false, err
		}
		if err := tx.Where("run_id = ? AND task_id = ? AND kind = ? AND state = ?", original.ID, source.ID, "role_result", "accepted").First(&candidate).Error; err != nil {
			return false, err
		}
		baseline, _, err := readCommittedTeamInitialDecompositionTx(tx, original, candidate.ID, candidate.CommittedReceiptID, true)
		if err != nil {
			return false, err
		}
		body, _ := common.Marshal(baseline)
		if equalTeamVerificationJSON(raw, body) {
			return true, nil
		}
	}
	return false, nil
}

// The caller first validates the frozen continuation obligations. This
// additional gate preserves executable blueprint work, rather than accepting
// a review-only graph as completion of the original project.
func validateTeamDecompositionContinuationPlanTx(tx *gorm.DB, run model.TeamRun, row *model.TeamContextContinuation, plan dto.TeamPlan) (*dto.TeamDecompositionBaseline, *model.TeamTask, error) {
	if row == nil {
		return nil, nil, nil
	}
	progress, err := readTeamDecompositionProgressTx(tx, run)
	if err != nil || progress == nil {
		return nil, nil, err
	}
	baseline, source := progress.Baseline, progress.Source
	if row.TargetPlanVersion != run.Version || initialDecompositionTaskCount(plan) != 0 || row.TriggerKind == teamInitialDecomposition && row.SourcePlanVersion != source.PlanVersion {
		return nil, nil, teamContinuationConflict()
	}
	tasks := map[string]dto.TeamPlannedTask{}
	for _, task := range plan.Tasks {
		tasks[task.TaskKey] = task
	}
	// A gap repair may replace an execution, not rename an original blueprint
	// obligation while selecting some other item to disguise lost ownership.
	for _, assignment := range plan.ContextContinuation.Reassignments {
		var original model.TeamTask
		if tx.Where("id = ? AND run_id = ?", assignment.SourceTaskID, run.ID).First(&original).Error != nil {
			return nil, nil, teamContinuationConflict()
		}
		for _, item := range baseline.Tasks {
			if original.TaskKey == item.TaskID && (assignment.TaskKey != item.TaskID || !teamDecompositionTaskMatches(item, tasks[assignment.TaskKey])) {
				return nil, nil, teamContinuationConflict()
			}
		}
	}
	selected := 0
	for _, item := range baseline.Tasks {
		task, exists := tasks[item.TaskID]
		if !exists {
			continue
		}
		selected++
		if progress.Accepted[item.TaskID] != "" || !teamDecompositionTaskMatches(item, task) {
			return nil, nil, teamContinuationConflict()
		}
		for _, dependency := range item.Dependencies {
			if acceptedID := progress.Accepted[dependency]; acceptedID != "" {
				ref, bound := "accepted:"+acceptedID, false
				for _, binding := range task.InputBindings {
					bound = bound || binding.Ref == ref
				}
				if !bound || !teamStringContains(task.InputRefs, ref) {
					return nil, nil, teamContinuationConflict()
				}
			} else if _, inBatch := tasks[dependency]; !inBatch || !teamStringContains(task.Dependencies, dependency) {
				return nil, nil, teamContinuationConflict()
			}
		}
		for _, review := range plan.ContextContinuation.Reviews {
			if review.ReviewTaskKey == item.TaskID {
				return nil, nil, teamContinuationConflict()
			}
		}
	}
	if selected == 0 {
		return nil, nil, teamContinuationConflict()
	}
	return baseline, source, nil
}

func teamDecompositionTaskMatches(item dto.TeamDecompositionTask, task dto.TeamPlannedTask) bool {
	if task.Goal != item.Goal || task.RoleKey != item.ExecutionOwner || teamTaskAcceptanceOwner(task, nil) != item.AcceptanceOwner || !equalTeamStringSet(task.AcceptanceIDs, item.AcceptanceIDs) {
		return false
	}
	for _, write := range task.WritePaths {
		allowed := false
		for _, scope := range item.WriteScope {
			allowed = allowed || write == scope || strings.HasPrefix(write, scope+"/")
		}
		if !allowed {
			return false
		}
	}
	return true
}

func equalTeamStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]bool{}
	for _, value := range a {
		if seen[value] || !teamStringContains(b, value) {
			return false
		}
		seen[value] = true
	}
	return true
}
