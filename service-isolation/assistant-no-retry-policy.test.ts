import test from 'node:test';
import assert from 'node:assert/strict';
import {withoutAutomaticRetries,assistantResponsesTransport,ASSISTANT_NO_RETRY_PROVIDER} from './assistant-no-retry-policy.js';
import {OfficialAppServerResponsesAdapter} from './official-app-server-responses-adapter.js';

test('local policy preserves input and native auth while disabling request, stream, network retry and WS fallback',()=>{
 const original={model:'synthetic',dynamicTools:[],config:{openai_base_url:'http://127.0.0.1:1',features:{plugins:false},mcp_servers:{a:{enabled:false}}}};
 const before=JSON.stringify(original),v=withoutAutomaticRetries(original);
 const cfg=v.config as any,p=cfg.model_providers[ASSISTANT_NO_RETRY_PROVIDER];
 assert.equal(JSON.stringify(original),before);assert.equal(v.model,'synthetic');
 assert.equal(p.request_max_retries,0);assert.equal(p.stream_max_retries,0);assert.equal(p.supports_websockets,true);
 assert.equal(cfg.features.unbounded_connection_retries,false);assert.equal(p.requires_openai_auth,true);
 assert.equal(p.name,'OpenAI');assert.equal(p.http_headers.version,'0.169.0-alpha.11.1');
});

test('explicit HTTP comparison mode preserves the zero-retry policy',()=>{
 const cfg=withoutAutomaticRetries({model:'synthetic'},'http').config as any;
 const provider=cfg.model_providers[ASSISTANT_NO_RETRY_PROVIDER];
 assert.equal(provider.supports_websockets,false);
 assert.equal(provider.request_max_retries,0);assert.equal(provider.stream_max_retries,0);
 assert.equal(assistantResponsesTransport(),'websocket');assert.equal(assistantResponsesTransport('http'),'http');
 assert.throws(()=>assistantResponsesTransport('automatic'),/assistant_responses_transport_invalid/);
});

test('an unexpected retry notification surfaces the original error and interrupts once',async()=>{
 let listener:(n:any)=>void=()=>{};const calls:any[]=[];
 const transport={subscribe(fn:any){listener=fn;return()=>{};},async request(method:string,params:any={}){
  calls.push({method,params});if(method==='thread/start')return{thread:{id:'thread-policy'}};
  if(method==='turn/start')return{turn:{id:'turn-policy'}};return{};
 }};
 const adapter=new OfficialAppServerResponsesAdapter(transport,{disableAutomaticRetries:true});
 const turn=await adapter.start({model:'synthetic',input:'hello'});
 assert.equal(calls.find(x=>x.method==='thread/start').params.modelProvider,ASSISTANT_NO_RETRY_PROVIDER);
 const error={code:'synthetic_connection_lost',message:'original failure'};
 listener({method:'error',params:{threadId:'thread-policy',turnId:'turn-policy',willRetry:true,error}});
 let failure:any;
 for(;;){const next=await turn.nextEvent();if(!next)break;if(next.type==='response.failed')failure=next;}
 await turn.completion;
 assert.deepEqual(failure.response.error,error);
 assert.equal(calls.filter(x=>x.method==='turn/interrupt').length,1);
 assert.equal(calls.filter(x=>x.method==='turn/start').length,1);
});
