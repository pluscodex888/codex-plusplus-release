import test from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { parse } from "protobufjs";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { TeamControlMultiplexer } from "../src/team/team-control-client";
import { TEAM_CONTROL_BODY_LIMIT, encodeTeamControl } from "../src/team/team-control-protocol";
import { TEAM_DISPATCH_PROTOCOL, encodeTeamDispatch, type TeamDispatchRequest } from "../src/team/team-dispatch-protocol";
import { AiOpenToolBridgeSidecarClient } from "../src/aiopentool-bridge-sidecar";
import { AiOpenToolBridgeClient } from "../src/aiopentool-bridge-client";

const id = "85f6a011239ce3fd53df4b9a2ae16b35";
const watch: TeamDispatchRequest = { action: "watch", runId: id, sessionId: "session:1", workspaceEpoch: "workspace-1", runVersion: "2", workerEpoch: "3", afterEventId: "9223372036854775807", limit: 1 };
test("dispatch encoding matches gateway schema and preserves int64 without rounding", () => {
  // Frozen from gateway 205e604's declaration, committed with the consumer.
  const gateway = readFileSync(resolve(__dirname, "fixtures/team-dispatch-v1.proto"), "utf8");
  const type = parse(gateway).root.lookupType("TeamDispatchControlRequest");
  const value = type.toObject(type.decode(encodeTeamDispatch(watch)), { longs: String });
  assert.equal(value.afterEventId, "9223372036854775807");
  assert.equal(value.runVersion, "2");
  assert.equal(value.protocolVersion, 1);
  assert.equal(value.sessionId, watch.sessionId);
  const ack = type.toObject(type.decode(encodeTeamDispatch({ ...watch, action: "ack", afterEventId: undefined, limit: undefined, dispatchId: id, taskId: id, taskRevision: "4", ackId: "ack-1", observedEventId: "9007199254740993" })), { longs: String });
  assert.equal(ack.observedEventId, "9007199254740993");
  assert.equal(ack.ackId, "ack-1");
  assert.equal(Buffer.from(encodeTeamControl({ action: "run_start", body: Buffer.from("{}") })).toString("hex"), "0801120972756e5f737461727432027b7d3800");
});

test("dispatch rejects missing scope, lossy integers and mixed action fields", () => {
  for (const changes of [{ sessionId: undefined }, { workspaceEpoch: "../escape" }, { runVersion: 1 }, { afterEventId: "9223372036854775808" }, { afterEventId: "01" }, { dispatchId: id }, { limit: 101 }, { action: "execute" }]) {
    assert.throws(() => encodeTeamDispatch({ ...watch, ...changes } as never));
  }
  const status = { ...watch, action: "status" as const, afterEventId: undefined, limit: undefined, dispatchId: id, taskId: id, taskRevision: "1" };
  assert.ok(encodeTeamDispatch(status).length < 1024);
  assert.throws(() => encodeTeamDispatch({ ...status, ackId: "not-status" }));
  assert.throws(() => encodeTeamDispatch({ ...status, action: "ack", ackId: "ack-1", observedEventId: "0" }));
});

test("dispatch and old control share four slots and reserve cancellation", async () => {
  const sent: { id: string; method: number; payload: Uint8Array }[] = [];
  const mux = new TeamControlMultiplexer((id, method, payload) => sent.push({ id, method, payload }));
  const abort = new AbortController();
  const calls = [mux.requestDispatch(watch, abort.signal).catch(e => e),
    mux.request({ action: "run_get", runId: id }).catch(e => e),
    mux.requestDispatch(watch).catch(e => e), mux.requestDispatch(watch).catch(e => e)];
  await assert.rejects(mux.requestDispatch(watch), /busy/);
  await assert.rejects(mux.request({ action: "run_get", runId: id }), /busy/);
  calls.push(mux.request({ action: "run_cancel", runId: id, body: Buffer.from("{}") }).catch(e => e));
  abort.abort(new Error("detach"));
  assert.equal(sent.at(-1)?.method, 85);
  assert.equal(sent.filter(frame => frame.method === 84).length, 3);
  mux.close(); await Promise.all(calls);
  assert.equal(mux.active, false);
  await assert.rejects(mux.requestDispatch(watch), /closed/);
});

test("dispatch response is correlated by method, bounded and never reconnect-replayed", async () => {
  const sent: { id: string; method: number }[] = [];
  const mux = new TeamControlMultiplexer((id, method) => sent.push({ id, method }));
  const pending = mux.requestDispatch(watch);
  const request = sent[0];
  mux.accept(request.id, 82, { eventType: "json", upstreamStatus: 200, data: Buffer.from("wrong") }, true);
  assert.equal(mux.active, true);
  mux.accept(request.id, 84, { eventType: "json", upstreamStatus: 200, data: Buffer.from("one") }, false);
  mux.accept(request.id, 84, { eventType: "json", upstreamStatus: 200, data: Buffer.from("two") }, true);
  assert.equal(Buffer.from((await pending).body).toString(), "onetwo");
  const oversized = mux.requestDispatch(watch);
  mux.accept(sent[1].id, 84, { eventType: "json", upstreamStatus: 200, data: Buffer.alloc(TEAM_CONTROL_BODY_LIMIT + 1) }, true);
  await assert.rejects(oversized, /too_large/);
  const detached = mux.requestDispatch(watch);
  mux.close(new Error("account_reset"));
  await assert.rejects(detached, /account_reset/);
  assert.equal(sent.length, 3);
});

test("sidecar forwards typed dispatch to fixed local path and explicit worker gate", async () => {
  let calls = 0;
  const server = createServer(async (req, res) => {
    calls++;
    const config = JSON.parse(Buffer.from(String(req.headers["x-codexpp-bridge-config"]), "base64url").toString());
    assert.equal(config.team_context_enabled, true); assert.equal(config.team_dispatch_enabled, true);
    assert.equal(req.headers.authorization, undefined);
    if (req.url === "/_codexpp/team/capabilities") { res.end(JSON.stringify({ capabilities: ["team-context/v1", TEAM_DISPATCH_PROTOCOL] })); return; }
    assert.equal(req.url, "/_codexpp/team/dispatch");
    const chunks: Buffer[] = []; for await (const chunk of req) chunks.push(Buffer.from(chunk));
    assert.deepEqual(Buffer.concat(chunks), Buffer.from(encodeTeamDispatch(watch)));
    res.writeHead(409); res.end('{"conflict":true}');
  });
  await new Promise<void>(r => server.listen(0, "127.0.0.1", r));
  const address = server.address(); assert.ok(address && typeof address === "object");
  const client = new AiOpenToolBridgeSidecarClient({ teamContextEnabled: true, teamDispatchEnabled: true,
    sidecar: { bridgeLocalEndpoint: async () => ({ host: "127.0.0.1", port: address.port, localToken: "fixture" }) } as never,
    baseURL: "https://relay.invalid", statePath: "fixture-state", keyFile: "fixture-key", deviceID: "fixture-device", clientVersion: "test", platform: "windows", route: () => ({ route: "direct" }) });
  try {
    assert.ok((await client.teamContextCapabilities()).includes(TEAM_DISPATCH_PROTOCOL));
    assert.equal((await client.teamDispatch(watch)).status, 409); assert.equal(calls, 2);
  } finally { server.closeAllConnections(); await new Promise<void>(r => server.close(() => r())); }
});

test("both client variants keep dispatch off by default", async () => {
  const sidecar = new AiOpenToolBridgeSidecarClient({ teamContextEnabled: true } as never);
  const direct = new AiOpenToolBridgeClient({ teamContextEnabled: true, baseURL: "https://never.invalid", deviceID: "test", clientVersion: "test", platform: "windows" });
  await assert.rejects(sidecar.teamDispatch(watch), /disabled/);
  await assert.rejects(direct.teamDispatch(watch), /disabled/);
});

test("direct dispatch uses the encrypted frame path and account reset rejects pending receipt", async () => {
  const type = parse('syntax="proto3";message Frame { uint32 protocol_version=1; string session_id=2; string connection_id=3; string request_id=4; uint32 method=5; uint64 sequence=6; uint64 ack_sequence=7; int64 timestamp_ms=8; bytes nonce=9; bytes ciphertext=10; bytes signature=11; bool final=12; }').root.lookupType("Frame");
  const client = new AiOpenToolBridgeClient({ teamContextEnabled: true, teamDispatchEnabled: true, baseURL: "https://fixture.invalid", deviceID: "fixture", clientVersion: "test", platform: "windows" });
  let frame: Record<string, unknown> | undefined;
  const connection = { session: { id: "session", expiresAt: Date.now()+60000, keys: { wsC2S: Buffer.alloc(32), wsS2C: Buffer.alloc(32), sign: Buffer.alloc(32) } },
    socket: { readyState: 1, send: (bytes: Uint8Array) => { frame = type.toObject(type.decode(bytes)); }, close() {} },
    connectionID: "connection", clientSequence: 0, serverSequence: 0, maxFrameBytes: 4096, closed: false,
    teamDispatchNegotiated: false, teamControls: undefined as TeamControlMultiplexer | undefined };
  connection.teamControls = new TeamControlMultiplexer((id, method, payload) => client["sendFrame"](connection as never, id, method, payload));
  client["ensureConnection"] = (async () => connection) as never; client["connection"] = connection as never;
  await assert.rejects(client.teamDispatch(watch), /not_negotiated/); assert.equal(frame, undefined);
  connection.teamDispatchNegotiated = true;
  const response = client.teamDispatch(watch); await Promise.resolve(); await Promise.resolve();
  assert.equal(frame?.method, 84); assert.ok((frame?.ciphertext as Uint8Array).length > 0);
  assert.equal(client.hasActiveRequests(), true);
  connection.teamControls.accept(String(frame?.requestId), 84, { eventType: "json", upstreamStatus: 200, data: Buffer.from("observed") }, true);
  assert.equal(Buffer.from((await response).body).toString(), "observed");
  const reset = client.teamDispatch(watch); await Promise.resolve(); await Promise.resolve();
  connection.teamControls.close(new Error("team_account_or_connection_reset"));
  await assert.rejects(reset, /reset/); assert.equal(client.hasActiveRequests(), false);
});

for (const buffered of [false, true]) test(`sidecar reset invalidates ${buffered ? "buffered" : "streaming"} dispatch final`, async () => {
  let entered!: () => void, release!: () => void;
  const started = new Promise<void>(r => entered = r), delayed = new Promise<void>(r => release = r);
  const server = createServer(async (req, res) => {
    if (req.url === "/_codexpp/reset") { res.end("ok"); return; }
    res.writeHead(200, { "Content-Type": "application/json" }); res.write("{");
    if (!buffered) { entered(); await delayed; }
    res.end('"old_account":true}');
  });
  await new Promise<void>(r => server.listen(0, "127.0.0.1", r));
  const address = server.address(); assert.ok(address && typeof address === "object");
  const client = new AiOpenToolBridgeSidecarClient({ teamContextEnabled: true, teamDispatchEnabled: true,
    sidecar: { bridgeLocalEndpoint: async () => ({ host: "127.0.0.1", port: address.port, localToken: "fixture" }) } as never,
    baseURL: "https://relay.invalid", statePath: "fixture-state", keyFile: "fixture-key", deviceID: "fixture-device", clientVersion: "test", platform: "windows", route: () => ({ route: "direct" }) });
  if (buffered) {
    const collect = client["collectTeamControlResponse"].bind(client);
    client["collectTeamControlResponse"] = async response => {
      const result = await collect(response); entered(); await delayed; return result;
    };
  }
  try {
    const pending = client.teamDispatch(watch);
    const rejected = assert.rejects(pending, /reset|abort/i);
    await started;
    assert.equal(client.hasActiveRequests(), true);
    client.clear(); release();
    await rejected;
    await assert.rejects(client.teamDispatch(watch), /reset/);
    assert.equal(client.hasActiveRequests(), false);
  } finally { release(); server.closeAllConnections(); await new Promise<void>(r => server.close(() => r())); }
});
