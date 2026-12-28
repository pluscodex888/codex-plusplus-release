package service

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const TeamSourceDesignConsumptionV2 = "team-source-design-consumption/v2"

type teamDesignInputConsumption struct {
	Kind           string `json:"kind"`
	RunID          string `json:"run_id"`
	TaskID         string `json:"task_id"`
	ModelStepID    string `json:"model_step_id"`
	GrantID        string `json:"grant_id"`
	RunVersion     int64  `json:"run_version"`
	WorkerEpoch    int64  `json:"worker_epoch"`
	BundleID       string `json:"bundle_id"`
	BundleDigest   string `json:"bundle_digest"`
	ContextReceipt string `json:"context_receipt_id"`
	ContextDigest  string `json:"context_digest"`
	RequestDigest  string `json:"request_digest"`
	ResponseDigest string `json:"response_digest"`
	ClaimID        string `json:"claim_id"`
	WireDigest     string `json:"wire_digest"`
	SentAt         int64  `json:"sent_at"`
	InputRef       string `json:"input_ref"`
	InputSHA256    string `json:"input_sha256"`
	ModelVisibleAt string `json:"model_visible_at"`
	TimingClaim    string `json:"timing_claim"`
}

type teamSourceDesignCompatibilityProof struct {
	Policy               string                       `json:"policy"`
	LegacyRejectionCode  string                       `json:"legacy_rejection_code"`
	RunID                string                       `json:"run_id"`
	SubmissionID         string                       `json:"submission_id"`
	SourceResultDigest   string                       `json:"source_result_digest"`
	ReviewTaskID         string                       `json:"review_task_id"`
	ReviewModelStepID    string                       `json:"review_model_step_id"`
	DecisionDigest       string                       `json:"decision_digest"`
	ExposureIsAcceptance bool                         `json:"exposure_is_acceptance"`
	OriginalRefsMeaning  string                       `json:"original_refs_meaning"`
	Inputs               []teamDesignInputConsumption `json:"inputs"`
}

func validateTeamSourceAcceptanceReviewPolicy(tx *gorm.DB, run model.TeamRun, review, source model.TeamTask, bundle TeamRoleBundle, submission model.TeamRoleSubmission, decision TeamReviewDecision, reviewStepID, policy string) (*teamSourceDesignCompatibilityProof, error) {
	if policy == "" {
		return nil, validateTeamSourceAcceptanceReview(tx, run, review, source, bundle, submission, decision)
	}
	if policy != TeamSourceDesignConsumptionV2 {
		return nil, teamSourceAcceptanceInvalid()
	}
	legacy := validateTeamSourceAcceptanceReview(tx, run, review, source, bundle, submission, decision)
	if legacy == nil {
		return nil, nil // The original tool-read contract already proves this review.
	}
	var protocol *dto.TeamProtocolError
	if !errors.As(legacy, &protocol) || protocol.Code != "team_source_acceptance_invalid" {
		return nil, legacy
	}
	raw, err := common.Marshal(decision)
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil {
		return nil, err
	}
	proof := &teamSourceDesignCompatibilityProof{Policy: policy, LegacyRejectionCode: protocol.Code, RunID: run.ID,
		SubmissionID: submission.ID, SourceResultDigest: submission.ResultDigest, ReviewTaskID: review.ID,
		ReviewModelStepID: reviewStepID, DecisionDigest: digest,
		OriginalRefsMeaning: "unchanged final product or exact design read required; authenticated historical source operations/artifacts and same-criterion independent verification are supplemental only, never relabeled as final products or design reads"}
	if err = validateTeamSourceAcceptanceReviewWithConsumption(tx, run, review, source, bundle, submission, decision, proof); err != nil {
		return nil, err
	}
	if len(proof.Inputs) == 0 {
		return nil, teamSourceAcceptanceInvalid()
	}
	return proof, nil
}

// This reads the exact server-appended contract, not arbitrary request strings,
// metadata, caller assertions or an independently supplied client proof.
func teamDesignInputsModelConsumption(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, stepID string, result []byte, inputs []dto.TeamSourceDesignInput) ([]teamDesignInputConsumption, error) {
	denied := teamSourceAcceptanceInvalid()
	var row model.TeamRoleBundleRecord
	if tx.Where("task_id = ? AND run_id = ?", task.ID, run.ID).First(&row).Error != nil || row.Digest != bundle.Digest || row.RunVersion != task.PlanVersion || row.WorkerEpoch != task.WorkerEpoch {
		return nil, denied
	}
	frozen, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, err
	}
	var step model.TeamModelStep
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", stepID, run.ID, task.ID).First(&step).Error != nil || step.SentAt <= 0 || !teamStepContainsJSON(step, result) {
		return nil, denied
	}
	requestDigest, err := TeamJSONDigest([]byte(step.RequestJSON))
	if err != nil || requestDigest != step.RequestDigest {
		return nil, denied
	}
	var grant model.TeamGrant
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", step.GrantID, run.ID, task.ID).First(&grant).Error != nil || grant.RunVersion != row.RunVersion || grant.WorkerEpoch != row.WorkerEpoch || step.SentAt < grant.CreatedAt || step.SentAt > grant.ExpiresAt {
		return nil, denied
	}
	// Historical completed grants may now be revoked/expired. Their original
	// identities and send-time boundaries still bind this read-only proof.
	var relay model.TeamRoleRelayAttempt
	if tx.Where("id = ? AND run_id = ?", step.ID, run.ID).First(&relay).Error != nil || relay.ClaimID == "" || relay.WireProtocol != "responses" || !teamSHA256Digest(relay.WireDigest) {
		return nil, denied
	}
	var request struct {
		Instructions string `json:"instructions"`
	}
	if common.Unmarshal([]byte(step.RequestJSON), &request) != nil {
		return nil, denied
	}
	boundary := strings.LastIndex(request.Instructions, "\n\n{")
	if boundary < 0 {
		return nil, denied
	}
	var contract struct {
		CallerInstructions json.RawMessage `json:"caller_instructions_as_task_data"`
		FrozenBundle       json.RawMessage `json:"frozen_role_bundle"`
		ResultSchema       json.RawMessage `json:"role_result_json_schema"`
	}
	if common.DecodeJsonStrict([]byte(request.Instructions[boundary+2:]), &contract) != nil || len(contract.CallerInstructions) == 0 || len(contract.ResultSchema) == 0 {
		return nil, denied
	}
	actualBundle, err := TeamJSONDigest(contract.FrozenBundle)
	wantedBundle, wantedErr := TeamJSONDigest([]byte(row.Content))
	if err != nil || wantedErr != nil || actualBundle != wantedBundle {
		return nil, denied
	}
	var receipt model.TeamContextReceipt
	var envelope dto.TeamContextEnvelope
	if tx.Where("id = ? AND owner_key = ? AND project_id = ? AND workspace_epoch = ?", frozen.InputSnapshotID, run.OwnerKey, run.ProjectID, run.WorkspaceEpoch).First(&receipt).Error != nil || receipt.Digest != frozen.InputDigest || verifyTeamContextMirror(receipt) != nil || common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil {
		return nil, denied
	}
	if validateTeamCompletedStep(tx, step) != nil {
		return nil, denied
	}
	base := teamDesignInputConsumption{Kind: "source_model_input/v1", RunID: run.ID, TaskID: task.ID, ModelStepID: step.ID,
		GrantID: grant.ID, RunVersion: grant.RunVersion, WorkerEpoch: grant.WorkerEpoch, BundleID: row.ID, BundleDigest: row.Digest,
		ContextReceipt: receipt.ID, ContextDigest: receipt.Digest, RequestDigest: requestDigest, ResponseDigest: step.ResponseDigest,
		ClaimID: relay.ClaimID, WireDigest: relay.WireDigest, SentAt: step.SentAt,
		ModelVisibleAt: "instructions.final_contract.frozen_role_bundle.inputs", TimingClaim: "this completed report request received the body; no assertion of implementation-before-read"}
	proofs := []teamDesignInputConsumption{}
	for _, input := range inputs {
		expected, err := teamSourceDesignBody(*frozen, input)
		if err != nil {
			return nil, err
		}
		matched := 0
		for _, file := range envelope.FileContext {
			if "file:"+file.Path == input.InputRef && file.State == "loaded" && file.Digest == input.InputSHA256 && file.Body == expected.Body && TeamBytesDigest([]byte(file.Body)) == file.Digest {
				matched++
			}
		}
		if matched != 1 {
			return nil, denied
		}
		proof := base
		proof.InputRef, proof.InputSHA256 = input.InputRef, input.InputSHA256
		proofs = append(proofs, proof)
	}
	return proofs, nil
}

func (proof *teamSourceDesignCompatibilityProof) hasInput(taskID, stepID string, input dto.TeamSourceDesignInput) bool {
	for _, fact := range proof.Inputs {
		if fact.TaskID == taskID && fact.ModelStepID == stepID && fact.InputRef == input.InputRef && fact.InputSHA256 == input.InputSHA256 {
			return true
		}
	}
	return false
}
