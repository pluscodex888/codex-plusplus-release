import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, writeFileSync, readFileSync, rmSync, existsSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES, type PreparedAcceptedTeamTurn } from "../src/team/public-team-turn-adapter";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";
import { TeamPublicBindingRegistry, type PublicTeamBinding } from "../src/team/team-public-binding";
import { TeamPublicWorkspaceRegistry, type PublicTeamWorkspace } from "../src/team/team-public-workspace";
import { TeamPublicRunSession, type TeamPublicRunSessionOptions } from "../src/team/team-public-run-session";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { WindowsNativeTeamHandoffFile } from "../src/team/team-native-handoff-file";
import { installTeamNativeConnectionFence } from "../src/team/team-native-connection-fence";
import { captureTeamNativeRuntimeProof, certifyPreparedTeamRuntime, preparedTeamRuntimeCapabilities, teamDocumentRegistryCapabilities } from "../src/team/team-runtime-capabilities";
import { TEAM_OWNED_VERIFIED_TOOLS } from "../src/team/team-owned-tools";
import { validateTeamContext, teamHandoffDigest, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import { TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION } from "../src/team/team-context-document-registry";
import { TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION } from "../src/team/team-runtime-capture-documents";

const worker = "D:\\team-scratch\\team-fixed-write-win-20261002\\fixed-write-worker.exe";
const cli = "C:\\Users\\Developer\\AppData\\Local\\OpenAI\\codex-offline-windows-x64-26.911.7940.0\\desktop-expanded\\OpenAI.Codex_26.911.7940.0_x64__2p2nqsd0c76g0\\app\\resources\\codexpp-codex-original.exe";
const input = () => ({ request: { model: "team:1" }, rawBody: "{}", headers: { "x-codex-thread-id": "thread" }, compact: false, signal: new AbortController().signal });
function native() {
  // Explicit host-protocol fixture; this is not installed Electron evidence.
  const connection = { connection: {}, getConnectionState() { return "connected"; }, readThread() {},
    sendInternalRequest() {}, internalResponseHandlers: new Map(), clientRequestQueue: { dispatch() {}, pendingRequests: new Map() } };
  installTeamNativeConnectionFence(connection, { enabled: true, contract: { fingerprintId: "chatgpt-26.911.7940", contract: "team-native-mutation-fence/v1" } });
  const current = { connection, mode: "exact" };
  const check = captureTeamNativeRuntimeProof({ fingerprint: () => ({ mode: current.mode, id: "chatgpt-26.911.7940" }), connection: () => current.connection });
  return { current, check };
}
function fixture(t: TestContext, options: { native?: boolean; executable?: string; enabled?: boolean; revokeAfterContext?: boolean; revokeDuringNegotiation?: boolean; existingHandoff?: boolean; editBeforeCAS?: boolean; opaqueFile?: boolean; certify?: boolean; worker?: string } = {}) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^(?:D|G):\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "runtime-capability-")), project = join(root, "project"); mkdirSync(project);
  let originalHandoff: string | undefined, nativeFile: WindowsNativeTeamHandoffFile | undefined;
  if (options.existingHandoff) {
    const content = { schema_version: 1, project_key: "existing-project", state_epoch: "existing-epoch", revision: 7, last_commit_id: "historical-commit" };
    originalHandoff = JSON.stringify({ ...content, payload_digest: teamHandoffDigest(JSON.stringify(content)) }, null, 2) + "\n";
    mkdirSync(join(project, ".aiopentool")); writeFileSync(join(project, ".aiopentool", "HANDOFF.json"), originalHandoff);
  }
  const scope: TeamOwnerScopeSnapshot = { owner: { authority: "https://fixture.invalid", answerUserId: "fixture", relayUserId: "1" },
    accountScope: "a".repeat(64), generation: 1 }, bridge = {}, host = native();
  const assertScope = (value: TeamOwnerScopeSnapshot) => assert.equal(value, scope), rollout = join(root, "rollout.jsonl");
  writeFileSync(rollout, JSON.stringify({ type: "session_meta", payload: { id: "thread", cwd: project } }) + '\n'
    + '{"type":"response_item","payload":{"type":"message","role":"assistant","content":"original","fraction":1.25}}\n'
    + '{"type":"event_msg","payload":{"type":"task_started","turn_id":"native-turn"}}\n');
  const bindings = new TeamPublicBindingRegistry({ nativeHome: root, resolveRollout: async () => rollout,
    currentBridge: () => ({ identity: bridge, scope: async () => scope, assertScope }) });
  bindings.capture({ requestId: "request", threadId: "thread", model: "team:1", input: [{ type: "text", text: "Read the project" }] }, options.native === false ? undefined : host.check);
  bindings.acceptStarted("thread", "request", "native-turn");
  const metrics = { prepares: 0, closes: 0, negotiations: 0, calls: [] as string[] }, registries: TeamPublicWorkspaceRegistry[] = [];
  const transport: TeamControlTransport = { teamContextCapabilities: async () => {
    if (++metrics.negotiations === 2 && options.revokeDuringNegotiation) host.current.connection.connection = {};
    return ["team-context/v1"];
  }, teamControl: async request => {
    metrics.calls.push(request.action);
    if (request.action === "project_adopt" || request.action === "project_context") {
      const parsed = validateTeamContext(Buffer.from(request.body!).toString(), request.action === "project_adopt" ? "adopt" : "submit");
      if (options.revokeAfterContext) host.current.connection.connection = {};
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { project_id: "b".repeat(32), context_receipt_id: "c".repeat(32),
        snapshot_id: "c".repeat(32), context_revision: 1, digest: parsed.digest, workspace_epoch: parsed.envelope.workspace_epoch,
        history_bytes: Buffer.byteLength(parsed.originalHistoryJson) } })) };
    }
    assert.equal(request.action, "run_start");
    return { status: 409, body: Buffer.from('{"success":false,"error":{"code":"fixture_stop_before_models"}}') };
  } };
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const runtime = new TeamPublicRuntime({ bindings, localAppData: root, openDatabase, assertScope, certifyCapabilities: options.certify !== false,
    authGeneration: value => { assertScope(value); return "7"; },
    workerExecutable: () => options.worker ?? worker, ownedExecutable: () => options.executable ?? cli, nodeExecutable: () => process.execPath,
    transport: () => transport, forward: async () => { throw Error("no model requested by preparation test"); },
    readCapabilities: async () => ({ status: 200, body: JSON.stringify({ success: true, data: { execution_enabled: false, context_execution: { protocol: "team-context/v1", enabled: true },
      default_budget: { configured: true, source: "server_default", policy_version: "d".repeat(64), max_model_steps: 1, max_cost_quota: 1 } } }) }),
    createWorkspaceRegistry: () => {
      const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope: scope.accountScope, openDatabase,
        createFile: (reg, check) => {
          const file = nativeFile = new WindowsNativeTeamHandoffFile(options.worker ?? worker, root, scope.accountScope, reg.workspaceId, reg.physical, check);
          if (options.editBeforeCAS) {
            const replace = file.compareAndReplace.bind(file);
            file.compareAndReplace = input => {
              const edited = { ...JSON.parse(input.expectedRaw), user_note: "concurrent external edit" }; delete edited.payload_digest;
              writeFileSync(file.path, JSON.stringify({ ...edited, payload_digest: teamHandoffDigest(JSON.stringify(edited)) }));
              return replace(input);
            };
          }
          return options.opaqueFile ? { externalWriterCASVerified: true, read: file.read.bind(file), createIfAbsent: file.createIfAbsent.bind(file),
            compareAndReplace: file.compareAndReplace.bind(file), inspectCommit: file.inspectCommit.bind(file), ensureProjectDocuments: file.ensureProjectDocuments.bind(file) } : file;
        } });
      const open = registry.open.bind(registry);
      registry.open = (...args) => { const workspace = open(...args), close = workspace.close; workspace.close = value => { metrics.closes++; close(value); }; return workspace; };
      registries.push(registry); return registry;
    } });
  const adapter = new PublicTeamTurnAdapter({ requiredCapabilities: () => REQUIRED_TEAM_CAPABILITIES,
    allowTrustedPreparation: () => options.enabled !== false, ownerScope: async () => scope, assertOwnerScope: assertScope,
    transport: () => transport, prepare: async value => { metrics.prepares++; return runtime.prepare(value); },
    prepareSideTurn: value => runtime.prepareSideTurn(value) });
  t.after(() => { registries.forEach(value => value.close()); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { adapter, runtime, scope, metrics, project, host, originalHandoff, get file() { return nativeFile!; }, prepare: async () => {
    const prepared = await runtime.prepare({ ...input(), ownerScope: scope });
    if (prepared.kind === "acceptedRun") assert.fail("ordinary capability fixture must prepare a new Run");
    return prepared;
  } };
}

test("default team gate and ordinary models do not prepare or probe", async t => {
  const f = fixture(t, { enabled: false });
  assert.equal((await f.adapter.handle(input()))!.status, 503);
  assert.equal(await f.adapter.handle({ ...input(), request: { model: "ordinary" } }), null);
  assert.equal(f.metrics.prepares, 0); assert.deepEqual(f.metrics.calls, []);
  assert.equal(existsSync(join(f.project, ".aiopentool")), false);
});
test("explicit enable without native evidence never submits context", async t => {
  const f = fixture(t, { native: false });
  assert.equal((await f.adapter.handle(input()))!.status, 502);
  assert.deepEqual(f.metrics.calls, []); assert.equal(existsSync(join(f.project, ".aiopentool")), false);
});
test("partial preparation failure closes the real workspace and leaves no active session", async t => {
  const f = fixture(t, { executable: "D:\\team-scratch\\not-a-cli.exe" });
  assert.equal((await f.adapter.handle(input()))!.status, 502);
  assert.equal(f.metrics.closes, 1); assert.equal(f.runtime.hasPrimaryThread("thread"), false); assert.deepEqual(f.metrics.calls, []);
});
test("real SQLite native file proof and pinned CLI certify all six before context and run start", async t => {
  const f = fixture(t), prepared = await f.prepare(), facts = preparedTeamRuntimeCapabilities(prepared);
  const caps = validateTeamContext(Buffer.from(prepared.context.body!).toString(), "adopt").envelope.tools_capabilities as Record<string, unknown>;
  assert.deepEqual(caps.context_document_registry, { schema: "document_registry/v1", write_evidence: "fixed-context-write/v1" });
  assert.deepEqual(caps.visual_comparison_spec_registration, TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION);
  assert.deepEqual(caps.runtime_capture_spec_registration, TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION);
  assert.equal(caps.runtime_page_capture, undefined, "document registration cannot advertise browser execution");
  assert.equal(caps.visual_pixel_comparison, undefined, "draft registration does not require or grant pixel execution");
  for (const key of Object.keys(REQUIRED_TEAM_CAPABILITIES)) assert.equal(facts[key as keyof typeof facts], true, key);
  assert.deepEqual(preparedTeamRuntimeCapabilities({ ...prepared }), REQUIRED_TEAM_CAPABILITIES, "copied fields cannot copy a private preparation proof");
  prepared.context.body = Buffer.from("{}");
  assert.deepEqual(preparedTeamRuntimeCapabilities(prepared), REQUIRED_TEAM_CAPABILITIES, "frozen request bytes remain part of admission");
  prepared.close!();
  const next = fixture(t);
  assert.equal((await next.adapter.handle(input()))!.status, 409);
  assert.deepEqual(next.metrics.calls, ["project_adopt", "run_start"]); assert.equal(next.metrics.closes, 1);
});
test("acceptedRun capability proof binds the original SQLite source and current native witnesses", async t => {
  const f = fixture(t), prepared = await f.prepare();
  try {
    const parsed = validateTeamContext(Buffer.from(prepared.context.body!).toString(), "adopt");
    const receipt = { project_id: "b".repeat(32), context_receipt_id: "c".repeat(32), snapshot_id: "c".repeat(32),
      context_revision: 1, digest: parsed.digest, workspace_epoch: parsed.envelope.workspace_epoch,
      history_bytes: Buffer.byteLength(parsed.originalHistoryJson) };
    prepared.acceptReceipt!(receipt); prepared.startBody(receipt);
    const runId = "e".repeat(32); prepared.runAccepted!({ run_id: runId });
    // White-box access is limited to proof witnesses from the actual runtime.
    // This is not an ACK/reattachment/driver integration test: no lifecycle
    // callback is started and no server/model/tool request is sent.
    const sessions = Reflect.get(f.runtime, "sessions") as Map<string, { binding: PublicTeamBinding; workspace: PublicTeamWorkspace; session: TeamPublicRunSession }>;
    assert.equal(sessions.size, 1);
    const entry = sessions.values().next().value!;
    const options = Reflect.get(entry.session, "options") as TeamPublicRunSessionOptions;
    assert.ok(options.roleExecutor instanceof TeamOwnedRoleExecutor);
    const r = entry.workspace.store.registration, b = entry.binding;
    const source = entry.workspace.store.publicRunSourceSeed({ accountScope: b.ownerScope.accountScope,
      workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch, clientInstanceId: entry.workspace.clientInstanceId,
      threadId: b.threadId, nativeTurnId: b.nativeTurnId, clientTurnId: b.clientTurnId, teamId: b.model.slice(5) })!;
    assert.equal(source.runId, runId); assert.equal(source.initialHistoryRaw, parsed.originalHistoryJson);
    const sourceRaw = JSON.stringify(source), handoffRaw = entry.workspace.file.read();
    const proofInput = { ...entry, historyRaw: source.initialHistoryRaw, ownedExecutable: cli, executor: options.roleExecutor, originalSource: source };
    const resumed: PreparedAcceptedTeamTurn = { kind: "acceptedRun", acceptedRun: { runId },
      start: prepared.start, beforeEvents: prepared.beforeEvents, projectEvents: prepared.projectEvents };
    const assertAll = () => { const facts = preparedTeamRuntimeCapabilities(resumed);
      for (const key of Object.keys(REQUIRED_TEAM_CAPABILITIES)) assert.equal(facts[key as keyof typeof facts], true, key); };
    const wrongRun: PreparedAcceptedTeamTurn = { ...resumed, acceptedRun: { runId: "f".repeat(32) } };
    assert.throws(() => certifyPreparedTeamRuntime(wrongRun, proofInput), /original_source_unverified/);
    assert.deepEqual(preparedTeamRuntimeCapabilities(wrongRun), REQUIRED_TEAM_CAPABILITIES);
    const wrongSource: PreparedAcceptedTeamTurn = { ...resumed };
    assert.throws(() => certifyPreparedTeamRuntime(wrongSource, { ...proofInput, originalSource: { ...source, initialHistoryRaw: "[]" } }), /original_source_unverified/);
    assert.deepEqual(preparedTeamRuntimeCapabilities(wrongSource), REQUIRED_TEAM_CAPABILITIES);
    certifyPreparedTeamRuntime(resumed, proofInput); assertAll();
    resumed.acceptedRun.runId = "f".repeat(32);
    assert.deepEqual(preparedTeamRuntimeCapabilities(resumed), REQUIRED_TEAM_CAPABILITIES);
    resumed.acceptedRun.runId = runId; assertAll();
    const db = Reflect.get(entry.workspace.store, "db") as TeamSqliteDatabase;
    db.prepare("UPDATE team_public_run_sources SET native_baseline_raw='[]' WHERE client_turn_id=?").run(source.identity.clientTurnId);
    assert.deepEqual(preparedTeamRuntimeCapabilities(resumed), REQUIRED_TEAM_CAPABILITIES);
    db.prepare("UPDATE team_public_run_sources SET native_baseline_raw=? WHERE client_turn_id=?").run(source.nativeBaselineRaw, source.identity.clientTurnId);
    assertAll(); assert.equal(JSON.stringify(entry.workspace.store.publicRunSourceSeed(source.identity)), sourceRaw);
    f.host.current.connection.connection = {};
    assert.deepEqual(preparedTeamRuntimeCapabilities(resumed), REQUIRED_TEAM_CAPABILITIES);
    assert.equal(entry.workspace.file.read(), handoffRaw); assert.deepEqual(f.metrics.calls, []);
  } finally { await prepared.close?.(); }
});
test("registry descriptor cannot be supplied by metadata, a CAS boolean or an uncertified factory", async t => {
  assert.deepEqual(teamDocumentRegistryCapabilities({ schema: "document_registry/v1", write_evidence: "fixed-context-write/v1" }, TEAM_OWNED_VERIFIED_TOOLS), {});
  for (const options of [{ opaqueFile: true }, { certify: false }, { worker: "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe" }]) {
    const f = fixture(t, options), prepared = await f.prepare();
    const caps = validateTeamContext(Buffer.from(prepared.context.body!).toString(), "adopt").envelope.tools_capabilities as Record<string, unknown>;
    assert.equal(caps.context_document_registry, undefined);
    assert.equal(caps.visual_comparison_spec_registration, undefined);
    assert.equal(caps.runtime_capture_spec_registration, undefined);
    assert.equal(preparedTeamRuntimeCapabilities(prepared).handoffFileCAS, "worker" in options);
    assert.deepEqual(f.metrics.calls, []); prepared.close!();
  }
});
test("visual Begin capability requires the actual new Worker while preserving the old registry capability", async t => {
  for (const [name, executable, supported] of [
    ["new-worker", "D:/team-scratch/team-windows-operation-begin-control-20261002/operation-begin-worker.exe", true],
    ["old-worker", worker, false],
  ] as const) await t.test(name, async t => {
    const f = fixture(t, { worker: executable }), prepared = await f.prepare();
    try {
      const caps = validateTeamContext(Buffer.from(prepared.context.body!).toString(), "adopt").envelope.tools_capabilities as Record<string, unknown>;
      assert.deepEqual(caps.context_document_registry, { schema: "document_registry/v1", write_evidence: "fixed-context-write/v1" });
      assert.deepEqual(caps.visual_comparison_spec_registration, TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION);
      assert.deepEqual(caps.runtime_capture_spec_registration, TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION);
      assert.equal(caps.runtime_page_capture, undefined);
      assert.deepEqual(caps.visual_operation_begin, supported ? { schema: "team-visual-operation-begin/v1", tools: ["write_file"] } : undefined);
      assert.deepEqual(f.metrics.calls, [], "capability preparation neither begins an operation nor starts a model");
    } finally { prepared.close!(); }
  });
});
test("native transport change after context prevents run start and closes workspace", async t => {
  const f = fixture(t, { revokeAfterContext: true });
  assert.equal((await f.adapter.handle(input()))!.status, 503);
  assert.deepEqual(f.metrics.calls, ["project_adopt"]); assert.equal(f.metrics.closes, 1);
});
test("a negotiation await cannot send context after native authority changes", async t => {
  const f = fixture(t, { revokeDuringNegotiation: true });
  assert.equal((await f.adapter.handle(input()))!.status, 503);
  assert.deepEqual(f.metrics.calls, []); assert.equal(f.metrics.closes, 1);
});
test("side intake needs the same actual local preparation proof", async t => {
  const f = fixture(t), prepared = await f.prepare(), parsed = validateTeamContext(Buffer.from(prepared.context.body!).toString(), "adopt");
  prepared.acceptReceipt!({ project_id: "b".repeat(32), context_receipt_id: "c".repeat(32), snapshot_id: "c".repeat(32),
    context_revision: 1, digest: parsed.digest, workspace_epoch: parsed.envelope.workspace_epoch, history_bytes: Buffer.byteLength(parsed.originalHistoryJson) });
  prepared.runAccepted!({ run_id: "e".repeat(32) });
  const side = { threadId: "thread", parentRunId: "e".repeat(32), messageId: "side-one", input: [{ type: "text", text: "Explain" }], signal: new AbortController().signal };
  assert.equal((await f.adapter.handleSideTurn(side)).status, 409);
  assert.deepEqual(f.metrics.calls, ["project_context", "run_start"]);
  f.host.current.mode = "compatible";
  assert.equal((await f.adapter.handleSideTurn({ ...side, messageId: "side-two" })).status, 502);
  assert.deepEqual(f.metrics.calls, ["project_context", "run_start"]); prepared.close!();
});
test("request and prepared DTO capability claims cannot authorize the public gate", async () => {
  let closed = 0;
  const scope = {} as TeamOwnerScopeSnapshot;
  const adapter = new PublicTeamTurnAdapter({ requiredCapabilities: () => REQUIRED_TEAM_CAPABILITIES, allowTrustedPreparation: () => true,
    ownerScope: async () => scope, assertOwnerScope() {},
    transport: () => ({ teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => assert.fail("unattested preparation must not submit") }),
    prepare: async () => ({ context: { action: "project_adopt", body: Buffer.from("{}") }, startBody: () => Buffer.from("{}"), close: () => { closed++; },
      capabilities: Object.fromEntries(Object.keys(REQUIRED_TEAM_CAPABILITIES).map(key => [key, true])) }) });
  assert.equal((await adapter.handle({ ...input(), request: { model: "team:1", capabilities: { durableContext: true } } }))!.status, 503);
  assert.equal(closed, 1);
});
test("native fingerprint connection and installed fence must remain exact", () => {
  const f = native(); f.check(); f.current.mode = "compatible"; assert.throws(f.check, /native_changed/);
  assert.throws(() => captureTeamNativeRuntimeProof({ fingerprint: () => ({ mode: "exact", id: "chatgpt-26.911.7940" }), connection: () => ({}) }), /native_unverified/);
  const broken = native(); (broken.current.connection as any).sendInternalRequest = undefined;
  assert.throws(() => captureTeamNativeRuntimeProof({ fingerprint: () => ({ mode: "exact", id: "chatgpt-26.911.7940" }), connection: () => broken.current.connection }), /native_unverified/);
  const replaced = native(); replaced.current.connection.sendInternalRequest = () => {};
  assert.throws(replaced.check, /hook_changed/);
  assert.throws(() => captureTeamNativeRuntimeProof({ fingerprint: () => ({ mode: "exact", id: "chatgpt-26.911.7940" }), connection: () => replaced.current.connection }), /hook_changed/);
});
test("adopted HANDOFF without historical local proof gains only a same-byte capability proof", async t => {
  const f = fixture(t, { existingHandoff: true }), prepared = await f.prepare();
  assert.equal(preparedTeamRuntimeCapabilities(prepared).handoffFileCAS, true);
  assert.equal(f.file.read(), f.originalHandoff);
  assert.equal(f.file.inspectCommit("historical-commit"), "not_started", "never invent local completion of an imported commit");
  const commit = "capability-" + teamBytesDigest(f.originalHandoff!);
  assert.equal(f.file.inspectCommit(commit), "durably_applied");
  const proof = JSON.parse(readFileSync(join(f.file.proofDirectory, commit + ".json"), "utf8"));
  assert.equal(proof.expected_digest, proof.candidate_digest);
  const check = f.file.captureCapabilityProof(); assert.equal(check(), true);
  writeFileSync(f.file.path, f.originalHandoff + " ");
  assert.throws(check, /identity_changed/); prepared.close!();
});
test("capability CAS never overwrites a concurrent edit of an adopted HANDOFF", async t => {
  const f = fixture(t, { existingHandoff: true, editBeforeCAS: true });
  assert.equal((await f.adapter.handle(input()))!.status, 502);
  assert.equal(JSON.parse(f.file.read()!).user_note, "concurrent external edit");
  assert.deepEqual(f.metrics.calls, []); assert.equal(f.metrics.closes, 1);
  assert.equal(f.file.inspectCommit("capability-" + teamBytesDigest(f.originalHandoff!)), "not_started");
});
