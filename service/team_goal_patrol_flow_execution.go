package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamFlowExecutionSchema = "team-flow-check-execution/v1"
const teamFlowClaimSchema = "team-flow-check-claim/v1"
const teamFlowAssistantPurpose = "assistant_flow_check"

// Internal pricing input. No caller-supplied model, amount, role or tool list
// is accepted. An existing claim returns its original quote without repricing.
type TeamFlowCheckExecutionPrepared struct {
	Run           model.TeamRun
	Task          model.TeamTask
	Check         model.TeamGoalPatrolCheck
	InputBytes    int
	OriginalQuote *model.TeamRoleQuote
	receipt       model.TeamContextReceipt
	snapshot      model.TeamExecutionSnapshot
	report        model.TeamGoalPatrolReport
}

type teamFlowExecutionContract struct {
	WorkspaceID        string   `json:"workspace_id"`
	TaskRevision       int64    `json:"task_revision"`
	TaskSpecDigest     string   `json:"task_spec_digest"`
	Schema             string   `json:"schema"`
	CheckID            string   `json:"check_id"`
	Kind               string   `json:"kind"`
	ReportID           string   `json:"report_id"`
	AttemptID          string   `json:"attempt_id"`
	TaskID             string   `json:"task_id"`
	RoleKey            string   `json:"role_key"`
	Model              string   `json:"model"`
	ReasoningEffort    string   `json:"reasoning_effort"`
	InputSnapshotID    string   `json:"input_snapshot_id"`
	InputDigest        string   `json:"input_digest"`
	CoverageDigest     string   `json:"coverage_digest"`
	CapabilitiesDigest string   `json:"capabilities_digest"`
	BundleDigest       string   `json:"bundle_digest"`
	QuoteID            string   `json:"quote_id"`
	AllowedTools       []string `json:"allowed_tools"`
	WritePaths         []string `json:"write_paths"`
	Dependencies       []string `json:"dependencies"`
	MaxModelSteps      int      `json:"max_model_steps"`
	MaxOutputTokens    int      `json:"max_output_tokens"`
	DeadlineAt         int64    `json:"deadline_at"`
}

func teamFlowExecutionError(code string) error {
	return teamProtocolError("team_flow_"+code, 409, "flow check requires its original authenticated read-only execution identity")
}

// A due read-only check can inspect stalled planning and acknowledgement as
// well as active work. This state predicate grants no ordinary execution,
// document acceptance or additional authority; every frozen flow fence remains.
func teamFlowRunStateEligible(state string) bool {
	switch state {
	case "planning", "awaiting_client_commit", "running", "awaiting_quiescence", "awaiting_user":
		return true
	default:
		return false
	}
}

func (s TeamRunService) PrepareFlowCheckExecution(ctx context.Context, owner TeamOwner, runID, checkID, clientID string) (*TeamFlowCheckExecutionPrepared, error) {
	if !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_EXECUTION_ENABLED", false) {
		return nil, teamFlowExecutionError("execution_disabled")
	}
	if s.DB == nil {
		return nil, errors.New("team flow execution database is required")
	}
	if !teamSHA256Digest(checkID) || !validTeamIdentifier(runID) || !validTeamIdentifier(clientID) {
		return nil, teamFlowExecutionError("claim_invalid")
	}
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if run.ClientInstanceID != clientID {
		return nil, teamFlowExecutionError("scope_changed")
	}
	db := s.DB.WithContext(ctx)
	var check model.TeamGoalPatrolCheck
	if err = db.Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND canonical_root_id = ? AND project_id = ?", checkID, run.OwnerKey, owner.UserID, owner.AnswerUserID, run.ID, run.ProjectID).First(&check).Error; err != nil {
		return nil, teamFlowExecutionError("check_not_found")
	}
	if run.ParentRunID != "" || run.WorkstreamKind == "intake" {
		var report model.TeamGoalPatrolReport
		if err = db.Where("id = ? AND owner_key = ? AND project_id = ? AND run_id = ?", check.ReportID, run.OwnerKey, run.ProjectID, run.ID).First(&report).Error; err != nil {
			return nil, err
		}
		if !teamPatrolHasTaskResultReview(report) {
			return nil, teamFlowExecutionError("scope_changed")
		}
	}
	prepared := &TeamFlowCheckExecutionPrepared{Run: *run, Check: check}
	if check.ExecutionSchema != "" {
		if check.ExecutionSchema != teamFlowExecutionSchema || check.ExecutionClientID != clientID {
			return nil, teamFlowExecutionError("claim_conflict")
		}
		if err = db.Where("id = ? AND run_id = ?", check.OriginalTaskID, run.ID).First(&prepared.Task).Error; err != nil {
			return nil, err
		}
		var quote model.TeamRoleQuote
		if err = db.Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ?", check.ExecutionQuoteID, run.OwnerKey, run.ID, prepared.Task.ID).First(&quote).Error; err != nil {
			return nil, err
		}
		prepared.OriginalQuote = &quote
		prepared.InputBytes = quote.EstimatedInputBytes
		return prepared, nil
	}
	if check.State == "canceled" || check.State == "failed" || check.State == "completed" {
		return nil, teamFlowExecutionError("original_check_terminal")
	}
	if err = requireTeamPatrolActivity(db, owner.UserID, time.Now().Unix()); err != nil {
		return nil, err
	}
	if !teamFlowRunStateEligible(run.State) {
		return nil, teamFlowExecutionError("run_not_active")
	}
	if check.Schema != TeamFlowCheckSchema || check.PriorCheckID != "" || check.FrozenInputState != "available" || check.RunVersion != run.Version || check.WorkerEpoch != run.WorkerEpoch || check.WorkspaceEpoch != run.WorkspaceEpoch || check.SessionID != run.SessionID || check.InputSnapshotID != run.InputSnapshotID || check.ClaimDueAt > time.Now().Unix() {
		return nil, teamFlowExecutionError("scope_changed")
	}
	if check.Kind != TeamAssistantFlowCheck && check.Kind != TeamExpertFlowCheck {
		return nil, teamFlowExecutionError("contract_invalid")
	}
	receipt, err := (TeamContextService{DB: db}).Read(ctx, owner, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	if err = validateTeamFlowLane(*run, *receipt); err != nil {
		return nil, err
	}
	prepared.receipt = *receipt
	var root model.TeamGoalPatrolReport
	if err = db.Where("id = ? AND owner_key = ? AND project_id = ? AND run_id = ?", check.ReportID, run.OwnerKey, run.ProjectID, run.ID).First(&root).Error; err != nil {
		return nil, err
	}
	if root.ActiveAttemptID != check.AttemptID {
		return nil, teamFlowExecutionError("scope_changed")
	}
	report, err := effectiveTeamPatrolReport(db, root)
	if err != nil {
		return nil, err
	}
	frozen, err := newTeamFlowCheck(*run, report, check.Kind, model.TeamGoalPatrolCheck{}, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	if frozen.FrozenInputState != "available" || frozen.FrozenInputDigest != check.FrozenInputDigest || frozen.CoverageDigest != check.CoverageDigest || frozen.AttemptGeneration != check.AttemptGeneration {
		return nil, teamFlowExecutionError("contract_invalid")
	}
	prepared.report = report
	var snapshot model.TeamExecutionSnapshot
	if err = db.Where("id = ? AND user_id = ? AND team_id = ?", run.ConfigSnapshotID, run.UserID, run.TeamID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil {
		return nil, teamFlowExecutionError("contract_invalid")
	}
	prepared.snapshot = snapshot
	if check.Kind == TeamExpertFlowCheck {
		task, e := teamPatrolReservedTask(db, *run, report)
		if e != nil {
			return nil, e
		}
		prepared.Task = *task
		var existing model.TeamTask
		e = db.Where("id = ? AND run_id = ?", task.ID, run.ID).First(&existing).Error
		if e == nil {
			if existing.State != "ready" || existing.StartedModelSteps != 0 || existing.Specification != task.Specification {
				return nil, teamFlowExecutionError("original_execution_unresolved")
			}
			prepared.Task = existing
		} else if !errors.Is(e, gorm.ErrRecordNotFound) {
			return nil, e
		}
		var executions int64
		if e = db.Model(&model.TeamModelStep{}).Where("run_id = ? AND task_id = ?", run.ID, task.ID).Count(&executions).Error; e != nil {
			return nil, e
		}
		if executions != 0 {
			return nil, teamFlowExecutionError("original_execution_unresolved")
		}
	} else {
		var role model.TeamExecutionRole
		for _, candidate := range config.Roles {
			if candidate.RoleKey == model.TeamRoleAssistant {
				role = candidate
			}
		}
		if role.RoleKey == "" || role.EffectiveModel == "" || role.ContractVersion != model.TeamRoleContractVersion {
			return nil, teamFlowExecutionError("contract_invalid")
		}
		taskID := teamScopeKey(teamFlowExecutionSchema, check.ID, "assistant-task")[:32]
		spec := dto.TeamPlannedTask{TaskKey: "flow-" + taskID, RoleKey: role.RoleKey, Purpose: teamFlowAssistantPurpose, Goal: "Read the frozen original project inputs and report flow, ownership, blocked steps and concrete next actions. Do not run tools, write files or declare project completion.", GoalAnchorDigest: run.GoalAnchorDigest, ActivityKind: "discovery", InputRefs: []string{"goal-patrol:" + report.ID}, AcceptanceCriteria: []string{"identify concrete original execution facts and unresolved work without replaying work"}, AcceptanceIDs: []string{"flow-" + taskID + ":review"}, AllowedTools: []string{}, WritePaths: []string{}, Dependencies: []string{}, MaxModelSteps: 1}
		raw, e := common.Marshal(spec)
		if e != nil {
			return nil, e
		}
		prepared.Task = model.TeamTask{ID: taskID, RunID: run.ID, TaskKey: spec.TaskKey, RoleKey: role.RoleKey, Purpose: teamFlowAssistantPurpose, PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Version: 1, State: "ready", Model: role.EffectiveModel, ReasoningEffort: role.ReasoningEffort, Specification: model.TeamDocument(raw), MaxModelSteps: 1, GoalAnchorDigest: run.GoalAnchorDigest, AcceptanceOwner: model.TeamRoleAssistant, CoordinatorRole: model.TeamRoleAssistant}
	}
	var priorBundle int64
	if err = db.Model(&model.TeamRoleBundleRecord{}).Where("run_id = ? AND task_id = ?", run.ID, prepared.Task.ID).Count(&priorBundle).Error; err != nil {
		return nil, err
	}
	if priorBundle != 0 {
		return nil, teamFlowExecutionError("original_bundle_exists")
	}
	prepared.InputBytes = len(report.ExpertInputJSON) + len(receipt.EnvelopeJSON) + len(prepared.Task.Specification) + 8192
	if prepared.InputBytes > dto.TeamContextByteBudget {
		return nil, teamFlowExecutionError("input_too_large")
	}
	return prepared, nil
}

func validateTeamFlowLane(run model.TeamRun, receipt model.TeamContextReceipt) error {
	if verifyTeamContextMirror(receipt) != nil || receipt.OwnerKey != run.OwnerKey || receipt.UserID != run.UserID || receipt.AnswerUserID != run.AnswerUserID || receipt.ProjectID != run.ProjectID || receipt.BindingID != run.BindingID || receipt.SessionID != run.SessionID || receipt.WorkspaceEpoch != run.WorkspaceEpoch {
		return teamFlowExecutionError("scope_changed")
	}
	var envelope dto.TeamContextEnvelope
	var capabilities map[string]json.RawMessage
	if common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.ClientInstanceID != run.ClientInstanceID || envelope.WorkspaceID != run.WorkspaceID || envelope.WorkspaceEpoch != run.WorkspaceEpoch || envelope.SessionID != run.SessionID {
		return teamFlowExecutionError("scope_changed")
	}
	digest, err := TeamJSONDigest(envelope.ToolsCapabilities)
	if err != nil || digest != run.CapabilitiesDigest || digest != envelope.CapabilitiesDigest || common.DecodeJsonStrict(envelope.ToolsCapabilities, &capabilities) != nil {
		return teamFlowExecutionError("lane_unavailable")
	}
	var fields map[string]json.RawMessage
	var lane struct {
		Schema      string `json:"schema"`
		Scheduling  string `json:"scheduling"`
		MaxParallel int    `json:"max_parallel"`
	}
	raw := capabilities["flow_check_lane"]
	if common.DecodeJsonStrict(raw, &fields) != nil || len(fields) != 3 || fields["schema"] == nil || fields["scheduling"] == nil || fields["max_parallel"] == nil || common.DecodeJsonStrict(raw, &lane) != nil || lane.Schema != "team-flow-check-lane/v1" || lane.Scheduling != "independent" || lane.MaxParallel != 2 {
		return teamFlowExecutionError("lane_unavailable")
	}
	return nil
}

func validTeamFlowClaimRequest(request dto.TeamFlowCheckClaimRequest) bool {
	return request.Schema == teamFlowClaimSchema && validTeamIdentifier(request.ClientInstanceID) && len(request.ClaimKey) >= 8 && len(request.ClaimKey) <= 128 && validTeamIdentifier(request.ClaimKey) && !strings.ContainsAny(request.ClaimKey, "/:\\?#") && len(request.GrantToken) >= 32 && len(request.GrantToken) <= 256 && !strings.ContainsAny(request.GrantToken, "\r\n\t ")
}

func ValidateTeamFlowCheckClaimRequest(request dto.TeamFlowCheckClaimRequest) error {
	if !validTeamFlowClaimRequest(request) {
		return teamProtocolError("team_flow_claim_invalid", 400, "invalid flow check claim")
	}
	return nil
}
