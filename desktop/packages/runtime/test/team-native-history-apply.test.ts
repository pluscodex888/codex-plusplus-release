import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore, type TeamSqliteDatabase } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamNativeHistoryApplier, readTeamNativeRolloutHistory, nativeHistoryMatchesSnapshot, type TeamNativeHistoryTarget } from "../src/team/team-native-history-apply";
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "../src/team/codex-team-agent-adapter";
import { installTeamNativeConnectionFence, getTeamNativeConnectionFence } from "../src/team/team-native-connection-fence";

const prefix = [{ type: "message", role: "user", content: [{ type: "input_text", text: "original" }] }];
const suffix = [
  { type: "function_call", call_id: "call_same", name: "read", arguments: "{}" },
  { type: "function_call_output", call_id: "call_same", output: "中文结果" },
];
const historyRaw = JSON.stringify([...prefix, ...suffix]);
function fixture(t: test.TestContext, sourceHistoryRaw = historyRaw) {
  const root = mkdtempSync(join(process.env.TEMP!, "native-history-"));
  const project = join(root, "project"); mkdirSync(project);
  const registration = { accountScope: "a".repeat(64), workspaceId: "w", workspaceEpoch: "e", projectKey: "p", physical: resolvePhysicalWorkspace(project) };
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  let store = TeamContextStore.open(root, registration, openDatabase);
  const target: TeamNativeHistoryTarget = { accountScope: registration.accountScope, workspaceId: "w", workspaceEpoch: "e", sessionId: "session", threadId: "target", fingerprintId: WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId, status: "idle", historyRaw: JSON.stringify(prefix) };
  let injections = 0;
  store.beginHistoryImport({ importId: "import", sessionId: "session", sourceThreadId: "source", targetThreadId: "target", sourceHistoryDigest: teamBytesDigest(sourceHistoryRaw), targetBaselineDigest: teamBytesDigest(target.historyRaw) });
  store.attachHistoryImportRemote("import", "import");
  const port = {
    withExclusiveThread: async <T>(_thread: string, action: () => Promise<T>) => action(),
    readTarget: async () => ({ ...target }), assertOwner: () => {},
    injectItems: async (_thread: string, items: readonly unknown[]) => { injections++; target.historyRaw = JSON.stringify([...JSON.parse(target.historyRaw), ...items]); return {}; },
  };
  t.after(() => { store.close(); rmSync(root, { recursive: true, force: true }); });
  return { root, target, port, get store() { return store; }, injections: () => injections,
    reopen() { store.close(); store = TeamContextStore.open(root, registration, openDatabase); } };
}

test("full native readback preserves baseline and tool IDs, then prevents duplicate injection", async t => {
  const f = fixture(t), apply = new TeamNativeHistoryApplier(f.store, f.port);
  assert.equal((await apply.apply("import", historyRaw)).state, "committed");
  assert.deepEqual(JSON.parse(f.target.historyRaw), [...prefix, ...suffix]);
  assert.equal(f.injections(), 1);
  f.reopen();
  const repeated = await new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw);
  assert.equal(repeated.observedDigest, teamBytesDigest(canonicalJSON(JSON.parse(historyRaw))));
  assert.equal(f.injections(), 1);
});

test("empty native ACK without data does not commit and reopen never replays RPC", async t => {
  const f = fixture(t); let calls = 0;
  f.port.injectItems = async () => { calls++; return {}; };
  await assert.rejects(new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw), /team_history_native_unconfirmed/);
  assert.notEqual(f.store.historyImport("import")?.state, "committed");
  f.reopen();
  await assert.rejects(new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw), /team_history_native_unknown/);
  assert.equal(calls, 1);
});

test("lost ACK after applied data recovers by durable readback", async t => {
  const f = fixture(t), inject = f.port.injectItems;
  f.port.injectItems = async (thread, items) => { await inject(thread, items); throw new Error("lost native ACK"); };
  assert.equal((await new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw)).state, "committed");
  assert.equal(f.injections(), 1);
});

test("RPC failure before writing retains original error and does not replay", async t => {
  const f = fixture(t); let calls = 0;
  const original = new Error("native transport closed");
  f.port.injectItems = async () => { calls++; throw original; };
  await assert.rejects(new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw), error => error === original);
  await assert.rejects(new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw), /team_history_native_unknown/);
  assert.equal(calls, 1);
});

test("an encoder mutating nested injection fields cannot corrupt the independent expected snapshot", async t => {
  const source = JSON.stringify([...prefix, suffix[0], { ...suffix[1], output: [{ type: "input_text", text: "must survive", opaque: { preserved: true } }] }]);
  const f = fixture(t, source), inject = f.port.injectItems;
  f.port.injectItems = async (thread, items) => {
    delete ((items[1] as { output: Array<Record<string, unknown>> }).output[0]).text;
    return inject(thread, items);
  };
  await assert.rejects(new TeamNativeHistoryApplier(f.store, f.port).apply("import", source), /team_history_native_unconfirmed/);
  assert.notEqual(f.store.historyImport("import")?.state, "committed");
  assert.equal(f.injections(), 1);
});

test("RPC plus readback failure retains both original errors and never commits", async t => {
  const f = fixture(t), original = new Error("original RPC failed"), readFailure = new Error("readback unavailable");
  let reads = 0;
  const read = f.port.readTarget;
  f.port.readTarget = async () => { if (++reads > 1) throw readFailure; return read(); };
  f.port.injectItems = async () => { throw original; };
  await assert.rejects(new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw), error => {
    assert.ok(error instanceof AggregateError);
    assert.equal(error.cause, original);
    assert.deepEqual(error.errors, [original, readFailure]);
    return true;
  });
  assert.notEqual(f.store.historyImport("import")?.state, "committed");
});

test("installed connection fence holds desktop and mobile mutations until applier full readback commits", async t => {
  const f = fixture(t), calls: string[] = [];
  const connection = {
    internalResponseHandlers: new Map(),
    sendInternalRequest(request: { method: string; params: { threadId: string } }) { calls.push(request.method); return Promise.resolve({}); },
    clientRequestQueue: { pendingRequests: new Map(), dispatch(_destination: unknown, request: { method: string; params: { threadId: string } }) { calls.push(request.method); return Promise.resolve({}); } },
  };
  const installed = installTeamNativeConnectionFence(connection, { enabled: true, contract: { fingerprintId: "chatgpt-26.911.7940", contract: "team-native-mutation-fence/v1" } });
  const fence = getTeamNativeConnectionFence(connection); assert.ok(fence); assert.equal(fence, installed);
  let finishRead!: () => void, readStarted!: () => void;
  const waiting = new Promise<void>(resolve => { readStarted = resolve; }), finished = new Promise<void>(resolve => { finishRead = resolve; });
  const read = f.port.readTarget, inject = f.port.injectItems;
  let reads = 0;
  f.port.withExclusiveThread = (thread, action) => fence.withExclusiveThread(thread, action);
  f.port.readTarget = async () => { if (++reads === 2) { readStarted(); await finished; } return read(); };
  f.port.injectItems = async (thread, items) => { await connection.sendInternalRequest({ method: "thread/inject_items", params: { threadId: thread } }); return inject(thread, items); };
  const apply = new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw);
  await waiting;
  const desktop = connection.clientRequestQueue.dispatch({}, { method: "turn/start", params: { threadId: "target" } });
  const mobile = connection.sendInternalRequest({ method: "turn/addUserMessage", params: { threadId: "target" } });
  assert.deepEqual(calls, ["thread/inject_items"]);
  assert.notEqual(f.store.historyImport("import")?.state, "committed");
  finishRead();
  assert.equal((await apply).state, "committed");
  await Promise.all([desktop, mobile]);
  assert.deepEqual(calls, ["thread/inject_items", "turn/start", "turn/addUserMessage"]);
  assert.equal(reads, 2);
});

test("account, workspace, session, thread, fingerprint, and active-thread mismatches do not inject", async t => {
  for (const patch of [{ accountScope: "b".repeat(64) }, { workspaceId: "other" }, { workspaceEpoch: "other" }, { sessionId: "other" }, { threadId: "other" }, { fingerprintId: "unknown" }, { status: "active" as const }]) {
    const f = fixture(t); Object.assign(f.target, patch);
    await assert.rejects(new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw));
    assert.equal(f.injections(), 0);
  }
});

test("diverging baseline is not truncated or overwritten", async t => {
  const f = fixture(t); f.target.historyRaw = JSON.stringify([...prefix, { type: "message", role: "user", content: "external edit" }]);
  await assert.rejects(new TeamNativeHistoryApplier(f.store, f.port).apply("import", historyRaw), /team_history_baseline_conflict/);
  assert.equal(f.injections(), 0);
});

test("verified native bookkeeping additions are allowed but original IDs and tool results are exact", () => {
  const source = [{ type: "function_call", id: "fc_original", call_id: "call_1", name: "read", arguments: "{}" },
    { type: "function_call_output", call_id: "call_1", output: "unchanged" }];
  const actual = source.map(item => ({ ...item, internal_chat_message_metadata_passthrough: { turn_id: "auto-compact-0" } }));
  Object.assign(actual[1], { id: "fco_new-native-id" });
  assert.equal(nativeHistoryMatchesSnapshot(source, actual), true);
  assert.equal(nativeHistoryMatchesSnapshot(source, [{ ...actual[0], id: "fc_other" }, actual[1]]), false);
  assert.equal(nativeHistoryMatchesSnapshot(source, [actual[0], { ...actual[1], call_id: "call_2" }]), false);
  assert.equal(nativeHistoryMatchesSnapshot(source, [actual[0], { ...actual[1], output: "changed" }]), false);
  assert.equal(nativeHistoryMatchesSnapshot(source, [actual[0], { ...actual[1], extra: "unverified" }]), false);
  assert.equal(nativeHistoryMatchesSnapshot(source, [...actual].reverse()), false);
  const withOutputID = [source[0], { ...source[1], id: "fco_original" }];
  assert.equal(nativeHistoryMatchesSnapshot(withOutputID, [actual[0], { ...actual[1], id: "fco_original" }]), true);
  assert.equal(nativeHistoryMatchesSnapshot(withOutputID, actual), false);
});

test("rollout reader preserves original item bytes and rejects wrong identity or compaction", t => {
  const f = fixture(t), path = join(f.root, "rollout.jsonl");
  const item = '{ "type":"function_call", "call_id":"same", "name":"read", "arguments":"{}" }';
  const meta = JSON.stringify({ type: "session_meta", payload: { id: "target" } }) + "\n";
  writeFileSync(path, meta + '{"type":"response_item","payload":' + item + '}\n');
  assert.equal(readTeamNativeRolloutHistory(path, "target"), "[" + item + "]");
  assert.throws(() => readTeamNativeRolloutHistory(path, "another"), /identity_mismatch/);
  writeFileSync(path, meta + '{"type":"compacted","payload":{}}\n');
  assert.throws(() => readTeamNativeRolloutHistory(path, "target"), /effective_reader_required/);
});
