package service

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// TeamRoleHistoricalCompletionProof is supplied only by a trusted evidence
// adapter, never decoded from an HTTP request. The adapter must verify original
// audit bytes, authenticated account/request correlation, the already-settled
// billing receipt, and closed executor/authority evidence before calling this
// service. Digest strings alone are not a client authorization.
type TeamRoleHistoricalCompletionProof struct {
	Schema                  string `json:"schema"`
	RunID                   string `json:"run_id"`
	TaskID                  string `json:"task_id"`
	StepID                  string `json:"step_id"`
	ClaimID                 string `json:"claim_id"`
	GrantID                 string `json:"grant_id"`
	ClientInstanceID        string `json:"client_instance_id"`
	RoleKey                 string `json:"role_key"`
	RunVersion              int64  `json:"run_version"`
	WorkerEpoch             int64  `json:"worker_epoch"`
	TaskVersion             int64  `json:"task_version"`
	SourceEventSequence     int64  `json:"source_event_sequence"`
	SourceFinishedSHA256    string `json:"source_finished_sha256"`
	RequestKey              string `json:"request_key"`
	RequestDigest           string `json:"request_digest"`
	WireDigest              string `json:"wire_digest"`
	BundleDigest            string `json:"bundle_digest"`
	SentAt                  int64  `json:"sent_at"`
	CompletedAt             string `json:"completed_at"`
	ClosedAt                string `json:"closed_at"`
	RunStartedModelSteps    int    `json:"run_started_model_steps"`
	TaskStartedModelSteps   int    `json:"task_started_model_steps"`
	ReservedQuota           int64  `json:"reserved_quota"`
	SettledQuota            int64  `json:"settled_quota"`
	ActualQuota             int64  `json:"actual_quota"`
	LocalUserID             int    `json:"local_user_id"`
	LocalAnswerUserID       string `json:"local_answer_user_id"`
	BillingUserID           int    `json:"billing_user_id"`
	BillingLogID            int    `json:"billing_log_id"`
	UpstreamRequestID       string `json:"upstream_request_id"`
	ResponseID              string `json:"response_id"`
	Model                   string `json:"model"`
	InputTokens             int64  `json:"input_tokens"`
	OutputTokens            int64  `json:"output_tokens"`
	TerminalSHA256          string `json:"terminal_sha256"`
	ResponseDigest          string `json:"response_digest"`
	SendIntentRequestSHA256 string `json:"send_intent_request_sha256"`
	AuditLineSHA256         string `json:"audit_line_sha256"`
	AuditResponseSHA256     string `json:"audit_response_sha256"`
	BillingReceiptSHA256    string `json:"billing_receipt_sha256"`
	ClosureEvidenceSHA256   string `json:"closure_evidence_sha256"`
}

type TeamRoleHistoricalCompletionResult struct {
	Schema            string `json:"schema"`
	RunID             string `json:"run_id"`
	TaskID            string `json:"task_id"`
	StepID            string `json:"step_id"`
	GrantID           string `json:"grant_id"`
	RunVersion        int64  `json:"run_version"`
	WorkerEpoch       int64  `json:"worker_epoch"`
	RequestKey        string `json:"request_key"`
	RequestDigest     string `json:"request_digest"`
	CompletedAt       string `json:"completed_at"`
	State             string `json:"state"`
	RunState          string `json:"run_state"`
	EvidenceDigest    string `json:"evidence_digest"`
	FinishedSequence  int64  `json:"finished_sequence"`
	ReceiptSequence   int64  `json:"receipt_sequence"`
	ResponseDigest    string `json:"response_digest"`
	ActualQuota       int64  `json:"actual_quota"`
	AlreadyReconciled bool   `json:"already_reconciled"`
}

type teamRoleHistoricalCompletion struct {
	proof  TeamRoleHistoricalCompletionProof
	raw    model.TeamDocument
	result TeamRoleHistoricalCompletionResult
}

func roleHistoricalCompletionInvalid() error {
	return teamProtocolError("team_role_historical_completion_invalid", 409, "role completion requires original terminal, settled billing and closed-executor evidence")
}

// ReconcileVerifiedRoleCompletedResponse imports an existing ordinary role
// response into its original unknown step. It neither sends a request nor calls
// BillingSession.Settle (the external charge already exists), resumes the run,
// changes a grant, or accepts the assistant's semantic decision. The ordinary
// Finish transaction performs the same charge delta and response validation.
func (s TeamRunService) ReconcileVerifiedRoleCompletedResponse(ctx context.Context, owner TeamOwner, raw model.TeamDocument, evidenceDigest string, terminal []byte) (*TeamRoleHistoricalCompletionResult, error) {
	invalid := roleHistoricalCompletionInvalid()
	var p TeamRoleHistoricalCompletionProof
	if len(raw) == 0 || len(raw) > 16384 || !teamSHA256Digest(evidenceDigest) || TeamBytesDigest([]byte(raw)) != evidenceDigest ||
		common.ValidateJSONNoDuplicateObjectKeys([]byte(raw)) != nil || common.DecodeJsonStrict([]byte(raw), &p) != nil ||
		p.Schema != "team-role-historical-completion-evidence/v1" || p.LocalUserID != owner.UserID || p.LocalAnswerUserID != owner.AnswerUserID || p.BillingUserID <= 0 || p.BillingLogID <= 0 ||
		p.RunVersion <= 0 || p.WorkerEpoch <= 0 || p.TaskVersion <= 0 || p.SourceEventSequence <= 0 || p.SentAt <= 0 ||
		p.RunStartedModelSteps <= 0 || p.TaskStartedModelSteps <= 0 || p.ReservedQuota <= 0 || p.SettledQuota < 0 ||
		p.ActualQuota < 0 || p.ActualQuota > math.MaxInt32 || p.InputTokens < 0 || p.OutputTokens < 0 || p.Model == "" {
		return nil, invalid
	}
	for _, id := range []string{p.RunID, p.TaskID, p.StepID, p.ClaimID, p.GrantID, p.ClientInstanceID, p.RequestKey, p.UpstreamRequestID, p.ResponseID} {
		if !validTeamIdentifier(id) {
			return nil, invalid
		}
	}
	for _, digest := range []string{p.SourceFinishedSHA256, p.RequestDigest, p.WireDigest, p.BundleDigest, p.TerminalSHA256, p.ResponseDigest, p.SendIntentRequestSHA256, p.AuditLineSHA256, p.AuditResponseSHA256, p.BillingReceiptSHA256, p.ClosureEvidenceSHA256} {
		if !teamSHA256Digest(digest) {
			return nil, invalid
		}
	}
	completedAt, e1 := time.Parse(time.RFC3339Nano, p.CompletedAt)
	closedAt, e2 := time.Parse(time.RFC3339Nano, p.ClosedAt)
	if e1 != nil || e2 != nil || completedAt.Before(time.Unix(p.SentAt, 0)) || closedAt.Before(completedAt) || closedAt.After(time.Now().Add(5*time.Second)) || TeamBytesDigest(terminal) != p.TerminalSHA256 {
		return nil, invalid
	}
	digest, err := TeamJSONDigest(terminal)
	if err != nil || digest != p.ResponseDigest {
		return nil, invalid
	}
	var response struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage struct {
			Input  int64 `json:"input_tokens"`
			Output int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	missing, valid := teamTerminalUsage(terminal, false, false)
	if missing || !valid || json.Unmarshal(terminal, &response) != nil || response.ID != p.ResponseID || response.Model != p.Model || response.Usage.Input != p.InputTokens || response.Usage.Output != p.OutputTokens {
		return nil, invalid
	}
	var run model.TeamRun
	var task model.TeamTask
	var step model.TeamModelStep
	var claim model.TeamRoleRelayAttempt
	var record model.TeamRoleBundleRecord
	if s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", p.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error != nil ||
		s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", p.TaskID, p.RunID).First(&task).Error != nil ||
		s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND task_id = ?", p.StepID, p.RunID, p.TaskID).First(&step).Error != nil ||
		s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND claim_id = ?", p.StepID, p.RunID, p.ClaimID).First(&claim).Error != nil ||
		s.DB.WithContext(ctx).Where("run_id = ? AND task_id = ?", p.RunID, p.TaskID).First(&record).Error != nil {
		return nil, invalid
	}
	bundle, err := decodeTeamRoleBundle(record)
	if err != nil || bundle.Digest != p.BundleDigest || task.RoleKey == model.TeamRoleArt || task.Purpose == "goal_patrol" {
		return nil, invalid
	}
	h := &teamRoleHistoricalCompletion{proof: p, raw: raw, result: TeamRoleHistoricalCompletionResult{
		Schema: "team-role-historical-completion-reconciliation/v1", RunID: p.RunID, TaskID: p.TaskID, StepID: p.StepID, EvidenceDigest: evidenceDigest,
		GrantID: p.GrantID, RunVersion: p.RunVersion, WorkerEpoch: p.WorkerEpoch, RequestKey: p.RequestKey, RequestDigest: p.RequestDigest, CompletedAt: p.CompletedAt, State: "completed", RunState: "paused",
		FinishedSequence: p.SourceEventSequence + 1, ReceiptSequence: p.SourceEventSequence + 2, ResponseDigest: p.ResponseDigest, ActualQuota: p.ActualQuota,
	}}
	o := &TeamRoleRelay{Service: s, Authorization: &TeamRoleRelayAuthorization{Owner: owner, Run: run, Task: task, Bundle: *bundle}, Step: step, Attempt: claim, historicalCompletion: h}
	o.ObserveResponse(terminal)
	// ObserveResponse proves a terminal but the live adaptor normally supplies
	// usage separately. Historical recovery has no live adaptor: import the
	// exact saved usage member through the same measurement parser.
	var savedUsage struct {
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(terminal, &savedUsage) != nil {
		return nil, invalid
	}
	o.Billing.observeTeamUsageFields(savedUsage.Usage, "verified_historical_completed_response")
	if o.Billing.UsageDocument() == nil {
		return nil, invalid
	}
	// This timestamp is the verified original observation, not a renewed lease
	// or a current-time observation. validateTx also fences the original grant.
	o.terminalObservedAt = completedAt
	o.Billing.BillingStarted()
	o.Billing.recordBilling(int(p.ActualQuota), nil)
	if err := o.Finish(ctx); err != nil {
		return nil, err
	}
	return &h.result, nil
}

func (h *teamRoleHistoricalCompletion) validateTx(tx *gorm.DB, run *model.TeamRun, step *model.TeamModelStep, claim model.TeamRoleRelayAttempt) (bool, error) {
	p, invalid := h.proof, roleHistoricalCompletionInvalid()
	var task model.TeamTask
	var grant model.TeamGrant
	var bundle model.TeamRoleBundleRecord
	if tx.Where("id = ? AND run_id = ?", p.TaskID, p.RunID).First(&task).Error != nil ||
		tx.Where("id = ? AND run_id = ? AND task_id = ?", p.GrantID, p.RunID, p.TaskID).First(&grant).Error != nil ||
		tx.Where("run_id = ? AND task_id = ?", p.RunID, p.TaskID).First(&bundle).Error != nil {
		return false, invalid
	}
	requestDigest, err := TeamJSONDigest([]byte(step.RequestJSON))
	completedAt, _ := time.Parse(time.RFC3339Nano, p.CompletedAt)
	if err != nil || requestDigest != p.RequestDigest || run.ID != p.RunID || run.ClientInstanceID != p.ClientInstanceID || run.UserID != p.LocalUserID || run.AnswerUserID != p.LocalAnswerUserID ||
		run.Version != p.RunVersion || run.WorkerEpoch != p.WorkerEpoch || task.RoleKey != p.RoleKey || task.Model != p.Model || task.Version != p.TaskVersion || task.PlanVersion != p.RunVersion || task.WorkerEpoch != p.WorkerEpoch ||
		step.ID != p.StepID || step.TaskID != p.TaskID || step.GrantID != p.GrantID || step.FlowCheckID != "" || step.Sequence != p.RunStartedModelSteps || step.SentAt != p.SentAt || step.RequestDigest != p.RequestDigest || step.IdempotencyKey != p.RequestKey ||
		claim.ID != p.StepID || claim.RunID != p.RunID || claim.ClaimID != p.ClaimID || claim.WireProtocol != "responses" || claim.WireDigest != p.WireDigest ||
		grant.State != "active" || grant.RunVersion != p.RunVersion || grant.WorkerEpoch != p.WorkerEpoch || grant.FlowCheckID != "" || grant.ReportCorrectionID != "" || grant.TransportRecoveryID != "" || grant.VisualBindingDigest != "" ||
		!completedAt.Before(time.Unix(grant.ExpiresAt, 0)) || bundle.Digest != p.BundleDigest {
		return false, invalid
	}
	var prior []model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", p.RunID, "role.completed_response_reconciled").Find(&prior).Error; err != nil {
		return false, err
	}
	for _, event := range prior {
		var receipt struct {
			Result TeamRoleHistoricalCompletionResult `json:"result"`
			Proof  model.TeamDocument                 `json:"proof"`
		}
		if common.DecodeJsonStrict([]byte(event.Payload), &receipt) != nil {
			return false, invalid
		}
		if receipt.Result.StepID != p.StepID {
			continue
		}
		if receipt.Proof != h.raw || receipt.Result != h.result || event.Sequence != h.result.ReceiptSequence || step.State != "completed" || step.ResponseDigest != p.ResponseDigest || step.ActualQuota != p.ActualQuota || step.ReservedQuota != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed {
			return false, invalid
		}
		h.result.AlreadyReconciled = true
		return true, nil
	}
	if run.State != "paused" || run.EventSequence != p.SourceEventSequence || task.State != "running" || step.State != "unknown" || step.ActualQuota != 0 || step.ReservedQuota != p.ReservedQuota || step.ResponseDigest != "" || len(step.ResponseJSON) != 0 ||
		run.ReservedQuota != p.ReservedQuota || run.SettledQuota != p.SettledQuota || run.StartedModelSteps != p.RunStartedModelSteps || task.StartedModelSteps != p.TaskStartedModelSteps {
		return false, invalid
	}
	var original model.TeamRunEvent
	var fields struct {
		StepID       string `json:"step_id"`
		TaskID       string `json:"task_id"`
		Outcome      string `json:"outcome"`
		ChargedQuota int64  `json:"charged_quota"`
	}
	if tx.Where("run_id = ? AND sequence = ? AND kind = ?", p.RunID, p.SourceEventSequence, "model_step.finished").First(&original).Error != nil || TeamBytesDigest([]byte(original.Payload)) != p.SourceFinishedSHA256 || common.Unmarshal([]byte(original.Payload), &fields) != nil || fields.StepID != p.StepID || fields.TaskID != p.TaskID || fields.Outcome != "unknown" || fields.ChargedQuota != 0 {
		return false, invalid
	}
	var unresolved int64
	if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND id <> ? AND state IN ?", p.RunID, p.StepID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&unresolved).Error; err != nil {
		return false, err
	}
	if unresolved != 0 {
		return false, invalid
	}
	if err := tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", p.RunID, []string{"admitted", "unknown"}).Count(&unresolved).Error; err != nil {
		return false, err
	}
	if unresolved != 0 {
		return false, invalid
	}
	return false, nil
}

func (h *teamRoleHistoricalCompletion) recordTx(tx *gorm.DB, run *model.TeamRun, step model.TeamModelStep) error {
	if step.State != "completed" || step.ResponseDigest != h.proof.ResponseDigest || step.ReservedQuota != 0 || step.ActualQuota != h.proof.ActualQuota || run.EventSequence != h.result.FinishedSequence || run.State != "paused" {
		return roleHistoricalCompletionInvalid()
	}
	return appendTeamRunEvent(tx, run, "role.completed_response_reconciled", struct {
		Result TeamRoleHistoricalCompletionResult `json:"result"`
		Proof  model.TeamDocument                 `json:"proof"`
	}{h.result, h.raw})
}
