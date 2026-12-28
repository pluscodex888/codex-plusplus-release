package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TeamExpertHourlyLimit = 3

func teamExpertHourlyLimitReached(tx *gorm.DB, ownerKey, projectID string, now int64) (bool, error) {
	var count int64
	if err := tx.Model(&model.TeamExpertEscalation{}).
		Where("owner_key = ? AND project_id = ? AND created_at >= ?", ownerKey, projectID, now-3600).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count >= TeamExpertHourlyLimit, nil
}

type TeamIssueOpenInput struct {
	RunID, TaskID, FaultFingerprint, EvidenceOperationID string
}

type TeamIssueAttemptInput struct {
	IssueID, ActionOperationID, ResultOperationID string
}

// These fields extend the authenticated client's actual tool-result journal.
// They are never accepted from a RoleResult or model-reported attempt counter.
// active_duration_ms excludes queue, disconnect, retry and environment waits.
type TeamExpertToolJournal struct {
	FaultFingerprint   string   `json:"fault_fingerprint,omitempty"`
	IssueID            string   `json:"issue_id"`
	AcceptanceVersion  string   `json:"acceptance_version"`
	ActionKind         string   `json:"action_kind"`
	ActionOperationID  string   `json:"action_operation_id"`
	Hypothesis         string   `json:"hypothesis"`
	CodeVersion        string   `json:"code_version"`
	ActiveDurationMS   *int64   `json:"active_duration_ms,omitempty"`
	EnvironmentBlocked bool     `json:"environment_blocked"`
	ProgressEvidence   []string `json:"progress_evidence_refs"`
	TestOutcome        string   `json:"test_outcome"`
}

type TeamExpertClaimInput struct {
	RunID, SourceTaskID, IssueID, QuoteID string
	ExpectedIssueVersion                  int64
	Feedback                              []TeamExpertFeedback
	// Current server control interpretation may only further restrict a claim.
	// Canceled/quiescing run state independently prevents all new candidates.
	StopRequested, StopIntentUncertain, ModelCallsForbidden bool
}

type TeamExpertClaimResult struct {
	Issue      model.TeamIssue             `json:"issue"`
	Decision   TeamExpertDecision          `json:"decision"`
	Escalation *model.TeamExpertEscalation `json:"escalation,omitempty"`
	Evaluation TeamExpertEscalationInput   `json:"-"`
}

type TeamExpertClaimFinish struct {
	IssueID, EscalationID, State, ResultSubmissionID, ResultStepID string
	Epoch, ExpectedVersion                                         int64
}

type TeamExpertTaskBinding struct {
	IssueID, EscalationID, TaskID string
	Epoch, ExpectedVersion        int64
}

func (s TeamRunService) ReadIssue(ctx context.Context, owner TeamOwner, issueID string) (*model.TeamIssue, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	var issue model.TeamIssue
	err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", issueID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&issue).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamProtocolError("team_issue_not_found", 404, "team issue was not found")
	}
	return &issue, err
}

// Registering the same fault in another run returns its original identity and
// history. A changed acceptance baseline is a conflict, never a fresh counter.
func (s TeamRunService) OpenIssue(ctx context.Context, owner TeamOwner, input TeamIssueOpenInput) (*model.TeamIssue, error) {
	fingerprint, err := hex.DecodeString(input.FaultFingerprint)
	if err != nil || len(fingerprint) != 32 || strings.ToLower(input.FaultFingerprint) != input.FaultFingerprint {
		return nil, teamProtocolError("team_issue_invalid", 400, "issue needs a stable fault fingerprint")
	}
	run, err := s.Read(ctx, owner, input.RunID)
	if err != nil {
		return nil, err
	}
	var task model.TeamTask
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", input.TaskID, run.ID).First(&task).Error; err != nil {
		return nil, err
	}
	version, err := teamIssueAcceptanceVersion(task)
	if err != nil {
		return nil, err
	}
	op, evidenceRun, _, err := s.readExpertOperation(ctx, owner, input.EvidenceOperationID)
	if err != nil {
		return nil, err
	}
	if evidenceRun.ID != run.ID || op.TaskID != task.ID {
		return nil, teamProtocolError("team_issue_evidence_invalid", 409, "issue evidence belongs to another task")
	}
	now := time.Now().Unix()
	issue := model.TeamIssue{ID: common.GetUUID(), OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, FaultFingerprint: input.FaultFingerprint, InitialRunID: run.ID, InitialTaskID: task.ID, InitialInputSnapshotID: run.InputSnapshotID, InitialEvidenceID: op.ID, InitialEvidenceDigest: op.ResultDigest, AcceptanceVersion: version, State: "open", Version: 1, CreatedAt: now, UpdatedAt: now}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := verifyExpertOperationLocked(tx, op); err != nil {
			return err
		}
		created := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "owner_key"}, {Name: "project_id"}, {Name: "fault_fingerprint"}}, DoNothing: true}).Create(&issue)
		if created.Error != nil {
			return created.Error
		}
		var current model.TeamIssue
		if err := tx.Where("owner_key = ? AND project_id = ? AND fault_fingerprint = ?", run.OwnerKey, run.ProjectID, input.FaultFingerprint).First(&current).Error; err != nil {
			return err
		}
		if current.AcceptanceVersion != version {
			return teamProtocolError("team_issue_baseline_conflict", 409, "the existing fault keeps its original acceptance baseline")
		}
		issue = current
		return nil
	})
	return &issue, err
}

func teamIssueAcceptanceVersion(task model.TeamTask) (string, error) {
	var spec dto.TeamPlannedTask
	if common.Unmarshal([]byte(task.Specification), &spec) != nil || len(spec.AcceptanceCriteria) == 0 {
		return "", teamProtocolError("team_issue_invalid", 409, "issue needs the accepted task's acceptance baseline")
	}
	baseline, err := common.Marshal(map[string]any{"acceptance_ids": spec.AcceptanceIDs, "acceptance_criteria": spec.AcceptanceCriteria})
	if err != nil {
		return "", err
	}
	return TeamJSONDigest(baseline)
}

// Reading and hashing complete journals occurs before acquiring the issue row.
func (s TeamRunService) readExpertOperation(ctx context.Context, owner TeamOwner, id string) (model.TeamToolOperation, *model.TeamRun, TeamExpertToolJournal, error) {
	var op model.TeamToolOperation
	var facts TeamExpertToolJournal
	if err := s.DB.WithContext(ctx).Where("id = ?", id).First(&op).Error; err != nil {
		return op, nil, facts, err
	}
	run, err := s.Read(ctx, owner, op.RunID)
	if err != nil {
		return op, nil, facts, err
	}
	digest, err := TeamJSONDigest([]byte(op.ResultJSON))
	if op.State != "completed" && op.State != "failed" || err != nil || digest != op.ResultDigest || common.Unmarshal([]byte(op.ResultJSON), &facts) != nil {
		return op, run, facts, teamProtocolError("team_issue_evidence_invalid", 409, "issue evidence requires an actual terminal tool journal")
	}
	return op, run, facts, nil
}

func verifyExpertOperationLocked(tx *gorm.DB, op model.TeamToolOperation) error {
	var count int64
	if err := tx.Model(&model.TeamToolOperation{}).Where("id = ? AND run_id = ? AND task_id = ? AND state = ? AND result_digest = ?", op.ID, op.RunID, op.TaskID, op.State, op.ResultDigest).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return teamProtocolError("team_issue_evidence_changed", 409, "tool evidence changed while preparing the issue update")
	}
	return nil
}

func (s TeamRunService) RecordIssueAttempt(ctx context.Context, owner TeamOwner, input TeamIssueAttemptInput) (*model.TeamIssueAttempt, error) {
	issue, err := s.ReadIssue(ctx, owner, input.IssueID)
	if err != nil {
		return nil, err
	}
	action, actionRun, a, err := s.readExpertOperation(ctx, owner, input.ActionOperationID)
	if err != nil {
		return nil, err
	}
	result, resultRun, r, err := s.readExpertOperation(ctx, owner, input.ResultOperationID)
	if err != nil {
		return nil, err
	}
	if actionRun.ProjectID != issue.ProjectID || resultRun.ProjectID != issue.ProjectID || action.State != "completed" || a.IssueID != issue.ID || r.IssueID != issue.ID || a.AcceptanceVersion != issue.AcceptanceVersion || r.AcceptanceVersion != issue.AcceptanceVersion || a.ActionKind != "repair" && a.ActionKind != "diagnosis" || a.Hypothesis == "" || len(a.Hypothesis) > 8192 || !validTeamIdentifier(a.CodeVersion) || r.CodeVersion != a.CodeVersion || r.ActionOperationID != action.ID || a.ActionKind == "repair" && (action.ID == result.ID || r.TestOutcome != "fail" && r.TestOutcome != "pass") {
		return nil, teamProtocolError("team_issue_attempt_invalid", 409, "attempt requires matching actual action, version, acceptance and verification evidence")
	}
	duration := int64(0)
	for _, facts := range []TeamExpertToolJournal{a, r} {
		if facts.ActiveDurationMS != nil {
			if *facts.ActiveDurationMS < 0 || *facts.ActiveDurationMS > 24*60*60*1000 {
				return nil, teamProtocolError("team_issue_attempt_invalid", 409, "active tool duration is outside its journal bounds")
			}
			duration += *facts.ActiveDurationMS
		}
		if action.ID == result.ID {
			break
		}
	}
	environmentBlocked := a.EnvironmentBlocked || r.EnvironmentBlocked
	if environmentBlocked {
		duration = 0
	}
	progress := []string{}
	proofs := []model.TeamToolOperation{action, result}
	for _, ref := range r.ProgressEvidence {
		if len(progress) >= 32 || !strings.HasPrefix(ref, "operation:") {
			return nil, teamProtocolError("team_issue_attempt_invalid", 409, "progress needs bounded actual tool references")
		}
		proof, progressRun, _, e := s.readExpertOperation(ctx, owner, strings.TrimPrefix(ref, "operation:"))
		if e != nil {
			return nil, e
		}
		if progressRun.ProjectID != issue.ProjectID {
			return nil, teamProtocolError("team_issue_evidence_invalid", 409, "progress evidence belongs to another project")
		}
		if !teamStringContains(progress, ref) {
			progress = append(progress, ref)
			proofs = append(proofs, proof)
		}
	}
	progressJSON, err := common.Marshal(progress)
	if err != nil {
		return nil, err
	}
	state := "completed"
	if r.TestOutcome == "fail" || a.ActionKind == "diagnosis" && result.State == "failed" {
		state = "failed"
	}
	attempt := model.TeamIssueAttempt{ID: common.GetUUID(), IssueID: issue.ID, ActionOperationID: action.ID, ResultOperationID: result.ID, RunID: action.RunID, TaskID: action.TaskID, AcceptanceVersion: issue.AcceptanceVersion, Kind: a.ActionKind, Hypothesis: model.TeamDocument(a.Hypothesis), CodeVersion: a.CodeVersion, ActionDigest: action.ResultDigest, ResultDigest: result.ResultDigest, ResultState: state, EffectiveMilliseconds: duration, EnvironmentBlocked: environmentBlocked, ProgressJSON: model.TeamDocument(progressJSON), CreatedAt: time.Now().Unix()}
	// Stable evidence identity omits generated row ID/time so retries are exact.
	attempt.Digest = teamScopeKey(issue.ID, action.ID, action.ResultDigest, result.ID, result.ResultDigest)
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.TeamIssue
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", issue.ID, issue.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		var old model.TeamIssueAttempt
		e := tx.Where("issue_id = ? AND action_operation_id = ?", issue.ID, action.ID).First(&old).Error
		if e == nil {
			if old.Digest != attempt.Digest {
				return teamProtocolError("team_issue_attempt_conflict", 409, "the recorded action already has different verification evidence")
			}
			attempt = old
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if current.State != "open" || current.AcceptanceVersion != issue.AcceptanceVersion {
			return teamProtocolError("team_issue_conflict", 409, "issue no longer accepts attempts under this baseline")
		}
		for _, proof := range proofs {
			if e = verifyExpertOperationLocked(tx, proof); e != nil {
				return e
			}
		}
		attempt.Sequence = current.Version + 1
		if e = tx.Create(&attempt).Error; e != nil {
			return e
		}
		changed := tx.Model(&model.TeamIssue{}).Where("id = ? AND version = ?", current.ID, current.Version).Updates(map[string]any{"version": current.Version + 1, "updated_at": attempt.CreatedAt})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamProtocolError("team_issue_conflict", 409, "issue changed while recording evidence")
		}
		return nil
	})
	return &attempt, err
}

// A claim only freezes a read-only candidate. Quote/model/input and the single
// issue slot are rechecked in a short transaction. Dispatch still needs the
// local handoff, an execution grant and the ordinary per-step budget reserve.
func (s TeamRunService) EvaluateAndClaimExpert(ctx context.Context, owner TeamOwner, input TeamExpertClaimInput) (*TeamExpertClaimResult, error) {
	run, err := s.Read(ctx, owner, input.RunID)
	if err != nil {
		return nil, err
	}
	issue, err := s.ReadIssue(ctx, owner, input.IssueID)
	if err != nil {
		return nil, err
	}
	if issue.ProjectID != run.ProjectID || input.ExpectedIssueVersion != issue.Version {
		return nil, teamProtocolError("team_issue_conflict", 409, "issue version or project changed")
	}
	var task model.TeamTask
	if err = s.DB.WithContext(ctx).Where("id = ?", input.SourceTaskID).First(&task).Error; err != nil {
		return nil, err
	}
	sourceRun, err := s.Read(ctx, owner, task.RunID)
	if err != nil {
		return nil, err
	}
	if sourceRun.ProjectID != issue.ProjectID {
		return nil, teamProtocolError("team_issue_evidence_invalid", 409, "expert source task belongs to another project")
	}
	if task.ID != issue.InitialTaskID {
		var sources int64
		if err = s.DB.WithContext(ctx).Model(&model.TeamIssueAttempt{}).Where("issue_id = ? AND task_id = ?", issue.ID, task.ID).Count(&sources).Error; err != nil {
			return nil, err
		}
		if sources == 0 {
			return nil, teamProtocolError("team_issue_evidence_invalid", 409, "source task has no actual attempt registered for this issue")
		}
	}
	baseline, err := teamIssueAcceptanceVersion(task)
	if err != nil || baseline != issue.AcceptanceVersion {
		return nil, teamProtocolError("team_issue_baseline_conflict", 409, "source task does not preserve the issue acceptance baseline")
	}
	evaluation := TeamExpertEscalationInput{OwnerKey: issue.OwnerKey, ProjectID: issue.ProjectID, IssueID: issue.ID, IssueState: issue.State, AcceptanceVersion: issue.AcceptanceVersion, StopRequested: input.StopRequested || run.State == "cancel_requested" || run.State == "canceled" || run.State == "awaiting_quiescence", StopIntentUncertain: input.StopIntentUncertain, ModelCallsForbidden: input.ModelCallsForbidden, ModificationsForbidden: true, ReadOnlyDiagnosisAllowed: true, RemainingQuota: run.MaxCostQuota - run.SettledQuota - run.ReservedQuota, RemainingModelSteps: run.MaxModelSteps - run.StartedModelSteps, ActiveEscalationID: issue.ActiveEscalationID}
	result := &TeamExpertClaimResult{Issue: *issue}
	if evaluation.StopRequested || evaluation.StopIntentUncertain || evaluation.ModelCallsForbidden || run.State != "running" {
		result.Decision, err = EvaluateExpertEscalation(evaluation)
		result.Evaluation = evaluation
		return result, err
	}
	initial, initialRun, _, err := s.readExpertOperation(ctx, owner, issue.InitialEvidenceID)
	if err != nil {
		return nil, err
	}
	if initialRun.ProjectID != issue.ProjectID || initial.ResultDigest != issue.InitialEvidenceDigest {
		return nil, teamProtocolError("team_issue_evidence_invalid", 409, "original issue evidence changed")
	}
	evaluation.HasTechnicalEvidence = true
	evaluation.TrustedEvidenceRefs = []string{"operation:" + initial.ID}
	var attempts []model.TeamIssueAttempt
	if err = s.DB.WithContext(ctx).Where("issue_id = ?", issue.ID).Order("sequence, id").Find(&attempts).Error; err != nil {
		return nil, err
	}
	evidence := []string{issue.AcceptanceVersion, initial.ResultDigest}
	for _, attempt := range attempts {
		action, actionRun, _, e := s.readExpertOperation(ctx, owner, attempt.ActionOperationID)
		if e != nil {
			return nil, e
		}
		verification, verificationRun, _, e := s.readExpertOperation(ctx, owner, attempt.ResultOperationID)
		if e != nil {
			return nil, e
		}
		if actionRun.ProjectID != issue.ProjectID || verificationRun.ProjectID != issue.ProjectID || action.ResultDigest != attempt.ActionDigest || verification.ResultDigest != attempt.ResultDigest || attempt.Digest != teamScopeKey(issue.ID, action.ID, action.ResultDigest, verification.ID, verification.ResultDigest) {
			return nil, teamProtocolError("team_issue_evidence_invalid", 409, "persisted attempt no longer matches its actual tool evidence")
		}
		var progress []string
		if common.Unmarshal([]byte(attempt.ProgressJSON), &progress) != nil {
			return nil, teamProtocolError("team_issue_evidence_invalid", 409, "stored progress evidence is invalid")
		}
		a := TeamExpertAttempt{AttemptID: attempt.ID, IssueID: issue.ID, AcceptanceVersion: attempt.AcceptanceVersion, Kind: attempt.Kind, Hypothesis: string(attempt.Hypothesis), ActionRef: "operation:" + attempt.ActionOperationID, CodeVersion: attempt.CodeVersion, ResultRef: "operation:" + attempt.ResultOperationID, ResultState: attempt.ResultState, EffectiveSeconds: attempt.EffectiveMilliseconds / 1000, EnvironmentBlocked: attempt.EnvironmentBlocked, ProgressEvidence: progress}
		evaluation.Attempts = append(evaluation.Attempts, a)
		evaluation.TrustedEvidenceRefs = append(evaluation.TrustedEvidenceRefs, a.ActionRef, a.ResultRef)
		evaluation.TrustedEvidenceRefs = append(evaluation.TrustedEvidenceRefs, progress...)
		evidence = append(evidence, attempt.Digest)
		// Only the latest actual attempt in this run describes its current
		// environment. Older runs retain evidence without freezing a new host.
		if attempt.RunID == run.ID && attempt.AcceptanceVersion == issue.AcceptanceVersion {
			evaluation.EnvironmentBlock = ""
			if attempt.EnvironmentBlocked {
				evaluation.EnvironmentBlock = "operation:" + attempt.ResultOperationID
			}
		}
		if !attempt.EnvironmentBlocked && attempt.Kind == "repair" {
			evaluation.CurrentReproductionFailing = attempt.ResultState == "failed"
		}
	}
	evaluation.CurrentEvidenceDigest = teamScopeKey(evidence)
	if issue.EscalationEpoch > 0 && issue.ActiveEscalationID == "" {
		var previous model.TeamExpertEscalation
		if err = s.DB.WithContext(ctx).Where("issue_id = ? AND epoch = ?", issue.ID, issue.EscalationEpoch).First(&previous).Error; err != nil {
			return nil, err
		}
		evaluation.PreviousEscalationID, evaluation.PreviousEvidenceDigest = previous.ID, issue.LatestEvidenceDigest
	}
	if len(input.Feedback) > 16 {
		return nil, teamProtocolError("team_expert_policy_invalid", 422, "feedback reference budget exceeded")
	}
	for _, feedback := range input.Feedback {
		var turn model.TeamRunTurn
		if feedback.TurnID != run.LatestTurnID {
			return nil, teamProtocolError("team_expert_feedback_invalid", 409, "new feedback must reference the current persisted user turn")
		}
		if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND run_id = ?", feedback.TurnID, run.OwnerKey, run.ProjectID, run.ID).First(&turn).Error; err != nil {
			return nil, teamProtocolError("team_expert_feedback_invalid", 409, "feedback must reference an owned persisted user turn")
		}
		text, e := expertUserTurnText([]byte(turn.InputJSON))
		if e != nil {
			return nil, e
		}
		evaluation.UserTurns = append(evaluation.UserTurns, TeamExpertUserTurn{TurnID: turn.ID, Text: text})
		evaluation.Feedback = append(evaluation.Feedback, feedback)
	}
	var quote model.TeamRoleQuote
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND owner_key = ?", input.QuoteID, run.ID, run.OwnerKey).First(&quote).Error; err != nil {
		return nil, teamProtocolError("team_expert_quote_required", 409, "expert candidate requires a current server-generated quote")
	}
	priceDigest, e := TeamJSONDigest([]byte(quote.PricesJSON))
	if e != nil || quote.PriceDigest != priceDigest || quote.ExpiresAt <= time.Now().Unix() || quote.EstimatedQuota < 0 || quote.EstimatedQuota > math.MaxInt32 {
		return nil, teamProtocolError("team_expert_quote_required", 409, "expert quote is stale or invalid")
	}
	var quotedBundle *VerifiedRoleBundle
	if quote.InputSnapshotID != run.InputSnapshotID {
		// A prior receipt is valid only for this still-fenced immutable expert
		// assignment, never merely because an old quote belongs to the same run.
		quotedBundle, err = s.ReadRoleBundle(ctx, owner, run.ID, quote.TaskID)
		if err != nil || quotedBundle.Task.RoleKey != model.TeamRoleTechnicalExpert || quotedBundle.Task.State != "ready" || quotedBundle.Record.InputSnapshotID != quote.InputSnapshotID || quotedBundle.Bundle.QuoteRef != quote.ID || quotedBundle.Bundle.RoleSnapshot.EffectiveModel != quote.Model || quotedBundle.Bundle.RoleSnapshot.ReasoningEffort != quote.ReasoningEffort || quotedBundle.Bundle.Deadline > quote.ExpiresAt {
			return nil, teamProtocolError("team_expert_quote_required", 409, "old quote is not bound to a current immutable expert assignment")
		}
	}
	var snapshot model.TeamExecutionSnapshot
	if err = s.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND team_id = ?", run.ConfigSnapshotID, owner.UserID, run.TeamID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.Unmarshal([]byte(snapshot.ConfigJSON), &config) != nil {
		return nil, model.ErrTeamSnapshotInvalid
	}
	var expert model.TeamExecutionRole
	for _, role := range config.Roles {
		if role.RoleKey == model.TeamRoleTechnicalExpert {
			expert = role
		}
	}
	if expert.RoleKey == "" || expert.EffectiveModel != quote.Model || expert.ReasoningEffort != quote.ReasoningEffort {
		return nil, teamProtocolError("team_expert_quote_required", 409, "quote does not match the frozen expert role")
	}
	if _, err = GetTeamRoleContract(expert.RoleKey, expert.ContractVersion); err != nil {
		return nil, err
	}
	var routes int64
	if err = s.DB.WithContext(ctx).Model(&model.Ability{}).Joins("JOIN channels ON channels.id = abilities.channel_id").Where("abilities.model = ? AND abilities.enabled = ? AND channels.status = ?", expert.EffectiveModel, true, common.ChannelStatusEnabled).Count(&routes).Error; err != nil {
		return nil, err
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	var envelope dto.TeamContextEnvelope
	if err = common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope); err != nil {
		return nil, err
	}
	evaluation.ModelAvailable = routes > 0
	evaluation.CapabilityCompatible = envelope.CapabilitiesDigest == run.CapabilitiesDigest && receipt.WorkspaceEpoch == run.WorkspaceEpoch
	evaluation.EstimatedExpertQuota = quote.EstimatedQuota
	evaluation.RemainingSeconds = quote.ExpiresAt - time.Now().Unix()
	if err = s.DB.WithContext(ctx).Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", run.ID, []string{"admitted", "unknown"}).Pluck("id", &evaluation.PendingOperations).Error; err != nil {
		return nil, err
	}
	var pendingSteps []string
	if err = s.DB.WithContext(ctx).Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", run.ID, []string{"prepared", "reserved", "sent", "unknown"}).Pluck("id", &pendingSteps).Error; err != nil {
		return nil, err
	}
	evaluation.PendingOperations = append(evaluation.PendingOperations, pendingSteps...)
	result.Decision, err = EvaluateExpertEscalation(evaluation)
	if err != nil {
		return nil, err
	}
	result.Evaluation = evaluation
	if result.Decision.Action != "candidate" && result.Decision.Action != "update_existing" {
		return result, nil
	}
	decisionJSON, err := common.Marshal(result.Decision)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	escalation := model.TeamExpertEscalation{ID: common.GetUUID(), IssueID: issue.ID, OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, RunID: run.ID, SourceTaskID: task.ID, InputSnapshotID: quote.InputSnapshotID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, Epoch: issue.EscalationEpoch + 1, CandidateKey: result.Decision.CandidateKey, EvidenceDigest: evaluation.CurrentEvidenceDigest, QuoteID: quote.ID, Deadline: quote.ExpiresAt, DecisionJSON: model.TeamDocument(decisionJSON), LatestDecisionJSON: model.TeamDocument(decisionJSON), State: "claimed", Version: 1, CreatedAt: now, UpdatedAt: now}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.ID, run.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		if current.State != "running" || current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch || current.InputSnapshotID != run.InputSnapshotID || current.StartedModelSteps != run.StartedModelSteps || current.SettledQuota != run.SettledQuota || current.ReservedQuota != run.ReservedQuota {
			return teamProtocolError("team_run_conflict", 409, "run changed while evaluating expert escalation")
		}
		if quotedBundle != nil {
			var quotedTask model.TeamTask
			if e := tx.Where("id = ? AND run_id = ?", quote.TaskID, run.ID).First(&quotedTask).Error; e != nil {
				return e
			}
			if e := quotedBundle.ValidateLocked(tx, current, quotedTask); e != nil {
				return e
			}
		}
		var currentIssue model.TeamIssue
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", issue.ID, run.OwnerKey).First(&currentIssue).Error; e != nil {
			return e
		}
		if currentIssue.Version != issue.Version || currentIssue.State != "open" {
			return teamProtocolError("team_issue_conflict", 409, "issue changed while claiming the expert slot")
		}
		var count int64
		if e := tx.Model(&model.TeamTask{}).Where("id = ? AND run_id = ? AND version = ? AND plan_version = ? AND worker_epoch = ? AND state = ?", task.ID, task.RunID, task.Version, task.PlanVersion, task.WorkerEpoch, task.State).Count(&count).Error; e != nil {
			return e
		}
		if count != 1 {
			return teamProtocolError("team_task_conflict", 409, "source task changed while claiming expert escalation")
		}
		if e := tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", run.ID, []string{"admitted", "unknown"}).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamProtocolError("team_operations_unresolved", 409, "tool operations must settle before expert handoff")
		}
		if e := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", run.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamProtocolError("team_operations_unresolved", 409, "model operations must settle before expert handoff")
		}
		if e := tx.Model(&model.TeamRoleQuote{}).Where("id = ? AND price_digest = ? AND expires_at > ?", quote.ID, quote.PriceDigest, time.Now().Unix()).Count(&count).Error; e != nil {
			return e
		}
		if count != 1 {
			return teamProtocolError("team_expert_quote_required", 409, "expert quote changed before claim")
		}
		if currentIssue.ActiveEscalationID != "" {
			escalation = model.TeamExpertEscalation{}
			if e := tx.Where("id = ? AND issue_id = ? AND state = ?", currentIssue.ActiveEscalationID, issue.ID, "claimed").First(&escalation).Error; e != nil {
				return e
			}
			if escalation.RunID != run.ID || escalation.InputSnapshotID != quote.InputSnapshotID || escalation.RunVersion != run.Version || escalation.WorkerEpoch != run.WorkerEpoch {
				return teamProtocolError("team_expert_claim_conflict", 409, "the active expert claim must be reconciled before changing run or inputs")
			}
			oldVersion := escalation.Version
			if e := tx.Model(&escalation).Updates(map[string]any{"latest_decision_json": string(decisionJSON), "updated_at": now, "version": oldVersion + 1}).Error; e != nil {
				return e
			}
			escalation.Version = oldVersion + 1
		} else {
			limited, e := teamExpertHourlyLimitReached(tx, run.OwnerKey, run.ProjectID, now)
			if e != nil {
				return e
			}
			if limited {
				return teamProtocolError("team_expert_hourly_limit", 429, "technical expert assistance is limited to three escalations per hour")
			}
			if e := tx.Create(&escalation).Error; e != nil {
				return e
			}
		}
		changed := tx.Model(&model.TeamIssue{}).Where("id = ? AND version = ? AND active_escalation_id = ?", issue.ID, issue.Version, issue.ActiveEscalationID).Updates(map[string]any{"active_escalation_id": escalation.ID, "escalation_epoch": escalation.Epoch, "latest_evidence_digest": evaluation.CurrentEvidenceDigest, "version": issue.Version + 1, "updated_at": now})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamProtocolError("team_issue_conflict", 409, "another worker claimed the issue")
		}
		result.Issue.ActiveEscalationID, result.Issue.EscalationEpoch, result.Issue.Version = escalation.ID, escalation.Epoch, issue.Version+1
		result.Issue.LatestEvidenceDigest, result.Issue.UpdatedAt = evaluation.CurrentEvidenceDigest, now
		return nil
	})
	if err != nil {
		return nil, err
	}
	result.Escalation = &escalation
	return result, nil
}

// Exact spans address this deterministic view of the persisted current input,
// never assistant/tool content or recursively discovered text in arbitrary JSON.
func expertUserTurnText(raw []byte) (string, error) {
	var text string
	if common.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	var items []json.RawMessage
	if common.Unmarshal(raw, &items) != nil {
		items = []json.RawMessage{raw}
	}
	parts := []string{}
	hasUserInput := false
	for _, item := range items {
		var message struct {
			Type    string          `json:"type"`
			Text    *string         `json:"text"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if common.Unmarshal(item, &message) != nil {
			continue
		}
		// Native turn/start and turn/steer send UserInput parts directly.
		// Read only their declared text, never recursively search arbitrary
		// JSON or treat assistant/tool text as current user feedback.
		if message.Role == "" && message.Type == "text" && message.Text != nil {
			hasUserInput = true
			parts = append(parts, *message.Text)
			continue
		}
		if message.Role == "" {
			switch message.Type {
			case "image", "localImage", "audio", "localAudio", "skill", "mention":
				hasUserInput = true
			}
		}
		if message.Role != "user" {
			continue
		}
		hasUserInput = true
		if common.Unmarshal(message.Content, &text) == nil {
			parts = append(parts, text)
			continue
		}
		var content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if common.Unmarshal(message.Content, &content) != nil {
			continue
		}
		for _, part := range content {
			if part.Type == "input_text" || part.Type == "text" {
				parts = append(parts, part.Text)
			}
		}
	}
	if len(parts) == 0 && !hasUserInput {
		return "", teamProtocolError("team_expert_feedback_invalid", 409, "feedback needs actual user input text")
	}
	return strings.Join(parts, "\n"), nil
}

// Bind only an already prepared, read-only expert task. This does not issue its
// grant or transfer the source task's write ownership. A later write escalation
// needs a separate explicit handoff, which this initial diagnosis API rejects.
func (s TeamRunService) BindExpertClaimTask(ctx context.Context, owner TeamOwner, input TeamExpertTaskBinding) (*model.TeamExpertEscalation, error) {
	issue, err := s.ReadIssue(ctx, owner, input.IssueID)
	if err != nil {
		return nil, err
	}
	var claim model.TeamExpertEscalation
	if err = s.DB.WithContext(ctx).Where("id = ? AND issue_id = ? AND owner_key = ?", input.EscalationID, issue.ID, issue.OwnerKey).First(&claim).Error; err != nil {
		return nil, err
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, claim.RunID, input.TaskID)
	if err != nil {
		return nil, err
	}
	if prepared.Task.RoleKey != model.TeamRoleTechnicalExpert || !prepared.Bundle.Ready || len(prepared.Bundle.WritePaths) != 0 || prepared.Bundle.ActivityKind != "discovery" && prepared.Bundle.ActivityKind != "draft" {
		return nil, teamProtocolError("team_expert_task_invalid", 409, "initial expert claim only permits a prepared read-only diagnosis")
	}
	var spec struct {
		IssueID string `json:"escalation_issue_id"`
	}
	if common.Unmarshal([]byte(prepared.Task.Specification), &spec) != nil || spec.IssueID != issue.ID || prepared.Bundle.QuoteRef != claim.QuoteID {
		return nil, teamProtocolError("team_expert_task_invalid", 409, "expert assignment must match its exact issue and trusted quote")
	}
	evidenceCount := 0
	for _, item := range prepared.Bundle.Inputs {
		if item.Key != "escalation_evidence" {
			continue
		}
		evidenceCount++
		if item.Source != "issue:"+issue.ID || item.Version != claim.EvidenceDigest || item.State != "loaded" {
			return nil, teamProtocolError("team_expert_task_invalid", 409, "expert assignment must use the exact claimed issue evidence")
		}
	}
	if evidenceCount != 1 {
		return nil, teamProtocolError("team_expert_task_invalid", 409, "expert assignment requires one complete claimed issue input")
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", claim.RunID, issue.OwnerKey).First(&run).Error; e != nil {
			return e
		}
		var current model.TeamIssue
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", issue.ID, issue.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		if e := tx.Where("id = ?", claim.ID).First(&claim).Error; e != nil {
			return e
		}
		if claim.ExpertTaskID == input.TaskID && claim.Epoch == input.Epoch && claim.Version == input.ExpectedVersion+1 && claim.State == "claimed" && current.ActiveEscalationID == claim.ID {
			if claim.BundleDigest == "" {
				if changed := tx.Model(&model.TeamExpertEscalation{}).Where("id = ? AND version = ? AND expert_task_id = ? AND bundle_digest = ?", claim.ID, claim.Version, input.TaskID, "").Updates(map[string]any{"bundle_digest": prepared.Record.Digest, "updated_at": time.Now().Unix()}); changed.Error != nil || changed.RowsAffected != 1 {
					return teamProtocolError("team_expert_claim_conflict", 409, "expert bundle identity could not be recorded")
				}
				claim.BundleDigest = prepared.Record.Digest
			}
			return nil
		}
		if current.ActiveEscalationID != claim.ID || current.EscalationEpoch != input.Epoch || claim.Epoch != input.Epoch || claim.Version != input.ExpectedVersion || claim.State != "claimed" || claim.ExpertTaskID != "" || claim.RunVersion != run.Version || claim.WorkerEpoch != run.WorkerEpoch || claim.InputSnapshotID != prepared.Record.InputSnapshotID || run.State != "running" || claim.Deadline <= time.Now().Unix() {
			return teamProtocolError("team_expert_claim_conflict", 409, "expert task has a stale issue slot or run fence")
		}
		var task model.TeamTask
		if e := tx.Where("id = ? AND run_id = ? AND state = ?", input.TaskID, run.ID, "ready").First(&task).Error; e != nil {
			return teamProtocolError("team_task_not_ready", 409, "expert task is not ready for binding")
		}
		if e := prepared.ValidateLocked(tx, run, task); e != nil {
			return e
		}
		var count int64
		if e := tx.Model(&model.TeamExpertEscalation{}).Where("expert_task_id = ?", task.ID).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamProtocolError("team_expert_task_invalid", 409, "each expert epoch requires its own bounded task")
		}
		changed := tx.Model(&model.TeamExpertEscalation{}).Where("id = ? AND version = ? AND expert_task_id = ? AND bundle_digest = ?", claim.ID, input.ExpectedVersion, "", "").Updates(map[string]any{"expert_task_id": task.ID, "bundle_digest": prepared.Record.Digest, "version": input.ExpectedVersion + 1, "updated_at": time.Now().Unix()})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamProtocolError("team_expert_claim_conflict", 409, "expert claim changed during task binding")
		}
		claim.ExpertTaskID, claim.BundleDigest, claim.Version = task.ID, prepared.Record.Digest, input.ExpectedVersion+1
		return nil
	})
	return &claim, err
}

// Coordinators call this inside their existing run-lock transaction before an
// expert grant or model send. It is a thin fence check, with no payload hashing.
func ValidateExpertTaskClaimLocked(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	if task.RoleKey != model.TeamRoleTechnicalExpert {
		return nil
	}
	if task.Purpose == teamGoalPatrolTask {
		return validateTeamPatrolQueueClaim(tx, run, task)
	}
	if task.Purpose == teamInitialDecomposition {
		return validateInitialDecompositionClaimLocked(tx, run, task)
	}
	// The row-level identity checks include the exact immutable bundle digest.
	// A current receipt may change after another role's ACK; that is fenced by
	// run version/epoch while the original expert bundle remains valid.
	var claim struct{ ID, IssueID, BundleDigest, QuoteID string }
	err := tx.Table("team_expert_escalations").Select("team_expert_escalations.id, team_expert_escalations.issue_id, team_expert_escalations.bundle_digest, team_expert_escalations.quote_id").Joins("JOIN team_issues ON team_issues.id = team_expert_escalations.issue_id AND team_issues.active_escalation_id = team_expert_escalations.id AND team_issues.escalation_epoch = team_expert_escalations.epoch").Joins("JOIN team_role_bundle_records ON team_role_bundle_records.task_id = team_expert_escalations.expert_task_id AND team_role_bundle_records.run_id = team_expert_escalations.run_id AND team_role_bundle_records.input_snapshot_id = team_expert_escalations.input_snapshot_id AND team_role_bundle_records.run_version = team_expert_escalations.run_version AND team_role_bundle_records.worker_epoch = team_expert_escalations.worker_epoch AND team_role_bundle_records.digest = team_expert_escalations.bundle_digest").Where("team_expert_escalations.owner_key = ? AND team_expert_escalations.run_id = ? AND team_expert_escalations.expert_task_id = ? AND team_expert_escalations.state = ? AND team_expert_escalations.run_version = ? AND team_expert_escalations.worker_epoch = ? AND team_expert_escalations.deadline > ? AND team_issues.state = ? AND team_expert_escalations.bundle_digest <> ''", run.OwnerKey, run.ID, task.ID, "claimed", run.Version, run.WorkerEpoch, time.Now().Unix(), "open").Scan(&claim).Error
	if err != nil {
		return err
	}
	if claim.ID == "" {
		return teamProtocolError("team_expert_claim_conflict", 409, "expert execution requires its current active issue slot")
	}
	return nil
}

// The grant coordinator calls this after preparing the actual expert bundle.
// A free-form escalation reason is not sufficient: only a persisted issue,
// its verified history and a server quote can produce the bounded claim.
func (s TeamRunService) EnsureExpertClaimForTask(ctx context.Context, owner TeamOwner, runID, taskID string) error {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return err
	}
	var task model.TeamTask
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
		return err
	}
	if task.RoleKey != model.TeamRoleTechnicalExpert {
		return nil
	}
	if task.Purpose == teamGoalPatrolTask {
		return validateTeamPatrolQueueClaim(s.DB.WithContext(ctx), *run, task)
	}
	if task.Purpose == teamInitialDecomposition {
		prepared, err := s.ReadRoleBundle(ctx, owner, run.ID, task.ID)
		if err != nil {
			return err
		}
		_, err = s.prepareInitialDecomposition(ctx, prepared)
		return err // quota is consumed atomically with the first grant, not here
	}
	var spec struct {
		IssueID  string               `json:"escalation_issue_id"`
		Feedback []TeamExpertFeedback `json:"escalation_feedback"`
	}
	if common.Unmarshal([]byte(task.Specification), &spec) != nil || !validTeamIdentifier(spec.IssueID) {
		return teamProtocolError("team_expert_issue_required", 409, "expert task needs its persisted escalation issue")
	}
	issue, err := s.ReadIssue(ctx, owner, spec.IssueID)
	if err != nil {
		return err
	}
	if issue.ProjectID != run.ProjectID || issue.State != "open" {
		return teamProtocolError("team_issue_conflict", 409, "expert task does not match an open owned project issue")
	}
	if issue.ActiveEscalationID != "" {
		var active model.TeamExpertEscalation
		if err = s.DB.WithContext(ctx).Where("id = ? AND issue_id = ?", issue.ActiveEscalationID, issue.ID).First(&active).Error; err != nil {
			return err
		}
		if active.ExpertTaskID == task.ID {
			return ValidateExpertTaskClaimLocked(s.DB.WithContext(ctx), *run, task)
		}
		if active.ExpertTaskID != "" {
			return teamProtocolError("team_expert_claim_conflict", 409, "the issue already has another bounded expert task")
		}
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, run.ID, task.ID)
	if err != nil {
		return err
	}
	if task.State != "ready" || !prepared.Bundle.Ready || prepared.Bundle.QuoteRef == "" {
		return teamProtocolError("team_task_not_ready", 409, "expert task requires frozen inputs and a trusted quote")
	}
	sourceTaskID := issue.InitialTaskID
	var latest model.TeamIssueAttempt
	err = s.DB.WithContext(ctx).Where("issue_id = ?", issue.ID).Order("sequence DESC").First(&latest).Error
	if err == nil {
		sourceTaskID = latest.TaskID
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	claim, err := s.EvaluateAndClaimExpert(ctx, owner, TeamExpertClaimInput{RunID: run.ID, SourceTaskID: sourceTaskID, IssueID: issue.ID, ExpectedIssueVersion: issue.Version, QuoteID: prepared.Bundle.QuoteRef, Feedback: spec.Feedback})
	if err != nil {
		return err
	}
	if claim.Escalation == nil || claim.Decision.Action != "candidate" && claim.Decision.Action != "update_existing" {
		return teamProtocolError("team_expert_escalation_not_eligible", 409, "expert escalation is not eligible: "+claim.Decision.Reason)
	}
	_, err = s.BindExpertClaimTask(ctx, owner, TeamExpertTaskBinding{IssueID: issue.ID, EscalationID: claim.Escalation.ID, TaskID: task.ID, Epoch: claim.Escalation.Epoch, ExpectedVersion: claim.Escalation.Version})
	return err
}

// Input factories use this immutable evidence view instead of substituting a
// model summary for the actual failed actions and verification journals.
func (s TeamRunService) ReadExpertIssueInput(ctx context.Context, owner TeamOwner, issueID string) (*TeamRoleInput, error) {
	issue, err := s.ReadIssue(ctx, owner, issueID)
	if err != nil {
		return nil, err
	}
	var attempts []model.TeamIssueAttempt
	if err = s.DB.WithContext(ctx).Where("issue_id = ?", issue.ID).Order("sequence, id").Find(&attempts).Error; err != nil {
		return nil, err
	}
	initial, initialRun, _, err := s.readExpertOperation(ctx, owner, issue.InitialEvidenceID)
	if err != nil {
		return nil, err
	}
	if initialRun.ProjectID != issue.ProjectID || initial.ResultDigest != issue.InitialEvidenceDigest {
		return nil, teamProtocolError("team_issue_evidence_invalid", 409, "original issue evidence no longer matches its project and digest")
	}
	var objectiveReceipt model.TeamContextReceipt
	if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", initialRun.InputSnapshotID, issue.OwnerKey, issue.ProjectID).First(&objectiveReceipt).Error; err != nil {
		return nil, teamProtocolError("team_expert_evidence_invalid", 409, "expert context snapshot is unavailable")
	}
	var objectiveEnvelope dto.TeamContextEnvelope
	if common.Unmarshal([]byte(objectiveReceipt.EnvelopeJSON), &objectiveEnvelope) != nil {
		return nil, teamProtocolError("team_expert_evidence_invalid", 409, "expert context snapshot is invalid")
	}
	operations := []map[string]any{{"ref": "operation:" + initial.ID, "run_id": initial.RunID, "task_id": initial.TaskID, "state": initial.State, "digest": initial.ResultDigest, "journal": string(initial.ResultJSON)}}
	seen := map[string]bool{initial.ID: true}
	identities := []string{issue.AcceptanceVersion, initial.ResultDigest}
	for _, attempt := range attempts {
		var progress []string
		if common.Unmarshal([]byte(attempt.ProgressJSON), &progress) != nil {
			return nil, teamProtocolError("team_issue_evidence_invalid", 409, "stored progress references are invalid")
		}
		refs := []string{"operation:" + attempt.ActionOperationID, "operation:" + attempt.ResultOperationID}
		refs = append(refs, progress...)
		for _, ref := range refs {
			id := strings.TrimPrefix(ref, "operation:")
			if !strings.HasPrefix(ref, "operation:") {
				return nil, teamProtocolError("team_issue_evidence_invalid", 409, "issue input contains an unverified evidence reference")
			}
			op, run, _, e := s.readExpertOperation(ctx, owner, id)
			if e != nil {
				return nil, e
			}
			if run.ProjectID != issue.ProjectID || id == attempt.ActionOperationID && op.ResultDigest != attempt.ActionDigest || id == attempt.ResultOperationID && op.ResultDigest != attempt.ResultDigest {
				return nil, teamProtocolError("team_issue_evidence_invalid", 409, "issue input references changed or foreign evidence")
			}
			if !seen[id] {
				seen[id] = true
				operations = append(operations, map[string]any{"ref": ref, "run_id": op.RunID, "task_id": op.TaskID, "state": op.State, "digest": op.ResultDigest, "journal": string(op.ResultJSON)})
			}
		}
		identities = append(identities, attempt.Digest)
	}
	body, err := common.Marshal(map[string]any{"schema_version": 1, "issue_id": issue.ID, "project_id": issue.ProjectID, "fault_fingerprint": issue.FaultFingerprint, "initial_input_snapshot_id": issue.InitialInputSnapshotID, "acceptance_version": issue.AcceptanceVersion, "state": issue.State, "objectives": objectiveEnvelope.Objectives, "current_goal": objectiveEnvelope.CurrentGoal, "context_envelope": json.RawMessage(objectiveReceipt.EnvelopeJSON), "attempts": attempts, "operations": operations, "diagnosis_reassessment_policy": teamExpertReassessmentInstruction})
	if err != nil {
		return nil, err
	}
	if len(body) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_expert_evidence_too_large", 409, "complete issue evidence exceeds the role input budget; it was not truncated")
	}
	return &TeamRoleInput{Key: "escalation_evidence", Source: "issue:" + issue.ID, Version: teamScopeKey(identities), State: "loaded", Body: string(body), Digest: TeamBytesDigest(body)}, nil
}

const teamExpertReassessmentInstruction = `When the same issue remains failing after two consecutive distinct, evidenced repair attempts, explicitly reconsider the previous diagnosis. Cite the original action and verification references for both attempts, state why the previous diagnosis may be incomplete or wrong, give at least one alternative explanation and the smallest check that distinguishes it. Review the parent stage's dependency direction and completion definition. A successful verified repair breaks the consecutive-failure sequence; diagnosis reports, retries, waits and environment-blocked attempts are not failed repairs and do not themselves prove recovery. Preserve this issue, its first occurrence, acceptance baseline and remaining budget. Do not recursively create another expert issue, repeat an unchanged failed action, declare the issue fixed, or grant execution. Missing evidence must remain unknown; a proposed check is not an executed check.`

// Releasing a slot never resolves the issue. A diagnosed report needs an actual
// locally committed expert submission; failed needs an actual failed model step.
func (s TeamRunService) FinishExpertClaim(ctx context.Context, owner TeamOwner, input TeamExpertClaimFinish) error {
	if input.State != "diagnosed" && input.State != "failed" && input.State != "canceled" {
		return teamProtocolError("team_expert_finish_invalid", 400, "expert claim outcome cannot resolve an issue")
	}
	issue, err := s.ReadIssue(ctx, owner, input.IssueID)
	if err != nil {
		return err
	}
	var escalation model.TeamExpertEscalation
	if err = s.DB.WithContext(ctx).Where("id = ? AND issue_id = ? AND owner_key = ?", input.EscalationID, issue.ID, issue.OwnerKey).First(&escalation).Error; err != nil {
		return err
	}
	var diagnosedBundle model.TeamRoleBundleRecord
	if input.State == "diagnosed" {
		if err = s.DB.WithContext(ctx).Where("task_id = ? AND run_id = ?", escalation.ExpertTaskID, escalation.RunID).First(&diagnosedBundle).Error; err != nil {
			return teamProtocolError("team_expert_result_required", 409, "diagnosis needs the bound immutable expert bundle")
		}
		bundle, e := decodeTeamRoleBundle(diagnosedBundle)
		if e != nil || bundle.RoleSnapshot.RoleKey != model.TeamRoleTechnicalExpert || diagnosedBundle.InputSnapshotID != escalation.InputSnapshotID || diagnosedBundle.RunVersion != escalation.RunVersion || diagnosedBundle.WorkerEpoch != escalation.WorkerEpoch {
			return teamProtocolError("team_expert_result_required", 409, "diagnosis does not match its original expert bundle")
		}
	}
	resultRef := input.ResultSubmissionID
	if input.State == "failed" {
		resultRef = input.ResultStepID
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", escalation.RunID, issue.OwnerKey).First(&run).Error; e != nil {
			return e
		}
		var current model.TeamIssue
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", issue.ID, issue.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		if e := tx.Where("id = ?", escalation.ID).First(&escalation).Error; e != nil {
			return e
		}
		if escalation.Epoch == input.Epoch && escalation.Version == input.ExpectedVersion+1 && escalation.State == input.State && escalation.ResultRef == resultRef {
			return nil
		}
		if escalation.Epoch != input.Epoch || escalation.Version != input.ExpectedVersion || escalation.State != "claimed" || current.ActiveEscalationID != escalation.ID || current.EscalationEpoch != escalation.Epoch {
			return teamProtocolError("team_expert_claim_conflict", 409, "expert result has a stale slot, epoch or version")
		}
		if input.State != "canceled" && (escalation.RunVersion != run.Version || escalation.WorkerEpoch != run.WorkerEpoch) {
			return teamProtocolError("team_expert_claim_conflict", 409, "superseded expert input must be canceled rather than accepted")
		}
		var count int64
		if e := tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", run.ID, []string{"admitted", "unknown"}).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamProtocolError("team_operations_unresolved", 409, "expert operations must be reconciled before releasing the slot")
		}
		if e := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", run.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return teamProtocolError("team_operations_unresolved", 409, "expert model steps must be reconciled before releasing the slot")
		}
		if input.State == "canceled" && escalation.ExpertTaskID != "" && escalation.RunVersion == run.Version && escalation.WorkerEpoch == run.WorkerEpoch && run.State != "cancel_requested" && run.State != "canceled" && run.State != "awaiting_quiescence" {
			return teamProtocolError("team_expert_claim_conflict", 409, "cancel the assigned execution before releasing its expert slot")
		}
		if input.State == "diagnosed" {
			var submission model.TeamRoleSubmission
			if e := tx.Where("id = ? AND run_id = ? AND task_id = ? AND bundle_id = ? AND state IN ?", input.ResultSubmissionID, run.ID, escalation.ExpertTaskID, diagnosedBundle.ID, []string{"locally_committed", "accepted"}).First(&submission).Error; e != nil {
				return teamProtocolError("team_expert_result_required", 409, "diagnosis needs an actual committed expert role submission")
			}
			if e := tx.Model(&model.TeamRoleBundleRecord{}).Where("id = ? AND digest = ? AND input_snapshot_id = ?", diagnosedBundle.ID, diagnosedBundle.Digest, escalation.InputSnapshotID).Count(&count).Error; e != nil {
				return e
			}
			if count != 1 {
				return teamProtocolError("team_expert_result_required", 409, "expert input bundle changed before accepting its report")
			}
			if e := tx.Model(&model.TeamTask{}).Where("id = ? AND run_id = ? AND role_key = ?", submission.TaskID, run.ID, model.TeamRoleTechnicalExpert).Count(&count).Error; e != nil {
				return e
			}
			if count != 1 {
				return teamProtocolError("team_expert_result_required", 409, "diagnosis must come from the assigned expert")
			}
		} else if input.State == "failed" {
			var latest model.TeamModelStep
			if e := tx.Where("run_id = ? AND task_id = ?", run.ID, escalation.ExpertTaskID).Order("sequence DESC, created_at DESC, id DESC").First(&latest).Error; e != nil {
				return e
			}
			if latest.ID != input.ResultStepID || latest.State != "failed" {
				return teamProtocolError("team_expert_result_required", 409, "failure must remain the latest actual expert model step")
			}
			if e := tx.Model(&model.TeamModelStep{}).Joins("JOIN team_tasks ON team_tasks.id = team_model_steps.task_id").Where("team_model_steps.id = ? AND team_model_steps.run_id = ? AND team_model_steps.task_id = ? AND team_model_steps.state = ? AND team_tasks.role_key = ?", input.ResultStepID, run.ID, escalation.ExpertTaskID, "failed", model.TeamRoleTechnicalExpert).Count(&count).Error; e != nil {
				return e
			}
			if count != 1 {
				return teamProtocolError("team_expert_result_required", 409, "failure needs an actual expert model step")
			}
		}
		changed := tx.Model(&model.TeamExpertEscalation{}).Where("id = ? AND version = ? AND state = ?", escalation.ID, input.ExpectedVersion, "claimed").Updates(map[string]any{"state": input.State, "result_ref": resultRef, "version": input.ExpectedVersion + 1, "updated_at": time.Now().Unix()})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamProtocolError("team_expert_claim_conflict", 409, "expert claim changed before release")
		}
		changed = tx.Model(&model.TeamIssue{}).Where("id = ? AND version = ? AND active_escalation_id = ?", issue.ID, current.Version, escalation.ID).Updates(map[string]any{"active_escalation_id": "", "version": current.Version + 1, "updated_at": time.Now().Unix()})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamProtocolError("team_expert_claim_conflict", 409, "issue changed before release")
		}
		return nil
	})
}
