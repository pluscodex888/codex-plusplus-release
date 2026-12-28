import test from "node:test";
import assert from "node:assert/strict";
import { TeamControlMultiplexer, typedTeamClient } from "../src/team/team-control-client";
import { encodeTeamControl, type TeamControlTransport } from "../src/team/team-control-protocol";

const runId = "85f6a011239ce3fd53df4b9a2ae16b35";
test("diagnostic controls are fixed GETs with only a run selector", async () => {
  for (const action of ["run_waits_get", "run_flow_checks_get"] as const) {
    assert.ok(encodeTeamControl({ action, runId }).length);
    for (const extra of [{ runId: "" }, { runId: "../other" }, { projectId: runId }, { taskId: runId },
      { candidateId: runId }, { contextReceiptId: runId }, { artifactId: runId }, { bridgeId: runId },
      { body: Buffer.from("{}") }, { afterSequence: "1" }]) {
      assert.throws(() => encodeTeamControl({ action, runId, ...extra }));
    }
    let calls = 0;
    const transport: TeamControlTransport = { teamContextCapabilities: async () => [], teamControl: async request => {
      calls++; assert.equal(request.action, action); assert.equal(request.runId, runId);
      return { status: 404, body: Buffer.from('{"error":{"code":"team_run_not_found"}}') };
    } };
    await assert.rejects(typedTeamClient(transport)(action, undefined, { runId }), /not_negotiated/);
    assert.equal(calls, 0);
    transport.teamContextCapabilities = async () => ["team-context/v1"];
    assert.equal((await typedTeamClient(transport)(action, undefined, { runId })).status, 404);
    assert.equal(calls, 1);
  }
});

test("diagnostics retain one bounded slot when ordinary controls and stop are occupied", async () => {
  const sent: { id: string; method: number }[] = [];
  const mux = new TeamControlMultiplexer((id, method) => sent.push({ id, method }));
  const ordinary = Array.from({ length: 4 }, () => mux.request({ action: "run_events", runId }).catch(e => e));
  const stop = mux.request({ action: "run_cancel", runId, body: Buffer.from("{}") }).catch(e => e);
  const diagnostic = mux.request({ action: "run_waits_get", runId });
  assert.equal(sent.length, 6);
  await assert.rejects(mux.request({ action: "run_flow_checks_get", runId }), /busy/);
  await assert.rejects(mux.request({ action: "run_get", runId }), /busy/);
  await assert.rejects(mux.request({ action: "run_cancel", runId, body: Buffer.from("{}") }), /busy/);
  const target = sent[5];
  const raw = Buffer.from('{"success":true,"data":{"check_performed":false}}');
  mux.accept(target.id, 82, { eventType: "json", upstreamStatus: 200, data: raw }, true);
  assert.deepEqual((await diagnostic).body, raw);
  assert.ok(mux.active, "diagnostic completion cannot terminate other controls");
  mux.close(); await Promise.all([...ordinary, stop]);
});

test("missing diagnostic terminal times out locally without replay or canceling ordinary work", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const sent: { id: string; method: number }[] = [];
  const mux = new TeamControlMultiplexer((id, method) => sent.push({ id, method }));
  const ordinary = mux.request({ action: "run_get", runId }).catch(e => e);
  const diagnostic = mux.request({ action: "run_flow_checks_get", runId });
  const rejection = assert.rejects(diagnostic, /timeout/);
  t.mock.timers.tick(8_999); assert.equal(sent.length, 2);
  t.mock.timers.tick(1); await rejection;
  assert.equal(sent.length, 3); assert.equal(sent[2].method, 83);
  assert.ok(mux.active);
  mux.close(); await ordinary;
});
