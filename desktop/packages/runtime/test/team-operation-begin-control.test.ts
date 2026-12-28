import assert from "node:assert/strict";
import test from "node:test";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { resolve } from "node:path";
import { parse } from "protobufjs";
import { encodeTeamControl, validateTeamControl, TEAM_CONTROL_BODY_LIMIT, type TeamControlRequest } from "../src/team/team-control-protocol";
import { typedTeamClient, TeamControlMultiplexer } from "../src/team/team-control-client";
import { AiOpenToolBridgeSidecarClient } from "../src/aiopentool-bridge-sidecar";

const directory = resolve(__dirname, "../../installer/assets/windows-multinode-proxy/testdata");
const sharedRaw = readFileSync(resolve(directory, "visual-operation-begin-v1.json"));
const fixture = JSON.parse(sharedRaw.toString("utf8"));
const runId = "a".repeat(32), operationId = fixture.read_candidate_id as string;
const body = Buffer.from(JSON.stringify(fixture.begin_body, null, 2) + "\n");
const requests: TeamControlRequest[] = [
  { action: "operation_begin", runId, body }, { action: "operation_start_read", runId, candidateId: operationId },
];
const golden = JSON.parse(readFileSync(resolve(directory, "operation-begin-team-control.json"), "utf8")) as Array<{
  action: string; run_id: string; candidate_id: string; body: string; payload_hex: string;
}>;

test("Begin control shares the NA/Linux fixture and real TS encoder bytes consumed by Go", () => {
  assert.equal(createHash("sha256").update(sharedRaw).digest("hex"), "eeb5fdd27aa91eea16a727ee88eca1a126fa505847b1d0531008ed328d56dd57");
  assert.equal(golden.length, 2);
  const type = parse('syntax="proto3"; message Control { uint32 version=1; string action=2; string project=3; string run=4; string candidate=5; bytes body=6; uint64 after=7; string task=8; string artifact=9; string bridge=10; string receipt=11; }').root.lookupType("Control");
  for (const [i, request] of requests.entries()) {
    const wire = encodeTeamControl(request), decoded = type.toObject(type.decode(wire), { defaults: true, longs: String });
    assert.equal(Buffer.from(wire).toString("hex"), golden[i].payload_hex);
    assert.equal(decoded.version, 1); assert.equal(decoded.action, request.action); assert.equal(decoded.run, runId);
    assert.equal(decoded.candidate, request.candidateId ?? ""); assert.equal(decoded.after, "0");
    for (const selector of ["project", "task", "artifact", "bridge", "receipt"]) assert.equal(decoded[selector], "");
    assert.deepEqual(Buffer.from(decoded.body), request.body ?? Buffer.alloc(0));
    assert.equal(golden[i].body, Buffer.from(request.body ?? []).toString());
  }
  assert.deepEqual(Object.keys(fixture.begin_body).sort(), ["binding_digest", "client_instance_id", "grant_id", "grant_token", "operation_id", "request_digest"]);
});

test("Begin and start read require exact selectors and the existing ordinary control body budget", () => {
  for (const request of requests) {
    for (const field of ["projectId", "taskId", "artifactId", "bridgeId", "contextReceiptId"])
      assert.throws(() => validateTeamControl({ ...request, [field]: runId }), /invalid/);
    for (const run of [undefined, "", runId + "\n", "A".repeat(32), "../run?next=1"])
      assert.throws(() => validateTeamControl({ ...request, runId: run }), /invalid/);
    assert.throws(() => validateTeamControl({ ...request, afterSequence: "1" }), /cursor_invalid/);
  }
  for (const size of [1, TEAM_CONTROL_BODY_LIMIT]) validateTeamControl({ ...requests[0], body: Buffer.alloc(size) });
  for (const value of [undefined, Buffer.alloc(0), Buffer.alloc(TEAM_CONTROL_BODY_LIMIT + 1)])
    assert.throws(() => validateTeamControl({ ...requests[0], body: value }), /body_invalid/);
  assert.throws(() => validateTeamControl({ ...requests[0], candidateId: operationId }), /selectors_invalid/);
  validateTeamControl({ ...requests[1], body: Buffer.alloc(0) });
  assert.throws(() => validateTeamControl({ ...requests[1], body: Buffer.from(" ") }), /body_invalid/);
  for (const candidateId of [undefined, "", "original:key", operationId + "\n", "A".repeat(32), "../op?x=1"])
    assert.throws(() => validateTeamControl({ ...requests[1], candidateId }), /invalid/);
});

test("Begin actions cross actual sidecar local HTTP unchanged and preserve success, recovery facts and conflict bytes", async t => {
  const cases = [
    { request: requests[0], status: 200, response: JSON.stringify(fixture.first_response) + "\n" },
    { request: requests[0], status: 409, response: '{\n"success":false,"error":{"code":"team_operation_already_begun"}}\n' },
    { request: requests[1], status: 200, response: JSON.stringify(fixture.read_started_response) + "\n" },
    { request: requests[1], status: 200, response: JSON.stringify(fixture.read_not_started_response) + "\n" },
  ];
  for (const [index, value] of cases.entries()) await t.test(String(index), async () => {
    const expected = Buffer.from(encodeTeamControl(value.request)); let controls = 0;
    const server = createServer(async (req, res) => {
      assert.equal(req.headers.authorization, undefined); assert.equal(req.headers["x-codexpp-bridge-local-token"], "local-test");
      if (req.url === "/_codexpp/team/capabilities") { res.end('{"capabilities":["team-context/v1"]}'); return; }
      assert.equal(req.method, "POST"); assert.equal(req.url, "/_codexpp/team/control");
      const chunks: Buffer[] = []; for await (const chunk of req) chunks.push(Buffer.from(chunk));
      assert.deepEqual(Buffer.concat(chunks), expected); controls++; res.writeHead(value.status); res.end(value.response);
    });
    await new Promise<void>(resolve => server.listen(0, "127.0.0.1", resolve));
    const address = server.address(); assert.ok(address && typeof address === "object");
    const client = new AiOpenToolBridgeSidecarClient({ teamContextEnabled: true,
      sidecar: { bridgeLocalEndpoint: async () => ({ host: "127.0.0.1", port: address.port, localToken: "local-test" }) } as never,
      baseURL: "https://relay.invalid", statePath: "fixture-state", keyFile: "fixture-key", deviceID: "fixture-device", clientVersion: "test", platform: "windows", route: () => ({ route: "direct" }) });
    try {
      const { action, body, ...selectors } = value.request;
      const reply = await typedTeamClient(client)(action, body, selectors);
      assert.equal(reply.status, value.status); assert.equal(Buffer.from(reply.body).toString(), value.response); assert.equal(controls, 1);
      if (action === "operation_start_read") assert.equal(JSON.parse(Buffer.from(reply.body).toString()).data.may_execute, false);
    } finally { await new Promise<void>((resolve, reject) => server.close(error => error ? reject(error) : resolve())); }
  });
});

test("Begin negotiation and lost acknowledgement never replay the write or turn a start fact into permission", async () => {
  let calls = 0;
  const blocked = typedTeamClient({ teamContextCapabilities: async () => [], teamControl: async () => { calls++; throw Error("unexpected"); } });
  for (const { action, body, ...selectors } of requests) await assert.rejects(blocked(action, body, selectors), /not_negotiated/);
  assert.equal(calls, 0);
  const sent: Array<{ id: string; method: number; payload: Uint8Array }> = [];
  const mux = new TeamControlMultiplexer((id, method, payload) => sent.push({ id, method, payload }));
  const pending = mux.request(requests[0]); mux.close(Error("lost_ack"));
  await assert.rejects(pending, /lost_ack/); assert.equal(sent.length, 1); assert.equal(sent[0].method, 82);
  assert.deepEqual(sent[0].payload, encodeTeamControl(requests[0]));
  await assert.rejects(mux.request(requests[0]), /connection_closed/); assert.equal(sent.length, 1);
  assert.equal(fixture.read_started_response.data.may_execute, false);
});
