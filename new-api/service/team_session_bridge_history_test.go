package service

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamSessionBridgeHistoryImportIsCompleteIdempotentAndIsolated(t *testing.T) {
	s, owner, envelope := teamContextFixture(t)
	envelope.History.Items = []json.RawMessage{
		json.RawMessage(`{"type":"function_call","id":"fc_1","call_id":"call_1","name":"exec","arguments":"{\"cmd\":\"echo ok\"}","status":"completed"}`),
		json.RawMessage(`{"type":"function_call_output","id":"out_1","call_id":"call_1","output":"ok","status":"completed"}`),
	}
	require.NoError(t, s.DB.AutoMigrate(&model.TeamSessionBridgeIntent{}, &model.TeamSessionBridgeHistory{}))
	receipt, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	var stored model.TeamContextReceipt
	require.NoError(t, s.DB.Where("id = ?", receipt.ContextReceiptID).First(&stored).Error)
	bridge := TeamSessionBridgeService{DB: s.DB}
	prepared, err := bridge.Prepare(context.Background(), owner, dto.TeamSessionBridgeRequest{IntentKey: "bridge-history-1", ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: envelope.WorkspaceID, WorkspaceEpoch: envelope.WorkspaceEpoch, ProjectID: receipt.ProjectID, TeamID: envelope.TeamID, SessionID: envelope.SessionID, FromMode: "direct", ToMode: "team", SourceReceiptID: receipt.ContextReceiptID, SourceDigest: receipt.Digest, HistoryDigest: TeamBytesDigest([]byte(stored.HistoryJSON)), TargetBaselineDigest: TeamBytesDigest([]byte("target"))})
	require.NoError(t, err)
	request := dto.TeamSessionBridgeHistoryImportRequest{ImportID: "history-import-1", TeamID: envelope.TeamID, ProjectID: receipt.ProjectID, SessionID: envelope.SessionID, SourceThreadID: "thread-source-1", TargetThreadID: "thread-target-1", ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: envelope.WorkspaceID, WorkspaceEpoch: envelope.WorkspaceEpoch, SourceDigest: prepared.SourceDigest, SourceHistoryDigest: prepared.HistoryDigest, HistoryDigest: prepared.HistoryDigest, TargetBaselineDigest: prepared.TargetBaselineDigest, History: json.RawMessage(stored.HistoryJSON)}
	imported, err := bridge.ImportHistory(context.Background(), owner, prepared.IntentID, request)
	require.NoError(t, err)
	require.Equal(t, "cached", imported.State)
	require.Equal(t, request.ImportID, imported.ImportID)
	require.Equal(t, len(request.History), imported.HistoryBytes)
	require.Equal(t, prepared.IntentID, imported.IntentID)
	replay, err := bridge.ImportHistory(context.Background(), owner, prepared.IntentID, request)
	require.NoError(t, err)
	require.Equal(t, imported, replay)
	read, err := bridge.ReadHistory(context.Background(), owner, prepared.IntentID)
	require.NoError(t, err)
	require.Equal(t, imported, read)
	_, err = bridge.ReadHistory(context.Background(), TeamOwner{UserID: owner.UserID, AnswerUserID: "other-owner"}, prepared.IntentID)
	requireTeamContextError(t, err, "team_bridge_history_not_found")

	badOrder := request
	badOrder.History = json.RawMessage(`[{"type":"function_call_output","call_id":"call_1","output":"early"}]`)
	_, err = bridge.ImportHistory(context.Background(), owner, prepared.IntentID, badOrder)
	requireTeamContextError(t, err, "team_history_invalid")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamSessionBridgeHistory{}).Where("intent_id = ?", prepared.IntentID).Count(&count).Error)
	require.EqualValues(t, 1, count)

	_, err = bridge.ImportHistory(context.Background(), TeamOwner{UserID: owner.UserID, AnswerUserID: "other-owner"}, prepared.IntentID, request)
	requireTeamContextError(t, err, "team_bridge_not_found")
	_, err = bridge.ImportHistory(context.Background(), TeamOwner{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, prepared.IntentID, request)
	requireTeamContextError(t, err, "team_bridge_not_found")

	tooLarge := request
	tooLarge.History = append([]byte{'['}, append(bytes.Repeat([]byte{'"'}, dto.TeamHistoryByteBudget), ']')...)
	_, err = bridge.ImportHistory(context.Background(), owner, prepared.IntentID, tooLarge)
	requireTeamContextError(t, err, "team_history_too_large")
	_, err = bridge.Acknowledge(context.Background(), owner, prepared.IntentID, false, TeamBytesDigest([]byte("after-import")))
	require.NoError(t, err)
	_, err = bridge.ImportHistory(context.Background(), owner, prepared.IntentID, request)
	requireTeamContextError(t, err, "team_bridge_state_invalid")
}

func TestTeamSessionBridgeHistoryImportAcceptsCoordinatorToolVariants(t *testing.T) {
	require.NoError(t, validateTeamCommittedHistory([]json.RawMessage{
		json.RawMessage(`{"role":"assistant","tool_calls":[{"id":"chat-call-1","type":"function","function":{"name":"exec","arguments":"{\"cmd\":\"echo ok\"}"}}]}`),
		json.RawMessage(`{"role":"tool","tool_call_id":"chat-call-1","content":"ok"}`),
	}))
	requireTeamContextError(t, validateTeamCommittedHistory([]json.RawMessage{
		json.RawMessage(`{"role":"assistant","tool_calls":[{"id":"chat-call-2","type":"function","function":{"name":"exec","arguments":"{}"}}]}`),
		json.RawMessage(`{"role":"tool","tool_call_id":"wrong-id","content":"bad"}`),
	}), "team_history_invalid")
	require.NoError(t, validateTeamCommittedHistory([]json.RawMessage{
		json.RawMessage(`{"type":"tool_use","id":"use-1","name":"exec"}`),
		json.RawMessage(`{"type":"tool_result","tool_use_id":"use-1","content":"ok"}`),
		json.RawMessage(`{"type":"tool_call","tool_call_id":"call-2","name":"inspect"}`),
		json.RawMessage(`{"type":"tool_call_result","tool_call_id":"call-2","output":"ok"}`),
	}))
	requireTeamContextError(t, validateTeamCommittedHistory([]json.RawMessage{
		json.RawMessage(`{"type":"tool_use","id":"use-2","name":"exec"}`),
		json.RawMessage(`{"type":"function_call_output","call_id":"use-2","output":"wrong family"}`),
	}), "team_history_invalid")
	requireTeamContextError(t, validateTeamCommittedHistory([]json.RawMessage{
		json.RawMessage(`{"type":"tool_use","id":"bad id","name":"exec"}`),
		json.RawMessage(`{"type":"tool_result","tool_use_id":"bad id","content":"wrong id"}`),
	}), "team_history_invalid")
}

func TestTeamSessionBridgeHistoryAllowsMoreThan256ItemsWithinByteBudget(t *testing.T) {
	s, owner, envelope := teamContextFixture(t)
	envelope.History.Items = make([]json.RawMessage, 257)
	for i := range envelope.History.Items {
		envelope.History.Items[i] = json.RawMessage(`{"type":"message","role":"user","content":"x"}`)
	}
	require.NoError(t, s.DB.AutoMigrate(&model.TeamSessionBridgeIntent{}, &model.TeamSessionBridgeHistory{}))
	receipt, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	var stored model.TeamContextReceipt
	require.NoError(t, s.DB.Where("id = ?", receipt.ContextReceiptID).First(&stored).Error)
	bridge := TeamSessionBridgeService{DB: s.DB}
	prepared, err := bridge.Prepare(context.Background(), owner, dto.TeamSessionBridgeRequest{IntentKey: "bridge-history-many", ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: envelope.WorkspaceID, WorkspaceEpoch: envelope.WorkspaceEpoch, ProjectID: receipt.ProjectID, TeamID: envelope.TeamID, SessionID: envelope.SessionID, FromMode: "direct", ToMode: "team", SourceReceiptID: receipt.ContextReceiptID, SourceDigest: receipt.Digest, HistoryDigest: TeamBytesDigest([]byte(stored.HistoryJSON)), TargetBaselineDigest: TeamBytesDigest([]byte("target-many"))})
	require.NoError(t, err)
	request := dto.TeamSessionBridgeHistoryImportRequest{ImportID: "history-import-many", TeamID: envelope.TeamID, ProjectID: receipt.ProjectID, SessionID: envelope.SessionID, SourceThreadID: "thread-source-many", TargetThreadID: "thread-target-many", ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: envelope.WorkspaceID, WorkspaceEpoch: envelope.WorkspaceEpoch, SourceDigest: prepared.SourceDigest, SourceHistoryDigest: prepared.HistoryDigest, HistoryDigest: prepared.HistoryDigest, TargetBaselineDigest: prepared.TargetBaselineDigest, History: json.RawMessage(stored.HistoryJSON)}
	imported, err := bridge.ImportHistory(context.Background(), owner, prepared.IntentID, request)
	require.NoError(t, err)
	require.Equal(t, "cached", imported.State)
	require.Less(t, imported.HistoryBytes, dto.TeamHistoryByteBudget)
}
