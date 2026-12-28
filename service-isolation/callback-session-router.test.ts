import test from 'node:test';
import assert from 'node:assert/strict';
import { CallbackSessionRouter } from './callback-session-router.js';
import { bindOfficialHttpSession, officialRequestSessionId, type OfficialAppServerResponsesAdapter } from './official-app-server-responses-adapter.js';
import { withoutAutomaticRetries, ASSISTANT_NO_RETRY_PROVIDER } from './assistant-no-retry-policy.js';

const tools = ['wait','request_user_input'].map(name=>({type:'function',name,parameters:{type:'object'}}));
const mixed = [{type:'custom',name:'exec'}, ...tools,{type:'namespace',name:'collaboration',tools:[]},
  {type:'web_search'},{type:'function',name:'codexpp_local_web'}];
const req = (extra:Record<string,unknown>)=>({metadata:{session_id:'s'},input:'test',...extra});
class Backend {
  calls:string[]=[]; busy = false; known = false; response?: string;
  deliveries:Record<string,unknown>[]=[];
  gate?: Promise<void>;
  constructor(readonly label:string) {}
  hasSession() {return this.known;}
  sessionBusy() {return this.busy;}
  hasResponseId(id:unknown) {return id === this.response;}
  async start(request:Record<string,unknown>) {this.calls.push('start');this.deliveries.push(request);await this.gate;this.known=true;return this.label;}
  async respondServerRequestForSession() {this.calls.push('respond');return this.label;}
  async compactSession() {return this.label;}
  async compactHistory(request:Record<string,unknown>) {this.deliveries.push(request);return this.label;}
  readAccountInfo() {return this.label;}
  activeToolOutputTurn() {return this.label;}
}
function setup() {
  const primary=new Backend('primary'), callbacks=new Backend('standard');
  const router=new CallbackSessionRouter(primary as unknown as OfficialAppServerResponsesAdapter,callbacks as unknown as OfficialAppServerResponsesAdapter);
  return {router,primary,callbacks};
}
test('six-tool sync, follow-up receipts and control requests retain their caller', async()=>{
  const {router,callbacks,primary}=setup();
  assert.equal(await router.start(req({tools:mixed})),'standard');
  callbacks.response='prev';
  assert.equal(await router.start(req({previous_response_id:'prev'})),'standard');
  assert.equal(await router.respondServerRequestForSession('s','rpc-id',{}),'standard');
  assert.equal(await router.compactSession('s'),'standard');
  assert.equal(router.activeToolOutputTurn(req({previous_response_id:'prev'})),'standard');
  assert.deepEqual(primary.calls,[]);
});
test('an active admission cannot switch process, replay or capture another session',async()=>{
  const {router,callbacks,primary}=setup();
  let release!:()=>void;
  callbacks.gate=new Promise(done=>{release=done;});
  const initial=router.start(req({tools})), continued=router.start(req({}));
  assert.equal(await router.start({metadata:{session_id:'independent'},input:'x'}),'primary');
  primary.response='primary-id';
  await assert.rejects(router.start(req({previous_response_id:'primary-id'})),/session_conflict/);
  release(); await Promise.all([initial,continued]);
  assert.equal(callbacks.calls.length,2);
  callbacks.response='primary-id';
  await assert.rejects(router.start(req({previous_response_id:'primary-id'})),/ambiguous/);
});
test('required-native flat callbacks use the standard owner while ordinary requests retain primary handling',async()=>{
  const {router,primary}=setup();
  for (const r of [req({tools:[]}),req({tools,tool_choice:'none'}),req({tools:[...tools,{type:'unknown'}]})])
    assert.equal(await router.start(r),'primary');
  const native={material:{claims:{require_domain:true}}};
  assert.equal(await router.start(req({}),native as never),'primary');
  assert.equal(await router.start(req({tools}),native as never),'standard');
  primary.busy=true;
  assert.equal(await router.start(req({tools})),'primary');
});
test('leading Lite callback catalog selects standard before generation or compaction admission',async()=>{
  const {router,callbacks,primary}=setup();
  const user={type:'message',role:'user',content:'continue'};
  const prefix={type:'additional_tools',role:'developer',id:'at_current',tools:mixed};
  const request=req({input:[prefix,user]});
  const before=structuredClone(request);
  assert.equal(await router.start(request),'standard');
  assert.equal(await router.compactHistory(request),'standard');
  for(const delivery of callbacks.deliveries) {
    assert.deepEqual(delivery.tools,mixed);
    assert.deepEqual(delivery.input,[{...prefix,tools:mixed.slice(3).filter(t=>t.type!=='web_search')},user]);
  }
  assert.deepEqual(request,before);
  assert.deepEqual(primary.deliveries,[]);
});
test('a leading catalog does not take over a primary response, active turn or explicit tool selection',async()=>{
  const {router,callbacks,primary}=setup();
  const request=req({input:[{type:'additional_tools',role:'developer',tools}, {type:'message',role:'user',content:'continue'}]});
  const previous={...request,previous_response_id:'primary-id'};
  const explicit={...request,tools:[]};
  const disabled={...request,tool_choice:'none'};
  primary.response='primary-id';
  assert.equal(await router.start(previous),'primary');
  assert.equal(await router.start(explicit),'primary');
  assert.equal(await router.start(disabled),'primary');
  primary.busy=true;
  assert.equal(await router.start(request),'primary');
  for (const [index,original] of [previous,explicit,disabled,request].entries()) {
    assert.equal(primary.deliveries[index],original);
  }
  assert.deepEqual(callbacks.deliveries,[]);
});
test('leading Lite normalization retains a header-only session on the callback delivery', async()=>{
  const {router,callbacks}=setup();
  const request={input:[
    {type:'additional_tools',role:'developer',tools},
    {type:'message',role:'user',content:'continue'},
  ]};
  bindOfficialHttpSession(request,{'thread-id':'header-only-session'});
  assert.equal(await router.start(request),'standard');
  assert.equal(await router.compactHistory(request),'standard');
  for (const delivery of callbacks.deliveries) {
    assert.notEqual(delivery,request);
    assert.equal(officialRequestSessionId(delivery),'header-only-session');
    assert.deepEqual(Object.keys(delivery).sort(),['input','tools']);
  }
});
test('standard callback process sends its own CLI headers and uses HTTP with zero retries',()=>{
  const params=withoutAutomaticRetries({},'http',true) as any;
  const provider=params.config.model_providers[ASSISTANT_NO_RETRY_PROVIDER];
  assert.equal(provider.request_max_retries,0);assert.equal(provider.stream_max_retries,0);
  assert.equal(provider.requires_openai_auth,true);assert.equal(provider.supports_websockets,false);
  assert.equal(Object.hasOwn(provider,'http_headers'),false);
});
