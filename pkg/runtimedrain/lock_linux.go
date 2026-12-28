//go:build linux

package runtimedrain

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func tryLock(f *os.File, exclusive bool) (bool, error) {
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	err := syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// Default is called during router initialization, before serving traffic.
func Default() (*Gate, error) {
	// /data is the existing production bind mount, never create a new data
	// root on developer/test machines with a different deployment layout.
	if info, err := os.Stat("/data"); err != nil || !info.IsDir() {
		return nil, err
	}
	g, err := Open(Directory)
	if err != nil {
		return nil, err
	}
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return nil, err
	}
	parts := strings.Fields(string(stat)[strings.LastIndex(string(stat), ")")+1:])
	capability := map[string]any{"schema": "newapi.cli-runtime-drain.v1", "pid": os.Getpid(), "start_ticks": parts[19]}
	raw, err := json.Marshal(capability)
	if err != nil {
		return nil, err
	}
	tmp := filepath.Join(Directory, "capability.next")
	if err = os.WriteFile(tmp, raw, 0600); err != nil {
		return nil, err
	}
	if err = os.Rename(tmp, filepath.Join(Directory, "capability.json")); err != nil {
		return nil, err
	}
	return g, nil
}
