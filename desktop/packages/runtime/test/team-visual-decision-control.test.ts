import assert from "node:assert/strict";
import test from "node:test";
import { parse } from "protobufjs";
import { encodeTeamControl, validateTeamControl, type TeamControlRequest } from "../src/team/team-control-protocol";
import { typedTeamClient } from "../src/team/team-control-client";
const id = "a".repeat(32);
const requests: TeamControlRequest[] = [
  { action: "visual_decision_submit", runId: id, candidateId: id, body: Buffer.from("{}") },
  { action: "visual_decision_get", projectId: id, candidateId: id },
  { action: "visual_decision_lookup", projectId: id, candidateId: ".original:key-1" },
  { action: "visual_decision_revoke", projectId: id, candidateId: id, body: Buffer.from("{}") },
  { action: "visual_decision_revoke_context", projectId: id, candidateId: id, body: Buffer.from('{"schema":"team-visual-revoke-context/v1"}') },
];
test("decision control preserves exact selectors, old eleven fields and original UTF8", async t => {
  const type = parse(`syntax="proto3"; message Control { uint32 version=1; string action=2; string project=3; string run=4; string candidate=5; bytes body=6; uint64 after=7; string task=8; string artifact=9; string bridge=10; string receipt=11; }`).root.lookupType("Control");
  for (const request of requests) await t.test(request.action, async () => {
    const original = Buffer.from("{\n  \"原始\":\"批准\"\n}\n");
    const body = request.body ? original : undefined;
    const decoded = type.toObject(type.decode(encodeTeamControl({ ...request, body })), { defaults: true, longs: String });
    assert.equal(decoded.version, 1); assert.equal(decoded.action, request.action);
    assert.equal(decoded.project, request.projectId ?? ""); assert.equal(decoded.run, request.runId ?? "");
    assert.equal(decoded.candidate, request.candidateId); assert.equal(decoded.after, "0");
    for (const key of ["task", "artifact", "bridge", "receipt"]) assert.equal(decoded[key], "");
    assert.deepEqual(Buffer.from(decoded.body), body ?? Buffer.alloc(0));
    let calls = 0;
    const transport = { teamContextCapabilities: async () => ["team-context/v1"], async teamControl(sent: TeamControlRequest) {
      calls++; assert.deepEqual(sent, { ...request, body });
      return { status: 409, body: Buffer.from("{\n\"conflict\":true}\n") };
    } };
    const { action, body: _body, ...selectors } = request;
    const response = await typedTeamClient(transport)(action, body, selectors);
    assert.equal(response.status, 409); assert.equal(calls, 1);
    assert.equal(Buffer.from(response.body).toString(), "{\n\"conflict\":true}\n");
    await assert.rejects(typedTeamClient({ ...transport, teamContextCapabilities: async () => [] })(action, body, selectors), /not_negotiated/);
    assert.equal(calls, 1);
  });
});
test("lookup key is only a bounded query selector; no other action relaxes registry IDs", () => {
  for (const candidateId of [".", "_", ":", "-", "A".repeat(128), "key.with:parts-2_"])
    validateTeamControl({ ...requests[2], candidateId });
  for (const candidateId of ["", "a".repeat(129), "key?x=1", "key&x=1", "../key", "key%26x", "键", "bad\n"])
    assert.throws(() => validateTeamControl({ ...requests[2], candidateId }), /invalid/);
  for (const request of [requests[0], requests[1], requests[3], requests[4]])
    for (const candidateId of [".original:key-1", id + "\n"])
      assert.throws(() => validateTeamControl({ ...request, candidateId }), /id_invalid/);
});
test("decision writes have a 32KiB budget and reads never carry bodies or extra selectors", () => {
  for (const request of requests) {
    if (request.body) {
      for (const size of [1, 32768]) validateTeamControl({ ...request, body: Buffer.alloc(size) });
      for (const size of [0, 32769]) assert.throws(() => validateTeamControl({ ...request, body: Buffer.alloc(size) }), /body_invalid/);
    } else assert.throws(() => validateTeamControl({ ...request, body: Buffer.from("{}") }), /body_invalid/);
    for (const field of ["taskId", "artifactId", "contextReceiptId", "bridgeId"])
      assert.throws(() => validateTeamControl({ ...request, [field]: id }), /invalid/);
    const required = request.runId ? "runId" : "projectId", forbidden = request.runId ? "projectId" : "runId";
    assert.throws(() => validateTeamControl({ ...request, [required]: undefined }), /selectors_invalid/);
    assert.throws(() => validateTeamControl({ ...request, [forbidden]: id }), /selectors_invalid/);
    assert.throws(() => validateTeamControl({ ...request, afterSequence: "1" }), /cursor_invalid/);
  }
});
