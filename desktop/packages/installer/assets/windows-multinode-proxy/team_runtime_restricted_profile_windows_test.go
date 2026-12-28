//go:build windows

package main

// This prototype exists only in the native test executable. No product factory
// selects it. Real launch still uses the original suspended-process/Job owner.
import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

type teamRuntimeRestrictedDiagnostic struct{ sid *windows.SID }

func teamRuntimeRestrictedDiagnosticSID() (*windows.SID, error) {
	id, err := windows.GenerateGUID()
	if err != nil {
		return nil, err
	}
	// An unregistered per-operation NT identity, not an AppContainer/capability
	// authority SID. No account/profile is created, and no broad SID is granted.
	return windows.StringToSid(fmt.Sprintf("S-1-5-21-%d-%d-%d-%d", id.Data1, uint32(id.Data2)<<16|uint32(id.Data3), binary.LittleEndian.Uint32(id.Data4[:4]), binary.LittleEndian.Uint32(id.Data4[4:])))
}

func (a *teamRuntimeRestrictedDiagnostic) createToken() (windows.Token, error) {
	if a == nil || a.sid == nil || !a.sid.IsValid() {
		return 0, errors.New("restricted identity missing")
	}
	var source windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_DEFAULT, &source); err != nil {
		return 0, err
	}
	defer source.Close()
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return 0, err
	}
	disable := windows.SIDAndAttributes{Sid: admin}
	restrict := windows.SIDAndAttributes{Sid: a.sid}
	var token windows.Token
	proc := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")
	// DISABLE_MAX_PRIVILEGE only: never SANDBOX_INERT or WRITE_RESTRICTED.
	ok, _, callErr := proc.Call(uintptr(source), 1, 1, uintptr(unsafe.Pointer(&disable)), 0, 0, 1, uintptr(unsafe.Pointer(&restrict)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(disable)
	runtime.KeepAlive(restrict)
	if ok == 0 {
		return 0, fmt.Errorf("CreateRestrictedToken: %w", callErr)
	}
	low, err := windows.StringToSid("S-1-16-4096")
	if err != nil {
		token.Close()
		return 0, err
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: low, Attributes: windows.SE_GROUP_INTEGRITY}}
	err = windows.SetTokenInformation(token, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), uint32(unsafe.Sizeof(label))+uint32(low.Len()))
	runtime.KeepAlive(label)
	if err == nil {
		err = a.verifyToken(token)
	}
	if err != nil {
		token.Close()
		return 0, err
	}
	return token, nil
}

func (a *teamRuntimeRestrictedDiagnostic) verifyToken(token windows.Token) error {
	read := func(class uint32) ([]byte, error) {
		data := make([]byte, 8192)
		var size uint32
		err := windows.GetTokenInformation(token, class, &data[0], uint32(len(data)), &size)
		if err != nil {
			return nil, err
		}
		if size == 0 || size > uint32(len(data)) {
			return nil, errors.New("token field size")
		}
		return data[:size], nil
	}
	app, err := read(teamRuntimeTokenIsAppContainer)
	if err != nil || len(app) < 4 || *(*uint32)(unsafe.Pointer(&app[0])) != 0 {
		return errors.New("expected non-AppContainer restricted primary token")
	}
	sids, err := read(windows.TokenRestrictedSids)
	if err != nil || len(sids) < int(unsafe.Sizeof(windows.Tokengroups{})) {
		return errors.New("restricted SID read")
	}
	g := (*windows.Tokengroups)(unsafe.Pointer(&sids[0]))
	if g.GroupCount != 1 || !windows.EqualSid(g.Groups[0].Sid, a.sid) {
		return errors.New("exact custom-only restricting SID required")
	}
	runtime.KeepAlive(sids)
	label, err := read(windows.TokenIntegrityLevel)
	if err != nil {
		return err
	}
	l := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&label[0]))
	if l.Label.Sid.String() != "S-1-16-4096" {
		return errors.New("Low integrity required")
	}
	runtime.KeepAlive(label)
	flags, err := read(windows.TokenSandBoxInert)
	if err != nil || len(flags) < 4 || *(*uint32)(unsafe.Pointer(&flags[0])) != 0 {
		return errors.New("sandbox inert forbidden")
	}
	praw, err := read(windows.TokenPrivileges)
	if err != nil || len(praw) < int(unsafe.Sizeof(windows.Tokenprivileges{})) {
		return errors.New("token privilege read")
	}
	privileges := (*windows.Tokenprivileges)(unsafe.Pointer(&praw[0]))
	if uint64(unsafe.Offsetof(privileges.Privileges))+uint64(privileges.PrivilegeCount)*uint64(unsafe.Sizeof(windows.LUIDAndAttributes{})) > uint64(len(praw)) {
		return errors.New("privilege count invalid")
	}
	changeName, _ := windows.UTF16PtrFromString("SeChangeNotifyPrivilege")
	var change windows.LUID
	if err = windows.LookupPrivilegeValue(nil, changeName, &change); err != nil {
		return err
	}
	for _, p := range privileges.AllPrivileges() {
		if p.Luid != change && p.Attributes&windows.SE_PRIVILEGE_ENABLED != 0 {
			return errors.New("unexpected enabled privilege")
		}
	}
	runtime.KeepAlive(praw)
	return nil
}

func (a *teamRuntimeRestrictedDiagnostic) verifyProcess(process windows.Handle) error {
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	return a.verifyToken(token)
}
func (a *teamRuntimeRestrictedDiagnostic) openNetworkFence(exe string) (teamRuntimeOwnedNetworkFence, error) {
	return newTeamRuntimeImageFence(exe)
}
