package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// TeamToolResultReceipt identifies the acknowledged original tool result. It
// contains no execution authority, grant secret, arguments or result body.
type TeamToolResultReceipt struct {
	Schema           string `json:"schema"`
	OperationID      string `json:"operation_id"`
	OperationKey     string `json:"operation_key"`
	RunID            string `json:"run_id"`
	TaskID           string `json:"task_id"`
	GrantID          string `json:"grant_id"`
	ClientInstanceID string `json:"client_instance_id"`
	ToolName         string `json:"tool_name"`
	State            string `json:"state"`
	ResultDigest     string `json:"result_digest"`
}

// ToolResultReceipt reads durable ordinary-operation facts after RecordToolResult.
// Binding the submitted state and digest prevents a concurrent reconciliation
// from returning another result as the acknowledgement of this request. Expired
// grants remain reportable; this read grants no permission to execute again.
func (s TeamRunService) ToolResultReceipt(ctx context.Context, owner TeamOwner, runID, operationID, clientID string, result []byte, state string) (*TeamToolResultReceipt, error) {
	var run model.TeamRun
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND client_instance_id = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID), clientID).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_grant_denied", 409, "operation does not belong to this client")
		}
		return nil, err
	}
	var operation model.TeamToolOperation
	if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", operationID, run.ID).First(&operation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_operation_invalid", 409, "operation is not bound to this run")
		}
		return nil, err
	}
	if operation.ToolName == teamTaskFileTool || operation.ToolName == TeamCommandTestTool || operation.VerificationBindingDigest != "" || operation.VerificationBindingJSON != nil {
		return nil, teamProtocolError("team_operation_invalid", 409, "operation requires its specialized receipt")
	}
	expectedDigest, expectedErr := TeamJSONDigest(result)
	storedDigest, storedErr := TeamJSONDigest([]byte(operation.ResultJSON))
	if expectedErr != nil || storedErr != nil || !teamSHA256Digest(operation.ResultDigest) || expectedDigest != operation.ResultDigest || storedDigest != operation.ResultDigest || operation.State != state || (state != "completed" && state != "failed" && state != "canceled" && state != "unknown") || operation.OperationKey == "" || operation.TaskID == "" || operation.GrantID == "" || operation.ToolName == "" {
		return nil, teamProtocolError("team_operation_conflict", 409, "recorded tool result does not match this acknowledgement")
	}
	return &TeamToolResultReceipt{Schema: "team-tool-result-receipt/v1", OperationID: operation.ID, OperationKey: operation.OperationKey, RunID: operation.RunID, TaskID: operation.TaskID, GrantID: operation.GrantID, ClientInstanceID: run.ClientInstanceID, ToolName: operation.ToolName, State: operation.State, ResultDigest: operation.ResultDigest}, nil
}
