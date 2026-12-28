import test from 'node:test';
import assert from 'node:assert/strict';
import { currentLiteToolCatalog, prepareLiteIngress } from './current-lite-tool-catalog.js';
import { buildOfficialAppServerPlan } from './official-app-server-responses-adapter.js';
const catalog = [{type:'namespace',name:'functions',description:'',tools:[
  {type:'custom',name:'exec',description:'Original description',format:{type:'text'}},
]}];
const prefix = {type:'additional_tools',role:'developer',id:'at_current',tools:catalog};
const callbacks = ['wait','request_user_input'].map(name=>({type:'function',name,parameters:{type:'object'}}));
test('current unscoped callbacks are routed through the caller-owned namespace',()=>{
  const directory = {...prefix, tools:callbacks};
  assert.deepEqual(prepareLiteIngress({tools:callbacks}), {tools:callbacks});
  assert.deepEqual(prepareLiteIngress({input:[directory]}), {input:[{...directory,tools:[]}]});
  const explicit={tools:[{type:'namespace',name:'client',tools:callbacks}],input:[{type:'message',role:'user'}]};
  assert.equal(prepareLiteIngress(explicit),explicit);
  const plan=buildOfficialAppServerPlan({tools:callbacks,input:'next'},undefined,{nativeRawToolCatalog:false});
  assert.deepEqual(plan.dynamicTools?.map(group => group.name), ['caller_tools']);
});

test('leading additional_tools callbacks are promoted before raw catalog selection',()=>{
  const request={input:[{type:'additional_tools',role:'developer',id:'current',tools:callbacks},
    {type:'message',role:'user',content:'next'}]};
  const prepared=prepareLiteIngress(request);
  assert.deepEqual(prepared.tools,callbacks);
  assert.deepEqual((prepared.input as any[])[0].tools,[]);
  const plan=buildOfficialAppServerPlan(prepared,undefined,{nativeRawToolCatalog:false});
  assert.deepEqual(plan.dynamicTools?.map(group => group.name),['caller_tools']);
});

test('obsolete flat tool declarations are trimmed only on the delivery copy',()=>{
  const keep={type:'custom',name:'client_text'};
  const other={type:'namespace',name:'client',tools:callbacks};
  const directory={...prefix,tools:[...callbacks,{type:'custom',name:'exec'},{type:'web_search'},other,keep]};
  const history=[directory,{type:'item_reference',id:directory.id},{type:'function_call',name:'wait',call_id:'real',arguments:'{}'},
    {type:'function_call_output',call_id:'real',output:'real result'},{type:'message',role:'user',content:'next'}];
  for(const fields of [{tools:[]},{previous_response_id:'older'},{previousResponseId:'older'}]) {
    const request={...fields,input:history}, before=structuredClone(request);
    const result=prepareLiteIngress(request);
    assert.deepEqual(result,{...request,input:[{...directory,tools:[other,keep]},...history.slice(1)]});
    assert.equal(prepareLiteIngress(result),result);
    assert.deepEqual(request,before);
  }
});
test('new CLI keeps the leading current directory outside compactable history',()=>{
  const request={input:[structuredClone(prefix),{type:'message',role:'user',content:'current task'}]};
  const before=structuredClone(request);
  assert.deepEqual(currentLiteToolCatalog(request),catalog);
  assert.deepEqual(request,before);
});
test('legacy CLI and explicit root directory retain their original semantics',()=>{
  const request={input:[prefix]};
  assert.equal(currentLiteToolCatalog(request,'0.162.0-alpha.17.2'),undefined);
  for(const tools of [[],null,catalog])assert.equal(currentLiteToolCatalog({...request,tools}),tools);
});
test('old history and discovered tool results cannot enable a current catalog',()=>{
  assert.equal(currentLiteToolCatalog({input:[prefix],previous_response_id:'prior'}),undefined);
  for(const input of [[{type:'message',role:'user'},prefix],
    [{...prefix,type:'tool_search_output'}],[{...prefix,role:'assistant'}],[]]) {
    assert.equal(currentLiteToolCatalog({input}),undefined);
  }
});

test('generation consumes only the directory it registered as current',()=>{
  const later={...prefix,id:'at_later'};
  const user={type:'message',role:'user',content:[{type:'input_text',text:'next'}]};
  const input=[prefix,later,user], before=structuredClone(input);
  const plan=buildOfficialAppServerPlan({input},undefined,{nativeRawToolCatalog:true});
  assert.deepEqual(plan.threadStart?.params.dynamicTools,[{type:'rawCatalog',tools:catalog}]);
  assert.deepEqual(plan.historyItems,[later]);
  assert.deepEqual(plan.consumedItems,input);
  const explicit=buildOfficialAppServerPlan({tools:[],input},undefined,{nativeRawToolCatalog:true});
  assert.deepEqual(explicit.historyItems,[prefix,later]);
  const annotated={...prefix,internal_chat_message_metadata_passthrough:{turn_id:'original'}};
  const annotatedPlan=buildOfficialAppServerPlan({input:[annotated,user]},undefined,{nativeRawToolCatalog:true});
  assert.deepEqual(annotatedPlan.historyItems,[annotated]);
  const reused=buildOfficialAppServerPlan({input:[prefix,user]},'existing',{nativeRawToolCatalog:true});
  assert.deepEqual(reused.historyItems,[]);
  assert.equal(reused.historyInject,undefined);
  assert.deepEqual(input,before);
});

test('a resumed window containing only current configuration starts with empty input',()=>{
  const template={type:'message',role:'developer',content:[{type:'input_text',text:'Window instructions'}]};
  const options={nativeRawToolCatalog:true,nativeCurrentInstructions:true};
  for(const input of [[prefix],[prefix,template]]) {
    const request={input,instructions:''};
    const plan=buildOfficialAppServerPlan(request,'existing',options,true,true);
    assert.deepEqual(plan.dynamicTools,[{type:'rawCatalog',tools:catalog}]);
    assert.deepEqual(plan.historyItems,[]);
    assert.equal(plan.historyInject,undefined);
    assert.deepEqual(plan.turnStart.params.input,[]);
    assert.deepEqual(plan.consumedItems,input);
    if(input.length===2) assert.equal(plan.currentInstructions?.baseInstructions,'Window instructions');
    assert.throws(()=>buildOfficialAppServerPlan(request,undefined,options),
      {message:'official_app_server_current_input_required'});
  }
});
