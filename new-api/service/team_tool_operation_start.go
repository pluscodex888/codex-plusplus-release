package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s TeamRunService) BeginToolOperation(ctx context.Context, owner TeamOwner, runID string, request dto.TeamToolOperationBeginRequest) (*dto.TeamToolOperationBeginResponse, error) {
	invalid := teamProtocolError("team_operation_begin_invalid", 409, "operation start does not match its admitted execution")
	if !teamDocumentRegistryControlID(request.OperationID) || !teamDocumentRegistryControlID(request.GrantID) || !validTeamIdentifier(request.ClientInstanceID) || !teamSHA256Digest(request.RequestDigest) || !teamSHA256Digest(request.BindingDigest) {
		return nil, invalid
	}
	if _, err := s.Read(ctx, owner, runID); err != nil {
		return nil, err
	}
	var out dto.TeamToolOperationBeginResponse
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "sqlite" {
			if err := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).UpdateColumn("event_sequence", gorm.Expr("event_sequence")).Error; err != nil {
				return err
			}
		}
		grant, run, task, err := validateTeamGrantTx(tx, owner, request.GrantID, request.GrantToken, request.ClientInstanceID)
		if err != nil {
			return err
		}
		if run.ID != runID {
			return invalid
		}
		var operation model.TeamToolOperation
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", request.OperationID, run.ID, task.ID, grant.ID).First(&operation).Error; err != nil {
			return invalid
		}
		if operation.State != "admitted" || operation.RequestJSON == nil || operation.RequestDigest != request.RequestDigest {
			return invalid
		}
		digest, err := TeamJSONDigest([]byte(*operation.RequestJSON))
		if err != nil || digest != operation.RequestDigest {
			return invalid
		}
		if operation.ToolName == TeamCommandTestTool {
			if err = s.validateTeamCommandTestBegin(tx, *run, *task, *grant, operation, request); err != nil {
				return err
			}
		} else {
			if grant.VisualBindingDigest == "" || grant.VisualBindingDigest != request.BindingDigest || operation.VisualBindingDigest != request.BindingDigest || !isTeamVisualControlledWrite(operation.ToolName) {
				return invalid
			}
			if err = validateTeamVisualToolAuthorizationTx(tx, *run, *task, *grant, operation.ToolName, []byte(*operation.RequestJSON)); err != nil {
				return err
			}
			if operation.ToolName == teamVisualCompositionTool {
				if _, err = validateTeamVisualCompositionOperation(tx, operation, nil, "admitted"); err != nil {
					return err
				}
			}
			if operation.ToolName == teamRuntimePageCaptureTool {
				if _, err = validateTeamRuntimePageCaptureOperation(tx, operation, nil, "admitted"); err != nil {
					return err
				}
			}
		}
		var existing model.TeamToolOperationStart
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("operation_id = ?", operation.ID).First(&existing).Error
		if err == nil {
			return teamProtocolError("team_operation_already_begun", 409, "operation already has a start record; reconcile without executing again")
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		start := model.TeamToolOperationStart{OperationID: operation.ID, ID: common.GetUUID(), OwnerKey: run.OwnerKey, RunID: run.ID, TaskID: task.ID, GrantID: grant.ID, ClientInstanceID: request.ClientInstanceID, RequestDigest: operation.RequestDigest, BindingDigest: request.BindingDigest, StartedAtMs: time.Now().UnixMilli()}
		if operation.ToolName == TeamCommandTestTool {
			binding, _, err := ParseTeamCommandTestBinding([]byte(*operation.VerificationBindingJSON))
			if err != nil || start.StartedAtMs < binding.AdmittedAtMS || start.StartedAtMs >= binding.ExpiresAtMS {
				return teamCommandTestUnavailable()
			}
		}
		if err = tx.Create(&start).Error; err != nil {
			return err
		}
		out = dto.TeamToolOperationBeginResponse{OperationID: operation.ID, MayExecute: true, StartID: start.ID, StartedAtMs: start.StartedAtMs}
		if operation.ToolName == TeamCommandTestTool {
			return appendTeamRunEvent(tx, run, "tool.started", map[string]any{"operation_id": operation.ID, "start_id": start.ID, "command_test_binding_digest": start.BindingDigest})
		}
		return appendTeamRunEvent(tx, run, "tool.started", map[string]any{"operation_id": operation.ID, "start_id": start.ID, "visual_binding_digest": start.BindingDigest})
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Recovery is read-only and remains available after expiry/revocation/stopping.
// It reports a start fact, never a recoverable second execution permission.
func (s TeamRunService) ReadToolOperationStart(ctx context.Context, owner TeamOwner, runID, operationID string) (*dto.TeamToolOperationStartResponse, error) {
	if !teamDocumentRegistryControlID(operationID) {
		return nil, teamProtocolError("team_operation_not_found", 404, "operation was not found")
	}
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var operation model.TeamToolOperation
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", operationID, run.ID).First(&operation).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return nil, teamProtocolError("team_operation_not_found", 404, "operation was not found")
	}
	out := &dto.TeamToolOperationStartResponse{OperationID: operationID, State: "not_started", MayExecute: false}
	var commandBinding *dto.TeamCommandTestBinding
	if operation.ToolName == TeamCommandTestTool {
		commandBinding, err = readTeamCommandTestOperation(s.DB.WithContext(ctx), operation)
		if err != nil {
			return nil, err
		}
	}
	var start model.TeamToolOperationStart
	query := s.DB.WithContext(ctx).Where("operation_id = ?", operationID)
	if commandBinding == nil {
		query = query.Where("run_id = ? AND owner_key = ?", run.ID, run.OwnerKey)
	}
	err = query.First(&start).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if commandBinding != nil {
		if err = validateTeamCommandTestStartIdentity(start, operation, *commandBinding); err != nil {
			return nil, err
		}
	} else if start.GrantID != operation.GrantID || start.TaskID != operation.TaskID || start.RequestDigest != operation.RequestDigest || start.BindingDigest != operation.VisualBindingDigest {
		return nil, teamVisualProtectionInvalid()
	}
	out.State, out.StartID, out.StartedAtMs = "started", start.ID, start.StartedAtMs
	return out, nil
}

func validateTeamVisualOperationResultStart(tx *gorm.DB, op model.TeamToolOperation, state string) error {
	if op.VisualBindingDigest == "" {
		return nil
	}
	var start model.TeamToolOperationStart
	err := tx.Where("operation_id = ?", op.ID).First(&start).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && (state == "canceled" || state == "unknown") {
		return nil
	}
	if err != nil {
		return teamProtocolError("team_operation_not_started", 409, "protected tool has no matching start record")
	}
	if start.RunID != op.RunID || start.TaskID != op.TaskID || start.GrantID != op.GrantID || start.RequestDigest != op.RequestDigest || start.BindingDigest != op.VisualBindingDigest {
		return teamVisualProtectionInvalid()
	}
	return nil
}
