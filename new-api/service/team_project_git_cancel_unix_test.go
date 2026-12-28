//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package service

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTeamGitUnixCancelHelper(t *testing.T) {
	mode := os.Getenv("TEAM_GIT_CANCEL_FIXTURE")
	if mode == "" {
		return
	}
	filename := os.Getenv("TEAM_GIT_CANCEL_FILE")
	if err := os.WriteFile(filename, []byte("retained cancellation fixture"), 0600); err != nil {
		os.Exit(3)
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM)
	fmt.Println("ready")
	for range ch {
		if mode == "cooperative" {
			if os.Rename(filename, filename+".released") != nil {
				os.Exit(4)
			}
			os.Exit(0)
		}
	}
}

func TestTeamGitUnixCancelRunsCleanupAndBoundsUncooperativeProcess(t *testing.T) {
	for _, mode := range []string{"cooperative", "ignore"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.MkdirTemp(os.TempDir(), "git-cancel-fixture-")
			require.NoError(t, err)
			t.Logf("retained_runtime=%s creator=service/team_project_git_cancel_unix_test.go", root)
			filename := filepath.Join(root, "lock")
			binary, err := os.Executable()
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "-test.run=^TestTeamGitUnixCancelHelper$")
			cmd.Env = append(os.Environ(), "TEAM_GIT_CANCEL_FIXTURE="+mode, "TEAM_GIT_CANCEL_FILE="+filename)
			cmd.WaitDelay = time.Second
			teamGitConfigureProcess(cmd)
			stdout, err := cmd.StdoutPipe()
			require.NoError(t, err)
			require.NoError(t, cmd.Start())
			ready := make(chan string, 1)
			go func() { line, _ := bufio.NewReader(stdout).ReadString('\n'); ready <- line }()
			select {
			case line := <-ready:
				require.Equal(t, "ready\n", line)
			case <-time.After(5 * time.Second):
				cancel()
				_ = cmd.Wait()
				t.Fatal("helper did not start")
			}
			start := time.Now()
			cancel()
			require.Error(t, cmd.Wait(), "cancellation must not become success")
			require.Less(t, time.Since(start), 3*time.Second)
			if mode == "cooperative" {
				require.FileExists(t, filename+".released")
			} else {
				require.FileExists(t, filename)
				require.NoFileExists(t, filename+".released")
			}
		})
	}
}
