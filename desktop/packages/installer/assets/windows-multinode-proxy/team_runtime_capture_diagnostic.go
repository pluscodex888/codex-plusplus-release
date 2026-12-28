package main

import "errors"

// Wire diagnostics contain a fixed stage only. Never expose an underlying
// error string, which may include a project path, page content or credentials.
type teamCaptureStageError struct { stage string; cause error }
func (e *teamCaptureStageError) Error() string { return teamCaptureFailureCode(e) }
func (e *teamCaptureStageError) Unwrap() error { return e.cause }
func teamCaptureStage(stage string, err error) error {
 if err == nil { return nil }
 var prior *teamCaptureStageError
 if errors.As(err, &prior) { return err }
 return &teamCaptureStageError{stage, err}
}
func teamCaptureFailureCode(err error) string {
 var failure *teamCaptureStageError
 if errors.As(err, &failure) {
  switch failure.stage {
  case "input", "start", "resources", "launch", "capture", "shutdown", "resource_verify", "result", "publish", "reconcile", "reply":
   return "team_runtime_page_capture_failed_" + failure.stage
  }
 }
 return "team_runtime_page_capture_worker_failed"
}
