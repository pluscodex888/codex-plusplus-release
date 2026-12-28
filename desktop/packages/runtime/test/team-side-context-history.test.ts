import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { committedTeamSideHistory, freezeTeamTurnHistory, teamSideUserContent, TEAM_SIDE_CONTEXT_NOTE, type CommittedTeamSidePair } from "../src/team/team-side-context-history";
import { TeamContextStore, type TeamHandoffFilePort } from "../src/team/team-context-store";
import { canonicalJSON, teamBytesDigest, TEAM_HISTORY_BYTE_BUDGET } from "../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";

const account = "a".repeat(64);
function pair(n: number, input: unknown[] = [{ type: "text", text: "Earlier request 🧪", text_elements: [{ start: 0, end: 7 }] }]): CommittedTeamSidePair {
  const clientTurnId = n.toString(16).padStart(64, "0"), inputRaw = canonicalJSON(input), reply = "Complete answer " + n;
  return { clientTurnId, sequence: n, nativeTurnId: "native-1", userMessageId: "msg_team_side_user_" + clientTurnId, assistantMessageId: "msg_team_" + clientTurnId,
    inputRaw, inputDigest: teamBytesDigest(inputRaw), reply, replyDigest: teamBytesDigest(reply) };
}
const snapshot = (...entries: CommittedTeamSidePair[]) => committedTeamSideHistory(account, "thread", entries.at(-1)?.sequence ?? 0, entries);

test("independent complete-pair data follows a closed boundary without claiming native chronology or duplicating receipts", () => {
  const base = '[ {"type":"function_call","call_id":"call1","arguments":"{}","opaque":1.0},{"type":"function_call_output","call_id":"call1","output":"done"}]';
  const side = snapshot(pair(1), pair(2)), result = freezeTeamTurnHistory(base, side), items = JSON.parse(result.historyRaw);
  assert.equal(items.length, 3); assert.match(result.historyRaw, /"opaque":1\.0/);
  assert.equal(items[2].role, "user"); assert.ok(items[2].content[0].text.startsWith(TEAM_SIDE_CONTEXT_NOTE));
  const data = JSON.parse(items[2].content[0].text.slice(TEAM_SIDE_CONTEXT_NOTE.length));
  assert.equal(data.entries[0].inputRaw, pair(1).inputRaw); assert.equal(data.entries[0].reply, "Complete answer 1");
  assert.equal(data.entries[0].nativeTurnId, "native-1"); assert.equal(items[2].content[0].type, "input_text");
  assert.equal(result.side.entries[0].inputRaw, pair(1).inputRaw);
  assert.equal(result.historyDigest, teamBytesDigest(result.historyRaw));
  assert.equal(freezeTeamTurnHistory(result.historyRaw, side).historyRaw, result.historyRaw);
  const changed = JSON.parse(result.historyRaw); changed[2].content[0].text = "tampered";
  assert.throws(() => freezeTeamTurnHistory(JSON.stringify(changed), side), /side_history_invalid/);
  const one = pair(1), nativePair = [{ type: "message", id: one.userMessageId, role: "user", content: teamSideUserContent(one.inputRaw) },
    { type: "message", id: one.assistantMessageId, role: "assistant", status: "completed", content: [{ type: "output_text", text: one.reply, annotations: [] }] }];
  assert.equal(freezeTeamTurnHistory(JSON.stringify(nativePair), snapshot(one)).historyRaw, JSON.stringify(nativePair));
  assert.throws(() => freezeTeamTurnHistory(JSON.stringify(nativePair.slice(0, 1)), snapshot(one)), /side_history_invalid/);
  const first = freezeTeamTurnHistory(base, snapshot(pair(1))), second = freezeTeamTurnHistory(first.historyRaw, side);
  assert.equal(JSON.parse(second.historyRaw).length, 4);
  assert.equal(JSON.parse(JSON.parse(second.historyRaw).at(-1).content[0].text.slice(TEAM_SIDE_CONTEXT_NOTE.length)).entries.length, 1);
});

test("unclosed or mismatched tools, wrong watermarks, corrupt replies and over-budget history never silently truncate", () => {
  const side = snapshot(pair(1));
  assert.throws(() => freezeTeamTurnHistory('[{"type":"function_call","call_id":"pending"}]', side), /history_incomplete/);
  assert.throws(() => freezeTeamTurnHistory('[{"type":"function_call_output","call_id":"missing"}]', side), /side_history_invalid/);
  assert.throws(() => freezeTeamTurnHistory('[{"type":"message","status":"in_progress"}]', side), /side_history_invalid/);
  assert.throws(() => committedTeamSideHistory(account, "thread", 0, [pair(1)]), /side_history_invalid/);
  assert.throws(() => snapshot({ ...pair(1), reply: "changed" }), /side_history_invalid/);
  assert.throws(() => freezeTeamTurnHistory('[]', { ...side, accountScope: "b".repeat(64) }), /side_history_invalid/);
  const large = JSON.stringify([{ type: "message", role: "user", content: "x".repeat(TEAM_HISTORY_BYTE_BUDGET - 100) }]);
  assert.ok(Buffer.byteLength(large) < TEAM_HISTORY_BYTE_BUDGET);
  assert.throws(() => freezeTeamTurnHistory(large, side), /history_too_large/);
});

test("conversion preserves text and frozen URLs while local, audio and unknown inputs remain explicit unobserved references", () => {
  const local = { type: "localImage", path: "D:\\must-not-read.png" }, audio = { type: "audio", url: "https://example.test/audio" };
  const raw = canonicalJSON([{ type: "text", text: "exact\ntext🧪", text_elements: [] },
    { type: "image", url: "data:image/png;base64,AA==", detail: "high" }, local, audio, { type: "future", opaque: true }, { type: "image", url: "https://example.test/mutable.png" }]);
  const content = teamSideUserContent(raw);
  assert.deepEqual(content[0], { type: "input_text", text: "exact\ntext🧪" });
  assert.deepEqual(content[1], { type: "input_image", image_url: "data:image/png;base64,AA==", detail: "high" });
  for (const index of [2, 3, 4, 5]) { assert.equal(content[index].type, "input_text"); assert.match(String(content[index].text), /not frozen or loaded/); }
  assert.ok(String(content[2].text).includes(canonicalJSON(local))); assert.ok(String(content[3].text).includes(canonicalJSON(audio)));
});

test("SQLite freezes the first execution history across reopen and rejects another thread or side identity", t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "side-context-")), project = join(root, "project"); mkdirSync(project);
  const registration = { accountScope: account, workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical: resolvePhysicalWorkspace(project) };
  const file: TeamHandoffFilePort = { externalWriterCASVerified: true, read: () => { assert.fail("must not read HANDOFF"); }, compareAndReplace: () => { assert.fail("must not write HANDOFF"); }, inspectCommit: () => "unknown" };
  const open = () => new TeamContextStore(new DatabaseSync(join(root, "store.sqlite")) as unknown as TeamSqliteDatabase, registration, file);
  let store = open(); t.after(() => { store.close(); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const frozen = store.freezePublicTurnHistory("turn", "thread", undefined, () => freezeTeamTurnHistory('[]', snapshot(pair(1))));
  store.close(); store = open();
  assert.deepEqual(store.freezePublicTurnHistory("turn", "thread", undefined, () => { assert.fail("replay must not sample new completed messages"); }), frozen);
  assert.throws(() => store.freezePublicTurnHistory("turn", "other-thread", undefined, () => frozen), /identity_invalid/);
  assert.throws(() => store.freezePublicTurnHistory("turn", "thread", "turn", () => frozen), /identity_invalid/);
  assert.throws(() => store.freezePublicTurnHistory("other", "thread", "wrong", () => frozen), /identity_invalid/);
  store.close();
  const db = new DatabaseSync(join(root, "store.sqlite")), corrupt = { ...frozen, historyRaw: '[{"type":"function_call","call_id":"unfinished"}]' };
  corrupt.historyDigest = teamBytesDigest(corrupt.historyRaw);
  db.prepare("UPDATE team_public_turn_context_history SET history_json=? WHERE client_turn_id='turn'").run(JSON.stringify(corrupt)); db.close();
  store = open();
  assert.throws(() => store.freezePublicTurnHistory("turn", "thread", undefined, () => frozen), /history_incomplete/);
});
