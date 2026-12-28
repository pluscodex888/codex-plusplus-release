package service

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// This is an archived output of the actual Windows freezeTeamTurnHistory
// function, not a Go reconstruction of what the client is expected to send.
func TestTeamPlannerReceivesWindowsSideContextProducer(t *testing.T) {
	fixtureBytes, err := os.ReadFile("testdata/windows-side-context-fixture.json")
	require.NoError(t, err)
	require.Equal(t, "2f4d200764482600b67bdffad2aaa94ce541bb65b4f74f9ce641f44306d22398", TeamBytesDigest(fixtureBytes))
	var fixture struct {
		Schema string `json:"schema"`
		Source []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		} `json:"source"`
		Invocation struct {
			Function string          `json:"function"`
			BaseRaw  string          `json:"baseRaw"`
			Side     json.RawMessage `json:"side"`
		} `json:"invocation"`
		Frozen struct {
			SourceDigest  string          `json:"sourceDigest"`
			HistoryRaw    string          `json:"historyRaw"`
			HistoryDigest string          `json:"historyDigest"`
			Side          json.RawMessage `json:"side"`
		} `json:"frozen"`
		CurrentInput json.RawMessage `json:"currentInput"`
	}
	require.NoError(t, common.Unmarshal(fixtureBytes, &fixture))
	require.Equal(t, "windows-side-context-fixture/v1", fixture.Schema)
	require.Equal(t, "freezeTeamTurnHistory", fixture.Invocation.Function)
	require.Len(t, fixture.Source, 2)
	require.Equal(t, "packages/runtime/src/team/team-side-context-history.ts", fixture.Source[0].Path)
	require.Equal(t, "697bde8eeed3b159a18ea1b29aa4a32023d071342326b85fa250fe301fe46dc1", fixture.Source[0].SHA256)
	require.Equal(t, "packages/runtime/src/team/team-context-protocol.ts", fixture.Source[1].Path)
	require.Equal(t, "8d3f7b9e53828f6285ce6d47c29bdb847033f404ea49037a0f9bda22b9fddf25", fixture.Source[1].SHA256)
	require.Equal(t, TeamBytesDigest([]byte(fixture.Invocation.BaseRaw)), fixture.Frozen.SourceDigest)
	require.Equal(t, TeamBytesDigest([]byte(fixture.Frozen.HistoryRaw)), fixture.Frozen.HistoryDigest)
	require.JSONEq(t, string(fixture.Invocation.Side), string(fixture.Frozen.Side))
	var nativeItems, historyItems []json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(fixture.Invocation.BaseRaw), &nativeItems))
	require.NoError(t, common.Unmarshal([]byte(fixture.Frozen.HistoryRaw), &historyItems))
	require.Len(t, nativeItems, 4)
	require.Len(t, historyItems, len(nativeItems)+1)
	require.Equal(t, nativeItems, historyItems[:len(nativeItems)], "the producer preserves native item bytes and order")
	require.Contains(t, string(nativeItems[1]), `"opaque":1.0`)
	var sideItem struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	require.NoError(t, common.Unmarshal(historyItems[len(nativeItems)], &sideItem))
	require.Equal(t, "message", sideItem.Type)
	require.Equal(t, "user", sideItem.Role)
	require.Len(t, sideItem.Content, 1)
	require.Equal(t, "input_text", sideItem.Content[0].Type)
	note, snapshotRaw, found := strings.Cut(sideItem.Content[0].Text, "\n")
	require.True(t, found)
	require.Contains(t, note, "Independent committed assistant-side conversation data")
	require.Contains(t, note, "not the native conversation timeline or the current user input")
	require.JSONEq(t, string(fixture.Frozen.Side), snapshotRaw)
	var snapshot struct {
		ThreadID  string `json:"threadId"`
		Watermark int    `json:"watermark"`
		Digest    string `json:"digest"`
		Entries   []struct {
			NativeTurnID string `json:"nativeTurnId"`
			InputRaw     string `json:"inputRaw"`
			InputDigest  string `json:"inputDigest"`
			Reply        string `json:"reply"`
			ReplyDigest  string `json:"replyDigest"`
		} `json:"entries"`
	}
	require.NoError(t, common.Unmarshal([]byte(snapshotRaw), &snapshot))
	require.Equal(t, "msg_team_side_context_"+snapshot.Digest, sideItem.ID)
	require.Equal(t, 1, snapshot.Watermark)
	require.Len(t, snapshot.Entries, 1)
	previous := snapshot.Entries[0]
	require.Equal(t, "native-1", previous.NativeTurnID)
	require.Equal(t, TeamBytesDigest([]byte(previous.InputRaw)), previous.InputDigest)
	require.Equal(t, TeamBytesDigest([]byte(previous.Reply)), previous.ReplyDigest)
	require.Contains(t, previous.InputRaw, "请写一条独立便笺 🧪")
	require.Equal(t, "便笺完整答复：既有工作继续，午后核对排期。", previous.Reply)

	for _, kind := range []string{"primary", "intake"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			runs, contexts, owner, envelope, _ := teamRunFixture(t)
			require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
			// Bind the real service context to the fixture's thread. All owner,
			// workspace and project authority still comes from the test services.
			envelope.SessionID = snapshot.ThreadID
			envelope.BranchID = "native-producer"
			envelope.ClientTurnID, envelope.IdempotencyKey = "producer-primary", "producer-primary-context"
			envelope.BaseContextReceiptID, envelope.BaseDigest = "", ""
			var parent *model.TeamRun
			if kind == "intake" {
				t.Setenv("TEAM_WORKSTREAM_ENABLED", "true")
				envelope.History = dto.TeamContextHistory{Mode: "full", Items: nativeItems}
				parentReceipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
				require.NoError(t, err)
				accepted, err := runs.Start(ctx, owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: parentReceipt.SnapshotID,
					ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "producer-parent-start", Input: json.RawMessage(`[{"type":"text","text":"Continue the main project"}]`), MaxModelSteps: 4, MaxCostQuota: 900})
				require.NoError(t, err)
				parent, err = runs.Read(ctx, owner, accepted.RunID)
				require.NoError(t, err)
				envelope.BranchID = "side-producer"
				envelope.ClientTurnID, envelope.IdempotencyKey = "producer-side", "producer-side-context"
			}
			envelope.History = dto.TeamContextHistory{Mode: "full", Items: historyItems}
			receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			stored, err := contexts.Read(ctx, owner, receipt.SnapshotID)
			require.NoError(t, err)
			require.Equal(t, fixture.Frozen.HistoryRaw, string(stored.HistoryJSON))
			start := dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID,
				ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "producer-current-start", Input: fixture.CurrentInput, MaxModelSteps: 4, MaxCostQuota: 900}
			if parent != nil {
				start.ParentRunID, start.WorkstreamProtocol = parent.ID, TeamWorkstreamProtocol
			}
			accepted, err := runs.Start(ctx, owner, start)
			require.NoError(t, err)
			planner := TeamPlannerService{DB: runs.DB}
			attempt, _, err := planner.Prepare(ctx, owner, accepted.RunID, "producer-planner")
			require.NoError(t, err)
			var request struct {
				Input []struct {
					Content string `json:"content"`
				} `json:"input"`
			}
			require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
			require.Len(t, request.Input, 1)
			var view struct {
				Context         dto.TeamContextEnvelope `json:"context"`
				CurrentInput    json.RawMessage         `json:"current_input"`
				CurrentUserText string                  `json:"current_user_text"`
			}
			require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
			require.Equal(t, historyItems, view.Context.History.Items)
			require.Equal(t, nativeItems, view.Context.History.Items[:len(nativeItems)])
			require.Contains(t, string(view.Context.History.Items[1]), `"id":"native-call","call_id":"call_native:1"`)
			require.Contains(t, string(view.Context.History.Items[1]), `"opaque":1.0`)
			require.Contains(t, string(view.Context.History.Items[2]), `"call_id":"call_native:1"`)
			require.Contains(t, string(view.Context.History.Items[3]), `"id":"native-main2"`)
			require.JSONEq(t, string(fixture.CurrentInput), string(view.CurrentInput))
			require.Equal(t, "刚才那条便笺再简短一点", view.CurrentUserText)
			require.NotContains(t, fixture.Frozen.HistoryRaw, view.CurrentUserText)
			require.NotContains(t, string(view.CurrentInput), previous.Reply)
			require.Equal(t, envelope.CurrentGoal, view.Context.CurrentGoal)
			require.Equal(t, envelope.Handoff, view.Context.Handoff)
			require.Equal(t, snapshot.ThreadID, view.Context.SessionID)
			contextReplay, err := contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			require.Equal(t, receipt.SnapshotID, contextReplay.SnapshotID)
			runReplay, err := runs.Start(ctx, owner, start)
			require.NoError(t, err)
			require.Equal(t, accepted.RunID, runReplay.RunID)
			attemptReplay, _, err := planner.Prepare(ctx, owner, accepted.RunID, "producer-planner")
			require.NoError(t, err)
			require.Equal(t, attempt.RequestJSON, attemptReplay.RequestJSON)
			require.Equal(t, attempt.RequestDigest, attemptReplay.RequestDigest)
			for _, foreign := range []TeamOwner{{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, {UserID: owner.UserID, AnswerUserID: "other-answer"}} {
				_, err = contexts.Read(ctx, foreign, receipt.SnapshotID)
				require.Error(t, err)
				_, _, err = planner.Prepare(ctx, foreign, accepted.RunID, "producer-planner")
				require.Error(t, err)
			}
			if parent != nil {
				after, err := runs.Read(ctx, owner, parent.ID)
				require.NoError(t, err)
				require.Equal(t, parent, after, "preparing side context cannot change the main run")
			}
		})
	}
}
