package service

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A patrol is project control, not ordinary technical-expert assistance. It
// runs at most once per hour and has its own report quota.
const (
	TeamGoalPatrolInterval      = time.Hour
	TeamExpertPatrolHourlyLimit = 1
	// Legacy-only threshold for unmigrated historical readers. Migrated servers
	// use task-specific six-hour episodes; already frozen v1 reports are retained.
	TeamStagnationExpertThreshold = 5 * time.Hour
)

type TeamGoalPatrolSummary struct {
	ScannedRuns        int      `json:"scanned_runs"`
	ReportsCreated     int      `json:"reports_created"`
	Findings           int      `json:"findings"`
	FrozenRuns         int      `json:"frozen_runs"`
	LegacyRuns         int      `json:"legacy_runs"`
	GoodEvaluations    int      `json:"good_evaluations"`
	AttentionRequired  int      `json:"attention_required"`
	BlockedEvaluations int      `json:"blocked_evaluations"`
	FindingReasons     []string `json:"finding_reasons,omitempty"`
	PatrolExpertLimit  int      `json:"patrol_expert_hourly_limit"`
}

type TeamGoalPatrolMetrics struct {
	PlannedTasks        int      `json:"planned_tasks"`
	CompletedTasks      int      `json:"completed_tasks"`
	ActiveTasks         int      `json:"active_tasks"`
	FailedTasks         int      `json:"failed_tasks"`
	NeedsRevisionTasks  int      `json:"needs_revision_tasks"`
	HandoffFailures     int      `json:"handoff_failures"`
	RecentEvents        int      `json:"recent_events"`
	MainlineTaskKeys    []string `json:"mainline_task_keys"`
	MissingDesignDocs   []string `json:"missing_design_docs,omitempty"`
	DesignDocumentOwner string   `json:"design_document_owner"`
	DriftDetected       bool     `json:"drift_detected"`
}

type teamGoalPatrolInspection struct {
	Reasons                    []string
	Fingerprint                string
	Anchor                     string
	Envelope                   dto.TeamContextEnvelope
	Metrics                    TeamGoalPatrolMetrics
	Quality                    string
	ExpertState                string
	WindowStart                int64
	WindowEnd                  int64
	LastVerifiedStepProgressAt int64
	LastBusinessAcceptanceAt   int64
	StagnationEpisodeKey       string
	StagnationSeconds          int64
	StagnationDetected         bool
}

// PatrolTeamGoals records a positive or negative evaluation for active runs
// at least one hour old, with at least one hour between reports. It checks decomposition, dispatch,
// recent completion, mainline work, design documents and goal drift.
func (s TeamRunService) PatrolTeamGoals(ctx context.Context, limit int) (TeamGoalPatrolSummary, error) {
	return s.patrolTeamGoalsAt(ctx, limit, time.Now().Unix())
}

func (s TeamRunService) patrolTeamGoalsAt(ctx context.Context, limit int, now int64) (TeamGoalPatrolSummary, error) {
	if limit <= 0 {
		limit = 128
	}
	windowStart := now - int64(TeamGoalPatrolInterval.Seconds())
	activeStates := []string{"planning", "awaiting_client_commit", "running", "awaiting_quiescence", "awaiting_user"}
	var runs []model.TeamRun
	// Assistant side requests are not full construction projects. They do not
	// require architecture documents or an expert patrol merely to be answered.
	if err := s.DB.WithContext(ctx).Where("state IN ? AND created_at > 0 AND created_at <= ?", activeStates, windowStart).Where("workstream_kind IS NULL OR workstream_kind <> ?", "intake").Where("parent_run_id IS NULL OR parent_run_id = ?", "").Order("updated_at, id").Limit(limit).Find(&runs).Error; err != nil {
		return TeamGoalPatrolSummary{}, err
	}
	summary := TeamGoalPatrolSummary{PatrolExpertLimit: TeamExpertPatrolHourlyLimit}
	reasonsSeen := map[string]bool{}
	for _, run := range runs {
		summary.ScannedRuns++
		var inspection teamGoalPatrolInspection
		created, frozen := false, false
		err := teamLifecycleTransaction(ctx, s.DB, run.ID, func(tx *gorm.DB) error {
			// SQLite ignores FOR UPDATE. Acquire its write lock before any
			// transaction read, and the same exact run row lock on MySQL/Postgres.
			// UpdateColumn keeps all business values and timestamps unchanged.
			scope := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ? AND project_id = ?", run.ID, run.OwnerKey, run.ProjectID)
			if err := scope.UpdateColumn("event_sequence", gorm.Expr("event_sequence")).Error; err != nil {
				return err
			}
			var current model.TeamRun
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND project_id = ?", run.ID, run.OwnerKey, run.ProjectID).First(&current).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			if !containsTeamString(activeStates, current.State) || current.WorkstreamKind == "intake" || current.CreatedAt <= 0 || current.CreatedAt > windowStart {
				return nil
			}
			var recent model.TeamGoalPatrolReport
			if err := retireIdleTeamPatrolReservations(tx, &current, now); err != nil {
				return err
			}
			if err := tx.Where("owner_key = ? AND project_id = ? AND run_id = ?", current.OwnerKey, current.ProjectID, current.ID).
				Where("created_at > ? OR window_end > ?", windowStart, windowStart).First(&recent).Error; err == nil {
				return attachTeamGoalPatrolFlowChecksTx(tx, current, recent, now)
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			locked := TeamRunService{DB: tx}
			var err error
			coverageStart := current.CreatedAt
			var previous model.TeamGoalPatrolReport
			if e := tx.Where("owner_key = ? AND project_id = ? AND run_id = ?", current.OwnerKey, current.ProjectID, current.ID).Order("window_end DESC, id DESC").First(&previous).Error; e == nil {
				coverageStart = previous.WindowEnd
			} else if !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
			stagnation, err := locked.refreshTeamStagnation(&current, now)
			if err != nil {
				return err
			}
			inspection, err = locked.inspectTeamGoalPatrol(ctx, current, coverageStart, now)
			if err != nil {
				return err
			}
			inspection.LastVerifiedStepProgressAt = stagnation.LastVerifiedStepProgressAt
			inspection.LastBusinessAcceptanceAt = stagnation.LastBusinessAcceptanceAt
			inspection.StagnationEpisodeKey = stagnation.EpisodeKey
			inspection.StagnationSeconds = stagnation.StagnationSeconds
			inspection.StagnationDetected = stagnation.Detected
			if err = locked.persistTeamGoalPatrolReport(&current, inspection); err != nil {
				return err
			}
			if len(inspection.Reasons) > 0 {
				frozen, err = locked.persistTeamGoalPatrolFinding(&current, inspection.Reasons, inspection.Fingerprint)
				if err != nil {
					return err
				}
			}
			created = true
			return nil
		})
		if err != nil {
			return summary, err
		}
		if !created {
			continue
		}
		summary.ReportsCreated++
		switch inspection.Quality {
		case "good":
			summary.GoodEvaluations++
		case "blocked":
			summary.BlockedEvaluations++
		default:
			summary.AttentionRequired++
		}
		if len(inspection.Reasons) == 0 {
			continue
		}
		summary.Findings++
		for _, reason := range inspection.Reasons {
			if !reasonsSeen[reason] {
				reasonsSeen[reason] = true
				summary.FindingReasons = append(summary.FindingReasons, reason)
			}
		}
		if frozen {
			summary.FrozenRuns++
		}
		if containsTeamString(inspection.Reasons, "legacy_goal_anchor_missing") {
			summary.LegacyRuns++
		}
	}
	sort.Strings(summary.FindingReasons)
	return summary, nil
}

func containsTeamString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func (s TeamRunService) inspectTeamGoalPatrol(ctx context.Context, run model.TeamRun, windowStart, windowEnd int64) (teamGoalPatrolInspection, error) {
	inspection := teamGoalPatrolInspection{WindowStart: windowStart, WindowEnd: windowEnd, Quality: "good", ExpertState: "not_requested"}
	var receipt model.TeamContextReceipt
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND session_id = ?", run.InputSnapshotID, run.OwnerKey, run.ProjectID, run.SessionID).First(&receipt).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			inspection.Reasons = []string{"goal_context_receipt_missing"}
			inspection.Fingerprint = teamScopeKey(run.ID, "goal_context_receipt_missing")
			inspection.Quality, inspection.ExpertState = "blocked", "pending"
			return inspection, nil
		}
		return inspection, err
	}
	if err := common.Unmarshal([]byte(receipt.EnvelopeJSON), &inspection.Envelope); err != nil {
		inspection.Reasons = []string{"goal_context_receipt_invalid"}
		inspection.Fingerprint = teamScopeKey(run.ID, "goal_context_receipt_invalid")
		inspection.Quality, inspection.ExpertState = "blocked", "pending"
		return inspection, nil
	}
	anchor, err := teamGoalAnchorDigest(inspection.Envelope)
	if err != nil {
		return inspection, err
	}
	inspection.Anchor = anchor
	if run.GoalAnchorDigest == "" {
		inspection.Reasons = append(inspection.Reasons, "legacy_goal_anchor_missing")
	} else if run.GoalAnchorDigest != anchor {
		inspection.Reasons = append(inspection.Reasons, "run_goal_anchor_mismatch")
	}
	// Specialist roles contribute content, but the assistant is always the
	// canonical owner that writes, merges and maintains both design documents.
	inspection.Metrics.DesignDocumentOwner = "assistant"
	if len(inspection.Envelope.Objectives.BusinessDesignRefs) == 0 {
		inspection.Metrics.MissingDesignDocs = append(inspection.Metrics.MissingDesignDocs, "business_design")
		inspection.Reasons = append(inspection.Reasons, "business_design_document_missing")
	}
	if len(inspection.Envelope.Objectives.TechnicalDesignRefs) == 0 {
		inspection.Metrics.MissingDesignDocs = append(inspection.Metrics.MissingDesignDocs, "technical_design")
		inspection.Reasons = append(inspection.Reasons, "technical_design_document_missing")
	}

	var tasks []model.TeamTask
	if err := s.DB.WithContext(ctx).Where("run_id = ? AND plan_version = ?", run.ID, run.Version).Order("task_key, id").Find(&tasks).Error; err != nil {
		return inspection, err
	}
	inspection.Metrics.PlannedTasks = len(tasks)
	for _, task := range tasks {
		switch task.State {
		case "succeeded":
			inspection.Metrics.CompletedTasks++
		case "failed":
			inspection.Metrics.FailedTasks++
		case "needs_revision":
			inspection.Metrics.NeedsRevisionTasks++
		default:
			inspection.Metrics.ActiveTasks++
		}
		inspection.Metrics.HandoffFailures += task.HandoffFailureCount
		if task.State != "succeeded" && task.State != "failed" && task.State != "canceled" {
			inspection.Metrics.MainlineTaskKeys = append(inspection.Metrics.MainlineTaskKeys, task.TaskKey)
		}
		if task.GoalAnchorDigest == "" {
			inspection.Reasons = append(inspection.Reasons, "task_goal_anchor_missing:"+task.TaskKey)
		} else if task.GoalAnchorDigest != anchor || run.GoalAnchorDigest != "" && task.GoalAnchorDigest != run.GoalAnchorDigest {
			inspection.Reasons = append(inspection.Reasons, "task_goal_anchor_mismatch:"+task.TaskKey)
		}
		var spec dto.TeamPlannedTask
		if err := common.DecodeJsonStrict([]byte(task.Specification), &spec); err != nil || spec.Goal == "" || len(spec.AcceptanceCriteria) == 0 || len(spec.InputRefs) == 0 {
			inspection.Reasons = append(inspection.Reasons, "task_goal_contract_invalid:"+task.TaskKey)
			continue
		}
		if spec.GoalAnchorDigest != "" && spec.GoalAnchorDigest != anchor {
			inspection.Reasons = append(inspection.Reasons, "task_spec_goal_anchor_mismatch:"+task.TaskKey)
		}
	}
	if run.State == "running" && len(tasks) == 0 {
		inspection.Reasons = append(inspection.Reasons, "current_plan_has_no_tasks")
	}
	var events []model.TeamRunEvent
	if err := s.DB.WithContext(ctx).Where("run_id = ? AND created_at >= ? AND created_at < ?", run.ID, windowStart, windowEnd).Find(&events).Error; err != nil {
		return inspection, err
	}
	inspection.Metrics.RecentEvents = len(events)
	inspection.Metrics.DriftDetected = len(inspection.Reasons) > 0
	sort.Strings(inspection.Metrics.MainlineTaskKeys)
	sort.Strings(inspection.Metrics.MissingDesignDocs)
	inspection.Fingerprint = teamScopeKey(run.ID, run.Version, anchor, inspection.Reasons)
	if len(inspection.Reasons) > 0 || inspection.Metrics.FailedTasks > 0 || inspection.Metrics.NeedsRevisionTasks > 0 || inspection.Metrics.HandoffFailures > 0 {
		inspection.Quality = "needs_attention"
		inspection.ExpertState = "pending"
	}
	if run.State == "awaiting_user" || run.State == "awaiting_quiescence" && len(inspection.Metrics.MainlineTaskKeys) == 0 {
		inspection.Quality = "blocked"
		inspection.ExpertState = "pending"
	}
	return inspection, nil
}

func (s TeamRunService) inspectTeamGoalAnchor(ctx context.Context, run model.TeamRun) ([]string, string, error) {
	inspection, err := s.inspectTeamGoalPatrol(ctx, run, time.Now().Add(-time.Hour).Unix(), time.Now().Unix())
	return inspection.Reasons, inspection.Fingerprint, err
}

// Both persistence methods require the caller's admitted run transaction.
func (s TeamRunService) persistTeamGoalPatrolReport(run *model.TeamRun, inspection teamGoalPatrolInspection) error {
	windowKeyTime := inspection.WindowEnd / int64(TeamGoalPatrolInterval.Seconds())
	windowKey := teamScopeKey(run.OwnerKey, run.ProjectID, run.ID, windowKeyTime)
	objectiveAudit := map[string]any{
		"schema_version": 1, "source": "server_goal_patrol",
		"report_window":      map[string]int64{"start": inspection.WindowStart, "end": inspection.WindowEnd},
		"base_anchor_digest": inspection.Anchor, "current_goal": inspection.Envelope.CurrentGoal,
		"objectives": inspection.Envelope.Objectives, "quality": inspection.Quality,
		"metrics": inspection.Metrics, "findings": inspection.Reasons, "expert_state": inspection.ExpertState,
		"last_verified_step_progress_at": inspection.LastVerifiedStepProgressAt,
		"last_business_acceptance_at":    inspection.LastBusinessAcceptanceAt,
		"stagnation":                     map[string]any{"detected": inspection.StagnationDetected, "episode_key": inspection.StagnationEpisodeKey, "seconds": inspection.StagnationSeconds},
		"canonical_document_owner":       "assistant",
	}
	evaluation := map[string]any{"quality": inspection.Quality, "findings": inspection.Reasons, "metrics": inspection.Metrics, "window_start": inspection.WindowStart, "window_end": inspection.WindowEnd}
	evaluationJSON, err := common.Marshal(evaluation)
	if err != nil {
		return err
	}
	auditJSON, err := common.Marshal(objectiveAudit)
	if err != nil {
		return err
	}
	now := inspection.WindowEnd
	report := model.TeamGoalPatrolReport{ID: common.GetUUID(), OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, RunID: run.ID, SessionID: run.SessionID, PatrolWindowKey: windowKey, GoalAnchorDigest: inspection.Anchor, InputSnapshotID: run.InputSnapshotID, WindowStart: inspection.WindowStart, WindowEnd: inspection.WindowEnd, LastVerifiedStepProgressAt: inspection.LastVerifiedStepProgressAt, LastBusinessAcceptanceAt: inspection.LastBusinessAcceptanceAt, StagnationEpisodeKey: inspection.StagnationEpisodeKey, StagnationSeconds: inspection.StagnationSeconds, StagnationDetected: inspection.StagnationDetected, Quality: inspection.Quality, EvaluationJSON: model.TeamDocument(evaluationJSON), ObjectiveAuditJSON: model.TeamDocument(auditJSON), ExpertState: inspection.ExpertState, CreatedAt: now, UpdatedAt: now}
	report.RunVersion, report.WorkerEpoch, report.WorkspaceEpoch = run.Version, run.WorkerEpoch, run.WorkspaceEpoch
	if err := s.DB.Create(&report).Error; err != nil {
		return err
	}
	if err := s.produceTeamGoalPatrolTask(run, &report); err != nil {
		return err
	}
	if err := attachTeamGoalPatrolFlowChecksTx(s.DB, *run, report, now); err != nil {
		return err
	}
	return appendTeamRunEvent(s.DB, run, "goal.patrol_report", map[string]any{"report_id": report.ID, "quality": report.Quality, "evaluation": json.RawMessage(report.EvaluationJSON), "objective_audit_ref": "goal-patrol:" + report.ID, "expert_state": report.ExpertState, "expert_patrol_separate_quota": true, "expert_patrol_hourly_limit": TeamExpertPatrolHourlyLimit})
}

func (s TeamRunService) persistTeamGoalPatrolFinding(run *model.TeamRun, reasons []string, fingerprint string) (bool, error) {
	var latest model.TeamRunEvent
	if err := s.DB.Where("run_id = ? AND kind = ?", run.ID, "goal.patrol_drift").Order("sequence DESC").First(&latest).Error; err == nil {
		var previous struct {
			Fingerprint string `json:"fingerprint"`
		}
		if common.Unmarshal([]byte(latest.Payload), &previous) == nil && previous.Fingerprint == fingerprint {
			return false, nil
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	frozen := run.State == "running"
	if frozen {
		run.State = "awaiting_quiescence"
		run.UpdatedAt = time.Now().Unix()
		if err := s.DB.Save(run).Error; err != nil {
			return false, err
		}
	}
	err := appendTeamRunEvent(s.DB, run, "goal.patrol_drift", map[string]any{"fingerprint": fingerprint, "reasons": reasons, "assistant_action": "assistant_update_design_documents_then_replan", "design_documents_required": []string{"business_design", "technical_design"}, "expert_diagnosis_recommended": true, "ordinary_expert_hourly_limit": TeamExpertHourlyLimit, "patrol_expert_hourly_limit": TeamExpertPatrolHourlyLimit, "frozen_new_grants": frozen})
	return frozen, err
}

// TeamGoalPatrolExpertResult is the explicit handoff from a technical expert
// patrol. It updates the server-owned objective audit only; the client's
// objective document remains immutable until the next context commit.
type TeamGoalPatrolExpertResult struct {
	LoopFollowupReviews []teamLoopExpertFollowup          `json:"loop_followup_reviews,omitempty"`
	RunID               string                            `json:"-"`
	ReportID            string                            `json:"report_id"`
	Model               string                            `json:"model"`
	Quality             string                            `json:"quality"`
	Summary             string                            `json:"summary"`
	Findings            []string                          `json:"findings"`
	NextActions         []string                          `json:"next_actions"`
	EvidenceRefs        []string                          `json:"evidence_refs"`
	EvaluationSchema    string                            `json:"evaluation_schema,omitempty"`
	RequirementsDigest  string                            `json:"requirements_digest,omitempty"`
	RequirementReviews  []dto.TeamPatrolRequirementReview `json:"requirement_reviews,omitempty"`
}

func (s TeamRunService) RecordTeamGoalPatrolExpertResult(ctx context.Context, owner TeamOwner, input TeamGoalPatrolExpertResult) (*model.TeamGoalPatrolReport, error) {
	if !validTeamIdentifier(input.RunID) || !validTeamIdentifier(input.ReportID) || input.Model == "" || len(input.Summary) == 0 || len(input.Summary) > 8192 || input.Quality != "good" && input.Quality != "needs_attention" && input.Quality != "blocked" {
		return nil, teamProtocolError("team_patrol_result_invalid", 400, "invalid patrol expert result")
	}
	body, err := common.Marshal(input)
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest(body)
	if err != nil {
		return nil, err
	}
	var report model.TeamGoalPatrolReport
	err = teamLifecycleTransaction(ctx, s.DB, input.RunID, func(tx *gorm.DB) error {
		run, e := lockTeamPatrolResultRun(tx, owner, input.RunID)
		if e != nil {
			return e
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", input.ReportID, input.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&report).Error; err != nil {
			return err
		}
		report, e = effectiveTeamPatrolReport(tx, report)
		if e != nil {
			return e
		}
		var frozen struct {
			Schema string `json:"schema"`
		}
		if len(report.ExpertInputJSON) != 0 && common.Unmarshal([]byte(report.ExpertInputJSON), &frozen) != nil {
			return teamProtocolError("team_patrol_result_conflict", 409, "patrol frozen input is invalid")
		}
		if frozen.Schema == teamPatrolInputV2 || input.EvaluationSchema != "" || input.RequirementsDigest != "" || len(input.RequirementReviews) != 0 || len(input.LoopFollowupReviews) != 0 {
			return teamProtocolError("team_patrol_result_conflict", 409, "versioned requirement reviews must use the verified role result and document commit path")
		}
		if report.ExpertState == "completed" && report.ExpertTaskID != "" && report.ExpertModelStepID != "" && report.ExpertResponseDigest != "" && report.ExpertResultDigest == digest && report.ProjectID == run.ProjectID && report.SessionID == run.SessionID {
			storedDigest, digestErr := TeamJSONDigest([]byte(report.ExpertResultJSON))
			if digestErr == nil && storedDigest == digest {
				return nil // Accepted immutable evidence survives later run epochs.
			}
			return teamProtocolError("team_patrol_result_conflict", 409, "patrol accepted result is inconsistent")
		}
		if report.ExpertState != "pending" {
			return teamProtocolError("team_patrol_result_conflict", 409, "patrol expert report is no longer pending")
		}
		task, bundle, row, e := readTeamPatrolAssignment(tx, *run, report, report.ExpertTaskID)
		if e != nil {
			return e
		}
		if row.ID != report.ExpertBundleID || row.Digest != report.ExpertBundleDigest || input.Model != task.Model || report.ExpertModel != task.Model {
			return teamProtocolError("team_patrol_result_conflict", 409, "patrol assignment changed")
		}
		step, e := readTeamPatrolCompletedStep(tx, *run, *task, bundle, body)
		if e != nil {
			return e
		}
		var audit map[string]any
		if common.Unmarshal([]byte(report.ObjectiveAuditJSON), &audit) != nil {
			return teamProtocolError("team_patrol_result_conflict", 409, "patrol objective audit is invalid")
		}
		audit["expert_result"] = input
		audit["expert_result_digest"] = digest
		audit["expert_model"] = input.Model
		audit["expert_state"] = "completed"
		auditJSON, e := common.Marshal(audit)
		if e != nil {
			return e
		}
		report.Quality, report.ExpertModel, report.ExpertState = input.Quality, input.Model, "completed"
		report.ExpertModelStepID, report.ExpertResponseDigest = step.ID, step.ResponseDigest
		report.ExpertResultJSON, report.ExpertResultDigest = model.TeamDocument(body), digest
		report.ObjectiveAuditJSON, report.UpdatedAt = model.TeamDocument(auditJSON), time.Now().Unix()
		if err := updateTeamPatrolExecution(tx, report, map[string]any{"quality": report.Quality, "expert_state": report.ExpertState, "expert_model_step_id": report.ExpertModelStepID, "expert_response_digest": report.ExpertResponseDigest, "expert_result_json": report.ExpertResultJSON, "expert_result_digest": report.ExpertResultDigest, "objective_audit_json": report.ObjectiveAuditJSON, "updated_at": report.UpdatedAt}); err != nil {
			return err
		}
		if report.StagnationDetected && report.StagnationEpisodeKey != "" && run.StagnationEpisodeKey == report.StagnationEpisodeKey {
			if err := tx.Model(&model.TeamRun{}).Where("id = ? AND stagnation_episode_key = ? AND stagnation_escalation_state = ?", run.ID, report.StagnationEpisodeKey, "queued").Updates(map[string]any{"stagnation_escalation_state": "completed", "stagnation_escalation_at": report.UpdatedAt}).Error; err != nil {
				return err
			}
			run.StagnationEscalationState = "completed"
			run.StagnationEscalationAt = report.UpdatedAt
		}
		return appendTeamRunEvent(tx, run, "goal.patrol_expert_result", map[string]any{"report_id": report.ID, "quality": input.Quality, "model": task.Model, "result_digest": digest, "model_step_id": step.ID, "response_digest": step.ResponseDigest, "objective_audit_ref": "goal-patrol:" + report.ID, "stagnation_episode_key": report.StagnationEpisodeKey, "stagnation_decomposition": report.StagnationDetected})
	})
	if err != nil {
		return nil, err
	}
	return &report, nil
}
