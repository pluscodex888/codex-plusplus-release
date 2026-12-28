import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import test, { type TestContext } from "node:test";
import { DatabaseSync } from "node:sqlite";
import { TeamOwnedTools, TEAM_OWNED_VERIFIED_TOOLS, teamOwnedToolsForWorker } from "../src/team/team-owned-tools";
import { OwnedTeamAppServer } from "../src/team/team-owned-app-server";
import { TeamOwnedToolDispatcher, type OwnedTeamToolCall } from "../src/team/team-owned-tool-dispatcher";
import { TeamPreToolGate, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import type { TeamModelGrant } from "../src/team/team-owned-provider";
import { teamBytesDigest } from "../src/team/team-context-protocol";

const worker = process.env.TEAM_DIRECTORY_WORKER!;
const diskCleanup = new Map<string, (() => void)[]>();
const grant: TeamModelGrant = { run_id: "a".repeat(32), task_id: "b".repeat(32), grant_id: "c".repeat(32), grant_token: "fixture-memory-only",
  client_instance_id: "client", model: "gpt-6-astra", reasoning_effort: "low", bundle_digest: "d".repeat(64) };
function disk(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "directory-"));
  const cleanup: (() => void)[] = []; diskCleanup.set(root, cleanup);
  t.after(() => { for (const close of cleanup) close(); diskCleanup.delete(root); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return root;
}
function authority(root: string): TeamToolAuthority {
  return { ownerScope: "account", authGeneration: "generation", executionId: grant.run_id, workspaceEpoch: "epoch", grantId: grant.grant_id,
    grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60_000, frozen: false, allowedTools: ["create_directory", "read_file", "write_file"],
    allowedEffects: ["read", "write"], canonicalWriteRoots: [root], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
}
function call(path: string, id = path): OwnedTeamToolCall { return { threadId: "thread", turnId: "turn", callId: id, tool: "create_directory", args: { path } }; }
function localRuntime(transform: (value: Record<string, unknown>) => Record<string, unknown> = value => value): OwnedTeamAppServer {
  return { async executeSandboxCommand(argv: string[]) {
    const result = spawnSync(argv[0], argv.slice(1), { encoding: "utf8", windowsHide: true, shell: false, timeout: 25_000 });
    if (result.error) throw result.error;
    return transform({ stdout: result.stdout, stderr: result.stderr, exitCode: result.status });
  } } as OwnedTeamAppServer;
}
function handlers(root: string, auth = authority(root), runtime = localRuntime()) {
  return new TeamOwnedTools(root, () => auth, () => runtime, new AbortController().signal, process.execPath, worker);
}
function brokerHandlers(root: string, auth: TeamToolAuthority, runtime = localRuntime()) {
  return new TeamOwnedTools(root, () => auth, () => runtime, new AbortController().signal, process.execPath, worker, () => {});
}
async function run(tools: TeamOwnedTools, request: OwnedTeamToolCall) { tools.operation(request, teamBytesDigest(request.callId)); return tools.execute(request); }
function dispatcher(t: TestContext, root: string, tools: TeamOwnedTools, auth = authority(root)) {
  const database = new DatabaseSync(join(root, "operations.sqlite"));
  database.exec("CREATE TABLE operations (id TEXT PRIMARY KEY, state TEXT, fact TEXT)");
  diskCleanup.get(root)!.push(() => database.close());
  const remote: Record<string, any>[] = [], outbox = new Map<string, string>();
  const gate = new TeamPreToolGate(() => auth, {
    prepareOperation(id, _execution, input) {
      const result = database.prepare("INSERT OR IGNORE INTO operations VALUES (?, 'pending', ?)").run(id, input);
      return result.changes ? "new" : "existing";
    },
    finishOperation(id, state, result) { database.prepare("UPDATE operations SET state=?, fact=? WHERE id=?").run(state, result, id); },
    authRevoked() { return false; },
  }, () => {});
  return { database, remote, outbox, execute: new TeamOwnedToolDispatcher({ grant, gate, assertOwnerScope() {},
    toolAliases: { team_create_directory: "create_directory" }, operation: (call, key) => tools.operation(call, key), execute: call => tools.execute(call),
    journal: { recordOperationAdmission() {}, queueToolResult(id, raw) { outbox.set(id, raw); }, acknowledgeOutbox(id) { outbox.delete(id); } },
    transport: { async teamContextCapabilities() { return ["team-context/v1"]; }, async teamControl(request) {
      const body = JSON.parse(Buffer.from(request.body!).toString()); remote.push({ action: request.action, ...body });
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(request.action === "operation_admit"
        ? { data: { operation_key: body.operation_key, operation_id: "e".repeat(32), state: "admitted" } } : {}) })) };
    } },
  }) };
}

test("directory tool advertises only a verified helper; legacy helper and exec stay unavailable", () => {
  assert.ok(worker, "TEAM_DIRECTORY_WORKER must identify the newly built helper");
  assert.ok(teamOwnedToolsForWorker(worker).some(tool => tool.logicalName === "create_directory"));
  for (const executable of [undefined, process.execPath]) assert.equal(teamOwnedToolsForWorker(executable).some(tool => tool.logicalName === "create_directory"), false);
  assert.equal(TEAM_OWNED_VERIFIED_TOOLS.some(tool => tool.logicalName === "exec_command"), false);
  const tool = TEAM_OWNED_VERIFIED_TOOLS.find(tool => tool.logicalName === "create_directory")!;
  assert.deepEqual((tool.inputSchema as any).required, ["path"]);
  assert.deepEqual(Object.keys((tool.inputSchema as any).properties), ["path"]);
});

test("directory arguments reject traversal, Windows aliases and extra content before dispatch", t => {
  const tools = handlers(disk(t));
  for (const path of ["", ".", "..", "../escape", "C:/escape", "a//b", "a/../b", "a/", "a\\b", ".git/new", "sub/.aiopentool/new", ".team-new-fake", "NUL.txt", "dir.", "dir ", "a:stream", "a?b", "\ud800"]) {
    assert.throws(() => tools.operation(call(path), "operation"), /team_project_path_invalid/, path);
  }
  assert.throws(() => tools.operation({ ...call("new"), args: { path: "new", content: null } }, "operation"), /arguments_invalid/);
  assert.doesNotThrow(() => tools.operation(call("中文 😀"), "operation"));
});

test("real native helper creates one directory with actual identity, never adopts targets or implicit parents", async t => {
  const root = disk(t), tools = handlers(root), path = "中文 directory";
  const result = await run(tools, call(path)); assert.equal(result.success, true, JSON.stringify(result)); assert.equal(result.artifacts, undefined);
  const response = JSON.parse((result.contentItems[0] as any).text), creation = JSON.parse(response.stdout).creation;
  const actual = lstatSync(join(root, path), { bigint: true });
  assert.ok(actual.isDirectory()); assert.deepEqual(creation.identity, { volume: String(actual.dev), file: String(actual.ino) });
  assert.equal((await run(tools, call(path, "different-operation"))).success, false);
  writeFileSync(join(root, "file"), "unchanged"); assert.equal((await run(tools, call("file"))).success, false); assert.equal(readFileSync(join(root, "file"), "utf8"), "unchanged");
  assert.equal((await run(tools, call("missing/child"))).success, false); assert.equal(existsSync(join(root, "missing")), false);
});

test("native helper denies aliases and a replaced root even when grant includes the containing folder", async t => {
  const base = disk(t), root = join(base, "project"), outside = join(base, "outside"); mkdirSync(root); mkdirSync(outside); mkdirSync(join(root, "inside"));
  const tools = handlers(root);
  for (const [name, target, type] of [["outside-junction", outside, "junction"], ["inside-junction", join(root, "inside"), "junction"],
    ["symlink", outside, "dir"], ["dangling", join(outside, "missing"), "dir"]] as const) {
    symlinkSync(target, join(root, name), type);
    assert.equal((await run(tools, call(name))).success, false);
    assert.equal((await run(tools, call(name + "/new"))).success, false);
  }
  assert.equal(existsSync(join(outside, "new")), false); assert.equal(existsSync(join(root, "inside", "new")), false);
  const request = call("replacement-child"); tools.operation(request, "operation-root"); renameSync(root, root + "-old"); mkdirSync(root);
  assert.equal((await tools.execute(request)).success, false); assert.equal(existsSync(join(root, "replacement-child")), false);
});

test("trusted directory broker creates an absent exact write root without widening authority", async t => {
  const base = disk(t), root = join(base, "project"), target = join(root, "new-workspace"); mkdirSync(root);
  const auth = authority(target), tools = brokerHandlers(root, auth), request = call("new-workspace");
  const operation = tools.operation(request, teamBytesDigest(request.callId));
  assert.equal(operation.executionBackend, "team-directory-broker/v1");
  const result = await tools.execute(request);
  assert.equal(result.success, true, JSON.stringify(result));
  assert.ok(lstatSync(target).isDirectory());
  const response = JSON.parse((result.contentItems[0] as any).text);
  assert.equal(response.broker, "team-directory-broker/v1");
  assert.equal(response.commitSent, true);
  assert.equal(JSON.parse(response.stdout).creation.created, true);
  await tools.stopNativeFileBrokers();
});

test("directory follows the grant, durable admission and operation identity without implicit replay", async t => {
  const root = disk(t), auth = authority(join(root, "allowed")); mkdirSync(join(root, "allowed"));
  const tools = handlers(root, auth), journal = dispatcher(t, root, tools, auth);
  await assert.rejects(journal.execute.execute(call("denied")), /write path is outside/);
  assert.equal(journal.remote.length, 0); assert.equal(existsSync(join(root, "denied")), false);
  const request = { ...call("allowed/new"), tool: "team_create_directory" };
  const result = await journal.execute.execute(request); assert.equal(result.success, true, JSON.stringify(result));
  assert.deepEqual(journal.remote.map(value => value.action), ["operation_admit", "operation_result"]);
  assert.equal(journal.remote[0].tool_name, "create_directory"); assert.equal(journal.remote[1].state, "completed"); assert.equal(journal.outbox.size, 0);
  assert.equal((journal.database.prepare("SELECT state FROM operations").get() as any).state, "completed");
  await assert.rejects(journal.execute.execute(request), /existing operation must be reconciled/);
  assert.equal(journal.remote.length, 2);
});

test("created but uncertain helper result remains unknown in SQLite and remote fact, never replayed", async t => {
  const root = disk(t), runtime = localRuntime(response => {
    const fact = JSON.parse(String(response.stdout)); fact.state = "unknown"; fact.error_code = "fixture_completion_lost";
    return { ...response, stdout: JSON.stringify(fact) };
  });
  const tools = handlers(root, authority(root), runtime), journal = dispatcher(t, root, tools), request = call("uncertain");
  await assert.rejects(journal.execute.execute(request), /team_tool_execution_unknown/);
  assert.ok(lstatSync(join(root, "uncertain")).isDirectory());
  const fact = journal.database.prepare("SELECT state,fact FROM operations").get() as any;
  assert.equal(fact.state, "unknown"); assert.match(fact.fact, /fixture_completion_lost/); assert.equal(journal.remote[1].state, "unknown");
  assert.match(JSON.stringify(journal.remote[1]), /created/); assert.match(JSON.stringify(journal.remote[1]), /fixture_completion_lost/);
  await assert.rejects(journal.execute.execute(request), /existing operation must be reconciled/); assert.equal(journal.remote.length, 2);
});

test("malformed helper completion keeps complete transport facts as unknown", async t => {
  const root = disk(t), tools = handlers(root, authority(root), localRuntime(response => ({ ...response, stdout: "null" })));
  const journal = dispatcher(t, root, tools);
  await assert.rejects(journal.execute.execute(call("lost-response")), /team_tool_execution_unknown/);
  assert.ok(lstatSync(join(root, "lost-response")).isDirectory());
  const stored = journal.database.prepare("SELECT state,fact FROM operations").get() as any;
  assert.equal(stored.state, "unknown");
  assert.equal(JSON.parse(JSON.parse(stored.fact).result.contentItems[0].text).stdout, "null");
  assert.equal(journal.remote[1].state, "unknown");
});

test("official owned sandbox executes native directory helper then writes and reads its granted child", { timeout: 30_000 }, async t => {
  const base = disk(t), root = join(base, "project"); mkdirSync(root); const auth = authority(root);
  const runtime = new OwnedTeamAppServer({ executable: process.env.TEAM_CODEX_EXECUTABLE!, accountHome: join(base, "home"), cwd: root, assertOwnerScope() {},
    provider: { grant, tools: [], assertAuthority() {}, nextStepIdempotencyKey: () => "never", forward: async () => { throw new Error("model must not run"); } },
    historyJournal: { registerOwnedThread() {}, ownedThread: () => undefined, appendOwnedHistory() {}, appendOwnedTurnHistory() {} }, toolDispatcher: {} as TeamOwnedToolDispatcher });
  try {
    await runtime.start(); const tools = handlers(root, auth, runtime), journal = dispatcher(t, base, tools, auth);
    const created = await journal.execute.execute(call("actual directory")).catch(error => { t.diagnostic(JSON.stringify(error.result)); throw error; }); assert.equal(created.success, true, JSON.stringify(created));
    assert.equal(journal.remote[1].state, "completed");
    const written = await tools.execute({ ...call("actual directory/file.txt"), tool: "write_file", args: { path: "actual directory/file.txt", content: "real UTF-8 中文" } });
    assert.equal(written.success, true, JSON.stringify(written)); assert.equal(readFileSync(join(root, "actual directory", "file.txt"), "utf8"), "real UTF-8 中文");
    const read = await tools.execute({ ...call("actual directory/file.txt", "read"), tool: "read_file" }); assert.equal(read.success, true);
    assert.deepEqual(read.artifacts, written.artifacts); assert.match(JSON.stringify(read), /real UTF-8 中文/);
    const outside = join(base, "outside"); mkdirSync(outside); symlinkSync(outside, join(root, "escape"), "junction");
    assert.equal((await journal.execute.execute(call("escape/forbidden"))).success, false); assert.equal(existsSync(join(outside, "forbidden")), false);
    auth.canonicalWriteRoots = [join(root, "narrow")];
    const narrow = await journal.execute.execute(call("narrow")).catch(error => { t.diagnostic("narrow: " + JSON.stringify(error.result)); throw error; });
    // The official sandbox cannot create a missing write root when its parent
    // is not granted. Do not silently widen the native writableRoots to parent.
    assert.equal(narrow.success, false, JSON.stringify(narrow)); assert.match(JSON.stringify(narrow), /team_directory_permission_denied/);
    assert.equal(existsSync(join(root, "narrow")), false); assert.equal(journal.remote.at(-1)?.state, "failed");
  } finally { await runtime.stop(); }
});
