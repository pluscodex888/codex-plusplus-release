package service

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// A bounded read-only verifier is itself a declared execution environment. A
// generic context, an arbitrary tool name or a prompt is not. Retain the plan's
// snapshot provenance and require the current authenticated client to advertise
// the identical validated capability; this is not evidence that any check ran.
func (s TeamRunService) prepareTaskFileEnvironment(ctx context.Context, owner TeamOwner, current model.TeamContextReceipt, envelope dto.TeamContextEnvelope, spec dto.TeamPlannedTask, binding dto.TeamPlannedInputBinding) (*TeamRoleInput, error) {
	if binding.Key != "verification_environment" || !strings.HasPrefix(binding.Ref, "context:") || len(spec.AllowedTools) != 1 || spec.AllowedTools[0] != teamTaskFileTool || len(spec.WritePaths) != 0 || !hasTeamTaskFileCapability(envelope.ToolsCapabilities) {
		return nil, nil
	}
	declared, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, strings.TrimPrefix(binding.Ref, "context:"))
	if err != nil {
		return nil, err
	}
	var original dto.TeamContextEnvelope
	if common.Unmarshal([]byte(declared.EnvelopeJSON), &original) != nil || !hasTeamTaskFileCapability(original.ToolsCapabilities) || original.ClientInstanceID != envelope.ClientInstanceID || original.WorkspaceID != envelope.WorkspaceID || original.WorkspaceEpoch != envelope.WorkspaceEpoch || original.ProjectID != envelope.ProjectID || original.SessionID != envelope.SessionID || original.TeamID != envelope.TeamID || original.CapabilitiesDigest != envelope.CapabilitiesDigest {
		return nil, nil
	}
	capabilityDigest, err := TeamJSONDigest(envelope.ToolsCapabilities)
	if err != nil || capabilityDigest != envelope.CapabilitiesDigest {
		return nil, nil
	}
	var capabilities map[string]json.RawMessage
	if err = common.Unmarshal(envelope.ToolsCapabilities, &capabilities); err != nil {
		return nil, err
	}
	body, err := common.Marshal(map[string]any{
		"declared_context_receipt_id": declared.ID, "declared_context_digest": declared.Digest,
		"current_context_receipt_id": current.ID, "current_context_digest": current.Digest,
		"client_instance_id": envelope.ClientInstanceID, "workspace_id": envelope.WorkspaceID,
		"workspace_epoch": envelope.WorkspaceEpoch, "capabilities_digest": capabilityDigest,
		"task_file_verification": capabilities["task_file_verification"],
		"read_only":              true, "execution_status": "not_executed",
	})
	if err != nil {
		return nil, err
	}
	return &TeamRoleInput{Key: binding.Key, Source: binding.Ref, Version: current.Digest, State: "loaded", Body: string(body), Digest: TeamBytesDigest(body)}, nil
}

// PrepareRoleBundleFromPlan resolves semantic input bindings to actual immutable
// bodies. The coordinator provides a quote from the existing pricing path; no
// client request may supply or fabricate that quote. Missing bodies create gaps.
func (s TeamRunService) PrepareRoleBundleFromPlan(ctx context.Context, owner TeamOwner, runID, taskID, quoteRef string, deadline int64) (*TeamRoleBundle, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var task model.TeamTask
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
		return nil, err
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	var envelope dto.TeamContextEnvelope
	var spec dto.TeamPlannedTask
	if common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || common.Unmarshal([]byte(task.Specification), &spec) != nil {
		return nil, teamProtocolError("team_role_bundle_invalid", 409, "accepted role inputs are invalid")
	}
	activity := spec.ActivityKind
	if activity == "" {
		activity = "implementation"
		if task.RoleKey == model.TeamRoleRegressionTesting {
			activity = "verification"
		}
		if task.RoleKey == model.TeamRoleAssistant {
			activity = "discovery"
		}
	}
	acceptanceIDs := spec.AcceptanceIDs
	if len(acceptanceIDs) == 0 {
		for i := range spec.AcceptanceCriteria {
			acceptanceIDs = append(acceptanceIDs, task.TaskKey+":accept:"+strconv.Itoa(i+1))
		}
	}
	inputs := []TeamRoleInput{}
	imageInputs := map[string]bool{}
	imageOperationInputs := map[string]bool{}
	designInputs := map[string]bool{}
	for _, binding := range spec.InputBindings {
		if strings.HasPrefix(binding.Key, "design_document_") {
			return nil, teamDesignInvalid()
		}
		// The assistant's operation list is always derived from the real run
		// journal below. Older accepted plans may bind this required key to a
		// context/file; never let that model input replace or duplicate it.
		if task.RoleKey == model.TeamRoleAssistant && binding.Key == "in_flight_operations" {
			continue
		}
		if teamStringContains(spec.AllowedTools, teamVisualPixelTool) && teamVisualPixelBindingReserved(binding.Key) {
			return nil, teamVisualPixelError("binding_invalid")
		}
		if strings.HasPrefix(binding.Key, teamVisualCompositionInputPrefix) {
			return nil, teamVisualCompositionError("binding_invalid")
		}
		if teamRuntimeCandidateBindingReserved(binding.Key) {
			return nil, teamRuntimeCandidateError("binding_invalid")
		}
		if strings.HasPrefix(strings.ToLower(binding.Key), teamRuntimePageCaptureInputPrefix) {
			return nil, teamRuntimePageCaptureError("binding_invalid")
		}
		if teamStringContains(spec.AllowedTools, teamTaskFileTool) && strings.HasPrefix(binding.Key, "task_file_policy_") {
			return nil, teamTaskFileInvalid()
		}
		if strings.HasPrefix(binding.Key, "command_test_policy_") {
			return nil, teamCommandTestInvalid()
		}
		if teamStringContains(spec.AllowedTools, teamImageVerificationTool) && (strings.HasPrefix(binding.Key, "image_verification_") || strings.HasPrefix(binding.Key, "image_self_policy_")) {
			return nil, teamImageVerificationInvalid()
		}
		input := TeamRoleInput{Key: binding.Key, Source: binding.Ref, Version: receipt.Digest, State: "missing"}
		switch {
		case strings.HasPrefix(binding.Ref, "goal-patrol:"):
			if task.Purpose != teamGoalPatrolTask || task.RoleKey != model.TeamRoleTechnicalExpert || binding.Key != "escalation_evidence" {
				return nil, teamProtocolError("team_patrol_claim_conflict", 409, "patrol input is not assigned to this task")
			}
			resolved, e := s.ReadTeamPatrolRoleInput(ctx, owner, runID, taskID)
			if e != nil {
				return nil, e
			}
			if resolved.Source != binding.Ref {
				return nil, teamProtocolError("team_patrol_claim_conflict", 409, "patrol input refers to another report")
			}
			input = *resolved
		case strings.HasPrefix(binding.Ref, "issue:"):
			if task.RoleKey != model.TeamRoleTechnicalExpert || binding.Key != "escalation_evidence" || binding.Ref != "issue:"+spec.EscalationIssueID {
				return nil, teamProtocolError("team_issue_conflict", 409, "role evidence does not match its assigned expert issue")
			}
			issue, e := s.ReadIssue(ctx, owner, spec.EscalationIssueID)
			if e != nil {
				return nil, e
			}
			if issue.ProjectID != run.ProjectID || issue.State != "open" {
				return nil, teamProtocolError("team_issue_conflict", 409, "role evidence is outside the current open project issue")
			}
			resolved, e := s.ReadExpertIssueInput(ctx, owner, issue.ID)
			if e != nil {
				return nil, e
			}
			input = *resolved
		case strings.HasPrefix(binding.Ref, "file:"):
			filePath := strings.TrimPrefix(binding.Ref, "file:")
			for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
				if file.Path == filePath {
					input.State, input.Body, input.Digest = file.State, file.Body, file.Digest
					break
				}
			}
		case strings.HasPrefix(binding.Ref, "task:"), strings.HasPrefix(binding.Ref, "continuation:"), strings.HasPrefix(binding.Ref, "accepted:"):
			var source model.TeamTask
			sourceQuery := s.DB.WithContext(ctx).Where("run_id = ?", runID)
			acceptedSource := strings.HasPrefix(binding.Ref, "accepted:")
			if acceptedSource {
				sourceQuery = sourceQuery.Where("id = ?", teamAcceptedSourceID(binding.Ref))
			} else if strings.HasPrefix(binding.Ref, "continuation:") {
				sourceQuery = sourceQuery.Where("id = ?", strings.TrimPrefix(binding.Ref, "continuation:"))
			} else {
				sourceQuery = sourceQuery.Where("task_key = ? AND plan_version = ?", strings.TrimPrefix(binding.Ref, "task:"), run.Version)
			}
			if err = sourceQuery.First(&source).Error; err != nil {
				return nil, err
			}
			// The historical source is an explicitly accepted read dependency,
			// never a task whose execution version is silently upgraded.
			sourceRun := *run
			if acceptedSource {
				_, original, e := readTeamAcceptedSourceBundle(s.DB.WithContext(ctx), *run, task, source)
				if e != nil {
					return nil, e
				}
				sourceRun.Version, sourceRun.WorkerEpoch, sourceRun.InputSnapshotID = source.PlanVersion, source.WorkerEpoch, original.InputSnapshotID
			}
			if strings.HasPrefix(binding.Ref, "continuation:") {
				if source.PlanVersion == run.Version {
					return nil, teamProtocolError("team_role_bundle_invalid", 409, "continuation input must name its original source")
				}
				if _, _, err = readTeamReviewSourceBundle(s.DB.WithContext(ctx), *run, task, source); err != nil {
					return nil, err
				}
				sourceRun.Version, sourceRun.WorkerEpoch = source.PlanVersion, source.WorkerEpoch
			}
			var edges int64
			if err = s.DB.WithContext(ctx).Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", runID, taskID, source.ID).Count(&edges).Error; err != nil {
				return nil, err
			}
			if edges != 1 {
				return nil, teamProtocolError("team_role_bundle_invalid", 409, "role input is not an accepted task dependency")
			}
			if source.State == "succeeded" || source.State == "handed_off" && teamTaskCanReview(source, task) {
				if source.Purpose == teamDesignDocumentPurpose && !designInputs[source.ID] {
					documents, _, e := teamDesignCommittedInputs(s.DB.WithContext(ctx), sourceRun, source)
					if e != nil {
						return nil, e
					}
					inputs = append(inputs, documents...)
					designInputs[source.ID] = true
				}
				digest, e := TeamJSONDigest([]byte(source.ResultJSON))
				if e != nil || digest != source.ResultDigest {
					return nil, teamProtocolError("team_evidence_invalid", 409, "dependency result digest does not match")
				}
				input.State, input.Body, input.Digest, input.Version = "loaded", string(source.ResultJSON), TeamBytesDigest([]byte(source.ResultJSON)), source.ResultDigest
				if !imageOperationInputs[source.ID] {
					operationInput, e := s.prepareImageOperationInput(ctx, sourceRun, source)
					if e != nil {
						return nil, e
					}
					if operationInput != nil {
						if acceptedSource {
							operationInput.Key += "_" + source.ID
						}
						inputs = append(inputs, *operationInput)
					}
					verificationInput, e := s.prepareImageVerificationEvidenceInput(ctx, sourceRun, source)
					if e != nil {
						return nil, e
					}
					if verificationInput != nil {
						if acceptedSource {
							verificationInput.Key += "_" + source.ID
						}
						inputs = append(inputs, *verificationInput)
					}
					imageOperationInputs[source.ID] = true
				}
				if source.RoleKey == model.TeamRoleArt && !imageInputs[source.ID] {
					imageInput, e := s.prepareImageDeliveryInput(ctx, sourceRun, source, envelope)
					if e != nil {
						return nil, e
					}
					if acceptedSource {
						imageInput.Key += "_" + source.ID
					}
					inputs = append(inputs, *imageInput)
					imageInputs[source.ID] = true
				}
			}
		case strings.HasPrefix(binding.Ref, "context:"):
			// Context is not source code, an accepted architecture, a test run or
			// an asset. Do not fill every role prerequisite with the same prompt.
			if binding.Key == "verification_environment" {
				resolved, e := s.prepareTaskFileEnvironment(ctx, owner, *receipt, envelope, spec, binding)
				if e != nil {
					return nil, e
				}
				if resolved != nil {
					input = *resolved
				}
			}
			if binding.Key == "project_state" {
				input.State, input.Body, input.Digest = "loaded", envelope.Handoff.Content, envelope.Handoff.FileDigest
			}
			if binding.Key == "requirements" || binding.Key == "business_decisions" {
				var turn model.TeamRunTurn
				if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", run.LatestTurnID, runID).First(&turn).Error; err != nil {
					return nil, err
				}
				body, e := common.Marshal(map[string]any{"current_goal": envelope.CurrentGoal, "user_input": json.RawMessage(turn.InputJSON)})
				if e != nil {
					return nil, e
				}
				input.State, input.Body, input.Digest = "loaded", string(body), TeamBytesDigest(body)
			}
		}
		inputs = append(inputs, input)
	}
	if spec.Purpose == teamInitialDecomposition && spec.ComplexityAssessment != nil {
		body, e := common.Marshal(spec.ComplexityAssessment)
		if e != nil {
			return nil, e
		}
		inputs = append(inputs, TeamRoleInput{
			Key: "escalation_evidence", Source: "assistant:complexity_assessment",
			Version: strconv.FormatInt(task.PlanVersion, 10), State: "loaded",
			Body: string(body), Digest: TeamBytesDigest(body),
		})
	}
	var pendingTools []model.TeamToolOperation
	if err = s.DB.WithContext(ctx).Where("run_id = ? AND state IN ?", runID, []string{"admitted", "unknown"}).Find(&pendingTools).Error; err != nil {
		return nil, err
	}
	pending := []string{}
	for _, op := range pendingTools {
		pending = append(pending, "operation:"+op.ID)
	}
	var pendingSteps []model.TeamModelStep
	if err = s.DB.WithContext(ctx).Where("run_id = ? AND state IN ?", runID, []string{"reserved", "sent", "unknown"}).Find(&pendingSteps).Error; err != nil {
		return nil, err
	}
	for _, step := range pendingSteps {
		pending = append(pending, "model_step:"+step.ID)
	}
	if task.RoleKey == model.TeamRoleAssistant {
		body, e := common.Marshal(pending)
		if e != nil {
			return nil, e
		}
		inputs = append(inputs, TeamRoleInput{Key: "in_flight_operations", Source: "run_journal", Version: strconv.FormatInt(run.EventSequence, 10), State: "loaded", Body: string(body), Digest: TeamBytesDigest(body)})
	}
	reviews, err := s.prepareReviewTargets(ctx, *run, task)
	if err != nil {
		return nil, err
	}
	sourceAcceptanceInputs, err := s.prepareSourceAcceptanceInputs(ctx, *run, task, spec, inputs, reviews)
	if err != nil {
		return nil, err
	}
	inputs = append(inputs, sourceAcceptanceInputs...)
	fileInputs, err := s.prepareTaskFileVerificationInputs(ctx, owner, *run, task, spec, envelope, inputs, reviews)
	if err != nil {
		return nil, err
	}
	inputs = append(inputs, fileInputs...)
	commandInputs, err := s.prepareCommandTestInputs(ctx, owner, *run, task, spec, inputs, reviews)
	if err != nil {
		return nil, err
	}
	inputs = append(inputs, commandInputs...)
	selfInputs, err := s.prepareImageSelfVerificationInputs(ctx, owner, *run, task, spec, envelope, inputs, reviews)
	if err != nil {
		return nil, err
	}
	inputs = append(inputs, selfInputs...)
	if len(selfInputs) == 0 || len(reviews) != 0 {
		verificationInputs, err := s.prepareImageVerificationInputs(ctx, owner, *run, task, spec, reviews)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, verificationInputs...)
	}
	pixelInputs, err := s.prepareTeamVisualPixelInputs(ctx, owner, *run, task, spec, envelope, reviews)
	if err != nil {
		return nil, err
	}
	inputs = append(inputs, pixelInputs...)
	compositionInputs, err := s.prepareTeamVisualCompositionInputs(ctx, owner, *run, task, spec, envelope, reviews)
	if err != nil {
		return nil, err
	}
	inputs = append(inputs, compositionInputs...)
	candidateInputs, err := s.prepareTeamRuntimeCandidateInputs(ctx, owner, *run, task, spec, envelope, reviews)
	if err != nil {
		return nil, err
	}
	inputs = append(inputs, candidateInputs...)
	captureInputs, err := s.prepareTeamRuntimePageCaptureInputs(ctx, owner, *run, task, spec, envelope, reviews)
	if err != nil {
		return nil, err
	}
	inputs = append(inputs, captureInputs...)
	return s.FreezeRoleBundle(ctx, owner, TeamRoleBundleInput{Run: *run, Task: task, ActivityKind: activity, AcceptanceIDs: acceptanceIDs, Inputs: inputs, NextAction: task.NextAction, PendingOperations: pending, QuoteRef: quoteRef, Deadline: deadline, ReviewTargets: reviews})
}

func (s TeamRunService) prepareReviewTargets(ctx context.Context, run model.TeamRun, task model.TeamTask) ([]TeamRoleReviewTarget, error) {
	// Side iterations carry the previous assistant report as an input. They do
	// not create a second-role acceptance or require a primary HANDOFF commit.
	if task.Purpose == teamAssistantSideTask && task.RoleKey == model.TeamRoleAssistant && run.WorkstreamKind == "intake" {
		return []TeamRoleReviewTarget{}, nil
	}
	var deps []model.TeamTaskDependency
	if err := s.DB.WithContext(ctx).Where("run_id = ? AND task_id = ?", run.ID, task.ID).Find(&deps).Error; err != nil {
		return nil, err
	}
	targets := []TeamRoleReviewTarget{}
	for _, dep := range deps {
		var source model.TeamTask
		if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", dep.DependsOnID, run.ID).First(&source).Error; err != nil {
			return nil, err
		}
		if source.State != "handed_off" || !teamTaskCanReview(source, task) {
			continue
		}
		var submission model.TeamRoleSubmission
		if err := s.DB.WithContext(ctx).Where("task_id = ? AND state = ?", source.ID, "locally_committed").First(&submission).Error; err != nil {
			return nil, err
		}
		bundle, _, err := readTeamReviewSourceBundle(s.DB.WithContext(ctx), run, task, source)
		if err != nil {
			return nil, err
		}
		digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
		if err != nil || digest != submission.ResultDigest || digest != source.ResultDigest {
			return nil, teamProtocolError("team_evidence_invalid", 409, "review source does not match committed delivery")
		}
		facts, err := teamRoleFacts(s.DB.WithContext(ctx), source, *bundle)
		if err != nil {
			return nil, err
		}
		targets = append(targets, TeamRoleReviewTarget{SubmissionID: submission.ID, TaskID: source.ID, RoleKey: source.RoleKey, ResultDigest: digest, Result: json.RawMessage(submission.ResultJSON), AcceptanceIDs: bundle.AcceptanceIDs, Evidence: facts})
	}
	return targets, nil
}
