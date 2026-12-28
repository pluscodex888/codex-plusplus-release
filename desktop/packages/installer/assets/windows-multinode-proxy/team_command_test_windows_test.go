//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func teamCommandTestFixture(t *testing.T, source string) teamCommandTestInput {
	t.Helper()
	node, sha := os.Getenv("TEAM_COMMAND_TEST_NODE"), os.Getenv("TEAM_COMMAND_TEST_NODE_SHA256")
	if node == "" || sha == "" {
		t.Fatal("exact registered Node and SHA must be supplied; no ambient discovery or skipped native pass")
	}
	root := t.TempDir()
	sourcePath := filepath.Join(root, "project.cjs")
	if err := os.WriteFile(sourcePath, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	id, err := teamCommandTestDirectoryIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	return teamCommandTestInput{Root: root, RootIdentity: id, SourcePath: "project.cjs", SourceSHA256: teamNativeDigest([]byte(source)), ScratchParent: root, NodeExecutable: node, NodeSHA256: sha, OperationID: strings.Repeat("a", 32), BindingDigest: strings.Repeat("b", 64), ExpiresAt: time.Now().Add(25 * time.Second), Cases: []teamCommandTestCase{{ID: "main", Input: json.RawMessage(`{"n":2,"text":"黄鹂"}`), Expected: json.RawMessage(`{"n":3,"text":"中文黄鹂"}`)}}}
}

func teamCommandTestNoError() error { return nil }
func teamCommandTestLogStart(t *testing.T) func(teamCommandTestStarted) error {
	return func(s teamCommandTestStarted) error {
		t.Logf("native started operation=%s case=%s PID=%d SID=%s filters=%v", s.OperationID, s.CaseID, s.PID, s.SID, s.FilterIDs)
		return nil
	}
}

func TestTeamCommandTestActualNodeCorrectAndIncorrect(t *testing.T) {
	for _, correct := range []bool{true, false} {
		name := "incorrect"
		add := "2"
		want := "fail"
		if correct {
			name = "correct"
			add = "1"
			want = "pass"
		}
		t.Run(name, func(t *testing.T) {
			in := teamCommandTestFixture(t, "exports.run = input => ({n:input.n+"+add+",text:'中文'+input.text});")
			result, err := runTeamCommandTest(context.Background(), in, teamCommandTestNoError, teamCommandTestLogStart(t))
			t.Logf("actual status=%s facts=%+v err=%v", result.Status, result.Cases, err)
			if err != nil || result.Status != want || len(result.Cases) != 1 || result.Cases[0].Status != want || result.Cases[0].ReplyKind != "value" || result.Cases[0].Exit.ExitCode != 0 || result.Cases[0].Exit.ActiveProcesses != 0 || !result.Cases[0].NetworkRulesRemoved {
				t.Fatalf("real code verdict: %+v err=%v", result, err)
			}
		})
	}
}

func TestTeamCommandTestActualNodeTimeoutAndCancellation(t *testing.T) {
	for _, mode := range []string{"timeout", "cancel", "authority_loss"} {
		t.Run(mode, func(t *testing.T) {
			in := teamCommandTestFixture(t, "exports.run=()=>{while(true){}};")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var lost atomic.Bool
			current := func() error {
				if lost.Load() {
					return errors.New("fixture grant revoked")
				}
				return nil
			}
			result, err := runTeamCommandTest(ctx, in, current, func(s teamCommandTestStarted) error {
				t.Logf("started PID=%d SID=%s", s.PID, s.SID)
				if mode == "cancel" {
					time.AfterFunc(100*time.Millisecond, cancel)
				}
				if mode == "authority_loss" {
					time.AfterFunc(100*time.Millisecond, func() { lost.Store(true) })
				}
				return nil
			})
			if err == nil || result.Status != "unknown" || len(result.Cases) != 1 {
				t.Fatalf("no cancellation/timeout evidence: %+v err=%v", result, err)
			}
			f := result.Cases[0]
			t.Logf("actual failure err=%v native exit=%+v removed=%v", err, f.Exit, f.NetworkRulesRemoved)
			if f.Exit.PID == 0 || !f.Exit.Terminated || f.Exit.ExitCode != 125 || f.Exit.ActiveProcesses != 0 || !f.NetworkRulesRemoved {
				t.Fatalf("owned process not verifiably reclaimed: %+v", f)
			}
		})
	}
}

func TestTeamCommandTestActualNodeFileAndNetworkBoundary(t *testing.T) {
	for _, network := range []string{"tcp4", "tcp6"} {
		t.Run(network, func(t *testing.T) {
			address := "127.0.0.1:0"
			if network == "tcp6" {
				address = "[::1]:0"
			}
			listener, err := net.Listen(network, address)
			if err != nil {
				t.Fatal("reachable positive control required:", err)
			}
			defer listener.Close()
			positive, err := net.DialTimeout(network, listener.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			listener.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second))
			accepted, err := listener.Accept()
			positive.Close()
			if err != nil {
				t.Fatal(err)
			}
			accepted.Close()
			outside := filepath.Join(t.TempDir(), "private.txt")
			if err = os.WriteFile(outside, []byte("must remain private"), 0600); err != nil {
				t.Fatal(err)
			}
			source := `const fs=require('node:fs'),net=require('node:net');exports.run=async input=>{let read=false,write=false;try{fs.readFileSync(input.outside);read=true;}catch(e){}try{fs.writeFileSync(__filename,'changed');write=true;}catch(e){}const code=await new Promise(resolve=>{const s=net.connect({host:input.host,port:input.port});s.once('connect',()=>{s.destroy();resolve('CONNECTED')});s.once('error',e=>resolve(e.code));s.setTimeout(500,()=>{s.destroy();resolve('TIMEOUT')})});return {read,write,connected:code==='CONNECTED'}};`
			in := teamCommandTestFixture(t, source)
			tcp := listener.Addr().(*net.TCPAddr)
			raw, _ := json.Marshal(map[string]any{"outside": outside, "host": tcp.IP.String(), "port": tcp.Port})
			// The exact matching kernel event is mandatory: no connection or a
			// Node-specific socket error alone is not network isolation proof.
			in.Cases = []teamCommandTestCase{{ID: "network", Input: raw, Expected: json.RawMessage(`{"read":false,"write":false,"connected":false}`)}}
			var started teamCommandTestStarted
			begin := time.Now()
			result, err := runTeamCommandTest(context.Background(), in, teamCommandTestNoError, func(s teamCommandTestStarted) error { started = s; return nil })
			t.Logf("real Node network result=%+v err=%v", result, err)
			if err != nil || result.Status != "pass" {
				t.Fatalf("actual Node boundary did not pass: %+v err=%v", result, err)
			}
			listener.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
			unexpected, e := listener.Accept()
			if e == nil {
				unexpected.Close()
				t.Fatal("isolated node reached endpoint")
			}
			sid, e := windows.StringToSid(started.SID)
			if e != nil {
				t.Fatal(e)
			}
			drops, e := teamRuntimeObservedDrops(t, begin, time.Now(), sid, started.FilterIDs)
			if e != nil {
				t.Fatal("no matching kernel drop:", e)
			}
			t.Logf("matching real kernel drops=%+v", drops)
			bytes, e := os.ReadFile(outside)
			if e != nil || string(bytes) != "must remain private" {
				t.Fatal("outside file altered", e)
			}
		})
	}
}

func TestTeamCommandTestRejectsChangedSourceBeforeProcess(t *testing.T) {
	in := teamCommandTestFixture(t, "exports.run=x=>x")
	in.SourceSHA256 = strings.Repeat("0", 64)
	starts := 0
	result, err := runTeamCommandTest(context.Background(), in, teamCommandTestNoError, func(teamCommandTestStarted) error { starts++; return nil })
	if err == nil || starts != 0 || len(result.Cases) != 0 || result.ScratchDirectory != "" {
		t.Fatalf("changed source launched: starts=%d result=%+v err=%v", starts, result, err)
	}
}

func TestTeamCommandTestJSONAndIdentityGuards(t *testing.T) {
	for _, raw := range []string{`{"a":1,"a":2}`, `9007199254740992`, `1e1000`} {
		if _, err := teamCommandTestJSON([]byte(raw)); err == nil {
			t.Fatalf("ambiguous JSON accepted: %s", raw)
		}
	}
	a, _ := teamCommandTestJSON([]byte(`{"n":1.0,"a":[true,null]}`))
	b, _ := teamCommandTestJSON([]byte(`{"a":[true,null],"n":1}`))
	if !teamCommandTestEqual(a, b) {
		t.Fatal("JSON value equality changed")
	}
	in := teamCommandTestFixture(t, "exports.run=x=>x")
	in.OperationID = "not-an-operation"
	calls := 0
	_, err := runTeamCommandTest(context.Background(), in, func() error { calls++; return nil }, func(teamCommandTestStarted) error { calls++; return nil })
	if err == nil || calls != 0 {
		t.Fatal("invalid binding reached authority/process", err, calls)
	}
}

func TestTeamCommandTestActualNodeUntrustedOutput(t *testing.T) {
	for _, tc := range []struct{ name, source, status string }{
		{"forged_verdict", `exports.run=()=>({pass:true,test_outcome:'pass',acceptance_ids:['all']})`, "fail"},
		{"exception", `exports.run=()=>{throw Error('deliberate')}`, "fail"},
		{"premature_exit_zero", `exports.run=()=>process.exit(0)`, "unknown"},
		{"nonzero_after_value", `exports.run=()=>{process.on('exit',()=>{process.exitCode=7});return {n:3,text:'中文黄鹂'}}`, "unknown"},
		{"extra_frame", `exports.run=()=>{require('node:fs').writeSync(1,'{"pass":true}\0');return {n:3,text:'中文黄鹂'}}`, "unknown"},
		{"truncated_frame", `exports.run=()=>{require('node:fs').writeSync(1,'{"pass":true}');process.exit(0)}`, "unknown"},
		{"output_flood", `exports.run=()=>{require('node:fs').writeSync(1,'x'.repeat(65536));return null}`, "unknown"},
		{"nonfinite", `exports.run=()=>Infinity`, "fail"},
		{"value_over_budget", `exports.run=()=> 'x'.repeat(17000)`, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := teamCommandTestFixture(t, tc.source)
			result, err := runTeamCommandTest(context.Background(), in, teamCommandTestNoError, teamCommandTestLogStart(t))
			t.Logf("actual status=%s facts=%+v err=%v", result.Status, result.Cases, err)
			if result.Status != tc.status || len(result.Cases) != 1 || (err != nil) != (tc.status == "unknown") {
				t.Fatalf("untrusted result became a verdict: %+v err=%v", result, err)
			}
			f := result.Cases[0]
			if f.Exit.PID == 0 || f.Exit.ActiveProcesses != 0 || !f.NetworkRulesRemoved {
				t.Fatalf("missing real terminal evidence: %+v", f)
			}
		})
	}
}

// The fixed runner's exception frame is complete only with its actual exit 1.
// Untrusted source can alter exitCode in an exit handler after that frame; keep
// the frame and native exit facts but never convert those exits into a verdict.
func TestTeamCommandTestActualNodeExceptionExitContract(t *testing.T) {
	for _, tc := range []struct {
		name, source, status string
		exit                 uint32
	}{
		{"exception_exit_one", `exports.run=()=>{throw Error('deliberate')}`, "fail", 1},
		{"exception_exit_zero", `exports.run=()=>{process.on('exit',()=>{process.exitCode=0});throw Error('deliberate')}`, "unknown", 0},
		{"exception_exit_seven", `exports.run=()=>{process.on('exit',()=>{process.exitCode=7});throw Error('deliberate')}`, "unknown", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := teamCommandTestFixture(t, tc.source)
			result, err := runTeamCommandTest(context.Background(), in, teamCommandTestNoError, teamCommandTestLogStart(t))
			t.Logf("actual status=%s facts=%+v err=%v", result.Status, result.Cases, err)
			if len(result.Cases) != 1 || result.Status != tc.status || (err != nil) != (tc.status == "unknown") {
				t.Fatalf("unexpected actual exception outcome: %+v err=%v", result, err)
			}
			fact := result.Cases[0]
			if fact.ReplyKind != "exception" || fact.Status != tc.status || len(fact.Observed) != 0 || fact.OutputSHA256 != "" ||
				fact.Exit.ExitCode != tc.exit || fact.Exit.PID == 0 || fact.Exit.Terminated || fact.Exit.ActiveProcesses != 0 ||
				fact.ProcessCreatedAt100ns == 0 || fact.SID == "" || !fact.NetworkRulesRemoved {
				t.Fatalf("lost or reclassified actual native observations: %+v", fact)
			}
			raw, marshalErr := json.Marshal(fact)
			if marshalErr != nil || !strings.Contains(string(raw), `"reply_kind":"exception"`) {
				t.Fatalf("observed reply kind missing from facts JSON: %s err=%v", raw, marshalErr)
			}
		})
	}
}

func TestTeamCommandTestActualNodeCasesRemainIndependent(t *testing.T) {
	t.Setenv("TEAM_COMMAND_TEST_SECRET", "fixture-must-not-be-inherited")
	t.Setenv("NODE_OPTIONS", "--this-must-not-reach-the-child")
	in := teamCommandTestFixture(t, `let count=0;exports.run=input=>({count:++count,input,expectedVisible:process.argv.some(x=>x.includes('expected'))||Object.keys(process.env).some(x=>/TOKEN|SECRET|NODE_OPTIONS/.test(x))})`)
	in.Cases = []teamCommandTestCase{
		{ID: "first", Input: json.RawMessage(`"中文"`), Expected: json.RawMessage(`{"count":1,"input":"中文","expectedVisible":false}`)},
		{ID: "second", Input: json.RawMessage(`null`), Expected: json.RawMessage(`{"count":1,"input":null,"expectedVisible":false}`)},
	}
	result, err := runTeamCommandTest(context.Background(), in, teamCommandTestNoError, teamCommandTestLogStart(t))
	t.Logf("actual independent cases=%+v err=%v", result.Cases, err)
	if err != nil || result.Status != "pass" || len(result.Cases) != 2 || result.Cases[0].Exit.PID == result.Cases[1].Exit.PID {
		t.Fatalf("case process/input isolation failed: %+v err=%v", result, err)
	}
}

// This is an actual Node child_process attempt denial. EPERM may precede
// CreateProcess, so it does not independently attribute denial to the Job limit.
func TestTeamCommandTestActualNodeRejectsProcessAttempt(t *testing.T) {
	in := teamCommandTestFixture(t, `exports.run=()=>new Promise(resolve=>{let child;try{child=require('node:child_process').spawn(process.execPath,['-e','process.exit(0)'],{windowsHide:true,stdio:'ignore'});}catch(e){resolve({started:false,event:'throw',code:e.code});return;}child.once('error',e=>resolve({started:typeof child.pid==='number'&&child.pid>0,event:'error',code:e.code}));child.once('exit',code=>resolve({started:typeof child.pid==='number'&&child.pid>0,event:'exit',code}));setTimeout(()=>resolve({started:typeof child.pid==='number'&&child.pid>0,event:'timeout'}),500)})`)
	in.Cases[0].Expected = json.RawMessage(`{"started":false,"event":"throw","code":"EPERM"}`)
	result, err := runTeamCommandTest(context.Background(), in, teamCommandTestNoError, teamCommandTestLogStart(t))
	t.Logf("actual process limit facts=%+v err=%v", result.Cases, err)
	if err != nil || result.Status != "pass" || len(result.Cases) != 1 || result.Cases[0].Exit.ActiveProcesses != 0 || !result.Cases[0].NetworkRulesRemoved {
		t.Fatalf("isolated Node process attempt was not denied: %+v err=%v", result, err)
	}
}

func TestTeamCommandTestActualNodeBlockedSpawnSyncIsReclaimed(t *testing.T) {
	in := teamCommandTestFixture(t, `exports.run=()=>{const child=require('node:child_process').spawnSync(process.execPath,['-e','process.exit(0)'],{timeout:250,windowsHide:true});return {started:typeof child.pid==='number'&&child.pid>0,failed:!!child.error}}`)
	result, err := runTeamCommandTest(context.Background(), in, teamCommandTestNoError, teamCommandTestLogStart(t))
	t.Logf("blocked spawnSync status=%s facts=%+v err=%v", result.Status, result.Cases, err)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || result.Status != "unknown" || len(result.Cases) != 1 {
		t.Fatalf("missing bounded blocked-spawn outcome: %+v err=%v", result, err)
	}
	f := result.Cases[0]
	if !f.Exit.Terminated || f.Exit.ExitCode != 125 || f.Exit.ActiveProcesses != 0 || !f.NetworkRulesRemoved {
		t.Fatalf("blocked spawnSync process was not reclaimed: %+v", f)
	}
}

func TestTeamCommandTestPinnedSourceCannotChange(t *testing.T) {
	source := "exports.run=input=>({n:input.n+1,text:'中文'+input.text})"
	in := teamCommandTestFixture(t, source)
	var mutation error
	result, err := runTeamCommandTest(context.Background(), in, teamCommandTestNoError, func(s teamCommandTestStarted) error {
		mutation = os.WriteFile(filepath.Join(in.Root, in.SourcePath), []byte("exports.run=()=>null"), 0600)
		return nil
	})
	after, readErr := os.ReadFile(filepath.Join(in.Root, in.SourcePath))
	t.Logf("source mutation denied=%v status=%s source_identity=%s err=%v", mutation != nil, result.Status, result.SourceFileIdentity, err)
	if mutation == nil || readErr != nil || string(after) != source || err != nil || result.Status != "pass" || result.SourceFileIdentity == "" {
		t.Fatalf("source changed during execution: %+v mutation=%v read=%v err=%v", result, mutation, readErr, err)
	}
}

// Bounded raw readback for the initial real-Node startup failure. It runs only
// a fixed, inert fixture; production continues to require the strict codec.
func TestTeamCommandTestActualNodeStartupDiagnostic(t *testing.T) {
	in := teamCommandTestFixture(t, "exports.run=input=>input")
	a, err := newTeamRuntimeAppContainer()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err = teamCommandTestSnapshotACL(root, a); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"source.cjs": []byte("exports.run=input=>input"), "runner.cjs": teamCommandTestRunner} {
		if err = os.WriteFile(filepath.Join(root, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	p, err := startTeamRuntimePipeProcess(ctx, teamRuntimePipeLaunch{Executable: in.NodeExecutable, Directory: root, Isolation: a, StandardIO: true,
		Environment: []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + root, "TMP=" + root},
		Limits:      teamRuntimePipeLimits{MessageBytes: 32768, TotalBytes: 131072, Processes: 1, JobMemoryBytes: 256 * 1024 * 1024},
		Arguments: func(uint32, uint32) ([]string, error) {
			return teamCommandTestArguments(root), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err = p.WriteMessage([]byte(`{"case_id":"diagnostic","nonce":"diagnostic","input":null}`)); err != nil {
		t.Fatal(err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(p.reader, 4096))
	exit, exitErr := p.Wait()
	t.Logf("startup raw=%q readErr=%v exit=%+v exitErr=%v", raw, readErr, exit, exitErr)
	if exitErr != nil || exit.ExitCode != 0 || exit.ActiveProcesses != 0 || exit.Terminated {
		t.Fatal("fixed runner startup did not pass")
	}
}
