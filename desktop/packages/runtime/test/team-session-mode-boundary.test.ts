import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore, type TeamSqliteDatabase } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamSessionBridgeClient } from "../src/team/team-session-bridge-client";
import { TeamSessionModeBoundary } from "../src/team/team-session-mode-boundary";

const digest = (value: string) => teamBytesDigest(value);
const sourceDigest = digest("source-receipt");
const historyDigest = digest("full-history-with-tool-call-and-result");
const baselineDigest = digest("target-baseline");
const remoteId = "f685c4fe-a8e6-417b-ad17-39e5cf268b91";

function fixture() {
  const root = mkdtempSync(join(resolve(process.env.TEMP!), "team-session-mode-boundary-"));
  const project = join(root, "project"); mkdirSync(project);
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace-1", workspaceEpoch: "epoch-1", projectKey: "project-key", physical: resolvePhysicalWorkspace(project) } as const;
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  return { root, registration, openDatabase };
}

function boundary(store: TeamContextStore, actions: string[]) {
  let state: "prepared" | "committed" | "unknown" = "prepared";
  const transport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request: any) => {
    actions.push(request.action);
    if (request.action === "session_bridge_ack") { state = "committed"; }
    const data = { intent_id: remoteId, intent_key: "transition-1", project_id: "project-1", session_id: "session-1", team_id: "1", client_instance_id: "client-1", workspace_id: "workspace-1", workspace_epoch: "epoch-1", from_mode: "direct", to_mode: "team", source_receipt_id: "receipt-1", source_digest: sourceDigest, history_digest: historyDigest, target_baseline_digest: baselineDigest, state, ...(state === "committed" ? { observed_digest: digest("applied") } : {}) };
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  } };
  const client = new TeamSessionBridgeClient({ transport: () => transport, ownerScope: async () => ({ owner: { authority: "https://relay.invalid/v1", answerUserId: "answer", relayUserId: "1" }, accountScope: "a".repeat(64), generation: 1 }), assertOwnerScope: () => {} });
  return new TeamSessionModeBoundary(store, client);
}

function input() {
  return { transition: { transitionId: "transition-1", sessionId: "session-1", threadId: "thread-1", teamId: "1", fromMode: "direct" as const, toMode: "team" as const, baselineDigest, historyDigest }, clientInstanceId: "client-1", projectId: "project-1", sourceReceiptId: "receipt-1", sourceDigest };
}

test("mode boundary persists remote identity and acknowledges only the matching transition", async t => {
  const f = fixture(), actions: string[] = [];
  let store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const b = boundary(store, actions);
  const prepared = await b.prepare(input());
  assert.equal(prepared.local.state, "frozen");
  assert.equal(prepared.local.remoteIntentId, remoteId);
  assert.deepEqual(actions, ["session_bridge_prepare"]);
  store.close();

  store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  const recovered = await boundary(store, actions).prepare(input());
  assert.equal(recovered.local.remoteIntentId, remoteId);
  assert.deepEqual(actions, ["session_bridge_prepare", "session_bridge_read"], "retry reads the durable remote identity");
  await assert.rejects(boundary(store, actions).acknowledge("transition-1", true, { clientInstanceId: "client-1", projectId: "wrong-project", sourceReceiptId: "receipt-1", sourceDigest }, digest("applied")), /remote bridge receipt does not match/);
  assert.equal(store.modeTransition("transition-1")?.state, "frozen", "receipt mismatch does not commit local transition");
  const committed = await boundary(store, actions).acknowledge("transition-1", true, { clientInstanceId: "client-1", projectId: "project-1", sourceReceiptId: "receipt-1", sourceDigest }, digest("applied"));
  assert.equal(committed.local.state, "committed");
  assert.deepEqual(actions, ["session_bridge_prepare", "session_bridge_read", "session_bridge_ack", "session_bridge_ack"]);
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

test("unknown transition without a remote identity is never replayed", async t => {
  const f = fixture(), actions: string[] = [], store = TeamContextStore.open(f.root, f.registration, f.openDatabase);
  store.beginModeTransition(input().transition);
  store.recordModeTransition("transition-1", "unknown");
  await assert.rejects(boundary(store, actions).prepare(input()), /unknown transition has no remote identity/);
  assert.deepEqual(actions, []);
  store.close(); t.after(() => rmSync(f.root, { recursive: true, force: true }));
});

