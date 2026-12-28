package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TeamSessionBridgeService stores only the server acknowledgement ledger for
// a client-owned direct↔team transition. It never mutates SmartSession state.
type TeamSessionBridgeService struct{ DB *gorm.DB }

func (s TeamSessionBridgeService) Prepare(ctx context.Context, owner TeamOwner, request dto.TeamSessionBridgeRequest) (*dto.TeamSessionBridgeReceipt, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !validTeamIdentifier(request.IntentKey) || !validTeamIdentifier(request.ClientInstanceID) || !validTeamIdentifier(request.WorkspaceID) || !validTeamIdentifier(request.WorkspaceEpoch) || !validTeamIdentifier(request.ProjectID) || !validTeamIdentifier(request.SessionID) || request.FromMode == request.ToMode || request.FromMode != "direct" && request.FromMode != "team" || request.ToMode != "direct" && request.ToMode != "team" || !teamSHA256Digest(request.SourceDigest) || !teamSHA256Digest(request.HistoryDigest) || !teamSHA256Digest(request.TargetBaselineDigest) {
		return nil, teamProtocolError("team_bridge_invalid", 400, "invalid session bridge identity or digest")
	}
	teamID, err := strconv.ParseInt(request.TeamID, 10, 64)
	if err != nil || teamID < 1 || strconv.FormatInt(teamID, 10) != request.TeamID || !validTeamIdentifier(request.SourceReceiptID) {
		return nil, teamProtocolError("team_bridge_invalid", 400, "invalid session bridge identity")
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var row model.TeamSessionBridgeIntent
	lookup := s.DB.WithContext(ctx).Where("owner_key = ? AND intent_key = ?", ownerKey, request.IntentKey).First(&row).Error
	if lookup == nil {
		if !sameBridgeRequest(row, owner, teamID, request) {
			return nil, teamProtocolError("team_idempotency_conflict", 409, "session bridge identity was reused")
		}
		return bridgeReceipt(row), nil
	}
	if !errors.Is(lookup, gorm.ErrRecordNotFound) {
		return nil, lookup
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, request.SourceReceiptID)
	if err != nil {
		return nil, err
	}
	if receipt.ProjectID != request.ProjectID || receipt.SessionID != request.SessionID || receipt.TeamID != teamID || receipt.WorkspaceEpoch != request.WorkspaceEpoch || receipt.Digest != request.SourceDigest || TeamBytesDigest([]byte(receipt.HistoryJSON)) != request.HistoryDigest {
		return nil, teamProtocolError("team_bridge_receipt_mismatch", 409, "source context receipt does not match the bridge")
	}
	now := time.Now().Unix()
	row = model.TeamSessionBridgeIntent{ID: common.GetUUID(), OwnerKey: ownerKey, IntentKey: request.IntentKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ProjectID: request.ProjectID, SessionID: request.SessionID, ClientInstanceID: request.ClientInstanceID, WorkspaceID: request.WorkspaceID, WorkspaceEpoch: request.WorkspaceEpoch, FromMode: request.FromMode, ToMode: request.ToMode, SourceReceiptID: request.SourceReceiptID, SourceDigest: request.SourceDigest, HistoryDigest: request.HistoryDigest, TargetBaselineDigest: request.TargetBaselineDigest, State: "prepared", CreatedAt: now, UpdatedAt: now}
	if err = s.DB.WithContext(ctx).Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return s.Prepare(ctx, owner, request)
		}
		return nil, err
	}
	return bridgeReceipt(row), nil
}

func (s TeamSessionBridgeService) Read(ctx context.Context, owner TeamOwner, intentID string) (*dto.TeamSessionBridgeReceipt, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !validTeamIdentifier(intentID) {
		return nil, teamProtocolError("team_bridge_invalid", 400, "invalid session bridge intent")
	}
	var row model.TeamSessionBridgeIntent
	err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", intentID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamProtocolError("team_bridge_not_found", 404, "session bridge intent was not found")
	}
	if err != nil {
		return nil, err
	}
	return bridgeReceipt(row), nil
}

func (s TeamSessionBridgeService) Acknowledge(ctx context.Context, owner TeamOwner, intentID string, applied bool, observedDigest string) (*dto.TeamSessionBridgeReceipt, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !validTeamIdentifier(intentID) {
		return nil, teamProtocolError("team_bridge_invalid", 400, "invalid session bridge intent")
	}
	if !teamSHA256Digest(observedDigest) && observedDigest != "" {
		return nil, teamProtocolError("team_bridge_invalid", 400, "invalid observed bridge digest")
	}
	if applied && observedDigest == "" {
		return nil, teamProtocolError("team_bridge_invalid", 400, "applied bridge acknowledgement requires an observed digest")
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var result *dto.TeamSessionBridgeReceipt
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.TeamSessionBridgeIntent
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", intentID, ownerKey).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return teamProtocolError("team_bridge_not_found", 404, "session bridge intent was not found")
		}
		if err != nil {
			return err
		}
		next := "unknown"
		if applied {
			next = "committed"
		}
		// A terminal receipt can be replayed only with the same result. This
		// makes ACK idempotent while preventing a stale worker from rewriting it.
		if row.State == "committed" || row.State == "conflict" {
			if row.State != next || observedDigest != "" && row.ObservedDigest != observedDigest {
				return teamProtocolError("team_bridge_terminal", 409, "terminal session bridge cannot be rewritten")
			}
			result = bridgeReceipt(row)
			return nil
		}
		// An unknown result may be retried, but a different observed snapshot is
		// evidence of a competing local outcome and must not overwrite the first.
		if row.State == "unknown" && row.ObservedDigest != "" && observedDigest != "" && row.ObservedDigest != observedDigest {
			return teamProtocolError("team_bridge_ack_conflict", 409, "session bridge acknowledgement digest conflicts with the recorded outcome")
		}
		if row.State == "unknown" && next == "unknown" && observedDigest == "" {
			result = bridgeReceipt(row)
			return nil
		}
		updates := map[string]any{"state": next, "updated_at": time.Now().Unix()}
		if observedDigest != "" {
			updates["observed_digest"] = observedDigest
		}
		query := tx.Model(&model.TeamSessionBridgeIntent{}).Where("id = ? AND owner_key = ? AND state = ?", intentID, ownerKey, row.State)
		if row.ObservedDigest != "" {
			query = query.Where("observed_digest = ?", row.ObservedDigest)
		} else {
			query = query.Where("observed_digest = '' OR observed_digest IS NULL")
		}
		if changed := query.Updates(updates); changed.Error != nil {
			return changed.Error
		} else if changed.RowsAffected != 1 {
			return teamProtocolError("team_bridge_ack_conflict", 409, "session bridge acknowledgement raced with another outcome")
		}
		row.State = next
		if observedDigest != "" {
			row.ObservedDigest = observedDigest
		}
		result = bridgeReceipt(row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func sameBridgeRequest(row model.TeamSessionBridgeIntent, owner TeamOwner, teamID int64, request dto.TeamSessionBridgeRequest) bool {
	return row.UserID == owner.UserID && row.AnswerUserID == owner.AnswerUserID && row.TeamID == teamID && row.ProjectID == request.ProjectID && row.SessionID == request.SessionID && row.ClientInstanceID == request.ClientInstanceID && row.WorkspaceID == request.WorkspaceID && row.WorkspaceEpoch == request.WorkspaceEpoch && row.FromMode == request.FromMode && row.ToMode == request.ToMode && row.SourceReceiptID == request.SourceReceiptID && row.SourceDigest == request.SourceDigest && row.HistoryDigest == request.HistoryDigest && row.TargetBaselineDigest == request.TargetBaselineDigest
}

func bridgeReceipt(row model.TeamSessionBridgeIntent) *dto.TeamSessionBridgeReceipt {
	return &dto.TeamSessionBridgeReceipt{IntentID: row.ID, IntentKey: row.IntentKey, TeamID: strconv.FormatInt(row.TeamID, 10), ProjectID: row.ProjectID, SessionID: row.SessionID, ClientInstanceID: row.ClientInstanceID, WorkspaceID: row.WorkspaceID, WorkspaceEpoch: row.WorkspaceEpoch, FromMode: row.FromMode, ToMode: row.ToMode, SourceReceiptID: row.SourceReceiptID, SourceDigest: row.SourceDigest, HistoryDigest: row.HistoryDigest, TargetBaselineDigest: row.TargetBaselineDigest, State: row.State, ObservedDigest: strings.TrimSpace(row.ObservedDigest)}
}
