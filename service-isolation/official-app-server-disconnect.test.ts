import { testToken, testAuthorization, authenticatedFetch as fetch } from "./test-http-auth.js";
import test from 'node:test';
import assert from 'node:assert/strict';
import { setTimeout as delay } from 'node:timers/promises';
import { OfficialAppServerResponsesAdapter, type OfficialAppServerResponsesTransport } from './official-app-server-responses-adapter.js';
import { OfficialAppServerResponsesHttpService } from './official-app-server-responses-http-service.js';
import { OfficialAppServerStdioClient, nativeCapacityNotificationFromStderr, type JsonRpcNotification } from './official-app-server-http-bridge.js';

class RetryTransport implements OfficialAppServerResponsesTransport {
  calls: {method: string; params: Record<string, any>}[] = [];
  listeners = new Set<(n: JsonRpcNotification) => void>();
  turns = 0;
  gate?: Promise<void>;
  interruptGate?: Promise<void>;
  earlyCapacity = false;
  async request(method: string, params: Record<string, any> = {}) {
    this.calls.push({method, params});
    if (method === 'thread/start') return {thread: {id: 'thread-disconnect'}};
    if (method === 'turn/start') {
      if (this.gate) await this.gate;
      const id = `turn-${++this.turns}`;
      if (this.earlyCapacity) this.emit('error',{threadId:'thread-disconnect',turnId:id,willRetry:true,error:{codexErrorInfo:'serverOverloaded',message:'Selected model is at capacity. Please try a different model.'}});
      return {turn: {id}};
    }
    if (method === 'turn/interrupt' && this.interruptGate) await this.interruptGate;
    return {};
  }
  subscribe(listener: (n: JsonRpcNotification) => void) {this.listeners.add(listener); return () => {this.listeners.delete(listener);};}
  emit(method: string, params: Record<string, any>) {for (const listener of this.listeners) listener({method, params});}
}

async function until(predicate: () => boolean) {
  for (let n=0;n<200;n++) {if(predicate()) return; await delay(10);}
  assert.ok(predicate(), 'condition did not settle');
}

function fixture() {
  const transport = new RetryTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});
  const body = JSON.stringify({executionMode:'raw', targetModel:'synthetic', context:{client_metadata:{session_id:'same-session'},input:[{role:'user',content:'synthetic disconnect probe'}]}});
  return {transport, adapter, service, body};
}

test('detached journal retains native ownership and FIFO until the original completion', {timeout:5000}, async()=>{
  const {transport,adapter,service,body}=fixture(); const base=await service.start();
  const controllers: AbortController[]=[];
  try {
    const admitted=await fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body});
    const {turnId}=await admitted.json() as any;
    const url=base+`/codexpp/server-assistant/turns/${turnId}/events`;
    for(let n=0;n<2;n++) {const c=new AbortController();controllers.push(c);assert.equal((await fetch(url,{signal:c.signal})).status,200);}
    controllers[0].abort(); await delay(30);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
    const next=fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body,signal:AbortSignal.timeout(3000)});
    void next.catch(()=>{});controllers[1].abort();await delay(50);
    assert.equal(transport.turns,1,'a lost reader cannot release native FIFO ownership');
    assert.equal(adapter.isIdle(),false);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
    const status=await (await fetch(base+`/codexpp/server-assistant/turns/${turnId}/status`)).json() as any;
    assert.equal(status.state,'open');assert.equal(status.errorCode,null);
    transport.emit('turn/completed',{threadId:'thread-disconnect',turnId,turn:{id:turnId,status:'completed'}});
    assert.equal((await next).status,200);assert.equal(transport.turns,2);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
  } finally {controllers.forEach(c=>c.abort());await service.stop();}
});

test('capacity returns the original error, closes SSE and interrupts once without retrying', {timeout:5000},async()=>{
  const {transport,service,body}=fixture();const base=await service.start();
  let release!:()=>void;transport.interruptGate=new Promise<void>(r=>{release=r;});
  try {
    const admitted=await fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body});
    const {turnId}=await admitted.json() as any;
    const stream=await fetch(base+`/codexpp/server-assistant/turns/${turnId}/events`);
    const error={codexErrorInfo:'serverOverloaded',message:'Selected model is at capacity. Please try a different model.',additionalDetails:null};
    transport.emit('error',{threadId:'thread-disconnect',turnId,willRetry:true,error});
    const text=await stream.text();
    const failed=text.split('\n').filter(s=>s.startsWith('data: ')).map(s=>JSON.parse(s.slice(6))).find(e=>e.type==='response.failed');
    assert.deepEqual(failed.response.error,{...error,code:'server_overloaded'});
    assert.doesNotMatch(text,/response.completed/);
    await until(()=>transport.calls.some(c=>c.method==='turn/interrupt'));
    const next=fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body});
    await delay(30);assert.equal(transport.turns,1,'FIFO waits for interrupt acknowledgement');
    release();assert.equal((await next).status,200);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,1);
    assert.equal(transport.turns,2,'only explicit second request starts another turn');
  } finally {release();await service.stop();}
});

test('capacity before turn/start ACK returns error and interrupts the acknowledged turn', {timeout:5000},async()=>{
  const {transport,service,body}=fixture();transport.earlyCapacity=true;const base=await service.start();
  try {
    const admitted=await fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body});
    const {turnId}=await admitted.json() as any;
    const text=await (await fetch(base+`/codexpp/server-assistant/turns/${turnId}/events`)).text();
    assert.match(text,/serverOverloaded/);assert.match(text,/response.failed/);
    await until(()=>transport.calls.some(c=>c.method==='turn/interrupt'));
    assert.deepEqual(transport.calls.filter(c=>c.method==='turn/interrupt').map(c=>c.params),[{threadId:'thread-disconnect',turnId:'turn-1'}]);
  } finally {await service.stop();}
});

test('disconnect during native admission retains the accepted turn and its journal', {timeout:5000},async()=>{
  const {transport,adapter,service,body}=fixture();const base=await service.start();
  let release!:()=>void;transport.gate=new Promise<void>(r=>{release=r;});
  const controller=new AbortController();
  try {
    const pending=fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body,signal:controller.signal});
    void pending.catch(()=>{});await until(()=>transport.calls.some(c=>c.method==='turn/start'));
    controller.abort();await assert.rejects(pending);await delay(30);release();
    await until(()=>transport.turns===1);await delay(30);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
    assert.equal(adapter.isIdle(),false);
    const statusUrl=base+'/codexpp/server-assistant/turns/turn-1/status';
    assert.equal((await (await fetch(statusUrl)).json() as any).state,'open');
    transport.emit('turn/completed',{threadId:'thread-disconnect',turnId:'turn-1',turn:{id:'turn-1',status:'completed'}});
    await until(()=>adapter.isIdle());
    assert.equal((await (await fetch(statusUrl)).json() as any).state,'completed');
    assert.equal(transport.calls.filter(c=>c.method==='turn/start').length,1);
  } finally {release();controller.abort();await service.stop();}
});

test('normally completed journal is not canceled when its connection closes', {timeout:5000},async()=>{
  const {transport,service,body}=fixture();const base=await service.start();
  try {
    const admitted=await fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body});
    const {turnId}=await admitted.json() as any;
    const stream=await fetch(base+`/codexpp/server-assistant/turns/${turnId}/events`);
    transport.emit('turn/completed',{threadId:'thread-disconnect',turnId,turn:{id:turnId,status:'completed'}});
    assert.match(await stream.text(),/response.completed/);
    await delay(30);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
  } finally {await service.stop();}
});

test('official Reconnecting wrapper is terminal when additionalDetails is capacity', {timeout:5000},async()=>{
  const {transport,service,body}=fixture();const base=await service.start();
  try {
    const {turnId}=await (await fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body})).json() as any;
    const stream=await fetch(base+`/codexpp/server-assistant/turns/${turnId}/events`);
    const error={message:'Reconnecting... 1/5',codexErrorInfo:{responseStreamDisconnected:{httpStatusCode:null}},additionalDetails:'stream disconnected before completion: Selected model is at capacity. Please try a different model.',misalignment:null};
    transport.emit('error',{threadId:'thread-disconnect',turnId,willRetry:true,error});
    const text=await stream.text();
    const failed=text.split('\n').filter(x=>x.startsWith('data: ')).map(x=>JSON.parse(x.slice(6))).find(x=>x.type==='response.failed');
    assert.deepEqual(failed.response.error,{...error,code:'server_overloaded'},'preserve every native field and the already deployed stable capacity code');
    await until(()=>transport.calls.some(x=>x.method==='turn/interrupt'));
    assert.equal(transport.calls.filter(x=>x.method==='turn/start').length,1);
    assert.equal(transport.calls.filter(x=>x.method==='turn/interrupt').length,1);
  } finally {await service.stop();}
});

test('capacity diagnostic parser requires native retry target, exact cause, and a native turn ID',()=>{
  const thread='00000000-0000-4000-8000-000000000001',turn='00000000-0000-4000-8000-000000000002';
  const line=`2026-11-03T12:03:34Z WARN session_loop{thread_id=${thread}}:codex_core::responses_retry: stream disconnected - retrying sampling request (1/5 in 320s)... turn_id=${turn} sampling_error=Selected model is at capacity. Please try a different model.`;
  assert.deepEqual(nativeCapacityNotificationFromStderr(line)?.params,{threadId:thread,turnId:turn,willRetry:true,error:{code:'server_overloaded',message:'Selected model is at capacity. Please try a different model.'}});
  assert.ok(nativeCapacityNotificationFromStderr('\x1b[33m'+line+'\x1b[0m'));
  assert.ok(nativeCapacityNotificationFromStderr(line.replace('sampling_error=','sampling_error=stream disconnected before completion: ')));
  assert.equal(nativeCapacityNotificationFromStderr(line.replace(`session_loop{thread_id=${thread}}:`,''))?.params?.turnId,turn);
  assert.deepEqual(nativeCapacityNotificationFromStderr(JSON.stringify({target:'codex_core::responses_retry',fields:{message:'stream disconnected - retrying sampling request (1/5 in 320s)...',sampling_error:'Selected model is at capacity. Please try a different model.',turn_id:turn},spans:[{thread_id:thread}]})),nativeCapacityNotificationFromStderr(line));
  for(const invalid of [line.replace('codex_core::responses_retry','user-tool'),line.replace('sampling_error=','user_input='),line.replace(thread,'missing'),line.replace(turn,'missing'),line.replace('Selected model is at capacity.','An unrelated connection failed.')]) assert.equal(nativeCapacityNotificationFromStderr(invalid),undefined);
});

test('hidden first native capacity diagnostic closes HTTP and interrupts through actual child stderr', {timeout:5000},async()=>{
  const thread='00000000-0000-4000-8000-000000000001',turn='00000000-0000-4000-8000-000000000002';
  const code=`if(!process.env.RUST_LOG.includes('other=error,codex_core::responses_retry=warn'))process.exit(8);const rl=require('readline').createInterface({input:process.stdin});rl.on('line',s=>{const j=JSON.parse(s);if(!j.id)return;let result={};if(j.method==='thread/start')result={thread:{id:'${thread}'}};if(j.method==='turn/start')result={turn:{id:'${turn}'}};console.log(JSON.stringify({id:j.id,result}));if(j.method==='turn/start'){const d='2026-11-03T12:03:34Z WARN codex_core::responses_retry: stream disconnected - retrying sampling request (1/5 in 320s)... turn_id=${turn} sampling_error=Selected model is at capacity. Please try a different model.\\n';process.stderr.write(d.slice(0,90));setTimeout(()=>process.stderr.write(d.slice(90)),15);}});`;
  const client=new OfficialAppServerStdioClient({executable:process.execPath,cwd:process.cwd(),spawnArgs:['-e',code],env:{RUST_LOG:'other=error'}});
  const calls:string[]=[];
  const adapter=new OfficialAppServerResponsesAdapter({request:(method,params)=>{calls.push(method);return client.request(method,params);},subscribe:listener=>client.subscribe(listener)});
  const service=new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});
  try {
    await client.start();const base=await service.start();
    const body=JSON.stringify({executionMode:'raw',targetModel:'synthetic',context:{client_metadata:{session_id:'hidden-capacity'},input:[{role:'user',content:'synthetic'}]}});
    const admitted=await fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body});
    const {turnId}=await admitted.json() as any;
    const text=await (await fetch(base+`/codexpp/server-assistant/turns/${turnId}/events`,{signal:AbortSignal.timeout(1500)})).text();
    assert.match(text,/response.failed/);assert.match(text,/server_overloaded/);assert.doesNotMatch(text,/response.completed/);
    await until(()=>calls.includes('turn/interrupt'));
    assert.equal(calls.filter(x=>x==='turn/start').length,1);assert.equal(calls.filter(x=>x==='turn/interrupt').length,1);
  } finally {await service.stop();client.close();}
});



test('direct Responses disconnect drains the accepted producer without a native interrupt', {timeout:5000},async()=>{
  const {transport,adapter,service}=fixture();const base=await service.start();const controller=new AbortController();
  try {
    const body=JSON.stringify({model:'synthetic',metadata:{session_id:'direct-detach'},input:[{role:'user',content:'synthetic direct detach'}],stream:true,tools:[]});
    assert.equal((await fetch(base+'/v1/responses',{method:'POST',headers:{'content-type':'application/json'},body,signal:controller.signal})).status,200);
    controller.abort();await delay(50);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
    assert.equal(adapter.isIdle(),false);
    transport.emit('turn/completed',{threadId:'thread-disconnect',turnId:'turn-1',turn:{id:'turn-1',status:'completed'}});
    await until(()=>adapter.isIdle());
    assert.equal(transport.calls.filter(c=>c.method==='turn/start').length,1);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
  } finally {controller.abort();await service.stop();}
});

test('disconnect withdraws a queued request before native start without releasing its predecessor', {timeout:5000},async()=>{
  const {transport,adapter,service,body}=fixture();const base=await service.start();const controller=new AbortController();
  try {
    const first=await (await fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body})).json() as any;
    const pending=fetch(base+'/codexpp/server-assistant/sessions/sync',{method:'POST',headers:{'content-type':'application/json'},body,signal:controller.signal});
    void pending.catch(()=>{});await delay(50);controller.abort();await assert.rejects(pending);await delay(30);
    assert.equal(transport.calls.filter(c=>c.method==='turn/start').length,1);
    assert.equal(adapter.isIdle(),false);assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
    transport.emit('turn/completed',{threadId:'thread-disconnect',turnId:first.turnId,turn:{id:first.turnId,status:'completed'}});
    await until(()=>adapter.isIdle());assert.equal(transport.calls.filter(c=>c.method==='turn/start').length,1);
  } finally {controller.abort();await service.stop();}
});
