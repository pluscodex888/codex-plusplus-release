package service

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamPatrolProgressSchema = "team-patrol-progress/v1"

var errTeamPatrolProgressUnavailable = errors.New("patrol progress source unavailable")

// These are bounded observations, never dispatch or execution authority.
// The enclosing immutable patrol input binds their original bytes and scope.
type teamPatrolProgressSnapshot struct {
	Schema            string                     `json:"schema"`
	RunID             string                     `json:"run_id"`
	RunVersion        int64                      `json:"run_version"`
	WorkerEpoch       int64                      `json:"worker_epoch"`
	SessionID         string                     `json:"session_id"`
	WorkspaceEpoch    string                     `json:"workspace_epoch"`
	ObservedAt        int64                      `json:"observed_at"`
	WindowStart       int64                      `json:"window_start"`
	WindowEnd         int64                      `json:"window_end"`
	CoverageScope     string                     `json:"coverage_scope"`
	Coverage          string                     `json:"coverage"`
	ResponsibleRole   string                     `json:"responsible_role"`
	NextAction        string                     `json:"next_action"`
	ClientCursorState string                     `json:"client_cursor_state"`
	Sources           []teamPatrolProgressSource `json:"sources"`
}

type teamPatrolProgressSource struct {
	Kind            string                   `json:"kind"`
	Total           int64                    `json:"total"`
	Relevant        int64                    `json:"relevant"`
	Unresolved      int64                    `json:"unresolved"`
	Included        int                      `json:"included"`
	HasMore         bool                     `json:"has_more"`
	AfterID         string                   `json:"after_id,omitempty"`
	AfterUnresolved bool                     `json:"after_unresolved,omitempty"`
	Items           []teamPatrolProgressFact `json:"items"`
}

type teamPatrolProgressFact struct {
	ID               string             `json:"id"`
	TaskID           string             `json:"task_id,omitempty"`
	SubjectID        string             `json:"subject_id,omitempty"`
	Kind             string             `json:"kind,omitempty"`
	DispatchID       string             `json:"dispatch_id,omitempty"`
	GrantID          string             `json:"grant_id,omitempty"`
	GrantScope       string             `json:"grant_scope,omitempty"`
	GrantRunVersion  int64              `json:"grant_run_version,omitempty"`
	GrantWorkerEpoch int64              `json:"grant_worker_epoch,omitempty"`
	State            string             `json:"state,omitempty"`
	CreatedAt        int64              `json:"created_at,omitempty"`
	UpdatedAt        int64              `json:"updated_at,omitempty"`
	SentAt           int64              `json:"sent_at,omitempty"`
	DeadlineAt       int64              `json:"deadline_at,omitempty"`
	ObservedAt       int64              `json:"observed_at,omitempty"`
	ObservedEventID  int64              `json:"observed_event_id,omitempty"`
	Revision         int64              `json:"revision,omitempty"`
	SourceKind       string             `json:"source_kind,omitempty"`
	SourceID         string             `json:"source_id,omitempty"`
	SourceTaskID     string             `json:"source_task_id,omitempty"`
	ReceiptID        string             `json:"receipt_id,omitempty"`
	ResultDigest     string             `json:"result_digest,omitempty"`
	ReasonCode       string             `json:"reason_code,omitempty"`
	NextAction       string             `json:"next_action,omitempty"`
	Payload          model.TeamDocument `json:"-"`
	Unresolved       bool               `json:"unresolved"`
}

// Called in the original run-locked report transaction. Scope and row/byte
// budgets apply before reading any detail body; no caller supplies a cursor.
func readTeamPatrolProgress(tx *gorm.DB, run model.TeamRun, windowStart, windowEnd, now int64) (*teamPatrolProgressSnapshot, error) {
	if run.OwnerKey != teamScopeKey(run.UserID, run.AnswerUserID) {
		return nil, errors.New("invalid patrol progress owner")
	}
	// Probe before querying an optional table: a missing relation would abort
	// the whole transaction on PostgreSQL, preventing the normal missing-input report.
	for _, table := range []any{&model.TeamTaskReadyFact{}, &model.TeamWaitRecord{}, &model.TeamDispatchRecord{}, &model.TeamDispatchEvent{}, &model.TeamModelStep{}, &model.TeamToolOperation{}, &model.TeamRoleSubmission{}, &model.TeamSemanticAcceptance{}, &model.TeamGrant{}} {
		if !tx.Migrator().HasTable(table) {
			return nil, errTeamPatrolProgressUnavailable
		}
	}
	var owned int64
	if err := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND version = ? AND worker_epoch = ? AND session_id = ? AND workspace_epoch = ?", run.ID, run.OwnerKey, run.UserID, run.AnswerUserID, run.Version, run.WorkerEpoch, run.SessionID, run.WorkspaceEpoch).Count(&owned).Error; err != nil {
		return nil, err
	}
	if owned != 1 {
		return nil, errors.New("patrol progress scope changed")
	}
	tasks := tx.Model(&model.TeamTask{}).Select("id").Where("run_id = ? AND plan_version = ? AND worker_epoch = ?", run.ID, run.Version, run.WorkerEpoch)
	scope := func(table any) *gorm.DB {
		return tx.Model(table).Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND run_id = ? AND run_version = ? AND worker_epoch = ? AND session_id = ? AND workspace_epoch = ?", run.OwnerKey, run.UserID, run.AnswerUserID, run.ID, run.Version, run.WorkerEpoch, run.SessionID, run.WorkspaceEpoch)
	}
	dispatchIDs := scope(&model.TeamDispatchRecord{}).Select("id")
	submissionIDs := tx.Model(&model.TeamRoleSubmission{}).Select("id").Where("run_id = ? AND task_id IN (?)", run.ID, tasks)
	snapshot := &teamPatrolProgressSnapshot{Schema: teamPatrolProgressSchema, RunID: run.ID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, ObservedAt: now, WindowStart: windowStart, WindowEnd: windowEnd, CoverageScope: "current_unresolved_and_report_window", Coverage: "complete", ResponsibleRole: model.TeamRoleAssistant, NextAction: "inspect_original_facts_without_redispatch", ClientCursorState: "not_reported; dispatch ACK observed_event_id is transport consumption only", Sources: []teamPatrolProgressSource{}}
	queries := []struct {
		kind       string
		db         *gorm.DB
		columns    string
		unresolved string
		timeColumn string
	}{
		{"ready", scope(&model.TeamTaskReadyFact{}), "id,task_id,ready_at AS created_at,task_revision AS revision,source_kind,source_id,source_task_id,receipt_id", "NOT EXISTS (SELECT 1 FROM team_dispatch_records d WHERE d.owner_key = team_task_ready_facts.owner_key AND d.user_id = team_task_ready_facts.user_id AND d.answer_user_id = team_task_ready_facts.answer_user_id AND d.run_id = team_task_ready_facts.run_id AND d.task_id = team_task_ready_facts.task_id AND d.run_version = team_task_ready_facts.run_version AND d.worker_epoch = team_task_ready_facts.worker_epoch AND d.task_revision = team_task_ready_facts.task_revision AND d.session_id = team_task_ready_facts.session_id AND d.workspace_epoch = team_task_ready_facts.workspace_epoch)", "ready_at"},
		{"wait", scope(&model.TeamWaitRecord{}), "id,subject_id,kind,state,created_at,deadline_at,observed_at,revision,reason_code,next_action,source_kind,source_id,source_task_id,source_receipt_id AS receipt_id", "state <> 'resolved'", "observed_at"},
		{"dispatch", scope(&model.TeamDispatchRecord{}), "id,task_id,state,created_at,updated_at,revision,result_digest", "state NOT IN ('succeeded','failed','canceled')", "updated_at"},
		// Events are historical observations, not unresolved work. Only the
		// original dispatch/step and wait rows define current work state.
		{"dispatch_event", tx.Model(&model.TeamDispatchEvent{}).Where("dispatch_id IN (?)", dispatchIDs), "id,dispatch_id,state,created_at,CASE WHEN state = 'acknowledged' AND LENGTH(payload) <= 4096 THEN payload ELSE '' END AS payload", "1 = 0", "created_at"},
		{"model_step", tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND task_id IN (?)", run.ID, tasks), "id,task_id,grant_id,state,created_at,updated_at,sent_at,response_digest AS result_digest", "state IN ('prepared','reserved','sent','unknown')", "updated_at"},
		{"tool_operation", tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND task_id IN (?)", run.ID, tasks), "id,task_id,grant_id,state,created_at,updated_at,result_digest", "state IN ('admitted','unknown')", "updated_at"},
		{"submission", tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id IN (?)", run.ID, tasks), "id,task_id,state,created_at,updated_at,result_digest", "state NOT IN ('accepted','needs_revision','withdrawn_local_committed')", "updated_at"},
		{"semantic_acceptance", tx.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ? AND submission_id IN (?)", run.ID, submissionIDs), "id,submission_id AS source_id,decision AS state,created_at,decision_digest AS result_digest", "1 = 0", "created_at"},
	}
	for _, q := range queries {
		source := teamPatrolProgressSource{Kind: q.kind, Items: []teamPatrolProgressFact{}}
		if err := q.db.Session(&gorm.Session{}).Count(&source.Total).Error; err != nil {
			return nil, err
		}
		if err := q.db.Session(&gorm.Session{}).Where(q.unresolved).Count(&source.Unresolved).Error; err != nil {
			return nil, err
		}
		relevant := q.db.Session(&gorm.Session{}).Where("("+q.unresolved+") OR ("+q.timeColumn+" >= ? AND "+q.timeColumn+" < ?)", windowStart, windowEnd)
		if err := relevant.Session(&gorm.Session{}).Count(&source.Relevant).Error; err != nil {
			return nil, err
		}
		// Keep unresolved facts ahead of historical terminal rows. Stable IDs
		// identify the continuation boundary, not an authorization or client ACK.
		order := "CASE WHEN " + q.unresolved + " THEN 0 ELSE 1 END, id"
		if err := relevant.Session(&gorm.Session{}).Select(q.columns + ", CASE WHEN " + q.unresolved + " THEN 1 ELSE 0 END AS unresolved").Order(order).Limit(8).Find(&source.Items).Error; err != nil {
			return nil, err
		}
		grants := map[string]model.TeamGrant{}
		if (q.kind == "model_step" || q.kind == "tool_operation") && len(source.Items) > 0 {
			ids := []string{}
			for _, fact := range source.Items {
				if fact.GrantID != "" {
					ids = append(ids, fact.GrantID)
				}
			}
			if len(ids) > 0 {
				var rows []model.TeamGrant
				if err := tx.Model(&model.TeamGrant{}).Select("id,run_id,task_id,run_version,worker_epoch").Where("run_id = ? AND id IN ?", run.ID, ids).Limit(8).Find(&rows).Error; err != nil {
					return nil, err
				}
				for _, row := range rows {
					grants[row.ID] = row
				}
			}
		}
		for i := range source.Items {
			fact := &source.Items[i]
			if q.kind == "model_step" || q.kind == "tool_operation" {
				fact.GrantScope = "unavailable"
				if grant, ok := grants[fact.GrantID]; ok && grant.TaskID == fact.TaskID {
					fact.GrantRunVersion, fact.GrantWorkerEpoch = grant.RunVersion, grant.WorkerEpoch
					fact.GrantScope = "original_assignment_scope"
					if grant.RunVersion == run.Version && grant.WorkerEpoch == run.WorkerEpoch {
						fact.GrantScope = "current_assignment_scope"
					}
				} else {
					snapshot.Coverage = "partial"
				}
			}
			if q.kind == "dispatch_event" && fact.State == "acknowledged" {
				var ack struct {
					ObservedEventID int64 `json:"observed_event_id"`
				}
				if len(fact.Payload) > 4096 || common.Unmarshal([]byte(fact.Payload), &ack) != nil || ack.ObservedEventID <= 0 {
					fact.ReasonCode = "ack_cursor_unavailable"
					snapshot.Coverage = "partial"
				} else {
					var original int64
					if err := tx.Model(&model.TeamDispatchEvent{}).Where("id = ? AND dispatch_id = ?", ack.ObservedEventID, fact.DispatchID).Count(&original).Error; err != nil {
						return nil, err
					}
					if original == 1 {
						fact.ObservedEventID = ack.ObservedEventID
						fact.ReasonCode = "transport_ack_not_semantic_acceptance"
					} else {
						fact.ReasonCode = "ack_source_unavailable"
						snapshot.Coverage = "partial"
					}
				}
			}
			fact.Payload = ""
		}
		source.Included = len(source.Items)
		source.HasMore = source.Relevant > int64(source.Included)
		if source.Included > 0 {
			last := source.Items[source.Included-1]
			source.AfterID = last.ID
			source.AfterUnresolved = last.Unresolved
		}
		if source.HasMore {
			snapshot.Coverage = "partial"
		}
		snapshot.Sources = append(snapshot.Sources, source)
	}
	// Preserve counts and original IDs if stored free-text is unusually large.
	// No messages or role history are truncated, and partial cannot mean good.
	for {
		if snapshot.Coverage == "partial" {
			snapshot.NextAction = "assistant_inspects_missing_original_scoped_evidence; no_new_execution_authority"
		}
		body, err := common.Marshal(snapshot)
		if err != nil {
			return nil, err
		}
		if len(body) <= 64*1024 {
			break
		}
		removed := false
		for i := len(snapshot.Sources) - 1; i >= 0; i-- {
			source := &snapshot.Sources[i]
			if len(source.Items) > 0 {
				source.Items = source.Items[:len(source.Items)-1]
				source.Included = len(source.Items)
				source.HasMore = true
				source.AfterID = ""
				source.AfterUnresolved = false
				if len(source.Items) > 0 {
					last := source.Items[len(source.Items)-1]
					source.AfterID = last.ID
					source.AfterUnresolved = last.Unresolved
				}
				removed = true
				break
			}
		}
		if !removed {
			return nil, fmt.Errorf("patrol progress summary exceeds byte budget")
		}
		snapshot.Coverage = "partial"
	}
	return snapshot, nil
}

func validateTeamPatrolProgress(input teamPatrolCompleteInput) error {
	p := input.ProgressSnapshot
	if p == nil {
		return nil
	}
	if input.Schema != teamPatrolInputV2 || p.Schema != teamPatrolProgressSchema || p.RunID != input.RunID || p.RunVersion != input.RunVersion || p.WorkerEpoch != input.WorkerEpoch || p.SessionID != input.SessionID || p.WorkspaceEpoch != input.WorkspaceEpoch || p.ObservedAt <= 0 || p.WindowStart != input.WindowStart || p.WindowEnd != input.WindowEnd || p.CoverageScope != "current_unresolved_and_report_window" || p.ResponsibleRole != model.TeamRoleAssistant || (p.Coverage != "complete" && p.Coverage != "partial") || len(p.Sources) != 8 {
		return errors.New("invalid patrol progress snapshot")
	}
	seen := map[string]bool{}
	for _, source := range p.Sources {
		if seen[source.Kind] || !containsTeamString([]string{"ready", "wait", "dispatch", "dispatch_event", "model_step", "tool_operation", "submission", "semantic_acceptance"}, source.Kind) || source.Included != len(source.Items) || source.Relevant < int64(source.Included) || source.Relevant > source.Total || source.Unresolved < 0 || source.Unresolved > source.Relevant || len(source.Items) > 8 || source.HasMore != (source.Relevant > int64(source.Included)) || source.HasMore && p.Coverage != "partial" {
			return errors.New("invalid patrol progress coverage")
		}
		seen[source.Kind] = true
	}
	body, err := common.Marshal(p)
	if err != nil {
		return err
	}
	if len(body) > 64*1024 {
		return errors.New("patrol progress snapshot exceeds byte budget")
	}
	return nil
}
