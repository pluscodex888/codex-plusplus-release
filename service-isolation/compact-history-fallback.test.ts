import test from "node:test";
import assert from "node:assert/strict";
import {trimCompactHistory,localTrimStreamItems,isLocalHistoryTrim} from "./compact-history-fallback.js";

test("local trim preserves instructions/current user and complete recent tools without mutating input",()=>{
  const instructions={type:"message",role:"developer",content:"KEEP_INSTRUCTIONS"};
  const current={type:"message",role:"user",content:"CURRENT_REQUEST"};
  const call={type:"function_call",call_id:"done",name:"exec",arguments:'{"once":true}'};
  const receipt={type:"function_call_output",call_id:"done",output:"REAL_RECEIPT"};
  const input=[instructions,...Array.from({length:30},(_,i)=>({type:"message",role:"user",content:String(i)+"x".repeat(500)})),
    {type:"compaction",encrypted_content:"UNTRUSTED"},{type:"reasoning",encrypted_content:"OLD"},current,call,receipt];
  const original=structuredClone(input),request={input};
  const {result,diagnostic}=trimCompactHistory(request,true),output=result.output as typeof input;
  assert.deepEqual(input,original);assert.ok(output.length<input.length);
  for(const item of [instructions,current,call,receipt])assert.ok(output.some(x=>JSON.stringify(x)===JSON.stringify(item)));
  assert.ok(!output.some(x=>x.type==="compaction"||x.type==="reasoning"));
  assert.equal(isLocalHistoryTrim(result),true);assert.equal(diagnostic.modelDispatched,false);
  assert.deepEqual(result,trimCompactHistory(request,true).result);
  const stream=localTrimStreamItems(result);
  assert.ok(!stream.some(x=>x.type==="function_call"||x.type==="function_call_output"));
  assert.ok(JSON.stringify(stream).includes('REAL_RECEIPT'));
});
test("orphan calls never become executions; original orphan receipts remain inert evidence",()=>{
  const input=[{type:"function_call",call_id:"pending",name:"exec",arguments:"DO_NOT_REPLAY"},
    {type:"function_call_output",call_id:"missing",output:"RECORDED"},{role:"user",content:"continue"}];
  const {result}=trimCompactHistory({input},false);
  assert.equal(result.usage,undefined);assert.ok(!JSON.stringify(result).includes('DO_NOT_REPLAY'));
  assert.ok(JSON.stringify(result).includes('RECORDED'));
  assert.ok(!(result.output as Record<string,unknown>[]).some(x=>x.type==="function_call_output"));
});
test("pinned current input exceeding the conservative budget is preserved and diagnosed",()=>{
  const input=[{role:"system",content:"s".repeat(300000)},{role:"user",content:"current"}];
  const {result,diagnostic}=trimCompactHistory({input},true);
  assert.deepEqual(result.output,input);assert.equal(diagnostic.pinnedExceedsBudget,true);
});

test("a stock exec progress note cannot displace its completed result under the trim budget", () => {
  const call = {type:"custom_tool_call", name:"exec", call_id:"one", input:"test"};
  const result = {type:"custom_tool_call_output", call_id:"one", output:[{type:"input_text", text:"198"}],
    id:"final", metadata:"a".repeat(290)};
  const notice = {type:"custom_tool_call_output", call_id:"one", output:"Receiving desk checked.",
    id:"notice", metadata:"b".repeat(290)};
  const user = {type:"message", role:"user", content:"Read the total."};
  const first = {...notice, name:"exec"};
  const second = {...first, id:"afternoon", output:"Afternoon received"};
  for (const receipts of [[result, notice], [notice, result], [result, first, second], [first, second, result]]) {
    for (const ample of [false, true]) {
      const old = ample ? [{type:"message", role:"user", content:"x".repeat(5500)}] : [];
      const trimmed = trimCompactHistory({input:[...old, call, ...receipts, user]}, true).result;
      for (const view of [trimmed.output as Record<string, unknown>[], localTrimStreamItems(trimmed)]) {
        assert.deepEqual(view.at(-1), user);
        const recovered = view.slice(0,-1).map(item => {
          assert.equal(item.role, "assistant");
          const [part] = item.content as {text:string}[];
          return JSON.parse(part.text.slice(part.text.indexOf("\n")+1));
        });
        if (ample || receipts.length === 2) assert.deepEqual(recovered, ample ? receipts : [result]);
        else {
          assert.ok(recovered.some(item => item.id === result.id));
          assert.deepEqual(recovered, receipts.filter(item => recovered.some(r => r.id === item.id)));
        }
      }
    }
  }
});
