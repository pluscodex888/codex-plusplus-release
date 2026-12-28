import assert from "node:assert/strict";
import WebSocket from "ws";
import { AiOpenToolBridgeClient } from "../src/aiopentool-bridge-client";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamDispatchRequest, TeamDispatchTransport } from "../src/team/team-dispatch-protocol";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";

// Local authenticated-session setup is the sole bridge injection. All business
// calls use the production hello, AEAD frames, owner binding and control mux.
export async function taskFileGateway(ready: any, evidence: any, modelWire = false) {
  assert.equal(ready.schema, "team-public-gateway-fixture/v1");
  assert.equal(ready.platform, "windows"); assert.equal(ready.dispatch_enabled, true);
  assert.ok(ready.model_wire_enabled === undefined || typeof ready.model_wire_enabled === "boolean");
  assert.equal(ready.model_wire_enabled === true, modelWire, "model transport mode must be explicitly shared by both peers");
  const socketURL = new URL(ready.url), controlURL = new URL(ready.fixture_control_url);
  assert.equal(socketURL.protocol, "ws:"); assert.equal(socketURL.hostname, "127.0.0.1");
  assert.equal(socketURL.pathname, "/bridge"); assert.equal(controlURL.protocol, "http:");
  assert.equal(controlURL.hostname, "127.0.0.1"); assert.equal(socketURL.host, controlURL.host);
  assert.ok(typeof ready.nonce === "string" && ready.nonce.length >= 32);
  const key = (name: string) => {
    assert.equal(typeof ready.keys[name], "string");
    const value = Buffer.from(ready.keys[name], "base64url"); assert.equal(value.length, 32); return value;
  };
  const proof = evidence.gateway = { transport: "production AiOpenToolBridgeClient AEAD WS", websockets: 0,
    session_source: "ephemeral authenticated fixture; online login untested", owner: undefined as unknown,
    controls: [] as unknown[], dispatch: [] as unknown[], reads: [] as unknown[], models: [] as unknown[], model_wire_enabled: modelWire,
    connection_diagnostics: [] as unknown[], payload_diagnostics: [] as unknown[], socket_events: [] as unknown[], model_attempts: [] as unknown[],
    cancellation: { method83: "not_triggered", method85: "not_triggered" } };
  const bridge = new AiOpenToolBridgeClient({ teamContextEnabled: true, teamDispatchEnabled: true,
    baseURL: controlURL.origin, deviceID: ready.device_id, clientVersion: "task-file-local-fixture", platform: "windows",
    onConnectionDiagnostic: value => proof.connection_diagnostics.push(value),
    onPayloadDiagnostic: value => proof.payload_diagnostics.push(value),
    sessionProvider: { createSession: async () => ({ sessionID: ready.session_id, expiresAt: ready.expires_at_ms,
      keys: { httpRequest: Buffer.alloc(32), httpResponse: Buffer.alloc(32), wsC2S: key("ws_c2s"), wsS2C: key("ws_s2c"), sign: key("sign") } }) },
    transport: { mode: "direct-alidns-doh", fetch: async () => { throw Error("unexpected HTTP bridge bootstrap/model call"); },
      createWebSocket: url => {
        assert.equal(url.pathname, "/bridge/v2/ws"); const attempt = ++proof.websockets, socket = new WebSocket(socketURL);
        socket.addEventListener("close", event => proof.socket_events.push({ attempt, event: "close", code: event.code, reason: event.reason }));
        socket.addEventListener("error", () => proof.socket_events.push({ attempt, event: "error" }));
        return socket;
      }, close() {} },
  });
  bridge["createTicket"] = async () => "local-fixture-session-already-authenticated";
  try {
    const scope = await bridge.teamAccountScope(AbortSignal.timeout(10000));
    assert.deepEqual(scope.owner, { authority: ready.scope.authority,
      answerUserId: ready.scope.answer_user_id, relayUserId: ready.scope.relay_user_id });
    proof.owner = scope.owner;
    assert.deepEqual(await bridge.teamContextCapabilities(), ["team-context/v1", "team-dispatch/v1"]);
    let lastAck: TeamDispatchRequest | undefined;
    const transport: TeamControlTransport & TeamDispatchTransport = {
      teamContextCapabilities: () => bridge.teamContextCapabilities(),
      teamControl: async (request, signal) => {
        const response = await bridge.teamControl(request, signal);
        proof.controls.push({ method: 82, action: request.action, status: response.status,
          request_sha256: request.body ? teamBytesDigest(request.body) : null });
        return response;
      },
      teamDispatch: async (request, signal) => {
        const response = await bridge.teamDispatch(request, signal);
        const raw = Buffer.from(response.body).toString("utf8");
        proof.dispatch.push({ method: 84, request, status: response.status, raw, sha256: teamBytesDigest(response.body) });
        if (request.action === "ack" && response.status === 200) lastAck = { ...request };
        return response;
      },
    };
    return { controlURL, scope, transport, close: () => bridge.clear(),
      sendModel: async (raw: string, signal: AbortSignal) => {
        assert.equal(modelWire, true, "model wire is explicit opt-in");
        proof.model_attempts.push({ request_sha256: teamBytesDigest(raw), body_bytes: Buffer.byteLength(raw) });
        const response = await bridge.fetch("/v1/responses", { method: "POST", body: raw, signal,
          headers: { "Content-Type": "application/json" } });
        proof.models.push({ method: 21, path: "/v1/responses", request_sha256: teamBytesDigest(raw), status: response.status,
          step_id: response.headers.get("X-AiOpenTool-Team-Step-Id") });
        return response;
      },
      assertScope: (value: TeamOwnerScopeSnapshot) => assert.equal(bridge.isTeamAccountScopeCurrent(value), true),
      readCapabilities: async (signal: AbortSignal) => {
        const response = await bridge.teamRead("capabilities", undefined, signal);
        proof.reads.push({ resource: "capabilities", status: response.status, raw: response.body }); return response;
      },
      verifyDispatch: async (journals: { acks: any[]; records: any[] }[]) => {
        assert.ok(lastAck, "the actual durable inbox must have sent an ACK before probing status");
        const ack = { ...lastAck };
        assert.ok(journals.some(journal => journal.acks.some(row => row.ack_id === ack.ackId
          && row.observed_event_id === ack.observedEventId && row.confirmed === 1)
          && journal.records.some(row => row.dispatch_id === ack.dispatchId && row.task_id === ack.taskId
            && row.task_revision === ack.taskRevision)), "only replay an already durable, confirmed receipt");
        const check = async (request: TeamDispatchRequest) => {
          const response = await transport.teamDispatch(request, AbortSignal.timeout(10000));
          assert.equal(response.status, 200, Buffer.from(response.body).toString("utf8"));
          assert.equal(JSON.parse(Buffer.from(response.body).toString("utf8")).success, true);
        };
        // Same stable ACK ID + observed event; never ACK an acknowledged event.
        await check(ack);
        const { ackId: _ack, observedEventId: _observed, ...status } = ack;
        await check({ ...status, action: "status" });
        await check({ action: "watch", runId: ack.runId, sessionId: ack.sessionId, workspaceEpoch: ack.workspaceEpoch,
          runVersion: ack.runVersion, workerEpoch: ack.workerEpoch, afterEventId: "0", limit: 100 });
        assert.equal(proof.websockets, 1);
      },
    };
  } catch (error) { bridge.clear(); throw error; }
}
