package service

import (
	"encoding/json"
	"reflect"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/dto"
)

const (
	teamRuntimePageCaptureTool          = "capture_runtime_page"
	teamRuntimePageCaptureInputPrefix   = "runtime_page_capture_binding_"
	teamRuntimePageCaptureBindingLimit  = 262144
	teamRuntimePageCaptureResultLimit   = 131072
	teamRuntimePageCapturePNGLimit      = 67108864
	teamRuntimePageCaptureEvidenceLimit = 131072
)

func teamRuntimePageCaptureError(kind string) error {
	status := 409
	if kind == "request_invalid" || kind == "result_invalid" {
		status = 400
	}
	return teamProtocolError("team_runtime_page_capture_"+kind, status, "runtime page capture does not match its frozen operation and environment")
}

// Registration and static collection never imply native capture capability.
func hasTeamRuntimePageCaptureCapability(raw []byte) bool {
	var caps map[string]json.RawMessage
	if decodeTeamPageJSON(raw, dto.TeamContextByteBudget, &caps) != nil {
		return false
	}
	var tools []string
	if decodeTeamPageJSON(caps["tools"], 4096, &tools) != nil || !teamStringContains(tools, teamRuntimePageCaptureTool) {
		return false
	}
	var c teamRuntimePageCaptureCapability
	if !teamRuntimeCaptureIntegerTokens(caps["runtime_page_capture"]) || decodeTeamPageJSON(caps["runtime_page_capture"], 4096, &c) != nil {
		return false
	}
	return c == (teamRuntimePageCaptureCapability{
		Schema: "team-runtime-page-capture/v1", Mode: "fixed_page", ReadOnly: false,
		MaxBindingBytes: teamRuntimePageCaptureBindingLimit, MaxResultBytes: teamRuntimePageCaptureResultLimit,
		MaxResources: 128, MaxPNGBytes: teamRuntimePageCapturePNGLimit, MaxEvidenceBytes: teamRuntimePageCaptureEvidenceLimit,
	}) && teamVisualBeginTools(raw)[teamRuntimePageCaptureTool]
}

func decodeTeamPageJSON(raw []byte, limit int, out any) error {
	if len(raw) == 0 || len(raw) > limit || !utf8.Valid(raw) {
		return teamRuntimePageCaptureError("binding_invalid")
	}
	return decodeTeamVisualPixelJSON(raw, limit, out)
}

func parseTeamRuntimePageCaptureArgs(raw []byte) (*teamRuntimePageCaptureArgs, error) {
	var args teamRuntimePageCaptureArgs
	if decodeTeamPageJSON(raw, 256, &args) != nil || !teamVisualPixelSHA(args.BindingDigest) {
		return nil, teamRuntimePageCaptureError("request_invalid")
	}
	return &args, nil
}

func validateTeamRuntimePageCaptureEnvironment(e teamRuntimePageCaptureEnvironment, spec teamRuntimeCaptureSpec) bool {
	return validTeamIdentifier(e.ProfileID) && validTeamIdentifier(e.Browser) && teamVisualPixelSHA(e.BrowserSHA256) &&
		validTeamIdentifier(e.Runner) && teamVisualPixelSHA(e.RunnerSHA256) && teamVisualPixelSHA(e.FontSetSHA256) &&
		validTeamIdentifier(e.OS) && validTeamIdentifier(e.RenderBackend) && validTeamIdentifier(e.CDPProtocol) &&
		validTeamIdentifier(e.Locale) && validTeamIdentifier(e.Timezone) && (e.ColorScheme == "light" || e.ColorScheme == "dark" || e.ColorScheme == "no-preference") &&
		e.ProfileID == spec.EnvironmentProfileID && e.WidthCSS == spec.Viewport.WidthCSS && e.HeightCSS == spec.Viewport.HeightCSS && e.DPR == spec.Viewport.DPR
}

func validateTeamRuntimePageCaptureCoverage(c teamRuntimePageCaptureCoverage) bool {
	return c.Capture == "complete" && c.Layout == "observed" && c.Contrast == "inconclusive" && c.Function == "not_run"
}

func parseTeamRuntimePageCaptureResult(raw []byte, expectedDigest string, expectedScope teamVisualPixelScope, expectedExecution teamRuntimePageCaptureExecution, spec teamRuntimeCaptureSpec) (*teamRuntimePageCaptureFacts, error) {
	invalid := teamRuntimePageCaptureError("result_invalid")
	var result teamRuntimePageCaptureResult
	if !teamRuntimeCaptureIntegerTokens(raw) || decodeTeamPageJSON(raw, teamRuntimePageCaptureResultLimit, &result) != nil {
		return nil, invalid
	}
	f := result.Facts
	if f.Schema != "team-runtime-page-capture/v1" || f.BindingDigest != expectedDigest || !teamVisualPixelSHA(f.BindingDigest) ||
		!reflect.DeepEqual(f.Scope, expectedScope) || !reflect.DeepEqual(f.Execution, expectedExecution) || !teamVisualPixelSHA(f.Execution.VisualBindingDigest) ||
		!teamVisualPixelID(f.Execution.OperationID) || !teamVisualPixelID(f.Execution.GrantID) || !teamVisualPixelID(f.Execution.StartID) ||
		f.Environment != nil && !validateTeamRuntimePageCaptureEnvironment(*f.Environment, spec) {
		return nil, invalid
	}
	if result.Success {
		if f.Status != "captured" || f.ReasonCode != "ok" || f.Environment == nil || !validateTeamRuntimePageCaptureCoverage(f.Coverage) || f.Screenshot == nil || f.Evidence == nil || len(result.Artifacts) != 2 {
			return nil, invalid
		}
		s, e := f.Screenshot, f.Evidence
		if s.Path != spec.Output.PNGPath || e.Path != spec.Output.EvidencePath || s.Path == e.Path || !teamVisualPixelSHA(s.RawSHA256) || !teamVisualPixelSHA(s.RGBASHA256) || s.SizeBytes < 1 || s.SizeBytes > teamRuntimePageCapturePNGLimit || s.Width != spec.Viewport.WidthCSS*spec.Viewport.DPR || s.Height != spec.Viewport.HeightCSS*spec.Viewport.DPR || s.Width*s.Height > teamRuntimeCandidateTotalLimit || !teamVisualPixelSHA(e.RawSHA256) || e.SizeBytes < 1 || e.SizeBytes > teamRuntimePageCaptureEvidenceLimit {
			return nil, invalid
		}
		if result.Artifacts[0] != (teamRuntimePageCaptureArtifact{Path: s.Path, Digest: s.RawSHA256, State: "completed"}) || result.Artifacts[1] != (teamRuntimePageCaptureArtifact{Path: e.Path, Digest: e.RawSHA256, State: "completed"}) {
			return nil, invalid
		}
		return &f, nil
	}
	if f.Status != "blocked" || f.ReasonCode == "ok" || f.Screenshot != nil || f.Evidence != nil || len(result.Artifacts) != 0 || !teamRuntimePageCaptureFailureReason(f.ReasonCode) || f.Coverage != (teamRuntimePageCaptureCoverage{Capture: "not_run", Layout: "not_run", Contrast: "inconclusive", Function: "not_run"}) {
		return nil, invalid
	}
	return &f, nil
}

func teamRuntimePageCaptureFailureReason(reason string) bool {
	switch reason {
	case "browser_unavailable", "resource_missing", "resource_changed", "resource_request_unregistered", "page_load_failed", "font_unavailable", "budget_exceeded", "screenshot_failed", "evidence_failed", "observation_failed", "viewport_mismatch", "environment_mismatch":
		return true
	default:
		return false
	}
}
