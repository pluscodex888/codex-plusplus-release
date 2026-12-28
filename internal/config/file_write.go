package config

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// WriteConfigFile atomically replaces ordinary files. A writable file bind mount
// cannot be renamed, so retain its inode and sync the replacement in that case.
// Both complete YAML saves and field updates must use this persistence contract.
func WriteConfigFile(path string, data []byte) error {
	return writeConfigFile(path, data, os.Rename)
}

func writeConfigFile(path string, data []byte, rename func(string, string) error) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".config-atomic-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if info, statErr := os.Stat(path); statErr == nil {
		err = temp.Chmod(info.Mode())
	}
	if err == nil {
		_, err = temp.Write(data)
	}
	if err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	err = rename(temp.Name(), path)
	if err == nil || !errors.Is(err, syscall.EBUSY) && !errors.Is(err, syscall.EXDEV) {
		return err
	}
	previous, readErr := os.ReadFile(path)
	if readErr != nil {
		return readErr
	}
	file, openErr := os.OpenFile(path, os.O_WRONLY, 0)
	if openErr != nil {
		return openErr
	}
	writeErr := replaceConfigBytes(file, data)
	if writeErr != nil {
		writeErr = errors.Join(writeErr, replaceConfigBytes(file, previous))
	}
	return errors.Join(writeErr, file.Close())
}

func replaceConfigBytes(file *os.File, data []byte) error {
	n, err := file.WriteAt(data, 0)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	if err = file.Truncate(int64(len(data))); err != nil {
		return err
	}
	return file.Sync()
}
