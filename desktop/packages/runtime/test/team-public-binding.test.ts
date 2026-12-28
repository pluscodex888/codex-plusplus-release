import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { TeamPublicBindingRegistry } from "../src/team/team-public-binding";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore } from "../src/team/team-context-store";
import { preparePublicTeamContext, readPublicTeamHistory } from "../src/team/team-public-context";
import { teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";

test("public team binding requires trusted local turn, exact thread header, active owner and native workspace", async t => {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-binding-"));
  t.after(() => { assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const workspace = join(root, "workspace"), home = join(root, "home"); mkdirSync(workspace); mkdirSync(home);
  const thread = "thread-fixture", path = join(home, "rollout.jsonl");
  const oldRaw = '{ "type":"message", "role":"assistant", "content":[{"type":"output_text","text":"prior exact bytes"}] }';
  writeFileSync(path, JSON.stringify({ type: "session_meta", payload: { id: thread, cwd: workspace } }) + '\n{"type":"response_item","payload":' + oldRaw + '}\n'
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn-1" } }) + '\n{"type":"response_item","payload":{"type":"message","role":"user","content":"current input excluded"}}\n');
  const scope = { accountScope: "a".repeat(64) } as TeamOwnerScopeSnapshot;
  let identity = {}, active = true;
  const registry = new TeamPublicBindingRegistry({ nativeHome: home, resolveRollout: async id => id === thread ? path : null,
    currentBridge: () => ({ identity, scope: async () => scope, assertScope(value) { if (!active || value !== scope) throw new Error("stale"); } }) });
  await assert.rejects(registry.resolve("team:1", { session_id: thread }, scope), /not_registered/);
  registry.capture({ requestId: "rpc-1", threadId: thread, model: "team:1", input: [{ type: "text", text: "work" }] });
  const pendingBinding = registry.resolve("team:1", { session_id: thread }, scope);
  registry.acceptStarted(thread, "rpc-1", "native-turn-1");
  const binding = await pendingBinding;
  assert.equal(binding.physical.canonicalRoot, workspace); assert.equal(binding.rolloutPath, path); assert.match(binding.clientTurnId, /^[a-f0-9]{64}$/);
  const history = readPublicTeamHistory(binding); assert.equal(history, "[" + oldRaw + "]");
  const db = new DatabaseSync(join(root, "sync.sqlite")) as unknown as TeamSqliteDatabase;
  const store = new TeamContextStore(db, { accountScope: scope.accountScope, workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project-key", physical: binding.physical },
    { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" });
  try {
    const handoff = { schema_version: 1, project_key: "project-key", state_epoch: "state-epoch", revision: 0 };
    const handoffRaw = JSON.stringify({ ...handoff, payload_digest: teamHandoffDigest(JSON.stringify(handoff)) });
    const control = preparePublicTeamContext({ binding, store, clientInstanceId: "client-fixture", toolsCapabilities: {}, handoffRaw });
    assert.equal(control.action, "project_adopt");
    const parsed = validateTeamContext(Buffer.from(control.body!).toString(), "adopt");
    assert.equal(parsed.originalHistoryJson, history); assert.equal(parsed.envelope.current_goal, "work"); assert.equal(store.pendingContexts().length, 1);
  } finally { store.close(); }
  await assert.rejects(registry.resolve("team:1", { session_id: thread, "x-session-id": "other" }, scope), /header_invalid/);
  await assert.rejects(registry.resolve("team:2", { session_id: thread }, scope), /not_registered/);
  active = false; await assert.rejects(registry.resolve("team:1", { session_id: thread }, scope), /stale/);
  active = true; identity = {}; await assert.rejects(registry.resolve("team:1", { session_id: thread }, scope), /not_registered/);
});
