package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// The client owns the committed side transcript. It arrives through the same
// validated context receipt as native history, not an inferred sibling run or
// the current input. Exercise the actual stored outbound planner request.
func TestTeamPlannerReceivesCommittedSideTranscriptAcrossNextTurns(t *testing.T) {
	for _, kind := range []string{"primary", "intake"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			var runs TeamRunService
			var contexts TeamContextService
			var owner TeamOwner
			var envelope dto.TeamContextEnvelope
			var parentID string
			if kind == "intake" {
				f := newTeamWorkstreamFixture(t)
				runs, contexts, owner, envelope = f.runs, f.contexts, f.owner, f.envelope(t, "side-followup")
				parentID = f.parent.ID
				t.Cleanup(func() { f.assertPrimaryUnchanged(t) })
			} else {
				var base *dto.TeamContextReceipt
				runs, contexts, owner, envelope, base = teamRunFixture(t)
				envelope.BaseContextReceiptID, envelope.BaseDigest = base.ContextReceiptID, base.Digest
				envelope.ClientTurnID, envelope.IdempotencyKey = "next-primary", "next-primary-context"
				require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
			}
			baseItems := append([]json.RawMessage(nil), envelope.History.Items...)
			// Do not remove, reorder or reassign original native tool identities.
			baseItems = append(baseItems,
				json.RawMessage(`{"type":"function_call","id":"fc_original","call_id":"call_original","name":"exec","arguments":"{}","status":"completed"}`),
				json.RawMessage(`{"type":"function_call_output","id":"out_original","call_id":"call_original","output":"source result"}`),
				json.RawMessage(`{"type":"message","id":"side_user_one","role":"user","content":[{"type":"input_text","text":"顺便写一段发布说明"}]}`),
				json.RawMessage(`{"type":"message","id":"side_assistant_one","role":"assistant","status":"completed","content":[{"type":"output_text","text":"发布说明：修复了移动端会话显示。"}]}`),
			)
			envelope.History = dto.TeamContextHistory{Mode: "full", Items: baseItems}
			receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			input := json.RawMessage(`[{"type":"text","text":"刚才那个再改一下，补充 Linux"}]`)
			start := dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "start-followup", Input: input, MaxModelSteps: 4, MaxCostQuota: 900}
			if parentID != "" {
				start.WorkstreamProtocol, start.ParentRunID = TeamWorkstreamProtocol, parentID
			}
			run, err := runs.Start(ctx, owner, start)
			require.NoError(t, err)
			planner := TeamPlannerService{DB: runs.DB}
			attempt, _, err := planner.Prepare(ctx, owner, run.RunID, "followup-planner")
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
			require.Equal(t, baseItems, view.Context.History.Items)
			require.JSONEq(t, string(input), string(view.CurrentInput))
			require.Equal(t, "刚才那个再改一下，补充 Linux", view.CurrentUserText)
			require.Equal(t, envelope.CurrentGoal, view.Context.CurrentGoal)
			require.Equal(t, envelope.Handoff, view.Context.Handoff)
			again, _, err := planner.Prepare(ctx, owner, run.RunID, "followup-planner")
			require.NoError(t, err)
			require.Equal(t, attempt.RequestJSON, again.RequestJSON, "a retry must reuse its frozen planner request")
			require.Equal(t, attempt.RequestDigest, again.RequestDigest)
			for _, foreign := range []TeamOwner{{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, {UserID: owner.UserID, AnswerUserID: "other-answer"}} {
				_, _, err = planner.Prepare(ctx, foreign, run.RunID, "followup-planner")
				require.Error(t, err)
			}
		})
	}
}
