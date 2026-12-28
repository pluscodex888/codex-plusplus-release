package service

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// teamRuntimePageCaptureBinding is the server-created bridge between the
// authenticated static candidate and the native page runner. It is kept
// separate from the candidate binding so a read-only resource observation can
// never be treated as browser execution permission. The protected factory
// authenticates every delivered resource before exposing this binding.
type teamRuntimePageCaptureBinding struct {
	Schema                 string                  `json:"schema"`
	Authority              string                  `json:"authority"`
	Mode                   string                  `json:"mode"`
	Scope                  teamVisualPixelScope    `json:"scope"`
	CandidateBindingSHA256 string                  `json:"candidate_binding_sha256"`
	Spec                   teamVisualPixelSpecFile `json:"spec"`
	Manifest               teamVisualPixelSpecFile `json:"manifest"`
}

type teamRuntimePageCaptureDispatch struct {
	Binding       teamRuntimePageCaptureBinding
	BindingDigest string
	Execution     teamRuntimePageCaptureExecution
}

func teamRuntimePageCaptureBindingError(kind string) error {
	return teamRuntimePageCaptureError("binding_" + kind)
}

// buildTeamRuntimePageCaptureBinding is the only factory for this binding.
// It consumes the already validated candidate binding and copies its exact
// document bytes; callers cannot supply a URL, output path, or replacement
// manifest to the capture adapter.
func buildTeamRuntimePageCaptureBinding(candidate teamRuntimeCandidateBinding) (*teamRuntimePageCaptureBinding, error) {
	raw, err := teamRuntimeCandidateCanonical(candidate)
	if err != nil {
		return nil, err
	}
	parsed, err := parseTeamRuntimeCandidateBinding(raw)
	if err != nil || parsed == nil {
		return nil, teamRuntimePageCaptureBindingError("candidate")
	}
	if parsed.Scope.RoleKey != "lead_art" && parsed.Scope.RoleKey != "regression_testing" {
		return nil, teamRuntimePageCaptureBindingError("role")
	}
	b := teamRuntimePageCaptureBinding{
		Schema:                 "team-runtime-page-capture-binding/v1",
		Authority:              "delegated_plan",
		Mode:                   "fixed_page",
		Scope:                  parsed.Scope,
		CandidateBindingSHA256: TeamBytesDigest(raw),
		Spec:                   parsed.Spec,
		Manifest:               parsed.Manifest,
	}
	canonical, err := teamRuntimePageCaptureBindingCanonical(b)
	if err != nil {
		return nil, err
	}
	return parseTeamRuntimePageCaptureBinding(canonical)
}

func teamRuntimePageCaptureBindingCanonical(value teamRuntimePageCaptureBinding) ([]byte, error) {
	raw, err := common.Marshal(value)
	if err != nil {
		return nil, err
	}
	return canonicalTeamVisualPixelJSON(raw)
}

func parseTeamRuntimePageCaptureBinding(raw []byte) (*teamRuntimePageCaptureBinding, error) {
	invalid := teamRuntimePageCaptureBindingError("invalid")
	if len(raw) == 0 || len(raw) > teamRuntimePageCaptureBindingLimit || !teamRuntimeCaptureIntegerTokens(raw) {
		return nil, invalid
	}
	var b teamRuntimePageCaptureBinding
	if decodeTeamVisualPixelJSON(raw, teamRuntimePageCaptureBindingLimit, &b) != nil || b.Schema != "team-runtime-page-capture-binding/v1" || b.Authority != "delegated_plan" || b.Mode != "fixed_page" || !teamVisualPixelSHA(b.CandidateBindingSHA256) {
		return nil, invalid
	}
	s := b.Scope
	if !teamVisualPixelSHA(s.OwnerKey) || !teamVisualPixelSHA(s.BindingID) || !teamVisualPixelID(s.ProjectID) || !teamVisualPixelID(s.RunID) || !teamVisualPixelID(s.TaskID) || !teamVisualPixelPositive(s.PlanVersion) || !teamVisualPixelPositive(s.WorkerEpoch) || !validTeamIdentifier(s.SessionID) || !validTeamIdentifier(s.ClientInstanceID) || !validTeamIdentifier(s.WorkspaceID) || !validTeamIdentifier(s.WorkspaceEpoch) || !teamVisualPixelID(s.InputSnapshotID) || s.RoleKey != "lead_art" && s.RoleKey != "regression_testing" {
		return nil, invalid
	}
	if !teamVisualPixelPath(b.Spec.Path) || b.Spec.SHA256 != TeamBytesDigest([]byte(b.Spec.Body)) || !teamVisualPixelPath(b.Manifest.Path) || b.Manifest.SHA256 != TeamBytesDigest([]byte(b.Manifest.Body)) || b.Spec.Path == b.Manifest.Path {
		return nil, invalid
	}
	spec, err := parseTeamRuntimeCaptureSpec([]byte(b.Spec.Body))
	if err != nil || spec.Candidate.ManifestPath != b.Manifest.Path {
		return nil, invalid
	}
	if _, err = parseTeamRuntimeCaptureManifest([]byte(b.Manifest.Body)); err != nil || validateTeamRuntimeCaptureDocumentPair([]byte(b.Spec.Body), []byte(b.Manifest.Body)) != nil {
		return nil, invalid
	}
	canonical, err := teamRuntimePageCaptureBindingCanonical(b)
	if err != nil || !bytes.Equal(canonical, raw) {
		return nil, invalid
	}
	return &b, nil
}

// newTeamRuntimePageCaptureDispatch binds the sole Begin identity to the
// server-created binding.  It intentionally accepts no native execution
// fields beyond the identity returned by Begin.
func newTeamRuntimePageCaptureDispatch(bindingRaw, argsRaw []byte, execution teamRuntimePageCaptureExecution) (*teamRuntimePageCaptureDispatch, error) {
	binding, err := parseTeamRuntimePageCaptureBinding(bindingRaw)
	if err != nil {
		return nil, err
	}
	args, err := parseTeamRuntimePageCaptureArgs(argsRaw)
	if err != nil || args.BindingDigest != TeamBytesDigest(bindingRaw) {
		return nil, teamRuntimePageCaptureError("request_invalid")
	}
	if !teamVisualPixelID(execution.OperationID) || !teamVisualPixelID(execution.GrantID) || !teamVisualPixelSHA(execution.VisualBindingDigest) || !teamVisualPixelID(execution.StartID) {
		return nil, teamRuntimePageCaptureError("request_invalid")
	}
	return &teamRuntimePageCaptureDispatch{Binding: *binding, BindingDigest: args.BindingDigest, Execution: execution}, nil
}

func (d *teamRuntimePageCaptureDispatch) record(raw []byte) (*teamRuntimePageCaptureFacts, error) {
	if d == nil {
		return nil, teamRuntimePageCaptureError("result_invalid")
	}
	spec, err := parseTeamRuntimeCaptureSpec([]byte(d.Binding.Spec.Body))
	if err != nil {
		return nil, err
	}
	return parseTeamRuntimePageCaptureResult(raw, d.BindingDigest, d.Binding.Scope, d.Execution, *spec)
}

// teamRuntimePageCaptureBindingOutputPaths returns the exact two paths that a
// native adapter may publish.  It is intentionally not an authorization API;
// callers must still pass through the existing operation/Begin journal.
func teamRuntimePageCaptureBindingOutputPaths(binding teamRuntimePageCaptureBinding) (string, string, error) {
	spec, err := parseTeamRuntimeCaptureSpec([]byte(binding.Spec.Body))
	if err != nil || !strings.HasSuffix(spec.Output.PNGPath, ".png") || !strings.HasSuffix(spec.Output.EvidencePath, ".json") {
		return "", "", teamRuntimePageCaptureBindingError("output")
	}
	return spec.Output.PNGPath, spec.Output.EvidencePath, nil
}
