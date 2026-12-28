package service

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const (
	teamImageSelfPolicyLimit  = 128 * 1024
	teamImageSelfBindingLimit = 64 * 1024
)

type teamImageSelfArgs struct {
	Mode         string `json:"mode"`
	SpecPath     string `json:"spec_path"`
	SpecSHA256   string `json:"spec_sha256"`
	PolicyDigest string `json:"policy_digest"`
}

type teamImageSelfPolicy struct {
	Schema          string                        `json:"schema"`
	Authority       string                        `json:"authority"`
	Mode            string                        `json:"mode"`
	RunID           string                        `json:"run_id"`
	TaskID          string                        `json:"task_id"`
	PlanVersion     int64                         `json:"plan_version"`
	WorkspaceEpoch  string                        `json:"workspace_epoch"`
	InputSnapshotID string                        `json:"input_snapshot_id"`
	SpecOrigin      teamImageVerificationOrigin   `json:"spec_origin"`
	Spec            teamImageVerificationSpecFile `json:"spec"`
	MachineRules    []dto.TeamImageAcceptanceRule `json:"machine_rules"`
	CoverageIDs     []string                      `json:"coverage_ids"`
}

type teamImageSelfProducer struct {
	Kind          string `json:"kind"`
	TaskID        string `json:"task_id"`
	OperationID   string `json:"operation_id,omitempty"`
	GrantID       string `json:"grant_id,omitempty"`
	ResultDigest  string `json:"result_digest,omitempty"`
	ArtifactID    string `json:"artifact_id,omitempty"`
	ModelStepID   string `json:"model_step_id,omitempty"`
	SourceDigest  string `json:"source_digest,omitempty"`
	LocalCommitID string `json:"local_commit_id,omitempty"`
}

type teamImageSelfArtifact struct {
	AssetID     string                `json:"asset_id"`
	Path        string                `json:"path"`
	SHA256      string                `json:"sha256"`
	EvidenceRef string                `json:"evidence_ref"`
	Producer    teamImageSelfProducer `json:"producer"`
}

type teamImageSelfBinding struct {
	Schema           string                  `json:"schema"`
	Mode             string                  `json:"mode"`
	OperationID      string                  `json:"operation_id"`
	OperationKey     string                  `json:"operation_key"`
	ProjectID        string                  `json:"project_id"`
	RunID            string                  `json:"run_id"`
	TaskID           string                  `json:"task_id"`
	GrantID          string                  `json:"grant_id"`
	ClientInstanceID string                  `json:"client_instance_id"`
	WorkspaceID      string                  `json:"workspace_id"`
	WorkspaceEpoch   string                  `json:"workspace_epoch"`
	PlanVersion      int64                   `json:"plan_version"`
	WorkerEpoch      int64                   `json:"worker_epoch"`
	InputSnapshotID  string                  `json:"input_snapshot_id"`
	BundleDigest     string                  `json:"bundle_digest"`
	PolicyDigest     string                  `json:"policy_digest"`
	SpecSHA256       string                  `json:"spec_sha256"`
	Artifacts        []teamImageSelfArtifact `json:"artifacts"`
}

type teamImageSelfFacts struct {
	Schema        string                             `json:"schema"`
	OperationID   string                             `json:"operation_id"`
	BindingDigest string                             `json:"binding_digest"`
	PolicyDigest  string                             `json:"policy_digest"`
	SpecPath      string                             `json:"spec_path"`
	SpecSHA256    string                             `json:"spec_sha256"`
	CoverageIDs   []string                           `json:"coverage_ids"`
	Files         []teamImageVerificationFileResult  `json:"files"`
	Checks        []teamImageVerificationCheckResult `json:"checks"`
	Status        string                             `json:"status"`
}

func teamImageSelfPolicyInvalid() error {
	return teamProtocolError("team_image_self_policy_invalid", 409, "image self verification does not match its accepted frozen policy")
}

// Only selects the protocol branch. Full parsing below never trusts this hint.
func isTeamImageSelfRequest(raw []byte) bool {
	var v struct {
		Mode string `json:"mode"`
	}
	return common.Unmarshal(raw, &v) == nil && v.Mode == "self"
}

func parseTeamImageSelfArgs(raw []byte) (*teamImageSelfArgs, error) {
	var args teamImageSelfArgs
	if len(raw) > teamImageVerificationSpecLimit || !utf8.Valid(raw) || decodeTeamVerificationJSON(raw, &args) != nil || args.Mode != "self" || !validTeamVerificationPath(args.SpecPath) || !strings.HasSuffix(args.SpecPath, ".json") || !teamSHA256Digest(args.SpecSHA256) || !teamSHA256Digest(args.PolicyDigest) {
		return nil, teamImageSelfPolicyInvalid()
	}
	return &args, nil
}

func hasTeamImageSelfCapability(raw []byte) bool {
	var envelope map[string]json.RawMessage
	if !utf8.Valid(raw) || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &envelope) != nil {
		return false
	}
	var descriptor struct {
		Schema         string `json:"schema"`
		Admission      string `json:"admission"`
		ReadOnly       bool   `json:"read_only"`
		MaxSpecBytes   int64  `json:"max_spec_bytes"`
		MaxResultBytes int64  `json:"max_result_bytes"`
	}
	return decodeTeamVerificationJSON(envelope["image_self_verification"], &descriptor) == nil && descriptor.Schema == "team-image-self-verification/v1" && descriptor.Admission == "team-image-self-admission/v1" && descriptor.ReadOnly && descriptor.MaxSpecBytes == teamImageVerificationSpecLimit && descriptor.MaxResultBytes == teamImageVerificationResultLimit
}

func parseTeamImageSelfPolicy(raw []byte) (*teamImageSelfPolicy, *teamImageVerificationSpec, error) {
	var policy teamImageSelfPolicy
	if len(raw) > teamImageSelfPolicyLimit || !utf8.Valid(raw) || decodeTeamVerificationJSON(raw, &policy) != nil || policy.Schema != "team-image-self-policy/v1" || policy.Authority != "delegated_plan" || policy.Mode != "self" || !teamDocumentRegistryControlID(policy.RunID) || !teamDocumentRegistryControlID(policy.TaskID) || !teamDocumentRegistryControlID(policy.InputSnapshotID) || !teamDocumentRegistryControlID(policy.SpecOrigin.ContextReceiptID) || policy.PlanVersion < 1 || !validTeamIdentifier(policy.WorkspaceEpoch) || !teamVerificationSpecKey(policy.SpecOrigin.InputKey) || !validTeamVerificationPath(policy.Spec.Path) || !strings.HasSuffix(policy.Spec.Path, ".json") || policy.SpecOrigin.InputRef != "file:"+policy.Spec.Path || !teamSHA256Digest(policy.Spec.SHA256) || !utf8.ValidString(policy.Spec.Body) || policy.Spec.SHA256 != TeamBytesDigest([]byte(policy.Spec.Body)) {
		return nil, nil, teamImageSelfPolicyInvalid()
	}
	spec, err := parseTeamImageVerificationSpec([]byte(policy.Spec.Body))
	if err != nil || len(policy.CoverageIDs) != len(spec.Coverage) || len(policy.MachineRules) != len(spec.Coverage) {
		return nil, nil, teamImageSelfPolicyInvalid()
	}
	for i, coverage := range spec.Coverage {
		rule := policy.MachineRules[i]
		if policy.CoverageIDs[i] != coverage.AcceptanceID || rule.AcceptanceID != coverage.AcceptanceID || rule.Kind != coverage.Kind || rule.SpecRef != policy.SpecOrigin.InputRef || rule.SpecSHA256 != policy.Spec.SHA256 || !sameTeamImageCheckSet(rule.CheckIDs, coverage.CheckIDs) {
			return nil, nil, teamImageSelfPolicyInvalid()
		}
	}
	return &policy, spec, nil
}

func parseTeamImageSelfBinding(raw []byte) (*teamImageSelfBinding, error) {
	invalid := teamProtocolError("team_image_self_binding_conflict", 409, "image self verification binding is invalid or changed")
	var binding teamImageSelfBinding
	if len(raw) > teamImageSelfBindingLimit || !utf8.Valid(raw) || decodeTeamVerificationJSON(raw, &binding) != nil || binding.Schema != "team-image-self-binding/v1" || binding.Mode != "self" || binding.PlanVersion < 1 || binding.WorkerEpoch < 1 || !teamSHA256Digest(binding.OperationKey) || !teamSHA256Digest(binding.BundleDigest) || !teamSHA256Digest(binding.PolicyDigest) || !teamSHA256Digest(binding.SpecSHA256) || !validTeamIdentifier(binding.ClientInstanceID) || !validTeamIdentifier(binding.WorkspaceID) || !validTeamIdentifier(binding.WorkspaceEpoch) || len(binding.Artifacts) < 1 || len(binding.Artifacts) > teamImageVerificationAssetLimit {
		return nil, invalid
	}
	for _, id := range []string{binding.OperationID, binding.ProjectID, binding.RunID, binding.TaskID, binding.GrantID, binding.InputSnapshotID} {
		if !teamDocumentRegistryControlID(id) {
			return nil, invalid
		}
	}
	var wire struct {
		Artifacts []struct {
			Producer map[string]json.RawMessage `json:"producer"`
		} `json:"artifacts"`
	}
	if common.Unmarshal(raw, &wire) != nil || len(wire.Artifacts) != len(binding.Artifacts) {
		return nil, invalid
	}
	assets, paths := map[string]bool{}, map[string]bool{}
	for i, artifact := range binding.Artifacts {
		producer := artifact.Producer
		if !validTeamIdentifier(artifact.AssetID) || assets[artifact.AssetID] || !validTeamVerificationPath(artifact.Path) || paths[strings.ToLower(artifact.Path)] || !teamSHA256Digest(artifact.SHA256) || !teamDocumentRegistryControlID(producer.TaskID) {
			return nil, invalid
		}
		assets[artifact.AssetID], paths[strings.ToLower(artifact.Path)] = true, true
		keys := []string{}
		switch producer.Kind {
		case "crop_operation", "resize_operation":
			keys = []string{"kind", "task_id", "operation_id", "grant_id", "result_digest"}
			if !teamDocumentRegistryControlID(producer.OperationID) || !teamDocumentRegistryControlID(producer.GrantID) || !teamSHA256Digest(producer.ResultDigest) || artifact.EvidenceRef != "operation:"+producer.OperationID {
				return nil, invalid
			}
		case "image_artifact":
			keys = []string{"kind", "task_id", "artifact_id", "model_step_id", "source_digest", "local_commit_id"}
			if !teamDocumentRegistryControlID(producer.ArtifactID) || !teamDocumentRegistryControlID(producer.ModelStepID) || !teamSHA256Digest(producer.SourceDigest) || !validTeamIdentifier(producer.LocalCommitID) || artifact.EvidenceRef != "image-artifact:"+producer.ArtifactID {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
		if len(wire.Artifacts[i].Producer) != len(keys) {
			return nil, invalid
		}
		for _, key := range keys {
			if _, ok := wire.Artifacts[i].Producer[key]; !ok {
				return nil, invalid
			}
		}
	}
	return &binding, nil
}

func validateTeamImageSelfBindingPolicy(binding *teamImageSelfBinding, policy *teamImageSelfPolicy, spec *teamImageVerificationSpec) error {
	if binding == nil || policy == nil || spec == nil || binding.RunID != policy.RunID || binding.TaskID != policy.TaskID || binding.PlanVersion != policy.PlanVersion || binding.WorkspaceEpoch != policy.WorkspaceEpoch || binding.InputSnapshotID != policy.InputSnapshotID || binding.SpecSHA256 != policy.Spec.SHA256 || len(binding.Artifacts) != len(spec.AssetList) {
		return teamImageSelfPolicyInvalid()
	}
	for i, asset := range spec.AssetList {
		if binding.Artifacts[i].AssetID != asset.AssetID || binding.Artifacts[i].Path != asset.Path {
			return teamImageSelfPolicyInvalid()
		}
	}
	return nil
}
