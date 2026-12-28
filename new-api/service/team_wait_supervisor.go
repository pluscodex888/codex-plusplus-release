package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TeamWaitPolicyVersion = "team-wait-observation/v1"
const teamWaitCursorID = "team-wait-supervisor/v1"
const teamWaitBatchLimit = 100

// TeamWaitService observes server facts; it never advances business state.
type TeamWaitService struct {
	DB  *gorm.DB
	Now func() time.Time
}

func (s TeamWaitService) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

type TeamWaitScanSummary struct {
	PlannerRejections int     `json:"planner_rejections"`
	ReadyFacts        int     `json:"ready_facts"`
	AfterReadyID      int64   `json:"after_ready_id"`
	Events            int     `json:"events"`
	Rechecked         int     `json:"rechecked"`
	Runs              int     `json:"runs"`
	AfterEventID      int64   `json:"after_event_id"`
	AfterRunID        string  `json:"after_run_id"`
	Busy              bool    `json:"busy"`
	Disabled          bool    `json:"disabled"`
	DeferredEventIDs  []int64 `json:"deferred_event_ids,omitempty"`
}

// List is a bounded owner-scoped read. AsOf is response time, not progress.
func (s TeamWaitService) List(ctx context.Context, owner TeamOwner, runID string) (*dto.TeamWaitSnapshot, error) {
	if s.DB == nil {
		return nil, errors.New("team wait database is required")
	}
	ownerKey, err := dispatchOwner(owner)
	if err != nil {
		return nil, err
	}
	var run model.TeamRun
	if err = s.DB.WithContext(ctx).Select("id,owner_key,user_id,answer_user_id,version,worker_epoch,workspace_epoch,session_id").Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", runID, ownerKey, owner.UserID, owner.AnswerUserID).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_run_not_found", 404, "team run was not found")
		}
		return nil, err
	}
	var rows []model.TeamWaitRecord
	if err = s.DB.WithContext(ctx).Where("owner_key = ? AND run_id = ? AND user_id = ? AND answer_user_id = ?", ownerKey, runID, owner.UserID, owner.AnswerUserID).Order("CASE WHEN state = 'resolved' THEN 1 ELSE 0 END, deadline_at, id").Limit(teamWaitBatchLimit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := &dto.TeamWaitSnapshot{Schema: TeamWaitPolicyVersion, RunID: runID, AsOf: s.now().Unix(), Items: []dto.TeamWaitItem{}, Truncated: len(rows) > teamWaitBatchLimit}
	if len(rows) > teamWaitBatchLimit {
		rows = rows[:teamWaitBatchLimit]
	}
	// At most one extra bounded query distinguishes old ready assignments even
	// before the next scanner pass. Historical rows remain visible.
	readyIDs := []string{}
	for _, row := range rows {
		if row.Kind == "task_ready_dispatch" || row.Kind == teamTaskBudgetWait {
			readyIDs = append(readyIDs, row.SubjectID)
		}
	}
	currentTasks := map[string]model.TeamTask{}
	if len(readyIDs) > 0 {
		var tasks []model.TeamTask
		if err = s.DB.WithContext(ctx).Select("id,plan_version,worker_epoch,version").Where("run_id = ? AND id IN ?", run.ID, readyIDs).Limit(teamWaitBatchLimit).Find(&tasks).Error; err != nil {
			return nil, err
		}
		for _, task := range tasks {
			currentTasks[task.ID] = task
		}
	}
	for _, row := range rows {
		currentScope := row.RunVersion == run.Version && row.WorkerEpoch == run.WorkerEpoch && row.WorkspaceEpoch == run.WorkspaceEpoch && row.SessionID == run.SessionID
		if row.Kind == "task_ready_dispatch" || row.Kind == teamTaskBudgetWait {
			task, ok := currentTasks[row.SubjectID]
			currentScope = currentScope && ok && task.PlanVersion == row.RunVersion && task.WorkerEpoch == row.WorkerEpoch && task.Version == row.TaskRevision
		}
		out.ObservedAt = max(out.ObservedAt, row.ObservedAt)
		out.Items = append(out.Items, dto.TeamWaitItem{ID: row.ID, Kind: row.Kind, State: row.State, ReasonCode: row.ReasonCode, ResponsibleRole: row.ResponsibleRole, SubjectID: row.SubjectID, TaskRevision: row.TaskRevision, SourceKind: row.SourceKind, SourceID: row.SourceID, SourceTaskID: row.SourceTaskID, SourceReceiptID: row.SourceReceiptID, LastBlockCode: row.LastBlockCode, LastBlockAt: row.LastBlockAt, RunVersion: row.RunVersion, WorkerEpoch: row.WorkerEpoch, WorkspaceEpoch: row.WorkspaceEpoch, CurrentScope: currentScope, EvidenceRef: row.EvidenceRef, PatrolReportID: row.PatrolReportID, StartedAt: row.StartedAt, DeadlineAt: row.DeadlineAt, ObservedAt: row.ObservedAt, ResolvedAt: row.ResolvedAt, NextAction: row.NextAction, Authorization: "none"})
		if row.Kind == teamTaskBudgetWait {
			count := max(int64(0), row.Revision-1)
			out.Items[len(out.Items)-1].NextCheckAt = row.NextCheckAt
			out.Items[len(out.Items)-1].CheckCount = &count
		}
	}
	return out, nil
}

// Scan has a five-second whole-pass deadline. Independent bounded lanes
// ingest execution/ready facts, recheck due waits, and rotate canonical roots. No network/model
// work or long transaction occurs, and the cursor advances only after writes.
func (s TeamWaitService) Scan(ctx context.Context, limit int) (TeamWaitScanSummary, error) {
	result := TeamWaitScanSummary{}
	if s.DB == nil {
		return result, errors.New("team wait database is required")
	}
	if limit < 1 || limit > teamWaitBatchLimit {
		limit = teamWaitBatchLimit
	}
	work, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db := s.DB.WithContext(work)
	if common.GetEnvOrDefaultBool("TEAM_WAIT_SUPERVISOR_ENABLED", false) {
		var err error
		result.PlannerRejections, err = s.ObservePlannerRejections(work, limit)
		if err != nil {
			return result, err
		}
	}
	now := s.now().Unix()
	lease := common.GetUUID()
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.TeamWaitScanCursor{ID: teamWaitCursorID}).Error; err != nil {
		return result, err
	}
	changed := db.Model(&model.TeamWaitScanCursor{}).Where("id = ? AND lease_until <= ?", teamWaitCursorID, now).Updates(map[string]any{"lease_owner": lease, "lease_until": now + 10, "revision": gorm.Expr("revision + 1")})
	if changed.Error != nil {
		return result, changed.Error
	}
	if changed.RowsAffected != 1 {
		result.Busy = true
		return result, nil
	}
	var cursor model.TeamWaitScanCursor
	if err := db.First(&cursor, "id = ? AND lease_owner = ?", teamWaitCursorID, lease).Error; err != nil {
		return result, err
	}
	defer func() {
		release, c := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer c()
		s.DB.WithContext(release).Model(&model.TeamWaitScanCursor{}).Where("id = ? AND lease_owner = ? AND revision = ?", cursor.ID, lease, cursor.Revision).Updates(map[string]any{"lease_owner": "", "lease_until": 0})
	}()
	result.AfterEventID, result.AfterRunID, result.AfterReadyID = cursor.AfterEventID, cursor.AfterRunID, cursor.AfterReadyID
	checkpoint := func(complete bool) error {
		updates := map[string]any{"after_event_id": result.AfterEventID, "after_run_id": result.AfterRunID, "after_ready_id": result.AfterReadyID}
		if complete {
			updates["last_completed_at"] = now
		}
		r := db.Model(&model.TeamWaitScanCursor{}).Where("id = ? AND lease_owner = ? AND revision = ? AND lease_until > ?", cursor.ID, lease, cursor.Revision, s.now().Unix()).Updates(updates)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errors.New("team wait scan lease lost")
		}
		return nil
	}
	var events []model.TeamDispatchEvent
	if err := db.Select("id,dispatch_id,state,created_at").Where("id > ? AND state IN ?", cursor.AfterEventID, []string{TeamDispatchSucceeded, TeamDispatchFailed, TeamDispatchCanceled}).Order("id").Limit(limit).Find(&events).Error; err != nil {
		return result, err
	}
	for _, event := range events {
		if err := work.Err(); err != nil {
			return result, err
		}
		if err := s.observeTerminal(db, event, now); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				result.DeferredEventIDs = append(result.DeferredEventIDs, event.ID)
				// No trustworthy owner can be inferred from an orphan. Retain a
				// private durable gap rather than expose it to another run or
				// silently lose it when advancing the public event high water.
				gap := model.TeamWaitRecord{ID: teamScopeKey(TeamWaitPolicyVersion, "unscoped-source-gap", event.ID), PolicyVersion: TeamWaitPolicyVersion, Kind: "source_gap", SubjectID: event.DispatchID, SourceEventID: event.ID, EvidenceRef: fmt.Sprintf("team-dispatch-event:%d", event.ID), State: "unknown", ReasonCode: "terminal_source_unavailable", ResponsibleRole: model.TeamRoleAssistant, NextAction: "restore_original_dispatch_scope_before_reconciliation", StartedAt: event.CreatedAt, ObservedAt: now, CreatedAt: now, Revision: 1}
				if e := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&gap).Error; e != nil {
					return result, e
				}
			} else {
				return result, err
			}
		}
		result.Events++
		result.AfterEventID = event.ID
		if err := checkpoint(false); err != nil {
			return result, err
		}
	}
	var ready []model.TeamTaskReadyFact
	if err := db.Where("id > ?", cursor.AfterReadyID).Order("id").Limit(limit).Find(&ready).Error; err != nil {
		return result, err
	}
	for _, fact := range ready {
		if err := s.observeReadyFact(db, fact, now); err != nil {
			return result, err
		}
		result.ReadyFacts++
		result.AfterReadyID = fact.ID
		if err := checkpoint(false); err != nil {
			return result, err
		}
	}
	if err := s.scanDispatchStarts(db, limit, now); err != nil {
		return result, err
	}
	var pending []model.TeamWaitRecord
	kinds := []string{"dispatch_completion_ack", "task_ready_dispatch"}
	if common.GetEnvOrDefaultBool("TEAM_WAIT_SUPERVISOR_ENABLED", false) {
		kinds = append(kinds, "dispatch_start", teamPlannerDeadlineWait)
	}
	if common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_ENABLED", false) {
		kinds = append(kinds, "assistant_hourly_execution", "expert_hourly_execution")
	}
	if err := db.Where("(kind IN ? AND state IN ?) OR (kind = ? AND state = ?)", kinds, []string{"pending", "overdue", "unknown"}, teamTaskBudgetWait, "deferred").Where("next_check_at <= ?", now).Order("next_check_at,id").Limit(limit).Find(&pending).Error; err != nil {
		return result, err
	}
	for _, row := range pending {
		var err error
		if row.Kind == teamTaskBudgetWait {
			err = s.refreshTaskBudget(db, row, now)
		} else if row.Kind == teamPlannerDeadlineWait {
			err = s.refreshPlannerDeadline(db, row, now)
		} else if row.Kind == "dispatch_start" {
			err = s.refreshDispatchStart(db, row, now)
		} else if row.Kind == "task_ready_dispatch" {
			err = s.refreshReadyDispatch(db, row, now)
		} else if row.Kind == "assistant_hourly_execution" || row.Kind == "expert_hourly_execution" {
			err = s.refreshFlowCheckExecution(db, row, now)
		} else {
			err = s.refreshAcknowledgement(db, row, now)
		}
		if err != nil {
			return result, err
		}
		result.Rechecked++
	}
	var runs []model.TeamRun
	runQuery := db.Model(&model.TeamRun{}).Select("id,owner_key,user_id,answer_user_id,project_id,session_id,workspace_epoch,version,worker_epoch,created_at,state,parent_run_id,workstream_kind").Where("id > ? AND created_at > 0", cursor.AfterRunID)
	activeStates := []string{"planning", "awaiting_client_commit", "running", "awaiting_quiescence", "awaiting_user"}
	if common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_ENABLED", false) {
		// A run can pause between real admission and the first scan. Ingest its
		// latest admitted identity once even then; only active runs schedule new
		// hourly waits. Historical execution waits use the separate due lane.
		newer := db.Table("team_goal_patrol_checks AS newer").Select("1").Where("newer.owner_key = fc.owner_key AND newer.user_id = fc.user_id AND newer.answer_user_id = fc.answer_user_id AND newer.project_id = fc.project_id AND newer.canonical_root_id = fc.canonical_root_id AND newer.kind = fc.kind AND newer.schema = fc.schema AND newer.execution_schema = fc.execution_schema AND (newer.admitted_at > fc.admitted_at OR (newer.admitted_at = fc.admitted_at AND newer.id > fc.id))")
		observed := db.Table("team_wait_records AS observed").Select("1").Where("observed.owner_key = fc.owner_key AND observed.run_id = fc.canonical_root_id AND observed.subject_id = fc.id AND observed.kind IN ?", []string{"assistant_hourly_execution", "expert_hourly_execution"})
		unobserved := db.Table("team_goal_patrol_checks AS fc").Select("1").Where("fc.owner_key = team_runs.owner_key AND fc.user_id = team_runs.user_id AND fc.answer_user_id = team_runs.answer_user_id AND fc.project_id = team_runs.project_id AND fc.canonical_root_id = team_runs.id AND fc.schema = ? AND fc.execution_schema = ? AND fc.kind IN ? AND fc.admitted_at > 0", TeamFlowCheckSchema, teamFlowExecutionSchema, []string{TeamAssistantFlowCheck, TeamExpertFlowCheck}).Where("NOT EXISTS (?) AND NOT EXISTS (?)", newer, observed)
		runQuery = runQuery.Where("state IN ? OR EXISTS (?)", activeStates, unobserved)
	} else {
		runQuery = runQuery.Where("state IN ?", activeStates)
	}
	if err := runQuery.Where("(parent_run_id IS NULL OR parent_run_id = '') AND (workstream_kind IS NULL OR workstream_kind <> 'intake')").Order("id").Limit(limit).Find(&runs).Error; err != nil {
		return result, err
	}
	for _, run := range runs {
		if err := work.Err(); err != nil {
			return result, err
		}
		if err := s.observeHourly(db, run, now); err != nil {
			return result, err
		}
		result.Runs++
		result.AfterRunID = run.ID
		if err := checkpoint(false); err != nil {
			return result, err
		}
	}
	if len(runs) < limit {
		result.AfterRunID = ""
	}
	if err := checkpoint(true); err != nil {
		return result, err
	}
	return result, nil
}

func teamWaitBase(run model.TeamRun, kind, subject string, now int64) model.TeamWaitRecord {
	return model.TeamWaitRecord{ID: teamScopeKey(TeamWaitPolicyVersion, run.OwnerKey, run.ID, kind, subject), OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, RunID: run.ID, CanonicalRootID: run.ID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, PolicyVersion: TeamWaitPolicyVersion, Kind: kind, SubjectID: subject, State: "pending", ResponsibleRole: model.TeamRoleAssistant, ObservedAt: now, CreatedAt: now, Revision: 1}
}

func (s TeamWaitService) observeTerminal(db *gorm.DB, event model.TeamDispatchEvent, now int64) error {
	var dispatch model.TeamDispatchRecord
	if err := db.Select("id,owner_key,user_id,answer_user_id,run_id,session_id,workspace_epoch,run_version,worker_epoch").First(&dispatch, "id = ?", event.DispatchID).Error; err != nil {
		return err
	}
	var run model.TeamRun
	if err := db.Select("id,owner_key,user_id,answer_user_id,session_id,workspace_epoch,version,worker_epoch").First(&run, "id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", dispatch.RunID, dispatch.OwnerKey, dispatch.UserID, dispatch.AnswerUserID).Error; err != nil {
		return err
	}
	row := teamWaitBase(run, "dispatch_completion_ack", dispatch.ID, now)
	row.ID = teamScopeKey(row.ID, event.ID)
	row.SourceEventID = event.ID
	row.SessionID, row.WorkspaceEpoch, row.RunVersion, row.WorkerEpoch = dispatch.SessionID, dispatch.WorkspaceEpoch, dispatch.RunVersion, dispatch.WorkerEpoch
	row.StartedAt, row.DeadlineAt, row.NextCheckAt = event.CreatedAt, event.CreatedAt+30, now
	row.EvidenceRef = fmt.Sprintf("team-dispatch-event:%d", event.ID)
	row.ReasonCode = "completion_ack_pending"
	row.NextAction = "read_original_dispatch_inbox_and_ack"
	if event.CreatedAt <= 0 {
		row.State = "unknown"
		row.ReasonCode = "completion_time_unavailable"
		row.DeadlineAt = 0
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	return nil
}

func (s TeamWaitService) refreshAcknowledgement(db *gorm.DB, row model.TeamWaitRecord, now int64) error {
	// Read only receipts for this immutable dispatch. A row timestamp or scan is
	// never evidence of consumption. The bounded JSON decode cannot scan history.
	var events []model.TeamDispatchEvent
	if err := db.Select("id,payload,created_at").Where("dispatch_id = ? AND state = ? AND id > ?", row.SubjectID, "acknowledged", row.SourceEventID).Order("id DESC").Limit(teamWaitBatchLimit + 1).Find(&events).Error; err != nil {
		return err
	}
	state, reason, resolved := row.State, row.ReasonCode, int64(0)
	if row.DeadlineAt > 0 {
		state = "pending"
		if now >= row.DeadlineAt {
			state = "overdue"
		}
		reason = "completion_ack_pending"
	}
	if len(events) > teamWaitBatchLimit {
		state, reason = "unknown", "ack_evidence_truncated"
		events = events[:teamWaitBatchLimit]
	}
	for _, event := range events {
		var ack struct {
			ObservedEventID int64 `json:"observed_event_id"`
		}
		if common.Unmarshal([]byte(event.Payload), &ack) == nil && ack.ObservedEventID >= row.SourceEventID {
			state, reason, resolved = "resolved", "completion_ack_observed", event.CreatedAt
			break
		}
	}
	next := now + 15
	if state == "resolved" {
		next = 0
	}
	changed := db.Model(&model.TeamWaitRecord{}).Where("id = ? AND revision = ?", row.ID, row.Revision).Updates(map[string]any{"state": state, "reason_code": reason, "observed_at": now, "next_check_at": next, "resolved_at": resolved, "revision": row.Revision + 1})
	return changed.Error
}

func (s TeamWaitService) observeHourly(db *gorm.DB, run model.TeamRun, now int64) error {
	if run.OwnerKey != teamScopeKey(run.UserID, run.AnswerUserID) || run.CreatedAt > now {
		return nil
	}
	// Do not mint an expert invocation. Its existing report/admission identity
	// remains the only quota and billing authority.
	var report model.TeamGoalPatrolReport
	err := db.Select("id,expert_admitted_at,expert_state,expert_model_step_id,expert_result_digest").Where("owner_key = ? AND project_id = ? AND run_id = ?", run.OwnerKey, run.ProjectID, run.ID).Order("expert_admitted_at DESC,created_at DESC,id DESC").First(&report).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if report.ExpertAdmittedAt > 0 {
		// Resolving this admission wait does not claim the audit completed.
		if err := db.Model(&model.TeamWaitRecord{}).Where("owner_key = ? AND run_id = ? AND kind = ? AND state <> ? AND started_at <= ?", run.OwnerKey, run.ID, "expert_hourly_check", "resolved", report.ExpertAdmittedAt).Updates(map[string]any{"state": "resolved", "reason_code": "original_patrol_admission_observed", "patrol_report_id": report.ID, "observed_at": now, "resolved_at": report.ExpertAdmittedAt, "next_action": "read_original_patrol_result"}).Error; err != nil {
			return err
		}
	}
	for _, kind := range []string{"assistant_hourly_check", "expert_hourly_check"} {
		baseline := run.CreatedAt
		var check model.TeamGoalPatrolCheck
		if common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_ENABLED", false) {
			flowKind := TeamAssistantFlowCheck
			if kind == "expert_hourly_check" {
				flowKind = TeamExpertFlowCheck
			}
			// Only original admitted executions set the rolling baseline. New
			// pending reports and their timestamps must not move this deadline.
			err := db.Select(teamWaitFlowCheckColumns).Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND project_id = ? AND canonical_root_id = ? AND kind = ? AND schema = ? AND execution_schema = ? AND admitted_at > 0", run.OwnerKey, run.UserID, run.AnswerUserID, run.ProjectID, run.ID, flowKind, TeamFlowCheckSchema, teamFlowExecutionSchema).Order("admitted_at DESC,id DESC").First(&check).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if check.ID != "" {
				baseline = max(baseline, check.AdmittedAt)
				// This resolves admission only. Execution and document ACK have
				// a separate wait so a successful claim cannot hide a stuck model.
				if err := db.Model(&model.TeamWaitRecord{}).Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND run_id = ? AND kind = ? AND state <> ? AND started_at <= ?", run.OwnerKey, run.UserID, run.AnswerUserID, run.ID, kind, "resolved", check.AdmittedAt).Updates(map[string]any{"state": "resolved", "reason_code": "original_flow_admission_observed", "patrol_report_id": check.ReportID, "observed_at": now, "resolved_at": check.AdmittedAt, "next_action": "read_original_flow_execution"}).Error; err != nil {
					return err
				}
				if err := s.observeFlowCheckExecution(db, run, check, now); err != nil {
					return err
				}
			}
		}
		if !teamFlowRunStateEligible(run.State) {
			continue
		}
		if kind == "expert_hourly_check" && report.ExpertAdmittedAt > baseline {
			baseline = report.ExpertAdmittedAt
		}
		if now < baseline+3600 {
			continue
		}
		row := teamWaitBase(run, kind, strconv.FormatInt(baseline, 10), now)
		row.StartedAt, row.DeadlineAt = baseline+3600, baseline+3660
		row.ReasonCode = "hourly_check_pending"
		row.NextAction = "await_versioned_read_only_check_admission"
		row.EvidenceRef = "team-run:" + run.ID
		if kind == "expert_hourly_check" {
			row.ResponsibleRole = model.TeamRoleTechnicalExpert
			row.PatrolReportID = report.ID
			if report.ID != "" {
				row.EvidenceRef = "team-goal-patrol:" + report.ID
			}
			if report.ExpertAdmittedAt > 0 && report.ExpertState != "completed" && report.ExpertState != "failed" {
				row.ReasonCode = "existing_expert_patrol_unresolved"
				row.NextAction = "reconcile_original_patrol_identity"
			}
		}
		if check.ID != "" && !teamFlowCheckPerformed(check) {
			row.ReasonCode, row.NextAction = "existing_flow_check_unresolved", "reconcile_original_check_without_redispatch"
			row.PatrolReportID, row.EvidenceRef = check.ReportID, "team-flow-check:"+check.ID
		}
		if now >= row.DeadlineAt {
			row.State = "overdue"
		}
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		// Only observation fields and linked existing evidence change. The first
		// due/deadline remain fixed; a later report is not a performed audit.
		if err := db.Model(&model.TeamWaitRecord{}).Where("id = ? AND state <> ?", row.ID, "resolved").Updates(map[string]any{"observed_at": now, "state": row.State, "patrol_report_id": row.PatrolReportID, "evidence_ref": row.EvidenceRef, "reason_code": row.ReasonCode, "next_action": row.NextAction}).Error; err != nil {
			return err
		}
	}
	return nil
}
