import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicWorkspaceRegistry, type InitialTeamHandoffFile } from "../src/team/team-public-workspace";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES } from "../src/team/public-team-turn-adapter";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { validateTeamContext } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

// The transport repeats the actual GetTeamRun / planner event contract. The
// public adapter, projection, SQLite source journal and logical locks are real.
for (const outcome of ["planner_unknown", "planner_rejected", "canceled", "failed"] as const) {
  test("public observation closes while preserving the durable boundary: " + outcome, async t => {
    const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
    const root = mkdtempSync(join(temp, "paused-observer-")), cwd = join(root, "project"); mkdirSync(cwd);
    // Keep test artifacts under the current no-cleanup instruction.
    const physical = resolvePhysicalWorkspace(cwd), accountScope = "a".repeat(64);
    const openDatabase = (file: string) => new DatabaseSync(file) as unknown as TeamSqliteDatabase;
    let raw: string | null = null; const proofs = new Set<string>();
    const file: InitialTeamHandoffFile = { externalWriterCASVerified: true, read: () => raw,
      createIfAbsent: (id, next) => { if (raw !== null) return "conflict"; raw = next; proofs.add(id); return "applied"; },
      compareAndReplace: () => { throw Error("No HANDOFF write allowed"); }, inspectCommit: id => proofs.has(id) ? "durably_applied" : "not_started" };
    const registry = new TeamPublicWorkspaceRegistry({localAppData: root, accountScope, openDatabase, createFile: () => file});
    let registryClosed = false; t.after(() => { if (!registryClosed) registry.close(); });
    const workspace = registry.open(physical, "turn", () => {}), close = workspace.close, closeFacts: boolean[] = [];
    workspace.close = reconciled => { closeFacts.push(reconciled); close(reconciled); };
    const rollout = join(root, "rollout.jsonl");
    writeFileSync(rollout, JSON.stringify({type: "session_meta", payload: {id: "thread"}}) + "\n"
      + JSON.stringify({type: "event_msg", payload: {type: "task_started", turn_id: "native-turn"}}) + "\n");
    const scope = {accountScope} as TeamOwnerScopeSnapshot;
    const binding: PublicTeamBinding = {requestId: "rpc", threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "turn",
      model: "team:1", input: [{type: "text", text: "read project"}], ownerScope: scope, physical, rolloutPath: rollout};
    const paused = outcome.startsWith("planner_"), state = paused ? "paused" : outcome;
    const runId = "1".repeat(32), projectId = "2".repeat(32), receiptId = "3".repeat(32), attemptId = "4".repeat(32);
    const run = {id: runId, project_id: projectId, session_id: "thread", version: 1, worker_epoch: 1, state,
      tasks: [], handoffs: [], budget: {max_model_steps: 12, started_model_steps: 1, reserved_quota: paused ? 500 : 0, settled_quota: 500}};
    const event = outcome === "planner_unknown"
      ? {sequence: 1, kind: "planner.finished", payload: {attempt_id: attemptId, state: "unknown", actual_quota: 500}}
      : outcome === "planner_rejected" ? {sequence: 1, kind: "planner.rejected", payload: {attempt_id: attemptId, code: "team_planner_invalid", next_action: "review_planner_result"}}
      : {sequence: 1, kind: "run." + state, payload: {}};
    const originalRun = JSON.stringify(run), calls: string[] = [];
    const transport: TeamControlTransport = {teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
      calls.push(request.action); let data: unknown;
      if (request.action === "project_adopt") {
        const parsed = validateTeamContext(Buffer.from(request.body!).toString(), "adopt");
        data = {project_id: projectId, context_receipt_id: receiptId, snapshot_id: receiptId, context_revision: 1,
          digest: parsed.digest, workspace_epoch: workspace.store.registration.workspaceEpoch, history_bytes: 2};
      } else if (request.action === "run_start") data = {run_id: runId};
      else if (request.action === "run_get") data = run;
      else if (request.action === "run_events") data = {events: [event], cursor: 1};
      else throw Error("No resume, reconcile, grant or mutation allowed: " + request.action);
      return {status: 200, body: Buffer.from(JSON.stringify({success: true, data}))};
    }};
    const session = new TeamPublicRunSession({binding, workspace, transport, toolsCapabilities: {}, budget: {maxModelSteps: 12, maxCostQuota: 10000},
      assertScope() {}, roleExecutor: {execute: async () => { throw Error("No model/tool execution allowed"); }}});
    const adapter = new PublicTeamTurnAdapter({requiredCapabilities: () => Object.fromEntries(Object.keys(REQUIRED_TEAM_CAPABILITIES).map(key => [key, true])) as never,
      ownerScope: async () => scope, assertOwnerScope() {}, transport: () => transport, prepare: async () => session.prepare()});
    const abort = new AbortController(), timeout = setTimeout(() => abort.abort(Error("Observation did not close")), 2000);
    try {
      const response = await adapter.handle({request: {model: "team:1", stream: true}, rawBody: "{}", signal: abort.signal, compact: false});
      assert.equal(response!.status, 200); const sse = await response!.text();
      assert.equal(abort.signal.aborted, false); assert.equal((sse.match(/event: response.failed/g) ?? []).length, 1);
      assert.equal(sse.includes("event: response.completed"), false); assert.ok(sse.includes("team_run_" + state));
      assert.ok(sse.includes(event.kind)); assert.deepEqual(closeFacts, [!paused]);
      assert.deepEqual(calls, ["project_adopt", "run_start", "run_get", "run_events"]); assert.equal(JSON.stringify(run), originalRun);
      await session.advance(runId, abort.signal); assert.equal(calls.length, 4, "Closed observation never restarts work");
    } finally { clearTimeout(timeout); }
    registry.close(); registryClosed = true;
    const reopened = new TeamPublicWorkspaceRegistry({localAppData: root, accountScope, openDatabase, createFile: () => file});
    try {
      if (paused) assert.throws(() => reopened.open(physical, "next-turn", () => {}), /recovery|owner/);
      else reopened.open(physical, "next-turn", () => {}).close(true);
    } finally { reopened.close(); }
  });
}
