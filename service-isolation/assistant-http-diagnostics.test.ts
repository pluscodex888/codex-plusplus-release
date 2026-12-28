import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer, request } from 'node:http';
import { setTimeout as delay } from 'node:timers/promises';
import { AssistantHttpDiagnostics } from './assistant-http-diagnostics.js';

async function until(check: () => boolean) { for (let i=0;i<200;i++) { if(check()) return; await delay(5); } assert.ok(check()); }
test('concurrent requests preserve ordered lifecycle, distinguish peer loss and omit content', {timeout:5000}, async () => {
  const events: any[]=[];const diagnostics=new AssistantHttpDiagnostics(e=>events.push(e));
  const responses:any[]=[];
  const server=createServer((req,res)=>{res.shouldKeepAlive=false;diagnostics.observe(req,res);req.resume();responses.push({id:req.headers['x-fixture-request'],res});});
  await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));
  const address=server.address();assert.ok(address&&typeof address!=='string');
  const options={host:'127.0.0.1',port:address.port,path:'/codexpp/server-assistant/sessions/sync',method:'POST',headers:{authorization:'Bearer never-log-this-secret','x-relay-attempt-id':'request-12345678.cli.1'}};
  const first=request({...options,headers:{...options.headers,'x-fixture-request':'first'}},res=>res.resume());first.on('error',()=>{});first.end('private prompt');
  const second=request({...options,headers:{...options.headers,'x-fixture-request':'second'}},res=>res.resume());second.on('error',()=>{});second.end('private tool result');
  try {
    await until(()=>responses.length===2&&events.filter(e=>e.event==='request_body_end').length===2);
    first.destroy();await until(()=>events.some(e=>e.event==='response_close'&&!e.writableFinished));
    responses.find(r=>r.id==='second').res.end('ok');await until(()=>events.filter(e=>e.event==='response_close').length===2);
    assert.equal(Math.max(...events.map(e=>e.activeHttpRequests)),2);
    assert.equal(events.at(-1).activeHttpRequests,0);
    assert.equal(events.filter(e=>e.event==='response_finish').length,1);
    assert.equal(events.filter(e=>e.event==='response_close'&&e.cause==='transport_closed_before_response_finish').length,1);
    assert.equal(new Set(events.filter(e=>e.event==='request_start').map(e=>e.requestId)).size,2);
    assert.ok(events.every(e=>e.parentAttemptId==='request-12345678.cli.1'));
    for(let i=1;i<events.length;i++){assert.ok(events[i].sequence>events[i-1].sequence);assert.ok(BigInt(events[i].monotonicNs)>=BigInt(events[i-1].monotonicNs));}
    assert.doesNotMatch(JSON.stringify(events),/never-log-this-secret|private prompt|private tool result/);
  } finally { first.destroy();second.destroy();server.closeAllConnections();await new Promise<void>(r=>server.close(()=>r())); }
});

test('diagnostic sink failure cannot fail a normal response', {timeout:5000}, async()=>{
  const diagnostics=new AssistantHttpDiagnostics(()=>{throw Error('disk unavailable');});
  const server=createServer((req,res)=>{res.shouldKeepAlive=false;diagnostics.observe(req,res);res.end('ok');});
  await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const address=server.address();assert.ok(address&&typeof address!=='string');
  try { const r=await fetch(`http://127.0.0.1:${address.port}/v1/responses`,{method:'POST'});assert.equal(await r.text(),'ok'); }
  finally { server.closeAllConnections();await new Promise<void>(r=>server.close(()=>r())); }
});
