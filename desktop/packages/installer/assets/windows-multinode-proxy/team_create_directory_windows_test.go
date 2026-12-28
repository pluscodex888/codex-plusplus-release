//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func teamDirectoryFixture(t *testing.T) teamDirectoryCommand {
	t.Helper()
	requireNativeTestTempRoot(t)
	root := t.TempDir()
	name, _ := windows.UTF16PtrFromString(root)
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := teamDirectoryHandleIdentity(h, root)
	windows.CloseHandle(h)
	if err != nil {
		t.Fatal(err)
	}
	return teamDirectoryCommand{Version: 1, Action: "create_directory", Root: root, Path: "new directory 中文", WriteRoots: []string{root}, RootIdentity: &identity}
}

func TestTeamCreateDirectoryRealIdentityAndNoAdoption(t *testing.T) {
	c := teamDirectoryFixture(t)
	r, err := nativeTeamCreateDirectory(c)
	if err != nil || !r.Created || r.Identity == nil || r.Identity.File == c.RootIdentity.File {
		t.Fatalf("%+v %v", r, err)
	}
	info, err := os.Lstat(filepath.Join(c.Root, c.Path))
	if err != nil || !info.IsDir() {
		t.Fatal(info, err)
	}
	r, err = nativeTeamCreateDirectory(c)
	if err == nil || err.Error() != "team_directory_exists" || r.Created {
		t.Fatal(r, err)
	}
	c.Path = "existing.txt"
	if err = os.WriteFile(filepath.Join(c.Root, c.Path), []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err = nativeTeamCreateDirectory(c)
	if err == nil || r.Created {
		t.Fatal(r, err)
	}
	data, _ := os.ReadFile(filepath.Join(c.Root, c.Path))
	if string(data) != "unchanged" {
		t.Fatal("existing file changed")
	}
}

func TestTeamCreateDirectoryExactScopeAndMissingParent(t *testing.T) {
	c := teamDirectoryFixture(t)
	c.Path = "missing/child"
	if r, err := nativeTeamCreateDirectory(c); err == nil || r.Created {
		t.Fatal(r, err)
	}
	if _, err := os.Lstat(filepath.Join(c.Root, "missing")); !os.IsNotExist(err) {
		t.Fatal("implicit parent was created", err)
	}
	c.Path = "new"
	c.WriteRoots = []string{filepath.Join(c.Root, "other")}
	if r, err := nativeTeamCreateDirectory(c); err == nil || r.Created {
		t.Fatal(r, err)
	}
	c.WriteRoots = []string{filepath.Join(c.Root, "new")}
	if r, err := nativeTeamCreateDirectory(c); err != nil || !r.Created {
		t.Fatal(r, err)
	}
	c.Path = "wrong-root"
	c.WriteRoots = []string{c.Root}
	c.RootIdentity.File = "1"
	if r, err := nativeTeamCreateDirectory(c); err == nil || r.Created {
		t.Fatal(r, err)
	}
	for _, name := range []string{"../escape", "parent/../escape", "parent//child", "parent/", "C:/escape", `parent\child`, ".git/new", "parent/.aiopentool/new", ".team-new-fake", "parent/CON.txt", "dot.", "space ", "x:stream", "*"} {
		if teamDirectoryPath(name) {
			t.Fatalf("unsafe name accepted: %q", name)
		}
	}
}

func TestTeamCreateDirectoryRejectsJunctionSymlinkAndDanglingAlias(t *testing.T) {
	c := teamDirectoryFixture(t)
	outside := t.TempDir()
	inside := filepath.Join(c.Root, "inside")
	if err := os.Mkdir(inside, 0700); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		name, target string
		junction     bool
	}{{"junction-out", outside, true}, {"junction-in", inside, true}, {"symlink", outside, false}, {"dangling", filepath.Join(outside, "missing"), false}} {
		link := filepath.Join(c.Root, fixture.name)
		var err error
		if fixture.junction {
			output, e := exec.Command("cmd.exe", "/c", "mklink", "/J", link, fixture.target).CombinedOutput()
			err = e
			if e != nil {
				t.Fatalf("junction: %v %s", e, output)
			}
		} else {
			err = os.Symlink(fixture.target, link)
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{fixture.name, fixture.name + "/new"} {
			c.Path = target
			if r, e := nativeTeamCreateDirectory(c); e == nil || r.Created {
				t.Fatal(target, r, e)
			}
		}
	}
	if _, err := os.Lstat(filepath.Join(outside, "new")); !os.IsNotExist(err) {
		t.Fatal("junction escaped", err)
	}
	if _, err := os.Lstat(filepath.Join(inside, "new")); !os.IsNotExist(err) {
		t.Fatal("inside alias adopted", err)
	}
}

func TestTeamCreateDirectoryPinsParentAgainstRenameAndReplacement(t *testing.T) {
	c := teamDirectoryFixture(t)
	parent := filepath.Join(c.Root, "parent")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	c.Path = "parent/child"
	r, err := nativeTeamCreateDirectoryWithHooks(c, func() error {
		for _, dir := range []string{c.Root, parent} {
			if e := os.Rename(dir, dir+"-moved"); e == nil {
				return errors.New("pinned directory was renamed")
			}
		}
		if e := os.Remove(parent); e == nil {
			return errors.New("pinned parent was removed")
		}
		return nil
	}, nil)
	if err != nil || !r.Created {
		t.Fatal(r, err)
	}
	if err = os.Rename(parent, parent+"-after"); err != nil {
		t.Fatal("handle leaked", err)
	}
}

func TestTeamCreateDirectoryRacingTargetAndUncertainCompletion(t *testing.T) {
	c := teamDirectoryFixture(t)
	r, err := nativeTeamCreateDirectoryWithHooks(c, func() error { return os.Mkdir(filepath.Join(c.Root, c.Path), 0700) }, nil)
	if err == nil || r.Created {
		t.Fatal("concurrent directory was adopted", r, err)
	}
	c.Path = "unknown"
	r, err = nativeTeamCreateDirectoryWithHooks(c, nil, func() error { return errors.New("simulated completion loss") })
	if err == nil || !r.Created || r.Identity != nil {
		t.Fatal("creation uncertainty hidden", r, err)
	}
	if _, err = os.Stat(filepath.Join(c.Root, c.Path)); err != nil {
		t.Fatal(err)
	}
}

func TestTeamCreateDirectoryBoundedCommand(t *testing.T) {
	c := teamDirectoryFixture(t)
	var output bytes.Buffer
	if err := runTeamCreateDirectoryCommand(strings.NewReader(`{"version":1,"action":"probe"}`), &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"state":"available"`) {
		t.Fatal(output.String())
	}
	for _, raw := range []string{`{"version":1,"action":"create_directory","content":null}`, `{"version":1,"action":"probe","command":["cmd"]}`, `{"version":1,"action":"probe"} {}`, strings.Repeat(" ", 65537)} {
		if err := runTeamCreateDirectoryCommand(strings.NewReader(raw), &output); err == nil {
			t.Fatal("invalid command accepted")
		}
	}
	encoded, _ := json.Marshal(c)
	output.Reset()
	if err := runTeamCreateDirectoryCommand(bytes.NewReader(encoded), &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"state":"completed"`) || !strings.Contains(output.String(), `"created":true`) {
		t.Fatal(output.String())
	}
	output.Reset()
	if err := runTeamCreateDirectoryCommand(bytes.NewReader(encoded), &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"state":"failed"`) || !strings.Contains(output.String(), `"created":false`) {
		t.Fatal(output.String())
	}
}
