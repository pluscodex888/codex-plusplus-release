import {test} from "node:test";
import assert from "node:assert/strict";
import {teamHandoffContextInputs} from "../src/team/team-handoff-context-inputs";
const base={handoff:{content:"prior handoff"},history:{items:[{role:"user",content:"task"}]},current_goal:"finish",constraints:[{path:"AGENTS.md",content:"rules"}],tools_capabilities:{tools:["read_file"],runtime_fingerprint:"frozen"}};
test("handoff preserves frozen execution inputs and permits appended history",()=>{
 const result=teamHandoffContextInputs(base,"prior handoff",JSON.stringify([...base.history.items,{role:"assistant",content:"done"}]),"finish");
 assert.deepEqual(result,{constraints:base.constraints,toolsCapabilities:base.tools_capabilities});
 result.toolsCapabilities.tools.push("other");assert.deepEqual(base.tools_capabilities.tools,["read_file"]);
});
for(const change of ["history changed","history truncated","goal changed","file changed"]){
 test(change+" cannot be hidden in a handoff",()=>{
  assert.throws(()=>teamHandoffContextInputs(base,change==="file changed"?"other":"prior handoff",
   JSON.stringify(change==="history changed"?[{role:"user",content:"other"}]:change==="history truncated"?[]:base.history.items),change==="goal changed"?"other":"finish"),/baseline_changed/);
 });
}
