import test from "node:test";
import assert from "node:assert/strict";
import { officialInputHistory, omitMalformedEncryptedOutput } from "./official-app-server-history.js";
import { buildOfficialAppServerPlan, mapResponsesToolOutputToAppServer, OfficialAppServerResponsesAdapter } from "./official-app-server-responses-adapter.js";

const invalid = { type: "encrypted_content", encrypted_content: "明文任务 function_call_output 不是编码密文" };
const taskText = { type: "input_text", text: invalid.encrypted_content };
const readable = { type: "input_text", text: "Original readable result" };
const user = { type: "message", role: "user", content: [{ type: "input_text", text: "Current instruction" }] };
const agent = { type: "agent_message", id: "agent-id", author: "/root", recipient: "/root/child",
  content: [readable, invalid], internal_chat_message_metadata_passthrough: { turn_id: "original-turn" } };

test("mislabeled collaboration plaintext remains the current task in native generation", () => {
  const source = [user, agent], before = structuredClone(source);
  const plan = buildOfficialAppServerPlan({ input: source }, "thread");
  assert.deepEqual(plan.historyItems, [user, { ...agent, content: [readable, taskText] }]);
  assert.deepEqual(plan.historyInject?.params.items, plan.historyItems);
  assert.deepEqual(plan.turnStart.params, { threadId: "thread", input: [] });
  assert.deepEqual(source, before);
  assert.equal(plan.toolOutput, undefined);
});

test("tool history keeps original call and real receipt, images and readable output without replay", () => {
  const call = { type: "function_call", call_id: "already-executed", name: "lookup", arguments: "{}" };
  const image = { type: "input_image", image_url: "data:image/png;base64,AAAA", detail: "original" };
  const receipt = { type: "function_call_output", call_id: call.call_id, output: [readable, invalid, image] };
  const input = [user, call, receipt], before = structuredClone(input);
  const plan = buildOfficialAppServerPlan({ input }, "thread");
  assert.deepEqual(plan.historyItems, [user, call, { ...receipt, output: [readable, image] }]);
  assert.deepEqual(plan.turnStart.params, { threadId: "thread", input: [] });
  assert.equal(plan.toolOutput, undefined);
  assert.deepEqual(input, before);
  assert.deepEqual(mapResponsesToolOutputToAppServer(receipt, [call]), { name: "lookup", output: [readable, image] });
});

test("compact and generation apply the same destination projection without mutating their common source", () => {
  const source = [user, agent];
  const compact = officialInputHistory(source);
  const normal = buildOfficialAppServerPlan({ input: source }, "normal").historyItems;
  const raw = buildOfficialAppServerPlan({ input: source }, "raw", { nativeRawToolCatalog: true }, true, true).historyItems;
  assert.deepEqual(compact, normal); assert.deepEqual(raw, normal);
  assert.equal(agent.content.length, 2);
});

test("invalid-only parts become an empty receipt, never a fabricated result or new tool call", () => {
  for (const type of ["function_call_output", "custom_tool_call_output", "mcp_tool_call_output"]) {
    const input = { type, call_id: "executed", output: [invalid] };
    assert.deepEqual(omitMalformedEncryptedOutput(input), { ...input, output: [] });
    assert.equal(input.output.length, 1);
  }
  assert.deepEqual(omitMalformedEncryptedOutput({ ...agent, content: [invalid] }), { ...agent, content: [taskText] });
});

test("opaque ASCII envelopes, readable Unicode and unknown extensions are preserved without guessed decryption", () => {
  const valid = { type: "encrypted_content", encrypted_content: "future:v3/gAAAA_opaque-123==" };
  const text = { type: "input_text", text: "明文含空格 original" };
  const item = { ...agent, content: [valid, text, { type: "future_extension", encrypted_content: "未知 空格" }] };
  assert.equal(omitMalformedEncryptedOutput(item), item);
  for (const unchanged of [user, { type: "reasoning", encrypted_content: "opaque" },
    { type: "function_call", arguments: JSON.stringify(invalid) }, { type: "message", role: "user", content: [invalid] }]) {
    assert.equal(omitMalformedEncryptedOutput(unchanged), unchanged);
  }
  for (const bad of ["", " \t\n", "NUL\u0000", null, 123]) {
    assert.deepEqual(omitMalformedEncryptedOutput({ ...agent, content: [{ type: "encrypted_content", encrypted_content: bad }] }).content, []);
  }
  for (const prose of ["ascii prose", "multiline\n任务", "保留任务正文\t及空格"]) {
    const original = { ...agent, content: [{ type: "encrypted_content", encrypted_content: prose }] };
    assert.deepEqual(omitMalformedEncryptedOutput(original).content, [{ type: "input_text", text: prose }]);
    assert.equal(original.content[0].encrypted_content, prose);
  }
});

test("live delegated receipt uses the same projection once and retains duplicate protection", async () => {
  const calls: any[] = [], replies: any[] = [], requests = new Set<(r: any) => void>();
  const transport = {
    nativeToolDelegation: true, nativeRawToolCatalog: true, clientOwnedRequestContext: true,
    async request(method: string, params: any) {
      calls.push({method, params});
      return method === "thread/start" ? {thread: {id: "thread"}} : {turn: {id: "turn"}};
    },
    subscribe() { return () => {}; },
    subscribeServerRequest(listener: (r: any) => void) { requests.add(listener); return () => requests.delete(listener); },
    respondServerRequest(id: any, result: any) { replies.push({id, result}); },
  };
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const turn = await adapter.start({input: [user]});
  try {
    const call = {type: "function_call", call_id: "real-call", name: "lookup", arguments: "{}"};
    for (const listener of requests) listener({id: 7, method: "codexpp/tool/call", params: {
      threadId: "thread", turnId: "turn", callId: "real-call", name: "lookup", arguments: "{}", originalItem: call,
    }});
    const receipt = {type: "function_call_output", call_id: "real-call", output: [readable, invalid]};
    await turn.submitToolOutput(receipt);
    assert.deepEqual(replies, [{id: 7, result: {success: true, responseItem: {...receipt, output: [readable]}}}]);
    await assert.rejects(turn.submitToolOutput(receipt), /already_submitted/);
    assert.equal(replies.length, 1);
    assert.equal(calls.filter(c => c.method === "turn/start").length, 1);
    assert.equal(receipt.output.length, 2);
  } finally { turn.close(); }
});
test("partial parallel tool receipts retain the namespace of the call with the matching id", () => {
  for (const type of ["function_call", "custom_tool_call"]) {
    const call = {type, name: "wait", namespace: "first", call_id: "first-id",
      ...(type === "function_call" ? {arguments: "{}"} : {input: "one"})};
    const other = {...call, namespace: "second", call_id: "second-id"};
    const receipt = {type: type + "_output", call_id: call.call_id, output: "first result"};
    for (const last of [receipt, {...receipt, name: call.name}]) {
      const input = [call, other, last];
      const before = structuredClone(input);
      const plan = buildOfficialAppServerPlan({input}, "existing");
      assert.deepEqual(plan.turnStart.params.toolOutput, {name: "wait", namespace: "first", output: "first result"});
      assert.deepEqual(plan.historyItems, [call, other]);
      assert.deepEqual(input, before);
    }
    const explicit = mapResponsesToolOutputToAppServer({...receipt, namespace: "chosen"}, [call]);
    assert.equal(explicit.namespace, "chosen");
    assert.deepEqual(mapResponsesToolOutputToAppServer({...receipt, name: "different"}, [call]),
      {name: "different", output: "first result"});
  }
});
