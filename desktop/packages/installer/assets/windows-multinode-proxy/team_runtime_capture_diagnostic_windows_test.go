//go:build windows

package main

import (
 "bytes"
 "context"
 "errors"
 "strings"
 "testing"
)

type failingCaptureRunner struct { cause error }
func (r *failingCaptureRunner) Capture(context.Context, *teamRuntimeResources, teamRuntimeCaptureCommand, runtimeCaptureSpec) (*teamRuntimeCaptureOutput, error) { return nil, r.cause }
func (r *failingCaptureRunner) Close() error { return nil }

func TestTeamCaptureDiagnosticStages(t *testing.T) {
 secret := errors.New("private-path-and-token-do-not-export")
 for _, stage := range []string{"launch", "capture", "shutdown", "result", "publish"} {
  t.Run(stage, func(t *testing.T) {
   c,b,s := runtimeCaptureFixture(t)
   measured := runtimeCaptureMeasurement(t,s)
   var runner teamRuntimeCaptureRunner = measured
   if stage == "capture" { runner = &failingCaptureRunner{secret} }
   if stage == "shutdown" { measured.closeErr = secret }
   if stage == "result" { measured.output = nil }
   factory := func(context.Context,string) (teamRuntimeCaptureRunner,error) {
    if stage == "launch" { return nil,secret }; return runner,nil
   }
   ready := func(map[string]interface{}) error { if stage == "publish" { return secret }; t.Fatal("unexpected publication"); return nil }
   _,err := executeTeamRuntimeCapture(context.Background(),c,b,s,ready,factory)
   if err == nil || teamCaptureFailureCode(err) != "team_runtime_page_capture_failed_"+stage { t.Fatal(err) }
   if strings.Contains(err.Error(),secret.Error()) { t.Fatal("diagnostic leaked raw error") }
   if stage != "result" && !errors.Is(err,secret) { t.Fatal("lost internal error identity") }
  })
 }
 t.Run("input",func(t *testing.T) {
  var output bytes.Buffer
  err:=runTeamRuntimeCaptureWithFactory(context.Background(), strings.NewReader("not-json\n"), &output, nil)
  if teamCaptureFailureCode(err)!="team_runtime_page_capture_failed_input" || output.Len()!=0 { t.Fatal(err,output.String()) }
 })
 t.Run("whitelist",func(t *testing.T) {
  if teamCaptureFailureCode(teamCaptureStage(secret.Error(),secret))!="team_runtime_page_capture_worker_failed" { t.Fatal("unknown stage leaked") }
  inner:=teamCaptureStage("capture",secret)
  if teamCaptureStage("input",inner)!=inner || teamCaptureStage("input",nil)!=nil { t.Fatal("nested stage replaced") }
 })
}
