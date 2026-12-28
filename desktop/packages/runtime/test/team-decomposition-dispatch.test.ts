import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { DatabaseSync } from "node:sqlite";
import { mkdirSync, mkdtempSync, readFileSync, readdirSync } from "node:fs";
import { join, resolve } from "node:path";
import { canonicalJSON, teamBytesDigest, teamJSONDigest } from "../src/team/team-context-protocol";
import { ReadOnlyTeamHandoffFile, TeamContextStore } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamDecompositionPolicy } from "../src/team/team-decomposition-baseline";
import { TeamOwnedTools } from "../src/team/team-owned-tools";
import { TeamOwnedToolDispatcher, type OwnedTeamToolResult } from "../src/team/team-owned-tool-dispatcher";
import { TeamPreToolGate, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { teamToolReplyWithReceipt } from "../src/team/team-tool-result-receipt";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

const vector = JSON.parse(readFileSync(new URL("./fixtures/team-decomposition-prepare-v1.json", import.meta.url), "utf8"))[0];

/** The handler, dispatcher, gate and SQLite journal are production code. Only
 * the NA control ACKs below are simulated: this is not a service or CLI test. */
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? "");
  assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "decomposition-dispatch-")), project = join(root, "project");
  mkdirSync(project);
  t.diagnostic("Retained SQLite fixture: " + root);
  const dbPath = join(root, "journal.sqlite"), physical = resolvePhysicalWorkspace(project);
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical };
  let db = new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;
  let store = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(join(project, "HANDOFF.json")));
  const grant = { run_id: "1".repeat(32), task_id: "2".repeat(32), grant_id: "3".repeat(32), grant_token: "synthetic-never-persisted",
    client_instance_id: "client", model: "fixture", reasoning_effort: "low", bundle_digest: "b".repeat(64) };
  const bundle = Object.freeze({ schema_version: 1, run_id: grant.run_id, task_id: grant.task_id,
    project_id: vector.request.candidate.project_id, role_snapshot: Object.freeze({ role_key: "technical_expert" }),
    purpose: "initial_decomposition", activity_kind: "draft", write_paths: Object.freeze([]),
    allowed_tools: Object.freeze(["prepare_decomposition_baseline"]), remaining_model_steps: 2 });
  const policy = new TeamDecompositionPolicy(bundle, grant, bundle.project_id);
  const authority: TeamToolAuthority = { ownerScope: registration.accountScope, authGeneration: "scope-1", executionId: grant.run_id,
    workspaceEpoch: registration.workspaceEpoch, grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1",
    expiresAtMs: Date.now() + 60000, frozen: false, allowedTools: ["prepare_decomposition_baseline"], allowedEffects: ["read"],
    canonicalWriteRoots: [], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const call = { threadId: "thread", turnId: "turn", callId: "call", tool: "team_prepare_decomposition_baseline", args: structuredClone(vector.request) };
  const key = teamBytesDigest(canonicalJSON([grant.run_id, grant.task_id, call.threadId, call.turnId, call.callId])), remoteId = "4".repeat(32);
  const state = { currentOwner: registration.accountScope, loseAck: false, changeOwnerOnAck: false,
    handlerCalls: 0, policyCalls: 0, events: [] as string[], resultBodies: [] as string[], native: undefined as OwnedTeamToolResult | undefined };
  const originalPrepare = policy.prepare.bind(policy);
  policy.prepare = args => { state.policyCalls++; return originalPrepare(args); };
  const assertOwner = () => { if (state.currentOwner !== registration.accountScope) throw Error("simulated_account_changed"); };
  const handlers = new TeamOwnedTools(project, () => authority, () => { throw Error("native runtime must not run"); },
    new AbortController().signal, process.execPath, undefined, undefined,
    { physical, proofDirectory: root, assertReplyBudget() {}, decompositionPolicy: policy });
  const operationRow = () => db.prepare("SELECT state,result_json FROM team_operations WHERE operation_id=?").get(key);
  const transport: TeamControlTransport = {
    teamContextCapabilities: async () => ["team-context/v1"],
    teamControl: async request => {
      const raw = Buffer.from(request.body!).toString("utf8"), body = JSON.parse(raw);
      if (request.action === "operation_admit") {
        state.events.push("simulated_na_admit");
        assert.equal(state.handlerCalls, 0);
        assert.equal(operationRow()!.state, "prepared"); assert.equal(operationRow()!.result_json, null);
        assert.equal(body.operation_key, key); assert.equal(body.tool_name, "prepare_decomposition_baseline");
        assert.deepEqual(body.arguments, call.args);
        return { status: 200, body: Buffer.from(JSON.stringify({ success: true,
          data: { operation_id: remoteId, operation_key: key, state: "admitted" } })) };
      }
      assert.equal(request.action, "operation_result");
      state.events.push("simulated_na_result"); state.resultBodies.push(raw);
      assert.equal(operationRow()!.state, "completed");
      assert.equal(operationRow()!.result_json, canonicalJSON(state.native));
      assert.deepEqual(body.result, state.native);
      assert.equal(body.result.contentItems.length, 1, "model evidence note is not part of the sent result");
      const receipt = { schema: "team-tool-result-receipt/v1", operation_id: remoteId, operation_key: key,
        run_id: grant.run_id, task_id: grant.task_id, grant_id: grant.grant_id, client_instance_id: grant.client_instance_id,
        tool_name: "prepare_decomposition_baseline", state: body.state, result_digest: teamJSONDigest(JSON.stringify(body.result)) };
      if (state.changeOwnerOnAck) state.currentOwner = "different-account";
      if (state.loseAck) { state.loseAck = false; throw Error("simulated_na_result_ack_lost"); }
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, operation_receipt: receipt })) };
    },
  };
  const dispatcher = () => new TeamOwnedToolDispatcher({ grant, transport, journal: store,
    toolAliases: { team_prepare_decomposition_baseline: "prepare_decomposition_baseline" }, assertOwnerScope: assertOwner,
    gate: new TeamPreToolGate(() => authority, store, assertOwner),
    operation: (value, operationKey) => {
      // args() intentionally validates and computes a pure digest before admission.
      // This must not be described as an executed handler or a persisted result.
      state.events.push("pure_validation"); return handlers.operation(value, operationKey);
    },
    execute: async value => {
      state.events.push("handler"); state.handlerCalls++;
      assert.equal(store.operationResultInput(key).remoteId, remoteId);
      assert.equal(operationRow()!.state, "prepared");
      state.native = await handlers.execute(value);
      assert.deepEqual(JSON.parse((state.native.contentItems[0] as { text: string }).text), vector.result);
      assert.deepEqual(readdirSync(project), [], "the deterministic handler creates no project or HANDOFF files");
      return state.native;
    },
  });
  t.after(() => store.close()); // Close owned SQLite only; never delete the fixture.
  return { key, call, grant, authority, state, dispatcher, operationRow,
    get store() { return store; }, get db() { return db; },
    reopen() { store.close(); db = new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;
      store = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(join(project, "HANDOFF.json"))); },
  };
}

test("decomposition actual dispatcher persists original handler result and simulated NA receipt before the model note", async t => {
  const f = fixture(t), reply = await f.dispatcher().execute(f.call);
  assert.deepEqual(f.state.events, ["pure_validation", "simulated_na_admit", "handler", "simulated_na_result"]);
  assert.equal(f.state.handlerCalls, 1); assert.ok(f.state.policyCalls > 1, "pure validation is distinct from handler execution");
  assert.equal(f.state.native!.contentItems.length, 1); assert.equal(reply.contentItems.length, 2);
  const note = JSON.parse((reply.contentItems[1] as { text: string }).text);
  assert.equal(note.schema, "team-tool-evidence/v1"); assert.equal(note.receipt.operation_key, f.key);
  assert.equal(note.evidence.version, teamJSONDigest(JSON.stringify(f.state.native)));
  assert.deepEqual(note.artifacts, []); assert.equal(reply.artifacts, undefined); assert.equal(reply.exit_code, undefined);
  assert.equal(f.store.pendingOutbox().length, 0);
  f.reopen();
  assert.equal(f.operationRow()!.result_json, canonicalJSON(f.state.native));
  const row = f.db.prepare("SELECT operation_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(f.key)!;
  assert.deepEqual(JSON.parse(row.operation_receipt_json as string), note.receipt);
  assert.equal(String(f.operationRow()!.result_json).includes(f.grant.grant_token), false);
  await assert.rejects(f.dispatcher().execute(f.call), /existing operation/);
  assert.equal(f.state.handlerCalls, 1); assert.equal(f.state.resultBodies.length, 1);
});

test("decomposition lost simulated ACK reopens SQLite and resends exact result without recalculating or redispatching", async t => {
  const f = fixture(t); f.state.loseAck = true;
  await assert.rejects(f.dispatcher().execute(f.call), /simulated_na_result_ack_lost/);
  const originalResult = f.operationRow()!.result_json, pending = f.store.pendingOutbox()[0];
  assert.equal(f.operationRow()!.state, "completed"); assert.equal(f.store.pendingOutbox().length, 1);
  assert.equal(f.state.handlerCalls, 1);
  f.reopen();
  const calculations = f.state.policyCalls;
  const receipt = await f.dispatcher().deliverResult(pending.eventId, pending.payload);
  assert.ok(receipt); assert.equal(f.state.policyCalls, calculations, "fact delivery never calls the deterministic handler or validator");
  assert.equal(f.state.handlerCalls, 1); assert.deepEqual(f.state.resultBodies, [f.state.resultBodies[0], f.state.resultBodies[0]]);
  assert.equal(f.operationRow()!.result_json, originalResult); assert.equal(f.store.pendingOutbox().length, 0);
  const durableReply = JSON.parse(originalResult as string) as OwnedTeamToolResult;
  assert.equal(teamToolReplyWithReceipt(durableReply, receipt).contentItems.length, 2);
  await assert.rejects(f.dispatcher().execute(f.call), /existing operation/);
  assert.equal(f.state.handlerCalls, 1);
  assert.equal(f.state.events.filter(event => event === "simulated_na_admit").length, 1);
});

test("decomposition expired or changed owner cannot execute or acknowledge new authority", async t => {
  for (const mode of ["expired", "foreign_owner", "late_owner"] as const) await t.test(mode, async child => {
    const f = fixture(child);
    if (mode === "expired") f.authority.expiresAtMs = 0;
    if (mode === "foreign_owner") f.state.currentOwner = "different-account";
    if (mode === "late_owner") f.state.changeOwnerOnAck = true;
    await assert.rejects(f.dispatcher().execute(f.call), mode === "expired" ? /execution authorization/ : /simulated_account_changed/);
    if (mode !== "late_owner") {
      assert.equal(f.state.handlerCalls, 0); assert.equal(f.state.resultBodies.length, 0);
      assert.equal(f.operationRow(), undefined); assert.equal(f.store.pendingOutbox().length, 0);
      assert.equal(f.state.events.includes("simulated_na_admit"), false);
    } else {
      assert.equal(f.state.handlerCalls, 1); assert.equal(f.operationRow()!.state, "completed");
      assert.equal(f.store.pendingOutbox().length, 1);
      assert.equal(f.db.prepare("SELECT operation_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(f.key)!.operation_receipt_json, null);
    }
  });
});
