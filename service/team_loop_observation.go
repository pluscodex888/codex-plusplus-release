package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TeamLoopObservationInput struct {
	SourceGitCommit string                `json:"source_git_commit"`
	Observations    []TeamLoopObservation `json:"observations"`
}

type TeamLoopObservationService struct{ DB *gorm.DB }

// Record receives diagnostic facts from an authenticated owner. A claimed Git
// commit is retained, not presented as independently verified evidence.
func (s TeamLoopObservationService) Record(ctx context.Context, userID int, projectID, workflow string, input TeamLoopObservationInput, now int64) (string, error) {
	p, err := (TeamDashboardService{DB: s.DB}).project(ctx, userID, projectID)
	if err != nil {
		return "", err
	}
	if now <= 0 || workflow == "" || strings.HasPrefix(workflow, "server-run:") || strings.HasPrefix(workflow, "server-maintenance:") || len(workflow) > 128 || strings.TrimSpace(workflow) != workflow || strings.ContainsAny(workflow, "\x00\r\n") || len(input.Observations) == 0 || len(input.Observations) > 32 || input.SourceGitCommit == "" || !validTeamSourceGitOID(input.SourceGitCommit) {
		return "", teamProtocolError("team_loop_input_invalid", 400, "bounded workflow observations and source commit required")
	}
	if _, err = ReviewTeamWorkflowLoops(p.OwnerKey, p.ID, workflow, input.Observations); err != nil {
		return "", teamProtocolError("team_loop_input_invalid", 400, err.Error())
	}
	for _, row := range input.Observations {
		if row.OccurredAt > now || len(row.EventID) > 128 || len(row.ParentStage) > 128 || len(row.Node) > 128 || len(row.AttemptID) > 128 || len(row.Action) > 256 || len(row.FailureCode) > 256 || len(row.VersionDiagnostic) > 256 {
			return "", teamProtocolError("team_loop_input_invalid", 400, "invalid observation time or field length")
		}
	}
	id := teamScopeKey("team-loop-workflow/v1", p.OwnerKey, p.ID, workflow)
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return storeTeamLoopObservations(tx, *p, workflow, input, now)
	})
	return id, err
}

// Internal caller has authenticated the immutable server event; it may leave
// the claimed Git commit empty. HTTP callers still use Record's validation.
func storeTeamLoopObservations(tx *gorm.DB, p model.TeamProject, workflow string, input TeamLoopObservationInput, now int64) error {
	id := teamScopeKey("team-loop-workflow/v1", p.OwnerKey, p.ID, workflow)
	w := model.TeamLoopWorkflow{ID: id, OwnerKey: p.OwnerKey, ProjectID: p.ID, WorkflowKey: workflow, CreatedAt: now, NextDueAt: now + TeamLoopReviewIntervalSeconds, NextPollAt: now + TeamLoopReviewIntervalSeconds}
	if e := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&w).Error; e != nil {
		return e
	}
	newObservation := false
	for _, row := range input.Observations {
		raw, e := common.Marshal(row)
		if e != nil {
			return e
		}
		record := model.TeamLoopObservationRecord{ID: teamScopeKey(id, row.EventID), WorkflowID: id, EventID: row.EventID, OccurredAt: row.OccurredAt, PayloadJSON: model.TeamDocument(raw), PayloadSHA256: TeamBytesDigest(raw), SourceGitCommit: input.SourceGitCommit, CreatedAt: now}
		insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
		if insert.Error != nil {
			return insert.Error
		}
		newObservation = newObservation || insert.RowsAffected == 1
		var stored model.TeamLoopObservationRecord
		if e = tx.Where("id = ? AND workflow_id = ?", record.ID, id).First(&stored).Error; e != nil {
			return e
		}
		if stored.PayloadSHA256 != record.PayloadSHA256 || stored.PayloadJSON != record.PayloadJSON || stored.SourceGitCommit != record.SourceGitCommit {
			return teamProtocolError("team_loop_event_conflict", 409, "observation event already has different content")
		}
		evidence := teamLoopEvidence{Schema: "team-loop-observation-evidence/v1", ProjectID: p.ID, WorkflowID: id, WorkflowKey: workflow, Observation: &stored}
		if e = storeTeamLoopEvidence(tx, p, "observation", stored.ID, evidence, stored.CreatedAt); e != nil {
			return e
		}
	}
	if newObservation {
		// Preserve the first outstanding event's clock and any error backoff.
		if e := tx.Model(&model.TeamLoopWorkflow{}).Where("id = ? AND (observation_due_at = 0 OR observation_due_at IS NULL)", id).Update("observation_due_at", now).Error; e != nil {
			return e
		}
		return tx.Model(&model.TeamLoopWorkflow{}).Where("id = ? AND next_poll_at > ? AND (last_error = '' OR last_error IS NULL)", id, now).Update("next_poll_at", now).Error
	}
	return nil
}

type TeamLoopWorkflowStatus struct {
	WorkflowID         string                            `json:"workflow_id"`
	NextDueAt          int64                             `json:"next_due_at"`
	ObservationDueAt   int64                             `json:"observation_due_at,omitempty"`
	LastCheckedAt      int64                             `json:"last_checked_at"`
	Status             string                            `json:"status"`
	LastError          string                            `json:"last_error,omitempty"`
	LastReceipt        *model.TeamLoopCheckReceipt       `json:"last_receipt,omitempty"`
	Findings           []model.TeamLoopPersistentFinding `json:"findings"`
	MoreFindings       bool                              `json:"more_findings"`
	ExecutionAuthority bool                              `json:"execution_authority"`
}

func (s TeamLoopObservationService) Status(ctx context.Context, userID int, projectID, workflow string, now int64) (TeamLoopWorkflowStatus, error) {
	result := TeamLoopWorkflowStatus{Findings: []model.TeamLoopPersistentFinding{}}
	p, err := (TeamDashboardService{DB: s.DB}).project(ctx, userID, projectID)
	if err != nil {
		return result, err
	}
	id := teamScopeKey("team-loop-workflow/v1", p.OwnerKey, p.ID, workflow)
	var w model.TeamLoopWorkflow
	if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", id, p.OwnerKey, p.ID).First(&w).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return result, teamProtocolError("team_loop_workflow_not_found", 404, "workflow not registered")
	} else if err != nil {
		return result, err
	}
	result.WorkflowID, result.NextDueAt, result.LastCheckedAt, result.LastError = id, w.NextDueAt, w.LastCheckedAt, w.LastError
	result.ObservationDueAt = w.ObservationDueAt
	result.Status = "awaiting_first_check"
	if w.LastCheckedAt > 0 {
		result.Status = "checked_bounded_scope"
	}
	if w.NextDueAt <= now || w.ObservationDueAt > 0 && w.ObservationDueAt <= now {
		result.Status = "overdue"
	}
	if w.LastError != "" {
		result.Status = "observation_failed"
	}
	if strings.HasPrefix(workflow, "server-run:") {
		var cursor model.TeamLoopEventCursor
		if err = s.DB.WithContext(ctx).Where("run_id = ? AND owner_key = ? AND project_id = ?", strings.TrimPrefix(workflow, "server-run:"), p.OwnerKey, p.ID).First(&cursor).Error; err != nil {
			return result, err
		}
		if cursor.LastError != "" {
			result.Status, result.LastError = "observation_failed", cursor.LastError
		}
	}
	if !p.AIEnabled {
		result.Status = "project_disabled"
	}
	if w.LastCheckID != "" {
		var receipt model.TeamLoopCheckReceipt
		if err = s.DB.WithContext(ctx).Where("id = ? AND workflow_id = ?", w.LastCheckID, id).First(&receipt).Error; err != nil {
			return result, err
		}
		result.LastReceipt = &receipt
	}
	if err = s.DB.WithContext(ctx).Where("workflow_id = ?", id).Order("first_detected_at,id").Limit(51).Find(&result.Findings).Error; err != nil {
		return result, err
	}
	if len(result.Findings) > 50 {
		result.MoreFindings = true
		result.Findings = result.Findings[:50]
	}
	return result, nil
}

type TeamLoopScanResult struct {
	Checked int      `json:"checked"`
	Failed  []string `json:"failed_workflows"`
}

// SystemTask owns the execution lease. Transactional due-time CAS additionally
// makes same-slot reentry harmless and commits receipt and cursor together.
func (s TeamLoopObservationService) Scan(ctx context.Context, now int64) (TeamLoopScanResult, error) {
	result := TeamLoopScanResult{Failed: []string{}}
	if s.DB == nil || now <= 0 {
		return result, errors.New("loop review database and clock required")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var workflows []model.TeamLoopWorkflow
	projects := s.DB.WithContext(ctx).Model(&model.TeamProject{}).Select("id").Where("ai_enabled = ?", true)
	if err := s.DB.WithContext(ctx).Where("next_poll_at <= ? AND project_id IN (?)", now, projects).Order("next_poll_at,id").Limit(32).Find(&workflows).Error; err != nil {
		return result, err
	}
	for _, candidate := range workflows {
		checked := false
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var w model.TeamLoopWorkflow
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", candidate.ID).First(&w).Error; e != nil {
				return e
			}
			if w.NextPollAt > now || w.NextDueAt > now && (w.ObservationDueAt == 0 || w.ObservationDueAt > now) {
				return nil
			}
			var p model.TeamProject
			if e := tx.Where("id = ? AND owner_key = ? AND ai_enabled = ?", w.ProjectID, w.OwnerKey, true).First(&p).Error; e != nil {
				return e
			}
			if p.OwnerKey != teamScopeKey(p.UserID, p.AnswerUserID) {
				return errors.New("loop workflow owner mismatch")
			}
			var stored []model.TeamLoopObservationRecord
			if e := tx.Where("workflow_id = ?", w.ID).Order("occurred_at DESC,event_id DESC").Limit(128).Find(&stored).Error; e != nil {
				return e
			}
			if len(stored) == 0 {
				return errors.New("loop observations missing")
			}
			rows := make([]TeamLoopObservation, 0, len(stored))
			for _, record := range stored {
				var row TeamLoopObservation
				if TeamBytesDigest([]byte(record.PayloadJSON)) != record.PayloadSHA256 {
					return errors.New("loop observation integrity mismatch")
				}
				if e := common.Unmarshal([]byte(record.PayloadJSON), &row); e != nil {
					return e
				}
				if row.EventID != record.EventID || row.OccurredAt != record.OccurredAt || row.OccurredAt > now {
					return errors.New("loop observation identity mismatch")
				}
				rows = append(rows, row)
			}
			review, e := ReviewTeamWorkflowLoops(w.OwnerKey, w.ProjectID, w.WorkflowKey, rows)
			if e != nil {
				return e
			}
			raw, e := common.Marshal(review)
			if e != nil {
				return e
			}
			check := model.TeamLoopCheckReceipt{ID: teamScopeKey(w.ID, w.NextDueAt), Trigger: "scheduled", WorkflowID: w.ID, DueAt: w.NextDueAt, CheckedAt: now, DelaySeconds: now - w.NextDueAt, InputDigest: review.InputDigest, ResultJSON: model.TeamDocument(raw), EvidenceStatus: "reported_git_references_not_independently_verified"}
			if w.ObservationDueAt > 0 {
				check.ObservationDueAt = w.ObservationDueAt
				check.ObservationDelaySeconds = now - w.ObservationDueAt
			}
			next := w.NextDueAt
			if w.NextDueAt > now {
				if w.LastCheckID != "" {
					var prior model.TeamLoopCheckReceipt
					if e = tx.Where("id = ? AND workflow_id = ?", w.LastCheckID, w.ID).First(&prior).Error; e != nil {
						return e
					}
					if prior.InputDigest == review.InputDigest {
						// A late event outside the bounded window adds no review input.
						return tx.Model(&model.TeamLoopWorkflow{}).Where("id = ? AND next_due_at = ? AND next_poll_at = ?", w.ID, w.NextDueAt, w.NextPollAt).Updates(map[string]any{"observation_due_at": 0, "next_poll_at": next, "last_error": ""}).Error
					}
				}
				check.ID = teamScopeKey(w.ID, "observation", w.NextDueAt, review.InputDigest)
				check.Trigger, check.DueAt = "observation", w.ObservationDueAt
				check.DelaySeconds = now - check.DueAt
			} else {
				next += ((now-w.NextDueAt)/TeamLoopReviewIntervalSeconds + 1) * TeamLoopReviewIntervalSeconds
			}
			updated := tx.Model(&model.TeamLoopWorkflow{}).Where("id = ? AND next_due_at = ? AND next_poll_at = ?", w.ID, w.NextDueAt, w.NextPollAt).Updates(map[string]any{"next_due_at": next, "next_poll_at": next, "observation_due_at": 0, "last_checked_at": now, "last_check_id": check.ID, "last_error": ""})
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return nil
			}
			if e = tx.Create(&check).Error; e != nil {
				return e
			}
			inputDocuments := make([]string, 0, len(stored))
			for _, record := range stored {
				input := teamLoopEvidence{Schema: "team-loop-observation-evidence/v1", ProjectID: p.ID, WorkflowID: w.ID, WorkflowKey: w.WorkflowKey, Observation: &record}
				if e = storeTeamLoopEvidence(tx, p, "observation", record.ID, input, record.CreatedAt); e != nil {
					return e
				}
				inputDocuments = append(inputDocuments, teamLoopEvidenceID("observation", record.ID))
			}
			evidence := teamLoopEvidence{Schema: "team-loop-check-evidence/v1", ProjectID: p.ID, WorkflowID: w.ID, WorkflowKey: w.WorkflowKey, Check: &check, InputDocumentIDs: inputDocuments}
			if e = storeTeamLoopEvidence(tx, p, "check", check.ID, evidence, now); e != nil {
				return e
			}
			for _, f := range review.Findings {
				body, e := common.Marshal(f)
				if e != nil {
					return e
				}
				finding := model.TeamLoopPersistentFinding{ID: f.ID, WorkflowID: w.ID, State: "diagnosis_required", FirstDetectedAt: now, LastDetectedAt: now, LastCheckID: check.ID, FindingJSON: model.TeamDocument(body)}
				if e = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&finding).Error; e != nil {
					return e
				}
				if e = tx.Model(&model.TeamLoopPersistentFinding{}).Where("id = ? AND workflow_id = ?", f.ID, w.ID).Updates(map[string]any{"last_detected_at": now, "last_check_id": check.ID, "finding_json": model.TeamDocument(body)}).Error; e != nil {
					return e
				}
			}
			checked = true
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return result, err
			}
			result.Failed = append(result.Failed, candidate.ID)
			// Keep the original due time and last successful receipt.
			if e := s.DB.WithContext(ctx).Model(&model.TeamLoopWorkflow{}).Where("id = ? AND next_due_at = ? AND next_poll_at = ?", candidate.ID, candidate.NextDueAt, candidate.NextPollAt).Updates(map[string]any{"next_poll_at": now + 60, "last_error": "loop_observation_failed"}).Error; e != nil {
				return result, e
			}
		} else if checked {
			result.Checked++
		}
	}
	return result, nil
}
