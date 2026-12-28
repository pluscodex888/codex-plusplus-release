import assert from "node:assert/strict";
import test from "node:test";
import { TeamRuntimeCaptureDiagnostic } from "../src/team/team-runtime-capture-diagnostic";

test("native diagnostic survives every stream split without disclosing stderr", () => {
  for (const stage of ["input", "start", "resources", "launch", "capture", "shutdown", "resource_verify", "result", "publish", "reconcile", "reply"]) {
    const message = `team_runtime_page_capture_failed_${stage}`;
    const wire = Buffer.from(message + "\r\n");
    for (let split = 1; split < wire.length; split++) {
      const reader = new TeamRuntimeCaptureDiagnostic();
      assert.equal(reader.push(wire.subarray(0, split)), undefined);
      assert.equal(reader.push(wire.subarray(split))?.message, message);
    }
    const reader = new TeamRuntimeCaptureDiagnostic();
    assert.equal(reader.push(Buffer.from(message)), undefined);
    assert.equal(reader.finish()?.message, message);
  }
});
test("unrecognized, injected, oversized and non-ASCII stderr stay generic", () => {
  for (const text of ["secret-path/token", "team_runtime_page_capture_failed_secret\n", "team_runtime_page_capture_failed_capture\nsecret", "x".repeat(129), "\u00f4eam_runtime_page_capture_failed_input\n"]) {
    const reader = new TeamRuntimeCaptureDiagnostic();
    const error = reader.push(Buffer.from(text)) ?? reader.finish();
    assert.equal(error?.message, "team_runtime_page_capture_worker_failed");
  }
  assert.equal(new TeamRuntimeCaptureDiagnostic().finish(), undefined);
});
