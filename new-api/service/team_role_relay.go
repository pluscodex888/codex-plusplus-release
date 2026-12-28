package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type teamRoleRelayContextKey struct{}

// Both trusted entry points use the same ordinary BillingSession observer.
// The only difference is the grant-backed durable step authorization.
type TeamModelRelay interface {
	Validate(*relaycommon.RelayInfo) error
	Reserve(context.Context, *relaycommon.RelayInfo) (int, error)
	BillingStarted()
	ObserveBilling(*relaycommon.RelayInfo)
	ValidateOutbound([]byte) error
	BeginWireSend(context.Context, string, []byte) error
}

func TeamModelRelayFromContext(ctx context.Context) TeamModelRelay {
	if planner := TeamPlannerRelayFromContext(ctx); planner != nil {
		return planner
	}
	if role := TeamRoleRelayFromContext(ctx); role != nil {
		return role
	}
	return nil
}

type TeamRoleRelay struct {
	Service              TeamRunService
	Authorization        *TeamRoleRelayAuthorization
	Step                 model.TeamModelStep
	Attempt              model.TeamRoleRelayAttempt
	Billing              TeamPlannerRelay
	mu                   sync.Mutex
	terminal             []byte
	terminalInvalid      bool
	terminalObservedAt   time.Time
	requestContext       context.Context
	historicalCompletion *teamRoleHistoricalCompletion
}

func WithTeamRoleRelay(ctx context.Context, observer *TeamRoleRelay) context.Context {
	return context.WithValue(ctx, teamRoleRelayContextKey{}, observer)
}
func TeamRoleRelayFromContext(ctx context.Context) *TeamRoleRelay {
	observer, _ := ctx.Value(teamRoleRelayContextKey{}).(*TeamRoleRelay)
	return observer
}
func (o *TeamRoleRelay) Validate(info *relaycommon.RelayInfo) error {
	a := o.Authorization
	if info.UserId != a.Owner.UserID || info.AnswerUserID != a.Owner.AnswerUserID || info.OriginModelName != a.Task.Model || info.ReasoningEffort != a.Task.ReasoningEffort || info.IsStream != a.Stream || info.IsPlayground {
		return teamProtocolError("team_model_authorization_changed", 409, "team identity or frozen model changed")
	}
	return nil
}
func (o *TeamRoleRelay) BillingStarted()                            { o.Billing.BillingStarted() }
func (o *TeamRoleRelay) ObserveBilling(info *relaycommon.RelayInfo) { o.Billing.ObserveBilling(info) }

func (o *TeamRoleRelay) Reserve(ctx context.Context, info *relaycommon.RelayInfo) (int, error) {
	if err := o.Authorization.authorizeExecutionTime(); err != nil {
		return 0, err
	}
	if err := o.Validate(info); err != nil {
		return 0, err
	}
	quota, err := TeamModelQuotaBound(info, len(o.Authorization.Request), o.Authorization.MaxOutputTokens)
	if o.Authorization.Task.RoleKey == model.TeamRoleArt {
		image, ok := info.Request.(*dto.ImageRequest)
		if !ok || image.Model != o.Authorization.Task.Model || strings.TrimSpace(image.Prompt) == "" {
			return 0, teamProtocolError("team_image_quote_invalid", 409, "image request no longer matches the frozen role")
		}
		imageN := uint(1)
		if image.N != nil {
			imageN = *image.N
		}
		quality := strings.TrimSpace(image.Quality)
		if quality == "" {
			quality = "standard"
		}
		digest, digestErr := teamImageQuoteDigest(imageN, image.Size, quality)
		if digestErr != nil || digest != o.Authorization.ImageQuoteDigest {
			return 0, teamProtocolError("team_image_quote_conflict", 409, "image count, size or quality changed after authorization")
		}
		quota, err = TeamImageQuotaBound(info, len(o.Authorization.Request), int(imageN))
	}
	if err != nil {
		return 0, err
	}
	a := o.Authorization
	if a.FlowCheckID != "" {
		return o.reserveFlowCheck(ctx, info, quota)
	}
	digest, err := TeamJSONDigest(a.Request)
	if err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	step := model.TeamModelStep{ID: common.GetUUID(), RunID: a.Run.ID, TaskID: a.Task.ID, GrantID: a.Metadata.GrantID, IdempotencyKey: a.Metadata.ModelStepIdempotencyKey, RequestDigest: digest, RequestJSON: model.TeamDocument(a.Request), State: "reserved", ReservedQuota: int64(quota), CreatedAt: now, UpdatedAt: now}
	step.UsageSnapshotJSON, err = teamUsageSnapshot(info, a.Task.RoleKey, teamUsageRoleName(a.Run, a.Task.RoleKey), a.Task.Purpose)
	if err != nil {
		return 0, err
	}
	attempt := model.TeamRoleRelayAttempt{ID: step.ID, RunID: step.RunID, ClaimID: common.GetUUID(), CreatedAt: now, UpdatedAt: now}
	budgetDeferred := false
	err = o.Service.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant, run, task, err := validateTeamGrantModeTx(tx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, true)
		if err != nil {
			return err
		}
		if run.Version != a.Run.Version || run.WorkerEpoch != a.Run.WorkerEpoch || run.InputSnapshotID != a.Run.InputSnapshotID || task.Model != a.Task.Model || task.ReasoningEffort != a.Task.ReasoningEffort {
			return teamProtocolError("team_role_bundle_conflict", 409, "role assignment changed before reservation")
		}
		if err := a.authorizeExecutionTime(); err != nil {
			return err
		}
		if err := validateReportCorrectionReservation(tx, a, *grant, *run, *task); err != nil {
			return err
		}
		var count int64
		if err = tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", run.ID, a.Metadata.ModelStepIdempotencyKey).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return teamProtocolError("team_step_already_sent", 409, "model step already has a durable reservation; inspect its recorded outcome")
		}
		if err = teamOrdinarySteps(tx, *run).Where("run_id = ? AND state IN ?", run.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return teamProtocolError("team_step_request_active", 409, "another model step has not been reconciled")
		}
		// A previously rejected key remains a rejection, even if somebody later
		// changes its budget. A future recovery contract must use its own key.
		previouslyRejected, err := checkTeamBudgetRejectedRequest(tx, a, *run, *task, digest)
		if err != nil {
			return err
		}
		if previouslyRejected {
			budgetDeferred = true
			return nil
		}
		if err = validateTeamRoleRequestBudget(a, *task); err != nil {
			return err
		}
		if task.StartedModelSteps >= task.MaxModelSteps {
			// Commit the diagnostic obligation before returning the unchanged
			// rejection. Returning that error inside this transaction would lose
			// the recovery checkpoint together with the denied reservation.
			if err := recordTeamTaskBudgetWait(tx, run, *task, now); err != nil {
				return err
			}
			if err := recordTeamBudgetRejectedRequest(tx, a, run, *task, digest, now); err != nil {
				return err
			}
			budgetDeferred = true
			return nil
		}
		if err = validateTeamWorkstreamBudget(tx, *run, int64(quota)); err != nil {
			return err
		}
		if err = consumeTeamTaskBudgetDecision(tx, a, *run, *task, step.ID, now); err != nil {
			return err
		}
		if err = consumeTeamReportCorrectionTx(tx, a, step.ID, now); err != nil {
			return err
		}
		if err = consumeTeamRoleTransportRecoveryTx(tx, a, step.ID); err != nil {
			return err
		}
		run.StartedModelSteps++
		step.Sequence = run.StartedModelSteps
		run.ReservedQuota += int64(quota)
		run.UpdatedAt = now
		if err = tx.Save(run).Error; err != nil {
			return err
		}
		if err = tx.Model(&model.TeamTask{}).Where("id = ?", task.ID).Update("started_model_steps", task.StartedModelSteps+1).Error; err != nil {
			return err
		}
		if err = tx.Create(&step).Error; err != nil {
			return err
		}
		if err = tx.Create(&attempt).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(tx, run, "model_step.reserved", map[string]any{"step_id": step.ID, "task_id": task.ID})
	})
	if err != nil {
		return 0, err
	}
	if budgetDeferred {
		return 0, teamProtocolError("team_budget_exhausted", 409, "team execution budget is exhausted")
	}
	o.Step, o.Attempt = step, attempt
	return quota, nil
}

// Validate the protected Responses fields after ordinary compatibility repair
// and tool codec conversion. Channel overrides cannot change execution inputs.
func (o *TeamRoleRelay) ValidateOutbound(raw []byte) error {
	if o.Authorization != nil && o.Authorization.Task.RoleKey == model.TeamRoleArt {
		if len(raw) == 0 || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
			return errors.New("invalid team image wire request")
		}
		var body map[string]json.RawMessage
		if common.Unmarshal(raw, &body) != nil || body == nil {
			return errors.New("invalid team image wire request")
		}
		var modelName string
		if common.Unmarshal(body["model"], &modelName) != nil || modelName != o.Authorization.Task.Model {
			return teamProtocolError("team_model_input_changed", 409, "channel conversion changed frozen image model")
		}
		if _, ok := body["prompt"]; !ok {
			return teamProtocolError("team_model_input_changed", 409, "channel conversion removed the frozen image prompt")
		}
		var image dto.ImageRequest
		var frozen map[string]json.RawMessage
		if common.Unmarshal(raw, &image) != nil || common.Unmarshal(o.Authorization.Request, &frozen) != nil {
			return teamProtocolError("team_model_input_changed", 409, "channel conversion produced an invalid image request")
		}
		count := uint(1)
		if image.N != nil {
			count = *image.N
		}
		digest, err := teamImageQuoteDigest(count, image.Size, image.Quality)
		if err != nil || digest != o.Authorization.ImageQuoteDigest || (image.Stream != nil && *image.Stream) != o.Authorization.Stream {
			return teamProtocolError("team_image_quote_conflict", 409, "channel conversion changed frozen image execution settings")
		}
		wanted, e1 := TeamJSONDigest(frozen["prompt"])
		actual, e2 := TeamJSONDigest(body["prompt"])
		if e1 != nil || e2 != nil || wanted != actual {
			return teamProtocolError("team_model_input_changed", 409, "channel conversion changed the frozen image prompt")
		}
		return nil
	}
	// The provider boundary removes internal Responses input items before
	// conversion. Canonicalize the frozen request with the same boundary rule
	// before comparing the converted wire, otherwise an authorized request that
	// contains additional_tools is rejected as a changed team input.
	// ResponsesHelper projects the API-key browser tool contract before codec
	// conversion. Apply that same deterministic projection to this derived
	// comparison copy; never rewrite the frozen authorization or accept a
	// different tool schema, argument, receipt or caller instruction.
	expected, _, err := responsescompat.StripInternalResponsesItemsWithAudit(responsescompat.ProjectBrowser(o.Authorization.Request))
	if err != nil {
		return err
	}
	// Match the non-GPT provider projection without changing the frozen
	// authorization or weakening comparisons of real content/unknown fields.
	expected, _, err = responsescompat.StripCodexHistoryMetadataWithAudit(expected, o.Authorization.Task.Model)
	if err != nil {
		return err
	}
	expected, err = responsescompat.NormalizeRequestToolIDs(expected)
	if err != nil {
		return err
	}
	family := strings.ToLower(o.Authorization.Task.Model)
	if strings.HasPrefix(family, "glm-") {
		_, expected, err = glmbridge.NewCodec(expected)
	} else if strings.HasPrefix(family, "grok-") || strings.HasPrefix(family, "gemini-") || strings.HasPrefix(family, "deepseek-") {
		_, expected, err = glmbridge.NewFunctionToolCodec(expected)
	}
	if err != nil {
		return err
	}
	var want, got map[string]json.RawMessage
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &got) != nil || common.Unmarshal(expected, &want) != nil {
		return errors.New("invalid team wire request")
	}
	for _, key := range []string{"model", "instructions", "input", "tools", "max_output_tokens"} {
		left, right := want[key], got[key]
		if key == "tools" && (len(left) == 0 || string(left) == "[]") && (len(right) == 0 || string(right) == "[]") {
			continue
		}
		ld, le := TeamJSONDigest(left)
		rd, re := TeamJSONDigest(right)
		if le != nil || re != nil || ld != rd {
			return teamProtocolError("team_model_input_changed", 409, "channel conversion changed frozen role inputs")
		}
	}
	var wire struct {
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Stream bool `json:"stream"`
	}
	if common.Unmarshal(raw, &wire) != nil || wire.Reasoning.Effort != o.Authorization.Task.ReasoningEffort || wire.Stream != o.Authorization.Stream {
		return teamProtocolError("team_model_input_changed", 409, "channel conversion changed frozen role execution settings")
	}
	return nil
}

func (o *TeamRoleRelay) BeginWireSend(ctx context.Context, protocol string, raw []byte) error {
	if err := o.Authorization.authorizeExecutionTime(); err != nil {
		return err
	}
	if o.Attempt.ID == "" {
		return teamProtocolError("team_step_unreserved", 409, "model step has no durable reservation")
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil {
		return err
	}
	a := o.Authorization
	err = o.Service.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant, run, task, err := validateTeamGrantModeTx(tx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, true)
		if err != nil {
			return err
		}
		if err := a.authorizeExecutionTime(); err != nil {
			return err
		}
		if grant.FlowCheckID != "" || teamAutomaticPatrolTask(*task) {
			if err := requireTeamPatrolActivity(tx, run.UserID, time.Now().Unix()); err != nil {
				return err
			}
		}
		if _, err := readReportCorrectionTx(tx, *grant, *run, *task, a.Bundle); err != nil {
			return err
		}
		if successor, err := readReportSuccessorTx(tx, *grant, *run, *task, true); err != nil {
			return err
		} else if successor != nil && (successor.State != "consumed" || successor.FirstModelStepID != o.Step.ID || successor.NewRequestKey != a.Metadata.ModelStepIdempotencyKey || successor.NewClientCanonicalDigest != a.clientCanonicalDigest) {
			return reportSuccessorDenied()
		}
		if recovery, err := readTeamRoleTransportRecoveryTx(tx, *grant, *run, *task, true); err != nil {
			return err
		} else if recovery != nil && recovery.FirstModelStepID == o.Step.ID {
			if recovery.NewRequestKey != a.Metadata.ModelStepIdempotencyKey || recovery.NewClientCanonicalDigest != a.clientCanonicalDigest || recovery.FirstWireDigest != "" {
				return roleTransportRecoveryDenied()
			}
			if err = tx.Model(&model.TeamRoleTransportRecovery{}).Where("id = ?", recovery.ID).Update("first_wire_digest", digest).Error; err != nil {
				return err
			}
		}
		changed := tx.Model(&model.TeamRoleRelayAttempt{}).Where("id = ? AND claim_id = ? AND wire_digest = ?", o.Attempt.ID, o.Attempt.ClaimID, "").Updates(map[string]any{"wire_protocol": protocol, "wire_digest": digest, "updated_at": time.Now().Unix()})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamProtocolError("team_step_already_sent", 409, "model step cannot be sent again")
		}
		changed = tx.Model(&model.TeamModelStep{}).Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ? AND state = ?", o.Step.ID, run.ID, task.ID, a.Metadata.GrantID, "reserved").Updates(map[string]any{"state": "sent", "sent_at": time.Now().Unix(), "updated_at": time.Now().Unix()})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamProtocolError("team_step_already_sent", 409, "model step cannot be sent again")
		}
		if err := advanceTeamDispatchTx(tx, *run, *task, *grant, TeamDispatchSent, "", nil); err != nil {
			return err
		}
		if err := recordTeamTaskExecutionStart(tx, *run, *task, grant.ID, time.Now().Unix()); err != nil {
			return err
		}
		if grant.FlowCheckID != "" {
			return tx.Model(&model.TeamGoalPatrolCheck{}).Where("id = ? AND original_model_step_id = ?", grant.FlowCheckID, o.Step.ID).Updates(map[string]any{"state": "sent", "reason_code": "relay_sent", "revision": gorm.Expr("revision + 1")}).Error
		}
		return appendTeamRunEvent(tx, run, "model_step.sent", map[string]any{"step_id": o.Step.ID, "task_id": task.ID, "wire_protocol": protocol})
	})
	if err == nil {
		o.Billing.startRelayObservation(time.Now())
	}
	return err
}

// Only the canonical response terminal, not EOF or [DONE], is evidence of a
// completed generation. Missing usage requires trusted fixed-price billing.
func (o *TeamRoleRelay) ObserveResponse(raw []byte) {
	if o.Authorization != nil && o.Authorization.Task.RoleKey == model.TeamRoleArt {
		o.ObserveImageResponse(raw)
		return
	}
	o.Billing.mu.Lock()
	missing, valid := teamTerminalUsage(raw, false, o.Billing.fixedPriceUsageOptional)
	o.Billing.mu.Unlock()
	if valid {
		o.ObserveBillingResponse(raw)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !valid {
		o.terminalInvalid = true
		return
	}
	if len(o.terminal) > 0 {
		a, _ := TeamJSONDigest(o.terminal)
		b, _ := TeamJSONDigest(raw)
		if a != b || missing {
			o.terminalInvalid = true
			o.Billing.mu.Lock()
			o.Billing.providerTerminalInvalid = true
			o.Billing.mu.Unlock()
		}
		return
	}
	o.terminal = append([]byte(nil), raw...)
	o.terminalObservedAt = time.Now()
}

// ObserveImageResponse records an image JSON response or a canonical
// image_generation.completed event. Image responses do not carry Responses
// token usage, so their terminal proof is the complete data/event envelope;
// partial SSE frames and [DONE] alone are deliberately rejected.
func (o *TeamRoleRelay) ObserveImageResponse(raw []byte) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "[DONE]" || common.ValidateJSONNoDuplicateObjectKeys([]byte(trimmed)) != nil {
		o.mu.Lock()
		o.terminalInvalid = true
		o.mu.Unlock()
		return
	}
	var envelope struct {
		Type  string            `json:"type"`
		Data  []json.RawMessage `json:"data"`
		Usage json.RawMessage   `json:"usage"`
	}
	if common.Unmarshal([]byte(trimmed), &envelope) != nil || (envelope.Type != "image_generation.completed" && len(envelope.Data) == 0) {
		o.mu.Lock()
		o.terminalInvalid = true
		o.mu.Unlock()
		return
	}
	if o.Authorization != nil && o.Authorization.ImageN > 0 {
		items, err := decodeTeamImageData([]byte(trimmed))
		if err != nil || uint(len(items)) != o.Authorization.ImageN {
			o.mu.Lock()
			o.terminalInvalid = true
			o.mu.Unlock()
			return
		}
	}
	o.Billing.observeTeamUsageFields(envelope.Usage, "provider_image_usage_envelope")
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.terminal) > 0 {
		a, _ := TeamJSONDigest(o.terminal)
		b, _ := TeamJSONDigest([]byte(trimmed))
		if a != b {
			o.terminalInvalid = true
		}
		return
	}
	o.terminal = []byte(trimmed)
	o.terminalObservedAt = time.Now()
}

func (o *TeamRoleRelay) Finish(ctx context.Context) error {
	if o.Attempt.ID == "" {
		return nil
	}
	relayDurationMS := o.Billing.finishRelayObservation(time.Now())
	response, complete := o.TerminalResponse()
	o.mu.Lock()
	terminalObservedAt := o.terminalObservedAt
	o.mu.Unlock()
	known, actual := o.Billing.BillingOutcome()
	if actual < 0 || actual > math.MaxInt32 {
		return teamProtocolError("team_accounting_conflict", 409, "model billing requires reconciliation")
	}
	digest := ""
	if complete {
		var err error
		digest, err = TeamJSONDigest(response)
		if err != nil {
			return err
		}
	}
	a := o.Authorization
	storedResponse, storedDigest := response, ""
	if complete && a.Task.RoleKey == model.TeamRoleArt {
		storedResponse = sanitizeTeamImageResponse(response)
		var err error
		storedDigest, err = TeamJSONDigest(storedResponse)
		if err != nil {
			return err
		}
	}
	err := teamLifecycleTransaction(ctx, o.Service.DB, a.Run.ID, func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", a.Run.ID, teamScopeKey(a.Owner.UserID, a.Owner.AnswerUserID)).First(&run).Error; err != nil {
			return err
		}
		var claim model.TeamRoleRelayAttempt
		if err := tx.Where("id = ? AND claim_id = ?", o.Attempt.ID, o.Attempt.ClaimID).First(&claim).Error; err != nil {
			return err
		}
		var step model.TeamModelStep
		if err := tx.Where("id = ? AND run_id = ?", o.Step.ID, run.ID).First(&step).Error; err != nil {
			return err
		}
		if o.historicalCompletion != nil {
			already, err := o.historicalCompletion.validateTx(tx, &run, &step, claim)
			if err != nil || already {
				return err
			}
		}
		if step.State != "reserved" && step.State != "sent" && step.State != "unknown" {
			if step.ActualQuota == actual && step.ResponseDigest == digest {
				return nil
			}
			return teamProtocolError("team_step_conflict", 409, "model completion conflicts with the recorded outcome")
		}
		state := "unknown"
		visualRevoked := false
		if o.requestContext != nil && errors.Is(context.Cause(o.requestContext), errTeamVisualGrantRevoked) {
			decision, err := teamVisualGrantRevocation(tx, run, step.GrantID, true)
			if err != nil {
				return err
			}
			visualRevoked = decision != ""
		}
		if step.State == "reserved" && known {
			state = "failed"
		}
		if (step.State == "sent" || step.State == "unknown") && complete && known {
			state = "completed"
		}
		// First valid terminal observation is the linearization point. A late
		// original result is retained and charged, but never authorizes handoff
		// or another model/tool execution. Billing delay cannot turn an on-time
		// observed result into a timeout.
		if state == "completed" && (a.Bundle.ExecutionLifetime != nil || a.ReportCorrection != nil || a.TransportRecovery != nil) && !terminalObservedAt.Before(time.Unix(a.executionDeadline(), 0)) {
			state = "discarded"
		}
		if visualRevoked && known {
			if complete {
				state = "discarded"
			} else {
				state = "canceled"
			}
		}
		if state == "completed" && (run.Version != a.Run.Version || run.WorkerEpoch != a.Run.WorkerEpoch || run.State == "cancel_requested" || run.State == "canceled") {
			state = "discarded"
		}
		if known || actual > 0 {
			delta := actual - step.ActualQuota
			if delta < 0 {
				return teamProtocolError("team_accounting_conflict", 409, "recorded charge cannot be silently reduced")
			}
			released := step.ReservedQuota
			if state == "unknown" {
				released = min(delta, step.ReservedQuota)
			}
			run.ReservedQuota -= released
			step.ReservedQuota -= released
			run.SettledQuota += delta
			step.ActualQuota = actual
			if run.ReservedQuota < 0 {
				return teamProtocolError("team_accounting_conflict", 409, "model budget ledger needs reconciliation")
			}
		}
		step.State = state
		step.UpdatedAt = time.Now().Unix()
		step.BillingConfirmed = &known
		if step.RelayDurationMS == nil {
			step.RelayDurationMS = relayDurationMS
		}
		step.UsageJSON = o.Billing.UsageDocument()
		if state == "completed" || state == "discarded" {
			step.ResponseJSON = model.TeamDocument(storedResponse)
			step.ResponseDigest = digest
			if a.Task.RoleKey == model.TeamRoleArt {
				step.StoredResponseDigest = storedDigest
			}
			if state == "completed" && a.Task.RoleKey == model.TeamRoleArt {
				if err := RecordTeamImageManifestTx(tx, a, step, response, digest); err != nil {
					return err
				}
			}
		}
		patrol := false
		if step.FlowCheckID != "" {
			if err := finishTeamFlowCheckTx(tx, run, step, complete && known && (state == "completed" || state == "discarded") && run.State != "cancel_requested" && run.State != "canceled" && run.OwnerKey == a.Run.OwnerKey && run.UserID == a.Run.UserID && run.AnswerUserID == a.Run.AnswerUserID && run.ClientInstanceID == a.Run.ClientInstanceID && run.SessionID == a.Run.SessionID && run.WorkspaceID == a.Run.WorkspaceID && run.WorkspaceEpoch == a.Run.WorkspaceEpoch); err != nil {
				return err
			}
		} else {
			var err error
			patrol, err = finishTeamPatrolControlStep(tx, &run, step)
			if err != nil {
				return err
			}
		}
		if ((step.FlowCheckID == "" && (state == "unknown" || state == "failed" && !patrol)) || run.SettledQuota+run.ReservedQuota > run.MaxCostQuota) && run.State == "running" {
			run.State = "paused"
		}
		if err := tx.Save(&step).Error; err != nil {
			return err
		}
		if err := tx.Save(&run).Error; err != nil {
			return err
		}
		if step.FlowCheckID != "" {
			return nil
		}
		if err := appendTeamRunEvent(tx, &run, "model_step.finished", map[string]any{"step_id": step.ID, "task_id": step.TaskID, "outcome": state, "charged_quota": step.ActualQuota}); err != nil {
			return err
		}
		if o.historicalCompletion != nil {
			return o.historicalCompletion.recordTx(tx, &run, step)
		}
		return nil
	})
	if err == nil && o.requestContext != nil && errors.Is(context.Cause(o.requestContext), errTeamVisualGrantRevoked) {
		_, err = reconcileTeamVisualGrant(ctx, o.Service.DB, o.Authorization.Metadata.GrantID)
	}
	return err
}

func (o *TeamRoleRelay) TerminalResponse() ([]byte, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	complete := len(o.terminal) > 0 && !o.terminalInvalid
	o.Billing.mu.Lock()
	if o.Billing.terminalWithoutUsage {
		complete = complete && o.Billing.ordinaryBillingSettled && o.Billing.billingError == nil && !o.Billing.providerTerminalInvalid
	}
	o.Billing.mu.Unlock()
	return append([]byte(nil), o.terminal...), complete
}

// Request cancellation is independent of the caller connection. The Relay
// request context still cancels on either disconnect or an explicit Run stop.
var teamRoleRelayRequests = struct {
	sync.Mutex
	active map[string]map[string]teamRelayRequest
}{active: map[string]map[string]teamRelayRequest{}}

type teamRelayRequest struct {
	cancel   context.CancelCauseFunc
	ctx      context.Context
	observer *TeamRoleRelay
}

func RegisterTeamRoleRelayRequest(ctx context.Context, runID string) (context.Context, func()) {
	return registerTeamRoleRelayRequest(ctx, runID, nil)
}

// Only the trusted authorization can opt into visual checks. Direct requests,
// planners, and ordinary team grants retain the old zero-polling path.
func RegisterTeamAuthorizedRoleRelayRequest(ctx context.Context, observer *TeamRoleRelay) (context.Context, func()) {
	return registerTeamRoleRelayRequest(ctx, observer.Authorization.Run.ID, observer)
}

func registerTeamRoleRelayRequest(ctx context.Context, runID string, observer *TeamRoleRelay) (context.Context, func()) {
	deadlineCancel := func() {}
	if observer != nil && observer.Authorization.FlowCheckID != "" {
		ctx, deadlineCancel = context.WithDeadline(ctx, time.Unix(observer.Authorization.Bundle.Deadline, 0))
	} else if observer != nil && (observer.Authorization.Bundle.ExecutionLifetime != nil || observer.Authorization.ReportCorrection != nil || observer.Authorization.TransportRecovery != nil) {
		ctx, deadlineCancel = context.WithDeadline(ctx, time.Unix(observer.Authorization.executionDeadline(), 0))
	}
	ctx, cancel := context.WithCancelCause(ctx)
	if observer != nil {
		observer.requestContext = ctx
	}
	id := common.GetUUID()
	teamRoleRelayRequests.Lock()
	if teamRoleRelayRequests.active[runID] == nil {
		teamRoleRelayRequests.active[runID] = map[string]teamRelayRequest{}
	}
	teamRoleRelayRequests.active[runID][id] = teamRelayRequest{cancel: cancel, ctx: ctx, observer: observer}
	teamRoleRelayRequests.Unlock()
	if observer != nil && len(observer.Authorization.Bundle.VisualDesignRefs) > 0 {
		startTeamVisualRequestMonitor()
	}
	return ctx, func() {
		deadlineCancel()
		cancel(nil)
		teamRoleRelayRequests.Lock()
		delete(teamRoleRelayRequests.active[runID], id)
		if len(teamRoleRelayRequests.active[runID]) == 0 {
			delete(teamRoleRelayRequests.active, runID)
		}
		teamRoleRelayRequests.Unlock()
		wakeTeamVisualRequestMonitor()
	}
}
func CancelTeamRoleRelayRequests(runID string) {
	teamRoleRelayRequests.Lock()
	defer teamRoleRelayRequests.Unlock()
	for _, request := range teamRoleRelayRequests.active[runID] {
		request.cancel(nil)
	}
}

// Called after the shared Reserve hook, before any upstream bytes are sent.
func (o *TeamRoleRelay) SetStepHeader(c *gin.Context) {
	if o.Step.ID != "" {
		c.Header("X-AiOpenTool-Team-Step-Id", o.Step.ID)
	}
}
