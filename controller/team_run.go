package controller

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func decodeTeamControl(c *gin.Context, v any) bool {
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, dto.TeamContextByteBudget)
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil || common.DecodeJsonStrict(body, v) != nil {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_control_invalid", Message: "invalid team control request", HTTPStatus: 400})
		return false
	}
	c.Set("team_control_body_digest", service.TeamBytesDigest(body))
	return true
}

func StartTeamRun(c *gin.Context) {
	// Do not create a durable planning run unless a planner consumer is
	// available.  The execution gate alone is insufficient: otherwise the
	// request would return success while leaving the run permanently in
	// planning with no worker to advance it.
	if !teamPlannerEnabled() {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_planner_disabled", Message: "team planner is disabled", HTTPStatus: http.StatusServiceUnavailable})
		return
	}
	var request dto.TeamStartRequest
	if !decodeTeamControl(c, &request) {
		return
	}
	result, err := (teamRuntimeRunService(c.Request.Context())).Start(c.Request.Context(), teamRuntimeOwner(c), request)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	if result.State == "planning" {
		if err = EnqueueTeamPlanner(c, result.RunID); err != nil {
			common.SysError("team planner enqueue failed run=" + result.RunID + ": " + err.Error())
			c.JSON(http.StatusOK, gin.H{"success": true, "data": result, "planning_deferred": true})
			return
		}
	}
	if result.State == "awaiting_quiescence" {
		CancelTeamPlannerRequests(result.RunID)
		service.CancelTeamRoleRelayRequests(result.RunID)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func GetTeamRun(c *gin.Context) {
	run, err := (teamRuntimeRunService(c.Request.Context())).Read(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	budgetAdjustment, err := (service.TeamPlannerService{DB: model.DB}).AppliedBudgetAdjustment(c.Request.Context(), teamRuntimeOwner(c), run.ID)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	var tasks []model.TeamTask
	if err = model.DB.WithContext(c.Request.Context()).Where("run_id = ?", run.ID).Order("created_at, task_key").Find(&tasks).Error; err != nil {
		teamRuntimeError(c, err)
		return
	}
	patrolTasks, err := (teamRuntimeRunService(c.Request.Context())).PendingTeamPatrolTasks(c.Request.Context(), teamRuntimeOwner(c), run.ID, func(modelName string) error {
		return service.ValidateTeamModelToken(c, modelName)
	})
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	tasks = append(patrolTasks, tasks...)
	// Keep actual execution/recovery ahead of any new work. Once idle, a
	// persisted patrol keeps the same priority as its earlier virtual entry.
	// This ordering is only a projection; grant admission remains authoritative.
	taskPriority := func(task model.TeamTask) int {
		switch task.State {
		case "running", "waiting_tool", "result_ready", "awaiting_client_commit":
			return 0
		case "ready":
			if task.Purpose == "goal_patrol" && task.PlanVersion == run.Version && task.WorkerEpoch == run.WorkerEpoch {
				return 1
			}
		}
		return 2
	}
	sort.SliceStable(tasks, func(i, j int) bool { return taskPriority(tasks[i]) < taskPriority(tasks[j]) })
	var dependencies []model.TeamTaskDependency
	if err = model.DB.WithContext(c.Request.Context()).Where("run_id = ?", run.ID).Find(&dependencies).Error; err != nil {
		teamRuntimeError(c, err)
		return
	}
	taskKeys := make(map[string]string, len(tasks))
	for _, task := range tasks {
		taskKeys[task.ID] = task.TaskKey
	}
	dependencyKeys := make(map[string][]string, len(tasks))
	for _, dependency := range dependencies {
		if key, ok := taskKeys[dependency.DependsOnID]; ok {
			dependencyKeys[dependency.TaskID] = append(dependencyKeys[dependency.TaskID], key)
		}
	}
	for taskID := range dependencyKeys {
		sort.Strings(dependencyKeys[taskID])
	}
	projected := make([]gin.H, 0, len(tasks))
	var bundleRows []model.TeamRoleBundleRecord
	if err = model.DB.WithContext(c.Request.Context()).Select("id, task_id, digest").Where("run_id = ?", run.ID).Find(&bundleRows).Error; err != nil {
		teamRuntimeError(c, err)
		return
	}
	bundles := map[string]model.TeamRoleBundleRecord{}
	for _, row := range bundleRows {
		bundles[row.TaskID] = row
	}
	for _, task := range tasks {
		projected = append(projected, gin.H{"id": task.ID, "task_key": task.TaskKey, "role_key": task.RoleKey, "purpose": task.Purpose, "model": task.Model, "reasoning_effort": task.ReasoningEffort, "state": task.State, "version": task.Version, "plan_version": task.PlanVersion, "goal_anchor_digest": task.GoalAnchorDigest, "coordinator_role": task.CoordinatorRole, "acceptance_owner": task.AcceptanceOwner, "next_action": task.NextAction, "waiting_reason": task.WaitingReason, "handoff_failure_count": task.HandoffFailureCount, "expert_diagnosis_recommended": task.HandoffFailureCount >= 3, "dependencies": dependencyKeys[task.ID], "specification": json.RawMessage(task.Specification)})
		if row, ok := bundles[task.ID]; ok {
			projected[len(projected)-1]["has_role_bundle"] = true
			projected[len(projected)-1]["bundle_digest"] = row.Digest
		}
	}
	var candidates []model.TeamHandoffCandidate
	if err = model.DB.WithContext(c.Request.Context()).Where("run_id = ? AND run_version = ? AND state = ?", run.ID, run.Version, "proposed").Order("created_at, id").Find(&candidates).Error; err != nil {
		teamRuntimeError(c, err)
		return
	}
	recoveries, err := (teamRuntimeRunService(c.Request.Context())).VisualHandoffRecoveries(c.Request.Context(), teamRuntimeOwner(c), run.ID, candidates)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	recovering := make(map[string]bool, len(recoveries))
	for _, recovery := range recoveries {
		recovering[recovery.CandidateID] = true
	}
	handoffs := make([]gin.H, 0, len(candidates))
	for _, candidate := range candidates {
		if recovering[candidate.ID] {
			continue
		}
		handoffs = append(handoffs, gin.H{"id": candidate.ID, "kind": candidate.Kind, "task_id": candidate.TaskID, "run_version": candidate.RunVersion, "base_receipt_id": candidate.BaseReceiptID, "base_file_digest": candidate.BaseFileDigest, "commit_id": candidate.CommitID, "content": string(candidate.Content), "file_digest": candidate.FileDigest, "payload_digest": candidate.PayloadDigest})
	}
	gaps, err := (teamRuntimeRunService(c.Request.Context())).OpenGapProjection(c.Request.Context(), teamRuntimeOwner(c), run.ID)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	patrolReports, err := (teamRuntimeRunService(c.Request.Context())).ListTeamPatrolReports(c.Request.Context(), teamRuntimeOwner(c), run.ID, 8)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	patrolProjection := make([]gin.H, 0, len(patrolReports))
	for _, report := range patrolReports {
		var expertResult json.RawMessage
		if report.ExpertResultJSON != "" {
			expertResult = json.RawMessage(report.ExpertResultJSON)
		}
		patrolProjection = append(patrolProjection, gin.H{"id": report.ID, "window_start": report.WindowStart, "window_end": report.WindowEnd, "quality": report.Quality, "evaluation": json.RawMessage(report.EvaluationJSON), "objective_audit": json.RawMessage(report.ObjectiveAuditJSON), "expert_state": report.ExpertState, "expert_model": report.ExpertModel, "expert_result": expertResult, "expert_result_digest": report.ExpertResultDigest})
	}
	data := gin.H{"id": run.ID, "project_id": run.ProjectID, "session_id": run.SessionID, "state": run.State, "version": run.Version, "worker_epoch": run.WorkerEpoch, "goal_anchor_digest": run.GoalAnchorDigest, "event_sequence": run.EventSequence, "latest_turn_id": run.LatestTurnID, "input_snapshot_id": run.InputSnapshotID, "roles": json.RawMessage(run.LabelsJSON), "tasks": projected, "handoffs": handoffs, "open_gaps": gaps, "patrol_reports": patrolProjection, "budget": gin.H{"max_model_steps": run.MaxModelSteps, "started_model_steps": run.StartedModelSteps, "max_cost_quota": run.MaxCostQuota, "reserved_quota": run.ReservedQuota, "settled_quota": run.SettledQuota, "policy_version": run.BudgetPolicyVersion}}
	if budgetAdjustment != nil {
		data["budget_adjustment"] = budgetAdjustment
	}
	// Initial plan receipt is independent from role-result recovery. Return it
	// only before any task execution; the ordinary handoffs list stays pending-only.
	initialPlanReady := run.State == "running" && run.Version == 1 && len(tasks) > 0
	for _, task := range tasks {
		if task.StartedModelSteps != 0 || (task.State != "pending" && task.State != "ready") {
			initialPlanReady = false
		}
	}
	if initialPlanReady {
		var initial []model.TeamHandoffCandidate
		if err = model.DB.WithContext(c.Request.Context()).Where("run_id = ? AND run_version = ? AND kind = ? AND state = ?", run.ID, 1, "plan", "accepted").Limit(2).Find(&initial).Error; err != nil {
			teamRuntimeError(c, err)
			return
		}
		if len(initial) == 1 && initial[0].CommittedReceiptID == run.InputSnapshotID {
			p := initial[0]
			data["initial_plan"] = gin.H{"id": p.ID, "kind": p.Kind, "state": p.State, "run_version": p.RunVersion, "base_receipt_id": p.BaseReceiptID, "base_file_digest": p.BaseFileDigest, "commit_id": p.CommitID, "content": string(p.Content), "file_digest": p.FileDigest, "payload_digest": p.PayloadDigest, "committed_receipt_id": p.CommittedReceiptID}
		}
	}
	if len(recoveries) > 0 {
		data["handoff_recoveries"] = recoveries
	}
	// Role delivery and historical tool recovery compare the persisted run
	// identity with their original grant. Read() already authenticated its owner;
	// these identifiers are observations, never new execution authority.
	data["client_instance_id"] = run.ClientInstanceID
	data["workspace_id"] = run.WorkspaceID
	data["workspace_epoch"] = run.WorkspaceEpoch
	visualSource, err := (service.TeamVisualDesignCandidateService{DB: model.DB}).RegistrationSource(c.Request.Context(), *run)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	if visualSource != nil {
		data["visual_candidate_source"] = visualSource
	}
	imageArtifacts, imageResults, err := (teamRuntimeRunService(c.Request.Context())).ImageDeliveryProjection(c.Request.Context(), teamRuntimeOwner(c), run.ID)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	if len(imageArtifacts) > 0 {
		data["image_artifacts"] = imageArtifacts
	}
	if len(imageResults) > 0 {
		data["image_role_results"] = imageResults
	}
	if run.WorkstreamID != "" {
		var intent json.RawMessage
		if run.IntentJSON != "" {
			intent = json.RawMessage(run.IntentJSON)
		}
		data["parent_run_id"] = run.ParentRunID
		data["workstream_id"] = run.WorkstreamID
		data["workstream_kind"] = run.WorkstreamKind
		data["source_run_id"] = run.SourceRunID
		data["source_run_version"] = run.SourceRunVersion
		data["source_worker_epoch"] = run.SourceWorkerEpoch
		data["source_receipt_id"] = run.SourceReceiptID
		data["source_goal_anchor"] = run.SourceGoalAnchor
		data["intent"] = intent
		data["intent_digest"] = run.IntentDigest
		data["assistant_reply"] = string(run.AssistantReply)
		data["assistant_reply_digest"] = run.AssistantReplyDigest
		data["assistant_action"] = run.AssistantAction
		data["next_action"] = run.NextAction
		data["next_check_at"] = run.NextCheckAt
		if run.State == "completed" {
			data["completion_scope"] = "turn"
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

// SubmitTeamGoalPatrolExpertResult stores a read-only expert patrol result in
// the server-owned objective audit. It does not consume the ordinary expert
// issue quota or mutate the client-owned context receipt.
func SubmitTeamGoalPatrolExpertResult(c *gin.Context) {
	var request service.TeamGoalPatrolExpertResult
	if !decodeTeamControl(c, &request) {
		return
	}
	if request.ReportID != c.Param("report_id") {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_patrol_result_invalid", Message: "report does not match the URL", HTTPStatus: 400})
		return
	}
	request.RunID = c.Param("run_id")
	report, err := (teamRuntimeRunService(c.Request.Context())).RecordTeamGoalPatrolExpertResult(c.Request.Context(), teamRuntimeOwner(c), request)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"report_id": report.ID, "quality": report.Quality, "expert_state": report.ExpertState, "result_digest": report.ExpertResultDigest}})
}

func GetTeamRoleBundle(c *gin.Context) {
	prepared, err := (teamRuntimeRunService(c.Request.Context())).ReadRoleBundle(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), c.Param("task_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": prepared.Bundle})
}

func GetTeamRunEvents(c *gin.Context) {
	after := int64(0)
	if value := c.Query("after"); value != "" {
		var err error
		after, err = strconv.ParseInt(value, 10, 64)
		if err != nil || after < 0 {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_cursor_invalid", Message: "invalid event cursor", HTTPStatus: 400})
			return
		}
	}
	events, err := (teamRuntimeRunService(c.Request.Context())).Events(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), after)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	items := make([]teamRunEventProjection, 0, len(events))
	cursor := after
	for _, event := range events {
		items = append(items, teamRunEventProjection{ID: event.ID, Sequence: event.Sequence, Kind: event.Kind, Payload: json.RawMessage(event.Payload), CreatedAt: event.CreatedAt})
		cursor = event.Sequence
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"events": items, "cursor": cursor}})
}

func CancelTeamRun(c *gin.Context) {
	if err := (teamRuntimeRunService(c.Request.Context())).Cancel(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id")); err != nil {
		teamRuntimeError(c, err)
		return
	}
	CancelTeamPlannerRequests(c.Param("run_id"))
	service.CancelTeamRoleRelayRequests(c.Param("run_id"))
	_, reconcileErr := (teamRuntimeRunService(c.Request.Context())).ReconcileExpertClaimsForRun(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"))
	if reconcileErr != nil {
		common.SysError("team expert cancellation reconciliation deferred run=" + c.Param("run_id") + ": " + reconcileErr.Error())
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": gin.H{"stop_requested": true}, "expert_reconciliation_deferred": reconcileErr != nil})
}

func AcceptTeamPlan(c *gin.Context) {
	var request struct {
		CommitID         string `json:"commit_id"`
		ContextReceiptID string `json:"context_receipt_id"`
	}
	if !decodeTeamControl(c, &request) {
		return
	}
	err := (teamRuntimeRunService(c.Request.Context())).AcceptHandoff(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), c.Param("candidate_id"), request.CommitID, request.ContextReceiptID)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	// An acknowledged diagnostic document records findings; it does not advance
	// the business graph. Inspect the accepted server row, never a caller flag.
	var accepted model.TeamHandoffCandidate
	if err = model.DB.WithContext(c.Request.Context()).Select("id", "kind", "flow_check_id", "flow_submission_id", "state").Where("id = ? AND run_id = ?", c.Param("candidate_id"), c.Param("run_id")).First(&accepted).Error; err != nil {
		teamRuntimeError(c, err)
		return
	}
	if accepted.Kind == "flow_check_result" {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"candidate_id": accepted.ID, "kind": accepted.Kind, "state": accepted.State, "flow_check_id": accepted.FlowCheckID, "flow_submission_id": accepted.FlowSubmissionID}})
		return
	}
	coordinator, coordErr := advanceTeamGapCoordinator(c, c.Param("run_id"))
	if coordErr != nil {
		common.SysError("team handoff coordinator deferred run=" + c.Param("run_id") + ": " + coordErr.Error())
	}
	dispatches, dispatchErr := prepareTeamReadyDispatches(c, c.Param("run_id"))
	if dispatchErr != nil {
		common.SysError("team dispatch preparation deferred run=" + c.Param("run_id") + ": " + dispatchErr.Error())
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "coordinator": coordinator, "dispatches": dispatches, "coordination_deferred": coordErr != nil || dispatchErr != nil || len(dispatches.Deferred) != 0})
}

func IssueTeamGrant(c *gin.Context) {
	var request struct {
		TaskID                    string                                    `json:"task_id"`
		ClientInstanceID          string                                    `json:"client_instance_id"`
		DispatchID                string                                    `json:"dispatch_id,omitempty"`
		DispatchKey               string                                    `json:"dispatch_key,omitempty"`
		DispatchPayload           json.RawMessage                           `json:"dispatch_payload,omitempty"`
		RenewGrantID              string                                    `json:"renew_grant_id,omitempty"`
		GrantToken                string                                    `json:"grant_token,omitempty"`
		RecoverGrant              *dto.TeamGrantRecoveryBinding             `json:"recover_grant,omitempty"`
		ReportCorrection          *dto.TeamReportCorrectionRequest          `json:"report_correction,omitempty"`
		ReportCorrectionSuccessor *dto.TeamReportCorrectionSuccessorRequest `json:"report_correction_successor,omitempty"`
	}
	if !decodeTeamControl(c, &request) {
		return
	}
	if request.ReportCorrectionSuccessor != nil {
		if request.ReportCorrection != nil || request.RenewGrantID != "" || request.RecoverGrant != nil || request.DispatchID != "" || request.DispatchKey != "" || len(request.DispatchPayload) != 0 {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_control_invalid", Message: "report successor is a separate bounded grant", HTTPStatus: 400})
			return
		}
		grant, err := prepareTeamReportSuccessor(c, c.Param("run_id"), request.TaskID, request.ClientInstanceID, request.GrantToken, *request.ReportCorrectionSuccessor)
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": grant})
		return
	}
	if request.ReportCorrection != nil {
		if request.RenewGrantID != "" || request.RecoverGrant != nil || request.DispatchID != "" || request.DispatchKey != "" || len(request.DispatchPayload) != 0 {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_control_invalid", Message: "report correction is a separate bounded grant", HTTPStatus: 400})
			return
		}
		grant, err := prepareTeamReportCorrection(c, c.Param("run_id"), request.TaskID, request.ClientInstanceID, request.GrantToken, *request.ReportCorrection)
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": grant})
		return
	}
	if request.RecoverGrant != nil {
		if request.RenewGrantID != "" || request.DispatchKey != "" || len(request.DispatchPayload) != 0 {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_control_invalid", Message: "grant recovery only observes the original assignment", HTTPStatus: 400})
			return
		}
		descriptor, err := (teamRuntimeRunService(c.Request.Context())).RecoverDispatchGrant(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), request.TaskID, request.ClientInstanceID, request.DispatchID, request.GrantToken, *request.RecoverGrant)
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": descriptor})
		return
	}
	var grant *dto.TeamExecutionGrant
	var err error
	dispatchID := request.DispatchID
	run, err := (teamRuntimeRunService(c.Request.Context())).Read(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	if run.ClientInstanceID != request.ClientInstanceID {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_grant_denied", Message: "grant belongs to another registered client", HTTPStatus: 409})
		return
	}
	if request.RenewGrantID != "" {
		if request.TaskID != "" || request.DispatchID != "" || request.DispatchKey != "" || len(request.DispatchPayload) != 0 {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_control_invalid", Message: "renewal does not create another task", HTTPStatus: 400})
			return
		}
		grant, err = (teamRuntimeRunService(c.Request.Context())).RenewGrant(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), request.RenewGrantID, request.GrantToken, request.ClientInstanceID)
	} else {
		teamExecutionGate := common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false)
		persistedToken := teamExecutionGate || request.GrantToken != ""
		if persistedToken {
			// Validate and recover before patrol, bundle preparation or enqueue:
			// the client journal already owns this request's original secret.
			grant, err = (teamRuntimeRunService(c.Request.Context())).ReplayDispatchGrant(c.Request.Context(), teamRuntimeOwner(c), run.ID, request.TaskID, request.ClientInstanceID, dispatchID, request.GrantToken)
			if err != nil {
				teamRuntimeError(c, err)
				return
			}
			if grant != nil {
				c.JSON(http.StatusOK, gin.H{"success": true, "data": grant})
				return
			}
		}
		patrol, admissionErr := (teamRuntimeRunService(c.Request.Context())).AdmitTeamPatrolReservation(c.Request.Context(), teamRuntimeOwner(c), run.ID, request.TaskID, request.ClientInstanceID, func(modelName string) error {
			return service.ValidateTeamModelToken(c, modelName)
		})
		if admissionErr != nil {
			teamRuntimeError(c, admissionErr)
			return
		}
		if patrol != nil {
			defer func() {
				if grant != nil && grant.GrantID != "" {
					return
				}
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
				defer cancel()
				if cleanupErr := (teamRuntimeRunService(c.Request.Context())).AbandonUnsentTeamPatrolAdmission(cleanup, teamRuntimeOwner(c), run.ID, request.TaskID); cleanupErr != nil {
					common.SysError("team patrol admission cleanup deferred run=" + run.ID + ": " + cleanupErr.Error())
				}
			}()
		}
		if err = PrepareTeamRoleBundle(c, c.Param("run_id"), request.TaskID); err != nil {
			teamRuntimeError(c, err)
			return
		}
		if patrol != nil {
			if err = (teamRuntimeRunService(c.Request.Context())).BindTeamGoalPatrolExpertTask(c.Request.Context(), teamRuntimeOwner(c), run.ID, patrol.ID, request.TaskID); err != nil {
				teamRuntimeError(c, err)
				return
			}
		}
		if err = (teamRuntimeRunService(c.Request.Context())).EnsureExpertClaimForTask(c.Request.Context(), teamRuntimeOwner(c), run.ID, request.TaskID); err != nil {
			teamRuntimeError(c, err)
			return
		}
		if persistedToken && dispatchID == "" {
			admission, admissionErr := (teamRuntimeRunService(c.Request.Context())).EnqueueTaskDispatch(c.Request.Context(), teamRuntimeOwner(c), run.ID, request.TaskID, request.ClientInstanceID, request.DispatchKey, request.DispatchPayload)
			if admissionErr != nil {
				teamRuntimeError(c, admissionErr)
				return
			}
			dispatchID = admission.ID
		}
		if persistedToken {
			grant, err = (teamRuntimeRunService(c.Request.Context())).IssueGrantWithDispatchToken(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), request.TaskID, request.ClientInstanceID, dispatchID, request.GrantToken)
		} else if dispatchID != "" {
			grant, err = (teamRuntimeRunService(c.Request.Context())).IssueGrantWithDispatch(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), request.TaskID, request.ClientInstanceID, dispatchID)
		} else {
			// Keep the historical direct grant path unchanged while the team
			// execution gate is disabled. A dispatch ID, when supplied, always
			// opts into the bound control-plane path above.
			grant, err = (teamRuntimeRunService(c.Request.Context())).IssueGrant(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), request.TaskID, request.ClientInstanceID)
		}
		if protocol, ok := err.(*dto.TeamProtocolError); ok && protocol.Code == "team_task_not_ready" {
			result, coordErr := advanceTeamGapCoordinator(c, run.ID)
			if coordErr != nil {
				common.SysError("team inputs coordinator deferred run=" + run.ID + ": " + coordErr.Error())
			}
			if result != nil && result.State != "running" {
				err = &dto.TeamProtocolError{Code: "team_coordinator_replanned", Message: "role inputs require coordinator progress; read the current run", HTTPStatus: 409}
			}
		}
	}
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": grant})
}

func AdmitTeamToolOperation(c *gin.Context) {
	admitTeamToolOperation(c, teamRuntimeRunService(c.Request.Context()))
}

// Explicit trusted construction only. HTTP fields cannot choose this service
// or register a runtime; the production entry above keeps a nil provider.
func admitTeamToolOperation(c *gin.Context, s service.TeamRunService) {
	var request struct {
		GrantID          string          `json:"grant_id"`
		Token            string          `json:"grant_token"`
		ClientInstanceID string          `json:"client_instance_id"`
		OperationKey     string          `json:"operation_key"`
		ToolName         string          `json:"tool_name"`
		Arguments        json.RawMessage `json:"arguments"`
	}
	if !decodeTeamControl(c, &request) {
		return
	}
	if _, err := s.Read(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id")); err != nil {
		teamRuntimeError(c, err)
		return
	}
	var count int64
	err := s.DB.WithContext(c.Request.Context()).Model(&model.TeamGrant{}).Where("id = ? AND run_id = ?", request.GrantID, c.Param("run_id")).Count(&count).Error
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	if count != 1 {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_grant_denied", Message: "grant is not bound to this run", HTTPStatus: 409})
		return
	}
	operation, err := s.AdmitToolOperation(c.Request.Context(), teamRuntimeOwner(c), request.GrantID, request.Token, request.ClientInstanceID, request.OperationKey, request.ToolName, request.Arguments)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	data := gin.H{"operation_id": operation.ID, "operation_key": operation.OperationKey, "state": operation.State}
	if visual := service.TeamVisualOperationAdmissionFor(*operation); visual != nil {
		data["visual_execution"] = visual
	}
	if admission := service.TeamImageSelfAdmissionFor(*operation); admission != nil {
		data["self_admission"] = admission
	}
	if admission := service.TeamTaskFileAdmissionFor(*operation); admission != nil {
		data["task_file_admission"] = admission
	}
	if admission := service.TeamCommandTestAdmissionFor(*operation); admission != nil {
		data["command_test_admission"] = admission
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

func RecordTeamToolResult(c *gin.Context) {
	var request struct {
		OperationID      string          `json:"operation_id"`
		ClientInstanceID string          `json:"client_instance_id"`
		State            string          `json:"state"`
		Result           json.RawMessage `json:"result"`
	}
	if !decodeTeamControl(c, &request) {
		return
	}
	s := teamRuntimeRunService(c.Request.Context())
	if _, err := s.Read(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id")); err != nil {
		teamRuntimeError(c, err)
		return
	}
	var identity struct {
		ID                        string
		ToolName                  string
		VerificationBindingDigest string
	}
	err := model.DB.WithContext(c.Request.Context()).Model(&model.TeamToolOperation{}).Select("id", "tool_name", "verification_binding_digest").Where("id = ? AND run_id = ?", request.OperationID, c.Param("run_id")).Limit(1).Find(&identity).Error
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	if identity.ID == "" {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_operation_invalid", Message: "operation is not bound to this run", HTTPStatus: 409})
		return
	}
	if err = s.RecordToolResult(c.Request.Context(), teamRuntimeOwner(c), request.OperationID, request.ClientInstanceID, request.Result, request.State); err != nil {
		teamRuntimeError(c, err)
		return
	}
	var receipt *service.TeamImageSelfReceipt
	var fileReceipt *service.TeamTaskFileReceipt
	var operationReceipt *service.TeamToolResultReceipt
	var commandReceipt *service.TeamCommandTestReceipt
	if identity.ToolName == service.TeamCommandTestTool {
		commandReceipt, err = s.CommandTestToolReceipt(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), request.OperationID, request.ClientInstanceID, request.Result, request.State)
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
	} else if identity.ToolName == "verify_task_files" {
		fileReceipt, err = s.TaskFileToolReceipt(c.Request.Context(), teamRuntimeOwner(c), request.OperationID, request.ClientInstanceID)
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
	} else if identity.VerificationBindingDigest != "" {
		receipt, err = s.ImageSelfToolReceipt(c.Request.Context(), teamRuntimeOwner(c), request.OperationID, request.ClientInstanceID)
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
	}
	if receipt == nil && fileReceipt == nil && commandReceipt == nil {
		operationReceipt, err = s.ToolResultReceipt(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), request.OperationID, request.ClientInstanceID, request.Result, request.State)
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
	}
	observation, observeErr := s.ObserveTeamIssueToolResult(c.Request.Context(), teamRuntimeOwner(c), request.OperationID)
	if observeErr != nil {
		common.SysError("team issue observation deferred operation=" + request.OperationID + ": " + observeErr.Error())
	}
	// The operation is already durably recorded. Retry observation using this
	// same result identity; never imply that the tool must execute a second time.
	response := gin.H{"success": true, "issue_observation": observation, "issue_observation_deferred": observeErr != nil}
	if receipt != nil {
		response["self_receipt"] = receipt
	}
	if fileReceipt != nil {
		response["task_file_receipt"] = fileReceipt
	}
	if operationReceipt != nil {
		response["operation_receipt"] = operationReceipt
	}
	if commandReceipt != nil {
		response["command_test_receipt"] = commandReceipt
	}
	c.JSON(http.StatusOK, response)
}

func ReconcileTeamRun(c *gin.Context) {
	var request struct {
		ClientInstanceID string `json:"client_instance_id"`
	}
	if !decodeTeamControl(c, &request) {
		return
	}
	s := teamRuntimeRunService(c.Request.Context())
	run, err := s.Read(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	if run.ClientInstanceID != request.ClientInstanceID {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_grant_denied", Message: "run belongs to another registered client", HTTPStatus: 409})
		return
	}
	if _, err = s.ReconcileExpertClaimsForRun(c.Request.Context(), teamRuntimeOwner(c), run.ID); err != nil {
		teamRuntimeError(c, err)
		return
	}
	if run.State == "running" {
		completion, completionErr := s.ReconcileCommittedAssistantCompletion(c.Request.Context(), teamRuntimeOwner(c), run.ID)
		if completionErr != nil {
			teamRuntimeError(c, completionErr)
			return
		}
		if completion != nil {
			c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"candidate_id": completion.ID, "kind": completion.Kind}, "coordination_deferred": false})
			return
		}
		result, e := advanceTeamGapCoordinator(c, run.ID)
		if e != nil {
			teamRuntimeError(c, e)
			return
		}
		dispatches, dispatchErr := prepareTeamReadyDispatches(c, run.ID)
		if dispatchErr != nil {
			teamRuntimeError(c, dispatchErr)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "coordinator": result, "dispatches": dispatches, "coordination_deferred": len(dispatches.Deferred) != 0})
		return
	}
	if run.State == "awaiting_quiescence" || run.State == "cancel_requested" {
		if err = s.ReconcileQuiescence(c.Request.Context(), teamRuntimeOwner(c), run.ID, request.ClientInstanceID); err != nil {
			teamRuntimeError(c, err)
			return
		}
		run, err = s.Read(c.Request.Context(), teamRuntimeOwner(c), run.ID)
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
	}
	if run.State == "paused" {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_operations_unresolved", Message: "paused run requires actual operation reconciliation", HTTPStatus: 409})
		return
	}
	if run.State == "planning" {
		if err = EnqueueTeamPlanner(c, run.ID); err != nil {
			teamRuntimeError(c, err)
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func SubmitTeamRoleResult(c *gin.Context) {
	var request service.TeamRoleSubmitRequest
	if !decodeTeamControl(c, &request) {
		return
	}
	if request.Action != "review" && request.SourceDesignPolicy != "" {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_review_invalid", Message: "source design policy applies only to an independent review", HTTPStatus: 422})
		return
	}
	if request.Action == "review" {
		s := teamRuntimeRunService(c.Request.Context())
		run, err := s.Read(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"))
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
		if run.ClientInstanceID != request.ClientInstanceID {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_review_invalid", Message: "review belongs to another assigned client", HTTPStatus: 409})
			return
		}
		if err = s.AcceptRoleReviewWithSourceDesignPolicy(c.Request.Context(), teamRuntimeOwner(c), run.ID, request.ReviewTaskID, request.ModelStepID, request.Result, request.SourceDesignPolicy); err != nil {
			teamRuntimeError(c, err)
			return
		}
		var decision service.TeamReviewDecision
		var reviewReceipt model.TeamSemanticAcceptance
		if request.SourceDesignPolicy != "" {
			if err = model.DB.WithContext(c.Request.Context()).Where("run_id = ? AND review_task_id = ? AND model_step_id = ?", run.ID, request.ReviewTaskID, request.ModelStepID).First(&reviewReceipt).Error; err != nil {
				teamRuntimeError(c, err)
				return
			}
		}
		if common.Unmarshal(request.Result, &decision) == nil && decision.Decision == "needs_revision" {
			// A one-decision lease cannot start a second planner/model call as a
			// side effect of delivering a legitimate negative review. Preserve the
			// real gap/receipt and let a separately authorized coordinator resume.
			var correction model.TeamReportCorrection
			var step model.TeamModelStep
			var grant model.TeamGrant
			if model.DB.Where("id = ? AND run_id = ? AND task_id = ?", request.ModelStepID, run.ID, request.ReviewTaskID).First(&step).Error == nil &&
				model.DB.Where("id = ? AND run_id = ? AND task_id = ?", step.GrantID, run.ID, request.ReviewTaskID).First(&grant).Error == nil &&
				grant.ReportCorrectionID != "" && model.DB.Where("id = ? AND kind = ?", grant.ReportCorrectionID, "review_decision").First(&correction).Error == nil {
				c.JSON(http.StatusOK, gin.H{"success": true, "coordination_deferred": true, "review_receipt": gin.H{"id": reviewReceipt.ID, "run_id": reviewReceipt.RunID, "review_task_id": reviewReceipt.ReviewTaskID, "model_step_id": reviewReceipt.ModelStepID, "submission_id": reviewReceipt.SubmissionID, "decision": reviewReceipt.Decision, "decision_digest": reviewReceipt.DecisionDigest}})
				return
			}
			coordinator, e := advanceTeamGapCoordinator(c, run.ID)
			if e != nil {
				common.SysError("team review coordinator deferred run=" + run.ID + ": " + e.Error())
			}
			c.JSON(http.StatusOK, gin.H{"success": true, "coordinator": coordinator, "coordination_deferred": e != nil})
			return
		}
		var reviewTask model.TeamTask
		if err = model.DB.WithContext(c.Request.Context()).Where("id = ? AND run_id = ?", request.ReviewTaskID, run.ID).First(&reviewTask).Error; err != nil {
			teamRuntimeError(c, err)
			return
		}
		var spec dto.TeamPlannedTask
		if common.Unmarshal([]byte(reviewTask.Specification), &spec) != nil {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_review_invalid", Message: "review specification is invalid", HTTPStatus: 409})
			return
		}
		if reviewTask.RoleKey == model.TeamRoleAssistant && spec.ActivityKind == "handoff" {
			batch, e := s.AdvanceDecompositionBatch(c.Request.Context(), teamRuntimeOwner(c), run.ID, reviewTask.ID, request.ModelStepID)
			if e != nil {
				teamRuntimeError(c, e)
				return
			}
			if batch.Handled {
				// A verified batch closes only its current graph. Continue from the
				// original blueprint through the ordinary quiescence/planner gates;
				// never mint a project completion or a fresh run/budget here.
				if batch.State == "awaiting_quiescence" {
					CancelTeamPlannerRequests(run.ID)
					service.CancelTeamRoleRelayRequests(run.ID)
					e = s.ReconcileQuiescence(c.Request.Context(), teamRuntimeOwner(c), run.ID, request.ClientInstanceID)
					if e == nil {
						var current *model.TeamRun
						current, e = s.Read(c.Request.Context(), teamRuntimeOwner(c), run.ID)
						if e == nil {
							batch.State, batch.NextAction = current.State, current.NextAction
						}
					}
				}
				if e == nil && batch.State == "planning" {
					e = EnqueueTeamPlanner(c, run.ID)
				}
				if e != nil {
					common.SysError("team decomposition continuation deferred run=" + run.ID + ": " + e.Error())
				}
				c.JSON(http.StatusOK, gin.H{"success": true, "completion_pending": true, "decomposition_batch": batch, "coordination_deferred": e != nil})
				return
			}
			candidate, e := s.ProposeProjectCompletion(c.Request.Context(), teamRuntimeOwner(c), run.ID, reviewTask.ID, request.ModelStepID)
			if protocol, ok := e.(*dto.TeamProtocolError); ok && protocol.Code == "team_project_not_ready" {
				coordinator, coordErr := advanceTeamGapCoordinator(c, run.ID)
				if coordErr != nil {
					common.SysError("team completion coordinator deferred run=" + run.ID + ": " + coordErr.Error())
				}
				c.JSON(http.StatusOK, gin.H{"success": true, "completion_pending": true, "coordinator": coordinator, "coordination_deferred": coordErr != nil})
				return
			}
			if e != nil {
				teamRuntimeError(c, e)
				return
			}
			c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"candidate_id": candidate.ID, "kind": candidate.Kind}})
			return
		}
		// Semantic acceptance can release dependent roles without another local
		// handoff ACK. Publish their inputs before their first grant request.
		dispatches, dispatchErr := prepareTeamReadyDispatches(c, run.ID)
		if dispatchErr != nil {
			common.SysError("team reviewed dispatch preparation deferred run=" + run.ID + ": " + dispatchErr.Error())
		}
		response := gin.H{"success": true, "dispatches": dispatches, "coordination_deferred": dispatchErr != nil || len(dispatches.Deferred) != 0}
		if request.SourceDesignPolicy != "" {
			response["review_receipt"] = gin.H{"id": reviewReceipt.ID, "run_id": reviewReceipt.RunID, "review_task_id": reviewReceipt.ReviewTaskID, "model_step_id": reviewReceipt.ModelStepID, "submission_id": reviewReceipt.SubmissionID, "decision": reviewReceipt.Decision, "decision_digest": reviewReceipt.DecisionDigest}
		}
		c.JSON(http.StatusOK, response)
		return
	}
	if request.Action != "" && request.Action != "submit" || request.ReviewTaskID != "" {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_role_result_invalid", Message: "invalid role result action", HTTPStatus: 400})
		return
	}
	candidate, err := (teamRuntimeRunService(c.Request.Context())).SubmitRoleResult(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), request)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	if candidate.Kind == "assistant_reply" {
		run, readErr := (teamRuntimeRunService(c.Request.Context())).Read(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"))
		if readErr != nil {
			teamRuntimeError(c, readErr)
			return
		}
		data := gin.H{"candidate_id": candidate.ID, "kind": candidate.Kind, "state": run.State, "assistant_reply": string(run.AssistantReply), "assistant_reply_digest": run.AssistantReplyDigest, "assistant_action": run.AssistantAction}
		if run.State == "completed" {
			data["completion_scope"] = "turn"
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
		return
	}
	if candidate.Kind == "flow_check_result" {
		// Match the existing HANDOFF candidate contract without a full run read.
		// These persisted identities authorize only the original document ACK.
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
			"id": candidate.ID, "candidate_id": candidate.ID, "kind": candidate.Kind, "task_id": candidate.TaskID,
			"run_version": candidate.RunVersion, "base_receipt_id": candidate.BaseReceiptID, "base_file_digest": candidate.BaseFileDigest,
			"commit_id": candidate.CommitID, "file_digest": candidate.FileDigest, "payload_digest": candidate.PayloadDigest,
			"content": string(candidate.Content), "flow_check_id": candidate.FlowCheckID, "flow_submission_id": candidate.FlowSubmissionID,
			"supersedes_candidate_id": candidate.SupersedesCandidateID,
			"state":                   candidate.State, "committed_receipt_id": candidate.CommittedReceiptID,
		}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"candidate_id": candidate.ID, "commit_id": candidate.CommitID, "file_digest": candidate.FileDigest, "payload_digest": candidate.PayloadDigest, "content": string(candidate.Content)}})
}
