import assert from 'node:assert/strict';
import test from 'node:test';
import { OfficialAppServerResponsesAdapter } from './official-app-server-responses-adapter.js';

class Transport {
  clientOwnedRequestContext = true;
  calls: any[] = [];
  replies: any[] = [];
  listeners = new Set<any>();
  servers = new Set<any>();
  serial = 0;
  async request(method: string, params: any = {}) {
    this.calls.push({method, params});
    if (method === 'thread/start') return {thread:{id:`thread-${++this.serial}`}};
    if (method === 'turn/start') return {turn:{id:`turn-${this.serial}`}};
    if (method === 'thread/inject_items' || method === 'turn/interrupt') return {};
    throw Error(method);
  }
  subscribe(fn: any) { this.listeners.add(fn); return () => this.listeners.delete(fn); }
  subscribeServerRequest(fn: any) { this.servers.add(fn); return () => this.servers.delete(fn); }
  respondServerRequest(...args: any[]) { this.replies.push(args); }
  pending(turn: any) {
    for (const fn of this.servers) fn({id:7, method:'item/tool/call', params:{threadId:turn.threadId,
      turnId:turn.turnId, callId:'call-read', tool:'shell', arguments:{command:'read'}}});
  }
}
const tick = () => new Promise<void>(resolve => setImmediate(resolve));
const request = (window: string, input: any[], session = 'session') => ({model:'gpt-test', tools:[],
  client_metadata:{session_id:session, 'x-codex-turn-metadata':JSON.stringify({session_id:session,
    context_window_id:window, turn_id:'same-user-turn'})}, input});
const initial = [{type:'message',role:'user',content:[{type:'input_text',text:'read'}]}];
// CPA's readable-history projection has no opaque compaction item. The
// official desktop window identity survives in existing client metadata.
const replacement = [...initial, {type:'message',role:'assistant',content:[{type:'output_text',text:
  'Quoted historical tool result data (already returned; not a response to the current user):\n'
  + 'Tool: shell\nCall: call-read\nRecorded state: tool_returned\nActual archived output'}]},
  {type:'message',role:'developer',content:[{type:'input_text',text:'continue with this context'}]}];

test('a restarted adapter can resume the client replacement window without its old wait cache', async () => {
  const transport=new Transport(),adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const input=request('window-after',replacement);
  input.client_metadata['x-codex-turn-metadata']=JSON.stringify({session_id:'session',context_window_id:'window-after',window_number:6});
  const turn=await adapter.start(input);
  try {
    assert.deepEqual(transport.calls.find(c=>c.method==='thread/inject_items')?.params.items,replacement);
    assert.deepEqual(transport.calls.find(c=>c.method==='turn/start')?.params.input,[]);
    assert.deepEqual(transport.replies,[]);
  } finally {turn.close();}
});

for (const ordinal of [1, 2, 10]) test(`canonical desktop window_id resumes an assistant-ended replacement: ${ordinal}`, async () => {
  const transport=new Transport(), adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const items=[...initial,{type:'message',role:'assistant',content:[{type:'output_text',text:'Recorded replacement history'}]}];
  const input=request('unused',items);
  input.client_metadata['x-codex-turn-metadata']=JSON.stringify({session_id:'session',thread_id:'session',window_id:`session:${ordinal}`,request_kind:'turn'});
  Object.assign(input.client_metadata,{'x-codex-window-id':`session:${ordinal}`});
  const original=JSON.stringify(input),turn=await adapter.start(input);
  try {
    assert.deepEqual(transport.calls.find(c=>c.method==='thread/inject_items')?.params.items,items);
    assert.deepEqual(transport.calls.find(c=>c.method==='turn/start')?.params.input,[]);
    assert.equal(JSON.stringify(input),original);
    assert.deepEqual(transport.replies,[]);
  } finally {turn.close();}
});

for (const id of ['session:0','other:10','session:01','session:10junk','session:9007199254740992'])
test(`canonical cold resume rejects invalid window: ${id}`, async () => {
  const transport=new Transport(),adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const input=request('unused',[...initial,{type:'message',role:'assistant',content:[{type:'output_text',text:'history'}]}]);
  input.client_metadata['x-codex-turn-metadata']=JSON.stringify({session_id:'session',window_id:id});
  await assert.rejects(adapter.start(input),/official_app_server_current_input_required/);
  assert.equal(transport.calls.length,0);
});

test('canonical cold resume rejects conflicting outer window identity', async () => {
  const transport=new Transport(),adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const input=request('unused',[...initial,{type:'message',role:'assistant',content:[{type:'output_text',text:'history'}]}]);
  input.client_metadata['x-codex-turn-metadata']=JSON.stringify({session_id:'session',window_id:'session:10'});
  Object.assign(input.client_metadata,{'x-codex-window-id':'session:9'});
  await assert.rejects(adapter.start(input),/official_app_server_current_input_required/);
  assert.equal(transport.calls.length,0);
});

test('official assistant tail metadata resumes a complete replacement when window metadata is omitted', async () => {
  const transport=new Transport(), adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const input=request('unused',[...initial,{type:'message',role:'assistant',content:[{type:'output_text',text:'history'}],
    internal_chat_message_metadata_passthrough:{turn_id:'turn-history-1'}}]);
  delete input.client_metadata['x-codex-turn-metadata'];
  const turn=await adapter.start(input);
  try {
    assert.deepEqual(transport.calls.find(c=>c.method==='thread/inject_items')?.params.items,input.input);
    assert.deepEqual(transport.calls.find(c=>c.method==='turn/start')?.params.input,[]);
  } finally {turn.close();}
});

for(const ordinal of [1, undefined]) test(`readable compaction resumes with bound window and ordinal ${ordinal}`, async () => {
  const transport=new Transport(),adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const input=request('window-after',replacement);
  input.client_metadata['x-codex-turn-metadata']=JSON.stringify({session_id:'session',context_window_id:'window-after',window_number:ordinal});
  const original=structuredClone(input),turn=await adapter.start(input);
  try {
    assert.deepEqual(transport.calls.find(c=>c.method==='thread/inject_items')?.params.items,replacement);
    assert.deepEqual(transport.calls.find(c=>c.method==='turn/start')?.params.input,[]);
    assert.equal(transport.calls.filter(c=>c.method==='turn/start').length,1);
    assert.equal(transport.calls.filter(c=>c.method==='turn/steer').length,0);
    assert.deepEqual(transport.replies,[]);
    assert.deepEqual(input,original);
  } finally {turn.close();}
});

for(const kind of ['other-session','no-prior-user'])
test(`cold replacement resume requires an identified client replacement: ${kind}`, async () => {
  const transport=new Transport(),adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const input=request('window-after',kind==='no-prior-user'?replacement.slice(1):replacement);
  input.client_metadata['x-codex-turn-metadata']=JSON.stringify({session_id:kind==='other-session'?'other':'session',
    context_window_id:'window-after',window_number:1});
  await assert.rejects(adapter.start(input),/official_app_server_current_input_required/);
  assert.deepEqual(transport.replies,[]);
});

for (const format of ['legacy','canonical'])
for (const late of [false,true]) test(`new client context window resumes after native tool handoff; format=${format}; late notification=${late}`, async () => {
  const transport = new Transport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents:false});
  const first = await adapter.start(request('window-before',initial));
  if (!late) transport.pending(first);
  const input = request('window-after',replacement);
  if(format==='canonical') {
    input.client_metadata['x-codex-turn-metadata']=JSON.stringify({session_id:'session',window_id:'session:10'});
    Object.assign(input.client_metadata,{'x-codex-window-id':'session:10'});
  }
  const expected=JSON.stringify(input);
  let settled = false;
  const next = adapter.start(input).then(turn => {settled=true; return turn;});
  try {
    if (late) { await tick(); assert.equal(settled,false); transport.pending(first); }
    for(let n=0;n<10 && !settled;n++) await tick();
    assert.equal(settled,true,'replacement must not wait for a receipt removed by compaction');
    const second = await next;
    assert.notEqual(second.threadId,first.threadId);
    assert.deepEqual(transport.replies,[],'never fabricate a receipt or execute the old tool');
    assert.equal(JSON.stringify(input),expected);
    assert.deepEqual(transport.calls.filter(c=>c.method==='thread/inject_items').at(-1)?.params.items,replacement);
    assert.deepEqual(transport.calls.filter(c=>c.method==='turn/start').at(-1)?.params.input,[]);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,1);
    second.close();
  } finally {first.close(); try{(await next).close();}catch{}}
});

for (const kind of ['same-window','other-session','missing-window','partial-receipt'] as const)
test(`context-window handoff preserves FIFO: ${kind}`, async () => {
  const transport=new Transport(), adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const first=await adapter.start(request('window-before',initial)); transport.pending(first);
  const input:any=request(kind==='same-window'?'window-before':'window-after',initial);
  if(kind==='other-session') input.client_metadata['x-codex-turn-metadata']=JSON.stringify({session_id:'other',context_window_id:'window-after'});
  if(kind==='missing-window') delete input.client_metadata['x-codex-turn-metadata'];
  if(kind==='partial-receipt') input.input=[...initial,{type:'function_call',call_id:'call-read',name:'shell',arguments:'{}'}];
  let settled=false;const next=adapter.start(input).then(v=>{settled=true;return v;});
  try {await tick();await tick();assert.equal(settled,false);assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);}
  finally {first.close();try{(await next).close();}catch{}}
});

test('aborted queued compact rejects immediately without dispatch or releasing an active predecessor', async () => {
  const transport=new Transport(), adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const first=await adapter.start(request('window-before',initial));
  const abort=new AbortController();let rejected=false;
  const compact=adapter.compactHistory(request('window-before',initial),abort.signal).catch(e=>{rejected=true;assert.equal(e.message,'client disconnected');});
  abort.abort(Error('client disconnected'));
  try {await tick();assert.equal(rejected,true);assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);}
  finally {first.close();await compact;}
});

test('cancelled compact slots do not exhaust the session queue', async () => {
  const transport=new Transport(), adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const first=await adapter.start(request('window-before',initial));
  try {
    for(let i=0;i<32;i++) {
      const abort=new AbortController();
      const compact=adapter.compactHistory(request('window-before',initial),abort.signal);
      abort.abort(Error('withdrawn'));
      await assert.rejects(compact,/withdrawn/);
    }
    assert.equal(transport.calls.filter(c=>c.method==='thread/start').length,1);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
  } finally { first.close(); }
});

test('queued compact consumes completed receipt despite a later tool notification; next request remains serialized', async () => {
  const transport=new Transport(); let release!:()=>void;
  const base=transport.request.bind(transport);
  transport.request=async(method,params={})=>{
    if(method==='thread/start' && params.config) {
      transport.calls.push({method:'compact-enter',params});
      return new Promise((_,reject)=>{release=()=>reject(Error('compact fixture complete'));});
    }
    return base(method,params);
  };
  const adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false,
    compact:{nativeHome:process.cwd(),cwd:process.cwd(),assertCurrent(){}}});
  const first=await adapter.start(request('window-before',initial));
  const history=[...initial,{type:'function_call',name:'shell',arguments:'{}',call_id:'call-read'},
    {type:'function_call_output',call_id:'call-read',output:'actual output'}];
  const compact=adapter.compactHistory(request('window-before',history)).catch(e=>e);
  let started=false;const next=adapter.start(request('window-after',initial)).then(v=>{started=true;return v;});
  try {
    await tick();assert.equal(started,false);transport.pending(first);
    for(let i=0;i<10&&!release;i++)await tick();
    assert.equal(typeof release,'function','receipt must release old native wait before compact');
    assert.equal(started,false,'normal generation stays behind compact');
    assert.deepEqual(transport.replies,[]);
    release();assert.match((await compact).message,/compact fixture complete/);
    (await next).close();
  } finally {first.close();release?.();await compact;try{(await next).close();}catch{}}
});
