import test from 'node:test';
import assert from 'node:assert/strict';
import { OfficialAppServerResponsesAdapter, type OfficialAppServerAdapterTurn, type OfficialAppServerResponsesTransport } from './official-app-server-responses-adapter.js';
import type { JsonRpcNotification, JsonRpcServerRequest } from './official-app-server-http-bridge.js';
import {AssistantUserRequestPacer} from './assistant-user-request-pacer.js';
import {callbackMappingHistory} from './compact-history-fallback.js';
import {NATIVE_ABORT_NOTICE, explicitAbortedTurnIndex, newClientTurnReplacesAbsentTools} from './interrupted-turn-handoff.js';

type Json = Record<string, any>;

class ReuseTransport implements OfficialAppServerResponsesTransport {
  clientOwnedRequestContext = true;
  nativeToolDelegation = true;
  nativeRawToolCatalog = true;
  calls: {method: string; params: Json}[] = [];
  replies: {id: string | number; result: unknown}[] = [];
  listeners = new Set<(event: JsonRpcNotification) => void>();
  requests = new Set<(event: JsonRpcServerRequest) => void>();
  threads = 0;
  turns = 0;
  usageSequence = 0;
  onRestore?: () => void;
  readonly active = new Map<string, string>();
  readonly leases: {threadId: string; retained: boolean; claimed: boolean; pins: number}[] = [];

  retainThreadForContinuation(threadId: string) {
    const lease = {threadId, retained: true, claimed: false, pins: 0};
    this.leases.push(lease);
    return {
      release: () => { lease.retained = false; },
      isRetained: () => lease.retained && !lease.claimed,
      claim: () => {
        if (!lease.retained || lease.claimed) return undefined;
        lease.claimed = true; lease.retained = false; lease.pins++;
        let released = false;
        return {release: () => { if (!released) { released = true; lease.pins--; } }};
      },
    };
  }
  expireLeases() { for (const lease of this.leases) lease.retained = false; }
  readonly mappingSnapshots: {threadId: string; items: readonly Json[]; tools?: unknown; retainHistory: boolean}[] = [];
  async restoreRequestMappings(threadId: string, items: readonly Json[], _tools?: unknown, options?: {retainHistory: boolean}) {
    this.mappingSnapshots.push({threadId, items: structuredClone(items), tools: structuredClone(_tools), retainHistory: options?.retainHistory === true});
    this.onRestore?.();
  }

  async request(method: string, params: Json = {}): Promise<unknown> {
    this.calls.push({method, params: structuredClone(params)});
    if (method === 'thread/start') return {thread: {id: `reuse-thread-${++this.threads}`}};
    if (method === 'turn/start') {
      const id = `reuse-turn-${++this.turns}`;
      this.active.set(params.threadId, id);
      return {turn: {id}};
    }
    if (method === 'thread/compact/start') {
      const id = `reuse-compact-${++this.turns}`;
      setImmediate(() => {
        this.emit(params.threadId, 'turn/started', {turn: {id, status: 'inProgress'}});
        this.emit(params.threadId, 'turn/completed', {turn: {id, status: 'completed'}});
      });
    }
    return {};
  }
  subscribe(listener: (event: JsonRpcNotification) => void) { this.listeners.add(listener); return () => this.listeners.delete(listener); }
  subscribeServerRequest(listener: (event: JsonRpcServerRequest) => void) { this.requests.add(listener); return () => this.requests.delete(listener); }
  respondServerRequest(id: string | number, result: unknown) { this.replies.push({id, result: structuredClone(result)}); }
  emit(threadId: string, method: string, params: Json) {
    for (const listener of this.listeners) listener({method, params: {threadId, turnId: this.active.get(threadId), ...params}});
  }
  usage(threadId: string) {
    this.emit(threadId, 'rawResponse/completed', {responseId: `reuse-physical-${++this.usageSequence}`,
      usage: {input_tokens: 17, output_tokens: 5, total_tokens: 22, cached_input_tokens: 0, reasoning_output_tokens: 0}});
  }
  call(threadId: string, id = 7) {
    const originalItem = {type: 'function_call', call_id: `reuse-call-${id}`, name: 'lookup', arguments: '{"q":"unchanged"}'};
    for (const listener of this.requests) listener({id, method: 'codexpp/tool/call', params: {
      threadId, turnId: this.active.get(threadId), callId: originalItem.call_id,
      name: originalItem.name, arguments: originalItem.arguments, originalItem,
    }});
    return originalItem;
  }
  complete(threadId: string, text = 'original completed response') {
    this.emit(threadId, 'rawResponseItem/completed', {item: {type: 'message', id: `answer-${this.turns}`, role: 'assistant',
      content: [{type: 'output_text', text}]}});
    this.usage(threadId);
    this.emit(threadId, 'turn/completed', {turn: {id: this.active.get(threadId), status: 'completed'}});
  }
}

const user = {type: 'message', role: 'user', content: [{type: 'input_text', text: 'Keep this exact client history.'}]};

test('one completed exec result owns the callback while both receipts enter the native history', async () => {
  const call = {type:'custom_tool_call', name:'exec', call_id:'qa-exec', input:'text(198)'};
  const notice = {type:'custom_tool_call_output', name:'exec', call_id:call.call_id, output:'Receiving desk checked.'};
  const result = {type:'custom_tool_call_output', call_id:call.call_id, output:[{type:'input_text',text:'198'}]};
  const later = {...notice,output:'Afternoon received'};
  for (const outputs of [[notice,result],[result,notice],[notice,later,result],[notice,result,later],[result,notice,later]]) {
    const history = [call,...outputs];
    const transport = new ReuseTransport();
    const adapter = new OfficialAppServerResponsesAdapter(transport);
    const turn = await adapter.start(request([...history,user]));
    assert.deepEqual(transport.mappingSnapshots.at(-1)?.items,[call,result]);
    assert.deepEqual(transport.calls.find(c => c.method === 'thread/inject_items')?.params.items,history);
    transport.complete(turn.threadId);
    await phase(turn);
  }
  assert.deepEqual(callbackMappingHistory([call,notice,result],2),[call,result]);
  assert.deepEqual(callbackMappingHistory([call,result,notice],2),[]);
  assert.deepEqual(callbackMappingHistory([call,notice,later,result],2),[call,result]);
  assert.deepEqual(callbackMappingHistory([call,notice,result,later],3),[]);
  assert.deepEqual(callbackMappingHistory([call,{...notice,id:'n1'},{...notice,id:'n2'},result],0),[call,result]);
  for (const history of [[call,result,result], [notice,result], [call,notice,notice,result],
                         [{...call,name:'other'},notice,result]]) {
    assert.deepEqual(callbackMappingHistory(history,0),history);
  }
});
const tools = [{type: 'function', name: 'lookup', description: 'Original lookup description.',
  parameters: {type: 'object', properties: {q: {type: 'string'}}, required: ['q'], additionalProperties: false}}];
const request = (input: Json[] = [structuredClone(user)], window = 'window-before'): Json => ({
  model: 'reuse-model', tools: structuredClone(tools), instructions: 'Keep these exact instructions.',
  reasoning: {effort: 'low'}, input,
  client_metadata: {session_id: 'reuse-session', turn_id: 'client-turn-first',
    'x-codex-turn-metadata': JSON.stringify({session_id: 'reuse-session', context_window_id: window})},
});

async function phase(turn: OfficialAppServerAdapterTurn, stopAtCompleted = false): Promise<Json> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timedOut = new Promise<never>((_, reject) => { timer = setTimeout(() => reject(Error('fixture response phase did not finish')), 1500); });
  let response: Json | undefined;
  try {
    for (;;) {
      const event = await Promise.race([turn.nextEvent(), timedOut]);
      if (!event) break;
      if (event.type === 'response.completed') {
        response = event.response as Json;
        if (stopAtCompleted) break;
      }
    }
    assert.ok(response, 'fixture must finish an actual measured response phase');
    return response;
  } finally { clearTimeout(timer); }
}

async function waitingFixture(reasoning?: Json, diagnostics?: Json[], pacer?: AssistantUserRequestPacer) {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false, activeUserRequestPacer: pacer,
    ...(diagnostics ? {sessionRoutingObserver: {enabled: () => true, record: (detail: Json) => diagnostics.push(detail)}} : {})});
  const initial = request();
  const first = await adapter.start(initial);
  if (reasoning) transport.emit(first.threadId, 'rawResponseItem/completed', {item: reasoning});
  transport.usage(first.threadId);
  transport.call(first.threadId);
  const response = await phase(first);
  const call = response.output.find((item: Json) => item.type === 'function_call');
  assert.equal(call?.call_id, 'reuse-call-7');
  const receipt = {type: 'function_call_output', call_id: call.call_id, output: 'Actual caller result, unchanged.'};
  const continuation = request([...structuredClone(initial.input), ...structuredClone(response.output), receipt]);
  return {transport, adapter, initial, first, continuation, receipt};
}

for (const reverse of [false, true]) test(`reasoning absent/null content preserves live thread and original bytes (reverse=${reverse})`, async () => {
  const reasoning = {type: 'reasoning', id: 'reasoning-fixture', summary: [], encrypted_content: 'opaque-fixture', ...(reverse ? {content: null} : {})};
  const {transport, adapter, first, continuation, receipt} = await waitingFixture(reasoning);
  const item = continuation.input.find((item: Json) => item.type === 'reasoning');
  assert.ok(item, 'reasoning must actually reach the returned client history');
  if (reverse) delete item.content; else item.content = null;
  const original = structuredClone(continuation);
  try {
    const resumed = await adapter.start(continuation);
    assert.equal(resumed, first);
    assert.equal(transport.threads, 1);
    assert.equal(transport.turns, 1);
    assert.equal(transport.calls.filter(call => call.method === 'turn/interrupt').length, 0);
    assert.deepEqual(transport.replies, [{id: 7, result: {success: true, responseItem: receipt}}]);
    assert.deepEqual(continuation, original);
    transport.complete(first.threadId);
    await phase(resumed);
  } finally { first.close(); }
});

test('receipt plus appended user message steers the existing wait once and preserves the next history boundary', async () => {
  const paced:Json[]=[];const pacer=new AssistantUserRequestPacer(0,d=>paced.push(d));
  const {transport,adapter,first,continuation,receipt}=await waitingFixture(undefined,undefined,pacer);
  const userTail={type:'message',role:'user',id:'original-user-tail',content:[{type:'input_text',text:'Keep going with this new instruction.'}]};
  continuation.input.push(userTail);const original=structuredClone(continuation),order:string[]=[];
  const request=transport.request.bind(transport),reply=transport.respondServerRequest.bind(transport);
  transport.request=async(m,p)=>{if(m==='turn/steer')order.push('steer');return request(m,p)};
  transport.respondServerRequest=(id,result)=>{order.push('receipt');return reply(id,result)};
  try {
    assert.equal(await adapter.start(continuation),first);
    assert.deepEqual(order,['steer','receipt']);
    assert.equal(paced.filter(d=>d.event==='active_user_request_dispatched').length,2,'initial user and appended user share the existing pacer');
    assert.equal(transport.threads,1);assert.equal(transport.turns,1);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,0);
    assert.deepEqual(transport.replies,[{id:7,result:{success:true,responseItem:receipt}}]);
    assert.deepEqual(continuation,original);
    const call=transport.call(first.threadId,8);transport.usage(first.threadId);await phase(first);
    const nextReceipt={type:'function_call_output',call_id:call.call_id,output:'Next real result'};
    const next={...continuation,input:[...structuredClone(continuation.input),call,nextReceipt]};
    assert.equal(await adapter.start(next),first);
    assert.equal(transport.calls.filter(c=>c.method==='turn/steer').length,1);
    assert.equal(transport.replies.length,2);assert.equal(transport.threads,1);
    assert.equal(paced.filter(d=>d.event==='active_user_request_dispatched').length,2,'ordinary tool receipt must not enter user pacing');
  } finally {first.close();}
});

test('overlapping receipt plus user snapshots cannot steer or acknowledge twice', async () => {
  const {transport,adapter,first,continuation}=await waitingFixture();
  continuation.input.push({type:'message',role:'user',content:[{type:'input_text',text:'Append once.'}]});
  let release!:()=>void,entered!:()=>void;const gate=new Promise<void>(r=>release=r),waiting=new Promise<void>(r=>entered=r),base=transport.request.bind(transport);
  transport.request=async(m,p)=>{const result=await base(m,p);if(m==='turn/steer'){entered();await gate;}return result};
  const one=adapter.start(continuation);await waiting;const two=adapter.start(structuredClone(continuation));const rejected=assert.rejects(two,/client_snapshot_wait_changed/);release();
  try {assert.equal(await one,first);await rejected;assert.equal(transport.calls.filter(c=>c.method==='turn/steer').length,1);assert.equal(transport.replies.length,1);assert.equal(transport.threads,1);} finally {release();first.close();}
});

test('failed queued user steering never releases the tool or retries the control request', async () => {
  const {transport,adapter,first,continuation}=await waitingFixture();
  continuation.input.push({type:'message',role:'user',content:[{type:'input_text',text:'Keep this pending.'}]});
  let attempts=0;const base=transport.request.bind(transport);transport.request=async(m,p)=>{if(m==='turn/steer'){attempts++;throw Error('synthetic uncertain steer write')}return base(m,p)};
  try {await assert.rejects(adapter.start(continuation),/uncertain steer write/);assert.equal(attempts,1);assert.equal(transport.replies.length,0);assert.equal(transport.threads,1);} finally {first.close();}
});

for (const field of ['content', 'encrypted_content', 'id', 'summary']) test(`reasoning ${field} changes keep the live tool waiter`, async () => {
  const diagnostics: Json[] = [];
  const reasoning = {type: 'reasoning', id: 'reasoning-fixture', summary: [], encrypted_content: 'opaque-fixture'};
  const {transport, adapter, first, continuation} = await waitingFixture(reasoning, diagnostics);
  const item = continuation.input.find((item: Json) => item.type === 'reasoning');
  assert.ok(item);
  item[field] = field === 'content' || field === 'summary' ? [{type: 'text', text: 'private-changed-value'}] : 'private-changed-value';
  let replacement: OfficialAppServerAdapterTurn | undefined;
  try {
    replacement = await adapter.start(continuation);
    assert.equal(replacement, first);
    assert.equal(transport.threads, 1);
    assert.equal(transport.replies.length, 1);
    const rejected = diagnostics.find(row => row.reason === 'history_item_changed');
    assert.equal(rejected, undefined);
    assert.ok(!JSON.stringify(diagnostics).includes('private-changed-value'));
  } finally { replacement?.close(); first.close(); }
});

test('tool pause publishes each completed message once and event-built client history reuses the thread', async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: true});
  const initial = request();
  const first = await adapter.start(initial);
  const messages = ['message-first', 'message-second'].map(id => ({type: 'message', id, role: 'assistant', phase: 'commentary', content: [{type: 'output_text', text: 'Same text, distinct actual items.'}]}));
  for (const item of messages) transport.emit(first.threadId, 'rawResponseItem/completed', {item});
  transport.usage(first.threadId);
  transport.call(first.threadId);
  const events: Json[] = [];
  try {
    for (;;) { const event = await first.nextEvent(); if (!event) break; events.push(event); }
    const done = events.filter(e => e.type === 'response.output_item.done').map(e => e.item);
    for (const message of messages) assert.equal(done.filter(item => item.id === message.id).length, 1);
    assert.deepEqual(done.filter(item => item.type === 'message'), messages);
    const response = events.find(e => e.type === 'response.completed')!.response;
    assert.deepEqual(done, response.output, 'streamed completions and final output must describe one identical history');
    const call = done.find(item => item.type === 'function_call');
    const receipt = {type: 'function_call_output', call_id: call.call_id, output: 'Actual caller result.'};
    const resumed = await adapter.start(request([...initial.input, ...done, receipt]));
    assert.equal(resumed, first);
    assert.equal(transport.threads, 1);
    assert.equal(transport.replies.length, 1);
    transport.complete(first.threadId);
    await phase(resumed);
  } finally { first.close(); }
});

test('exact complete client tool snapshot resumes its live native waiter without a new thread or history injection', async () => {
  const {transport, adapter, first, continuation, receipt} = await waitingFixture();
  const original = structuredClone(continuation);
  const injections = transport.calls.filter(call => call.method === 'thread/inject_items').length;
  let resumed: OfficialAppServerAdapterTurn | undefined;
  try {
    resumed = await adapter.start(continuation);
    assert.equal(resumed, first, 'the next HTTP phase must consume the existing native waiter');
    assert.equal(resumed.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 1);
    assert.equal(transport.calls.filter(call => call.method === 'turn/start').length, 1);
    assert.equal(transport.calls.filter(call => call.method === 'turn/interrupt').length, 0);
    assert.equal(transport.calls.filter(call => call.method === 'thread/inject_items').length, injections);
    assert.deepEqual(transport.replies, [{id: 7, result: {success: true, responseItem: receipt}}]);
    assert.deepEqual(continuation, original, 'reuse must not rewrite the client snapshot');
    transport.complete(first.threadId);
    await phase(resumed);
    await assert.rejects(resumed.submitToolOutput(receipt), /turn_not_active|already_submitted/);
    assert.equal(transport.replies.length, 1);
  } finally { resumed?.close(); first.close(); }
});

const changes: [string, (request: Json) => void][] = [
  ['edited earlier user text', value => { value.input[0].content[0].text = 'The client edited its earlier text.'; }],
  ['deleted earlier history', value => { value.input.shift(); }],
  ['changed tool description', value => { value.tools[0].description = 'The client selected a different description.'; }],
  ['changed model', value => { value.model = 'different-model'; }],
  ['changed context window', value => { value.client_metadata['x-codex-turn-metadata'] = JSON.stringify({session_id: 'reuse-session', context_window_id: 'window-after'}); }],
  ['additional developer tail', value => { value.input.push({type: 'message', role: 'developer', content: [{type: 'input_text', text: 'New caller instruction after the receipt.'}]}); }],
];

for (const [label, mutate] of changes.filter(([label]) => !['edited earlier user text', 'deleted earlier history', 'changed context window'].includes(label))) test(`client tool snapshot with ${label} keeps replacement semantics`, async () => {
  const {transport, adapter, first, continuation} = await waitingFixture();
  mutate(continuation);
  const original = structuredClone(continuation);
  let next: OfficialAppServerAdapterTurn | undefined;
  try {
    next = await adapter.start(continuation);
    assert.notEqual(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 2);
    assert.equal(transport.calls.filter(call => call.method === 'turn/interrupt').length, 1);
    assert.equal(transport.replies.length, 0, 'changed snapshots must not answer an old live tool with guessed context');
    assert.deepEqual(transport.calls.filter(call => call.method === 'thread/inject_items').at(-1)?.params.items, original.input);
    assert.deepEqual(continuation, original);
  } finally { next?.close(); first.close(); }
});

async function completedFixture(activeUserRequestPacer?: AssistantUserRequestPacer) {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false, activeUserRequestPacer});
  const initial = request();
  const first = await adapter.start(initial);
  transport.complete(first.threadId);
  const response = await phase(first);
  await first.completion;
  const nextUser = {type: 'message', role: 'user', content: [{type: 'input_text', text: 'Next user turn, no history replay.'}]};
  const continuation = request([...structuredClone(initial.input), ...structuredClone(response.output), nextUser]);
  continuation.client_metadata.turn_id = 'client-turn-next';
  return {transport, adapter, initial, first, response, continuation, nextUser};
}

for (const [label, mutate] of changes.filter(([label]) => ['edited earlier user text', 'deleted earlier history', 'changed context window'].includes(label))) {
  for (const completed of [false, true]) test(`${label}: ${completed ? 'completed' : 'waiting'} session continues on the same native thread`, async () => {
    const fixture = completed ? await completedFixture() : await waitingFixture();
    const {transport, adapter, first, continuation} = fixture;
    mutate(continuation);
    const original = structuredClone(continuation);
    const next = await adapter.start(continuation);
    try {
      assert.equal(next.threadId, first.threadId);
      assert.equal(transport.threads, 1);
      assert.equal(transport.calls.filter(c => c.method === 'turn/interrupt').length, 0);
      assert.equal(transport.calls.filter(c => c.method === 'thread/inject_items').length, 0);
      assert.equal(transport.replies.length, completed ? 0 : 1);
      assert.deepEqual(continuation, original);
    } finally { next.close(); }
  });
}

test('an independent client history with a different script keeps its own real receipt', async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const initial = {...request(), tools: [{type: 'custom', name: 'exec'}]};
  const first = await adapter.start(initial);
  const original = {type: 'custom_tool_call', name: 'exec', call_id: 'same-id', input: 'first'};
  for (const listener of transport.requests) listener({id: 33, method: 'codexpp/tool/call', params: {
    threadId: first.threadId, turnId: first.turnId, callId: original.call_id, name: original.name, originalItem: original,
  }});
  transport.usage(first.threadId);
  await phase(first);
  const replacement = {...original, input: 'second'};
  const receipt = {type: 'custom_tool_call_output', call_id: original.call_id, output: 'result of second'};
  const next = await adapter.start({...initial, input: [user, replacement, receipt]});
  try {
    assert.notEqual(next.threadId, first.threadId);
    assert.equal(transport.replies.length, 0);
    const history = transport.mappingSnapshots.find(r => r.threadId === next.threadId)!.items;
    assert.deepEqual(history.filter(i => i.call_id === original.call_id), [replacement, receipt]);
  } finally { next.close(); first.close(); }
});

test('reordered and rewritten old history still returns the exact real receipt once', async () => {
  const {transport, adapter, first, continuation, receipt} = await waitingFixture({type: 'reasoning', encrypted_content: 'old', summary: []});
  continuation.input = [{type: 'message', role: 'assistant', content: [{type: 'output_text', text: 'Reassembled prior output.'}]},
    {type: 'reasoning', encrypted_content: 'changed', summary: []}, ...continuation.input.slice(0, 1), receipt];
  const next = await adapter.start(continuation);
  try {
    assert.equal(next, first); assert.equal(transport.threads, 1);
    assert.deepEqual(transport.replies, [{id: 7, result: {success: true, responseItem: receipt}}]);
    assert.equal(transport.calls.filter(c => c.method === 'thread/inject_items').length, 0);
  } finally {next.close();}
});

test('all prior history can disappear while the next user continues the completed thread', async () => {
  const {transport, adapter, first, continuation, nextUser} = await completedFixture();
  continuation.input = [nextUser];
  const next = await adapter.start(continuation);
  try {
    assert.equal(next.threadId, first.threadId); assert.equal(transport.threads, 1);
    assert.equal(transport.calls.filter(c => c.method === 'thread/inject_items').length, 0);
    assert.ok(JSON.stringify(transport.calls.filter(c => c.method === 'turn/start').at(-1)?.params.input).includes(nextUser.content[0].text));
  } finally {next.close();}
});

test('36 generations in nine gateway-routed conversations create nine native threads despite rewritten history', async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false});
  for (let session = 0; session < 9; session++) {
    let expectedThread: string | undefined;
    for (let turn = 0; turn < 4; turn++) {
      const value = request([{type:'message',role:'assistant',content:[{type:'output_text',text:`Reassembled old history ${turn}.`}]},
        {type:'message',role:'user',content:[{type:'input_text',text:`Current input ${session}:${turn}.`}]}]);
      delete value.client_metadata;
      // /sessions/sync projects context.session_id into metadata.session_id.
      value.metadata = {session_id: `direct-session-${session}`};
      const next = await adapter.start(value);
      expectedThread ??= next.threadId;
      assert.equal(next.threadId, expectedThread);
      transport.complete(next.threadId); await phase(next); await next.completion;
    }
  }
  assert.equal(transport.threads, 9);
  assert.equal(transport.turns, 36);
  assert.equal(transport.calls.filter(c => c.method === 'turn/interrupt').length, 0);
  assert.equal(transport.calls.filter(c => c.method === 'thread/inject_items').length, 9, 'old snapshots are seeded only on the first turn');
});

for (const waitingForTool of [false, true]) test(`new user input without client turn metadata leaves the old wait on the same thread (tool=${waitingForTool})`, {timeout:3000}, async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents:false});
  const initial = request(); delete initial.client_metadata; initial.metadata={session_id:'legacy-user-handoff'};
  const first = await adapter.start(initial);
  transport.emit(first.threadId, 'rawResponseItem/completed', {item:{type:'reasoning',id:'old',encrypted_content:'opaque',summary:[]}});
  if (waitingForTool) {transport.call(first.threadId);transport.usage(first.threadId);await phase(first);}
  const notice={type:'message',role:'developer',content:[{type:'input_text',text:'Current continuation instructions.'}]};
  const userOne={type:'message',role:'user',content:[{type:'input_text',text:'Continue the current task.'}]};
  const userTwo={type:'message',role:'user',content:[{type:'input_text',text:'Use the latest instructions.'}]};
  const candidate={...initial,input:[...initial.input,{type:'message',role:'assistant',content:[{type:'output_text',text:'Prior output rebuilt by the gateway.'}]},notice,userOne,userTwo]};
  const next=await adapter.start(candidate);
  try {
    assert.equal(next.threadId,first.threadId);assert.equal(transport.threads,1);assert.equal(transport.turns,2);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,1);
    assert.equal(transport.replies.length,0,'never fabricate or replay a lost tool result');
    assert.deepEqual(transport.calls.filter(c=>c.method==='thread/inject_items').at(-1)?.params.items,[notice,userOne]);
    assert.ok(JSON.stringify(transport.calls.filter(c=>c.method==='turn/start').at(-1)?.params.input).includes('Use the latest instructions.'));
    assert.equal(transport.leases.at(-1)?.pins,0);
  } finally {next.close();}
});

test('uncertain interrupt does not dispatch the new user request or retry control',async()=>{
  const transport=new ReuseTransport(),adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const initial=request();delete initial.client_metadata;initial.metadata={session_id:'uncertain-handoff'};
  const first=await adapter.start(initial);const base=transport.request.bind(transport);let attempts=0;
  transport.request=async(method,params)=>{if(method==='turn/interrupt'){attempts++;throw Error('uncertain interrupt');}return base(method,params)};
  await assert.rejects(adapter.start({...initial,input:[{type:'message',role:'user',content:[{type:'input_text',text:'Next request.'}]}]}),/uncertain interrupt/);
  assert.equal(attempts,1);assert.equal(transport.threads,1);assert.equal(transport.turns,1);
  assert.equal(transport.leases.at(-1)?.pins,0);first.close();
});

for(const finalKind of ['goal.internal_context','user.text'])
for(const clearSummary of [false,true]) test(`explicit abort with refreshed environment reuses native thread: ${finalKind}, clear summary=${clearSummary}`, {timeout:3000}, async()=>{
  const transport=new ReuseTransport(),diagnostics:Json[]=[];
  const adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false,
    sessionRoutingObserver:{enabled:()=>true,record:d=>diagnostics.push(d)}});
  const initial=request();delete initial.tools;initial.instructions='';
  initial.reasoning={effort:'high',summary:'detailed',context:'all_turns'};
  initial.stream_options={reasoning_summary_delivery:'sequential_cutoff'};
  const first=await adapter.start(initial);transport.call(first.threadId);transport.usage(first.threadId);await phase(first);
  const item=(role:string,kind:string,turn:string,text:string)=>({type:'message',role,content:[{type:'input_text',text}],
    internal_chat_message_metadata_passthrough:{turn_id:turn,content_item_kinds:[kind]}});
  const tail=[item('developer','generic.turn_aborted','client-turn-first',NATIVE_ABORT_NOTICE),
    item('developer','collaboration_mode.instructions','client-turn-next','CURRENT MODE'),
    item('user','environments.environment_context','client-turn-next','CURRENT ENVIRONMENT'),
    item('user',finalKind,'client-turn-next','CONTINUE CURRENT GOAL')];
  const candidate={...initial,client_metadata:{...initial.client_metadata,turn_id:'client-turn-next'},
    input:[{type:'compaction',encrypted_content:'rewritten-checkpoint'},...tail]};
  if(clearSummary){candidate.reasoning={effort:'high',context:'all_turns'};delete candidate.stream_options;}
  const original=structuredClone(candidate),abort=new AbortController();let next:OfficialAppServerAdapterTurn|undefined;
  const timer=setTimeout(()=>abort.abort(Error('handoff remained queued')),500);
  try{
    next=await adapter.start(candidate,undefined,abort.signal);
    assert.equal(next.threadId,first.threadId);assert.equal(transport.threads,1);assert.equal(transport.turns,2);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,1);assert.deepEqual(transport.replies,[]);
    assert.deepEqual(transport.calls.filter(c=>c.method==='thread/inject_items').at(-1)?.params.items,tail.slice(0,-1));
    const turn=transport.calls.filter(c=>c.method==='turn/start').at(-1)!;
    assert.equal(turn.params.summary,clearSummary?'none':'detailed');
    assert.ok(JSON.stringify(turn.params.input).includes('CONTINUE CURRENT GOAL'));
    assert.deepEqual(candidate,original);assert.equal(transport.leases.at(-1)?.pins,0);
    assert.ok(diagnostics.some(d=>d.stage==='client_thread_user_handoff'&&d.reason==='explicit_aborted_turn'));
  } finally {clearTimeout(timer);first.close();next?.close();}
});

const observedUserAbortNotice='<turn_aborted>\nThe user interrupted the previous turn on purpose. Any running unified exec processes may still be running in the background. If any tools/commands were aborted, they may have partially executed.\n</turn_aborted>';
for(const omitMessageMetadata of [false,true])for(const omitTools of [false,true])test(`new client turn releases an unpublished tool without requiring an abort notice; omit tools=${omitTools}; envelope-only=${omitMessageMetadata}`, {timeout:3000}, async()=>{
  const transport=new ReuseTransport(),diagnostics:Record<string,any>[]=[],adapter=new OfficialAppServerResponsesAdapter(transport,
    {experimentalRawEvents:false,sessionRoutingObserver:{enabled:()=>true,record:d=>diagnostics.push(d)}});
  const initial=request(),first=await adapter.start(initial);
  transport.call(first.threadId);transport.usage(first.threadId);await phase(first);
  const current={type:'message',role:'user',content:[{type:'input_text',text:'CONTINUE AFTER PROVISIONAL TRANSPORT FAILURE'}],
    internal_chat_message_metadata_passthrough:{turn_id:'client-turn-next',content_item_kinds:['user.text']}};
  const candidate={...initial,client_metadata:{...initial.client_metadata,turn_id:'client-turn-next'},input:[...initial.input,current]};
  if(omitMessageMetadata)delete (current as Json).internal_chat_message_metadata_passthrough;
  if(omitTools)delete candidate.tools;
  const original=structuredClone(candidate),abort=new AbortController();let next:OfficialAppServerAdapterTurn|undefined;
  const timer=setTimeout(()=>abort.abort(Error('unpublished tool still blocked the new turn')),500);
  try{
    next=await adapter.start(candidate,undefined,abort.signal);
    if(!omitTools)assert.equal(next.threadId,first.threadId);
    assert.equal(transport.threads,omitTools?2:1);assert.equal(transport.turns,2);
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,1);
    assert.deepEqual(transport.replies,[],'no fabricated result or replay for the old unpublished call');
    assert.deepEqual(candidate,original,'caller snapshot stays unchanged');
    assert.ok(JSON.stringify(transport.calls.filter(c=>c.method==='turn/start').at(-1)?.params.input).includes(current.content[0].text));
    assert.ok(diagnostics.some(d=>omitTools?d.stage==='supersede_wait':d.stage==='client_thread_user_handoff'&&d.reason==='new_client_turn_without_pending_call'));
  }finally{clearTimeout(timer);first.close();next?.close();}
});

test('absent tool handoff requires a distinct current user identity and no old call or receipt',()=>{
  const current={type:'message',role:'user',content:[{type:'input_text',text:'continue'}],
    internal_chat_message_metadata_passthrough:{turn_id:'next',content_item_kinds:['user.text']}};
  const req={client_metadata:{turn_id:'next'}},pending=['unpublished'];
  assert.equal(newClientTurnReplacesAbsentTools(req,[current],'old',pending),true);
  const plain={type:'message',role:'user',content:current.content};
  assert.equal(newClientTurnReplacesAbsentTools(req,[plain],'old',pending),false,'legacy mode retains its metadata requirement');
  assert.equal(newClientTurnReplacesAbsentTools(req,[plain],'old',pending,true),true);
  assert.equal(newClientTurnReplacesAbsentTools(req,[plain],'next',pending,true),false);
  assert.equal(newClientTurnReplacesAbsentTools({},[plain],'old',pending,true),false);
  assert.equal(newClientTurnReplacesAbsentTools(req,[{...plain,internal_chat_message_metadata_passthrough:null}],'old',pending,true),false);
  assert.equal(newClientTurnReplacesAbsentTools(req,[{type:'function_call_output',call_id:pending[0]},plain],'old',pending,true),false);
  assert.equal(newClientTurnReplacesAbsentTools(req,[current],'next',pending),false);
  assert.equal(newClientTurnReplacesAbsentTools(req,[current],undefined,pending),false);
  assert.equal(newClientTurnReplacesAbsentTools(req,[current],'old',[]),false);
  assert.equal(newClientTurnReplacesAbsentTools({},[current],'old',pending),false);
  for(const retained of [{type:'custom_tool_call',call_id:pending[0]},{type:'custom_tool_call_output',call_id:pending[0]}])
    assert.equal(newClientTurnReplacesAbsentTools(req,[retained,current],'old',pending),false);
  assert.equal(newClientTurnReplacesAbsentTools(req,[{...current,role:'assistant'}],'old',pending),false);
  assert.equal(newClientTurnReplacesAbsentTools(req,[{...current,internal_chat_message_metadata_passthrough:{turn_id:'other',content_item_kinds:['user.text']}}],'old',pending),false);
});
test('136 observed user abort releases an undelivered tool wait when the next snapshot omits tools', {timeout:3000}, async()=>{
  const transport=new ReuseTransport(),adapter=new OfficialAppServerResponsesAdapter(transport,{experimentalRawEvents:false});
  const initial=request(),first=await adapter.start(initial);
  transport.call(first.threadId);transport.usage(first.threadId);await phase(first);
  const item=(role:string,kind:string,turn:string,text:string)=>({type:'message',role,content:[{type:'input_text',text}],
    internal_chat_message_metadata_passthrough:{turn_id:turn,content_item_kinds:[kind]}});
  const tail=[item('user','generic.turn_aborted','client-turn-first',observedUserAbortNotice),
    item('developer','collaboration_mode.instructions','client-turn-next','CURRENT MODE'),
    item('user','user.text','client-turn-next','CONTINUE CURRENT TASK')];
  const candidate={...initial,client_metadata:{...initial.client_metadata,turn_id:'client-turn-next'},input:[...initial.input,...tail]};
  delete candidate.tools;
  const original=structuredClone(candidate),abort=new AbortController();let next:OfficialAppServerAdapterTurn|undefined;
  const timer=setTimeout(()=>abort.abort(Error('observed user abort remained queued')),500);
  try{
    next=await adapter.start(candidate,undefined,abort.signal);
    assert.equal(transport.turns,2,'current input starts exactly once');
    assert.equal(transport.calls.filter(c=>c.method==='turn/interrupt').length,1,'only the explicitly interrupted old wait is released');
    assert.deepEqual(transport.replies,[],'never fabricate a receipt for the unpublished old tool');
    assert.deepEqual(candidate,original,'current request bytes are caller-owned');
    assert.ok(JSON.stringify(transport.calls.filter(c=>c.method==='turn/start').at(-1)?.params.input).includes('CONTINUE CURRENT TASK'));
  }finally{clearTimeout(timer);first.close();next?.close();}
});
test('native abort shapes require exact roles, text, old/new identities and absent pending calls',()=>{
  const nextId='client-turn-next',previous='client-turn-first',pending='undelivered-call';
  const meta=(kind:string,turn:string)=>({turn_id:turn,content_item_kinds:[kind]});
  const notice={type:'message',role:'user',content:[{type:'input_text',text:observedUserAbortNotice}],internal_chat_message_metadata_passthrough:meta('generic.turn_aborted',previous)};
  const current={type:'message',role:'user',content:[{type:'input_text',text:'continue'}],internal_chat_message_metadata_passthrough:meta('user.text',nextId)};
  const req={client_metadata:{turn_id:nextId}},input=[notice,current];
  assert.equal(explicitAbortedTurnIndex(req,input,previous,[pending]),0);
  assert.equal(explicitAbortedTurnIndex(req,[{...notice,role:'developer',content:[{type:'input_text',text:NATIVE_ABORT_NOTICE}]},current],previous,[pending]),0);
  for(const bad of [{...notice,role:'assistant'},{...notice,content:[{type:'input_text',text:observedUserAbortNotice+' extra'}]},
    {...notice,internal_chat_message_metadata_passthrough:meta('user.text',previous)},
    {...notice,internal_chat_message_metadata_passthrough:meta('generic.turn_aborted','unrelated-turn')},
    {...notice,role:'developer'},{...notice,content:[{type:'input_text',text:NATIVE_ABORT_NOTICE}]}])
    assert.equal(explicitAbortedTurnIndex(req,[bad,current],previous,[pending]),-1);
  assert.equal(explicitAbortedTurnIndex({client_metadata:{turn_id:previous}},input,previous,[pending]),-1);
  assert.equal(explicitAbortedTurnIndex(req,[{type:'function_call',call_id:pending},...input],previous,[pending]),-1);
  assert.equal(explicitAbortedTurnIndex(req,[{type:'function_call_output',call_id:pending},...input],previous,[pending]),-1);
});

test('completed client snapshot exact prefix continues its existing thread without replaying prior input or output', async () => {
  const {transport, adapter, first, continuation, nextUser} = await completedFixture();
  const original = structuredClone(continuation);
  let next: OfficialAppServerAdapterTurn | undefined;
  try {
    next = await adapter.start(continuation);
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 1);
    assert.equal(transport.calls.filter(call => call.method === 'thread/inject_items').length, 0, 'all earlier input/output is already native-resident');
    const start = transport.calls.filter(call => call.method === 'turn/start').at(-1)!;
    assert.equal(start.params.threadId, first.threadId);
    assert.equal(JSON.stringify(start.params.input).includes(nextUser.content[0].text), true);
    assert.equal(JSON.stringify(start.params.input).includes(user.content[0].text), false);
    assert.deepEqual(continuation, original);
  } finally { next?.close(); }
});

test('completed thread reuse injects only a genuinely new history suffix before the next user', async () => {
  const {transport, adapter, first, continuation} = await completedFixture();
  const suffix = {type: 'message', role: 'developer', content: [{type: 'input_text', text: 'New context supplied before the next user.'}]};
  continuation.input.splice(continuation.input.length - 1, 0, suffix);
  let next: OfficialAppServerAdapterTurn | undefined;
  try {
    next = await adapter.start(continuation);
    assert.equal(next.threadId, first.threadId);
    const injections = transport.calls.filter(call => call.method === 'thread/inject_items');
    assert.equal(injections.length, 1);
    assert.deepEqual(injections[0].params.items, [suffix]);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 1);
  } finally { next?.close(); }
});

test('native-internal metadata and JSON object order do not replace a completed thread or alter the request',async()=>{
  const {transport,adapter,first,continuation}=await completedFixture();
  continuation.input=continuation.input.map((item:Json)=>({...Object.fromEntries(Object.entries(item).reverse()),
    internal_chat_message_metadata_passthrough:{turn_id:'new-warehouse-id',create_time:123,content_item_kinds:['user.text']}}));
  const reordered=Object.fromEntries(Object.entries(continuation).reverse());const original=structuredClone(reordered);
  const next=await adapter.start(reordered);
  try{assert.equal(next.threadId,first.threadId);assert.equal(transport.calls.filter(c=>c.method==='thread/start').length,1);
    assert.equal(transport.calls.filter(c=>c.method==='thread/inject_items').length,0);assert.deepEqual(reordered,original);
  }finally{next.close();}
});

test('ordinary metadata changes in a full snapshot still return its receipt to the original live waiter',async()=>{
  const {transport,adapter,first,continuation,receipt}=await waitingFixture();
  for(const item of continuation.input.slice(0,-1))item.internal_chat_message_metadata_passthrough={turn_id:'warehouse-turn',create_time:123};
  const original=structuredClone(continuation);const resumed=await adapter.start(continuation);
  try{assert.equal(resumed,first);assert.equal(transport.calls.filter(c=>c.method==='thread/start').length,1);
    assert.deepEqual(transport.replies,[{id:7,result:{success:true,responseItem:receipt}}]);assert.deepEqual(continuation,original);
  }finally{resumed.close();}
});

test('historical tool-result metadata changes do not replace a completed thread',async()=>{
  const {transport,adapter,first,continuation}=await completedFixture();
  continuation.input[0].internal_chat_message_metadata_passthrough={executed_tool_calls:[{
    name:'lookup',arguments:{q:'original'},tool_result_metadata:{changed_result:true}}]};
  const next=await adapter.start(continuation);
  try{assert.equal(next.threadId,first.threadId);assert.equal(transport.calls.filter(c=>c.method==='thread/start').length,1);
  }finally{next.close();}
});

for (const [label, mutate] of changes.filter(([label])=>label==='changed tool description')) test(`completed snapshot with ${label} starts a replacement thread`, async () => {
  const {transport, adapter, first, continuation} = await completedFixture();
  mutate(continuation);
  let next: OfficialAppServerAdapterTurn | undefined;
  try {
    next = await adapter.start(continuation);
    assert.notEqual(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 2);
    assert.deepEqual(transport.calls.filter(call => call.method === 'thread/inject_items').at(-1)?.params.items, continuation.input.slice(0, -1));
  } finally { next?.close(); }
});

test('explicit model change uses official turn/start on the same completed thread',async()=>{
  const {transport,adapter,first,continuation}=await completedFixture();continuation.model='different-model';
  const next=await adapter.start(continuation);
  try{assert.equal(next.threadId,first.threadId);assert.equal(transport.calls.filter(c=>c.method==='thread/start').length,1);
    assert.equal(transport.calls.filter(c=>c.method==='turn/start').at(-1)?.params.model,'different-model');
    assert.equal(transport.calls.filter(c=>c.method==='thread/inject_items').length,0);
  }finally{next.close();}
});

test('explicit reasoning effort change updates the next native turn without replacing its thread',async()=>{
  const {transport,adapter,first,continuation}=await completedFixture();continuation.reasoning.effort='high';
  const next=await adapter.start(continuation);
  try{assert.equal(next.threadId,first.threadId);assert.equal(transport.calls.filter(c=>c.method==='thread/start').length,1);
    assert.equal(transport.calls.filter(c=>c.method==='turn/start').at(-1)?.params.effort,'high');
  }finally{next.close();}
});

test('completed-thread proof is not reused after account/process transport replacement', async () => {
  const {adapter, first, continuation} = await completedFixture();
  const replacement = new ReuseTransport();
  replacement.threads = 100;
  adapter.replaceTransport(replacement);
  const next = await adapter.start(continuation);
  try {
    assert.notEqual(next.threadId, first.threadId);
    assert.equal(replacement.calls.filter(call => call.method === 'thread/start').length, 1);
    assert.deepEqual(replacement.calls.find(call => call.method === 'thread/inject_items')?.params.items, continuation.input.slice(0, -1));
  } finally { next.close(); }
});

test('expired loaded-thread lease uses the exact client snapshot on a fresh thread', async () => {
  const {transport, adapter, first, continuation} = await completedFixture();
  assert.equal(transport.leases.length, 1);
  assert.equal(transport.leases[0].retained, true);
  transport.expireLeases();
  const next = await adapter.start(continuation);
  try {
    assert.notEqual(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 2);
    assert.equal(transport.calls.filter(call => call.method === 'thread/resume').length, 0);
    assert.deepEqual(transport.calls.find(call => call.method === 'thread/inject_items')?.params.items, continuation.input.slice(0, -1));
  } finally { next.close(); }
});

test('claimed completed thread stays pinned while its mapping restore crosses idle lease expiry', async () => {
  const {transport, adapter, first, continuation} = await completedFixture();
  const lease = transport.leases[0];
  transport.onRestore = () => {
    assert.equal(lease.claimed, true);
    assert.equal(lease.pins, 1, 'mapping restore must hold the live-only claim');
    transport.expireLeases();
  };
  const next = await adapter.start(continuation);
  try {
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 1);
    assert.equal(transport.calls.filter(call => call.method === 'thread/resume').length, 0);
    assert.equal(lease.pins, 0, 'the dispatch ACK releases the operation pin');
  } finally { next.close(); }
});

test('claimed completed thread stays pinned through user pacing and releases after dispatch', async () => {
  let release!: () => void, entered!: () => void;
  const waiting = new Promise<void>(resolve => { entered = resolve; });
  const gate = new Promise<void>(resolve => { release = resolve; });
  class HoldingPacer extends AssistantUserRequestPacer {
    hold = false;
    override async run<T>(send: () => Promise<T>, signal?: AbortSignal): Promise<T> {
      if (this.hold) { entered(); await gate; }
      return super.run(send, signal);
    }
  }
  const pacer = new HoldingPacer(0);
  const {transport, adapter, first, continuation} = await completedFixture(pacer);
  const lease = transport.leases[0];
  pacer.hold = true;
  const pending = adapter.start(continuation);
  try {
    await waiting;
    assert.equal(lease.pins, 1);
    assert.equal(transport.calls.filter(call => call.method === 'turn/start').length, 1);
    transport.expireLeases();
    release();
    const next = await pending;
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 1);
    assert.equal(transport.calls.filter(call => call.method === 'turn/start').length, 2);
    assert.equal(transport.calls.filter(call => call.method === 'thread/resume').length, 0);
    assert.equal(lease.pins, 0);
    next.close();
  } finally { release(); (await pending).close(); }
});

test('mapping restore failure releases the claimed native thread without retrying the request', async () => {
  const {transport, adapter, continuation} = await completedFixture();
  const lease = transport.leases[0];
  let restores = 0;
  const originalFailure = new Error('synthetic mapping write failed');
  transport.onRestore = () => {
    restores++;
    assert.equal(lease.pins, 1);
    throw originalFailure;
  };
  await assert.rejects(adapter.start(continuation), error => error === originalFailure);
  assert.equal(restores, 1);
  assert.equal(lease.pins, 0);
  assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 1);
  assert.equal(transport.calls.filter(call => call.method === 'turn/start').length, 1);
});

test('account/process replacement is refused while a claimed continuation waits for user pacing', async () => {
  let release!: () => void, entered!: () => void;
  const waiting = new Promise<void>(resolve => { entered = resolve; });
  const gate = new Promise<void>(resolve => { release = resolve; });
  class HoldingPacer extends AssistantUserRequestPacer {
    hold = false;
    override async run<T>(send: () => Promise<T>, signal?: AbortSignal): Promise<T> {
      if (this.hold) { entered(); await gate; }
      return super.run(send, signal);
    }
  }
  const pacer = new HoldingPacer(0);
  const {transport, adapter, first, continuation} = await completedFixture(pacer);
  const lease = transport.leases[0];
  pacer.hold = true;
  const pending = adapter.start(continuation);
  await waiting;
  assert.equal(lease.pins, 1);
  const replacement = new ReuseTransport();
  replacement.threads = 100;
  let next: OfficialAppServerAdapterTurn | undefined;
  try {
    assert.throws(() => adapter.replaceTransport(replacement), error => (error as Json).code === 'official_account_changed_busy');
    release();
    next = await pending;
    assert.equal(next.threadId, first.threadId);
    assert.equal(replacement.calls.length, 0, 'old-account context must never dispatch on the new transport');
    assert.equal(transport.calls.filter(call => call.method === 'turn/start').length, 2);
    assert.equal(lease.pins, 0);
  } finally { release(); (next ?? await pending).close(); }
});

test('explicit native compaction keeps the completed thread', async () => {
  const {transport, adapter, first, continuation} = await completedFixture();
  await adapter.compactSession('reuse-session');
  const next = await adapter.start(continuation);
  try {
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 1);
    assert.equal(transport.calls.filter(call => call.method === 'thread/compact/start').length, 1);
  } finally { next.close(); }
});

test('a new client compaction checkpoint does not replace the completed native thread', async () => {
  const {transport, adapter, first, continuation} = await completedFixture();
  continuation.input.splice(continuation.input.length - 1, 0,
    {type: 'compaction', encrypted_content: 'new-client-owned-checkpoint'});
  const next = await adapter.start(continuation);
  try {
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 1);
    assert.equal(transport.calls.filter(call => call.method === 'thread/inject_items').length, 0);
  } finally { next.close(); }
});

for (const rewritten of [false, true]) test(`client compacted history retains the reused native thread's real tool mappings (rewritten=${rewritten})`, async () => {
  const {transport, adapter, first, continuation, receipt} = await waitingFixture();
  const resumed = await adapter.start(continuation);
  transport.complete(first.threadId);
  await phase(resumed);
  const originalCall = continuation.input.find((item: Json) => item.call_id === receipt.call_id && item.type === 'function_call');
  const compacted = request([
    {type: 'compaction', encrypted_content: 'client-owned-new-window'},
    {type: 'message', role: 'assistant', content: [{type: 'output_text', text: 'Client summary without old tools.'}]},
    ...(rewritten ? [{...originalCall, arguments: '{"q":"rewritten historical copy"}'}, {...receipt, output: 'rewritten historical copy'}] : []),
    {type: 'message', role: 'user', content: [{type: 'input_text', text: 'Continue the same session.'}]},
  ], 'window-after-compact');
  const untouched = structuredClone(compacted);
  const next = await adapter.start(compacted);
  try {
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.threads, 1);
    const snapshot = transport.mappingSnapshots.at(-1)!;
    assert.equal(snapshot.threadId, first.threadId);
    assert.equal(snapshot.retainHistory, true, 'the native map must retain real receipts for automatic compaction');
    assert.deepEqual(snapshot.items.filter(item => item.call_id === receipt.call_id), [],
      'a shortened or rewritten snapshot must not replace retained native tool history');
    assert.equal(transport.replies.length, 1, 'restoring mapping data must not execute or acknowledge an old tool twice');
    assert.deepEqual(compacted, untouched);
    transport.complete(next.threadId);
    await phase(next);
  } finally { next.close(); }
});

for (const outcome of ['interrupted', 'failed'] as const) test(`a confirmed ${outcome} native turn retains its thread without converting failure to success`, async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false});
  const initial = request();
  const first = await adapter.start(initial);
  transport.emit(first.threadId, 'turn/completed', {turn: {id: transport.active.get(first.threadId), status: outcome,
    ...(outcome === 'failed' ? {error: {message: 'synthetic original failure'}} : {})}});
  await first.completion;
  const events = [];
  for (let event; (event = await first.nextEvent());) events.push(event);
  assert.ok(events.some(event => event.type === 'response.failed'));
  assert.equal(events.some(event => event.type === 'response.completed'), false);
  first.close(); // Normal HTTP cleanup must not release the retained thread.
  const next = await adapter.start(request([...structuredClone(initial.input), {type: 'message', role: 'user', content: [{type: 'input_text', text: 'After original failure.'}]}]));
  try {
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(call => call.method === 'thread/start').length, 1);
    assert.equal(transport.calls.filter(call => call.method === 'thread/inject_items').length, 0);
    assert.equal(transport.replies.length, 0);
    transport.complete(next.threadId);
    await phase(next);
  } finally { next.close(); }
});

for (const willRetry of [false, true]) test(`native error before terminal preserves the session until confirmation (willRetry=${willRetry})`, async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false, disableAutomaticRetries: true});
  const first = await adapter.start(request());
  const failedTurn = transport.active.get(first.threadId)!;
  transport.emit(first.threadId, 'error', {willRetry, error: {code: 'server_overloaded', message: 'Selected model is at capacity'}});
  first.close();
  const events = [];
  for (let event; (event = await first.nextEvent());) events.push(event);
  assert.equal(events.filter(event => event.type === 'response.failed').length, 1);
  assert.equal(events.some(event => event.type === 'response.completed'), false);
  let started = false;
  const pending = adapter.start(request([structuredClone(user), {type: 'message', role: 'user', content: [{type: 'input_text', text: 'Continue explicitly.'}]}]))
    .then(turn => { started = true; return turn; });
  await new Promise<void>(resolve => setImmediate(resolve));
  assert.equal(started, false, 'no new native turn before terminal confirmation');
  assert.equal(transport.turns, 1, 'no automatic model retry');
  transport.emit(first.threadId, 'turn/completed', {turn: {id: 'unrelated-old-turn', status: 'failed'}});
  assert.equal(started, false);
  transport.emit(first.threadId, 'turn/completed', {turn: {id: failedTurn, status: 'failed'}});
  const next = await pending;
  try {
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.threads, 1);
    assert.equal(transport.turns, 2);
    assert.equal(transport.replies.length, 0);
    assert.equal(transport.calls.filter(call => call.method === 'thread/inject_items').length, 0);
    transport.complete(next.threadId);
    await phase(next);
  } finally { next.close(); }
});

test('an unconfirmed failure expires without retaining or replaying the native turn', async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false});
  const first = await adapter.start(request());
  transport.emit(first.threadId, 'error', {willRetry: false, error: {message: 'Disconnected'}});
  first.close();
  await first.completion;
  assert.equal(transport.leases.length, 0);
  assert.equal(transport.turns, 1);
  assert.equal(transport.listeners.size, 0);
  assert.equal(transport.calls.filter(call => call.method === 'turn/interrupt').length, 1);
  const next = await adapter.start(request());
  try { assert.notEqual(next.threadId, first.threadId); }
  finally { next.close(); }
});

test('failed receipt continuation keeps the native thread and never acknowledges an old tool twice', async () => {
  const {transport, adapter, first, continuation} = await waitingFixture();
  const resumed = await adapter.start(continuation);
  transport.emit(first.threadId, 'turn/completed', {turn: {id: transport.active.get(first.threadId), status: 'failed', error: {message: 'after receipt'}}});
  await resumed.completion;
  resumed.close();
  const followup = request([...structuredClone(continuation.input), {type: 'message', role: 'user', content: [{type: 'input_text', text: 'Continue.'}]}]);
  followup.model = 'different-model';
  const next = await adapter.start(followup);
  try {
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.replies.length, 1);
    assert.equal(transport.threads, 1);
    assert.equal(transport.calls.filter(call => call.method === 'turn/start').at(-1)?.params.model, 'different-model');
    assert.equal(transport.calls.filter(call => call.method === 'thread/inject_items').length, 0);
  } finally { next.close(); }
});

test('many early tool snapshots adopt the live turn without exhausting the ordinary session queue', {timeout: 6000}, async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false});
  const initial = request();
  const first = await adapter.start(initial);
  let history = structuredClone(initial.input);
  let ordinaryStarted = false;
  const ordinary = adapter.start(request([{type: 'message', role: 'user', content: [{type: 'input_text', text: 'Independent queued user turn.'}]}]))
    .then(value => { ordinaryStarted = true; return value; });
  try {
    for (let index = 0; index < 40; index++) {
      const call = transport.call(first.threadId, 100 + index);
      const receipt = {type: 'function_call_output', call_id: call.call_id, output: `Actual caller output ${index}`};
      const snapshot = request([...structuredClone(history), structuredClone(call), receipt]);
      const measured = phase(first, true);
      const adoption = adapter.start(snapshot);
      await new Promise<void>(resolve => setImmediate(resolve));
      assert.equal(ordinaryStarted, false, 'ordinary work must retain its FIFO place behind the live native turn');
      transport.usage(first.threadId);
      const [response, resumed] = await Promise.all([measured, adoption]);
      assert.equal(resumed, first, `tool phase ${index} must adopt the existing waiter`);
      assert.deepEqual(response.output, [call]);
      history = snapshot.input;
      assert.equal(transport.calls.filter(item => item.method === 'thread/start').length, 1);
      assert.equal(transport.calls.filter(item => item.method === 'turn/interrupt').length, 0);
    }
    assert.equal(transport.replies.length, 40);
    assert.equal(new Set(transport.replies.map(item => item.id)).size, 40);
    transport.complete(first.threadId);
    await phase(first);
    const next = await ordinary;
    assert.equal(ordinaryStarted, true);
    next.close();
  } finally {
    first.close();
    (await ordinary).close();
  }
});

for (const rewrittenReasoning of [false, true]) test(`a tool snapshot queued before its RPC adopts the live wait (rewrittenReasoning=${rewrittenReasoning})`, {timeout: 4000}, async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false});
  const initial = request();
  const first = await adapter.start(initial);
  if (rewrittenReasoning) transport.emit(first.threadId, 'rawResponseItem/completed', {item: {type:'reasoning',id:'old-reasoning',summary:[],encrypted_content:'opaque'}});
  const call = {type: 'function_call', call_id: 'reuse-call-211', name: 'lookup', arguments: '{"q":"unchanged"}'};
  const receipt = {type: 'function_call_output', call_id: call.call_id, output: 'The real caller receipt already exists.'};
  const snapshot = request([...structuredClone(initial.input), ...(rewrittenReasoning ? [{type:'message',role:'assistant',content:[{type:'output_text',text:'Gateway reassembled reasoning as prior assistant output.'}]}] : []), call, receipt]);
  let adopted = false;
  const pending = adapter.start(snapshot).then(value => { adopted = true; return value; });
  try {
    await new Promise<void>(resolve => setImmediate(resolve));
    assert.equal(adopted, false);
    assert.equal(transport.calls.filter(item => item.method === 'thread/start').length, 1);
    const measured = phase(first, true);
    transport.call(first.threadId, 211);
    transport.usage(first.threadId);
    await measured;
    const resumed = await pending;
    assert.equal(resumed, first);
    assert.equal(transport.calls.filter(item => item.method === 'turn/interrupt').length, 0);
    assert.deepEqual(transport.replies, [{id: 211, result: {success: true, responseItem: receipt}}]);
  } finally { first.close(); (await pending).close(); }
});

for (const kind of ['compaction', 'context_compaction']) test(`native ${kind} output keeps completed-history reuse`, async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {experimentalRawEvents: false});
  const initial = request();
  const first = await adapter.start(initial);
  transport.emit(first.threadId, 'rawResponseItem/completed', {item: {type: kind, id: 'native-checkpoint', encrypted_content: 'original-opaque-checkpoint'}});
  transport.complete(first.threadId);
  const response = await phase(first);
  await first.completion;
  const continuation = request([...structuredClone(initial.input), ...structuredClone(response.output),
    {type: 'message', role: 'user', content: [{type: 'input_text', text: 'After native compaction.'}]}]);
  const next = await adapter.start(continuation);
  try {
    assert.equal(next.threadId, first.threadId);
    assert.equal(transport.calls.filter(item => item.method === 'thread/start').length, 1);
  } finally { next.close(); }
});

test('completed history after several real tool phases is not duplicated during the next user turn', {timeout: 4000}, async () => {
  const {transport, adapter, initial, first, continuation} = await waitingFixture();
  let history = structuredClone(continuation.input);
  let live = await adapter.start(continuation);
  try {
    for (const id of [301, 302]) {
      transport.usage(first.threadId);
      transport.call(first.threadId, id);
      const response = await phase(live);
      const call = response.output.find((item: Json) => item.type === 'function_call');
      const receipt = {type: 'function_call_output', call_id: call.call_id, output: `Actual result ${id}`};
      history = [...history, ...structuredClone(response.output), receipt];
      live = await adapter.start(request(history));
      assert.equal(live, first);
    }
    transport.complete(first.threadId);
    const final = await phase(live);
    await live.completion;
    const nextInput = [...history, ...structuredClone(final.output),
      {type: 'message', role: 'user', content: [{type: 'input_text', text: 'Use the completed prior work.'}]}];
    const next = await adapter.start(request(nextInput));
    try {
      assert.equal(next.threadId, first.threadId);
      assert.equal(transport.calls.filter(item => item.method === 'thread/start').length, 1);
      assert.equal(transport.calls.filter(item => item.method === 'thread/inject_items').length, 0);
      assert.equal(nextInput.filter(item => JSON.stringify(item) === JSON.stringify(initial.input[0])).length, 1);
      assert.equal(transport.replies.length, 3);
    } finally { next.close(); }
  } finally { live.close(); first.close(); }
});


test('Lite current catalog survives native compaction and same-thread continuation', async () => {
  const transport = new ReuseTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const current = {type:'additional_tools',role:'developer',id:'at_current',tools:structuredClone(tools)};
  const initial = request([current, structuredClone(user)]);
  delete initial.tools;
  const before = structuredClone(initial);
  const first = await adapter.start(initial);
  let next: OfficialAppServerAdapterTurn | undefined;
  try {
    assert.deepEqual(transport.mappingSnapshots.at(-1)?.tools, tools);
    assert.deepEqual(initial, before);
    // Native compaction removes the injected directory from live history.
    // The separate mapping snapshot still owns exactly the current catalog.
    const snapshot = structuredClone(transport.mappingSnapshots.at(-1)!);
    snapshot.items = snapshot.items.filter(item => item.type !== 'additional_tools');
    assert.deepEqual(snapshot.tools, tools);
    transport.complete(first.threadId);
    const response = await phase(first);
    const follow = request([...initial.input, ...response.output,
      {type:'message',role:'user',content:[{type:'input_text',text:'Continue the same task.'}]}]);
    delete follow.tools;
    next = await adapter.start(follow);
    assert.equal(next.threadId, first.threadId);
    assert.deepEqual(transport.mappingSnapshots.at(-1)?.tools, tools);
    assert.equal(transport.threads, 1);
  } finally { next?.close(); first.close(); }
});
