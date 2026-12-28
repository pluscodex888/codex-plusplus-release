import test from "node:test";
import assert from "node:assert/strict";
import {completeTeamSavedResultHistory} from "../src/team/team-saved-result-acknowledgement";
import {teamBytesDigest} from "../src/team/team-context-protocol";
import {teamHandoffContextInputs} from "../src/team/team-handoff-context-inputs";
const initial={type:"message",id:"initial",role:"user",content:[]},later={type:"message",id:"later",role:"assistant",content:[]};
const output=[{type:"reasoning",id:"saved-reasoning",summary:[]},{type:"message",id:"saved-message",role:"assistant",content:[]}];
const prefix=JSON.stringify([initial]),provider=JSON.stringify({prefix:teamBytesDigest(prefix),items:[JSON.stringify({type:"message",id:"saved-input",role:"user",content:[]})]}),response=JSON.stringify({output});
test("saved history fills omitted exact output before later turns, preserving every old item and idempotency",()=>{
 const current=JSON.stringify([initial,later]),merged=completeTeamSavedResultHistory(prefix,provider,response,current),items=JSON.parse(merged);
 assert.deepEqual(items,[initial,{type:"message",id:"saved-input",role:"user",content:[]},...output,later]);assert.equal(completeTeamSavedResultHistory(prefix,provider,response,merged),merged);
 const base={handoff:{content:"old"},history:{items:[initial,later]},current_goal:"goal",constraints:[],tools_capabilities:{tools:[]}};
 assert.doesNotThrow(()=>teamHandoffContextInputs(base,"old",merged,"goal"));
 assert.throws(()=>teamHandoffContextInputs(base,"old",JSON.stringify([later,initial]),"goal"));
});
for(const mode of ["prefix_changed","partial_output","same_id_changed","output_reordered","duplicate_output"]){
 test("saved history refuses "+mode,()=>{
  const current=mode==="prefix_changed"?[{...initial,role:"assistant"},...output,later]
   :mode==="partial_output"?[initial,output[0],later]
   :mode==="same_id_changed"?[initial,{...output[1],content:[{type:"output_text",text:"changed"}]},later]
   :mode==="output_reordered"?[initial,output[1],output[0],later]:[initial,...output,...output,later];
  assert.throws(()=>completeTeamSavedResultHistory(prefix,provider,response,JSON.stringify(current)));
 });
}
