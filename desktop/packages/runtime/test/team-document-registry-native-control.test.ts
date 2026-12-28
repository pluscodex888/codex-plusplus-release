import assert from "node:assert/strict";
import test from "node:test";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicBindingRegistry } from "../src/team/team-public-binding";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { WindowsNativeTeamHandoffFile } from "../src/team/team-native-handoff-file";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES } from "../src/team/public-team-turn-adapter";
import { installTeamNativeConnectionFence } from "../src/team/team-native-connection-fence";
import { captureTeamNativeRuntimeProof, preparedTeamRuntimeCapabilities } from "../src/team/team-runtime-capabilities";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

// Explicitly scoped integration: real public team intake, automatic server
// planner and native role execution. Model text, authenticated login, the
// accepted desktop turn event and capability negotiation are fixtures; this
// is not an installed Electron injection or external-model quality test.
test("public registry intake writes a real specification and continues through the automatic planner", {
  skip: !process.env.TEAM_DOCUMENT_REGISTRY_CONTROL_READY, timeout: 90000,
}, async t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const readyPath = resolve(process.env.TEAM_DOCUMENT_REGISTRY_CONTROL_READY!); assert.match(readyPath, /^D:\\team-scratch\\/i);
  const ready = JSON.parse(readFileSync(readyPath, "utf8").replace(/^\uFEFF/, ""));
  assert.equal(ready.schema, "team-document-registry-native-fixture/v1");
  const origin = new URL(ready.url); assert.equal(origin.protocol, "http:"); assert.equal(origin.hostname, "127.0.0.1");
  assert.ok(typeof ready.nonce === "string" && ready.nonce.length >= 32);
  const root = mkdtempSync(join(temp, "registry-native-")), project = join(root, "project"); mkdirSync(project);
  const evidence: any = { root, model_source: "local scripted response", login_source: "test authenticated owner", stages: [], controls: [], steps: [] };
  console.log("Public native evidence: " + join(root, "result.json"));
  t.after(() => writeFileSync(join(root, "result.json"), JSON.stringify(evidence, null, 2)));
  async function wire(path: string, body?: unknown, method = "POST") {
    const response = await fetch(new URL(path, origin), { method, headers: { "X-Fixture-Nonce": ready.nonce, "Content-Type": "application/json" },
      ...(body === undefined ? {} : { body: typeof body === "string" ? body : JSON.stringify(body) }), signal: AbortSignal.timeout(10000) });
    return { status: response.status, body: Buffer.from(await response.arrayBuffer()) };
  }
  async function fixture(path: string, body?: unknown, method = "POST") {
    const response = await wire(path, body, method), value = JSON.parse(response.body.toString());
    assert.equal(response.status, 200, path + ": " + response.body.toString()); assert.equal(value.success, true); return value.data;
  }
  t.after(async () => { if (!evidence.final) assert.equal((await wire("/fixture/abort", {})).status, 200); });
  const capabilities = await wire("/fixture/capabilities", undefined, "GET");
  assert.equal(capabilities.status, 200);
  const metadata = JSON.parse(capabilities.body.toString()).data, model = metadata.model; assert.equal(model, "team:11");
  assert.equal(metadata.spec_path, "asset-checks.json"); assert.equal(typeof metadata.spec_text, "string");
  const spec = metadata.spec_text as string; assert.equal(teamBytesDigest(spec), metadata.spec_sha256);
  assert.equal(existsSync(join(project, metadata.spec_path)), false, "the fixed tool must produce the initial specification");
  const scope: TeamOwnerScopeSnapshot = { accountScope: "a".repeat(64), generation: 1,
    owner: { authority: origin.origin, answerUserId: "local-fixture", relayUserId: "1" } };
  const assertScope = (candidate: TeamOwnerScopeSnapshot) => assert.equal(candidate, scope);
  const bridgeIdentity = {}, rollout = join(root, "rollout.jsonl");
  writeFileSync(rollout, JSON.stringify({ type: "session_meta", payload: { id: "public-thread", cwd: project } }) + "\n"
    + JSON.stringify({ type: "response_item", payload: { type: "message", role: "user", content: metadata.goal } }) + "\n"
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "public-native-turn" } }) + "\n");
  const bindings = new TeamPublicBindingRegistry({ nativeHome: root,
    currentBridge: () => ({ identity: bridgeIdentity, scope: async () => scope, assertScope }), resolveRollout: async () => rollout });
  // Only the accepted desktop connection is a protocol fixture. The local
  // runtime must prove its actual SQLite/history/CAS/CLI/session capabilities;
  // all-true capability claims no longer bypass production preparation.
  const nativeConnection = { connection: {}, getConnectionState() { return "connected"; }, readThread() {},
    sendInternalRequest() {}, internalResponseHandlers: new Map(), clientRequestQueue: { dispatch() {}, pendingRequests: new Map() } };
  assert.ok(installTeamNativeConnectionFence(nativeConnection, { enabled: true,
    contract: { fingerprintId: "chatgpt-26.911.7940", contract: "team-native-mutation-fence/v1" } }));
  const nativeProof = captureTeamNativeRuntimeProof({ fingerprint: () => ({ mode: "exact", id: "chatgpt-26.911.7940" }), connection: () => nativeConnection });
  bindings.capture({ requestId: "public-request", threadId: "public-thread", model, input: [{ type: "text", text: metadata.goal }] }, nativeProof);
  bindings.acceptStarted("public-thread", "public-request", "public-native-turn");
  const registries: TeamPublicWorkspaceRegistry[] = [], bundles = new Map<string, any>(), reports: any[] = [];
  let runId = "", handoffAcks = 0, roleCalls = 0, clientInstanceId = "";
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    const paths: Record<string, string> = { project_adopt: "/projects/adopt", project_context: `/projects/${request.projectId}/context`, run_start: "/runs/start",
      run_get: `/runs/${request.runId}`, run_events: `/runs/${request.runId}/events?after=${request.afterSequence ?? "0"}`,
      run_reconcile: `/runs/${request.runId}/reconcile`, grant_issue: `/runs/${request.runId}/grant_issue`,
      role_bundle_get: `/runs/${request.runId}/tasks/${request.taskId}/bundle`, operation_admit: `/runs/${request.runId}/operation_admit`,
      operation_result: `/runs/${request.runId}/operation_result`, role_result: `/runs/${request.runId}/role_result`,
      handoff_ack: `/runs/${request.runId}/handoffs/${request.candidateId}/accept` };
    assert.ok(paths[request.action], "unexpected public control action: " + request.action);
    const body = request.body ? Buffer.from(request.body).toString() : undefined;
    const response = await wire(paths[request.action], body, ["run_get", "run_events", "role_bundle_get"].includes(request.action) ? "GET" : "POST");
    const value = JSON.parse(response.body.toString());
    evidence.controls.push({ action: request.action, status: response.status, request_sha256: body ? teamBytesDigest(body) : null,
      ...(request.action === "project_adopt" || request.action === "project_context" ? { context: JSON.parse(body!) } : {}),
      response: request.action === "grant_issue" ? { credential_not_archived: true } : value });
    if (response.status === 200 && value.success === true) {
      if (request.action === "run_start") runId = value.data.run_id;
      if (request.action === "role_bundle_get") bundles.set(request.taskId!, value.data);
      if (request.action === "project_adopt") clientInstanceId = JSON.parse(body!).client_instance_id;
      if (request.action === "operation_result") reports.push(JSON.parse(body!));
      // Original plan, source registration and continuation plan each ACK.
      if (request.action === "handoff_ack") handoffAcks++;
    }
    return response;
  } };
  const worker = "D:\\team-scratch\\team-fixed-write-win-20261002\\fixed-write-worker.exe";
  const executable = "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe";
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const runtime = new TeamPublicRuntime({ bindings, localAppData: root, openDatabase, assertScope, certifyCapabilities: true,
    workerExecutable: () => worker, ownedExecutable: () => executable, nodeExecutable: () => process.execPath,
    readCapabilities: async () => ({ status: capabilities.status, body: capabilities.body.toString() }), transport: () => transport,
    createWorkspaceRegistry: () => { const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope: scope.accountScope, openDatabase,
      createFile: (reg, check) => new WindowsNativeTeamHandoffFile(worker, root, scope.accountScope, reg.workspaceId, reg.physical, check) }); registries.push(registry); return registry; },
    forward: async raw => {
      const request = JSON.parse(raw), authority = JSON.parse(request.metadata.aiopentool_team), bundle = bundles.get(authority.task_id);
      assert.ok(bundle); assert.equal(bundle.role_snapshot.role_key, "lead_art"); roleCalls++;
      let item: any;
      if (roleCalls === 1) item = { type: "function_call", id: "fc_write_spec", call_id: "call_write_spec", name: "team_write_file", arguments: JSON.stringify({ path: metadata.spec_path, content: spec }) };
      else {
        assert.equal(roleCalls, 2, "only the first assigned discovery role belongs to this scenario");
        assert.ok(JSON.stringify(request.input).includes(metadata.spec_sha256), "actual fixed-write SHA continues into the next model request");
        const op = reports[0]; assert.ok(op); assert.equal(op.result.success, true);
        const result = { schema_version: 1, task_id: bundle.task_id, role_key: "lead_art", contract_version: bundle.contract.contract_version,
          input_snapshot_id: bundle.input_snapshot_id, activity_kind: bundle.activity_kind, outcome: "delivered", summary: "Wrote the actual image specification; independent review remains pending.",
          deliverables: [{ artifact_ref: `artifact:${op.operation_id}:${metadata.spec_path}`, digest: metadata.spec_sha256, status: "draft", acceptance_ids: [metadata.source_acceptance_id] }],
          evidence: [{ source: "tool_journal", version: teamBytesDigest(canonicalJSON(op.result)), actual_result_ref: "operation:" + op.operation_id }],
          gaps: [], decisions: [], assumptions: [], remaining_work: [], next_recipient: "regression_testing",
          test_results: [] };
        item = { type: "message", id: "msg_discovery", role: "assistant", content: [{ type: "output_text", text: JSON.stringify(result), annotations: [] }] };
      }
      const completed = { id: `public_step_${roleCalls}`, status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } };
      const step = await fixture("/fixture/model-step", { grant_id: authority.grant_id, grant_token: authority.grant_token,
        client_instance_id: authority.client_instance_id, idempotency_key: authority.model_step_idempotency_key, request, response: completed });
      evidence.steps.push({ step_id: step.model_step_id, response: completed });
      const events = [{ type: "response.created", response: { ...completed, status: "in_progress", output: [] } },
        { type: "response.output_item.added", output_index: 0, item }, { type: "response.output_item.done", output_index: 0, item }, { type: "response.completed", response: completed }];
      return new Response(events.map(e => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join(""), { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": step.model_step_id } });
    } });
  t.after(() => { for (const registry of registries) registry.close(); });
  const adapter = new PublicTeamTurnAdapter({ requiredCapabilities: () => REQUIRED_TEAM_CAPABILITIES, allowTrustedPreparation: () => true,
    ownerScope: async () => scope, assertOwnerScope: assertScope, prepare: async input => {
      try {
        const prepared = await runtime.prepare(input), capabilities = preparedTeamRuntimeCapabilities(prepared);
        for (const name of Object.keys(REQUIRED_TEAM_CAPABILITIES)) assert.equal(capabilities[name as keyof typeof capabilities], true, name);
        evidence.prepared_capabilities = capabilities;
        evidence.native_connection_source = "explicit host protocol fixture; not installed Electron";
        return prepared;
      }
      catch (error) { evidence.prepare_error = { message: String(error), stack: error instanceof Error ? error.stack : undefined }; throw error; }
    }, transport: () => transport });
  const stop = new AbortController(), deadline = setTimeout(() => stop.abort(Error("public integration exceeded 60 seconds")), 60000);
  t.after(() => clearTimeout(deadline));
  const response = await adapter.handle({ request: { model, stream: true }, rawBody: JSON.stringify({ model, stream: true }),
    headers: { "x-codex-thread-id": "public-thread" }, compact: false, signal: stop.signal });
  assert.equal(response!.status, 200, response!.status === 200 ? "" : await response!.text());
  assert.equal(existsSync(join(project, "AGENTS.md")), false, "optional user rules are never fabricated");
  assert.ok(existsSync(join(project, ".aiopentool", "CONSTRAINTS.md")));
  assert.ok(existsSync(join(project, ".aiopentool", "project.json")));
  let projected = ""; const reader = response!.body!.getReader();
  try {
    while (handoffAcks < 3) {
      const value = await reader.read(); assert.equal(value.done, false, "must not terminate the project before the assigned handoff");
      projected += new TextDecoder().decode(value.value);
    }
  } finally { await reader.cancel("bounded intake proof complete; observer detach only"); reader.releaseLock(); }
  assert.equal(roleCalls, 2); assert.ok(runId); assert.ok(projected.includes("response.created"));
  assert.equal(projected.includes("event: response.completed"), false); assert.equal(projected.includes("event: response.failed"), false);
  assert.equal(handoffAcks, 3); assert.equal(reports.length, 1);
  assert.equal(readFileSync(join(project, metadata.spec_path), "utf8"), spec);
  const accepted = evidence.controls.filter((v: any) => v.action === "project_context").find((v: any) => v.context?.file_context?.some((f: any) => f.path === metadata.spec_path));
  assert.ok(accepted); const captured = accepted.context.file_context.find((f: any) => f.path === metadata.spec_path);
  assert.equal(captured.state, "loaded"); assert.equal(captured.body, spec); assert.equal(captured.digest, metadata.spec_sha256);
  assert.deepEqual(accepted.context.tools_capabilities.context_document_registry, { schema: "document_registry/v1", write_evidence: "fixed-context-write/v1" });
  const run = await fixture(`/runs/${runId}`, undefined, "GET");
  assert.equal(run.state, "running"); assert.equal(run.version, 2);
  const review = run.tasks.find((v: any) => v.task_key === metadata.continuation_task_key && v.plan_version === 2); assert.ok(review);
  const grant = await fixture(`/runs/${runId}/grant_issue`, { task_id: review.id, client_instance_id: clientInstanceId });
  assert.equal(grant.task_id, review.id);
  const bundle = await fixture(`/runs/${runId}/tasks/${review.id}/bundle`, undefined, "GET");
  assert.equal(bundle.bundle_digest, grant.bundle_digest);
  const loaded = bundle.inputs.find((v: any) => v.key === metadata.bundle_spec_key && v.source === "file:" + metadata.spec_path);
  assert.ok(loaded); assert.equal(loaded.state, "loaded"); assert.equal(loaded.body, spec); assert.equal(loaded.digest, metadata.spec_sha256);
  const handoff = JSON.parse(readFileSync(join(project, ".aiopentool", "HANDOFF.json"), "utf8"));
  const entry = handoff.document_registry.entries.find((v: any) => v.path === metadata.spec_path); assert.ok(entry);
  const target = bundle.review_targets.find((v: any) => v.task_id === entry.source.task_id); assert.ok(target);
  assert.equal(target.result_digest, entry.source.role_result_digest);
  const source = run.tasks.find((v: any) => v.id === entry.source.task_id); assert.ok(source); assert.equal(source.state, "handed_off");
  assert.equal(bundles.get(source.id).bundle_digest, entry.source.bundle_digest);
  evidence.continuation = { run_version: run.version, source_task_id: source.id, source_state: source.state,
    source_bundle_digest: entry.source.bundle_digest, review_task_id: review.id, review_bundle: bundle, grant_issued_but_not_executed: true };
  evidence.sse = projected; evidence.stages.push("actual-public-intake", "server-automatic-planner", "native-fixed-write-and-history", "registry-cas-context-ack", "automatic-continuation", "new-review-bundle-reads-registered-spec", "observer-detach-not-project-completion");
  evidence.final = await fixture("/fixture/finish", { run_id: runId });
});
