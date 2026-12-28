package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type teamLoopEventSource struct {
	RunID         string `json:"run_id"`
	TaskID        string `json:"task_id"`
	TaskLineageID string `json:"task_lineage_id"`
	OperationID   string `json:"operation_id"`
	RequestDigest string `json:"request_digest"`
	ResultDigest  string `json:"result_digest,omitempty"`
	ObservedState string `json:"observed_state"`
}

type TeamLoopCollectionResult struct {
	Collected int      `json:"collected"`
	Failed    []string `json:"failed_runs"`
}

type teamLoopCollectionFailure struct {
	RunID    string `json:"run_id"`
	Sequence int64  `json:"sequence"`
	Code     string `json:"code"`
}

func teamLoopPendingRuns(db *gorm.DB, now int64) *gorm.DB {
	events := db.Model(&model.TeamRunEvent{}).Select("1").Where("team_run_events.run_id = r.id AND team_run_events.sequence > COALESCE(c.last_sequence, 0) AND team_run_events.sequence <= r.event_sequence AND team_run_events.kind IN ?", []string{"model_step.finished", "model_step.unknown", "tool.result"})
	return db.Table("team_runs AS r").Select("r.*").Joins("JOIN team_projects AS p ON p.id = r.project_id AND p.owner_key = r.owner_key AND p.user_id = r.user_id AND p.answer_user_id = r.answer_user_id").Joins("LEFT JOIN team_loop_event_cursors AS c ON c.run_id = r.id").Where("p.ai_enabled = ? AND (c.next_poll_at IS NULL OR c.next_poll_at <= ?) AND EXISTS (?)", true, now, events).Order("COALESCE(c.next_poll_at, 0), r.id")
}

// Facts-only, bounded collection. It never participates in the business write
// transaction and cannot replay a request, grant tools, or accept a task.
func (s TeamLoopObservationService) Collect(ctx context.Context, now int64) (TeamLoopCollectionResult, error) {
	out := TeamLoopCollectionResult{Failed: []string{}}
	if s.DB == nil || now <= 0 {
		return out, errors.New("loop collection database and clock required")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var runs []model.TeamRun
	if err := teamLoopPendingRuns(s.DB.WithContext(ctx), now).Limit(16).Find(&runs).Error; err != nil {
		return out, err
	}
	for _, candidate := range runs {
		collected := 0
		failedSequence := int64(0)
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			cursor := model.TeamLoopEventCursor{RunID: candidate.ID, OwnerKey: candidate.OwnerKey, ProjectID: candidate.ProjectID}
			if e := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&cursor).Error; e != nil {
				return e
			}
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cursor, "run_id = ?", candidate.ID).Error; e != nil {
				return e
			}
			if cursor.NextPollAt > now {
				return nil
			}
			var run model.TeamRun
			if e := tx.Where("id = ? AND owner_key = ? AND project_id = ?", cursor.RunID, cursor.OwnerKey, cursor.ProjectID).First(&run).Error; e != nil {
				return e
			}
			p, e := (TeamDashboardService{DB: tx}).project(ctx, run.UserID, run.ProjectID)
			if e != nil {
				return e
			}
			if !p.AIEnabled {
				return nil
			}
			if p.OwnerKey != run.OwnerKey || p.AnswerUserID != run.AnswerUserID {
				return errors.New("loop source owner mismatch")
			}
			var events []model.TeamRunEvent
			if e = tx.Where("run_id = ? AND sequence > ? AND sequence <= ? AND kind IN ?", run.ID, cursor.LastSequence, run.EventSequence, []string{"model_step.finished", "model_step.unknown", "tool.result"}).Order("sequence").Limit(32).Find(&events).Error; e != nil {
				return e
			}
			workflow := "server-run:" + run.ID
			workflowID := teamScopeKey("team-loop-workflow/v1", p.OwnerKey, p.ID, workflow)
			for _, event := range events {
				failedSequence = event.Sequence
				observation, source, e := readTeamLoopEvent(tx, run, event, now)
				if e != nil {
					return e
				}
				id := teamScopeKey("team-loop-source-event/v1", run.ID, event.Sequence)
				evidence := teamLoopEvidence{Schema: "team-loop-server-event/v1", ProjectID: p.ID, WorkflowID: workflowID, WorkflowKey: workflow, Event: &event, Source: &source}
				if e = storeTeamLoopEvidence(tx, *p, "event", id, evidence, now); e != nil {
					return e
				}
				observation.EvidenceRefs = []string{"document-version:" + teamLoopEvidenceID("event", id)}
				input := TeamLoopObservationInput{Observations: []TeamLoopObservation{observation}}
				if _, e = ReviewTeamWorkflowLoops(p.OwnerKey, p.ID, workflow, input.Observations); e != nil {
					return e
				}
				if e = storeTeamLoopObservations(tx, *p, workflow, input, now); e != nil {
					return e
				}
				cursor.LastSequence = event.Sequence
				collected++
			}
			cursor.NextPollAt, cursor.UpdatedAt, cursor.LastError, cursor.FailedSequence = now+60, now, "", 0
			return tx.Save(&cursor).Error
		})
		if err != nil {
			if ctx.Err() != nil {
				return out, err
			}
			out.Failed = append(out.Failed, candidate.ID)
			// Keep the original sequence; persist a bounded retry even if this
			// was the first collection and its transaction rolled back.
			code := "loop_event_collection_failed"
			if errors.Is(err, gorm.ErrRecordNotFound) {
				code = "loop_event_source_missing"
			} else if strings.HasPrefix(err.Error(), "team_loop_") && teamFactSQLIdentifier.MatchString(err.Error()) {
				code = err.Error()
			}
			if e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				p, e := (TeamDashboardService{DB: tx}).project(ctx, candidate.UserID, candidate.ProjectID)
				if e != nil {
					return e
				}
				if p.OwnerKey != candidate.OwnerKey {
					return errors.New("loop source owner mismatch")
				}
				cursor := model.TeamLoopEventCursor{RunID: candidate.ID, OwnerKey: candidate.OwnerKey, ProjectID: candidate.ProjectID, NextPollAt: now + 60, LastError: code, FailedSequence: failedSequence, UpdatedAt: now}
				if e = tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "run_id"}}, DoUpdates: clause.Assignments(map[string]any{"next_poll_at": now + 60, "last_error": code, "failed_sequence": failedSequence, "updated_at": now})}).Create(&cursor).Error; e != nil {
					return e
				}
				workflow := "server-run:" + candidate.ID
				evidence := teamLoopEvidence{Schema: "team-loop-collection-failure/v1", ProjectID: p.ID, WorkflowID: teamScopeKey("team-loop-workflow/v1", p.OwnerKey, p.ID, workflow), WorkflowKey: workflow, CollectionFailure: &teamLoopCollectionFailure{candidate.ID, failedSequence, code}}
				return storeTeamLoopEvidence(tx, *p, "collection_failure", teamScopeKey(candidate.ID, failedSequence, code), evidence, now)
			}); e != nil {
				return out, e
			}
		} else {
			out.Collected += collected
		}
	}
	return out, nil
}

func readTeamLoopEvent(tx *gorm.DB, run model.TeamRun, event model.TeamRunEvent, now int64) (TeamLoopObservation, teamLoopEventSource, error) {
	var payload struct {
		StepID      string `json:"step_id"`
		OperationID string `json:"operation_id"`
		Outcome     string `json:"outcome"`
		State       string `json:"state"`
	}
	row, source := TeamLoopObservation{}, teamLoopEventSource{RunID: run.ID}
	invalid := errors.New("team_loop_source_event_unresolved")
	if event.RunID != run.ID || event.CreatedAt <= 0 || event.CreatedAt > now || common.Unmarshal([]byte(event.Payload), &payload) != nil {
		return row, source, invalid
	}
	row.EventID = fmt.Sprintf("server:%s:%020d", run.ID, event.Sequence)
	row.OccurredAt = event.CreatedAt
	var state string
	if event.Kind == "tool.result" {
		var op model.TeamToolOperation
		if payload.OperationID == "" {
			return row, source, invalid
		}
		if e := tx.Where("id = ? AND run_id = ?", payload.OperationID, run.ID).First(&op).Error; e != nil {
			return row, source, e
		}
		state = payload.State
		if state != "unknown" && op.State != state {
			return row, source, invalid
		}
		source.TaskID, source.OperationID, source.RequestDigest, source.ResultDigest = op.TaskID, op.ID, op.RequestDigest, op.ResultDigest
		row.Node, row.Action, row.AttemptID, row.NodeOrdinal = "tool_execution", op.ToolName, "tool:"+op.ID, 1
		row.InputIdentityStatus = "unverified" // arguments do not identify working-tree input bytes
	} else {
		var step model.TeamModelStep
		if payload.StepID == "" {
			return row, source, invalid
		}
		if e := tx.Where("id = ? AND run_id = ?", payload.StepID, run.ID).First(&step).Error; e != nil {
			return row, source, e
		}
		state = payload.Outcome
		if event.Kind == "model_step.unknown" {
			state = "unknown"
		}
		if state != "unknown" && step.State != state {
			return row, source, invalid
		}
		source.TaskID, source.OperationID, source.RequestDigest, source.ResultDigest = step.TaskID, step.ID, step.RequestDigest, step.ResponseDigest
		row.Node, row.Action, row.AttemptID = "model_request", "model_request", "model:"+step.ID
	}
	source.ObservedState = state
	if state == "unknown" {
		source.ResultDigest = ""
	}
	row.ParentStage = "planning:" + run.ID
	if source.TaskID != "" {
		var task model.TeamTask
		if e := tx.Where("id = ? AND run_id = ?", source.TaskID, run.ID).First(&task).Error; e != nil {
			return row, source, e
		}
		source.TaskLineageID = task.TaskLineageID
		row.ParentStage = "task:" + task.ID
		if task.TaskLineageID != "" {
			row.ParentStage = "lineage:" + task.TaskLineageID
		}
	}
	row.RelevantInputDigest = source.RequestDigest
	switch state {
	case "completed":
		row.Outcome = "passed"
	case "failed":
		row.Outcome = "failed"
		row.FailureCode = row.Node + "_failed_reason_not_classified"
	case "unknown":
		row.Outcome = "unknown"
	case "discarded", "canceled":
		row.Outcome = "blocked"
	default:
		return row, source, invalid
	}
	return row, source, nil
}
