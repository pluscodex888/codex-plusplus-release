import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { DatabaseSync } from "node:sqlite";
import childProcess from "node:child_process";
import { EventEmitter } from "node:events";
import { PassThrough } from "node:stream";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { TeamContextStore } from "../src/team/team-context-store";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TEAM_CONTEXT_PROTOCOL, type TeamControlRequest, type TeamControlResponse } from "../src/team/team-control-protocol";
import { TeamOwnedTools } from "../src/team/team-owned-tools";
import { TeamNativeFixedWrite } from "../src/team/team-native-fixed-write";
import { TeamOwnedToolDispatcher, type OwnedTeamToolCall, type OwnedTeamToolResult } from "../src/team/team-owned-tool-dispatcher";
import { TeamPreToolGate, TeamToolExecutionUnknown, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import type { TeamModelGrant } from "../src/team/team-owned-provider";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";

const worker = "D:/team-scratch/team-windows-operation-begin-control-20261002/operation-begin-worker.exe";
const operationId = "e".repeat(32), startId = "f".repeat(32), startedAt = 1790899200000;
const descriptor = { schema: "team-visual-operation-begin/v1" as const, binding_digest: "4".repeat(64), begin_required: true as const };
const call = (id = "write-1"): OwnedTeamToolCall => ({ threadId: "thread-original", turnId: "turn-original", callId: id,
  tool: "team_write_file", args: { path: "design.json", content: '{"note":"原图确认后的实现 😀"}\r\n' } });
const response = (data: unknown, status = 200): TeamControlResponse => ({ status, body: Buffer.from(JSON.stringify({ success: status === 200, data })) });
type Behavior = { begin?: "lost" | "denied" | "replayed"; loseResult?: boolean; admission?: unknown;
  onBegin?: () => void; afterNative?: () => void; atNativeCheck?: (checks: number) => void };

function fixture(t: TestContext, visual = true) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "visual-dispatch-")), project = join(root, "project"); mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project), database = join(root, "sync.sqlite"), live = new Set<DatabaseSync>(), handlers: TeamOwnedTools[] = [];
  const registration = { accountScope: "1".repeat(64), workspaceId: "workspace-original", workspaceEpoch: "epoch-original", projectKey: "project-original", physical };
  const grant: TeamModelGrant = { run_id: "a".repeat(32), task_id: "b".repeat(32), grant_id: "c".repeat(32), grant_token: "fixture-in-memory-secret-only",
    client_instance_id: "client-original", model: "fixture-model", reasoning_effort: "high", bundle_digest: "3".repeat(64), ...(visual ? { visual_execution: descriptor } : {}) };
  const authority: TeamToolAuthority = { ownerScope: registration.accountScope, authGeneration: "scope-1", executionId: grant.run_id,
    workspaceEpoch: registration.workspaceEpoch, grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60_000,
    frozen: false, allowedTools: ["write_file", "read_file"], allowedEffects: ["write", "read"], canonicalWriteRoots: [join(project, "design.json")],
    allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const requests: TeamControlRequest[] = [], behavior: Behavior = {}, abort = new AbortController();
  let executions = 0, nativeChecks = 0;
  const open = () => {
    const db = new DatabaseSync(database); live.add(db);
    const store = new TeamContextStore(db as unknown as TeamSqliteDatabase, registration, { externalWriterCASVerified: false, read: () => null,
      compareAndReplace: () => assert.fail("tool execution cannot publish HANDOFF"), inspectCommit: () => "not_started" });
    return { db, store };
  };
  const wire = { teamContextCapabilities: async () => [TEAM_CONTEXT_PROTOCOL], teamControl: async (request: TeamControlRequest) => {
    requests.push({ ...request, body: request.body && Buffer.from(request.body) });
    const body = request.body?.byteLength ? JSON.parse(Buffer.from(request.body).toString("utf8")) : undefined;
    if (request.action === "operation_admit") return response({ operation_id: operationId, operation_key: body.operation_key, state: "admitted",
      ...(Object.hasOwn(behavior, "admission") ? { visual_execution: behavior.admission } : visual && body.tool_name !== "read_file" ? { visual_execution: descriptor } : {}) });
    if (request.action === "operation_begin") {
      assert.equal(request.runId, grant.run_id);
      assert.deepEqual(Object.keys(body).sort(), ["binding_digest", "client_instance_id", "grant_id", "grant_token", "operation_id", "request_digest"]);
      assert.equal(body.operation_id, operationId); assert.equal(body.grant_id, grant.grant_id); assert.equal(body.grant_token, grant.grant_token);
      assert.equal(body.binding_digest, descriptor.binding_digest); assert.equal(body.client_instance_id, grant.client_instance_id);
      const admission = requests.find(r => r.action === "operation_admit")!;
      assert.equal(body.request_digest, teamBytesDigest(canonicalJSON(JSON.parse(Buffer.from(admission.body!).toString()).arguments)));
      behavior.onBegin?.();
      if (behavior.begin === "lost") throw Error("fixture Begin ACK lost");
      if (behavior.begin === "denied") return response({ code: "visual_authorization_revoked" }, 409);
      return response({ operation_id: operationId, may_execute: behavior.begin !== "replayed", start_id: startId, started_at_ms: startedAt });
    }
    if (request.action === "operation_start_read") {
      assert.equal(request.runId, grant.run_id); assert.equal(request.candidateId, operationId); assert.equal(request.body?.byteLength ?? 0, 0);
      return response({ operation_id: operationId, state: "started", start_id: startId, started_at_ms: startedAt, may_execute: false });
    }
    assert.equal(request.action, "operation_result");
    if (behavior.loseResult) throw Error("fixture result ACK lost");
    return response({});
  } };
  const make = (opened: ReturnType<typeof open>) => {
    const gate = new TeamPreToolGate(() => authority, opened.store, () => {});
    const tools = new TeamOwnedTools(project, () => authority, () => assert.fail("protected writes never spawn a shell"), abort.signal, process.execPath, worker,
      operation => { behavior.atNativeCheck?.(++nativeChecks); gate.assertAuthorized(operation); },
      { physical, proofDirectory: join(root, "proofs"), assertReplyBudget: () => assert.fail("text writes do not publish images") });
    handlers.push(tools);
    const dispatcher = new TeamOwnedToolDispatcher({ grant, transport: wire, journal: opened.store, visualStarts: opened.store.visualOperationStartJournal(),
      gate, signal: abort.signal, assertOwnerScope() {}, toolAliases: { team_write_file: "write_file", team_read_file: "read_file" },
      operation: (request, key) => tools.operation(request, key), execute: async request => {
        executions++;
        if (request.tool === "read_file") return { success: true, contentItems: [{ type: "inputText", text: "read-only fixture" }] };
        const result = await tools.execute(request); behavior.afterNative?.(); return result;
      } });
    return { ...opened, tools, dispatcher };
  };
  const current = make(open());
  t.after(async () => { await Promise.all(handlers.map(h => h.stopNativeFileBrokers())); for (const db of live) db.close();
    assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const key = (request: OwnedTeamToolCall) => teamBytesDigest(canonicalJSON([grant.run_id, grant.task_id, request.threadId, request.turnId, request.callId]));
  const stored = (request: OwnedTeamToolCall) => current.db.prepare("SELECT state,result_json FROM team_operations WHERE operation_id=?").get(key(request))!;
  return { ...current, root, project, database, authority, behavior, abort, requests, grant, key, stored,
    executions: () => executions, reopen: () => make(open()) };
}

test("protected dispatcher uses real SQLite and native fixed writer only after the one-use Begin", async t => {
  const f = fixture(t), request = call(), expected = (request.args as { content: string }).content;
  f.behavior.onBegin = () => { assert.equal(existsSync(join(f.project, "design.json")), false);
    assert.equal(f.store.visualOperationStartJournal().read(f.key(request))?.state, "start_requested"); };
  const result = await f.dispatcher.execute(request);
  assert.equal(result.success, true); assert.equal(readFileSync(join(f.project, "design.json"), "utf8"), expected);
  assert.deepEqual(f.requests.map(r => r.action), ["operation_admit", "operation_begin", "operation_result"]);
  assert.equal(f.store.visualOperationStartJournal().read(f.key(request))?.state, "dispatch_claimed");
  assert.equal(f.stored(request).state, "completed"); assert.equal(f.store.pendingOutbox().length, 0);
  const restart = f.reopen();
  await assert.rejects(restart.dispatcher.execute(request), /reconciled/);
  assert.equal(f.executions(), 1); assert.equal(f.requests.length, 3);
  const tables = ["team_visual_operation_starts", "team_operations", "team_outbox"];
  for (const table of tables) assert.equal(JSON.stringify(f.db.prepare("SELECT * FROM " + table).all()).includes(f.grant.grant_token), false);
});

test("Begin lost ACK and replay/denial never execute; restarted read is observation only", async t => {
  for (const mode of ["lost", "denied", "replayed"] as const) await t.test(mode, async t => {
    const f = fixture(t), request = call(); f.behavior.begin = mode;
    await assert.rejects(f.dispatcher.execute(request));
    assert.equal(f.executions(), 0); assert.equal(existsSync(join(f.project, "design.json")), false);
    assert.equal(f.store.visualOperationStartJournal().read(f.key(request))?.state, "start_requested");
    const reported = JSON.parse(Buffer.from(f.requests.at(-1)!.body!).toString());
    assert.equal(reported.state, "canceled"); assert.deepEqual(reported.result, { dispatch: "not_started" });
    const restart = f.reopen(), prior = f.requests.length;
    const fact = await restart.dispatcher.reconcileVisualOperation(request);
    assert.equal(fact.may_execute, false); assert.equal(fact.start_id, startId);
    await assert.rejects(restart.dispatcher.execute(request), /reconciled/);
    assert.deepEqual(f.requests.slice(prior).map(r => r.action), ["operation_start_read"]);
    assert.equal(f.executions(), 0); assert.equal(f.stored(request).state, "unknown");
    assert.throws(() => restart.store.visualOperationStartJournal().claimDispatch(restart.store.visualOperationStartJournal().read(f.key(request))!.context), /reconcile_required/);
  });
});

test("revocation or cancellation after Begin ACK cannot dispatch and cannot convert the read into permission", async t => {
  for (const cancel of [false, true]) await t.test(cancel ? "abort" : "revoke", async t => {
    const f = fixture(t), request = call();
    f.behavior.onBegin = () => { if (cancel) f.abort.abort(Error("fixture canceled")); else f.authority.frozen = true; };
    await assert.rejects(f.dispatcher.execute(request));
    assert.equal(f.executions(), 0); assert.equal(existsSync(join(f.project, "design.json")), false);
    assert.equal(f.store.visualOperationStartJournal().read(f.key(request))?.state, "start_requested");
    const reported = JSON.parse(Buffer.from(f.requests.at(-1)!.body!).toString());
    assert.equal(reported.state, "canceled"); assert.equal(reported.result.dispatch, "not_started");
  });
});

test("admission must echo the exact protected descriptor while ordinary writes and protected reads retain the old route", async t => {
  for (const admission of [null, { ...descriptor, binding_digest: "5".repeat(64) }]) await t.test(JSON.stringify(admission), async t => {
    const f = fixture(t); f.behavior.admission = admission;
    await assert.rejects(f.dispatcher.execute(call())); assert.equal(f.executions(), 0);
    assert.equal(f.requests.some(r => r.action === "operation_begin"), false);
  });
  await t.test("ordinary-write", async t => {
    const f = fixture(t, false), result = await f.dispatcher.execute(call());
    assert.equal(result.success, true); assert.deepEqual(f.requests.map(r => r.action), ["operation_admit", "operation_result"]);
    assert.equal(f.db.prepare("SELECT count(*) AS n FROM team_visual_operation_starts").get()!.n, 0);
  });
  await t.test("protected-read", async t => {
    const f = fixture(t), result = await f.dispatcher.execute({ ...call(), tool: "team_read_file", args: { path: "design.json" } });
    assert.equal(result.success, true); assert.deepEqual(f.requests.map(r => r.action), ["operation_admit", "operation_result"]);
    assert.equal(f.db.prepare("SELECT count(*) AS n FROM team_visual_operation_starts").get()!.n, 0);
  });
});

test("the caller cannot change the bytes authorized by Begin while the response is pending", async t => {
  const f = fixture(t), request = call(), expected = (request.args as { content: string }).content;
  f.behavior.onBegin = () => { (request.args as { content: string }).content = "unapproved changed bytes"; };
  const result = await f.dispatcher.execute(request);
  assert.equal(result.success, true); assert.equal(readFileSync(join(f.project, "design.json"), "utf8"), expected);
});

test("native commit facts survive revocation in the native callback and the gate postcheck", async t => {
  for (const atNative of [true, false]) await t.test(atNative ? "native-completed-frame" : "gate-postcheck", async t => {
    const f = fixture(t), request = call(), expected = (request.args as { content: string }).content;
    if (atNative) f.behavior.atNativeCheck = checks => { if (checks === 3) f.authority.frozen = true; };
    else f.behavior.afterNative = () => { f.authority.frozen = true; };
    await assert.rejects(f.dispatcher.execute(request), error => { assert.ok(error instanceof TeamToolExecutionUnknown);
      assert.equal((error.result as OwnedTeamToolResult).artifacts![0].digest, teamBytesDigest(expected)); return true; });
    assert.equal(readFileSync(join(f.project, "design.json"), "utf8"), expected);
    assert.equal(f.stored(request).state, "unknown");
    const local = JSON.parse(String(f.stored(request).result_json)), reported = JSON.parse(Buffer.from(f.requests.at(-1)!.body!).toString());
    assert.equal(reported.state, "unknown"); assert.equal(local.result.success, true);
    assert.deepEqual(reported.result.result.artifacts, local.result.artifacts);
    assert.equal(local.result.artifacts[0].digest, teamBytesDigest(expected));
  });
});

test("lost result ACK replays only the durable original fact and never Begin or the writer", async t => {
  const f = fixture(t), request = call(); f.behavior.loseResult = true;
  await assert.rejects(f.dispatcher.execute(request), /result ACK lost/);
  assert.equal(f.stored(request).state, "completed"); assert.equal(f.executions(), 1);
  const pending = f.store.pendingOutbox(); assert.equal(pending.length, 1);
  const originalResult = Buffer.from(f.requests.at(-1)!.body!);
  f.behavior.loseResult = false; const restart = f.reopen(), before = f.requests.length;
  await restart.dispatcher.deliverResult(pending[0].eventId, pending[0].payload);
  assert.deepEqual(f.requests.slice(before).map(r => r.action), ["operation_result"]);
  assert.deepEqual(Buffer.from(f.requests.at(-1)!.body!), originalResult); assert.equal(f.executions(), 1);
  assert.equal(restart.store.pendingOutbox().length, 0);
});

test("a validated native completed frame remains unknown-with-facts after subsequent protocol or process failures", async t => {
  // Deliberate child-protocol fixtures exercise faults the successful real
  // Worker cannot produce. This case does not claim an actual file commit.
  for (const fault of ["stderr", "extra-frame", "trailing-bytes", "nonzero-exit"]) await t.test(fault, async t => {
    const f = fixture(t), key = "8".repeat(64), path = "design.json", content = "synthetic native fact";
    const fact: OwnedTeamToolResult = { success: true, exit_code: 0, artifacts: [{ path, digest: teamBytesDigest(content), state: "completed" }],
      contentItems: [{ type: "inputText", text: JSON.stringify({ path, sha256: teamBytesDigest(content), bytes: Buffer.byteLength(content) }) }] };
    let closed = false;
    const child = Object.assign(new EventEmitter(), { pid: 123456, stdin: new PassThrough(), stdout: new PassThrough(), stderr: new PassThrough(),
      kill: () => { queueMicrotask(() => close(null, "SIGKILL")); return true; } });
    const close = (code: number | null, signal: string | null) => { if (closed) return; closed = true; child.emit("exit", code, signal); child.emit("close", code, signal); };
    child.stdin.on("data", (chunk: Buffer) => {
      const command = JSON.parse(chunk.toString());
      queueMicrotask(() => {
        const shared = { version: 1, primitive: "windows-team-fixed-write/v1", operation_key: key, result: fact };
        if (command.action === "write_file") child.stdout.write(JSON.stringify({ ...shared, phase: "ready" }) + "\n");
        else {
          child.stdout.write(JSON.stringify({ ...shared, state: "completed" }) + "\n");
          if (fault === "stderr") child.stderr.write("synthetic failure");
          if (fault === "extra-frame") child.stdout.write("{}\n");
          if (fault === "trailing-bytes") child.stdout.write("incomplete");
          close(fault === "nonzero-exit" ? 1 : 0, null);
        }
      });
    });
    t.mock.method(childProcess, "spawn", (() => child) as unknown as typeof childProcess.spawn);
    const writer = new TeamNativeFixedWrite(worker, resolvePhysicalWorkspace(f.project), join(f.root, "synthetic-proofs"));
    await assert.rejects(writer.execute({ path, content }, key, [join(f.project, path)], f.abort.signal, () => {}, Date.now() + 20000), error => {
      assert.ok(error instanceof TeamToolExecutionUnknown); assert.deepEqual(error.result, fact); return true;
    });
    await writer.stop(); assert.equal(existsSync(join(f.project, path)), false);
  });
});
