import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { teamImageSelfCapabilitiesForWorker } from "../src/team/team-image-self-capability";
import { teamOwnedToolsForWorker } from "../src/team/team-owned-tools";
import { TEAM_IMAGE_VERIFICATION_TOOL } from "../src/team/team-native-image-verification";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";
import { TeamPublicBindingRegistry } from "../src/team/team-public-binding";
import { TeamPublicWorkspaceRegistry, type InitialTeamHandoffFile } from "../src/team/team-public-workspace";
import { teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "../src/team/codex-team-agent-adapter";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES } from "../src/team/public-team-turn-adapter";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

const selfWorker = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
const reviewWorker = "D:\\team-scratch\\pc-image-verification-20261001\\verify-worker.exe";
const descriptor = { schema: "team-image-self-verification/v1", admission: "team-image-self-admission/v1",
  read_only: true, max_spec_bytes: 65536, max_result_bytes: 262144 };

test("self descriptor requires both a connected tool and the actual self Worker probe", () => {
  const connected = teamOwnedToolsForWorker(selfWorker);
  assert.deepEqual(teamImageSelfCapabilitiesForWorker(selfWorker, connected), { image_self_verification: descriptor });
  assert.deepEqual(teamImageSelfCapabilitiesForWorker(selfWorker, []), {});
  assert.deepEqual(teamImageSelfCapabilitiesForWorker(undefined, connected), {});
  assert.deepEqual(teamImageSelfCapabilitiesForWorker("relative-worker.exe", connected), {});
  const legacy = teamOwnedToolsForWorker(reviewWorker);
  assert.deepEqual(legacy.find(tool => tool.logicalName === "verify_image_assets"), TEAM_IMAGE_VERIFICATION_TOOL);
  assert.deepEqual(teamImageSelfCapabilitiesForWorker(reviewWorker, legacy), {});
});

function fixture(t: TestContext, worker: string, enabled = true) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "self-capability-")), project = join(root, "project"); mkdirSync(project);
  const scope = { accountScope: "a".repeat(64), generation: 1 } as TeamOwnerScopeSnapshot;
  const rollout = join(root, "rollout.jsonl");
  writeFileSync(rollout, JSON.stringify({ type: "session_meta", payload: { id: "thread", cwd: project } }) + "\n"
    + '{"type":"response_item","payload":{"type":"message","role":"assistant","content":"prior context","fraction":1.25}}\n'
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn" } }) + "\n");
  const assertScope = (value: TeamOwnerScopeSnapshot) => assert.equal(value, scope), identity = {};
  const bindings = new TeamPublicBindingRegistry({ nativeHome: root,
    currentBridge: () => ({ identity, scope: async () => scope, assertScope }), resolveRollout: async () => rollout });
  bindings.capture({ requestId: "request", threadId: "thread", model: "team:1", input: [{ type: "text", text: "Check the image" }] });
  bindings.acceptStarted("thread", "request", "native-turn");
  let raw: string | null = null;
  const file: InitialTeamHandoffFile = { externalWriterCASVerified: true, read: () => raw,
    createIfAbsent: (_id, next) => { if (raw !== null) return "conflict"; raw = next; return "applied"; },
    compareAndReplace: () => "unknown", inspectCommit: () => "durably_applied" };
  const registries: TeamPublicWorkspaceRegistry[] = [], metrics = { workerReads: 0, network: 0 };
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => {
    metrics.network++; throw Error("this context fixture does not execute a model or contact a server");
  } };
  const runtime = new TeamPublicRuntime({ bindings, localAppData: root, openDatabase, assertScope,
    workerExecutable: () => { metrics.workerReads++; return worker; }, ownedExecutable: () => "unused-model-worker", nodeExecutable: () => process.execPath,
    createWorkspaceRegistry: () => { const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope: scope.accountScope, openDatabase, createFile: () => file }); registries.push(registry); return registry; },
    transport: () => transport, forward: async () => { throw Error("no model request expected"); },
    readCapabilities: async () => ({ status: 200, body: JSON.stringify({ success: true, data: { execution_enabled: false, context_execution: { protocol: "team-context/v1", enabled },
      default_budget: { configured: true, source: "server_default", policy_version: "b".repeat(64), max_model_steps: 1, max_cost_quota: 1 } } }) }) });
  t.after(() => { for (const registry of registries) registry.close(); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { runtime, scope, root, metrics, registries,
    prepare: () => runtime.prepare({ ownerScope: scope, request: { model: "team:1" }, headers: { "x-codex-thread-id": "thread" }, rawBody: "{}", compact: false, signal: new AbortController().signal }) };
}

test("real public runtime freezes the self descriptor and digest in adopt and side project_context", async t => {
  const f = fixture(t, selfWorker), prepared = await f.prepare();
  assert.equal(prepared.context.action, "project_adopt");
  const raw = Buffer.from(prepared.context.body!).toString(), parsed = validateTeamContext(raw, "adopt"), envelope = parsed.envelope;
  const capabilities = envelope.tools_capabilities as Record<string, unknown>;
  assert.deepEqual(capabilities.image_self_verification, descriptor);
  assert.equal(envelope.capabilities_digest, teamBytesDigest(canonicalJSON(capabilities)));
  assert.match(parsed.originalHistoryJson, /1\.25/);
  const receipt = { project_id: "b".repeat(32), context_receipt_id: "c".repeat(32), snapshot_id: "c".repeat(32), context_revision: 1,
    digest: parsed.digest, workspace_epoch: envelope.workspace_epoch, history_bytes: Buffer.byteLength(parsed.originalHistoryJson) };
  prepared.acceptReceipt!(receipt); prepared.runAccepted!({ run_id: "e".repeat(32) });
  const db = new DatabaseSync(teamContextPaths(f.root, f.scope.accountScope, String(envelope.workspace_id)).databasePath);
  try { const saved = db.prepare("SELECT raw_body,state FROM team_context_submissions WHERE idempotency_key=?").get(String(envelope.idempotency_key))!;
    assert.equal(saved.state, "accepted"); assert.equal(saved.raw_body, raw);
  } finally { db.close(); }
  const side = await f.runtime.prepareSideTurn({ ownerScope: f.scope, threadId: "thread", parentRunId: "e".repeat(32), messageId: "side-message",
    input: [{ type: "text", text: "Explain that self check" }], signal: new AbortController().signal });
  assert.equal(side.context.action, "project_context");
  const sideEnvelope = validateTeamContext(Buffer.from(side.context.body!).toString(), "submit").envelope;
  assert.equal(canonicalJSON(sideEnvelope.tools_capabilities), canonicalJSON(capabilities));
  assert.equal(sideEnvelope.capabilities_digest, envelope.capabilities_digest);
  assert.equal(f.metrics.network, 0, "only context construction and local receipt persistence are under test");
});

test("legacy review Worker keeps the original public capability JSON and tool schema", async t => {
  const f = fixture(t, reviewWorker), prepared = await f.prepare();
  const capabilities = validateTeamContext(Buffer.from(prepared.context.body!).toString(), "adopt").envelope.tools_capabilities;
  const old = { protocol: "team-context/v1", tools: teamOwnedToolsForWorker(reviewWorker).map(tool => tool.logicalName),
    runtime_fingerprint: WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId, pre_tool_gate: "dynamic-dispatch/v1", sandbox: "windows-unelevated/v1", history_mode: "full" };
  assert.equal(JSON.stringify(capabilities), JSON.stringify(old));
  assert.equal((capabilities as any).image_self_verification, undefined);
});

test("server-disabled and default client team gate still prevent self capability intake", async t => {
  const f = fixture(t, selfWorker, false);
  await assert.rejects(f.prepare(), /team_server_budget_unavailable/);
  assert.equal(f.registries.length, 0); assert.equal(f.metrics.workerReads, 0); assert.equal(f.metrics.network, 0);
  const adapter = new PublicTeamTurnAdapter({ requiredCapabilities: () => REQUIRED_TEAM_CAPABILITIES,
    transport: () => { assert.fail("disabled gate must not contact a server"); }, prepare: () => { assert.fail("disabled gate must not prepare or probe"); } });
  const response = await adapter.handle({ request: { model: "team:1" }, rawBody: "{}", compact: false, signal: new AbortController().signal });
  assert.equal(response!.status, 503); assert.equal((await response!.json()).error.code, "team_runtime_capabilities_missing");
});
