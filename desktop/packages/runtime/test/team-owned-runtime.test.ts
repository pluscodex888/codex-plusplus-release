import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync, existsSync, readFileSync, symlinkSync } from "node:fs";
import { join, resolve } from "node:path";
import { randomUUID } from "node:crypto";
import test, { type TestContext } from "node:test";
import { DatabaseSync } from "node:sqlite";
import { TeamOwnedProvider, validateTeamModelSSE, verifyTeamRoleBundle, type TeamModelGrant } from "../src/team/team-owned-provider";
import { OwnedTeamAppServer, parseRawTeamHistory, type OwnedTeamAppServerOptions } from "../src/team/team-owned-app-server";
import { WindowsNativeTeamHandoffFile } from "../src/team/team-native-handoff-file";
import { TeamContextStore } from "../src/team/team-context-store";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";
import { TeamPreToolGate, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { TeamProviderHistory } from "../src/team/team-provider-history";
import { TeamOwnedTools, TEAM_OWNED_VERIFIED_TOOLS } from "../src/team/team-owned-tools";
import { createServer, connect } from "node:net";

function disk(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-owned-"));
  t.after(() => { assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); }); return root;
}
const grant: TeamModelGrant = { run_id: "a".repeat(32), task_id: "b".repeat(32), grant_id: "c".repeat(32), grant_token: "fixture-private-token",
  client_instance_id: "client-fixture", model: "gpt-6-astra", reasoning_effort: "low", bundle_digest: "d".repeat(64) };
const tools = [{ type: "function" as const, name: "team_read", logicalName: "read_file", description: "owned fixture read", inputSchema: { type: "object", properties: {}, additionalProperties: false } }];
function sse(item: Record<string, unknown>, extra: Record<string, unknown>[] = []) {
  return [{ type: "response.created", response: { id: "r", status: "in_progress", output: [] } },
    { type: "response.output_item.added", output_index: 0, item }, ...extra,
    { type: "response.output_item.done", output_index: 0, item },
    { type: "response.completed", response: { id: "r", status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } } }]
    .map(event => `event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`).join("");
}

test("owned provider freezes role model/effort and injects metadata only for forwarding", () => {
  const provider = new TeamOwnedProvider({ grant, tools, assertAuthority() {}, nextStepIdempotencyKey: () => "step-key", forward: async () => new Response() });
  const raw = JSON.stringify({ model: grant.model, reasoning: { effort: "low" }, input: [{ type: "additional_tools", tools: ["uncontrolled"] }, { type: "message", content: "unchanged" }], stream: true });
  const body = JSON.parse(provider.prepare(raw));
  assert.deepEqual(body.input, [{ type: "message", content: "unchanged" }]); assert.equal(body.tools[0].name, "team_read");
  assert.equal(JSON.parse(body.metadata.aiopentool_team).grant_token, grant.grant_token); assert.ok(!raw.includes(grant.grant_token));
  assert.throws(() => provider.prepare(raw.replace('"low"', '"high"')), /grant_mismatch/);
});

test("owned SSE validates delta/done identity, denies builtin, namespace and unknown execution events", () => {
  const item = { type: "function_call", id: "fc", call_id: "call", name: "team_read", arguments: "{}" };
  const allowed = new Set(["team_read"]);
  validateTeamModelSSE(sse(item, [{ type: "response.function_call_arguments.delta", output_index: 0, item_id: "fc", delta: "{}" },
    { type: "response.function_call_arguments.done", output_index: 0, item_id: "fc", arguments: "{}" }]), allowed);
  assert.throws(() => validateTeamModelSSE(sse({ ...item, name: "exec_command" }), allowed));
  assert.throws(() => validateTeamModelSSE(sse({ ...item, namespace: "collaboration" }), allowed));
  assert.throws(() => validateTeamModelSSE(sse(item, [{ type: "response.function_call_arguments.delta", output_index: 0, delta: '{"wrong":1}' }]), allowed));
  assert.throws(() => validateTeamModelSSE(sse(item, [{ type: "response.output_item.execute", item }]), allowed));
  const changed = sse(item).replace('"status":"completed","output":[{"type":"function_call","id":"fc"', '"status":"completed","output":[{"type":"message","id":"fc"');
  assert.throws(() => validateTeamModelSSE(changed, allowed));
});

test("complete raw history retains item bytes and refuses overflow rather than truncating", () => {
  const raw = '[ { "type": "function_call", "arguments":"{\\"x\\":1}" }, {"type":"function_call_output","output":"exact\\nbytes"} ]';
  assert.equal(parseRawTeamHistory(raw).rawItems[0], '{ "type": "function_call", "arguments":"{\\"x\\":1}" }');
  assert.equal(parseRawTeamHistory(raw).items.length, 2);
  assert.throws(() => parseRawTeamHistory('["' + "x".repeat(2 * 1024 * 1024) + '"]'), /exceeds/);
});

test("native worker FilePort actually commits and detects manual edits through one-shot stdin", t => {
  const root = disk(t), workspace = join(root, "workspace"); mkdirSync(join(workspace, ".aiopentool"), { recursive: true });
  const port = new WindowsNativeTeamHandoffFile(process.env.TEAM_CAS_WORKER!, root, teamBytesDigest("account"), "workspace", resolvePhysicalWorkspace(workspace), () => {});
  writeFileSync(port.path, "original");
  assert.equal(port.compareAndReplace({ commitId: "commit-native", expectedRaw: "wrong", candidateRaw: "next" }), "conflict");
  assert.equal(port.compareAndReplace({ commitId: "commit-native", expectedRaw: "original", candidateRaw: "next" }), "applied");
  assert.equal(port.inspectCommit("commit-native"), "durably_applied");
  writeFileSync(port.path, "manual"); assert.equal(port.inspectCommit("commit-native"), "unknown");
});

test("actual sandbox command admits grant root and denies a sibling path", { timeout: 30_000 }, async t => {
  const root = disk(t), workspace = join(root, "allowed"); mkdirSync(workspace);
  const options: OwnedTeamAppServerOptions = { executable: process.env.TEAM_CODEX_EXECUTABLE!, accountHome: join(root,"home"),cwd:workspace,
    provider:{grant,tools:[],assertAuthority(){},nextStepIdempotencyKey:()=>"never",forward:async()=>{throw new Error("model must not run")}},assertOwnerScope(){},
    historyJournal:{registerOwnedThread(){},ownedThread:()=>undefined,appendOwnedHistory(){},appendOwnedTurnHistory(){}},toolDispatcher:{} as TeamOwnedToolDispatcher };
  const runtime = new OwnedTeamAppServer(options), allowed=join(workspace,"yes.txt"), denied=join(root,"outside.txt");
  try {
    await runtime.start();
    const command=["powershell.exe","-NoProfile","-NonInteractive","-Command",`Set-Content -LiteralPath '${allowed.replace(/'/g,"''")}' -Value allowed -ErrorAction Stop; try { Set-Content -LiteralPath '${denied.replace(/'/g,"''")}' -Value denied -ErrorAction Stop; exit 77 } catch { Write-Output denied; exit 0 }`];
    const result=await runtime.executeSandboxCommand(command,[workspace],15_000);
    assert.equal(result.exitCode,0,JSON.stringify(result));assert.equal(readFileSync(allowed,"utf8").trim(),"allowed");assert.equal(existsSync(denied),false,"sandbox must deny sibling writes");
    const escaped=join(root,"outside");mkdirSync(escaped);symlinkSync(escaped,join(workspace,"escape"),"junction");
    const escape=await runtime.executeSandboxCommand([process.execPath,"-e","try{require('fs').writeFileSync(process.argv[1],'forbidden');process.exit(77)}catch(e){if(!['EPERM','EACCES'].includes(e.code))throw e;process.stdout.write('denied')}",join(workspace,"escape","write.txt")],[workspace],15_000);
    assert.equal(escape.exitCode,0,JSON.stringify(escape));assert.equal(existsSync(join(escaped,"write.txt")),false,"sandbox must deny junction writes outside roots");
    const authority: TeamToolAuthority = { ownerScope: teamBytesDigest("account"), authGeneration: "fixture-login", executionId: grant.run_id,
      workspaceEpoch: "fixture-epoch", grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 30_000,
      frozen: false, allowedTools: ["read_file", "write_file"], allowedEffects: ["read", "write"], canonicalWriteRoots: [workspace],
      allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
    const handlers=new TeamOwnedTools(workspace,()=>authority,()=>runtime,new AbortController().signal,process.execPath);
    const written=await handlers.execute({threadId:"fixture",turnId:"fixture",callId:"write",tool:"write_file",args:{path:"artifact.txt",content:"verified UTF-8 中文"}});
    assert.equal(written.success,true,JSON.stringify(written));assert.deepEqual(written.artifacts,[{path:"artifact.txt",digest:teamBytesDigest("verified UTF-8 中文"),state:"completed"}]);
    const read=await handlers.execute({threadId:"fixture",turnId:"fixture",callId:"read",tool:"read_file",args:{path:"artifact.txt"}});
    assert.deepEqual(read.artifacts,written.artifacts);assert.match(JSON.stringify(read),/verified UTF-8 中文/);
  } finally { await runtime.stop(); }
});

test("actual unelevated sandbox records raw loopback bypass and keeps exec outside the public tool boundary",{timeout:20000},async t=>{
  const root=disk(t),workspace=join(root,"project");mkdirSync(workspace);let connections=0;
  const server=createServer(socket=>{connections++;socket.on("error",()=>{});socket.end();});await new Promise<void>(resolve=>server.listen(0,"127.0.0.1",resolve));
  const address=server.address();assert.ok(address&&typeof address==="object");
  await new Promise<void>((resolve,reject)=>{const socket=connect(address.port,"127.0.0.1",()=>socket.end());socket.once("error",reject);socket.once("end",resolve);});assert.equal(connections,1);
  const runtime=new OwnedTeamAppServer({executable:process.env.TEAM_CODEX_EXECUTABLE!,accountHome:join(root,"home"),cwd:workspace,assertOwnerScope(){},
    historyJournal:{registerOwnedThread(){},ownedThread:()=>undefined,appendOwnedHistory(){},appendOwnedTurnHistory(){}},toolDispatcher:{} as TeamOwnedToolDispatcher,
    provider:{grant,tools:[],assertAuthority(){},nextStepIdempotencyKey:()=>"never",forward:async()=>{throw new Error("no model")}}});
  try{await runtime.start();const script="const s=require('node:net').connect(Number(process.argv[1]),'127.0.0.1');s.once('connect',()=>process.exit(77));s.once('error',e=>{process.stdout.write('denied:'+e.code);process.exit(0)});s.setTimeout(1500,()=>{process.stdout.write('denied:timeout');s.destroy();process.exit(0)});";
    const result=await runtime.executeSandboxCommand([process.execPath,"-e",script,String(address.port)],[workspace],5000);
    // The official 0.155 unelevated backend sets offline/proxy variables but
    // exempts loopback; a raw socket therefore proves that networkAccess=false
    // is not an enforcing boundary for arbitrary commands. Keep that failure
    // explicit instead of treating a successful connect as a passing denial.
    assert.equal(result.exitCode,77,JSON.stringify(result));assert.equal(connections,2,"sandbox loopback probe did not reach the fixture");
    assert.equal(TEAM_OWNED_VERIFIED_TOOLS.some(tool=>tool.logicalName==="exec_command"),false,"arbitrary exec must stay out of the public tool boundary");
    const authority: TeamToolAuthority = { ownerScope: teamBytesDigest("account"), authGeneration: "fixture-login", executionId: grant.run_id,
      workspaceEpoch: "fixture-epoch", grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 30_000,
      frozen: false, allowedTools: [], allowedEffects: [], canonicalWriteRoots: [workspace], allowedProcessHandles: [],
      executionBoundaryVerified: false, stdinBoundaryVerified: false };
    const handlers=new TeamOwnedTools(workspace,()=>authority,()=>runtime,new AbortController().signal,process.execPath);
    await assert.rejects(handlers.execute({threadId:"fixture",turnId:"fixture",callId:"exec",tool:"exec_command",args:{command:[process.execPath,"-e","process.exit(0)"]}}),/team_network_isolation_unavailable/);
  }finally{await runtime.stop();await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});

for(const stop of ["command_abort_runtime_shutdown","runtime_crash"] as const)test("actual native command job stops descendants on "+stop,{timeout:20000},async t=>{
  const root=disk(t),workspace=join(root,"project");mkdirSync(workspace);const heartbeat=join(workspace,"heartbeat.txt"),identity=join(workspace,"pid.txt");
  const runtime=new OwnedTeamAppServer({executable:process.env.TEAM_CODEX_EXECUTABLE!,accountHome:join(root,"home"),cwd:workspace,assertOwnerScope(){},
    historyJournal:{registerOwnedThread(){},ownedThread:()=>undefined,appendOwnedHistory(){},appendOwnedTurnHistory(){}},toolDispatcher:{} as TeamOwnedToolDispatcher,
    provider:{grant,tools:[],assertAuthority(){},nextStepIdempotencyKey:()=>"never",forward:async()=>{throw new Error("no model")}}});
  const abort=new AbortController();
  try{await runtime.start();
    const grandchild="const fs=require('node:fs');fs.writeFileSync(process.argv[2],String(process.pid));setInterval(()=>fs.appendFileSync(process.argv[1],'x'),20);";
    const parent="require('node:child_process').spawn(process.execPath,['-e',process.argv[1],process.argv[2],process.argv[3]],{stdio:'ignore',windowsHide:true});setInterval(()=>{},1000);";
    const execution=runtime.executeSandboxCommand([process.execPath,"-e",parent,grandchild,heartbeat,identity],[workspace],10000,abort.signal).catch(error=>error);
    for(let count=0;count<100&&!existsSync(heartbeat);count++)await new Promise(resolve=>setTimeout(resolve,20));
    assert.ok(existsSync(heartbeat),"grandchild did not start");const pid=Number(readFileSync(identity,"utf8"));assert.ok(pid>0);
    if(stop==="command_abort_runtime_shutdown")abort.abort(new Error("stop fixture"));else runtime.close();
    const outcome=await execution;assert.ok(outcome instanceof Error);assert.match(outcome.message,/team_app_server_closed/);
    const exit=await runtime.stop();assert.equal(exit?.runtimeInstanceId,runtime.runtimeInstanceId);
    assert.ok(exit && (exit.exitCode!==null || exit.signal!==null),"owned runtime exit must be observed, not inferred from kill");
    for(let count=0;count<100;count++){let alive=true;try{process.kill(pid,0);}catch{alive=false;}if(!alive)break;await new Promise(resolve=>setTimeout(resolve,20));}
    assert.throws(()=>process.kill(pid,0),"grandchild survived its command job");
    const bytes=readFileSync(heartbeat);await new Promise(resolve=>setTimeout(resolve,100));assert.deepEqual(readFileSync(heartbeat),bytes);
  }finally{abort.abort();await runtime.stop();}
});

test("actual native tool loop preserves provider frozen opaque history and exact upstream output", { timeout: 20_000 }, async t => {
  const root=disk(t),workspace=join(root,"project");mkdirSync(workspace);
  const store=new TeamContextStore(new DatabaseSync(join(root,"journal.sqlite")) as unknown as TeamSqliteDatabase,
    {accountScope:"a".repeat(64),workspaceId:"workspace",workspaceEpoch:"epoch",projectKey:"project",physical:resolvePhysicalWorkspace(workspace)},
    {externalWriterCASVerified:false,read:()=>null,compareAndReplace:()=>"unknown",inspectCommit:()=>"unknown"});
  const prefix='[ {"type":"message","role":"user","content":[{"type":"input_text","text":"opaque-history-fixture"}],"opaque":{"decimal":1.0}} ]';
  const history=new TeamProviderHistory({owner:"owner",run:grant.run_id,task:grant.task_id,bundle:"fixture",generation:"new-thread"},prefix,store);
  const bundle={ready:true,run_id:grant.run_id,task_id:grant.task_id,role_snapshot:{effective_model:grant.model,reasoning_effort:grant.reasoning_effort}},digest=teamBytesDigest(canonicalJSON(bundle));
  let count=0,resolveTerminal!:()=>void,rejectTerminal!:(error:unknown)=>void;const terminal=new Promise<void>((resolve,reject)=>{resolveTerminal=resolve;rejectTerminal=reject;});
  const runtime=new OwnedTeamAppServer({executable:process.env.TEAM_CODEX_EXECUTABLE!,accountHome:join(root,"home"),cwd:workspace,assertOwnerScope(){},historyJournal:store,
    toolDispatcher:{execute:async()=>({success:true,contentItems:[{type:"inputText",text:"tool-result-fixture"}]})} as unknown as TeamOwnedToolDispatcher,
    provider:{grant:{...grant,bundle_digest:digest},tools,history,assertAuthority(){},nextStepIdempotencyKey:randomUUID,
      onCompletedResponse:(step,raw)=>store.recordModelResponse(grant.run_id,grant.task_id,step,raw),forward:async raw=>{
        const request=JSON.parse(raw);assert.equal(raw.split('opaque-history-fixture').length-1,1);assert.ok(raw.includes('"decimal":1.0'));
        const item=count++===0?{type:"function_call",id:"call-raw",call_id:"dynamic-call",name:"team_read",arguments:"{}",opaque:{retained:true}}
          :{type:"message",id:"final-raw",role:"assistant",content:[{type:"output_text",text:'{"done":true}',annotations:[]}]};
        if(count===2){const call=request.input.find((item:any)=>item.call_id==="dynamic-call"&&item.type==="function_call");assert.equal(call.opaque.retained,true);}
        return new Response(sse(item),{headers:{"Content-Type":"text/event-stream","X-AiOpenTool-Team-Step-Id":String(count).repeat(32)}});
      }},onNotification:(method,params)=>{if(method==="turn/completed"){if((params.turn as any).status==="completed")resolveTerminal();else rejectTerminal(new Error("native turn failed"));}}});
  try{await runtime.start();const thread=await runtime.createRoleThread({...bundle,bundle_digest:digest},"[]");await runtime.startTurn(thread,"Use the fixture dynamic read once and finish JSON");await terminal;
    const raw=history.markNativeTerminal();assert.equal(count,2);assert.ok(raw.includes('"opaque":{"retained":true}'));assert.ok(raw.includes("tool-result-fixture"));assert.equal(raw.split('opaque-history-fixture').length-1,1);
  }finally{await runtime.stop();store.close();}
});

test("actual fingerprint runtime dispatches dynamic calls through owned provider and persistent history", { timeout: 20_000 }, async t => {
  const root = disk(t), workspace = join(root, "workspace"); mkdirSync(workspace);
  const physical = resolvePhysicalWorkspace(workspace);
  const db = new DatabaseSync(join(root, "sync.sqlite")) as unknown as TeamSqliteDatabase;
  const store = new TeamContextStore(db, { accountScope: teamBytesDigest("account"), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical },
    { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" });
  const bundle = { schema_version: 1, ready: true, run_id: grant.run_id, task_id: grant.task_id, role_snapshot: { effective_model: grant.model, reasoning_effort: grant.reasoning_effort } };
  const digest = teamBytesDigest(canonicalJSON(bundle)), frozen = { ...bundle, bundle_digest: digest }, frozenGrant = { ...grant, bundle_digest: digest };
  verifyTeamRoleBundle(frozen, frozenGrant);
  let calls = 0, requests = 0, completed!: () => void;
  const facts: string[] = [];
  const authority: TeamToolAuthority = { ownerScope: teamBytesDigest("account"), authGeneration: "login-1", executionId: grant.run_id,
    workspaceEpoch: "epoch", grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 30_000,
    frozen: false, allowedTools: ["read_file"], allowedEffects: ["read"], canonicalWriteRoots: [], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const dispatcher = new TeamOwnedToolDispatcher({ grant: frozenGrant, gate: new TeamPreToolGate(() => authority, store, () => {}), journal: store,
    assertOwnerScope() {}, toolAliases: { team_read: "read_file" }, transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
      const body = JSON.parse(Buffer.from(request.body!).toString()); facts.push(request.action);
      assert.equal(request.runId, grant.run_id);
      if (request.action === "operation_admit") assert.equal(body.tool_name, "read_file");
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(request.action === "operation_admit" ? { data: { operation_id: "e".repeat(32), operation_key: body.operation_key, state: "admitted" } } : {}) })) };
    } }, operation: (call, operationId) => ({ ...authority, operationId, tool: call.tool, args: call.args, effect: "read", canonicalPaths: [] }),
    execute: async input => { assert.equal(input.tool, "read_file"); calls++; return { success: true, contentItems: [{ type: "inputText", text: "real fixture result" }] }; } });
  const terminal = new Promise<void>(resolve => completed = resolve);
  const options: OwnedTeamAppServerOptions = { executable: process.env.TEAM_CODEX_EXECUTABLE!, accountHome: join(root, "home"), cwd: workspace,
    assertOwnerScope() {}, historyJournal: store,
    provider: { grant: frozenGrant, tools, assertAuthority() {}, nextStepIdempotencyKey: randomUUID,
      forward: async body => { const request = JSON.parse(body); assert.equal(request.tools[0].name, "team_read");
        assert.ok(!request.input.some((item: { type: string }) => item.type === "additional_tools"));
        assert.equal(JSON.parse(request.metadata.aiopentool_team).bundle_digest, digest);
        const item = requests++ === 0 ? { type: "function_call", id: "fc", call_id: "call", name: "team_read", arguments: "{}" }
          : { type: "message", id: "msg", role: "assistant", content: [{ type: "output_text", text: "fixture done", annotations: [] }] };
        return new Response(sse(item), { headers: { "Content-Type": "text/event-stream" } }); } },
    toolDispatcher: dispatcher,
    onNotification: (method, params) => { if (method === "turn/completed") { assert.equal((params.turn as { status: string }).status, "completed"); completed(); } },
  };
  const runtime = new OwnedTeamAppServer(options); let resumed: OwnedTeamAppServer | undefined;
  try {
  await runtime.start();
  const imported = '[{ "type":"message", "role":"user", "content":[{"type":"input_text","text":"earlier exact fixture history"}] }]';
  const thread = await runtime.createRoleThread(frozen, imported);
  await runtime.startTurn(thread, "Perform the offline fixture read");
  await terminal;
  assert.equal(requests, 2); assert.equal(calls, 1);
  assert.deepEqual(facts, ["operation_admit", "operation_result"]); assert.equal(store.pendingOutbox().length, 0);
  const history = runtime.exportHistory(thread); assert.ok(history.includes("real fixture result")); assert.ok(history.includes("fixture done")); assert.ok(!history.includes(grant.grant_token));
  assert.ok(history.startsWith(imported.slice(0, -1))); assert.equal(history.split("earlier exact fixture history").length - 1, 1);
  assert.throws(() => runtime.exportHistory("other-thread"), /not_owned/);
  await runtime.stop();
  const resumedTerminal = new Promise<void>(resolve => completed = resolve);
  resumed = new OwnedTeamAppServer(options); await resumed.start(); await resumed.resume(thread);
  await resumed.startTurn(thread, "Resume the offline fixture"); await resumedTerminal;
  assert.equal(requests, 3);
  assert.equal(resumed.exportHistory(thread).split("fixture done").length - 1, 2);
  } finally { await resumed?.stop(); await runtime.stop(); store.close(); }
});
