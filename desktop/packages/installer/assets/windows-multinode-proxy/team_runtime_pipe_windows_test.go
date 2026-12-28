//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only this test executable is launched. No installed browser or user profile
// participates in the pipe/Job tests.
func TestTeamRuntimePipeChild(t *testing.T) {
	var args []string
	for i, arg := range os.Args {
		if arg == "--team-runtime-pipe-test" {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		return
	}
	if args[0] == "descendant" {
		for {
			time.Sleep(time.Hour)
		}
	}
	if len(args) != 4 {
		os.Exit(11)
	}
	read, err := strconv.ParseUint(args[1], 10, 32)
	if err != nil {
		os.Exit(12)
	}
	write, err := strconv.ParseUint(args[2], 10, 32)
	if err != nil {
		os.Exit(13)
	}
	for _, handle := range []windows.Handle{windows.Handle(read), windows.Handle(write)} {
		kind, err := windows.GetFileType(handle)
		if err != nil || kind != windows.FILE_TYPE_PIPE {
			os.Exit(14)
		}
	}
	reader := os.NewFile(uintptr(read), "child-read")
	writer := os.NewFile(uintptr(write), "child-write")
	codec, err := newTeamRuntimePipeCodec(reader, writer, teamRuntimeTestLimits(), func() {})
	if err != nil {
		os.Exit(15)
	}
	if args[3] != "0" {
		sentinel, _ := strconv.ParseUint(args[3], 10, 64)
		windows.SetEvent(windows.Handle(sentinel))
	}
	if os.Getenv("TEAM_RUNTIME_AMBIENT_SECRET") != "" {
		os.Exit(16)
	}
	if args[0] == "tree" {
		exe, _ := os.Executable()
		child := exec.Command(exe, "-test.run=^TestTeamRuntimePipeChild$", "--", "--team-runtime-pipe-test", "descendant")
		child.Env = os.Environ()
		child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if child.Start() != nil {
			os.Exit(17)
		}
		pid, _ := json.Marshal(map[string]int{"pid": child.Process.Pid})
		if codec.WriteMessage(pid) != nil {
			os.Exit(18)
		}
		if _, err = codec.ReadMessage(); err != nil {
			os.Exit(19)
		}
		os.Exit(0)
	}
	if args[0] == "diagnostic" {
		if _, err = os.Stderr.WriteString("owned child diagnostic\n"); err != nil {
			os.Exit(23)
		}
	}
	if codec.WriteMessage([]byte(`{"ready":true}`)) != nil {
		os.Exit(20)
	}
	if args[0] == "input-eof" {
		var one [1]byte
		if n, err := reader.Read(one[:]); n != 0 || err != io.EOF {
			os.Exit(24)
		}
		if codec.WriteMessage([]byte(`{"input_eof":true}`)) != nil {
			os.Exit(25)
		}
		os.Exit(0)
	}
	for {
		raw, err := codec.ReadMessage()
		if err != nil {
			os.Exit(21)
		}
		if codec.WriteMessage(raw) != nil {
			os.Exit(22)
		}
		if string(raw) == `{"quit":true}` {
			os.Exit(0)
		}
	}
}

func teamRuntimeTestLaunch(t *testing.T, mode string, sentinel windows.Handle) (teamRuntimePipeLaunch, context.Context, context.CancelFunc) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return teamRuntimePipeLaunch{Executable: filepath.Clean(exe), Directory: t.TempDir(),
		Environment: []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + os.TempDir(), "TMP=" + os.TempDir()}, Limits: teamRuntimeTestLimits(),
		Arguments: func(read, write uint32) ([]string, error) {
			return []string{"-test.run=^TestTeamRuntimePipeChild$", "--", "--team-runtime-pipe-test", mode, strconv.FormatUint(uint64(read), 10), strconv.FormatUint(uint64(write), 10), strconv.FormatUint(uint64(sentinel), 10)}, nil
		}}, ctx, cancel
}

func teamRuntimeReadReady(t *testing.T, p *teamRuntimePipeProcess) {
	t.Helper()
	raw, err := p.ReadMessage()
	if err != nil || string(raw) != `{"ready":true}` {
		t.Fatalf("helper readiness: %s %v", raw, err)
	}
}

func TestTeamRuntimePipeDiagnosticDoesNotReplaceProtocol(t *testing.T) {
	spec, ctx, _ := teamRuntimeTestLaunch(t, "diagnostic", 0)
	name := filepath.Join(spec.Directory, "diagnostic.log")
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	spec.Diagnostic = file
	p, err := startTeamRuntimePipeProcess(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	teamRuntimeReadReady(t, p)
	if err = p.WriteMessage([]byte(`{"quit":true}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := p.ReadMessage()
	if err != nil || string(raw) != `{"quit":true}` {
		t.Fatalf("diagnostic corrupted protocol: %s %v", raw, err)
	}
	exit, err := p.Wait()
	if err != nil || exit.ExitCode != 0 || exit.ActiveProcesses != 0 {
		t.Fatalf("diagnostic child cleanup: %+v %v", exit, err)
	}
	// Child lifetime does not take ownership of the caller's original handle.
	if _, err = file.WriteString("parent retained handle\n"); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(name)
	if err != nil || string(text) != "owned child diagnostic\nparent retained handle\n" {
		t.Fatalf("lost diagnostic bytes: %q %v", text, err)
	}
}

func TestTeamRuntimePipeInputEOFAndFinalDrain(t *testing.T) {
	spec, ctx, _ := teamRuntimeTestLaunch(t, "input-eof", 0)
	p, err := startTeamRuntimePipeProcess(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	teamRuntimeReadReady(t, p)
	if err := p.CloseInput(); err != nil {
		t.Fatal(err)
	}
	if err := p.CloseInput(); err != nil {
		t.Fatal("input close is not idempotent", err)
	}
	exit, err := p.Wait()
	if err != nil || exit.ExitCode != 0 || exit.Terminated || exit.ActiveProcesses != 0 {
		t.Fatalf("EOF did not allow a natural exit: %+v %v", exit, err)
	}
	if raw, err := p.ReadMessage(); err != nil || string(raw) != `{"input_eof":true}` {
		t.Fatalf("closing input discarded final output: %s %v", raw, err)
	}
}

func TestTeamRuntimePipePrivateHandlesAndFinalDrain(t *testing.T) {
	t.Setenv("TEAM_RUNTIME_AMBIENT_SECRET", "must-not-inherit")
	sentinel, err := windows.CreateEvent(&windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(sentinel)
	spec, ctx, _ := teamRuntimeTestLaunch(t, "echo", sentinel)
	p, err := startTeamRuntimePipeProcess(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	teamRuntimeReadReady(t, p)
	if status, err := windows.WaitForSingleObject(sentinel, 0); err != nil || status != uint32(windows.WAIT_TIMEOUT) {
		t.Fatalf("unrelated inheritable handle escaped: %d %v", status, err)
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(p.job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)), nil); err != nil {
		t.Fatal(err)
	}
	flags := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_JOB_MEMORY)
	if limits.BasicLimitInformation.LimitFlags != flags || limits.BasicLimitInformation.ActiveProcessLimit != spec.Limits.Processes || limits.JobMemoryLimit != spec.Limits.JobMemoryBytes {
		t.Fatal("job bounds missing")
	}
	message := []byte(` {"id":42,"params":{"value":1.125}} `)
	if err := p.WriteMessage(message); err != nil {
		t.Fatal(err)
	}
	if raw, err := p.ReadMessage(); err != nil || string(raw) != string(message) {
		t.Fatal("pipe echo changed", err)
	}
	if err := p.WriteMessage([]byte(`{"quit":true}`)); err != nil {
		t.Fatal(err)
	}
	receipt, err := p.Wait()
	if err != nil || receipt.PID == 0 || receipt.ExitCode != 0 || receipt.Terminated || receipt.ActiveProcesses != 0 {
		t.Fatalf("natural exit: %+v %v", receipt, err)
	}
	// Deliberately read only after the exit is observed: the last bytes must
	// survive process exit and remain distinct from lifecycle completion.
	if raw, err := p.ReadMessage(); err != nil || string(raw) != `{"quit":true}` {
		t.Fatalf("final frame lost: %s %v", raw, err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTeamRuntimePipeJobTree(t *testing.T) {
	for _, mode := range []string{"cancel", "leader_exit"} {
		t.Run(mode, func(t *testing.T) {
			spec, ctx, cancel := teamRuntimeTestLaunch(t, "tree", 0)
			p, err := startTeamRuntimePipeProcess(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			raw, err := p.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			var child struct {
				PID uint32 `json:"pid"`
			}
			if json.Unmarshal(raw, &child) != nil || child.PID == 0 {
				t.Fatalf("missing real descendant: %s", raw)
			}
			handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, child.PID)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(handle)
			if mode == "cancel" {
				cancel()
			} else if err := p.WriteMessage([]byte(`{"exit":true}`)); err != nil {
				t.Fatal(err)
			}
			receipt, err := p.Wait()
			if err != nil || !receipt.Terminated || receipt.ActiveProcesses != 0 {
				t.Fatalf("tree exit: %+v %v", receipt, err)
			}
			if mode == "leader_exit" && receipt.ExitCode != 0 {
				t.Fatal("lost actual primary exit code", receipt.ExitCode)
			}
			if status, err := windows.WaitForSingleObject(handle, 0); err != nil || status != windows.WAIT_OBJECT_0 {
				t.Fatalf("live descendant after receipt: %d %v", status, err)
			}
		})
	}
}

func TestTeamRuntimePipeCloseInterruptsRead(t *testing.T) {
	spec, ctx, _ := teamRuntimeTestLaunch(t, "echo", 0)
	p, err := startTeamRuntimePipeProcess(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	teamRuntimeReadReady(t, p)
	readDone := make(chan error, 1)
	go func() { _, err := p.ReadMessage(); readDone <- err }()
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-readDone:
		if err == nil {
			t.Fatal("pending read unexpectedly succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pipe read not interrupted")
	}
	receipt, err := p.Wait()
	if err != nil || receipt.ActiveProcesses != 0 {
		t.Fatalf("close did not observe exit: %+v %v", receipt, err)
	}
}

func TestTeamRuntimePipeLaunchGuards(t *testing.T) {
	spec, ctx, _ := teamRuntimeTestLaunch(t, "echo", 0)
	for _, name := range []string{"no_deadline", "cancelled", "long_deadline", "nil_environment", "relative_exe", "missing_exe", "bad_arguments", "bad_limits"} {
		t.Run(name, func(t *testing.T) {
			candidate := spec
			current := ctx
			switch name {
			case "no_deadline":
				current = context.Background()
			case "cancelled":
				var cancel context.CancelFunc
				current, cancel = context.WithCancel(ctx)
				cancel()
			case "long_deadline":
				var cancel context.CancelFunc
				current, cancel = context.WithTimeout(context.Background(), time.Hour)
				defer cancel()
			case "nil_environment":
				candidate.Environment = nil
			case "relative_exe":
				candidate.Executable = "worker.exe"
			case "missing_exe":
				candidate.Executable = filepath.Join(spec.Directory, "missing.exe")
			case "bad_arguments":
				candidate.Arguments = func(uint32, uint32) ([]string, error) { return []string{"nul\x00argument"}, nil }
			case "bad_limits":
				candidate.Limits.Processes = 0
			}
			if p, err := startTeamRuntimePipeProcess(current, candidate); err == nil {
				p.Close()
				t.Fatal("unsafe launch accepted")
			}
		})
	}
}

func TestTeamRuntimePipeEnvironmentAndBrowserArguments(t *testing.T) {
	for _, values := range [][]string{nil, {"NO_EQUALS"}, {"=C:=bad"}, {"A=x", "a=y"}, {"A=\x00"}, {"A=\xff"}} {
		if _, err := teamRuntimePipeEnvironment(values); err == nil {
			t.Fatalf("invalid environment accepted: %q", values)
		}
	}
	block, err := teamRuntimePipeEnvironment([]string{"Z=1", "A=2"})
	if err != nil || string(utf16.Decode(block)) != "A=2\x00Z=1\x00\x00" {
		t.Fatal("environment not exact", err)
	}
	empty, err := teamRuntimePipeEnvironment([]string{})
	if err != nil || len(empty) != 2 || empty[0] != 0 || empty[1] != 0 {
		t.Fatal("empty environment inherited")
	}
	profile := filepath.Join(t.TempDir(), "private profile")
	args, err := teamRuntimeBrowserPipeArguments(profile, 128, 4294967295)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", uint32(128), ^uint32(0))
	joined := strings.Join(args, "\n")
	if !strings.Contains(joined, want) || !strings.Contains(joined, "--user-data-dir="+profile) || strings.Contains(joined, "remote-debugging-port") || strings.Contains(joined, "--no-sandbox") {
		t.Fatalf("unexpected fixed browser flags: %q", args)
	}
	for _, bad := range []struct {
		path        string
		read, write uint32
	}{{"relative", 1, 2}, {profile, 0, 2}, {profile, 1, 1}} {
		if _, err := teamRuntimeBrowserPipeArguments(bad.path, bad.read, bad.write); err == nil {
			t.Fatal("invalid pipe argument accepted")
		}
	}
}
