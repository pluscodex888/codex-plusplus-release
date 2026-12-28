//go:build !(windows || linux || darwin || freebsd || openbsd || netbsd || dragonfly)

package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

func teamGitLock(context.Context, *os.File) (func() error, error) {
	return nil, errors.New("team_git_platform_lock_unsupported")
}
func teamGitConfigureProcess(*exec.Cmd) {}
