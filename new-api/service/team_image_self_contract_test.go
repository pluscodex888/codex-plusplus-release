package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const teamImageSelfTestCapability = `{"tools":["exec","apply_patch","crop_image","verify_image_assets"],"cancel":true,"image_self_verification":{"schema":"team-image-self-verification/v1","admission":"team-image-self-admission/v1","read_only":true,"max_spec_bytes":65536,"max_result_bytes":262144}}`

func teamImageSelfTestPolicy(t *testing.T) teamImageSelfPolicy {
	t.Helper()
	body := verificationGolden(t, "spec")
	spec, err := parseTeamImageVerificationSpec(body)
	require.NoError(t, err)
	p := teamImageSelfPolicy{Schema: "team-image-self-policy/v1", Authority: "delegated_plan", Mode: "self", RunID: strings.Repeat("1", 32), TaskID: strings.Repeat("2", 32), PlanVersion: 1, WorkspaceEpoch: "epoch1", InputSnapshotID: strings.Repeat("3", 32), SpecOrigin: teamImageVerificationOrigin{InputKey: "asset_specification", InputRef: "file:docs/checks.json", ContextReceiptID: strings.Repeat("3", 32)}, Spec: teamImageVerificationSpecFile{Path: "docs/checks.json", SHA256: TeamBytesDigest(body), Body: string(body)}}
	for _, c := range spec.Coverage {
		p.CoverageIDs = append(p.CoverageIDs, c.AcceptanceID)
		p.MachineRules = append(p.MachineRules, dto.TeamImageAcceptanceRule{AcceptanceID: c.AcceptanceID, Kind: c.Kind, SpecRef: p.SpecOrigin.InputRef, SpecSHA256: p.Spec.SHA256, CheckIDs: c.CheckIDs})
	}
	return p
}

func TestTeamImageSelfContractStrictArgsAndCapability(t *testing.T) {
	p := teamImageSelfTestPolicy(t)
	raw := mustImageEvidenceJSON(t, teamImageSelfArgs{Mode: "self", SpecPath: p.Spec.Path, SpecSHA256: p.Spec.SHA256, PolicyDigest: TeamBytesDigest(mustImageEvidenceJSON(t, p))})
	_, err := parseTeamImageSelfArgs(raw)
	require.NoError(t, err)
	assert.True(t, isTeamImageSelfRequest(raw))
	for name, mutation := range map[string]string{
		"review_submission": `,"submission_id":"old"`, "expected": `,"expected":{}`, "duplicate": `,"mode":"self"`, "null_extra": `,"files":null`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseTeamImageSelfArgs([]byte(strings.TrimSuffix(string(raw), "}") + mutation + "}"))
			assert.Error(t, err)
		})
	}
	assert.False(t, isTeamImageSelfRequest([]byte(`{"spec_path":"docs/a.json","submission_id":"old"}`)))
	assert.True(t, hasTeamImageSelfCapability([]byte(teamImageSelfTestCapability)))
	assert.True(t, hasTeamImageSelfCapability([]byte(strings.Replace(teamImageSelfTestCapability, "65536", "65536e0", 1))))
	for _, bad := range []string{
		strings.Replace(teamImageSelfTestCapability, "65536", "65536.000000000001", 1),
		strings.Replace(teamImageSelfTestCapability, "65536", "65536e65", 1),
		strings.Replace(teamImageSelfTestCapability, `"read_only":true`, `"read_only":false`, 1),
		strings.Replace(teamImageSelfTestCapability, `"admission":"team-image-self-admission/v1",`, "", 1),
		strings.Replace(teamImageSelfTestCapability, `"read_only":true`, `"read_only":true,"extra":null`, 1),
		strings.Replace(teamImageSelfTestCapability, `"read_only":true`, `"read_only":true,"read_only":true`, 1),
		`{"image_verification":{"schema":"team-image-verification/v1","read_only":true}}`,
	} {
		assert.False(t, hasTeamImageSelfCapability([]byte(bad)), bad)
	}
}

func TestTeamImageSelfContractPolicyAndBinding(t *testing.T) {
	p := teamImageSelfTestPolicy(t)
	raw := mustImageEvidenceJSON(t, p)
	_, spec, err := parseTeamImageSelfPolicy(raw)
	require.NoError(t, err)
	partial := teamImageSelfTestPolicy(t)
	spec.Coverage = append(spec.Coverage, spec.Coverage[0])
	spec.Coverage[1].AcceptanceID = "unclaimed-machine-coverage"
	partial.Spec.Body = string(mustImageEvidenceJSON(t, spec))
	partial.Spec.SHA256 = TeamBytesDigest([]byte(partial.Spec.Body))
	partial.MachineRules[0].SpecSHA256 = partial.Spec.SHA256
	_, _, err = parseTeamImageSelfPolicy(mustImageEvidenceJSON(t, partial))
	assert.Error(t, err, "policy must claim every coverage item in the frozen specification")
	_, spec, err = parseTeamImageSelfPolicy(raw)
	require.NoError(t, err)
	for name, change := range map[string]func(*teamImageSelfPolicy){
		"missing_authority":   func(p *teamImageSelfPolicy) { p.Authority = "" },
		"untyped_coverage":    func(p *teamImageSelfPolicy) { p.MachineRules = nil },
		"mismatched_coverage": func(p *teamImageSelfPolicy) { p.MachineRules[0].AcceptanceID = "other" },
		"stale_file":          func(p *teamImageSelfPolicy) { p.Spec.Body += " " },
		"unsafe_path":         func(p *teamImageSelfPolicy) { p.Spec.Path = "docs/CON.json" },
	} {
		t.Run(name, func(t *testing.T) {
			p := teamImageSelfTestPolicy(t)
			change(&p)
			_, _, err := parseTeamImageSelfPolicy(mustImageEvidenceJSON(t, p))
			assert.Error(t, err)
		})
	}
	b := teamImageSelfBinding{Schema: "team-image-self-binding/v1", Mode: "self", OperationID: strings.Repeat("4", 32), OperationKey: strings.Repeat("a", 64), ProjectID: strings.Repeat("5", 32), RunID: p.RunID, TaskID: p.TaskID, GrantID: strings.Repeat("6", 32), ClientInstanceID: "client1", WorkspaceID: "workspace1", WorkspaceEpoch: p.WorkspaceEpoch, PlanVersion: 1, WorkerEpoch: 1, InputSnapshotID: p.InputSnapshotID, BundleDigest: strings.Repeat("b", 64), PolicyDigest: TeamBytesDigest(raw), SpecSHA256: p.Spec.SHA256}
	for _, asset := range spec.AssetList {
		b.Artifacts = append(b.Artifacts, teamImageSelfArtifact{AssetID: asset.AssetID, Path: asset.Path, SHA256: strings.Repeat("c", 64), EvidenceRef: "operation:" + strings.Repeat("7", 32), Producer: teamImageSelfProducer{Kind: "crop_operation", TaskID: b.TaskID, OperationID: strings.Repeat("7", 32), GrantID: b.GrantID, ResultDigest: strings.Repeat("d", 64)}})
	}
	_, err = parseTeamImageSelfBinding(mustImageEvidenceJSON(t, b))
	require.NoError(t, err)
	require.NoError(t, validateTeamImageSelfBindingPolicy(&b, &p, spec))
	var wire map[string]any
	require.NoError(t, common.Unmarshal(mustImageEvidenceJSON(t, b), &wire))
	producer := wire["artifacts"].([]any)[0].(map[string]any)["producer"].(map[string]any)
	producer["artifact_id"] = nil
	_, err = parseTeamImageSelfBinding(mustImageEvidenceJSON(t, wire))
	assert.Error(t, err, "null still violates the crop/image producer union")
	b.Artifacts[0].Path = "assets/other.png"
	assert.Error(t, validateTeamImageSelfBindingPolicy(&b, &p, spec))
}
