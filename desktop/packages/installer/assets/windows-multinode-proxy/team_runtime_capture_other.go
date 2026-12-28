//go:build !windows

package main

import (
	"context"
	"errors"
	"io"
)

func runTeamRuntimeCapture(context.Context, io.Reader, io.Writer) error {
	return errors.New("team_runtime_page_capture_unavailable")
}

func runTeamRuntimeCaptureWorker(ctx context.Context, input io.Reader, output io.Writer) error {
	return runTeamRuntimeCapture(ctx, input, output)
}
