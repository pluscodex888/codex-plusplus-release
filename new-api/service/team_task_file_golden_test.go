package service

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func taskFileGolden(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../docs/team-task-file-contract-20261002/" + name)
	require.NoError(t, err)
	return raw
}

func TestTeamTaskFileGoldenRawAndJCSContract(t *testing.T) {
	var manifest struct {
		Schema  string            `json:"schema"`
		Raw     map[string]string `json:"raw_sha256"`
		Request string            `json:"request_jcs_sha256"`
		Result  string            `json:"result_jcs_sha256"`
	}
	require.NoError(t, common.DecodeJsonStrict(taskFileGolden(t, "digests.json"), &manifest))
	for name, want := range manifest.Raw {
		assert.Equal(t, want, TeamBytesDigest(taskFileGolden(t, name)), name)
	}
	for name, want := range map[string]string{"request.json": manifest.Request, "result.json": manifest.Result} {
		actual, err := TeamJSONDigest(taskFileGolden(t, name))
		require.NoError(t, err)
		assert.Equal(t, want, actual)
	}
	policy, spec, err := parseTeamTaskFilePolicy(taskFileGolden(t, "policy.json"))
	require.NoError(t, err)
	var binding teamTaskFileBinding
	bindingRaw := taskFileGolden(t, "binding.json")
	require.NoError(t, decodeTeamTaskFileJSON(bindingRaw, &binding))
	args, err := parseTeamTaskFileArgs(taskFileGolden(t, "request.json"))
	require.NoError(t, err)
	assert.Equal(t, TeamBytesDigest(taskFileGolden(t, "policy.json")), args.PolicyDigest)
	facts, err := validateTeamTaskFileFacts(binding, *policy, *spec, TeamBytesDigest(bindingRaw), taskFileGolden(t, "result.json"))
	require.NoError(t, err)
	assert.Equal(t, "pass", facts.Status)
	var admission TeamTaskFileAdmission
	require.NoError(t, common.DecodeJsonStrict(taskFileGolden(t, "admission.json"), &admission))
	assert.Equal(t, string(bindingRaw), admission.BindingJSON)
	assert.Equal(t, TeamBytesDigest(bindingRaw), admission.BindingSHA256)
	var receipt TeamTaskFileReceipt
	require.NoError(t, common.DecodeJsonStrict(taskFileGolden(t, "receipt.json"), &receipt))
	assert.Equal(t, manifest.Result, receipt.ResultDigest)
	frozen := model.TeamDocument(bindingRaw)
	actual := TeamTaskFileAdmissionFor(model.TeamToolOperation{ToolName: teamTaskFileTool, VerificationBindingJSON: &frozen, VerificationBindingDigest: TeamBytesDigest(bindingRaw)})
	assert.Equal(t, admission, *actual)
	// Legal surrogate pairs decode to the same text without changing raw SHA.
	pair := strings.Replace(string(taskFileGolden(t, "spec.json")), "😀", `\ud83d\ude00`, 1)
	parsed, err := parseTeamTaskFileSpec([]byte(pair))
	require.NoError(t, err)
	assert.Equal(t, *spec.Checks[1].ExpectedText, *parsed.Checks[1].ExpectedText)
	for _, number := range []string{"1.0", "1e0"} {
		raw := strings.Replace(string(bindingRaw), `"plan_version":1`, `"plan_version":`+number, 1)
		var b teamTaskFileBinding
		require.NoError(t, decodeTeamTaskFileJSON([]byte(raw), &b))
		assert.EqualValues(t, 1, b.PlanVersion)
	}
}

func TestTeamTaskFileUnknownClaimAndCycleCannotAuthorizeRerun(t *testing.T) {
	f := newTaskFileFixture(t, true)
	ctx := context.Background()
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", []byte(`{"success":false,"error_code":"execution_unknown"}`), "unknown"))
	claim, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamTaskFileTool, f.request)
	require.NoError(t, err)
	assert.Equal(t, "unknown", claim.State)
	_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("hide-unknown")), teamTaskFileTool, f.request)
	requireTeamContextError(t, err, "team_task_file_reconcile_required")
	// A corrupted graph re-entering the same immutable operation cannot recurse.
	tx := f.s.DB.WithContext(context.WithValue(ctx, teamTaskFileReadPath{}, map[string]bool{f.op.ID: true}))
	_, _, _, _, err = readTeamTaskFileOperation(tx, *f.op)
	require.Error(t, err)
	_, err = teamRoleFacts(f.s.DB, f.review, *f.bundle)
	requireTeamContextError(t, err, "team_operations_pending")
}

func TestTeamTaskFileSharedParityVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/team_task_file_parity_v1.json")
	require.NoError(t, err)
	var fixture struct {
		Schema  string `json:"schema"`
		Vectors []struct {
			Name    string                    `json:"name"`
			SpecRaw string                    `json:"spec_raw"`
			Sources []teamTaskFileSource      `json:"source_files"`
			Files   []teamTaskFileObservation `json:"files"`
			Checks  []teamTaskFileCheckResult `json:"expected_checks"`
			Status  string                    `json:"expected_status"`
		} `json:"vectors"`
		Invalid []struct {
			Name string `json:"name"`
			Raw  string `json:"raw_base64"`
		} `json:"invalid_specs"`
	}
	require.NoError(t, common.Unmarshal(raw, &fixture))
	require.Equal(t, "task-file-parity-fixtures/v1", fixture.Schema)
	for _, vector := range fixture.Vectors {
		t.Run(vector.Name, func(t *testing.T) {
			spec, err := parseTeamTaskFileSpec([]byte(vector.SpecRaw))
			require.NoError(t, err)
			checks, status, err := evaluateTeamTaskFileVerification(*spec, vector.Sources, vector.Files)
			require.NoError(t, err)
			assert.Equal(t, vector.Checks, checks)
			assert.Equal(t, vector.Status, status)
		})
	}
	for _, vector := range fixture.Invalid {
		t.Run("invalid_"+vector.Name, func(t *testing.T) {
			raw, err := base64.StdEncoding.DecodeString(vector.Raw)
			require.NoError(t, err)
			_, err = parseTeamTaskFileSpec(raw)
			require.Error(t, err)
		})
	}
}
