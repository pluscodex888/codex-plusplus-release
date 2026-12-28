package service

import (
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// All operation consumers use the same frozen discriminator. Neither a missing
// self binding nor a forged review request may fall through to another mode.
func validateTeamImageVerificationJournal(tx *gorm.DB, operation model.TeamToolOperation, raw []byte, state string) (json.RawMessage, error) {
	self := operation.RequestJSON != nil && isTeamImageSelfRequest([]byte(*operation.RequestJSON))
	if operation.VerificationBindingJSON != nil || operation.VerificationBindingDigest != "" || self {
		if !self || operation.VerificationBindingJSON == nil || !teamSHA256Digest(operation.VerificationBindingDigest) {
			return nil, teamProtocolError("team_image_self_binding_conflict", 409, "self verification binding is inconsistent")
		}
		return validateTeamImageSelfOperation(tx, operation, raw, state)
	}
	return validateTeamImageVerificationOperation(tx, operation, raw, state)
}

// Self checks can substantiate their own role report, never the independent
// semantic acceptance of another delivery with coincidentally equal IDs.
func teamImageSelfEvidence(raw json.RawMessage) bool {
	var envelope struct {
		Schema string `json:"schema"`
	}
	return common.Unmarshal(raw, &envelope) == nil && envelope.Schema == "team-image-self-verification/v1"
}

type TeamImageSelfAdmission struct {
	Schema        string `json:"schema"`
	BindingJSON   string `json:"binding_json"`
	BindingSHA256 string `json:"binding_sha256"`
}

type TeamImageSelfReceipt struct {
	Schema        string `json:"schema"`
	OperationID   string `json:"operation_id"`
	OperationKey  string `json:"operation_key"`
	BindingDigest string `json:"binding_digest"`
	ResultDigest  string `json:"result_digest"`
	State         string `json:"state"`
}

// The caller has already authenticated admission. This projection never
// returns a grant token and is omitted entirely for historical/review rows.
func TeamImageSelfAdmissionFor(operation model.TeamToolOperation) *TeamImageSelfAdmission {
	if operation.ToolName != teamImageVerificationTool || operation.VerificationBindingJSON == nil {
		return nil
	}
	return &TeamImageSelfAdmission{Schema: "team-image-self-admission/v1", BindingJSON: string(*operation.VerificationBindingJSON), BindingSHA256: operation.VerificationBindingDigest}
}

// Read back the durable result, independently of optional issue observation.
// It authenticates historical ownership but grants no new execution rights.
func (s TeamRunService) ImageSelfToolReceipt(ctx context.Context, owner TeamOwner, operationID, clientID string) (*TeamImageSelfReceipt, error) {
	var operation model.TeamToolOperation
	if err := s.DB.WithContext(ctx).Where("id = ?", operationID).First(&operation).Error; err != nil {
		return nil, err
	}
	if operation.VerificationBindingJSON == nil && operation.VerificationBindingDigest == "" {
		return nil, nil
	}
	var run model.TeamRun
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND client_instance_id = ?", operation.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID), clientID).First(&run).Error; err != nil {
		return nil, teamProtocolError("team_grant_denied", 409, "operation does not belong to this client")
	}
	if operation.ToolName != teamImageVerificationTool || operation.VerificationBindingJSON == nil || !teamSHA256Digest(operation.VerificationBindingDigest) || TeamBytesDigest([]byte(*operation.VerificationBindingJSON)) != operation.VerificationBindingDigest || !teamSHA256Digest(operation.ResultDigest) {
		return nil, teamProtocolError("team_image_self_binding_conflict", 409, "self verification receipt is inconsistent")
	}
	digest, err := TeamJSONDigest([]byte(operation.ResultJSON))
	if err != nil || digest != operation.ResultDigest {
		return nil, teamProtocolError("team_image_self_binding_conflict", 409, "self verification receipt is inconsistent")
	}
	return &TeamImageSelfReceipt{Schema: "team-image-self-receipt/v1", OperationID: operation.ID, OperationKey: operation.OperationKey, BindingDigest: operation.VerificationBindingDigest, ResultDigest: operation.ResultDigest, State: operation.State}, nil
}

const teamImageSelfPlannerInstruction = `For fixed image checks, use image_acceptance_rules with kind machine_image_v1, the actual frozen spec_sha256 and complete check_ids for each declared machine acceptance ID. Bind that loaded file under asset_specification, visual_specification or asset_manifest. Keep visual quality, licensing, accessibility and integration requirements separate; omit typed rules when their real specification is missing. The current client explicitly supports image_self_verification. A non-image role may receive verify_image_assets for its own accepted machine rules, typically lead_art processing actual exported assets. Its frozen image_self_policy input selects mode=self with spec_path, spec_sha256 and policy_digest only. The tool freezes real complete asset provenance at admission after crop/output completion; it does not require this task to submit its result first. Never invent a policy digest, select a passing subset or modify the frozen standard. Self test results substantiate only this task's machine self checks and never replace independent acceptance. Independent review still needs a distinct review task, a real source dependency, acknowledged source submission and the original review parameters spec_path/spec_sha256/submission_id. Missing capability, specification or assets remains an owned asset_self_check gap coordinated by assistant. For an already accepted image_manifest missing measured dimensions, assign a separate measurement task with an explicit accepted:<original-task-id> input and its own frozen MIME rule; report the real self operation without re-delivering or rewriting that original asset. Independently accept the measurement report, then give the composition task an explicit asset_measurements binding to that accepted task (task:<key> in the current plan, accepted:<id> in a later plan). Expected dimensions, an uncited operation or an unaccepted report cannot resolve the dimension gap. The image-only art role cannot execute this tool.`

func teamImagePlannerInstructions(envelope dto.TeamContextEnvelope) string {
	if hasTeamImageSelfCapability(envelope.ToolsCapabilities) {
		return teamImageSelfPlannerInstruction
	}
	return teamImageAcceptancePlannerInstruction
}
