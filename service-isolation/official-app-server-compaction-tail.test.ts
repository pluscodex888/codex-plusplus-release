import test from "node:test";
import assert from "node:assert/strict";
import { buildOfficialAppServerPlan } from "./official-app-server-responses-adapter.js";

const checkpoint = { type: "compaction", id: "cp-original", encrypted_content: "opaque-original",
  internal_chat_message_metadata_passthrough: { turn_id: "original-turn", create_time: 1793092300 } };
const user = { type: "message", id: "msg-original", role: "user", content: [{ type: "input_text", text: "original text" }] };

test("post-compaction continuation preserves the complete replacement and starts without new text", () => {
  const input = [user, checkpoint];
  const original = structuredClone(input);
  const plan = buildOfficialAppServerPlan({ input, expected_turn_id: "old-turn", steer: true }, "fresh-thread");
  assert.deepEqual(plan.historyInject, { method: "thread/inject_items", params: { threadId: "fresh-thread", items: original } });
  assert.deepEqual(plan.turnStart, { method: "turn/start", params: { threadId: "fresh-thread", input: [] } });
  assert.equal(plan.turnSteer, undefined);
  assert.equal(plan.toolOutput, undefined);
  assert.deepEqual(plan.consumedItems, original);
  assert.deepEqual(input, original);
});

test("checkpoint-only continuation preserves the opaque item", () => {
  const plan = buildOfficialAppServerPlan({ input: [checkpoint] }, "fresh-thread");
  assert.deepEqual(plan.historyItems, [checkpoint]);
  assert.deepEqual(plan.turnStart.params.input, []);
  assert.equal(plan.turnSteer, undefined);
});

test("a user message after compaction remains current input", () => {
  const plan = buildOfficialAppServerPlan({ input: [checkpoint, user] }, "fresh-thread");
  assert.deepEqual(plan.historyItems, [checkpoint]);
  assert.deepEqual(plan.mappedInput, [{ type: "text", text: "original text" }]);
});

test("checkpoint continuation does not accept an unrelated explicit tool output or other history tails", () => {
  for (const input of [[checkpoint], [user, checkpoint]]) {
    assert.throws(() => buildOfficialAppServerPlan({ input, tool_output: { name: "unrelated", output: "value" } }), /current_input_required/);
  }
  for (const tail of [{ type: "reasoning", summary: [] }, { type: "message", role: "assistant", content: [{ type: "output_text", text: "old answer" }] }]) {
    assert.throws(() => buildOfficialAppServerPlan({ input: [user, tail] }), /current_input_required/);
  }
});
