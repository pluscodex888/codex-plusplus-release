import assert from 'node:assert/strict';
import test from 'node:test';
import { OfficialAppServerResponsesAdapter } from './official-app-server-responses-adapter.js';

const history=[{type:'message',role:'user',content:[{type:'input_text',text:'original goal'}]}];
const reasoning={type:'reasoning',id:'rs-delivered',summary:[],encrypted_content:'opaque-delivered'};
const request=(turn:string,input:any[])=>({model:'synthetic',tools:[],input,client_metadata:{session_id:'goal-session',turn_id:turn}});
class Transport {
  clientOwnedRequestContext=true;calls:any[]=[];replies:any[]=[];listeners=new Set<any>();servers=new Set<any>();sequence=0;
  async request(method:string,params:any={}) {this.calls.push({method,params});
    if(method==='thread/start')return{thread:{id:'thread-'+(++this.sequence)}};
    if(method==='turn/start')return{turn:{id:'turn-'+this.sequence}};
    if(method==='turn/interrupt'||method==='thread/inject_items')return{};
    throw Error(method);
  }
  subscribe(fn:any){this.listeners.add(fn);return()=>this.listeners.delete(fn);}
  subscribeServerRequest(fn:any){this.servers.add(fn);return()=>this.servers.delete(fn);}
  respondServerRequest(...args:any[]){this.replies.push(args);}
  pending(t:any){for(const fn of this.servers)fn({id:7,method:'item/tool/call',params:{threadId:t.threadId,turnId:t.turnId,callId:'undelivered-tool',tool:'shell',arguments:{command:'synthetic'}}});}
}
async function scenario(kind:string,expected:boolean){
  const transport=new Transport(),adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const first=await adapter.start(request('old',history));if(kind!=='no-wait')transport.pending(first);
  for(const fn of transport.listeners)fn({method:'rawResponseItem/completed',params:{threadId:first.threadId,turnId:first.turnId,item:reasoning}});
  const input:any[]=structuredClone([...history,{...reasoning,content:null},{type:'message',role:'user',content:[{type:'input_text',text:'continue goal'}],internal_chat_message_metadata_passthrough:{turn_id:'new',content_item_kinds:['goal.internal_context']}}]);
  const next:any=request('new',input);
  if(kind==='same-turn')next.client_metadata.turn_id='old';
  if(kind==='wrong-turn')input.at(-1).internal_chat_message_metadata_passthrough.turn_id='other';
  if(kind==='no-metadata')delete input.at(-1).internal_chat_message_metadata_passthrough;
  if(kind==='wrong-kind')input.at(-1).internal_chat_message_metadata_passthrough.content_item_kinds=['generic.turn_aborted'];
  if(kind==='prefix-edited')input[0].content[0].text='different';
  if(kind==='unknown-reasoning')input[1].encrypted_content='not-emitted';
  if(kind==='duplicate-reasoning')input.splice(1,0,structuredClone(input[1]));
  if(kind==='unobserved-tool')input.splice(2,0,{type:'custom_tool_call',call_id:'undelivered-tool',name:'exec',input:'must not replay'});
  if(kind==='no-reasoning')input.splice(1,1);
  const before=JSON.stringify(next),controller=new AbortController();let second:any;
  const started=adapter.start(next,undefined,controller.signal).then(v=>(second=v));
  try{
    await Promise.race([started,new Promise(r=>setTimeout(r,80))]);
    assert.equal(!!second,expected);assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,expected?1:0);
    assert.deepEqual(transport.replies,[],'never fabricate tool execution');assert.equal(JSON.stringify(next),before,'immutable input');
    if(expected){assert.equal(transport.calls.filter(c=>c.method==='turn/start').length,2);assert.deepEqual(transport.calls.filter(c=>c.method==='thread/inject_items').at(-1)?.params.items,input.slice(0,-1));}
  }finally{if(!second){controller.abort();await started.catch(()=>{});}first.close();second?.close();await first.completion;if(second)await second.completion;}
}
for(const kind of ['observed-reasoning','no-reasoning'])test(`goal continuation releases proven old tool wait: ${kind}`,()=>scenario(kind,true));
for(const kind of ['same-turn','wrong-turn','no-metadata','wrong-kind','prefix-edited','unknown-reasoning','duplicate-reasoning','unobserved-tool','no-wait'])test(`goal continuation preserves ownership: ${kind}`,()=>scenario(kind,false));
