//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// Internal native primitive only. No wire endpoint, capability advertisement,
// arbitrary argv, or bypass of the existing exec_command rejection.
//
//go:embed team_command_test_runner.cjs
var teamCommandTestRunner []byte

const teamCommandTestProfile = "node-json-function/v1"

type teamCommandTestCase struct {
	ID              string
	Input, Expected json.RawMessage
}

// Constructed only from a future authenticated/frozen operation binding. This
// primitive does not validate server grants or infer authorization from a hash.
type teamCommandTestInput struct {
	Root, SourcePath, SourceSHA256            string
	RootIdentity                              teamDirectoryIdentity
	ScratchParent, NodeExecutable, NodeSHA256 string
	OperationID, BindingDigest                string
	ExpiresAt                                 time.Time
	Cases                                     []teamCommandTestCase
}

type teamCommandTestStarted struct {
	OperationID, CaseID, SID string
	PID                      uint32
	ProcessCreatedAt100ns    uint64
	FilterIDs                [4]uint64
}

type teamCommandTestCaseFact struct {
	CaseID                string              `json:"case_id"`
	InputSHA256           string              `json:"input_sha256"`
	ReplyKind             string              `json:"reply_kind,omitempty"`
	Observed              json.RawMessage     `json:"observed,omitempty"`
	OutputSHA256          string              `json:"output_sha256,omitempty"`
	StartedAt             time.Time           `json:"started_at"`
	DurationMilliseconds  int64               `json:"duration_ms"`
	ProcessCreatedAt100ns uint64              `json:"process_created_at_100ns"`
	Status                string              `json:"status"`
	Exit                  teamRuntimePipeExit `json:"exit"`
	SID                   string              `json:"sid"`
	FilterIDs             [4]uint64           `json:"filter_ids"`
	NetworkRulesRemoved   bool                `json:"network_rules_removed"`
}

type teamCommandTestResult struct {
	Profile, OperationID, BindingDigest, SourceSHA256, NodeSHA256, RunnerSHA256 string
	SourceFileIdentity                                                          string
	ScratchDirectory, Status                                                    string
	Cases                                                                       []teamCommandTestCaseFact
}

func teamCommandTestError(code string) error { return errors.New("team_command_test_" + code) }

func teamCommandTestArguments(root string) []string {
	// Native leases already reject reparse points and pin each path component.
	// Avoid Node's additional realpath/lstat walk of ungranted volume ancestors;
	// grant no new filesystem access to make the module loader work.
	return []string{"--no-addons", "--preserve-symlinks", "--preserve-symlinks-main", filepath.Join(root, "runner.cjs"), filepath.Join(root, "source.cjs")}
}

func teamCommandTestJSON(raw []byte) (any, error) {
	if len(raw) == 0 || len(raw) > 16384 || !teamFixedWriteUnicode(raw) {
		return nil, teamCommandTestError("json")
	}
	var value any
	if err := decodeTeamVerificationStrict(raw, &value); err != nil {
		return nil, teamCommandTestError("json")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&value) != nil {
		return nil, teamCommandTestError("json")
	}
	var check func(any) bool
	check = func(v any) bool {
		switch x := v.(type) {
		case json.Number:
			f, e := strconv.ParseFloat(string(x), 64)
			if e != nil || math.IsInf(f, 0) || math.IsNaN(f) {
				return false
			}
			r, ok := new(big.Rat).SetString(string(x))
			return ok && (!r.IsInt() || math.Abs(f) <= 9007199254740991)
		case map[string]any:
			for _, child := range x {
				if !check(child) {
					return false
				}
			}
		case []any:
			for _, child := range x {
				if !check(child) {
					return false
				}
			}
		}
		return true
	}
	if !check(value) {
		return nil, teamCommandTestError("json")
	}
	return value, nil
}

func teamCommandTestEqual(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		xr, xok := new(big.Rat).SetString(string(x))
		yr, yok := new(big.Rat).SetString(string(y))
		return xok && yok && xr.Cmp(yr) == 0
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || !teamCommandTestEqual(v, w) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i, v := range x {
			if !teamCommandTestEqual(v, y[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}

// Only a freshly created private operation directory is changed. Never apply
// this ACL to caller-owned project/runtime/install directories.
func teamCommandTestSnapshotACL(path string, a *teamRuntimeAppContainer) error {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + u.User.Sid.String() + ")(A;OICI;0x1200a9;;;" + a.sid.String() + ")S:(ML;OICI;NW;;;LW)")
	if err != nil {
		return err
	}
	d, _, err := sd.DACL()
	if err != nil {
		return err
	}
	s, _, err := sd.SACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION|windows.LABEL_SECURITY_INFORMATION, nil, nil, d, s)
}

func teamCommandTestDirectoryIdentity(path string) (teamDirectoryIdentity, error) {
	var empty teamDirectoryIdentity
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return empty, err
	}
	h, err := windows.CreateFile(p, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return empty, err
	}
	defer windows.CloseHandle(h)
	return teamDirectoryHandleIdentity(h, path)
}

// Pin the registered executable and its entire parent chain against WRITE and
// DELETE sharing. Stream its digest; do not copy/hash a whole product tree.
func teamCommandTestPinNode(path, expected string) (func(), error) {
	root := filepath.Dir(path)
	id, err := teamCommandTestDirectoryIdentity(root)
	if err != nil {
		return nil, err
	}
	command := teamFixedWriteCommand{Root: root, RootIdentity: &id}
	command.Arguments.Path = filepath.Base(path)
	parent, closeParents, err := pinTeamFixedWriteParent(command)
	if err != nil {
		return nil, err
	}
	f, _, err := readTeamFixedWriteLeaf(parent, filepath.Base(path))
	if err != nil {
		closeParents()
		return nil, err
	}
	closeAll := func() { f.Close(); closeParents() }
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, 128*1024*1024+1))
	if err != nil || n > 128*1024*1024 || hex.EncodeToString(h.Sum(nil)) != expected {
		closeAll()
		return nil, teamCommandTestError("runtime_changed")
	}
	return closeAll, nil
}

func runTeamCommandTest(ctx context.Context, in teamCommandTestInput, current func() error, started func(teamCommandTestStarted) error) (result teamCommandTestResult, err error) {
	result = teamCommandTestResult{Profile: teamCommandTestProfile, OperationID: in.OperationID, BindingDigest: in.BindingDigest, SourceSHA256: in.SourceSHA256, NodeSHA256: in.NodeSHA256, RunnerSHA256: teamNativeDigest(teamCommandTestRunner), Status: "unknown"}
	if ctx == nil || current == nil || started == nil || !teamVerificationControlID(in.OperationID) || !teamImageOperationKey(in.BindingDigest) || !teamImageOperationKey(in.SourceSHA256) || !teamImageOperationKey(in.NodeSHA256) || !teamDirectoryAbsolute(in.NodeExecutable) || !teamDirectoryAbsolute(in.ScratchParent) || !strings.HasSuffix(in.SourcePath, ".cjs") || len(in.Cases) < 1 || len(in.Cases) > 16 || time.Until(in.ExpiresAt) <= 0 || time.Until(in.ExpiresAt) > 30*time.Second {
		return result, teamCommandTestError("input")
	}
	seen := map[string]bool{}
	frozen := make([]teamCommandTestCase, len(in.Cases))
	for i, c := range in.Cases {
		frozen[i] = teamCommandTestCase{ID: c.ID, Input: append(json.RawMessage(nil), c.Input...), Expected: append(json.RawMessage(nil), c.Expected...)}
	}
	in.Cases = frozen
	for _, c := range in.Cases {
		if !teamVerificationContextID(c.ID) || seen[c.ID] {
			return result, teamCommandTestError("case")
		}
		seen[c.ID] = true
		if _, err = teamCommandTestJSON(c.Input); err != nil {
			return result, err
		}
		if _, err = teamCommandTestJSON(c.Expected); err != nil {
			return result, err
		}
	}
	ctx, cancel := context.WithDeadline(ctx, in.ExpiresAt)
	defer cancel()
	// The authority callback and the pinned-file checks are also polled while
	// untrusted code runs. Serialize them with foreground pre/post checks.
	var checkMu sync.Mutex
	guard := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		return current()
	}
	if err = guard(); err != nil {
		return result, err
	}
	source, sourceIdentity, err := openRuntimeCandidateFile(in.Root, in.SourcePath, &in.RootIdentity, 256*1024)
	if source != nil {
		defer source.close()
	}
	if err != nil {
		return result, err
	}
	if teamNativeDigest(source.raw) != in.SourceSHA256 {
		return result, teamCommandTestError("source_changed")
	}
	result.SourceFileIdentity = sourceIdentity
	closeNode, err := teamCommandTestPinNode(in.NodeExecutable, in.NodeSHA256)
	if err != nil {
		return result, err
	}
	defer closeNode()
	a, err := newTeamRuntimeAppContainer()
	if err != nil {
		return result, err
	}
	root, err := os.MkdirTemp(in.ScratchParent, "team-command-test-"+in.OperationID+"-")
	if err != nil {
		return result, err
	}
	result.ScratchDirectory = root // retained for the caller's recovery/evidence policy
	if err = teamCommandTestSnapshotACL(root, a); err != nil {
		return result, err
	}
	for name, raw := range map[string][]byte{"source.cjs": source.raw, "runner.cjs": teamCommandTestRunner} {
		f, e := os.OpenFile(filepath.Join(root, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return result, e
		}
		_, e = f.Write(raw)
		e = errors.Join(e, f.Sync(), f.Close())
		if e != nil {
			return result, e
		}
	}
	snapshotID, err := teamCommandTestDirectoryIdentity(root)
	if err != nil {
		return result, err
	}
	var snapshots []*teamPixelLease
	defer func() {
		for _, lease := range snapshots {
			lease.close()
		}
	}()
	for _, name := range []string{"source.cjs", "runner.cjs"} {
		lease, _, e := openRuntimeCandidateFile(root, name, &snapshotID, 256*1024)
		if lease != nil {
			snapshots = append(snapshots, lease)
		}
		if e != nil {
			return result, e
		}
		expected := in.SourceSHA256
		if name == "runner.cjs" {
			expected = result.RunnerSHA256
		}
		if teamNativeDigest(lease.raw) != expected {
			return result, teamCommandTestError("snapshot_changed")
		}
	}
	check := func() error {
		checkMu.Lock()
		defer checkMu.Unlock()
		if e := guard(); e != nil {
			return e
		}
		if e := source.check(); e != nil {
			return e
		}
		for _, l := range snapshots {
			if e := l.check(); e != nil {
				return e
			}
		}
		return nil
	}
	if err = check(); err != nil {
		return result, err
	}
	result.Status = "pass"
	for _, c := range in.Cases {
		if err = check(); err != nil {
			result.Status = "unknown"
			return result, err
		}
		fact, e := teamCommandTestExecuteCase(ctx, in, a, root, c, check, started)
		result.Cases = append(result.Cases, fact)
		if e != nil {
			result.Status = "unknown"
			return result, e
		}
		if fact.Status != "pass" {
			result.Status = "fail"
		}
	}
	if err = check(); err != nil {
		result.Status = "unknown"
		return result, err
	}
	return result, nil
}

func teamCommandTestExecuteCase(ctx context.Context, in teamCommandTestInput, a *teamRuntimeAppContainer, root string, c teamCommandTestCase, guard func() error, started func(teamCommandTestStarted) error) (fact teamCommandTestCaseFact, err error) {
	fact = teamCommandTestCaseFact{CaseID: c.ID, InputSHA256: teamNativeDigest(c.Input), Status: "unknown", SID: a.sid.String()}
	fact.StartedAt = time.Now().UTC()
	defer func() { fact.DurationMilliseconds = time.Since(fact.StartedAt).Milliseconds() }()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var nonceBytes [16]byte
	if _, err = rand.Read(nonceBytes[:]); err != nil {
		return fact, err
	}
	nonce := hex.EncodeToString(nonceBytes[:])
	p, err := startTeamRuntimePipeProcess(ctx, teamRuntimePipeLaunch{Executable: in.NodeExecutable, Directory: root, Isolation: a, StandardIO: true,
		Environment: []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + root, "TMP=" + root}, Limits: teamRuntimePipeLimits{MessageBytes: 32768, TotalBytes: 131072, Processes: 1, JobMemoryBytes: 256 * 1024 * 1024},
		Arguments: func(uint32, uint32) ([]string, error) {
			return teamCommandTestArguments(root), nil
		}})
	if err != nil {
		return fact, err
	}
	defer func() {
		err = errors.Join(err, p.Close())
		observed, exitErr := p.Wait()
		fact.Exit = observed
		err = errors.Join(err, exitErr)
		removeErr := p.networkFence.verifyRemoved()
		fact.NetworkRulesRemoved = removeErr == nil
		err = errors.Join(err, removeErr)
		if err != nil {
			fact.Status = "unknown"
		}
	}()
	fact.FilterIDs = p.networkFence.FilterIDs()
	var created, exited, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(p.process, &created, &exited, &kernel, &user); err != nil {
		return fact, err
	}
	fact.ProcessCreatedAt100ns = uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime)
	if err = started(teamCommandTestStarted{OperationID: in.OperationID, CaseID: c.ID, SID: a.sid.String(), PID: p.pid, ProcessCreatedAt100ns: fact.ProcessCreatedAt100ns, FilterIDs: fact.FilterIDs}); err != nil {
		return fact, err
	}
	if err = guard(); err != nil {
		return fact, err
	}
	monitorDone, monitorExited := make(chan struct{}), make(chan struct{})
	var guardFailure error
	defer func() {
		close(monitorDone)
		<-monitorExited
		err = errors.Join(err, guardFailure, ctx.Err())
	}()
	go func() {
		defer close(monitorExited)
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-monitorDone:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if failure := guard(); failure != nil {
					guardFailure = failure
					cancel()
					return
				}
			}
		}
	}()
	request, _ := json.Marshal(map[string]any{"case_id": c.ID, "nonce": nonce, "input": json.RawMessage(c.Input)})
	if err = p.WriteMessage(request); err != nil {
		return fact, err
	}
	raw, readErr := p.ReadMessage()
	var reply struct {
		CaseID string          `json:"case_id"`
		Nonce  string          `json:"nonce"`
		Kind   string          `json:"kind"`
		Value  json.RawMessage `json:"value,omitempty"`
	}
	if readErr != nil {
		return fact, readErr
	}
	if err = decodeTeamVerificationStrict(raw, &reply); err != nil || reply.CaseID != c.ID || reply.Nonce != nonce || reply.Kind != "value" && reply.Kind != "exception" {
		return fact, teamCommandTestError("reply")
	}
	// This is the correlated runner's observed frame kind, not a verdict. Keep
	// it even when later exit/cleanup/authority evidence leaves status unknown.
	fact.ReplyKind = reply.Kind
	// A second message or truncated final frame is not a completed result. EOF
	// alone may call the codec's stop hook; Wait first observes the real exit.
	exit, exitErr := p.Wait()
	fact.Exit = exit
	if exitErr != nil || exit.ActiveProcesses != 0 || exit.Terminated {
		return fact, errors.Join(teamCommandTestError("exit"), exitErr)
	}
	if _, e := p.ReadMessage(); e != io.EOF {
		return fact, teamCommandTestError("extra_output")
	}
	if err = p.networkFence.verifyRemoved(); err != nil {
		return fact, err
	}
	fact.NetworkRulesRemoved = true
	if err = guard(); err != nil {
		return fact, err
	}
	if reply.Kind == "exception" {
		if len(reply.Value) != 0 || exit.ExitCode != 1 {
			return fact, teamCommandTestError("exception")
		}
		fact.Status = "fail"
		return fact, nil
	}
	if exit.ExitCode != 0 {
		return fact, teamCommandTestError("exit")
	}
	observed, e := teamCommandTestJSON(reply.Value)
	if e != nil {
		return fact, e
	}
	expected, e := teamCommandTestJSON(c.Expected)
	if e != nil {
		return fact, e
	}
	fact.Observed = append(json.RawMessage(nil), reply.Value...)
	fact.OutputSHA256 = teamNativeDigest(reply.Value)
	fact.Status = "fail"
	if teamCommandTestEqual(observed, expected) {
		fact.Status = "pass"
	}
	return fact, nil
}
