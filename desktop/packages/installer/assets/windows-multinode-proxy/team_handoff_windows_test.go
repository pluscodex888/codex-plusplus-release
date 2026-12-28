//go:build windows

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTeamHandoffNativeCommand(t *testing.T) {
	request := nativeCASFixture(t)
	command := teamHandoffCommand{Version: 1, Action: "compare_and_replace", Path: request.Path, ProofDirectory: request.ProofDirectory, CommitID: request.CommitID, ExpectedBase64: base64.StdEncoding.EncodeToString([]byte(request.ExpectedRaw)), CandidateBase64: base64.StdEncoding.EncodeToString([]byte(request.CandidateRaw))}
	encoded, _ := json.Marshal(command)
	var out bytes.Buffer
	if err := runTeamHandoffCommand(bytes.NewReader(encoded), &out); err != nil {
		t.Fatal(err)
	}
	var result map[string]interface{}
	if json.Unmarshal(out.Bytes(), &result) != nil || result["state"] != "applied" {
		t.Fatal(out.String())
	}
	command.Action = "inspect"
	command.ExpectedBase64 = ""
	command.CandidateBase64 = ""
	encoded, _ = json.Marshal(command)
	out.Reset()
	if err := runTeamHandoffCommand(bytes.NewReader(encoded), &out); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(out.Bytes(), &result) != nil || result["state"] != "durably_applied" {
		t.Fatal(out.String())
	}
}

func TestTeamHandoffNativeCreateIfAbsentNeverOverwrites(t *testing.T) {
	request := nativeCASFixture(t)
	if err := os.Remove(request.Path); err != nil {
		t.Fatal(err)
	}
	request.ExpectedRaw = ""
	request.ExpectedAbsent = true
	state, err := nativeTeamHandoffCAS(request)
	if err != nil || state != "applied" {
		t.Fatal(state, err)
	}
	if inspectNativeTeamHandoffCommit(request.Path, request.ProofDirectory, request.CommitID) != "durably_applied" {
		t.Fatal("initial commit lacks proof")
	}
	request.CommitID = "second-attempt"
	request.CandidateRaw = "overwrite denied"
	state, err = nativeTeamHandoffCAS(request)
	if err != nil || state != "conflict" {
		t.Fatal(state, err)
	}
	body, _ := os.ReadFile(request.Path)
	if string(body) != `{"new":true}` {
		t.Fatal("initial handoff overwritten")
	}
}

func nativeCASFixture(t *testing.T) teamHandoffCASRequest {
	t.Helper()
	requireNativeTestTempRoot(t)
	root := t.TempDir()
	request := teamHandoffCASRequest{Path: filepath.Join(root, "HANDOFF.json"), ProofDirectory: filepath.Join(root, "proof"), CommitID: "commit-native-1", ExpectedRaw: "{\n\"old\":true}\n", CandidateRaw: `{"new":true}`}
	if err := os.WriteFile(request.Path, []byte(request.ExpectedRaw), 0600); err != nil {
		t.Fatal(err)
	}
	return request
}

func TestTeamHandoffNativeCASBlocksNonCooperativeWritesAndRename(t *testing.T) {
	request := nativeCASFixture(t)
	replacement := filepath.Join(filepath.Dir(request.Path), "editor-replacement")
	if err := os.WriteFile(replacement, []byte("manual"), 0600); err != nil {
		t.Fatal(err)
	}
	verifyBlocked := func() error {
		file, err := os.OpenFile(request.Path, os.O_WRONLY|os.O_TRUNC, 0600)
		if err == nil {
			file.Close()
			return errors.New("noncooperative writer entered transaction")
		}
		from, _ := windows.UTF16PtrFromString(replacement)
		to, _ := windows.UTF16PtrFromString(request.Path)
		if err = windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING); err == nil {
			return errors.New("noncooperative inode rename replaced target")
		}
		return nil
	}
	state, err := nativeTeamHandoffCASWithHooks(request, verifyBlocked, verifyBlocked)
	if err != nil || state != "applied" {
		t.Fatalf("native CAS state=%s err=%v", state, err)
	}
	body, _ := os.ReadFile(request.Path)
	if string(body) != request.CandidateRaw || inspectNativeTeamHandoffCommit(request.Path, request.ProofDirectory, request.CommitID) != "durably_applied" {
		t.Fatal("durable file/proof missing")
	}
	if err = os.WriteFile(request.Path, []byte("manual after commit"), 0600); err != nil {
		t.Fatal(err)
	}
	if inspectNativeTeamHandoffCommit(request.Path, request.ProofDirectory, request.CommitID) != "unknown" {
		t.Fatal("post-commit edit falsely acknowledged")
	}
}

func TestTeamHandoffNativeCASDetectsExternalBaseChangeAndRollsBackFailure(t *testing.T) {
	request := nativeCASFixture(t)
	request.ExpectedRaw = "wrong"
	if state, err := nativeTeamHandoffCAS(request); err != nil || state != "conflict" {
		t.Fatal(state, err)
	}
	request.ExpectedRaw = "{\n\"old\":true}\n"
	if state, err := nativeTeamHandoffCASWithHooks(request, nil, func() error { return errors.New("injected pre-commit failure") }); err == nil || state != "unknown" {
		t.Fatal(state, err)
	}
	body, _ := os.ReadFile(request.Path)
	if string(body) != request.ExpectedRaw || inspectNativeTeamHandoffCommit(request.Path, request.ProofDirectory, request.CommitID) != "not_started" {
		t.Fatal("rollback left a partial file/proof")
	}
}

func TestTeamHandoffNativeCrashChild(t *testing.T) {
	path := os.Getenv("TEAM_NATIVE_CRASH_TARGET")
	if path == "" {
		return
	}
	request := teamHandoffCASRequest{Path: path, ProofDirectory: filepath.Join(filepath.Dir(path), "proof"), CommitID: "commit-native-1", ExpectedRaw: "{\n\"old\":true}\n", CandidateRaw: `{"new":true}`}
	_, err := nativeTeamHandoffCASWithHooks(request, nil, func() error { os.Exit(23); return nil })
	t.Fatal("did not reach crash point", err)
}

func TestTeamHandoffNativeCrashRollsBackFileAndProofTogether(t *testing.T) {
	request := nativeCASFixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(exe, "-test.run=^TestTeamHandoffNativeCrashChild$")
	command.Env = append(os.Environ(), "TEAM_NATIVE_CRASH_TARGET="+request.Path)
	output, err := command.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("child did not reach native crash point: %v %s", err, output)
	}
	body, _ := os.ReadFile(request.Path)
	if string(body) != request.ExpectedRaw || inspectNativeTeamHandoffCommit(request.Path, request.ProofDirectory, request.CommitID) != "not_started" {
		t.Fatal("crash left partial transactional state")
	}
}
