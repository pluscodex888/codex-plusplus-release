//go:build windows

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errTeamRuntimeIsolation = errors.New("team_runtime_isolation_invalid")

// The pinned x/sys predates these Windows 8 token information classes.
const (
	teamRuntimeTokenIsAppContainer  = 29
	teamRuntimeTokenCapabilities    = 30
	teamRuntimeTokenAppContainerSID = 31
)

type teamRuntimeSecurityCapabilities struct {
	AppContainerSID *windows.SID
	Capabilities    *windows.SIDAndAttributes
	CapabilityCount uint32
	Reserved        uint32
}

// A per-operation, profile-less AppContainer identity. Deriving a SID does not
// register a package, create a Windows profile, or modify firewall policy.
// No capabilities (including network) can be supplied by a caller. This is an
// internal launch primitive, not proof that Chrome or runtime capture works.
type teamRuntimeAppContainer struct {
	sid *windows.SID
}

func (a *teamRuntimeAppContainer) openNetworkFence(_ string) (teamRuntimeOwnedNetworkFence, error) {
	f, err := openTeamRuntimeNetworkFence(a)
	if f == nil { return nil, err }
	return f, err
}

func newTeamRuntimeAppContainer() (*teamRuntimeAppContainer, error) {
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString("team-runtime-" + hex.EncodeToString(entropy[:]))
	if err != nil {
		return nil, err
	}
	derive := windows.NewLazySystemDLL("userenv.dll").NewProc("DeriveAppContainerSidFromAppContainerName")
	if err = derive.Find(); err != nil {
		return nil, err
	}
	var allocated *windows.SID
	hr, _, _ := derive.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&allocated)))
	runtime.KeepAlive(name)
	if uint32(hr) != 0 || allocated == nil {
		return nil, fmt.Errorf("%w: derive HRESULT 0x%08x", errTeamRuntimeIsolation, uint32(hr))
	}
	defer windows.FreeSid(allocated)
	sid, err := allocated.Copy()
	if err != nil {
		return nil, err
	}
	value := &teamRuntimeAppContainer{sid: sid}
	if !value.valid() {
		return nil, errTeamRuntimeIsolation
	}
	return value, nil
}

func (a *teamRuntimeAppContainer) valid() bool {
	return a != nil && a.sid != nil && a.sid.IsValid() && a.sid.SubAuthorityCount() == 8 && strings.HasPrefix(a.sid.String(), "S-1-15-2-")
}

// Chromium also resolves this KernelBase export for profile-less lowbox
// tokens (base/win/access_token.cc). The SECURITY_CAPABILITIES process
// attribute by itself needs profile/object setup on this Windows build and
// returned ERROR_FILE_NOT_FOUND in the actual probe. Do not create a user
// profile or fall back to an unrestricted launch. An absent export is fatal.
func (a *teamRuntimeAppContainer) createToken() (windows.Token, error) {
	if !a.valid() {
		return 0, errTeamRuntimeIsolation
	}
	create := windows.NewLazySystemDLL("kernelbase.dll").NewProc("CreateAppContainerToken")
	if err := create.Find(); err != nil {
		return 0, err
	}
	var original windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &original); err != nil {
		return 0, err
	}
	defer original.Close()
	capabilities := teamRuntimeSecurityCapabilities{AppContainerSID: a.sid}
	var token windows.Token
	ok, _, err := create.Call(uintptr(original), uintptr(unsafe.Pointer(&capabilities)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(capabilities)
	runtime.KeepAlive(a)
	if ok == 0 {
		return 0, fmt.Errorf("%w: create token: %v", errTeamRuntimeIsolation, err)
	}
	if err := a.verifyToken(token); err != nil {
		token.Close()
		return 0, err
	}
	return token, nil
}

// Check the actual child token while its first thread is still suspended.
// A successful CreateProcess call alone must not be treated as isolation.
func (a *teamRuntimeAppContainer) verifyProcess(process windows.Handle) error {
	if !a.valid() {
		return errTeamRuntimeIsolation
	}
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	return a.verifyToken(token)
}

func (a *teamRuntimeAppContainer) verifyToken(token windows.Token) error {
	if !a.valid() {
		return errTeamRuntimeIsolation
	}
	read := func(class uint32, minimum uint32) ([]byte, error) {
		buffer := make([]byte, 4096)
		var length uint32
		if err := windows.GetTokenInformation(token, class, &buffer[0], uint32(len(buffer)), &length); err != nil {
			return nil, fmt.Errorf("%w: token class %d: %v", errTeamRuntimeIsolation, class, err)
		}
		if length < minimum || length > uint32(len(buffer)) {
			return nil, errTeamRuntimeIsolation
		}
		return buffer[:length], nil
	}
	flag, err := read(teamRuntimeTokenIsAppContainer, 4)
	if err != nil || *(*uint32)(unsafe.Pointer(&flag[0])) != 1 {
		return errTeamRuntimeIsolation
	}
	capabilities, err := read(teamRuntimeTokenCapabilities, 4)
	if err != nil || *(*uint32)(unsafe.Pointer(&capabilities[0])) != 0 {
		return errTeamRuntimeIsolation
	}
	identity, err := read(teamRuntimeTokenAppContainerSID, uint32(unsafe.Sizeof(uintptr(0))))
	if err != nil {
		return err
	}
	sid := *(**windows.SID)(unsafe.Pointer(&identity[0]))
	if sid == nil || !sid.IsValid() || !windows.EqualSid(a.sid, sid) {
		return errTeamRuntimeIsolation
	}
	runtime.KeepAlive(identity)
	label, err := read(windows.TokenIntegrityLevel, uint32(unsafe.Sizeof(windows.Tokenmandatorylabel{})))
	if err != nil {
		return err
	}
	level := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&label[0])).Label.Sid
	if level == nil || !level.IsValid() || level.String() != "S-1-16-4096" {
		return errTeamRuntimeIsolation
	}
	runtime.KeepAlive(label)
	return nil
}
