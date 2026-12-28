import test from 'node:test';
import assert from 'node:assert/strict';
import {buildOfficialAppServerPlan} from './official-app-server-responses-adapter.js';
const request={model:'synthetic-model',input:[{role:'user',content:'synthetic request'}]};
test('explicit empty instructions and whitespace remain exact optional text',()=>{
 for(const instructions of ['', ' \t\r\n', ' keep spacing ']){
  const body={...request,instructions},before=structuredClone(body);
  const plan=buildOfficialAppServerPlan(body);
  assert.ok(Object.hasOwn(plan.threadStart!.params,'baseInstructions'));
  assert.equal(plan.threadStart!.params.baseInstructions,instructions);
  assert.deepEqual(body,before);
 }
});
test('absent and null instructions keep the official default override absent',()=>{
 for(const body of [request,{...request,instructions:undefined},{...request,instructions:null}]){
  assert.equal(Object.hasOwn(buildOfficialAppServerPlan(body).threadStart!.params,'baseInstructions'),false);
 }
});
test('non-text instructions still produce the precise 400 validation code',()=>{
 for(const instructions of [0,false,[],{},['text']])assert.throws(()=>buildOfficialAppServerPlan({...request,instructions}),/official_app_server_instructions_invalid/);
});
