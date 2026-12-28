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
test("public team intake initializes a fresh project and consumes the actual automatic planner", {
  skip: !process.env.TEAM_PUBLIC_CONTROL_READY, timeout: 90000,
}, async t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const readyPath = resolve(process.env.TEAM_PUBLIC_CONTROL_READY!); assert.match(readyPath, /^D:\\team-scratch\\/i);
  const ready = JSON.parse(readFileSync(readyPath, "utf8").replace(/^\uFEFF/, ""));
  assert.equal(ready.schema, "team-public-native-fixture/v1");
  const origin = new URL(ready.url); assert.equal(origin.protocol, "http:"); assert.equal(origin.hostname, "127.0.0.1");
  assert.ok(typeof ready.nonce === "string" && ready.nonce.length >= 32);
  const root = mkdtempSync(join(temp, "public-native-")), project = join(root, "project"); mkdirSync(project);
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
  assert.equal(metadata.read_path, "README.md"); assert.equal(typeof metadata.read_text, "string");
  const readme = metadata.read_text as string; assert.equal(teamBytesDigest(readme), metadata.read_sha256);
  writeFileSync(join(project, "README.md"), readme);
  const scope: TeamOwnerScopeSnapshot = { accountScope: "a".repeat(64), generation: 1,
    owner: { authority: origin.origin, answerUserId: "local-fixture", relayUserId: "1" } };
  const assertScope = (candidate: TeamOwnerScopeSnapshot) => assert.equal(candidate, scope);
  const bridgeIdentity = {}, rollout = join(root, "rollout.jsonl");
  writeFileSync(rollout, JSON.stringify({ type: "session_meta", payload: { id: "public-thread", cwd: project } }) + "\n"
    + JSON.stringify({ type: "response_item", payload: { type: "message", role: "user", content: "Read README.md and report the project scope." } }) + "\n"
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
  bindings.capture({ requestId: "public-request", threadId: "public-thread", model, input: [{ type: "text", text: "Read README.md and report the project scope." }] }, nativeProof);
  bindings.acceptStarted("public-thread", "public-request", "public-native-turn");
  const registries: TeamPublicWorkspaceRegistry[] = [], bundles = new Map<string, any>(), reports: any[] = [];
  let runId = "", handoffAccepted = false, roleCalls = 0;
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
      if (request.action === "operation_result") reports.push(JSON.parse(body!));
      // A plan ACK precedes all role work; only the later source handoff ends
      // this bounded intake scenario. It must not claim project completion.
      if (request.action === "handoff_ack" && reports.length) handoffAccepted = true;
    }
    return response;
  } };
  const worker = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
  const executable = "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe";
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const runtime = new TeamPublicRuntime({ bindings, localAppData: root, openDatabase, assertScope, certifyCapabilities: true,
    workerExecutable: () => worker, ownedExecutable: () => executable, nodeExecutable: () => process.execPath,
    readCapabilities: async () => ({ status: capabilities.status, body: capabilities.body.toString() }), transport: () => transport,
    createWorkspaceRegistry: () => { const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope: scope.accountScope, openDatabase,
      createFile: (reg, check) => new WindowsNativeTeamHandoffFile(worker, root, scope.accountScope, reg.workspaceId, reg.physical, check) }); registries.push(registry); return registry; },
    forward: async raw => {
      const request = JSON.parse(raw), authority = JSON.parse(request.metadata.aiopentool_team), bundle = bundles.get(authority.task_id);
      assert.ok(bundle); assert.equal(bundle.role_snapshot.role_key, "assistant"); roleCalls++;
      let item: any;
      if (roleCalls === 1) item = { type: "function_call", id: "fc_read_project", call_id: "call_read_project", name: "team_read_file", arguments: JSON.stringify({ path: "README.md" }) };
      else {
        assert.equal(roleCalls, 2, "only the first assigned discovery role belongs to this scenario");
        assert.ok(JSON.stringify(request.input).includes(readme.trim().split("\n")[0]), "actual file result continues into next model request");
        const op = reports[0]; assert.ok(op); assert.equal(op.result.success, true);
        const result = { schema_version: 1, task_id: bundle.task_id, role_key: "assistant", contract_version: bundle.contract.contract_version,
          input_snapshot_id: bundle.input_snapshot_id, activity_kind: bundle.activity_kind, outcome: "delivered", summary: "Read the actual project README; independent review remains pending.",
          deliverables: [], evidence: [{ source: "tool_journal", version: teamBytesDigest(canonicalJSON(op.result)), actual_result_ref: "operation:" + op.operation_id }],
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
    while (!handoffAccepted) {
      const value = await reader.read(); assert.equal(value.done, false, "must not terminate the project before the assigned handoff");
      projected += new TextDecoder().decode(value.value);
    }
  } finally { await reader.cancel("bounded intake proof complete; observer detach only"); reader.releaseLock(); }
  assert.equal(roleCalls, 2); assert.ok(runId); assert.ok(projected.includes("response.created"));
  assert.equal(projected.includes("event: response.completed"), false); assert.equal(projected.includes("event: response.failed"), false);
  assert.equal(readFileSync(join(project, "README.md"), "utf8"), readme);
  evidence.sse = projected; evidence.stages.push("actual-public-intake", "server-automatic-planner", "native-role-read-and-history", "actual-handoff-ack", "observer-detach-not-project-completion");
  evidence.final = await fixture("/fixture/finish", { run_id: runId });
});
