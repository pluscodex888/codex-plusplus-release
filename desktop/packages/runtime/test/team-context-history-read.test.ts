import test from "node:test";
import assert from "node:assert/strict";
import { readTeamContextHistory } from "../src/team/team-context-history-read";
import { teamBytesDigest, TEAM_HISTORY_BYTE_BUDGET } from "../src/team/team-context-protocol";
import type { TeamControlRequest, TeamControlTransport } from "../src/team/team-control-protocol";

const original = '[ {"type":"message","role":"user","content":"<>&\u2028\u2029","opaque":9007199254740993}, {"type":"function_call","call_id":"tool-x","name":"read","arguments":"{}"}, {"type":"function_call_output","call_id":"tool-x","id":"result-x","output":"<ok>"} ]';
// Actual encoding/json escape convention; the server fixture separately proves
// these exact bytes through the HTTP controller and durable Go mirror.
const stored = '[{"type":"message","role":"user","content":"\\u003c\\u003e\\u0026\\u2028\\u2029","opaque":9007199254740993},{"type":"function_call","call_id":"tool-x","name":"read","arguments":"{}"},{"type":"function_call_output","call_id":"tool-x","id":"result-x","output":"\\u003cok\\u003e"}]';
function fixture(history = stored) {
  const receipt = { project_id: "2".repeat(32), context_receipt_id: "3".repeat(32), snapshot_id: "3".repeat(32), context_revision: 2,
    digest: "a".repeat(64), workspace_epoch: "epoch", history_bytes: Buffer.byteLength(history) };
  let body = Buffer.from('{"success":true,"data":' + JSON.stringify({ ...receipt, history_digest: teamBytesDigest(history) }).slice(0, -1) + ',"history":' + history + '}}');
  const calls: TeamControlRequest[] = [];
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"],
    teamControl: async request => { calls.push(request); return { status: 200, body }; } };
  return { receipt, transport, calls, changeBody: (raw: string) => { body = Buffer.from(raw); }, get body() { return body.toString(); } };
}
test("reads exact server bytes while preserving full content, tool IDs and large numeric tokens", async () => {
  const f = fixture(); let assertions = 0;
  assert.equal(await readTeamContextHistory({ ...f, expectedHistoryRaw: original, assertScope() { assertions++; } }), stored);
  assert.equal(assertions, 4); // includes the dispatch check after capability negotiation
  assert.deepEqual(f.calls, [{ action: "context_receipt_read", contextReceiptId: f.receipt.context_receipt_id, body: undefined }]);
});
test("rejects receipt substitution, digest corruption, numeric rounding and tool output changes", async () => {
  const a = fixture(); a.changeBody(a.body.replace('"context_revision":2', '"context_revision":3'));
  await assert.rejects(readTeamContextHistory({ ...a, expectedHistoryRaw: original, assertScope() {} }), /receipt_mismatch/);
  const b = fixture(); b.changeBody(b.body.replace('"history_digest":"', '"history_digest":"bad'));
  await assert.rejects(readTeamContextHistory({ ...b, expectedHistoryRaw: original, assertScope() {} }), /history_mismatch/);
  for (const corrupt of [stored.replace('9007199254740993', '9007199254740992'), stored.replace('"id":"result-x"', '"id":"other"'), stored.replace('"call_id":"tool-x"', '"call_id":"other"')]) {
    const f = fixture(corrupt);
    await assert.rejects(readTeamContextHistory({ ...f, expectedHistoryRaw: original, assertScope() {} }), /history_mismatch/);
  }
});
test("rejects duplicate keys, missing array, oversized histories and a failed upstream without resubmission", async () => {
  const f = fixture(); f.changeBody(f.body.replace('"success":true', '"success":true,"success":true'));
  await assert.rejects(readTeamContextHistory({ ...f, expectedHistoryRaw: original, assertScope() {} }), /duplicate/);
  const g = fixture(); g.changeBody(g.body.replace(',"history":' + stored, ''));
  await assert.rejects(readTeamContextHistory({ ...g, expectedHistoryRaw: original, assertScope() {} }), /response_invalid/);
  const h = fixture();
  await assert.rejects(readTeamContextHistory({ ...h, expectedHistoryRaw: '[{"text":"' + 'x'.repeat(TEAM_HISTORY_BYTE_BUDGET) + '"}]', assertScope() {} }), /too_large/);
  assert.equal(h.calls.length, 0);
  let failed = 0; h.transport.teamControl = async () => { failed++; return { status: 503, body: Buffer.from('unavailable') }; };
  await assert.rejects(readTeamContextHistory({ ...h, expectedHistoryRaw: original, assertScope() {} }), /read_failed/);
  assert.equal(failed, 1);
});
test("revoked owner or cancellation cannot release a snapshot after awaiting the server", async () => {
  const f = fixture(); let n = 0;
  await assert.rejects(readTeamContextHistory({ ...f, expectedHistoryRaw: original, assertScope() { if (++n === 3) throw new Error('owner-revoked'); } }), /owner-revoked/);
  const g = fixture(), abort = new AbortController(), control = g.transport.teamControl;
  g.transport.teamControl = async request => { const response = await control(request); abort.abort(new Error('cancelled')); return response; };
  await assert.rejects(readTeamContextHistory({ ...g, signal: abort.signal, expectedHistoryRaw: original, assertScope() {} }), /cancelled/);
});
