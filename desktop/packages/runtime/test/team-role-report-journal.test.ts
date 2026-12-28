import { extractTeamRoleReportJSON } from "../src/team/team-role-report-text";
import assert from "node:assert/strict";
import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { mkdtempSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamProtectedGrantStore, type TeamProtectedGrantBinding } from "../src/team/team-protected-grant";
import { TeamRoleAttemptStore, type TeamRoleAttempt, type TeamRoleAttemptScope, type TeamRoleAttemptTerminal } from "../src/team/team-role-attempt-store";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";

const token = "synthetic-protected-attempt-grant-credential";
const scope: TeamRoleAttemptScope = { accountScope: teamBytesDigest("account"), authGeneration: 1, workspaceId: "workspace",
  workspaceEpoch: "epoch", physicalWorkspaceId: teamBytesDigest("physical"), projectKey: "project", clientInstanceId: "client" };
const bundleContent = { ready: true, run_id: "run", task_id: "task", role_snapshot: { effective_model: "model", reasoning_effort: "high" } };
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
  const transform = (mode: "protect" | "unprotect", input: Buffer): Buffer => {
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
    return { db, grants, attempts: new TeamRoleAttemptStore(db, owner, grants) };
  };
  t.after(() => {
    for (const db of databases) try { db.close(); } catch { /* explicitly closed for restart */ }
    // Preserve this focused test database as evidence; no filesystem cleanup.
  });
  return { open, path };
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

function presented(raw: string, prior = prefix, identity = runtime, step = "a".repeat(32)): TeamRoleAttemptTerminal {
  const text = "The assigned work is complete.\r\n```json \t\r\n" + raw + "\r\n```\r\n";
  return { ...terminal(text, prior, identity, step), resultRaw: extractTeamRoleReportJSON(text) };
}

test("fenced terminal reports survive actual SQLite reopen with original response/history and no relaunch", t => {
  const f = disk(t), host = f.open(), attempt = running(host), fact = presented('{ "summary":"fixture", "opaque":1.0 }');
  host.attempts.recordTerminal(attempt.id, fact); host.attempts.recordRuntimeStopped(attempt.id, stopped);
  const report = host.attempts.stageResult(attempt.id);
  assert.ok(report.bodyRaw.includes(fact.resultRaw)); assert.ok(!report.bodyRaw.includes("```"));
  host.db.close(); const restarted = f.open(), saved = restarted.attempts.read(attempt.id)!;
  assert.equal(saved.terminal?.responseRaw, fact.responseRaw); assert.equal(saved.terminal?.historyRaw, fact.historyRaw);
  assert.equal(saved.terminal?.resultRaw, fact.resultRaw); assert.deepEqual(restarted.attempts.stageResult(attempt.id), report);
  restarted.attempts.ackReport(attempt.id, report.digest, '{"success":true}');
  restarted.attempts.assertStoppedReportAcknowledged(attempt.id);
  assert.throws(() => restarted.attempts.startIntent(attempt.id, "replacement"), /recovery_required/);
});

test("fenced review ACK permits only the original runtime continuation, then a plain final report", t => {
  const f = disk(t), host = f.open(), attempt = running(host);
  const review = { ...presented('{"submission_id":"submission","decision":"accept"}'), serverReceiptRaw: '{"success":true}' };
  assert.equal(host.attempts.recordReviewAccepted(attempt.id, review), true);
  assert.equal(host.attempts.recordReviewAccepted(attempt.id, review), false);
  assert.throws(() => host.attempts.stageResult(attempt.id), /result_unverified/);
  const next = { ...runtime, nativeTurnId: "next-turn" }; host.attempts.markRunning(attempt.id, next);
  const final = terminal(undefined, review.historyRaw, next, "b".repeat(32));
  host.attempts.recordTerminal(attempt.id, final); host.attempts.recordRuntimeStopped(attempt.id, stopped);
  const report = host.attempts.stageResult(attempt.id); host.attempts.ackReport(attempt.id, report.digest, '{"success":true}');
  host.db.close(); const restarted = f.open(); restarted.attempts.assertStoppedReportAcknowledged(attempt.id);
  assert.equal(restarted.attempts.read(attempt.id)?.reviews?.[0].responseRaw, review.responseRaw);
  assert.equal(restarted.attempts.read(attempt.id)?.terminal?.historyRaw, final.historyRaw);
});

test("format compatibility does not replace completed, identity, raw-history or exact-recovery fences", t => {
  const f = disk(t), host = f.open(), attempt = running(host), fact = presented('{"summary":"real","opaque":1.0}');
  assert.throws(() => host.attempts.recordTerminal(attempt.id, { ...fact, nativeTurnId: "other" }), /terminal_invalid/);
  assert.throws(() => host.attempts.recordTerminal(attempt.id, { ...fact, responseRaw: fact.responseRaw.replace('"completed"', '"incomplete"') }), /terminal_invalid/);
  assert.throws(() => host.attempts.recordTerminal(attempt.id, { ...fact, resultRaw: '{"summary":"invented"}' }), /result_changed/);
  assert.throws(() => host.attempts.recordTerminal(attempt.id, { ...fact, historyRaw: fact.historyRaw.replace("original", "changed") }), /history_changed/);
  host.attempts.recordTerminal(attempt.id, fact);
  assert.throws(() => host.attempts.stageResult(attempt.id), /result_unverified/, "model completion alone does not prove process stop");
  host.attempts.recordRuntimeStopped(attempt.id, stopped);
  const report = host.attempts.stageResult(attempt.id); host.attempts.ackReport(attempt.id, report.digest, '{"success":true}');
  const before = String(host.db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(attempt.id)!.state_json);
  host.db.close(); const restarted = f.open();
  const changed = JSON.parse(before); changed.terminal.resultRaw = fact.resultRaw.replace("1.0", "1");
  restarted.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(JSON.stringify(changed), attempt.id);
  assert.throws(() => restarted.attempts.assertStoppedReportAcknowledged(attempt.id), /result_changed/);
  assert.equal(restarted.attempts.read(attempt.id)?.terminal?.responseRaw, fact.responseRaw, "verification does not rewrite the original response");
});

test("legacy pure JSON with surrounding ASCII whitespace keeps its original acknowledged bytes", t => {
  const f = disk(t), host = f.open(), attempt = running(host), fact = terminal(' \t\r\n{ "summary":"legacy", "opaque":1.0 }\r\n ');
  host.attempts.recordTerminal(attempt.id, fact); host.attempts.recordRuntimeStopped(attempt.id, stopped);
  const report = host.attempts.stageResult(attempt.id); host.attempts.ackReport(attempt.id, report.digest, '{"success":true}');
  host.db.close(); const restarted = f.open(); restarted.attempts.assertStoppedReportAcknowledged(attempt.id);
  assert.equal(restarted.attempts.read(attempt.id)?.terminal?.resultRaw, fact.resultRaw);
  assert.equal(restarted.attempts.read(attempt.id)?.terminal?.responseRaw, fact.responseRaw);
});

