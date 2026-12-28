import { randomBytes as fixtureBytes } from "node:crypto";
import { testToken, testAuthorization, authenticatedFetch as fetch } from "./test-http-auth.js";
import { tmpdir } from "node:os";
import assert from "node:assert/strict";
import test from "node:test";
import { createHash, createHmac, randomUUID } from "node:crypto";
import { mkdtemp, mkdir, writeFile, appendFile, rename, rm } from "node:fs/promises";


import { join } from "node:path";
import { compactOfficialHistory, nativeCompactResult, officialCompactFailure } from "./official-app-server-compact.js";
import { OfficialAppServerResponsesAdapter } from "./official-app-server-responses-adapter.js";
import { OfficialAppServerResponsesHttpService } from "./official-app-server-responses-http-service.js";
import type { OfficialAppServerResponsesTransport } from "./official-app-server-responses-adapter.js";
import type { JsonRpcNotification, OfficialStdioObservation } from "./official-app-server-http-bridge.js";
import { nativeStdioDomain, type AssistantNativeMaterial, type AssistantNativeClaimsV2 } from "./official-app-server-native-protocol.js";

type Json = Record<string, unknown>;
const threadId = "new-compact-thread", turnId = "new-compact-turn", responseId = "resp_new_compact";
const usage = { input_tokens: 100, output_tokens: 10, total_tokens: 110 };
const completed = { threadId, turnId, responseId, usage: { inputTokens: 100, outputTokens: 10, totalTokens: 110 } };
const encrypted = { type: "compaction", encrypted_content: "OPAQUE_NATIVE_CHECKPOINT" };
const history = [
  { type: "message", role: "user", content: [{ type: "input_text", text: "原文 314159" }] },
  { type: "function_call", call_id: "call_1", name: "read", arguments: "{}" },
  { type: "function_call_output", call_id: "call_1", output: "exact output" },
  { type: "reasoning", encrypted_content: "OLD_OPAQUE_REASONING" },
];
const compacted = () => ({ type: "compacted", payload: {
  compaction_response_id: responseId, replacement_history: [history[0], encrypted],
  latest_token_usage_record: { thread_id: threadId, session_id: threadId, turn_id: turnId, root_turn_id: turnId, response_id: responseId, usage },
  resume_metadata: { last_started_turn_id: turnId },
} });
const line = (value: unknown) => JSON.stringify(value) + "\n";

test('new CLI independent compact gives the current template to native thread config', async () => {
  const transport = Object.assign(await new NativeFixture().setup(), {nativeRawToolCatalog: true, ensureCurrentInstructions: async () => true});
  const template = {type:'message',role:'developer',content:[{type:'input_text',text:'FULL_MODEL_TEMPLATE'}]};
  const custom = {type:'message',role:'developer',content:[{type:'input_text',text:'CUSTOM_UNCHANGED'}]};
  const tools = [{type:'function',name:'read',description:'original',parameters:{type:'object'}}];
  const later = {type:'additional_tools',id:'at_later',role:'developer',tools};
  const input = [{type:'additional_tools',role:'developer',tools},template,custom,later,...history], before=structuredClone(input);
  try {
    await compactOfficialHistory(transport,{model:'gpt-6-astra',instructions:'',input},transport.options());
    const params=transport.calls.find(c=>c.method==='thread/start')!.params;
    assert.equal(params.baseInstructions,'FULL_MODEL_TEMPLATE');
    assert.deepEqual(params.dynamicTools,[{type:'rawCatalog',tools}]);
    assert.deepEqual(transport.injected,[custom,later,...history]);assert.deepEqual(input,before);
  } finally { await rm(transport.home,{recursive:true,force:true}); }
});

test('a sole current tool directory reaches compact through thread configuration', async () => {
  const transport = Object.assign(await new NativeFixture().setup(), {nativeRawToolCatalog:true});
  const tools = [{type:'function',name:'read',description:'read',parameters:{type:'object'}}];
  const input = [{type:'additional_tools',role:'developer',tools}];
  try {
    await compactOfficialHistory(transport,{model:'gpt-6-astra',input},transport.options());
    const start = transport.calls.find(call=>call.method==='thread/start');
    assert.deepEqual(start?.params.dynamicTools,[{type:'rawCatalog',tools}]);
    assert.equal(transport.calls.some(call=>call.method==='thread/inject_items'),false);
    assert.equal(transport.calls.filter(call=>call.method==='thread/compact/start').length,1);
  } finally { await rm(transport.home,{recursive:true,force:true}); }
});

test("compact preserves the mislabeled plaintext collaboration task and original source", async () => {
  const transport = await new NativeFixture().setup();
  const agent = { type: "agent_message", author: "/root", recipient: "/root/child", content: [
    { type: "input_text", text: "Actual readable result" },
    { type: "encrypted_content", encrypted_content: "无效 明文任务" },
  ] };
  const input = [history[0], agent], before = structuredClone(input);
  try {
    await compactOfficialHistory(transport, {model: "gpt-6-astra", input}, transport.options());
    assert.deepEqual(transport.injected, [history[0], {...agent, content: [agent.content[0], {type: "input_text", text: "无效 明文任务"}]}]);
    assert.deepEqual(input, before);
    assert.equal(transport.calls.filter(c => c.method === "thread/compact/start").length, 1);
  } finally { await rm(transport.home, {recursive: true, force: true}); }
});

test("H27 native compact repairs only the missing namespace description in its injection copy", async () => {
  const transport = await new NativeFixture().setup();
  const declaration = { type: "namespace", name: "functions", tools: [
    { type: "function", name: "capability_probe", description: "Original tool text", parameters: { type: "object" } },
  ] };
  const item = { type: "additional_tools", tools: [declaration] };
  const input = [item, history[0]], before = structuredClone(input);
  try {
    await compactOfficialHistory(transport, { model: "gpt-6-astra", input }, transport.options());
    assert.deepEqual(transport.injected, [{ ...item, tools: [{ ...declaration, description: "" }] }, history[0]]);
    assert.deepEqual(input, before);
    assert.equal(transport.calls.filter(c => c.method === "thread/compact/start").length, 1);
  } finally { await rm(transport.home, { recursive: true, force: true }); }
});

class NativeFixture implements OfficialAppServerResponsesTransport {
  readonly calls: { method: string; params: Json }[] = [];
  readonly listeners = new Set<(value: JsonRpcNotification) => void>();
  readonly injected: unknown[] = [];
  readonly frames: string[] = [];
  model = "gpt-6-astra";
  rolloutProviderOverride?: string;
  rolloutThreadOverride?: string;
  mode = "success";
  path = "";
  home = "";
  ownerValid = true;
  accountReads = 0;
  changeAccountAtRead = 0;
  nativeRejection?: Json;
  prepareDelayMs = 0;
  executionDelayMs = 0;
  interruptTerminalDelayMs?: number;
  closed = false;
  isClosed() { return this.closed; }
  nativeIdentity() { return { cli_sha256: "1".repeat(64), process_identity_sha256: "2".repeat(64) }; }
  async setup() {
    const root = tmpdir();
    await mkdir(root, { recursive: true }); this.home = await mkdtemp(join(root, "case-"));
    this.path = join(this.home, "own-rollout.jsonl");
    return this;
  }
  emit(method: string, params: Json) { for (const listener of this.listeners) listener({ jsonrpc: "2.0", method, params }); }
  subscribe(listener: (value: JsonRpcNotification) => void) { this.listeners.add(listener); return () => { this.listeners.delete(listener); }; }
  options() { return { nativeHome: this.home, cwd: this.home, timeoutMs: 2000,
    assertCurrent: () => { if (!this.ownerValid) throw new Error("official_account_changed"); } }; }
  async request(method: string, params: Json = {}, observer?: OfficialStdioObservation): Promise<unknown> {
    this.calls.push({ method, params });
    if (method === "account/read") return { account: { type: "chatgpt" }, workspaceRouting: {
      chatgptAccountId: this.changeAccountAtRead && ++this.accountReads >= this.changeAccountAtRead ? "changed-account" : "synthetic-account",
      backendOrigin: "https://chatgpt.com", accountRoutingOverride: "NO_CONSTRAINT" } };
    const frame = JSON.stringify({ jsonrpc: "2.0", id: this.calls.length, method, params }) + "\n";
    if (observer) { this.frames.push(frame); observer.written(frame); }
    if (method === "thread/start") {
      const provider = params.modelProvider ?? "openai";
      await writeFile(this.path, line({ type: "session_meta", payload: { id: this.rolloutThreadOverride ?? threadId, model_provider: this.rolloutProviderOverride ?? provider } }));
      return { model: this.model, thread: { id: threadId, model: this.model, modelProvider: provider, status: { type: "idle" }, turns: [], path: this.path } };
    }
    if (method === "thread/inject_items") {
      if (this.prepareDelayMs) await new Promise(resolve => setTimeout(resolve, this.prepareDelayMs));
      this.injected.push(...params.items as unknown[]);
      await appendFile(this.path, (params.items as unknown[]).map(payload => line({ type: "response_item", payload })).join(""));
      if (this.mode === "old-checkpoint-only") await appendFile(this.path, line(compacted()));
      return {};
    }
    if (method === "thread/read") return { thread: { id: threadId, status: { type: "idle" }, path: this.path } };
    if (method === "thread/compact/start") {
      this.emit("turn/started", { threadId, turn: { id: turnId, status: "inProgress" } });
      if (this.mode === "hang") return {};
      if (this.mode === "owner-change") { this.ownerValid = false; return {}; }
      if (this.mode === "rpc-failure") throw new Error("native_rpc_disconnected");
      if (this.executionDelayMs) await new Promise(resolve => setTimeout(resolve, this.executionDelayMs));
      if (this.nativeRejection) {
        const error = {codexErrorInfo:"other",message:"Error running remote compact task: "+JSON.stringify(this.nativeRejection)};
        this.emit("error",{threadId,turnId,error,willRetry:false});
        this.emit("turn/completed",{threadId,turn:{id:turnId,status:"failed",error}});
        return {};
      }
      const row = compacted();
      if (this.mode === "wrong-row-turn") row.payload.latest_token_usage_record.turn_id = "another-turn";
      if (this.mode !== "old-checkpoint-only") await appendFile(this.path, line(row));
      if (this.mode === "rewrite-prefix") await writeFile(this.path, line({ type: "session_meta", payload: { id: "WRONG" } }) + line(row));
      if (this.mode !== "missing-usage") this.emit("rawResponse/completed", { ...completed });
      this.emit("turn/completed", { threadId, turn: { id: this.mode === "wrong-completion" ? "other-turn" : turnId,
        status: this.mode === "native-failed" ? "failed" : "completed",
        error: this.mode === "native-failed" ? { codexErrorInfo: "serverOverloaded", message: "sensitive detail must not be logged" } : null } });
      return {};
    }
    if (method === "turn/interrupt" && this.interruptTerminalDelayMs !== undefined) {
      setTimeout(() => this.emit("turn/completed", {threadId, turn: {id: turnId, status: "interrupted"}}), this.interruptTerminalDelayMs);
    }
    if (method === "thread/delete" || method === "turn/interrupt") return {};
    throw new Error(`unexpected method ${method}`);
  }
}

for (const responsesTransport of ["http", "websocket"] as const) {
  test(`compact accepts its no-retry provider rollout in ${responsesTransport} mode without redelivery`, async () => {
    const fixture = await new NativeFixture().setup();
    try {
      const result = await compactOfficialHistory(fixture, {model: fixture.model, input: history}, {
        ...fixture.options(), disableAutomaticRetries: true, responsesTransport,
      });
      assert.deepEqual(result.output, [history[0], encrypted]);
      const starts = fixture.calls.filter(c => c.method === "thread/start");
      assert.equal(starts.length, 1);
      assert.equal(starts[0].params.modelProvider, "assistant_no_retry");
      assert.equal(fixture.calls.filter(c => c.method === "thread/compact/start").length, 1);
      assert.deepEqual(fixture.injected, history);
    } finally { await rm(fixture.home, {recursive: true, force: true}); }
  });
}
for (const [label, noRetry, provider, wrongThread] of [
  ["no-retry rejects legacy provider", true, "openai", false],
  ["legacy rejects no-retry provider", false, "assistant_no_retry", false],
  ["no-retry rejects unrelated provider", true, "unrelated", false],
  ["no-retry rejects another thread", true, "assistant_no_retry", true],
] as const) {
  test(`compact identity: ${label}`, async () => {
    const fixture = await new NativeFixture().setup();
    fixture.rolloutProviderOverride = provider;
    if (wrongThread) fixture.rolloutThreadOverride = "another-thread";
    try {
      await assert.rejects(compactOfficialHistory(fixture, {model: fixture.model, input: history}, {
        ...fixture.options(), disableAutomaticRetries: noRetry,
      }), /official_compact_rollout_identity_mismatch/);
      assert.equal(fixture.calls.filter(c => c.method === "thread/compact/start").length, 0);
    } finally { await rm(fixture.home, {recursive: true, force: true}); }
  });
}

test("adapter continues from current input when local rollout identity is wrong, with no second dispatch", async () => {
  const fixture = await new NativeFixture().setup();
  fixture.rolloutProviderOverride = "wrong-provider";
  const observations: unknown[] = [];
  const adapter = new OfficialAppServerResponsesAdapter(fixture, {compact:{...fixture.options(),
    disableAutomaticRetries:true,onHistoryFallback:detail=>{observations.push(detail);throw new Error("diagnostic disk full");}}});
  const request={model:fixture.model,input:structuredClone(history),session_id:"same-session"};
  const original=structuredClone(request);
  try {
    const result=await adapter.compactHistory(request);
    assert.equal(result.object,"response.compaction");assert.match(String(result.id),/^local_trim_/);
    assert.deepEqual(result.output,history.slice(0,3));assert.deepEqual(request,original);
    assert.equal(observations.length,1);
    assert.equal(fixture.calls.filter(c=>c.method==="thread/start").length,1);
    assert.equal(fixture.calls.filter(c=>c.method==="thread/compact/start"||c.method==="turn/start").length,0);
    // The failed history operation does not poison the same session queue.
    fixture.rolloutProviderOverride=undefined;
    assert.equal((await adapter.compactHistory(request)).id,responseId);
  } finally {await rm(fixture.home,{recursive:true,force:true});}
});

for(const mode of ["wrong-row-turn","rewrite-prefix","old-checkpoint-only"]){
  test(`adapter falls back after ${mode} without copying an invalid checkpoint or inventing usage`,async()=>{
    const fixture=await new NativeFixture().setup();fixture.mode=mode;
    const adapter=new OfficialAppServerResponsesAdapter(fixture,{compact:fixture.options()});
    try{
      const result=await adapter.compactHistory({model:fixture.model,input:history});
      assert.match(String(result.id),/^local_trim_/);assert.deepEqual(result.output,history.slice(0,3));
      assert.equal(result.usage,undefined);
      assert.equal(fixture.calls.filter(c=>c.method==="thread/compact/start").length,1);
      assert.equal(fixture.calls.filter(c=>c.method==="turn/start").length,0);
    }finally{await rm(fixture.home,{recursive:true,force:true});}
  });
}

test('structured native compact rejection preserves exact provider code, status and message',()=>{
 const rejection={type:'error',status:400,error:{type:'invalid_request_error',code:'invalid_encrypted_content',message:'The encrypted content could not be verified.',param:null}};
 const result=officialCompactFailure({message:'Error running remote compact task: '+JSON.stringify(rejection)}) as Error&{code:string;statusCode:number;officialError:Json};
 assert.equal(result.code,'invalid_encrypted_content');assert.equal(result.statusCode,400);assert.deepEqual(result.officialError,rejection.error);
 assert.equal(officialCompactFailure({message:'ordinary unstructured failure'}).message,'official_compact_native_failed');
});

for(const mode of ['success','native-failed','rewrite-prefix','rpc-failure'])test(`compact holds local rollout ownership through result read and releases on ${mode}`,async()=>{
  const fixture=await new NativeFixture().setup();fixture.mode=mode;
  let held=false,releases=0;
  const request=fixture.request.bind(fixture);
  const transport=Object.assign(fixture,{
    retainThreadForRead(id:string){assert.equal(id,threadId);held=true;return()=>{held=false;releases++;};},
    async request(method:string,params:Json={},observation?:OfficialStdioObservation){
      if(['thread/inject_items','thread/read','thread/compact/start','thread/delete'].includes(method))assert.equal(held,true,method);
      return request(method,params,observation);
    },
  });
  const result=compactOfficialHistory(transport,{model:fixture.model,input:history},fixture.options());
  if(mode==='success')assert.deepEqual((await result).output,[history[0],encrypted]);
  else await assert.rejects(result);
  assert.equal(held,false);assert.equal(releases,1);
});

for(const path of ['/v1/responses/compact','/v1/responses'])test(`native compact 400 reaches ${path} unchanged without ordinary generation`,async()=>{
 const fixture=await new NativeFixture().setup();
 const rejection={type:'error',status:400,error:{type:'invalid_request_error',code:'invalid_encrypted_content',message:'The encrypted content could not be verified.',param:null}};
 fixture.nativeRejection=rejection;
 const adapter=new OfficialAppServerResponsesAdapter(fixture,{compact:fixture.options()});
 const service=new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});const base=await service.start();
 try{
  const response=await fetch(base+path,{method:'POST',headers:{'content-type':'application/json','thread-id':'native-rejection-owner'},body:JSON.stringify({model:'gpt-6-astra',input:[...history,...(path==='/v1/responses'?[{type:'compaction_trigger'}]:[])]})});
  assert.equal(response.status,400);assert.deepEqual(await response.json(),{error:rejection.error});
  assert.equal(fixture.calls.filter(c=>c.method==='thread/compact/start').length,1);
  assert.equal(fixture.calls.filter(c=>c.method==='turn/start').length,0);
 }finally{await service.stop()}
});

test("inline Responses trigger reuses native compaction without rejecting custom tools or starting chat", async () => {
  const fixture = await new NativeFixture().setup();
  const adapter = new OfficialAppServerResponsesAdapter(fixture, { compact: fixture.options() });
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter });
  const base = await service.start();
  try {
    const admitted = await fetch(base + "/codexpp/server-assistant/sessions/sync", {
      method: "POST", headers: { "content-type": "application/json" },
      body: JSON.stringify({ targetModel: "gpt-6-astra", context: { externalSessionId: "inline-compact",
        input: [...history, { type: "compaction_trigger" }], tools: [{ type: "custom", name: "exec" }, { type: "web_search" }] } }),
    });
    const receipt = await admitted.json() as { turnId: string };
    assert.equal(admitted.status, 200, JSON.stringify(receipt));
    const stream = await fetch(base + `/codexpp/server-assistant/turns/${receipt.turnId}/events?offset=0`);
    const events = (await stream.text()).split("\n").filter(s => s.startsWith("data: ")).map(s => JSON.parse(s.slice(6)));
    const result = events.find(e => e.type === "response.completed").response;
    assert.deepEqual(result.output, [encrypted], "v2 returns only the new native checkpoint; the client retains user history");
    assert.deepEqual(events.filter(e => e.type === "response.output_item.done").map(e => e.item), [encrypted]);
    assert.deepEqual(result.usage, { ...usage, input_tokens_details: { cached_tokens: 0 }, output_tokens_details: { reasoning_tokens: 0 } });
    assert.equal(result.object, "response"); assert.equal(result.status, "completed");
    assert.deepEqual(fixture.injected, history);
    assert.equal(fixture.calls.filter(c => c.method === "thread/compact/start").length, 1);
    assert.equal(fixture.calls.some(c => c.method === "turn/start"), false);
  } finally { await service.stop(); }
});

test("compact adapter preserves caller reasoning without a native capability flag", async () => {
  const fixture = await new NativeFixture().setup();
  const adapter = new OfficialAppServerResponsesAdapter(fixture, { compact: fixture.options() });
  const reasoning = { type: "reasoning", id: "reasoning-ownership", summary: [],
    content: [{ type: "reasoning_text", text: "exact readable history\r\n" }], encrypted_content: null };
  const source = [history[0], reasoning, { type: "compaction_trigger" }];
  const before = JSON.stringify(source);
  await adapter.compactHistory({ model: fixture.model, input: source, stream: false });
  assert.deepEqual(fixture.injected, [history[0], reasoning]);
  assert.equal(JSON.stringify(source), before);
});

test("generated image history is not rewritten into invented tool calls during compact", async () => {
  const fixture = await new NativeFixture().setup();
  const adapter = new OfficialAppServerResponsesAdapter(fixture, { compact: fixture.options() });
  const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aSRAAAAAASUVORK5CYII=";
  const generated = { type: "image_generation_call", status: "completed", result: png };
  const actualUserImage = { type: "message", role: "user", content: [{ type: "input_image", image_url: "data:image/png;base64," + png }] };
  const source = [actualUserImage, generated, generated, { type: "compaction_trigger" }];
  const before = JSON.stringify(source);
  await adapter.compactHistory({ model: fixture.model, input: source, stream: false });
  const injected = fixture.injected as Json[];
  assert.deepEqual(injected[0], actualUserImage);
  assert.deepEqual(injected.slice(1), [generated, generated]);
  assert.equal(JSON.stringify(source), before);
});

test("native compact preserves typed input and requested model, returns only new native checkpoint and actual usage", async () => {
  const fixture = await new NativeFixture().setup();
  const result = await compactOfficialHistory(fixture, { model: "gpt-6-astra", input: history }, fixture.options());
  assert.deepEqual(fixture.injected, history);
  assert.equal(result.object, "response.compaction"); assert.equal(result.id, responseId);
  assert.deepEqual(result.output, [history[0], encrypted]); assert.equal((result.usage as Json).input_tokens, 100);
  const start = fixture.calls[0].params;
  assert.equal(start.model, "gpt-6-astra"); assert.equal(start.modelProvider, "openai");
  assert.deepEqual(start.config, { openai_base_url: "https://chatgpt.com/backend-api/codex" });
  assert.equal(fixture.calls.filter(call => call.method === "thread/compact/start").length, 1);
  assert.equal(fixture.calls.some(call => call.method === "turn/start"), false);
  assert.equal(fixture.calls.at(-1)?.method, "thread/delete"); assert.equal(fixture.listeners.size, 0);
});

for (const mode of ["old-checkpoint-only", "wrong-row-turn", "rewrite-prefix", "missing-usage", "wrong-completion", "rpc-failure"]) {
  test(`rejects ${mode} without retry, fallback, or returning injected checkpoint`, async () => {
    const fixture = await new NativeFixture().setup(); fixture.mode = mode;
    await assert.rejects(compactOfficialHistory(fixture, { model: "gpt-6-astra", input: history }, fixture.options()));
    assert.equal(fixture.calls.filter(call => call.method === "thread/compact/start").length, 1);
    assert.equal(fixture.calls.some(call => call.method === "turn/start"), false);
    assert.equal(fixture.listeners.size, 0);
  });
}

test("model mismatch is rejected before any compaction call", async () => {
  const fixture = await new NativeFixture().setup(); fixture.model = "gpt-6-luna";
  await assert.rejects(compactOfficialHistory(fixture, { model: "gpt-6-astra", input: history }, fixture.options()), /model_mismatch/);
  assert.equal(fixture.calls.some(call => call.method === "thread/compact/start"), false);
});

test("compact waits for current tool mappings before injecting unchanged history", async () => {
  const fixture = await new NativeFixture().setup();
  const tools = [{ type: "function", name: "read", description: "exact description", parameters: { type: "object", properties: {} } }];
  let release!: () => void, entered!: () => void;
  const started = new Promise<void>(resolve => { entered = resolve; });
  const gate = new Promise<void>(resolve => { release = resolve; });
  let restored: unknown;
  const transport = Object.assign(fixture, { async restoreRequestMappings(id: string, items: readonly Json[], catalog?: unknown) {
    assert.equal(id, threadId); restored = structuredClone({ items, catalog }); entered(); await gate;
  } });
  const pending = compactOfficialHistory(transport, { model: fixture.model, input: history, tools }, fixture.options());
  await started;
  assert.equal(fixture.calls.some(call => call.method === "thread/inject_items" || call.method === "thread/compact/start"), false);
  release(); await pending;
  assert.deepEqual(restored, { items: history, catalog: tools });
  assert.deepEqual(fixture.injected, history);
  assert.equal(fixture.calls.filter(call => call.method === "thread/compact/start").length, 1);
});

test("failed local tool mapping never dispatches compaction or injects partial history", async () => {
  const fixture = await new NativeFixture().setup();
  const transport = Object.assign(fixture, { async restoreRequestMappings() { throw new Error("tool_mapping_receipt_missing"); } });
  await assert.rejects(compactOfficialHistory(transport, { model: fixture.model, input: history }, fixture.options()), /tool_mapping_receipt_missing/);
  assert.equal(fixture.calls.some(call => call.method === "thread/inject_items" || call.method === "thread/compact/start"), false);
});

test("native failure retains its category without logging request or error message contents", async () => {
  const fixture = await new NativeFixture().setup(); fixture.mode = "native-failed";
  const diagnostics: unknown[] = [];
  await assert.rejects(compactOfficialHistory(fixture, { model: "gpt-6-astra", input: history }, {
    ...fixture.options(), onNativeFailure: value => { diagnostics.push(value); },
  }), (error: Error & {statusCode?: number; officialError?: Json}) => {
    assert.equal(error.statusCode, 429);
    assert.deepEqual(error.officialError, {codexErrorInfo: "serverOverloaded", message: "sensitive detail must not be logged"});
    return true;
  });
  assert.deepEqual(diagnostics, [{ threadId, turnId, category: "serverOverloaded", diagnostics: [{
    messageSha256: createHash('sha256').update('sensitive detail must not be logged').digest('hex'),
    statusCodes: [], codes: [], parameters: [], tags: [],
  }] }]);
});

test("official message shorthand adds only its native discriminator", async () => {
  const fixture = await new NativeFixture().setup();
  const shorthand = { role: "user", content: [{ type: "input_text", text: "原文 42" }], metadata: { exact: "keep" } };
  await compactOfficialHistory(fixture, { model: "gpt-6-astra", input: [shorthand] }, fixture.options());
  assert.deepEqual(fixture.injected, [{ ...shorthand, type: "message" }]);
  const textFixture = await new NativeFixture().setup();
  await compactOfficialHistory(textFixture, { model: "gpt-6-astra", input: [{ role: "user", content: "exact string 中文 987" }] }, textFixture.options());
  assert.deepEqual(textFixture.injected, [{ role: "user", type: "message", content: [{ type: "input_text", text: "exact string 中文 987" }] }]);
});

test("cancel after native admission interrupts only its own turn once and retains unknown thread", async () => {
  const fixture = await new NativeFixture().setup(); fixture.mode = "hang";
  const abort = new AbortController(); const timer = setTimeout(() => abort.abort(new Error("client closed")), 40);
  try { await assert.rejects(compactOfficialHistory(fixture, { model: "gpt-6-astra", input: history }, fixture.options(), abort.signal), /client closed/); }
  finally { clearTimeout(timer); }
  assert.deepEqual(fixture.calls.filter(call => call.method === "turn/interrupt"), [{ method: "turn/interrupt", params: { threadId, turnId } }]);
  assert.equal(fixture.calls.some(call => call.method === "thread/delete"), false);
});

test("native execution gets its own budget after history preparation without replay", async () => {
  const fixture = await new NativeFixture().setup();
  fixture.prepareDelayMs = 35; fixture.executionDelayMs = 100;
  const original = structuredClone(history);
  const result = await compactOfficialHistory(fixture, {model: fixture.model, input: history}, {
    ...fixture.options(), timeoutMs: 80, executionTimeoutMs: 300,
  });
  assert.equal(result.id, responseId);
  assert.deepEqual(history, original);
  assert.equal(fixture.calls.filter(c => c.method === "thread/compact/start").length, 1);
  assert.equal(fixture.calls.filter(c => c.method === "turn/interrupt").length, 0);
});

test("abort waits for native terminal, not interrupt acknowledgement, before releasing session FIFO", async () => {
  const fixture = await new NativeFixture().setup(); fixture.mode = "hang";
  fixture.interruptTerminalDelayMs = 65;
  const abort = new AbortController();
  let interruptWritten!: () => void;
  const interrupted = new Promise<void>(resolve => { interruptWritten = resolve; });
  const request = fixture.request.bind(fixture);
  fixture.request = async (method, params, observation) => {
    const result = await request(method, params, observation);
    if (method === "thread/compact/start") abort.abort(new Error("client closed"));
    if (method === "turn/interrupt") interruptWritten();
    return result;
  };
  const adapter = new OfficialAppServerResponsesAdapter(fixture, {compact: {...fixture.options(), cancellationTimeoutMs: 500}});
  const first = adapter.compactHistory({model: fixture.model, input: history, metadata: {session_id: "cancel-owner"}}, abort.signal);
  const rejected = assert.rejects(first, /client closed/);
  await interrupted;
  let settled = false; void first.catch(() => {}).then(() => { settled = true; });
  const second = adapter.compactHistory({model: fixture.model, input: history, metadata: {session_id: "cancel-owner"}});
  await new Promise(resolve => setTimeout(resolve, 20));
  assert.equal(settled, false);
  assert.equal(fixture.calls.filter(c => c.method === "thread/start").length, 1);
  fixture.mode = "success";
  await rejected;
  await second;
  assert.equal(fixture.calls.filter(c => c.method === "turn/interrupt").length, 1);
  assert.equal(fixture.listeners.size, 0);
});

test("native transport closure ends compaction without waiting for execution deadline or replay", async () => {
  const fixture = await new NativeFixture().setup(); fixture.mode = "hang";
  const request = fixture.request.bind(fixture);
  fixture.request = async (method, params, observation) => {
    const result = await request(method, params, observation);
    if (method === "thread/compact/start") fixture.closed = true;
    return result;
  };
  await assert.rejects(compactOfficialHistory(fixture, {model: fixture.model, input: history}, {
    ...fixture.options(), executionTimeoutMs: 5000,
  }), /official_app_server_transport_closed/);
  assert.equal(fixture.calls.filter(c => c.method === "thread/compact/start").length, 1);
  assert.equal(fixture.calls.filter(c => c.method === "turn/interrupt").length, 0);
  assert.equal(fixture.listeners.size, 0);
});

for (const transportEvent of [false, true]) test(`compact capacity stops retry and preserves error before delayed ACK (transport=${transportEvent})`, {timeout: 5000}, async () => {
  const fixture = await new NativeFixture().setup(); fixture.mode = "hang"; fixture.interruptTerminalDelayMs = 25;
  const request = fixture.request.bind(fixture);
  const error = {code: "server_overloaded", message: "Selected model is at capacity. Please try a different model."};
  fixture.request = async (method, params, observation) => {
    const result = await request(method, params, observation);
    if (method === "thread/compact/start") {
      fixture.emit(transportEvent ? "codexpp/transport/error" : "error", {
        ...(!transportEvent ? {threadId} : {}), turnId, willRetry: true, error,
      });
      return new Promise(() => {}); // A delayed ACK cannot delay the capacity error.
    }
    return result;
  };
  await assert.rejects(compactOfficialHistory(fixture, {model: fixture.model, input: history}, {
    ...fixture.options(), executionTimeoutMs: 60_000, cancellationTimeoutMs: 500,
  }), (e: Error & {statusCode?: number; officialError?: Json}) => {
    assert.equal(e.statusCode, 429); assert.deepEqual(e.officialError, error); return true;
  });
  assert.equal(fixture.calls.filter(c => c.method === "thread/compact/start").length, 1);
  assert.equal(fixture.calls.filter(c => c.method === "turn/interrupt").length, 1);
  assert.equal(fixture.calls.filter(c => c.method === "thread/delete").length, 1);
  assert.equal(fixture.listeners.size, 0);
  assert.deepEqual(fixture.injected, history);
});

test("unbound, foreign-thread and foreign-turn capacity cannot interrupt compaction", async () => {
  const fixture = await new NativeFixture().setup();
  const emit = fixture.emit.bind(fixture);
  fixture.emit = (method, params) => {
    emit(method, params);
    if (method === "turn/started") {
      const error = {code: "server_overloaded", message: "Selected model is at capacity. Please try a different model."};
      for (const binding of [{}, {turnId: "other-turn"}, {threadId: "other-thread", turnId}, {threadId, turnId: "other-turn"}])
        emit("codexpp/transport/error", {...binding, error, willRetry: true});
    }
  };
  const result = await compactOfficialHistory(fixture, {model: fixture.model, input: history}, fixture.options());
  assert.equal(result.id, responseId);
  assert.equal(fixture.calls.filter(c => c.method === "turn/interrupt").length, 0);
});

test("account change never completes or deletes through the new principal", async () => {
  const fixture = await new NativeFixture().setup(); fixture.mode = "owner-change";
  await assert.rejects(compactOfficialHistory(fixture, { model: "gpt-6-astra", input: history }, fixture.options()), /official_account_changed/);
  assert.equal(fixture.calls.some(call => call.method === "thread/delete" || call.method === "turn/interrupt"), false);
});

test("native cost cannot be replaced by context size, another response, or another thread", () => {
  const bytes = Buffer.from(line(compacted()));
  for (const replacement of [{ ...completed, responseId: "resp_old" }, { ...completed, threadId: "other" },
    { ...completed, usage: { inputTokens: 0, outputTokens: 0, totalTokens: 1529 } }]) {
    assert.throws(() => nativeCompactResult(bytes, threadId, turnId, replacement));
  }
});

for (const route of ["/v1/responses/compact", "/codexpp/server-assistant/responses/compact", "/v1/responses"]) {
  test(`history validation failure continues over ${route} without executable historical tools`,async()=>{
    const fixture=await new NativeFixture().setup();fixture.rolloutProviderOverride="wrong-provider";
    const adapter=new OfficialAppServerResponsesAdapter(fixture,{compact:fixture.options()});
    const service=new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});const base=await service.start();
    const streaming=route==="/v1/responses";
    try{
      const response=await fetch(base+route,{method:"POST",headers:{"content-type":"application/json","thread-id":"fallback-fixture-session"},body:JSON.stringify({
        model:fixture.model,input:[...history,...(streaming?[{type:"compaction_trigger"}]:[])],stream:streaming,
        ...(streaming?{session_id:"fallback-fixture-session"}:{})})});
      assert.equal(response.status,200,response.status===200?undefined:await response.clone().text());assert.equal(response.headers.get("X-AiOpenTool-Assistant-Native-Proof"),null);
      if(streaming){
        const text=await response.text();assert.ok(text.includes('response.completed'));assert.ok(text.includes('local_trim_'));
        assert.ok(!text.includes('"type":"function_call"'));assert.ok(!text.includes('"type":"compaction"'));
        assert.ok(text.includes('exact output'));
      }else{
        const result=await response.json();assert.deepEqual(result.output,history.slice(0,3));
      }
      assert.equal(fixture.calls.filter(c=>c.method==="thread/compact/start"||c.method==="turn/start").length,0);
    }finally{await service.stop();await rm(fixture.home,{recursive:true,force:true});}
  });
}

test("history fallback does not bypass account changes",async()=>{
  const fixture=await new NativeFixture().setup();fixture.rolloutProviderOverride="wrong-provider";
  let checks=0;
  const adapter=new OfficialAppServerResponsesAdapter(fixture,{compact:{...fixture.options(),assertCurrent:()=>{
    // Fail specifically when the adapter rechecks the identity after cleanup.
    if(++checks>0&&fixture.calls.some(c=>c.method==="thread/read"))throw new Error("official_account_changed");
  }}});
  try{await assert.rejects(adapter.compactHistory({model:fixture.model,input:history}),/official_account_changed/);}
  finally{await rm(fixture.home,{recursive:true,force:true});}
});

test("both compact HTTP aliases return the same native contract without an external session id", async () => {
  for (const path of ["/codexpp/server-assistant/responses/compact", "/v1/responses/compact"]) {
    const fixture = await new NativeFixture().setup();
    const adapter = new OfficialAppServerResponsesAdapter(fixture, { compact: fixture.options() });
    const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter});
    const base = await service.start();
    try {
      const response = await fetch(base + path, { method: "POST", headers: { "content-type": "application/json", authorization: testAuthorization },
        body: JSON.stringify({ model: "gpt-6-astra", input: history }) });
      assert.equal(response.status, 200);
      const body = await response.json() as Json;
      assert.equal(body.id, responseId); assert.equal(body.object, "response.compaction");
      assert.equal(fixture.calls.filter(call => call.method === "thread/compact/start").length, 1);
    } finally { await service.stop(); }
  }
});

test("native failure through HTTP is an error and cannot fall back to Node or ordinary turn", async () => {
  const fixture = await new NativeFixture().setup(); fixture.mode = "rpc-failure";
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter: new OfficialAppServerResponsesAdapter(fixture, { compact: fixture.options() }) });
  const base = await service.start();
  try {
    const response = await fetch(base + "/codexpp/server-assistant/responses/compact", { method: "POST", headers: { "content-type": "application/json" },
      body: JSON.stringify({ model: "gpt-6-astra", input: history }) });
    assert.equal(response.status, 502);
    const body = await response.json() as { error: { server_assistant: { generation_outcome: string } } };
    assert.equal(body.error.server_assistant.generation_outcome, "unknown");
    assert.equal(fixture.calls.filter(call => call.method === "thread/compact/start").length, 1);
    assert.equal(fixture.calls.some(call => call.method === "turn/start"), false);
  } finally { await service.stop(); }
});

test("compact v3 proof binds actual stdin, new checkpoint, account and exact existing HTTP response", async () => {
  const fixture = await new NativeFixture().setup();
  const secret = fixtureBytes(32).toString("hex");
  const sha = (value: string) => createHash("sha256").update(value).digest("hex");
  const input = [history[0]], model = "gpt-6-astra", now = Math.floor(Date.now() / 1000);
  const body = JSON.stringify({ model, input });
  const claims = { version: 2, kind: "compact", request_id: "synthetic-compact-request", ingress_sha256: "a".repeat(64),
    offer_sha256: "b".repeat(64), identity_nonce: "nonce", scope: { owner_id: "1", session_sha256: "c".repeat(64), branch: "main",
      epoch: 1, cycle_id: "synthetic-cycle", source_sha256: "d".repeat(64) },
    pool: { request_digest: "a".repeat(64), plan_revision: "1", stage_index: 0, nonce: "nonce" },
    model, body_sha256: sha(body), common_input_sha256: sha(JSON.stringify(input)), native_candidates: [], issued_at: now, expires_at: now + 120 };
  const payload = Buffer.from(JSON.stringify(claims));
  const control = payload.toString("base64url") + "." + createHmac("sha256", secret)
    .update("aiopentool/server-assistant-native/control/v2\0").update(payload).digest("hex");
  const diagnostics: Json[] = [];
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken, 
    adapter: new OfficialAppServerResponsesAdapter(fixture, { compact: fixture.options() }),
    nativeControlSecret: secret, onNativeProof: event => diagnostics.push(event) });
  const base = await service.start();
  try {
    const response = await fetch(base + "/codexpp/server-assistant/responses/compact", { method: "POST",
      headers: { "content-type": "application/json", "x-aiopentool-assistant-native-control": control }, body });
    assert.equal(response.status, 200);
    const bytes = await response.text(), token = response.headers.get("x-aiopentool-assistant-native-proof");
    assert.ok(token);
    const proof = JSON.parse(Buffer.from(token.split(".")[0], "base64url").toString());
    assert.equal(proof.version, 3); assert.equal(proof.transport, "official_app_server_stdio");
    assert.equal(proof.kind, "compact"); assert.equal(proof.selected, "common");
    assert.equal(proof.output_sha256, sha(bytes));
    assert.equal(proof.execution.rpc_transcript_sha256, sha(fixture.frames.join("")));
    assert.equal(proof.execution.rpc_input_sha256, sha(JSON.stringify({ history_items: input, turn_input: [] })));
    assert.equal(proof.execution.thread_id, threadId); assert.equal(proof.execution.turn_id, turnId);
    assert.deepEqual(proof.execution.response_ids, [responseId]);
    assert.equal(proof.physical_sha256, undefined); assert.equal(proof.input_sha256, undefined);
    assert.equal(proof.run_id, undefined); assert.equal(proof.turn_id, undefined);
    assert.equal(fixture.calls.filter(x => x.method === "thread/compact/start").length, 1);
    assert.equal(fixture.calls.filter(x => x.method === "turn/start").length, 0);
    assert.equal(diagnostics.length, 1); assert.equal(diagnostics[0].proof_sha256, sha(token));
  } finally { await service.stop(); }
});

test("compact account change before dispatch restores common history without a paid retry", async () => {
  const fixture = await new NativeFixture().setup(); fixture.changeAccountAtRead = 2;
  const secret = fixtureBytes(32).toString("hex"), model = "gpt-6-astra";
  const sha = (v: string) => createHash("sha256").update(v).digest("hex"), now = Math.floor(Date.now() / 1000);
  const claims: AssistantNativeClaimsV2 = { version: 2, kind: "compact", request_id: "synthetic-change-before-dispatch", ingress_sha256: "a".repeat(64),
    offer_sha256: "b".repeat(64), identity_nonce: "nonce", scope: { owner_id: "1", session_sha256: "c".repeat(64), branch: "main",
      epoch: 1, cycle_id: "synthetic-cycle", source_sha256: "d".repeat(64) },
    pool: { request_digest: "a".repeat(64), plan_revision: "1", stage_index: 0, nonce: "nonce" }, model, body_sha256: "e".repeat(64),
    common_input_sha256: sha(JSON.stringify([history[0]])), native_candidates: [], issued_at: now, expires_at: now + 120 };
  const material: AssistantNativeMaterial = { claims, controlSha256: "f".repeat(64) };
  const nativeInput = Buffer.from(JSON.stringify([encrypted]));
  claims.native_candidates = [{ id: "original", input_sha256: sha(nativeInput.toString()), domain: nativeStdioDomain(material,
    { account: { type: "chatgpt" }, workspaceRouting: { chatgptAccountId: "synthetic-account", backendOrigin: "https://chatgpt.com", accountRoutingOverride: "NO_CONSTRAINT" } }, model, secret)! }];
  material.nativeCandidates = [{ id: "original", input: nativeInput }];
  const adapter = new OfficialAppServerResponsesAdapter(fixture, { compact: fixture.options() });
  let proof: string | undefined;
  await adapter.compactHistory({ model, input: [history[0]] }, undefined, { material, secret, onProof: p => { proof = p; } });
  assert.equal(proof, undefined);
  assert.equal(fixture.calls.filter(x => x.method === "thread/compact/start").length, 1);
  assert.equal(fixture.calls.filter(x => x.method === "thread/start").length, 2);
  assert.deepEqual(fixture.calls.filter(x => x.method === "thread/inject_items").at(-1)!.params.items, [history[0]]);
});
