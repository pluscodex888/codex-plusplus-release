import { testToken, testAuthorization, authenticatedFetch as fetch } from "./test-http-auth.js";
import test from 'node:test';
import assert from 'node:assert/strict';
import {OfficialAppServerResponsesAdapter, type OfficialAppServerResponsesTransport} from './official-app-server-responses-adapter.js';
import {OfficialAppServerResponsesHttpService} from './official-app-server-responses-http-service.js';
import type {JsonRpcNotification} from './official-app-server-http-bridge.js';

class HeldTransport implements OfficialAppServerResponsesTransport {
  clientOwnedRequestContext = true;
  calls: {method: string; params: Record<string, any>}[] = [];
  threads = 0;
  async request(method: string, params: Record<string, any> = {}): Promise<unknown> {
    this.calls.push({method, params: structuredClone(params)});
    if (method === 'thread/start') return {thread: {id: `thread-${++this.threads}`}};
    if (method === 'turn/start') return {turn: {id: `turn-${this.threads}`}};
    return {};
  }
  subscribe(_listener: (n: JsonRpcNotification) => void) { return () => {}; }
}

for (const identity of ['session_id', 'thread_id']) {
  test(`legacy ${identity} in client_metadata isolates concurrent sessions sharing a template`, {timeout: 5000}, async () => {
    const transport = new HeldTransport();
    const adapter = new OfficialAppServerResponsesAdapter(transport);
    const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});
    const base = await service.start();
    const user = {type: 'message', role: 'user', content: [{type: 'input_text', text: 'synthetic isolation probe'}]};
    const call = {type: 'function_call', call_id: 'already-executed-A', name: 'lookup', arguments: '{"exact":"原文"}'};
    const output = {type: 'function_call_output', call_id: call.call_id, output: 'actual saved receipt'};
    const tools = [{type: 'function', name: 'lookup', parameters: {type: 'object', properties: {}}}];
    const post = async (id: string, input: unknown[]) => {
      const response = await fetch(base + '/codexpp/server-assistant/sessions/sync', {
        method: 'POST', headers: {'content-type': 'application/json'},
        body: JSON.stringify({templateThreadId: 'shared-template', executionMode: 'raw', targetModel: 'synthetic',
          context: {client_metadata: {[identity]: id}, input, tools}}),
        signal: AbortSignal.timeout(700),
      });
      assert.equal(response.status, 200);
      return await response.json() as Record<string, any>;
    };
    try {
      const a = await post('session-A', [user]);
      assert.equal(a.externalSessionId, 'session-A');
      // A deliberately never completes. B must still be admitted immediately.
      const b = await post('session-B', [user]);
      assert.notEqual(a.threadId, b.threadId);
      const resumed = await post('session-A', [user, call, output]);
      assert.equal(resumed.externalSessionId, 'session-A');
      const interrupts = transport.calls.filter(x => x.method === 'turn/interrupt');
      assert.deepEqual(interrupts.map(x => x.params.threadId), [a.threadId]);
      assert.ok(!interrupts.some(x => x.params.threadId === b.threadId));
      const injection = transport.calls.findLast(x => x.method === 'thread/inject_items');
      assert.deepEqual(injection?.params.items, [user, call, output]);
      assert.equal(transport.calls.filter(x => x.method === 'turn/start').length, 3);
    } finally { await service.stop(); }
  });
}

test('explicit legacy identity keeps priority over client metadata and template', async () => {
  const transport = new HeldTransport(), adapter = new OfficialAppServerResponsesAdapter(transport);
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter}); const base = await service.start();
  try {
    const response = await fetch(base + '/codexpp/server-assistant/sessions/sync', {method: 'POST', headers: {'content-type': 'application/json'},
      body: JSON.stringify({templateThreadId: 'template', context: {externalSessionId: 'explicit', client_metadata: {session_id: 'client'}, input: [{role: 'user', content: 'probe'}]}})});
    assert.equal((await response.json() as any).externalSessionId, 'explicit');
  } finally {await service.stop();}
});
