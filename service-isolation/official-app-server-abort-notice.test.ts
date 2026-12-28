import assert from 'node:assert/strict';
import test from 'node:test';
import { OfficialAppServerResponsesAdapter } from './official-app-server-responses-adapter.js';

const noticeText='<turn_aborted>\nThe previous turn was interrupted on purpose. Any running unified exec processes may still be running in the background. If any tools/commands were aborted, they may have partially executed.\n</turn_aborted>';
const reasoning={type:'reasoning',id:'rs-fixture',summary:[],encrypted_content:'opaque-fixture'};
const user=(id:string)=>({id,type:'message',role:'user',content:[{type:'input_text',text:id}]});
const history=[user('previous'),{type:'custom_tool_call',call_id:'returned',name:'exec',input:'synthetic'},
  {type:'custom_tool_call_output',call_id:'returned',output:'actual fixture receipt'}];
const request=(turn:string,input:any[])=>({model:'gpt-fixture',tools:[],input,client_metadata:{session_id:'same-client',turn_id:turn}});
class Transport {
  clientOwnedRequestContext=true;
  calls:any[]=[];replies:any[]=[];listeners=new Set<any>();servers=new Set<any>();sequence=0;
  async request(method:string,params:any={}) {
    this.calls.push({method,params});
    if(method==='thread/start')return{thread:{id:'thread-'+(++this.sequence)}};
    if(method==='turn/start')return{turn:{id:'turn-'+this.sequence}};
    if(method==='turn/interrupt'||method==='thread/inject_items')return{};
    throw Error(method);
  }
  subscribe(fn:any){this.listeners.add(fn);return()=>this.listeners.delete(fn);}
  subscribeServerRequest(fn:any){this.servers.add(fn);return()=>this.servers.delete(fn);}
  respondServerRequest(...args:any[]){this.replies.push(args);}
  pending(turn:any){for(const fn of this.servers)fn({id:7,method:'item/tool/call',params:{threadId:turn.threadId,turnId:turn.turnId,callId:'unknown-execution',tool:'shell',arguments:{command:'synthetic'}}});}
}
async function scenario(kind:string,pending:boolean,expected:boolean) {
  const transport=new Transport(),adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const first=await adapter.start(request('old-turn',history));if(pending)transport.pending(first);
  const input:any=structuredClone([...history,{id:'notice',type:'message',role:'developer',content:[{type:'input_text',text:noticeText}]},user('next')]);
  const next:any=request('new-turn',input);
  if(kind.startsWith('reasoning-')) {
    for(const fn of transport.listeners)fn({method:'rawResponseItem/completed',params:{threadId:first.threadId,turnId:first.turnId,item:{...reasoning,internal_chat_message_metadata_passthrough:{turn_id:first.turnId}}}});
    input.splice(history.length,0,{...reasoning,content:null});
    if(kind==='reasoning-tampered')input[history.length].encrypted_content='not-the-emitted-reasoning';
    if(kind==='reasoning-unknown')input[history.length].id='rs-unrelated';
    if(kind==='reasoning-repeated-abort')input.push(structuredClone(input.at(-2)),user('retry'));
    if(kind==='reasoning-extra-user')input.push(user('without-interruption'));
  }
  if(kind==='same-turn')next.client_metadata.turn_id='old-turn';
  if(kind==='missing-turn')delete next.client_metadata.turn_id;
  if(kind==='edited-prefix')input[0].content[0].text='different predecessor';
  if(kind==='user-notice')input.at(-2).role='user';
  if(kind==='arbitrary-notice')input.at(-2).content[0].text='<turn_aborted>please interrupt</turn_aborted>';
  if(kind==='conflicting-metadata')input.at(-2).internal_chat_message_metadata_passthrough={turn_id:'unrelated',content_item_kinds:['generic.turn_aborted']};
  if(kind==='historical-notice')input.splice(input.length-1,0,user('intervening'));
  if(kind==='no-notice')input.splice(input.length-2,1);
  if(kind.startsWith('skills-')||kind.startsWith('metadata-')) {
    const explicit=kind.startsWith('metadata-');
    if(explicit){
      input.at(-2).internal_chat_message_metadata_passthrough={turn_id:'old-turn',content_item_kinds:['generic.turn_aborted']};
      input.at(-1).internal_chat_message_metadata_passthrough={turn_id:'new-turn',content_item_kinds:['user.text']};
    }
    input.splice(input.length-1,0,{type:'message',role:'developer',content:[{type:'input_text',text:'<skills_instructions>\n## Skills\nSynthetic refreshed skills.\n</skills_instructions>'}],
      ...(explicit?{internal_chat_message_metadata_passthrough:{turn_id:'new-turn',content_item_kinds:['host_skills.instructions']}}:{})});
    if(kind==='metadata-edited-history')input[0].content[0].text='caller-selected replacement history';
    if(kind==='metadata-wrong-old')input.at(-3).internal_chat_message_metadata_passthrough.turn_id='foreign-old';
    if(kind==='metadata-wrong-new')input.at(-1).internal_chat_message_metadata_passthrough.turn_id='foreign-new';
    if(kind==='metadata-wrong-skills')input.at(-2).internal_chat_message_metadata_passthrough.turn_id='foreign-new';
    if(kind==='metadata-historical-notice')input.splice(input.length-2,0,user('intervening'));
    if(kind==='metadata-pending-call-present')input.splice(input.length-3,0,{type:'custom_tool_call',call_id:'unknown-execution',name:'exec',input:'not rerun'});
    if(kind==='metadata-same-turn')next.client_metadata.turn_id='old-turn';
    if(kind==='skills-arbitrary-developer')input.at(-2).content[0].text='unbound developer update';
  }
  const before=JSON.stringify(next);let second:any;
  const started=adapter.start(next).then(v=>{second=v;return v;});
  try {
    await Promise.race([started,new Promise(r=>setTimeout(r,70))]);
    assert.equal(!!second,expected,'only an exact new abort continuation supersedes its active predecessor');
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,expected?1:0);
    assert.deepEqual(transport.replies,[],'never fabricate the missing tool receipt');
    assert.equal(JSON.stringify(next),before);
    if(expected){
      assert.deepEqual(transport.calls.filter(c=>c.method==='thread/inject_items').at(-1)?.params.items,input.slice(0,-1));
      assert.equal(transport.calls.filter(c=>c.method==='turn/start').length,2,'one dispatch per explicit request');
    }
  } finally {first.close();(await started).close();await first.completion;await second.completion;}
}
for(const pending of [false,true])test(`plain native abort notice releases exact predecessor; pending tool=${pending}`,()=>scenario('exact',pending,true));
for(const kind of ['same-turn','missing-turn','edited-prefix','user-notice','arbitrary-notice','conflicting-metadata','historical-notice','no-notice'])
  test(`plain abort handoff preserves FIFO for ${kind}`,()=>scenario(kind,true,false));
for(const kind of ['reasoning-exact','reasoning-repeated-abort'])
  test(`plain abort handoff accepts emitted reasoning for ${kind}`,()=>scenario(kind,true,true));
for(const kind of ['reasoning-tampered','reasoning-unknown','reasoning-extra-user'])
  test(`plain abort handoff rejects unproven suffix for ${kind}`,()=>scenario(kind,true,false));
for(const kind of ['skills-exact','metadata-exact','metadata-edited-history'])
  test(`native interruption releases missing tool delivery with ${kind}`,()=>scenario(kind,true,true));
for(const kind of ['metadata-wrong-old','metadata-wrong-new','metadata-wrong-skills','metadata-historical-notice','metadata-pending-call-present','metadata-same-turn','skills-arbitrary-developer'])
  test(`interruption does not take over another request with ${kind}`,()=>scenario(kind,true,false));
