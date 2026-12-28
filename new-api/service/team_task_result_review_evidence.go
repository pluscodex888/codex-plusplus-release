package service

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func recordTeamTaskExecutionStart(tx *gorm.DB, run model.TeamRun, task model.TeamTask, grantID string, now int64) error {
	var first int64
	if err := tx.Model(&model.TeamModelStep{}).Select("COALESCE(MIN(sent_at),0)").Where("run_id = ? AND task_id = ? AND sent_at > 0", run.ID, task.ID).Scan(&first).Error; err != nil {
		return err
	}
	if first == 0 {
		return nil
	}
	lineage := task.TaskLineageID
	if lineage == "" {
		lineage = task.ID
	}
	updates := map[string]any{"task_lineage_id": lineage, "timing_status": "verified_execution"}
	if task.FirstStartedAt == 0 || first < task.FirstStartedAt {
		updates["first_started_at"] = first
	}
	var count int64
	if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND task_id = ? AND grant_id = ? AND sent_at > 0", run.ID, task.ID, grantID).Count(&count).Error; err != nil {
		return err
	}
	if count == 1 {
		updates["attempt_count"] = gorm.Expr("COALESCE(attempt_count,0) + 1")
		updates["current_attempt_started_at"] = now
	}
	if err := tx.Model(&model.TeamTask{}).Where("id = ? AND run_id = ?", task.ID, run.ID).Updates(updates).Error; err != nil {
		return err
	}
	if !tx.Migrator().HasTable(&model.TeamTaskResultReviewEpisode{}) {
		return nil
	}
	return tx.Model(&model.TeamTaskResultReviewEpisode{}).Where("owner_key = ? AND project_id = ? AND run_id = ? AND expert_task_id = ? AND state = ?", run.OwnerKey, run.ProjectID, run.ID, task.ID, "reserved").Updates(map[string]any{"state": "running", "reason_code": "original_expert_model_sent", "updated_at": now, "revision": gorm.Expr("revision + 1")}).Error
}

// Only validated role deliveries whose candidate was actually acknowledged
// qualify. A bare completed model, tool read or audit document never qualifies.
func refreshTeamTaskQualifyingResult(tx *gorm.DB, run model.TeamRun, task *model.TeamTask) error {
	if task.Purpose == teamGoalPatrolTask || task.Purpose == teamFlowAssistantPurpose {
		return nil
	}
	var submission model.TeamRoleSubmission
	err := tx.Where("run_id = ? AND task_id = ? AND state IN ?", run.ID, task.ID, []string{"locally_committed", "accepted"}).First(&submission).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var result dto.TeamRoleResult
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != submission.ResultDigest || common.DecodeJsonStrict([]byte(submission.ResultJSON), &result) != nil || result.TaskID != task.ID || result.Outcome != "delivered" {
		return nil
	}
	qualifies := false
	for _, d := range result.Deliverables {
		if d.ArtifactRef != "" && teamSHA256Digest(d.Digest) && len(d.AcceptanceIDs) > 0 && (d.Status == "draft" || d.Status == "final") {
			qualifies = true
		}
	}
	for _, r := range result.TestResults {
		if r.Status == "pass" && r.AcceptanceID != "" && r.EvidenceRef != "" {
			qualifies = true
		}
	}
	if !qualifies {
		return nil
	}
	var candidate model.TeamHandoffCandidate
	err = tx.Where("id = ? AND task_id = ? AND run_id = ? AND state = ? AND committed_receipt_id <> ''", submission.CandidateID, task.ID, run.ID, "accepted").First(&candidate).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var receipt model.TeamContextReceipt
	// Candidate.RunID is the accepted historical linkage. A later takeover's
	// session ID must not erase an older delivery in the same owned project.
	err = tx.Where("id = ? AND owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ?", candidate.CommittedReceiptID, run.OwnerKey, run.ProjectID, run.UserID, run.AnswerUserID).First(&receipt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if receipt.CreatedAt <= task.LastQualifyingResultAt || verifyTeamContextMirror(receipt) != nil {
		return nil
	}
	task.LastQualifyingResultAt = receipt.CreatedAt
	task.ResultAnchor = teamScopeKey("task-qualified-delivery/v1", submission.ID, submission.ResultDigest, candidate.ID, receipt.ID, receipt.Digest)
	return nil
}

func refreshTeamTaskLineageResult(tx *gorm.DB, run model.TeamRun, task *model.TeamTask) error {
	if task.ReplacesTaskID == "" {
		return nil
	}
	// A bounded page of actual deliveries, ordered by their accepted receipt,
	// recovers previous plan results even when no historical timer ran. No
	// CreatedAt/UpdatedAt estimate substitutes for the receipt timestamp.
	lineage := tx.Model(&model.TeamTask{}).Select("id").Where("run_id = ? AND (task_lineage_id = ? OR id = ?)", run.ID, task.TaskLineageID, task.TaskLineageID)
	var submissions []model.TeamRoleSubmission
	err := tx.Model(&model.TeamRoleSubmission{}).Select("team_role_submissions.*").Joins("JOIN team_handoff_candidates candidate ON candidate.id = team_role_submissions.candidate_id AND candidate.task_id = team_role_submissions.task_id AND candidate.run_id = team_role_submissions.run_id").Joins("JOIN team_context_receipts receipt ON receipt.id = candidate.committed_receipt_id").Where("team_role_submissions.run_id = ? AND team_role_submissions.task_id IN (?) AND team_role_submissions.state IN ? AND candidate.state = ? AND receipt.owner_key = ? AND receipt.project_id = ? AND receipt.created_at > ?", run.ID, lineage, []string{"locally_committed", "accepted"}, "accepted", run.OwnerKey, run.ProjectID, task.LastQualifyingResultAt).Order("receipt.created_at DESC,team_role_submissions.id DESC").Limit(129).Find(&submissions).Error
	if err != nil {
		return err
	}
	for i, submission := range submissions {
		if i == 128 {
			return errors.New("qualifying_lineage_result_coverage_incomplete")
		}
		var previous model.TeamTask
		if err = tx.Where("id = ? AND run_id = ?", submission.TaskID, run.ID).First(&previous).Error; err != nil {
			return err
		}
		if err = refreshTeamTaskQualifyingResult(tx, run, &previous); err != nil {
			return err
		}
		if previous.LastQualifyingResultAt > task.LastQualifyingResultAt {
			task.LastQualifyingResultAt, task.ResultAnchor = previous.LastQualifyingResultAt, previous.ResultAnchor
			return nil
		}
	}
	return nil
}

// A due episode is admitted through the original hourly report and independent
// flow lane. This does not send, mint credentials, bypass budget or require a
// stalled ordinary task to become quiescent before it can be inspected.
func scheduleTeamTaskResultReview(tx *gorm.DB, run *model.TeamRun, now int64) error {
	if !teamFlowRunStateEligible(run.State) || !common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) || !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_ENABLED", false) {
		return nil
	}
	if run.UserID <= 0 || run.AnswerUserID == "" || run.OwnerKey != teamScopeKey(run.UserID, run.AnswerUserID) {
		return nil
	}
	if err := retireIdleTeamPatrolReservations(tx, run, now); err != nil {
		return err
	}
	var episode model.TeamTaskResultReviewEpisode
	if err := tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND active_slot IS NOT NULL AND report_id = ? AND reason_code <> ?", run.OwnerKey, run.ProjectID, run.ID, "", "expert_self_timeout_no_recursion").Order("detected_at,id").Limit(1).Find(&episode).Error; err != nil {
		return err
	}
	if episode.ID == "" {
		return nil
	}
	var latest model.TeamGoalPatrolReport
	if err := tx.Where("owner_key = ? AND project_id = ? AND run_id = ?", run.OwnerKey, run.ProjectID, run.ID).Order("window_end DESC,id DESC").Limit(1).Find(&latest).Error; err != nil {
		return err
	}
	if latest.ID != "" && now-latest.WindowEnd < 3600 {
		return nil
	}
	s := TeamRunService{DB: tx}
	inspection, err := s.inspectTeamGoalPatrol(tx.Statement.Context, *run, now-3600, now)
	if err != nil {
		return err
	}
	return s.persistTeamGoalPatrolReport(run, inspection)
}

func recordTeamTaskQualifyingResultTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	before := task.LastQualifyingResultAt
	if err := refreshTeamTaskQualifyingResult(tx, run, &task); err != nil {
		return err
	}
	if task.LastQualifyingResultAt <= before {
		return nil
	}
	if err := tx.Model(&model.TeamTask{}).Where("id = ? AND run_id = ?", task.ID, run.ID).Updates(map[string]any{"last_qualifying_result_at": task.LastQualifyingResultAt, "result_anchor": task.ResultAnchor, "result_review_due_at": task.LastQualifyingResultAt + teamTaskResultReviewSeconds + 1}).Error; err != nil {
		return err
	}
	if !tx.Migrator().HasTable(&model.TeamTaskResultReviewEpisode{}) {
		return nil
	}
	lineage := task.TaskLineageID
	if lineage == "" {
		lineage = task.ID
	}
	slot := teamScopeKey("team-task-review-active/v1", run.OwnerKey, run.ProjectID, lineage)
	return tx.Model(&model.TeamTaskResultReviewEpisode{}).Where("active_slot = ? AND started_at < ?", slot, task.LastQualifyingResultAt).Updates(map[string]any{"active_slot": nil, "state": "resolved_by_result", "reason_code": "qualifying_task_result", "updated_at": task.LastQualifyingResultAt, "revision": gorm.Expr("revision + 1")}).Error
}

func teamPatrolHasTaskResultReview(report model.TeamGoalPatrolReport) bool {
	var input teamPatrolCompleteInput
	return common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input) == nil && input.TaskResultReviewPolicy == teamTaskResultReviewPolicy && len(input.TaskResultReviews) > 0
}

func cancelTeamTaskResultReviewsTx(tx *gorm.DB, run model.TeamRun, now int64) error {
	if !tx.Migrator().HasTable(&model.TeamTaskResultReviewEpisode{}) {
		return nil
	}
	return tx.Model(&model.TeamTaskResultReviewEpisode{}).Where("owner_key = ? AND project_id = ? AND run_id = ? AND active_slot IS NOT NULL", run.OwnerKey, run.ProjectID, run.ID).Updates(map[string]any{"active_slot": nil, "state": "canceled", "reason_code": "original_run_cancellation_completed", "updated_at": now, "revision": gorm.Expr("revision + 1")}).Error
}
