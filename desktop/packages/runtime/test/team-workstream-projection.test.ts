import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore } from "../src/team/team-context-store";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamBytesDigest, teamHandoffDigest } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { PublicTeamWorkspace } from "../src/team/team-public-workspace";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import type { TeamDispatchTransport } from "../src/team/team-dispatch-protocol";

const runId = "1".repeat(32), parentRunId = "2".repeat(32);
const reply = '旁路答复："CAS" 指比较后交换。\r\n主项目继续运行。';
const numeric = (value: string) => "exact-number:" + value;
const wire = (value: unknown) => JSON.stringify(value).replace(/"exact-number:([0-9]+)"/g, "$1");
const taskId = "4".repeat(32), dispatchId = "7".repeat(32), grantId = "5".repeat(32);

function completedSideRun(): Record<string, unknown> {
  return { id: runId, project_id: "3".repeat(32), session_id: "public-thread", state: "completed", version: 1,
    client_instance_id: "client", workspace_id: "workspace", workspace_epoch: "epoch", worker_epoch: 1,
    input_snapshot_id: "4".repeat(32),
    tasks: [], handoffs: [], parent_run_id: parentRunId, workstream_id: runId, workstream_kind: "intake",
    completion_scope: "turn", assistant_action: "respond", assistant_reply: reply, assistant_reply_digest: teamBytesDigest(reply) };
}

function projectionFixture(t: TestContext, snapshot: Record<string, unknown>, roleResult?: Record<string, unknown>) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-workstream-projection-"));
  const project = join(root, "project"); mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project), accountScope = "a".repeat(64);
  const registration = { accountScope, workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical };
  const handoff = JSON.stringify({ schema_version: 1, project_key: "project", state_epoch: "state", revision: 1,
    project_outcome: { state: "running", summary: "Main project is still running" } });
  const handoffRaw = JSON.stringify({ ...JSON.parse(handoff), payload_digest: teamHandoffDigest(handoff) });
  let allowHandoff = true, handoffReads = 0, reads = 0, executions = 0, submissions = 0;
  const file = { externalWriterCASVerified: false, read: () => {
    assert.equal(allowHandoff, true, "side completion must not read the main HANDOFF"); handoffReads++; return handoffRaw;
  }, compareAndReplace: () => { throw new Error("side completion must not write HANDOFF"); },
  inspectCommit: () => { throw new Error("side completion must not acknowledge HANDOFF"); },
  createIfAbsent: () => { throw new Error("side completion must not create HANDOFF"); } };
  const databasePath = join(root, "journal.sqlite");
  let store: TeamContextStore | undefined;
  const openStore = () => new TeamContextStore(new DatabaseSync(databasePath) as unknown as TeamSqliteDatabase, registration, file);
  store = openStore();
  t.after(() => { store?.close(); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const rollout = join(root, "rollout.jsonl");
  writeFileSync(rollout, JSON.stringify({ type: "session_meta", payload: { id: "public-thread" } }) + "\n"
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn" } }) + "\n");
  const binding: PublicTeamBinding = { requestId: "request", threadId: "public-thread", nativeTurnId: "native-turn", clientTurnId: "side-turn",
    model: "team:1", input: [{ type: "text", text: "Explain CAS" }], ownerScope: { accountScope } as TeamOwnerScopeSnapshot, physical, rolloutPath: rollout };
  const toolsCapabilities = { tools: [] }, capabilitiesDigest = teamBytesDigest(JSON.stringify(toolsCapabilities));
  const dispatchRequest = { protocol_version: numeric("1"), run_id: runId, task_id: taskId, client_instance_id: "client",
    session_id: "public-thread", workspace_epoch: "epoch", run_version: numeric("1"), worker_epoch: numeric("1"),
    task_revision: numeric("1"), role_key: "assistant", model: "physical-model", reasoning_effort: "high",
    bundle_id: "8".repeat(32), bundle_digest: "b".repeat(64), input_snapshot_id: "4".repeat(32),
    config_snapshot_digest: "9".repeat(64), goal_anchor_digest: "a".repeat(64) };
  const dispatchRecord = { ID: dispatchId, TeamID: numeric("1"), RunID: runId, TaskID: taskId, SessionID: "public-thread",
    WorkspaceEpoch: "epoch", RunVersion: numeric("1"), WorkerEpoch: numeric("1"), TaskRevision: numeric("1"), Revision: numeric("1"),
    State: "pending", RequestJSON: wire(dispatchRequest), RequestDigest: "c".repeat(64), ResultJSON: "",
    CreatedAt: numeric("1"), UpdatedAt: numeric("1"), EventSequence: numeric("1") };
  const dispatchPage = { Items: [{ Record: dispatchRecord, Events: [{ ID: numeric("1"), DispatchID: dispatchId,
    Sequence: numeric("1"), State: "pending", Payload: JSON.stringify({ dispatch_id: dispatchId, state: "pending" }),
    Digest: "d".repeat(64), CreatedAt: numeric("1") }] }], Cursor: numeric("1") };
  const transport: TeamControlTransport & TeamDispatchTransport = {
    teamContextCapabilities: async () => ["team-context/v1", "team-dispatch/v1"],
    teamDispatch: async request => ({ status: 200, body: Buffer.from(wire({ success: true,
      data: request.action === "watch" ? dispatchPage : dispatchRecord })) }),
    teamControl: async request => {
    assert.equal(request.runId, runId);
    let data: Record<string, unknown>;
    if (request.action === "run_get") { reads++; data = snapshot; }
    else if (roleResult && request.action === "grant_issue") {
      const body = JSON.parse(Buffer.from(request.body!).toString());
      data = { grant_id: grantId, dispatch_id: dispatchId, token: String(body.grant_token), run_id: runId, task_id: taskId,
        client_instance_id: "client", workspace_id: "workspace", workspace_epoch: "epoch", run_version: "1", worker_epoch: "1",
        role_key: "assistant", model: "physical-model", reasoning_effort: "high", bundle_digest: "b".repeat(64),
        capabilities_digest: capabilitiesDigest, expires_at: String(Math.floor(Date.now() / 1000) + 120), allowed_tools: ["read_file"], write_paths: [] };
    }
    else if (roleResult && request.action === "role_bundle_get") data = { bundle_digest: "b".repeat(64), run_id: runId, task_id: taskId,
      project_id: "3".repeat(32), workspace_epoch: "epoch", input_snapshot_id: "4".repeat(32), input_digest: "a".repeat(64) };
    else if (roleResult && request.action === "role_result") {
      submissions++; const body = JSON.parse(Buffer.from(request.body!).toString());
      assert.equal(body.grant_id, grantId); assert.equal(body.model_step_id, "6".repeat(32)); data = roleResult;
    } else throw new Error("unexpected side completion action: " + request.action);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  } };
  const prepare = () => {
    allowHandoff = true;
    const workspace: PublicTeamWorkspace = { store: store!, file, clientInstanceId: "client", assertWriteOwnership() {}, close() {} };
    const session = new TeamPublicRunSession({ binding, workspace, transport, toolsCapabilities, authGeneration: () => "1", budget: { maxModelSteps: 2, maxCostQuota: 10 },
      assertScope() {}, roleExecutor: { execute: async () => {
        executions++;
        if (!roleResult) throw new Error("side reply must not execute another role");
        return { historyRaw: "[]", modelStepId: "6".repeat(32), result: { summary: "assistant tool result" }, review: false };
      } } });
    const prepared = session.prepare();
    // A public run can bind its source only after the context receipt has been
    // durably accepted. The fixture used to jump straight to runAccepted,
    // which exercised the production guard rather than the workstream
    // projection and made every case fail with team_public_source_context_missing.
    prepared.acceptReceipt!({ project_id: "3".repeat(32), context_receipt_id: "4".repeat(32), snapshot_id: "4".repeat(32),
      context_revision: 1, digest: "a".repeat(64), workspace_epoch: "epoch", history_bytes: 2 });
    prepared.startBody!( { project_id: "3".repeat(32), context_receipt_id: "4".repeat(32), snapshot_id: "4".repeat(32),
      context_revision: 1, digest: "a".repeat(64), workspace_epoch: "epoch", history_bytes: 2 });
    prepared.runAccepted!({ run_id: runId });
    // Context preparation is unchanged; accepted-run projection has no file dependency.
    allowHandoff = false;
    return prepared;
  };
  return { prepare, reopen: () => { store!.close(); store = openStore(); },
    counts: () => ({ handoffReads, reads, executions }), submissions: () => submissions, allowMainHandoff: () => { allowHandoff = true; } };
}

function sseEvents(raw: string): Array<Record<string, any>> {
  return raw.split("\n").filter(line => line.startsWith("data: ")).map(line => JSON.parse(line.slice(6)));
}

test("completed workstream replays its exact durable reply after session and SQLite reopen without main HANDOFF", async t => {
  const fixture = projectionFixture(t, completedSideRun());
  const observe = async () => {
    const prepared = fixture.prepare();
    await prepared.beforeEvents!(runId, new AbortController().signal);
    const projected = prepared.projectEvents!(runId, []);
    assert.equal(projected.terminal, true);
    const events = sseEvents(projected.sse), terminal = events.filter(event => event.type === "response.completed");
    assert.equal(terminal.length, 1);
    assert.equal(terminal[0].response.id, "resp_team_side-turn");
    assert.equal(terminal[0].response.output[0].id, "msg_team_side-turn");
    assert.equal(terminal[0].response.output[0].content[0].text, reply);
    assert.equal(events.find(event => event.type === "response.output_text.delta")?.delta, reply);
    assert.equal(projected.sse.includes("Main project is still running"), false);
    assert.deepEqual(prepared.projectEvents!(runId, []), { sse: "", terminal: true });
    return projected.sse;
  };
  const first = await observe();
  fixture.reopen();
  assert.equal(await observe(), first, "retry preserves the native response/item identity and exact answer bytes");
  assert.deepEqual(fixture.counts(), { handoffReads: 1, reads: 2, executions: 0 });
});

for (const [name, change] of [
  ["changed reply bytes", { assistant_reply: reply + "!" }],
  ["wrong digest", { assistant_reply_digest: "f".repeat(64) }],
  ["non-text reply", { assistant_reply: { text: reply } }],
  ["missing scope", { completion_scope: undefined }],
  ["project scope", { completion_scope: "project" }],
  ["missing workstream", { workstream_id: undefined }],
  ["self parent", { parent_run_id: runId }],
  ["unfinished action", { assistant_action: "continue" }],
] as const) test("workstream completion rejects " + name + " without falling back to main HANDOFF", async t => {
  const fixture = projectionFixture(t, { ...completedSideRun(), ...change });
  const prepared = fixture.prepare();
  await assert.rejects(prepared.beforeEvents!(runId, new AbortController().signal), /team_(workstream_reply_invalid|id_invalid)/);
  const projection = prepared.projectEvents!(runId, []);
  assert.equal(projection.terminal, false);
  assert.equal(projection.sse.includes("response.completed"), false);
  assert.deepEqual(fixture.counts(), { handoffReads: 1, reads: 1, executions: 0 });
});

test("awaiting assistant side work remains nonterminal and does not publish a promised result", async t => {
  const snapshot = { ...completedSideRun(), state: "awaiting_assistant", completion_scope: undefined, assistant_action: "continue" };
  const fixture = projectionFixture(t, snapshot), prepared = fixture.prepare();
  await prepared.beforeEvents!(runId, new AbortController().signal);
  const projected = prepared.projectEvents!(runId, [{ kind: "intent.classified" }]);
  assert.equal(projected.terminal, false);
  assert.equal(projected.sse.includes("response.completed"), false);
  assert.equal(projected.sse.includes(reply), false);
  assert.deepEqual(fixture.counts(), { handoffReads: 1, reads: 1, executions: 0 });
});

for (const state of ["completed", "running", "awaiting_user", "awaiting_assistant", "needs_rebase"]) test("assistant role result " + state + " waits for the durable run snapshot without HANDOFF commits", async t => {
  const snapshot = { ...completedSideRun(), state: "running", completion_scope: undefined, assistant_action: "continue",
    tasks: [{ id: taskId, state: "ready", version: 1, role_key: "assistant", has_role_bundle: true, bundle_digest: "b".repeat(64) }] };
  const accepted = { kind: "assistant_reply", ...(state === "completed" ? { completion_scope: "turn" } : {}), state,
    assistant_reply: "Submission response is not the snapshot", assistant_action: state === "completed" ? "respond" : state === "awaiting_user" ? "clarify" : "continue" };
  const fixture = projectionFixture(t, snapshot, accepted), prepared = fixture.prepare();
  await prepared.beforeEvents!(runId, new AbortController().signal);
  const first = prepared.projectEvents!(runId, []);
  assert.equal(first.terminal, false);
  assert.equal(first.sse.includes("Submission response"), false);
  assert.equal(fixture.submissions(), 1);
  if (state !== "completed") {
    Object.assign(snapshot, { state, tasks: [], assistant_action: accepted.assistant_action });
    await prepared.beforeEvents!(runId, new AbortController().signal);
    const waiting = prepared.projectEvents!(runId, []);
    assert.equal(waiting.terminal, false);
    assert.equal(waiting.sse.includes("response.completed"), false);
    assert.equal(waiting.sse.includes(reply), false);
  }
  Object.assign(snapshot, completedSideRun());
  await prepared.beforeEvents!(runId, new AbortController().signal);
  const terminal = sseEvents(prepared.projectEvents!(runId, []).sse).find(event => event.type === "response.completed");
  assert.equal(terminal!.response.output[0].content[0].text, reply);
  assert.deepEqual(fixture.counts(), { handoffReads: 1, reads: state === "completed" ? 2 : 3, executions: 1 });
  assert.equal(fixture.submissions(), 1);
});

test("historical project completion retains the existing HANDOFF outcome projection", async t => {
  const fixture = projectionFixture(t, { id: runId, session_id: "public-thread", state: "completed", tasks: [], handoffs: [] });
  const prepared = fixture.prepare();
  await prepared.beforeEvents!(runId, new AbortController().signal);
  fixture.allowMainHandoff();
  const projected = prepared.projectEvents!(runId, []);
  const terminal = sseEvents(projected.sse).find(event => event.type === "response.completed");
  assert.deepEqual(JSON.parse(terminal!.response.output[0].content[0].text), { state: "running", summary: "Main project is still running" });
  assert.deepEqual(fixture.counts(), { handoffReads: 2, reads: 1, executions: 0 });
});
