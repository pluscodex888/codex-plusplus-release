import assert from "node:assert/strict";
import { request, type IncomingHttpHeaders } from "node:http";
import test, { type TestContext } from "node:test";
import { TeamOwnedProvider, type TeamOwnedProviderPorts } from "../src/team/team-owned-provider";
import { TeamProviderHistory } from "../src/team/team-provider-history";
import { teamBudgetRequestCanonicalDigest, teamBudgetRequestPayload } from "../src/team/team-budget-request-evidence";

// Real loopback HTTP and the original provider handler; forward is an in-memory
// response only. No CLI, external service, credentials, files or model calls.
const grant = {
  run_id: "a".repeat(32), task_id: "b".repeat(32), grant_id: "c".repeat(32),
  grant_token: "synthetic-diagnostic-grant", client_instance_id: "diagnostic-client",
  model: "fixture-model", reasoning_effort: "high", bundle_digest: "d".repeat(64),
};
const stepId = "e".repeat(32);
const secret = "SYNTHETIC_PRIVATE_BODY_TOKEN_path_C:\\private\\fixture";
const completed = 'data: {"type":"response.completed","response":{"status":"completed","output":[]}}\n\n';
const validRequest = () => ({ model: grant.model, reasoning: { effort: grant.reasoning_effort }, input: [], stream: true });
const response = (body = completed, step = stepId) => new Response(body, {
  headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": step },
});

function historyFixture() {
  let saved: string | undefined;
  const history = new TeamProviderHistory({ owner: "fixture-owner", run: grant.run_id, task: grant.task_id }, "[]", {
    readProviderHistory: () => saved,
    saveProviderHistory: (_id, expected, next) => { assert.equal(saved, expected); saved = next; },
  });
  return { history, raw: () => saved };
}

interface HTTPResult { status: number | undefined; headers: IncomingHttpHeaders; raw: string }
async function fixture(t: TestContext, overrides: Partial<TeamOwnedProviderPorts> = {}) {
  const calls = { forward: 0, completed: 0 };
  const provider = new TeamOwnedProvider({
    grant, tools: [], assertAuthority() {}, nextStepIdempotencyKey: () => "diagnostic-step",
    ...overrides,
    forward: async (body, signal) => {
      calls.forward++;
      return overrides.forward ? overrides.forward(body, signal) : response();
    },
    onCompletedResponse: (id, raw, output) => {
      calls.completed++;
      overrides.onCompletedResponse?.(id, raw, output);
    },
  });
  t.after(async () => { provider.close(); await provider.join(); });
  const base = await provider.listen();
  assert.equal(new URL(base).hostname, "127.0.0.1");
  const post = (body: unknown = validRequest()): Promise<HTTPResult> => new Promise((resolve, reject) => {
    const req = request(base + "/responses", {
      method: "POST", agent: false,
      headers: { Authorization: `Bearer ${provider.token}`, "Content-Type": "application/json" },
    }, res => {
      const chunks: Buffer[] = [];
      res.on("data", chunk => chunks.push(Buffer.from(chunk)));
      res.once("error", reject);
      res.once("aborted", () => reject(Error("loopback response aborted")));
      res.once("end", () => resolve({ status: res.statusCode, headers: res.headers, raw: Buffer.concat(chunks).toString("utf8") }));
    });
    req.setTimeout(5000, () => req.destroy(Error("bounded loopback diagnostic timeout")));
    req.once("error", reject);
    req.end(JSON.stringify(body));
  });
  return { provider, calls, post };
}

function rejected(result: HTTPResult, reason: string, phase: string, invoked: boolean) {
  assert.equal(result.status, 502);
  assert.equal(result.headers["content-type"], "application/json");
  assert.equal(result.headers["cache-control"], "no-store");
  assert.deepEqual(JSON.parse(result.raw), { error: {
    code: "team_owned_provider_rejected",
    message: "Team model response did not satisfy the owned execution boundary",
    reason, phase, forward_invoked: invoked,
  } });
  assert.equal(result.raw.includes(secret), false);
  assert.equal(result.raw.includes(grant.grant_token), false);
}

test("budget request canonical matches the NewAPI shared JCS golden without rewriting model values", () => {
  const raw = '{"z":-0,"metadata":{"aiopentool_team":"synthetic-capability","trace":"x"},"n":1.0,"model":"gemini-3.1-pro",'
    + '"input":[{"type":"function_call_output","output":"<ok>","call_id":"call_原"}]}';
  const payload = teamBudgetRequestPayload(raw);
  assert.equal(teamBudgetRequestCanonicalDigest(raw), "1f02f3153350787ae2900c5b4f90df3205f738eebf3829f1713fc99a94dcc52e");
  assert.equal(teamBudgetRequestCanonicalDigest(payload), teamBudgetRequestCanonicalDigest(raw));
  assert.equal(payload.includes("synthetic-capability"), false); assert.deepEqual(JSON.parse(payload).metadata, { trace: "x" });
  assert.ok(payload.includes('"z":-0')); assert.ok(payload.includes('"n":1.0')); assert.ok(payload.includes('"call_id":"call_原"'));
});

test("provider budget observation receives only the exact sent request without logging private content", { timeout: 10000 }, async t => {
  let sent = "", observed = "";
  const logs: unknown[][] = [];
  for (const method of ["log", "warn", "error", "debug"] as const) t.mock.method(console, method, (...args: unknown[]) => { logs.push(args); });
  const refusal = '{"error":{"code":"team_budget_exhausted"}}';
  const f = await fixture(t, { forward: async body => { sent = body; return new Response(refusal, { status: 409 }); },
    onResponseObservation: (value, requestBodyRaw) => {
      assert.deepEqual(value, { requestKey: "diagnostic-step", stepId: null, status: 409, body: refusal, complete: true });
      observed = requestBodyRaw;
    } });
  const result = await f.post({ ...validRequest(), input: [{ role: "user", content: secret }] });
  assert.equal(result.status, 409); assert.equal(observed, sent); assert.equal(JSON.parse(observed).input[0].content, secret); assert.ok(observed.includes(grant.grant_token));
  assert.equal(result.raw, refusal); assert.deepEqual(logs, []); assert.deepEqual(f.calls, { forward: 1, completed: 0 });
});

test("provider HTTP reports prepare grant rejection without invoking forward", { timeout: 10000 }, async t => {
  const f = await fixture(t);
  const result = await f.post({ ...validRequest(), model: "ungranted-model" });
  rejected(result, "team_model_grant_mismatch", "prepare", false);
  assert.deepEqual(f.calls, { forward: 0, completed: 0 });
  assert.equal(result.raw.includes(f.provider.token), false);
});

test("provider HTTP reports real history projection rejection without changing committed history", { timeout: 10000 }, async t => {
  const h = historyFixture();
  const input = '{"type":"message","role":"user","content":"read fixture"}';
  const call = '{"type":"function_call","call_id":"original-call","name":"team_read_file","arguments":"{}"}';
  h.history.prepare([input], "first-step");
  h.history.complete("first-step", [call]);
  const original = h.raw();
  const f = await fixture(t, { history: h.history });
  const result = await f.post({ ...validRequest(), input: [JSON.parse(input), { ...JSON.parse(call), name: "team_other" }] });
  rejected(result, "team_native_history_projection_changed", "prepare", false);
  assert.deepEqual(f.calls, { forward: 0, completed: 0 });
  assert.equal(h.raw(), original);
});

test("provider HTTP distinguishes response-header and SSE validation failures after one forward", { timeout: 15000 }, async t => {
  await t.test("invalid step header is a response failure", async t => {
    const f = await fixture(t, { forward: async () => response(completed, secret) });
    rejected(await f.post(), "team_model_step_invalid", "response", true);
    assert.deepEqual(f.calls, { forward: 1, completed: 0 });
  });
  await t.test("missing SSE terminal retains pending history and never commits partial content", async t => {
    const h = historyFixture();
    const body = 'data: ' + JSON.stringify({ type: "response.created", response: { status: "in_progress", output: [], debug: secret } }) + "\n\n";
    const f = await fixture(t, { history: h.history, forward: async () => response(body) });
    rejected(await f.post(), "team_model_terminal_missing", "validate_response", true);
    assert.deepEqual(f.calls, { forward: 1, completed: 0 });
    const stored = JSON.parse(h.raw()!);
    assert.equal(stored.pending, "diagnostic-step");
    assert.equal(stored.pendingStepId, stepId);
    assert.deepEqual(stored.items, []);
    assert.throws(() => h.history.prepare([], "unapproved-replay"), /reconciliation/);
    assert.equal(f.calls.forward, 1);
  });
});

test("provider HTTP never exposes unknown exceptions and records actual forward invocation", { timeout: 20000 }, async t => {
  await t.test("unknown authority exception before forward", async t => {
    const f = await fixture(t, { assertAuthority: () => { throw Error(secret); } });
    rejected(await f.post(), "team_owned_provider_rejected", "prepare", false);
    assert.deepEqual(f.calls, { forward: 0, completed: 0 });
  });
  await t.test("forward exception with secret-bearing allowed-code prefix is still generic", async t => {
    const f = await fixture(t, { forward: async () => { throw Error("team_model_terminal_missing " + secret); } });
    rejected(await f.post(), "team_owned_provider_rejected", "forward", true);
    assert.deepEqual(f.calls, { forward: 1, completed: 0 });
  });
  await t.test("commit callback exception remains generic after full response", async t => {
    const f = await fixture(t, { onCompletedResponse: () => { throw Error(secret); } });
    rejected(await f.post(), "team_owned_provider_rejected", "commit_response", true);
    assert.deepEqual(f.calls, { forward: 1, completed: 1 });
  });
  await t.test("rejection does not invoke an exception message getter", async t => {
    let getterCalls = 0;
    const error = new Error("synthetic failure");
    Object.defineProperty(error, "message", { get() { getterCalls++; throw Error(secret); } });
    const f = await fixture(t, { forward: async () => { throw error; } });
    rejected(await f.post(), "team_owned_provider_rejected", "forward", true);
    assert.equal(getterCalls, 0);
    assert.deepEqual(f.calls, { forward: 1, completed: 0 });
  });
});

test("provider HTTP preserves successful SSE bytes and completes exactly once", { timeout: 10000 }, async t => {
  const f = await fixture(t);
  const result = await f.post();
  assert.equal(result.status, 200);
  assert.equal(result.headers["content-type"], "text/event-stream");
  assert.equal(result.raw, completed);
  assert.deepEqual(f.calls, { forward: 1, completed: 1 });
});

test("actual before-forward rejection emits a fixed durable diagnostic before native loses details", async t => {
  const facts: unknown[] = [];
  const f = await fixture(t, { beforeForward: async () => { throw Error("team_role_attempt_not_forwarded_projection_changed"); },
    onLocalRejection: fact => { facts.push(fact); } });
  rejected(await f.post(), "team_role_attempt_not_forwarded_projection_changed", "before_forward", false);
  assert.equal(facts.length, 1);
  const fact = facts[0] as Record<string, unknown>;
  assert.deepEqual(Object.keys(fact).sort(), ["forwardInvoked", "observedAtMs", "phase", "reason"]);
  assert.equal(fact.reason, "team_role_attempt_not_forwarded_projection_changed");
  assert.equal(fact.phase, "before_forward"); assert.equal(fact.forwardInvoked, false); assert.ok(Number.isSafeInteger(fact.observedAtMs));
  assert.deepEqual(f.calls, { forward: 0, completed: 0 });
  assert.equal(JSON.stringify(facts).includes(grant.grant_token), false);
});

test("diagnostic persistence failure never invokes forward or leaks callback exceptions", async t => {
  const f = await fixture(t, { beforeForward: async () => { throw Error("team_role_attempt_not_forwarded_projection_changed"); },
    onLocalRejection: () => { throw Error(secret); } });
  rejected(await f.post(), "team_role_attempt_not_forwarded_projection_changed", "before_forward", false);
  assert.deepEqual(f.calls, { forward: 0, completed: 0 });
});

test("report correction refusal preserves fixed cause before the native HTTP error and never invokes forward",async t=>{
  for(const reason of ["team_report_correction_prompt_changed","team_report_preparation_input_changed"]){
    const facts:unknown[]=[];
    const f=await fixture(t,{prepareHistory:()=>{throw Error(reason);},onLocalRejection:fact=>facts.push(fact)});
    rejected(await f.post(),reason,"prepare",false);
    assert.equal(facts.length,1);assert.deepEqual(f.calls,{forward:0,completed:0});
    assert.equal(JSON.stringify(facts).includes(grant.grant_token),false);
  }
});
