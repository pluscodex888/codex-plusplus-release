//go:build windows

package main

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Query the primary token of the same held process; no path access,
// impersonation, page-controlled input or unbounded filesystem worker.
func (l *teamRuntimeRendererLease) RestrictedToken() error {
	if l == nil {
		return errors.New("missing renderer lease")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.process == 0 {
		return errors.New("renderer lease closed")
	}
	var primary windows.Token
	if err := windows.OpenProcessToken(l.process, windows.TOKEN_QUERY, &primary); err != nil {
		return err
	}
	defer primary.Close()
	read := func(class uint32) ([]byte, error) {
		data := make([]byte, 8192)
		var n uint32
		if err := windows.GetTokenInformation(primary, class, &data[0], uint32(len(data)), &n); err != nil {
			return nil, err
		}
		if n < 4 || n > uint32(len(data)) {
			return nil, errors.New("renderer token size")
		}
		return data[:n], nil
	}
	label, err := read(windows.TokenIntegrityLevel)
	if err != nil {
		return err
	}
	if len(label) < int(unsafe.Sizeof(windows.Tokenmandatorylabel{})) {
		return errors.New("renderer token label size")
	}
	integrity := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&label[0])).Label.Sid.String()
	runtime.KeepAlive(label)
	if integrity != "S-1-16-4096" && integrity != "S-1-16-0" {
		return errors.New("renderer integrity is not low or untrusted")
	}
	inert, err := read(windows.TokenSandBoxInert)
	if err != nil {
		return err
	}
	if *(*uint32)(unsafe.Pointer(&inert[0])) != 0 {
		return errors.New("renderer token sandbox inert")
	}
	restricted, err := read(windows.TokenRestrictedSids)
	if err != nil {
		return err
	}
	appContainer, err := read(teamRuntimeTokenIsAppContainer)
	if err != nil {
		return err
	}
	if *(*uint32)(unsafe.Pointer(&restricted[0])) == 0 && *(*uint32)(unsafe.Pointer(&appContainer[0])) != 1 {
		return errors.New("renderer token unrestricted")
	}
	return nil
}
