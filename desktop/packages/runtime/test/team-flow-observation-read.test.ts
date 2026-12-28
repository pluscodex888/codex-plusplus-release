import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { readTeamFlowObservations, type TeamFlowObservationReadPorts } from "../src/team/team-flow-observation-read";
import { TEAM_FLOW_OBSERVATIONS_READ } from "../src/team/team-flow-observation-contract";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";

const scope: TeamOwnerScopeSnapshot = { accountScope: "a".repeat(64), generation: 1,
  owner: { authority: "https://fixture.invalid", answerUserId: "answer-owner", relayUserId: "42" } };
const item = () => ({ checkId: "c".repeat(64), state: "unknown", stepId: "d".repeat(32), requestDigest: "e".repeat(64),
  claimDeadlineAtMs: 1_799_999_000_000, reason: "original_model_send_outcome_unknown", resumeCondition: "private producer text" });
function ports(rows: unknown = [{ runId: "b".repeat(32), items: [item()] }]): TeamFlowObservationReadPorts {
  return { ownerScope: async signal => { assert.equal(signal.aborted, false); return scope; },
    assertScope: actual => assert.equal(actual, scope),
    readExisting: (actual, thread) => { assert.equal(actual, scope); assert.equal(thread, "thread"); return rows; } };
}
test("existing diagnostics preserve original identity and deadline without exposing private fields", async () => {
  const privateMarker = "SECRET-token-or-body";
  const source = [{ runId: "b".repeat(32), lastError: "https://provider.invalid/" + privateMarker, token: privateMarker,
    grant: { token: privateMarker }, body: privateMarker, items: [{ ...item(), grantToken: privateMarker, body: privateMarker }] }];
  const raw = JSON.stringify(source);
  const result = await readTeamFlowObservations(ports(source), { threadId: "thread" }, () => true);
  assert.equal(result.schema, "team-flow-observations/v1"); assert.equal(result.authorization, "none");
  assert.equal(result.source, "existing_runtime"); assert.equal(result.truncated, false);
  assert.equal(result.runs[0].items[0].claimDeadlineAtMs, item().claimDeadlineAtMs);
  assert.equal(result.runs[0].items[0].stepId, item().stepId);
  assert.equal(result.runs[0].items[0].requestDigest, item().requestDigest);
  assert.equal(result.runs[0].items[0].resumeCondition, "reconcile_original_model_facts_without_resend");
  assert.equal(result.runs[0].lastError, "team_flow_observation_unavailable");
  assert.equal(JSON.stringify(result).includes(privateMarker), false);
  assert.equal(JSON.stringify(result).includes("private producer text"), false);
  assert.equal(JSON.stringify(source), raw); assert.ok(result.observedAtMs > 0);
});
test("deferred original claim has no invented step or deadline", async () => {
  const result = await readTeamFlowObservations(ports([{ items: [{ ...item(), state: "deferred", stepId: "", claimDeadlineAtMs: null,
    reason: "claim_query_budget_exhausted" }] }]), { threadId: "thread" }, () => true);
  assert.equal(result.runs[0].items[0].stepId, ""); assert.equal(result.runs[0].items[0].claimDeadlineAtMs, null);
  assert.equal(result.runs[0].items[0].resumeCondition, "reconcile_original_claim_before_explicit_resume");
});
for (const request of [null, [], {}, { threadId: "thread", runId: "b".repeat(32) }, { threadId: "other/path" }, { threadId: "" }]) {
  test("malformed or caller-selected scope is rejected before owner lookup: " + JSON.stringify(request), async () => {
    const p = ports(); p.ownerScope = () => { throw Error("must_not_lookup"); };
    await assert.rejects(readTeamFlowObservations(p, request, () => true), /team_flow_observation_/);
  });
}
test("untrusted or wrong visible view never looks up identity or reads runtime", async () => {
  const p = ports(); p.ownerScope = () => { throw Error("must_not_lookup"); };
  await assert.rejects(readTeamFlowObservations(p, { threadId: "thread" }, () => false), /view_changed/);
});
test("navigation during owner resolution prevents runtime read", async () => {
  let current = true, reads = 0; const p = ports();
  p.ownerScope = async () => { current = false; return scope; }; p.readExisting = () => { reads++; return []; };
  await assert.rejects(readTeamFlowObservations(p, { threadId: "thread" }, () => current), /view_changed/);
  assert.equal(reads, 0);
});
test("stale owner before read and after read never returns another account diagnostics", async () => {
  for (const failAt of [1, 2]) {
    let calls = 0, reads = 0; const p = ports();
    p.assertScope = () => { if (++calls === failAt) throw Error("team_owner_scope_stale"); };
    p.readExisting = () => { reads++; return []; };
    await assert.rejects(readTeamFlowObservations(p, { threadId: "thread" }, () => true), /owner_scope_stale/);
    assert.equal(reads, failAt - 1);
  }
});
test("view change during synchronous read drops the response", async () => {
  let current = true; const p = ports(); p.readExisting = () => { current = false; return []; };
  await assert.rejects(readTeamFlowObservations(p, { threadId: "thread" }, () => current), /view_changed/);
});
test("identity deadline returns without waiting for a late reply and never reads afterward", async () => {
  const abort = new AbortController(); let resolve!: (scope: TeamOwnerScopeSnapshot) => void, reads = 0;
  const p = ports(); p.ownerScope = () => new Promise(done => { resolve = done; }); p.readExisting = () => { reads++; return []; };
  const pending = readTeamFlowObservations(p, { threadId: "thread" }, () => true, abort.signal);
  abort.abort(); await assert.rejects(pending, /timeout/); resolve(scope); await Promise.resolve();
  assert.equal(reads, 0);
});
test("total item and run projections are bounded with explicit truncation", async () => {
  const rows = Array.from({ length: 102 }, () => ({ items: Array.from({ length: 3 }, item) }));
  const result = await readTeamFlowObservations(ports(rows), { threadId: "thread" }, () => true);
  assert.equal(result.runs.length, 100); assert.equal(result.runs.reduce((n, r) => n + r.items.length, 0), 100);
  assert.equal(result.truncated, true);
});
test("malformed identity or deadline fails closed and raw reason is not returned", async () => {
  for (const override of [{ checkId: "wrong" }, { stepId: "token" }, { requestDigest: "body" }, { state: "completed" },
    { claimDeadlineAtMs: 0 }, { claimDeadlineAtMs: NaN }]) {
    await assert.rejects(readTeamFlowObservations(ports([{ items: [{ ...item(), ...override }] }]), { threadId: "thread" }, () => true), /invalid/);
  }
  const result = await readTeamFlowObservations(ports([{ items: [{ ...item(), reason: "Bearer private" }] }]), { threadId: "thread" }, () => true);
  assert.equal(result.runs[0].items[0].reason, "team_flow_observation_unavailable");
});
test("production handler reads only the existing instance and binds trusted renderer, exact visible thread and current bridge", () => {
  const main = readFileSync("packages/runtime/src/main.ts", "utf8");
  const start = main.indexOf("ipcMain.handle(TEAM_FLOW_OBSERVATIONS_READ,");
  assert.ok(start > 0); const handler = main.slice(start, main.indexOf("ipcMain.handle(TEAM_SIDE_HISTORY_READ,", start));
  assert.match(handler, /const runtime = publicTeamRuntime;/); assert.match(handler, /if \(!runtime\) return null/);
  assert.doesNotMatch(handler, /currentPublicTeamRuntime\s*\(|new TeamPublicRuntime|\.prepare\s*\(|\.open\s*\(/);
  for (const required of ["teamSideHistoryBindingFor(event)", "event.sender.isDestroyed()", "officialVisibleThreadIDByWebContents.get(event.sender.id) === frozen.threadId",
    "composerModelSelectionScope() === sourceIdentity", "currentTeamBridgeClient() === client", "publicTeamRuntime === runtime",
    "client.isTeamAccountScopeCurrent?.(scope)", "runtime.flowObservations(scope, thread)", "client.teamAccountScope(signal)"]) assert.ok(handler.includes(required), required);
  const binding = main.slice(main.indexOf("function teamSideHistoryBindingFor("), start);
  for (const required of ["event.senderFrame !== event.sender.mainFrame", "app://-/", "BrowserWindow.fromWebContents(event.sender)",
    "selection?.mode !== \"exact\"", "currentTeamActiveSourceGuard().isActive()"]) assert.ok(binding.includes(required), required);
  assert.equal(TEAM_FLOW_OBSERVATIONS_READ, "codexpp:team-flow-observations-read-v1");
});
