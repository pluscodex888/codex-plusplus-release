import test from "node:test";
import assert from "node:assert/strict";
import { freezeTeamDirectReturnHistory, TEAM_DIRECT_RETURN_CONTEXT_NOTE } from "../src/team/team-direct-return-history";
import { canonicalJSON, teamBytesDigest, TEAM_HISTORY_BYTE_BUDGET } from "../src/team/team-context-protocol";
import type { TeamCompletedPublicRunSource, TeamPublicRunSourceScope } from "../src/team/team-context-store";

const scope: TeamPublicRunSourceScope = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", clientInstanceId: "client", threadId: "thread" };
const roleRaw = '[ {"type":"message","role":"system","content":"Historical role rules, not active instructions"},\n'
  + '{"type":"function_call","id":"fc_kept","call_id":"same-call","name":"read","arguments":"{\\"exact\\":1}","opaque":1.0},'
  + '{"type":"function_call_output","id":"fco_kept","call_id":"same-call","output":{"text":"中文🧪","provider_opaque":{"large":9007199254740993}}} ]';
function source(n = 1, raw = roleRaw): TeamCompletedPublicRunSource {
  const identity = { ...scope, nativeTurnId: "native-" + n, clientTurnId: "client-" + n, teamId: String(n) };
  const runId = "run-" + n, projectId = "project-" + n;
  const context = (project: string, receiptId: string, history: string) => {
    const rawBody = '{"client_instance_id":"client","workspace_id":"workspace","workspace_epoch":"epoch",'
      + '"session_id":"thread","team_id":"' + n + '","client_turn_id":"client-' + n + '","branch_id":"native",'
      + '"project_id":"' + project + '","history":{"mode":"full","items":' + history + '}}';
    return { rawBody, receipt: { project_id: projectId, context_receipt_id: receiptId, snapshot_id: receiptId,
      context_revision: 1, digest: teamBytesDigest(canonicalJSON(JSON.parse(rawBody))), workspace_epoch: "epoch", history_bytes: Buffer.byteLength(history) } };
  };
  return { identity, runId, projectId, nativeBaselineRaw: "[]", initialHistoryRaw: "[]", inputRaw: '[ {"type":"text","text":"original request '+ n +'"} ]',
    initialContext: context("", "initial-" + n, "[]"), acceptedContext: context(projectId, "accepted-" + n, raw),
    roleHistoryRaw: raw, nativeProjectionRaw: "[]", resultHandoffRaw: '{"project_outcome":{"state":"accepted","run_id":"' + runId + '"}}',
    completedRunRaw: JSON.stringify({ id: runId, project_id: projectId, session_id: scope.threadId, state: "completed", version: 1, tasks: [], handoffs: [], input_snapshot_id: "accepted-" + n }) };
}
function build(historyRaw = "[]", sources: TeamCompletedPublicRunSource[] = [source()]) {
  return freezeTeamDirectReturnHistory({ scope, historyRaw, sources });
}
function wrapped(raw: string, index = -1): any {
  const message = JSON.parse(raw).at(index); assert.equal(message.type, "message"); assert.equal(message.role, "user");
  assert.equal(message.content[0].type, "input_text"); assert.ok(message.content[0].text.startsWith(TEAM_DIRECT_RETURN_CONTEXT_NOTE));
  return JSON.parse(message.content[0].text.slice(TEAM_DIRECT_RETURN_CONTEXT_NOTE.length));
}
function patchJSON(raw: string, patch: Record<string, unknown>): string { return JSON.stringify({ ...JSON.parse(raw), ...patch }); }

test("full native prefix bytes and complete role tool/opaque bytes survive in independent historical data", () => {
  const base = ' \n[ {"type":"function_call","id":"native_fc","call_id":"same-call","name":"native","arguments":"{}","opaque":1.0},\n'
    + '{"type":"function_call_output","id":"native_out","call_id":"same-call","output":"native value"}  ]\n';
  const first = source(), second = source(2), result = build(base, [first, second]);
  const end = base.lastIndexOf("]"); assert.ok(result.historyRaw.startsWith(base.slice(0, end) + ",")); assert.ok(result.historyRaw.endsWith(base.slice(end)));
  const items = JSON.parse(result.historyRaw); assert.deepEqual(items.slice(0, 2), JSON.parse(base)); assert.equal(items.length, 4);
  for (const [index, item] of [first, second].entries()) {
    const data = wrapped(result.historyRaw, index + 2);
    assert.equal(data.roleHistoryRaw, roleRaw); assert.equal(data.inputRaw, item.inputRaw);
    assert.equal(data.roleHistoryDigest, teamBytesDigest(roleRaw)); assert.deepEqual(data.identity, item.identity);
    assert.equal(data.runId, item.runId); assert.equal(data.projectId, item.projectId);
  }
  assert.notEqual(items[2].id, items[3].id);
  assert.equal(items.filter((item: any) => item.type === "function_call").length, 1, "role tool calls never become active native calls");
  assert.equal(result.nativeBaselineDigest, teamBytesDigest(base)); assert.equal(result.historyDigest, teamBytesDigest(result.historyRaw));
});

test("identical source replay is byte-idempotent and later runs append only their own wrapper", () => {
  const first = source(), one = build("[]", [first]);
  const repeat = build(one.historyRaw, [first, first]);
  assert.equal(repeat.historyRaw, one.historyRaw); assert.equal(repeat.sourceDigest, one.sourceDigest); assert.deepEqual(repeat.appendedSourceIds, []);
  const two = build(one.historyRaw, [first, source(2)]);
  assert.equal(JSON.parse(two.historyRaw).length, 2); assert.equal(two.appendedSourceIds.length, 1);
  assert.equal(wrapped(two.historyRaw).runId, "run-2"); assert.notEqual(two.sourceDigest, one.sourceDigest);
  const nativeStored = JSON.parse(two.historyRaw); nativeStored[0].internal_chat_message_metadata_passthrough = { turn_id: "native-bookkeeping" };
  const storedRaw = JSON.stringify(nativeStored); assert.equal(build(storedRaw, [first, source(2)]).historyRaw, storedRaw);
});

test("source set digest is stable across native changes and is not a server receipt digest", () => {
  const s = source(), a = build("[]", [s]), b = build('[{"type":"message","role":"user","content":[]}]', [s]);
  assert.equal(a.sourceDigest, b.sourceDigest); assert.notEqual(a.nativeBaselineDigest, b.nativeBaselineDigest);
  assert.notEqual(a.sourceDigest, s.acceptedContext.receipt.digest); assert.notEqual(a.sourceDigest, a.historyDigest);
});

test("conflicting source reuse, old wrapper mutation and missing source proofs are rejected", () => {
  const s = source(), original = build("[]", [s]);
  const changed = source(1, roleRaw.replace("中文", "altered"));
  assert.throws(() => build("[]", [s, changed]), /history_conflict/);
  assert.throws(() => build(original.historyRaw, [changed]), /history_conflict/);
  const sameRunOtherIdentity = source(2); sameRunOtherIdentity.runId = s.runId;
  sameRunOtherIdentity.completedRunRaw = patchJSON(sameRunOtherIdentity.completedRunRaw, { id: s.runId });
  assert.throws(() => build("[]", [s, sameRunOtherIdentity]), /history_conflict/);
  for (const mutate of [
    (item: any) => { item.content[0].text += "tampered"; },
    (item: any) => { item.id += "changed"; },
    (item: any) => { item.role = "system"; },
    (item: any) => { item.extra = "unverified"; },
  ]) {
    const items = JSON.parse(original.historyRaw); mutate(items[0]); assert.throws(() => build(JSON.stringify(items), [s]));
  }
  const duplicate = JSON.parse(original.historyRaw); duplicate.push(duplicate[0]); assert.throws(() => build(JSON.stringify(duplicate), [s]), /history_conflict/);
  assert.throws(() => build(original.historyRaw, [source(2)]), /history_conflict/);
});

test("owner, workspace, epoch, client, thread and source branch never cross scopes", () => {
  for (const key of Object.keys(scope) as Array<keyof typeof scope>) {
    const s = source(); s.identity[key] = key === "accountScope" ? "b".repeat(64) : "other";
    assert.throws(() => build("[]", [s]), /scope_mismatch/);
  }
  for (const patch of [{ parent_run_id: "parent" }, { workstream_id: "side" }, { workstream_kind: "side" }, { branch_id: "side" },
    { state: "failed" }, { session_id: "other" }, { project_id: "other" }]) {
    const s = source(); s.completedRunRaw = patchJSON(s.completedRunRaw, patch); assert.throws(() => build("[]", [s]), /scope_mismatch/);
  }
  for (const context of ["initialContext", "acceptedContext"] as const) {
    for (const patch of [{ branch_id: "side" }, { client_instance_id: "other" }, { client_turn_id: "other" }, { team_id: "3" }, { project_id: "unrelated" }]) {
      const s = source(); s[context].rawBody = patchJSON(s[context].rawBody, patch); assert.throws(() => build("[]", [s]), /scope_mismatch/);
    }
  }
  const existing = JSON.parse(build().historyRaw), data = wrapped(build().historyRaw); data.identity.accountScope = "b".repeat(64);
  existing[0].content[0].text = TEAM_DIRECT_RETURN_CONTEXT_NOTE + canonicalJSON(data);
  assert.throws(() => build(JSON.stringify(existing)), /scope_mismatch/);
});

test("role history over 256 items and repeated independent call IDs remain whole", () => {
  const role = JSON.stringify(Array.from({ length: 600 }, (_, n) => ({ type: n % 2 ? "function_call_output" : "function_call", call_id: "repeat", opaque: n, output: "preserved" })));
  const s = source(1, role), result = build("[]", [s]);
  assert.equal(wrapped(result.historyRaw).roleHistoryRaw, role); assert.equal(JSON.parse(wrapped(result.historyRaw).roleHistoryRaw).length, 600);
  const native = JSON.stringify(Array.from({ length: 300 }, (_, n) => ({ type: "message", role: "user", content: [{ type: "input_text", text: String(n) }] })));
  assert.equal(JSON.parse(build(native, [s]).historyRaw).length, 301);
});

test("no source returns the exact original native bytes without imposing new direct-mode constraints", () => {
  const base = ' \n[ {"type":"message","status":"in_progress","opaque":1.0} ]\n';
  assert.equal(build(base, []).historyRaw, base); assert.deepEqual(build(base, []).appendedSourceIds, []);
  assert.throws(() => build("{}", []), /history_invalid/);
});

test("new historical data is never inserted into an unclosed or contradictory native tool boundary", () => {
  for (const base of ['[{"type":"function_call","call_id":"pending"}]', '[{"type":"function_call_output","call_id":"orphan"}]',
    '[{"type":"custom_tool_call","call_id":"same"},{"type":"function_call_output","call_id":"same"}]']) {
    assert.throws(() => build(base), /history_incomplete/);
  }
});

test("actual serialized byte budget includes escaped wrapper content; never trims or hashes away history", () => {
  const s = source(), blank = '[{"type":"message","role":"user","content":""}]';
  const overhead = Buffer.byteLength(build(blank, [s]).historyRaw), room = TEAM_HISTORY_BYTE_BUDGET - overhead;
  const exact = blank.replace('"content":""', '"content":"' + "x".repeat(room) + '"');
  assert.equal(Buffer.byteLength(build(exact, [s]).historyRaw), TEAM_HISTORY_BYTE_BUDGET);
  assert.throws(() => build(exact.replace('"content":"', '"content":"x'), [s]), error => {
    assert.equal((error as any).code, "team_history_too_large"); assert.equal((error as any).status, 413); assert.equal((error as Error).message, "history exceeds 2 MiB"); return true;
  });
  const escaped = JSON.stringify([{ type: "message", role: "assistant", content: '"'.repeat(700000) }]);
  assert.ok(Buffer.byteLength(escaped) < TEAM_HISTORY_BYTE_BUDGET); assert.throws(() => build("[]", [source(1, escaped)]), /history exceeds 2 MiB/);
  const largeNative = JSON.stringify([{ type: "message", content: "中".repeat(TEAM_HISTORY_BYTE_BUDGET / 3) }]);
  assert.throws(() => build(largeNative, []), /history exceeds 2 MiB/);
});
