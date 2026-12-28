import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamOwnedRoleExecutor, teamRoleInitialTaskPrompt } from "../src/team/team-owned-role-executor";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest, teamJSONDigest } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

type Mode = "valid_first" | "correct_once" | "no_budget" | "second_invalid" | "correction_tool" | "stopped" | "correction_review";
type WireObject = Record<string, any>;

function sse(item: unknown): string {
  return [
    { type: "response.created", response: { id: "response", status: "in_progress", output: [] } },
    { type: "response.output_item.added", output_index: 0, item },
    { type: "response.output_item.done", output_index: 0, item },
    { type: "response.completed", response: { id: "response", status: "completed", output: [item] } },
  ].map(event => `data: ${JSON.stringify(event)}\n\n`).join("");
}

// This deliberately small server-schema fixture tests the native format boundary.
// It does not claim to validate the service's RoleResult evidence or handoff rules.
function resultSchema(taskId: string): WireObject {
  return {
    type: "object", additionalProperties: false,
    required: ["schema_version", "task_id", "outcome", "summary", "evidence"],
    properties: {
      schema_version: { type: "integer", const: 1 }, task_id: { type: "string", const: taskId },
      outcome: { type: "string", enum: ["delivered"] }, summary: { type: "string" },
      evidence: { type: "array", items: {
        type: "object", additionalProperties: false, required: ["source", "version", "actual_result_ref"],
        properties: { source: { type: "string" }, version: { type: "string" }, actual_result_ref: { type: "string" } },
      } },
    },
  };
}

const descriptions: Record<Mode, string> = {
  valid_first: "valid first report needs exactly one model request",
  correct_once: "one format correction preserves actual tool history without replay",
  no_budget: "two spent generations forbid a format correction",
  second_invalid: "a second invalid report is retained without a third report attempt",
  correction_tool: "a tool call returned during correction never reaches operation admission",
  stopped: "stopping after the bad report cannot append a correction request",
  correction_review: "a review-shaped correction is retained as rejection without review ACK or another request",
};

for (const mode of Object.keys(descriptions) as Mode[]) {
  test("actual owned role format: " + descriptions[mode], { timeout: 30000 }, async () => {
    assert.ok(process.env.TEAM_CODEX_EXECUTABLE, "the fixed native CLI must be provided explicitly");
    assert.ok(process.env.TEMP, "native fixture TEMP must be explicit");
    const temp = resolve(process.env.TEMP!);
    assert.match(temp, /^D:\\team-scratch\\/i);
    // These are regenerable runtime fixtures. Persistent test reports belong in the repository.
    const root = mkdtempSync(join(temp, "rf-")), project = join(root, "p");
    mkdirSync(project);
    const fileBody = "actual format fixture bytes 中文";
    writeFileSync(join(project, "readme.txt"), fileBody);
    const physical = resolvePhysicalWorkspace(project), account = "a".repeat(64);
    const runId = "b".repeat(32), taskId = "c".repeat(32), grantId = "d".repeat(32), operationId = "e".repeat(32);
    let handoff: string | null = null;
    const file = {
      externalWriterCASVerified: false, read: () => handoff,
      compareAndReplace: () => "unknown" as const, inspectCommit: () => "durably_applied" as const,
      createIfAbsent: (_id: string, raw: string) => {
        if (handoff !== null) return "conflict" as const;
        handoff = raw; return "applied" as const;
      },
    };
    const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope: account,
      openDatabase: path => new DatabaseSync(path) as unknown as TeamSqliteDatabase, createFile: () => file });
    const workspace = registry.open(physical, "format-native", () => {}), store = workspace.store;
    const registration = store.registration, clientId = workspace.clientInstanceId;
    const binding = { ownerScope: { accountScope: account, generation: 1 }, threadId: "public-thread", physical } as PublicTeamBinding;
    const role = { role_key: "programmer", effective_model: "gpt-6-astra", reasoning_effort: "low" };
    const schema = resultSchema(taskId), base = {
      ready: true, run_id: runId, task_id: taskId, activity_kind: "discovery", role_snapshot: role,
      goal: "Read only readme.txt when needed and return the assigned report",
      acceptance_ids: ["actual-read"], acceptance_criteria: ["Keep the actual read evidence"],
      allowed_tools: ["read_file"], write_paths: [], responsibility: { execution_owner: "programmer", next_action: "dispatch_role" },
      remaining_model_steps: mode === "no_budget" ? 2 : mode === "valid_first" ? 1 : 6,
      role_result_json_schema: schema,
    };
    const digest = teamBytesDigest(canonicalJSON(base)), bundle = { ...base, bundle_digest: digest };
    const capabilitiesDigest = teamBytesDigest("format-native-capability");
    const grant = { run_id: runId, task_id: taskId, grant_id: grantId, token: "secret-format-native-grant",
      client_instance_id: clientId, model: role.effective_model, reasoning_effort: role.reasoning_effort,
      workspace_id: registration.workspaceId, workspace_epoch: registration.workspaceEpoch, capabilities_digest: capabilitiesDigest,
      worker_epoch: 1, run_version: 1, expires_at: Math.floor(Date.now() / 1000) + 120,
      bundle_digest: digest, allowed_tools: ["read_file"], write_paths: [] };
    const bundleBefore = JSON.stringify(bundle), grantBefore = JSON.stringify(grant);
    const historyRaw = '[ {"type":"message","role":"user","content":"original task context","opaque":1.0} ]';
    const controller = new AbortController(), actions: string[] = [], requests: WireObject[] = [];
    const requestKeys = new Set<string>();
    let operationCount = 0, receiptKey = "", receipt: WireObject | undefined, invalidRaw = "", reviewRaw = "";
    const ok = (data?: unknown) => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(data === undefined ? {} : { data }) })) });
    const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
      actions.push(request.action);
      const body = request.body ? JSON.parse(Buffer.from(request.body).toString()) : {};
      if (request.action === "operation_admit") {
        operationCount++; assert.equal(operationCount, 1, "correction must not admit a second operation");
        assert.equal(body.tool_name, "read_file"); assert.deepEqual(body.arguments, { path: "readme.txt" });
        receiptKey = body.operation_key;
        return ok({ operation_id: operationId, operation_key: receiptKey, state: "admitted" });
      }
      if (request.action === "operation_result") {
        assert.equal(body.operation_id, operationId); assert.equal(body.state, "completed");
        assert.equal(body.result.exit_code, 0); assert.match(JSON.stringify(body.result), /actual format fixture bytes/);
        assert.deepEqual(body.result.artifacts, [{ path: "readme.txt", digest: teamBytesDigest(fileBody), state: "completed" }]);
        receipt = { schema: "team-tool-result-receipt/v1", operation_id: operationId, operation_key: receiptKey,
          run_id: runId, task_id: taskId, grant_id: grantId, client_instance_id: clientId,
          tool_name: "read_file", state: "completed", result_digest: teamJSONDigest(JSON.stringify(body.result)) };
        return { status: 200, body: Buffer.from(JSON.stringify({ success: true, operation_receipt: receipt })) };
      }
      if (request.action === "grant_issue") return ok(grant);
      assert.fail("format-only execution must not submit a review or handoff: " + request.action);
    } };
    const expectedRequests = mode === "valid_first" ? 1 : mode === "no_budget" || mode === "stopped" ? 2 : 3;
    const executor = new TeamOwnedRoleExecutor({ executable: process.env.TEAM_CODEX_EXECUTABLE!, nodeExecutable: process.execPath,
      accountHome: join(root, "h"), workspace, binding, transport, capabilitiesDigest, assertScope() {},
      forward: async body => {
        const request = JSON.parse(body), meta = JSON.parse(request.metadata.aiopentool_team), index = requests.length;
        requests.push(request);
        assert.ok(requests.length <= expectedRequests, "the correction limit must stop additional model requests");
        assert.equal(meta.grant_id, grantId); assert.equal(meta.bundle_digest, digest);
        assert.equal(meta.run_id, runId); assert.equal(meta.task_id, taskId);
        assert.equal(meta.grant_token, grant.token);
        assert.equal(requestKeys.has(meta.model_step_idempotency_key), false, "each generation has its own original identity");
        requestKeys.add(meta.model_step_idempotency_key);
        if (index === 0) {
          assert.ok(body.includes(historyRaw.trim().slice(1, -1)), "preserve the original history bytes");
          const last = request.input.at(-1), taskText = last.content.map((part: WireObject) => part.text ?? "").join("");
          assert.equal(taskText, teamRoleInitialTaskPrompt(bundle));
          assert.deepEqual(JSON.parse(taskText.slice(taskText.lastIndexOf("\n") + 1)).role_result_json_schema, schema);
        }
        if (index < 2) assert.deepEqual(request.tools.map((tool: WireObject) => tool.name), ["team_read_file"]);
        if (index === 2) {
          assert.deepEqual(request.tools, [], "correction must actually remove upstream tool advertisements");
          assert.equal(request.tool_choice, "none");
          const prior = request.input as WireObject[];
          assert.equal(prior.filter(item => item.type === "function_call" && item.call_id === "read-once").length, 1);
          assert.equal(prior.filter(item => item.type === "function_call_output" && item.call_id === "read-once").length, 1);
          assert.ok(prior.some(item => item.type === "message" && item.role === "assistant"
            && item.content.some((part: WireObject) => part.text === invalidRaw)), "the bad report must remain exact history");
          assert.match(JSON.stringify(prior), /actual format fixture bytes/);
          const correction = prior.at(-1)!.content.map((part: WireObject) => part.text ?? "").join("");
          assert.match(correction, /No new tools/); assert.ok(correction.includes(canonicalJSON(schema)));
          assert.equal(operationCount, 1);
        }
        let item: WireObject;
        if (mode !== "valid_first" && (index === 0 || mode === "correction_tool" && index === 2)) {
          item = { type: "function_call", id: "call-" + index, call_id: index === 0 ? "read-once" : "forbidden-correction-read",
            name: "team_read_file", arguments: JSON.stringify({ path: "readme.txt" }), opaque: { retained: true } };
        } else {
          const report = { schema_version: 1, task_id: taskId, outcome: "delivered", summary: "fixture report",
            evidence: receipt ? [{ source: "tool_journal", version: receipt.result_digest, actual_result_ref: "operation:" + operationId }] : [] };
          const invalid = mode !== "valid_first" && (index === 1 || mode === "second_invalid");
          const text = mode === "correction_review" && index === 2
            ? JSON.stringify({ submission_id: "f".repeat(32), result_digest: "f".repeat(64), decision: "accept",
              evidence_refs: ["operation:" + operationId], reason: "not an authorized review during format correction" })
            : JSON.stringify(invalid ? { ...report, status: "completed" } : report);
          if (index === 1) invalidRaw = text;
          if (mode === "correction_review" && index === 2) reviewRaw = text;
          item = { type: "message", id: "report-" + index, role: "assistant", content: [{ type: "output_text", text, annotations: [] }] };
        }
        if (mode === "stopped" && index === 1) controller.abort(new Error("fixture_format_stop"));
        return new Response(sse(item), { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": String(index + 1).repeat(32) } });
      } });
    const input = { run: { id: runId, version: 1, worker_epoch: 1 }, task: { id: taskId, role_key: role.role_key },
      bundle, grant, historyRaw, signal: controller.signal };
    try {
      let result: Awaited<ReturnType<TeamOwnedRoleExecutor["execute"]>> | undefined;
      if (mode === "valid_first" || mode === "correct_once") result = await executor.execute(input);
      else await assert.rejects(executor.execute(input), mode === "no_budget" || mode === "second_invalid" || mode === "correction_review"
        ? /team_role_result_format_invalid/ : mode === "stopped" ? /fixture_format_stop|team_role|team_app_server/ : /team_role|team_model|team_app_server/);
      assert.equal(requests.length, expectedRequests); assert.equal(requestKeys.size, expectedRequests);
      assert.equal(operationCount, mode === "valid_first" ? 0 : 1);
      assert.equal(actions.filter(action => action === "operation_result").length, operationCount);
      assert.equal(actions.includes("role_result"), false, "format preflight never fabricates review or handoff acceptance");
      assert.equal(JSON.stringify(bundle), bundleBefore); assert.equal(JSON.stringify(grant), grantBefore);
      const attempts = store.roleExecutionJournal(1, clientId).attempts, rows = attempts.listRun(runId);
      assert.equal(rows.length, 1);
      const attempt = rows[0] as typeof rows[number] & { formatRejections?: Array<WireObject> };
      const rejections = attempt.formatRejections ?? [];
      if (mode !== "stopped") {
        assert.equal(rejections.length, mode === "valid_first" ? 0 : mode === "second_invalid" || mode === "correction_review" ? 2 : 1);
        if (rejections.length) {
          assert.equal(rejections[0].resultRaw, invalidRaw); assert.equal(rejections[0].schemaDigest, teamBytesDigest(canonicalJSON(schema)));
          assert.deepEqual(rejections[0].issues, [{ path: "/status", code: "additional_property" }]);
          assert.equal(rejections[0].modelRequests, 2);
          assert.equal(rejections[0].remainingModelSteps, mode === "no_budget" ? 0 : 4);
          assert.equal(rejections[0].correctionAllowed, mode !== "no_budget");
          assert.equal(rejections[0].correctionAdmitted, mode !== "no_budget");
          assert.match(rejections[0].historyRaw, /actual format fixture bytes/);
        }
        if (mode === "second_invalid") {
          assert.equal(rejections[1].correctionAllowed, false);
          assert.equal(rejections[1].correctionAdmitted, false, "a second failure is retained but cannot authorize another generation");
          assert.equal(rejections[1].modelRequests, 3);
        }
        if (mode === "correction_review") {
          const rejected = rejections[1];
          assert.equal(rejected.resultRaw, reviewRaw, "retain the exact review-shaped output as a rejected format fact");
          assert.equal(rejected.modelStepId, "3".repeat(32));
          assert.equal(rejected.modelRequests, 3); assert.equal(rejected.remainingModelSteps, 3);
          assert.equal(rejected.correctionAllowed, false); assert.equal(rejected.correctionAdmitted, false);
          assert.equal(rejected.schemaDigest, teamBytesDigest(canonicalJSON(schema)));
          assert.ok(rejected.issues.some((issue: WireObject) => issue.path === "/submission_id" && issue.code === "additional_property"));
          assert.ok(rejected.issues.some((issue: WireObject) => issue.path === "/decision" && issue.code === "additional_property"));
          assert.equal(rejected.serverReceiptRaw, undefined);
          assert.deepEqual(attempt.reviews ?? [], [], "format correction cannot become a semantic review");
          assert.equal(attempt.serverReceiptRaw, undefined, "no ACK may be invented for the rejected report");
          assert.equal(store.modelResponses(runId).length, 3);
          const history = JSON.parse(rejected.historyRaw) as WireObject[];
          for (const original of [invalidRaw, reviewRaw]) assert.ok(history.some(item => item.type === "message" && item.role === "assistant"
            && item.content.some((part: WireObject) => part.text === original)), "both rejected reports remain in original history");
        }
      }
      assert.equal(JSON.stringify(attempt).includes(grant.token), false);
      if (result) {
        assert.equal(attempt.state, "complete"); assert.ok(attempt.report); assert.ok(attempt.stopped);
        assert.equal(result.modelStepId, String(expectedRequests).repeat(32)); assert.equal(result.review, false);
        assert.equal(attempt.terminal?.historyRaw, result.historyRaw);
        assert.ok(result.historyRaw.startsWith(historyRaw.trim().slice(0, -1)));
        assert.equal(Object.hasOwn(result.result as object, "status"), false);
        assert.equal(store.modelResponses(runId).length, expectedRequests);
        if (mode === "correct_once") {
          const history = JSON.parse(result.historyRaw) as WireObject[];
          assert.ok(history.some(item => item.type === "message" && item.role === "assistant"
            && item.content.some((part: WireObject) => part.text === invalidRaw)), "the final history retains the exact rejected report");
          assert.equal(history.filter(item => item.type === "function_call" && item.call_id === "read-once").length, 1);
          assert.equal(history.filter(item => item.type === "function_call_output" && item.call_id === "read-once").length, 1);
        }
      } else {
        assert.equal(attempt.state, "unknown"); assert.equal(attempt.report, undefined); assert.equal(attempt.terminal, undefined);
        assert.equal(attempts.listPending(runId).length, 0, "an invalid report must never enter the immutable delivery outbox");
      }
      const before = requests.length;
      await assert.rejects(executor.execute({ ...input, signal: new AbortController().signal }), /recovery_required/);
      assert.equal(requests.length, before, "reopening this execution cannot repeat a model or tool operation");
    } finally { registry.close(); }
  });
}
