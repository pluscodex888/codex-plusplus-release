import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { canonicalJSON, teamBytesDigest, teamJSONDigest } from "../src/team/team-context-protocol";
import { TeamContextStore, ReadOnlyTeamHandoffFile } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamPreToolGate, type TeamToolAuthority, type TeamToolOperation } from "../src/team/team-pre-tool-gate";
import { TeamOwnedToolDispatcher, type OwnedTeamToolCall } from "../src/team/team-owned-tool-dispatcher";
import { TeamImageSelfPolicy } from "../src/team/team-image-self-policy";
import { imageSelfDispatcherContext, type TeamImageSelfDispatcherOptions } from "../src/team/team-image-self-dispatcher";
import { TeamNativeImageSelfVerification } from "../src/team/team-native-image-self";

const golden = (name: string) => readFileSync(resolve("packages/runtime/test/fixtures/team-image-self-v1", name + ".json"), "utf8");
const worker = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "self-dispatch-")), project = join(root, "project"), dbPath = join(root, "sync.sqlite");
  mkdirSync(join(project, "docs"), { recursive: true }); mkdirSync(join(project, "assets"));
  const policyBody = golden("policy"), p = JSON.parse(policyBody), b = JSON.parse(golden("binding")), policyDigest = teamBytesDigest(policyBody);
  writeFileSync(join(project, p.spec.path), p.spec.body);
  const image = Buffer.from(JSON.parse(readFileSync(resolve("packages/installer/assets/windows-multinode-proxy/testdata/image-verification/asset.json"), "utf8")).base64, "base64");
  writeFileSync(join(project, b.artifacts[0].path), image);
  const content = { ready: true, project_id: b.project_id, run_id: p.run_id, task_id: p.task_id, workspace_epoch: p.workspace_epoch,
    input_snapshot_id: p.input_snapshot_id, input_digest: "a".repeat(64), acceptance_ids: p.coverage_ids, allowed_tools: ["verify_image_assets"],
    role_snapshot: { role_key: "lead_artist", effective_model: "gpt-6.1-sol", reasoning_effort: "high" }, inputs: [
      { key: p.spec_origin.input_key, source: p.spec_origin.input_ref, version: "a".repeat(64), state: "loaded", body: p.spec.body, digest: p.spec.sha256 },
      { key: "image_self_policy_" + teamBytesDigest(p.task_id + "\0" + p.spec.path + "\0" + p.spec.sha256), source: p.spec_origin.input_ref,
        version: policyDigest, digest: policyDigest, state: "loaded", body: policyBody },
    ] };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) };
  const grant = { run_id: b.run_id, task_id: b.task_id, grant_id: b.grant_id, grant_token: "synthetic-only", client_instance_id: b.client_instance_id,
    model: "gpt-6.1-sol", reasoning_effort: "high", bundle_digest: bundle.bundle_digest };
  const policy = new TeamImageSelfPolicy(bundle, grant, p.workspace_epoch, 1), physical = resolvePhysicalWorkspace(project);
  const registration = { accountScope: teamBytesDigest("dispatcher-fixture-account"), workspaceId: b.workspace_id, workspaceEpoch: b.workspace_epoch,
    projectKey: "self-dispatch-project", physical };
  let db = new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;
  let store = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(join(project, "HANDOFF.json")));
  const authority: TeamToolAuthority = { ownerScope: registration.accountScope, authGeneration: "self-dispatch-generation", executionId: b.run_id,
    workspaceEpoch: b.workspace_epoch, grantId: b.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 30000,
    frozen: false, allowedTools: ["verify_image_assets"], allowedEffects: ["read"], canonicalWriteRoots: [], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const call: OwnedTeamToolCall = { threadId: "thread-self", turnId: "turn-self", callId: "call-self", tool: "team_verify_image_assets", args: JSON.parse(golden("request")) };
  const key = teamBytesDigest(canonicalJSON([grant.run_id, grant.task_id, call.threadId, call.turnId, call.callId]));
  const remote = { bindingRaw: "", requestDigest: "", state: "admitted", admits: 0, results: [] as string[], loseAdmission: false,
    loseResult: false, omitReceipt: false, onAdmission: undefined as (() => void) | undefined };
  const metrics = { mapped: 0, executed: 0, ownerActive: true, throwDuringExecution: false, barrier: undefined as Promise<void> | undefined,
    onExecution: undefined as (() => void) | undefined, afterNative: undefined as (() => void) | undefined };
  const ports: TeamNativeImageSelfVerification[] = [];
  let options: TeamImageSelfDispatcherOptions, dispatcher: TeamOwnedToolDispatcher;
  const operation = (input: OwnedTeamToolCall, id: string): TeamToolOperation => ({ operationId: id, ownerScope: registration.accountScope,
    authGeneration: authority.authGeneration, executionId: authority.executionId, workspaceEpoch: authority.workspaceEpoch,
    grantId: authority.grantId, grantRevision: authority.grantRevision, assignmentRevision: authority.assignmentRevision,
    tool: input.tool, effect: "read", canonicalPaths: [resolve(project, p.spec.path), ...JSON.parse(p.spec.body).asset_list.map((a: any) => resolve(project, a.path))], args: input.args });
  function connect() {
    options = { policy, journal: store, authGeneration: authority.authGeneration, projectId: b.project_id, workspaceId: b.workspace_id,
      workspaceEpoch: b.workspace_epoch, planVersion: 1, workerEpoch: 1 };
    const gate = new TeamPreToolGate(() => authority, store, () => {}), native = new TeamNativeImageSelfVerification(worker, physical, store); ports.push(native);
    dispatcher = new TeamOwnedToolDispatcher({ grant, gate, journal: store, imageSelf: options, toolAliases: { team_verify_image_assets: "verify_image_assets" },
      assertOwnerScope() { if (!metrics.ownerActive) throw Error("owner revoked"); },
      operation(input, id) { metrics.mapped++; return operation(input, id); },
      async execute(input) {
        metrics.executed++; metrics.onExecution?.(); if (metrics.barrier) await metrics.barrier;
        if (metrics.throwDuringExecution) throw Error("native result lost");
        const context = imageSelfDispatcherContext(options, grant, key, input.args);
        assert.equal(store.imageSelfOperation(context)!.started, true, "durable claim precedes actual native measurement");
        assert.ok(store.imageSelfAdmission(context));
        const result = await native.execute(policy.select(input.args), input.args, context, new AbortController().signal, () => gate.assertAuthorized(operation(input, key)), authority.expiresAtMs);
        metrics.afterNative?.(); return result;
      }, transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
        const body = JSON.parse(Buffer.from(request.body!).toString("utf8")); assert.equal(request.runId, grant.run_id);
        if (request.action === "operation_admit") {
          remote.admits++; assert.equal(body.tool_name, "verify_image_assets"); assert.deepEqual(body.arguments, call.args);
          const digest = teamJSONDigest(JSON.stringify(body));
          if (remote.bindingRaw) assert.equal(remote.requestDigest, digest);
          else { remote.requestDigest = digest; remote.bindingRaw = JSON.stringify({ ...b, operation_key: body.operation_key, bundle_digest: bundle.bundle_digest }); }
          remote.onAdmission?.();
          if (remote.loseAdmission) { remote.loseAdmission = false; throw Error("admission ACK lost after server commit"); }
          return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { operation_id: b.operation_id, operation_key: body.operation_key,
            state: remote.state, self_admission: { schema: "team-image-self-admission/v1", binding_json: remote.bindingRaw, binding_sha256: teamBytesDigest(remote.bindingRaw) } } })) };
        }
        assert.equal(request.action, "operation_result"); assert.equal(body.operation_id, b.operation_id);
        const raw = canonicalJSON(body); if (remote.results.length) assert.equal(raw, remote.results[0], "every result retry has exactly the frozen payload");
        remote.results.push(raw); remote.state = body.state;
        if (remote.loseResult) { remote.loseResult = false; throw Error("result ACK lost after server commit"); }
        const receipt = { schema: "team-image-self-receipt/v1", operation_id: b.operation_id, operation_key: key,
          binding_digest: teamBytesDigest(remote.bindingRaw), result_digest: teamJSONDigest(JSON.stringify(body.result)), state: body.state };
        return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(remote.omitReceipt ? {} : { self_receipt: receipt }) })) };
      } } });
  }
  connect();
  t.after(async () => { await Promise.all(ports.map(port => port.stop())); store.close(); assert.ok(resolve(root).startsWith(temp + "\\")); /* retain bounded fixture for evidence */ });
  return { call, key, remote, metrics, authority, project, operation, policy, grant,
    get store() { return store; }, get db() { return db; }, get dispatcher() { return dispatcher; }, get options() { return options; },
    context() { return imageSelfDispatcherContext(options, grant, key, call.args); },
    reopen() { store.close(); db = new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase; store = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(join(project, "HANDOFF.json"))); connect(); },
  };
}

test("actual self dispatcher persists admission before measurement and checks receipt before ACK", async t => {
  const f = fixture(t), reply = await f.dispatcher.execute(f.call);
  assert.equal(reply.success, true); assert.equal(reply.operationFacts, undefined);
  assert.equal(JSON.parse((reply.contentItems[0] as any).text).facts.status, "pass");
  assert.equal(f.metrics.executed, 1); assert.equal(f.remote.admits, 1); assert.equal(f.remote.results.length, 1);
  assert.deepEqual(f.store.pendingOutbox(), []);
  assert.equal(f.store.imageSelfOperation(f.context())!.state, "completed");
  const note=JSON.parse((reply.contentItems.at(-1) as any).text);assert.equal(note.receipt.schema,"team-image-self-receipt/v1");
  assert.equal(note.receipt.result_digest,teamJSONDigest(JSON.stringify(JSON.parse(f.remote.results[0]).result)));
});

test("lost admission ACK leaves never_started and resumes exactly one first measurement after reopen", async t => {
  const f = fixture(t); f.remote.loseAdmission = true;
  await assert.rejects(f.dispatcher.execute(f.call), /admission ACK lost/);
  const first = f.store.imageSelfOperation(f.context())!;
  assert.equal(first.state, "prepared"); assert.equal(first.started, false); assert.equal(f.metrics.executed, 0);
  const originalBinding = f.remote.bindingRaw; f.reopen(); await f.dispatcher.execute(f.call);
  assert.equal(f.metrics.executed, 1); assert.equal(f.store.imageSelfAdmission(f.context())!.bindingJSON, originalBinding);
});

test("expired history reconcile reads original binding without mapping paths or executing a new key", async t => {
  const f = fixture(t); f.remote.loseAdmission = true; await assert.rejects(f.dispatcher.execute(f.call));
  f.authority.expiresAtMs = Date.now() - 1; f.reopen(); const mappings = f.metrics.mapped;
  const observation = await f.dispatcher.reconcileImageSelf(f.call);
  assert.equal(observation.remoteState, "admitted"); assert.equal(observation.started, false);
  assert.equal(f.metrics.mapped, mappings); assert.equal(f.metrics.executed, 0);
  await assert.rejects(f.dispatcher.execute(f.call), /authorization is unavailable/);
  assert.equal(f.metrics.mapped, mappings);
  const admits = f.remote.admits;
  await assert.rejects(f.dispatcher.execute({ ...f.call, callId: "new-expired-key" }), /authorization is unavailable/);
  assert.equal(f.remote.admits, admits); assert.equal(f.metrics.executed, 0);
});

test("lost result ACK replays only frozen output after expiry and file changes", async t => {
  const f = fixture(t); f.remote.loseResult = true; await assert.rejects(f.dispatcher.execute(f.call), /result ACK lost/);
  const pending = f.store.pendingOutbox()[0], result = f.store.imageSelfOperation(f.context())!.resultRaw;
  f.authority.expiresAtMs = Date.now() - 1; writeFileSync(join(f.project, "assets/slice.png"), "changed after measurement"); f.reopen();
  const mapped = f.metrics.mapped, reply = await f.dispatcher.execute(f.call);
  assert.equal(JSON.parse((reply.contentItems.at(-1) as any).text).receipt.schema,"team-image-self-receipt/v1");
  assert.equal(reply.success, true); assert.equal(f.metrics.executed, 1); assert.equal(f.metrics.mapped, mapped);
  assert.deepEqual(f.store.pendingOutbox(), []); assert.equal(f.store.imageSelfOperation(f.context())!.resultRaw, result);
  assert.equal(f.db.prepare("SELECT payload FROM team_outbox WHERE event_id=?").get(f.key)!.payload, pending.payload);
});

test("success without self receipt stays pending and delivery verifies the exact stored projection", async t => {
  const f = fixture(t); f.remote.omitReceipt = true; await assert.rejects(f.dispatcher.execute(f.call));
  const pending = f.store.pendingOutbox()[0]; assert.ok(pending);
  await assert.rejects(f.dispatcher.deliverResult(f.key, pending.payload + " "), /immutable evidence/);
  f.remote.omitReceipt = false; await f.dispatcher.deliverResult(f.key, pending.payload);
  assert.equal(f.metrics.executed, 1); assert.deepEqual(f.store.pendingOutbox(), []);
});

test("unknown execution remains unknown after reopen and exact result reconciliation", async t => {
  const f = fixture(t); f.metrics.throwDuringExecution = true;
  await assert.rejects(f.dispatcher.execute(f.call), /native result lost/);
  assert.equal(f.store.imageSelfOperation(f.context())!.state, "unknown"); f.reopen();
  await assert.rejects(f.dispatcher.execute(f.call), /requires its original/);
  assert.equal(f.metrics.executed, 1); assert.equal(f.store.imageSelfOperation(f.context())!.state, "unknown");
  assert.equal(JSON.parse(f.remote.results[0]).result.dispatch, "may_have_started");
});

test("concurrent duplicates claim measurement once and the CAS loser never overwrites the winner", { timeout: 10000 }, async t => {
  const f = fixture(t); let release!: () => void, began!: () => void;
  const started = new Promise<void>(r => { began = r; }); f.metrics.onExecution = began;
  f.metrics.barrier = new Promise<void>(r => { release = r; });
  const first = f.dispatcher.execute(f.call), second = f.dispatcher.execute(f.call);
  const settled = Promise.allSettled([first, second]);
  try {
    await started;
    await Promise.race([first.then(() => assert.fail("winner finished before barrier"), () => {}), second.then(() => assert.fail("winner finished before barrier"), () => {})]);
    assert.equal(f.metrics.executed, 1); assert.equal(f.store.imageSelfOperation(f.context())!.state, "prepared"); assert.equal(f.remote.results.length, 0);
  } finally { release(); }
  const results = await settled; assert.equal(results.filter(v => v.status === "fulfilled").length, 1);
  assert.equal(f.store.imageSelfOperation(f.context())!.state, "completed"); assert.equal(f.metrics.executed, 1);
});

test("a claimed but unterminated operation and legacy NULL are never inferred never_started", async t => {
  for (const legacy of [false, true]) await t.test(legacy ? "legacy NULL" : "started without terminal", async sub => {
    const f = fixture(sub); f.remote.loseAdmission = true; await assert.rejects(f.dispatcher.execute(f.call));
    await f.dispatcher.reconcileImageSelf(f.call);
    if (legacy) f.db.prepare("UPDATE team_operations SET self_started=NULL WHERE operation_id=?").run(f.key);
    else { const current = f.store.imageSelfOperation(f.context())!; f.store.claimImageSelfOperation(f.key, canonicalJSON(current.operation), f.store.imageSelfAdmission(f.context())!.bindingSHA256); }
    f.reopen(); await assert.rejects(f.dispatcher.execute(f.call), /requires its original/);
    assert.equal(f.metrics.executed, 0); assert.equal(f.store.imageSelfOperation(f.context())!.state, "prepared");
    assert.equal(f.store.imageSelfOperation(f.context())!.started, legacy ? null : true); assert.equal(f.remote.results.length, 0);
  });
});

test("remote terminal observation cannot authorize a local first execution", async t => {
  const f = fixture(t); f.remote.loseAdmission = true; await assert.rejects(f.dispatcher.execute(f.call));
  f.remote.state = "completed"; f.reopen(); await assert.rejects(f.dispatcher.execute(f.call), /requires its original/);
  assert.equal(f.metrics.executed, 0); assert.equal(f.store.imageSelfOperation(f.context())!.started, false);
});

test("generation revocation between admission and claim leaves the first measurement unstarted", async t => {
  const f = fixture(t); f.remote.onAdmission = () => f.store.freezeAuth(f.authority.authGeneration, "test revocation");
  await assert.rejects(f.dispatcher.execute(f.call), /authorization is unavailable/);
  const local = f.store.imageSelfOperation(f.context())!;
  assert.equal(local.state, "prepared"); assert.equal(local.started, false); assert.equal(f.metrics.executed, 0);
  assert.throws(() => f.store.claimImageSelfOperation(f.key, canonicalJSON(local.operation), f.store.imageSelfAdmission(f.context())!.bindingSHA256), /not proven never started/);
});

test("revocation after native success but before gate completion preserves unknown", async t => {
  for (const tombstone of [false, true]) await t.test(tombstone ? "persisted auth tombstone" : "authority frozen", async sub => {
    const f = fixture(sub);
    f.metrics.afterNative = () => { if (tombstone) f.store.freezeAuth(f.authority.authGeneration, "post-native revoke"); else f.authority.frozen = true; };
    await assert.rejects(f.dispatcher.execute(f.call), /authorization is unavailable/);
    assert.equal(f.metrics.executed, 1);
    const local = f.store.imageSelfOperation(f.context())!;
    assert.equal(local.state, "unknown"); assert.equal(local.started, true);
    assert.deepEqual(JSON.parse(local.resultRaw!), { dispatch: "may_have_started" });
    assert.equal(JSON.parse(f.remote.results[0]).state, "unknown");
    f.reopen(); await assert.rejects(f.dispatcher.execute(f.call), /requires its original/);
    assert.equal(f.metrics.executed, 1);
  });
});
