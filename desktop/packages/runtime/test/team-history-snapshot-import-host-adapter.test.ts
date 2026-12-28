import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore, type TeamSqliteDatabase } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamSessionBridgeClient } from "../src/team/team-session-bridge-client";
import { createTeamHistorySnapshotImportHostAdapter } from "../src/team/team-history-snapshot-import-host-adapter";
import type { TeamHistorySnapshotImportRequest, TeamHistorySnapshotImportReceipt } from "../src/team/team-history-snapshot-import";

const historyRaw = '[{"type":"message","role":"user","content":"preserve order"},{"type":"function_call","call_id":"call-1","name":"Get-Date","arguments":"{}"},{"type":"function_call_output","call_id":"call-1","output":"ok"}]';
const base: TeamHistorySnapshotImportRequest = {
  importId: "host-import-1", intentId: "f685c4fe-a8e6-417b-ad17-39e5cf268b91", teamId: "1", projectId: "project-1", sessionId: "session-1",
  clientInstanceId: "client-1", workspaceId: "workspace-1", workspaceEpoch: "epoch-1", sourceThreadId: "thread-source", targetThreadId: "thread-target",
  sourceDigest: teamBytesDigest("source"), sourceHistoryDigest: teamBytesDigest(historyRaw), targetBaselineDigest: teamBytesDigest("baseline"), historyRaw,
};

function fixture() {
  const root = mkdtempSync(join(resolve(process.env.TEMP!), "team-history-host-adapter-"));
  const project = join(root, "project"); mkdirSync(project);
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace-1", workspaceEpoch: "epoch-1", projectKey: "project-key", physical: resolvePhysicalWorkspace(project) } as const;
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  return { root, registration, openDatabase };
}

function response(input: TeamHistorySnapshotImportRequest, state: TeamHistorySnapshotImportReceipt["state"], overrides: Partial<TeamHistorySnapshotImportReceipt> = {}): TeamHistorySnapshotImportReceipt {
  return {
    import_id: input.importId, intent_id: input.intentId, team_id: input.teamId, project_id: input.projectId, session_id: input.sessionId,
    source_thread_id: input.sourceThreadId, target_thread_id: input.targetThreadId, client_instance_id: input.clientInstanceId,
    workspace_id: input.workspaceId, workspace_epoch: input.workspaceEpoch, source_digest: input.sourceDigest,
    source_history_digest: input.sourceHistoryDigest, history_digest: input.sourceHistoryDigest, target_baseline_digest: input.targetBaselineDigest,
    history_bytes: Buffer.byteLength(input.historyRaw), state, ...overrides,
  };
}

function hostFixture(options: { failApply?: boolean; responseOverrides?: Partial<TeamHistorySnapshotImportReceipt> } = {}) {
  const f = fixture();
  const actions: string[] = [];
  let applyFailed = false;
  let scopeChecks = 0;
  const transport = {
    teamContextCapabilities: async () => ["team-context/v1"],
    teamControl: async (request: any) => {
      actions.push(request.action);
      if (request.action === "session_bridge_history_import" && options.failApply && !applyFailed) {
        applyFailed = true;
        throw new Error("connection reset after upload");
      }
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: response(base, "cached", options.responseOverrides) })) };
    },
  };
  const bridge = new TeamSessionBridgeClient({
    transport: () => transport,
    ownerScope: async () => ({ owner: { authority: "https://relay.invalid/v1", answerUserId: "answer", relayUserId: "1" }, accountScope: f.registration.accountScope, generation: 1 }),
    assertOwnerScope: () => { scopeChecks++; },
  });
  const store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const adapter = createTeamHistorySnapshotImportHostAdapter(store, bridge, { enabled: true })!;
  return { ...f, store, adapter, actions, get scopeChecks() { return scopeChecks; } };
}

test("team history host adapter is opt-in and never installs into direct mode", async t => {
  const f = fixture();
  const store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const bridge = new TeamSessionBridgeClient({
    transport: () => ({ teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => { throw new Error("must not be called"); } }),
    ownerScope: async () => ({ owner: { authority: "https://relay.invalid/v1", answerUserId: "answer", relayUserId: "1" }, accountScope: f.registration.accountScope, generation: 1 }),
    assertOwnerScope: () => {},
  });
  assert.equal(createTeamHistorySnapshotImportHostAdapter(store, bridge), undefined);
  store.close(); rmSync(f.root, { recursive: true, force: true }); t.after(() => {});
});

test("enabled team host adapter uploads complete history through the bridge", async t => {
  const f = hostFixture();
  const result = await f.adapter.importSnapshot(base);
  assert.equal(result.remote.state, "cached");
  assert.equal(result.local.serverCacheConfirmed, true);
  assert.deepEqual(f.actions, ["session_bridge_history_import"]);
  assert.equal(f.scopeChecks, 2, "bridge checks owner scope before and after the team request");
  f.store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("network interruption marks unknown and the next team retry only reads history", async t => {
  const f = hostFixture({ failApply: true });
  await assert.rejects(f.adapter.importSnapshot(base), /connection reset after upload/);
  const recovered = await f.adapter.importSnapshot(base);
  assert.equal(recovered.remote.state, "cached");
  assert.deepEqual(f.actions, ["session_bridge_history_import", "session_bridge_history_read"]);
  f.store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("team host adapter rejects a receipt from another workspace", async t => {
  const f = hostFixture({ responseOverrides: { workspace_id: "other-workspace" } });
  await assert.rejects(f.adapter.importSnapshot(base), /receipt does not match/);
  assert.equal(f.store.historyImport(base.importId)?.state, "unknown");
  f.store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});
