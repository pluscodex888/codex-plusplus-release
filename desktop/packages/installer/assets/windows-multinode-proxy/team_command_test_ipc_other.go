//go:build !windows

package main

import (
	"context"
	"errors"
	"io"
)

func runTeamCommandTestIPC(context.Context, io.ReadCloser, io.WriteCloser) error {
	return errors.New("team_command_test_platform_unavailable")
}
