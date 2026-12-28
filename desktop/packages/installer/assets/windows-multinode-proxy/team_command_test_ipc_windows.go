//go:build windows

package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"time"
)

const teamCommandIPCPrimitive = "windows-team-command-test-ipc/v1"
const teamCommandIPCCleanupTimeout = 3 * time.Second

var errTeamCommandIPCCleanupPending = errors.New("team_command_test_ipc_cleanup_pending")

type teamCommandIPCRunner func(context.Context, teamCommandTestInput, func() error, func(teamCommandTestStarted) error) (teamCommandTestResult, error)

// Private Host projection, not a grant or a runtime attestation. The parent
// validates the server binding and persists its single-launch claim first.
type teamCommandIPCBinding struct {
	Schema              string               `json:"schema"`
	OperationID         string               `json:"operation_id"`
	OperationKey        string               `json:"operation_key"`
	ServerBindingDigest string               `json:"server_binding_digest"`
	StartID             string               `json:"start_id"`
	RegistrationID      string               `json:"registration_id"`
	SourcePath          string               `json:"source_path"`
	SourceSHA256        string               `json:"source_sha256"`
	NodeSHA256          string               `json:"node_sha256"`
	RunnerSHA256        string               `json:"runner_sha256"`
	WorkerSHA256        string               `json:"worker_sha256"`
	ExpiresAtMS         int64                `json:"expires_at_ms"`
	Cases               []teamCommandIPCCase `json:"cases"`
}
type teamCommandIPCCase struct {
	ID       string          `json:"case_id"`
	Input    json.RawMessage `json:"input"`
	Expected json.RawMessage `json:"expected"`
}
type teamCommandIPCPrepare struct {
	Version        int                   `json:"version"`
	Action         string                `json:"action"`
	OperationKey   string                `json:"operation_key"`
	BindingBody    string                `json:"binding_body"`
	BindingDigest  string                `json:"binding_digest"`
	Root           string                `json:"root"`
	RootIdentity   teamDirectoryIdentity `json:"root_identity"`
	ScratchParent  string                `json:"scratch_parent"`
	NodeExecutable string                `json:"node_executable"`
}
type teamCommandIPCControl struct {
	Version       int    `json:"version"`
	Action        string `json:"action"`
	OperationKey  string `json:"operation_key"`
	BindingDigest string `json:"binding_digest"`
	Challenge     string `json:"challenge"`
}
type teamCommandIPCRead struct {
	raw []byte
	err error
}
type teamCommandIPCStarted struct {
	fact teamCommandTestStarted
	ack  chan struct{}
}
type teamCommandIPCResult struct {
	result teamCommandTestResult
	err    error
}

func teamCommandIPCStartedFact(s *teamCommandTestStarted) any {
	if s == nil {
		return nil
	}
	filters := make([]string, 4)
	for i, v := range s.FilterIDs {
		filters[i] = strconv.FormatUint(v, 10)
	}
	return map[string]any{"operation_id": s.OperationID, "case_id": s.CaseID, "pid": s.PID, "process_created_at_100ns": strconv.FormatUint(s.ProcessCreatedAt100ns, 10), "sid": s.SID, "filter_ids": filters}
}
func teamCommandIPCNativeFacts(r *teamCommandTestResult) any {
	if r == nil {
		return nil
	}
	cases := make([]map[string]any, 0, len(r.Cases))
	for _, c := range r.Cases {
		filters := make([]string, 4)
		for i, v := range c.FilterIDs {
			filters[i] = strconv.FormatUint(v, 10)
		}
		cases = append(cases, map[string]any{"case_id": c.CaseID, "input_sha256": c.InputSHA256, "reply_kind": c.ReplyKind, "observed": c.Observed, "output_sha256": c.OutputSHA256, "started_at": c.StartedAt, "duration_ms": c.DurationMilliseconds, "process_created_at_100ns": strconv.FormatUint(c.ProcessCreatedAt100ns, 10), "sid": c.SID, "filter_ids": filters, "status": c.Status, "exit": map[string]any{"pid": c.Exit.PID, "exit_code": c.Exit.ExitCode, "terminated": c.Exit.Terminated, "active_processes": c.Exit.ActiveProcesses, "network_rules_removed": c.NetworkRulesRemoved}})
	}
	return map[string]any{"profile": r.Profile, "operation_id": r.OperationID, "binding_digest": r.BindingDigest, "source_sha256": r.SourceSHA256, "node_sha256": r.NodeSHA256, "runner_sha256": r.RunnerSHA256, "source_file_identity": r.SourceFileIdentity, "scratch_directory": r.ScratchDirectory, "status": r.Status, "cases": cases}
}

func teamCommandIPCParse(raw []byte) (teamCommandIPCPrepare, teamCommandTestInput, error) {
	var c teamCommandIPCPrepare
	var b teamCommandIPCBinding
	bad := teamCommandTestError("ipc_input")
	if len(raw) > 600*1024 || decodeTeamVerificationStrict(raw, &c) != nil || c.Version != 1 || c.Action != "prepare" || !teamImageOperationKey(c.OperationKey) || !teamImageOperationKey(c.BindingDigest) || len(c.BindingBody) > 540*1024 || teamNativeDigest([]byte(c.BindingBody)) != c.BindingDigest || decodeTeamVerificationStrict([]byte(c.BindingBody), &b) != nil {
		return c, teamCommandTestInput{}, bad
	}
	if b.Schema != "windows-team-command-test-input/v1" || b.OperationKey != c.OperationKey || !teamVerificationControlID(b.OperationID) || !teamVerificationControlID(b.StartID) || !teamVerificationContextID(b.RegistrationID) || !teamDirectoryAbsolute(c.Root) || !teamDirectoryAbsolute(c.ScratchParent) || !teamDirectoryAbsolute(c.NodeExecutable) || c.RootIdentity.Volume == "" || c.RootIdentity.File == "" || b.ExpiresAtMS <= time.Now().UnixMilli() || b.ExpiresAtMS > time.Now().Add(30*time.Second).UnixMilli() || len(b.Cases) < 1 || len(b.Cases) > 16 {
		return c, teamCommandTestInput{}, bad
	}
	for _, digest := range []string{b.ServerBindingDigest, b.SourceSHA256, b.NodeSHA256, b.RunnerSHA256, b.WorkerSHA256} {
		if !teamImageOperationKey(digest) {
			return c, teamCommandTestInput{}, bad
		}
	}
	if b.RunnerSHA256 != teamNativeDigest(teamCommandTestRunner) {
		return c, teamCommandTestInput{}, bad
	}
	executable, err := os.Executable()
	if err != nil {
		return c, teamCommandTestInput{}, err
	}
	f, err := os.Open(executable)
	if err != nil {
		return c, teamCommandTestInput{}, err
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, 256*1024*1024+1))
	closeErr := f.Close()
	if err != nil || closeErr != nil || n > 256*1024*1024 || hex.EncodeToString(h.Sum(nil)) != b.WorkerSHA256 {
		return c, teamCommandTestInput{}, bad
	}
	in := teamCommandTestInput{Root: c.Root, RootIdentity: c.RootIdentity, ScratchParent: c.ScratchParent, NodeExecutable: c.NodeExecutable, NodeSHA256: b.NodeSHA256, SourcePath: b.SourcePath, SourceSHA256: b.SourceSHA256, OperationID: b.OperationID, BindingDigest: b.ServerBindingDigest, ExpiresAt: time.UnixMilli(b.ExpiresAtMS)}
	seen := map[string]bool{}
	for _, v := range b.Cases {
		if !teamVerificationContextID(v.ID) || seen[v.ID] {
			return c, in, bad
		}
		seen[v.ID] = true
		if _, err = teamCommandTestJSON(v.Input); err != nil {
			return c, in, bad
		}
		if _, err = teamCommandTestJSON(v.Expected); err != nil {
			return c, in, bad
		}
		in.Cases = append(in.Cases, teamCommandTestCase{ID: v.ID, Input: v.Input, Expected: v.Expected})
	}
	return c, in, nil
}

// One process owns one operation. No probe and no reusable launch endpoint.
// Closing stdin revokes the operation; output is bounded even for a stalled Host.
func runTeamCommandTestIPC(parent context.Context, input io.ReadCloser, output io.WriteCloser) error {
	return runTeamCommandTestIPCWithRunner(parent, input, output, runTeamCommandTest)
}

// The injected runner is an unexported mechanical-test seam. Production always
// uses the native primitive above; no input frame can choose another backend.
func runTeamCommandTestIPCWithRunner(parent context.Context, input io.ReadCloser, output io.WriteCloser, run teamCommandIPCRunner) error {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	defer input.Close()
	// Execution cancellation must not disable queries during bounded cleanup.
	readCtx, closeReader := context.WithCancel(context.Background())
	defer closeReader()
	reads := make(chan teamCommandIPCRead, 1)
	go func() {
		r := bufio.NewReaderSize(input, 4096)
		for i := 0; i < 130; i++ {
			limit := 4096
			if i == 0 {
				limit = 600 * 1024
			}
			raw, err := readTeamImageLine(r, limit)
			select {
			case reads <- teamCommandIPCRead{raw, err}:
			case <-readCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
		select {
		case reads <- teamCommandIPCRead{err: teamCommandTestError("ipc_frame_limit")}:
		case <-readCtx.Done():
		}
	}()
	var first teamCommandIPCRead
	select {
	case first = <-reads:
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
		return teamCommandTestError("ipc_prepare_timeout")
	}
	if first.err != nil {
		return first.err
	}
	c, in, err := teamCommandIPCParse(first.raw)
	if err != nil {
		return err
	}
	opCtx, stop := context.WithDeadline(ctx, in.ExpiresAt)
	defer stop()
	var cleanupDeadline time.Time
	cleanupPending := false
	startedEvents := make([]any, 0, len(in.Cases))
	write := func(state, challenge string, started *teamCommandTestStarted, result *teamCommandTestResult, failed bool) error {
		deadlineMS := int64(0)
		if !cleanupDeadline.IsZero() {
			deadlineMS = cleanupDeadline.UnixMilli()
		}
		frame := map[string]any{"version": 1, "primitive": teamCommandIPCPrimitive, "operation_key": c.OperationKey, "operation_id": in.OperationID, "binding_digest": c.BindingDigest, "server_binding_digest": in.BindingDigest, "state": state, "challenge": challenge, "started": teamCommandIPCStartedFact(started), "started_events": startedEvents, "result": teamCommandIPCNativeFacts(result), "cleanup_pending": cleanupPending, "cleanup_deadline_ms": deadlineMS}
		if failed {
			frame["error_code"] = "team_command_test_ipc_unknown"
			if cleanupPending {
				frame["error_code"] = errTeamCommandIPCCleanupPending.Error()
			}
		}
		raw, e := json.Marshal(frame)
		if e != nil || len(raw) > 600*1024 {
			return teamCommandTestError("ipc_output")
		}
		writeLimit := time.Second
		if state == "stopping" && !cleanupDeadline.IsZero() && time.Until(cleanupDeadline) < writeLimit {
			writeLimit = time.Until(cleanupDeadline)
		}
		if writeLimit <= 0 {
			return teamCommandTestError("ipc_cleanup_deadline")
		}
		written := make(chan error, 1)
		go func() {
			wire := append(raw, '\n')
			n, e := output.Write(wire)
			if e == nil && n != len(wire) {
				e = io.ErrShortWrite
			}
			written <- e
		}()
		select {
		case e := <-written:
			return e
		case <-time.After(writeLimit):
			_ = output.Close()
			return teamCommandTestError("ipc_output_timeout")
		}
	}
	challenge := func() string {
		var b [16]byte
		if _, e := rand.Read(b[:]); e != nil {
			return ""
		}
		return hex.EncodeToString(b[:])
	}
	waiting := challenge()
	if waiting == "" {
		return teamCommandTestError("ipc_random")
	}
	state := "launch_required"
	if err = write(state, waiting, nil, nil, false); err != nil {
		return err
	}
	handshake := time.NewTimer(time.Second)
	defer handshake.Stop()
	stopHandshake := func() {
		if !handshake.Stop() {
			select {
			case <-handshake.C:
			default:
			}
		}
	}
	starts := make(chan teamCommandIPCStarted)
	finished := make(chan teamCommandIPCResult, 1)
	var last *teamCommandTestStarted
	var pending chan struct{}
	launched := false
	var failure error
	operationDone := opCtx.Done()
	var cleanupTimer *time.Timer
	var cleanupExpired <-chan time.Time
	defer func() {
		if cleanupTimer != nil {
			cleanupTimer.Stop()
		}
	}()
	revoke := func(e error) {
		if failure != nil {
			return
		}
		failure = e
		stop()
		operationDone = nil
		stopHandshake()
		waiting = ""
		pending = nil
		if launched {
			state = "stopping"
			cleanupPending = true
			cleanupDeadline = time.Now().Add(teamCommandIPCCleanupTimeout)
			cleanupTimer = time.NewTimer(teamCommandIPCCleanupTimeout)
			cleanupExpired = cleanupTimer.C
		}
	}
	cleanupUnknown := func() error {
		// Only input identity and actual started events are known here. Never
		// invent exit, zero active processes or WFP removal for a stuck runner.
		result := teamCommandTestResult{Profile: teamCommandTestProfile, OperationID: in.OperationID, BindingDigest: in.BindingDigest, SourceSHA256: in.SourceSHA256, NodeSHA256: in.NodeSHA256, RunnerSHA256: teamNativeDigest(teamCommandTestRunner), Status: "unknown"}
		return errors.Join(errTeamCommandIPCCleanupPending, write("unknown", "", last, &result, true))
	}
	for {
		if failure != nil && !launched {
			result := teamCommandTestResult{OperationID: in.OperationID, BindingDigest: in.BindingDigest, Status: "unknown"}
			return write("unknown", "", last, &result, true)
		}
		if cleanupPending && !cleanupDeadline.IsZero() && !time.Now().Before(cleanupDeadline) {
			return cleanupUnknown()
		}
		select {
		case <-operationDone:
			revoke(opCtx.Err())
		case <-cleanupExpired:
			return cleanupUnknown()
		case <-handshake.C:
			revoke(teamCommandTestError("ipc_ack_timeout"))
		case read := <-reads:
			var control teamCommandIPCControl
			if read.err != nil || decodeTeamVerificationStrict(read.raw, &control) != nil || control.Version != 1 || control.OperationKey != c.OperationKey || control.BindingDigest != c.BindingDigest {
				revoke(teamCommandTestError("ipc_control"))
				continue
			}
			if opCtx.Err() != nil {
				revoke(opCtx.Err())
			}
			switch control.Action {
			case "query":
				if control.Challenge != "" {
					revoke(teamCommandTestError("ipc_control"))
					continue
				}
				if e := write(state, waiting, last, nil, false); e != nil {
					revoke(e)
				}
			case "cancel":
				if control.Challenge != "" {
					revoke(teamCommandTestError("ipc_control"))
				} else {
					revoke(context.Canceled)
				}
			case "launch":
				if launched || state != "launch_required" || control.Challenge != waiting || waiting == "" {
					revoke(teamCommandTestError("ipc_launch"))
					continue
				}
				if opCtx.Err() != nil {
					revoke(opCtx.Err())
					continue
				}
				launched = true
				state = "running"
				waiting = ""
				stopHandshake()
				go func() {
					r, e := run(opCtx, in, opCtx.Err, func(s teamCommandTestStarted) error {
						ack := make(chan struct{})
						select {
						case starts <- teamCommandIPCStarted{s, ack}:
						case <-opCtx.Done():
							return opCtx.Err()
						}
						select {
						case <-ack:
							return opCtx.Err()
						case <-opCtx.Done():
							return opCtx.Err()
						}
					})
					finished <- teamCommandIPCResult{r, e}
				}()
			case "started_ack":
				if state != "started" || pending == nil || control.Challenge != waiting || waiting == "" {
					revoke(teamCommandTestError("ipc_started_ack"))
					continue
				}
				if opCtx.Err() != nil {
					revoke(opCtx.Err())
					continue
				}
				close(pending)
				pending = nil
				waiting = ""
				state = "running"
				stopHandshake()
			default:
				revoke(teamCommandTestError("ipc_control"))
			}
		case event := <-starts:
			last = &event.fact
			startedEvents = append(startedEvents, teamCommandIPCStartedFact(last))
			if failure != nil {
				continue
			}
			pending = event.ack
			waiting = challenge()
			state = "started"
			if waiting == "" {
				revoke(teamCommandTestError("ipc_random"))
				continue
			}
			if err = write(state, waiting, last, nil, false); err != nil {
				revoke(err)
				continue
			}
			stopHandshake()
			handshake.Reset(time.Second)
		case result := <-finished:
			cleanupPending = false
			// Receiving a native result resolves the wait, but a missing actual
			// cleanup receipt still belongs to Host reconciliation.
			for _, fact := range result.result.Cases {
				// Creation may have succeeded before the started callback (for
				// example GetProcessTimes failed). No event is not proof of no child.
				if fact.Exit.PID == 0 || fact.Exit.ActiveProcesses != 0 || !fact.NetworkRulesRemoved {
					cleanupPending = true
				}
			}
			for _, observed := range startedEvents {
				v := observed.(map[string]any)
				found := false
				for _, fact := range result.result.Cases {
					if fact.CaseID == v["case_id"] && fact.Exit.PID == v["pid"] && strconv.FormatUint(fact.ProcessCreatedAt100ns, 10) == v["process_created_at_100ns"] && fact.Exit.ActiveProcesses == 0 && fact.NetworkRulesRemoved {
						found = true
						break
					}
				}
				if !found {
					cleanupPending = true
				}
			}
			state = "completed"
			if result.err != nil || failure != nil || opCtx.Err() != nil || cleanupPending {
				state = "unknown"
				result.result.Status = "unknown"
			}
			written := write(state, "", last, &result.result, state == "unknown")
			if cleanupPending {
				return errors.Join(errTeamCommandIPCCleanupPending, written)
			}
			return written
		}
	}
}
