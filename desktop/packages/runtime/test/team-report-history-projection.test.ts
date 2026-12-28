import test from "node:test";
import assert from "node:assert/strict";
import { TeamProviderHistory } from "../src/team/team-provider-history";

const message = '{ "type":"message", "id":"msg-report", "role":"assistant", "status":"completed", "content":[{"type":"output_text","text":"original report","annotations":[]}] }';
const reasoning = '{ "type":"reasoning", "id":"rs-report", "status":"completed", "content":[{"type":"reasoning_text","text":"original reasoning"}], "summary":[] }';
const nativeMessage = JSON.stringify({ type:"message", id:"msg-report", role:"assistant", content:[{type:"output_text",text:"original report"}] });
const nativeReasoning = JSON.stringify({ type:"reasoning", id:"rs-report", content:[{type:"reasoning_text",text:"original reasoning"}], summary:[], encrypted_content:null });
const prompt = "correct only the report", appended = JSON.stringify({type:"message",id:"msg_00000000-0000-0000-0000-000000000001",role:"user",content:[{type:"input_text",text:prompt}]});
function fixture(outputs = [message, reasoning]) {
  let state: string | undefined;
  const journal = {readProviderHistory:()=>state,saveProviderHistory:(_id:string,before:string|undefined,next:string)=>{assert.equal(state,before);state=next;}};
  const history = new TeamProviderHistory({owner:"original",run:"original",task:"original"},"[ {\"type\":\"message\",\"role\":\"user\",\"content\":\"original user\"} ]",journal);
  const call = '{ "type":"function_call", "call_id":"original-call", "name":"read_file", "arguments":"{}" }';
  const output = '{ "type":"function_call_output", "call_id":"original-call", "output":"original tool bytes" }';
  history.prepare([],"tools"); history.complete("tools",[call]);
  history.prepare([call,output],"report"); history.observeStep("a".repeat(32)); history.complete("report",outputs); history.markNativeTerminal();
  const response = {modelStepId:"a".repeat(32),responseRaw:'{"status":"completed","output":['+outputs.join(",")+"]}"};
  return {history,journal,response,native:[call,output,nativeReasoning,nativeMessage,appended]};
}
test("completed response pair is matched by IDs and full content while original raw history and tool order remain unchanged",()=>{
  const f=fixture(), before=f.journal.readProviderHistory();
  const preview=f.history.previewReportCorrection(f.native,"correction",prompt,f.response);
  assert.equal(f.journal.readProviderHistory(),before,"preview is not a commit");
  const next=JSON.parse(preview.nextRaw), old=JSON.parse(before!);
  assert.deepEqual(next.items.slice(0,old.items.length),old.items);
  assert.ok(preview.inputRaw.includes(message+","+reasoning));
  assert.ok(preview.inputRaw.indexOf('"call_id":"original-call"')<preview.inputRaw.indexOf(message));
  assert.equal(JSON.parse(f.native[2]).type,"reasoning","native input is not mutated");
});
test("pair projection rejects absent or changed completed-response proof and cross-response reordering",()=>{
  const f=fixture();
  assert.throws(()=>f.history.previewReportCorrection(f.native,"correction",prompt),/projection_changed/);
  assert.throws(()=>f.history.previewReportCorrection(f.native,"correction",prompt,{...f.response,modelStepId:"b".repeat(32)}),/history_unverified/);
  assert.throws(()=>f.history.previewReportCorrection(f.native,"correction",prompt,{...f.response,responseRaw:f.response.responseRaw.replace('"completed"','"incomplete"')}),/history_unverified/);
  // Only the final reasoning belongs to this completed response; an adjacent
  // message from an earlier response cannot be admitted as part of the pair.
  assert.throws(()=>f.history.previewReportCorrection(f.native,"correction",prompt,{...f.response,responseRaw:'{"status":"completed","output":['+reasoning+"]}"}),/projection_changed/);
});
test("report projection refuses tool reordering, call IDs, item IDs, content and summary changes",()=>{
  const f=fixture(), before=f.journal.readProviderHistory();
  const changes=[
    [f.native[1],f.native[0],...f.native.slice(2)],
    f.native.map((raw,index)=>index===1?raw.replace("original-call","changed-call"):raw),
    f.native.map((raw,index)=>index===2?raw.replace("rs-report","rs-other"):raw),
    f.native.map((raw,index)=>index===3?raw.replace("original report","changed report"):raw),
    f.native.map((raw,index)=>index===2?raw.replace("original reasoning","changed reasoning"):raw),
    f.native.map((raw,index)=>index===2?raw.replace('"summary":[]','"summary":[{"type":"summary_text","text":"changed"}]'):raw),
    [f.native[0],f.native[2],f.native[1],f.native[3],appended],
  ];
  for(const native of changes) assert.throws(()=>f.history.previewReportCorrection(native,"correction",prompt,f.response),/prefix_changed|projection_changed/);
  assert.equal(f.journal.readProviderHistory(),before);
});
test("ordinary history projection never accepts reordered output",()=>{
  const f=fixture();f.history.beginNextNativeTurn();
  assert.throws(()=>f.history.prepare(f.native,"ordinary"),/projection_changed/);
});
test("nonempty annotations cannot disappear from a reordered completed response",()=>{
  const f=fixture([message.replace('"annotations":[]','"annotations":[{"type":"url_citation","url":"https://example.com"}]'),reasoning]);
  assert.throws(()=>f.history.previewReportCorrection(f.native,"correction",prompt,f.response),/projection_changed/);
});
