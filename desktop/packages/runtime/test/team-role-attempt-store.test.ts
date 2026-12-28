import assert from "node:assert/strict";
import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamProtectedGrantStore, type TeamProtectedGrantBinding } from "../src/team/team-protected-grant";
import { TeamRoleAttemptStore, type TeamRoleAttempt, type TeamRoleAttemptScope, type TeamRoleAttemptTerminal } from "../src/team/team-role-attempt-store";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamBudgetRequestPayload } from "../src/team/team-budget-request-evidence";

const token = "synthetic-protected-attempt-grant-credential";
const scope: TeamRoleAttemptScope = { accountScope: teamBytesDigest("account"), authGeneration: 1, workspaceId: "workspace",
  workspaceEpoch: "epoch", physicalWorkspaceId: teamBytesDigest("physical"), projectKey: "project", clientInstanceId: "client" };
const resultSchema = { type: "object", properties: { outcome: { type: "string" } }, required: ["outcome"], additionalProperties: false };
const bundleContent = { ready: true, run_id: "run", task_id: "task", role_snapshot: { effective_model: "model", reasoning_effort: "high" },
  role_result_json_schema: resultSchema, remaining_model_steps: 5 };
const bundleDigest = teamBytesDigest(canonicalJSON(bundleContent));
const prefix = '[ {"type":"message","role":"user","content":"original","opaque":1.0} ]';
const seed = { runId: "run", taskId: "task", runVersion: 3, workerEpoch: 2, role: "implementer",
  bundleRaw: JSON.stringify({ ...bundleContent, bundle_digest: bundleDigest }), historyRaw: prefix };
const runtime = { runtimeInstanceId: "runtime", nativeThreadId: "thread", nativeTurnId: "turn" };
const stopped = { runtimeInstanceId: runtime.runtimeInstanceId, nativeThreadId: runtime.nativeThreadId, exitCode: 0, signal: null, observedAtMs: 12345 };

function disk(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch(?:\\|$)/i);
  const root = mkdtempSync(join(temp, "role-attempt-")), path = join(root, "sync.sqlite"), databases: TeamSqliteDatabase[] = [];
  const key = randomBytes(32);
  const transforms: string[] = []; let verifyOutsideTransaction = false;
  const transform = (mode: "protect" | "unprotect", input: Buffer): Buffer => {
    transforms.push(mode);
    if (verifyOutsideTransaction) {
      const probe = new DatabaseSync(path);
      try { probe.exec("BEGIN IMMEDIATE; ROLLBACK;"); } finally { probe.close(); }
    }
    if (mode === "protect") {
      const iv = randomBytes(12), cipher = createCipheriv("aes-256-gcm", key, iv), output = Buffer.concat([cipher.update(input), cipher.final()]);
      return Buffer.concat([iv, cipher.getAuthTag(), output]);
    }
    const cipher = createDecipheriv("aes-256-gcm", key, input.subarray(0, 12)); cipher.setAuthTag(input.subarray(12, 28));
    return Buffer.concat([cipher.update(input.subarray(28)), cipher.final()]);
  };
  const open = (owner = scope) => {
    const db = new DatabaseSync(path) as unknown as TeamSqliteDatabase; databases.push(db);
    const grants = new TeamProtectedGrantStore(db, { dpapiTransform: transform });
    return { db, grants, attempts: new TeamRoleAttemptStore(db, owner, grants, { dpapiTransform: transform }) };
  };
  t.after(() => {
    for (const db of databases) try { db.close(); } catch { /* explicitly closed for restart */ }
    assert.ok(resolve(root).toLowerCase().startsWith(temp.toLowerCase() + "\\")); rmSync(root, { recursive: true, force: true });
  });
  return { open, path, transforms, assertProtectionOutsideTransaction: () => { verifyOutsideTransaction = true; } };
}
function attach(host: ReturnType<ReturnType<typeof disk>["open"]>, attempt: TeamRoleAttempt) {
  const binding: TeamProtectedGrantBinding = { ...scope, runId: "run", taskId: "task", grantId: "grant", runVersion: 3, workerEpoch: 2,
    role: "implementer", model: "model", reasoningEffort: "high", bundleDigest, capabilitiesDigest: teamBytesDigest("capability"),
    threadGeneration: attempt.threadGeneration, allowedTools: ["read_file"], writePaths: [] };
  const credential = { token, expiresAtMs: 2_000_000_000_000 }, reference = host.grants.protect(binding, credential);
  const grantSnapshot = { run_id: binding.runId, task_id: binding.taskId, grant_id: binding.grantId, client_instance_id: binding.clientInstanceId,
    workspace_id: binding.workspaceId, workspace_epoch: binding.workspaceEpoch, run_version: binding.runVersion, worker_epoch: binding.workerEpoch,
    model: binding.model, reasoning_effort: binding.reasoningEffort, bundle_digest: binding.bundleDigest, capabilities_digest: binding.capabilitiesDigest,
    allowed_tools: binding.allowedTools, write_paths: binding.writePaths, expires_at: credential.expiresAtMs / 1000 };
  const grant = { reference, binding, grantSnapshot }; host.attempts.attachGrant(attempt.id, grant); return grant;
}
function running(host: ReturnType<ReturnType<typeof disk>["open"]>) {
  const attempt = host.attempts.begin(seed).attempt; attach(host, attempt);
  host.attempts.startIntent(attempt.id, runtime.runtimeInstanceId); host.attempts.markRunning(attempt.id, runtime); return attempt;
}
function terminal(resultRaw = '{"schema_version":1,"outcome":"delivered","summary":"fixture","opaque":1.0}', prior = prefix,
  identity = runtime, step = "a".repeat(32)): TeamRoleAttemptTerminal {
  const outputRaw = JSON.stringify({ type: "message", id: "response-message-" + step, role: "assistant", content: [{ type: "output_text", text: resultRaw }] });
  const responseRaw = '{"id":"response","status":"completed","output":[' + outputRaw + "]}";
  const inside = prior.trim().slice(1, -1);
  return { ...identity, modelStepId: step, responseRaw, historyRaw: "[" + inside + (inside.trim() ? "," : "") + outputRaw + "]", resultRaw };
}

function budgetFixture(t: TestContext) {
  const diskState = disk(t), host = diskState.open(), attempt = host.attempts.begin(seed).attempt;
  attach(host, attempt); host.attempts.startIntent(attempt.id, runtime.runtimeInstanceId); host.attempts.markRunning(attempt.id, runtime);
  const binding = teamBytesDigest("budget-history"), requestKey = "original-denied-request";
  const observation = { requestKey, stepId: null, status: 409, body: '{"error":{"code":"team_budget_exhausted","message":"Task budget exhausted"}}', complete: true };
  const history = JSON.stringify({ pending: requestKey, nativeThread: runtime.nativeThreadId, terminal: false,
    items: ['{"type":"function_call","call_id":"original-call"}', '{"type":"function_call_output","call_id":"original-call","output":"written delivery"}'] });
  host.db.exec("CREATE TABLE team_model_transport(binding_id TEXT,request_key TEXT,observation_json TEXT); CREATE TABLE team_provider_history(binding_id TEXT,state_json TEXT)");
  host.db.prepare("INSERT INTO team_model_transport VALUES(?,?,?)").run(binding, requestKey, JSON.stringify(observation));
  host.db.prepare("INSERT INTO team_provider_history VALUES(?,?)").run(binding, history);
  return { ...diskState, host, attempt, binding, observation, history };
}

function budgetRequestBody(f: ReturnType<typeof budgetFixture>): string {
  const input = "[" + prefix.trim().slice(1, -1) + "," + JSON.parse(f.history).items.join(",") + "]";
  const metadata = { aiopentool_team: JSON.stringify({ protocol: "team-context/v1", run_id: "run", task_id: "task", grant_id: "grant",
    client_instance_id: "client", bundle_digest: bundleDigest, model_step_idempotency_key: f.observation.requestKey, grant_token: token }) };
  return '{ "model":"model", "reasoning":{"effort":"high"}, "stream":true, "metadata":' + JSON.stringify(metadata) + ', "input":' + input + ' }';
}

test("budget request evidence preserves private model payload without old capability across database reopen", t => {
  const f = budgetFixture(t), raw = budgetRequestBody(f);
  assert.equal(f.host.attempts.readBudgetRequest(f.attempt.id), undefined, "old refusal without body stays missing");
  f.host.attempts.recordBudgetWait(f.attempt.id, f.binding, f.observation, 100_000);
  const historyBefore = f.host.db.prepare("SELECT state_json FROM team_provider_history").get()!.state_json;
  const responseBefore = f.host.db.prepare("SELECT observation_json FROM team_model_transport").get()!.observation_json;
  f.assertProtectionOutsideTransaction(); const beforeProtection = f.transforms.length;
  f.host.attempts.recordBudgetRequest(f.attempt.id, raw);
  assert.deepEqual(f.transforms.slice(beforeProtection), ["unprotect", "protect"], "one credential check and one key protection, outside the write transaction, with no roundtrip decrypt");
  const first = f.host.attempts.readBudgetRequest(f.attempt.id)!;
  assert.equal(first.payloadRaw, teamBudgetRequestPayload(raw)); assert.equal(first.evidence.wireSha256, teamBytesDigest(raw));
  assert.equal(first.payloadRaw.includes(token), false); assert.equal(JSON.parse(first.payloadRaw).metadata, undefined);
  assert.equal(first.evidence.payloadSha256, teamBytesDigest(first.payloadRaw)); assert.notEqual(first.evidence.payloadSha256, first.evidence.wireSha256);
  assert.equal(first.evidence.wireBytes, Buffer.byteLength(raw)); assert.equal(first.evidence.payloadBytes, Buffer.byteLength(first.payloadRaw));
  assert.equal(first.evidence.clientCanonicalVersion, "team-role-client-request/v1"); assert.ok(first.payloadRaw.includes('"opaque":1.0'));
  const cipherBefore = f.host.db.prepare("SELECT ciphertext FROM team_budget_request_evidence").get()!.ciphertext;
  const beforeRepeat = f.transforms.length;
  f.host.attempts.recordBudgetRequest(f.attempt.id, raw);
  assert.equal(f.transforms.length, beforeRepeat, "same key and bytes do not repeat DPAPI work");
  assert.deepEqual(f.host.db.prepare("SELECT ciphertext FROM team_budget_request_evidence").get()!.ciphertext, cipherBefore);
  assert.throws(() => f.host.attempts.recordBudgetRequest(f.attempt.id, raw + " "), /team_budget_request_evidence_invalid/);
  assert.equal(JSON.stringify(f.host.attempts.read(f.attempt.id)).includes(token), false);
  assert.equal(f.host.db.prepare("SELECT state_json FROM team_provider_history").get()!.state_json, historyBefore);
  assert.equal(f.host.db.prepare("SELECT observation_json FROM team_model_transport").get()!.observation_json, responseBefore);
  f.host.db.exec("PRAGMA wal_checkpoint(TRUNCATE)"); f.host.db.close();
  assert.equal(readFileSync(f.path).includes(Buffer.from(token)), false, "credential never appears in the database plaintext");
  assert.equal(readFileSync(f.path).includes(Buffer.from(raw)), false, "request body only lives in encrypted storage");
  const reopened = f.open(); assert.deepEqual(reopened.attempts.readBudgetRequest(f.attempt.id), first);
  assert.throws(() => reopened.attempts.startIntent(f.attempt.id, "new-runtime"), /recovery_required/);
});

test("budget request evidence rejects unproven requests and scope or ciphertext changes", t => {
  const f = budgetFixture(t), raw = budgetRequestBody(f);
  assert.throws(() => f.host.attempts.recordBudgetRequest(f.attempt.id, raw), /budget_request_unverified/);
  f.host.attempts.recordBudgetWait(f.attempt.id, f.binding, f.observation, 100_000);
  for (const altered of [raw.replace('"model":"model"', '"model":"other"'), raw.replace(token, "wrong-secret"), raw.replace("written delivery", "different delivery")]) {
    assert.throws(() => f.host.attempts.recordBudgetRequest(f.attempt.id, altered), /budget_request_unverified/);
  }
  f.host.attempts.recordBudgetRequest(f.attempt.id, raw);
  assert.throws(() => f.open({ ...scope, authGeneration: 2 }).attempts.readBudgetRequest(f.attempt.id), /scope_changed/);
  f.host.db.prepare("UPDATE team_budget_request_evidence SET ciphertext=zeroblob(length(ciphertext))").run();
  assert.throws(() => f.host.attempts.readBudgetRequest(f.attempt.id), /team_budget_request_evidence_invalid/);
});

test("budget refusal persists exact original pending history and cannot authorize restart", t => {
  const f = budgetFixture(t), now = 100_000;
  assert.equal(f.host.attempts.recordBudgetWait(f.attempt.id, f.binding, f.observation, now), true);
  const first = f.host.attempts.read(f.attempt.id)!.budgetWait!;
  f.host.attempts.recordBudgetWait(f.attempt.id, f.binding, f.observation, now + 30_000);
  assert.deepEqual(f.host.attempts.read(f.attempt.id)!.budgetWait, first);
  f.host.attempts.recordRuntimeStopped(f.attempt.id, stopped); f.host.attempts.markUnknown(f.attempt.id);
  const reopened = f.open(), restored = reopened.attempts.read(f.attempt.id)!;
  assert.equal(restored.state, "unknown"); assert.equal(restored.terminal, undefined); assert.equal(restored.report, undefined);
  assert.deepEqual(restored.budgetWait, first); assert.deepEqual(restored.seed, seed); assert.deepEqual(restored.runtime, runtime);
  assert.equal(reopened.db.prepare("SELECT state_json FROM team_provider_history").get()!.state_json, f.history);
  assert.throws(() => reopened.attempts.startIntent(restored.id, "new-runtime"), /recovery_required/);
  assert.equal(reopened.attempts.listPending("run").length, 0);
});

test("budget refusal requires complete 409 no-step and exact durable transport", t => {
  const f = budgetFixture(t);
  for (const patch of [{ complete: false }, { stepId: "1".repeat(32) }, { status: 500 },
    { body: '{"error":{"code":"team_other"}}' }, { body: '{"error":{"code":"team_budget_exhausted","code":"team_other"}}' }]) {
    assert.equal(f.host.attempts.recordBudgetWait(f.attempt.id, f.binding, { ...f.observation, ...patch }), false);
  }
  assert.throws(() => f.host.attempts.recordBudgetWait(f.attempt.id, f.binding,
    { ...f.observation, body: '{"error":{"code":"team_budget_exhausted"}}' }), /budget_wait_unverified/);
  assert.equal(f.host.attempts.read(f.attempt.id)!.budgetWait, undefined);
});

test("budget wait due never slides on duplicate observations and honors earlier server checks", t => {
  const f = budgetFixture(t), first = 100_000;
  f.host.attempts.recordBudgetWait(f.attempt.id, f.binding, f.observation, first);
  const item = { id: "wait-one", kind: "task_budget_decision", subject_id: "task", current_scope: true,
    run_version: 3, worker_epoch: 2, workspace_epoch: "epoch", authorization: "none", state: "deferred",
    reason_code: "requires_budget_decision", next_action: "requires_budget_decision", evidence_ref: "team-run-event:12",
    started_at: 99, observed_at: 100, next_check_at: 130, check_count: 0 };
  f.host.attempts.observeBudgetWait(f.attempt.id, item, first);
  f.host.attempts.observeBudgetWait(f.attempt.id, { ...item, next_check_at: 180 }, first + 10_000);
  let wait = f.host.attempts.read(f.attempt.id)!.budgetWait!;
  assert.equal(wait.nextCheckAt, 130_000); assert.equal(wait.firstObservedAt, first); assert.equal(wait.checkCount, 0);
  f.host.attempts.observeBudgetWait(f.attempt.id, { ...item, subject_id: "other" }, 130_000);
  wait = f.host.attempts.read(f.attempt.id)!.budgetWait!;
  assert.equal(wait.checkCount, 1); assert.equal(wait.server!.id, "wait-one");
  for (let i = 0; i < 12; i++) { const due = wait.nextCheckAt; f.host.attempts.observeBudgetWait(f.attempt.id, undefined, due);
    wait = f.host.attempts.read(f.attempt.id)!.budgetWait!; assert.ok(wait.nextCheckAt - due <= 3_600_000); }
  assert.equal(wait.firstObservedAt, first); assert.equal(f.host.attempts.read(f.attempt.id)!.state, "running");
});

test("stable generation freezes original bundle/history and reopened intent cannot start", t => {
  const f = disk(t), host = f.open(), first = host.attempts.begin(seed);
  assert.equal(first.fresh, true); const second = host.attempts.begin({ ...seed });
  assert.equal(second.fresh, false); assert.equal(second.attempt.threadGeneration, first.attempt.threadGeneration);
  assert.throws(() => host.attempts.begin({ ...seed, historyRaw: prefix.replace("original", "changed") }), /seed_changed/);
  attach(host, first.attempt); host.db.close();
  const restart = f.open(), existing = restart.attempts.begin(seed);
  assert.equal(existing.fresh, false); assert.equal(existing.attempt.id, first.attempt.id);
  assert.equal(existing.attempt.seed.historyRaw, prefix);
  assert.throws(() => restart.attempts.startIntent(existing.attempt.id, "new-runtime"), /recovery_required/);
});

function rejected(fact = terminal('{"status":"final"}'), correctionAllowed = true, modelRequests = 2) {
  return { ...fact, schemaDigest: teamBytesDigest(canonicalJSON(resultSchema)), issues: [{ path: "/status", code: "additional_property" }],
    correctionAllowed, modelRequests, remainingModelSteps: 5 - modelRequests };
}

test("format rejection permits one same-runtime correction after reviews and preserves exact tool history", t => {
  const f=disk(t),host=f.open(),attempt=running(host);
  const review={...terminal('{"submission_id":"source","decision":"accept"}'),serverReceiptRaw:'{"success":true}'};
  host.attempts.recordReviewAccepted(attempt.id,review);
  const second={...runtime,nativeTurnId:"turn-2"};host.attempts.markRunning(attempt.id,second);
  const tools=review.historyRaw.slice(0,-1)+',{"type":"function_call","call_id":"read-1","name":"team_read_file","arguments":"{}"},{"type":"function_call_output","call_id":"read-1","output":"original tool bytes"}]';
  const bad=rejected(terminal('{"status":"final"}',tools,second,"b".repeat(32)));
  assert.equal(host.attempts.recordFormatRejected(attempt.id,bad),true);
  assert.equal(host.attempts.recordFormatRejected(attempt.id,bad),false);
  const held=host.attempts.read(attempt.id)!;assert.equal(held.state,"start-intent");assert.equal(held.reviews?.length,1);
  assert.equal(held.formatRejections?.[0].resultRaw,bad.resultRaw);assert.equal(held.terminal,undefined);assert.equal(held.serverReceiptRaw,undefined);
  assert.throws(()=>host.attempts.stageResult(attempt.id),/result_unverified/);
  assert.throws(()=>host.attempts.markRunning(attempt.id,{...second,nativeThreadId:"different",nativeTurnId:"turn-3"}),/runtime_changed/);
  const third={...runtime,nativeTurnId:"turn-3"};host.attempts.markRunning(attempt.id,third);
  assert.throws(()=>host.attempts.recordReviewAccepted(attempt.id,{...terminal(review.resultRaw,bad.historyRaw,third,"c".repeat(32)),serverReceiptRaw:'{"success":true}'}),/format/);
  assert.throws(()=>host.attempts.recordTerminal(attempt.id,terminal(undefined,review.historyRaw,third,"c".repeat(32))),/history_changed/);
  host.attempts.recordTerminal(attempt.id,terminal(undefined,bad.historyRaw,third,"c".repeat(32)));
  host.attempts.recordRuntimeStopped(attempt.id,stopped);const report=host.attempts.stageResult(attempt.id);
  host.attempts.ackReport(attempt.id,report.digest,'{"success":true}');host.db.close();
  const restarted=f.open();restarted.attempts.assertStoppedReportAcknowledged(attempt.id);
  assert.equal(restarted.attempts.read(attempt.id)?.formatRejections?.length,1);
  const original=String(restarted.db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(attempt.id)!.state_json);
  for(const mutation of [
    (value:any)=>{value.formatRejections[0].schemaDigest="f".repeat(64);},
    (value:any)=>{value.formatRejections[0].correctionAdmitted=false;},
    (value:any)=>{value.formatRejections[0].remainingModelSteps++;},
    (value:any)=>{value.formatRejections[0].reviewCount=0;},
    (value:any)=>{value.formatRejections[0].historyRaw=prefix;},
    (value:any)=>{value.formatRejections.push(value.formatRejections[0]);},
  ]){const changed=JSON.parse(original);mutation(changed);const raw=JSON.stringify(changed);
    restarted.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(raw,attempt.id);
    assert.throws(()=>restarted.attempts.assertStoppedReportAcknowledged(attempt.id));
    assert.equal(String(restarted.db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(attempt.id)!.state_json),raw);
  }
  restarted.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(original,attempt.id);
  restarted.attempts.assertStoppedReportAcknowledged(attempt.id);
});

test("format correction exhaustion preserves both failures without another intent or final report", t => {
  for(const firstAllowed of [false,true]){
    const f=disk(t),host=f.open(),attempt=running(host),first=rejected(undefined,firstAllowed,firstAllowed?2:5);
    assert.equal(host.attempts.recordFormatRejected(attempt.id,first),firstAllowed);
    let last=first;
    if(firstAllowed){const next={...runtime,nativeTurnId:"turn-2"};host.attempts.markRunning(attempt.id,next);
      last=rejected(terminal('{"submission_id":"not-a-review-ACK","decision":"accept"}',first.historyRaw,next,"b".repeat(32)),true,3);
      assert.equal(host.attempts.recordFormatRejected(attempt.id,last),false);
      assert.equal(host.attempts.read(attempt.id)?.formatRejections?.length,2);
      assert.equal(host.attempts.read(attempt.id)?.formatRejections?.[1].resultRaw,last.resultRaw);
      assert.equal(host.attempts.read(attempt.id)?.reviews,undefined);
    }
    assert.equal(host.attempts.read(attempt.id)?.state,"running");
    const {schemaDigest,issues,correctionAllowed,modelRequests,remainingModelSteps,...fact}=last;
    assert.throws(()=>host.attempts.recordTerminal(attempt.id,fact),/format/);
    assert.throws(()=>host.attempts.markRunning(attempt.id,{...runtime,nativeTurnId:"turn-3"}),/runtime_changed/);
    host.attempts.markUnknown(attempt.id);assert.equal(host.attempts.listPending("run").length,0);
    assert.equal(host.attempts.read(attempt.id)?.serverReceiptRaw,undefined);
  }
});

test("format correction intent cannot resume after restart or change authority and diagnostics", t => {
  const f=disk(t),host=f.open(),attempt=running(host),bad=rejected();
  for(const invalid of [{...bad,schemaDigest:"f".repeat(64)},{...bad,remainingModelSteps:4},
    {...bad,modelRequests:0},{...bad,issues:[{path:"status",code:"required"}]},{...bad,issues:[{path:"/status",code:"arbitrary message"}]},
    {...bad,issues:[{path:"/"+"x".repeat(512),code:"required"}]},{...bad,nativeThreadId:"different"}])
    assert.throws(()=>host.attempts.recordFormatRejected(attempt.id,invalid),/format/);
  const escaped=[...token].map(char=>"\\u"+char.charCodeAt(0).toString(16).padStart(4,"0")).join("");
  assert.throws(()=>host.attempts.recordFormatRejected(attempt.id,rejected(terminal('{"summary":"'+escaped+'"}'))),/credential_in_fact/);
  assert.equal(host.attempts.read(attempt.id)?.formatRejections,undefined);
  const redacted={...bad,issues:[{path:"/sk-xxxxxxxxxxxxxxxxxxxxxx",code:"additional_property"}]};
  assert.equal(host.attempts.recordFormatRejected(attempt.id,redacted),true);
  assert.equal(host.attempts.read(attempt.id)?.formatRejections?.[0].issues[0].path,"/sk-[REDACTED]");
  host.attempts.recordRuntimeStopped(attempt.id,stopped);host.attempts.markUnknown(attempt.id);host.db.close();
  const restarted=f.open();assert.throws(()=>restarted.attempts.recordFormatRejected(attempt.id,redacted),/recovery_required/);
  assert.throws(()=>restarted.attempts.markRunning(attempt.id,{...runtime,nativeTurnId:"turn-2"}),/runtime_changed/);
  assert.throws(()=>restarted.attempts.startIntent(attempt.id,"new-runtime"),/recovery_required/);
});

test("complete final result and grant reference reopen for exact report without relaunch", t => {
  const f = disk(t), host = f.open(), attempt = running(host), fact = terminal();
  host.attempts.recordTerminal(attempt.id, fact); host.attempts.recordRuntimeStopped(attempt.id, stopped);
  const report = host.attempts.stageResult(attempt.id);
  assert.ok(report.bodyRaw.includes(fact.resultRaw)); assert.equal(report.bodyRaw.includes("grant_token"), false);
  assert.equal(report.bodyRaw.includes(token), false); host.db.close();
  assert.equal(readFileSync(f.path).includes(Buffer.from(token)), false);
  const restart = f.open(), pending = restart.attempts.listPending("run"); assert.equal(pending.length, 1);
  assert.equal(pending[0].terminal?.historyRaw, fact.historyRaw); assert.ok(pending[0].grant?.reference.ref);
  assert.deepEqual(restart.attempts.stageResult(attempt.id), report);
  assert.throws(() => restart.attempts.startIntent(attempt.id, "another-runtime"), /recovery_required/);
  assert.throws(() => restart.attempts.ackReport(attempt.id, report.digest, '{"success":false}'), /report_unconfirmed/);
  assert.equal(restart.attempts.listPending("run").length, 1, "network ambiguity leaves exact completed report pending");
  restart.attempts.ackReport(attempt.id, report.digest, '{"success":true,"data":{"accepted":true}}');
  restart.attempts.ackReport(attempt.id, report.digest, '{"success":true,"data":{"accepted":true}}');
  assert.equal(restart.attempts.listPending("run").length, 0);
  assert.equal(restart.attempts.read(attempt.id)?.state, "report-acked");
});

test("start-intent, running and unknown remain one attempt across restart and never mint a new start", t => {
  for (const state of ["start-intent", "running", "unknown"] as const) {
    const f = disk(t), host = f.open(), attempt = host.attempts.begin(seed).attempt; attach(host, attempt);
    host.attempts.startIntent(attempt.id, runtime.runtimeInstanceId);
    if (state !== "start-intent") host.attempts.markRunning(attempt.id, runtime);
    if (state === "unknown") host.attempts.markUnknown(attempt.id);
    host.db.close(); const restart = f.open();
    assert.equal(restart.attempts.begin(seed).attempt.threadGeneration, attempt.threadGeneration);
    assert.equal(restart.attempts.read(attempt.id)?.state, state);
    assert.throws(() => restart.attempts.startIntent(attempt.id, runtime.runtimeInstanceId), /recovery_required/);
    assert.throws(() => restart.attempts.stageResult(attempt.id), /result_unverified/);
    assert.equal(restart.attempts.listPending("run").length, 0);
  }
});

test("cross-owner/workspace/client/auth-generation reads cannot use another attempt", t => {
  const f = disk(t), host = f.open(), attempt = running(host);
  for (const key of Object.keys(scope) as (keyof TeamRoleAttemptScope)[]) {
    const value = scope[key], changed = typeof value === "number" ? value + 1
      : /^[a-f0-9]{64}$/.test(value) ? teamBytesDigest("other") : value + "-other";
    const other = f.open({ ...scope, [key]: changed });
    assert.throws(() => other.attempts.read(attempt.id), /scope_changed/);
    assert.equal(other.attempts.listPending("run").length, 0);
    if (key === "authGeneration") assert.throws(() => other.attempts.begin(seed), /scope_changed/, "connection epoch cannot make another execution slot");
  }
});

test("a second SQLite connection cannot obtain fresh start or replace exact terminal facts", t => {
  const f = disk(t), host = f.open(), attempt = running(host), competitor = f.open(), fact = terminal();
  assert.equal(competitor.attempts.begin(seed).fresh, false);
  assert.throws(() => competitor.attempts.startIntent(attempt.id, "other-runtime"), /recovery_required/);
  host.attempts.recordTerminal(attempt.id, fact); competitor.attempts.recordTerminal(attempt.id, fact);
  assert.throws(() => competitor.attempts.recordTerminal(attempt.id, terminal('{"summary":"changed"}')), /terminal_changed/);
  host.attempts.recordRuntimeStopped(attempt.id, stopped);
  assert.throws(() => competitor.attempts.recordRuntimeStopped(attempt.id, { ...stopped, observedAtMs: stopped.observedAtMs + 1 }), /stop_changed/);
  const report = host.attempts.stageResult(attempt.id);
  assert.throws(() => competitor.attempts.ackReport(attempt.id, teamBytesDigest("different"), '{"success":true}'), /report_changed/);
  assert.deepEqual(competitor.attempts.stageResult(attempt.id), report);
});

test("neither a completed model nor stop receipt alone can stage a final result", t => {
  const f = disk(t), host = f.open(), attempt = running(host);
  assert.throws(() => host.attempts.stageResult(attempt.id), /result_unverified/);
  assert.throws(() => host.attempts.recordRuntimeStopped(attempt.id, { ...stopped, exitCode: null }), /stop_unverified/);
  assert.throws(() => host.attempts.recordRuntimeStopped(attempt.id, { ...stopped, runtimeInstanceId: "other" }), /stop_unverified/);
  assert.throws(() => host.attempts.recordRuntimeStopped(attempt.id, { ...stopped, nativeThreadId: "other" }), /stop_unverified/);
  host.attempts.recordRuntimeStopped(attempt.id, { ...stopped, exitCode: null, signal: "SIGTERM" });
  assert.throws(() => host.attempts.stageResult(attempt.id), /result_unverified/);
  host.attempts.recordTerminal(attempt.id, terminal()); assert.equal(host.attempts.stageResult(attempt.id).kind, "role_result");
  const g = disk(t), second = g.open(), other = running(second);
  second.attempts.recordTerminal(other.id, terminal()); assert.throws(() => second.attempts.stageResult(other.id), /result_unverified/);
});

test("terminal identity, full raw history, tool pairing and exact model result must agree", t => {
  const f = disk(t), host = f.open(), attempt = running(host), fact = terminal();
  assert.throws(() => host.attempts.recordTerminal(attempt.id, { ...fact, nativeTurnId: "other" }), /terminal_invalid/);
  assert.throws(() => host.attempts.recordTerminal(attempt.id, { ...fact, resultRaw: '{"summary":"invented"}' }), /result_changed/);
  assert.throws(() => host.attempts.recordTerminal(attempt.id, { ...fact, historyRaw: fact.historyRaw.replace('"opaque":1.0', '"opaque":1') }), /history_changed/);
  const missingTool = prefix.trim().slice(0, -1) + ',{"type":"function_call","call_id":"tool-1","name":"team_read_file","arguments":"{}"}]';
  assert.throws(() => host.attempts.recordTerminal(attempt.id, terminal(undefined, missingTool)), /tool_history_incomplete/);
  assert.throws(() => host.attempts.recordTerminal(attempt.id, { ...fact, responseRaw: " ".repeat(2 * 1024 * 1024 + 1) }), /raw_too_large/);
  host.attempts.recordTerminal(attempt.id, fact);
  assert.equal(host.attempts.read(attempt.id)?.terminal?.responseRaw, fact.responseRaw);
});

test("actual protected token, including unicode escaped form, never enters a result or grant snapshot", t => {
  const f = disk(t), host = f.open(), attempt = host.attempts.begin(seed).attempt, grant = attach(host, attempt);
  assert.throws(() => host.attempts.attachGrant(attempt.id, { ...grant, grantSnapshot: { ...grant.grantSnapshot, token } }), /credential_in_fact/);
  host.attempts.startIntent(attempt.id, runtime.runtimeInstanceId); host.attempts.markRunning(attempt.id, runtime);
  for (const text of [token, [...token].map(char => "\\u" + char.charCodeAt(0).toString(16).padStart(4, "0")).join("")]) {
    const fact = terminal('{"summary":"' + text + '"}');
    assert.throws(() => host.attempts.recordTerminal(attempt.id, fact), /credential_in_fact/);
  }
  assert.equal(host.attempts.read(attempt.id)?.terminal, undefined);
  assert.equal(String(host.db.prepare("SELECT state_json FROM team_role_attempts").get()!.state_json).includes(token), false);
});

test("confirmed reviews authorize one same-runtime next turn, preserve history and never become final reports", t => {
  const f = disk(t), host = f.open(), attempt = running(host);
  const review = { ...terminal('{"submission_id":"review-1","decision":"accept"}'), serverReceiptRaw: '{"success":true}' };
  assert.throws(() => host.attempts.recordTerminal(attempt.id, { ...terminal(review.resultRaw) }), /review_recovery_unsupported/);
  assert.throws(() => host.attempts.markRunning(attempt.id, { ...runtime, nativeTurnId: "turn-2" }), /runtime_changed/);
  assert.throws(() => host.attempts.recordReviewAccepted(attempt.id, { ...review, serverReceiptRaw: '{"success":false}' }), /review_unconfirmed/);
  assert.equal(host.attempts.recordReviewAccepted(attempt.id, review), true);
  assert.equal(host.attempts.recordReviewAccepted(attempt.id, review), false);
  assert.throws(() => host.attempts.stageResult(attempt.id), /result_unverified/);
  assert.throws(() => host.attempts.markRunning(attempt.id, { ...runtime, nativeThreadId: "another-thread", nativeTurnId: "turn-2" }), /runtime_changed/);
  const next = { ...runtime, nativeTurnId: "turn-2" }; host.attempts.markRunning(attempt.id, next);
  const review2 = { ...terminal('{"submission_id":"review-2","decision":"accept"}', review.historyRaw, next, "b".repeat(32)), serverReceiptRaw: '{"success":true}' };
  assert.equal(host.attempts.recordReviewAccepted(attempt.id, review2), true);
  const finalTurn = { ...runtime, nativeTurnId: "turn-3" }; host.attempts.markRunning(attempt.id, finalTurn);
  const result = terminal(undefined, review2.historyRaw, finalTurn, "c".repeat(32)); host.attempts.recordTerminal(attempt.id, result);
  host.attempts.recordRuntimeStopped(attempt.id, stopped); host.attempts.stageResult(attempt.id);
  assert.equal(host.attempts.read(attempt.id)?.reviews?.length, 2);
  assert.ok(host.attempts.read(attempt.id)?.terminal?.historyRaw.includes('"opaque":1.0'));
});

test("review ACK followed by normal task stop is durable; lost next-turn ACK never resumes after reopen", t => {
  const f = disk(t), host = f.open(), attempt = running(host);
  const review = { ...terminal('{"submission_id":"review-1","decision":"accept"}'), serverReceiptRaw: '{"success":true}' };
  host.attempts.recordReviewAccepted(attempt.id, review); host.attempts.recordRuntimeStopped(attempt.id, stopped);
  assert.equal(host.attempts.read(attempt.id)?.stopped?.exitCode, 0);
  assert.throws(() => host.attempts.stageResult(attempt.id), /result_unverified/);
  assert.throws(() => host.attempts.markRunning(attempt.id, { ...runtime, nativeTurnId: "turn-2" }), /runtime_changed/);
  host.db.close(); const restart = f.open();
  assert.throws(() => restart.attempts.recordReviewAccepted(attempt.id, review), /recovery_required/);
  assert.throws(() => restart.attempts.startIntent(attempt.id, runtime.runtimeInstanceId), /recovery_required/);
  assert.equal(restart.attempts.read(attempt.id)?.reviews?.length, 1);
});

function acknowledged(host: ReturnType<ReturnType<typeof disk>["open"]>, withReview: boolean) {
  const attempt = running(host);
  let prior = prefix, identity = runtime, step = "a".repeat(32);
  if (withReview) {
    const review = { ...terminal('{"submission_id":"review-1","decision":"accept"}'), serverReceiptRaw: '{"success":true}' };
    host.attempts.recordReviewAccepted(attempt.id, review);
    prior = review.historyRaw; identity = { ...runtime, nativeTurnId: "turn-2" }; step = "b".repeat(32);
    host.attempts.markRunning(attempt.id, identity);
  }
  host.attempts.recordTerminal(attempt.id, terminal(undefined, prior, identity, step));
  host.attempts.recordRuntimeStopped(attempt.id, stopped);
  const report = host.attempts.stageResult(attempt.id);
  host.attempts.ackReport(attempt.id, report.digest, '{"success":true,"data":{"accepted":true}}');
  return attempt.id;
}

test("acknowledged recovery validates reopened complete facts without restoring credentials or changing permission", t => {
  for (const withReview of [false, true]) {
    const f = disk(t), host = f.open(), id = acknowledged(host, withReview);
    const before = String(host.db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(id)!.state_json);
    host.db.close(); const restarted = f.open();
    const factsOnly = new TeamRoleAttemptStore(restarted.db, scope, { restore() { throw new Error("acknowledged fact must not decrypt a token"); } });
    factsOnly.assertStoppedReportAcknowledged(id);
    assert.equal(String(restarted.db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(id)!.state_json), before);
    assert.throws(() => factsOnly.startIntent(id, "new-runtime"), /recovery_required/);
    assert.throws(() => factsOnly.assertStoppedReportAcknowledged("missing"), /team_role_attempt_report_unconfirmed/);
    for (const state of ["intent", "start-intent", "running", "complete", "unknown"]) {
      restarted.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(JSON.stringify({ ...JSON.parse(before), state }), id);
      assert.throws(() => factsOnly.assertStoppedReportAcknowledged(id), /team_role_attempt_report_unconfirmed/, state);
    }
  }
});

test("acknowledged recovery rejects corrupted SQLite terminal, stop, report, receipt and grant facts", t => {
  const f = disk(t), host = f.open(), id = acknowledged(host, true);
  const raw = String(host.db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(id)!.state_json);
  host.db.close(); const restarted = f.open();
  const mutations: Array<[string, (fact: any) => void]> = [
    ["missing runtime", fact => { delete fact.runtime; }],
    ["different runtime instance", fact => { fact.runtimeInstanceId = "different"; }],
    ["different native thread", fact => { fact.terminal.nativeThreadId = "different"; }],
    ["different native turn", fact => { fact.terminal.nativeTurnId = "different"; }],
    ["invalid model step", fact => { fact.terminal.modelStepId = "invalid"; }],
    ["missing terminal", fact => { delete fact.terminal; }],
    ["missing stopped", fact => { delete fact.stopped; }],
    ["missing exit fields", fact => { delete fact.stopped.exitCode; delete fact.stopped.signal; }],
    ["no actual exit", fact => { fact.stopped.exitCode = null; fact.stopped.signal = null; }],
    ["string exit code", fact => { fact.stopped.exitCode = "0"; }],
    ["fractional exit code", fact => { fact.stopped.exitCode = 1.5; }],
    ["object signal", fact => { fact.stopped.signal = {}; }],
    ["empty signal", fact => { fact.stopped.signal = ""; }],
    ["missing stop time", fact => { delete fact.stopped.observedAtMs; }],
    ["nonpositive stop time", fact => { fact.stopped.observedAtMs = 0; }],
    ["string stop time", fact => { fact.stopped.observedAtMs = "12345"; }],
    ["stop runtime mismatch", fact => { fact.stopped.runtimeInstanceId = "different"; }],
    ["stop thread mismatch", fact => { fact.stopped.nativeThreadId = "different"; }],
    ["incomplete model response", fact => { fact.terminal.responseRaw = fact.terminal.responseRaw.replace('"completed"', '"in_progress"'); }],
    ["lost native history precision", fact => { fact.terminal.historyRaw = fact.terminal.historyRaw.replace('"opaque":1.0', '"opaque":1'); }],
    ["unpaired tool history", fact => { fact.terminal.historyRaw = fact.terminal.historyRaw.slice(0, -1) + ',{"type":"function_call","call_id":"unknown-tool"}]'; }],
    ["changed final result", fact => { fact.terminal.resultRaw = '{"summary":"invented"}'; }],
    ["same value changed result bytes", fact => { fact.terminal.resultRaw = fact.terminal.resultRaw.replace('"opaque":1.0', '"opaque":1'); }],
    ["oversized response", fact => { fact.terminal.responseRaw = " ".repeat(2 * 1024 * 1024 + 1); }],
    ["unknown review ACK", fact => { fact.reviews[0].serverReceiptRaw = '{"success":false}'; }],
    ["review source history changed", fact => { fact.reviews[0].historyRaw = fact.reviews[0].historyRaw.replace("original", "changed"); }],
    ["review native thread changed", fact => { fact.reviews[0].nativeThreadId = "different"; }],
    ["duplicated review", fact => { fact.reviews.push(fact.reviews[0]); }],
    ["missing report", fact => { delete fact.report; }],
    ["wrong report kind", fact => { fact.report.kind = "tool_result"; }],
    ["wrong report digest", fact => { fact.report.digest = "0".repeat(64); }],
    ...["grant_id", "client_instance_id", "model_step_id"].map(key => ["changed rehashed report " + key, (fact: any) => {
      const body = JSON.parse(fact.report.bodyRaw);
      fact.report.bodyRaw = fact.report.bodyRaw.replace(JSON.stringify(key) + ":" + JSON.stringify(body[key]), JSON.stringify(key) + ':"different"');
      fact.report.digest = teamBytesDigest(fact.report.bodyRaw);
    }] as [string, (fact: any) => void]),
    ["report contains credential field", fact => { fact.report.bodyRaw = fact.report.bodyRaw.slice(0, -1) + ',"grant_token":"injected"}'; fact.report.digest = teamBytesDigest(fact.report.bodyRaw); }],
    ["missing ACK", fact => { delete fact.serverReceiptRaw; }],
    ["failed ACK", fact => { fact.serverReceiptRaw = '{"success":false}'; }],
    ["nonboolean ACK", fact => { fact.serverReceiptRaw = '{"success":"true"}'; }],
    ["ambiguous duplicate ACK", fact => { fact.serverReceiptRaw = '{"success":false,"success":true}'; }],
    ["wrong grant binding digest", fact => { fact.grant.reference.bindingDigest = "0".repeat(64); }],
    ["wrong grant reference", fact => { fact.grant.reference.ref = "team-grant-v1:" + "0".repeat(64); }],
    ["different grant generation", fact => { fact.grant.binding.threadGeneration = "different"; }],
    ["different grant account", fact => { fact.grant.binding.accountScope = "0".repeat(64); }],
    ["different grant client", fact => { fact.grant.binding.clientInstanceId = "different"; }],
    ["different grant model", fact => { fact.grant.binding.model = "different"; }],
    ["different grant task", fact => { fact.grant.binding.taskId = "different"; }],
    ["different grant snapshot", fact => { fact.grant.grantSnapshot.write_paths = ["other"]; }],
  ];
  for (const [name, mutate] of mutations) {
    const fact = JSON.parse(raw); mutate(fact); const corrupted = JSON.stringify(fact);
    restarted.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(corrupted, id);
    assert.throws(() => restarted.attempts.assertStoppedReportAcknowledged(id), name);
    assert.equal(String(restarted.db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(id)!.state_json), corrupted, "validation cannot repair or overwrite: " + name);
  }
  restarted.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(raw, id);
  restarted.attempts.assertStoppedReportAcknowledged(id);
});
