import test from "node:test";
import assert from "node:assert/strict";
import { OfficialAppServerResponsesAdapter, type OfficialAppServerResponsesTransport, type OfficialAppServerAdapterTurn } from "./official-app-server-responses-adapter.js";
import type { JsonRpcNotification, JsonRpcServerRequest } from "./official-app-server-http-bridge.js";

type Json = Record<string, any>;
class NativeTransport implements OfficialAppServerResponsesTransport {
  readonly nativeToolDelegation = true;
  readonly nativeRawCustomTools = true;
  readonly calls: string[] = [];
  readonly notifications = new Set<(n: JsonRpcNotification) => void>();
  readonly requests = new Set<(n: JsonRpcServerRequest) => void>();
  async request(method: string): Promise<unknown> {
    this.calls.push(method);
    if (method === "thread/start") return {thread: {id: "thread-reasoning"}};
    if (method === "turn/start") return {turn: {id: "turn-reasoning"}};
    return {};
  }
  subscribe(l: (n: JsonRpcNotification) => void) { this.notifications.add(l); return () => { this.notifications.delete(l); }; }
  subscribeServerRequest(l: (n: JsonRpcServerRequest) => void) { this.requests.add(l); return () => { this.requests.delete(l); }; }
  emit(method: string, params: Json) {
    for (const l of this.notifications) l({method, params: {threadId: "thread-reasoning", turnId: "turn-reasoning", ...params}});
  }
  tool() {
    for (const l of this.requests) l({id: 7, method: "codexpp/tool/call", params: {threadId: "thread-reasoning", turnId: "turn-reasoning", callId: "call-7", name: "exec", arguments: "synthetic caller code", originalItem: {type: "custom_tool_call", id: "tool-7", call_id: "call-7", name: "exec", input: "synthetic caller code"}}});
  }
  usage() { this.emit("rawResponse/completed", {responseId: "native-reasoning", usage: {input_tokens: 101, output_tokens: 23, total_tokens: 124, cached_input_tokens: 0, reasoning_output_tokens: 7}}); }
}
const reasoning = {type: "reasoning", id: "reasoning-1", summary: [], encrypted_content: "synthetic-opaque", internal_chat_message_metadata_passthrough: {opaque: "preserve"}};
const request = {input: "synthetic caller", tools: [{type: "custom", name: "exec", description: "caller only", format: {type: "text", syntax: "plain", definition: "synthetic code"}}]};
async function collect(turn: OfficialAppServerAdapterTurn): Promise<Json[]> {
  const events: Json[] = [];
  for (;;) { const next = await turn.nextEvent(); if (!next) return events; events.push(next); }
}
for (const changed of [false, true]) test(`native reasoning at client tool pause preserves ${changed ? "changed payloads" : "one exact completion"}`, {timeout: 3000}, async () => {
  const transport = new NativeTransport(), adapter = new OfficialAppServerResponsesAdapter(transport);
  const turn = await adapter.start(request);
  try {
    transport.emit("rawResponseItem/completed", {item: reasoning});
    const finalReasoning = changed ? {...reasoning, encrypted_content: "synthetic-updated", future_field: {keep: "exact"}} : reasoning;
    if (changed) transport.emit("rawResponseItem/completed", {item: finalReasoning});
    transport.tool(); transport.usage();
    const events = await collect(turn);
    const done = events.filter(e => e.type === "response.output_item.done" && e.item.type === "reasoning");
    assert.deepEqual(done.map(e => e.item), changed ? [reasoning, finalReasoning] : [reasoning]);
    const terminal = events.filter(e => e.type === "response.completed");
    assert.equal(terminal.length, 1);
    assert.deepEqual(terminal[0].response.output[0], finalReasoning);
    assert.equal(terminal[0].response.output.length, 2);
    const toolDone = events.filter(e => e.type === "response.output_item.done" && e.item.type === "custom_tool_call");
    assert.equal(toolDone.length, 1);
    assert.equal(toolDone[0].item.call_id, "call-7");
    assert.equal(toolDone[0].item.input, "synthetic caller code");
    assert.deepEqual(terminal[0].response.usage, {input_tokens: 101, output_tokens: 23, total_tokens: 124,
      input_tokens_details: {cached_tokens: 0}, output_tokens_details: {reasoning_tokens: 7}});
    assert.equal(transport.calls.filter(m => m === "turn/start").length, 1);
  } finally { turn.close(); }
});
test("identical native reasoning in another adapter turn is still delivered", {timeout: 3000}, async () => {
  const transport = new NativeTransport(), adapter = new OfficialAppServerResponsesAdapter(transport);
  for (let n = 0; n < 2; n++) {
    const turn = await adapter.start({...request, metadata: {session_id: `independent-${n}`}});
    try {
      transport.emit("rawResponseItem/completed", {item: reasoning}); transport.tool(); transport.usage();
      const events = await collect(turn);
      assert.deepEqual(events.filter(e => e.type === "response.output_item.done" && e.item.type === "reasoning").map(e => e.item), [reasoning]);
    } finally { turn.close(); }
  }
});
