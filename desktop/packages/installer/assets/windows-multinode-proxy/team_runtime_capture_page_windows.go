//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
)

// A future installed environment factory constructs this only after its
// pinned browser/font/runner identities and actual child isolation pass. The
// adapter consumes the existing page runner; it has no fixture/image fallback.
type teamRuntimeCapturePageRunner struct {
	process     *teamRuntimePipeProcess
	cdp         *teamRuntimeCDP
	environment teamRuntimeCaptureEnvironment
	fonts       func(context.Context, string) (string, error)
	page        *teamRuntimePage
}

func (r *teamRuntimeCapturePageRunner) Capture(ctx context.Context, resources *teamRuntimeResources, c teamRuntimeCaptureCommand, s runtimeCaptureSpec) (*teamRuntimeCaptureOutput, error) {
	if r == nil || r.process == nil || r.process.networkFence == nil || r.cdp == nil || r.fonts == nil || r.page != nil || !validTeamRuntimeCaptureEnvironment(r.environment, s) {
		return nil, errTeamRuntimeCapture
	}
	page, e := openTeamRuntimePage(ctx, r.cdp, resources, teamRuntimePageEnvironment{Locale: r.environment.Locale, Timezone: r.environment.Timezone, ColorScheme: r.environment.ColorScheme})
	if e != nil {
		return nil, e
	}
	r.page = page
	measured, e := page.Measure(ctx, r.fonts)
	if e != nil {
		return nil, e
	}
	loaded, e := page.fetch.Snapshot()
	if e != nil {
		return nil, e
	}
	return runtimeCapturePageOutput(c, s, r.environment, measured, loaded)
}

func runtimeCapturePageOutput(c teamRuntimeCaptureCommand, s runtimeCaptureSpec, environment teamRuntimeCaptureEnvironment, measured *teamRuntimeStableObservation, loaded []teamRuntimeLoadedResource) (*teamRuntimeCaptureOutput, error) {
	// Exact DOM/loaded resources are evidence, not semantic acceptance. A large
	// DOM is rejected at this contract's bound, never truncated to look complete.
	value := map[string]interface{}{"schema": "team-runtime-page-capture-evidence/v1", "binding_digest": c.Digest, "execution": c.Execution,
		"environment": environment, "observations": s.Observations, "dom": json.RawMessage(measured.DOM), "dom_sha256": measured.DOMSHA256,
		"resources": loaded, "stable_samples": measured.Samples, "font_observation_sha256": measured.Fence.FontDigest, "rgba_sha256": measured.RGBASHA256,
		"coverage": map[string]string{"capture": "complete", "layout": "observed", "contrast": "inconclusive", "function": "not_run"}}
	if measured.Text != nil {
		if e := measured.Text.VerifyStable(measured); e != nil {
			return nil, e
		}
		value["observation_requirements"] = s.Observations
		value["observations"] = measured.Text.Observations
		value["text_observation"] = measured.Text
		value["font_provenance"] = measured.Text.FontProvenance
		value["visual_acceptance"] = measured.Text.VisualAcceptance
	}
	evidence, e := json.Marshal(value)
	if e != nil || len(evidence) > 131072 {
		return nil, errors.New("team_runtime_page_capture_evidence_budget")
	}
	return &teamRuntimeCaptureOutput{Observation: measured, Environment: environment, Evidence: evidence}, nil
}
func (r *teamRuntimeCapturePageRunner) Close() error {
	if r == nil || r.process == nil {
		return errTeamRuntimeCapture
	}
	if r.page != nil {
		r.page.Close()
	}
	r.cdp.Close()
	if e := r.process.Close(); e != nil {
		return e
	}
	exit, e := r.process.Wait()
	if e != nil {
		return e
	}
	if exit.ActiveProcesses != 0 {
		return errors.New("team_runtime_page_capture_exit_unknown")
	}
	return nil
}
