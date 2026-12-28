package service

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ImportHistory validates and atomically caches one complete client-owned
// history snapshot for a prepared mode transition. It deliberately does not
// update SmartSession or any ordinary /v1/responses history.
func (s TeamSessionBridgeService) ImportHistory(ctx context.Context, owner TeamOwner, intentID string, request dto.TeamSessionBridgeHistoryImportRequest) (*dto.TeamSessionBridgeHistoryReceipt, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !validTeamIdentifier(intentID) || !validTeamIdentifier(request.ImportID) || !validTeamIdentifier(request.SessionID) || !validTeamIdentifier(request.SourceThreadID) || !validTeamIdentifier(request.TargetThreadID) || (request.TeamID != "" && !validTeamIdentifier(request.TeamID)) || (request.ProjectID != "" && !validTeamIdentifier(request.ProjectID)) || (request.ClientInstanceID != "" && !validTeamIdentifier(request.ClientInstanceID)) || (request.WorkspaceID != "" && !validTeamIdentifier(request.WorkspaceID)) || (request.WorkspaceEpoch != "" && !validTeamIdentifier(request.WorkspaceEpoch)) || (request.SourceDigest != "" && !teamSHA256Digest(request.SourceDigest)) || !teamSHA256Digest(request.TargetBaselineDigest) {
		return nil, teamProtocolError("team_bridge_history_invalid", 400, "invalid history import identity or digest")
	}
	if request.SourceHistoryDigest == "" {
		request.SourceHistoryDigest = request.HistoryDigest
	}
	if request.HistoryDigest == "" {
		request.HistoryDigest = request.SourceHistoryDigest
	}
	if !teamSHA256Digest(request.SourceHistoryDigest) || request.SourceHistoryDigest != request.HistoryDigest {
		return nil, teamProtocolError("team_bridge_history_invalid", 400, "history digest is required and must be consistent")
	}
	if request.HistoryRaw != "" {
		if len(request.History) != 0 && string(request.History) != request.HistoryRaw {
			return nil, teamProtocolError("team_bridge_history_invalid", 400, "history and history_raw disagree")
		}
		request.History = json.RawMessage(request.HistoryRaw)
	}
	if len(request.History) > dto.TeamHistoryByteBudget {
		return nil, teamProtocolError("team_history_too_large", 413, "team history exceeds the byte budget")
	}
	if common.GetJsonType(request.History) != "array" || common.ValidateJSONNoDuplicateObjectKeys(request.History) != nil {
		return nil, teamProtocolError("team_history_invalid", 400, "history snapshot must be one duplicate-free JSON array")
	}
	var items []json.RawMessage
	if err := common.Unmarshal(request.History, &items); err != nil {
		return nil, teamProtocolError("team_history_invalid", 400, "history snapshot is not valid JSON")
	}
	if err := validateTeamCommittedHistory(items); err != nil {
		return nil, err
	}
	if TeamBytesDigest(request.History) != request.HistoryDigest {
		return nil, teamProtocolError("team_bridge_history_digest_mismatch", 409, "history snapshot digest does not match the submitted bytes")
	}

	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var result *dto.TeamSessionBridgeHistoryReceipt
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var intent model.TeamSessionBridgeIntent
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", intentID, ownerKey).First(&intent).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamProtocolError("team_bridge_not_found", 404, "session bridge intent was not found")
			}
			return err
		}
		if intent.State != "prepared" && intent.State != "frozen" {
			return teamProtocolError("team_bridge_state_invalid", 409, "history import requires a prepared bridge")
		}
		if (request.TeamID != "" && request.TeamID != strconv.FormatInt(intent.TeamID, 10)) || (request.ProjectID != "" && request.ProjectID != intent.ProjectID) || request.SessionID != intent.SessionID || (request.ClientInstanceID != "" && request.ClientInstanceID != intent.ClientInstanceID) || (request.WorkspaceID != "" && request.WorkspaceID != intent.WorkspaceID) || (request.WorkspaceEpoch != "" && request.WorkspaceEpoch != intent.WorkspaceEpoch) || (request.SourceDigest != "" && request.SourceDigest != intent.SourceDigest) || request.HistoryDigest != intent.HistoryDigest || request.TargetBaselineDigest != intent.TargetBaselineDigest {
			return teamProtocolError("team_bridge_history_mismatch", 409, "history snapshot identity does not match the prepared bridge")
		}

		var existing model.TeamSessionBridgeHistory
		lookup := tx.Where("owner_key = ? AND intent_id = ?", ownerKey, intentID).First(&existing).Error
		if lookup == nil {
			if existing.ID != request.ImportID || existing.SourceThreadID != request.SourceThreadID || existing.TargetThreadID != request.TargetThreadID || existing.HistoryBytes != len(request.History) || string(existing.HistoryJSON) != string(request.History) || existing.HistoryDigest != request.HistoryDigest || (request.SourceDigest != "" && existing.SourceDigest != request.SourceDigest) || existing.TargetBaselineDigest != request.TargetBaselineDigest {
				return teamProtocolError("team_idempotency_conflict", 409, "history import identity was reused with different snapshot bytes")
			}
			result = bridgeHistoryReceipt(existing)
			return nil
		}
		if !errors.Is(lookup, gorm.ErrRecordNotFound) {
			return lookup
		}
		now := time.Now().Unix()
		row := model.TeamSessionBridgeHistory{ID: request.ImportID, OwnerKey: ownerKey, IntentID: intentID, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: intent.TeamID, ProjectID: intent.ProjectID, SessionID: intent.SessionID, SourceThreadID: request.SourceThreadID, TargetThreadID: request.TargetThreadID, ClientInstanceID: intent.ClientInstanceID, WorkspaceID: intent.WorkspaceID, WorkspaceEpoch: intent.WorkspaceEpoch, SourceDigest: intent.SourceDigest, HistoryDigest: intent.HistoryDigest, TargetBaselineDigest: intent.TargetBaselineDigest, HistoryBytes: len(request.History), HistoryJSON: model.TeamDocument(request.History), State: "cached", CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return teamProtocolError("team_bridge_import_race", 409, "history import raced with another snapshot")
			}
			return err
		}
		result = bridgeHistoryReceipt(row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func bridgeHistoryReceipt(row model.TeamSessionBridgeHistory) *dto.TeamSessionBridgeHistoryReceipt {
	return &dto.TeamSessionBridgeHistoryReceipt{ImportID: row.ID, IntentID: row.IntentID, TeamID: strconv.FormatInt(row.TeamID, 10), ProjectID: row.ProjectID, SessionID: row.SessionID, SourceThreadID: row.SourceThreadID, TargetThreadID: row.TargetThreadID, ClientInstanceID: row.ClientInstanceID, WorkspaceID: row.WorkspaceID, WorkspaceEpoch: row.WorkspaceEpoch, SourceDigest: row.SourceDigest, SourceHistoryDigest: row.HistoryDigest, HistoryDigest: row.HistoryDigest, TargetBaselineDigest: row.TargetBaselineDigest, HistoryBytes: row.HistoryBytes, State: row.State}
}

// ReadHistory returns only the immutable cached receipt for the authenticated
// owner and bridge intent. The snapshot bytes are intentionally not returned
// over the control path; the client already owns and verifies its source bytes.
func (s TeamSessionBridgeService) ReadHistory(ctx context.Context, owner TeamOwner, intentID string) (*dto.TeamSessionBridgeHistoryReceipt, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !validTeamIdentifier(intentID) {
		return nil, teamProtocolError("team_bridge_invalid", 400, "invalid session bridge intent")
	}
	var row model.TeamSessionBridgeHistory
	if err := s.DB.WithContext(ctx).Where("owner_key = ? AND intent_id = ?", teamScopeKey(owner.UserID, owner.AnswerUserID), intentID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_bridge_history_not_found", 404, "history import was not found")
		}
		return nil, err
	}
	return bridgeHistoryReceipt(row), nil
}
