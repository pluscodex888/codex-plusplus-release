import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, renameSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { WindowsNativeTeamHandoffFile } from "../src/team/team-native-handoff-file";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { readOptionalTeamContextFile } from "../src/team/team-context-files";
import { readTeamProjectManifest, teamInitialProjectManifest, TEAM_INITIAL_CONSTRAINTS } from "../src/team/team-project-documents";
import { preparePublicTeamContext, readPublicTeamConstraints } from "../src/team/team-public-context";
import { teamExecutionContextGuard } from "../src/team/team-execution-context-guard";
import { canonicalJSON, teamBytesDigest, validateTeamContext } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

const worker = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-project-docs-")), project = join(root, "project"); mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project), accountScope = "a".repeat(64);
  let file!: WindowsNativeTeamHandoffFile;
  const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope,
    openDatabase: path => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: (registration, check) => file = new WindowsNativeTeamHandoffFile(worker, root, accountScope, registration.workspaceId, physical, check) });
  t.after(() => { registry.close(); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { root, project, physical, accountScope, registry, get file() { return file; }, open: () => registry.open(physical, "execution", () => {}) };
}

test("explicit new team creates its three fixed documents through the existing Worker; direct recovery creates none", t => {
  const f = fixture(t);
  assert.equal(f.registry.openForDirectReturn(f.physical, "ordinary-thread", "direct", () => {}), undefined);
  assert.deepEqual(readdirSync(f.project), []);
  const workspace = f.open(), key = workspace.store.registration.projectKey;
  assert.deepEqual(readdirSync(join(f.project, ".aiopentool")).sort(), ["CONSTRAINTS.md", "HANDOFF.json", "project.json"]);
  assert.equal(readFileSync(join(f.project, ".aiopentool", "project.json"), "utf8"), teamInitialProjectManifest(key));
  assert.equal(readFileSync(join(f.project, ".aiopentool", "CONSTRAINTS.md"), "utf8"), TEAM_INITIAL_CONSTRAINTS);
  assert.equal(readTeamProjectManifest(f.physical)!.projectKey, key);
  assert.deepEqual(readPublicTeamConstraints(f.physical).map(file => [file.path, file.state]), [[".aiopentool/CONSTRAINTS.md", "loaded"]]);
  assert.equal(JSON.parse(readFileSync(join(f.file.proofDirectory, "initialize-project-json.json"), "utf8")).path, join(f.project, ".aiopentool", "project.json"));
  assert.equal(JSON.parse(readFileSync(join(f.file.proofDirectory, "initialize-CONSTRAINTS-md.json"), "utf8")).path, join(f.project, ".aiopentool", "CONSTRAINTS.md"));
  workspace.close(true);
});

test("existing manifest identity and both fixed file bytes survive explicit initialization", t => {
  const f = fixture(t); mkdirSync(join(f.project, ".aiopentool"));
  const manifest = teamInitialProjectManifest("retained-project") + "\n";
  writeFileSync(join(f.project, ".aiopentool", "project.json"), manifest);
  writeFileSync(join(f.project, ".aiopentool", "CONSTRAINTS.md"), "");
  const workspace = f.open(); assert.equal(workspace.store.registration.projectKey, "retained-project");
  assert.equal(readFileSync(join(f.project, ".aiopentool", "project.json"), "utf8"), manifest);
  assert.equal(readFileSync(join(f.project, ".aiopentool", "CONSTRAINTS.md"), "utf8"), "");
  f.file.ensureProjectDocuments("retained-project"); workspace.close(true);
});

test("bad manifest is rejected before initialization and a replaced metadata directory stops create-only writes", t => {
  const f = fixture(t); mkdirSync(join(f.project, ".aiopentool"));
  writeFileSync(join(f.project, ".aiopentool", "project.json"), '{"schema_version":1,"project_key":"other"}');
  assert.throws(f.open, /manifest is invalid/);
  assert.deepEqual(readdirSync(join(f.project, ".aiopentool")), ["project.json"]);
  rmSync(join(f.project, ".aiopentool", "project.json"));
  let checks = 0;
  const file = new WindowsNativeTeamHandoffFile(worker, f.root, f.accountScope, "isolated", f.physical, () => {
    if (++checks === 4) { renameSync(join(f.project, ".aiopentool"), join(f.project, "old-metadata")); mkdirSync(join(f.project, ".aiopentool")); }
  });
  assert.throws(() => file.ensureProjectDocuments("project"), /directory_changed/);
  assert.deepEqual(readdirSync(join(f.project, ".aiopentool")), []);
  assert.deepEqual(readdirSync(join(f.project, "old-metadata")), []);
});

test("optional AGENTS absence is distinct from empty files, dangling links and changed root identity", t => {
  const f = fixture(t);
  assert.equal(readOptionalTeamContextFile(f.physical, "AGENTS.md"), undefined);
  writeFileSync(join(f.project, "AGENTS.md"), ""); assert.equal(readOptionalTeamContextFile(f.physical, "AGENTS.md")!.state, "loaded");
  rmSync(join(f.project, "AGENTS.md")); symlinkSync(join(f.root, "missing.md"), join(f.project, "AGENTS.md"));
  assert.throws(() => readOptionalTeamContextFile(f.physical, "AGENTS.md"));
  rmSync(join(f.project, "AGENTS.md")); renameSync(f.project, join(f.root, "old-project")); mkdirSync(f.project);
  assert.throws(() => readOptionalTeamContextFile(f.physical, "AGENTS.md"), /directory changed/);
});

test("accepted snapshot guard detects newly added AGENTS, changed required constraints and absent receipts", t => {
  const f = fixture(t), workspace = f.open(), store = workspace.store;
  const binding = { ownerScope: { accountScope: f.accountScope }, physical: f.physical, model: "team:1", threadId: "thread", clientTurnId: "turn", input: [] } as unknown as PublicTeamBinding;
  let revision = 0;
  const capture = (key: string) => {
    const context = preparePublicTeamContext({ binding, store, clientInstanceId: workspace.clientInstanceId, toolsCapabilities: {}, handoffRaw: f.file.read()!, historyRaw: "[]", idempotencyKey: key });
    const parsed = validateTeamContext(Buffer.from(context.body!).toString(), revision ? "submit" : "adopt");
    const id = "snapshot-" + ++revision;
    // The real server fills project_id before hashing its normalized envelope.
    // Local request integrity still uses the original pre-adoption bytes.
    const receiptDigest = teamBytesDigest(canonicalJSON({ ...parsed.envelope, project_id: "server-project" }));
    if (revision === 1) assert.notEqual(receiptDigest, parsed.digest);
    store.acceptContextReceipt(key, { project_id: "server-project", context_receipt_id: id, snapshot_id: id, context_revision: revision,
      digest: receiptDigest, workspace_epoch: store.registration.workspaceEpoch, history_bytes: 2 });
    return { bundle: { project_id: "server-project", input_snapshot_id: id }, store, clientInstanceId: workspace.clientInstanceId, teamId: "1", sessionId: "thread", assertScope() {} };
  };
  const initial = capture("first"), old = teamExecutionContextGuard(initial); old();
  writeFileSync(join(f.project, "AGENTS.md"), "New rules must fence the original grant.\n");
  assert.throws(old, /constraints changed/);
  // Old frozen request bodies still replay. They do not authorize new execution.
  assert.ok(store.acceptedContext("first"));
  const current = teamExecutionContextGuard(capture("second")); current();
  writeFileSync(join(f.project, ".aiopentool", "CONSTRAINTS.md"), "changed constraints"); assert.throws(current, /constraints changed/);
  rmSync(join(f.project, ".aiopentool", "CONSTRAINTS.md")); assert.throws(current, /constraints changed/);
  assert.throws(() => teamExecutionContextGuard({ ...initial, bundle: { ...initial.bundle, input_snapshot_id: "missing" } }), /snapshot is unavailable/);
  assert.throws(() => teamExecutionContextGuard({ ...initial, clientInstanceId: "other-client" }), /identity changed/);
  workspace.close(true);
});
