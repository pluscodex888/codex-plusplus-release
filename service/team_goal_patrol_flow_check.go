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

const TeamFlowCheckSchema = "team-flow-check/v1"
const TeamAssistantFlowCheck = "assistant_flow_check"
const TeamExpertFlowCheck = "expert_flow_check"
const teamFlowCheckLimit = 100

func teamFlowCheckPerformed(row model.TeamGoalPatrolCheck) bool {
	return row.ExecutionSchema == teamFlowExecutionSchema && row.State == "completed" && row.ResultValidatedAt > 0 && row.DocumentAcknowledgedAt > 0 && row.DocumentReceiptID != ""
}

// The old patrol timer owns report production. This gate adds facts only;
// without an original report the existing hourly wait remains pending.
func attachTeamGoalPatrolFlowChecksTx(tx *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport, now int64) error {
	if !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_ENABLED", false) {
		return nil
	}
	if report.ExpertQueueState == "idle_canceled_before_claim" || report.ExpertQueueState == "idle_skipped" {
		return nil
	}
	if report.ActiveAttemptID != "" {
		effective, err := effectiveTeamPatrolReport(tx, report)
		if err != nil {
			return err
		}
		if effective.ExpertQueueState == "idle_canceled_before_claim" {
			return nil
		}
	}
	if !ReadTeamPatrolActivity(tx, run.UserID, now).AllowModelReview {
		return nil // Timer facts remain; no new model-review assignments while idle.
	}
	taskReview := teamPatrolHasTaskResultReview(report)
	if run.UserID <= 0 || run.AnswerUserID == "" || run.OwnerKey != teamScopeKey(run.UserID, run.AnswerUserID) || !teamFlowRunStateEligible(run.State) || !taskReview && (run.ParentRunID != "" || run.WorkstreamKind == "intake" || run.CreatedAt <= 0 || report.WindowEnd < run.CreatedAt+3600) {
		return nil
	}
	if report.OwnerKey != run.OwnerKey || report.ProjectID != run.ProjectID || report.RunID != run.ID {
		return errors.New("team flow check report scope mismatch")
	}
	for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
		var prior model.TeamGoalPatrolCheck
		err := tx.Where("owner_key = ? AND canonical_root_id = ? AND kind = ? AND report_id <> ? AND state NOT IN ?", run.OwnerKey, run.ID, kind, report.ID, []string{"completed", "canceled", "failed"}).Order("created_at DESC,id DESC").First(&prior).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if prior.PriorCheckID != "" {
			priorID := prior.PriorCheckID
			prior = model.TeamGoalPatrolCheck{}
			if err = tx.Where("id = ? AND owner_key = ? AND canonical_root_id = ? AND kind = ?", priorID, run.OwnerKey, run.ID, kind).First(&prior).Error; err != nil {
				return err
			}
		}
		if kind == TeamExpertFlowCheck {
			// A gate enabled after an old reservation must first retain that
			// reservation, not invent a new expert identity on the new report.
			if prior.ID == "" && report.ExpertQueueState == "prior_patrol_pending" {
				var roots []model.TeamGoalPatrolReport
				if err = tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND id <> ? AND expert_scheduled_task_id <> ''", run.OwnerKey, run.ProjectID, run.ID, report.ID).Order("created_at DESC,id DESC").Limit(teamFlowCheckLimit).Find(&roots).Error; err != nil {
					return err
				}
				for _, root := range roots {
					effective, e := effectiveTeamPatrolReport(tx, root)
					if e != nil {
						return e
					}
					if !teamFlowOriginalExpertTerminal(effective) {
						prior, e = newTeamFlowCheck(run, effective, kind, model.TeamGoalPatrolCheck{}, now)
						if e != nil {
							return e
						}
						if e = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&prior).Error; e != nil {
							return e
						}
						break
					}
				}
			}
			if prior.ID != "" {
				var root model.TeamGoalPatrolReport
				if err = tx.Where("id = ? AND owner_key = ? AND project_id = ? AND run_id = ?", prior.ReportID, run.OwnerKey, run.ProjectID, run.ID).First(&root).Error; err != nil {
					return err
				}
				effective, e := effectiveTeamPatrolReport(tx, root)
				if e != nil {
					return e
				}
				if teamFlowOriginalExpertTerminal(effective) {
					prior = model.TeamGoalPatrolCheck{}
				}
			}
		}
		effective, err := effectiveTeamPatrolReport(tx, report)
		if err != nil {
			return err
		}
		row, err := newTeamFlowCheck(run, effective, kind, prior, now)
		if err != nil {
			return err
		}
		if prior.ID == "" {
			var admitted int64
			query := tx.Model(&model.TeamGoalPatrolCheck{}).Where("owner_key = ? AND canonical_root_id = ? AND kind = ? AND report_id <> ?", run.OwnerKey, run.ID, kind, report.ID)
			if kind == TeamExpertFlowCheck {
				query = tx.Model(&model.TeamGoalPatrolReport{}).Where("owner_key = ? AND project_id = ? AND run_id = ? AND id <> ?", run.OwnerKey, run.ProjectID, run.ID, report.ID)
			}
			column := "admitted_at"
			if kind == TeamExpertFlowCheck {
				column = "expert_admitted_at"
			}
			if err = query.Select("COALESCE(MAX(" + column + "),0)").Scan(&admitted).Error; err != nil {
				return err
			}
			row.ClaimDueAt = max(run.CreatedAt, admitted) + 3600
			if taskReview {
				// The task already exceeded its original six-hour clock, possibly
				// inherited by a recent replacement run. Only the last real patrol
				// admission can defer it; the new run must not restart that wait.
				row.ClaimDueAt = max(report.WindowEnd, admitted+3600)
			}
			row.ClaimDeadlineAt = row.ClaimDueAt + 60
		}
		if err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// Terminal here means only that the original expert invocation no longer owns
// a pending slot. It never means all requirements or business work resolved.
func teamFlowOriginalExpertTerminal(report model.TeamGoalPatrolReport) bool {
	if report.ExpertState == "failed" || report.ExpertState == "canceled" {
		return true
	}
	return report.ExpertState == "completed" && report.ExpertModelStepID != "" && teamSHA256Digest(report.ExpertResponseDigest) && teamSHA256Digest(report.ExpertResultDigest)
}

func newTeamFlowCheck(run model.TeamRun, report model.TeamGoalPatrolReport, kind string, prior model.TeamGoalPatrolCheck, now int64) (model.TeamGoalPatrolCheck, error) {
	row := model.TeamGoalPatrolCheck{ID: teamScopeKey(TeamFlowCheckSchema, report.ID, kind), Schema: TeamFlowCheckSchema, ReportID: report.ID, Kind: kind, OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, ProjectID: run.ProjectID, CanonicalRootID: run.ID, SessionID: report.SessionID, WorkspaceEpoch: report.WorkspaceEpoch, RunVersion: report.RunVersion, WorkerEpoch: report.WorkerEpoch, InputSnapshotID: report.InputSnapshotID, AttemptID: report.ActiveAttemptID, AttemptGeneration: report.ActiveAttemptGeneration, State: "awaiting_execution_contract", ReasonCode: "independent_execution_lane_not_installed", FrozenInputState: "missing", CoverageCursorState: "unavailable", WindowStart: report.WindowStart, WindowEnd: report.WindowEnd, ScheduledAt: report.CreatedAt, ClaimDueAt: run.CreatedAt + 3600, Revision: 1, ObservedAt: now, CreatedAt: now}
	if prior.ID != "" {
		row.PriorCheckID, row.PriorReportID = prior.ID, prior.ReportID
		row.State, row.ReasonCode = "awaiting_prior_check", "original_check_unresolved"
		row.ClaimDueAt = prior.ClaimDueAt
	}
	row.ClaimDeadlineAt = row.ClaimDueAt + 60
	if kind == TeamExpertFlowCheck {
		row.AdmittedAt, row.OriginalTaskID, row.OriginalModelStepID, row.OriginalResultDigest = report.ExpertAdmittedAt, report.ExpertTaskID, report.ExpertModelStepID, report.ExpertResultDigest
		if row.OriginalTaskID == "" {
			row.OriginalTaskID = report.ExpertScheduledTaskID
		}
		if row.AdmittedAt > 0 {
			row.NextDueAt = row.AdmittedAt + 3600
		}
	}
	if len(report.ExpertInputJSON) == 0 {
		if prior.ID == "" {
			row.State, row.ReasonCode = "input_missing", "original_patrol_input_missing"
		}
		return row, nil
	}
	var input teamPatrolCompleteInput
	if len(report.ExpertInputJSON) > dto.TeamContextByteBudget || TeamBytesDigest([]byte(report.ExpertInputJSON)) != report.ExpertInputDigest || common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input) != nil || input.Schema != teamPatrolInputV2 || input.ReportID != report.ID || input.RunID != report.RunID || input.ProjectID != report.ProjectID || input.SessionID != report.SessionID || input.RunVersion != report.RunVersion || input.WorkerEpoch != report.WorkerEpoch || input.WorkspaceEpoch != report.WorkspaceEpoch || input.Current.ReceiptID != report.InputSnapshotID || input.WindowStart != report.WindowStart || input.WindowEnd != report.WindowEnd || validateTeamPatrolFrozenRequirements(input) != nil || validateTeamPatrolCoverageRecord(report, input) != nil {
		row.FrozenInputState = "invalid"
		row.State, row.ReasonCode = "unknown", "original_patrol_input_invalid"
		return row, nil
	}
	row.FrozenInputState = "available"
	// Report/attempt owns the immutable bytes. Both roles reference the same
	// original identity and digests instead of copying those large documents.
	row.FrozenInputDigest = report.ExpertInputDigest
	row.CoverageDigest = report.ExpertCoverageDigest
	row.CoverageCount, row.ReusedCoverageCount, row.RequirementsDigest = input.CoverageCount, input.ReusedCoverageCount, input.RequirementsDigest
	return row, nil
}

// ListFlowChecks never writes, repairs, admits or dispatches work. ObservedAt
// is the stored observation time, not a claim that a model performed a check.
func (s TeamRunService) ListFlowChecks(ctx context.Context, owner TeamOwner, runID string) (*dto.TeamFlowCheckSnapshot, error) {
	if s.DB == nil {
		return nil, errors.New("team flow check database is required")
	}
	ownerKey, err := dispatchOwner(owner)
	if err != nil {
		return nil, err
	}
	db := s.DB.WithContext(ctx)
	var run model.TeamRun
	if err = db.Select("id,project_id,version,worker_epoch,workspace_epoch,session_id,client_instance_id,workspace_id,state,input_snapshot_id,capabilities_digest,parent_run_id,workstream_kind").Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", runID, ownerKey, owner.UserID, owner.AnswerUserID).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_run_not_found", 404, "team run was not found")
		}
		return nil, err
	}
	var rows []model.TeamGoalPatrolCheck
	if err = db.Select("id,kind,report_id,canonical_root_id,state,reason_code,run_version,worker_epoch,workspace_epoch,session_id,attempt_id,attempt_generation,prior_check_id,prior_report_id,input_snapshot_id,frozen_input_state,frozen_input_digest,coverage_digest,coverage_count,reused_coverage_count,requirements_digest,coverage_cursor_state,window_start,window_end,scheduled_at,claim_due_at,next_due_at,admitted_at,claim_deadline_at,deadline_at,observed_at,original_task_id,original_model_step_id,original_result_digest,execution_schema,result_validated_at,document_acknowledged_at,document_receipt_id").Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND canonical_root_id = ? AND project_id = ?", ownerKey, owner.UserID, owner.AnswerUserID, run.ID, run.ProjectID).Order("created_at DESC,id").Limit(teamFlowCheckLimit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := &dto.TeamFlowCheckSnapshot{Schema: TeamFlowCheckSchema, RunID: run.ID, AsOf: time.Now().Unix(), Truncated: len(rows) > teamFlowCheckLimit, Items: []dto.TeamFlowCheckItem{}}
	out.Activity = ReadTeamPatrolActivity(db, owner.UserID, out.AsOf)
	out.Run = dto.TeamFlowRunScope{ID: run.ID, ProjectID: run.ProjectID, SessionID: run.SessionID, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, Version: run.Version, WorkerEpoch: run.WorkerEpoch, State: run.State, InputSnapshotID: run.InputSnapshotID, CapabilitiesDigest: run.CapabilitiesDigest, ParentRunID: run.ParentRunID, WorkstreamKind: run.WorkstreamKind}
	if out.Truncated {
		rows = rows[:teamFlowCheckLimit]
	}
	notSent, err := teamFlowNotSentReceipts(db, ownerKey, run.ID, rows)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Kind == TeamExpertFlowCheck {
			ids = append(ids, row.ReportID)
		}
	}
	reports := map[string]model.TeamGoalPatrolReport{}
	if len(ids) > 0 {
		var roots []model.TeamGoalPatrolReport
		if err = db.Select("id,active_attempt_id,expert_admitted_at,expert_task_id,expert_scheduled_task_id,expert_model_step_id,expert_result_digest,expert_state").Where("id IN ? AND owner_key = ? AND project_id = ? AND run_id = ?", ids, ownerKey, run.ProjectID, run.ID).Limit(teamFlowCheckLimit).Find(&roots).Error; err != nil {
			return nil, err
		}
		for _, root := range roots {
			reports[root.ID] = root
		}
	}
	attemptIDs := []string{}
	for _, row := range rows {
		if row.Kind == TeamExpertFlowCheck && row.AttemptID != "" {
			attemptIDs = append(attemptIDs, row.AttemptID)
		}
	}
	attempts := map[string]model.TeamGoalPatrolAttempt{}
	if len(attemptIDs) > 0 {
		var found []model.TeamGoalPatrolAttempt
		if err = db.Select("id,report_id,generation,run_version,worker_epoch,workspace_epoch,expert_task_id,expert_model_step_id,expert_result_digest,expert_state").Where("id IN ? AND report_id IN ?", attemptIDs, ids).Limit(teamFlowCheckLimit).Find(&found).Error; err != nil {
			return nil, err
		}
		for _, attempt := range found {
			if _, owned := reports[attempt.ReportID]; owned {
				attempts[attempt.ID] = attempt
			}
		}
	}
	for _, row := range rows {
		item := dto.TeamFlowCheckItem{ID: row.ID, Kind: row.Kind, ReportID: row.ReportID, CanonicalRootID: row.CanonicalRootID, State: row.State, ReasonCode: row.ReasonCode, RunVersion: row.RunVersion, WorkerEpoch: row.WorkerEpoch, WorkspaceEpoch: row.WorkspaceEpoch, CurrentScope: row.RunVersion == run.Version && row.WorkerEpoch == run.WorkerEpoch && row.WorkspaceEpoch == run.WorkspaceEpoch && row.SessionID == run.SessionID, AttemptID: row.AttemptID, AttemptGeneration: row.AttemptGeneration, PriorCheckID: row.PriorCheckID, PriorReportID: row.PriorReportID, InputSnapshotID: row.InputSnapshotID, FrozenInputState: row.FrozenInputState, FrozenInputDigest: row.FrozenInputDigest, CoverageDigest: row.CoverageDigest, CoverageCount: row.CoverageCount, ReusedCoverageCount: row.ReusedCoverageCount, RequirementsDigest: row.RequirementsDigest, CoverageCursorState: row.CoverageCursorState, WindowStart: row.WindowStart, WindowEnd: row.WindowEnd, ScheduledAt: row.ScheduledAt, ClaimDueAt: row.ClaimDueAt, NextDueAt: row.NextDueAt, AdmittedAt: row.AdmittedAt, ClaimDeadlineAt: row.ClaimDeadlineAt, DeadlineAt: row.DeadlineAt, ObservedAt: row.ObservedAt, OriginalTaskID: row.OriginalTaskID, OriginalModelStepID: row.OriginalModelStepID, OriginalResultDigest: row.OriginalResultDigest, Authorization: "none", NextAction: "await_independent_execution_lane"}
		if row.PriorCheckID != "" {
			item.NextAction = "reconcile_original_check_without_redispatch"
		}
		if row.Kind == TeamExpertFlowCheck {
			if root, ok := reports[row.ReportID]; ok {
				item.OriginalAttemptChanged = root.ActiveAttemptID != row.AttemptID
				// Root generation zero may be observed live; an active attempt must
				// not silently replace the frozen identity or expose stale root fields.
				if row.AttemptID == "" && !item.OriginalAttemptChanged {
					item.AdmittedAt = root.ExpertAdmittedAt
					if item.AdmittedAt > 0 {
						item.NextDueAt = item.AdmittedAt + 3600
					}
					item.OriginalExpertState = root.ExpertState
					item.OriginalTaskID = root.ExpertTaskID
					if item.OriginalTaskID == "" {
						item.OriginalTaskID = root.ExpertScheduledTaskID
					}
					item.OriginalModelStepID = root.ExpertModelStepID
					item.OriginalResultDigest = root.ExpertResultDigest
				}
				if row.AttemptID != "" {
					attempt, found := attempts[row.AttemptID]
					if !found || attempt.ReportID != row.ReportID || attempt.Generation != row.AttemptGeneration || attempt.RunVersion != row.RunVersion || attempt.WorkerEpoch != row.WorkerEpoch || attempt.WorkspaceEpoch != row.WorkspaceEpoch {
						item.State, item.ReasonCode = "unknown", "original_attempt_unavailable"
					} else {
						item.AdmittedAt = root.ExpertAdmittedAt
						if item.AdmittedAt > 0 {
							item.NextDueAt = item.AdmittedAt + 3600
						}
						item.OriginalExpertState = attempt.ExpertState
						item.OriginalTaskID = attempt.ExpertTaskID
						if item.OriginalTaskID == "" {
							item.OriginalTaskID = attempt.ID
						}
						item.OriginalModelStepID = attempt.ExpertModelStepID
						item.OriginalResultDigest = attempt.ExpertResultDigest
					}
				}
				if item.OriginalAttemptChanged {
					item.State, item.ReasonCode, item.NextAction = "unknown", "original_attempt_changed", "reconcile_original_check_without_redispatch"
				}
			} else {
				item.State, item.ReasonCode = "unknown", "original_report_unavailable"
			}
		}
		if row.ExecutionSchema == teamFlowExecutionSchema {
			item.CheckPerformed = teamFlowCheckPerformed(row)
			// Flow execution owns these exact identities. The original patrol
			// semantic-result digest may still be empty and cannot replace the
			// recorded model response. Neither digest proves check acceptance.
			item.OriginalTaskID, item.OriginalModelStepID, item.OriginalResultDigest = row.OriginalTaskID, row.OriginalModelStepID, row.OriginalResultDigest
			item.NextAction = "reconcile_original_check_without_redispatch"
			if item.CurrentScope && !item.OriginalAttemptChanged && item.State == row.State {
				switch row.State {
				case "claimed":
					if row.DeadlineAt > out.AsOf {
						item.NextAction = "inspect_original_prepared_step"
					}
				case "reserved", "sent":
					item.NextAction = "observe_original_model_step"
				case "awaiting_result_validation":
					item.NextAction = "validate_original_model_result"
				case "awaiting_document_commit", "document_rebase_required":
					item.NextAction = "commit_original_audit_without_model_replay"
				case "completed":
					item.NextAction = "none"
				}
			}
		}
		out.ObservedAt = max(out.ObservedAt, row.ObservedAt)
		item.NotSentReceipt = notSent[row.ID]
		if item.NotSentReceipt != nil {
			item.NextAction = "retain_original_not_sent_receipt_without_redispatch"
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}
