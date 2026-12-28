package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func commandTestContractJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := common.Marshal(value)
	require.NoError(t, err)
	return raw
}

func commandTestContractFixture(t *testing.T) (dto.TeamCommandTestBinding, dto.TeamCommandTestFacts) {
	t.Helper()
	body := `{"schema":"team-command-test-spec/v1","runner_profile":"node-json-function/v1","entry_file_id":"source","export":"run","cases":[{"case_id":"normal","input":{"n":1},"expected":{"n":1,"ok":null}},{"case_id":"unicode","input":"中文","expected":"中文"}],"coverage":[{"acceptance_id":"function","case_ids":["normal","unicode"]}]}`
	id := func(s string) string { return strings.Repeat(s, 32) }
	sha := strings.Repeat("f", 64)
	b := dto.TeamCommandTestBinding{Schema: "team-command-test-binding/v1", RunnerProfile: dto.TeamCommandTestProfile,
		OperationID: id("3"), OperationKey: sha, GrantID: id("4"), OwnerKey: sha, ProjectID: id("5"), RunID: id("6"), TaskID: id("1"),
		ReviewerRoleKey: "regression_testing", ClientInstanceID: "client", WorkspaceID: "workspace", WorkspaceEpoch: "epoch", PlanVersion: 1, WorkerEpoch: 1,
		InputSnapshotID: id("7"), BundleDigest: sha, PolicyDigest: sha, AdmittedAtMS: 100000, ExpiresAtMS: 130000, GrantExpiresAtMS: 220000, TaskDeadlineMS: 200000,
		Source: dto.TeamCommandTestSource{TaskID: id("2"), RoleKey: "main_program", SubmissionID: id("8"), ReceiptID: id("9"), ResultDigest: sha, BundleDigest: sha,
			FileID: "source", Path: "src/delivery.cjs", ArtifactRef: "artifact:" + id("a") + ":src/delivery.cjs", OperationID: id("a"), SHA256: sha},
		Spec:    dto.TeamCommandTestSpecInput{ContextReceiptID: id("b"), InputKey: "command_test_spec", InputRef: "file:tests/acceptance.json", Path: "tests/acceptance.json", SHA256: TeamBytesDigest([]byte(body)), Body: body},
		Runtime: dto.TeamCommandTestRuntime{Platform: "windows", CandidateID: "synthetic-contract-fixture", NodeVersion: "v22.0.0", NodeSHA256: sha, RunnerSHA256: sha, WorkerSHA256: sha, IsolationEvidenceDigest: sha},
		Budget:  TeamCommandTestBudgetV1()}
	spec, err := ParseTeamCommandTestSpec([]byte(body))
	require.NoError(t, err)
	f := dto.TeamCommandTestFacts{Schema: "team-command-test-facts/v1", OperationID: b.OperationID, BindingDigest: TeamBytesDigest(commandTestContractJSON(t, b)),
		SpecSHA256: b.Spec.SHA256, SourceSHA256: b.Source.SHA256, SnapshotSHA256: b.Source.SHA256, SourceFileIdentity: "synthetic-volume:file-id",
		Runtime: b.Runtime, SourceRevalidated: true, RuntimeRevalidated: true, Cases: []dto.TeamCommandTestCaseFact{}, Status: "pass"}
	for i, c := range spec.Cases {
		observed := string(c.Expected)
		f.Cases = append(f.Cases, dto.TeamCommandTestCaseFact{CaseID: c.CaseID, InputSHA256: TeamBytesDigest(c.Input), ObservedJSON: &observed,
			OutputSHA256: TeamBytesDigest([]byte(observed)), ReplyKind: "value", StartedAtMS: 100001 + int64(i)*100, DurationMS: 10, Status: "pass",
			Windows: &dto.TeamCommandTestWindowsProcess{Started: &dto.TeamCommandTestWindowsStarted{PID: int64(100 + i), ProcessCreatedAt100ns: "134000000000000001", SID: "S-1-15-2-1-2-3-4-5-6-7", FilterIDs: []string{"1", "2", "3", "4"}},
				Exit: &dto.TeamCommandTestWindowsExit{PID: int64(100 + i), ExitCode: 0, Terminated: false, ActiveProcesses: 0, NetworkRulesRemoved: true}}})
	}
	return b, f
}

func TestTeamCommandTestContractJSON(t *testing.T) {
	for _, row := range []struct {
		a, b  string
		equal bool
	}{
		{`null`, `null`, true}, {`1`, `1.0`, true}, {`1e0`, `1`, true}, {`-0`, `0`, true},
		{`{"x":[0.1,null],"n":1}`, `{"n":1.0,"x":[0.1,null]}`, true},
		{`0.1`, `0.10000000000000001`, false}, {`[1,2]`, `[2,1]`, false}, {`"1"`, `1`, false}, {`{}`, `[]`, false},
	} {
		t.Run(row.a+"/"+row.b, func(t *testing.T) {
			a, err := teamCommandTestValue([]byte(row.a))
			require.NoError(t, err)
			b, err := teamCommandTestValue([]byte(row.b))
			require.NoError(t, err)
			assert.Equal(t, row.equal, teamCommandTestEqual(a, b))
		})
	}
	for _, raw := range []string{``, `NaN`, `1e400`, `1e-999999`, `9007199254740992`, `-9007199254740992`, `{"x":1,"\u0078":2}`, `"\ud800"`, `null true`, string([]byte{0xff}), `"` + strings.Repeat("x", 16384) + `"`} {
		_, err := teamCommandTestValue([]byte(raw))
		assert.Error(t, err, raw)
	}
	// Zero cannot allocate an attacker-sized power before exact comparison.
	r, ok := teamCommandTestRational(json.Number("0e999999999999"))
	require.True(t, ok)
	assert.Zero(t, r.Sign())
}

func TestTeamCommandTestContractSpecAndArgs(t *testing.T) {
	b, _ := commandTestContractFixture(t)
	spec, err := ParseTeamCommandTestSpec([]byte(b.Spec.Body))
	require.NoError(t, err)
	assert.Equal(t, "source", spec.EntryFileID)
	for _, raw := range []string{
		strings.Replace(b.Spec.Body, `"schema":`, `"Schema":`, 1),
		strings.Replace(b.Spec.Body, `"input":{"n":1},`, ``, 1),
		strings.Replace(b.Spec.Body, `"expected":{"n":1,"ok":null}`, `"expected":{"n":1,"ok":null},"expected":null`, 1),
		strings.Replace(b.Spec.Body, `"export":"run"`, `"export":"run","argv":["shell"]`, 1),
		strings.Replace(b.Spec.Body, `"case_id":"unicode"`, `"case_id":"normal"`, 1),
		strings.Replace(b.Spec.Body, `"case_ids":["normal","unicode"]`, `"case_ids":["normal"]`, 1),
		strings.Replace(b.Spec.Body, `"case_ids":["normal","unicode"]`, `"case_ids":["normal","normal"]`, 1),
		strings.Replace(b.Spec.Body, `"case_ids":["normal","unicode"]`, `"case_ids":["normal","missing"]`, 1),
		strings.Replace(b.Spec.Body, `"export":"run"`, `"export":"exec"`, 1),
		b.Spec.Body + strings.Repeat(" ", 32768),
	} {
		_, err := ParseTeamCommandTestSpec([]byte(raw))
		assert.Error(t, err, raw)
	}
	nullSpec := strings.Replace(b.Spec.Body, `"input":{"n":1}`, `"input":null`, 1)
	_, err = ParseTeamCommandTestSpec([]byte(nullSpec))
	require.NoError(t, err)
	a := dto.TeamCommandTestArgs{PolicyDigest: b.PolicyDigest, SpecPath: b.Spec.Path, SpecSHA256: b.Spec.SHA256, SubmissionID: b.Source.SubmissionID}
	raw := commandTestContractJSON(t, a)
	_, err = ParseTeamCommandTestArgs(raw)
	require.NoError(t, err)
	for _, bad := range []string{strings.Replace(string(raw), `"policy_digest"`, `"Policy_digest"`, 1), string(raw[:len(raw)-1]) + `,"env":{}}`,
		strings.Replace(string(raw), b.Spec.Path, "../acceptance.json", 1), strings.Replace(string(raw), b.Source.SubmissionID, "", 1)} {
		_, err := ParseTeamCommandTestArgs([]byte(bad))
		assert.Error(t, err)
	}
}

func TestTeamCommandTestContractFrozenBinding(t *testing.T) {
	for name, mutate := range map[string]func(*dto.TeamCommandTestBinding){
		"self-review-task": func(b *dto.TeamCommandTestBinding) { b.Source.TaskID = b.TaskID },
		"self-review-role": func(b *dto.TeamCommandTestBinding) { b.Source.RoleKey = b.ReviewerRoleKey },
		"source-ack":       func(b *dto.TeamCommandTestBinding) { b.Source.ReceiptID = "" },
		"source-path":      func(b *dto.TeamCommandTestBinding) { b.Source.Path = "../source.cjs" },
		"source-type":      func(b *dto.TeamCommandTestBinding) { b.Source.Path = "source.sh" },
		"source-artifact-operation": func(b *dto.TeamCommandTestBinding) {
			b.Source.ArtifactRef = "artifact:" + strings.Repeat("b", 32) + ":" + b.Source.Path
		},
		"source-artifact-path": func(b *dto.TeamCommandTestBinding) {
			b.Source.ArtifactRef = "artifact:" + b.Source.OperationID + ":src/other.cjs"
		},
		"source-entry":         func(b *dto.TeamCommandTestBinding) { b.Source.FileID = "other" },
		"spec-origin":          func(b *dto.TeamCommandTestBinding) { b.Spec.InputRef = "file:other.json" },
		"spec-bytes":           func(b *dto.TeamCommandTestBinding) { b.Spec.Body += " " },
		"runtime-identity":     func(b *dto.TeamCommandTestBinding) { b.Runtime.NodeSHA256 = "" },
		"runtime-profile":      func(b *dto.TeamCommandTestBinding) { b.RunnerProfile = "shell/v1" },
		"runtime-evidence":     func(b *dto.TeamCommandTestBinding) { b.Runtime.IsolationEvidenceDigest = "" },
		"runtime-platform":     func(b *dto.TeamCommandTestBinding) { b.Runtime.Platform = "unknown" },
		"memory-limit":         func(b *dto.TeamCommandTestBinding) { b.Budget.MemoryBytes++ },
		"process-limit":        func(b *dto.TeamCommandTestBinding) { b.Budget.Processes++ },
		"operation-budget":     func(b *dto.TeamCommandTestBinding) { b.ExpiresAtMS++ },
		"grant-remainder":      func(b *dto.TeamCommandTestBinding) { b.GrantExpiresAtMS = b.ExpiresAtMS - 1 },
		"task-remainder":       func(b *dto.TeamCommandTestBinding) { b.TaskDeadlineMS = b.ExpiresAtMS - 1 },
		"expired-on-admission": func(b *dto.TeamCommandTestBinding) { b.ExpiresAtMS = b.AdmittedAtMS },
	} {
		t.Run(name, func(t *testing.T) {
			b, _ := commandTestContractFixture(t)
			mutate(&b)
			_, _, err := ParseTeamCommandTestBinding(commandTestContractJSON(t, b))
			assert.Error(t, err)
		})
	}
	b, f := commandTestContractFixture(t)
	_, _, err := ParseTeamCommandTestBinding(commandTestContractJSON(t, b))
	require.NoError(t, err)
	// Historical facts validate after their deadline; this API cannot authorize a new launch.
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	require.NoError(t, err)
}

func TestTeamCommandTestContractResultDerivation(t *testing.T) {
	b, f := commandTestContractFixture(t)
	observed := `{ "ok": null, "n": 1.0 }`
	f.Cases[0].ObservedJSON = &observed
	f.Cases[0].OutputSHA256 = TeamBytesDigest([]byte(observed))
	result, err := ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	require.NoError(t, err)
	assert.Equal(t, observed, *result.Cases[0].ObservedJSON)
	wrong := `{"n":2,"ok":null}`
	f.Cases[0].ObservedJSON = &wrong
	f.Cases[0].OutputSHA256 = TeamBytesDigest([]byte(wrong))
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	assert.Error(t, err, "child/claim pass is not authoritative")
	f.Cases[0].Status, f.Status = "fail", "fail"
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	require.NoError(t, err)
	f.Cases[1].Windows.Exit = nil
	f.Cases[1].Status, f.Status = "unknown", "unknown"
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	require.NoError(t, err, "later unknown dominates earlier fail")
	f.Status = "pass"
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	assert.Error(t, err)
	b, f = commandTestContractFixture(t)
	f.Cases[0].ObservedJSON, f.Cases[0].OutputSHA256, f.Cases[0].ReplyKind = nil, "", "exception"
	f.Cases[0].Windows.Exit.ExitCode = 1
	f.Cases[0].Status, f.Status = "fail", "fail"
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	require.NoError(t, err)
	f.Cases[0].Windows.Exit.ExitCode = 7
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	assert.Error(t, err, "non-runner exit is not an assertion fail")
	f.Cases[0].Status, f.Status = "unknown", "unknown"
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	require.NoError(t, err)
}

func TestTeamCommandTestContractUnknownAndTamper(t *testing.T) {
	for name, mutate := range map[string]func(*dto.TeamCommandTestFacts){
		"not-started":          func(f *dto.TeamCommandTestFacts) { f.Cases[0].Windows.Started = nil },
		"missing-exit":         func(f *dto.TeamCommandTestFacts) { f.Cases[0].Windows.Exit = nil },
		"wrong-pid":            func(f *dto.TeamCommandTestFacts) { f.Cases[0].Windows.Exit.PID++ },
		"terminated":           func(f *dto.TeamCommandTestFacts) { f.Cases[0].Windows.Exit.Terminated = true },
		"not-quiescent":        func(f *dto.TeamCommandTestFacts) { f.Cases[0].Windows.Exit.ActiveProcesses = 1 },
		"rules-live":           func(f *dto.TeamCommandTestFacts) { f.Cases[0].Windows.Exit.NetworkRulesRemoved = false },
		"no-creation-identity": func(f *dto.TeamCommandTestFacts) { f.Cases[0].Windows.Started.ProcessCreatedAt100ns = "0" },
		"protocol-error":       func(f *dto.TeamCommandTestFacts) { f.Cases[0].ErrorCode = "extra_output" },
	} {
		t.Run(name, func(t *testing.T) {
			b, f := commandTestContractFixture(t)
			mutate(&f)
			_, err := ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
			assert.Error(t, err)
			f.Cases[0].Status, f.Status = "unknown", "unknown"
			_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
			require.NoError(t, err)
		})
	}
	for name, mutate := range map[string]func(*dto.TeamCommandTestFacts){
		"operation":      func(f *dto.TeamCommandTestFacts) { f.OperationID = strings.Repeat("e", 32) },
		"binding":        func(f *dto.TeamCommandTestFacts) { f.BindingDigest = strings.Repeat("e", 64) },
		"input":          func(f *dto.TeamCommandTestFacts) { f.Cases[0].InputSHA256 = strings.Repeat("e", 64) },
		"output":         func(f *dto.TeamCommandTestFacts) { f.Cases[0].OutputSHA256 = strings.Repeat("e", 64) },
		"source":         func(f *dto.TeamCommandTestFacts) { f.SourceSHA256 = strings.Repeat("e", 64) },
		"runtime":        func(f *dto.TeamCommandTestFacts) { f.Runtime.RunnerSHA256 = strings.Repeat("e", 64) },
		"case-order":     func(f *dto.TeamCommandTestFacts) { f.Cases[0], f.Cases[1] = f.Cases[1], f.Cases[0] },
		"duplicate-case": func(f *dto.TeamCommandTestFacts) { f.Cases[1] = f.Cases[0] },
		"truncated":      func(f *dto.TeamCommandTestFacts) { f.Cases = f.Cases[:1] },
		"source-recheck": func(f *dto.TeamCommandTestFacts) { f.SourceRevalidated = false },
		"snapshot":       func(f *dto.TeamCommandTestFacts) { f.SnapshotSHA256 = strings.Repeat("e", 64) },
	} {
		t.Run(name, func(t *testing.T) {
			b, f := commandTestContractFixture(t)
			mutate(&f)
			_, err := ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
			assert.Error(t, err)
		})
	}
	b, f := commandTestContractFixture(t)
	f.Cases = []dto.TeamCommandTestCaseFact{}
	f.Status = "unknown"
	_, err := ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	require.NoError(t, err)
	raw := commandTestContractJSON(t, f)
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), []byte(strings.Replace(string(raw), `"source_revalidated":true,`, "", 1)))
	assert.Error(t, err, "missing required booleans are not guessed")
	_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), append(raw, []byte(strings.Repeat(" ", teamCommandTestFactsLimit))...))
	assert.Error(t, err)
}

func TestTeamCommandTestContractLinuxReceipts(t *testing.T) {
	b, f := commandTestContractFixture(t)
	b.Runtime.Platform, f.Runtime.Platform = "linux", "linux"
	f.BindingDigest = TeamBytesDigest(commandTestContractJSON(t, b))
	for i := range f.Cases {
		started := dto.TeamCommandTestLinuxStarted{Version: 1, BoundaryID: "synthetic-boundary-id",
			Supervisor: dto.TeamCommandTestLinuxIdentity{BootID: "af432b25-6653-4d37-9279-35c1eb15f49f", PID: 200, ParentPID: 100, StartTimeTicks: "12345"},
			AppServer:  dto.TeamCommandTestLinuxIdentity{BootID: "af432b25-6653-4d37-9279-35c1eb15f49f", PID: int64(300 + i), ParentPID: 200, StartTimeTicks: "12346"}}
		exit := int64(0)
		f.Cases[i].Windows = nil
		f.Cases[i].Linux = &dto.TeamCommandTestLinuxProcess{Started: &started, Exit: &dto.TeamCommandTestLinuxExit{Version: 1, BoundaryID: started.BoundaryID,
			Started: started, Reason: "app_server_exit", ReapedCount: 1, NoChildren: true, AppServerExitCode: &exit}}
	}
	_, err := ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
	require.NoError(t, err)
	for _, mutate := range []func(*dto.TeamCommandTestLinuxExit){
		func(e *dto.TeamCommandTestLinuxExit) { e.Started.AppServer.StartTimeTicks = "99999" },
		func(e *dto.TeamCommandTestLinuxExit) { e.NoChildren = false },
		func(e *dto.TeamCommandTestLinuxExit) { e.Reason = "stop" },
		func(e *dto.TeamCommandTestLinuxExit) { e.AppServerExitCode = nil; e.AppServerSignal = "SIG15" },
	} {
		copy := *f.Cases[0].Linux.Exit
		mutate(f.Cases[0].Linux.Exit)
		_, err := ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
		assert.Error(t, err)
		f.Cases[0].Status, f.Status = "unknown", "unknown"
		_, err = ValidateTeamCommandTestResult(commandTestContractJSON(t, b), commandTestContractJSON(t, f))
		require.NoError(t, err)
		*f.Cases[0].Linux.Exit = copy
		f.Cases[0].Status, f.Status = "pass", "pass"
	}
}
