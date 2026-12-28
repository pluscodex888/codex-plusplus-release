// Self wire contract mirrors the frozen NA v1 contract. The authenticated Host
// owns bundle/grant admission; this Worker validates its immutable measurement
// command and never invents a review submission or expands the asset list.
package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

const ImageSelfBindingBudget = 64 * 1024
const ImageSelfPolicyBudget = 128 * 1024

type imageSelfPolicyDocument struct {
	Schema          string                   `json:"schema"`
	Authority       string                   `json:"authority"`
	Mode            string                   `json:"mode"`
	RunID           string                   `json:"run_id"`
	TaskID          string                   `json:"task_id"`
	PlanVersion     imageVerificationInteger `json:"plan_version"`
	WorkspaceEpoch  string                   `json:"workspace_epoch"`
	InputSnapshotID string                   `json:"input_snapshot_id"`
	SpecOrigin      struct {
		InputKey         string `json:"input_key"`
		InputRef         string `json:"input_ref"`
		ContextReceiptID string `json:"context_receipt_id"`
	} `json:"spec_origin"`
	Spec struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Body   string `json:"body"`
	} `json:"spec"`
	MachineRules []struct {
		AcceptanceID string   `json:"acceptance_id"`
		Kind         string   `json:"kind"`
		SpecRef      string   `json:"spec_ref"`
		SpecSHA256   string   `json:"spec_sha256"`
		CheckIDs     []string `json:"check_ids"`
	} `json:"machine_rules"`
	CoverageIDs []string `json:"coverage_ids"`
}

type imageSelfProducer struct {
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

type imageSelfArtifact struct {
	AssetID     string            `json:"asset_id"`
	Path        string            `json:"path"`
	SHA256      string            `json:"sha256"`
	EvidenceRef string            `json:"evidence_ref"`
	Producer    imageSelfProducer `json:"producer"`
}

type imageSelfBinding struct {
	Schema           string                   `json:"schema"`
	Mode             string                   `json:"mode"`
	OperationID      string                   `json:"operation_id"`
	OperationKey     string                   `json:"operation_key"`
	ProjectID        string                   `json:"project_id"`
	RunID            string                   `json:"run_id"`
	TaskID           string                   `json:"task_id"`
	GrantID          string                   `json:"grant_id"`
	ClientInstanceID string                   `json:"client_instance_id"`
	WorkspaceID      string                   `json:"workspace_id"`
	WorkspaceEpoch   string                   `json:"workspace_epoch"`
	PlanVersion      imageVerificationInteger `json:"plan_version"`
	WorkerEpoch      imageVerificationInteger `json:"worker_epoch"`
	InputSnapshotID  string                   `json:"input_snapshot_id"`
	BundleDigest     string                   `json:"bundle_digest"`
	PolicyDigest     string                   `json:"policy_digest"`
	SpecSHA256       string                   `json:"spec_sha256"`
	Artifacts        []imageSelfArtifact      `json:"artifacts"`
}

type ImageSelfAdmission struct {
	Schema        string `json:"schema"`
	BindingJSON   string `json:"binding_json"`
	BindingSHA256 string `json:"binding_sha256"`
}

type imageSelfSelected struct {
	raw    string
	policy imageSelfPolicyDocument
	spec   imageVerificationSpec
}

func decodeImageSelfStrict(raw []byte, out any) error {
	if imageSelfKeys(raw, reflect.TypeOf(out).Elem()) != nil || decodeTeamVerificationStrict(raw, out) != nil {
		return errTeamVerificationProtocol
	}
	return nil
}

func imageSelfKeys(raw []byte, typ reflect.Type) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errTeamVerificationProtocol
	}
	switch typ.Kind() {
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return errTeamVerificationProtocol
		}
		known := map[string]reflect.Type{}
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			parts := strings.Split(field.Tag.Get("json"), ",")
			name := parts[0]
			known[name] = field.Type
			if len(parts) == 1 && fields[name] == nil {
				return errTeamVerificationProtocol
			}
		}
		for name, value := range fields {
			child, ok := known[name]
			if !ok || imageSelfKeys(value, child) != nil {
				return errTeamVerificationProtocol
			}
		}
	case reflect.Slice:
		if typ.Elem().Kind() == reflect.Uint8 { // explicitly opaque observation JSON
			return nil
		}
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return errTeamVerificationProtocol
		}
		for _, value := range items {
			if imageSelfKeys(value, typ.Elem()) != nil {
				return errTeamVerificationProtocol
			}
		}
	case reflect.Pointer:
		return imageSelfKeys(raw, typ.Elem())
	}
	return nil
}

func parseImageSelfPolicy(raw []byte) (imageSelfSelected, error) {
	var selected imageSelfSelected
	if len(raw) == 0 || len(raw) > ImageSelfPolicyBudget || decodeImageSelfStrict(raw, &selected.policy) != nil {
		return selected, errTeamVerificationProtocol
	}
	p := &selected.policy
	if p.Schema != "team-image-self-policy/v1" || p.Authority != "delegated_plan" || p.Mode != "self" || !teamVerificationControlID(p.RunID) || !teamVerificationControlID(p.TaskID) || !teamVerificationControlID(p.InputSnapshotID) || p.PlanVersion < 1 || !teamVerificationContextID(p.WorkspaceEpoch) || !teamVerificationControlID(p.SpecOrigin.ContextReceiptID) || p.SpecOrigin.InputRef != "file:"+p.Spec.Path || !validImageVerificationPath(p.Spec.Path) || !strings.HasSuffix(p.Spec.Path, ".json") || !teamImageOperationKey(p.Spec.SHA256) || teamNativeDigest([]byte(p.Spec.Body)) != p.Spec.SHA256 {
		return selected, errTeamVerificationProtocol
	}
	if p.SpecOrigin.InputKey != "asset_specification" && p.SpecOrigin.InputKey != "visual_specification" && p.SpecOrigin.InputKey != "asset_manifest" {
		return selected, errTeamVerificationProtocol
	}
	var exactSpec imageVerificationSpec
	if decodeImageSelfStrict([]byte(p.Spec.Body), &exactSpec) != nil {
		return selected, errTeamVerificationProtocol
	}
	spec, err := parseImageVerificationSpec(p.Spec.Body)
	if err != nil || len(p.CoverageIDs) != len(spec.Coverage) || len(p.MachineRules) != len(spec.Coverage) {
		return selected, errTeamVerificationProtocol
	}
	for i, coverage := range spec.Coverage {
		rule := p.MachineRules[i]
		if p.CoverageIDs[i] != coverage.AcceptanceID || rule.AcceptanceID != coverage.AcceptanceID || rule.Kind != coverage.Kind || rule.SpecRef != p.SpecOrigin.InputRef || rule.SpecSHA256 != p.Spec.SHA256 || !imageSelfSameCheckSet(rule.CheckIDs, coverage.CheckIDs) {
			return selected, errTeamVerificationProtocol
		}
	}
	selected.spec, selected.raw = spec, string(raw)
	return selected, nil
}

func imageSelfContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func imageSelfSameCheckSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]bool, len(a))
	for _, id := range a {
		if seen[id] || !imageSelfContains(b, id) {
			return false
		}
		seen[id] = true
	}
	return true
}

func parseImageSelfBinding(admission ImageSelfAdmission, selected imageSelfSelected) (*imageSelfBinding, error) {
	var b imageSelfBinding
	if admission.Schema != "team-image-self-admission/v1" || len(admission.BindingJSON) == 0 || len(admission.BindingJSON) > ImageSelfBindingBudget || !teamImageOperationKey(admission.BindingSHA256) || teamNativeDigest([]byte(admission.BindingJSON)) != admission.BindingSHA256 || decodeImageSelfStrict([]byte(admission.BindingJSON), &b) != nil {
		return nil, errTeamVerificationProtocol
	}
	p := selected.policy
	if b.Schema != "team-image-self-binding/v1" || b.Mode != "self" || !teamVerificationControlID(b.OperationID) || !teamImageOperationKey(b.OperationKey) || !teamVerificationControlID(b.ProjectID) || !teamVerificationControlID(b.GrantID) || !teamVerificationContextID(b.ClientInstanceID) || !teamVerificationContextID(b.WorkspaceID) || b.RunID != p.RunID || b.TaskID != p.TaskID || b.PlanVersion != p.PlanVersion || b.WorkspaceEpoch != p.WorkspaceEpoch || b.InputSnapshotID != p.InputSnapshotID || b.WorkerEpoch < 1 || !teamImageOperationKey(b.BundleDigest) || b.PolicyDigest != teamNativeDigest([]byte(selected.raw)) || b.SpecSHA256 != p.Spec.SHA256 || len(b.Artifacts) != len(selected.spec.Assets) {
		return nil, errTeamVerificationProtocol
	}
	var raw struct {
		Artifacts []struct {
			Producer json.RawMessage `json:"producer"`
		} `json:"artifacts"`
	}
	_ = json.Unmarshal([]byte(admission.BindingJSON), &raw)
	for i, asset := range b.Artifacts {
		if asset.AssetID != selected.spec.Assets[i].AssetID || asset.Path != selected.spec.Assets[i].Path || !teamImageOperationKey(asset.SHA256) || !teamVerificationControlID(asset.Producer.TaskID) {
			return nil, errTeamVerificationProtocol
		}
		producer := asset.Producer
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(raw.Artifacts[i].Producer, &fields)
		switch producer.Kind {
		case "crop_operation", "resize_operation":
			if len(fields) != 5 || !teamVerificationControlID(producer.OperationID) || !teamVerificationControlID(producer.GrantID) || !teamImageOperationKey(producer.ResultDigest) || asset.EvidenceRef != "operation:"+producer.OperationID || producer.TaskID == b.TaskID && producer.GrantID != b.GrantID {
				return nil, errTeamVerificationProtocol
			}
		case "image_artifact":
			if len(fields) != 6 || producer.TaskID == b.TaskID || !teamVerificationControlID(producer.ArtifactID) || !teamVerificationControlID(producer.ModelStepID) || !teamImageOperationKey(producer.SourceDigest) || !teamVerificationContextID(producer.LocalCommitID) || asset.EvidenceRef != "image-artifact:"+producer.ArtifactID {
				return nil, errTeamVerificationProtocol
			}
		default:
			return nil, errTeamVerificationProtocol
		}
	}
	return &b, nil
}
