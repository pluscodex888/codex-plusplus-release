package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func runtimePageCaptureFixture(t *testing.T) (teamRuntimeCaptureSpec, teamVisualPixelScope, teamRuntimePageCaptureExecution, []byte, string) {
	t.Helper()
	spec, err := parseTeamRuntimeCaptureSpec(runtimeCaptureSpecExample(t))
	require.NoError(t, err)
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	scope := teamVisualPixelScope{OwnerKey: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", TeamID: "11", ProjectID: "11111111111111111111111111111111", RunID: "22222222222222222222222222222222", TaskID: "33333333333333333333333333333333", PlanVersion: 1, WorkerEpoch: 1, BindingID: digest, SessionID: "session-1", ClientInstanceID: "client-1", WorkspaceID: "workspace-1", WorkspaceEpoch: "epoch-1", InputSnapshotID: "44444444444444444444444444444444", RoleKey: "regression_testing"}
	execution := teamRuntimePageCaptureExecution{OperationID: "55555555555555555555555555555555", GrantID: "66666666666666666666666666666666", VisualBindingDigest: digest, StartID: "77777777777777777777777777777777"}
	return *spec, scope, execution, []byte(digest), digest
}

func runtimePageCaptureEnvironment(spec teamRuntimeCaptureSpec) teamRuntimePageCaptureEnvironment {
	return teamRuntimePageCaptureEnvironment{ProfileID: spec.EnvironmentProfileID, Browser: "chrome-154", BrowserSHA256: "1111111111111111111111111111111111111111111111111111111111111111", Runner: "runner-v1", RunnerSHA256: "2222222222222222222222222222222222222222222222222222222222222222", FontSetSHA256: "3333333333333333333333333333333333333333333333333333333333333333", OS: "windows-11", RenderBackend: "skia", CDPProtocol: "1.3", Locale: "zh-CN", Timezone: "Asia-Shanghai", ColorScheme: "dark", WidthCSS: spec.Viewport.WidthCSS, HeightCSS: spec.Viewport.HeightCSS, DPR: spec.Viewport.DPR}
}

func runtimePageCaptureResultJSON(t *testing.T, spec teamRuntimeCaptureSpec, scope teamVisualPixelScope, execution teamRuntimePageCaptureExecution, digest string, success bool) []byte {
	t.Helper()
	environment := runtimePageCaptureEnvironment(spec)
	result := teamRuntimePageCaptureResult{Success: success, Facts: teamRuntimePageCaptureFacts{Schema: "team-runtime-page-capture/v1", BindingDigest: digest, Scope: scope, Execution: execution, Status: "blocked", ReasonCode: "browser_unavailable", Coverage: teamRuntimePageCaptureCoverage{Capture: "not_run", Layout: "not_run", Contrast: "inconclusive", Function: "not_run"}}, Artifacts: []teamRuntimePageCaptureArtifact{}}
	if success {
		result.Facts.Environment = &environment
		result.Facts.Coverage.Capture, result.Facts.Coverage.Layout = "complete", "observed"
		result.Facts.Status, result.Facts.ReasonCode = "captured", "ok"
		result.Facts.Screenshot = &teamRuntimePageCaptureScreenshot{Path: spec.Output.PNGPath, RawSHA256: "4444444444444444444444444444444444444444444444444444444444444444", SizeBytes: 1024, Width: spec.Viewport.WidthCSS * spec.Viewport.DPR, Height: spec.Viewport.HeightCSS * spec.Viewport.DPR, RGBASHA256: "5555555555555555555555555555555555555555555555555555555555555555"}
		result.Facts.Evidence = &teamRuntimePageCaptureEvidence{Path: spec.Output.EvidencePath, RawSHA256: "6666666666666666666666666666666666666666666666666666666666666666", SizeBytes: 512}
		result.Artifacts = []teamRuntimePageCaptureArtifact{{Path: spec.Output.PNGPath, Digest: result.Facts.Screenshot.RawSHA256, State: "completed"}, {Path: spec.Output.EvidencePath, Digest: result.Facts.Evidence.RawSHA256, State: "completed"}}
	}
	return mustImageEvidenceJSON(t, result)
}

func TestTeamRuntimePageCaptureCapabilityRequiresExplicitBegin(t *testing.T) {
	raw := runtimePageCaptureCapabilities(t)
	require.True(t, hasTeamRuntimePageCaptureCapability(raw))
	var capabilities map[string]any
	require.NoError(t, json.Unmarshal(raw, &capabilities))
	delete(capabilities, "visual_operation_begin")
	require.False(t, hasTeamRuntimePageCaptureCapability(mustImageEvidenceJSON(t, capabilities)))
	require.NoError(t, json.Unmarshal(raw, &capabilities))
	capabilities["runtime_page_capture"].(map[string]any)["read_only"] = true
	require.False(t, hasTeamRuntimePageCaptureCapability(mustImageEvidenceJSON(t, capabilities)))
}

func TestTeamRuntimePageCaptureNativeWireAliasRequiresGrant(t *testing.T) {
	raw := []byte(`[{"type":"function","name":"team_capture_runtime_page"}]`)
	require.NoError(t, validateTeamRoleTools(raw, []string{teamRuntimePageCaptureTool}, ""))
	require.Error(t, validateTeamRoleTools(raw, []string{"read_file"}, ""))
}

func TestTeamRuntimePageCaptureResultRequiresBeginIdentityAndTwoOutputs(t *testing.T) {
	spec, scope, execution, _, digest := runtimePageCaptureFixture(t)
	valid := runtimePageCaptureResultJSON(t, spec, scope, execution, digest, true)
	facts, err := parseTeamRuntimePageCaptureResult(valid, digest, scope, execution, spec)
	require.NoError(t, err)
	require.Equal(t, "captured", facts.Status)

	var result teamRuntimePageCaptureResult
	require.NoError(t, json.Unmarshal(valid, &result))
	result.Facts.Execution.OperationID = "88888888888888888888888888888888"
	_, err = parseTeamRuntimePageCaptureResult(mustImageEvidenceJSON(t, result), digest, scope, execution, spec)
	require.Error(t, err)
	result = teamRuntimePageCaptureResult{}
	require.NoError(t, json.Unmarshal(valid, &result))
	result.Artifacts[1], result.Artifacts[0] = result.Artifacts[0], result.Artifacts[1]
	_, err = parseTeamRuntimePageCaptureResult(mustImageEvidenceJSON(t, result), digest, scope, execution, spec)
	require.Error(t, err)
}

func TestTeamRuntimePageCaptureBlockedHasNoPartialOutputs(t *testing.T) {
	spec, scope, execution, _, digest := runtimePageCaptureFixture(t)
	blocked := runtimePageCaptureResultJSON(t, spec, scope, execution, digest, false)
	facts, err := parseTeamRuntimePageCaptureResult(blocked, digest, scope, execution, spec)
	require.NoError(t, err)
	require.Equal(t, "blocked", facts.Status)
	require.Nil(t, facts.Environment, "unavailable browser has no invented environment hashes")
	require.Equal(t, "not_run", facts.Coverage.Capture)

	var result teamRuntimePageCaptureResult
	require.NoError(t, json.Unmarshal(blocked, &result))
	result.Artifacts = []teamRuntimePageCaptureArtifact{{Path: spec.Output.PNGPath, Digest: digest, State: "completed"}}
	_, err = parseTeamRuntimePageCaptureResult(mustImageEvidenceJSON(t, result), digest, scope, execution, spec)
	require.Error(t, err)
}

func TestTeamRuntimePageCaptureArgsRejectNonDigestAndExtraFields(t *testing.T) {
	valid := []byte(`{"binding_digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
	args, err := parseTeamRuntimePageCaptureArgs(valid)
	require.NoError(t, err)
	require.Equal(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", args.BindingDigest)
	_, err = parseTeamRuntimePageCaptureArgs([]byte(`{"binding_digest":"bad"}`))
	require.Error(t, err)
	_, err = parseTeamRuntimePageCaptureArgs([]byte(`{"binding_digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","extra":1}`))
	require.Error(t, err)
}
