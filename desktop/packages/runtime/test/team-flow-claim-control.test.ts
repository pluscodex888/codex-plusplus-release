import test from "node:test";
import assert from "node:assert/strict";
import { parse } from "protobufjs";
import { TeamControlMultiplexer, typedTeamClient } from "../src/team/team-control-client";
import { encodeTeamControl, TEAM_CONTROL_ACTIONS, type TeamControlRequest, type TeamControlTransport } from "../src/team/team-control-protocol";

const runId = "85f6a011239ce3fd53df4b9a2ae16b35", checkId = runId + runId;
const body = { schema: "team-flow-check-claim/v1", claim_key: "claim-key", grant_token: "g".repeat(32), client_instance_id: "client-1" };
const request = (raw = Buffer.from(JSON.stringify(body))): TeamControlRequest => ({ action: "flow_check_claim", runId, candidateId: checkId, body: raw });
const wire = parse('syntax="proto3"; message Request { uint32 protocol_version=1; string action=2; string project_id=3; string run_id=4; string candidate_id=5; bytes body=6; uint64 after_sequence=7; } message Cancel { string target_request_id=1; }').root;
const rawReply = Buffer.from('{"success":false,"error":{"code":"team_flow_check_expired"}}');

test("flow claim preserves original body and stable selectors; it cannot choose a model or route", () => {
  assert.ok(TEAM_CONTROL_ACTIONS.includes("flow_check_claim"));
  const raw = Buffer.from(JSON.stringify(body, null, 2));
  const decoded = wire.lookupType("Request").decode(encodeTeamControl(request(raw))) as unknown as Record<string, unknown>;
  assert.equal(decoded.protocolVersion, 1); assert.equal(decoded.action, "flow_check_claim");
  assert.equal(decoded.runId, runId); assert.equal(decoded.candidateId, checkId); assert.deepEqual(decoded.body, raw);
  for (const extra of [{ runId: "" }, { candidateId: "" }, { candidateId: runId }, { candidateId: "A".repeat(64) },
    { projectId: runId }, { taskId: runId }, { artifactId: runId }, { bridgeId: runId }, { contextReceiptId: runId }, { afterSequence: "1" }])
    assert.throws(() => encodeTeamControl({ ...request(), ...extra }));
  // The new 64hex selector must not relax old candidate actions.
  assert.throws(() => encodeTeamControl({ action: "handoff_ack", runId, candidateId: checkId, body: Buffer.from("{}") }), /id_invalid/);
  for (const extra of [{ model: "other" }, { price: 0 }, { client_instance_id: "../other" }, { claim_key: "short" },
    { grant_token: "short" }, { grant_token: "g".repeat(257) }, { grant_token: "g".repeat(32) + "\n" }, { schema: "other" }])
    assert.throws(() => encodeTeamControl(request(Buffer.from(JSON.stringify({ ...body, ...extra })))), /team_flow_claim_invalid/);
  for (const raw of [JSON.stringify(body).replace('"claim_key":', '"Claim_key":'), JSON.stringify(body).replace('"schema":', '"schema":"duplicate","schema":'),
    JSON.stringify(body) + "{}", "null", "[]", "{}", JSON.stringify({ ...body, grant_token: undefined })])
    assert.throws(() => encodeTeamControl(request(Buffer.from(raw))), /team_flow_claim_invalid/);
  assert.throws(() => encodeTeamControl(request(Buffer.from([0xff]))), /team_flow_claim_invalid/);
  assert.doesNotThrow(() => encodeTeamControl(request(Buffer.concat([Buffer.from(JSON.stringify(body)), Buffer.alloc(4096 - Buffer.byteLength(JSON.stringify(body)), 32)]))));
  assert.throws(() => encodeTeamControl(request(Buffer.alloc(4097, 32))), /body_invalid/);
});

test("flow claim has its own single slot under ordinary, diagnostic and stop saturation", async () => {
  const sent: { id: string; method: number; payload: Uint8Array }[] = [];
  const mux = new TeamControlMultiplexer((id, method, payload) => sent.push({ id, method, payload }));
  const other = [...Array.from({ length: 4 }, () => mux.request({ action: "run_get", runId }).catch(e => e)),
    mux.request({ action: "run_waits_get", runId }).catch(e => e), mux.request({ action: "run_cancel", runId, body: Buffer.from("{}") }).catch(e => e)];
  const claim = mux.request(request()); assert.equal(sent.length, 7);
  await assert.rejects(mux.request(request()), /busy/);
  await assert.rejects(mux.request({ action: "run_flow_checks_get", runId }), /busy/);
  await assert.rejects(mux.request({ action: "run_get", runId }), /busy/);
  const target = sent[6]; mux.accept(target.id, 82, { eventType: "json", upstreamStatus: 409, data: rawReply }, true);
  assert.deepEqual(await claim, { status: 409, body: rawReply }); assert.ok(mux.active);
  mux.close(); await Promise.all(other);
});

test("missing claim terminal cancels only its original request by nine seconds and never replays", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const sent: { id: string; method: number; payload: Uint8Array }[] = [];
  const mux = new TeamControlMultiplexer((id, method, payload) => sent.push({ id, method, payload }));
  const ordinary = mux.request({ action: "run_get", runId }).catch(e => e);
  const result = assert.rejects(mux.request(request()), /timeout/); const target = sent[1];
  t.mock.timers.tick(8999); assert.equal(sent.length, 2);
  t.mock.timers.tick(1); await result; assert.equal(sent.length, 3); assert.equal(sent[2].method, 83);
  assert.equal((wire.lookupType("Cancel").decode(sent[2].payload) as unknown as {targetRequestId: string}).targetRequestId, target.id);
  mux.accept(target.id, 82, { eventType: "json", upstreamStatus: 200, data: rawReply }, true);
  assert.ok(mux.active); assert.equal(sent.length, 3); mux.close(); await ordinary;
});

test("claim needs negotiated protocol and preserves upstream refusal bytes without retry", async () => {
  let calls = 0;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => [], teamControl: async r => {
    calls++; assert.deepEqual(r, request()); return { status: 403, body: rawReply };
  } };
  const call = () => typedTeamClient(transport)("flow_check_claim", request().body, { runId, candidateId: checkId });
  await assert.rejects(call(), /not_negotiated/); assert.equal(calls, 0);
  transport.teamContextCapabilities = async () => ["team-context/v1"];
  assert.deepEqual(await call(), { status: 403, body: rawReply }); assert.equal(calls, 1);
});

test("absolute claim deadline covers capability negotiation; late capability cannot POST", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let resolveCaps!: (v: string[]) => void, calls = 0;
  const transport: TeamControlTransport = { teamContextCapabilities: () => new Promise(resolve => { resolveCaps = resolve; }),
    teamControl: async () => { calls++; return { status: 200, body: rawReply }; } };
  const result = assert.rejects(typedTeamClient(transport)("flow_check_claim", request().body, { runId, candidateId: checkId }), /team_flow_claim_timeout/);
  t.mock.timers.tick(9000); await result; resolveCaps(["team-context/v1"]);
  await Promise.resolve(); await Promise.resolve(); assert.equal(calls, 0);
});

test("claim cancellation during negotiation or transport cannot yield a late success", async () => {
  for (const phase of ["capabilities", "request"] as const) {
    const abort = new AbortController(); let resume!: () => void, calls = 0;
    const ready = new Promise<void>(resolve => { resume = resolve; });
    const transport: TeamControlTransport = {
      teamContextCapabilities: async () => { if (phase === "capabilities") await ready; return ["team-context/v1"]; },
      teamControl: async (_r, signal) => { calls++; await ready; assert.ok(signal?.aborted); return { status: 200, body: rawReply }; },
    };
    const result = assert.rejects(typedTeamClient(transport)("flow_check_claim", request().body, { runId, candidateId: checkId }, abort.signal), /scope_revoked/);
    await Promise.resolve(); await Promise.resolve(); abort.abort(new Error("scope_revoked")); await result;
    resume(); await Promise.resolve(); await Promise.resolve(); assert.equal(calls, phase === "capabilities" ? 0 : 1);
  }
});
