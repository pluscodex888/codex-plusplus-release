//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixedWriteFixture(t *testing.T) teamFixedWriteCommand {
	t.Helper()
	d := teamDirectoryFixture(t)
	c := teamFixedWriteCommand{Version: 1, Action: "write_file", OperationKey: strings.Repeat("c", 64), Root: d.Root, RootIdentity: d.RootIdentity, ProofDirectory: t.TempDir(), ExpiresAtMS: time.Now().Add(time.Minute).UnixMilli()}
	c.Arguments.Path = "规范 中文.txt"
	c.Arguments.Content = "hello\r\n中文黄鹂 🐦\n"
	c.WriteRoots = []string{filepath.Join(c.Root, c.Arguments.Path)}
	return c
}
func TestTeamFixedWriteCreateReplaceAndRecover(t *testing.T) {
	c := fixedWriteFixture(t)
	ok := func() error { return nil }
	ready := 0
	for _, value := range []string{c.Arguments.Content, "", strings.Repeat("x", teamFixedWriteLimit)} {
		c.Arguments.Content = value
		c.OperationKey = teamNativeDigest([]byte(value))
		result, err := nativeTeamFixedWrite(c, func() error { ready++; return nil }, ok)
		if err != nil {
			t.Fatal(err)
		}
		actual, err := os.ReadFile(filepath.Join(c.Root, c.Arguments.Path))
		if err != nil || string(actual) != value || result.Artifacts[0].Digest != teamNativeDigest(actual) {
			t.Fatal(result, err)
		}
		if _, err = nativeTeamFixedWrite(c, ok, ok); err != nil {
			t.Fatal("durable same-key readback", err)
		}
	}
	if ready != 3 {
		t.Fatal(ready)
	}
	c.Arguments.Content = "wrong same key"
	if _, err := nativeTeamFixedWrite(c, ok, ok); err == nil {
		t.Fatal("adopted conflicting same key")
	}
}
func TestTeamFixedWriteRejectsAuthorityAndScope(t *testing.T) {
	for _, kind := range []string{"wrong-root", "outside", "protected", "no-grant", "over-limit", "missing-parent", "ready-cancel", "commit-cancel", "hardlink", "symlink", "ancestor-symlink"} {
		t.Run(kind, func(t *testing.T) {
			c := fixedWriteFixture(t)
			ready := func() error { return nil }
			commit := ready
			target := filepath.Join(c.Root, c.Arguments.Path)
			switch kind {
			case "wrong-root":
				c.RootIdentity.File = "wrong"
			case "outside":
				c.Arguments.Path = "../escape"
			case "protected":
				c.Arguments.Path = ".aiopentool/HANDOFF.json"
				c.WriteRoots = []string{c.Root}
			case "no-grant":
				c.WriteRoots = []string{filepath.Join(c.Root, "other")}
			case "over-limit":
				c.Arguments.Content = strings.Repeat("x", teamFixedWriteLimit+1)
			case "missing-parent":
				c.Arguments.Path = "missing/file"
				c.WriteRoots = []string{c.Root}
			case "ready-cancel":
				ready = func() error { return errors.New("owner revoked") }
			case "commit-cancel":
				commit = func() error { return errors.New("expired") }
			case "hardlink":
				if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(target, filepath.Join(c.Root, "other")); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				other := filepath.Join(t.TempDir(), "outside")
				if err := os.WriteFile(other, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, target); err != nil {
					t.Fatal(err)
				}
			case "ancestor-symlink":
				if err := os.Symlink(t.TempDir(), filepath.Join(c.Root, "link")); err != nil {
					t.Fatal(err)
				}
				c.Arguments.Path = "link/file"
				c.WriteRoots = []string{c.Root}
			}
			if _, err := nativeTeamFixedWrite(c, ready, commit); err == nil {
				t.Fatal("invalid mutation accepted")
			}
			if kind == "hardlink" || kind == "symlink" {
				b, err := os.ReadFile(target)
				if err != nil || string(b) != "keep" {
					t.Fatal("prior bytes changed", err)
				}
			} else if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatal("unexpected write", err)
			}
		})
	}
}
func TestTeamFixedWritePinsParentsAndDetectsLeafSwap(t *testing.T) {
	t.Run("parent", func(t *testing.T) {
		c := fixedWriteFixture(t)
		if err := os.Mkdir(filepath.Join(c.Root, "sub"), 0700); err != nil {
			t.Fatal(err)
		}
		c.Arguments.Path = "sub/file"
		c.WriteRoots = []string{filepath.Join(c.Root, "sub")}
		_, err := nativeTeamFixedWrite(c, func() error {
			if os.Rename(filepath.Join(c.Root, "sub"), filepath.Join(c.Root, "moved")) == nil {
				t.Fatal("parent not pinned")
			}
			if os.Rename(c.Root, c.Root+"-moved") == nil {
				t.Fatal("root not pinned")
			}
			return nil
		}, func() error { return nil })
		if err != nil {
			t.Fatal(err)
		}
	})
	t.Run("same-bytes-leaf-swap", func(t *testing.T) {
		c := fixedWriteFixture(t)
		target := filepath.Join(c.Root, c.Arguments.Path)
		if err := os.WriteFile(target, []byte("prior"), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := nativeTeamFixedWrite(c, func() error {
			if err := os.Rename(target, target+".old"); err != nil {
				return err
			}
			return os.WriteFile(target, []byte("prior"), 0600)
		}, func() error { return nil })
		if err == nil {
			t.Fatal("same bytes replacement adopted")
		}
		b, e := os.ReadFile(target)
		if e != nil || string(b) != "prior" {
			t.Fatal("replacement changed", e)
		}
	})
}
func TestTeamFixedWriteActualProbe(t *testing.T) {
	var output bytes.Buffer
	if err := runTeamFixedWrite(strings.NewReader("{\"version\":1,\"action\":\"probe\"}\n"), &output); err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response) != 4 || response["version"] != float64(1) || response["primitive"] != teamFixedWritePrimitive || response["state"] != "available" || response["visual_operation_begin"] != true {
		t.Fatal("fixed tool probe must retain availability and explicitly identify Begin-capable control", output.String())
	}
}
func TestTeamFixedWriteStrictWire(t *testing.T) {
	for _, raw := range []string{`{"version":1,"action":"probe","action":"probe"}`, `{"version":1,"action":"write_file","arguments":{"path":"x","content":"\ud800"}}`, `{"version":1,"action":"probe","unexpected":1}`} {
		if err := runTeamFixedWrite(strings.NewReader(raw+"\n"), &bytes.Buffer{}); err == nil {
			t.Fatal("invalid wire accepted", raw)
		}
	}
	if !teamFixedWriteUnicode([]byte(`"\ud83d\udc26"`)) || teamFixedWriteUnicode([]byte(`"\udc26"`)) {
		t.Fatal("UTF16 pair validation")
	}
}

func TestTeamFixedWriteMaximumEscapedUTF8(t *testing.T) {
	c := fixedWriteFixture(t)
	c.Arguments.Content = strings.Repeat("\x01", teamFixedWriteLimit)
	raw, err := json.Marshal(c)
	if err != nil || len(raw) <= 6*teamFixedWriteLimit {
		t.Fatal("fixture must exercise full JSON expansion", len(raw), err)
	}
	ack, _ := json.Marshal(map[string]any{"version": 1, "action": "commit", "operation_key": c.OperationKey})
	input := append(append(append(raw, '\n'), ack...), '\n')
	var output bytes.Buffer
	if err := runTeamFixedWrite(bytes.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(output.Bytes(), []byte(`"state":"completed"`)) {
		t.Fatal(output.String())
	}
	if bytes.Contains(output.Bytes(), []byte(`"visual_operation_begin"`)) {
		t.Fatal("probe capability leaked into ordinary write results")
	}
	actual, err := os.ReadFile(filepath.Join(c.Root, c.Arguments.Path))
	if err != nil || string(actual) != c.Arguments.Content {
		t.Fatal("escaped raw content changed", err)
	}
}

func TestTeamFixedWriteRejectsInvalidRawUTF8(t *testing.T) {
	c := fixedWriteFixture(t)
	c.Arguments.Content = "UTF8_SENTINEL"
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("UTF8_SENTINEL"), []byte{0xff}, 1)
	var output bytes.Buffer
	if err := runTeamFixedWrite(bytes.NewReader(append(raw, '\n')), &output); err == nil {
		t.Fatal("invalid raw UTF-8 was replaced and accepted")
	}
	if output.Len() != 0 {
		t.Fatal("invalid raw input reached ready", output.String())
	}
	if _, err := os.Stat(filepath.Join(c.Root, c.Arguments.Path)); !os.IsNotExist(err) {
		t.Fatal("invalid bytes wrote a file", err)
	}
}

func TestTeamFixedWriteDeadlineAndRequiredContent(t *testing.T) {
	c := fixedWriteFixture(t)
	raw, _ := json.Marshal(c)
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	delete(fields["arguments"].(map[string]any), "content")
	missing, _ := json.Marshal(fields)
	if runTeamFixedWrite(bytes.NewReader(append(missing, '\n')), &bytes.Buffer{}) == nil {
		t.Fatal("missing content became empty write")
	}
	c.ExpiresAtMS = time.Now().Add(100 * time.Millisecond).UnixMilli()
	// Delay only the host acknowledgement after the Worker has pinned the root.
	reader, input := io.Pipe()
	output, writer := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- runTeamFixedWrite(reader, writer); writer.Close(); reader.Close() }()
	go func() { _ = json.NewEncoder(input).Encode(c) }()
	line, err := bufio.NewReader(output).ReadBytes('\n')
	if err != nil || !bytes.Contains(line, []byte(`"phase":"ready"`)) {
		t.Fatal(err, string(line))
	}
	time.Sleep(110 * time.Millisecond)
	go func() {
		_ = json.NewEncoder(input).Encode(map[string]any{"version": 1, "action": "commit", "operation_key": c.OperationKey})
		input.Close()
	}()
	remaining, err := io.ReadAll(output)
	if err != nil || !bytes.Contains(remaining, []byte(`"state":"unknown"`)) {
		t.Fatal(err, string(remaining))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(c.Root, c.Arguments.Path)); !os.IsNotExist(err) {
		t.Fatal("expired commit mutated", err)
	}
}
func TestTeamFixedWriteProcessProtocol(t *testing.T) {
	if os.Getenv("TEAM_FIXED_WRITE_TEST_CHILD") == "1" {
		if runTeamFixedWrite(os.Stdin, os.Stdout) != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	for _, cancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "commit", true: "cancel"}[cancel], func(t *testing.T) {
			c := fixedWriteFixture(t)
			child := exec.Command(os.Args[0], "-test.run=^TestTeamFixedWriteProcessProtocol$")
			child.Env = append(os.Environ(), "TEAM_FIXED_WRITE_TEST_CHILD=1")
			input, err := child.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			output, err := child.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			child.Stderr = &stderr
			if err = child.Start(); err != nil {
				t.Fatal(err)
			}
			defer child.Process.Kill()
			encoder := json.NewEncoder(input)
			if err = encoder.Encode(c); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(output)
			line, err := reader.ReadBytes('\n')
			if err != nil {
				t.Fatal(err, stderr.String())
			}
			var ready map[string]any
			if json.Unmarshal(line, &ready) != nil || ready["phase"] != "ready" {
				t.Fatal(string(line))
			}
			if _, err = os.Stat(filepath.Join(c.Root, c.Arguments.Path)); !os.IsNotExist(err) {
				t.Fatal("write before commit")
			}
			if !cancel {
				if err = encoder.Encode(map[string]any{"version": 1, "action": "commit", "operation_key": c.OperationKey}); err != nil {
					t.Fatal(err)
				}
			}
			input.Close()
			line, err = reader.ReadBytes('\n')
			if err != nil {
				t.Fatal(err, stderr.String())
			}
			var result map[string]any
			if json.Unmarshal(line, &result) != nil {
				t.Fatal(string(line))
			}
			if cancel {
				if result["state"] != "unknown" || result["result"] != nil {
					t.Fatal(string(line))
				}
			} else if result["state"] != "completed" {
				t.Fatal(string(line))
			}
			if err = child.Wait(); err != nil {
				t.Fatal(err, stderr.String())
			}
			b, err := os.ReadFile(filepath.Join(c.Root, c.Arguments.Path))
			if cancel {
				if !os.IsNotExist(err) {
					t.Fatal("canceled mutated")
				}
			} else if err != nil || string(b) != c.Arguments.Content {
				t.Fatal(err, string(b))
			}
		})
	}
}
