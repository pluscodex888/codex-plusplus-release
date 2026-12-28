package service

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FreezeRoleBundle is an internal coordinator boundary, not an HTTP operation.
// Its inputs must come from the accepted context/dependency/quote journals.
func (s TeamRunService) FreezeRoleBundle(ctx context.Context, owner TeamOwner, input TeamRoleBundleInput) (*TeamRoleBundle, error) {
	if input.Deadline <= time.Now().Unix() {
		return nil, teamProtocolError("team_role_quote_expired", 409, "role execution quote or deadline has expired")
	}
	run, err := s.Read(ctx, owner, input.Run.ID)
	if err != nil {
		return nil, err
	}
	var task model.TeamTask
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", input.Task.ID, run.ID).First(&task).Error; err != nil {
		return nil, err
	}
	var snapshot model.TeamExecutionSnapshot
	if err = s.DB.WithContext(ctx).Where("id = ?", run.ConfigSnapshotID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	input.Run, input.Task, input.Snapshot, input.Context = *run, task, snapshot, *receipt
	// Existing assignments retain their originally frozen policy even when the
	// rollout switch changes. Rebuild below still checks every original input.
	input.ExecutionLifetime = nil
	var frozen model.TeamRoleBundleRecord
	var original *TeamRoleBundle
	if e := s.DB.WithContext(ctx).Where("task_id = ? AND run_id = ?", task.ID, run.ID).First(&frozen).Error; e == nil {
		original, e = decodeTeamRoleBundle(frozen)
		if e != nil {
			return nil, e
		}
		input.ExecutionLifetime = original.ExecutionLifetime
	} else if !errors.Is(e, gorm.ErrRecordNotFound) {
		return nil, e
	} else if TeamRoleLifetimeEnabled() {
		input.ExecutionLifetime = &dto.TeamRoleLifetime{Schema: TeamRoleLifetimeSchema, HardDeadlineAt: input.Deadline}
	}
	// Preserve the original schema generation (including legacy absence) before
	// applying the byte budget and digest. All source inputs are still checked.
	bundle, err := buildRoleBundle(input, original)
	if err != nil {
		return nil, err
	}
	body, err := common.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.ID, run.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		if current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch || current.InputSnapshotID != run.InputSnapshotID || current.State != "running" {
			return teamProtocolError("team_run_conflict", 409, "run changed while preparing role inputs")
		}
		var existing model.TeamRoleBundleRecord
		e := tx.Where("task_id = ?", task.ID).First(&existing).Error
		if e == nil {
			if existing.Digest == bundle.Digest {
				if original != nil {
					bundle = original
				}
				return nil
			}
			return teamProtocolError("team_role_bundle_conflict", 409, "role inputs are already frozen")
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if e = tx.Where("id = ? AND state = ?", task.ID, "ready").First(&model.TeamTask{}).Error; e != nil {
			return teamProtocolError("team_task_not_ready", 409, "task is not ready for role inputs")
		}
		now := time.Now().Unix()
		// Gaps are durable ownership records even when the assistant is allowed
		// to accept the assignment with incomplete context.  This keeps the
		// coordinator responsible for filling them instead of silently dropping
		// them or bouncing the task between roles.
		for _, gap := range bundle.Gaps {
			if e = registerTeamGap(tx, current, task, gap, now); e != nil {
				return e
			}
		}
		if !bundle.Ready {
			if e = tx.Model(&model.TeamTask{}).Where("id = ? AND state = ?", task.ID, "ready").Updates(map[string]any{"state": "blocked", "next_action": "obtain_role_inputs", "waiting_reason": "required_role_inputs_missing", "next_check_at": now + 30}).Error; e != nil {
				return e
			}
			return appendTeamRunEvent(tx, &current, "task.inputs_missing", map[string]any{"task_id": task.ID, "gaps": bundle.Gaps})
		}
		row := model.TeamRoleBundleRecord{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, InputSnapshotID: receipt.ID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Digest: bundle.Digest, Content: model.TeamDocument(body), CreatedAt: now}
		if e = tx.Create(&row).Error; e != nil {
			return e
		}
		return appendTeamRunEvent(tx, &current, "task.inputs_frozen", map[string]any{"task_id": task.ID, "bundle_digest": bundle.Digest, "open_gap_count": len(bundle.Gaps)})
	})
	return bundle, err
}

func readTeamBundle(tx *gorm.DB, run model.TeamRun, task model.TeamTask) (*TeamRoleBundle, *model.TeamRoleBundleRecord, error) {
	var row model.TeamRoleBundleRecord
	if err := tx.Where("task_id = ? AND run_id = ?", task.ID, run.ID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, teamProtocolError("team_role_inputs_missing", 409, "role execution inputs are not ready")
		}
		return nil, nil, err
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, nil, err
	}
	// A sibling's accepted handoff advances the current receipt without changing
	// this assignment. Keep its original immutable inputs; amendments fence them
	// through the run version and worker epoch instead.
	if row.RunVersion != run.Version || row.WorkerEpoch != run.WorkerEpoch || bundle.TaskID != task.ID || bundle.RunID != run.ID {
		return nil, nil, teamProtocolError("team_role_bundle_conflict", 409, "frozen role inputs are invalid")
	}
	return bundle, &row, nil
}

func decodeTeamRoleBundle(row model.TeamRoleBundleRecord) (*TeamRoleBundle, error) {
	var bundle TeamRoleBundle
	if common.DecodeJsonStrict([]byte(row.Content), &bundle) != nil || bundle.TaskID != row.TaskID || bundle.RunID != row.RunID || bundle.InputSnapshotID != row.InputSnapshotID || !bundle.Ready || bundle.Digest != row.Digest {
		return nil, teamProtocolError("team_role_bundle_conflict", 409, "frozen role inputs are invalid")
	}
	digest := bundle.Digest
	bundle.Digest = ""
	body, err := common.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	actual, err := TeamJSONDigest(body)
	bundle.Digest = digest
	if err != nil || actual != digest {
		return nil, teamProtocolError("team_role_bundle_conflict", 409, "frozen role input digest does not match")
	}
	if err := validateTeamRoleLifetime(bundle); err != nil {
		return nil, err
	}
	return &bundle, nil
}

func registerTeamGap(tx *gorm.DB, run model.TeamRun, task model.TeamTask, gap TeamRegisteredGap, now int64) error {
	evidence, err := common.Marshal(gap.Evidence)
	if err != nil {
		return err
	}
	row := model.TeamGap{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, GapKey: gap.GapKey, Kind: gap.Kind, MissingItem: model.TeamDocument(gap.MissingItem), Impact: model.TeamDocument(gap.Impact), CoordinatorRole: model.TeamRoleAssistant, ResolutionOwner: gap.ResolutionOwner, AcceptanceOwner: task.AcceptanceOwner, NextAction: model.TeamDocument(gap.NextAction), ResumeCondition: model.TeamDocument(gap.ResumeCondition), EvidenceJSON: model.TeamDocument(evidence), State: "open", NextCheckAt: now + 30, CreatedAt: now, UpdatedAt: now}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "task_id"}, {Name: "gap_key"}}, DoNothing: true}).Create(&row).Error
}

type TeamRoleSubmitRequest struct {
	Action             string          `json:"action,omitempty"`
	ReviewTaskID       string          `json:"review_task_id,omitempty"`
	SourceDesignPolicy string          `json:"source_design_policy,omitempty"`
	GrantID            string          `json:"grant_id"`
	GrantToken         string          `json:"grant_token"`
	ClientInstanceID   string          `json:"client_instance_id"`
	ModelStepID        string          `json:"model_step_id"`
	Result             json.RawMessage `json:"result"`
}

// An expired execution lease does not discard an already completed response.
// This check only collects reports; it never authorizes a new model/tool send.
func validateTeamReportGrantTx(tx *gorm.DB, owner TeamOwner, grantID, token, clientID string) (*model.TeamGrant, *model.TeamRun, *model.TeamTask, error) {
	denied := teamProtocolError("team_grant_denied", 409, "role result does not match the current assignment")
	var grant model.TeamGrant
	if err := tx.Where("id = ?", grantID).First(&grant).Error; err != nil {
		return nil, nil, nil, denied
	}
	hash := TeamBytesDigest([]byte(token))
	if subtle.ConstantTimeCompare([]byte(hash), []byte(grant.TokenHash)) != 1 {
		return nil, nil, nil, denied
	}
	var run model.TeamRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND client_instance_id = ?", grant.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID), clientID).First(&run).Error; err != nil {
		return nil, nil, nil, denied
	}
	stoppedSide := run.WorkstreamKind == "intake" && run.ParentRunID != "" && run.State == "needs_rebase"
	grant = model.TeamGrant{}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grantID, run.ID).First(&grant).Error; err != nil {
		return nil, nil, nil, denied
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(grant.TokenHash)) != 1 || grant.State != "active" && !(stoppedSide && grant.State == "revoked") || run.State != "running" && !stoppedSide || run.Version != grant.RunVersion || run.WorkerEpoch != grant.WorkerEpoch {
		return nil, nil, nil, denied
	}
	var task model.TeamTask
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grant.TaskID, run.ID).First(&task).Error; err != nil {
		return nil, nil, nil, denied
	}
	if task.State != "running" && task.State != "waiting_tool" && !(stoppedSide && task.State == "canceled") || task.WorkerEpoch != run.WorkerEpoch || stoppedSide && (task.RoleKey != model.TeamRoleAssistant || task.Purpose != teamAssistantSideTask) {
		return nil, nil, nil, denied
	}
	if grant.ReportCorrectionID != "" {
		bundle, _, err := readTeamBundle(tx, run, task)
		if err != nil {
			return nil, nil, nil, err
		}
		correction, err := readReportCorrectionScopeTx(tx, grant, run, task, *bundle, false)
		if err != nil {
			return nil, nil, nil, err
		}
		if correction != nil && correction.Kind == teamReviewCorrectionKind {
			return nil, nil, nil, reportCorrectionDenied()
		}
	}
	if _, err := readTeamRoleTransportRecoveryTx(tx, grant, run, task, false); err != nil {
		return nil, nil, nil, err
	}
	return &grant, &run, &task, nil
}

// A client forwards the role's report; the completed, billed model step must
// contain exactly that report. A client cannot manufacture a model terminal.
func teamStepContainsJSON(step model.TeamModelStep, raw []byte) bool {
	responseDigest, digestErr := TeamJSONDigest([]byte(step.ResponseJSON))
	if step.State != "completed" || digestErr != nil || responseDigest != step.ResponseDigest {
		return false
	}
	var response struct {
		Status string `json:"status"`
		Output []struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if common.Unmarshal([]byte(step.ResponseJSON), &response) != nil || response.Status != "completed" {
		return false
	}
	text := ""
	for _, item := range response.Output {
		if item.Type != "message" || item.Role != "assistant" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" {
				text += part.Text
			}
		}
	}
	report, err := extractTeamRoleReportJSON(text)
	if err != nil {
		return false
	}
	a, e1 := TeamJSONDigest(report)
	b, e2 := TeamJSONDigest(raw)
	return e1 == nil && e2 == nil && a == b
}

func teamRoleFacts(tx *gorm.DB, task model.TeamTask, bundle TeamRoleBundle) ([]TeamRoleEvidenceFact, error) {
	var contextSpec dto.TeamPlannedTask
	if len(task.Specification) > 0 {
		if err := common.Unmarshal([]byte(task.Specification), &contextSpec); err != nil {
			return nil, err
		}
	}
	var operations []model.TeamToolOperation
	if err := tx.Where("run_id = ? AND task_id = ?", task.RunID, task.ID).Find(&operations).Error; err != nil {
		return nil, err
	}
	facts := []TeamRoleEvidenceFact{}
	if task.Purpose == teamGoalPatrolTask {
		for _, input := range bundle.Inputs {
			if input.State == "loaded" && input.Source != "" && input.Digest == TeamBytesDigest([]byte(input.Body)) {
				facts = append(facts, TeamRoleEvidenceFact{TaskID: task.ID, InputSnapshotID: bundle.InputSnapshotID, Ref: input.Source, Source: "context_receipt", Version: input.Digest, Digest: input.Digest, Kind: "context", State: "completed"})
			}
		}
	}
	for _, op := range operations {
		if op.State == "admitted" || op.State == "unknown" {
			return nil, teamProtocolError("team_operations_pending", 409, "actual tool outcomes must be reconciled before handoff")
		}
		if op.State != "completed" && op.State != "failed" {
			continue
		}
		digest, err := TeamJSONDigest([]byte(op.ResultJSON))
		if err != nil || digest != op.ResultDigest {
			return nil, teamProtocolError("team_evidence_invalid", 409, "tool evidence digest does not match")
		}
		// This envelope is produced by the trusted client's actual execution
		// journal. A completed process alone does not declare test success.
		var evidence struct {
			TestOutcome   string   `json:"test_outcome"`
			AcceptanceIDs []string `json:"acceptance_ids"`
			Artifacts     []struct {
				Path   string `json:"path"`
				Digest string `json:"digest"`
				State  string `json:"state"`
			} `json:"artifacts"`
		}
		if err = common.Unmarshal([]byte(op.ResultJSON), &evidence); err != nil {
			return nil, err
		}
		fact := TeamRoleEvidenceFact{TaskID: task.ID, InputSnapshotID: bundle.InputSnapshotID, Ref: "operation:" + op.ID, Source: "tool_journal", Version: op.ResultDigest, Digest: op.ResultDigest, Kind: "tool_result", State: op.State, TestOutcome: evidence.TestOutcome, AcceptanceIDs: evidence.AcceptanceIDs}
		if isTeamImageOperation(op.ToolName) {
			fact.ImageFacts, err = validateTeamImageOperationResult(op, []byte(op.ResultJSON), op.State)
			if err != nil {
				return nil, err
			}
		}
		if op.ToolName == teamImageVerificationTool {
			fact.ImageVerification, err = validateTeamImageVerificationJournal(tx, op, []byte(op.ResultJSON), op.State)
			if err != nil {
				return nil, err
			}
			if op.VerificationBindingJSON != nil {
				fact.TestOutcome, fact.AcceptanceIDs, err = deriveTeamImageSelfTestEvidence(tx, task, bundle, op, fact.ImageVerification)
			} else {
				fact.TestOutcome, fact.AcceptanceIDs, err = deriveTeamImageVerificationAcceptance(tx, task, bundle, op, fact.ImageVerification)
			}
			if err != nil {
				return nil, err
			}
		}
		var contextArtifact *teamContextOutputArtifact
		if op.ToolName == teamVisualPixelTool {
			fact.VisualPixelComparison, err = validateTeamVisualPixelOperation(tx, op, []byte(op.ResultJSON), op.State)
			if err != nil {
				return nil, err
			}
			fact.TestOutcome, fact.AcceptanceIDs, err = deriveTeamVisualPixelAcceptance(tx, op, "")
			if err != nil {
				return nil, err
			}
		}
		if op.ToolName == teamVisualCompositionTool {
			fact.VisualComposition, err = validateTeamVisualCompositionOperation(tx, op, []byte(op.ResultJSON), op.State)
			if err != nil {
				return nil, err
			}
			// A composition measurement never supplies visual acceptance.
			fact.TestOutcome, fact.AcceptanceIDs = "", nil
		}
		if op.ToolName == teamRuntimeCandidateTool {
			fact.RuntimeCandidateCollection, err = validateTeamRuntimeCandidateOperation(tx, op, []byte(op.ResultJSON), op.State)
			if err != nil {
				return nil, err
			}
			fact.TestOutcome, fact.AcceptanceIDs = "", nil
		}
		if op.ToolName == teamRuntimePageCaptureTool {
			fact.RuntimePageCapture, err = validateTeamRuntimePageCaptureOperation(tx, op, []byte(op.ResultJSON), op.State)
			if err != nil {
				return nil, err
			}
			fact.TestOutcome, fact.AcceptanceIDs = "", nil
		}
		if op.ToolName == teamTaskFileTool {
			fact.TaskFileVerification = true
			if _, err = validateTeamTaskFileOperation(tx, op, []byte(op.ResultJSON), op.State); err != nil {
				return nil, err
			}
			fact.TestOutcome, fact.AcceptanceIDs, err = deriveTeamTaskFileAcceptance(tx, op, task.ID)
			if err != nil {
				return nil, err
			}
		}
		if op.ToolName == TeamCommandTestTool {
			fact.CommandTestVerification = true
			fact.TestOutcome, fact.AcceptanceIDs, err = deriveTeamCommandTestAcceptance(tx, op, task.ID)
			if err != nil {
				return nil, err
			}
		}
		if isTeamContextOutputTool(op.ToolName) && (op.RequestJSON != nil || len(contextSpec.ContextOutputs) > 0) {
			contextArtifact, err = validateTeamContextOutputOperation(tx, op, []byte(op.ResultJSON), op.State)
			if err != nil {
				return nil, err
			}
		}
		if contextArtifact == nil && op.ToolName == "create_file" && op.State == "completed" {
			contextArtifact, err = teamFixedCreatedArtifact(tx, op, task, bundle)
			if err != nil {
				return nil, err
			}
		}
		facts = append(facts, fact)
		if contextArtifact != nil {
			facts = append(facts, TeamRoleEvidenceFact{TaskID: task.ID, InputSnapshotID: bundle.InputSnapshotID, Ref: "artifact:" + op.ID + ":" + contextArtifact.Path, Source: "tool_journal", Version: op.ResultDigest, Digest: contextArtifact.Digest, Kind: "artifact", State: "completed"})
		}
		for _, artifact := range evidence.Artifacts {
			// A read/exec claim is not fixed-write provenance. Declared document
			// artifacts are emitted only by the authenticated narrow path above.
			if teamContextOutputPath(contextSpec, artifact.Path) != nil || contextArtifact != nil && contextArtifact.Path == artifact.Path {
				continue
			}
			if artifact.State != "completed" || artifact.Digest == "" || artifact.Path == "" {
				continue
			}
			if (op.ToolName == teamVisualCompositionTool || op.ToolName == teamRuntimePageCaptureTool) && op.State != "completed" {
				continue
			}
			facts = append(facts, TeamRoleEvidenceFact{TaskID: task.ID, InputSnapshotID: bundle.InputSnapshotID, Ref: "artifact:" + op.ID + ":" + artifact.Path, Source: "tool_journal", Version: op.ResultDigest, Digest: artifact.Digest, Kind: "artifact", State: artifact.State, ImageFacts: fact.ImageFacts, VisualComposition: fact.VisualComposition, RuntimePageCapture: fact.RuntimePageCapture})
		}
	}
	imageFacts, err := trustedTeamImageArtifacts(tx, task, bundle)
	if err != nil {
		return nil, err
	}
	facts = append(facts, imageFacts...)
	return facts, nil
}

func (s TeamRunService) SubmitRoleResult(ctx context.Context, owner TeamOwner, runID string, request TeamRoleSubmitRequest) (*model.TeamHandoffCandidate, error) {
	result, err := DecodeTeamRoleResult(request.Result)
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest(request.Result)
	if err != nil {
		return nil, err
	}
	originalRun, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if originalRun.ClientInstanceID != request.ClientInstanceID {
		return nil, teamProtocolError("team_grant_denied", 409, "role result belongs to another client")
	}
	if candidate, handled, flowErr := s.trySubmitTeamFlowResult(ctx, owner, *originalRun, request, result); handled {
		return candidate, flowErr
	}
	// Completed reports remain idempotent after their grant was revoked at
	// handoff. Authenticate the owner/client before this recovery lookup.
	var prior model.TeamRoleSubmission
	priorErr := s.DB.WithContext(ctx).Where("task_id = ? AND run_id = ?", result.TaskID, runID).First(&prior).Error
	if priorErr == nil {
		if prior.ResultDigest != digest || prior.ModelStepID != request.ModelStepID {
			return nil, teamProtocolError("team_role_result_conflict", 409, "role already submitted different results")
		}
		var stored model.TeamHandoffCandidate
		err = s.DB.WithContext(ctx).Where("id = ?", prior.CandidateID).First(&stored).Error
		return &stored, err
	}
	if !errors.Is(priorErr, gorm.ErrRecordNotFound) {
		return nil, priorErr
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, result.TaskID)
	if err != nil {
		return nil, err
	}
	var step model.TeamModelStep
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", request.ModelStepID, runID, result.TaskID, request.GrantID).First(&step).Error; err != nil {
		return nil, err
	}
	if err = validateTeamRoleTerminal(s.DB.WithContext(ctx), prepared.Run, prepared.Task, prepared.Bundle, step, request.Result); err != nil {
		return nil, err
	}
	versions, err := teamEvidenceVersions(s.DB.WithContext(ctx), result.TaskID)
	if err != nil {
		return nil, err
	}
	facts, err := teamRoleFacts(s.DB.WithContext(ctx), prepared.Task, prepared.Bundle)
	if err != nil {
		return nil, err
	}
	acceptedFacts, acceptedEvidenceDigest, err := teamAssistantAcceptedReportEvidence(s.DB.WithContext(ctx), prepared.Task, prepared.Bundle)
	if err != nil {
		return nil, err
	}
	facts = append(facts, acceptedFacts...)
	var snapshot model.TeamExecutionSnapshot
	if err = s.DB.WithContext(ctx).Where("id = ? AND team_id = ? AND user_id = ?", prepared.Run.ConfigSnapshotID, prepared.Run.TeamID, owner.UserID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != prepared.Run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil || config.SchemaVersion != 1 || config.TeamID != prepared.Run.TeamID || config.TemplateRevision != snapshot.TemplateRevision || config.ExecutionConfigRevision != snapshot.ExecutionConfigRevision {
		return nil, model.ErrTeamSnapshotInvalid
	}
	validation, err := validateTeamRoleResultForTemplate(prepared.Bundle, result, facts, config.TemplateKey)
	if err != nil {
		return nil, err
	}
	if prepared.Task.Purpose == teamAssistantSideTask {
		return s.commitTeamAssistantSideResult(ctx, owner, request, prepared, step, result, digest, versions, validation)
	}
	validationBody, err := common.Marshal(validation)
	if err != nil {
		return nil, err
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, prepared.Run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	var envelope dto.TeamContextEnvelope
	if err = common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope); err != nil {
		return nil, err
	}
	var candidate model.TeamHandoffCandidate
	patrolAudit, err := makeTeamPatrolHandoffAudit(prepared.Task, step, result, digest)
	if err != nil {
		return nil, err
	}
	candidate, err = makeTeamRoleCandidate(prepared.Run, prepared.Task, *receipt, envelope, result, digest, patrolAudit)
	if err != nil {
		return nil, err
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND client_instance_id = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID), request.ClientInstanceID).First(&run).Error; e != nil {
			return e
		}
		var existing model.TeamRoleSubmission
		e := tx.Where("task_id = ? AND run_id = ?", result.TaskID, runID).First(&existing).Error
		if e == nil {
			if existing.ResultDigest != digest || existing.ModelStepID != request.ModelStepID {
				return teamProtocolError("team_role_result_conflict", 409, "role already submitted different results")
			}
			return tx.Where("id = ?", existing.CandidateID).First(&candidate).Error
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		grant, current, task, e := validateTeamReportGrantTx(tx, owner, request.GrantID, request.GrantToken, request.ClientInstanceID)
		if e != nil {
			return e
		}
		if current.ID != runID || task.ID != result.TaskID {
			return teamProtocolError("team_role_result_invalid", 409, "role report belongs to another assignment")
		}
		if successor, e := readReportSuccessorTx(tx, *grant, *current, *task, false); e != nil {
			return e
		} else if successor != nil && (successor.State != "consumed" || successor.FirstModelStepID != request.ModelStepID || step.GrantID != grant.ID) {
			return reportSuccessorDenied()
		}
		if e = prepared.ValidateLocked(tx, run, *task); e != nil {
			return e
		}
		if e = validateTeamVisualTaskResultTx(tx, run, *task, grant.ID); e != nil {
			return e
		}
		if e = validateTeamCompletedStep(tx, step); e != nil {
			return e
		}
		if task.RoleKey == model.TeamRoleArt {
			var currentStep model.TeamModelStep
			if e = tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", step.ID, run.ID, task.ID, grant.ID).First(&currentStep).Error; e != nil {
				return e
			}
			if e = validateTeamRoleTerminal(tx, run, *task, prepared.Bundle, currentStep, request.Result); e != nil {
				return e
			}
		}
		if e = validateTeamEvidenceVersions(tx, task.ID, versions); e != nil {
			return e
		}
		_, currentAcceptedDigest, e := teamAssistantAcceptedReportEvidence(tx, *task, prepared.Bundle)
		if e != nil {
			return e
		}
		if currentAcceptedDigest != acceptedEvidenceDigest {
			return teamProtocolError("team_accepted_report_evidence_invalid", 409, "accepted review evidence changed before final report")
		}
		var pending int64
		if e = teamOrdinarySteps(tx, run).Where("run_id = ? AND state IN ?", runID, []string{"reserved", "sent", "unknown"}).Count(&pending).Error; e != nil {
			return e
		}
		if pending > 0 {
			return teamProtocolError("team_operations_pending", 409, "model calls must be reconciled before handoff")
		}
		registry, documentGaps, e := prepareTeamDocumentRegistry(tx, owner, run, *task, prepared.Bundle, result, digest, envelope)
		if e != nil {
			return e
		}
		if len(registry) > 0 {
			candidate, e = makeTeamRoleCandidate(run, *task, *receipt, envelope, result, digest, patrolAudit, registry)
			if e != nil {
				return e
			}
		}
		if len(documentGaps) > 0 {
			retained := append([]TeamRegisteredGap{}, documentGaps...)
			for _, gap := range validation.Gaps {
				serverOwned := false
				for _, documentGap := range documentGaps {
					serverOwned = serverOwned || gap.GapKey == documentGap.GapKey
				}
				if !serverOwned {
					retained = append(retained, gap)
				}
			}
			validation.Gaps = retained
			validationBody, e = common.Marshal(validation)
			if e != nil {
				return e
			}
		}
		if e = commitTeamPatrolRoleResultTx(tx, &run, *task, request, result); e != nil {
			return e
		}
		now := time.Now().Unix()
		for _, gap := range validation.Gaps {
			if e = registerTeamGap(tx, run, *task, gap, now); e != nil {
				return e
			}
		}
		if e = registerTeamRemainingWork(tx, run, *task, result, validation, now); e != nil {
			return e
		}
		validationBody, e = common.Marshal(validation)
		if e != nil {
			return e
		}
		if e = tx.Create(&candidate).Error; e != nil {
			return e
		}
		submission := model.TeamRoleSubmission{ID: common.GetUUID(), RunID: runID, TaskID: task.ID, BundleID: prepared.Record.ID, ModelStepID: step.ID, ResultDigest: digest, ResultJSON: model.TeamDocument(request.Result), ValidationJSON: model.TeamDocument(validationBody), CandidateID: candidate.ID, State: "proposed", CreatedAt: now, UpdatedAt: now}
		if e = tx.Create(&submission).Error; e != nil {
			return e
		}
		if e = tx.Model(&model.TeamTask{}).Where("id = ?", task.ID).Updates(map[string]any{"state": "awaiting_client_commit", "result_json": string(request.Result), "result_digest": digest, "next_action": "commit_role_handoff", "waiting_reason": "local_commit_required", "updated_at": now}).Error; e != nil {
			return e
		}
		if e = tx.Model(&model.TeamGrant{}).Where("id = ?", grant.ID).Update("state", "revoked").Error; e != nil {
			return e
		}
		return appendTeamRunEvent(tx, &run, "handoff.proposed", map[string]any{"candidate_id": candidate.ID, "kind": "role_result", "task_id": task.ID, "submission_id": submission.ID})
	})
	return &candidate, err
}

func makeTeamRoleCandidate(run model.TeamRun, task model.TeamTask, receipt model.TeamContextReceipt, envelope dto.TeamContextEnvelope, result dto.TeamRoleResult, digest string, patrolAudit *teamPatrolHandoffAudit, registry ...json.RawMessage) (model.TeamHandoffCandidate, error) {
	candidate := model.TeamHandoffCandidate{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, Kind: "role_result", RunVersion: run.Version, BaseReceiptID: receipt.ID, BaseFileDigest: envelope.Handoff.FileDigest, CommitID: common.GetUUID(), State: "proposed", CreatedAt: time.Now().Unix()}
	if envelope.Handoff.Revision >= 9007199254740991 {
		return candidate, teamProtocolError("team_context_invalid", 409, "handoff revision must start a new epoch")
	}
	var handoff map[string]json.RawMessage
	if err := common.Unmarshal([]byte(envelope.Handoff.Content), &handoff); err != nil {
		return candidate, err
	}
	if len(registry) > 0 && len(registry[0]) > 0 {
		if _, err := parseTeamContextDocumentRegistry(registry[0]); err != nil {
			return candidate, err
		}
		handoff["document_registry"] = registry[0]
	}
	var deliveries map[string]json.RawMessage
	if raw, ok := handoff["deliveries"]; ok {
		if err := common.Unmarshal(raw, &deliveries); err != nil {
			return candidate, err
		}
	}
	if deliveries == nil {
		deliveries = map[string]json.RawMessage{}
	}
	deliveryState := "awaiting_semantic_acceptance"
	if patrolAudit != nil {
		// The local document records an evaluation, not a deliverable waiting
		// for another model's semantic review. Its write receipt is separate.
		deliveryState = "evaluation_recorded"
	}
	row, err := common.Marshal(map[string]any{"task_id": task.ID, "result_digest": digest, "result": result, "execution_owner": task.RoleKey, "acceptance_owner": task.AcceptanceOwner, "state": deliveryState})
	if err != nil {
		return candidate, err
	}
	deliveries[task.TaskKey] = row
	handoff["deliveries"], err = common.Marshal(deliveries)
	if err != nil {
		return candidate, err
	}
	if patrolAudit != nil {
		var audits map[string]json.RawMessage
		if raw, exists := handoff["goal_patrol_audits"]; exists {
			if common.Unmarshal(raw, &audits) != nil || audits == nil {
				return candidate, teamProtocolError("team_patrol_result_conflict", 409, "existing goal audit document is invalid")
			}
		}
		if audits == nil {
			audits = map[string]json.RawMessage{}
		}
		if _, exists := audits[patrolAudit.Evaluation.ReportID]; exists {
			return candidate, teamProtocolError("team_patrol_result_conflict", 409, "goal document already contains this patrol")
		}
		audits[patrolAudit.Evaluation.ReportID], err = common.Marshal(patrolAudit)
		if err != nil {
			return candidate, err
		}
		handoff["goal_patrol_audits"], err = common.Marshal(audits)
		if err != nil {
			return candidate, err
		}
	}
	if task.Purpose == teamInitialDecomposition && result.DecompositionBaseline != nil {
		// Keep the complete candidate in the handoff so the client can persist
		// and acknowledge the exact blueprint bytes before dependent work is
		// planned. The server still treats state=candidate as unconfirmed.
		handoff["decomposition_baseline"], err = common.Marshal(result.DecompositionBaseline)
		if err != nil {
			return candidate, err
		}
	}
	handoff["revision"], _ = common.Marshal(envelope.Handoff.Revision + 1)
	handoff["last_commit_id"], _ = common.Marshal(candidate.CommitID)
	handoff["parent_digest"], _ = common.Marshal(envelope.Handoff.PayloadDigest)
	delete(handoff, "payload_digest")
	content, err := common.Marshal(handoff)
	if err != nil {
		return candidate, err
	}
	candidate.PayloadDigest, err = TeamHandoffDigest(content)
	if err != nil {
		return candidate, err
	}
	handoff["payload_digest"], _ = common.Marshal(candidate.PayloadDigest)
	content, err = common.Marshal(handoff)
	if err != nil {
		return candidate, err
	}
	candidate.Content, candidate.FileDigest = model.TeamDocument(content), TeamBytesDigest(content)
	if len(content) > dto.TeamContextByteBudget {
		return candidate, teamProtocolError("team_handoff_too_large", 413, "complete handoff exceeds the byte budget")
	}
	return candidate, nil
}

func (s TeamRunService) AcceptHandoff(ctx context.Context, owner TeamOwner, runID, candidateID, commitID, receiptID string) error {
	if _, err := s.Read(ctx, owner, runID); err != nil {
		return err
	}
	var candidate model.TeamHandoffCandidate
	if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", candidateID, runID).First(&candidate).Error; err != nil {
		return err
	}
	if candidate.Kind == teamFlowHandoffKind {
		return s.acceptTeamFlowHandoff(ctx, owner, candidate, commitID, receiptID)
	}
	if candidate.Kind == "plan" {
		return s.AcceptPlan(ctx, owner, runID, candidateID, commitID, receiptID)
	}
	if candidate.Kind != "role_result" && candidate.Kind != "project_result" || candidate.CommitID != commitID {
		return teamProtocolError("team_handoff_conflict", 409, "handoff commit does not match the candidate")
	}
	if candidate.State == "accepted" && candidate.CommittedReceiptID == receiptID {
		return nil
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, receiptID)
	if err != nil {
		return err
	}
	base, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, candidate.BaseReceiptID)
	if err != nil {
		return err
	}
	var envelope, original dto.TeamContextEnvelope
	if common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || common.Unmarshal([]byte(base.EnvelopeJSON), &original) != nil {
		return teamProtocolError("team_handoff_conflict", 409, "handoff context is invalid")
	}
	supplement, err := validateTeamHandoffHistorySupplement(s.DB.WithContext(ctx), candidate, original, envelope)
	if err != nil {
		return err
	}
	if err = validateTeamHandoffCommit(candidate, *receipt, *base, envelope, original, supplement); err != nil {
		return err
	}
	if candidate.Kind == "project_result" {
		if err = s.verifyProjectCommittedHistory(ctx, runID, envelope.History.Items); err != nil {
			return err
		}
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error; e != nil {
			return e
		}
		var current model.TeamHandoffCandidate
		if e := tx.Where("id = ? AND run_id = ?", candidateID, runID).First(&current).Error; e != nil {
			return e
		}
		if current.State == "accepted" && current.CommittedReceiptID == receiptID {
			return nil
		}
		if current.State != "proposed" || run.Version != candidate.RunVersion || run.State != "running" || run.InputSnapshotID != candidate.BaseReceiptID {
			return teamProtocolError("team_handoff_conflict", 409, "run changed before role handoff commit")
		}
		if e := tx.Where("id = ? AND latest_receipt_id = ?", run.BindingID, receiptID).First(&model.TeamWorkspaceBinding{}).Error; e != nil {
			return teamProtocolError("team_context_conflict", 409, "context changed after local commit")
		}
		if candidate.Kind == "project_result" {
			if supplement {
				if _, e := validateTeamHandoffHistorySupplement(tx, candidate, original, envelope); e != nil {
					return e
				}
			}
			return acceptTeamProjectCompletion(tx, &run, candidate, receiptID)
		}
		var task model.TeamTask
		if e := tx.Where("id = ? AND run_id = ? AND state = ?", candidate.TaskID, runID, "awaiting_client_commit").First(&task).Error; e != nil {
			return e
		}
		if e := installTeamVisualProtectionsTx(tx, run, task, candidate, receiptID, envelope); e != nil {
			return e
		}
		var taskSpec dto.TeamPlannedTask
		if common.Unmarshal([]byte(task.Specification), &taskSpec) != nil {
			return teamVisualProtectionInvalid()
		}
		if taskSpec.Purpose == teamDesignDocumentPurpose {
			if _, _, e := validateTeamDesignHandoffTx(tx, run, task, candidate, envelope); e != nil {
				return e
			}
		}
		if len(taskSpec.VisualDesignRefs) > 0 {
			var submitted model.TeamRoleSubmission
			if e := tx.Where("candidate_id = ? AND run_id = ? AND task_id = ?", candidate.ID, run.ID, task.ID).First(&submitted).Error; e != nil {
				return e
			}
			var step model.TeamModelStep
			if e := tx.Where("id = ? AND run_id = ? AND task_id = ?", submitted.ModelStepID, run.ID, task.ID).First(&step).Error; e != nil {
				return e
			}
			committedRun := run
			committedRun.InputSnapshotID = receiptID
			if e := validateTeamVisualTaskResultTx(tx, committedRun, task, step.GrantID); e != nil {
				return e
			}
		}
		open, e := blockingTeamDeliveryGaps(tx, run, task, "")
		if e != nil {
			return e
		}
		task.State, task.NextAction, task.WaitingReason = "handed_off", "obtain_semantic_acceptance", "semantic_acceptance_required"
		patrol := task.Purpose == teamGoalPatrolTask
		submissionState := "locally_committed"
		if patrol {
			if e := acceptTeamPatrolDocumentTx(tx, run, task, candidate, receiptID); e != nil {
				return e
			}
			// Only the first accepted document ACK creates an ordinary chance.
			// The accepted-candidate replay return above must never rearm it.
			run.PatrolOrdinaryYieldPending = true
			task.State, task.NextAction, task.WaitingReason = "succeeded", "none", ""
			submissionState = "accepted"
		} else if open > 0 {
			task.State, task.NextAction, task.WaitingReason = "blocked", "resolve_assigned_gaps", "open_gaps"
		}
		task.UpdatedAt, task.NextCheckAt = time.Now().Unix(), time.Now().Unix()+30
		if e := tx.Save(&task).Error; e != nil {
			return e
		}
		if patrol {
			if e := succeedTeamTaskDispatchTx(tx, run, task.ID, map[string]any{"candidate_id": candidateID, "context_receipt_id": receiptID, "patrol_document_committed": true}); e != nil {
				return e
			}
		}
		if e := tx.Model(&model.TeamRoleSubmission{}).Where("candidate_id = ? AND state = ?", candidateID, "proposed").Updates(map[string]any{"state": submissionState, "updated_at": time.Now().Unix()}).Error; e != nil {
			return e
		}
		if e := tx.Model(&current).Updates(map[string]any{"state": "accepted", "committed_receipt_id": receiptID}).Error; e != nil {
			return e
		}
		if e := recordTeamTaskQualifyingResultTx(tx, run, task); e != nil {
			return e
		}
		run.InputSnapshotID, run.UpdatedAt = receiptID, time.Now().Unix()
		if e := tx.Save(&run).Error; e != nil {
			return e
		}
		// Review tasks can inspect a locally committed delivery before declaring
		// the source successful. Other dependent work still waits for acceptance.
		if open == 0 && !patrol {
			if e := readyTeamReviewTasks(tx, run, task, teamTaskReadySource{Kind: "local_handoff", ID: candidateID, TaskID: task.ID, ReceiptID: receiptID}); e != nil {
				return e
			}
		}
		if e := queueTeamContextContinuationTx(tx, &run, candidate, original, envelope); e != nil {
			return e
		}
		payload := map[string]any{"task_id": task.ID, "candidate_id": candidateID, "context_receipt_id": receiptID, "semantic_accepted": false}
		if patrol {
			payload["patrol_document_committed"] = true
		}
		return appendTeamRunEvent(tx, &run, "handoff.locally_committed", payload)
	})
}

func readyTeamReviewTasks(tx *gorm.DB, run model.TeamRun, source model.TeamTask, origins ...teamTaskReadySource) error {
	origin := teamTaskReadySource{Kind: "continued_local_handoff", ID: source.ID, TaskID: source.ID, ReceiptID: run.InputSnapshotID}
	if len(origins) > 0 {
		origin = origins[0]
	}
	var dependents []model.TeamTask
	if err := tx.Where("run_id = ? AND plan_version = ? AND state = ? AND role_key = ?", run.ID, run.Version, "pending", source.AcceptanceOwner).Find(&dependents).Error; err != nil {
		return err
	}
	for _, task := range dependents {
		var deps []model.TeamTaskDependency
		if err := tx.Where("task_id = ? AND run_id = ?", task.ID, run.ID).Find(&deps).Error; err != nil {
			return err
		}
		found, ready := false, true
		for _, dep := range deps {
			var upstream model.TeamTask
			if err := tx.Where("id = ? AND run_id = ?", dep.DependsOnID, run.ID).First(&upstream).Error; err != nil {
				return err
			}
			found = found || upstream.ID == source.ID
			if upstream.State != "succeeded" && !(upstream.State == "handed_off" && teamTaskCanReview(upstream, task)) {
				ready = false
			}
		}
		if found && ready {
			if err := tx.Model(&task).Updates(map[string]any{"state": "ready", "next_action": "prepare_role_inputs", "waiting_reason": ""}).Error; err != nil {
				return err
			}
			task.State = "ready"
			if err := recordTeamTaskReadyTx(tx, run, task, origin); err != nil {
				return err
			}
		}
	}
	return nil
}

type TeamReviewDecision struct {
	SubmissionID     string                `json:"submission_id"`
	ResultDigest     string                `json:"result_digest"`
	Decision         string                `json:"decision"`
	EvidenceRefs     []string              `json:"evidence_refs"`
	Reason           string                `json:"reason"`
	CriterionReviews []TeamCriterionReview `json:"criterion_reviews,omitempty"`
}

type TeamCriterionReview struct {
	AcceptanceID   string                        `json:"acceptance_id"`
	Verdict        string                        `json:"verdict"`
	Reason         string                        `json:"reason"`
	EvidenceRefs   []string                      `json:"evidence_refs"`
	DesignEvidence []TeamCriterionDesignEvidence `json:"design_evidence"`
}

type TeamCriterionDesignEvidence struct {
	InputRef           string   `json:"input_ref"`
	InputSHA256        string   `json:"input_sha256"`
	SourceEvidenceRefs []string `json:"source_evidence_refs"`
	Assessment         string   `json:"assessment"`
}

// Semantic acceptance is an independently executed role decision, not an ACK
// or a model's claim about its own deliverables. It leaves project finalization
// to the coordinator's complete quality/budget/unknown-operation gates.
func (s TeamRunService) AcceptRoleReview(ctx context.Context, owner TeamOwner, runID, reviewTaskID, stepID string, raw []byte) error {
	return s.acceptRoleReviewWithSourceDesignPolicy(ctx, owner, runID, reviewTaskID, stepID, raw, "")
}

// The compatibility policy is outside the immutable model decision. It selects
// a fully revalidated evidence contract; it cannot supply evidence or authority.
func (s TeamRunService) AcceptRoleReviewWithSourceDesignPolicy(ctx context.Context, owner TeamOwner, runID, reviewTaskID, stepID string, raw []byte, policy string) error {
	if policy != "" && policy != TeamSourceDesignConsumptionV2 {
		return teamSourceAcceptanceInvalid()
	}
	return s.acceptRoleReviewWithSourceDesignPolicy(ctx, owner, runID, reviewTaskID, stepID, raw, policy)
}

func (s TeamRunService) acceptRoleReviewWithSourceDesignPolicy(ctx context.Context, owner TeamOwner, runID, reviewTaskID, stepID string, raw []byte, policy string) error {
	var decision TeamReviewDecision
	if len(raw) > dto.TeamContextByteBudget || common.DecodeJsonStrict(raw, &decision) != nil || decision.Reason == "" || len(decision.EvidenceRefs) == 0 || decision.Decision != "accept" && decision.Decision != "needs_revision" {
		return teamProtocolError("team_review_invalid", 422, "invalid independent role review")
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil {
		return err
	}
	if _, err = s.Read(ctx, owner, runID); err != nil {
		return err
	}
	var preparedSubmission model.TeamRoleSubmission
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", decision.SubmissionID, runID).First(&preparedSubmission).Error; err != nil {
		return err
	}
	var previousReview model.TeamSemanticAcceptance
	priorErr := s.DB.WithContext(ctx).Where("submission_id = ?", preparedSubmission.ID).First(&previousReview).Error
	if priorErr == nil {
		if previousReview.DecisionDigest == digest && previousReview.ModelStepID == stepID {
			return nil
		}
		return teamProtocolError("team_review_conflict", 409, "submission already has a different review")
	}
	if !errors.Is(priorErr, gorm.ErrRecordNotFound) {
		return priorErr
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, reviewTaskID)
	if err != nil {
		return err
	}
	var step model.TeamModelStep
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND task_id = ?", stepID, runID, reviewTaskID).First(&step).Error; err != nil {
		return err
	}
	if !teamStepContainsJSON(step, raw) {
		return teamProtocolError("team_role_terminal_required", 409, "review requires its complete model response")
	}
	if err = validateReviewCorrectionOutput(s.DB.WithContext(ctx), prepared.Run, prepared.Task, step, decision, policy); err != nil {
		return err
	}
	versions, err := teamEvidenceVersions(s.DB.WithContext(ctx), reviewTaskID)
	if err != nil {
		return err
	}
	facts, err := teamRoleFacts(s.DB.WithContext(ctx), prepared.Task, prepared.Bundle)
	if err != nil {
		return err
	}
	var sourceInputs model.TeamRoleBundleRecord
	if err = s.DB.WithContext(ctx).Where("task_id = ? AND run_id = ?", preparedSubmission.TaskID, runID).First(&sourceInputs).Error; err != nil {
		return err
	}
	sourceBundle, err := decodeTeamRoleBundle(sourceInputs)
	if err != nil {
		return err
	}
	var sourceTask model.TeamTask
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", preparedSubmission.TaskID, runID).First(&sourceTask).Error; err != nil {
		return err
	}
	if sourceTask.PlanVersion != prepared.Task.PlanVersion {
		currentRun, e := s.Read(ctx, owner, runID)
		if e != nil {
			return e
		}
		if _, _, e = readTeamReviewSourceBundle(s.DB.WithContext(ctx), *currentRun, prepared.Task, sourceTask); e != nil {
			return e
		}
	}
	var sourceVersions []teamToolEvidenceVersion
	designIntake := sourceTask.Purpose == teamDesignDocumentPurpose
	// The coordinator audits the independent tester's actual journal. It must
	// not execute those tests again merely to manufacture its own evidence IDs.
	if designIntake || prepared.Task.RoleKey == model.TeamRoleAssistant && sourceTask.RoleKey == model.TeamRoleRegressionTesting {
		sourceVersions, err = teamEvidenceVersions(s.DB.WithContext(ctx), sourceTask.ID)
		if err != nil {
			return err
		}
		sourceFacts, e := teamRoleFacts(s.DB.WithContext(ctx), sourceTask, *sourceBundle)
		if e != nil {
			return e
		}
		facts = append(facts, sourceFacts...)
	}
	var reviewSpec dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(prepared.Task.Specification), &reviewSpec) != nil {
		return teamSourceAcceptanceInvalid()
	}
	mappedSource := len(teamSourceRulesFor(reviewSpec, sourceTask.ID)) > 0
	if mappedSource {
		if _, err = validateTeamSourceAcceptanceReviewPolicy(s.DB.WithContext(ctx), prepared.Run, prepared.Task, sourceTask, prepared.Bundle, preparedSubmission, decision, stepID, policy); err != nil {
			return err
		}
	} else if policy != "" {
		return teamSourceAcceptanceInvalid()
	} else if len(decision.CriterionReviews) > 0 {
		return teamSourceAcceptanceInvalid()
	} else if designIntake {
		if err = validateTeamDesignReview(s.DB.WithContext(ctx), prepared.Run, prepared.Task, sourceTask, prepared.Bundle, decision); err != nil {
			return err
		}
	} else {
		pixelFilter, err := prepareTeamVisualPixelAcceptanceFilter(sourceTask)
		if err != nil {
			return err
		}
		actual := map[string]TeamRoleEvidenceFact{}
		for _, fact := range facts {
			fact, err = teamTaskFileFactForTarget(s.DB.WithContext(ctx), fact, sourceTask.ID)
			if err != nil {
				return err
			}
			fact, err = teamCommandTestFactForTarget(s.DB.WithContext(ctx), fact, sourceTask.ID)
			if err != nil {
				return err
			}
			fact, err = pixelFilter.factForTarget(s.DB.WithContext(ctx), fact)
			if err != nil {
				return err
			}
			if teamImageSelfEvidence(fact.ImageVerification) {
				continue
			}
			if fact.Kind == "tool_result" && (fact.State == "completed" || fact.State == "failed") && (fact.TestOutcome == "pass" || fact.TestOutcome == "fail") {
				actual[fact.Ref] = fact
			}
		}
		covered := map[string]bool{}
		for _, ref := range decision.EvidenceRefs {
			fact, ok := actual[ref]
			if !ok || decision.Decision == "accept" && (fact.TestOutcome != "pass" || fact.State != "completed") {
				return teamProtocolError("team_role_evidence_required", 422, "acceptance requires matching actual verification evidence")
			}
			for _, id := range fact.AcceptanceIDs {
				covered[id] = true
			}
		}
		if decision.Decision == "accept" {
			for _, id := range sourceBundle.AcceptanceIDs {
				if !covered[id] {
					return teamProtocolError("team_role_evidence_required", 422, "required acceptance criterion was not verified")
				}
			}
		}
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error; e != nil {
			return e
		}
		var submission model.TeamRoleSubmission
		if e := tx.Where("id = ? AND run_id = ?", decision.SubmissionID, runID).First(&submission).Error; e != nil {
			return e
		}
		var previous model.TeamSemanticAcceptance
		e := tx.Where("submission_id = ?", submission.ID).First(&previous).Error
		if e == nil {
			if previous.DecisionDigest == digest && previous.ModelStepID == stepID {
				return nil
			}
			return teamProtocolError("team_review_conflict", 409, "submission already has a different review")
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var source, review model.TeamTask
		if e = tx.Where("id = ? AND run_id = ?", submission.TaskID, runID).First(&source).Error; e != nil {
			return e
		}
		if e = tx.Where("id = ? AND run_id = ?", reviewTaskID, runID).First(&review).Error; e != nil {
			return e
		}
		if run.State != "running" || source.ID == review.ID || !teamTaskCanReview(source, review) || review.State != "running" || review.PlanVersion != run.Version || source.State != "handed_off" || submission.State != "locally_committed" || submission.ResultDigest != decision.ResultDigest {
			return teamProtocolError("team_review_invalid", 409, "review does not match current acceptance responsibility")
		}
		if source.PlanVersion != run.Version {
			if _, _, e = readTeamReviewSourceBundle(tx, run, review, source); e != nil {
				return e
			}
		}
		if submission.TaskID != preparedSubmission.TaskID || submission.ResultDigest != preparedSubmission.ResultDigest {
			return teamProtocolError("team_review_conflict", 409, "submission changed before review")
		}
		if e = prepared.ValidateLocked(tx, run, review); e != nil {
			return e
		}
		if e = validateTeamCompletedStep(tx, step); e != nil {
			return e
		}
		if e = validateReviewCorrectionOutput(tx, run, review, step, decision, policy); e != nil {
			return e
		}
		if e = validateTeamEvidenceVersions(tx, review.ID, versions); e != nil {
			return e
		}
		if designIntake || review.RoleKey == model.TeamRoleAssistant && source.RoleKey == model.TeamRoleRegressionTesting {
			if e = validateTeamEvidenceVersions(tx, source.ID, sourceVersions); e != nil {
				return e
			}
		}
		if designIntake {
			if e = validateTeamDesignReview(tx, run, review, source, prepared.Bundle, decision); e != nil {
				return e
			}
		}
		var sourceDesignProof *teamSourceDesignCompatibilityProof
		if mappedSource {
			if sourceDesignProof, e = validateTeamSourceAcceptanceReviewPolicy(tx, run, review, source, prepared.Bundle, submission, decision, stepID, policy); e != nil {
				return e
			}
		}
		var edgeCount int64
		if e = tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", runID, review.ID, source.ID).Count(&edgeCount).Error; e != nil {
			return e
		}
		if edgeCount != 1 {
			return teamProtocolError("team_review_invalid", 409, "source delivery is not assigned to this review task")
		}
		var inputCount int64
		if e = tx.Model(&model.TeamRoleBundleRecord{}).Where("id = ? AND digest = ?", sourceInputs.ID, sourceInputs.Digest).Count(&inputCount).Error; e != nil {
			return e
		}
		if inputCount != 1 {
			return teamProtocolError("team_role_bundle_conflict", 409, "source acceptance inputs changed")
		}
		gaps, e := blockingTeamDeliveryGaps(tx, run, source, review.ID)
		if e != nil {
			return e
		}
		if decision.Decision == "accept" && gaps > 0 {
			return teamProtocolError("team_review_invalid", 409, "open work prevents semantic acceptance")
		}
		now := time.Now().Unix()
		acceptance := model.TeamSemanticAcceptance{ID: common.GetUUID(), RunID: runID, SubmissionID: submission.ID, ReviewTaskID: review.ID, ModelStepID: stepID, Decision: decision.Decision, EvidenceJSON: model.TeamDocument(raw), DecisionDigest: digest, CreatedAt: now}
		if e = tx.Create(&acceptance).Error; e != nil {
			return e
		}
		if e = resolveTeamPlannedAcceptance(tx, run, source, review, acceptance); e != nil {
			return e
		}
		state, nextAction, submissionState := "succeeded", "none", "accepted"
		if decision.Decision == "needs_revision" {
			state, nextAction, submissionState = "blocked", "coordinator_replan", "needs_revision"
			gap := TeamRegisteredGap{GapKey: "review:" + acceptance.ID, Kind: "acceptance_failed", MissingItem: decision.Reason, Impact: "independent acceptance requires correction", ResolutionOwner: source.RoleKey, NextAction: "repair using the recorded review evidence", ResumeCondition: "assigned repair independently accepted"}
			if e = registerTeamGap(tx, run, source, gap, now); e != nil {
				return e
			}
			if e = tx.Model(&source).Updates(map[string]any{"handoff_failure_count": gorm.Expr("handoff_failure_count + ?", 1)}).Error; e != nil {
				return e
			}
		}
		if e = tx.Model(&source).Updates(map[string]any{"state": state, "next_action": nextAction, "waiting_reason": "", "updated_at": now}).Error; e != nil {
			return e
		}
		if e = tx.Model(&submission).Updates(map[string]any{"state": submissionState, "updated_at": now}).Error; e != nil {
			return e
		}
		if decision.Decision == "accept" {
			if e = succeedTeamTaskDispatchTx(tx, run, source.ID, map[string]any{"submission_id": submission.ID, "result_digest": submission.ResultDigest, "acceptance_id": acceptance.ID}); e != nil {
				return e
			}
			if e = resolveTeamAcceptedGaps(tx, run, source, acceptance); e != nil {
				return e
			}
			if e = resolveTeamDesignDocumentGaps(tx, run, source, acceptance); e != nil {
				return e
			}
			if e = readyTeamAcceptedDependents(tx, run, teamTaskReadySource{Kind: "semantic_acceptance", ID: acceptance.ID, TaskID: source.ID, ReceiptID: run.InputSnapshotID}); e != nil {
				return e
			}
		}
		if sourceDesignProof != nil {
			sourceDesignProof.DecisionDigest = digest
			proofBytes, e := common.Marshal(sourceDesignProof)
			if e != nil {
				return e
			}
			proofDigest, e := TeamJSONDigest(proofBytes)
			if e != nil {
				return e
			}
			if e = appendTeamRunEvent(tx, &run, "handoff.source_design_compatibility", map[string]any{"acceptance_id": acceptance.ID, "policy": policy, "proof": sourceDesignProof, "proof_digest": proofDigest}); e != nil {
				return e
			}
		}
		return appendTeamRunEvent(tx, &run, "handoff.reviewed", map[string]any{"task_id": source.ID, "review_task_id": review.ID, "decision": decision.Decision, "acceptance_id": acceptance.ID, "handoff_failure_count": source.HandoffFailureCount + map[bool]int{true: 1, false: 0}[decision.Decision == "needs_revision"], "expert_diagnosis_recommended": source.HandoffFailureCount+map[bool]int{true: 1, false: 0}[decision.Decision == "needs_revision"] >= 3})
	})
}

func readyTeamAcceptedDependents(tx *gorm.DB, run model.TeamRun, origins ...teamTaskReadySource) error {
	origin := teamTaskReadySource{Kind: "accepted_dependency_scan", ID: run.InputSnapshotID, ReceiptID: run.InputSnapshotID}
	if len(origins) > 0 {
		origin = origins[0]
	}
	var pending []model.TeamTask
	if err := tx.Where("run_id = ? AND plan_version = ? AND state = ?", run.ID, run.Version, "pending").Find(&pending).Error; err != nil {
		return err
	}
	for _, task := range pending {
		var deps []model.TeamTaskDependency
		if err := tx.Where("run_id = ? AND task_id = ?", run.ID, task.ID).Find(&deps).Error; err != nil {
			return err
		}
		ready := true
		for _, dep := range deps {
			var upstream model.TeamTask
			// A different dependency may be accepted after this review target
			// was handed off. Use the same admission rule as IssueGrant and the
			// local-commit wakeup, otherwise that event order strands reviewers.
			if err := tx.Where("id = ? AND run_id = ?", dep.DependsOnID, run.ID).First(&upstream).Error; err != nil {
				return err
			}
			if upstream.State != "succeeded" && !(upstream.State == "handed_off" && teamTaskCanReview(upstream, task)) {
				ready = false
				break
			}
		}
		if ready {
			if err := tx.Model(&task).Updates(map[string]any{"state": "ready", "next_action": "prepare_role_inputs", "waiting_reason": ""}).Error; err != nil {
				return err
			}
			task.State = "ready"
			if err := recordTeamTaskReadyTx(tx, run, task, origin); err != nil {
				return err
			}
		}
	}
	return nil
}
