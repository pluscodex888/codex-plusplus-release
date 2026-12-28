package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

const RuntimeCandidateBudget = 262144
const RuntimeCandidateCapabilityJSON = `{"schema":"team-runtime-candidate-collection/v1","mode":"static_delivery","read_only":true,"max_spec_bytes":16384,"max_manifest_bytes":65536,"max_bindings":1,"max_binding_bytes":262144,"max_result_bytes":262144,"max_resources":128,"max_file_bytes":16777216,"max_total_file_bytes":134217728}`

type candidateDocumentOrigin struct {
	InputKey         string `json:"input_key"`
	InputRef         string `json:"input_ref"`
	ContextReceiptID string `json:"context_receipt_id"`
	ContextDigest    string `json:"context_digest"`
}
type candidateDocument struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Body   string `json:"body"`
}
type candidateManifestProducer struct {
	Kind          string                `json:"kind"`
	OperationID   string                `json:"operation_id"`
	ToolName      string                `json:"tool_name"`
	GrantID       string                `json:"grant_id"`
	RequestDigest string                `json:"request_digest"`
	ResultDigest  string                `json:"result_digest"`
	ArtifactRef   string                `json:"artifact_ref"`
	SHA256        string                `json:"sha256"`
	SizeBytes     runtimeCaptureInteger `json:"size_bytes"`
}
type candidateSource struct {
	InputKey           string                    `json:"input_key"`
	InputRef           string                    `json:"input_ref"`
	RunID              string                    `json:"run_id"`
	TaskID             string                    `json:"task_id"`
	TaskKey            string                    `json:"task_key"`
	RoleKey            string                    `json:"role_key"`
	PlanVersion        runtimeCaptureInteger     `json:"plan_version"`
	WorkerEpoch        runtimeCaptureInteger     `json:"worker_epoch"`
	InputSnapshotID    string                    `json:"input_snapshot_id"`
	SubmissionID       string                    `json:"submission_id"`
	ResultDigest       string                    `json:"result_digest"`
	SourceBundleDigest string                    `json:"source_bundle_digest"`
	AcceptanceOwner    string                    `json:"acceptance_owner"`
	Access             string                    `json:"access"`
	ManifestProducer   candidateManifestProducer `json:"manifest_producer"`
}
type candidateBinding struct {
	Schema            string                  `json:"schema"`
	Authority         string                  `json:"authority"`
	OriginKind        string                  `json:"origin_kind"`
	Scope             candidateScope          `json:"scope"`
	SpecOrigin        candidateDocumentOrigin `json:"spec_origin"`
	Spec              candidateDocument       `json:"spec"`
	ManifestOrigin    candidateDocumentOrigin `json:"manifest_origin"`
	Manifest          candidateDocument       `json:"manifest"`
	Source            candidateSource         `json:"source"`
	ResourceSetDigest string                  `json:"resource_set_digest"`
}
type candidateObservation struct {
	Index      runtimeCaptureInteger `json:"index"`
	ResourceID string                `json:"resource_id"`
	Path       string                `json:"path"`
	SHA256     string                `json:"sha256"`
	SizeBytes  runtimeCaptureInteger `json:"size_bytes"`
}
type candidateCollection struct {
	SpecSHA256        string                 `json:"spec_sha256"`
	ManifestSHA256    string                 `json:"manifest_sha256"`
	ManifestSizeBytes runtimeCaptureInteger  `json:"manifest_size_bytes"`
	ResourceSetDigest string                 `json:"resource_set_digest"`
	TotalSizeBytes    runtimeCaptureInteger  `json:"total_size_bytes"`
	Resources         []candidateObservation `json:"resources"`
}
type candidateFailure struct {
	Stage         string                 `json:"stage"`
	ResourceIndex *runtimeCaptureInteger `json:"resource_index"`
	ReasonCode    string                 `json:"reason_code"`
}
type candidateFacts struct {
	Schema           string               `json:"schema"`
	OperationID      string               `json:"operation_id"`
	GrantID          string               `json:"grant_id"`
	BindingDigest    string               `json:"binding_digest"`
	OriginKind       string               `json:"origin_kind"`
	BuildStatus      string               `json:"build_status"`
	Status           string               `json:"status"`
	ReasonCode       string               `json:"reason_code"`
	Collection       *candidateCollection `json:"collection"`
	CollectionDigest *string              `json:"collection_digest"`
	Failure          *candidateFailure    `json:"failure"`
}
type candidateResult struct {
	Success   bool           `json:"success"`
	Facts     candidateFacts `json:"facts"`
	Artifacts []struct{}     `json:"artifacts"`
}

// Every numeric token, including those in reused scope types, obeys this new
// protocol's lexical rule. Older codecs keep their mathematical-integer rule.
func decodeRuntimeCandidate(raw []byte, out any, budget int) error {
	if len(raw) == 0 || len(raw) > budget || candidateJSONValid(raw) != nil {
		return errRuntimeCandidate
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errRuntimeCandidate
		}
		if n, ok := token.(json.Number); ok {
			var exact runtimeCaptureInteger
			if exact.UnmarshalJSON([]byte(n)) != nil {
				return errRuntimeCandidate
			}
		}
	}
	return decodeRuntimeCaptureDocument(raw, out, budget)
}
func candidateDigest(domain string, value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	raw, err = candidateCanonicalRaw(raw)
	if err != nil {
		return "", err
	}
	return teamNativeDigest(append([]byte(domain+"\n"), raw...)), nil
}
func candidateResourceDigest(m runtimeCandidateManifest) (string, error) {
	return candidateDigest("team-runtime-candidate-resource-set/v1", struct {
		EntryResourceID string                     `json:"entry_resource_id"`
		Resources       []runtimeCandidateResource `json:"resources"`
	}{m.EntryResourceID, m.Resources})
}
func candidateExactCapability(raw []byte) bool {
	var v map[string]any
	if decodeRuntimeCandidate(raw, &v, 2048) != nil {
		return false
	}
	a, e := candidateCanonicalRaw(raw)
	b, _ := candidateCanonicalRaw([]byte(RuntimeCandidateCapabilityJSON))
	return e == nil && bytes.Equal(a, b)
}
func parseCandidateBinding(raw []byte) (candidateBinding, runtimeCandidateManifest, error) {
	var b candidateBinding
	bad := func() (candidateBinding, runtimeCandidateManifest, error) {
		return b, runtimeCandidateManifest{}, errRuntimeCandidate
	}
	if decodeRuntimeCandidate(raw, &b, RuntimeCandidateBudget) != nil || b.Schema != "team-runtime-candidate-binding/v1" || b.Authority != "delegated_plan" || b.OriginKind != "static_delivery" {
		return bad()
	}
	s := b.Scope
	teamID, e := strconv.ParseInt(s.TeamID, 10, 64)
	if e != nil || teamID < 1 || strconv.FormatInt(teamID, 10) != s.TeamID || !teamImageOperationKey(s.OwnerKey) || !teamImageOperationKey(s.BindingID) || !candidateControlID(s.ProjectID) || !candidateControlID(s.RunID) || !candidateControlID(s.TaskID) || !candidateControlID(s.InputSnapshotID) || s.PlanVersion < 1 || s.WorkerEpoch < 1 || (s.RoleKey != "lead_art" && s.RoleKey != "regression_testing") {
		return bad()
	}
	for _, v := range []string{s.SessionID, s.ClientInstanceID, s.WorkspaceID, s.WorkspaceEpoch} {
		if !candidateIdentifier(v) {
			return bad()
		}
	}
	for i, d := range []candidateDocument{b.Spec, b.Manifest} {
		o := b.SpecOrigin
		key := "runtime_capture_spec"
		if i == 1 {
			o = b.ManifestOrigin
			key = "candidate_manifest"
		}
		if !pixelPath(d.Path) || !teamImageOperationKey(d.SHA256) || teamNativeDigest([]byte(d.Body)) != d.SHA256 || o.InputKey != key || o.InputRef != "file:"+d.Path || o.ContextReceiptID != s.InputSnapshotID || !teamImageOperationKey(o.ContextDigest) {
			return bad()
		}
	}
	spec, m, e := parseRuntimeCapturePair([]byte(b.Spec.Body), []byte(b.Manifest.Body))
	if e != nil || b.Spec.Path == b.Manifest.Path || b.Manifest.Path != spec.Candidate.ManifestPath || b.SpecOrigin.ContextDigest != b.ManifestOrigin.ContextDigest {
		return bad()
	}
	digest, e := candidateResourceDigest(m)
	if e != nil || digest != b.ResourceSetDigest {
		return bad()
	}
	o := b.Source
	if o.InputKey != "candidate_assets" || o.RunID != s.RunID || !candidateControlID(o.TaskID) || o.TaskID == s.TaskID || !candidateIdentifier(o.TaskKey) || o.TaskKey != spec.Candidate.SourceTaskKey || !candidateIdentifier(o.RoleKey) || o.PlanVersion < 1 || o.WorkerEpoch < 1 || int64(o.PlanVersion) > int64(s.PlanVersion) || !candidateControlID(o.InputSnapshotID) || !candidateControlID(o.SubmissionID) || !teamImageOperationKey(o.ResultDigest) || !teamImageOperationKey(o.SourceBundleDigest) || !candidateIdentifier(o.AcceptanceOwner) {
		return bad()
	}
	switch o.Access {
	case "assigned_review":
		if o.AcceptanceOwner != s.RoleKey {
			return bad()
		}
	case "accepted_dependency":
	default:
		return bad()
	}
	switch {
	case strings.HasPrefix(o.InputRef, "task:"):
		if o.InputRef != "task:"+o.TaskKey || int64(o.PlanVersion) != int64(s.PlanVersion) {
			return bad()
		}
	case strings.HasPrefix(o.InputRef, "accepted:"):
		if o.InputRef != "accepted:"+o.TaskID || o.Access != "accepted_dependency" || int64(o.PlanVersion) >= int64(s.PlanVersion) {
			return bad()
		}
	case strings.HasPrefix(o.InputRef, "continuation:"):
		if !candidateControlID(strings.TrimPrefix(o.InputRef, "continuation:")) {
			return bad()
		}
	default:
		return bad()
	}
	p := o.ManifestProducer
	if p.Kind != "fixed_file_write" || (p.ToolName != "write_file" && p.ToolName != "create_file") || !candidateControlID(p.OperationID) || !candidateControlID(p.GrantID) || !teamImageOperationKey(p.RequestDigest) || !teamImageOperationKey(p.ResultDigest) || p.ArtifactRef != "artifact:"+p.OperationID+":"+b.Manifest.Path || len(p.ArtifactRef) > 1024 || p.SHA256 != b.Manifest.SHA256 || int64(p.SizeBytes) != int64(len(b.Manifest.Body)) {
		return bad()
	}
	return b, m, nil
}
func candidateReason(v string) bool {
	switch v {
	case "file_missing", "size_mismatch", "sha_mismatch", "file_changed", "not_regular_file", "budget_exceeded":
		return true
	}
	return false
}
func parseCandidateResult(raw []byte, b candidateBinding, digest string) (candidateResult, error) {
	var r candidateResult
	if decodeRuntimeCandidate(raw, &r, RuntimeCandidateBudget) != nil || len(r.Artifacts) != 0 {
		return r, errRuntimeCandidate
	}
	f := r.Facts
	m, e := parseRuntimeCandidateManifest([]byte(b.Manifest.Body))
	if e != nil || f.Schema != "team-runtime-candidate-collection/v1" || !candidateControlID(f.OperationID) || !candidateControlID(f.GrantID) || f.BindingDigest != digest || f.OriginKind != "static_delivery" || f.BuildStatus != "not_proven" {
		return r, errRuntimeCandidate
	}
	if !r.Success {
		if f.Status != "blocked" || !candidateReason(f.ReasonCode) || f.Collection != nil || f.CollectionDigest != nil || f.Failure == nil || f.Failure.ReasonCode != f.ReasonCode {
			return r, errRuntimeCandidate
		}
		v := f.Failure
		if v.ResourceIndex != nil && (int64(*v.ResourceIndex) < 0 || int64(*v.ResourceIndex) >= int64(len(m.Resources))) {
			return r, errRuntimeCandidate
		}
		switch v.Stage {
		case "spec", "manifest":
			if v.ResourceIndex != nil {
				return r, errRuntimeCandidate
			}
		case "resource":
			if v.ResourceIndex == nil {
				return r, errRuntimeCandidate
			}
		case "final_verify":
		default:
			return r, errRuntimeCandidate
		}
		return r, nil
	}
	if f.Status != "collected" || f.ReasonCode != "ok" || f.Failure != nil || f.Collection == nil || f.CollectionDigest == nil {
		return r, errRuntimeCandidate
	}
	c := f.Collection
	if c.SpecSHA256 != b.Spec.SHA256 || c.ManifestSHA256 != b.Manifest.SHA256 || int64(c.ManifestSizeBytes) != int64(len(b.Manifest.Body)) || c.ResourceSetDigest != b.ResourceSetDigest || len(c.Resources) != len(m.Resources) {
		return r, errRuntimeCandidate
	}
	var total runtimeCaptureInteger
	for i, v := range c.Resources {
		want := m.Resources[i]
		if int64(v.Index) != int64(i) || v.ResourceID != want.ID || v.Path != want.Path || v.SHA256 != want.SHA256 || v.SizeBytes != want.SizeBytes {
			return r, errRuntimeCandidate
		}
		total += v.SizeBytes
	}
	cd, e := candidateDigest("team-runtime-candidate-observation/v1", c)
	if e != nil || cd != *f.CollectionDigest || total != c.TotalSizeBytes {
		return r, errRuntimeCandidate
	}
	return r, nil
}

type candidateScope struct {
	OwnerKey         string                `json:"owner_key"`
	TeamID           string                `json:"team_id"`
	ProjectID        string                `json:"project_id"`
	RunID            string                `json:"run_id"`
	TaskID           string                `json:"task_id"`
	PlanVersion      runtimeCaptureInteger `json:"plan_version"`
	WorkerEpoch      runtimeCaptureInteger `json:"worker_epoch"`
	BindingID        string                `json:"binding_id"`
	SessionID        string                `json:"session_id"`
	ClientInstanceID string                `json:"client_instance_id"`
	WorkspaceID      string                `json:"workspace_id"`
	WorkspaceEpoch   string                `json:"workspace_epoch"`
	InputSnapshotID  string                `json:"input_snapshot_id"`
	RoleKey          string                `json:"role_key"`
}

func candidateKeys(raw []byte, typ reflect.Type) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if typ.Kind() == reflect.Pointer {
			return nil
		}
		return errRuntimeCandidate
	}
	if typ.Kind() == reflect.Pointer {
		return candidateKeys(raw, typ.Elem())
	}
	switch typ.Kind() {
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields) != typ.NumField() {
			return errRuntimeCandidate
		}
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			name := f.Tag.Get("json")
			value, ok := fields[name]
			if !ok || candidateKeys(value, f.Type) != nil {
				return errRuntimeCandidate
			}
		}
	case reflect.Slice:
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || items == nil {
			return errRuntimeCandidate
		}
		for _, v := range items {
			if candidateKeys(v, typ.Elem()) != nil {
				return errRuntimeCandidate
			}
		}
	}
	return nil
}

var errRuntimeCandidate = errors.New("team_runtime_candidate_input_invalid")
var candidateIdentifierRE = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
var candidateIDRE = regexp.MustCompile(`^[a-f0-9]{32}$`)

func candidateControlID(v string) bool  { return candidateIDRE.MatchString(v) }
func candidateIdentifier(v string) bool { return candidateIdentifierRE.MatchString(v) }
func candidateJSONValid(raw []byte) error {
	var v interface{}
	if !teamFixedWriteUnicode(raw) {
		return errRuntimeCandidate
	}
	return decodeTeamVerificationStrict(raw, &v)
}
func candidateCanonicalRaw(raw []byte) ([]byte, error) {
	v, e := teamPixelParse(raw)
	if e != nil {
		return nil, e
	}
	return []byte(compositionCanonical(v)), nil
}

type candidateArgs struct {
	BindingDigest string `json:"binding_digest"`
}
