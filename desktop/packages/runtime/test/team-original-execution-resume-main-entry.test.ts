import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, mkdtempSync, mkdirSync, writeFileSync, rmSync } from "node:fs";
import { isAbsolute, join, resolve } from "node:path";
import { EventEmitter } from "node:events";
import vm from "node:vm";
import ts from "typescript";
import { TeamPublicBindingRegistry } from "../src/team/team-public-binding";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";

const source = readFileSync(resolve(__dirname, "../src/main.ts"), "utf8");
function section(start: string, end: string) {
  const a = source.indexOf(start), b = source.indexOf(end, a + start.length); assert.ok(a >= 0 && b > a);
  return source.slice(a, b);
}
function fixture(t: { after(fn: () => void): void }) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch(?:\\|$)/i);
  const root = mkdtempSync(join(temp, "original-resume-main-"));
  t.after(() => { assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const cwd = join(root, "workspace"), home = join(root, "home"); mkdirSync(cwd); mkdirSync(home);
  const path = join(home, "rollout.jsonl"), threadId = "original-thread", runId = "b".repeat(32);
  writeFileSync(path, JSON.stringify({ type: "session_meta", payload: { id: threadId, cwd } }) + "\n");
  const owner = { accountScope: "a".repeat(64) } as TeamOwnerScopeSnapshot;
  const client = { teamAccountScope: async () => owner, isTeamAccountScopeCurrent: (scope: unknown) => scope === owner };
  const registry = new TeamPublicBindingRegistry({ nativeHome: home, resolveRollout: async () => path,
    currentBridge: () => ({ identity: client, scope: client.teamAccountScope, assertScope(scope) { assert.equal(scope, owner); } }) });
  const contents = Object.assign(new EventEmitter(), { id: 7, isDestroyed: () => false, mainFrame: {} });
  const parent = { webContents: contents, isDestroyed: () => false };
  const sent: any[] = [], dialogs: any[] = [], targets: any[] = [], selectedModels: any[] = [], diagnostics: any[] = [];
  let hook = async () => {}, target: any = { runId, model: "team:7", teamId: "7" }, currentThread = threadId;
  const thread: any = { id: threadId, sessionId: threadId, cwd, status: { type: "idle" }, turns: [{ id: "old-turn", status: "interrupted" }] };
  const connection = { connection: {}, getConnectionState: () => "connected", async readThread(id: string, options: unknown) {
    assert.equal(id, threadId); assert.equal(JSON.stringify(options), JSON.stringify({ includeTurns: true })); await hook(); return thread;
  } };
  const admissions = new WeakMap(), wrapped = new WeakSet(), handlers = new Map();
  const fence = { assertCurrent() {}, withExclusiveThread: async (id: string, action: () => unknown) => { assert.equal(id, threadId); return action(); },
    waitForDesktopDispatch: async (value: any, dispatch: () => Promise<unknown>) => {
      value.assertCurrent(); const result = await dispatch(); value.assertCurrent();
      assert.equal(sent.at(-1)?.request.id, value.requestId); assert.equal(value.webContentsId, contents.id); return result;
    } };
  const globals: Record<string, unknown> = {
    AbortController, AbortSignal, Map, WeakMap, Error, Promise, isAbsolute, resolvePhysicalWorkspace,
    TEAM_CONTEXT_TRANSPORT_ENABLED: true, TEAM_EXECUTION_ENABLED: true, TEAM_NATIVE_SIDE_ENABLED: false,
    BrowserWindow: { getFocusedWindow: () => parent, fromWebContents: () => parent },
    officialVisibleThreadIDByWebContents: { get: () => currentThread }, currentTeamBridgeClient: () => client,
    teamNativeConnectionForWindow: () => connection, asRecord: (v: unknown) => v,
    currentOfficialClientRuntimeFingerprintSelection: () => ({ mode: "exact", rule: { id: "exact" } }),
    WINDOWS_TEAM_SCHEMA_FINGERPRINT: { fingerprintId: "exact" }, installTeamNativeFenceForWindow() {},
    getTeamNativeConnectionFence: () => fence, currentPublicTeamBindings: () => registry,
    currentTeamActiveSourceGuard: () => ({ assertActive() {} }), getActiveAgentProvider: () => "relay",
    isAiOpenToolBenefitRelayConfig: () => true, getAgentProviderConfigForBridge: () => ({}),
    currentPublicTeamRuntime: () => ({ originalExecutionResumeTarget(value: any) { targets.push(value); return target; } }),
    ipcMain: { _invokeHandlers: handlers }, DESKTOP_MESSAGE_FROM_VIEW_CHANNEL: "request-channel",
    officialAppServerWrappedInvokeListeners: wrapped, randomUUID: () => "actual-native-request", OFFICIAL_APP_SERVER_REQUEST_TYPE: "mcp-request",
    teamOriginalExecutionResumeRequests: admissions, diagnostic: (...args: unknown[]) => diagnostics.push(args), dialog: { showMessageBox: async (_parent: unknown, value: unknown) => dialogs.push(value) },
    wrapOfficialLocalConnectionThreadList() {},
    normalizeOfficialAppServerDynamicToolSchemas: () => ({ changed: false }),
    enrichOfficialThreadReadForQuotaRecovery: () => ({ changed: false }), normalizeOfficialAppServerPermissionDefaults: () => ({ changed: false }),
    composerModelSelections: { resolve: () => "composer-new-selection" }, composerModelSelectionScope: () => "scope", cleanOptionalString: (v: unknown) => v,
    bindOfficialAppServerRequestToActiveModelSource: (_envelope: unknown, model: unknown) => { selectedModels.push(model); return { changed: false }; },
    captureDesktopPermissionFinalRequestBoundaryV1() {}, isLocalOfficialAppServerRequestEnvelope: () => true,
    currentUserRoutingRuntime: () => ({ beforeRequest: async () => {} }),
    rememberOfficialAppServerRequest(envelope: any, id: number, admission: any) {
      assert.equal(id, contents.id); assert.ok(admission); const p = envelope.request.params;
      registry.capture({ requestId: envelope.request.id, threadId: p.threadId, model: p.model, input: p.input, cwd: p.cwd }, () => {}, admission.control);
      admission.captured = true;
    }, maybeRespondToOfficialApiAuthStatusRequest: () => false,
    withCurrentTeamDirectReturn: async (_input: unknown, dispatch: () => unknown) => dispatch(),
  };
  const js = ts.transpileModule(section("function wrapOfficialAppServerInvokeListener(", "function normalizeOfficialAppServerPermissionDefaults(")
    + section("const teamOriginalExecutionResumeMenus =", "const teamNativeConnectionIds =")
    + "\nglobalThis.wrap=wrapOfficialAppServerInvokeListener;globalThis.run=resumeCurrentOriginalTeamTask;",
    { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;
  const context = vm.createContext(globals); vm.runInContext(js, context);
  const listener = context.wrap(async (event: any, envelope: any) => {
    assert.equal(event.sender, contents); assert.equal(event.senderFrame, contents.mainFrame); sent.push(envelope);
    registry.acceptStarted(threadId, envelope.request.id, "actual-native-turn");
  }); handlers.set("request-channel", listener);
  return { run: context.run as () => Promise<void>, registry, owner, sent, dialogs, targets, selectedModels, threadId, runId, thread, diagnostics, contents,
    changeTarget: (value: unknown) => { target = value; }, duringRead: (fn: () => Promise<void>) => { hook = fn; },
    switchThread: () => { currentThread = "other-thread"; }, cwd };
}

test("explicit main menu action sends original model through native wrapper capture started receipt and HTTP binding", async t => {
  const f = fixture(t); await f.run();
  assert.equal(f.dialogs.length, 0); assert.equal(f.sent.length, 1); assert.equal(f.targets[0].threadId, f.threadId);
  assert.equal(f.targets[0].physical.canonicalRoot, f.cwd); assert.deepEqual(f.selectedModels, ["team:7"]);
  assert.equal(f.sent[0].request.id, "actual-native-request");
  assert.equal(JSON.stringify(f.sent[0].request.params.input), JSON.stringify([{ type: "text", text: "恢复原任务", text_elements: [] }]));
  assert.equal(f.sent[0].request.params.originalRunResume, undefined);
  const binding = await f.registry.resolve("team:7", { session_id: f.threadId }, f.owner);
  assert.deepEqual(binding.originalRunResume, { runId: f.runId }); assert.equal(binding.nativeTurnId, "actual-native-turn");
  assert.match(source, /id: "team-original-execution-resume", label: "恢复原任务…"/);
});

test("main resume rejects absent or mismatched original target before native dispatch", async t => {
  for (const target of [undefined, { runId: "b".repeat(32), model: "team:other", teamId: "7" }, { runId: "unknown", model: "team:7", teamId: "7" }]) {
    const f = fixture(t); f.changeTarget(target); await f.run(); assert.equal(f.sent.length, 0); assert.equal(f.dialogs.length, 1);
  }
});

test("a concurrent ordinary user turn or visible thread change cancels only the menu control", async t => {
  const f = fixture(t); f.duringRead(async () => {
    f.registry.capture({ requestId: "user-new-input", threadId: f.threadId, model: "team:7", cwd: f.cwd, input: [{ type: "text", text: "new supplement" }] });
  }); await f.run(); assert.equal(f.sent.length, 0); assert.equal(f.registry.capturedRequestId(f.threadId), "user-new-input");
  const g = fixture(t); g.duringRead(async () => g.switchThread()); await g.run(); assert.equal(g.sent.length, 0);
});

test("active and unknown native thread state cannot start original resume", async t => {
  for (const patch of [{ status: { type: "active" } }, { status: { type: "idle", unknown: true } },
    { turns: [{ id: "active-turn", status: "inProgress" }] }, { turns: null }]) {
    const f = fixture(t); Object.assign(f.thread, patch); await f.run(); assert.equal(f.sent.length, 0);
    assert.equal(f.diagnostics[0][2].code, "team_history_native_not_idle");
  }
});

test("closing the native window releases a stalled read and its late result cannot dispatch", async t => {
  const f = fixture(t); let release!: () => void, started!: () => void;
  const reading = new Promise<void>(resolve => { started = resolve; });
  f.duringRead(() => { started(); return new Promise<void>(resolve => { release = resolve; }); });
  const pending = f.run(); await reading; f.contents.emit("destroyed"); await pending;
  assert.equal(f.sent.length, 0); assert.equal(f.dialogs.length, 0); release();
  await new Promise<void>(resolve => setImmediate(resolve)); assert.equal(f.sent.length, 0);
  assert.equal(f.diagnostics[0][2].code, "team_original_resume_stopped");
});
