//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"time"
)

const teamRuntimeCapturePrimitive = "windows-team-runtime-page-capture/v1"
const teamRuntimeCaptureCapabilityJSON = `{"schema":"team-runtime-page-capture/v1","mode":"fixed_page","read_only":false,"max_binding_bytes":262144,"max_result_bytes":131072,"max_resources":128,"max_png_bytes":67108864,"max_evidence_bytes":131072}`

var errTeamRuntimeCapture = errors.New("team_runtime_page_capture_invalid")
var errTeamRuntimeCaptureUnavailable = errors.New("team_runtime_page_capture_browser_unavailable")

type teamRuntimeCaptureBinding struct {
	Schema          string            `json:"schema"`
	Authority       string            `json:"authority"`
	Mode            string            `json:"mode"`
	Scope           candidateScope    `json:"scope"`
	CandidateDigest string            `json:"candidate_binding_sha256"`
	Spec            candidateDocument `json:"spec"`
	Manifest        candidateDocument `json:"manifest"`
}
type teamRuntimeCaptureExecution struct {
	OperationID         string `json:"operation_id"`
	GrantID             string `json:"grant_id"`
	VisualBindingDigest string `json:"visual_binding_digest"`
	StartID             string `json:"start_id"`
}
type teamRuntimeCaptureCommand struct {
	Version        runtimeCaptureInteger       `json:"version"`
	Action         string                      `json:"action"`
	Key            string                      `json:"operation_key"`
	Root           string                      `json:"root"`
	Identity       teamDirectoryIdentity       `json:"root_identity"`
	WriteRoots     []string                    `json:"write_roots"`
	ProofDirectory string                      `json:"proof_directory"`
	Expires        runtimeCaptureInteger       `json:"expires_at_ms"`
	Scope          candidateScope              `json:"scope"`
	Body           string                      `json:"binding_body"`
	Digest         string                      `json:"binding_digest"`
	CandidateBody  string                      `json:"candidate_binding_body"`
	Arguments      candidateArgs               `json:"arguments"`
	Execution      teamRuntimeCaptureExecution `json:"execution"`
}
type teamRuntimeCaptureEnvironment struct {
	ProfileID     string                `json:"profile_id"`
	Browser       string                `json:"browser"`
	BrowserSHA256 string                `json:"browser_sha256"`
	Runner        string                `json:"runner"`
	RunnerSHA256  string                `json:"runner_sha256"`
	FontSetSHA256 string                `json:"font_set_sha256"`
	OS            string                `json:"os"`
	RenderBackend string                `json:"render_backend"`
	CDPProtocol   string                `json:"cdp_protocol"`
	Locale        string                `json:"locale"`
	Timezone      string                `json:"timezone"`
	ColorScheme   string                `json:"color_scheme"`
	WidthCSS      runtimeCaptureInteger `json:"width_css"`
	HeightCSS     runtimeCaptureInteger `json:"height_css"`
	DPR           runtimeCaptureInteger `json:"dpr"`
}
type teamRuntimeCaptureOutput struct {
	Observation *teamRuntimeStableObservation
	Environment teamRuntimeCaptureEnvironment
	Evidence    []byte
}

// An installed, pinned environment is the sole owner of an isolated process,
// its font provenance and exit receipt. No executable/path/flags enter wire.
type teamRuntimeCaptureRunner interface {
	Capture(context.Context, *teamRuntimeResources, teamRuntimeCaptureCommand, runtimeCaptureSpec) (*teamRuntimeCaptureOutput, error)
	Close() error
}
type teamRuntimeCaptureFactory func(context.Context, string) (teamRuntimeCaptureRunner, error)

// The factory selects only a release-registered dedicated environment in the
// one-shot Worker. Ordinary proxy processes and unregistered installations
// remain unavailable; no user browser is a fallback.
func installedTeamRuntimeCapture(ctx context.Context, profile string) (teamRuntimeCaptureRunner, error) {
	return registeredTeamRuntimeCapture(ctx, profile)
}

func validateTeamRuntimeCapture(c teamRuntimeCaptureCommand) (teamRuntimeCaptureBinding, runtimeCaptureSpec, error) {
	var b teamRuntimeCaptureBinding
	var spec runtimeCaptureSpec
	if c.Version != 1 || c.Action != "capture_runtime_page" && c.Action != "reconcile" || !teamImageOperationKey(c.Key) ||
		!teamImageOperationKey(c.Digest) || c.Arguments.BindingDigest != c.Digest || c.Identity.Volume == "" || c.Identity.File == "" ||
		!candidateControlID(c.Execution.OperationID) || !candidateControlID(c.Execution.GrantID) || !candidateControlID(c.Execution.StartID) ||
		!teamImageOperationKey(c.Execution.VisualBindingDigest) || int64(c.Expires) <= time.Now().UnixMilli() || int64(c.Expires) > time.Now().Add(120*time.Second).UnixMilli() {
		return b, spec, errTeamRuntimeCapture
	}
	if decodeRuntimeCandidate([]byte(c.Body), &b, 262144) != nil || teamNativeDigest([]byte(c.Body)) != c.Digest ||
		b.Schema != "team-runtime-page-capture-binding/v1" || b.Authority != "delegated_plan" || b.Mode != "fixed_page" ||
		!reflect.DeepEqual(c.Scope, b.Scope) || b.Scope.RoleKey != "lead_art" && b.Scope.RoleKey != "regression_testing" {
		return b, spec, errTeamRuntimeCapture
	}
	canonical, e := candidateCanonicalRaw([]byte(c.Body))
	if e != nil || string(canonical) != c.Body {
		return b, spec, errTeamRuntimeCapture
	}
	candidate, _, e := parseCandidateBinding([]byte(c.CandidateBody))
	if e != nil {
		return b, spec, e
	}
	if teamNativeDigest([]byte(c.CandidateBody)) != b.CandidateDigest || !reflect.DeepEqual(candidate.Scope, b.Scope) || candidate.Spec != b.Spec || candidate.Manifest != b.Manifest {
		return b, spec, errTeamRuntimeCapture
	}
	spec, e = parseRuntimeCaptureSpec([]byte(b.Spec.Body))
	if e != nil {
		return b, spec, e
	}
	if spec.Output.PNGPath == b.Spec.Path || spec.Output.EvidencePath == b.Spec.Path {
		return b, spec, errTeamRuntimeCapture
	}
	if !teamDirectoryAbsolute(c.Root) || !teamDirectoryAbsolute(c.ProofDirectory) || teamDirectoryWithin(c.Root, c.ProofDirectory) || len(c.WriteRoots) < 1 || len(c.WriteRoots) > 128 {
		return b, spec, errTeamRuntimeCapture
	}
	for _, path := range []string{spec.Output.PNGPath, spec.Output.EvidencePath} {
		allowed := false
		for _, root := range c.WriteRoots {
			if !teamDirectoryAbsolute(root) || !teamDirectoryWithin(c.Root, root) {
				return b, spec, errTeamRuntimeCapture
			}
			allowed = allowed || teamDirectoryWithin(root, filepath.Join(c.Root, filepath.FromSlash(path)))
		}
		if !allowed {
			return b, spec, errTeamRuntimeCapture
		}
	}
	return b, spec, nil
}

func runTeamRuntimeCapture(ctx context.Context, input io.Reader, output io.Writer) error {
	return runTeamRuntimeCaptureWithFactory(ctx, input, output, installedTeamRuntimeCapture)
}
func runTeamRuntimeCaptureWithFactory(ctx context.Context, input io.Reader, output io.Writer, factory teamRuntimeCaptureFactory) (err error) {
	stage := "input"
	defer func() { err = teamCaptureStage(stage, err) }()
	reader := bufio.NewReader(input)
	raw, e := readTeamImageLine(reader, 1200*1024)
	if e != nil {
		return e
	}
	var probe map[string]interface{}
	if decodeRuntimeCandidate(raw, &probe, 1200*1024) != nil {
		return errTeamRuntimeCapture
	}
	enc := json.NewEncoder(output)
	if probe["action"] == "probe" {
		if len(probe) != 2 || probe["version"] != float64(1) {
			return errTeamRuntimeCapture
		}
		var cap interface{}
		_ = json.Unmarshal([]byte(teamRuntimeCaptureCapabilityJSON), &cap)
		state, reason := teamRuntimeInstalledStatus(ctx)
		frame := map[string]interface{}{"version": 1, "primitive": teamRuntimeCapturePrimitive, "state": state, "capability": cap}
		if reason != "" {
			frame["reason_code"] = reason
		}
		return enc.Encode(frame)
	}
	var c teamRuntimeCaptureCommand
	if decodeRuntimeCandidate(raw, &c, 1200*1024) != nil {
		return errTeamRuntimeCapture
	}
	b, spec, e := validateTeamRuntimeCapture(c)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(int64(c.Expires)))
	defer cancel()
	if c.Action == "reconcile" {
		stage = "reconcile"
		publication, e := reconcileTeamRuntimeCapture(ctx, c, b, spec)
		if e != nil {
			return e
		}
		return enc.Encode(map[string]interface{}{"version": 1, "primitive": teamRuntimeCapturePrimitive, "operation_key": c.Key, "state": "observed", "publication": publication})
	}
	ready := func(result map[string]interface{}) error {
		if e := enc.Encode(map[string]interface{}{"version": 1, "primitive": teamRuntimeCapturePrimitive, "operation_key": c.Key, "phase": "ready", "result": result}); e != nil {
			return e
		}
		line, e := readTeamImageLine(reader, 4096)
		if e != nil {
			return e
		}
		v, e := teamPixelParse(line)
		a := pixelMap(v)
		if e != nil || len(a) != 3 || pixelInt(a, "version") != 1 || a["action"] != "commit" || a["operation_key"] != c.Key || ctx.Err() != nil {
			return errTeamRuntimeCapture
		}
		return nil
	}
	result, e := executeTeamRuntimeCapture(ctx, c, b, spec, ready, factory)
	if e != nil {
		return e
	}
	stage = "reply"
	return enc.Encode(map[string]interface{}{"version": 1, "primitive": teamRuntimeCapturePrimitive, "operation_key": c.Key, "state": "completed", "result": result})
}

func executeTeamRuntimeCapture(ctx context.Context, c teamRuntimeCaptureCommand, b teamRuntimeCaptureBinding, spec runtimeCaptureSpec, ready func(map[string]interface{}) error, factory teamRuntimeCaptureFactory) (_ map[string]interface{}, err error) {
	stage := "start"
	defer func() { err = teamCaptureStage(stage, err) }()
	// Refuse a second browser even when a caller bypasses the host journal.
	startPath := filepath.Join(c.ProofDirectory, "runtime-capture-start.json")
	if inspectNativeTeamFileCommitWithLimit(startPath, c.ProofDirectory, "capture-start-"+c.Key, 4096) != "not_started" {
		return nil, errors.New("team_runtime_page_capture_reconcile_required")
	}
	facts := map[string]interface{}{"schema": "team-runtime-page-capture/v1", "binding_digest": c.Digest, "scope": b.Scope, "execution": c.Execution, "environment": nil, "status": "blocked", "reason_code": "browser_unavailable", "screenshot": nil, "evidence": nil, "coverage": map[string]string{"capture": "not_run", "layout": "not_run", "contrast": "inconclusive", "function": "not_run"}}
	result := map[string]interface{}{"success": false, "facts": facts, "artifacts": []interface{}{}}
	startRaw, e := json.Marshal(map[string]interface{}{"operation_key": c.Key, "binding_digest": c.Digest, "execution": c.Execution, "root_identity": c.Identity})
	if e != nil {
		return nil, e
	}
	state, e := nativeTeamFileCASWithLimit(teamHandoffCASRequest{Path: startPath, ProofDirectory: c.ProofDirectory, CommitID: "capture-start-" + c.Key, ExpectedAbsent: true, CandidateRaw: string(startRaw)}, 4096, nil, ctx.Err)
	if e != nil || state != "applied" {
		return nil, errors.New("team_runtime_page_capture_start_unknown")
	}
	stage = "resources"
	resources, e := openTeamRuntimeResources(ctx, teamRuntimeResourcesInput{Root: c.Root, RootIdentity: c.Identity, BindingBody: c.CandidateBody, BindingDigest: b.CandidateDigest, Scope: b.Scope, ExpiresAtMS: int64(c.Expires)}, func() error { return ctx.Err() })
	if e != nil {
		return nil, e
	}
	defer resources.Close()
	stage = "launch"
	runner, e := factory(ctx, spec.EnvironmentProfileID)
	closed := false
	defer func() {
		if runner != nil && !closed {
			_ = runner.Close()
		}
	}()
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !errors.Is(e, errTeamRuntimeCaptureUnavailable) || runner != nil {
			return nil, e
		}
		return result, nil
	}
	if runner == nil {
		return nil, errTeamRuntimeCapture
	}
	stage = "capture"
	captured, e := runner.Capture(ctx, resources, c, spec)
	if e != nil {
		return nil, e
	}
	stage = "shutdown"
	if e = runner.Close(); e != nil {
		return nil, e
	}
	closed = true
	stage = "resource_verify"
	if e = resources.Verify(); e != nil {
		return nil, e
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	stage = "result"
	if captured == nil || captured.Observation == nil {
		return nil, errTeamRuntimeCapture
	}
	o := captured.Observation
	if o.Width != int(spec.Viewport.WidthCSS*spec.Viewport.DPR) || o.Height != int(spec.Viewport.HeightCSS*spec.Viewport.DPR) || len(o.PNG) < 1 || len(o.PNG) > 67108864 || teamNativeDigest(o.PNG) != o.PNGSHA256 || !teamImageOperationKey(o.RGBASHA256) ||
		len(captured.Evidence) < 1 || len(captured.Evidence) > 131072 || !teamRuntimePipeJSON(captured.Evidence) || !validTeamRuntimeCaptureEnvironment(captured.Environment, spec) {
		return nil, errTeamRuntimeCapture
	}
	screenshot := map[string]interface{}{"path": spec.Output.PNGPath, "raw_sha256": o.PNGSHA256, "size_bytes": len(o.PNG), "width": o.Width, "height": o.Height, "rgba_sha256": o.RGBASHA256}
	evidence := map[string]interface{}{"path": spec.Output.EvidencePath, "raw_sha256": teamNativeDigest(captured.Evidence), "size_bytes": len(captured.Evidence)}
	facts["environment"] = captured.Environment
	facts["status"] = "captured"
	facts["reason_code"] = "ok"
	facts["screenshot"] = screenshot
	facts["evidence"] = evidence
	facts["coverage"] = map[string]string{"capture": "complete", "layout": "observed", "contrast": "inconclusive", "function": "not_run"}
	result["success"] = true
	result["artifacts"] = []interface{}{map[string]string{"path": spec.Output.PNGPath, "digest": o.PNGSHA256, "state": "completed"}, map[string]string{"path": spec.Output.EvidencePath, "digest": teamNativeDigest(captured.Evidence), "state": "completed"}}
	stage = "publish"
	return publishTeamRuntimeCapture(ctx, c, result, [][]byte{o.PNG, captured.Evidence}, ready, resources.Verify)
}

func validTeamRuntimeCaptureEnvironment(e teamRuntimeCaptureEnvironment, s runtimeCaptureSpec) bool {
	for _, v := range []string{e.ProfileID, e.Browser, e.Runner, e.OS, e.RenderBackend, e.CDPProtocol, e.Locale, e.Timezone} {
		if !candidateIdentifier(v) {
			return false
		}
	}
	return teamImageOperationKey(e.BrowserSHA256) && teamImageOperationKey(e.RunnerSHA256) && teamImageOperationKey(e.FontSetSHA256) && e.ProfileID == s.EnvironmentProfileID && e.WidthCSS == s.Viewport.WidthCSS && e.HeightCSS == s.Viewport.HeightCSS && e.DPR == s.Viewport.DPR && (e.ColorScheme == "light" || e.ColorScheme == "dark" || e.ColorScheme == "no-preference")
}

type teamRuntimeCapturePlan struct {
	Schema        string                       `json:"schema"`
	Key           string                       `json:"operation_key"`
	BindingDigest string                       `json:"binding_digest"`
	Execution     teamRuntimeCaptureExecution  `json:"execution"`
	Root          string                       `json:"root"`
	Identity      teamDirectoryIdentity        `json:"root_identity"`
	ResultBody    string                       `json:"result_body"`
	Files         []teamRuntimeCaptureFilePlan `json:"files"`
}
type teamRuntimeCaptureFilePlan struct {
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	ArtifactID string `json:"artifact_id"`
	CommitID   string `json:"commit_id"`
	MimeType   string `json:"mime_type"`
}

func runtimeCaptureFileCommand(c teamRuntimeCaptureCommand, f teamRuntimeCaptureFilePlan, action string) teamImageFileCommand {
	return teamImageFileCommand{Version: 1, Action: action, Root: c.Root, Path: f.Path, RootIdentity: &c.Identity, WriteRoots: c.WriteRoots, ProofDirectory: c.ProofDirectory,
		ArtifactID: f.ArtifactID, CommitID: f.CommitID, SHA256: f.SHA256, SizeBytes: f.SizeBytes, MimeType: f.MimeType, ExpiresAtMS: int64(c.Expires)}
}

func publishTeamRuntimeCapture(ctx context.Context, c teamRuntimeCaptureCommand, result map[string]interface{}, bodies [][]byte, ready func(map[string]interface{}) error, verify func() error) (map[string]interface{}, error) {
	raw, e := json.Marshal(result)
	if e != nil || len(raw) > 131072 || len(bodies) != 2 {
		return nil, errTeamRuntimeCapture
	}
	f := pixelMap(result["facts"])
	paths := []string{pixelText(pixelMap(f["screenshot"]), "path"), pixelText(pixelMap(f["evidence"]), "path")}
	plan := teamRuntimeCapturePlan{Schema: "team-runtime-page-capture-publication/v1", Key: c.Key, BindingDigest: c.Digest, Execution: c.Execution, Root: c.Root, Identity: c.Identity, ResultBody: string(raw)}
	for i, path := range paths {
		id := teamNativeDigest([]byte(c.Key + "/" + path))[:32]
		mime := "image/png"
		if i == 1 {
			mime = "application/json"
		}
		plan.Files = append(plan.Files, teamRuntimeCaptureFilePlan{Path: path, ArtifactID: id, CommitID: "image-" + id, SHA256: teamNativeDigest(bodies[i]), SizeBytes: int64(len(bodies[i])), MimeType: mime})
	}
	planRaw, e := json.Marshal(plan)
	if e != nil || len(planRaw) > 262144 {
		return nil, errTeamRuntimeCapture
	}
	check := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return verify()
	}
	state, e := nativeTeamFileCASWithLimit(teamHandoffCASRequest{Path: filepath.Join(c.ProofDirectory, "runtime-capture-plan.json"), ProofDirectory: c.ProofDirectory, CommitID: "capture-plan-" + c.Key, ExpectedAbsent: true, CandidateRaw: string(planRaw)}, 262144, nil, check)
	if e != nil || state != "applied" {
		return nil, errors.New("team_runtime_page_capture_plan_unknown")
	}
	// This durable plan is expected output, never a claim of publication. Each
	// following transaction has its own proof; recovery only verifies those.
	if e = check(); e != nil {
		return nil, e
	}
	if e = ready(result); e != nil {
		return nil, e
	}
	for i, f := range plan.Files {
		file := runtimeCaptureFileCommand(c, f, "commit")
		if e = check(); e != nil {
			return nil, e
		}
		if i == 0 {
			_, e = nativeTeamImageFileWithCommitGuard(file, bodies[i], check, check)
		} else {
			_, e = nativeTeamRuntimeEvidenceFile(file, bodies[i], check, check)
		}
		if e != nil {
			return nil, e
		}
	}
	if e = check(); e != nil {
		return nil, e
	}
	return result, nil
}

// A recovery receipt makes no call to factory, Begin, ready, or commit. Missing
// second output remains partial; it cannot cause overwrite of the first file.
func reconcileTeamRuntimeCapture(ctx context.Context, c teamRuntimeCaptureCommand, b teamRuntimeCaptureBinding, s runtimeCaptureSpec) (map[string]interface{}, error) {
	path := filepath.Join(c.ProofDirectory, "runtime-capture-plan.json")
	state := inspectNativeTeamFileCommitWithLimit(path, c.ProofDirectory, "capture-plan-"+c.Key, 262144)
	if state == "not_started" {
		return map[string]interface{}{"schema": "team-runtime-page-capture-publication/v1", "operation_key": c.Key, "binding_digest": c.Digest, "execution": c.Execution, "state": "no_plan", "files": []interface{}{}}, nil
	}
	if state != "durably_applied" {
		return nil, errors.New("team_runtime_page_capture_plan_unknown")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	var plan teamRuntimeCapturePlan
	if decodeRuntimeCandidate(raw, &plan, 262144) != nil || plan.Schema != "team-runtime-page-capture-publication/v1" || plan.Key != c.Key || plan.BindingDigest != c.Digest || plan.Execution != c.Execution || plan.Root != c.Root || plan.Identity != c.Identity || len(plan.Files) != 2 {
		return nil, errTeamRuntimeCapture
	}
	files := make([]map[string]interface{}, 0, 2)
	all := true
	for i, f := range plan.Files {
		file := runtimeCaptureFileCommand(c, f, "verify")
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		want := s.Output.PNGPath
		mime := "image/png"
		if i == 1 {
			want = s.Output.EvidencePath
			mime = "application/json"
		}
		if file.Path != want || !teamImageOperationKey(file.SHA256) || file.SizeBytes < 1 || file.SizeBytes > 67108864 || i == 1 && file.SizeBytes > 131072 || file.MimeType != mime || file.ArtifactID != teamNativeDigest([]byte(c.Key + "/" + want))[:32] || file.CommitID != "image-"+file.ArtifactID {
			return nil, errTeamRuntimeCapture
		}
		status := "unconfirmed"
		var fact teamImageFileFact
		if i == 0 {
			fact, e = nativeTeamImageFileWithCommitGuard(file, nil, func() error { return errTeamRuntimeCapture }, nil)
		} else {
			fact, e = nativeTeamRuntimeEvidenceFile(file, nil, func() error { return errTeamRuntimeCapture }, nil)
		}
		if e == nil {
			status = "verified"
		} else {
			all = false
		}
		files = append(files, map[string]interface{}{"path": file.Path, "expected_sha256": file.SHA256, "expected_size_bytes": file.SizeBytes, "state": status, "fact": fact})
	}
	resultState := "partial"
	if all {
		resultState = "verified"
	}
	// Read plan again under the original commit proof; never adopt replacements.
	current, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(current, raw) || inspectNativeTeamFileCommitWithLimit(path, c.ProofDirectory, "capture-plan-"+c.Key, 262144) != "durably_applied" {
		return nil, errTeamRuntimeCapture
	}
	return map[string]interface{}{"schema": plan.Schema, "operation_key": c.Key, "binding_digest": c.Digest, "execution": c.Execution, "state": resultState, "files": files}, nil
}
