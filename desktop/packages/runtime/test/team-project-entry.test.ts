import test from "node:test";
import assert from "node:assert/strict";
import { DatabaseSync } from "node:sqlite";
import { existsSync, mkdirSync, mkdtempSync } from "node:fs";
import { join, resolve } from "node:path";
import { selectVisibleTeamProject, type TeamProjectEntryPorts, parseTeamProjectPage } from "../src/team/team-project-entry";
import { TeamProjectEntryController } from "../src/preload/team-project-entry-controller";
import type { TeamProjectEntryResult } from "../src/team/team-project-entry-contract";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { TeamProjectSelection } from "../src/team/team-project-selection";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, TeamWorkspaceLocks, type TeamSqliteDatabase, teamContextPaths } from "../src/team/team-workspace-lock";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

const id = "1".repeat(32), owner = { accountScope: teamBytesDigest("owner"), generation: 1,
  owner: { authority: "https://fixture.invalid", answerUserId: "owner", relayUserId: "1" } };
const row = { project_id: id, project_name: "Answer 团队研发", team_id: 11, team_name: "研发", board_available: true, team_enabled: true };
const idle = { id: "thread", sessionId: "thread", cwd: "D:/fixture", status: { type: "idle" } };
function fixture(overrides: Partial<TeamProjectEntryPorts> = {}) {
  const calls: string[] = [];
  const p: TeamProjectEntryPorts = { assertCurrent() {}, assertScope() {}, ownerScope: async () => owner,
    readThread: async () => { calls.push("native"); return idle; }, page: async () => ({ items: [row], next_cursor: null }),
    choose: async () => id, confirm: async () => true, bind: async input => { calls.push("bind"); assert.equal(input.cwd, idle.cwd); input.assertCurrent(); }, ...overrides };
  return { calls, run: (value: unknown = { threadId: "thread" }) => selectVisibleTeamProject(p, value, new AbortController().signal) };
}
test("project button confirms trusted native workspace, paginates and never accepts renderer paths", async () => {
  const f = fixture(); assert.deepEqual(await f.run(), { state: "bound", name: row.project_name });
  assert.deepEqual(f.calls, ["native", "native", "bind"]);
  await assert.rejects(f.run({ threadId: "thread", cwd: "D:/attacker" }), /request_invalid/);
  let page = 0;
  const pages = fixture({ page: async (_o, cursor) => { assert.equal(cursor, page++ ? "page2" : ""); return { items: [row], next_cursor: page === 1 ? "page2" : null }; },
    choose: async p => p.nextCursor ? "next" : id });
  assert.equal((await pages.run()).state, "bound"); assert.equal(page, 2);
});
test("cancel, stale account, busy thread and changed workspace cannot bind", async () => {
  for (const overrides of [{ choose: async () => undefined }, { confirm: async () => false }]) {
    const f = fixture(overrides); assert.equal((await f.run()).state, "canceled"); assert.ok(!f.calls.includes("bind"));
  }
  const busy = fixture({ readThread: async () => ({ ...idle, status: { type: "active" } }) });
  await assert.rejects(busy.run(), /thread_busy/); assert.ok(!busy.calls.includes("bind"));
  let current = true;
  const stale = fixture({ assertScope() { if (!current) throw Error("stale account"); }, confirm: async () => { current = false; return true; } });
  await assert.rejects(stale.run(), /stale account/); assert.ok(!stale.calls.includes("bind"));
  let reads = 0;
  const changed = fixture({ readThread: async () => ({ ...idle, cwd: reads++ ? "D:/changed" : idle.cwd }) });
  await assert.rejects(changed.run(), /workspace_changed/); assert.ok(!changed.calls.includes("bind"));
  const wrong = fixture({ readThread: async () => ({ ...idle, sessionId: "other" }) });
  await assert.rejects(wrong.run(), /thread_unavailable/);
});
test("project pages reject duplicate identities, unsafe IDs, disabled choice and looping cursor", async () => {
  assert.throws(() => parseTeamProjectPage({ items: [row, row] }), /page_invalid/);
  assert.throws(() => parseTeamProjectPage({ items: [{ ...row, team_id: Number.MAX_SAFE_INTEGER + 1 }] }), /page_invalid/);
  await assert.rejects(fixture({ page: async () => ({ items: [{ ...row, board_available: false }] }) }).run(), /choice_invalid/);
  await assert.rejects(fixture({ page: async () => ({ items: [row], next_cursor: "repeat" }), choose: async () => "next" }).run(), /page_repeated/);
});
test("button controller deduplicates clicks and discards late response after thread change", async () => {
  let finish!: (r: TeamProjectEntryResult) => void, requests = 0;
  const messages: string[] = [];
  const controller = new TeamProjectEntryController(async request => { requests++; assert.equal(request.threadId, "one"); return new Promise(resolve => { finish = resolve; }); },
    (_busy, message) => messages.push(message));
  controller.select({ threadId: "one" }); const pending = controller.open(); await controller.open(); assert.equal(requests, 1);
  controller.select({ threadId: "two" }); finish({ state: "bound", name: "wrong thread" }); await pending;
  assert.ok(!messages.some(message => message.includes("wrong thread")));
  controller.reset(); await controller.open(); assert.equal(requests, 1);
});
test("workspace project errors do not masquerade as session errors", async () => {
  const messages: string[] = [];
  const controller = new TeamProjectEntryController(async request => {
    assert.deepEqual(request, { mode: "selected-project" });
    return null;
  }, (_busy, message) => messages.push(message));
  controller.select({ mode: "selected-project" }); await controller.open();
  assert.match(messages.at(-1)!, /项目工作区/);
  assert.doesNotMatch(messages.at(-1)!, /会话/);

  const threadController = new TeamProjectEntryController(async request => {
    assert.deepEqual(request, { threadId: "thread" });
    return null;
  }, (_busy, message) => messages.push(message));
  threadController.select({ threadId: "thread" }); await threadController.open();
  assert.match(messages.at(-1)!, /会话不可用/);
});
test("selected official project binds its trusted folder without a session key", async () => {
  const f = fixture({ readWorkspace: async () => ({ cwd: "D:/fixture" }) });
  assert.deepEqual(await f.run({ mode: "selected-project" }), { state: "bound", name: row.project_name });
  assert.deepEqual(f.calls, ["bind"]);
});
test("metadata binding survives registry restart without HANDOFF or execution lock and refuses occupied workspace", async () => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "project-entry-")), workspace = join(root, "workspace"); mkdirSync(workspace);
  const physical = resolvePhysicalWorkspace(workspace), localAppData = join(root, "appdata");
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const create = () => new TeamPublicWorkspaceRegistry({ localAppData, accountScope: owner.accountScope, openDatabase,
    createFile: () => { throw Error("metadata must not create a handoff writer"); } });
  let registry = create(), calls = 0, requestRaw = "";
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-project-metadata/v1"], teamControl: async request => {
    assert.equal(request.action, "project_workspace_bind"); const raw = Buffer.from(request.body!).toString();
    if (requestRaw) assert.equal(raw, requestRaw); requestRaw = raw; calls++;
    if (calls === 1) throw Error("lost reply");
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { project_id: id, team_id: "11", project_key: JSON.parse(raw).project_key } })) };
  } };
  const bind = () => registry.bindRegisteredProject({ physical, teamId: "11", projectId: id, transport, assertCurrent() {}, signal: new AbortController().signal });
  try {
    await assert.rejects(bind(), /lost reply/); const client = registry.clientInstanceId; registry.close(); registry = create();
    assert.equal(registry.clientInstanceId, client); assert.equal(await bind(), id); assert.equal(calls, 2);
    assert.equal(existsSync(join(workspace, ".aiopentool")), false, "selection never creates project docs or HANDOFF");
    const db = openDatabase(teamContextPaths(localAppData, owner.accountScope, "registry").physicalIndexPath);
    try {
      const locks = new TeamWorkspaceLocks(db, "other-controller"); assert.equal(locks.occupied(physical), false);
      // A durable old lock must not be reclaimed by a metadata action.
      const token = locks.acquire(physical, owner.accountScope, "prior-execution"); locks.freeze(physical, token);
      const before = db.prepare("SELECT * FROM team_physical_locks").all();
      await assert.rejects(bind(), /workspace_occupied/); assert.equal(calls, 2);
      assert.deepEqual(db.prepare("SELECT * FROM team_physical_locks").all(), before, "original lock is preserved");
    } finally { db.close(); }
  } finally { registry.close(); }
});
test("existing context for another project rejects binding before a remote mutation", () => {
  const db = new DatabaseSync(":memory:") as unknown as TeamSqliteDatabase;
  try {
    db.exec("CREATE TABLE team_context_submissions(raw_body TEXT,receipt_json TEXT)");
    db.prepare("INSERT INTO team_context_submissions VALUES(?,?)").run(JSON.stringify({ client_instance_id: "client", team_id: "11", project_id: "" }), null);
    const journal = new TeamProjectSelection(db, { accountScope: owner.accountScope, workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "key",
      physical: { physicalId: teamBytesDigest("physical"), canonicalRoot: "D:/fixture" } }, "client", "11");
    assert.throws(() => journal.prepare(id, true), /selection_conflict/);
    assert.equal(journal.selectedProjectId(), undefined);
  } finally { db.close(); }
});
