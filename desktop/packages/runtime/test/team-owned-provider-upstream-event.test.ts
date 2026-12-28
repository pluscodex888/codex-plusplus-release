import assert from "node:assert/strict";
import test from "node:test";
import { TeamOwnedProvider, validateTeamModelSSE, completedTeamModelResponse } from "../src/team/team-owned-provider";

const frame = (value: unknown) => "data: " + JSON.stringify(value) + "\r\n\r\n";
const chunk = () => ({ id: "synthetic-response", model: "fixture-model", object: "chat.completion.chunk", created: 1792607152,
  choices: [{ index: 0, delta: { role: "assistant", content: "" }, finish_reason: null, logprobs: null }],
  usage: { prompt_tokens: 12, completion_tokens: 2, total_tokens: 14, prompt_tokens_details: { cached_tokens: 0 },
    completion_tokens_details: { reasoning_tokens: 1 }, credit: 0.1 } });
const metadata = () => { const upstream = chunk(); return { type: "response.upstream_event", sequence_number: 3, upstream, upstream_sse: frame(upstream) }; };
const tool = { type: "function_call", id: "fc_fixture", call_id: "call_fixture", name: "team_verify_task_files", arguments: '{"unicode":"保留","escaped":"a\\nb"}' };
const first = frame({ type: "response.created", response: { status: "in_progress", output: [] } });
const ending = frame({ type: "response.output_item.added", output_index: 0, item: { ...tool, arguments: "" } })
  + frame({ type: "response.function_call_arguments.delta", output_index: 0, item_id: tool.id, delta: tool.arguments })
  + frame({ type: "response.output_item.done", output_index: 0, item: tool })
  + frame({ type: "response.completed", response: { status: "completed", output: [tool] } });
const allowed = new Set([tool.name]);

test("quota telemetry is passive; malformed or executable quota fields remain rejected",async t=>{
  const quota=()=>({model:"glm-5.3-flash",percent:0,reset_at:"1793994596",shared_models:[]});
  const event:any=metadata();event.upstream.usage.quota=quota();event.upstream_sse=frame(event.upstream);
  assert.equal(validateTeamModelSSE(first+frame(event)+ending,allowed),first+ending);
  for(const [name,change] of Object.entries({
    executable:(q:any)=>q.tool_calls=[],wrongType:(q:any)=>q.percent="0",outOfRange:(q:any)=>q.percent=101,
    invalidReset:(q:any)=>q.reset_at="tomorrow",nestedModel:(q:any)=>q.shared_models=[{name:"tool"}],
    tooManyModels:(q:any)=>q.shared_models=Array(129).fill("glm-5.3-flash"),missingField:(q:any)=>delete q.model
  }))await t.test(name,()=>{const bad:any=structuredClone(event);change(bad.upstream.usage.quota);bad.upstream_sse=frame(bad.upstream);assert.throws(()=>validateTeamModelSSE(first+frame(bad)+ending,allowed),/upstream_event_invalid/)});
});

test("empty upstream metadata projects only that frame; executable frames and original terminal stay exact", () => {
  const raw = first + frame(metadata()) + ending;
  assert.equal(validateTeamModelSSE(raw, allowed), first + ending);
  assert.deepEqual(completedTeamModelResponse(raw), completedTeamModelResponse(first + ending));
  assert.equal(validateTeamModelSSE(first + ending, allowed), first + ending);
});

const nullFunctionMetadata = () => {
  const upstream = { ...chunk(), choices: [{ index: 0, delta: { role: "assistant", function_call: null }, finish_reason: null, logprobs: null }], usage: null };
  return { type: "response.upstream_event", sequence_number: 3, upstream, upstream_sse: frame(upstream) };
};

test("59 consecutive null function metadata frames and the existing empty content frame preserve executable bytes", () => {
  const meta = Array.from({ length: 59 }, (_, index) => frame({ ...nullFunctionMetadata(), sequence_number: index + 3 })).join("");
  const raw = first + meta + frame(metadata()) + ending;
  assert.equal(validateTeamModelSSE(raw, allowed), first + ending);
  assert.deepEqual(completedTeamModelResponse(raw), completedTeamModelResponse(first + ending));
});

test("null function metadata accepts no executable, error, usage or nested wire ambiguity", async t => {
  const mutations: Record<string, (event: any) => void> = {
    functionObject: e => { e.upstream.choices[0].delta.function_call = {}; },
    functionString: e => { e.upstream.choices[0].delta.function_call = ""; },
    toolCallsEmpty: e => { e.upstream.choices[0].delta.tool_calls = []; },
    toolCalls: e => { e.upstream.choices[0].delta.tool_calls = [{ function: { name: tool.name, arguments: "{}" } }]; },
    content: e => { e.upstream.choices[0].delta.content = ""; },
    missingFunction: e => { delete e.upstream.choices[0].delta.function_call; },
    role: e => { e.upstream.choices[0].delta.role = "user"; },
    missingRole: e => { delete e.upstream.choices[0].delta.role; },
    error: e => { e.upstream.error = { code: "failed" }; },
    deltaError: e => { e.upstream.choices[0].delta.error = null; },
    outerError: e => { e.error = null; },
    usageObject: e => { e.upstream.usage = {}; },
    missingUsage: e => { delete e.upstream.usage; },
    terminal: e => { e.upstream.choices[0].finish_reason = "function_call"; },
    extraChoice: e => { e.upstream.choices.push(e.upstream.choices[0]); },
    mismatchedWire: e => { e.upstream_sse = frame({ ...e.upstream, model: "different" }); },
    secondWireFrame: e => { e.upstream_sse += frame({ type: "response.failed" }); },
    wireEventLine: e => { e.upstream_sse = "event: error\n" + e.upstream_sse; },
    duplicateWireKey: e => { e.upstream_sse = 'data: {"id":"first","id":"second"}\n\n'; },
  };
  for (const [name, mutate] of Object.entries(mutations)) await t.test(name, () => {
    const event = nullFunctionMetadata(); mutate(event);
    if (!["mismatchedWire", "secondWireFrame", "wireEventLine", "duplicateWireKey"].includes(name)) event.upstream_sse = frame(event.upstream);
    assert.throws(() => validateTeamModelSSE(first + frame(event) + ending, allowed), /team_model_upstream_event_invalid/);
  });
  assert.throws(() => validateTeamModelSSE(first + ending + frame(nullFunctionMetadata()), allowed), /event_after_terminal/);
  assert.throws(() => validateTeamModelSSE(first + frame(nullFunctionMetadata()) + ending, new Set()), /tool_denied/);
});

test("upstream metadata rejects every extra executable or error meaning and mismatched nested wire", async t => {
  const mutations: Record<string, (event: any) => void> = {
    content: e => { e.upstream.choices[0].delta.content = "not empty"; },
    tool: e => { e.upstream.choices[0].delta.tool_calls = []; },
    function: e => { e.upstream.choices[0].delta.function_call = {}; },
    error: e => { e.upstream.error = { code: "failed" }; },
    terminal: e => { e.upstream.choices[0].finish_reason = "stop"; },
    extraChoice: e => { e.upstream.choices.push(e.upstream.choices[0]); },
    role: e => { e.upstream.choices[0].delta.role = "user"; },
    logprobs: e => { e.upstream.choices[0].logprobs = {}; },
    outerTool: e => { e.item = tool; },
    negativeUsage: e => { e.upstream.usage.total_tokens = -1; },
    hiddenUsage: e => { e.upstream.usage.error = "failed"; },
    hiddenDetail: e => { e.upstream.usage.prompt_tokens_details.tool_calls = 0; },
    nonNumeric: e => { e.upstream.usage.credit = "0.1"; },
    fractionSequence: e => { e.sequence_number = 1.5; },
    mismatchedWire: e => { e.upstream_sse = frame({ ...e.upstream, model: "different" }); },
    secondWireFrame: e => { e.upstream_sse += frame({ type: "response.failed" }); },
    wireEventLine: e => { e.upstream_sse = "event: error\n" + e.upstream_sse; },
    duplicateWireKey: e => { e.upstream_sse = 'data: {"id":"first","id":"second"}\n\n'; },
  };
  for (const [name, mutate] of Object.entries(mutations)) await t.test(name, () => {
    const event = metadata(); mutate(event);
    // For semantic mutations, prove rejection even when both representations match.
    if (!["mismatchedWire", "secondWireFrame", "wireEventLine", "duplicateWireKey"].includes(name)) event.upstream_sse = frame(event.upstream);
    assert.throws(() => validateTeamModelSSE(first + frame(event) + ending, allowed), /team_model_upstream_event_invalid/);
  });
});

test("unknown events, post-terminal metadata, unauthorized tools and changed arguments remain rejected", () => {
  assert.throws(() => validateTeamModelSSE(first + frame({ type: "response.other" }) + ending, allowed), /event_denied/);
  assert.throws(() => validateTeamModelSSE(first + ending + frame(metadata()), allowed), /event_after_terminal/);
  assert.throws(() => validateTeamModelSSE(first + frame(metadata()) + ending, new Set()), /tool_denied/);
  assert.throws(() => validateTeamModelSSE((first + frame(metadata()) + ending).replace('"delta":"{', '"delta":"x{'), allowed), /arguments_changed/);
});

test("actual provider handler saves original bytes and commits once before delivering projected bytes", async t => {
  const raw = first + frame(metadata()) + ending, observations: string[] = [], commits: string[] = [];
  const provider = new TeamOwnedProvider({ grant: { run_id: "a".repeat(32), task_id: "b".repeat(32), grant_id: "c".repeat(32),
    grant_token: "synthetic", client_instance_id: "fixture", model: "fixture-model", reasoning_effort: "high", bundle_digest: "d".repeat(64) },
    tools: [{ type: "function", name: tool.name, description: "fixture", inputSchema: {} }], assertAuthority() {},
    nextStepIdempotencyKey: () => "fixture-request", forward: async () => new Response(raw, { headers: { "X-AiOpenTool-Team-Step-Id": "e".repeat(32) } }),
    onResponseObservation: v => { observations.push(v.body); }, onCompletedResponse: (_id, value) => { commits.push(value); } });
  t.after(async () => { provider.close(); await provider.join(); });
  const base = await provider.listen();
  const result = await fetch(base + "/responses", { method: "POST", headers: { Authorization: "Bearer " + provider.token },
    body: JSON.stringify({ model: "fixture-model", reasoning: { effort: "high" }, input: [], stream: true }) });
  assert.equal(result.status, 200); assert.equal(await result.text(), first + ending);
  assert.deepEqual(observations, [raw]); assert.deepEqual(commits, [completedTeamModelResponse(raw).responseRaw]);
});
