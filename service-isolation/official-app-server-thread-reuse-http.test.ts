import { testToken, testAuthorization, authenticatedFetch as fetch } from "./test-http-auth.js";
import test from 'node:test';
import assert from 'node:assert/strict';
import {get as httpGet, type IncomingMessage} from 'node:http';
import {OfficialAppServerResponsesAdapter, type OfficialAppServerAdapterTurn, type OfficialAppServerResponsesTransport} from './official-app-server-responses-adapter.js';
import {OfficialAppServerResponsesHttpService} from './official-app-server-responses-http-service.js';
import type {JsonRpcNotification, JsonRpcServerRequest} from './official-app-server-http-bridge.js';

type Json = Record<string, any>;
const deferred = () => {
  let resolve!: () => void;
  const promise = new Promise<void>(done => { resolve = done; });
  return {promise, resolve};
};

class JournalTransport implements OfficialAppServerResponsesTransport {
  clientOwnedRequestContext = true;
  nativeToolDelegation = true;
  nativeRawToolCatalog = true;
  calls: {method: string; params: Json}[] = [];
  replies: {id: string | number; result: unknown}[] = [];
  notifications = new Set<(event: JsonRpcNotification) => void>();
  requests = new Set<(event: JsonRpcServerRequest) => void>();
  threadCount = 0;
  turnCount = 0;
  threadId = '';
  turnId = '';
  async request(method: string, params: Json = {}): Promise<unknown> {
    this.calls.push({method, params: structuredClone(params)});
    if (method === 'thread/start') return {thread: {id: this.threadId = `journal-thread-${++this.threadCount}`}};
    if (method === 'turn/start') return {turn: {id: this.turnId = `journal-turn-${++this.turnCount}`}};
    return {};
  }
  subscribe(listener: (event: JsonRpcNotification) => void) { this.notifications.add(listener); return () => this.notifications.delete(listener); }
  subscribeServerRequest(listener: (event: JsonRpcServerRequest) => void) { this.requests.add(listener); return () => this.requests.delete(listener); }
  respondServerRequest(id: string | number, result: unknown) { this.replies.push({id, result: structuredClone(result)}); }
  emit(method: string, params: Json) {
    for (const listener of this.notifications) listener({method, params: {threadId: this.threadId, turnId: this.turnId, ...params}});
  }
  usage(id: string) {
    this.emit('rawResponse/completed', {responseId: id, usage: {input_tokens: 21, output_tokens: 4, total_tokens: 25, cached_input_tokens: 0, reasoning_output_tokens: 0}});
  }
  call(originalItem: Json) {
    for (const listener of this.requests) listener({id: 41, method: 'codexpp/tool/call', params: {
      threadId: this.threadId, turnId: this.turnId, callId: originalItem.call_id,
      name: originalItem.name, arguments: originalItem.arguments, originalItem,
    }});
  }
}

const parseEvents = (body: string): Json[] => body.split('\n').filter(line => line.startsWith('data: ')).map(line => JSON.parse(line.slice(6)));

test('HTTP failure cleanup preserves a confirmed native thread for the next user submission', {timeout: 8000}, async () => {
  class RetainedTransport extends JournalTransport {
    retainThreadForContinuation(_threadId: string) {
      let retained = true;
      return {release: () => {retained = false;}, isRetained: () => retained,
        claim: () => {if (!retained) return; retained = false; return {release() {}};}};
    }
  }
  const transport = new RetainedTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false, disableAutomaticRetries: true});
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});
  const base = await service.start();
  const firstUser = {type: 'message', role: 'user', content: [{type: 'input_text', text: 'Original request.'}]};
  const sync = async (input: Json[]) => {
    const response = await fetch(base+'/codexpp/server-assistant/sessions/sync', {method: 'POST',
      headers: {'content-type': 'application/json'}, signal: AbortSignal.timeout(5000),
      body: JSON.stringify({targetModel: 'journal-model', executionMode: 'raw',
        context: {externalSessionId: 'failed-journal-session', input, tools: []}})});
    assert.equal(response.status, 200);
    return response.json() as Promise<Json>;
  };
  const events = async (id: string) => {
    const response = await fetch(base+`/codexpp/server-assistant/turns/${id}/events?offset=0`, {signal: AbortSignal.timeout(5000)});
    assert.equal(response.status, 200);
    return parseEvents(await response.text());
  };
  try {
    const first = await sync([firstUser]);
    const nativeThread = transport.threadId, nativeTurn = transport.turnId;
    transport.emit('error', {willRetry: false, error: {code: 'fixture_failure', message: 'Original provider error'}});
    const failed = await events(first.turnId);
    assert.equal(failed.filter(e => e.type === 'response.failed').length, 1);
    assert.equal(failed.some(e => e.type === 'response.completed'), false);
    assert.equal(transport.turnCount, 1);
    transport.emit('turn/completed', {turn: {id: nativeTurn, status: 'failed'}});
    const next = await sync([firstUser, {type: 'message', role: 'user', content: [{type: 'input_text', text: 'Continue explicitly.'}]}]);
    assert.equal(transport.threadId, nativeThread);
    assert.equal(transport.threadCount, 1);
    assert.equal(transport.turnCount, 2);
    transport.usage('real-fixture-response');
    transport.emit('turn/completed', {turn: {id: transport.turnId, status: 'completed'}});
    assert.equal((await events(next.turnId)).filter(e => e.type === 'response.completed').length, 1);
    assert.equal(transport.replies.length, 0);
  } finally {await service.stop();}
});

test('a delayed old legacy journal cannot claim or consume the next reused tool phase', {timeout: 8000}, async () => {
  const transport = new JournalTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false});
  const originalStart = adapter.start.bind(adapter);
  const terminalRead = deferred(), releaseOldTerminal = deferred();
  const wrapped = new WeakSet<OfficialAppServerAdapterTurn>();
  let delayed = false;
  // Delay delivery of one real terminal to the journal, after the adapter's
  // native tool wait is ready. HTTP control remains independently available.
  adapter.start = async (...args: Parameters<typeof originalStart>) => {
    const turn = await originalStart(...args);
    if (!wrapped.has(turn)) {
      wrapped.add(turn);
      const delayTerminal = (read: typeof turn.nextEvent): typeof turn.nextEvent => async () => {
          const event = await read();
          if (!delayed && event?.type === 'response.completed') {
            delayed = true; terminalRead.resolve();
            await releaseOldTerminal.promise;
          }
          return event;
        };
      turn.nextEvent = delayTerminal(turn.nextEvent.bind(turn));
      if (turn.captureEventReader) {
        const capture = turn.captureEventReader.bind(turn);
        turn.captureEventReader = () => delayTerminal(capture());
      }
    }
    return turn;
  };
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});
  const base = await service.start();
  const input = [{type: 'message', role: 'user', content: [{type: 'input_text', text: 'Synthetic journal phase isolation.'}]}];
  const call = {type: 'function_call', call_id: 'journal-call', name: 'lookup', arguments: '{"q":"synthetic"}'};
  const receipt = {type: 'function_call_output', call_id: call.call_id, output: 'The actual caller result.'};
  const tools = [{type: 'function', name: 'lookup', description: 'Synthetic lookup.', parameters: {type: 'object', properties: {q: {type: 'string'}}}}];
  const sync = async (items: Json[]) => {
    const result = await fetch(base + '/codexpp/server-assistant/sessions/sync', {
      method: 'POST', headers: {'content-type': 'application/json'}, signal: AbortSignal.timeout(5000),
      body: JSON.stringify({targetModel: 'journal-model', executionMode: 'raw', context: {externalSessionId: 'journal-session', input: items, tools}}),
    });
    assert.equal(result.status, 200);
    return result.json() as Promise<Json>;
  };
  const events = async (turnId: string) => {
    const result = await fetch(base + `/codexpp/server-assistant/turns/${turnId}/events?offset=0`, {signal: AbortSignal.timeout(5000)});
    assert.equal(result.status, 200);
    return parseEvents(await result.text());
  };
  try {
    const first = await sync(input);
    transport.usage('journal-physical-1'); transport.call(call);
    await terminalRead.promise;
    const next = await sync([...input, call, receipt]);
    assert.notEqual(next.turnId, first.turnId, 'each completed HTTP phase needs its own journal despite sharing one live native handle');
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.threadCount, 1);
    assert.equal(transport.turnCount, 1);
    assert.equal(transport.calls.filter(item => item.method === 'turn/interrupt').length, 0);
    assert.deepEqual(transport.replies, [{id: 41, result: {success: true, responseItem: receipt}}]);
    releaseOldTerminal.resolve();
    await new Promise<void>(resolve => setImmediate(resolve));
    const answer = {type: 'message', id: 'journal-answer', role: 'assistant', content: [{type: 'output_text', text: 'Final phase alone.'}]};
    transport.emit('rawResponseItem/completed', {item: answer});
    transport.usage('journal-physical-2');
    transport.emit('turn/completed', {turn: {id: transport.turnId, status: 'completed'}});
    const [oldEvents, nextEvents] = await Promise.all([events(first.turnId), events(next.turnId)]);
    const oldCompleted = oldEvents.filter(event => event.type === 'response.completed');
    const nextCompleted = nextEvents.filter(event => event.type === 'response.completed');
    assert.equal(oldCompleted.length, 1);
    assert.equal(nextCompleted.length, 1);
    assert.deepEqual(oldCompleted[0].response.output, [call]);
    assert.deepEqual(nextCompleted[0].response.output, [answer]);
    assert.ok(oldEvents.every(event => !JSON.stringify(event).includes('Final phase alone.')));
    assert.ok(nextEvents.every(event => !JSON.stringify(event).includes('journal-call')));
  } finally {
    releaseOldTerminal.resolve();
    await service.stop();
  }
});

// Restored equivalent coverage from the earlier slow-reader fixture. The
// delayed-producer regression above remains separate from socket backpressure.
class SlowReaderReceiptTransport extends JournalTransport {
  publishTool(delegated: boolean) {
    const args={q:'q'.repeat(256*1024)};
    const originalItem={type:'function_call',call_id:'slow-reader-call',name:'lookup',arguments:JSON.stringify(args)};
    const event:JsonRpcServerRequest=delegated
      ?{id:81,method:'codexpp/tool/call',params:{threadId:this.threadId,turnId:this.turnId,
        callId:originalItem.call_id,name:originalItem.name,originalItem}}
      :{id:81,method:'item/tool/call',params:{threadId:this.threadId,turnId:this.turnId,
        callId:originalItem.call_id,tool:originalItem.name,arguments:args}};
    for(const listener of this.requests)listener(event);
    this.usage('slow-reader-physical-first');
    return originalItem;
  }
  finishSecondPhase() {
    const answer={type:'message',id:'slow-reader-answer',role:'assistant',
      content:[{type:'output_text',text:'SECOND_PHASE_EXACT'}]};
    this.emit('rawResponseItem/completed',{item:answer});
    this.emit('turn/completed',{turn:{id:this.turnId,status:'completed'}});
    this.usage('slow-reader-physical-second');
    return answer;
  }
}

const openPausedLegacyReader=(url:string):Promise<IncomingMessage>=>new Promise((resolve,reject)=>{
  const request=httpGet(url,{headers:{authorization:testAuthorization}},response=>{response.pause();resolve(response);});
  request.once('error',reject);
});

const drainLegacyBytes=async(response:IncomingMessage)=>{
  const chunks:Buffer[]=[];
  for await(const chunk of response)chunks.push(Buffer.isBuffer(chunk)?chunk:Buffer.from(chunk));
  return Buffer.concat(chunks);
};

for(const changedHistory of [false,true])for(const delegated of [true,false])test(`legacy full-history receipt reuses the native wait and preserves a slow reader (${delegated?'codexpp/tool/call':'item/tool/call'}, changedHistory=${changedHistory})`,{timeout:8000},async()=>{
  const transport=new SlowReaderReceiptTransport();
  const adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const service=new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});
  const base=await service.start();
  const user={type:'message',role:'user',content:[{type:'input_text',text:'Use the actual caller lookup result.'}]};
  const tools=[{type:'function',name:'lookup',description:'Exact lookup fixture.',
    parameters:{type:'object',properties:{q:{type:'string'}},required:['q']}}];
  const context=changedHistory ? {session_id:'slow-reader-session',tools}
    : {externalSessionId:'slow-reader-session',tools,
      client_metadata:{session_id:'slow-reader-session',thread_id:'slow-reader-session'}};
  const sync=async(input:Json[])=>{
    const response=await fetch(base+'/codexpp/server-assistant/sessions/sync',{
      method:'POST',headers:{'content-type':'application/json'},signal:AbortSignal.timeout(5000),
      body:JSON.stringify({executionMode:'raw',targetModel:'slow-reader-model',context:{...context,input}}),
    });
    assert.equal(response.status,200);return response.json() as Promise<Json>;
  };
  const journalUrl=(turnId:string)=>base+`/codexpp/server-assistant/turns/${turnId}/events?offset=0`;
  const journalBytes=async(turnId:string)=>{
    const response=await fetch(journalUrl(turnId),{signal:AbortSignal.timeout(5000)});
    assert.equal(response.status,200);return Buffer.from(await response.arrayBuffer());
  };
  const status=async(turnId:string)=>{
    const response=await fetch(base+`/codexpp/server-assistant/turns/${turnId}/status`,{signal:AbortSignal.timeout(5000)});
    assert.equal(response.status,200);return response.json() as Promise<Json>;
  };
  let paused:IncomingMessage|undefined;
  try{
    const first=await sync([user]);
    paused=await openPausedLegacyReader(journalUrl(first.turnId));assert.equal(paused.statusCode,200);
    const originalCall=transport.publishTool(delegated);
    const firstBytes=await journalBytes(first.turnId);
    const completed=parseEvents(firstBytes.toString('utf8')).find(event=>event.type==='response.completed');
    assert.ok(completed);assert.equal(completed.response.output.length,1);
    const actualCall=completed.response.output[0];
    assert.equal(actualCall.call_id,originalCall.call_id);assert.equal(actualCall.arguments,originalCall.arguments);
    const firstStatus=await status(first.turnId);assert.equal(firstStatus.state,'completed');
    const receipt={type:'function_call_output',call_id:actualCall.call_id,output:'The exact real caller receipt.\nresult=7'};
    const input=changedHistory
      ?[{type:'message',role:'assistant',content:[{type:'output_text',text:'CPA reassembled earlier messages.'}]},receipt]
      :[user,...completed.response.output,receipt];
    const unchanged=structuredClone(input);
    const second=await sync(input);
    assert.deepEqual(input,unchanged);
    assert.equal(second.threadId,first.threadId);assert.notEqual(second.turnId,first.turnId);
    assert.equal(transport.threadCount,1);assert.equal(transport.turnCount,1);
    assert.equal(transport.calls.filter(call=>call.method==='turn/interrupt').length,0);
    assert.deepEqual(transport.replies,[{id:81,result:delegated?{success:true,responseItem:receipt}
      :{success:true,contentItems:[{type:'inputText',text:receipt.output}]}}]);
    const answer=transport.finishSecondPhase();
    const secondBytes=await journalBytes(second.turnId);
    const secondCompleted=parseEvents(secondBytes.toString('utf8')).filter(event=>event.type==='response.completed');
    assert.equal(secondCompleted.length,1);assert.deepEqual(secondCompleted[0].response.output,[answer]);
    assert.equal((await status(second.turnId)).state,'completed');
    assert.deepEqual(await status(first.turnId),firstStatus);
    assert.deepEqual(await journalBytes(first.turnId),firstBytes);
    assert.deepEqual(await drainLegacyBytes(paused),firstBytes);
    assert.equal(firstBytes.includes(Buffer.from('SECOND_PHASE_EXACT')),false);
    assert.equal(transport.replies.length,1);
  }finally{paused?.destroy();await service.stop();}
});
