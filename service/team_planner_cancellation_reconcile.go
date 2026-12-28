package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type plannerCancellationLedger struct {
	Request struct {
		RequestID      string `json:"request_id"`
		UserID         int    `json:"user_id"`
		State          string `json:"state"`
		OriginalDigest string `json:"original_digest"`
		RequestDigest  string `json:"request_digest"`
		RequestedModel string `json:"requested_model"`
		CurrentStage   int    `json:"current_stage"`
		UpdatedAt      int64  `json:"updated_at"`
	} `json:"request"`
	Stages []struct {
		RequestID        string `json:"request_id"`
		StageIndex       int    `json:"stage_index"`
		BillingReference string `json:"billing_reference"`
		State            string `json:"state"`
		ReservedQuota    int64  `json:"reserved_quota"`
		ActualQuota      int64  `json:"actual_quota"`
		OutputCommitted  int    `json:"output_committed"`
		UsagePending     int    `json:"usage_pending"`
		ReceiptDigest    string `json:"receipt_digest"`
		ReceiptJSON      string `json:"receipt_json"`
	} `json:"stages"`
	Operations []struct {
		OperationKey     string `json:"operation_key"`
		BillingReference string `json:"billing_reference"`
		Kind             string `json:"kind"`
		Amount           int64  `json:"amount"`
	} `json:"operations"`
	Bounded bool `json:"bounded"`
}

type TeamPlannerCancellationReconciliation struct {
	RunID             string `json:"run_id"`
	AttemptID         string `json:"attempt_id"`
	RequestID         string `json:"request_id"`
	EvidenceDigest    string `json:"evidence_digest"`
	State             string `json:"state"`
	ReleasedQuota     int64  `json:"released_quota"`
	AlreadyReconciled bool   `json:"already_reconciled"`
}

func plannerCancellationInvalid() error {
	return teamProtocolError("team_planner_cancellation_evidence_invalid", 409, "requires exact authenticated terminal request and complete refund ledger")
}

func cancellationFieldsPresent(raw json.RawMessage, fields ...string) bool {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return false
	}
	for _, field := range fields {
		if len(object[field]) == 0 || string(object[field]) == "null" {
			return false
		}
	}
	return true
}

func cancellationLedgerComplete(raw []byte) bool {
	var snapshot struct {
		Request    json.RawMessage   `json:"request"`
		Stages     []json.RawMessage `json:"stages"`
		Operations []json.RawMessage `json:"operations"`
	}
	if json.Unmarshal(raw, &snapshot) != nil || !cancellationFieldsPresent(snapshot.Request, "request_id", "user_id", "state", "original_digest", "request_digest", "requested_model", "current_stage", "updated_at") {
		return false
	}
	for _, stage := range snapshot.Stages {
		if !cancellationFieldsPresent(stage, "request_id", "stage_index", "billing_reference", "state", "reserved_quota", "actual_quota", "output_committed", "usage_pending", "receipt_digest", "receipt_json") {
			return false
		}
	}
	for _, op := range snapshot.Operations {
		if !cancellationFieldsPresent(op, "operation_key", "billing_reference", "kind", "amount") {
			return false
		}
	}
	return true
}

// Historical responses projection v1: BeginWireSend pinned the object before
// channel.withCurrentModelIdentity appended this exact routing-only suffix.
// Remove exactly one known suffix and require the ENTIRE remaining object's
// canonical digest to match the immutable original. Arbitrary prompt edits,
// tool changes, model changes or unknown projection versions remain rejected.
func plannerCancellationWireMatches(wire []byte, identity model.TeamPlannerAttempt) bool {
	digest, err := TeamJSONDigest(wire)
	if err != nil {
		return false
	}
	if digest == identity.WireDigest {
		return true
	}
	m := identity.Model
	if identity.WireProtocol != "responses" || !(m == "glm-5.3" || m == "glm-5.3-flash" || strings.HasPrefix(m, "deepseek")) {
		return false
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(wire, &body) != nil {
		return false
	}
	var instructions, modelName string
	if json.Unmarshal(body["instructions"], &instructions) != nil || json.Unmarshal(body["model"], &modelName) != nil || modelName != m {
		return false
	}
	suffix := fmt.Sprintf("\n\n[Current request model identity]\nThe server selected model ID %q for this request. When asked which model you are, state this exact ID. Earlier assistant self-identification and the application's name do not identify the current model. Do not invent a different model, version, supplier, or deployment channel. This is routing metadata, not a claim that the model can independently inspect its weights.", m)
	if !strings.HasSuffix(instructions, suffix) {
		return false
	}
	body["instructions"], err = json.Marshal(strings.TrimSuffix(instructions, suffix))
	if err != nil {
		return false
	}
	before, err := json.Marshal(body)
	if err != nil {
		return false
	}
	digest, err = TeamJSONDigest(before)
	return err == nil && digest == identity.WireDigest
}

func validatePlannerCancellationLedger(raw, wire []byte, digest string, upstreamUserID int, identity model.TeamPlannerAttempt) (*plannerCancellationLedger, error) {
	invalid := plannerCancellationInvalid()
	if len(raw) == 0 || len(raw) > 1048576 || len(wire) == 0 || len(wire) > 4194304 || upstreamUserID <= 0 || !validPlannerProofDigest(digest) || TeamBytesDigest(raw) != digest || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || !cancellationLedgerComplete(raw) {
		return nil, invalid
	}
	var p plannerCancellationLedger
	if json.Unmarshal(raw, &p) != nil {
		return nil, invalid
	}
	r := p.Request
	if !plannerCancellationWireMatches(wire, identity) || r.OriginalDigest != TeamBytesDigest(wire) || r.RequestedModel != identity.Model || r.UserID != upstreamUserID || r.State != "canceled" || r.RequestID == "" || !validPlannerProofDigest(r.RequestDigest) || !p.Bounded || r.CurrentStage < 0 || r.CurrentStage >= 17 || len(p.Stages) != r.CurrentStage+1 || len(p.Operations) != 2*len(p.Stages) || r.UpdatedAt <= 0 || r.UpdatedAt > time.Now().Unix()+5 {
		return nil, invalid
	}
	indexes := map[int]bool{}
	quotas := map[string]int64{}
	for _, stage := range p.Stages {
		if stage.RequestID != r.RequestID || stage.StageIndex < 0 || stage.StageIndex > r.CurrentStage || indexes[stage.StageIndex] || stage.BillingReference == "" || stage.State != "refunded" || stage.ReservedQuota <= 0 || stage.ActualQuota != 0 || stage.OutputCommitted != 0 || stage.UsagePending != 0 || !validPlannerProofDigest(stage.ReceiptDigest) || TeamBytesDigest([]byte(stage.ReceiptJSON)) != stage.ReceiptDigest || common.ValidateJSONNoDuplicateObjectKeys([]byte(stage.ReceiptJSON)) != nil {
			return nil, invalid
		}
		if _, exists := quotas[stage.BillingReference]; exists {
			return nil, invalid
		}
		var receipt struct {
			RequestID        string `json:"request_id"`
			RequestDigest    string `json:"request_digest"`
			BillingReference string `json:"billing_reference"`
			StageIndex       int    `json:"stage_index"`
			Kind             string `json:"kind"`
			Outcome          string `json:"outcome"`
		}
		if json.Unmarshal([]byte(stage.ReceiptJSON), &receipt) != nil || receipt.RequestID != r.RequestID || receipt.RequestDigest != r.RequestDigest || receipt.StageIndex != stage.StageIndex || receipt.BillingReference != stage.BillingReference || receipt.Kind != "receipt" || (receipt.Outcome != "failure" && receipt.Outcome != "canceled") {
			return nil, invalid
		}
		indexes[stage.StageIndex] = true
		quotas[stage.BillingReference] = stage.ReservedQuota
	}
	seen := map[string]bool{}
	for _, op := range p.Operations {
		quota, exists := quotas[op.BillingReference]
		if !exists || op.Amount != quota || (op.Kind != "reserve" && op.Kind != "refund") || op.OperationKey != op.BillingReference+":"+op.Kind || seen[op.OperationKey] {
			return nil, invalid
		}
		seen[op.OperationKey] = true
	}
	return &p, nil
}

// ReconcileVerifiedCancellation is a trusted maintenance adapter, never an HTTP
// or model input. Its caller verifies the authenticated server snapshot, pins
// its archived digest, and binds upstreamUserID to the original transport login.
// A digest is integrity, not authentication. All stages must be fetched without
// truncation. No request is sent and no upstream ledger or run permission changes.
func (s TeamPlannerService) ReconcileVerifiedCancellation(ctx context.Context, identity model.TeamPlannerAttempt, upstreamUserID int, raw, wire []byte, expectedDigest string) (*TeamPlannerCancellationReconciliation, error) {
	p, err := validatePlannerCancellationLedger(raw, wire, expectedDigest, upstreamUserID, identity)
	if err != nil {
		return nil, err
	}
	var result *TeamPlannerCancellationReconciliation
	err = teamLifecycleTransaction(ctx, s.DB, identity.RunID, func(tx *gorm.DB) error {
		invalid := plannerCancellationInvalid()
		var run model.TeamRun
		var step model.TeamModelStep
		var saved model.TeamPlannerAttempt
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", identity.RunID, identity.OwnerKey).First(&run).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", identity.ID, run.ID).First(&step).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", identity.ID, run.ID, run.OwnerKey).First(&saved).Error; err != nil {
			return err
		}
		// Compare the immutable original attempt, not the current run version.
		if identity.ClaimID == "" || identity.ClaimID != saved.ClaimID || identity.RequestDigest != saved.RequestDigest || identity.WireDigest != saved.WireDigest || identity.WireProtocol != saved.WireProtocol || identity.RunVersion != saved.RunVersion || identity.WorkerEpoch != saved.WorkerEpoch || identity.Model != saved.Model || step.RequestDigest != saved.RequestDigest || step.TaskID != "" || step.GrantID != "" || step.SentAt <= 0 || p.Request.UpdatedAt < step.SentAt || step.ActualQuota != 0 || step.ResponseDigest != "" || step.StoredResponseDigest != "" || len(step.ResponseJSON) != 0 {
			return invalid
		}
		var events []model.TeamRunEvent
		if err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.cancellation_reconciled").Find(&events).Error; err != nil {
			return err
		}
		for _, event := range events {
			var prior TeamPlannerCancellationReconciliation
			if json.Unmarshal([]byte(event.Payload), &prior) != nil {
				return invalid
			}
			if prior.AttemptID != saved.ID {
				continue
			}
			if prior.EvidenceDigest != expectedDigest || prior.RequestID != p.Request.RequestID || step.State != "failed" || step.ReservedQuota != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed {
				return invalid
			}
			prior.AlreadyReconciled = true
			result = &prior
			return nil
		}
		if step.State != "unknown" || step.ReservedQuota < 0 || run.ReservedQuota < step.ReservedQuota {
			return invalid
		}
		released := step.ReservedQuota
		known := true
		step.State = "failed"
		step.ReservedQuota = 0
		step.BillingConfirmed = &known
		step.UpdatedAt = time.Now().Unix()
		run.ReservedQuota -= released
		if err := tx.Save(&step).Error; err != nil {
			return err
		}
		if err := tx.Save(&run).Error; err != nil {
			return err
		}
		result = &TeamPlannerCancellationReconciliation{RunID: run.ID, AttemptID: saved.ID, RequestID: p.Request.RequestID, EvidenceDigest: expectedDigest, State: "failed", ReleasedQuota: released}
		return persistTeamRunEventTx(tx, &run, "planner.cancellation_reconciled", result)
	})
	return result, err
}
