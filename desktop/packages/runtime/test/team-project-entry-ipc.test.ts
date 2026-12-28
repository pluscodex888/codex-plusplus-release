import test from "node:test";
import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { readFileSync } from "node:fs";
import ts from "typescript";
import { selectVisibleTeamProject } from "../src/team/team-project-entry";
import { listRegisteredTeamProjects } from "../src/team/team-project-selection-client";
import { TEAM_PROJECT_ENTRY_BINDING, TEAM_PROJECT_ENTRY_OPEN, TEAM_PROJECT_RESIDENT_SETTING, TEAM_PROJECT_RESIDENT_STATUS } from "../src/team/team-project-entry-contract";
const source = readFileSync("packages/runtime/src/main.ts", "utf8");
const code = source.slice(source.indexOf("function teamSavedResultBindingFor("), source.indexOf("function teamSideHistoryBindingFor("))
  + source.slice(source.indexOf("ipcMain.handle(TEAM_PROJECT_ENTRY_BINDING,"), source.indexOf("const teamSavedResultDeliveries"));
assert.ok(code.length > 3000);
const compiled = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;
function fixture() {
  const contents = Object.assign(new EventEmitter(), { id: 7, mainFrame: {}, getURL: () => "app://-/index.html", isDestroyed: () => false });
  const parent = { isDestroyed: () => false }, owner = {}, handlers = new Map<string, any>();
  let sourceIdentity = "source", visible = "thread", calls = 0, lists = 0, dialogs = 0, busy = false, active = true, selectedRoute: { name: string; cwd: string } | null = null, runtimeMode: "exact" | "nearest-compatible" = "exact", confirm = async () => 0;
  const connection = { connection: {}, readThread: async (id: string) => ({ id, sessionId: id, cwd: "D:/trusted-workspace", status: { type: busy ? "active" : "idle" } }) };
  const client = { teamAccountScope: async () => owner, isTeamAccountScopeCurrent: (v: unknown) => v === owner,
    teamContextCapabilities: async () => ["team-project-metadata/v1"], teamControl: async (request: any) => {
      assert.equal(request.action, "project_list"); lists++;
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { items: [
        { project_id: "1".repeat(32), project_name: "Answer", team_name: "研发", team_id: 11, team_enabled: true, board_available: true }], next_cursor: null } })) };
    } };
  const ports = { ipcMain: { handle: (key: string, fn: any) => handlers.set(key, fn) },
    currentTeamActiveSourceGuard: () => ({ isActive: () => active }), BrowserWindow: { fromWebContents: () => parent },
    currentOfficialClientRuntimeFingerprintSelection: () => ({ mode: runtimeMode, rule: { id: "fixture", composerInteraction: { dom: {} } } }),
    WINDOWS_TEAM_SCHEMA_FINGERPRINT: { fingerprintId: "fixture" }, TEAM_PROJECT_ENTRY_BINDING, TEAM_PROJECT_ENTRY_OPEN, TEAM_PROJECT_RESIDENT_SETTING, TEAM_PROJECT_RESIDENT_STATUS,
    asRecord: (v: unknown) => v && typeof v === "object" && !Array.isArray(v) ? v : null,
    officialVisibleThreadIDByWebContents: { get: () => visible }, currentTeamBridgeClient: () => client,
    currentTeamMetadataBridgeClient: () => client,
    composerModelSelectionScope: () => sourceIdentity, teamNativeConnectionForWindow: () => connection,
    listRegisteredTeamProjects, selectVisibleTeamProject,
    Menu: { buildFromTemplate: (items: any[]) => ({ popup: (options: any) => { items.find(item => item.enabled).click(); options.callback(); }, closePopup() {} }) },
    dialog: { showMessageBox: async (_parent: unknown, options: any) => { dialogs++; assert.match(options.detail, /D:\/trusted-workspace/); return { response: await confirm() }; } },
    currentPublicTeamRuntime: () => ({ bindRegisteredProject: async (input: any) => { input.assertCurrent(); assert.equal(input.physical.canonicalRoot, "D:/trusted-workspace"); calls++; } }),
    readOfficialSelectedProjectRoute: async () => selectedRoute,
    join: (...parts: string[]) => parts.join("/"),
    DESKTOP_CODEX_HOME: "D:/codex-home",
    resolvePhysicalWorkspace: (cwd: string) => ({ canonicalRoot: cwd }), isAbsolute: (cwd: string) => cwd.startsWith("D:/"), diagnostic() {},
    AbortController, AbortSignal, setInterval, clearInterval };
  new Function(...Object.keys(ports), compiled)(...Object.values(ports));
  const event = { sender: contents, senderFrame: contents.mainFrame };
  return { invoke: (value: unknown = { threadId: "thread" }) => handlers.get(TEAM_PROJECT_ENTRY_OPEN)(event, value),
    binding: () => handlers.get(TEAM_PROJECT_ENTRY_BINDING)(event), contents,
    get counts() { return { calls, lists, dialogs }; }, setBusy() { busy = true; },
    onConfirm(fn: () => Promise<number>) { confirm = fn; }, switchSource() { sourceIdentity = "changed"; }, navigate() { visible = "other"; }, setRuntimeMode(value: "exact" | "nearest-compatible") { runtimeMode = value; }, setSelectedWorkspace() { selectedRoute = { name: "Answer", cwd: "D:/trusted-workspace" }; },
    setSourceActive(value: boolean) { active = value; } };
}
test("actual project IPC lists, confirms native cwd and binds while execution gates remain untouched", async () => {
  const f = fixture(); assert.ok(f.binding()); assert.deepEqual(await f.invoke(), { state: "bound", name: "Answer" });
  assert.deepEqual(f.counts, { calls: 1, lists: 1, dialogs: 1 }); assert.equal(f.contents.listenerCount("destroyed"), 0);
});
test("project entry remains visible on nearest-compatible runtime while execution stays gated", async () => {
  const f = fixture(); f.setRuntimeMode("nearest-compatible"); assert.ok(f.binding());
});
test("workspace project binding remains available on a compatible runtime without a session gate", async () => {
  const f = fixture(); f.setRuntimeMode("nearest-compatible"); f.setSelectedWorkspace();
  assert.deepEqual(await f.invoke({ mode: "selected-project" }), { state: "bound", name: "Answer" });
});
test("actual project IPC rejects renderer authority, busy native thread and stale source at confirmation", async () => {
  const f = fixture(); for (const value of [null, { threadId: "other" }, { threadId: "thread", cwd: "D:/forged" }]) assert.equal(await f.invoke(value), null);
  assert.equal(f.counts.lists, 0); f.setBusy(); assert.equal((await f.invoke()).state, "unavailable"); assert.equal(f.counts.calls, 0);
  const stale = fixture(); stale.onConfirm(async () => { stale.switchSource(); return 0; });
  assert.equal((await stale.invoke()).state, "unavailable"); assert.equal(stale.counts.calls, 0);
});
test("actual project IPC never binds after cancel or double click", async () => {
  const f = fixture(); let finish!: (value: number) => void;
  f.onConfirm(() => new Promise(resolve => { finish = resolve; }));
  const pending = f.invoke(); await new Promise(resolve => setImmediate(resolve));
  assert.equal((await f.invoke()).state, "unavailable"); assert.equal(f.counts.lists, 1);
  finish(1); assert.equal((await pending).state, "canceled"); assert.equal(f.counts.calls, 0);
});

test("project metadata remains usable while execution source is inactive", async () => {
  const f = fixture(); f.setSourceActive(false); f.setSelectedWorkspace();
  assert.ok(f.binding());
  assert.deepEqual(await f.invoke({ mode: "selected-project" }), { state: "bound", name: "Answer" });
  assert.deepEqual(f.counts, { calls: 1, lists: 1, dialogs: 1 });
});
