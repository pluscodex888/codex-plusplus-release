import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore, type TeamSqliteDatabase } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { TEAM_HISTORY_BYTE_BUDGET, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamHistorySnapshotImportCoordinator, type TeamHistorySnapshotImportPort, type TeamHistorySnapshotImportReceipt, type TeamHistorySnapshotImportRequest } from "../src/team/team-history-snapshot-import";

const historyRaw = '[{"type":"message","role":"user","content":"keep order"},{"type":"function_call","call_id":"call-1","name":"Get-Date","arguments":"{}"},{"type":"function_call_output","call_id":"call-1","output":"ok"}]';
const base = { importId: "import-1", intentId: "6d1929980742046dfbb318ca0dd8ef4b", teamId: "1", projectId: "project-1", sessionId: "session-1", clientInstanceId: "client-1", workspaceId: "workspace-1", workspaceEpoch: "epoch-1", sourceThreadId: "thread-source", targetThreadId: "thread-target", sourceDigest: teamBytesDigest("source-context"), sourceHistoryDigest: teamBytesDigest(historyRaw), targetBaselineDigest: teamBytesDigest("target-baseline"), historyRaw };

function fixture() {
  const root = mkdtempSync(join(resolve(process.env.TEMP!), "team-history-snapshot-import-"));
  const project = join(root, "project"); mkdirSync(project);
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace-1", workspaceEpoch: "epoch-1", projectKey: "project-key", physical: resolvePhysicalWorkspace(project) } as const;
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  return { root, registration, openDatabase };
}
function receipt(input: TeamHistorySnapshotImportRequest, state: TeamHistorySnapshotImportReceipt["state"]): TeamHistorySnapshotImportReceipt {
  return { import_id: input.importId, intent_id: input.intentId, team_id: input.teamId, project_id: input.projectId, session_id: input.sessionId, source_thread_id: input.sourceThreadId, target_thread_id: input.targetThreadId, client_instance_id: input.clientInstanceId, workspace_id: input.workspaceId, workspace_epoch: input.workspaceEpoch, source_digest: input.sourceDigest, source_history_digest: input.sourceHistoryDigest, history_digest: input.sourceHistoryDigest, target_baseline_digest: input.targetBaselineDigest, history_bytes: Buffer.byteLength(input.historyRaw), state };
}

test("complete history snapshot import preserves exact bytes and separates cache from native completion", async t => {
  const f = fixture(), seen: string[] = [], store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const port: TeamHistorySnapshotImportPort = { apply: async input => { seen.push(input.historyRaw); return receipt(input, "cached"); } };
  const result = await new TeamHistorySnapshotImportCoordinator(store, port).import(base);
  assert.equal(result.local.state, "unknown");
  assert.equal(result.local.remoteImportId, base.importId);
  assert.equal(result.local.serverCacheConfirmed, true);
  assert.deepEqual(seen, [historyRaw]);
  store.close();
  const reopened = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  let reads = 0;
  const recovered = await new TeamHistorySnapshotImportCoordinator(reopened, {
    apply: async () => { throw new Error("must not replay cached import"); },
    read: async input => { reads++; return receipt(input, "cached"); },
  }).import(base);
  assert.equal(reads, 1);
  assert.equal(recovered.local.remoteImportId, base.importId);
  assert.equal(reopened.recordNativeHistoryApplied(base.importId, teamBytesDigest("native-target")).state, "committed");
  assert.throws(() => reopened.recordNativeHistoryApplied(base.importId, teamBytesDigest("native-target-2")), /terminal/);
  reopened.close();
  const completed = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  assert.equal(completed.historyImport(base.importId)?.state, "committed");
  completed.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("invalid pairing and byte overflow are rejected before local intent or remote apply", async t => {
  const f = fixture(), calls: string[] = [], store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const port: TeamHistorySnapshotImportPort = { apply: async input => { calls.push(input.importId); return receipt(input, "cached"); } };
  const invalid = { ...base, importId: "invalid-1", historyRaw: '[{"type":"function_call_output","call_id":"missing","output":"x"}]', sourceHistoryDigest: teamBytesDigest('[{"type":"function_call_output","call_id":"missing","output":"x"}]') };
  await assert.rejects(new TeamHistorySnapshotImportCoordinator(store, port).import(invalid), /tool result ID/);
  const oversizedRaw = JSON.stringify([{ type: "message", content: "x".repeat(TEAM_HISTORY_BYTE_BUDGET) }]);
  const oversized = { ...base, importId: "oversized-1", historyRaw: oversizedRaw, sourceHistoryDigest: teamBytesDigest(oversizedRaw) };
  await assert.rejects(new TeamHistorySnapshotImportCoordinator(store, port).import(oversized), /exceeds byte budget/);
  assert.deepEqual(calls, []); assert.equal(store.historyImport("invalid-1"), undefined); assert.equal(store.historyImport("oversized-1"), undefined);
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("unknown import is not replayed without a receipt reader", async t => {
  const f = fixture(), calls: string[] = [], store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const port: TeamHistorySnapshotImportPort = { apply: async input => { calls.push(input.importId); return receipt(input, "unknown"); } };
  const coordinator = new TeamHistorySnapshotImportCoordinator(store, port);
  const first = await coordinator.import(base); assert.equal(first.local.state, "unknown");
  await assert.rejects(coordinator.import(base), /cannot be replayed/);
  assert.deepEqual(calls, ["import-1"]);
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("receipt mismatch leaves the attempted import unknown", async t => {
  const f = fixture(), store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const port: TeamHistorySnapshotImportPort = { apply: async input => ({ ...receipt(input, "cached"), target_baseline_digest: teamBytesDigest("wrong") }) };
  await assert.rejects(new TeamHistorySnapshotImportCoordinator(store, port).import(base), /receipt does not match/);
  assert.equal(store.historyImport(base.importId)?.state, "unknown");
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("receipt identity mismatch cannot commit a different team or workspace", async t => {
  const f = fixture(), store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const port: TeamHistorySnapshotImportPort = { apply: async input => ({ ...receipt(input, "cached"), team_id: "2", workspace_id: "other-workspace" }) };
  await assert.rejects(new TeamHistorySnapshotImportCoordinator(store, port).import(base), /receipt does not match/);
  assert.equal(store.historyImport(base.importId)?.state, "unknown");
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("receipt import ID must equal the stable client import ID", async t => {
  const f = fixture(), store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const port: TeamHistorySnapshotImportPort = { apply: async input => ({ ...receipt(input, "cached"), import_id: "other-import" }) };
  await assert.rejects(new TeamHistorySnapshotImportCoordinator(store, port).import(base), /receipt does not match/);
  assert.equal(store.historyImport(base.importId)?.state, "unknown");
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("apply failure is durably unknown and the retry only reads the remote ledger", async t => {
  const f = fixture(), store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  let applies = 0, reads = 0;
  const coordinator = new TeamHistorySnapshotImportCoordinator(store, {
    apply: async () => { applies++; throw new Error("connection reset after upload"); },
    read: async input => { reads++; return receipt(input, "cached"); },
  });
  await assert.rejects(coordinator.import(base), /connection reset/);
  assert.equal(store.historyImport(base.importId)?.state, "unknown");
  const recovered = await coordinator.import(base);
  assert.equal(applies, 1); assert.equal(reads, 1); assert.equal(recovered.local.serverCacheConfirmed, true);
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("concurrent callers have one upload claim and one remote read", async t => {
  const f = fixture(), store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  let applies = 0, reads = 0, release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const coordinator = new TeamHistorySnapshotImportCoordinator(store, {
    apply: async input => { applies++; await gate; return receipt(input, "cached"); },
    read: async input => { reads++; return receipt(input, "cached"); },
  });
  const firstPromise = coordinator.import(base);
  await new Promise<void>(resolve => setImmediate(resolve));
  const second = await coordinator.import(base);
  release();
  const first = await firstPromise;
  assert.equal(applies, 1); assert.equal(reads, 1);
  assert.equal(first.local.serverCacheConfirmed, true); assert.equal(second.local.serverCacheConfirmed, true);
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("primitive, failed, custom and chat tool histories enforce family pairing", async t => {
  const f = fixture(), store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const port: TeamHistorySnapshotImportPort = { apply: async input => receipt(input, "cached") };
  const invalid = [
    ["primitive", "1"],
    ["failed", JSON.stringify([{ type: "message", status: "failed" }])],
    ["custom", JSON.stringify([{ type: "custom_tool_call", call_id: "c1", name: "x", input: "{}" }, { type: "function_call_output", call_id: "c1", output: "x" }])],
    ["chat", JSON.stringify([{ role: "assistant", tool_calls: [{ id: "c1", type: "function", function: { name: "x", arguments: "{}" } }] }])],
  ] as const;
  for (const [name, history] of invalid) {
    const input = { ...base, importId: "invalid-" + name, historyRaw: history, sourceHistoryDigest: teamBytesDigest(history) };
    await assert.rejects(new TeamHistorySnapshotImportCoordinator(store, port).import(input), /history|tool|incomplete/);
  }
  const validChat = JSON.stringify([{ role: "assistant", tool_calls: [{ id: "c1", type: "function", function: { name: "x", arguments: "{}" } }] }, { role: "tool", tool_call_id: "c1", content: "ok" }]);
  const accepted = await new TeamHistorySnapshotImportCoordinator(store, port).import({ ...base, importId: "valid-chat", historyRaw: validChat, sourceHistoryDigest: teamBytesDigest(validChat) });
  assert.equal(accepted.local.serverCacheConfirmed, true);
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

