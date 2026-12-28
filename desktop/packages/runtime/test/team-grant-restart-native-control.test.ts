// Independent restart scenario based on the pre-priority native fixture. Kept separate while scenario A is frozen.
// Exercises the actual public entry and registry lock; never removes a lock or forces close(true) to manufacture recovery.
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
import { canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamHandoff } from "../src/team/team-context-protocol";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import { teamOwnerAccountScope } from "../src/team/team-owner-scope";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import { encodeTeamDispatch, type TeamDispatchTransport } from "../src/team/team-dispatch-protocol";

// Fixed byte-only project, not a software-quality evaluation. Real public
// intake, automatic planner, original CLI, native files, SQLite, server review
// and final commit are exercised. Model text/login/desktop connection are
// explicit fixtures; this does not claim installed Electron acceptance.
test("public team reopens the actual registry after a lost grant reply and executes once", {
  skip: !process.env.TEAM_TASK_FILE_RESTART_READY, timeout: 120000,
}, async t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const readyPath = resolve(process.env.TEAM_TASK_FILE_RESTART_READY!); assert.match(readyPath, /^D:\\team-scratch\\/i);
  const ready = JSON.parse(readFileSync(readyPath, "utf8").replace(/^\uFEFF/, ""));
  assert.equal(ready.schema, "team-task-file-native-fixture/v1");
  const origin = new URL(ready.url); assert.equal(origin.protocol, "http:"); assert.equal(origin.hostname, "127.0.0.1");
  assert.ok(typeof ready.nonce === "string" && ready.nonce.length >= 32);
  const root = mkdtempSync(join(temp, "task-file-retry-")), project = join(root, "project"); mkdirSync(project);
  const evidence: any = { root, model_source: "local scripted response", login_source: "test authenticated owner", stages: [], controls: [], steps: [] };
  console.log("Task file native evidence: " + join(root, "result.json"));
  t.after(() => writeFileSync(join(root, "result.json"), JSON.stringify(evidence, null, 2)));
  async function wire(path: string, body?: unknown, method = "POST") {
    const response = await fetch(new URL(path, origin), { method, headers: { "X-Fixture-Nonce": ready.nonce, "Content-Type": "application/json" },
      ...(body === undefined ? {} : { body: typeof body === "string" ? body : JSON.stringify(body) }), signal: AbortSignal.timeout(10000) });
    return { status: response.status, body: Buffer.from(await response.arrayBuffer()) };
  }
  async function fixture(path: string, body?: unknown, method = "POST") {
    const response = await wire(path, body, method), value = JSON.parse(response.body.toString());
    if (response.status !== 200 || value.success !== true) {
      let error = JSON.stringify(value.error ?? "fixture_error");
      const token = body && typeof body === "object" ? (body as Record<string, unknown>).grant_token : undefined;
      if (typeof token === "string" && token) error = error.split(token).join("__CLIENT_JOURNAL_TOKEN__");
      (evidence.fixture_failures ??= []).push({ path, status: response.status, error });
    }
    assert.equal(response.status, 200, path + ": " + response.body.toString()); assert.equal(value.success, true); return value.data;
  }
  t.after(async () => { if (!evidence.final) assert.equal((await wire("/fixture/abort", {})).status, 200); });
  const capabilities = await wire("/fixture/capabilities", undefined, "GET");
  assert.equal(capabilities.status, 200);
  const metadata = JSON.parse(capabilities.body.toString()).data, model = metadata.model; assert.equal(model, "team:11");
  assert.equal(metadata.read_path, "README.md"); assert.equal(typeof metadata.read_text, "string");
  const readme = metadata.read_text as string; assert.equal(teamBytesDigest(readme), metadata.read_sha256);
  writeFileSync(join(project, "README.md"), readme);
  assert.equal(metadata.spec_path, "readme-verification.json");
  assert.equal(typeof metadata.spec_text, "string");
  assert.equal(teamBytesDigest(metadata.spec_text), metadata.spec_sha256);
  assert.equal(typeof metadata.goal, "string");
  writeFileSync(join(project, metadata.spec_path), metadata.spec_text);
  // An existing local project declares its real input document through the
  // original objective protocol. The transport never injects context fields.
  const goals = { schema_version: 1, revision: 1, long_term: metadata.goal,
    mid_term: "Independently verify the frozen README bytes", short_term: "Read README and delegate byte verification",
    document_refs: [metadata.spec_path] };
  const handoff = { schema_version: 1, project_key: "task-file-native-project", state_epoch: "task-file-native-epoch",
    revision: 0, last_commit_id: "task-file-native-initial", objectives: { ...goals, digest: teamBytesDigest(canonicalJSON(goals)) } };
  mkdirSync(join(project, ".aiopentool"));
  const initialHandoff = JSON.stringify({ ...handoff, payload_digest: teamHandoffDigest(JSON.stringify(handoff)) });
  validateTeamHandoff(initialHandoff);
  writeFileSync(join(project, ".aiopentool", "HANDOFF.json"), initialHandoff);
  const owner = { authority: origin.origin, answerUserId: metadata.owner_scope.answer_user_id, relayUserId: metadata.owner_scope.relay_user_id };
  const scope: TeamOwnerScopeSnapshot = { accountScope: teamOwnerAccountScope(owner), generation: 1, owner };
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
  const closedRegistries = new Set<TeamPublicWorkspaceRegistry>();
  const registries: TeamPublicWorkspaceRegistry[] = [], bundles = new Map<string, any>(), reports: any[] = [];
  let runId = "", roleCalls = 0, handoffAcks = 0, semanticReviews = 0;
  const callsByTask = new Map<string, number>(), tasks = new Map<string, any>();
  let lostAdmission: { token: string; grantId: string; dispatchId: string; taskId: string; body: string } | undefined;
  let grantReplayConfirmed = false;
  let restartBudgetChanged = false;
  const transport: TeamControlTransport & TeamDispatchTransport = { teamContextCapabilities: async () => ["team-context/v1", "team-dispatch/v1"], teamControl: async request => {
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
      ...(request.action === "role_result" && JSON.parse(body!).action === "review" ? { request: JSON.parse(body!) } : {}),
      response: request.action === "grant_issue" ? { credential_not_archived: true } : value });
    if (response.status === 200 && value.success === true && request.action === "grant_issue") {
      const original = JSON.parse(body!);
      if (!lostAdmission) {
        assert.equal(roleCalls, 0); assert.equal(reports.length, 0); assert.equal(handoffAcks, 1);
        assert.equal(tasks.get(value.data.task_id)?.task_key, "discover");
        lostAdmission = { token: original.grant_token, grantId: value.data.grant_id, dispatchId: value.data.dispatch_id,
          taskId: value.data.task_id, body: body! };
        const rows = grantRestartFacts();
        assert.equal(rows.grants, 1); assert.equal(rows.prepared, 1); assert.equal(rows.roleAttempts, 0); assert.equal(rows.operations, 0);
        evidence.recovery = { grant_id: lostAdmission.grantId, dispatch_id: lostAdmission.dispatchId, task_id: lostAdmission.taskId,
          admission_response_lost: true, before_close: rows };
        throw Error("actual_grant_response_lost_before_claim");
      }
      if (value.data.task_id === lostAdmission.taskId) {
        assert.equal(original.grant_token, lostAdmission.token); assert.equal(body, lostAdmission.body);
        assert.equal(value.data.grant_id, lostAdmission.grantId); assert.equal(value.data.dispatch_id, lostAdmission.dispatchId);
        assert.equal(grantReplayConfirmed, false, "the original admission is recovered once");
        grantReplayConfirmed = true;
      }
    }
    if (response.status === 200 && value.success === true) {
      if (request.action === "run_start") runId = value.data.run_id;
      if (request.action === "run_get") for (const task of value.data.tasks) tasks.set(task.id, task);
      if (request.action === "role_bundle_get") bundles.set(request.taskId!, value.data);
      if (request.action === "operation_result") reports.push(JSON.parse(body!));
      if (request.action === "handoff_ack") handoffAcks++;
      if (request.action === "role_result" && JSON.parse(body!).action === "review") semanticReviews++;
    }
    return response;
  }, teamDispatch: async request => {
    encodeTeamDispatch(request); // Apply the real method-84 selector validation before the HTTP fixture adapter.
    const path = `/runs/${request.runId}/dispatches`, binding = { session_id: request.sessionId, workspace_epoch: request.workspaceEpoch,
      run_version: request.runVersion, worker_epoch: request.workerEpoch };
    let response;
    if (request.action === "watch") response = await wire(path + "?" + new URLSearchParams({ ...binding,
      after_event_id: request.afterEventId ?? "0", limit: String(request.limit ?? 100) }), undefined, "GET");
    else {
      const selectors = { ...binding, task_id: request.taskId!, task_revision: request.taskRevision! };
      if (request.action === "status") response = await wire(path + "/" + request.dispatchId + "?" + new URLSearchParams(selectors), undefined, "GET");
      else {
        // Validated canonical decimal tokens remain numeric JSON without a Number round trip.
        const body = `{\"session_id\":${JSON.stringify(request.sessionId)},\"workspace_epoch\":${JSON.stringify(request.workspaceEpoch)},`
          + `\"run_version\":${request.runVersion},\"worker_epoch\":${request.workerEpoch},\"task_id\":${JSON.stringify(request.taskId)},`
          + `\"task_revision\":${request.taskRevision},\"ack_id\":${JSON.stringify(request.ackId)},\"observed_event_id\":${request.observedEventId}}`;
        response = await wire(path + "/" + request.dispatchId + "/ack", body);
      }
    }
    evidence.controls.push({ action: "dispatch_" + request.action, status: response.status, response: JSON.parse(response.body.toString()) });
    return response;
  } };
  const worker = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
  const executable = "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe";
  const databasePaths = new Set<string>();
  const openConnections = new Set<DatabaseSync>();
  const openedConnections: DatabaseSync[] = [];
  const openDatabase = (path: string) => {
    databasePaths.add(path); const db = new DatabaseSync(path), close = db.close.bind(db);
    openConnections.add(db); openedConnections.push(db);
    db.close = () => { close(); openConnections.delete(db); };
    return db as unknown as TeamSqliteDatabase;
  };
  function grantRestartFacts() {
    const counts = { grants: 0, prepared: 0, roleAttempts: 0, operations: 0 };
    for (const path of databasePaths) {
      // The separate physical-controller SQLite holds an exclusive OS lease;
      // only the workspace journal owns these facts.
      if (!/[\\/]sync\.sqlite$/.test(path)) continue;
      const db = new DatabaseSync(path, { readOnly: true });
      try {
        const exists = (table: string) => db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name=?").get(table);
        if (!exists("team_grant_requests")) continue;
        for (const row of db.prepare("SELECT state,ciphertext,binding_json FROM team_grant_requests").all()) {
          counts.grants++; if (row.state === "prepared") counts.prepared++;
          assert.ok(Buffer.from(row.ciphertext as Uint8Array).length > 64);
          assert.equal(Buffer.from(row.ciphertext as Uint8Array).includes(Buffer.from(lostAdmission!.token)), false);
          assert.equal(String(row.binding_json).includes(lostAdmission!.token), false);
        }
        if (exists("team_role_attempts")) counts.roleAttempts += Number(db.prepare("SELECT COUNT(*) AS n FROM team_role_attempts").get()!.n);
        if (exists("team_operations")) counts.operations += Number(db.prepare("SELECT COUNT(*) AS n FROM team_operations").get()!.n);
      } finally { db.close(); }
    }
    return counts;
  }
  const createRuntime = () => new TeamPublicRuntime({ bindings, localAppData: root, openDatabase, assertScope, authGeneration: () => "7", certifyCapabilities: true,
    workerExecutable: () => worker, ownedExecutable: () => executable, nodeExecutable: () => process.execPath,
    readCapabilities: async () => {
      const body = JSON.parse(capabilities.body.toString());
      if (restartBudgetChanged) body.data.default_budget = { ...body.data.default_budget, max_model_steps: 31, max_cost_quota: 49999, policy_version: "e".repeat(64) };
      return { status: capabilities.status, body: JSON.stringify(body) };
    }, transport: () => transport,
    createWorkspaceRegistry: () => { const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope: scope.accountScope, openDatabase,
      createFile: (reg, check) => new WindowsNativeTeamHandoffFile(worker, root, scope.accountScope, reg.workspaceId, reg.physical, check) }); registries.push(registry); return registry; },
    forward: async raw => {
      const request = JSON.parse(raw), authority = JSON.parse(request.metadata.aiopentool_team), bundle = bundles.get(authority.task_id);
      (evidence.model_request_shapes ??= []).push({ model: request.model, reasoning: request.reasoning,
        keys: Object.keys(request).sort(), tool_names: request.tools?.map((tool: any) => tool.name) });
      assert.ok(bundle); const task = tasks.get(authority.task_id); assert.ok(task);
      const taskKey = task.task_key as string, count = (callsByTask.get(taskKey) ?? 0) + 1;
      callsByTask.set(taskKey, count); roleCalls++;
      const message = (result: unknown) => ({ type: "message", id: `msg_${taskKey}_${count}`, role: "assistant",
        content: [{ type: "output_text", text: JSON.stringify(result), annotations: [] }] });
      const resultFor = (op: any, extra: Record<string, unknown>) => ({ schema_version: 1, task_id: bundle.task_id,
        role_key: bundle.role_snapshot.role_key, contract_version: bundle.contract.contract_version,
        input_snapshot_id: bundle.input_snapshot_id, activity_kind: bundle.activity_kind, outcome: "delivered",
        deliverables: [], evidence: [{ source: "tool_journal", version: teamBytesDigest(canonicalJSON(op.result)), actual_result_ref: "operation:" + op.operation_id }],
        gaps: [], decisions: [], assumptions: [], remaining_work: [], test_results: [], ...extra });
      let item: any;
      if (taskKey === "discover") {
        assert.equal(bundle.role_snapshot.role_key, "assistant");
        if (count === 1) item = { type: "function_call", id: "fc_read_project", call_id: "call_read_project",
          name: "team_read_file", arguments: JSON.stringify({ path: "README.md" }) };
        else {
          assert.equal(count, 2); const op = reports[0]; assert.ok(op); assert.equal(op.result.success, true);
          assert.ok(JSON.stringify(request.input).includes(readme.trim().split(/\r?\n/)[0]), "actual read is returned to the model");
          const artifact = op.result.artifacts.find((v: any) => v.path === "README.md");
          assert.equal(artifact.digest, metadata.read_sha256);
          item = message(resultFor(op, { summary: "Read the actual README bytes; independent byte review remains pending.",
            deliverables: [{ artifact_ref: `artifact:${op.operation_id}:README.md`, digest: artifact.digest,
              status: "draft", acceptance_ids: ["read-project-readme"] }], next_recipient: "regression_testing" }));
        }
      } else if (taskKey === "review") {
        assert.equal(bundle.role_snapshot.role_key, "regression_testing");
        const target = bundle.review_targets[0]; assert.ok(target);
        if (count === 1) {
          const input = bundle.inputs.find((v: any) => v.key.startsWith("task_file_policy_")); assert.ok(input);
          const policy = JSON.parse(input.body); assert.equal(teamBytesDigest(input.body), input.digest);
          item = { type: "function_call", id: "fc_verify_project", call_id: "call_verify_project", name: "team_verify_task_files",
            arguments: JSON.stringify({ policy_digest: input.digest, spec_path: policy.spec.path,
              spec_sha256: policy.spec.sha256, submission_id: policy.target.submission_id }) };
        } else {
          const op = reports.find(v => v.result?.facts?.schema === "team-task-file-verification/v1"); assert.ok(op);
          assert.equal(op.result.facts.status, "pass");
          assert.equal(Buffer.from(op.result.facts.files[0].raw_base64, "base64").toString("utf8"), readme);
          if (count === 2) item = message({ submission_id: target.submission_id, result_digest: target.result_digest,
            decision: "accept", evidence_refs: ["operation:" + op.operation_id], reason: "Independent fixed byte checks passed; no code quality claim." });
          else {
            assert.equal(count, 3); assert.equal(semanticReviews, 1, "server accepted the source review before own delivery");
            item = message(resultFor(op, { summary: "Independent frozen README byte checks passed.", next_recipient: "assistant",
              test_results: [{ acceptance_id: "review-project-readme", status: "pass", evidence_ref: "operation:" + op.operation_id }] }));
          }
        }
      } else {
        assert.equal(taskKey, "conclude"); assert.equal(count, 1); assert.equal(bundle.activity_kind, "handoff");
        const target = bundle.review_targets[0], op = reports.find(v => v.result?.facts?.schema === "team-task-file-verification/v1");
        assert.ok(target); assert.ok(op);
        item = message({ submission_id: target.submission_id, result_digest: target.result_digest, decision: "accept",
          evidence_refs: ["operation:" + op.operation_id], reason: "Accepted the independent byte-only delivery and preserved the original objective." });
      }
      const completed = { id: `public_step_${roleCalls}`, status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } };
      const step = await fixture("/fixture/model-step", { grant_id: authority.grant_id, grant_token: authority.grant_token,
        client_instance_id: authority.client_instance_id, idempotency_key: authority.model_step_idempotency_key, request, response: completed });
      evidence.steps.push({ task_key: taskKey, step_id: step.model_step_id, response: completed });
      const events: any[] = [{ type: "response.created", response: { ...completed, status: "in_progress", output: [] } },
        { type: "response.output_item.added", output_index: 0, item: item.type === "function_call" ? { ...item, arguments: "" } : item }];
      if (item.type === "function_call") events.push(
        { type: "response.function_call_arguments.delta", item_id: item.id, output_index: 0, delta: item.arguments },
        { type: "response.function_call_arguments.done", item_id: item.id, output_index: 0, arguments: item.arguments });
      events.push({ type: "response.output_item.done", output_index: 0, item }, { type: "response.completed", response: completed });
      return new Response(events.map(e => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join(""), { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": step.model_step_id } });
    } });
  let runtime = createRuntime();
  const closeRegistries = () => { for (const registry of registries) if (!closedRegistries.has(registry)) {
    registry.close(); closedRegistries.add(registry);
  } };
  t.after(closeRegistries);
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
  const stop = new AbortController(), deadline = setTimeout(() => stop.abort(Error("fixed file integration exceeded 90 seconds")), 90000);
  t.after(() => clearTimeout(deadline));
  const openTurn = () => adapter.handle({ request: { model, stream: true }, rawBody: JSON.stringify({ model, stream: true }),
    headers: { "x-codex-thread-id": "public-thread" }, compact: false, signal: stop.signal });
  const interrupted = await openTurn(); assert.equal(interrupted!.status, 200);
  const originalReader = interrupted!.body!.getReader();
  await assert.rejects(async () => { for (;;) { const next = await originalReader.read(); if (next.done) break; } },
    /actual_grant_response_lost_before_claim/);
  originalReader.releaseLock();
  assert.ok(lostAdmission); assert.equal(roleCalls, 0); assert.equal(reports.length, 0);
  assert.equal(runtime.hasPrimaryThread("public-thread"), false, "failed stream cleaned up its session");
  const priorConnections = new Set(openedConnections);
  closeRegistries(); assert.equal(openConnections.size, 0, "every registry and workspace SQLite connection actually closed");
  evidence.recovery.connections_closed = priorConnections.size;
  restartBudgetChanged = true;
  runtime = createRuntime();
  // No direct TeamPublicRunSession construction, private field assignment,
  // logical-lock deletion, close(true), or fake executor is permitted here.
  const response = await openTurn();
  assert.equal(response!.status, 200, response!.status === 200 ? "" : await response!.text());
  assert.ok(openedConnections.some(db => !priorConnections.has(db)), "fresh registry connections were opened");
  assert.equal(existsSync(join(project, "AGENTS.md")), false, "optional user rules are never fabricated");
  assert.ok(existsSync(join(project, ".aiopentool", "CONSTRAINTS.md")));
  assert.ok(existsSync(join(project, ".aiopentool", "project.json")));
  let projected = ""; const reader = response!.body!.getReader();
  try {
    for (;;) {
      const value = await reader.read(); if (value.done) break;
      projected += new TextDecoder().decode(value.value);
    }
  } finally { await reader.cancel("bounded full byte-project proof finished"); reader.releaseLock(); }
  assert.equal(grantReplayConfirmed, true);
  const starts = evidence.controls.filter((value: any) => value.action === "run_start");
  assert.equal(starts.length, 2); assert.equal(starts[0].request_sha256, starts[1].request_sha256, "original Start bytes survive changed defaults");
  const contexts = evidence.controls.filter((value: any) => value.action === "project_adopt");
  assert.equal(contexts.length, 2); assert.equal(contexts[0].request_sha256, contexts[1].request_sha256, "original accepted context is replayed");
  evidence.recovery.original_start_and_context_replayed_with_changed_budget = true;
  assert.equal(roleCalls, 6); assert.deepEqual(Object.fromEntries(callsByTask), { discover: 2, review: 3, conclude: 1 });
  evidence.recovery.same_grant_replayed = true;
  evidence.recovery.discovery_model_steps = callsByTask.get("discover");
  evidence.recovery.actual_tool_results = reports.length;
  assert.equal(semanticReviews, 2); assert.equal(handoffAcks, 4); assert.ok(runId); assert.ok(projected.includes("response.created"));
  assert.equal((projected.match(/event: response.completed/g) ?? []).length, 1); assert.equal(projected.includes("event: response.failed"), false);
  assert.equal(readFileSync(join(project, "README.md"), "utf8"), readme);
  const finalHandoff = readFileSync(join(project, ".aiopentool", "HANDOFF.json"), "utf8"); validateTeamHandoff(finalHandoff);
  assert.equal(JSON.parse(finalHandoff).project_outcome.run_id, runId);
  assert.equal(JSON.parse(finalHandoff).project_outcome.state, "accepted");
  assert.deepEqual(JSON.parse(finalHandoff).objectives, handoff.objectives);
  assert.equal(readFileSync(join(project, metadata.spec_path), "utf8"), metadata.spec_text);
  evidence.local_handoff = JSON.parse(finalHandoff); evidence.sse = projected;
  evidence.dispatch_journals = [];
  for (const path of databasePaths) {
    const db = new DatabaseSync(path, { readOnly: true });
    try {
      if (!db.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='team_grant_requests'").get()) continue;
      const grants = db.prepare("SELECT dispatch_id,state,length(ciphertext) AS sealed_bytes FROM team_grant_requests").all();
      if (!grants.length) continue;
      assert.equal(grants.length, 3); for (const grant of grants) { assert.equal(grant.state, "finished"); assert.ok(Number(grant.sealed_bytes) > 64); }
      const records = db.prepare("SELECT dispatch_id,task_id,task_revision FROM team_dispatch_inbox_records").all(); assert.equal(records.length, 3);
      const acks = db.prepare("SELECT ack_id,observed_event_id,confirmed FROM team_dispatch_inbox_acks").all(); assert.ok(acks.length >= 3);
      for (const ack of acks) assert.equal(ack.confirmed, 1);
      evidence.dispatch_journals.push({ grants, records, acks });
    } finally { db.close(); }
  }
  assert.equal(evidence.dispatch_journals.length, 1, "all roles were admitted from the actual durable inbox and sealed request journal");
  evidence.stages.push("actual-grant-response-lost", "registry-and-sqlite-closed-reopened", "original-dispatch-token-replay", "actual-public-intake", "server-automatic-planner", "native-role-read-and-history", "independent-fixed-byte-verification",
    "two-task-qualified-reviews", "four-native-handoff-acks", "final-project-completed-once");
  evidence.final = await fixture("/fixture/finish", { run_id: runId });
});
