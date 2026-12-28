package service

import (
	"context"
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamToolResultReceiptDurableIdentityAndReplay(t *testing.T) {
	for _, state := range []string{"completed", "failed", "canceled", "unknown"} {
		t.Run(state, func(t *testing.T) {
			s, _, owner, _, receipt := teamRunFixture(t)
			run, _ := startTeamRun(t, s, owner, receipt)
			op := model.TeamToolOperation{ID: common.GetUUID(), RunID: run.RunID, TaskID: common.GetUUID(), GrantID: common.GetUUID(), OperationKey: "legacy-key", ToolName: "read_file", State: "admitted"}
			require.NoError(t, s.DB.Create(&op).Error)
			body := []byte(`{"success":true,"content":"actual original tool bytes","artifacts":[]}`)
			ctx := context.Background()
			require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", body, state))
			got, err := s.ToolResultReceipt(ctx, owner, run.RunID, op.ID, "client1", body, state)
			require.NoError(t, err)
			digest, err := TeamJSONDigest(body)
			require.NoError(t, err)
			require.Equal(t, &TeamToolResultReceipt{Schema: "team-tool-result-receipt/v1", OperationID: op.ID, OperationKey: op.OperationKey, RunID: op.RunID, TaskID: op.TaskID, GrantID: op.GrantID, ClientInstanceID: "client1", ToolName: "read_file", State: state, ResultDigest: digest}, got)
			// Canonically equivalent request bytes acknowledge the same stored fact.
			replayed, err := s.ToolResultReceipt(ctx, owner, run.RunID, op.ID, "client1", []byte(`{ "artifacts": [], "content":"actual original tool bytes", "success":true }`), state)
			require.NoError(t, err)
			require.Equal(t, got, replayed)
			var stored model.TeamToolOperation
			require.NoError(t, s.DB.First(&stored, "id = ?", op.ID).Error)
			require.Equal(t, string(body), string(stored.ResultJSON))
		})
	}
}

func TestTeamToolResultReceiptRejectsCrossScopeAndChangedFacts(t *testing.T) {
	s, _, owner, _, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, receipt)
	op := model.TeamToolOperation{ID: common.GetUUID(), RunID: run.RunID, TaskID: common.GetUUID(), GrantID: common.GetUUID(), OperationKey: "ordinary", ToolName: "exec", State: "admitted"}
	require.NoError(t, s.DB.Create(&op).Error)
	body := []byte(`{"success":true,"stdout":"original"}`)
	ctx := context.Background()
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", body, "completed"))
	foreign := owner
	foreign.AnswerUserID = "foreign"
	for name, check := range map[string]func() (*TeamToolResultReceipt, error){
		"owner": func() (*TeamToolResultReceipt, error) {
			return s.ToolResultReceipt(ctx, foreign, run.RunID, op.ID, "client1", body, "completed")
		},
		"client": func() (*TeamToolResultReceipt, error) {
			return s.ToolResultReceipt(ctx, owner, run.RunID, op.ID, "other", body, "completed")
		},
		"run": func() (*TeamToolResultReceipt, error) {
			return s.ToolResultReceipt(ctx, owner, common.GetUUID(), op.ID, "client1", body, "completed")
		},
		"operation": func() (*TeamToolResultReceipt, error) {
			return s.ToolResultReceipt(ctx, owner, run.RunID, common.GetUUID(), "client1", body, "completed")
		},
		"body": func() (*TeamToolResultReceipt, error) {
			return s.ToolResultReceipt(ctx, owner, run.RunID, op.ID, "client1", []byte(`{"success":true,"stdout":"decorated"}`), "completed")
		},
		"state": func() (*TeamToolResultReceipt, error) {
			return s.ToolResultReceipt(ctx, owner, run.RunID, op.ID, "client1", body, "unknown")
		},
	} {
		t.Run(name, func(t *testing.T) { got, err := check(); require.Error(t, err); require.Nil(t, got) })
	}
	for _, field := range []string{"result_json", "result_digest", "verification_binding_digest"} {
		t.Run("stored_"+field, func(t *testing.T) {
			var before model.TeamToolOperation
			require.NoError(t, s.DB.First(&before, "id = ?", op.ID).Error)
			require.NoError(t, s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", op.ID).Update(field, "tampered").Error)
			got, err := s.ToolResultReceipt(ctx, owner, run.RunID, op.ID, "client1", body, "completed")
			require.Error(t, err)
			require.Nil(t, got)
			require.NoError(t, s.DB.Save(&before).Error)
		})
	}
	storageErr := errors.New("fixture storage unavailable")
	require.NoError(t, s.DB.Callback().Query().Before("gorm:query").Register("tool_receipt_storage_failure", func(tx *gorm.DB) { tx.AddError(storageErr) }))
	t.Cleanup(func() { s.DB.Callback().Query().Remove("tool_receipt_storage_failure") })
	got, err := s.ToolResultReceipt(ctx, owner, run.RunID, op.ID, "client1", body, "completed")
	require.ErrorIs(t, err, storageErr)
	require.Nil(t, got)
}
