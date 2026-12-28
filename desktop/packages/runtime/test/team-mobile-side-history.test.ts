import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, rmSync } from "node:fs";
import { resolve, join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamNativeSideCoordinator } from "../src/team/team-native-side-coordinator";
import { TeamMobileSideHistory, TEAM_MOBILE_SIDE_CHUNK_BYTES, type TeamMobileSideHistoryPorts } from "../src/team/team-mobile-side-history";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";

function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^[DG]:\\team-scratch\\/i);
  const directory = mkdtempSync(join(temp, "mobile-side-history-")), db = new DatabaseSync(join(directory, "journal.sqlite"));
  let current: TeamOwnerScopeSnapshot = { accountScope: "a".repeat(64), generation: 1,
    owner: { authority: "https://example.test", answerUserId: "a", relayUserId: "1" } };
  const assertScope = (scope: TeamOwnerScopeSnapshot) => { if (scope !== current) throw new Error("team_owner_scope_stale"); };
  const coordinator = new TeamNativeSideCoordinator({ database: db as unknown as TeamSqliteDatabase, assertScope,
    capture: input => ({ clientTurnId: teamBytesDigest(canonicalJSON(["team-workstream/v1", input.ownerScope.accountScope, input.threadId, input.parentRunId, input.messageId])),
      threadId: input.threadId, parentRunId: input.parentRunId, nativeTurnId: input.expectedNativeTurnId, messageId: input.messageId, inputRaw: canonicalJSON(input.input), model: "team:1" }),
    execute: async () => { assert.fail("history read cannot execute"); }, lookupRun: async () => { assert.fail("history read cannot recover"); },
    readRun: async () => { assert.fail("history read cannot query or reconcile a run"); },
  });
  const ports: TeamMobileSideHistoryPorts = { ownerScope: async () => current, assertScope,
    readPage: (scope, thread, before) => coordinator.readPage(scope, thread, before), readMessage: (scope, id) => coordinator.readMessage(scope, id) };
  t.after(() => { db.close(); assert.ok(directory.startsWith(temp + "\\")); rmSync(directory, { recursive: true, force: true }); });
  return { history: new TeamMobileSideHistory(ports), ports,
    admit: (message: string, input: unknown[] = [{ type: "text", text: message }]) => coordinator.admit({ ownerScope: current, threadId: "thread", parentRunId: "1".repeat(32),
      expectedNativeTurnId: "native-main", messageId: message, input, origin: "mobile", fingerprintId: "chatgpt-26.911.7940",
      correlation: { requestId: message, commandId: message, connectionId: "pipe", hostId: "local" } }),
    update: (id: string, fields: Record<string, unknown>) => {
      const row = JSON.parse(String(db.prepare("SELECT record_json FROM team_native_side_messages WHERE client_turn_id=?").get(id)!.record_json));
      Object.assign(row, fields); db.prepare("UPDATE team_native_side_messages SET record_json=? WHERE client_turn_id=?").run(JSON.stringify(row), id);
    },
    changeOwner: () => { current = { ...current, generation: current.generation + 1, accountScope: "b".repeat(64) }; },
  };
}

test("independent metadata and byte chunks restore complete large Unicode input/reply without native timestamps", async t => {
  const f = fixture(t), input = [{ type: "text", text: "用户输入🧪".repeat(25_000) }], reply = "完整旁路答复🧪".repeat(50_000);
  const admitted = f.admit("large", input);
  f.update(admitted.clientTurnId, { state: "completed", reply, replyDigest: teamBytesDigest(reply), completionScope: "turn" });
  const page = await f.history.read({ threadId: "thread" }), item = page.items[0];
  assert.equal(page.olderThan, null); assert.equal(item.state, "completed"); assert.equal(item.nativeTurnId, "native-main");
  assert.equal("createdAt" in item, false); assert.equal("turnId" in item, false); assert.ok(Buffer.byteLength(JSON.stringify(page)) < 2048);
  for (const field of ["input", "reply"] as const) {
    const description = item[field]!, parts: Buffer[] = []; let offset: number | null = 0;
    do {
      const chunk = await f.history.content({ threadId: "thread", id: item.id, field, offset, expectedDigest: description.sha256 });
      assert.equal(chunk.offset, offset); assert.equal(chunk.byteLength, description.byteLength); assert.equal(chunk.sha256, description.sha256);
      const part = Buffer.from(chunk.dataBase64, "base64"); assert.ok(part.length <= TEAM_MOBILE_SIDE_CHUNK_BYTES);
      assert.ok(Buffer.byteLength(JSON.stringify({ result: chunk })) < 524_288); parts.push(part); offset = chunk.nextOffset;
    } while (offset !== null);
    const bytes = Buffer.concat(parts); assert.equal(bytes.length, description.byteLength); assert.equal(teamBytesDigest(bytes), description.sha256);
    if (field === "input") assert.deepEqual(JSON.parse(bytes.toString("utf8")), input); else assert.equal(bytes.toString("utf8"), reply);
  }
});

test("indexed metadata pagination remains independent and current account scoped", async t => {
  const f = fixture(t); for (let i = 0; i < 22; i++) f.admit("message-" + i);
  const a = await f.history.read({ threadId: "thread" }), b = await f.history.read({ threadId: "thread", before: a.olderThan! }),
    c = await f.history.read({ threadId: "thread", before: b.olderThan! });
  assert.deepEqual([a.items.length, b.items.length, c.items.length], [10, 10, 2]); assert.equal(c.olderThan, null);
  assert.deepEqual([...c.items, ...b.items, ...a.items].map(item => item.sequence), Array.from({ length: 22 }, (_, i) => i + 1));
  f.changeOwner(); assert.deepEqual((await f.history.read({ threadId: "thread" })).items, []);
  await assert.rejects(f.history.content({ threadId: "thread", id: a.items[0].id, field: "input", offset: 0, expectedDigest: a.items[0].input.sha256 }), /not_found/);
});

for (const state of ["queued", "dispatching", "accepted", "failed", "needs_recovery"] as const) test("nonterminal or failed side state does not expose an assistant completion: " + state, async t => {
  const f = fixture(t), row = f.admit(state); f.update(row.clientTurnId, { state, reply: "unverified", replyDigest: teamBytesDigest("unverified"), completionScope: "turn" });
  assert.equal((await f.history.read({ threadId: "thread" })).items[0].reply, undefined);
  await assert.rejects(f.history.content({ threadId: "thread", id: row.clientTurnId, field: "reply", offset: 0, expectedDigest: teamBytesDigest("unverified") }), /reply_unavailable/);
});

test("digest changes, corrupt completion, wrong thread and owner changes cannot leak or mix content", async t => {
  const f = fixture(t), row = f.admit("checks"); f.update(row.clientTurnId, { state: "completed", reply: "original", replyDigest: teamBytesDigest("original"), completionScope: "turn" });
  const item = (await f.history.read({ threadId: "thread" })).items[0], request = { threadId: "thread", id: item.id, field: "reply" as const, offset: 0, expectedDigest: item.reply!.sha256 };
  await assert.rejects(f.history.content({ ...request, threadId: "other" }), /identity_invalid/);
  await assert.rejects(f.history.content({ ...request, offset: -1 }), /content_invalid/);
  await assert.rejects(f.history.content({ ...request, offset: 1000 }), /offset_invalid/);
  f.update(item.id, { reply: "changed", replyDigest: teamBytesDigest("changed") });
  await assert.rejects(f.history.content(request), /content_changed/);
  f.update(item.id, { replyDigest: "0".repeat(64) }); await assert.rejects(f.history.read({ threadId: "thread" }), /reply_invalid/);
  f.update(item.id, { reply: "\ud800", replyDigest: teamBytesDigest("\ud800") });
  await assert.rejects(f.history.read({ threadId: "thread" }), /content_invalid/);
  f.update(item.id, { reply: "changed" });
  f.update(item.id, { replyDigest: teamBytesDigest("changed") });
  const read = f.ports.readMessage; f.ports.readMessage = (scope, id) => { const found = read(scope, id); f.changeOwner(); return found; };
  await assert.rejects(f.history.content({ ...request, expectedDigest: teamBytesDigest("changed") }), /scope_stale/);
});
