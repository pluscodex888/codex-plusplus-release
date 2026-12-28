//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	teamvisual "github.com/pluscodex888/codexpp-multinode-proxy/internal/teamvisual"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These cases exercise the product dispatcher/publication state machine and
// real Windows create-new transactions. The injected measurement is explicit:
// none of these cases establishes Chrome, rendering, or installed capability.
func runtimeCaptureFixture(t *testing.T) (teamRuntimeCaptureCommand, teamRuntimeCaptureBinding, runtimeCaptureSpec) {
	t.Helper()
	in, _ := runtimeResourcesFixture(t)
	candidate, _, e := parseCandidateBinding([]byte(in.BindingBody))
	if e != nil {
		t.Fatal(e)
	}
	b := teamRuntimeCaptureBinding{Schema: "team-runtime-page-capture-binding/v1", Authority: "delegated_plan", Mode: "fixed_page", Scope: candidate.Scope, CandidateDigest: in.BindingDigest, Spec: candidate.Spec, Manifest: candidate.Manifest}
	raw, _ := json.Marshal(b)
	raw, e = candidateCanonicalRaw(raw)
	if e != nil {
		t.Fatal(e)
	}
	spec, e := parseRuntimeCaptureSpec([]byte(b.Spec.Body))
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{spec.Output.PNGPath, spec.Output.EvidencePath} {
		if e = os.MkdirAll(filepath.Dir(filepath.Join(in.Root, filepath.FromSlash(p))), 0700); e != nil {
			t.Fatal(e)
		}
	}
	c := teamRuntimeCaptureCommand{Version: 1, Action: "capture_runtime_page", Key: strings.Repeat("a", 64), Root: in.Root, Identity: in.RootIdentity, WriteRoots: []string{in.Root},
		ProofDirectory: t.TempDir(), Expires: runtimeCaptureInteger(in.ExpiresAtMS), Scope: in.Scope, Body: string(raw), Digest: teamNativeDigest(raw), CandidateBody: in.BindingBody,
		Arguments: candidateArgs{BindingDigest: teamNativeDigest(raw)}, Execution: teamRuntimeCaptureExecution{OperationID: strings.Repeat("b", 32), GrantID: strings.Repeat("c", 32), VisualBindingDigest: strings.Repeat("d", 64), StartID: strings.Repeat("e", 32)}}
	if _, _, e = validateTeamRuntimeCapture(c); e != nil {
		t.Fatal(e)
	}
	return c, b, spec
}

type runtimeCaptureTestRunner struct {
	output           *teamRuntimeCaptureOutput
	captures, closes int
	closeErr         error
}

func (r *runtimeCaptureTestRunner) Capture(context.Context, *teamRuntimeResources, teamRuntimeCaptureCommand, runtimeCaptureSpec) (*teamRuntimeCaptureOutput, error) {
	r.captures++
	return r.output, nil
}
func (r *runtimeCaptureTestRunner) Close() error { r.closes++; return r.closeErr }
func runtimeCaptureMeasurement(t *testing.T, s runtimeCaptureSpec) *runtimeCaptureTestRunner {
	t.Helper()
	w, h := int(s.Viewport.WidthCSS*s.Viewport.DPR), int(s.Viewport.HeightCSS*s.Viewport.DPR)
	var pngBytes bytes.Buffer
	if e := png.Encode(&pngBytes, image.NewNRGBA(image.Rect(0, 0, w, h))); e != nil {
		t.Fatal(e)
	}
	raw := pngBytes.Bytes()
	sha := teamNativeDigest(raw)
	pixels, e := teamvisual.Compare(context.Background(), raw, raw, teamvisual.Binding{Width: w, Height: h, ReferenceSHA256: sha, ActualSHA256: sha})
	if e != nil {
		t.Fatal(e)
	}
	env := teamRuntimeCaptureEnvironment{ProfileID: s.EnvironmentProfileID, Browser: "injected-unit-only", BrowserSHA256: strings.Repeat("1", 64), Runner: "injected-unit-only", RunnerSHA256: strings.Repeat("2", 64), FontSetSHA256: strings.Repeat("3", 64), OS: "windows-unit", RenderBackend: "unit-only", CDPProtocol: "1.3", Locale: "en-US", Timezone: "UTC", ColorScheme: "light", WidthCSS: s.Viewport.WidthCSS, HeightCSS: s.Viewport.HeightCSS, DPR: s.Viewport.DPR}
	return &runtimeCaptureTestRunner{output: &teamRuntimeCaptureOutput{Observation: &teamRuntimeStableObservation{PNG: raw, PNGSHA256: sha, RGBASHA256: pixels.ActualPixelsSHA256, Width: w, Height: h}, Environment: env, Evidence: []byte(`{"schema":"unit-publication-evidence","not_browser_acceptance":true}`)}}
}
func TestTeamRuntimeCapturePublicationAndReadOnlyRecovery(t *testing.T) {
	c, b, s := runtimeCaptureFixture(t)
	runner := runtimeCaptureMeasurement(t, s)
	starts, ready := 0, 0
	factory := func(context.Context, string) (teamRuntimeCaptureRunner, error) { starts++; return runner, nil }
	result, e := executeTeamRuntimeCapture(context.Background(), c, b, s, func(map[string]interface{}) error { ready++; return nil }, factory)
	if e != nil || result["success"] != true || starts != 1 || ready != 1 || runner.captures != 1 || runner.closes != 1 {
		t.Fatal(result, e, starts, ready, runner)
	}
	receipt, e := reconcileTeamRuntimeCapture(context.Background(), c, b, s)
	if e != nil || receipt["state"] != "verified" {
		t.Fatal(receipt, e)
	}
	if _, e = executeTeamRuntimeCapture(context.Background(), c, b, s, func(map[string]interface{}) error { return nil }, factory); e == nil || starts != 1 {
		t.Fatal("restarted browser", e, starts)
	}
	path := filepath.Join(c.Root, filepath.FromSlash(s.Output.PNGPath))
	before, _ := os.ReadFile(path)
	if e = os.WriteFile(path, []byte("user replacement"), 0600); e != nil {
		t.Fatal(e)
	}
	receipt, e = reconcileTeamRuntimeCapture(context.Background(), c, b, s)
	if e != nil || receipt["state"] != "partial" {
		t.Fatal(receipt, e)
	}
	after, _ := os.ReadFile(path)
	if bytes.Equal(before, after) || string(after) != "user replacement" {
		t.Fatal("recovery changed a file")
	}
}
func TestTeamRuntimeCaptureSecondFileFailurePreservesFirst(t *testing.T) {
	c, b, s := runtimeCaptureFixture(t)
	runner := runtimeCaptureMeasurement(t, s)
	calls := 0
	factory := func(context.Context, string) (teamRuntimeCaptureRunner, error) { calls++; return runner, nil }
	_, e := executeTeamRuntimeCapture(context.Background(), c, b, s, func(map[string]interface{}) error {
		return os.WriteFile(filepath.Join(c.Root, filepath.FromSlash(s.Output.EvidencePath)), []byte("user owned"), 0600)
	}, factory)
	if e == nil {
		t.Fatal("second file collision passed")
	}
	pngPath := filepath.Join(c.Root, filepath.FromSlash(s.Output.PNGPath))
	raw, e := os.ReadFile(pngPath)
	if e != nil || teamNativeDigest(raw) != runner.output.Observation.PNGSHA256 {
		t.Fatal("first file lost", e)
	}
	receipt, e := reconcileTeamRuntimeCapture(context.Background(), c, b, s)
	if e != nil || receipt["state"] != "partial" {
		t.Fatal(receipt, e)
	}
	files := receipt["files"].([]map[string]interface{})
	if files[0]["state"] != "verified" || files[1]["state"] != "unconfirmed" {
		t.Fatal(files)
	}
	raw, e = os.ReadFile(filepath.Join(c.Root, filepath.FromSlash(s.Output.EvidencePath)))
	if e != nil || string(raw) != "user owned" {
		t.Fatal("adopted/overwrote second", e)
	}
	_, e = executeTeamRuntimeCapture(context.Background(), c, b, s, func(map[string]interface{}) error { return nil }, factory)
	if e == nil || calls != 1 {
		t.Fatal("replayed partial publication", e, calls)
	}
}
func TestTeamRuntimeCaptureNoBeginOrWriteScopeNeverStarts(t *testing.T) {
	for _, scenario := range []string{"begin", "second-path", "binding", "unknown-field"} {
		t.Run(scenario, func(t *testing.T) {
			c, _, s := runtimeCaptureFixture(t)
			switch scenario {
			case "begin":
				c.Execution.StartID = ""
			case "second-path":
				c.WriteRoots = []string{filepath.Join(c.Root, filepath.FromSlash(s.Output.PNGPath))}
			case "binding":
				c.Digest = strings.Repeat("0", 64)
			}
			raw, _ := json.Marshal(c)
			if scenario == "unknown-field" {
				raw = append(append([]byte(`{"browser_path":"host.exe",`), raw[1:]...), '\n')
			}
			calls := 0
			var out bytes.Buffer
			e := runTeamRuntimeCaptureWithFactory(context.Background(), bytes.NewReader(raw), &out, func(context.Context, string) (teamRuntimeCaptureRunner, error) {
				calls++
				return nil, errors.New("must not run")
			})
			if e == nil || calls != 0 || out.Len() != 0 {
				t.Fatal("unapproved runner", e, calls, out.String())
			}
		})
	}
}
func TestTeamRuntimeCaptureInstalledEnvironmentStaysUnavailable(t *testing.T) {
	c, _, _ := runtimeCaptureFixture(t)
	raw, _ := json.Marshal(c)
	var out bytes.Buffer
	if e := runTeamRuntimeCapture(context.Background(), bytes.NewReader(raw), &out); e != nil {
		t.Fatal(e)
	}
	var frame map[string]interface{}
	if json.Unmarshal(out.Bytes(), &frame) != nil {
		t.Fatal(out.String())
	}
	result := pixelMap(frame["result"])
	facts := pixelMap(result["facts"])
	if result["success"] != false || facts["environment"] != nil || facts["reason_code"] != "browser_unavailable" || pixelMap(facts["coverage"])["capture"] != "not_run" {
		t.Fatal(frame)
	}
	out.Reset()
	if e := runTeamRuntimeCapture(context.Background(), strings.NewReader(`{"version":1,"action":"probe"}`), &out); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(out.String(), `"state":"unavailable"`) {
		t.Fatal(out.String())
	}
}
func TestTeamRuntimeCaptureSourceChangeAndExitUnknownDoNotPublish(t *testing.T) {
	for _, scenario := range []string{"source", "exit"} {
		t.Run(scenario, func(t *testing.T) {
			c, b, s := runtimeCaptureFixture(t)
			runner := runtimeCaptureMeasurement(t, s)
			calls := 0
			if scenario == "source" {
				if e := os.WriteFile(filepath.Join(c.Root, filepath.FromSlash(b.Manifest.Path)), []byte("changed"), 0600); e != nil {
					t.Fatal(e)
				}
			} else {
				runner.closeErr = errors.New("exit unknown")
			}
			_, e := executeTeamRuntimeCapture(context.Background(), c, b, s, func(map[string]interface{}) error { t.Fatal("publication started"); return nil }, func(context.Context, string) (teamRuntimeCaptureRunner, error) { calls++; return runner, nil })
			if e == nil || scenario == "source" && calls != 0 {
				t.Fatal(e, calls)
			}
			if _, e = os.Stat(filepath.Join(c.Root, filepath.FromSlash(s.Output.PNGPath))); !os.IsNotExist(e) {
				t.Fatal("published after rejection", e)
			}
		})
	}
}

func TestTeamRuntimeCaptureFactoryFailureStaysUnknownAndClosesRunner(t *testing.T) {
	for _, withRunner := range []bool{false, true} {
		t.Run(fmt.Sprint(withRunner), func(t *testing.T) {
			c, b, s := runtimeCaptureFixture(t)
			runner := runtimeCaptureMeasurement(t, s)
			failure := errors.New("launch partially failed")
			result, e := executeTeamRuntimeCapture(context.Background(), c, b, s, func(map[string]interface{}) error { t.Fatal("publication started"); return nil }, func(context.Context, string) (teamRuntimeCaptureRunner, error) {
				if withRunner {
					return runner, failure
				}
				return nil, failure
			})
			if !errors.Is(e, failure) || result != nil || runner.captures != 0 || withRunner && runner.closes != 1 {
				t.Fatal(result, e, runner)
			}
		})
	}
}
