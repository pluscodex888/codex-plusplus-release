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
)

const teamLoopMaintenanceWorkflow = "server-maintenance:project-records"

type teamLoopMaintenanceCollection struct {
	Initialized     bool     `json:"maintenance_initialized"`
	BackfillAfterID int64    `json:"maintenance_backfill_after_id"`
	BackfillUntilID int64    `json:"maintenance_backfill_until_id"`
	AfterID         int64    `json:"maintenance_after_id"`
	Collected       int      `json:"maintenance_collected"`
	Rejected        []string `json:"maintenance_rejected"`
}

// Current failures must not wait behind days of historical receipts. Freeze
// the initial split once; both windows retain monotone, independently saved
// cursors and share a single bounded collection budget.
func (s TeamLoopObservationService) collectMaintenanceWindows(ctx context.Context, state teamLoopMaintenanceCollection, now int64) (teamLoopMaintenanceCollection, error) {
	window, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	state.Collected, state.Rejected = 0, []string{}
	if !state.Initialized {
		var recent []model.SystemTask
		if err := s.DB.WithContext(window).Select("id").Where("type = ?", teamProjectArchiveTaskType).Order("id DESC").Limit(16).Find(&recent).Error; err != nil {
			return state, err
		}
		if len(recent) > 0 {
			state.AfterID = recent[len(recent)-1].ID - 1
		}
		state.BackfillUntilID, state.Initialized = state.AfterID, true
	}
	current, err := s.collectMaintenance(window, state.AfterID, 0, now)
	state.AfterID, state.Collected = current.AfterID, current.Collected
	state.Rejected = append(state.Rejected, current.Rejected...)
	if err != nil {
		return state, err
	}
	if state.BackfillAfterID < state.BackfillUntilID {
		old, err := s.collectMaintenance(window, state.BackfillAfterID, state.BackfillUntilID, now)
		state.BackfillAfterID = old.AfterID
		state.Collected += old.Collected
		state.Rejected = append(state.Rejected, old.Rejected...)
		return state, err
	}
	return state, nil
}

type teamLoopMaintenanceSource struct {
	TaskID       string `json:"task_id"`
	DatabaseID   int64  `json:"database_id"`
	ResultSHA256 string `json:"result_sha256"`
	Node         string `json:"node"`
	TargetID     string `json:"target_id"`
	Code         string `json:"code"`
	OccurredAt   int64  `json:"occurred_at"`
}

// Consume durable receipts independently of the failing Git transport. The
// existing review task persists this cursor; partial writes are idempotent if
// its final receipt cannot be saved. Do not skip an unfinished source task.
func (s TeamLoopObservationService) collectMaintenance(ctx context.Context, after, through, now int64) (teamLoopMaintenanceCollection, error) {
	out := teamLoopMaintenanceCollection{AfterID: after, Rejected: []string{}}
	window, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var tasks []model.SystemTask
	query := s.DB.WithContext(window).Where("type = ? AND id > ?", teamProjectArchiveTaskType, after)
	if through > 0 {
		query = query.Where("id <= ?", through)
	}
	if err := query.Order("id").Limit(16).Find(&tasks).Error; err != nil {
		return out, err
	}
	if len(tasks) == 0 && through > 0 {
		out.AfterID = through
	}
	for _, task := range tasks {
		if task.Status != model.SystemTaskStatusSucceeded && task.Status != model.SystemTaskStatusFailed {
			break
		}
		// A task can finish while this batch is being read. Leave that newer
		// receipt for the next clock snapshot rather than rejecting it forever.
		if task.UpdatedAt > now {
			break
		}
		var state teamProjectArchiveMaintenanceState
		if task.TaskID == "" || task.UpdatedAt <= 0 || len(task.Result) > 256*1024 || common.Unmarshal([]byte(task.Result), &state) != nil || len(state.Deferred) > 128 || task.Result == "null" || task.Result == "" || task.Status == model.SystemTaskStatusFailed && len(state.Deferred) == 0 {
			out.Rejected = append(out.Rejected, fmt.Sprintf("%d:maintenance_source_invalid", task.ID))
			out.AfterID = task.ID
			continue
		}
		count := 0
		rejected := []string{}
		err := s.DB.WithContext(window).Transaction(func(tx *gorm.DB) error {
			seen := map[string]bool{}
			for _, reason := range state.Deferred {
				parts := strings.Split(reason, ":")
				if len(parts) != 3 || parts[1] == "" || len(parts[1]) > 128 || !teamFactSQLIdentifier.MatchString(parts[2]) || len(parts[2]) > 128 {
					rejected = append(rejected, fmt.Sprintf("%d:maintenance_reason_unscoped", task.ID))
					continue
				}
				projectID, owner := parts[1], ""
				ordinal := 0
				switch parts[0] {
				case "loop_feed_deferred", "loop_feed_rejected":
					ordinal = 1
				case "document_import_deferred":
					ordinal = 2
				case "snapshot_deferred":
					ordinal = 3
				case "records_deferred":
					ordinal = 4
				case "unified_records_deferred":
					ordinal = 5
					var cut model.TeamProjectFactCapture
					if err := tx.Select("project_id, owner_key").Where("id = ?", parts[1]).First(&cut).Error; err != nil {
						if !errors.Is(err, gorm.ErrRecordNotFound) {
							return err
						}
						rejected = append(rejected, fmt.Sprintf("%d:maintenance_capture_missing", task.ID))
						continue
					}
					projectID, owner = cut.ProjectID, cut.OwnerKey
				case "archive_deferred":
					ordinal = 6
					var snapshot model.TeamProjectProgressSnapshot
					if err := tx.Select("project_id, owner_key").Where("id = ?", parts[1]).First(&snapshot).Error; err != nil {
						if !errors.Is(err, gorm.ErrRecordNotFound) {
							return err
						}
						rejected = append(rejected, fmt.Sprintf("%d:maintenance_snapshot_missing", task.ID))
						continue
					}
					projectID, owner = snapshot.ProjectID, snapshot.OwnerKey
				default:
					rejected = append(rejected, fmt.Sprintf("%d:maintenance_node_unrecognized", task.ID))
					continue
				}
				var p model.TeamProject
				if err := tx.Where("id = ?", projectID).First(&p).Error; err != nil {
					if !errors.Is(err, gorm.ErrRecordNotFound) {
						return err
					}
					rejected = append(rejected, fmt.Sprintf("%d:maintenance_project_missing", task.ID))
					continue
				}
				if p.OwnerKey != teamScopeKey(p.UserID, p.AnswerUserID) || owner != "" && owner != p.OwnerKey {
					rejected = append(rejected, fmt.Sprintf("%d:maintenance_owner_mismatch", task.ID))
					continue
				}
				if !p.AIEnabled {
					continue
				}
				key := teamScopeKey(task.TaskID, p.ID, parts[0])
				if seen[key] {
					continue
				}
				seen[key] = true
				source := teamLoopMaintenanceSource{TaskID: task.TaskID, DatabaseID: task.ID, ResultSHA256: TeamBytesDigest([]byte(task.Result)), Node: parts[0], TargetID: parts[1], Code: parts[2], OccurredAt: task.UpdatedAt}
				workflowID := teamScopeKey("team-loop-workflow/v1", p.OwnerKey, p.ID, teamLoopMaintenanceWorkflow)
				evidence := teamLoopEvidence{Schema: "team-loop-maintenance-source/v1", ProjectID: p.ID, WorkflowID: workflowID, WorkflowKey: teamLoopMaintenanceWorkflow, MaintenanceSource: &source}
				if err := storeTeamLoopEvidence(tx, p, "maintenance", key, evidence, task.UpdatedAt); err != nil {
					return err
				}
				// Source phases share a receipt timestamp. Preserve their fixed
				// order instead of letting a random hash choose the first failure.
				eventID := fmt.Sprintf("%02d-%s", ordinal, key)
				row := TeamLoopObservation{EventID: eventID, ParentStage: "project_record_maintenance", Node: parts[0], NodeOrdinal: ordinal, AttemptID: task.TaskID, Action: parts[0], Outcome: "failed", FailureCode: parts[2], RelevantInputDigest: TeamBytesDigest([]byte(task.Payload)), InputIdentityStatus: "unverified", OccurredAt: task.UpdatedAt, EvidenceRefs: []string{"document-version:" + teamLoopEvidenceID("maintenance", key)}}
				input := TeamLoopObservationInput{Observations: []TeamLoopObservation{row}}
				if _, err := ReviewTeamWorkflowLoops(p.OwnerKey, p.ID, teamLoopMaintenanceWorkflow, input.Observations); err != nil {
					return err
				}
				var existing int64
				if err := tx.Model(&model.TeamLoopObservationRecord{}).Where("id = ?", teamScopeKey(workflowID, eventID)).Count(&existing).Error; err != nil {
					return err
				}
				if err := storeTeamLoopObservations(tx, p, teamLoopMaintenanceWorkflow, input, now); err != nil {
					return err
				}
				if existing == 0 {
					count++
				}
			}
			return nil
		})
		if err != nil {
			return out, err
		}
		out.Collected += count
		out.Rejected = append(out.Rejected, rejected...)
		out.AfterID = task.ID
	}
	return out, nil
}
