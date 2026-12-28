package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamTaskResultReviewPolicy = "team-task-no-result-review/v1"
const teamTaskResultReviewSeconds int64 = 6 * 3600
const teamTaskResultReviewBatch = 128

type teamTaskReviewNeighbor struct {
	TaskID                  string   `json:"task_id"`
	RunID                   string   `json:"run_id"`
	PlanVersion             int64    `json:"plan_version"`
	ParentTaskID            string   `json:"parent_task_id"`
	Ordinal                 int      `json:"ordinal"`
	State                   string   `json:"state"`
	Reason                  string   `json:"selection_reason"`
	SpecificationDigest     string   `json:"specification_digest"`
	RoleKey                 string   `json:"role_key"`
	Goal                    string   `json:"goal"`
	AcceptanceCriteria      []string `json:"acceptance_criteria"`
	FirstStartedAt          int64    `json:"first_started_at"`
	LastQualifyingResultAt  int64    `json:"last_qualifying_result_at"`
	ResultAnchor            string   `json:"result_anchor"`
	AttemptCount            int      `json:"attempt_count"`
	WaitingReason           string   `json:"waiting_reason"`
	NextAction              string   `json:"next_action"`
	DocumentVersionIDs      []string `json:"document_version_ids"`
	DocumentBindingStatus   string   `json:"document_binding_status"`
	DocumentReferenceStatus string   `json:"document_reference_status"`
	DocumentReferenceReason string   `json:"document_reference_reason,omitempty"`
}

type TeamTaskResultReviewScan struct {
	Scanned             int                         `json:"scanned"`
	Created             int                         `json:"created"`
	Unknown             int                         `json:"unknown"`
	DispatchDeferred    int                         `json:"dispatch_deferred"`
	ObservationDeferred int                         `json:"observation_deferred"`
	Failures            []teamTaskReviewScanFailure `json:"failures,omitempty"`
}

type teamTaskReviewScanFailure struct {
	RunID       string `json:"run_id"`
	TaskID      string `json:"task_id"`
	Stage       string `json:"stage"`
	ReasonCode  string `json:"reason_code"`
	ErrorDigest string `json:"error_digest"`
}

func taskReviewScanFailure(task model.TeamTask, stage string, err error) teamTaskReviewScanFailure {
	code := "database_or_evidence_error"
	var protocol *dto.TeamProtocolError
	if errors.As(err, &protocol) {
		code = protocol.Code
	} else if errors.Is(err, gorm.ErrRecordNotFound) {
		code = "source_record_missing"
	} else if errors.Is(err, context.DeadlineExceeded) {
		code = "bounded_scan_timeout"
	} else if errors.Is(err, context.Canceled) {
		code = "scan_canceled"
	}
	if code == "database_or_evidence_error" {
		message := strings.ToLower(err.Error())
		for _, known := range []struct{ pattern, code string }{{"no such table", "database_schema_missing"}, {"doesn't exist", "database_schema_missing"}, {"unknown column", "database_schema_missing"}, {"no such column", "database_schema_missing"}, {"database is locked", "database_write_busy"}, {"deadlock", "database_write_busy"}, {"integrity mismatch", "frozen_evidence_integrity_mismatch"}, {"timestamp has no evidence anchor", "result_evidence_anchor_missing"}, {"reservation conflict", "original_reservation_conflict"}} {
			if strings.Contains(message, known.pattern) {
				code = known.code
				break
			}
		}
	}
	return teamTaskReviewScanFailure{RunID: task.RunID, TaskID: task.ID, Stage: stage, ReasonCode: code, ErrorDigest: TeamBytesDigest([]byte(err.Error()))}
}

// This handler observes actual task evidence; it neither sends models nor
// obtains authority. Paused/OFF tasks still have durable due episodes.
func (s TeamRunService) ScanTaskResultReviews(ctx context.Context, now int64, limit int) (TeamTaskResultReviewScan, error) {
	var result TeamTaskResultReviewScan
	if s.DB == nil || now <= 0 {
		return result, errors.New("task review database and clock required")
	}
	if limit <= 0 || limit > teamTaskResultReviewBatch {
		limit = teamTaskResultReviewBatch
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var tasks []model.TeamTask
	// Scheduling this cursor is not business progress. Moving the due timestamp
	// after every observation prevents unknown/paused rows starving later tasks.
	liveRuns := s.DB.WithContext(ctx).Model(&model.TeamRun{}).Select("id").Where("state NOT IN ?", []string{"canceled", "completed", "succeeded"})
	if err := s.DB.WithContext(ctx).Where("(result_review_due_at IS NULL OR result_review_due_at <= ?) AND state NOT IN ? AND run_id IN (?)", now, []string{"succeeded", "canceled", "superseded"}, liveRuns).Order("result_review_due_at,id").Limit(limit).Find(&tasks).Error; err != nil {
		return result, err
	}
	scheduled := map[string]bool{}
	var scheduleError error
	for _, item := range tasks {
		var observed, created, unknown bool
		err := teamLifecycleTransaction(ctx, s.DB, item.RunID, func(tx *gorm.DB) error {
			var run model.TeamRun
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", item.RunID).First(&run).Error; err != nil {
				return err
			}
			if run.State == "canceled" || run.State == "completed" || run.State == "succeeded" {
				return nil
			}
			var task model.TeamTask
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND (result_review_due_at IS NULL OR result_review_due_at <= ?)", item.ID, now).First(&task).Error; errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			} else if err != nil {
				return err
			}
			var err error
			created, unknown, err = refreshTeamTaskResultReview(tx, run, &task, now)
			if err != nil {
				return err
			}
			observed = true
			return nil
		})
		if err != nil {
			result.Failures = append(result.Failures, taskReviewScanFailure(item, "task_observation", err))
			if ctx.Err() != nil {
				return result, err
			}
			if e := s.DB.WithContext(ctx).Model(&model.TeamTask{}).Where("id = ? AND run_id = ?", item.ID, item.RunID).Updates(map[string]any{"timing_status": "observation_failed", "result_review_due_at": now + 60}).Error; e != nil {
				return result, e
			}
			result.ObservationDeferred++
			if scheduleError == nil {
				scheduleError = err
			}
			continue
		}
		if observed {
			result.Scanned++
			if created {
				result.Created++
			}
			if unknown {
				result.Unknown++
			}
		}
		if scheduled[item.RunID] {
			continue
		}
		scheduled[item.RunID] = true
		// Preparation errors must never erase the persistent timeout fact.
		err = teamLifecycleTransaction(ctx, s.DB, item.RunID, func(tx *gorm.DB) error {
			var run model.TeamRun
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", item.RunID).First(&run).Error; err != nil {
				return err
			}
			return scheduleTeamTaskResultReview(tx, &run, now)
		})
		if err != nil {
			result.Failures = append(result.Failures, taskReviewScanFailure(item, "patrol_preparation", err))
			result.DispatchDeferred++
			if scheduleError == nil {
				scheduleError = err
			}
			if e := s.DB.WithContext(ctx).Model(&model.TeamTaskResultReviewEpisode{}).Where("run_id = ? AND active_slot IS NOT NULL AND report_id = ? AND reason_code <> ?", item.RunID, "", "expert_self_timeout_no_recursion").Updates(map[string]any{"state": "dispatch_deferred", "reason_code": "original_flow_preparation_failed", "next_check_at": now + 60, "updated_at": now}).Error; e != nil {
				return result, e
			}
		}
	}
	return result, scheduleError
}

func refreshTeamTaskResultReview(tx *gorm.DB, run model.TeamRun, task *model.TeamTask, now int64) (bool, bool, error) {
	inheritedAttempts := 0
	if task.TaskLineageID == "" {
		task.TaskLineageID = task.ID
	}
	if task.RootTaskID == "" && task.ParentTaskID == "" {
		task.RootTaskID = task.ID
	}
	// An explicit replacement is the only supported identity inheritance; a
	// matching title/task key or new version is never enough to erase its clock.
	if task.ReplacesTaskID != "" {
		var prior model.TeamTask
		err := tx.Where("id = ? AND run_id IN (?)", task.ReplacesTaskID, tx.Model(&model.TeamRun{}).Select("id").Where("owner_key = ? AND project_id = ?", run.OwnerKey, run.ProjectID)).First(&prior).Error
		if err != nil {
			return false, false, err
		}
		lineage := prior.TaskLineageID
		if lineage == "" {
			lineage = prior.ID
		}
		task.TaskLineageID = lineage
		inheritedAttempts = prior.AttemptCount
		if prior.FirstStartedAt == 0 {
			if err = tx.Model(&model.TeamModelStep{}).Select("COALESCE(MIN(sent_at),0)").Where("run_id = ? AND task_id = ? AND sent_at > 0", prior.RunID, prior.ID).Scan(&prior.FirstStartedAt).Error; err != nil {
				return false, false, err
			}
		}
		if prior.FirstStartedAt > 0 && (task.FirstStartedAt == 0 || prior.FirstStartedAt < task.FirstStartedAt) {
			task.FirstStartedAt = prior.FirstStartedAt
		}
		if prior.LastQualifyingResultAt > task.LastQualifyingResultAt {
			task.LastQualifyingResultAt, task.ResultAnchor = prior.LastQualifyingResultAt, prior.ResultAnchor
		}
	}
	var clock struct {
		First    int64
		Latest   int64
		Attempts int
	}
	// sent_at is set at the actual relay boundary, not grant reservation,
	// CreatedAt, retry creation or a completed response's update timestamp.
	if err := tx.Model(&model.TeamModelStep{}).Select("COALESCE(MIN(sent_at),0) AS first, COALESCE(MAX(sent_at),0) AS latest, COUNT(DISTINCT grant_id) AS attempts").Where("run_id = ? AND task_id = ? AND sent_at > 0", run.ID, task.ID).Scan(&clock).Error; err != nil {
		return false, false, err
	}
	if clock.First > 0 && (task.FirstStartedAt == 0 || clock.First < task.FirstStartedAt) {
		task.FirstStartedAt = clock.First
	}
	if task.ReplacesTaskID != "" {
		// A series of accepted replans can precede the first scan after upgrade.
		// Recover the earliest real send across the explicit lineage, rather
		// than stopping at an unobserved immediate predecessor.
		var lineageFirst int64
		lineageTasks := tx.Model(&model.TeamTask{}).Select("id").Where("run_id = ? AND (task_lineage_id = ? OR id = ?)", run.ID, task.TaskLineageID, task.TaskLineageID)
		if err := tx.Model(&model.TeamModelStep{}).Select("COALESCE(MIN(sent_at),0)").Where("run_id = ? AND task_id IN (?) AND sent_at > 0", run.ID, lineageTasks).Scan(&lineageFirst).Error; err != nil {
			return false, false, err
		}
		if lineageFirst > 0 && (task.FirstStartedAt == 0 || lineageFirst < task.FirstStartedAt) {
			task.FirstStartedAt = lineageFirst
		}
	}
	if inheritedAttempts+clock.Attempts > task.AttemptCount {
		task.AttemptCount = inheritedAttempts + clock.Attempts
	}
	if clock.First > 0 {
		var latest model.TeamModelStep
		if err := tx.Select("grant_id").Where("run_id = ? AND task_id = ? AND sent_at > 0", run.ID, task.ID).Order("sent_at DESC,id DESC").First(&latest).Error; err != nil {
			return false, false, err
		}
		if err := tx.Model(&model.TeamModelStep{}).Select("MIN(sent_at)").Where("run_id = ? AND task_id = ? AND grant_id = ? AND sent_at > 0", run.ID, task.ID, latest.GrantID).Scan(&task.CurrentAttemptStartedAt).Error; err != nil {
			return false, false, err
		}
	}
	if err := refreshTeamTaskQualifyingResult(tx, run, task); err != nil {
		return false, false, err
	}
	if err := refreshTeamTaskLineageResult(tx, run, task); err != nil {
		return false, false, err
	}
	task.ResultReviewDueAt = now + 60
	if task.FirstStartedAt == 0 {
		task.TimingStatus = "unknown_no_execution_evidence"
		return false, true, tx.Save(task).Error
	}
	task.TimingStatus = "verified_execution"
	anchorAt := task.FirstStartedAt
	anchor := teamScopeKey("task-start/v1", task.TaskLineageID, anchorAt)
	if task.LastQualifyingResultAt > 0 {
		anchorAt, anchor = task.LastQualifyingResultAt, task.ResultAnchor
	}
	if anchor == "" {
		return false, true, errors.New("task result timestamp has no evidence anchor")
	}
	slot := teamScopeKey("team-task-review-active/v1", run.OwnerKey, run.ProjectID, task.TaskLineageID)
	var active model.TeamTaskResultReviewEpisode
	err := tx.Where("active_slot = ?", slot).First(&active).Error
	if err == nil {
		// Only a verified new result closes an episode. A report/retry/version
		// never releases its active slot or buys another expert invocation.
		if task.LastQualifyingResultAt > active.StartedAt && anchor != active.ResultAnchor {
			if err = tx.Model(&active).Updates(map[string]any{"active_slot": nil, "state": "resolved_by_result", "reason_code": "qualifying_task_result", "updated_at": now, "revision": gorm.Expr("revision + 1")}).Error; err != nil {
				return false, false, err
			}
		} else {
			if active.ReportID == "" && active.ReasonCode != "expert_self_timeout_no_recursion" {
				state, reason := teamTaskReviewDispatchState(tx, run, *task, now)
				if err = tx.Model(&active).Updates(map[string]any{"state": state, "reason_code": reason, "next_check_at": now + 60, "updated_at": now}).Error; err != nil {
					return false, false, err
				}
			}
			return false, false, tx.Save(task).Error
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, false, err
	}
	if now <= anchorAt+teamTaskResultReviewSeconds {
		task.ResultReviewDueAt = anchorAt + teamTaskResultReviewSeconds + 1
		return false, false, tx.Save(task).Error
	}
	neighbors, err := teamTaskReviewNeighborhood(tx, run, *task)
	if err != nil {
		return false, false, err
	}
	body, err := common.Marshal(neighbors)
	if err != nil {
		return false, false, err
	}
	ids := []string{}
	for _, n := range neighbors {
		if n.TaskID != task.ID {
			ids = append(ids, n.TaskID)
		}
	}
	idsBody, _ := common.Marshal(ids)
	state, reason := teamTaskReviewDispatchState(tx, run, *task, now)
	key := teamScopeKey(teamTaskResultReviewPolicy, run.OwnerKey, run.ProjectID, task.TaskLineageID, anchor)
	episode := model.TeamTaskResultReviewEpisode{ID: key, EpisodeKey: key, ActiveSlot: &slot, OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, RunID: run.ID, TaskID: task.ID, TaskLineageID: task.TaskLineageID, PolicyVersion: teamTaskResultReviewPolicy, ResultAnchor: anchor, StartedAt: anchorAt, DetectedAt: now, ElapsedSeconds: now - anchorAt, NeighboringTaskIDsJSON: model.TeamDocument(idsBody), NeighborhoodJSON: model.TeamDocument(body), NeighborhoodDigest: TeamBytesDigest(body), State: state, ReasonCode: reason, NextCheckAt: now + 60, Revision: 1, CreatedAt: now, UpdatedAt: now}
	created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&episode)
	if created.Error != nil {
		return false, false, created.Error
	}
	return created.RowsAffected == 1, false, tx.Save(task).Error
}

func teamTaskReviewDispatchState(tx *gorm.DB, run model.TeamRun, task model.TeamTask, now int64) (string, string) {
	if task.RoleKey == model.TeamRoleTechnicalExpert || task.Purpose == teamGoalPatrolTask {
		return "dispatch_deferred", "expert_self_timeout_no_recursion"
	}
	if !teamFlowRunStateEligible(run.State) {
		return "dispatch_deferred", "run_paused_or_terminal"
	}
	if !common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) {
		return "dispatch_deferred", "team_execution_disabled"
	}
	if !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_ENABLED", false) || !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_EXECUTION_ENABLED", false) {
		return "dispatch_deferred", "original_flow_lane_disabled"
	}
	activity := ReadTeamPatrolActivity(tx, run.UserID, now)
	if !activity.AllowModelReview {
		if activity.State == "idle_skipped" {
			return "dispatch_deferred", "review_deferred_idle"
		}
		return "dispatch_deferred", "activity_unknown"
	}
	return "pending", "expert_review_required"
}

func teamTaskReviewNeighborhood(tx *gorm.DB, run model.TeamRun, task model.TeamTask) ([]teamTaskReviewNeighbor, error) {
	current := func(t model.TeamTask, reason string) teamTaskReviewNeighbor {
		var spec dto.TeamPlannedTask
		_ = common.DecodeJsonStrict([]byte(t.Specification), &spec)
		ids, status, missing := teamTaskReviewDocumentReferences(t)
		return teamTaskReviewNeighbor{TaskID: t.ID, RunID: t.RunID, PlanVersion: t.PlanVersion, ParentTaskID: t.ParentTaskID, Ordinal: t.Ordinal, State: t.State, Reason: reason, SpecificationDigest: TeamBytesDigest([]byte(t.Specification)), RoleKey: t.RoleKey, Goal: spec.Goal, AcceptanceCriteria: spec.AcceptanceCriteria, FirstStartedAt: t.FirstStartedAt, LastQualifyingResultAt: t.LastQualifyingResultAt, ResultAnchor: t.ResultAnchor, AttemptCount: t.AttemptCount, WaitingReason: t.WaitingReason, NextAction: t.NextAction, DocumentVersionIDs: ids, DocumentBindingStatus: t.DocumentBindingStatus, DocumentReferenceStatus: status, DocumentReferenceReason: missing}
	}
	out := []teamTaskReviewNeighbor{current(task, "current")}
	seen := map[string]bool{task.ID: true}
	predecessors := tx.Model(&model.TeamTaskDependency{}).Select("depends_on_id").Where("run_id = ? AND task_id = ?", run.ID, task.ID)
	successors := tx.Model(&model.TeamTaskDependency{}).Select("task_id").Where("run_id = ? AND depends_on_id = ?", run.ID, task.ID)
	direct := map[string]string{}
	var first, other []model.TeamTask
	if err := tx.Where("(id IN (?) OR id IN (?)) AND id <> ? AND run_id IN (?)", predecessors, successors, task.ID, tx.Model(&model.TeamRun{}).Select("id").Where("owner_key = ? AND project_id = ?", run.OwnerKey, run.ProjectID)).Clauses(clause.OrderBy{Expression: clause.Expr{SQL: "ABS(ordinal - ?), CASE WHEN id IN (?) THEN 0 ELSE 1 END, id", Vars: []any{task.Ordinal, predecessors}}}).Limit(5).Find(&first).Error; err != nil {
		return nil, err
	}
	for _, n := range first {
		var count int64
		if err := tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, task.ID, n.ID).Count(&count).Error; err != nil {
			return nil, err
		}
		direct[n.ID] = "direct_successor"
		if count > 0 {
			direct[n.ID] = "direct_predecessor"
		}
	}
	// Only immediate dependency edges and same-parent siblings, never an
	// unrelated run or transitive traversal. At most six frozen task records.
	if err := tx.Where("run_id = ? AND plan_version = ? AND (parent_task_id = ? OR (parent_task_id IS NULL AND ? = ''))", run.ID, task.PlanVersion, task.ParentTaskID, task.ParentTaskID).Clauses(clause.OrderBy{Expression: clause.Expr{SQL: "ABS(ordinal - ?), CASE WHEN ordinal < ? THEN 0 ELSE 1 END, id", Vars: []any{task.Ordinal, task.Ordinal}}}).Limit(6).Find(&other).Error; err != nil {
		return nil, err
	}
	distance := func(t model.TeamTask) int {
		d := t.Ordinal - task.Ordinal
		if d < 0 {
			return -d
		}
		return d
	}
	less := func(a, b model.TeamTask, edge bool) bool {
		if distance(a) != distance(b) {
			return distance(a) < distance(b)
		}
		if edge && direct[a.ID] != direct[b.ID] {
			return direct[a.ID] == "direct_predecessor"
		}
		if (a.Ordinal < task.Ordinal) != (b.Ordinal < task.Ordinal) {
			return a.Ordinal < task.Ordinal
		}
		return a.ID < b.ID
	}
	sort.Slice(first, func(i, j int) bool { return less(first[i], first[j], true) })
	sort.Slice(other, func(i, j int) bool { return less(other[i], other[j], false) })
	for _, group := range [][]model.TeamTask{first, other} {
		for _, t := range group {
			if seen[t.ID] {
				continue
			}
			reason := direct[t.ID]
			if reason == "" {
				reason = "same_parent_plan_neighbor"
			}
			out = append(out, current(t, reason))
			seen[t.ID] = true
			if len(out) == 6 {
				return out, nil
			}
		}
	}
	return out, nil
}

func teamTaskReviewDocumentReferences(task model.TeamTask) ([]string, string, string) {
	ids := []string{}
	raw := strings.TrimSpace(string(task.DocumentVersionIDsJSON))
	if raw == "" || raw == "null" {
		return ids, "missing", "document_versions_not_recorded"
	}
	if common.DecodeJsonStrict([]byte(raw), &ids) != nil || len(ids) > 256 {
		return []string{}, "missing", "document_version_index_invalid"
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !validTeamIdentifier(id) || seen[id] {
			return []string{}, "missing", "document_version_index_invalid"
		}
		seen[id] = true
	}
	if task.DocumentBindingStatus == "document_versions_missing" {
		return ids, "partial", "accepted_document_versions_missing"
	}
	if task.DocumentBindingStatus != "accepted_inputs_bound" {
		return ids, "unknown", "document_binding_status_unknown"
	}
	return ids, "recorded", ""
}
