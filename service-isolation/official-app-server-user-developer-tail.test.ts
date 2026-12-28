import test from "node:test";
import assert from "node:assert/strict";
import { buildOfficialAppServerPlan } from "./official-app-server-responses-adapter.js";

const previous = { type: "message", role: "assistant", content: [{ type: "output_text", text: "previous answer" }] };
const user = { type: "message", id: "msg-current", role: "user", content: [
  { type: "input_text", text: "first exact segment\r\n" },
  { type: "input_image", image_url: "data:image/png;base64,QUJD", detail: "original" },
  { type: "input_text", text: "second exact segment" },
] };
const developer = { type: "message", id: "msg-context", role: "developer", content: [{ type: "input_text", text: "exact current context" }] };

test("image-bearing user input stays current when developer context follows it", () => {
  const input = [previous, user, developer, { ...developer, id: "msg-context-two" }];
  const original = structuredClone(input);
  const plan = buildOfficialAppServerPlan({ input, expected_turn_id: "old-turn", steer: true }, "current-thread");
  assert.deepEqual(plan.historyInject, { method: "thread/inject_items", params: {
    threadId: "current-thread", items: [previous, developer, { ...developer, id: "msg-context-two" }],
  } });
  assert.deepEqual(plan.turnSteer, { method: "turn/steer", params: {
    threadId: "current-thread", expectedTurnId: "old-turn", input: [
      { type: "text", text: "first exact segment\r\n" },
      { type: "image", url: "data:image/png;base64,QUJD", detail: "original" },
      { type: "text", text: "second exact segment" },
    ],
  } });
  assert.deepEqual(plan.turnStart, { method: "turn/start", params: { threadId: "current-thread", input: [
    { type: "text", text: "first exact segment\r\n" },
    { type: "image", url: "data:image/png;base64,QUJD", detail: "original" },
    { type: "text", text: "second exact segment" },
  ] } });
  assert.equal(plan.toolOutput, undefined);
  assert.deepEqual(plan.consumedItems, original);
  assert.deepEqual(input, original);
});

test("text-only user input followed by developer context keeps the historical continuation path", () => {
  const textUser = { ...user, content: [{ type: "input_text", text: "text only" }] };
  const input = [textUser, developer];
  const plan = buildOfficialAppServerPlan({ input }, "current-thread");
  assert.deepEqual(plan.historyItems, input);
  assert.deepEqual(plan.turnStart.params.input, []);
});

test("a new user and developer pair needs no earlier tool call to continue", () => {
  const input = [user, developer];
  const plan = buildOfficialAppServerPlan({ input }, "current-thread");
  assert.deepEqual(plan.historyItems, [developer]);
  assert.deepEqual(plan.turnStart.params.input, [
    { type: "text", text: "first exact segment\r\n" },
    { type: "image", url: "data:image/png;base64,QUJD", detail: "original" },
    { type: "text", text: "second exact segment" },
  ]);
});

test("the developer suffix does not bypass the existing current-file representation check", () => {
  const input = [{ type: "message", role: "user", content: [{ type: "input_file", file_url: "https://example.invalid/file" }] }, developer];
  assert.throws(() => buildOfficialAppServerPlan({ input }, "current-thread"), /input_file_requires_target_adapter/);
});

test("assistant-only tails and unrelated explicit tool output are not reclassified as new user input", () => {
  assert.throws(() => buildOfficialAppServerPlan({ input: [previous, developer] }, "current-thread"), /current_input_required/);
  assert.throws(() => buildOfficialAppServerPlan({ input: [user, developer], tool_output: { name: "unrelated", output: "value" } }, "current-thread"), /current_input_required/);
});
