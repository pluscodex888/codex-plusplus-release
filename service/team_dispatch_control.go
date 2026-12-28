package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TeamDispatchWatchQuery is a solicited, owner-scoped inbox read. Event.ID is
// the durable cursor; it is deliberately used instead of the per-dispatch
// Sequence, which restarts at one for every dispatch.
type TeamDispatchWatchQuery struct {
	RunID          string
	SessionID      string
	WorkspaceEpoch string
	RunVersion     int64
	WorkerEpoch    int64
	AfterEventID   int64
	Limit          int
}

type TeamDispatchWatchItem struct {
	Record *model.TeamDispatchRecord
	Events []model.TeamDispatchEvent
}

type TeamDispatchWatchResult struct {
	Items  []TeamDispatchWatchItem
	Cursor int64
}

// TeamDispatchAckRequest records durable receipt by the client inbox. It does
// not transition the execution state and cannot grant execution authority.
type TeamDispatchAckRequest struct {
	RecordID        string
	RunID           string
	TaskID          string
	SessionID       string
	WorkspaceEpoch  string
	RunVersion      int64
	WorkerEpoch     int64
	TaskRevision    int64
	AckID           string
	ObservedEventID int64
}

func validateDispatchScope(runID, sessionID, epoch string, runVersion, workerEpoch int64) error {
	if !validTeamIdentifier(runID) || !validTeamIdentifier(sessionID) || !validTeamIdentifier(epoch) || runVersion < 0 || workerEpoch < 0 {
		return teamProtocolError("team_dispatch_invalid", 400, "invalid dispatch watch scope")
	}
	return nil
}

func (s TeamDispatchService) validateWatchRun(ctx context.Context, owner TeamOwner, q TeamDispatchWatchQuery) (string, error) {
	if err := validateDispatchScope(q.RunID, q.SessionID, q.WorkspaceEpoch, q.RunVersion, q.WorkerEpoch); err != nil {
		return "", err
	}
	ownerKey, err := dispatchOwner(owner)
	if err != nil {
		return "", err
	}
	var run model.TeamRun
	if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", q.RunID, ownerKey).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", teamProtocolError("team_dispatch_not_found", 404, "dispatch scope was not found")
		}
		return "", err
	}
	if run.UserID != owner.UserID || run.AnswerUserID != owner.AnswerUserID || run.SessionID != q.SessionID || run.WorkspaceEpoch != q.WorkspaceEpoch || run.Version != q.RunVersion || run.WorkerEpoch != q.WorkerEpoch {
		return "", teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch scope no longer matches its run")
	}
	return ownerKey, nil
}

// Watch reads only events belonging to the authenticated owner and the exact
// run/session/epoch tuple. It never waits, pushes, invokes a model, or changes
// a dispatch. A cursor is the auto-increment event identity, so records with
// independent per-dispatch sequences cannot hide events from one another.
func (s TeamDispatchService) Watch(ctx context.Context, owner TeamOwner, q TeamDispatchWatchQuery) (*TeamDispatchWatchResult, error) {
	if q.AfterEventID < 0 {
		return nil, teamProtocolError("team_cursor_invalid", 400, "invalid dispatch event cursor")
	}
	if q.Limit == 0 {
		q.Limit = 100
	}
	if q.Limit < 1 || q.Limit > 100 {
		return nil, teamProtocolError("team_cursor_invalid", 400, "dispatch watch limit is out of range")
	}
	ownerKey, err := s.validateWatchRun(ctx, owner, q)
	if err != nil {
		return nil, err
	}
	// Page the global event stream before loading records. Limiting records
	// first can hide a later dispatch whose event is newer than an older
	// dispatch, causing a reconnect cursor to skip work permanently.
	scopeDispatches := s.DB.WithContext(ctx).Model(&model.TeamDispatchRecord{}).
		Select("id").Where("owner_key = ? AND run_id = ? AND session_id = ? AND workspace_epoch = ? AND run_version = ? AND worker_epoch = ?", ownerKey, q.RunID, q.SessionID, q.WorkspaceEpoch, q.RunVersion, q.WorkerEpoch)
	var events []model.TeamDispatchEvent
	if err = s.DB.WithContext(ctx).Where("id > ? AND dispatch_id IN (?)", q.AfterEventID, scopeDispatches).
		Order("id asc").Limit(q.Limit).Find(&events).Error; err != nil {
		return nil, err
	}
	result := &TeamDispatchWatchResult{Items: make([]TeamDispatchWatchItem, 0), Cursor: q.AfterEventID}
	if len(events) == 0 {
		return result, nil
	}
	byDispatch := make(map[string][]model.TeamDispatchEvent, len(events))
	order := make([]string, 0, len(events))
	for _, event := range events {
		if _, seen := byDispatch[event.DispatchID]; !seen {
			order = append(order, event.DispatchID)
		}
		byDispatch[event.DispatchID] = append(byDispatch[event.DispatchID], event)
		if event.ID > result.Cursor {
			result.Cursor = event.ID
		}
	}
	var records []model.TeamDispatchRecord
	if err = s.DB.WithContext(ctx).Where("id IN (?)", order).Find(&records).Error; err != nil {
		return nil, err
	}
	recordByID := make(map[string]model.TeamDispatchRecord, len(records))
	for _, record := range records {
		recordByID[record.ID] = record
	}
	// The event query defines ordering; do not let database record ordering
	// reorder the cursor-visible inbox.
	sort.SliceStable(order, func(i, j int) bool {
		return byDispatch[order[i]][0].ID < byDispatch[order[j]][0].ID
	})
	for _, dispatchID := range order {
		record, ok := recordByID[dispatchID]
		if !ok {
			return nil, teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch event record is unavailable")
		}
		eventBatch := byDispatch[dispatchID]
		result.Items = append(result.Items, TeamDispatchWatchItem{Record: &record, Events: eventBatch})
	}
	return result, nil
}

// Status reads only the bound record, without loading its growing event history.
func (s TeamDispatchService) Status(ctx context.Context, owner TeamOwner, query TeamDispatchReplayQuery) (*model.TeamDispatchRecord, error) {
	return s.readDispatchRecord(ctx, owner, query)
}

func validateDispatchAck(req TeamDispatchAckRequest) error {
	if !validTeamIdentifier(req.RecordID) || !validTeamIdentifier(req.RunID) || !validTeamIdentifier(req.TaskID) || !validTeamIdentifier(req.SessionID) || !validTeamIdentifier(req.WorkspaceEpoch) || !validTeamIdentifier(req.AckID) || req.RunVersion < 0 || req.WorkerEpoch < 0 || req.TaskRevision <= 0 || req.ObservedEventID <= 0 {
		return teamProtocolError("team_dispatch_invalid", 400, "invalid dispatch acknowledgement")
	}
	return nil
}

// Acknowledge appends an immutable inbox receipt. Repeating the same AckID is
// an idempotent replay; a different AckID is a new receipt. The observed event
// must belong to this exact dispatch, preventing a cursor from another user,
// session or epoch from being accepted as proof of delivery.
func (s TeamDispatchService) Acknowledge(ctx context.Context, owner TeamOwner, req TeamDispatchAckRequest) (*model.TeamDispatchRecord, error) {
	if err := validateDispatchAck(req); err != nil {
		return nil, err
	}
	ownerKey, err := dispatchOwner(owner)
	if err != nil {
		return nil, err
	}
	var row model.TeamDispatchRecord
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockTeamDispatchRunTx(tx, ownerKey, req.RunID); err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ? AND session_id = ? AND workspace_epoch = ? AND run_version = ? AND worker_epoch = ? AND task_revision = ?", req.RecordID, ownerKey, req.RunID, req.TaskID, req.SessionID, req.WorkspaceEpoch, req.RunVersion, req.WorkerEpoch, req.TaskRevision).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamProtocolError("team_dispatch_not_found", 404, "dispatch scope was not found")
			}
			return err
		}
		if req.ObservedEventID > 0 {
			var observed model.TeamDispatchEvent
			if err := tx.Where("id = ? AND dispatch_id = ?", req.ObservedEventID, row.ID).First(&observed).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return teamProtocolError("team_dispatch_binding_conflict", 409, "observed event does not belong to dispatch")
				}
				return err
			}
		}
		var events []model.TeamDispatchEvent
		if err := tx.Where("dispatch_id = ? AND state = ?", row.ID, "acknowledged").Order("id desc").Find(&events).Error; err != nil {
			return err
		}
		for _, event := range events {
			var payload struct {
				AckID           string `json:"ack_id"`
				ObservedEventID int64  `json:"observed_event_id"`
			}
			if common.Unmarshal([]byte(event.Payload), &payload) == nil && payload.AckID == req.AckID {
				if payload.ObservedEventID != req.ObservedEventID {
					return teamProtocolError("team_dispatch_idempotency_conflict", 409, "acknowledgement identity was already used for another event")
				}
				return nil
			}
		}
		now := time.Now().Unix()
		if err := appendDispatchEventTx(tx, &row, "acknowledged", map[string]any{"dispatch_id": row.ID, "state": "acknowledged", "ack_id": strings.TrimSpace(req.AckID), "observed_event_id": req.ObservedEventID}, now); err != nil {
			return err
		}
		return tx.Model(&model.TeamDispatchRecord{}).Where("id = ?", row.ID).Updates(map[string]any{"event_sequence": row.EventSequence, "updated_at": now}).Error
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}
