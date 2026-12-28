import assert from "node:assert/strict";
import test from "node:test";
import { encodeTeamControl, validateTeamControl, type TeamControlRequest } from "../src/team/team-control-protocol";
import { typedTeamClient } from "../src/team/team-control-client";
const id = "a".repeat(32);
const requests: TeamControlRequest[] = [
  { action: "visual_display_challenge_create", runId: id, candidateId: id, body: Buffer.from("{}") },
  { action: "visual_display_receipt_record", candidateId: id, body: Buffer.from("{}") },
];
test("display actions keep eleven wire fields and exact selectors/32KiB body", () => {
  for (const request of requests) {
    for (const size of [1, 32768]) assert.ok(encodeTeamControl({ ...request, body: Buffer.alloc(size) }).length > size);
    for (const size of [0, 32769]) assert.throws(() => validateTeamControl({ ...request, body: Buffer.alloc(size) }), /body_invalid/);
    for (const field of ["projectId", "taskId", "artifactId", "bridgeId", "contextReceiptId"])
      assert.throws(() => validateTeamControl({ ...request, [field]: id }), /invalid/);
    assert.throws(() => validateTeamControl({ ...request, afterSequence: "1" }), /cursor_invalid/);
    for (const candidateId of ["", "F".repeat(32), "../challenge?other=1"])
      assert.throws(() => validateTeamControl({ ...request, candidateId }), /invalid/);
    assert.throws(() => validateTeamControl({ ...request, runId: request.runId ? undefined : id }), /selectors_invalid/);
  }
  for (const action of ["visual_display_approve", "visual_display_revoke", "visual_design_candidate_approve"])
    assert.throws(() => validateTeamControl({ ...requests[1], action } as TeamControlRequest), /action_invalid/);
});
test("display negotiation and typed transport preserve original proof bytes", async () => {
  for (const request of requests) {
    let sent = 0; const body = Buffer.from("{\n\"raw\":\"设计\"}\n");
    const transport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (value: TeamControlRequest) => {
      sent++; assert.equal(value.action, request.action); assert.deepEqual(value.body, body);
      return { status: 409, body: Buffer.from("{\n\"error\":\"expired\"}\n") };
    } };
    const { action, body: _, ...selectors } = request;
    const response = await typedTeamClient(transport)(action, body, selectors); assert.equal(response.status, 409); assert.equal(sent, 1);
    await assert.rejects(typedTeamClient({ ...transport, teamContextCapabilities: async () => [] })(action, body, selectors), /not_negotiated/);
    assert.equal(sent, 1);
  }
});
