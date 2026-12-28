package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTeamRuntimePageCaptureFactoryBindsCandidateAndBeginOnce(t *testing.T) {
	fixture := newRuntimeCandidateServiceFixture(t, "write_file")
	binding, err := buildTeamRuntimePageCaptureBinding(*fixture.binding)
	require.NoError(t, err)
	raw, err := teamRuntimePageCaptureBindingCanonical(*binding)
	require.NoError(t, err)
	parsed, err := parseTeamRuntimePageCaptureBinding(raw)
	require.NoError(t, err)
	require.Equal(t, binding.Scope, parsed.Scope)
	require.Equal(t, binding.Spec, parsed.Spec)
	require.Equal(t, binding.Manifest, parsed.Manifest)

	digest := TeamBytesDigest(raw)
	args := mustImageEvidenceJSON(t, teamRuntimePageCaptureArgs{BindingDigest: digest})
	execution := teamRuntimePageCaptureExecution{OperationID: "55555555555555555555555555555555", GrantID: "66666666666666666666666666666666", VisualBindingDigest: digest, StartID: "77777777777777777777777777777777"}
	dispatch, err := newTeamRuntimePageCaptureDispatch(raw, args, execution)
	require.NoError(t, err)
	require.Equal(t, digest, dispatch.BindingDigest)

	spec, err := parseTeamRuntimeCaptureSpec([]byte(binding.Spec.Body))
	require.NoError(t, err)
	result := runtimePageCaptureResultJSON(t, *spec, binding.Scope, execution, digest, true)
	facts, err := dispatch.record(result)
	require.NoError(t, err)
	require.Equal(t, "captured", facts.Status)
	require.Equal(t, execution, facts.Execution)

	var tampered teamRuntimePageCaptureResult
	require.NoError(t, json.Unmarshal(result, &tampered))
	tampered.Facts.Execution.StartID = "88888888888888888888888888888888"
	_, err = dispatch.record(mustImageEvidenceJSON(t, tampered))
	require.Error(t, err, "result cannot replace the Begin identity")
}

func TestTeamRuntimePageCaptureFactoryRejectsChangedCandidateAndPartialPublish(t *testing.T) {
	fixture := newRuntimeCandidateServiceFixture(t, "write_file")
	binding, err := buildTeamRuntimePageCaptureBinding(*fixture.binding)
	require.NoError(t, err)
	raw, err := teamRuntimePageCaptureBindingCanonical(*binding)
	require.NoError(t, err)

	var changed teamRuntimePageCaptureBinding
	require.NoError(t, json.Unmarshal(raw, &changed))
	changed.Manifest.Body += "\n"
	changedRaw, err := teamRuntimePageCaptureBindingCanonical(changed)
	require.NoError(t, err)
	_, err = parseTeamRuntimePageCaptureBinding(changedRaw)
	require.Error(t, err, "a manifest changed after candidate acceptance must not become a new capture binding")

	digest := TeamBytesDigest(raw)
	execution := teamRuntimePageCaptureExecution{OperationID: "55555555555555555555555555555555", GrantID: "66666666666666666666666666666666", VisualBindingDigest: digest, StartID: "77777777777777777777777777777777"}
	dispatch, err := newTeamRuntimePageCaptureDispatch(raw, mustImageEvidenceJSON(t, teamRuntimePageCaptureArgs{BindingDigest: digest}), execution)
	require.NoError(t, err)
	spec, err := parseTeamRuntimeCaptureSpec([]byte(binding.Spec.Body))
	require.NoError(t, err)
	partial := runtimePageCaptureResultJSON(t, *spec, binding.Scope, execution, digest, false)
	var result teamRuntimePageCaptureResult
	require.NoError(t, json.Unmarshal(partial, &result))
	result.Artifacts = []teamRuntimePageCaptureArtifact{{Path: spec.Output.PNGPath, Digest: digest, State: "completed"}}
	_, err = dispatch.record(mustImageEvidenceJSON(t, result))
	require.Error(t, err, "the first output cannot be committed as a successful capture without the evidence file")
}
