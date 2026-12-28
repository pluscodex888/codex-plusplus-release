//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func teamGitLock(ctx context.Context, file *os.File) (func() error, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() error { return unix.Flock(int(file.Fd()), unix.LOCK_UN) }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
			return nil, errors.New("team_git_lock_failed")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func teamGitConfigureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		group := -cmd.Process.Pid
		if err := unix.Kill(group, unix.SIGTERM); err != nil {
			if errors.Is(err, unix.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		// Git removes its lockfiles on a handled signal. Immediate SIGKILL
		// left shallow.lock behind and blocked every later cache consumer.
		// Keep cancellation bounded for children that ignore termination.
		deadline := time.NewTimer(750 * time.Millisecond)
		defer deadline.Stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			if err := unix.Kill(group, 0); errors.Is(err, unix.ESRCH) {
				return nil
			}
			select {
			case <-tick.C:
			case <-deadline.C:
				err := unix.Kill(group, unix.SIGKILL)
				if errors.Is(err, unix.ESRCH) {
					return nil
				}
				return err
			}
		}
	}
}
