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

const (
	TeamDispatchPending   = "pending"
	TeamDispatchLeased    = "leased"
	TeamDispatchSent      = "sent"
	TeamDispatchSucceeded = "succeeded"
	TeamDispatchFailed    = "failed"
	TeamDispatchCanceled  = "canceled"
)

// TeamDispatchRequest is the immutable admission identity plus the exact JSON
// input that a future relay may send.  No caller-supplied owner key is trusted.
type TeamDispatchRequest struct {
	RunID          string
	TaskID         string
	SessionID      string
	DispatchKey    string
	WorkspaceEpoch string
	RunVersion     int64
	WorkerEpoch    int64
	TaskRevision   int64
	Payload        []byte
}

// TeamDispatchTransition is a compare-and-swap state transition. Expected
// revision is required so a retry cannot overwrite a newer worker outcome.
type TeamDispatchTransition struct {
	RecordID         string
	RunID            string
	TaskID           string
	SessionID        string
	WorkspaceEpoch   string
	RunVersion       int64
	WorkerEpoch      int64
	TaskRevision     int64
	ExpectedRevision int64
	State            string
	Result           []byte
	ErrorCode        string
}

// TeamDispatchReplayQuery identifies one immutable dispatch scope.  Supplying
// all binding fields is intentional: replay must never become a cross-session
// or cross-epoch lookup by dispatch key alone.
type TeamDispatchReplayQuery struct {
	RecordID       string
	DispatchKey    string
	RunID          string
	TaskID         string
	SessionID      string
	WorkspaceEpoch string
	RunVersion     int64
	WorkerEpoch    int64
	TaskRevision   int64
}

type TeamDispatchReplay struct {
	Record *model.TeamDispatchRecord
	Events []model.TeamDispatchEvent
}

type TeamDispatchService struct{ DB *gorm.DB }

func dispatchStateValid(state string) bool {
	switch state {
	case TeamDispatchPending, TeamDispatchLeased, TeamDispatchSent, TeamDispatchSucceeded, TeamDispatchFailed, TeamDispatchCanceled:
		return true
	default:
		return false
	}
}

func dispatchStateTransitionAllowed(from, to string) bool {
	switch from {
	case TeamDispatchPending:
		return to == TeamDispatchLeased || to == TeamDispatchCanceled
	case TeamDispatchLeased:
		return to == TeamDispatchSent || to == TeamDispatchFailed || to == TeamDispatchCanceled
	case TeamDispatchSent:
		return to == TeamDispatchSucceeded || to == TeamDispatchFailed || to == TeamDispatchCanceled
	default:
		return false
	}
}

func validateDispatchIdentity(req TeamDispatchRequest) error {
	if !validTeamIdentifier(req.RunID) || !validTeamIdentifier(req.TaskID) || !validTeamIdentifier(req.SessionID) || !validTeamIdentifier(req.DispatchKey) || !validTeamIdentifier(req.WorkspaceEpoch) || req.RunVersion < 0 || req.WorkerEpoch < 0 || req.TaskRevision <= 0 || len(req.Payload) == 0 || len(req.Payload) > 2*1024*1024 {
		return teamProtocolError("team_dispatch_invalid", 400, "invalid dispatch identity or payload")
	}
	if common.ValidateJSONNoDuplicateObjectKeys(req.Payload) != nil {
		return teamProtocolError("team_dispatch_invalid", 400, "dispatch payload must be valid JSON")
	}
	return nil
}

func validateTransitionIdentity(req TeamDispatchTransition) error {
	if !validTeamIdentifier(req.RecordID) || !validTeamIdentifier(req.RunID) || !validTeamIdentifier(req.TaskID) || !validTeamIdentifier(req.SessionID) || !validTeamIdentifier(req.WorkspaceEpoch) || req.RunVersion < 0 || req.WorkerEpoch < 0 || req.TaskRevision <= 0 || req.ExpectedRevision <= 0 || !dispatchStateValid(req.State) {
		return teamProtocolError("team_dispatch_invalid", 400, "invalid dispatch transition")
	}
	if len(req.Result) > 2*1024*1024 || (len(req.Result) > 0 && common.ValidateJSONNoDuplicateObjectKeys(req.Result) != nil) {
		return teamProtocolError("team_dispatch_invalid", 400, "dispatch result must be valid JSON")
	}
	if len(req.ErrorCode) > 64 || strings.ContainsAny(req.ErrorCode, "\r\n") {
		return teamProtocolError("team_dispatch_invalid", 400, "invalid dispatch error code")
	}
	return nil
}

func dispatchOwner(owner TeamOwner) (string, error) {
	if owner.UserID <= 0 || strings.TrimSpace(owner.AnswerUserID) == "" {
		return "", teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	return teamScopeKey(owner.UserID, owner.AnswerUserID), nil
}

func dispatchDigest(data []byte) (string, error) {
	return TeamJSONDigest(data)
}

// Every dispatch event writer takes this run lock before the task/dispatch
// lock and holds it until commit. Auto-increment event IDs alone do not order
// commits: without this serialization, watch could advance past an earlier
// event that is still uncommitted on another dispatch in the same run.
func lockTeamDispatchRunTx(tx *gorm.DB, ownerKey, runID string) (*model.TeamRun, error) {
	var run model.TeamRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, ownerKey).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_dispatch_not_found", 404, "dispatch scope was not found")
		}
		return nil, err
	}
	return &run, nil
}

func validateDispatchRunTask(tx *gorm.DB, owner TeamOwner, ownerKey string, req TeamDispatchRequest) (*model.TeamRun, *model.TeamTask, error) {
	run, err := lockTeamDispatchRunTx(tx, ownerKey, req.RunID)
	if err != nil {
		return nil, nil, err
	}
	if run.UserID != owner.UserID || run.AnswerUserID != owner.AnswerUserID || run.SessionID != req.SessionID || run.WorkspaceEpoch != req.WorkspaceEpoch || run.Version != req.RunVersion || run.WorkerEpoch != req.WorkerEpoch {
		return nil, nil, teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch scope no longer matches its run")
	}
	var task model.TeamTask
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", req.TaskID, req.RunID).First(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, teamProtocolError("team_dispatch_not_found", 404, "dispatch task was not found")
		}
		return nil, nil, err
	}
	if task.Version != req.TaskRevision || task.WorkerEpoch != req.WorkerEpoch || task.PlanVersion != req.RunVersion {
		return nil, nil, teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch scope no longer matches its task")
	}
	return run, &task, nil
}

func sameDispatchRequest(row model.TeamDispatchRecord, ownerKey string, owner TeamOwner, req TeamDispatchRequest, digest string) error {
	if row.OwnerKey != ownerKey || row.UserID != owner.UserID || row.AnswerUserID != owner.AnswerUserID || row.RunID != req.RunID || row.TaskID != req.TaskID || row.SessionID != req.SessionID || row.WorkspaceEpoch != req.WorkspaceEpoch || row.RunVersion != req.RunVersion || row.WorkerEpoch != req.WorkerEpoch || row.TaskRevision != req.TaskRevision || row.RequestDigest != digest {
		return teamProtocolError("team_dispatch_idempotency_conflict", 409, "dispatch key was already used for different input")
	}
	return nil
}

func appendDispatchEventTx(tx *gorm.DB, row *model.TeamDispatchRecord, state string, payload any, now int64) error {
	body, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	digest, err := dispatchDigest(body)
	if err != nil {
		return err
	}
	seq := row.EventSequence + 1
	if err = tx.Create(&model.TeamDispatchEvent{DispatchID: row.ID, Sequence: seq, State: state, Payload: model.TeamDocument(body), Digest: digest, CreatedAt: now}).Error; err != nil {
		return err
	}
	row.EventSequence = seq
	return nil
}

// Enqueue persists an idempotent pending dispatch. It only records admission;
// it never invokes a model, grants a client capability or opens a route.
func (s TeamDispatchService) Enqueue(ctx context.Context, owner TeamOwner, req TeamDispatchRequest) (*model.TeamDispatchRecord, error) {
	if err := validateDispatchIdentity(req); err != nil {
		return nil, err
	}
	ownerKey, err := dispatchOwner(owner)
	if err != nil {
		return nil, err
	}
	digest, err := dispatchDigest(req.Payload)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	row := &model.TeamDispatchRecord{ID: common.GetUUID(), OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, RunID: req.RunID, TaskID: req.TaskID, SessionID: req.SessionID, DispatchKey: req.DispatchKey, WorkspaceEpoch: req.WorkspaceEpoch, RunVersion: req.RunVersion, WorkerEpoch: req.WorkerEpoch, TaskRevision: req.TaskRevision, Revision: 1, State: TeamDispatchPending, RequestDigest: digest, RequestJSON: model.TeamDocument(req.Payload), CreatedAt: now, UpdatedAt: now}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, _, e := validateDispatchRunTask(tx, owner, ownerKey, req)
		if e != nil {
			return e
		}
		var existing model.TeamDispatchRecord
		// Use a current read after the run lock, including when an enclosing
		// MySQL REPEATABLE READ transaction already established its snapshot.
		e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_key = ? AND run_id = ? AND task_id = ? AND session_id = ? AND dispatch_key = ?", ownerKey, req.RunID, req.TaskID, req.SessionID, req.DispatchKey).First(&existing).Error
		if e == nil {
			if e = sameDispatchRequest(existing, ownerKey, owner, req, digest); e != nil {
				return e
			}
			*row = existing
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		row.TeamID = run.TeamID
		if e = tx.Create(row).Error; e != nil {
			return e
		}
		if e = appendDispatchEventTx(tx, row, TeamDispatchPending, map[string]any{"dispatch_id": row.ID, "state": TeamDispatchPending, "revision": row.Revision}, now); e != nil {
			return e
		}
		return tx.Model(&model.TeamDispatchRecord{}).Where("id = ?", row.ID).Updates(map[string]any{"event_sequence": row.EventSequence, "updated_at": now}).Error
	})
	if err != nil {
		// The run lock already serializes inserts for this idempotency scope.
		// Replaying a row outside the transaction would hide a failed current
		// run/task fence or database error behind an old successful admission.
		return nil, err
	}
	return row, nil
}

// Transition performs a strict compare-and-swap and appends replay evidence.
func (s TeamDispatchService) Transition(ctx context.Context, owner TeamOwner, req TeamDispatchTransition) (*model.TeamDispatchRecord, error) {
	if err := validateTransitionIdentity(req); err != nil {
		return nil, err
	}
	ownerKey, err := dispatchOwner(owner)
	if err != nil {
		return nil, err
	}
	var row model.TeamDispatchRecord
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, err := lockTeamDispatchRunTx(tx, ownerKey, req.RunID)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ? AND session_id = ? AND workspace_epoch = ? AND run_version = ? AND worker_epoch = ? AND task_revision = ?", req.RecordID, ownerKey, req.RunID, req.TaskID, req.SessionID, req.WorkspaceEpoch, req.RunVersion, req.WorkerEpoch, req.TaskRevision).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamProtocolError("team_dispatch_not_found", 404, "dispatch scope was not found")
			}
			return err
		}
		if run.UserID != owner.UserID || run.AnswerUserID != owner.AnswerUserID || run.SessionID != req.SessionID || run.WorkspaceEpoch != req.WorkspaceEpoch || run.Version != req.RunVersion || run.WorkerEpoch != req.WorkerEpoch {
			return teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch scope no longer matches its run")
		}
		if row.Revision != req.ExpectedRevision {
			return teamProtocolError("team_dispatch_revision_conflict", 409, "dispatch revision is stale")
		}
		if !dispatchStateTransitionAllowed(row.State, req.State) {
			return teamProtocolError("team_dispatch_state_conflict", 409, "dispatch state transition is not allowed")
		}
		if (req.State == TeamDispatchSucceeded || req.State == TeamDispatchFailed) && row.State == TeamDispatchPending {
			return teamProtocolError("team_dispatch_state_conflict", 409, "dispatch must be sent before terminal completion")
		}
		if req.State == TeamDispatchFailed && req.ErrorCode == "" {
			return teamProtocolError("team_dispatch_invalid", 400, "failed dispatch needs an error code")
		}
		now := time.Now().Unix()
		priorState := row.State
		row.State = req.State
		row.Revision++
		row.UpdatedAt = now
		row.ErrorCode = ""
		row.ResultJSON = ""
		row.ResultDigest = ""
		if len(req.Result) > 0 {
			row.ResultJSON = model.TeamDocument(req.Result)
			row.ResultDigest, err = dispatchDigest(req.Result)
			if err != nil {
				return err
			}
		}
		row.ErrorCode = req.ErrorCode
		updated := tx.Model(&model.TeamDispatchRecord{}).Where("id = ? AND revision = ? AND state = ?", row.ID, req.ExpectedRevision, priorState).Updates(map[string]any{"state": row.State, "revision": row.Revision, "result_json": row.ResultJSON, "result_digest": row.ResultDigest, "error_code": row.ErrorCode, "updated_at": row.UpdatedAt})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return teamProtocolError("team_dispatch_revision_conflict", 409, "dispatch revision is stale")
		}
		if err = appendDispatchEventTx(tx, &row, row.State, map[string]any{"dispatch_id": row.ID, "state": row.State, "revision": row.Revision, "error_code": row.ErrorCode, "result_digest": row.ResultDigest}, now); err != nil {
			return err
		}
		return tx.Model(&model.TeamDispatchRecord{}).Where("id = ?", row.ID).Updates(map[string]any{"event_sequence": row.EventSequence, "updated_at": now}).Error
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// Replay returns the current durable row plus its ordered immutable evidence.
func (s TeamDispatchService) Replay(ctx context.Context, owner TeamOwner, query TeamDispatchReplayQuery) (*TeamDispatchReplay, error) {
	row, err := s.readDispatchRecord(ctx, owner, query)
	if err != nil {
		return nil, err
	}
	var events []model.TeamDispatchEvent
	if err = s.DB.WithContext(ctx).Where("dispatch_id = ?", row.ID).Order("sequence asc").Find(&events).Error; err != nil {
		return nil, err
	}
	return &TeamDispatchReplay{Record: row, Events: events}, nil
}

func (s TeamDispatchService) readDispatchRecord(ctx context.Context, owner TeamOwner, query TeamDispatchReplayQuery) (*model.TeamDispatchRecord, error) {
	if (query.RecordID == "" && query.DispatchKey == "") || (query.RecordID != "" && !validTeamIdentifier(query.RecordID)) || (!validTeamIdentifier(query.RunID) || !validTeamIdentifier(query.TaskID) || !validTeamIdentifier(query.SessionID) || !validTeamIdentifier(query.WorkspaceEpoch) || query.RunVersion < 0 || query.WorkerEpoch < 0 || query.TaskRevision <= 0) {
		return nil, teamProtocolError("team_dispatch_invalid", 400, "invalid dispatch replay query")
	}
	if query.DispatchKey != "" && !validTeamIdentifier(query.DispatchKey) {
		return nil, teamProtocolError("team_dispatch_invalid", 400, "invalid dispatch replay key")
	}
	ownerKey, err := dispatchOwner(owner)
	if err != nil {
		return nil, err
	}
	var row model.TeamDispatchRecord
	db := s.DB.WithContext(ctx).Where("owner_key = ? AND run_id = ? AND task_id = ? AND session_id = ? AND workspace_epoch = ? AND run_version = ? AND worker_epoch = ? AND task_revision = ?", ownerKey, query.RunID, query.TaskID, query.SessionID, query.WorkspaceEpoch, query.RunVersion, query.WorkerEpoch, query.TaskRevision)
	if query.RecordID != "" {
		db = db.Where("id = ?", query.RecordID)
	} else {
		db = db.Where("dispatch_key = ?", query.DispatchKey)
	}
	if err = db.First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_dispatch_not_found", 404, "dispatch scope was not found")
		}
		return nil, err
	}
	return &row, nil
}
