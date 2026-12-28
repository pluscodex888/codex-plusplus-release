import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { prepareTeamDecompositionBaseline, TeamDecompositionPolicy, TEAM_DECOMPOSITION_TOOL } from "../src/team/team-decomposition-baseline";
import { TeamOwnedTools, TEAM_OWNED_VERIFIED_TOOLS } from "../src/team/team-owned-tools";
import { parseTeamJSON } from "../src/team/team-context-protocol";
import type { TeamModelGrant } from "../src/team/team-owned-provider";
import type { TeamToolAuthority } from "../src/team/team-pre-tool-gate";

const vectors = JSON.parse(readFileSync(new URL("./fixtures/team-decomposition-prepare-v1.json", import.meta.url), "utf8"));
const project = vectors[0].request.candidate.project_id;
const grant: TeamModelGrant = { run_id: "run", task_id: "task", grant_id: "grant", grant_token: "fixture-only",
  client_instance_id: "client", model: "model", reasoning_effort: "xhigh", bundle_digest: "a".repeat(64) };
const bundle = { schema_version: 1, run_id: "run", task_id: "task", project_id: project,
  role_snapshot: { role_key: "technical_expert" }, purpose: "initial_decomposition", activity_kind: "draft",
  write_paths: [], allowed_tools: ["prepare_decomposition_baseline"], remaining_model_steps: 2 };

test("decomposition uses shared typed-DTo vectors and preserves original arguments", () => {
  for (const vector of vectors) {
    const before = JSON.stringify(vector.request);
    assert.deepEqual(prepareTeamDecompositionBaseline(vector.request, project), vector.result, vector.name);
    assert.equal(JSON.stringify(vector.request), before);
  }
  assert.notEqual(vectors[0].result.decomposition_baseline.digest, vectors[2].result.decomposition_baseline.digest, "null and [] are different typed inputs");
});

test("decomposition rejects malformed or untrusted candidates", async t => {
  const changes: Record<string, (r: any) => void> = {
    "foreign project": r => { r.candidate.project_id = "foreign"; },
    "confirmed model claim": r => { r.candidate.state = "confirmed"; },
    "already signed": r => { r.candidate.digest = "a".repeat(64); },
    "unknown root": r => { r.extra = true; },
    "unknown candidate": r => { r.candidate.extra = true; },
    "unknown nested": r => { r.candidate.tasks[0].extra = true; },
    "missing typed field": r => { delete r.candidate.risks; },
    "null scalar": r => { r.candidate.budget_estimate = null; },
    "wrong slice": r => { r.candidate.tasks[0].dependencies = [1]; },
    "no task": r => { r.candidate.tasks = []; },
    "unsafe integer": r => { r.candidate.revision = Number.MAX_SAFE_INTEGER + 1; },
    "invalid Unicode": r => { r.candidate.next_action = "\uD800"; },
    "byte budget": r => { r.candidate.next_action = "黄".repeat(700000); },
  };
  for (const [name, change] of Object.entries(changes)) await t.test(name, () => {
    const input = structuredClone(vectors[0].request); change(input);
    assert.throws(() => prepareTeamDecompositionBaseline(input, project));
  });
  assert.throws(() => prepareTeamDecompositionBaseline(parseTeamJSON('{"candidate":{},"candidate":{}}'), project));
});

test("decomposition policy is limited to the frozen expert initial task", async t => {
  assert.ok(new TeamDecompositionPolicy(bundle, grant, project));
  assert.ok(new TeamDecompositionPolicy({ ...bundle, write_paths: null }, grant, project));
  const variants = {
    run: { run_id: "other" }, task: { task_id: "other" }, project: { project_id: "other" },
    role: { role_snapshot: { role_key: "assistant" } }, purpose: { purpose: "goal_patrol" },
    activity: { activity_kind: "implementation" }, writes: { write_paths: ["src"] },
    capability: { allowed_tools: [] }, budget: { remaining_model_steps: 1 },
  };
  for (const [name, patch] of Object.entries(variants)) await t.test(name, () => {
    assert.throws(() => new TeamDecompositionPolicy({ ...bundle, ...patch }, grant, project));
  });
});

test("owned handler exposes deterministic read-only tool without shell, files or fabricated evidence", async () => {
  assert.ok(TEAM_OWNED_VERIFIED_TOOLS.includes(TEAM_DECOMPOSITION_TOOL));
  const authority: TeamToolAuthority = { ownerScope: "owner", authGeneration: "generation", executionId: "run", workspaceEpoch: "epoch", grantId: "grant",
    grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000, frozen: false,
    allowedTools: ["prepare_decomposition_baseline"], allowedEffects: ["read"], canonicalWriteRoots: [], allowedProcessHandles: [],
    executionBoundaryVerified: true, stdinBoundaryVerified: false };
  let runtimeCalls = 0;
  const handlers = new TeamOwnedTools("D:/team-scratch", () => authority, () => { runtimeCalls++; throw Error("runtime forbidden"); },
    new AbortController().signal, process.execPath, undefined, undefined,
    { physical: {} as any, proofDirectory: "D:/team-scratch", assertReplyBudget() {}, decompositionPolicy: new TeamDecompositionPolicy(bundle, grant, project) });
  const call = { threadId: "thread", turnId: "turn", callId: "call", tool: "prepare_decomposition_baseline", args: structuredClone(vectors[0].request) };
  const operation = handlers.operation(call, "operation");
  assert.equal(operation.effect, "read"); assert.deepEqual(operation.canonicalPaths, []);
  const reply = await handlers.execute(call);
  assert.deepEqual(Object.keys(reply).sort(), ["contentItems", "success"]);
  assert.equal(reply.success, true); assert.equal(reply.contentItems.length, 1);
  const item = reply.contentItems[0] as { type: string; text: string };
  assert.equal(item.type, "inputText"); assert.deepEqual(JSON.parse(item.text), vectors[0].result);
  assert.equal(runtimeCalls, 0); assert.equal(reply.artifacts, undefined); assert.equal(reply.exit_code, undefined);
  authority.frozen = true; await assert.rejects(handlers.execute(call), /grant_expired/);
  const ordinary = new TeamOwnedTools("D:/team-scratch", () => authority, () => { throw Error("runtime forbidden"); }, new AbortController().signal, process.execPath);
  assert.throws(() => ordinary.operation(call, "operation"), /decomposition_prepare_unavailable/);
});
