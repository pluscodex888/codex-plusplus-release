import { testToken, testAuthorization, authenticatedFetch as fetch } from "./test-http-auth.js";
import test from 'node:test';
import assert from 'node:assert/strict';
import {bindOfficialHttpSession,officialRequestSessionId,OfficialAppServerResponsesAdapter,type OfficialAppServerResponsesTransport} from './official-app-server-responses-adapter.js';
import {OfficialAppServerResponsesHttpService} from './official-app-server-responses-http-service.js';
import type {JsonRpcNotification} from './official-app-server-http-bridge.js';

test('official body session and HTTP hints remain internal and request bytes are unchanged',()=>{
 const body={input:'hello',client_metadata:{thread_id:'thread-one',session_id:'session-one'}};
 const bytes=JSON.stringify(body);bindOfficialHttpSession(body,{'thread-id':'header-thread'});
 assert.equal(officialRequestSessionId(body),'thread-one');assert.equal(JSON.stringify(body),bytes);
 const headerOnly={input:'hello'};bindOfficialHttpSession(headerOnly,{'thread-id':'thread-two','session-id':'session-two'});
 assert.equal(officialRequestSessionId(headerOnly),'thread-two');assert.deepEqual(headerOnly,{input:'hello'});
 assert.equal(officialRequestSessionId({input:'hello'}),undefined,'routing hint cannot leak to another request');
 const old={metadata:{session_id:'existing-cpa-binding'},client_metadata:{thread_id:'client'}};
 assert.equal(officialRequestSessionId(old),'existing-cpa-binding','preserve existing explicit CPA binding');
});

class Transport implements OfficialAppServerResponsesTransport {
 calls:Array<{method:string;params:Record<string,unknown>}>=[];
 listeners=new Set<(n:JsonRpcNotification)=>void>();threadCount=0;turnCount=0;
 subscribe(f:(n:JsonRpcNotification)=>void){this.listeners.add(f);return()=>{this.listeners.delete(f)}}
 async request(method:string,params:Record<string,unknown>={}){
  this.calls.push({method,params});if(method==='thread/start')return {thread:{id:`native-${++this.threadCount}`}};
  if(method==='turn/start'){
   const id=`turn-${++this.turnCount}`;
   setImmediate(()=>{for(const f of this.listeners)f({method:'turn/completed',params:{threadId:params.threadId,turnId:id,turn:{id,status:'completed'}}})});
   return {turn:{id}};
  }
  return {};
 }
}

test('actual Responses HTTP supports official client_metadata and header-only routing across conversations',async()=>{
 const transport=new Transport();const adapter=new OfficialAppServerResponsesAdapter(transport);
 const service=new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});const base=await service.start();
 try {
  for(const [body,headers,count] of [
   [{input:'one',client_metadata:{thread_id:'caller-a'}},{},1],
   [{input:'two',client_metadata:{thread_id:'caller-a'}},{},1],
   [{input:'one',client_metadata:{thread_id:'caller-b'}},{},2],
   [{input:'header-only'},{'thread-id':'caller-c'},3],
  ] as const){
   const response=await fetch(base+'/v1/responses',{method:'POST',headers:{'content-type':'application/json',...headers},body:JSON.stringify(body),signal:AbortSignal.timeout(3000)});
   assert.equal(response.status,200,await response.text());assert.equal(transport.threadCount,count);
  }
  assert.ok(transport.calls.every(c=>!('metadata' in c.params)&&!('session_id' in c.params)&&!('client_metadata' in c.params)),'routing hints are not extra RPC fields');
 }finally{await service.stop()}
});

test('compact HTTP keeps header-only session binding without synthesizing body metadata',async()=>{
 const adapter=new OfficialAppServerResponsesAdapter(new Transport());let observed:string|undefined;let bodyAfter='';
 adapter.compactHistory=async(request)=>{observed=officialRequestSessionId(request);bodyAfter=JSON.stringify(request);return {object:'response.compaction',output:[]}};
 const service=new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});const base=await service.start();
 const body={model:'gpt-test',input:[{role:'user',content:'history'}]};
 try {
  const response=await fetch(base+'/v1/responses/compact',{method:'POST',headers:{'content-type':'application/json','thread-id':'compact-owner'},body:JSON.stringify(body)});
  assert.equal(response.status,200);assert.equal(observed,'compact-owner');assert.equal(bodyAfter,JSON.stringify(body));
 }finally{await service.stop()}
});
