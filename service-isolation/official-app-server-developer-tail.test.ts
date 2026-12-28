import test from "node:test";
import assert from "node:assert/strict";
import { buildOfficialAppServerPlan } from "./official-app-server-responses-adapter.js";

const user = {type:"message", role:"user", content:[{type:"input_text", text:"Inspect the frames"}]};
const call = {type:"custom_tool_call", call_id:"call_frames", name:"view_frames", input:"original arguments", status:"completed"};
const output = {type:"custom_tool_call_output", call_id:"call_frames", output:[{type:"input_image", image_url:"data:image/png;base64,aGVsbG8="}]};
const developer = {type:"message", role:"developer", content:[{type:"input_text", text:"Keep the current task and permissions."}]};

for (const tail of [[developer], [developer, {...developer, content:[{type:"input_text", text:"Preserve references."}]}]]) {
  test(`completed tool history with ${tail.length} developer messages continues in original order`, () => {
    const input = [user, call, output, ...tail], before = structuredClone(input);
    const plan = buildOfficialAppServerPlan({input, steer:true, expected_turn_id:"old"}, "thread");
    assert.deepEqual(plan.historyInject, {method:"thread/inject_items", params:{threadId:"thread", items:before}});
    assert.deepEqual(plan.turnStart.params, {threadId:"thread", input:[]});
    assert.equal(plan.toolOutput, undefined);
    assert.equal(plan.turnSteer, undefined);
    assert.deepEqual(plan.consumedItems, before);
    assert.deepEqual(input, before);
  });
}

test("developer tail never legitimizes incomplete tools or an unrelated explicit output", () => {
  for (const input of [[developer], [user, call, developer], [user, output, developer],
    [user, call, {...output,call_id:"other"}, developer],
    [user, call, output, output, developer],
    [user, {type:"message",role:"assistant",content:[{type:"output_text",text:"done"}]}, developer]]) {
    assert.throws(() => buildOfficialAppServerPlan({input}), /current_input_required/);
  }
  assert.throws(() => buildOfficialAppServerPlan({input:[user,call,output,developer],tool_output:{name:"other",output:"unrelated"}}), /current_input_required/);
});
