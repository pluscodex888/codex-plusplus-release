//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
)

// A read-only diagnostic for the recorded failed operation identity. No
// Electron launch, profile, ACL change, network rule or installation occurs.
func TestTeamRuntimeStartupDependencyAccess(t *testing.T) {
	if os.Getenv("TEAM_STARTUP_ACCESS_TEST") != "1" {
		t.Skip("explicit diagnostic owner required")
	}
	root := `D:\team-scratch\team-runtime-internal-browser-20261007\isolated-entry-r1\runtime`
	sid, err := windows.StringToSid(os.Getenv("TEAM_STARTUP_ACCESS_SID"))
	if err != nil {
		t.Fatal(err)
	}
	a := &teamRuntimeAppContainer{sid: sid}
	primary, err := a.createToken()
	if err != nil {
		t.Fatal(err)
	}
	defer primary.Close()
	var token windows.Token
	if err = windows.DuplicateTokenEx(primary, windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE, nil,
		windows.SecurityImpersonation, windows.TokenImpersonation, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	type observation struct {
		File  string `json:"file"`
		Stage string `json:"stage"`
		Error string `json:"error,omitempty"`
		Bytes uint32 `json:"bytes_read"`
	}
	rows := []observation{}
	observe := func(name string) observation {
		row := observation{File: name, Stage: "open"}
		p, e := windows.UTF16PtrFromString(filepath.Join(root, name))
		if e != nil {
			row.Error = e.Error()
			return row
		}
		access := uint32(windows.GENERIC_READ)
		if name == "electron.exe" {
			access |= windows.GENERIC_EXECUTE
		}
		h, e := windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if e != nil {
			row.Error = e.Error()
			return row
		}
		defer windows.CloseHandle(h)
		row.Stage = "read"
		var data [64]byte
		if e = windows.ReadFile(h, data[:], &row.Bytes, nil); e != nil {
			row.Error = e.Error()
			return row
		}
		row.Stage = "mapping"
		mapping, e := windows.CreateFileMapping(h, nil, windows.PAGE_READONLY, 0, 0, nil)
		if e != nil {
			row.Error = e.Error()
			return row
		}
		defer windows.CloseHandle(mapping)
		view, e := windows.MapViewOfFile(mapping, windows.FILE_MAP_READ, 0, 0, 64)
		if e != nil {
			row.Error = e.Error()
			return row
		}
		if e = windows.UnmapViewOfFile(view); e != nil {
			row.Error = e.Error()
			return row
		}
		row.Stage = "read_and_map_complete"
		return row
	}
	func() {
		runtime.LockOSThread()
		if err = windows.SetThreadToken(nil, token); err != nil {
			runtime.UnlockOSThread()
			return
		}
		defer func() {
			if e := windows.RevertToSelf(); e != nil {
				// Never return a still-impersonating thread to the Go scheduler.
				fmt.Fprintln(os.Stderr, "startup diagnostic revert failed", e)
				os.Exit(9)
			}
			runtime.UnlockOSThread()
		}()
		var actual windows.Token
		if err = windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &actual); err != nil {
			return
		}
		defer actual.Close()
		if err = a.verifyToken(actual); err != nil {
			return
		}
		for _, name := range []string{"electron.exe", "v8_context_snapshot.bin", "icudtl.dat", `resources\default_app.asar`, "resources.pak", "team-host.cjs"} {
			rows = append(rows, observe(name))
		}
	}()
	if err != nil {
		t.Fatal("actual lowbox thread token", err)
	}
	raw, err := json.MarshalIndent(map[string]any{"sid": sid.String(), "token_verified": true,
		"electron_launches": 0, "acl_changes": 0, "observations": rows,
		"limitation": "Read-only impersonated lowbox access; not proof of browser startup, loader dependencies or process isolation acceptance."}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.OpenFile(os.Getenv("TEAM_STARTUP_ACCESS_OUTPUT"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = out.Write(append(raw, '\n'))
	closeErr := out.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	for _, row := range rows {
		if row.Error != "" || row.Bytes != 64 || row.Stage != "read_and_map_complete" {
			t.Errorf("%s: %s: %s", row.File, row.Stage, row.Error)
		}
	}
}
