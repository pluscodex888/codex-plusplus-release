import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore, type TeamSqliteDatabase } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, teamContextPaths } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest, TEAM_HISTORY_BYTE_BUDGET } from "../src/team/team-context-protocol";
import { TeamSessionBridgeClient } from "../src/team/team-session-bridge-client";
import { createTeamDirectModeBoundaryHostAdapter, type TeamDirectModeBoundaryInput } from "../src/team/team-direct-mode-boundary-host-adapter";
import { TeamNativeHistoryApplier } from "../src/team/team-native-history-apply";
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "../src/team/codex-team-agent-adapter";

const bridgeId = "f685c4fe-a8e6-417b-ad17-39e5cf268b91";
const historyRaw = "[{\"type\":\"message\",\"role\":\"user\",\"content\":\"keep order\"},{\"type\":\"function_call\",\"call_id\":\"call-1\",\"name\":\"Get-Date\",\"arguments\":\"{}\"},{\"type\":\"function_call_output\",\"call_id\":\"call-1\",\"output\":\"ok\"}]";
const sourceDigest = teamBytesDigest("source-receipt");
const historyDigest = teamBytesDigest(historyRaw);
const baselineDigest = teamBytesDigest("target-baseline");
const observedDigest = teamBytesDigest(canonicalJSON(JSON.parse(historyRaw)));

function fixture() {
  const root = mkdtempSync(join(resolve(process.env.TEMP!), "team-direct-boundary-host-"));
  const project = join(root, "project"); mkdirSync(project);
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace-1", workspaceEpoch: "epoch-1", projectKey: "project-key", physical: resolvePhysicalWorkspace(project) } as const;
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  return { root, registration, openDatabase };
}

function input(): TeamDirectModeBoundaryInput {
  return {
    transitionId: "transition-1", historyImportId: "history-import-1", fromMode: "direct", toMode: "team", teamId: "1", targetModel: "team:1",
    sessionId: "session-1", sourceThreadId: "thread-source", targetThreadId: "thread-target", clientInstanceId: "client-1", projectId: "project-1",
    sourceReceiptId: "receipt-1", sourceDigest, historyRaw, targetBaselineDigest: baselineDigest,
  };
}

function response(request: TeamDirectModeBoundaryInput, action: string, state: "prepared" | "cached" | "unknown" | "conflict" | "committed") {
  if (!["session_bridge_history_import", "session_bridge_history_read"].includes(action)) return {
    intent_id: bridgeId, intent_key: request.transitionId, project_id: request.projectId, session_id: request.sessionId, team_id: request.teamId,
    client_instance_id: request.clientInstanceId, workspace_id: "workspace-1", workspace_epoch: "epoch-1", from_mode: request.fromMode, to_mode: request.toMode,
    source_receipt_id: request.sourceReceiptId, source_digest: request.sourceDigest, history_digest: historyDigest, target_baseline_digest: request.targetBaselineDigest, state,
  };
  return {
    import_id: request.historyImportId, intent_id: bridgeId, team_id: request.teamId, project_id: request.projectId, session_id: request.sessionId,
    source_thread_id: request.sourceThreadId, target_thread_id: request.targetThreadId, client_instance_id: request.clientInstanceId, workspace_id: "workspace-1", workspace_epoch: "epoch-1",
    source_digest: request.sourceDigest, source_history_digest: historyDigest, history_digest: historyDigest, target_baseline_digest: request.targetBaselineDigest,
    history_bytes: Buffer.byteLength(request.historyRaw), state,
  };
}

function hostFixture(selected = input()) {
  const f = fixture(); const actions: string[] = []; let store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const state: { bridge: "prepared" | "unknown" | "conflict" | "committed"; bridgeDigest?: string; uploadError?: Error; mutate?: (action: string, data: any) => void } = { bridge: "prepared" };
  const transport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request: any) => {
    actions.push(request.action);
    if (request.action === "session_bridge_history_import" && state.uploadError) throw state.uploadError;
    if (request.action === "session_bridge_ack") { state.bridge = "committed"; state.bridgeDigest ??= observedDigest; }
    const isHistory = ["session_bridge_history_import", "session_bridge_history_read"].includes(request.action);
    const data: any = response(selected, request.action, isHistory ? "cached" : state.bridge);
    if (!isHistory && state.bridgeDigest) data.observed_digest = state.bridgeDigest;
    state.mutate?.(request.action, data);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  } };
  const bridge = new TeamSessionBridgeClient({
    transport: () => transport,
    ownerScope: async () => ({ owner: { authority: "https://relay.invalid/v1", answerUserId: "answer", relayUserId: "1" }, accountScope: f.registration.accountScope, generation: 1 }),
    assertOwnerScope: () => {},
  });
  return { ...f, actions, state, get store() { return store; }, bridge,
    operation: () => {
      const db = new DatabaseSync(teamContextPaths(f.root, f.registration.accountScope, f.registration.workspaceId).databasePath);
      try { return db.prepare("SELECT state,result_json FROM team_operations WHERE operation_id=?").get(`mode-boundary:${teamBytesDigest(selected.transitionId)}`); }
      finally { db.close(); }
    },
    reopen: () => { store.close(); store = TeamContextStore.open(f.root, f.registration, f.openDatabase); },
    close: () => { store.close(); rmSync(f.root, { recursive: true, force: true }); } };
}

test("boundary host is opt-in and ordinary direct code cannot invoke it", t => {
  const f = hostFixture();
  assert.equal(createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge), undefined);
  assert.deepEqual(f.actions, []);
  f.close(); rmSync(f.root, { recursive: true, force: true });
});

test("trusted selected target prepares mode and complete history before native apply", async t => {
  const f = hostFixture();
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true });
  assert.ok(adapter);
  const result = await adapter.prepare(input());
  assert.equal(result.nativeApplyRequired, true);
  assert.equal(result.transition.state, "frozen");
  assert.equal(result.history.remote.state, "cached");
  assert.equal(result.history.local.serverCacheConfirmed, true);
  assert.deepEqual(f.actions, ["session_bridge_prepare", "session_bridge_history_import"]);
  f.close(); rmSync(f.root, { recursive: true, force: true });
});

test("model identity is evidence, not a display-name guess", async t => {
  const f = hostFixture(); const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true });
  await assert.rejects(adapter!.prepare({ ...input(), targetModel: "Team 1" }), /selected team model does not match team id/);
  assert.deepEqual(f.actions, []);
  f.close(); rmSync(f.root, { recursive: true, force: true });
});

test("team to direct preserves the selected ordinary model and rejects a team target", async t => {
  const selected: TeamDirectModeBoundaryInput = { ...input(), fromMode: "team", toMode: "direct", targetModel: "gpt-6-sol" };
  const f = hostFixture(selected); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await assert.rejects(adapter.prepare({ ...selected, targetModel: "team:1" }), /selected direct model is invalid/);
  assert.deepEqual(f.actions, []);
  const prepared = await adapter.prepare(selected);
  assert.equal(prepared.transition.fromMode, "team");
  assert.equal(prepared.transition.toMode, "direct");
  f.store.recordNativeHistoryApplied(selected.historyImportId, observedDigest);
  await assert.rejects(adapter.acknowledge({ ...selected, targetModel: "gpt-5.5" }), /operation identity was reused/);
  assert.deepEqual(f.actions, ["session_bridge_prepare", "session_bridge_history_import"]);
  const committed = await adapter.acknowledge(selected);
  assert.equal(committed.local.state, "committed");
});

for (const terminal of ["unknown", "conflict", "committed"] as const) {
  test(`remote ${terminal} never authorizes a history upload or a native commit`, async t => {
    const f = hostFixture(); t.after(f.close); f.state.bridge = terminal;
    const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
    await assert.rejects(adapter.prepare(input()));
    assert.deepEqual(f.actions, ["session_bridge_prepare"]);
    assert.notEqual(f.store.modeTransition(input().transitionId)?.state, "committed");
    assert.equal(f.store.historyImport(input().historyImportId), undefined);
  });
}

test("restart after a lost upload reply reads receipts without uploading again", async t => {
  const f = hostFixture(); t.after(f.close); f.state.uploadError = new Error("upload reply lost");
  let adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await assert.rejects(adapter.prepare(input()), /upload reply lost/);
  assert.equal(f.store.historyImport(input().historyImportId)?.state, "unknown");
  f.reopen();
  adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  const recovered = await adapter.recover(input());
  assert.equal(recovered.nativeApplyRequired, true);
  assert.equal(recovered.history.local.serverCacheConfirmed, true);
  assert.deepEqual(f.actions, ["session_bridge_prepare", "session_bridge_history_import", "session_bridge_read", "session_bridge_history_read"]);
});

test("a cached snapshot cannot ACK a mode transition before native readback", async t => {
  const f = hostFixture(); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.prepare(input());
  await assert.rejects(adapter.acknowledge(input()), /native history has not been verified/);
  assert.deepEqual(f.actions, ["session_bridge_prepare", "session_bridge_history_import"]);
  assert.equal(f.store.modeTransition(input().transitionId)?.state, "frozen");
});

test("ACK uses verified native semantic digest and is read-only after commitment", async t => {
  const f = hostFixture(); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.prepare(input());
  assert.notEqual(observedDigest, historyDigest, "native JSON formatting need not match upload bytes");
  f.store.recordNativeHistoryApplied(input().historyImportId, observedDigest);
  const committed = await adapter.acknowledge(input());
  assert.equal(committed.local.state, "committed");
  assert.equal(committed.local.observedDigest, observedDigest);
  await adapter.acknowledge(input());
  assert.deepEqual(f.actions, ["session_bridge_prepare", "session_bridge_history_import", "session_bridge_read", "session_bridge_ack", "session_bridge_read"]);
});

test("native receipt and transition cannot be rebound to another import or target", async t => {
  const f = hostFixture(); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.prepare(input());
  f.store.recordNativeHistoryApplied(input().historyImportId, observedDigest);
  for (const change of [{ historyImportId: "other-import" }, { targetThreadId: "other-thread" }, { projectId: "other-project" }]) {
    await assert.rejects(adapter.acknowledge({ ...input(), ...change }), /operation identity was reused/);
  }
  assert.deepEqual(f.actions, ["session_bridge_prepare", "session_bridge_history_import"]);
});

test("remote identity is checked before ACK can mutate another bridge", async t => {
  const f = hostFixture(); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.prepare(input());
  f.store.recordNativeHistoryApplied(input().historyImportId, observedDigest);
  f.state.mutate = (action, data) => { if (action === "session_bridge_read") data.intent_id = "6173747c-8bb7-4008-844f-c2787a970303"; };
  await assert.rejects(adapter.acknowledge(input()), /remote bridge receipt does not match/);
  assert.deepEqual(f.actions, ["session_bridge_prepare", "session_bridge_history_import", "session_bridge_read"]);
  assert.equal(f.store.modeTransition(input().transitionId)?.state, "frozen");
});

test("a mismatched ACK digest remains unknown and never commits local mode", async t => {
  const f = hostFixture(); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.prepare(input());
  f.store.recordNativeHistoryApplied(input().historyImportId, observedDigest);
  f.state.bridgeDigest = historyDigest;
  await assert.rejects(adapter.acknowledge(input()), /bridge ACK does not prove/);
  assert.equal(f.store.modeTransition(input().transitionId)?.state, "unknown");
  await assert.rejects(adapter.recover(input()), /remote commitment lacks matching native/);
  assert.equal(f.actions.filter(a => a === "session_bridge_ack").length, 1);
  assert.equal(f.actions.filter(a => a === "session_bridge_history_import").length, 1);
});

test("remote commitment alone is insufficient; native proof permits read-only recovery", async t => {
  const f = hostFixture(); t.after(f.close);
  let adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.prepare(input());
  f.state.bridge = "committed"; f.state.bridgeDigest = observedDigest;
  await assert.rejects(adapter.recover(input()), /remote commitment lacks matching native/);
  assert.equal(f.store.modeTransition(input().transitionId)?.state, "frozen");
  f.store.recordNativeHistoryApplied(input().historyImportId, observedDigest);
  f.reopen(); adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  const recovered = await adapter.recover(input());
  assert.equal(recovered.transition.state, "committed");
  assert.equal(recovered.nativeApplyRequired, false);
  assert.equal(f.actions.filter(a => a === "session_bridge_history_import").length, 1);
  assert.equal(f.actions.filter(a => a === "session_bridge_ack").length, 0);
});

test("native digest must cover the complete ordered snapshot", async t => {
  const f = hostFixture(); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.prepare(input());
  f.store.recordNativeHistoryApplied(input().historyImportId, teamBytesDigest("different history"));
  await assert.rejects(adapter.acknowledge(input()), /native history digest does not match/);
  assert.deepEqual(f.actions, ["session_bridge_prepare", "session_bridge_history_import"]);
});

test("malformed or over-budget history cannot create a remote transition", async t => {
  const f = hostFixture(); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  for (const raw of ["{", "{}", JSON.stringify([{ type: "message", role: "user", content: "a".repeat(TEAM_HISTORY_BYTE_BUDGET) }])]) {
    await assert.rejects(adapter.prepare({ ...input(), historyRaw: raw }));
  }
  assert.deepEqual(f.actions, []);
  assert.equal(f.store.modeTransition(input().transitionId), undefined);
});

test("host applies native items once, verifies full readback, then ACKs", async t => {
  const selected = { ...input(), targetBaselineDigest: teamBytesDigest("[]") };
  const f = hostFixture(selected); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  let nativeRaw = "[]", injections = 0, exclusive = false;
  const native = new TeamNativeHistoryApplier(f.store, {
    withExclusiveThread: async (_thread, action) => { assert.equal(exclusive, false); exclusive = true; try { return await action(); } finally { exclusive = false; } },
    assertOwner: () => { assert.equal(exclusive, true); },
    readTarget: async thread => ({ accountScope: f.registration.accountScope, workspaceId: f.registration.workspaceId,
      workspaceEpoch: f.registration.workspaceEpoch, sessionId: selected.sessionId, threadId: thread,
      fingerprintId: WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId, status: "idle", historyRaw: nativeRaw }),
    injectItems: async (_thread, items) => { assert.equal(exclusive, true); injections++; nativeRaw = JSON.stringify(items); return {}; },
  });
  await adapter.prepare(selected);
  const liveSelection = { ...selected };
  f.state.mutate = action => { if (action === "session_bridge_read") liveSelection.historyImportId = "unrelated-import"; };
  const committed = await adapter.applyNative(liveSelection, native);
  assert.equal(liveSelection.historyImportId, "unrelated-import", "host selection may change while receipts are read");
  assert.equal(injections, 1);
  assert.deepEqual(JSON.parse(nativeRaw), JSON.parse(selected.historyRaw));
  assert.equal(committed.local.state, "committed");
  assert.equal(f.store.historyImport("unrelated-import"), undefined, "the captured transition identity cannot follow a mutable caller selection");
  assert.deepEqual(f.actions, ["session_bridge_prepare", "session_bridge_history_import", "session_bridge_read", "session_bridge_history_read", "session_bridge_read", "session_bridge_ack"]);
  await adapter.applyNative(selected, native);
  assert.equal(injections, 1, "restart/replay uses native readback instead of reinjection");
  assert.equal(f.actions.filter(action => action === "session_bridge_ack").length, 1);
});

test("unconfirmed native application cannot be hidden behind a server ACK", async t => {
  const selected = { ...input(), targetBaselineDigest: teamBytesDigest("[]") };
  const f = hostFixture(selected); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  let injections = 0;
  const native = new TeamNativeHistoryApplier(f.store, {
    withExclusiveThread: async (_thread, action) => action(), assertOwner: () => {},
    readTarget: async thread => ({ accountScope: f.registration.accountScope, workspaceId: f.registration.workspaceId,
      workspaceEpoch: f.registration.workspaceEpoch, sessionId: selected.sessionId, threadId: thread,
      fingerprintId: WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId, status: "idle", historyRaw: "[]" }),
    injectItems: async () => { injections++; return {}; },
  });
  await adapter.prepare(selected);
  await assert.rejects(adapter.applyNative(selected, native), /team_history_native_unconfirmed/);
  await assert.rejects(adapter.applyNative(selected, native), /team_history_native_unknown/);
  assert.equal(injections, 1);
  assert.equal(f.actions.filter(action => action === "session_bridge_ack").length, 0);
  assert.equal(f.store.modeTransition(selected.transitionId)?.state, "frozen");
});

test("verified commitment completes its operation and crash recovery finalizes it idempotently", async t => {
  const f = hostFixture(); t.after(f.close);
  let adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.prepare(input());
  assert.equal(f.operation()?.state, "prepared");
  f.store.recordNativeHistoryApplied(input().historyImportId, observedDigest);
  f.store.finishOperation = () => { throw new Error("fixture_crash_after_mode_commit"); };
  await assert.rejects(adapter.acknowledge(input()), /fixture_crash_after_mode_commit/);
  assert.equal(f.store.modeTransition(input().transitionId)?.state, "committed");
  assert.equal(f.operation()?.state, "prepared", "the unfinished local cleanup remains visible after the crash");
  f.reopen(); adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.recover(input());
  const completed = f.operation();
  assert.equal(completed?.state, "completed");
  assert.deepEqual(JSON.parse(String(completed?.result_json)), { transitionId: input().transitionId, remoteIntentId: bridgeId,
    historyImportId: input().historyImportId, observedDigest });
  await adapter.recover(input());
  await adapter.acknowledge(input());
  assert.deepEqual(f.operation(), completed);
  assert.equal(f.actions.filter(action => action === "session_bridge_ack").length, 1);
  assert.equal(f.actions.filter(action => action === "session_bridge_history_import").length, 1);
});

test("unknown bridge evidence leaves the selection operation pending", async t => {
  const f = hostFixture(); t.after(f.close);
  const adapter = createTeamDirectModeBoundaryHostAdapter(f.store, f.bridge, { enabled: true })!;
  await adapter.prepare(input());
  f.store.recordNativeHistoryApplied(input().historyImportId, observedDigest);
  f.state.bridge = "unknown";
  await assert.rejects(adapter.acknowledge(input()), /mode transition is not prepared/);
  await assert.rejects(adapter.recover(input()), /mode transition is not prepared/);
  assert.equal(f.operation()?.state, "prepared");
  assert.equal(f.operation()?.result_json, null);
  assert.equal(f.actions.filter(action => action === "session_bridge_ack").length, 0);
});
