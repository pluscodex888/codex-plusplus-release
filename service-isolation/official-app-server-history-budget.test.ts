import assert from 'node:assert/strict';
import test from 'node:test';
import { OfficialAppServerStdioClient } from './official-app-server-http-bridge.js';

function fixture(options: Record<string, unknown> = {}) {
  const client = new OfficialAppServerStdioClient({executable:process.execPath,cwd:process.cwd(),...options});
  const frames: string[] = [];
  // Exercise the real request timer and response correlator without spawning
  // or contacting a model. The child only captures its exact stdin frames.
  (client as any).child={stdin:{writable:true,write(frame:string){frames.push(frame);}}};
  return {client,frames,reply(id:number,result:unknown){(client as any).receive({id,result});}};
}

test('history injection accepts its real completion after the ordinary 30-second deadline', async t => {
  t.mock.timers.enable({apis:['setTimeout']});
  const {client,frames,reply}=fixture();
  const params={threadId:'thread',items:[{type:'message',role:'user',content:[{type:'input_text',text:'original'}]}]};
  const pending=client.request('thread/inject_items',params);
  t.mock.timers.tick(41_600);reply(1,{accepted:true});
  assert.deepEqual(await pending,{accepted:true});
  assert.deepEqual(JSON.parse(frames[0]),{jsonrpc:'2.0',id:1,method:'thread/inject_items',params});
  assert.equal(frames.length,1,'never retry a history mutation');
});

test('history injection still has a 330-second hard deadline', async t => {
  t.mock.timers.enable({apis:['setTimeout']});
  const {client,frames,reply}=fixture();
  const failed=assert.rejects(client.request('thread/inject_items',{threadId:'thread',items:[]}),/official_app_server_request_timeout/);
  t.mock.timers.tick(330_001);await failed;
  reply(1,{late:true});assert.equal(frames.length,1);
});

test('ordinary RPC keeps the 30-second budget', async t => {
  t.mock.timers.enable({apis:['setTimeout']});const {client}=fixture();
  const failed=assert.rejects(client.request('account/read'),/official_app_server_request_timeout/);
  t.mock.timers.tick(30_001);await failed;
});

test('explicit caller budgets remain authoritative', async t => {
  t.mock.timers.enable({apis:['setTimeout']});const {client}=fixture({requestTimeoutMs:500});
  const failed=assert.rejects(client.request('thread/inject_items'),/official_app_server_request_timeout/);
  t.mock.timers.tick(501);await failed;
});
