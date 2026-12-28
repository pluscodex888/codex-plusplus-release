import assert from "node:assert/strict";
import test from "node:test";
import { parse } from "protobufjs";
import {
  TEAM_READ_METHOD, TEAM_READ_CANCEL_METHOD, TEAM_READ_MAX_BODY_BYTES, TEAM_READ_PROTOCOL,
  TeamReadResponseCollector, assertTeamReadNegotiated, encodeTeamReadRequest, encodeTeamReadCancel, teamReadId,
} from "../src/team/team-read-protocol";

test("team-read request bytes retain canonical field numbers and exact int64 identity", () => {
  const schema = parse(`syntax = "proto3";
    message TeamReadRequest { uint32 protocol_version=1; string resource=2; uint64 team_id=3; }
    message CancelRequest { string target_request_id=1; }`).root;
  const type = schema.lookupType("TeamReadRequest");
  for (const resource of ["capabilities", "instances"] as const) {
    assert.deepEqual(type.toObject(type.decode(encodeTeamReadRequest(resource)), { longs: String }),
      { protocolVersion: 1, resource, teamId: "0" });
  }
  const id = "9223372036854775807";
  assert.deepEqual(type.toObject(type.decode(encodeTeamReadRequest("instance", id)), { longs: String }),
    { protocolVersion: 1, resource: "instance", teamId: id });
  const cancel = schema.lookupType("CancelRequest");
  assert.equal(cancel.decode(encodeTeamReadCancel("read-request-1")).toJSON().targetRequestId, "read-request-1");
});

test("reserved resources, unsafe IDs, and cross-resource team IDs fail before transport", () => {
  for (const id of [0, -1, 1.5, 9007199254740992, "01", "-1", "9223372036854775808", "1?owner=2", undefined]) {
    assert.throws(() => encodeTeamReadRequest("instance", id));
  }
  assert.equal(teamReadId(42), "42");
  assert.throws(() => encodeTeamReadRequest("instances", "4"));
  assert.throws(() => encodeTeamReadRequest("/admin" as never));
  assert.throws(() => encodeTeamReadCancel("short"));
  assert.throws(() => encodeTeamReadCancel("x".repeat(129)));
});

test("discovery requires explicit local enable and current connection negotiation", () => {
  assert.throws(() => assertTeamReadNegotiated(false, [TEAM_READ_PROTOCOL]));
  assert.throws(() => assertTeamReadNegotiated(true, []));
  assert.doesNotThrow(() => assertTeamReadNegotiated(true, [TEAM_READ_PROTOCOL]));
});

function frame(data: Uint8Array, final = false, overrides: Record<string, unknown> = {}) {
  return { requestId: "read-request-1", method: TEAM_READ_METHOD, eventType: "json", upstreamStatus: 200, data, final, ...overrides };
}

test("collector correlates ID and method and waits for final, including split UTF-8", () => {
  const collector = new TeamReadResponseCollector("read-request-1");
  const body = Buffer.from('{"name":"团队"}');
  assert.equal(collector.accept(frame(Buffer.from("bad"), true, { method: 20 })), null);
  assert.equal(collector.accept(frame(Buffer.from("bad"), true, { requestId: "another-request" })), null);
  assert.equal(collector.accept(frame(body.subarray(0, 10))), null);
  assert.deepEqual(collector.accept(frame(body.subarray(10), true)), { status: 200, body: body.toString() });
  assert.throws(() => collector.accept(frame(Buffer.alloc(0), true)), /already ended/);
});

test("collector preserves non-200 response and cancellation ACK as separate requests", () => {
  const collector = new TeamReadResponseCollector("read-request-1");
  const body = Buffer.from('{"error":{"code":"team_bridge_disabled"}}');
  assert.deepEqual(collector.accept(frame(body, true, { upstreamStatus: 503 })), { status: 503, body: body.toString() });
  const cancel = new TeamReadResponseCollector("read-cancel-1", TEAM_READ_CANCEL_METHOD);
  assert.deepEqual(cancel.accept(frame(Buffer.from('{"cancel_requested":true}'), true, {
    requestId: "read-cancel-1", method: TEAM_READ_CANCEL_METHOD, upstreamStatus: 202,
  })), { status: 202, body: '{"cancel_requested":true}' });
});

test("collector rejects inconsistent metadata, truncation budgets, and malformed UTF-8", () => {
  const status = new TeamReadResponseCollector("read-request-1");
  status.accept(frame(Buffer.from("{")));
  assert.throws(() => status.accept(frame(Buffer.from("}"), true, { upstreamStatus: 503 })), /metadata/);
  const large = new TeamReadResponseCollector("read-request-1");
  large.accept(frame(Buffer.alloc(TEAM_READ_MAX_BODY_BYTES)));
  assert.throws(() => large.accept(frame(Buffer.from("x"), true)), /1 MiB/);
  const utf8 = new TeamReadResponseCollector("read-request-1");
  assert.throws(() => utf8.accept(frame(Buffer.from([0xc3]), true)), /UTF-8/);
  const aborted = new TeamReadResponseCollector("read-request-1");
  aborted.accept(frame(Buffer.from("{")));
  aborted.abort();
  assert.throws(() => aborted.accept(frame(Buffer.from("}"), true)), /ended/);
});
