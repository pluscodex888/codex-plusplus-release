//go:build windows

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// This optional cross-consumer case uses synthetic DOM/fonts/pixels. It calls
// the product formatter and publication path, but never starts a browser.
func TestTeamRuntimeTextWireExport(t *testing.T) {
	output := os.Getenv("TEAM_RUNTIME_TEXT_WIRE_EXPORT")
	if output == "" {
		t.Skip("explicit canonical cross-consumer evidence destination required")
	}
	c, b, s := runtimeCaptureFixture(t)
	v, _ := runtimeTextFixture(t)
	dom, err := runtimeTextCanonical(runtimeMeasurementJSON(t, v))
	if err != nil {
		t.Fatal(err)
	}
	text, err := observeTeamRuntimeText(context.Background(), dom, s, runtimeTextRead)
	if err != nil {
		t.Fatal(err)
	}
	if err = text.bindFontLoads([]teamRuntimeFontLoad{{Sequence: 1, Family: "Declared", PlatformFamily: "Observed Family", ResourceID: "font", ResourceSHA256: teamNativeDigest([]byte("synthetic-font-resource")), ResourceIndex: 0, Served: 1, Loaded: 1, State: "browser_load_and_resource_observed"}}); err != nil {
		t.Fatal(err)
	}
	runner := runtimeCaptureMeasurement(t, s)
	m := runner.output.Observation
	m.DOM, m.DOMSHA256, m.Samples, m.Text = dom, teamNativeDigest(dom), 2, text
	m.Fence.FontDigest = text.FontObservationSHA256
	runner.output, err = runtimeCapturePageOutput(c, s, runner.output.Environment, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := executeTeamRuntimeCapture(context.Background(), c, b, s, func(map[string]interface{}) error { return nil }, func(context.Context, string) (teamRuntimeCaptureRunner, error) { return runner, nil })
	if err != nil || result["success"] != true || runner.captures != 1 || runner.closes != 1 {
		t.Fatal(err, result)
	}
	published, err := os.ReadFile(filepath.Join(c.Root, filepath.FromSlash(s.Output.EvidencePath)))
	if err != nil || string(published) != string(runner.output.Evidence) {
		t.Fatal("published body differs", err)
	}
	wire, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := candidateCanonicalRaw(wire)
	if err != nil {
		t.Fatal(err)
	}
	caseRaw, err := json.MarshalIndent(map[string]interface{}{
		"scope": "synthetic-cross-consumer-no-browser", "binding_body": c.Body, "candidate_body": c.CandidateBody,
		"binding_digest": c.Digest, "execution": c.Execution, "result": json.RawMessage(wire),
		"result_canonical": string(canonical), "result_digest": teamNativeDigest(canonical),
		"evidence_body": string(published), "evidence_sha256": teamNativeDigest(published),
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.Write(append(caseRaw, '\n'))
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatal(writeErr, closeErr)
	}
	for _, outcome := range []string{"font", "visual"} {
		t.Run(outcome, func(t *testing.T) {
			text.FontProvenance, text.VisualAcceptance = "inconclusive", "not_evaluated"
			if outcome == "font" {
				text.FontProvenance = "complete"
			} else {
				text.VisualAcceptance = "passed"
			}
			if err := text.bindFontLoads(text.FontLoads); err != nil {
				t.Fatal(err)
			}
			m.Fence.FontDigest = text.FontObservationSHA256
			if _, err := runtimeCapturePageOutput(c, s, runner.output.Environment, m, nil); err == nil {
				t.Fatal("rehashing promoted unsupported font/visual acceptance")
			}
		})
	}
}
