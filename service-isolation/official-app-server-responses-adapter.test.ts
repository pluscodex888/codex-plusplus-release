import assert from "node:assert/strict";
import test from "node:test";
import {
  OfficialAppServerResponsesAdapter,
  buildOfficialAppServerPlan,
  formatResponsesSseEvent,
  mapResponsesInputToAppServerInput,
  mapResponsesToolsToAppServerDynamicTools,
  projectAppServerNotification,
  responsesStandaloneToolOutput,
} from "./official-app-server-responses-adapter.js";
import { OfficialToolCompatibility } from "./official-app-server-tool-compat.js";
import type { OfficialAppServerAdapterTurn, OfficialAppServerResponsesTransport } from "./official-app-server-responses-adapter.js";
import type { JsonRpcNotification, JsonRpcServerRequest } from "./official-app-server-http-bridge.js";

type NotificationProjectionState = Parameters<typeof projectAppServerNotification>[1];

test("receipt extraction preserves the client's exact object without copying call metadata", () => {
  for (const type of ["function_call_output", "custom_tool_call_output"]) {
    const call = { type: type.replace("_output", ""), call_id: "call-original", name: "lookup", namespace: "original" };
    const receipt = { type, call_id: call.call_id, output: "original result" };
    const input = [call, receipt];
    assert.strictEqual(responsesStandaloneToolOutput({ input }), receipt);
    assert.deepEqual(Object.keys(receipt), ["type", "call_id", "output"]);
    const explicit = { ...receipt, name: "caller-provided", namespace: "caller-provided" };
    assert.strictEqual(responsesStandaloneToolOutput({ input: [call, explicit] }), explicit);
    assert.strictEqual(responsesStandaloneToolOutput({ tool_output: receipt, input }), receipt);
  }
});

test("native compaction uses standard output events and preserves its opaque checkpoint", () => {
  const state: NotificationProjectionState = { responseId: "checkpoint-response", itemId: "message", text: "", outputStarted: false, completed: false };
  const item = { type: "compaction", id: "checkpoint", encrypted_content: "synthetic-native-opaque-checkpoint" };
  const events = projectAppServerNotification({ method: "rawResponseItem/completed", params: { item } }, state);
  assert.deepEqual(events.map(event => event.type), ["response.created", "response.output_item.added", "response.output_item.done"]);
  assert.deepEqual(events.at(-1)?.item, item);
  const terminal = projectAppServerNotification({ method: "turn/completed", params: { turn: { status: "completed" } } }, state);
  assert.deepEqual(terminal.at(-1)?.response.output, [item]);
});

test('raw native catalog accepts omitted and empty tools without inheriting a previous directory',()=>{
  for(const tools of [undefined,null,[]]){
    const plan=buildOfficialAppServerPlan({input:'hello',...(tools===undefined?{}:{tools})},undefined,{nativeRawToolCatalog:true});
    assert.deepEqual(plan.dynamicTools,[{type:'rawCatalog',tools:[]}]);
    assert.deepEqual(plan.threadStart?.params.dynamicTools,[{type:'rawCatalog',tools:[]}]);
  }
  assert.throws(()=>buildOfficialAppServerPlan({input:'hello',tools:{}},undefined,{nativeRawToolCatalog:true}),/tools_invalid/);
});

test("native image UI is not a Responses history item; original call and receipt remain complete", () => {
  const state: NotificationProjectionState = { responseId: "image-response", itemId: "message", text: "", outputStarted: false, completed: false };
  const native = { type: "imageGeneration", id: "native-image", status: "completed", result: "iVBORw0KGgo=",
    revisedPrompt: "Blue boat", savedPath: "C:\\server-only\\image.png", failure: null };
  const notification = { method: "item/completed", params: { item: native } };
  const first = projectAppServerNotification(notification, state);
  const duplicate = projectAppServerNotification(notification, state);
  assert.deepEqual(first, []);
  assert.deepEqual(duplicate, []);
  assert.ok(!JSON.stringify(first).includes("server-only"));
  assert.equal(state.outputItems?.length, undefined);
  assert.equal(native.savedPath, "C:\\server-only\\image.png");
  const failed = projectAppServerNotification({ method: "item/completed", params: { item: { ...native, id: "failed-image", status: "failed", result: "", failure: { type: "usageLimitExceeded" } } } }, state);
  assert.equal(failed.some(e => e.type === "response.output_item.done"), false);
  const call = { type: "function_call", id: "fc_original", call_id: "call_original", namespace: "image_gen", name: "imagegen",
    arguments: '{"prompt":"Blue boat","transparent_background":false}', internal_chat_message_metadata_passthrough: { turn_id: "turn-original", opaque: "original" } };
  const receipt = { type: "function_call_output", id: "fco_original", call_id: "call_original", output: [
    { type: "input_image", image_url: `data:image/png;base64,${native.result}`, detail: "original" },
    { type: "input_text", text: "original receipt" },
  ], internal_chat_message_metadata_passthrough: { turn_id: "turn-original" } };
  const raw = (item: Record<string, unknown>) => projectAppServerNotification({ method: "rawResponseItem/completed", params: { item } }, state);
  assert.deepEqual(raw(call), []);
  assert.ok(raw(receipt).every(e => e.type === "response.created"));
  assert.deepEqual(raw(receipt), []);
  assert.deepEqual(state.outputItems, [call, receipt]);
  const terminal = projectAppServerNotification({ method: "turn/completed", params: { turn: { status: "completed" } } }, state);
  assert.deepEqual(terminal.at(-1)?.response.output, [call, receipt]);
  assert.ok(!terminal.some(e => e.type === "response.output_item.done"), "completed native calls must not execute again");
  assert.ok(!JSON.stringify(terminal).includes('"image_generation_call"'));
  assert.equal(state.nativeImageCalls?.size, 0);
});

class HistoryTransport implements OfficialAppServerResponsesTransport {
  readonly calls: Array<{ method: string; params: Record<string, unknown> }> = [];
  async request(method: string, params: Record<string, unknown> = {}): Promise<unknown> {
    this.calls.push({ method, params });
    if (method === "thread/start") return { thread: { id: "thread-history" } };
    if (method === "thread/inject_items") return {};
    if (method === "turn/start" || method === "turn/steer") return { turn: { id: `turn-${this.calls.length}` } };
    throw new Error(`unexpected_${method}`);
  }
  subscribe(_listener: (notification: JsonRpcNotification) => void): () => void { return () => {}; }
}

class NativeReasoningHistoryTransport extends HistoryTransport {
  readonly preserveNativeReasoning = true;
}

class CheckpointBoundaryTransport implements OfficialAppServerResponsesTransport {
  readonly calls: Array<{ method: string; params: Record<string, unknown> }> = [];
  private threadSequence = 0;
  private readonly listeners = new Set<(notification: JsonRpcNotification) => void>();
  async request(method: string, params: Record<string, unknown> = {}): Promise<unknown> {
    this.calls.push({ method, params });
    if (method === "thread/start") return { thread: { id: `thread-checkpoint-${++this.threadSequence}` } };
    if (method === "thread/inject_items") return {};
    if (method === "turn/start") return { turn: { id: `turn-checkpoint-${this.calls.length}` } };
    if (method === "turn/interrupt") return {};
    throw new Error(`unexpected_${method}`);
  }
  subscribe(listener: (notification: JsonRpcNotification) => void): () => void {
    this.listeners.add(listener); return () => this.listeners.delete(listener);
  }
  complete(threadId: string, turnId: string): void {
    for (const listener of this.listeners) listener({ method: "turn/completed", params: { threadId, turnId, turn: { id: turnId, status: "completed" } } });
  }
}

class ToolTransport implements OfficialAppServerResponsesTransport {
  readonly calls: Array<{ method: string; params: Record<string, unknown> }> = [];
  readonly responses: Array<{ id: string | number; result?: unknown; error?: Record<string, unknown> }> = [];
  private readonly notificationListeners = new Set<(notification: JsonRpcNotification) => void>();
  private readonly requestListeners = new Set<(request: JsonRpcServerRequest) => void>();
  async request(method: string, params: Record<string, unknown> = {}): Promise<unknown> {
    this.calls.push({ method, params });
    if (method === "thread/start") return { thread: { id: "thread-tools" } };
    if (method === "thread/inject_items") return {};
    if (method === "turn/start" || method === "turn/steer") return { turn: { id: "turn-tools" } };
    throw new Error(`unexpected_${method}`);
  }
  subscribe(listener: (notification: JsonRpcNotification) => void): () => void { this.notificationListeners.add(listener); return () => this.notificationListeners.delete(listener); }
  subscribeServerRequest(listener: (request: JsonRpcServerRequest) => void): () => void { this.requestListeners.add(listener); return () => this.requestListeners.delete(listener); }
  respondServerRequest(id: string | number, result?: unknown, error?: Record<string, unknown>): void { this.responses.push({ id, result, error }); }
  emitRequest(request: JsonRpcServerRequest): void { for (const listener of this.requestListeners) listener(request); }
  emitNotification(notification: JsonRpcNotification): void { for (const listener of this.notificationListeners) listener(notification); }
}

class RawCustomCandidateTransport extends ToolTransport {
  readonly nativeToolDelegation = true;
  readonly nativeRawCustomTools = true;
}

class RawCatalogCallbackTransport extends ToolTransport {
  readonly nativeToolDelegation = true;
  readonly nativeRawToolCatalog = true;
}

test('leading callback directory is registered under caller_tools before raw catalog selection', async () => {
  const transport = new RawCatalogCallbackTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const callbacks = ['wait', 'request_user_input'].map(name => ({ type: 'function', name,
    parameters: { type: 'object', properties: {}, additionalProperties: false } }));
  const turn = await adapter.start({ input: [
    { type: 'additional_tools', role: 'developer', id: 'current-callbacks', tools: callbacks },
    { type: 'message', role: 'user', content: 'continue' },
  ] });
  const start = transport.calls.find(call => call.method === 'thread/start');
  assert.deepEqual(start?.params.dynamicTools, [{ type: 'namespace', name: 'caller_tools',
    description: 'Tools handled by the calling application.', tools: callbacks.map(tool => ({
      type: 'function', name: tool.name, description: '', inputSchema: tool.parameters,
    })) }]);
  assert.equal(JSON.stringify(start?.params.dynamicTools).includes('rawCatalog'), false);
  turn.close();
});

test("a cache-only continuation cannot run on a thread configured for live search", async () => {
  const transport = new CheckpointBoundaryTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-search" });
  const first = await adapter.start({ input: "one", tools: [{ type: "web_search" }] });
  transport.complete(first.threadId, first.turnId!);
  const created = await first.nextEvent();
  const id = created?.response_id;
  assert.equal(typeof id, "string");
  const cached = [{ type: "web_search", external_web_access: false }];
  await assert.rejects(adapter.start({ previous_response_id: id, input: "two", tools: cached }),
    { message: "official_app_server_dynamic_tools_change_unsupported" });
  assert.equal(transport.calls.filter(c => c.method === "turn/start").length, 1);
});

test("cache-only restriction on a receipt is checked before releasing its tool wait", async () => {
  const transport = new ToolTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "pending-search" });
  const first = await adapter.start({ input: "one", tools: [{ type: "web_search" }] });
  transport.emitRequest({ id: 9, method: "item/tool/call", params: {
    threadId: first.threadId, turnId: first.turnId, callId: "pending", tool: "lookup", arguments: {},
  } });
  const id = (await first.nextEvent())?.response_id;
  assert.equal(typeof id, "string");
  const request = { previous_response_id: id, input: [{ type: "function_call_output", call_id: "pending", output: "data" }] };
  await assert.rejects(adapter.start({ ...request, tools: [{ type: "web_search", external_web_access: false }] }),
    { message: "official_app_server_dynamic_tools_change_unsupported" });
  assert.equal(transport.responses.length, 0);
  await adapter.start(request);
  assert.equal(transport.responses.length, 1);
  first.close();
});

test("offline adapter maps only a user text item to turn/start", () => {
  const plan = buildOfficialAppServerPlan({
    model: "gpt-6",
    instructions: "Use short answers",
    reasoning: { effort: "low" },
    input: [{ type: "message", role: "user", content: "Q7" }],
  });
  assert.equal(plan.threadStart?.method, "thread/start");
  assert.equal(plan.threadStart?.params.baseInstructions, "Use short answers");
  assert.equal(plan.turnStart.params.effort, "low");
  assert.deepEqual(plan.turnStart.params.input, [{ type: "text", text: "Q7" }]);
  assert.deepEqual(plan.mappedInput, [{ type: "text", text: "Q7" }]);
});

test("Responses function and namespace tools map to official thread/start dynamicTools", () => {
  const functionTool = { type: "function", name: "lookup", description: "Look up", parameters: { type: "object", properties: { q: { type: "string" } } } };
  const namespaceTool = { type: "namespace", name: "files", description: "Files", tools: [functionTool] };
  assert.deepEqual(mapResponsesToolsToAppServerDynamicTools([functionTool, namespaceTool]), [
    { type: "function", name: "lookup", description: "Look up", inputSchema: functionTool.parameters },
    { type: "namespace", name: "files", description: "Files", tools: [{ type: "function", name: "lookup", description: "Look up", inputSchema: functionTool.parameters }] },
  ]);
  const plan = buildOfficialAppServerPlan({
    tools: [functionTool],
    input: [{ type: "message", role: "user", content: "run" }],
  });
  assert.deepEqual(plan.threadStart?.params.dynamicTools, plan.dynamicTools);
});

test("official functions and collaboration namespaces keep their native names", () => {
  const functions = { type: "namespace", name: "functions", tools: [], description: "" };
  const collaboration = { type: "namespace", name: "collaboration", tools: [], description: "" };
  const compat = new OfficialToolCompatibility([functions, collaboration]);
  assert.deepEqual(compat.tools, [functions, collaboration]);
  assert.equal(compat.namespaces.size, 0);
  assert.equal(JSON.stringify(compat.tools).includes("client_ns_"), false);
});

test("wrapping the caller's exec preserves a different namespace's historical exec and receipt", () => {
  const call = { type: "custom_tool_call", name: "exec", input: "fixture", call_id: "caller" };
  const other = { ...call, namespace: "functions", call_id: "native" };
  const receipt = { type: "custom_tool_call_output", call_id: "caller", output: "caller value" };
  const otherReceipt = { ...receipt, call_id: "native", output: "native value" };
  const user = { type: "message", role: "user", content: "continue" };
  const input = [other, call, receipt, otherReceipt, user];
  const before = structuredClone(input);
  const plan = buildOfficialAppServerPlan({ tools: [{ type: "custom", name: "exec" }], input });
  const alias = plan.dynamicTools?.[0].name;
  assert.ok(alias);
  assert.deepEqual(plan.historyItems, [
    other,
    { type: "function_call", name: alias, arguments: JSON.stringify({input: "fixture"}), call_id: "caller" },
    { ...receipt, type: "function_call_output" },
    otherReceipt,
  ]);
  assert.deepEqual(input, before);
});

test("a function in another namespace keeps its name, arguments and result stream when it matches a caller alias", () => {
  const caller = { type: "custom", name: "exec" };
  const alias = new OfficialToolCompatibility([caller]).tools[0].name;
  const namespacedFunction = { type: "function", name: alias, parameters: { type: "object", properties: {} } };
  const compat = new OfficialToolCompatibility([caller, { type: "namespace", name: "files", tools: [namespacedFunction] }]);
  const item = { type: "function_call", id: "foreign", name: alias, namespace: "files", arguments: "{}" };
  const events = [
    { type: "response.output_item.added", item: { ...item, arguments: "" } },
    { type: "response.function_call_arguments.delta", item_id: item.id, delta: "{}" },
    { type: "response.function_call_arguments.done", item_id: item.id, arguments: "{}" },
    { type: "response.output_item.done", item },
    { type: "response.completed", response: { output: [item] } },
  ];
  assert.deepEqual(compat.clientEvents(events), events);
  const topLevel = { type: "function_call", id: "caller", name: alias, arguments: JSON.stringify({ input: "caller script" }) };
  assert.deepEqual(compat.clientItem(topLevel), { type: "custom_tool_call", id: "caller", name: "exec", input: "caller script" });
});

test("raw custom candidate capability keeps the exact declaration at thread/start", async () => {
  const raw = { type: "custom", name: "apply_patch", description: "Apply the supplied patch exactly.",
    format: { type: "text", syntax: "plain", definition: "patch text" } };
  const transport = new RawCustomCandidateTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const turn = await adapter.start({ tools: [raw], input: "run" });
  assert.deepEqual(transport.calls.find(call => call.method === "thread/start")?.params.dynamicTools, [raw]);
  assert.equal(Object.hasOwn(transport.calls.find(call => call.method === "thread/start")?.params ?? {}, "config"), false);
  turn.close();
});

test("raw custom candidate history keeps call and receipt objects unchanged", () => {
  const call = { type: "custom_tool_call", id: "raw-call-item", call_id: "raw-call", name: "apply_patch", input: "patch text", status: "completed" };
  const receipt = { type: "custom_tool_call_output", call_id: "raw-call", name: "apply_patch", output: [{ type: "input_text", text: "applied" }] };
  const plan = buildOfficialAppServerPlan({
    tools: [{ type: "custom", name: "apply_patch", description: "Exact tool", format: { type: "text", syntax: "plain", definition: "patch text" } }],
    input: [call, receipt, { type: "message", role: "user", content: "next" }],
  }, "raw-history-thread", { nativeRawCustomTools: true });
  assert.deepEqual(plan.historyItems, [call, receipt]);
  assert.deepEqual(plan.historyInject?.params, { threadId: "raw-history-thread", items: [call, receipt] });
  assert.deepEqual(plan.mappedInput, [{ type: "text", text: "next" }]);
  assert.equal(plan.toolOutput, undefined);
});

test("unsupported built-in Responses tools are rejected instead of dropped", () => {
  assert.throws(() => mapResponsesToolsToAppServerDynamicTools([{ type: "web_search_preview" }]), /official_app_server_tool_unsupported/);
});

test("offline adapter rejects assistant history instead of silently rewriting it", () => {
  assert.throws(() => mapResponsesInputToAppServerInput([
    { type: "message", role: "assistant", content: "previous answer" },
  ]), /official_app_server_history_unsupported/);
  assert.throws(() => mapResponsesInputToAppServerInput([
    { type: "message", role: "user", content: [{ type: "input_audio", input_audio: { data: "YmFzZTY0", format: "wav" } }] },
  ]), /official_app_server_audio_url_invalid/);
});

test("raw history is only preserved with explicit opt-in and is injected before the turn", () => {
  const plan = buildOfficialAppServerPlan({
    input: [
      { type: "message", role: "assistant", content: [{ type: "output_text", text: "previous answer" }] },
      { type: "message", role: "user", content: "next question" },
    ],
  }, "thread-test", { allowRawHistory: true });
  assert.deepEqual(plan.historyItems, [{ type: "message", role: "assistant", content: [{ type: "output_text", text: "previous answer" }] }]);
  assert.deepEqual(plan.historyInject, {
    method: "thread/inject_items",
    params: { threadId: "thread-test", items: plan.historyItems },
  });
  assert.deepEqual(plan.mappedInput, [{ type: "text", text: "next question" }]);
});

test("legacy custom function ids are omitted before Responses history injection", () => {
  const call = { type: "function_call", id: "ctc_call_db741645b99345c0b35a68930cb65079",
    call_id: "call-legacy", name: "wait", arguments: "{}" };
  const receipt = { type: "function_call_output", id: "ctco_call_db741645b99345c0b35a68930cb65079",
    call_id: "call-legacy", output: "done" };
  const plan = buildOfficialAppServerPlan({
    input: [call, receipt, { type: "message", role: "user", content: "continue" }],
  }, "thread-legacy-id");
  assert.deepEqual(plan.historyItems, [
    { type: "function_call", call_id: "call-legacy", name: "wait", arguments: "{}" },
    { type: "function_call_output", call_id: "call-legacy", output: "done" },
  ]);
  assert.deepEqual(plan.mappedInput, [{ type: "text", text: "continue" }]);
});

test("official stdio transport marker preserves readable reasoning item fields", async () => {
  const reasoning = { type: "reasoning", id: "rs-readable", summary: [], content: [{ type: "reasoning_text", text: "keep this native item" }] };
  const transport = new NativeReasoningHistoryTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-readable-reasoning" });
  await adapter.start({ input: [reasoning, { type: "message", role: "user", content: "continue" }] });
  assert.deepEqual(transport.calls.find(call => call.method === "thread/inject_items")?.params, {
    threadId: "thread-history", items: [reasoning],
  });
});

test("client-owned compaction starts a fresh app-server thread before readback", async () => {
  const transport = new CheckpointBoundaryTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-checkpoint" });
  const first = await adapter.start({ input: [{ type: "message", role: "user", content: "store marker" }] });
  transport.complete(first.threadId, first.turnId!);
  await (first as any).completion;
  const checkpoint = { type: "compaction", id: "cp-1", encrypted_content: "opaque-checkpoint" };
  const second = await adapter.start({ input: [checkpoint, { type: "message", role: "user", content: "recall marker" }] });
  assert.notEqual(second.threadId, first.threadId);
  assert.deepEqual(transport.calls.filter(call => call.method === "thread/inject_items").at(-1)?.params, {
    threadId: second.threadId, items: [checkpoint],
  });
  assert.deepEqual(second.plan.turnStart.params.input, [{ type: "text", text: "recall marker" }]);
});

test("full raw history is the default and keeps reasoning/tool fields opaque", () => {
  const reasoning = { type: "reasoning", id: "rs-1", summary: [{ type: "summary_text", text: "kept" }], encrypted_content: "opaque-blob" };
  const tool = { type: "function_call", id: "fc-1", call_id: "call-1", name: "shell", arguments: "{\"cmd\":\"pwd\"}", namespace: "local" };
  const plan = buildOfficialAppServerPlan({
    input: [
      { type: "message", role: "assistant", content: [{ type: "output_text", text: "before" }] },
      reasoning,
      tool,
      { type: "function_call_output", call_id: "call-1", output: [{ type: "input_text", text: "/tmp" }] },
      { type: "message", role: "user", content: "next" },
    ],
  }, "thread-full");
  assert.deepEqual(plan.historyItems, [
    { type: "message", role: "assistant", content: [{ type: "output_text", text: "before" }] },
    reasoning,
    tool,
    { type: "function_call_output", call_id: "call-1", output: [{ type: "input_text", text: "/tmp" }] },
  ]);
  assert.deepEqual(plan.mappedInput, [{ type: "text", text: "next" }]);
  assert.equal(plan.turnStart.params.toolOutput, undefined);
});

test("tool output and explicit turn steering use the official app-server methods", () => {
  const plan = buildOfficialAppServerPlan({
    input: [{ type: "function_call_output", call_id: "call-1", name: "shell", output: "ok" }],
    expected_turn_id: "turn-active",
  }, "thread-tools");
  assert.equal(plan.turnSteer, undefined);
  assert.deepEqual(plan.turnStart.params, { threadId: "thread-tools", input: [], toolOutput: { name: "shell", output: "ok" } });
  const steer = buildOfficialAppServerPlan({
    input: [{ type: "message", role: "user", content: "continue" }],
    expected_turn_id: "turn-active",
  }, "thread-tools");
  assert.equal(steer.turnSteer?.method, "turn/steer");
  assert.deepEqual(steer.turnSteer?.params, { threadId: "thread-tools", expectedTurnId: "turn-active", input: [{ type: "text", text: "continue" }] });
});

test("server initiated dynamic tool calls are projected and can be answered", async () => {
  const transport = new ToolTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-tools" });
  const turn = await adapter.start({ input: [{ type: "message", role: "user", content: "run it" }] });
  transport.emitRequest({ id: 19, method: "item/tool/call", params: {
    threadId: "thread-tools", turnId: "turn-tools", callId: "call-1", tool: "shell", arguments: { command: "echo ok" },
  } });
  assert.deepEqual(transport.responses, []);
  const first = await turn.nextEvent();
  const added = await turn.nextEvent();
  const argsDelta = await turn.nextEvent();
  const argsDone = await turn.nextEvent();
  assert.equal(first?.type, "response.created");
  assert.equal(added?.type, "response.output_item.added");
  assert.equal((added as any).item.type, "function_call");
  assert.equal(argsDelta?.type, "response.function_call_arguments.delta");
  assert.equal(argsDone?.type, "response.function_call_arguments.done");
  await turn.respondToolCall(19, { success: true, contentItems: [{ type: "inputText", text: "ok" }] });
  assert.deepEqual(transport.responses, [{ id: 19, result: { success: true, contentItems: [{ type: "inputText", text: "ok" }] }, error: undefined }]);
  assert.equal((await turn.nextEvent())?.type, "response.output_item.done");
  const outputAdded = await turn.nextEvent();
  assert.equal(outputAdded?.type, "response.output_item.added");
  assert.deepEqual((outputAdded as any).item.output, "ok");
  const outputDone = await turn.nextEvent();
  assert.equal(outputDone?.type, "response.output_item.done");
  assert.deepEqual((outputDone as any).item.output, "ok");
});

test("dynamic RPC arguments preserve JSON scalar and object types through Responses", async () => {
  for (const value of ['const result = await tools.echo({text:"中文"});', '{"not":"an object"}', { text: "中文" }, [1, "two"], true, 42, null]) {
    const transport = new ToolTransport();
    const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "json-value-fixture" });
    const turn = await adapter.start({ input: [{ type: "message", role: "user", content: "fixture" }] });
    transport.emitRequest({ id: 90, method: "item/tool/call", params: {
      threadId: "thread-tools", turnId: "turn-tools", callId: "scalar-call", tool: "echo", arguments: value,
    } });
    assert.equal((await turn.nextEvent())?.type, "response.created");
    const added = await turn.nextEvent();
    const delta = await turn.nextEvent();
    const done = await turn.nextEvent();
    assert.deepEqual(JSON.parse((added as any).item.arguments), value);
    assert.equal((delta as any).delta, (added as any).item.arguments);
    assert.equal((done as any).arguments, (added as any).item.arguments);
    await turn.respondToolCall(90, { success: true, contentItems: [{ type: "inputText", text: "ok" }] });
    assert.deepEqual(JSON.parse(((await turn.nextEvent()) as any).item.arguments), value);
  }
});

test("a full-session tool receipt routes to the active turn without local execution", async () => {
  const transport = new ToolTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-active-tool" });
  await adapter.start({ input: [{ type: "message", role: "user", content: "run it" }] });
  transport.emitRequest({ id: 20, method: "item/tool/call", params: {
    threadId: "thread-tools", turnId: "turn-tools", callId: "call-20", tool: "shell", arguments: { command: "echo ok" },
  } });
  const continued = await adapter.start({ input: [
    { type: "function_call", call_id: "call-20", name: "shell", arguments: "{\"command\":\"echo ok\"}" },
    { type: "function_call_output", call_id: "call-20", output: "ok" },
  ] });
  assert.equal(continued.threadId, "thread-tools");
  assert.deepEqual(transport.calls.at(-1), { method: "turn/start", params: { threadId: "thread-tools", input: [], toolOutput: { name: "shell", output: "ok" } } });
  assert.deepEqual(transport.responses, []);
});

test("a function call remains in the completed output beside its receipt", async () => {
  const transport = new ToolTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-output" });
  const turn = await adapter.start({ input: [{ type: "message", role: "user", content: "run it" }] });
  transport.emitRequest({ id: 21, method: "item/tool/call", params: {
    threadId: "thread-tools", turnId: "turn-tools", callId: "call-21", tool: "shell", arguments: { command: "echo ok" },
  } });
  for (let index = 0; index < 4; index += 1) await turn.nextEvent();
  await turn.respondToolCall(21, { success: true, contentItems: [{ type: "inputText", text: "ok" }] });
  for (let index = 0; index < 3; index += 1) await turn.nextEvent();
  transport.emitNotification({ method: "turn/completed", params: { threadId: "thread-tools", turnId: "turn-tools", turn: { id: "turn-tools", status: "completed" } } });
  let completed: any;
  for (;;) {
    const event = await turn.nextEvent();
    if (!event) break;
    if (event.type === "response.completed") { completed = event; break; }
  }
  assert.deepEqual(completed.response.output.map((item: any) => item.type), ["function_call", "function_call_output"]);
});

test("server initiated approval requests can be forwarded and answered", async () => {
  const transport = new ToolTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-approval" });
  const turn = await adapter.start({ input: [{ type: "message", role: "user", content: "do it" }] });
  transport.emitRequest({ id: "approval-1", method: "item/commandExecution/requestApproval", params: { threadId: "thread-tools", turnId: "turn-tools", itemId: "item-1" } });
  const event = await turn.nextEvent();
  assert.equal(event?.type, "app_server.request");
  assert.equal((event as any).method, "item/commandExecution/requestApproval");
  await turn.respondServerRequest("approval-1", { decision: "accept" });
  assert.deepEqual(transport.responses[0], { id: "approval-1", result: { decision: "accept" }, error: undefined });
  assert.equal((await turn.nextEvent())?.type, "app_server.request.resolved");
});

test("a completed Responses tool item can continue and steer the official turn", async () => {
  const transport = new ToolTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-submit" });
  const turn = await adapter.start({ input: [{ type: "message", role: "user", content: "run it" }] });
  await turn.submitToolOutput({ type: "function_call_output", call_id: "call-2", name: "shell", output: "ok" });
  assert.deepEqual(transport.calls.at(-1), { method: "turn/start", params: { threadId: "thread-tools", input: [], toolOutput: { name: "shell", output: "ok" } } });
  await turn.steer([{ type: "message", role: "user", content: "now summarize" }]);
  assert.deepEqual(transport.calls.at(-1), { method: "turn/steer", params: { threadId: "thread-tools", expectedTurnId: "turn-tools", input: [{ type: "text", text: "now summarize" }] } });
});

test("same external session serializes concurrent starts in FIFO order", async () => {
  const transport = new HistoryTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-queue" });
  const first = await adapter.start({ input: [{ type: "message", role: "user", content: "first" }] });
  const secondPromise = adapter.start({ input: [{ type: "message", role: "user", content: "second" }] });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(transport.calls.length, 2);
  first.close();
  const second = await secondPromise;
  assert.deepEqual(transport.calls.map(call => call.method), ["thread/start", "turn/start", "turn/interrupt", "turn/start"]);
  assert.equal(second.threadId, "thread-history");
  assert.equal((transport.calls.at(-1)?.params.input as any[])?.[0]?.text, "second");
  second.close();
});

test("same external session rejects the seventeenth active-or-queued request with 429", async () => {
  const transport = new HistoryTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-queue-limit" });
  const turns: Array<OfficialAppServerAdapterTurn> = [];
  turns.push(await adapter.start({ input: [{ type: "message", role: "user", content: "request-1" }] }));
  const queued = Array.from({ length: 15 }, (_, index) => adapter.start({
    input: [{ type: "message", role: "user", content: `request-${index + 2}` }],
  }));
  await new Promise(resolve => setImmediate(resolve));
  await assert.rejects(
    adapter.start({ input: [{ type: "message", role: "user", content: "request-17" }] }),
    (error: any) => error?.code === "official_app_server_session_queue_full" && error?.statusCode === 429,
  );
  for (const pending of queued) {
    turns.at(-1)!.close();
    turns.push(await pending);
  }
  for (const turn of turns.slice(1)) turn.close();
});

test("different external sessions remain independent while one session is active", async () => {
  const transport = new HistoryTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const first = await adapter.start({ metadata: { session_id: "session-a" }, input: [{ type: "message", role: "user", content: "first" }] });
  const otherPromise = adapter.start({ metadata: { session_id: "session-b" }, input: [{ type: "message", role: "user", content: "other" }] });
  const other = await otherPromise;
  assert.equal(transport.calls.filter(call => call.method === "thread/start").length, 2);
  assert.equal(transport.calls.filter(call => call.method === "turn/start").length, 2);
  first.close();
  other.close();
});

test("repeated full-session input injects only the unseen history suffix", async () => {
  const transport = new HistoryTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "session-history", allowRawHistory: true });
  const first = [
    { type: "message", role: "assistant", content: [{ type: "output_text", text: "A1" }] },
    { type: "message", role: "user", content: "Q2" },
  ];
  const second = [
    ...first,
    { type: "message", role: "assistant", content: [{ type: "output_text", text: "A2" }] },
    { type: "message", role: "user", content: "Q3" },
  ];
  const firstTurn = await adapter.start({ input: first });
  firstTurn.close();
  await adapter.start({ input: second });
  const injections = transport.calls.filter(call => call.method === "thread/inject_items");
  assert.equal(injections.length, 2);
  assert.deepEqual(injections[0].params.items, [first[0]]);
  assert.deepEqual(injections[1].params.items, [
    { ...second[1], content: [{ type: "input_text", text: "Q2" }] },
    second[2],
  ]);
});

test("offline projection emits a terminal Responses-shaped sequence", () => {
  const state: NotificationProjectionState = {
    responseId: "resp_test",
    itemId: "msg_test",
    text: "",
    outputStarted: false,
    completed: false,
  };
  const delta = projectAppServerNotification({ method: "item/agentMessage/delta", params: {
    threadId: "thread-test", turnId: "turn-test", itemId: "msg-test", delta: "Q7",
  } }, state);
  const done = projectAppServerNotification({ method: "turn/completed", params: {
    threadId: "thread-test", turn: { id: "turn-test", status: "completed" },
  } }, state);
  assert.deepEqual(delta.map(event => event.type), [
    "response.created", "response.output_item.added", "response.content_part.added", "response.output_text.delta",
  ]);
  assert.deepEqual(done.map(event => event.type), [
    "response.output_text.done", "response.content_part.done", "response.output_item.done", "response.completed",
  ]);
  assert.match(formatResponsesSseEvent(done.at(-1)!), /response\.completed/);
  assert.equal((done.at(-1) as Record<string, any>).response.status, "completed");
  assert.equal((done.at(-1) as any).response.output[0].content[0].text, "Q7");
});

test("reasoning completion emits one indexed done pair for every public summary part", () => {
  const state: NotificationProjectionState = {
    responseId: "resp_parts", itemId: "msg_parts", text: "", outputStarted: false, completed: false,
  };
  const summary = ["first section", "second section"].map(text => ({ type: "summary_text", text }));
  const item = { id: "rs_parts", type: "reasoning", summary };
  const notice = { method: "rawResponseItem/completed", params: { item } };
  const events = projectAppServerNotification(notice, state);
  const parts = events.filter(event => event.type.startsWith("response.reasoning_summary"));
  assert.deepEqual(parts.map(event => [event.type, event.summary_index, event.text ?? (event.part as any)?.text]),
    summary.flatMap(({ text }, i) => [
      ["response.reasoning_summary_text.done", i, text],
      ["response.reasoning_summary_part.done", i, text],
    ]));
  assert.deepEqual(events.at(-1)?.item, item);
  assert.deepEqual(projectAppServerNotification(notice, state), []);
});

test("reasoning deltas and opaque completion are projected without flattening", () => {
  const state: NotificationProjectionState = {
    responseId: "resp_reasoning",
    itemId: "msg_reasoning",
    text: "",
    outputStarted: false,
    completed: false,
  };
  const delta = projectAppServerNotification({ method: "item/reasoning/summaryTextDelta", params: {
    threadId: "thread-reasoning", turnId: "turn-reasoning", itemId: "rs-1", summaryIndex: 0, delta: "kept",
  } }, state);
  const done = projectAppServerNotification({ method: "rawResponseItem/completed", params: {
    threadId: "thread-reasoning", turnId: "turn-reasoning", item: { type: "reasoning", id: "rs-1", summary: [{ type: "summary_text", text: "kept" }], encrypted_content: "opaque-blob" },
  } }, state);
  const terminal = projectAppServerNotification({ method: "turn/completed", params: {
    threadId: "thread-reasoning", turn: { id: "turn-reasoning", status: "completed" },
  } }, state);
  assert.deepEqual(delta.map(event => event.type), ["response.created", "response.output_item.added", "response.reasoning_summary_part.added", "response.reasoning_summary_text.delta"]);
  assert.deepEqual(done.map(event => event.type), ["response.reasoning_summary_text.done", "response.reasoning_summary_part.done", "response.output_item.done"]);
  assert.equal((terminal.at(-1) as any).response.output[0].encrypted_content, "opaque-blob");
});

const measuredNativeUsage = { inputTokens: 15180, cachedInputTokens: 7296, outputTokens: 235, reasoningOutputTokens: 100, totalTokens: 15415 };
const nativeCompletion = (responseId: string, usage: unknown = measuredNativeUsage): JsonRpcNotification => ({ method: "rawResponse/completed",
  params: { threadId: "thread-tools", turnId: "turn-tools", responseId, usage } });
const completedTurn: JsonRpcNotification = { method: "turn/completed", params: { threadId: "thread-tools", turnId: "turn-tools", turn: { id: "turn-tools", status: "completed" } } };

async function collectTurn(turn: OfficialAppServerAdapterTurn): Promise<Record<string, any>[]> {
  const events: Record<string, any>[] = [];
  for (;;) { const event = await turn.nextEvent(); if (!event) break; events.push(event); }
  return events;
}

test("internal notifications stay local while actual raw message and measured usage survive", async () => {
  const transport = new ToolTransport();
  const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [{ type: "message", role: "user", content: "summary" }] });
  const emit = (method: string, item: Record<string, unknown>) => transport.emitNotification({ method, params: { threadId: "thread-tools", turnId: "turn-tools", item } });
  emit("item/completed", { type: "userMessage", id: "user", content: [{ type: "text", text: "input" }] });
  emit("item/completed", { type: "reasoning", id: "reasoning", summary: ["UI summary"], content: [] });
  const reasoning = { type: "reasoning", id: "reasoning", summary: [], encrypted_content: "native-opaque" };
  emit("rawResponseItem/completed", reasoning);
  transport.emitNotification({ method: "item/agentMessage/delta", params: { threadId: "thread-tools", turnId: "turn-tools", itemId: "assistant", delta: '{"summary":"kept"}' } });
  emit("item/completed", { type: "agentMessage", id: "assistant", text: '{"summary":"kept"}' });
  const message = { type: "message", role: "assistant", id: "assistant", content: [{ type: "output_text", text: '{"summary":"kept"}' }] };
  emit("rawResponseItem/completed", message);
  // UI completion with the same identity must not replace the raw item.
  emit("item/completed", { type: "reasoning", id: "reasoning", summary: ["late UI"], content: [] });
  emit("item/completed", { type: "agentMessage", id: "assistant", text: "late UI" });
  transport.emitNotification(nativeCompletion("response-ui-sequence"));
  transport.emitNotification(completedTurn);
  const events = await collectTurn(turn);
  const terminal = events.find(event => event.type === "response.completed")!;
  assert.deepEqual(terminal.response.output, [reasoning, message]);
  assert.equal(terminal.response.usage.input_tokens, measuredNativeUsage.inputTokens);
  assert.equal(terminal.response.usage.output_tokens, measuredNativeUsage.outputTokens);
  assert.equal(terminal.response.usage.input_tokens_details.cached_tokens, measuredNativeUsage.cachedInputTokens);
  assert.ok(events.every(event => !event.type.startsWith("app_server.")));
});

test("UI item completion does not disable the existing text fallback when raw items are absent", () => {
  const state: NotificationProjectionState = { responseId: "resp_ui_fallback", itemId: "message", text: "", outputStarted: false, completed: false };
  const ui = (type: string, id: string) => projectAppServerNotification({ method: "item/completed", params: { item: { type, id, content: [] } } }, state);
  ui("userMessage", "user"); ui("reasoning", "reasoning");
  projectAppServerNotification({ method: "item/agentMessage/delta", params: { itemId: "message", delta: "kept" } }, state);
  ui("agentMessage", "message");
  const terminal = projectAppServerNotification({ method: "turn/completed", params: { turn: { status: "completed" } } }, state).at(-1) as any;
  assert.deepEqual(terminal.response.output, [{ id: "message", type: "message", role: "assistant", content: [{ type: "output_text", text: "kept" }] }]);
});

test("UI item completion cannot overwrite official raw tools compaction or unknown output", () => {
  const state: NotificationProjectionState = { responseId: "resp_raw_items", itemId: "message", text: "", outputStarted: false, completed: false };
  const items = [
    { type: "function_call", id: "tool", call_id: "call", name: "lookup", arguments: "{}" },
    { type: "compaction", id: "checkpoint", encrypted_content: "native-checkpoint" },
    { type: "future_official_output", id: "future", payload: { keep: true } },
  ];
  for (const item of items) {
    projectAppServerNotification({ method: "rawResponseItem/completed", params: { item } }, state);
    projectAppServerNotification({ method: "item/completed", params: { item: { id: item.id, type: "uiDisplayItem", text: "UI only" } } }, state);
  }
  const terminal = projectAppServerNotification({ method: "turn/completed", params: { turn: { status: "completed" } } }, state).at(-1) as any;
  assert.deepEqual(terminal.response.output, items);
});

for (const nativeFirst of [true, false]) {
  test(`native usage survives actual adapter queue when raw completion is ${nativeFirst ? "before" : "after"} turn completion`, async () => {
    const transport = new ToolTransport();
    const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [{ type: "message", role: "user", content: "usage" }] });
    const observed = collectTurn(turn);
    if (nativeFirst) transport.emitNotification(nativeCompletion("resp-measured"));
    transport.emitNotification(completedTurn);
    if (!nativeFirst) {
      // Cross an event-loop iteration: the real subscription must remain alive,
      // not merely accept reversed calls into a standalone projection helper.
      await new Promise(resolve => setImmediate(resolve));
      transport.emitNotification(nativeCompletion("resp-measured"));
    }
    transport.emitNotification(nativeCompletion("resp-measured"));
    transport.emitNotification(completedTurn);
    const terminals = (await observed).filter(event => event.type === "response.completed");
    assert.equal(terminals.length, 1);
    assert.deepEqual(terminals[0].response.usage, { input_tokens: 15180, output_tokens: 235, total_tokens: 15415,
      input_tokens_details: { cached_tokens: 7296 }, output_tokens_details: { reasoning_tokens: 100 } });
  });
}

test("native usage sums distinct physical responses once and ignores foreign or unbound notifications", async () => {
  const transport = new ToolTransport();
  const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [{ type: "message", role: "user", content: "usage" }] });
  for (const params of [
    { ...nativeCompletion("foreign").params, threadId: "different-thread" },
    { ...nativeCompletion("foreign").params, turnId: "different-turn" },
    { ...nativeCompletion("unbound").params, threadId: undefined },
    { ...nativeCompletion("unbound").params, turnId: undefined },
  ]) transport.emitNotification({ method: "rawResponse/completed", params });
  transport.emitNotification(nativeCompletion("resp-first"));
  transport.emitNotification(nativeCompletion("resp-first"));
  transport.emitNotification(nativeCompletion("resp-second", { input_tokens: 100, cached_input_tokens: 40, output_tokens: 10, reasoning_output_tokens: 0, total_tokens: 110 }));
  transport.emitNotification(completedTurn);
  const terminal = (await collectTurn(turn)).find(event => event.type === "response.completed")!;
  assert.deepEqual(terminal.response.usage, { input_tokens: 15280, output_tokens: 245, total_tokens: 15525,
    input_tokens_details: { cached_tokens: 7336 }, output_tokens_details: { reasoning_tokens: 100 } });
});

test("native usage retains the last physical response arriving after turn completion when an earlier response exists", async () => {
  const transport = new ToolTransport();
  const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [{ type: "message", role: "user", content: "usage" }] });
  transport.emitNotification(nativeCompletion("resp-first"));
  transport.emitNotification(completedTurn);
  await new Promise(resolve => setImmediate(resolve));
  transport.emitNotification(nativeCompletion("resp-last", { inputTokens: 100, cachedInputTokens: 0, outputTokens: 10, reasoningOutputTokens: 0, totalTokens: 110 }));
  transport.emitNotification(nativeCompletion("resp-last", { inputTokens: 100, cachedInputTokens: 0, outputTokens: 10, reasoningOutputTokens: 0, totalTokens: 110 }));
  transport.emitNotification(completedTurn);
  const events = await collectTurn(turn), terminal = events.filter(event => event.type === "response.completed");
  assert.equal(terminal.length, 1);
  assert.equal(terminal[0].response.usage.input_tokens, 15280);
  assert.equal(terminal[0].response.usage.output_tokens, 245);
});

test("native usage binds early notifications only after turn start acknowledges the actual turn", async () => {
  class DelayedTurnTransport extends ToolTransport {
    acknowledge!: () => void;
    override async request(method: string, params: Record<string, unknown> = {}): Promise<unknown> {
      const reply = await super.request(method, params);
      if (method === "turn/start") await new Promise<void>(resolve => { this.acknowledge = resolve; });
      return reply;
    }
  }
  const transport = new DelayedTurnTransport();
  const started = new OfficialAppServerResponsesAdapter(transport).start({ input: [{ type: "message", role: "user", content: "usage" }] });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(typeof transport.acknowledge, "function");
  transport.emitNotification({ ...nativeCompletion("stale"), params: { ...nativeCompletion("stale").params, turnId: "old-turn" } });
  transport.emitNotification({ method: "turn/completed", params: { threadId: "thread-tools", turnId: "old-turn", turn: { id: "old-turn", status: "completed" } } });
  transport.emitNotification(nativeCompletion("actual-early"));
  transport.acknowledge();
  const turn = await started;
  transport.emitNotification(nativeCompletion("actual-early"));
  transport.emitNotification(completedTurn);
  const terminal = (await collectTurn(turn)).find(event => event.type === "response.completed")!;
  assert.equal(terminal.response.usage.input_tokens, 15180);
  assert.equal(terminal.response.usage.output_tokens, 235);
});

test("native usage maps complete standard nested cache and reasoning counters without zero defaults", async () => {
  const transport = new ToolTransport();
  const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [{ type: "message", role: "user", content: "usage" }] });
  const usage = { input_tokens: 15180, output_tokens: 235, total_tokens: 15415,
    input_tokens_details: { cached_tokens: 7296 }, output_tokens_details: { reasoning_tokens: 100 } };
  transport.emitNotification(nativeCompletion("nested", usage));
  transport.emitNotification(completedTurn);
  const terminal = (await collectTurn(turn)).find(event => event.type === "response.completed")!;
  assert.deepEqual(terminal.response.usage, usage);
});

// Synthetic payload for checking that output excludes replayed input.
const r11bActualSummary = JSON.stringify({schema_version:"aiot.context-summary.v2",language:"en",background_facts:["Local example."],next_steps:["Continue testing."]});

test("native output projection excludes replayed developer and user input from final output", async () => {
  const transport = new ToolTransport();
  const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [{ type: "message", role: "user", content: "summary" }] });
  const emit = (method: string, item: Record<string, unknown>) => transport.emitNotification({ method, params: { threadId: "thread-tools", turnId: "turn-tools", item } });
  for (const [index, role] of ["developer", "developer", "developer", "user", "user"].entries()) {
    emit("rawResponseItem/completed", { id: `input-${index}`, type: "message", role, content: [{ type: "input_text", text: `original input ${index}` }] });
  }
  const reasoning = { type: "reasoning", id: "r11b-reasoning", summary: [], encrypted_content: "synthetic-reasoning" };
  emit("rawResponseItem/completed", reasoning);
  transport.emitNotification({ method: "item/agentMessage/delta", params: { threadId: "thread-tools", turnId: "turn-tools", itemId: "r11b-message", delta: r11bActualSummary } });
  const message = { type: "message", role: "assistant", id: "r11b-message", content: [{ type: "output_text", text: r11bActualSummary }] };
  emit("rawResponseItem/completed", message);
  emit("item/completed", { type: "agentMessage", id: "r11b-message", text: r11bActualSummary });
  transport.emitNotification(nativeCompletion("r11b-response"));
  transport.emitNotification(completedTurn);
  const events = await collectTurn(turn);
  const terminal = events.find(event => event.type === "response.completed")!;
  assert.deepEqual(terminal.response.output, [reasoning, message]);
  const delta = events.find(event => event.type === "response.output_text.delta")!;
  assert.equal(delta.output_index, 1);
  assert.equal(terminal.response.output[delta.output_index].id, delta.item_id);
  assert.equal(events.filter(event => event.type === "response.output_item.done" && event.item?.role === "assistant").length, 1);
});

test("native output projection keeps reasoning before assistant delta without losing terminal text", () => {
  const state: NotificationProjectionState = { responseId: "resp_reasoning_first", itemId: "message", text: "", outputStarted: false, completed: false };
  const reasoning = { id: "reasoning-first", type: "reasoning", summary: [], encrypted_content: "synthetic" };
  projectAppServerNotification({ method: "rawResponseItem/completed", params: { item: reasoning } }, state);
  const delta = projectAppServerNotification({ method: "item/agentMessage/delta", params: { itemId: "message", delta: r11bActualSummary } }, state);
  const completed = projectAppServerNotification({ method: "turn/completed", params: { turn: { status: "completed" } } }, state);
  const terminal = completed.at(-1) as any;
  assert.deepEqual(terminal.response.output, [reasoning, { id: "message", type: "message", role: "assistant", content: [{ type: "output_text", text: r11bActualSummary }] }]);
  assert.equal(delta.find(event => event.type === "response.output_text.delta")?.output_index, 1);
  assert.equal(completed.find(event => event.type === "response.output_item.done")?.output_index, 1);
});

test("native output projection excludes an exact historical assistant item replay", async () => {
  const history = { id: "historical-assistant", type: "message", role: "assistant", content: [{ type: "output_text", text: "old assistant output" }] };
  const transport = new ToolTransport();
  const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [history, { type: "message", role: "user", content: "current user" }] });
  const emit = (item: Record<string, unknown>) => transport.emitNotification({ method: "rawResponseItem/completed", params: { threadId: "thread-tools", turnId: "turn-tools", item } });
  emit(history);
  const current = { id: "current-assistant", type: "message", role: "assistant", content: [{ type: "output_text", text: r11bActualSummary }] };
  emit(current);
  transport.emitNotification(nativeCompletion("current-response"));
  transport.emitNotification(completedTurn);
  const terminal = (await collectTurn(turn)).find(event => event.type === "response.completed")!;
  assert.deepEqual(terminal.response.output, [current]);
});


test("native output projection retains a new assistant answer identical to known history", async () => {
  const history = { id: "history-id", type: "message", role: "assistant", content: [{ type: "output_text", text: "same answer" }] };
  const transport = new ToolTransport();
  const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [history, { type: "message", role: "user", content: "repeat the answer" }] });
  const current = { ...history, id: "new-answer-id" };
  transport.emitNotification({ method: "rawResponseItem/completed", params: { threadId: "thread-tools", turnId: "turn-tools", item: history } });
  transport.emitNotification({ method: "rawResponseItem/completed", params: { threadId: "thread-tools", turnId: "turn-tools", item: current } });
  transport.emitNotification(nativeCompletion("same-text-response"));
  transport.emitNotification(completedTurn);
  const terminal = (await collectTurn(turn)).find(event => event.type === "response.completed")!;
  assert.deepEqual(terminal.response.output, [current]);
});

test("native output projection treats old item turn provenance as input without filtering current same text", async () => {
  const transport = new ToolTransport();
  const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [{ type: "message", role: "user", content: "repeat" }] });
  const old = { type: "message", role: "assistant", content: [{ type: "output_text", text: "same answer" }], internal_chat_message_metadata_passthrough: { turn_id: "old-turn" } };
  const current = { ...old, id: "current-id", internal_chat_message_metadata_passthrough: { turn_id: "turn-tools" } };
  for (const item of [old, current]) transport.emitNotification({ method: "rawResponseItem/completed", params: { threadId: "thread-tools", turnId: "turn-tools", item } });
  transport.emitNotification(nativeCompletion("provenance-response"));
  transport.emitNotification(completedTurn);
  const terminal = (await collectTurn(turn)).find(event => event.type === "response.completed")!;
  assert.deepEqual(terminal.response.output, [current]);
});


test("native output projection preserves interleaved assistant deltas and closes each own slot", () => {
  const state: NotificationProjectionState = { responseId: "resp_interleaved", itemId: "initial", text: "", outputStarted: false, completed: false };
  const emitted = [];
  for (const [itemId, delta] of [["a", "first "], ["b", "second"], ["a", "continued"]]) {
    emitted.push(...projectAppServerNotification({ method: "item/agentMessage/delta", params: { itemId, delta } }, state));
  }
  emitted.push(...projectAppServerNotification({ method: "turn/completed", params: { turn: { status: "completed" } } }, state));
  const terminal = emitted.at(-1) as any;
  assert.deepEqual(terminal.response.output.map((item: any) => [item.id, item.content[0].text]), [["a", "first continued"], ["b", "second"]]);
  assert.deepEqual(emitted.filter(event => event.type === "response.output_text.delta").map(event => [event.item_id, event.output_index]), [["a", 0], ["b", 1], ["a", 0]]);
  assert.deepEqual(emitted.filter(event => event.type === "response.output_item.done").map(event => [(event.item as { id: string } | undefined)?.id, event.output_index]), [["a", 0], ["b", 1]]);
});

for (const mode of ["no-raw", "missing-usage", "missing-response-id", "conflicting-duplicate", "invalid-total", "missing-cache", "missing-reasoning", "conflicting-cache-alias"]) {
  test(`native usage remains unknown for ${mode}; history estimates never become billing`, async () => {
    const transport = new ToolTransport();
    const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: [{ type: "message", role: "user", content: "usage" }] });
    transport.emitNotification({ method: "thread/tokenUsage/updated", params: { threadId: "thread-tools", turnId: "turn-tools",
      tokenUsage: { total: { inputTokens: 900000, outputTokens: 100000, totalTokens: 1000000 } } } });
    if (mode === "missing-usage") transport.emitNotification(nativeCompletion("resp-missing", null));
    if (mode === "missing-response-id") transport.emitNotification(nativeCompletion(""));
    if (mode === "invalid-total") transport.emitNotification(nativeCompletion("resp-invalid", { ...measuredNativeUsage, totalTokens: 42 }));
    if (mode === "missing-cache") transport.emitNotification(nativeCompletion("resp-missing-cache", { ...measuredNativeUsage, cachedInputTokens: undefined }));
    if (mode === "missing-reasoning") transport.emitNotification(nativeCompletion("resp-missing-reasoning", { ...measuredNativeUsage, reasoningOutputTokens: undefined }));
    if (mode === "conflicting-cache-alias") transport.emitNotification(nativeCompletion("resp-conflict-alias", { ...measuredNativeUsage, input_tokens_details: { cached_tokens: 0 } }));
    if (mode === "conflicting-duplicate") {
      transport.emitNotification(nativeCompletion("resp-conflict"));
      transport.emitNotification(nativeCompletion("resp-conflict", { inputTokens: 1, outputTokens: 1, totalTokens: 2 }));
    }
    transport.emitNotification(completedTurn);
    const events = await collectTurn(turn);
    const terminals = events.filter(event => event.type === "response.completed");
    assert.equal(terminals.length, 1);
    assert.equal(Object.hasOwn(terminals[0].response, "usage"), false);
    transport.emitNotification(nativeCompletion("too-late"));
    assert.equal(await turn.nextEvent(), undefined);
  });
}


test("native delegation keeps completed image history through its raw-tool filter without dispatch", async () => {
  const transport = new RawCustomCandidateTransport();
  const turn = await new OfficialAppServerResponsesAdapter(transport).start({ input: "create an image" });
  const call = { type: "function_call", id: "fc_native", call_id: "call_native", namespace: "image_gen", name: "imagegen",
    arguments: '{"prompt":"unchanged","transparent_background":false}', internal_chat_message_metadata_passthrough: { turn_id: "turn-tools" } };
  const receipt = { type: "function_call_output", id: "fco_native", call_id: "call_native", output: [
    { type: "input_image", image_url: "data:image/png;base64,QUJD", detail: "auto" }, { type: "input_text", text: "unchanged" },
  ], internal_chat_message_metadata_passthrough: { turn_id: "turn-tools" } };
  for (const item of [call, receipt, receipt]) transport.emitNotification({ method: "rawResponseItem/completed",
    params: { threadId: "thread-tools", turnId: "turn-tools", item } });
  transport.emitNotification(nativeCompletion("native-image-response"));
  transport.emitNotification(completedTurn);
  const events = await collectTurn(turn);
  assert.deepEqual(events.find(event => event.type === "response.completed")!.response.output, [call, receipt]);
  assert.ok(!events.some(event => event.type === "response.output_item.done"));
  assert.deepEqual(transport.responses, []);
});
