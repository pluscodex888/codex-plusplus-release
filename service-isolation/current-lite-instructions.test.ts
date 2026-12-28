import test from 'node:test';
import assert from 'node:assert/strict';
import {currentLiteInstructions} from './current-lite-instructions.js';
import {buildOfficialAppServerPlan} from './official-app-server-responses-adapter.js';
const message=(role:string,text:string)=>({type:'message',role,content:[{type:'input_text',text}]});
const template={...message('developer','  OFFICIAL_MODEL_TEMPLATE\nExplain before tools.\n'),id:'official-template',internal_chat_message_metadata_passthrough:{synthetic:true}};
const custom=message('developer','USER_CUSTOM_UNCHANGED');
const request={model:'gpt-6.2-astra',instructions:'',input:[{type:'additional_tools',role:'developer',tools:[]},template,custom,message('user','CURRENT_TASK')]};
test('only the current model template becomes native persistent base instructions',()=>{
 const before=structuredClone(request);
 assert.deepEqual(currentLiteInstructions(request),{config:{baseInstructions:template.content[0].text},indexes:[1]});
 const plan=buildOfficialAppServerPlan(request,undefined,{nativeRawToolCatalog:true,nativeCurrentInstructions:true});
 assert.equal(plan.threadStart!.params.baseInstructions,template.content[0].text);
 assert.ok(plan.historyItems!.some(i=>JSON.stringify(i)===JSON.stringify(custom)));
 assert.equal(plan.historyItems!.some(i=>JSON.stringify(i)===JSON.stringify(template)),false);
 assert.deepEqual(plan.consumedItems,request.input);assert.deepEqual(request,before);
});
test('legacy CLI, explicit root instructions and no transport capability keep existing behavior',()=>{
 assert.equal(currentLiteInstructions(request,'0.162.0-alpha.17.2'),undefined);
 for(const instructions of ['explicit',null,undefined])assert.equal(currentLiteInstructions({...request,instructions}),undefined);
 const plan=buildOfficialAppServerPlan(request,undefined,{nativeRawToolCatalog:true});
 assert.equal(plan.threadStart!.params.baseInstructions,'');assert.ok(plan.historyItems!.includes(template));
});
test('unknown structures and later history are never inferred to be current templates',()=>{
 for(const item of [{...template,unknown:'metadata'},message('assistant','not template'),{...template,content:[...template.content,...template.content]}])
  assert.equal(currentLiteInstructions({...request,input:[request.input[0],item,custom]}),undefined);
 assert.equal(currentLiteInstructions({...request,input:[message('user','task'),template]}),undefined);
});
test('tool pairs and trailing instructions remain exact on continuation',()=>{
 const pair=[{type:'function_call',name:'exec',call_id:'c1',arguments:'{}'},{type:'function_call_output',call_id:'c1',output:'REAL_RECEIPT'}];
 const tail=message('developer','CURRENT_TRAILING_CONTEXT');
 const body={...request,input:[...request.input,...pair,tail]};
 const plan=buildOfficialAppServerPlan(body,'same-thread',{nativeRawToolCatalog:true,nativeCurrentInstructions:true});
 assert.deepEqual(plan.historyItems!.slice(-3),[...pair,tail]);
 assert.equal(plan.turnStart.params.threadId,'same-thread');assert.equal(plan.threadStart,undefined);
});
