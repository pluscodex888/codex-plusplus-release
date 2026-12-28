//go:build windows

package main

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PROCESS_MITIGATION_POLICY::ProcessChildProcessPolicy, Windows SDK winnt.h.
const teamRuntimeProcessChildPolicy = 13

type teamRuntimeChildPolicy struct {
	Flags                       uint32 `json:"flags"`
	NoChildProcessCreation      bool   `json:"no_child_process_creation"`
	AuditNoChildProcessCreation bool   `json:"audit_no_child_process_creation"`
	AllowSecureProcessCreation  bool   `json:"allow_secure_process_creation"`
}

func teamRuntimeDecodeChildPolicy(flags uint32) (teamRuntimeChildPolicy, error) {
	p := teamRuntimeChildPolicy{Flags: flags, NoChildProcessCreation: flags&1 != 0,
		AuditNoChildProcessCreation: flags&2 != 0, AllowSecureProcessCreation: flags&4 != 0}
	if !p.NoChildProcessCreation || p.AllowSecureProcessCreation || flags & ^uint32(7) != 0 {
		return p, fmt.Errorf("renderer child process creation is not strictly prohibited (flags=%d)", flags)
	}
	return p, nil
}

// Read only. This never modifies global policy or permits a caller/page to
// choose a process. The native lease owner supplies its held process handle.
func queryTeamRuntimeChildPolicy(process windows.Handle) (teamRuntimeChildPolicy, error) {
	if process == 0 {
		return teamRuntimeChildPolicy{}, errors.New("missing held renderer process")
	}
	var flags uint32
	ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessMitigationPolicy").Call(
		uintptr(process), teamRuntimeProcessChildPolicy, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags))
	if ok == 0 {
		return teamRuntimeChildPolicy{}, fmt.Errorf("query renderer child process policy: %w", err)
	}
	return teamRuntimeDecodeChildPolicy(flags)
}
