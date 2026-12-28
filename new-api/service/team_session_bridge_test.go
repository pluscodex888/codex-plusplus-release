package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamSessionBridgePrepareAckAndIsolation(t *testing.T) {
	contexts, owner, envelope := teamContextFixture(t)
	require.NoError(t, contexts.DB.AutoMigrate(&model.TeamSessionBridgeIntent{}))
	receipt, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	var stored model.TeamContextReceipt
	require.NoError(t, contexts.DB.Where("id = ?", receipt.ContextReceiptID).First(&stored).Error)
	bridge := TeamSessionBridgeService{DB: contexts.DB}
	request := dto.TeamSessionBridgeRequest{IntentKey: "bridge-1", ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: envelope.WorkspaceID, WorkspaceEpoch: envelope.WorkspaceEpoch, ProjectID: receipt.ProjectID, TeamID: envelope.TeamID, SessionID: envelope.SessionID, FromMode: "direct", ToMode: "team", SourceReceiptID: receipt.ContextReceiptID, SourceDigest: receipt.Digest, HistoryDigest: TeamBytesDigest([]byte(stored.HistoryJSON)), TargetBaselineDigest: TeamBytesDigest([]byte("direct-baseline"))}
	first, err := bridge.Prepare(context.Background(), owner, request)
	require.NoError(t, err)
	require.Equal(t, "prepared", first.State)
	require.Equal(t, request.TeamID, first.TeamID)
	require.Equal(t, request.ClientInstanceID, first.ClientInstanceID)
	require.Equal(t, request.WorkspaceID, first.WorkspaceID)
	require.Equal(t, request.WorkspaceEpoch, first.WorkspaceEpoch)
	require.Equal(t, request.TargetBaselineDigest, first.TargetBaselineDigest)
	replay, err := bridge.Prepare(context.Background(), owner, request)
	require.NoError(t, err)
	require.Equal(t, first.IntentID, replay.IntentID)
	_, err = bridge.Prepare(context.Background(), owner, func() dto.TeamSessionBridgeRequest {
		copy := request
		copy.IntentKey = "bridge-source-mismatch"
		copy.SourceDigest = TeamBytesDigest([]byte("wrong-source"))
		return copy
	}())
	requireTeamContextError(t, err, "team_bridge_receipt_mismatch")
	_, err = bridge.Prepare(context.Background(), owner, func() dto.TeamSessionBridgeRequest {
		copy := request
		copy.IntentKey = "bridge-history-mismatch"
		copy.HistoryDigest = TeamBytesDigest([]byte("wrong-history"))
		return copy
	}())
	requireTeamContextError(t, err, "team_bridge_receipt_mismatch")
	_, err = bridge.Prepare(context.Background(), owner, func() dto.TeamSessionBridgeRequest {
		copy := request
		copy.TargetBaselineDigest = TeamBytesDigest([]byte("different-baseline"))
		return copy
	}())
	requireTeamContextError(t, err, "team_idempotency_conflict")
	_, err = bridge.Prepare(context.Background(), owner, func() dto.TeamSessionBridgeRequest { copy := request; copy.SessionID = "other-session"; return copy }())
	requireTeamContextError(t, err, "team_idempotency_conflict")
	observed := TeamBytesDigest([]byte("not-applied"))
	unknown, err := bridge.Acknowledge(context.Background(), owner, first.IntentID, false, observed)
	require.NoError(t, err)
	require.Equal(t, "unknown", unknown.State)
	_, err = bridge.Acknowledge(context.Background(), owner, first.IntentID, true, TeamBytesDigest([]byte("different-outcome")))
	requireTeamContextError(t, err, "team_bridge_ack_conflict")
	committed, err := bridge.Acknowledge(context.Background(), owner, first.IntentID, true, observed)
	require.NoError(t, err)
	require.Equal(t, "committed", committed.State)
	_, err = bridge.Acknowledge(context.Background(), owner, first.IntentID, true, "")
	requireTeamContextError(t, err, "team_bridge_invalid")
	_, err = bridge.Acknowledge(context.Background(), owner, "not a valid id", false, "")
	requireTeamContextError(t, err, "team_bridge_invalid")
	_, err = bridge.Acknowledge(context.Background(), TeamOwner{UserID: owner.UserID, AnswerUserID: "other-owner"}, first.IntentID, true, observed)
	requireTeamContextError(t, err, "team_bridge_not_found")
	_, err = bridge.Acknowledge(context.Background(), TeamOwner{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, first.IntentID, true, observed)
	requireTeamContextError(t, err, "team_bridge_not_found")
	read, err := bridge.Read(context.Background(), owner, first.IntentID)
	require.NoError(t, err)
	require.Equal(t, "committed", read.State)
}
