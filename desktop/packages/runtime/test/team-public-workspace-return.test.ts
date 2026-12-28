import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, rmSync, renameSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicWorkspaceRegistry, type InitialTeamHandoffFile } from "../src/team/team-public-workspace";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-return-registry-"));
  const project = join(root, "project"); mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project), accountScope = "a".repeat(64);
  let raw: string | null = null, creates = 0, factories = 0;
  const proofs = new Set<string>(), opened: string[] = [];
  const file: InitialTeamHandoffFile = {
    externalWriterCASVerified: true, read: () => raw,
    createIfAbsent(id, next) { creates++; if (raw !== null) return "conflict"; raw = next; proofs.add(id); return "applied"; },
    compareAndReplace({ commitId, expectedRaw, candidateRaw }) { if (raw !== expectedRaw) return "conflict"; raw = candidateRaw; proofs.add(commitId); return "applied"; },
    inspectCommit: id => proofs.has(id) ? "durably_applied" : "not_started",
  };
  const options = { localAppData: root, accountScope,
    openDatabase(path: string) { opened.push(path); return new DatabaseSync(path) as unknown as TeamSqliteDatabase; },
    createFile() { factories++; return file; } };
  let registry = new TeamPublicWorkspaceRegistry(options);
  t.after(() => { registry.close(); assert.equal(resolve(root).startsWith(temp + "\\"), true); rmSync(root, { recursive: true, force: true }); });
  function seed(complete: boolean) {
    const workspace = registry.open(physical, "native-execution", () => {}, false, "thread"), store = workspace.store;
    const r = store.registration, identity = { accountScope, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch,
      clientInstanceId: workspace.clientInstanceId, threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "turn", teamId: "1" };
    store.preparePublicRunSource(identity, () => ({ nativeBaselineRaw: "[]", initialHistoryRaw: "[]", inputRaw: "[]" }));
    if (complete) {
      const runId = "1".repeat(32), outcome = { state: "accepted", run_id: runId };
      const result = { ...JSON.parse(raw!), revision: 1, last_commit_id: "result", project_outcome: outcome };
      result.payload_digest = teamHandoffDigest(JSON.stringify(result));
      const resultRaw = JSON.stringify(result);
      assert.equal(file.compareAndReplace({ commitId: "result", expectedRaw: raw!, candidateRaw: resultRaw }), "applied");
      const binding = { threadId: identity.threadId, nativeTurnId: identity.nativeTurnId, clientTurnId: identity.clientTurnId,
        model: "team:1", input: [], physical, ownerScope: { accountScope } } as unknown as PublicTeamBinding;
      const context = preparePublicTeamContext({ binding, store, clientInstanceId: workspace.clientInstanceId,
        toolsCapabilities: {}, handoffRaw: raw!, historyRaw: "[]", idempotencyKey: "context" });
      const parsed = validateTeamContext(Buffer.from(context.body!).toString("utf8"), "adopt");
      store.acceptContextReceipt("context", { project_id: "2".repeat(32), context_receipt_id: "receipt", snapshot_id: "receipt",
        context_revision: 1, digest: parsed.digest, workspace_epoch: r.workspaceEpoch, history_bytes: 2 });
      store.bindPublicRunSource(identity, runId, "context");
      store.savePublicRunHistory(runId, "thread", "[]");
      store.commitPublicRunSource(identity, { completedRunRaw: JSON.stringify({ id: runId, project_id: "2".repeat(32),
        session_id: "thread", state: "completed", version: 1, tasks: [], handoffs: [], input_snapshot_id: "receipt" }),
        roleHistoryRaw: "[]", nativeProjectionRaw: JSON.stringify([{ id: "msg_team_turn", type: "message", role: "assistant",
          status: "completed", content: [{ type: "output_text", text: JSON.stringify(outcome), annotations: [] }] }]), resultHandoffRaw: resultRaw });
    }
    workspace.close(true);
    return { identity, path: teamContextPaths(root, accountScope, r.workspaceId).databasePath };
  }
  return { physical, seed, opened, get registry() { return registry; }, counts: () => ({ creates, factories }),
    removeHandoff: () => { raw = null; },
    reopen() { registry.close(); registry = new TeamPublicWorkspaceRegistry(options); } };
}

test("return lookup leaves an ordinary unregistered direct workspace untouched", t => {
  const f = fixture(t), initial = [...f.opened];
  assert.equal(f.registry.openForDirectReturn(f.physical, "direct-thread", "request", () => {}), undefined);
  assert.deepEqual(f.opened, initial); assert.deepEqual(f.counts(), { creates: 0, factories: 0 });
});

test("return lookup excludes prepared sources and other threads without opening a workspace lease", t => {
  const f = fixture(t); f.seed(false); f.reopen();
  const before = f.counts();
  assert.equal(f.registry.openForDirectReturn(f.physical, "thread", "request", () => {}), undefined);
  assert.equal(f.registry.openForDirectReturn(f.physical, "other-thread", "request", () => {}), undefined);
  assert.deepEqual(f.counts(), before);
});

test("completed source reopens only the registered workspace under a fresh write lease", t => {
  const f = fixture(t), { identity } = f.seed(true); f.reopen();
  const before = f.counts(), workspace = f.registry.openForDirectReturn(f.physical, "thread", "return-request", () => {});
  assert.ok(workspace); workspace.assertWriteOwnership();
  assert.equal(workspace.store.registration.workspaceId, identity.workspaceId);
  assert.equal(workspace.store.completedPublicRunSources(identity).length, 1);
  assert.equal(f.counts().creates, before.creates);
  assert.throws(() => f.registry.openForDirectReturn(f.physical, "thread", "other-request", () => {}), /session_active/);
  assert.equal(f.registry.openForDirectReturn(f.physical, "unrelated-direct-thread", "direct-request", () => {}), undefined);
  workspace.close(true); f.reopen();
  const second = f.registry.openForDirectReturn(f.physical, "thread", "next-request", () => {});
  assert.ok(second); second.close(true);
});

test("return recovery refuses missing HANDOFF instead of recreating project authority", t => {
  const f = fixture(t); f.seed(true); f.reopen(); f.removeHandoff();
  const before = f.counts().creates;
  assert.throws(() => f.registry.openForDirectReturn(f.physical, "thread", "request", () => {}), /handoff_missing/);
  assert.equal(f.counts().creates, before);
});

test("return lookup verifies persisted owner before reading completed history", t => {
  const f = fixture(t), { path } = f.seed(true); f.reopen();
  const db = new DatabaseSync(path);
  try { db.prepare("UPDATE team_workspace SET account_scope=? WHERE singleton=1").run("b".repeat(64)); }
  finally { db.close(); }
  const before = f.counts();
  assert.equal(f.registry.openForDirectReturn(f.physical, "never-team", "direct-request", () => {}), undefined);
  assert.throws(() => f.registry.openForDirectReturn(f.physical, "thread", "request", () => {}), /workspace_mismatch/);
  assert.deepEqual(f.counts(), before);
});

test("missing team journal cannot capture an unrelated direct thread in the same folder", t => {
  const f = fixture(t), { path } = f.seed(true); f.reopen();
  // Rename only this fixture's database; no production journal is touched.
  renameSync(path, path + ".test-missing");
  const before = f.counts(), opened = [...f.opened];
  assert.equal(f.registry.openForDirectReturn(f.physical, "never-team", "direct-request", () => {}), undefined);
  assert.deepEqual(f.opened, opened); assert.deepEqual(f.counts(), before);
  assert.throws(() => f.registry.openForDirectReturn(f.physical, "thread", "request", () => {}), /journal_missing/);
});

test("owner changes during lookup prevent acquiring a workspace", t => {
  const f = fixture(t); f.seed(true); f.reopen(); let checks = 0;
  const before = f.counts();
  assert.throws(() => f.registry.openForDirectReturn(f.physical, "thread", "request", () => {
    if (++checks > 1) throw new Error("owner_changed");
  }), /owner_changed/);
  assert.deepEqual(f.counts(), before);
});
