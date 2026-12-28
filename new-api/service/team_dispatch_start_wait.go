package service

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamDispatchStartCursor = "team-dispatch-start-observation/v1"

// A separate keyset cursor also visits queues whose old ready wait was already
// resolved. Called under Scan's bounded observation lease; no business writes.
func (s TeamWaitService) scanDispatchStarts(db *gorm.DB, limit int, now int64) error {
	if !common.GetEnvOrDefaultBool("TEAM_WAIT_SUPERVISOR_ENABLED", false) {
		return nil
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.TeamWaitScanCursor{ID: teamDispatchStartCursor}).Error; err != nil {
		return err
	}
	var cursor model.TeamWaitScanCursor
	if err := db.First(&cursor, "id = ?", teamDispatchStartCursor).Error; err != nil {
		return err
	}
	var events []model.TeamDispatchEvent
	if err := db.Select("id,dispatch_id,created_at").Where("id > ? AND state = ?", cursor.AfterEventID, TeamDispatchPending).Order("id").Limit(limit).Find(&events).Error; err != nil {
		return err
	}
	for _, event := range events {
		var dispatch model.TeamDispatchRecord
		err := db.Select("id,owner_key,user_id,answer_user_id,run_id,task_id,session_id,workspace_epoch,run_version,worker_epoch,task_revision,created_at").First(&dispatch, "id = ?", event.DispatchID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var row model.TeamWaitRecord
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// An orphan has no trustworthy owner. Keep it private, never guess one.
			row = model.TeamWaitRecord{ID: teamScopeKey(TeamWaitPolicyVersion, "dispatch-start-gap", event.ID), PolicyVersion: TeamWaitPolicyVersion, Kind: "source_gap", SubjectID: event.DispatchID, SourceEventID: event.ID, State: "unknown", ReasonCode: "dispatch_start_source_unavailable", ResponsibleRole: model.TeamRoleAssistant, NextAction: "restore_original_dispatch_scope", CreatedAt: now, ObservedAt: now, Revision: 1}
		} else {
			run := model.TeamRun{ID: dispatch.RunID, OwnerKey: dispatch.OwnerKey, UserID: dispatch.UserID, AnswerUserID: dispatch.AnswerUserID, SessionID: dispatch.SessionID, WorkspaceEpoch: dispatch.WorkspaceEpoch, Version: dispatch.RunVersion, WorkerEpoch: dispatch.WorkerEpoch}
			row = teamWaitBase(run, "dispatch_start", dispatch.ID, now)
			row.SourceEventID, row.SourceKind, row.SourceID, row.SourceTaskID = event.ID, "dispatch_queue", dispatch.ID, dispatch.TaskID
			row.TaskRevision = dispatch.TaskRevision
			row.StartedAt, row.DeadlineAt, row.NextCheckAt = dispatch.CreatedAt, dispatch.CreatedAt+60, now
			row.ReasonCode, row.NextAction = "dispatch_wire_start_unconfirmed", "inspect_original_dispatch_grant_and_wire_attempt"
			row.EvidenceRef = "team-dispatch:" + dispatch.ID
			if dispatch.CreatedAt <= 0 {
				row.State, row.ReasonCode, row.DeadlineAt = "unknown", "dispatch_queue_time_unavailable", 0
			}
		}
		if err = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		changed := db.Model(&model.TeamWaitScanCursor{}).Where("id = ? AND revision = ? AND after_event_id = ?", cursor.ID, cursor.Revision, cursor.AfterEventID).Updates(map[string]any{"after_event_id": event.ID, "revision": cursor.Revision + 1})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return errors.New("dispatch start observation cursor changed")
		}
		cursor.AfterEventID, cursor.Revision = event.ID, cursor.Revision+1
	}
	return nil
}

func (s TeamWaitService) refreshDispatchStart(db *gorm.DB, row model.TeamWaitRecord, now int64) error {
	state, reason, action, evidence, resolved := "pending", "dispatch_wire_start_unconfirmed", "inspect_original_dispatch_grant_and_wire_attempt", "team-dispatch:"+row.SubjectID, int64(0)
	if row.DeadlineAt <= 0 {
		state, reason = "unknown", "dispatch_queue_time_unavailable"
	} else if now >= row.DeadlineAt {
		state = "overdue" // Diagnosis due, never a business failure or retry grant.
	}
	var dispatch model.TeamDispatchRecord
	err := db.Select("id,run_id,task_id,session_id,workspace_epoch,run_version,worker_epoch,task_revision,state,created_at").Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND run_id = ?", row.SubjectID, row.OwnerKey, row.UserID, row.AnswerUserID, row.RunID).First(&dispatch).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || dispatch.TaskID != row.SourceTaskID || dispatch.SessionID != row.SessionID || dispatch.WorkspaceEpoch != row.WorkspaceEpoch || dispatch.RunVersion != row.RunVersion || dispatch.WorkerEpoch != row.WorkerEpoch || dispatch.TaskRevision != row.TaskRevision || dispatch.CreatedAt != row.StartedAt {
		state, reason = "unknown", "dispatch_start_scope_unavailable"
	} else {
		var run model.TeamRun
		err = db.Select("id,owner_key,user_id,answer_user_id,state,version,worker_epoch,session_id,workspace_epoch").Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", row.RunID, row.OwnerKey, row.UserID, row.AnswerUserID).First(&run).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			state, reason = "unknown", "dispatch_start_run_unavailable"
		} else {
			// Original execution evidence remains historical when current scope
			// advances. Do not join an unrelated grant or a flow-check lane.
			var steps []model.TeamModelStep
			err = db.Table("team_model_steps AS s").Select("s.id,s.run_id,s.task_id,s.grant_id,s.state,s.sent_at").Joins("JOIN team_grants AS g ON g.id = s.grant_id AND g.run_id = s.run_id AND g.task_id = s.task_id").Where("g.dispatch_id = ? AND g.run_id = ? AND g.task_id = ? AND g.run_version = ? AND g.worker_epoch = ?", dispatch.ID, row.RunID, dispatch.TaskID, row.RunVersion, row.WorkerEpoch).Where("(g.flow_check_id IS NULL OR g.flow_check_id = '') AND (s.flow_check_id IS NULL OR s.flow_check_id = '')").Order("CASE WHEN s.state = 'unknown' THEN 0 ELSE 1 END,s.sent_at DESC,s.id").Limit(1).Find(&steps).Error
			if err != nil {
				return err
			}
			if len(steps) > 0 {
				step := steps[0]
				evidence = "team-model-step:" + step.ID
				var attempt model.TeamRoleRelayAttempt
				err = db.Select("id,run_id,wire_protocol,wire_digest").First(&attempt, "id = ? AND run_id = ?", step.ID, row.RunID).Error
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				wire := err == nil && step.SentAt > 0 && len(attempt.WireDigest) == 64 && (attempt.WireProtocol == "responses" || attempt.WireProtocol == "images" || attempt.WireProtocol == "glm_chat") && (dispatch.State == TeamDispatchSent || dispatch.State == TeamDispatchSucceeded || dispatch.State == TeamDispatchFailed || dispatch.State == TeamDispatchCanceled)
				if step.State == "unknown" {
					state, reason, action = "unknown", "original_execution_unknown", "reconcile_original_model_step_without_resend"
				} else if wire {
					// BeginWireSend commits before adaptor.DoRequest: this proves a
					// wire-send intent, not provider receipt or completed execution.
					state, reason, action, resolved = "resolved", "original_wire_send_intent_observed", "observe_original_execution_outcome", step.SentAt
				} else if step.SentAt > 0 || step.State != "prepared" && step.State != "reserved" {
					state, reason, action = "unknown", "original_wire_evidence_unavailable", "reconcile_original_model_step_without_resend"
				} else {
					reason = "original_step_reserved_not_sent"
				}
			} else if dispatch.State == TeamDispatchSent || dispatch.State == TeamDispatchSucceeded || dispatch.State == TeamDispatchFailed || dispatch.State == TeamDispatchCanceled {
				state, reason = "unknown", "original_wire_evidence_unavailable"
			} else if run.Version != row.RunVersion || run.WorkerEpoch != row.WorkerEpoch || run.SessionID != row.SessionID || run.WorkspaceEpoch != row.WorkspaceEpoch {
				state, reason = "unknown", "dispatch_start_current_scope_changed"
			} else if run.State != "running" {
				reason, action = "dispatch_start_run_not_running", "inspect_original_run_control_state"
			} else {
				// Match the ordinary relay's actual exclusion query. Other active
				// work is a blocker fact, not evidence that this dispatch started.
				var blocker model.TeamModelStep
				err = teamOrdinarySteps(db, run).Select("id,run_id,task_id,grant_id,state,sent_at").Where("run_id = ? AND task_id <> ? AND state IN ?", run.ID, dispatch.TaskID, []string{"prepared", "reserved", "sent", "unknown"}).Order("created_at,id").First(&blocker).Error
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				if err == nil {
					reason, action, evidence = "ordinary_lane_occupied", "observe_original_blocker_without_redispatch", fmt.Sprintf("team-model-step:%s", blocker.ID)
					var grant model.TeamGrant
					grantErr := db.Select("id,run_id,task_id,run_version,worker_epoch,state,expires_at").Where("id = ? AND run_id = ? AND task_id = ?", blocker.GrantID, run.ID, blocker.TaskID).First(&grant).Error
					if grantErr != nil && !errors.Is(grantErr, gorm.ErrRecordNotFound) {
						return grantErr
					}
					if blocker.State == "unknown" {
						state, reason = "unknown", "ordinary_lane_blocker_unknown"
					} else if grantErr != nil || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch || grant.State != "active" || grant.ExpiresAt <= now {
						// The ordinary reservation still occupies capacity, but an
						// expired/missing grant is not proof of healthy live work.
						state, reason = "unknown", "ordinary_lane_blocker_requires_reconciliation"
					}
				}
			}
		}
	}
	next := now + 15
	if state == "resolved" {
		next = 0
	}
	return db.Model(&model.TeamWaitRecord{}).Where("id = ? AND revision = ?", row.ID, row.Revision).Updates(map[string]any{"state": state, "reason_code": reason, "next_action": action, "evidence_ref": evidence, "resolved_at": resolved, "observed_at": now, "next_check_at": next, "revision": row.Revision + 1}).Error
}
