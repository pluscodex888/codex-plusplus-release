package service

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	teamRuntimeCandidateTool         = "collect_runtime_candidate"
	teamRuntimeCandidateInputPrefix  = "runtime_candidate_binding_"
	teamRuntimeCandidateSpecKey      = "runtime_capture_spec"
	teamRuntimeCandidateManifestKey  = "candidate_manifest"
	teamRuntimeCandidateSourceKey    = "candidate_assets"
	teamRuntimeCandidateBindingLimit = 262144
	teamRuntimeCandidateResultLimit  = 262144
	teamRuntimeCandidateFileLimit    = 16777216
	teamRuntimeCandidateTotalLimit   = 134217728
)

func teamRuntimeCandidateError(kind string) error {
	status := 409
	if kind == "request_invalid" || kind == "result_invalid" {
		status = 400
	}
	return teamProtocolError("team_runtime_candidate_"+kind, status, "candidate collection does not match its frozen delivery and inputs")
}

func teamRuntimeCandidateCanonical(value any) ([]byte, error) {
	raw, err := common.Marshal(value)
	if err != nil {
		return nil, err
	}
	return canonicalTeamVisualPixelJSON(raw)
}

// The declared MIME, routes, order and required flags are part of the resource
// identity. This digest does not claim that a browser used any resource.
func teamRuntimeCandidateResourceSetDigest(manifest teamRuntimeCaptureManifest) (string, error) {
	raw, err := teamRuntimeCandidateCanonical(struct {
		EntryResourceID string                       `json:"entry_resource_id"`
		Resources       []teamRuntimeCaptureResource `json:"resources"`
	}{manifest.EntryResourceID, manifest.Resources})
	if err != nil {
		return "", err
	}
	return TeamBytesDigest(append([]byte("team-runtime-candidate-resource-set/v1\n"), raw...)), nil
}

func teamRuntimeCandidateCollectionDigest(collection teamRuntimeCandidateCollection) (string, error) {
	raw, err := teamRuntimeCandidateCanonical(collection)
	if err != nil {
		return "", err
	}
	return TeamBytesDigest(append([]byte("team-runtime-candidate-observation/v1\n"), raw...)), nil
}

func hasTeamRuntimeCandidateCapability(raw []byte) bool {
	var caps map[string]json.RawMessage
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &caps) != nil {
		return false
	}
	var tools []string
	var c teamRuntimeCandidateCapability
	body := caps["runtime_candidate_collection"]
	if common.Unmarshal(caps["tools"], &tools) != nil || !teamStringContains(tools, teamRuntimeCandidateTool) || !teamRuntimeCaptureIntegerTokens(body) || decodeTeamVisualPixelJSON(body, 4096, &c) != nil {
		return false
	}
	return c == (teamRuntimeCandidateCapability{Schema: "team-runtime-candidate-collection/v1", Mode: "static_delivery", ReadOnly: true, MaxSpecBytes: 16384, MaxManifestBytes: 65536, MaxBindings: 1, MaxBindingBytes: 262144, MaxResultBytes: 262144, MaxResources: 128, MaxFileBytes: 16777216, MaxTotalFileBytes: 134217728})
}

func parseTeamRuntimeCandidateArgs(raw []byte) (*teamRuntimeCandidateArgs, error) {
	var args teamRuntimeCandidateArgs
	if !teamRuntimeCaptureIntegerTokens(raw) || decodeTeamVisualPixelJSON(raw, 256, &args) != nil || !teamVisualPixelSHA(args.BindingDigest) {
		return nil, teamRuntimeCandidateError("request_invalid")
	}
	return &args, nil
}

func parseTeamRuntimeCandidateBinding(raw []byte) (*teamRuntimeCandidateBinding, error) {
	invalid := teamRuntimeCandidateError("binding_invalid")
	var b teamRuntimeCandidateBinding
	if !teamRuntimeCaptureIntegerTokens(raw) || decodeTeamVisualPixelJSON(raw, teamRuntimeCandidateBindingLimit, &b) != nil || b.Schema != "team-runtime-candidate-binding/v1" || b.Authority != "delegated_plan" || b.OriginKind != "static_delivery" {
		return nil, invalid
	}
	s := b.Scope
	teamID, err := strconv.ParseInt(s.TeamID, 10, 64)
	if err != nil || teamID < 1 || strconv.FormatInt(teamID, 10) != s.TeamID || !teamVisualPixelSHA(s.OwnerKey) || !teamVisualPixelSHA(s.BindingID) || !teamVisualPixelID(s.ProjectID) || !teamVisualPixelID(s.RunID) || !teamVisualPixelID(s.TaskID) || !teamVisualPixelID(s.InputSnapshotID) || !teamVisualPixelPositive(s.PlanVersion) || !teamVisualPixelPositive(s.WorkerEpoch) || !validTeamIdentifier(s.SessionID) || !validTeamIdentifier(s.ClientInstanceID) || !validTeamIdentifier(s.WorkspaceID) || !validTeamIdentifier(s.WorkspaceEpoch) || s.RoleKey != "lead_art" && s.RoleKey != "regression_testing" {
		return nil, invalid
	}
	spec, err := parseTeamRuntimeCaptureSpec([]byte(b.Spec.Body))
	if err != nil {
		return nil, invalid
	}
	manifest, err := parseTeamRuntimeCaptureManifest([]byte(b.Manifest.Body))
	if err != nil || validateTeamRuntimeCaptureDocumentPair([]byte(b.Spec.Body), []byte(b.Manifest.Body)) != nil {
		return nil, invalid
	}
	for _, doc := range []struct {
		file   teamVisualPixelSpecFile
		origin teamRuntimeCandidateOrigin
		key    string
	}{
		{b.Spec, b.SpecOrigin, teamRuntimeCandidateSpecKey}, {b.Manifest, b.ManifestOrigin, teamRuntimeCandidateManifestKey},
	} {
		if !teamVisualPixelPath(doc.file.Path) || doc.file.SHA256 != TeamBytesDigest([]byte(doc.file.Body)) || doc.origin.InputKey != doc.key || doc.origin.InputRef != "file:"+doc.file.Path || doc.origin.ContextReceiptID != s.InputSnapshotID || !teamVisualPixelSHA(doc.origin.ContextDigest) {
			return nil, invalid
		}
	}
	if b.Spec.Path == b.Manifest.Path || b.Manifest.Path != spec.Candidate.ManifestPath || b.SpecOrigin.ContextDigest != b.ManifestOrigin.ContextDigest {
		return nil, invalid
	}
	for _, resource := range manifest.Resources {
		if resource.Path == b.Spec.Path {
			return nil, invalid
		}
	}
	origin := b.Source
	if origin.InputKey != teamRuntimeCandidateSourceKey || origin.RunID != s.RunID || origin.TaskID == s.TaskID || !teamVisualPixelID(origin.TaskID) || origin.TaskKey != spec.Candidate.SourceTaskKey || !validTeamIdentifier(origin.RoleKey) || !teamVisualPixelPositive(origin.PlanVersion) || !teamVisualPixelPositive(origin.WorkerEpoch) || !teamVisualPixelID(origin.InputSnapshotID) || !teamVisualPixelID(origin.SubmissionID) || !teamVisualPixelSHA(origin.ResultDigest) || !teamVisualPixelSHA(origin.SourceBundleDigest) || !validTeamIdentifier(origin.AcceptanceOwner) {
		return nil, invalid
	}
	if origin.Access != "accepted_dependency" && (origin.Access != "assigned_review" || origin.AcceptanceOwner != s.RoleKey) {
		return nil, invalid
	}
	switch {
	case origin.InputRef == "task:"+origin.TaskKey:
	case origin.InputRef == "accepted:"+origin.TaskID:
		if origin.Access != "accepted_dependency" || origin.PlanVersion >= s.PlanVersion {
			return nil, invalid
		}
	case origin.InputRef == "continuation:"+origin.TaskID:
		if origin.Access != "assigned_review" {
			return nil, invalid
		}
	default:
		return nil, invalid
	}
	p := origin.ManifestProducer
	if p.Kind != "fixed_file_write" || !isTeamContextOutputTool(p.ToolName) || !teamVisualPixelID(p.OperationID) || !teamVisualPixelID(p.GrantID) || !teamVisualPixelSHA(p.RequestDigest) || !teamVisualPixelSHA(p.ResultDigest) || p.ArtifactRef != "artifact:"+p.OperationID+":"+b.Manifest.Path || p.SHA256 != b.Manifest.SHA256 || p.SizeBytes != int64(len(b.Manifest.Body)) {
		return nil, invalid
	}
	digest, err := teamRuntimeCandidateResourceSetDigest(*manifest)
	if err != nil || digest != b.ResourceSetDigest {
		return nil, invalid
	}
	canonical, err := canonicalTeamVisualPixelJSON(raw)
	if err != nil || !bytes.Equal(canonical, raw) {
		return nil, invalid
	}
	return &b, nil
}

func parseTeamRuntimeCandidateResult(raw []byte, binding teamRuntimeCandidateBinding, digest string) (*teamRuntimeCandidateFacts, error) {
	invalid := teamRuntimeCandidateError("result_invalid")
	var result teamRuntimeCandidateResult
	if !teamRuntimeCaptureIntegerTokens(raw) || decodeTeamVisualPixelJSON(raw, teamRuntimeCandidateResultLimit, &result) != nil || len(result.Artifacts) != 0 {
		return nil, invalid
	}
	f := result.Facts
	if f.Schema != "team-runtime-candidate-collection/v1" || !teamVisualPixelID(f.OperationID) || !teamVisualPixelID(f.GrantID) || !teamVisualPixelSHA(digest) || f.BindingDigest != digest || f.OriginKind != "static_delivery" || f.BuildStatus != "not_proven" {
		return nil, invalid
	}
	manifest, err := parseTeamRuntimeCaptureManifest([]byte(binding.Manifest.Body))
	if err != nil {
		return nil, invalid
	}
	if !result.Success {
		failure := f.Failure
		if f.Status != "blocked" || f.Collection != nil || f.CollectionDigest != nil || failure == nil || f.ReasonCode != failure.ReasonCode || !teamStringContains([]string{"file_missing", "size_mismatch", "sha_mismatch", "file_changed", "not_regular_file", "budget_exceeded"}, f.ReasonCode) {
			return nil, invalid
		}
		index := failure.ResourceIndex
		if index != nil && (*index < 0 || *index >= int64(len(manifest.Resources))) {
			return nil, invalid
		}
		switch failure.Stage {
		case "spec", "manifest":
			if index != nil {
				return nil, invalid
			}
		case "resource":
			if index == nil {
				return nil, invalid
			}
		case "final_verify":
		default:
			return nil, invalid
		}
		return &f, nil
	}
	c := f.Collection
	if f.Status != "collected" || f.ReasonCode != "ok" || f.Failure != nil || c == nil || f.CollectionDigest == nil || c.SpecSHA256 != binding.Spec.SHA256 || c.ManifestSHA256 != binding.Manifest.SHA256 || c.ManifestSizeBytes != int64(len(binding.Manifest.Body)) || c.ResourceSetDigest != binding.ResourceSetDigest || len(c.Resources) != len(manifest.Resources) {
		return nil, invalid
	}
	var total int64
	for i, observed := range c.Resources {
		declared := manifest.Resources[i]
		if observed.Index != int64(i) || observed.ResourceID != declared.ID || observed.Path != declared.Path || observed.SHA256 != declared.SHA256 || observed.SizeBytes != declared.SizeBytes || observed.SizeBytes > teamRuntimeCandidateTotalLimit-total {
			return nil, invalid
		}
		total += observed.SizeBytes
	}
	measuredDigest, err := teamRuntimeCandidateCollectionDigest(*c)
	if err != nil || c.TotalSizeBytes != total || *f.CollectionDigest != measuredDigest {
		return nil, invalid
	}
	return &f, nil
}

// Reserved input names must only come from the server's authenticated bundle
// factory. A planner cannot supply an apparent binding through a file alias.
func teamRuntimeCandidateBindingReserved(key string) bool {
	return strings.HasPrefix(strings.ToLower(key), teamRuntimeCandidateInputPrefix)
}
