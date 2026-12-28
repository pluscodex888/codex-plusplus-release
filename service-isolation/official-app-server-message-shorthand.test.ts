import assert from "node:assert/strict";
import test from "node:test";
import { buildOfficialAppServerPlan, validateRawResponsesItems, OfficialAppServerResponsesAdapter, type OfficialAppServerResponsesTransport } from "./official-app-server-responses-adapter.js";

test("R01 index 8 assistant shorthand reaches the native history without changing its text", () => {
  const text = "原文\n\\\"😀".repeat(80);
  const input = [
    ...Array.from({ length: 8 }, (_, i) => ({ type: "message", role: "user", content: [{ type: "input_text", text: `history-${i}` }] })),
    { role: "assistant", content: text, id: "msg_fixture", internal_chat_message_metadata_passthrough: { fixture: true } },
    { type: "message", role: "user", content: [{ type: "input_text", text: "continue" }] },
  ];
  const before = structuredClone(input);
  const plan = buildOfficialAppServerPlan({ input }, "thread-fixture", { nativeRawToolCatalog: true });
  assert.deepEqual(plan.historyItems?.[8], {
    ...input[8], type: "message", content: [{ type: "output_text", text }],
  });
  assert.equal(plan.historyItems?.length, 9);
  assert.deepEqual(input, before);
});

test("shorthand system and developer text uses native input text with exact bytes", () => {
  for (const role of ["system", "developer"]) {
    const source = { role, content: "\nexact instruction\n", extra: { preserved: true } };
    assert.deepEqual(validateRawResponsesItems([source]), [
      { ...source, type: "message", content: [{ type: "input_text", text: source.content }] },
    ]);
  }
});

test("explicit raw items and tool receipts retain their existing validation and identity", () => {
  const call = { type: "function_call", call_id: "call_fixture", name: "fixture", arguments: "{}" };
  const receipt = { type: "function_call_output", call_id: "call_fixture", output: "already executed" };
  const message = { type: "message", role: "assistant", content: [{ type: "output_text", text: "original" }] };
  const items = validateRawResponsesItems([call, receipt, message]);
  assert.equal(items[0], call);
  assert.equal(items[1], receipt);
  assert.equal(items[2], message);
  assert.deepEqual(validateRawResponsesItems([{ type: "message", role: "assistant", content: "valid Responses text" }]), [{ type: "message", role: "assistant", content: [{ type: "output_text", text: "valid Responses text" }] }]);
  for (const content of [null, 1, { text: "invalid" }]) {
    assert.throws(() => validateRawResponsesItems([{ role: "assistant", content }]), /message_content_invalid_at_0/);
  }
});

test("adapter injects shorthand alongside completed receipts once before starting the current turn", async () => {
  const calls: Array<{ method: string; params: Record<string, unknown> }> = [];
  const transport: OfficialAppServerResponsesTransport = {
    async request(method, params = {}) {
      calls.push({ method, params });
      if (method === "thread/start") return { thread: { id: "thread-fixture" } };
      if (method === "thread/inject_items") return {};
      if (method === "turn/start") return { turn: { id: "turn-fixture" } };
      throw new Error(`unexpected_${method}`);
    },
    subscribe() { return () => {}; },
  };
  const call = { type: "function_call", call_id: "call_done", name: "fixture", arguments: "{}" };
  const receipt = { type: "function_call_output", call_id: "call_done", output: "completed result" };
  const text = "原样保留\nexact reply";
  const input = [call, receipt, { role: "assistant", content: text }, { role: "user", content: "next" }];
  const before = structuredClone(input);
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const turn = await adapter.start({ input });
  try {
    assert.deepEqual(calls.map(call => call.method), ["thread/start", "thread/inject_items", "turn/start"]);
    assert.deepEqual(calls[1].params.items, [call, receipt,
      { type: "message", role: "assistant", content: [{ type: "output_text", text }] }]);
    assert.deepEqual(calls[2].params.input, [{ type: "text", text: "next" }]);
    assert.equal(calls[2].params.toolOutput, undefined);
    assert.deepEqual(input, before);
  } finally {
    turn.close();
  }
});


test("explicit message discriminators preserve developer text and complete tool pairs", async () => {
  const text = "ROOT_中文\n\\\"😀";
  for (const role of ["developer", "system", "assistant"]) {
    const call = { type: "custom_tool_call", call_id: "typed_done", name: "fixture", input: "{}" };
    const receipt = { type: "custom_tool_call_output", call_id: "typed_done", output: "actual completed receipt" };
    const message = { type: "message", role, content: text, id: "original", extra: { kept: true } };
    const source = [call, receipt, message]; const before = structuredClone(source);
    const actual = validateRawResponsesItems(source);
    assert.equal(actual[0], call); assert.equal(actual[1], receipt);
    assert.deepEqual(actual[2], { ...message, content: [{ type: role === "assistant" ? "output_text" : "input_text", text }] });
    assert.deepEqual(source, before);
    assert.deepEqual(validateRawResponsesItems([{ role, content: text, id: "original", extra: { kept: true } }])[0], actual[2]);
    for (const content of [null, 1, { text: "invalid" }]) {
      assert.throws(() => validateRawResponsesItems([{ type: "message", role, content }]), /message_content_invalid_at_0/);
    }
  }
  const array = { type: "message", role: "developer", content: [{ type: "input_text", text }] };
  const opaque = { type: "reasoning", summary: [], encrypted_content: "opaque-unchanged" };
  const normalized = validateRawResponsesItems([array, opaque]);
  assert.equal(normalized[0], array); assert.equal(normalized[1], opaque);
});
