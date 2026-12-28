import test from "node:test";
import assert from "node:assert/strict";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
const runId = "a".repeat(32), taskId = "b".repeat(32);

function fixture() {
  const run = { id: runId, session_id: "session", client_instance_id: "client", workspace_id: "workspace", workspace_epoch: "epoch",
    version: 3, worker_epoch: 2, state: "running", tasks: [{ id: taskId, state: "running", version: 4, role_key: "main_program" }] };
  const original = { seed: { runId, taskId, runVersion: 3, workerEpoch: 2 }, scope: { workspaceId: "workspace", workspaceEpoch: "epoch" } };
  let localReject = false, reads = 0, executions = 0, forwarded = 0;
  const response = { value: run }, observed: unknown[] = [];
  const executor = new TeamOwnedRoleExecutor({ assertScope() {}, binding: { threadId: "session", ownerScope: { generation: 1 } },
    workspace: { clientInstanceId: "client", assertWriteOwnership() {}, store: { roleExecutionJournal: () => ({ attempts: {
      assertBudgetResumeStopped: () => { if (localReject) throw Error("team_role_attempt_budget_resume_unverified"); return original; } } }) } },
    transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => { reads++; return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: response.value })) }; } },
    forward: async () => { forwarded++; throw Error("remote forbidden"); } } as never);
  // Isolate the public entry's read/admission boundary; SQLite and provider
  // transaction/forward barriers are exercised by their own real fixtures.
  (executor as any).executeRole = async (input: unknown, recovery: unknown) => { executions++; observed.push(input, recovery); return { result: "fixture" }; };
  const input = { run: { id: runId }, task: { id: taskId, version: 1 }, bundle: {}, grant: {}, historyRaw: "[]", signal: new AbortController().signal };
  const recovery = { attemptId: "attempt", rejectionEventId: 42, targetRemainingModelSteps: 2 };
  return { executor, input, recovery, response, observed, rejectLocal: () => { localReject = true; }, counts: () => ({ reads, executions, forwarded }) };
}
test("budget resume entry uses fresh server task revision under the original owner and run", async () => {
  const f = fixture(); await f.executor.resumeBudget(f.input, f.recovery);
  assert.equal((f.observed[0] as any).task.version, 4); assert.equal((f.observed[0] as any).run.id, runId);
  assert.deepEqual(f.observed[1], f.recovery); assert.deepEqual(f.counts(), { reads: 1, executions: 1, forwarded: 0 });
});
test("budget resume entry refuses ordinary unknown before I/O and terminal or changed scope before native dispatch", async () => {
  const missing = fixture(); missing.rejectLocal(); await assert.rejects(missing.executor.resumeBudget(missing.input, missing.recovery), /unverified/);
  assert.deepEqual(missing.counts(), { reads: 0, executions: 0, forwarded: 0 });
  for (const change of [{ state: "completed" }, { state: "canceled" }, { workspace_epoch: "other" }, { session_id: "other" }, { worker_epoch: 9 }]) {
    const f = fixture(); Object.assign(f.response.value, change); await assert.rejects(f.executor.resumeBudget(f.input, f.recovery), /scope_changed/);
    assert.deepEqual(f.counts(), { reads: 1, executions: 0, forwarded: 0 });
  }
  const canceled = fixture(), abort = new AbortController(); abort.abort(Error("canceled"));
  await assert.rejects(canceled.executor.resumeBudget({ ...canceled.input, signal: abort.signal }, canceled.recovery), /canceled/);
  assert.deepEqual(canceled.counts(), { reads: 0, executions: 0, forwarded: 0 });
});
