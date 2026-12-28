import test from 'node:test';import assert from 'node:assert/strict';
import {nativeTransportDiagnostic} from './native-transport-diagnostic.js';
import {OfficialAppServerStdioClient} from './official-app-server-http-bridge.js';
const thread='00000000-0000-4000-8000-000000000001',turn='00000000-0000-4000-8000-000000000002';
test('native failure metadata retains identity and omits raw stderr and credentials',()=>{
 for(const [message,code] of [['idle timeout waiting for SSE','native_sse_idle_timeout'],['error sending request','native_http_send_failed']]){
  const row=nativeTransportDiagnostic(`session_loop{thread_id=${thread}}:turn{turn.id=${turn}}: Turn error: stream disconnected before completion: ${message} token=secret https://example.invalid/example.com`);
  assert.deepEqual(row,{schema:'assistant-native-transport/v1',event:'native_transport_failed',code,threadId:thread,turnId:turn});
 }
});
test('native stderr reaches the independent diagnostic sink without protocol recording',async()=>{
 const rows:Record<string,unknown>[]=[];
 const line=`session_loop{thread_id=${thread}}:turn{turn.id=${turn}}: Turn error: stream disconnected before completion: idle timeout waiting for SSE`;
 const fake=`if(!process.env.RUST_LOG?.includes('codex_core::session::turn=info'))process.exit(9);let buffer='';process.stdin.on('data',b=>{buffer+=b;while(buffer.includes('\\n')){const n=buffer.indexOf('\\n'),r=JSON.parse(buffer.slice(0,n));buffer=buffer.slice(n+1);if(r.id!==undefined){if(r.method==='account/read')process.stderr.write(${JSON.stringify(line+'\n')});process.stdout.write(JSON.stringify({id:r.id,result:{}})+'\\n');}}});`;
 const client=new OfficialAppServerStdioClient({executable:process.execPath,cwd:process.cwd(),spawnArgs:['-e',fake],onTransportDiagnostic:d=>{rows.push(d);throw Error('diagnostic sink unavailable');}});
 try{await client.start();await client.request('account/read');for(let i=0;i<20&&!rows.length;i++)await new Promise(r=>setTimeout(r,10));assert.equal(rows.length,1);assert.equal(rows[0].code,'native_sse_idle_timeout');assert.ok(Number(rows[0].nativePid)>0);assert.ok(BigInt(String(rows[0].monotonicNs))>0n);await client.request('model/list');}
 finally{await client.close();}
 for(let i=0;i<50&&!rows.some(r=>r.event==='native_process_exit');i++)await new Promise(r=>setTimeout(r,10));
 const exit=rows.find(r=>r.event==='native_process_exit');assert.ok(exit);assert.equal(exit.nativePid,rows[0].nativePid);
});
test('unbound, unrelated and over-budget diagnostics are not recorded',()=>{
 assert.equal(nativeTransportDiagnostic('Turn error: stream disconnected before completion: error sending request'),undefined);
 assert.equal(nativeTransportDiagnostic(`thread_id=${thread} turn.id=${turn} ordinary user text`),undefined);
 assert.equal(nativeTransportDiagnostic('x'.repeat(65537)),undefined);
});
test('native error hints retain only allowlisted cause tokens and numeric OS errors',()=>{
 const row=nativeTransportDiagnostic(`thread_id=${thread} turn.id=${turn} Turn error: stream disconnected before completion: error sending request; connection reset (os error 10054); Authorization=secret`);
 assert.deepEqual(row?.networkHints,['connection reset']);assert.deepEqual(row?.osErrors,[10054]);assert.ok(!JSON.stringify(row).includes('secret'));
});
