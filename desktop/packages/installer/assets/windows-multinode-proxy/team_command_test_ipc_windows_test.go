//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func teamCommandIPCFixture(t *testing.T, source string) teamCommandIPCPrepare {
	t.Helper()
	in := teamCommandTestFixture(t, source)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	worker, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	b := teamCommandIPCBinding{Schema: "windows-team-command-test-input/v1", OperationID: in.OperationID, OperationKey: strings.Repeat("c", 64), ServerBindingDigest: in.BindingDigest, StartID: strings.Repeat("d", 32), RegistrationID: "registered-fixture", SourcePath: in.SourcePath, SourceSHA256: in.SourceSHA256, NodeSHA256: in.NodeSHA256, RunnerSHA256: teamNativeDigest(teamCommandTestRunner), WorkerSHA256: teamNativeDigest(worker), ExpiresAtMS: in.ExpiresAt.UnixMilli(), Cases: []teamCommandIPCCase{{ID: in.Cases[0].ID, Input: in.Cases[0].Input, Expected: in.Cases[0].Expected}}}
	raw, e := json.Marshal(b)
	if e != nil {
		t.Fatal(e)
	}
	return teamCommandIPCPrepare{Version: 1, Action: "prepare", OperationKey: b.OperationKey, BindingBody: string(raw), BindingDigest: teamNativeDigest(raw), Root: in.Root, RootIdentity: in.RootIdentity, ScratchParent: in.ScratchParent, NodeExecutable: in.NodeExecutable}
}

// These fixtures test only IPC state/timing. Their process facts are synthetic
// and are not included in the six actual Node isolation/execution cases above.
func teamCommandIPCSyntheticResult(in teamCommandTestInput, s teamCommandTestStarted) teamCommandTestResult {
	return teamCommandTestResult{OperationID: in.OperationID, BindingDigest: in.BindingDigest, Status: "pass", Cases: []teamCommandTestCaseFact{{CaseID: s.CaseID, ProcessCreatedAt100ns: s.ProcessCreatedAt100ns, Status: "pass", NetworkRulesRemoved: true, Exit: teamRuntimePipeExit{PID: s.PID}}}}
}

func teamCommandIPCTestRead(t *testing.T, reader *bufio.Reader) map[string]json.RawMessage {
	t.Helper()
	raw, e := readTeamImageLine(reader, 600*1024)
	if e != nil {
		t.Fatal(e)
	}
	var f map[string]json.RawMessage
	if e = json.Unmarshal(raw, &f); e != nil {
		t.Fatal(e)
	}
	return f
}
func teamCommandIPCTestString(f map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(f[key], &s)
	return s
}
func teamCommandIPCTestSend(t *testing.T, enc *json.Encoder, c teamCommandIPCPrepare, action, challenge string) {
	t.Helper()
	if e := enc.Encode(teamCommandIPCControl{Version: 1, Action: action, OperationKey: c.OperationKey, BindingDigest: c.BindingDigest, Challenge: challenge}); e != nil {
		t.Fatal(e)
	}
}

func TestTeamCommandTestIPCSyntheticStopping(t *testing.T) {
	for _, mode := range []string{"cancel_then_cleanup", "parent_cancel_then_cleanup", "cleanup_deadline"} {
		t.Run(mode, func(t *testing.T) {
			c := teamCommandIPCFixture(t, "exports.run=input=>input;")
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			parent, cancelParent := context.WithCancel(ctx)
			defer cancelParent()
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			defer inW.Close()
			defer outR.Close()
			context.AfterFunc(ctx, func() { inR.Close(); outR.Close(); outW.Close() })
			release, runnerDone := make(chan struct{}), make(chan struct{})
			run := func(ctx context.Context, in teamCommandTestInput, _ func() error, started func(teamCommandTestStarted) error) (teamCommandTestResult, error) {
				defer close(runnerDone)
				s := teamCommandTestStarted{OperationID: in.OperationID, CaseID: in.Cases[0].ID, PID: 4242, ProcessCreatedAt100ns: 123456, SID: "synthetic", FilterIDs: [4]uint64{1, 2, 3, 4}}
				e := started(s)
				if e == nil {
					<-ctx.Done()
					e = ctx.Err()
				}
				<-release
				return teamCommandIPCSyntheticResult(in, s), e
			}
			done := make(chan error, 1)
			go func() { done <- runTeamCommandTestIPCWithRunner(parent, inR, outW, run); outW.Close() }()
			enc := json.NewEncoder(inW)
			if e := enc.Encode(c); e != nil {
				t.Fatal(e)
			}
			r := bufio.NewReader(outR)
			launch := teamCommandIPCTestRead(t, r)
			teamCommandIPCTestSend(t, enc, c, "launch", teamCommandIPCTestString(launch, "challenge"))
			started := teamCommandIPCTestRead(t, r)
			teamCommandIPCTestSend(t, enc, c, "started_ack", teamCommandIPCTestString(started, "challenge"))
			if mode == "parent_cancel_then_cleanup" {
				cancelParent()
			} else {
				teamCommandIPCTestSend(t, enc, c, "cancel", "")
			}
			teamCommandIPCTestSend(t, enc, c, "query", "")
			q := teamCommandIPCTestRead(t, r)
			// A parent cancellation can race this first queued query. Query again
			// after observing it locally; no execution/cleanup timer is renewed.
			if teamCommandIPCTestString(q, "state") == "running" {
				teamCommandIPCTestSend(t, enc, c, "query", "")
				q = teamCommandIPCTestRead(t, r)
			}
			if teamCommandIPCTestString(q, "state") != "stopping" || string(q["cleanup_pending"]) != "true" || string(q["started"]) == "null" {
				t.Fatalf("stopping query lost: %s", q)
			}
			deadline := string(q["cleanup_deadline_ms"])
			teamCommandIPCTestSend(t, enc, c, "cancel", "")
			teamCommandIPCTestSend(t, enc, c, "query", "")
			again := teamCommandIPCTestRead(t, r)
			if teamCommandIPCTestString(again, "state") != "stopping" || string(again["cleanup_deadline_ms"]) != deadline {
				t.Fatal("cleanup deadline renewed")
			}
			if mode != "cleanup_deadline" {
				close(release)
			}
			final := teamCommandIPCTestRead(t, r)
			if teamCommandIPCTestString(final, "state") != "unknown" {
				t.Fatal("cancel promoted to completed")
			}
			e := <-done
			if mode == "cleanup_deadline" {
				close(release)
				if !errors.Is(e, errTeamCommandIPCCleanupPending) || string(final["cleanup_pending"]) != "true" || teamCommandIPCTestString(final, "error_code") != errTeamCommandIPCCleanupPending.Error() {
					t.Fatalf("cleanup timeout not pending: %s err=%v", final, e)
				}
				var result struct {
					Cases []json.RawMessage `json:"cases"`
				}
				json.Unmarshal(final["result"], &result)
				if len(result.Cases) != 0 || string(final["started_events"]) == "[]" {
					t.Fatal("fabricated cleanup or lost partial starts")
				}
			} else if e != nil || string(final["cleanup_pending"]) != "false" {
				t.Fatalf("observed fixture cleanup lost: %s err=%v", final, e)
			}
			<-runnerDone
		})
	}
}

type teamCommandIPCSlowStartedWriter struct{ io.WriteCloser }

func (w teamCommandIPCSlowStartedWriter) Write(raw []byte) (int, error) {
	if strings.Contains(string(raw), `"state":"started"`) {
		time.Sleep(600 * time.Millisecond)
	}
	return w.WriteCloser.Write(raw)
}

func TestTeamCommandTestIPCSyntheticACKWindowAfterWrite(t *testing.T) {
	c := teamCommandIPCFixture(t, "exports.run=input=>input;")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()
	context.AfterFunc(ctx, func() { inR.Close(); outR.Close(); outW.Close() })
	run := func(_ context.Context, in teamCommandTestInput, _ func() error, started func(teamCommandTestStarted) error) (teamCommandTestResult, error) {
		s := teamCommandTestStarted{OperationID: in.OperationID, CaseID: in.Cases[0].ID, PID: 4242, ProcessCreatedAt100ns: 123456}
		e := started(s)
		return teamCommandIPCSyntheticResult(in, s), e
	}
	done := make(chan error, 1)
	go func() {
		done <- runTeamCommandTestIPCWithRunner(ctx, inR, teamCommandIPCSlowStartedWriter{outW}, run)
		outW.Close()
	}()
	enc := json.NewEncoder(inW)
	if e := enc.Encode(c); e != nil {
		t.Fatal(e)
	}
	r := bufio.NewReader(outR)
	launch := teamCommandIPCTestRead(t, r)
	teamCommandIPCTestSend(t, enc, c, "launch", teamCommandIPCTestString(launch, "challenge"))
	started := teamCommandIPCTestRead(t, r)
	if teamCommandIPCTestString(started, "state") != "started" {
		t.Fatal("missing synthetic start")
	}
	// Combined write and persistence delay exceeds the former callback timer,
	// but the actual ACK arrives within one second of the complete frame.
	time.Sleep(600 * time.Millisecond)
	teamCommandIPCTestSend(t, enc, c, "started_ack", teamCommandIPCTestString(started, "challenge"))
	final := teamCommandIPCTestRead(t, r)
	if teamCommandIPCTestString(final, "state") != "completed" || string(final["cleanup_pending"]) != "false" {
		t.Fatalf("write shortened ACK window: %s", final)
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

func TestTeamCommandTestIPCSyntheticMissingCleanupReceipt(t *testing.T) {
	c := teamCommandIPCFixture(t, "exports.run=input=>input;")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()
	context.AfterFunc(ctx, func() { inR.Close(); outR.Close(); outW.Close() })
	run := func(_ context.Context, in teamCommandTestInput, _ func() error, _ func(teamCommandTestStarted) error) (teamCommandTestResult, error) {
		return teamCommandTestResult{OperationID: in.OperationID, Status: "unknown", Cases: []teamCommandTestCaseFact{{CaseID: in.Cases[0].ID, Status: "unknown"}}}, errors.New("synthetic process identity/cleanup failure before started callback")
	}
	done := make(chan error, 1)
	go func() { done <- runTeamCommandTestIPCWithRunner(ctx, inR, outW, run); outW.Close() }()
	enc := json.NewEncoder(inW)
	if e := enc.Encode(c); e != nil {
		t.Fatal(e)
	}
	r := bufio.NewReader(outR)
	launch := teamCommandIPCTestRead(t, r)
	teamCommandIPCTestSend(t, enc, c, "launch", teamCommandIPCTestString(launch, "challenge"))
	final := teamCommandIPCTestRead(t, r)
	if teamCommandIPCTestString(final, "state") != "unknown" || string(final["cleanup_pending"]) != "true" || string(final["started"]) != "null" {
		t.Fatalf("missing start became cleanup proof: %s", final)
	}
	if e := <-done; !errors.Is(e, errTeamCommandIPCCleanupPending) {
		t.Fatal(e)
	}
}

func TestTeamCommandTestIPC(t *testing.T) {
	for _, mode := range []string{"correct", "incorrect", "cancel_before_launch", "missing_started_ack", "eof_after_started", "duplicate_launch"} {
		t.Run(mode, func(t *testing.T) {
			source := "exports.run=input=>({n:input.n+1,text:'中文'+input.text});"
			if mode == "incorrect" {
				source = "exports.run=input=>false;"
			}
			c := teamCommandIPCFixture(t, source)
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			defer inW.Close()
			defer outR.Close()
			context.AfterFunc(ctx, func() { inR.Close(); outR.Close(); outW.Close() })
			done := make(chan error, 1)
			go func() { done <- runTeamCommandTestIPC(ctx, inR, outW); outW.Close() }()
			enc := json.NewEncoder(inW)
			if e := enc.Encode(c); e != nil {
				t.Fatal(e)
			}
			r := bufio.NewReader(outR)
			read := func() map[string]json.RawMessage {
				t.Helper()
				raw, e := readTeamImageLine(r, 600*1024)
				if e != nil {
					t.Fatal(e)
				}
				var f map[string]json.RawMessage
				if e = json.Unmarshal(raw, &f); e != nil {
					t.Fatal(e)
				}
				return f
			}
			str := func(f map[string]json.RawMessage, k string) string {
				var s string
				_ = json.Unmarshal(f[k], &s)
				return s
			}
			control := func(action, challenge string) {
				t.Helper()
				e := enc.Encode(teamCommandIPCControl{Version: 1, Action: action, OperationKey: c.OperationKey, BindingDigest: c.BindingDigest, Challenge: challenge})
				if e != nil {
					t.Fatal(e)
				}
			}
			first := read()
			if str(first, "state") != "launch_required" {
				t.Fatal("no durable launch handshake")
			}
			control("query", "")
			q := read()
			if str(q, "state") != "launch_required" || string(q["started"]) != "null" {
				t.Fatal("query invented process")
			}
			if mode == "cancel_before_launch" {
				control("cancel", "")
			} else {
				control("launch", str(first, "challenge"))
			}
			var final map[string]json.RawMessage
			started := 0
			for {
				f := read()
				state := str(f, "state")
				if state == "completed" || state == "unknown" {
					final = f
					break
				}
				if state != "started" {
					t.Fatalf("unexpected event %s", state)
				}
				started++
				var fact struct {
					PID     uint32   `json:"pid"`
					Created string   `json:"process_created_at_100ns"`
					Filters []string `json:"filter_ids"`
				}
				if json.Unmarshal(f["started"], &fact) != nil || fact.PID == 0 || fact.Created == "" || len(fact.Filters) != 4 {
					t.Fatal("missing actual start")
				}
				t.Logf("mode=%s actual PID=%d created=%s", mode, fact.PID, fact.Created)
				switch mode {
				case "missing_started_ack":
				case "eof_after_started":
					inW.Close()
				case "duplicate_launch":
					control("launch", str(first, "challenge"))
				default:
					control("started_ack", str(f, "challenge"))
				}
			}
			var result struct {
				Status string `json:"status"`
				Cases  []struct {
					ReplyKind string `json:"reply_kind"`
					Exit      struct {
						PID     uint32 `json:"pid"`
						Active  uint32 `json:"active_processes"`
						Removed bool   `json:"network_rules_removed"`
					} `json:"exit"`
				} `json:"cases"`
			}
			if e := json.Unmarshal(final["result"], &result); e != nil {
				t.Fatal(e)
			}
			if mode == "correct" || mode == "incorrect" {
				want := "pass"
				if mode == "incorrect" {
					want = "fail"
				}
				if str(final, "state") != "completed" || result.Status != want || len(result.Cases) != 1 || result.Cases[0].ReplyKind != "value" {
					t.Fatalf("bad result %s", final["result"])
				}
			} else if str(final, "state") != "unknown" || result.Status != "unknown" {
				t.Fatalf("failure promoted: %s", final["result"])
			}
			if mode == "cancel_before_launch" {
				if started != 0 || len(result.Cases) != 0 {
					t.Fatal("unclaimed process launched")
				}
			} else {
				if started != 1 || len(result.Cases) != 1 || result.Cases[0].Exit.PID == 0 || result.Cases[0].Exit.Active != 0 || !result.Cases[0].Exit.Removed {
					t.Fatalf("missing cleanup facts: %s", final["result"])
				}
			}
			if mode == "missing_started_ack" && result.Cases[0].ReplyKind != "" {
				t.Fatal("source executed before durable started ACK")
			}
			if e := <-done; e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestTeamCommandTestIPCRejectsChangedProjection(t *testing.T) {
	c := teamCommandIPCFixture(t, "exports.run=input=>input;")
	for _, mode := range []string{"binding_digest", "runner_sha", "worker_sha", "unknown_field", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			copy := c
			switch mode {
			case "binding_digest":
				copy.BindingDigest = strings.Repeat("f", 64)
			case "runner_sha", "worker_sha":
				var b teamCommandIPCBinding
				json.Unmarshal([]byte(copy.BindingBody), &b)
				if mode == "runner_sha" {
					b.RunnerSHA256 = strings.Repeat("e", 64)
				} else {
					b.WorkerSHA256 = strings.Repeat("e", 64)
				}
				raw, _ := json.Marshal(b)
				copy.BindingBody = string(raw)
				copy.BindingDigest = teamNativeDigest(raw)
			}
			raw, _ := json.Marshal(copy)
			if mode == "unknown_field" {
				raw = append([]byte(`{"argv":[],`), raw[1:]...)
			}
			if mode == "duplicate" {
				raw = append([]byte(`{"version":1,`), raw[1:]...)
			}
			if _, _, e := teamCommandIPCParse(raw); e == nil {
				t.Fatal("changed projection accepted")
			}
		})
	}
}
