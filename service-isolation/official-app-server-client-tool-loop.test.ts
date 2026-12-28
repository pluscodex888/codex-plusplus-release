import { testToken, testAuthorization, authenticatedFetch as fetch } from "./test-http-auth.js";
import test from "node:test";
import assert from "node:assert/strict";
import { OfficialAppServerResponsesAdapter, buildOfficialAppServerPlan, type OfficialAppServerAdapterTurn, type OfficialAppServerResponsesTransport } from "./official-app-server-responses-adapter.js";
import type { JsonRpcNotification, JsonRpcServerRequest } from "./official-app-server-http-bridge.js";
import { OfficialAppServerResponsesHttpService } from "./official-app-server-responses-http-service.js";

type Json = Record<string, any>;
class Transport implements OfficialAppServerResponsesTransport {
  calls: Array<{method: string; params: Json}> = [];
  replies: Array<{id: string | number; result: unknown}> = [];
  usageSequence = 0;
  listeners = new Set<(n: JsonRpcNotification) => void>();
  requests = new Set<(n: JsonRpcServerRequest) => void>();
  async request(method: string, params: Json = {}): Promise<unknown> {
    this.calls.push({method, params});
    if (method === "thread/start") return {thread: {id: "thread-loop"}};
    if (method === "turn/start") return {turn: {id: "turn-loop"}};
    return {};
  }
  subscribe(l: (n: JsonRpcNotification) => void) { this.listeners.add(l); return () => { this.listeners.delete(l); }; }
  subscribeServerRequest(l: (n: JsonRpcServerRequest) => void) { this.requests.add(l); return () => { this.requests.delete(l); }; }
  respondServerRequest(id: string | number, result?: unknown) { this.replies.push({id, result}); }
  emit(method: string, params: Json) { for (const l of this.listeners) l({method, params: {threadId: "thread-loop", turnId: "turn-loop", ...params}}); }
  call(id: number, name: string, args: Json, namespace?: string) {
    for (const l of this.requests) l({id, method: "item/tool/call", params: {threadId: "thread-loop", turnId: "turn-loop", callId: "call-"+id, tool: name, arguments: args, ...(namespace ? {namespace} : {})}});
  }
  usage() { this.emit("rawResponse/completed", {responseId: "physical-"+(++this.usageSequence), usage: {input_tokens: 10, output_tokens: 5, total_tokens: 15, cached_input_tokens: 0, reasoning_output_tokens: 0}}); }
  complete() { this.usage(); this.emit("turn/completed", {turn: {id: "turn-loop", status: "completed"}}); }
}
async function phase(turn: OfficialAppServerAdapterTurn): Promise<Json[]> {
  const output: Json[] = [];
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<never>((_, reject) => { timer = setTimeout(() => reject(Error("phase failed to end before caller executes")), 1500); });
  try {
    for (;;) { const event = await Promise.race([turn.nextEvent(), timeout]); if (!event) return output; output.push(event); }
  } finally { clearTimeout(timer); }
}
const fn = {type: "function", name: "lookup", description: "原始描述，不修改。", parameters: {type: "object", properties: {q: {type: "string"}}, required: ["q"]}};

test("136 waits eight seconds per capacity failure and stops after three same-thread continuations", async t => {
  t.mock.timers.enable({apis:["setTimeout"]});
  const transport = new Transport();
  let attempts = 0;
  const request = transport.request.bind(transport);
  transport.request = async (method,params={}) => {
    const result = await request(method,params);
    return method === "turn/start" ? {turn:{id:"attempt-"+(++attempts)}} : result;
  };
  const adapter = new OfficialAppServerResponsesAdapter(transport,{retryModelCapacity:true,disableAutomaticRetries:true});
  const turn = await adapter.start({model:"fixture-model",input:"read the existing receipt"});
  const fail = () => {
    const id="attempt-"+attempts;
    if (attempts === 1) transport.emit("rawResponseItem/completed",{turnId:id,item:{type:"additional_tools",role:"developer",tools:[fn]}});
    transport.emit("rawResponseItem/completed",{turnId:id,item:{type:"configuration_update",id:"cfg-"+id}});
    const error={code:"server_overloaded",message:"capacity fixture"};
    transport.emit("error",{turnId:id,error});
    transport.emit("turn/completed",{turnId:id,turn:{id,status:"failed",error}});
  };
  try {
    for (let i=1; i<=3; ++i) {
      fail();
      t.mock.timers.tick(7999);
      assert.equal(attempts,i);
      t.mock.timers.tick(1);
      await new Promise(resolve=>setImmediate(resolve));
      assert.equal(attempts,i+1);
      const retry=transport.calls.filter(c=>c.method==="turn/start").at(-1)!.params;
      assert.deepEqual(retry.input,[]);
      assert.equal(retry.threadId,"thread-loop");
      assert.equal(retry.model,"fixture-model");
      assert(!Object.hasOwn(retry,"toolOutput"));
    }
    fail();
    const published=await phase(turn);
    assert.equal(published.filter(e=>e.type==="response.created").length,1);
    const terminal=published.filter(e=>e.type==="response.failed");
    assert.equal(terminal.length,1);
    assert.equal(terminal[0].response.error.code,"server_overloaded");
    t.mock.timers.tick(32000);
    assert.equal(attempts,4);
  } finally {turn.close();}
});

test("capacity after a published text delta leaves the original failure terminal", async t => {
  t.mock.timers.enable({apis:["setTimeout"]});
  const transport = new Transport();
  const turn = await new OfficialAppServerResponsesAdapter(transport,{retryModelCapacity:true}).start({input:"read"});
  try {
    transport.emit("rawResponseItem/completed",{item:{type:"configuration_update"}});
    transport.emit("item/agentMessage/delta",{delta:"already delivered"});
    transport.emit("error",{error:{code:"server_overloaded"}});
    t.mock.timers.tick(8000);
    await new Promise(resolve=>setImmediate(resolve));
    assert.equal(transport.calls.filter(c=>c.method==="turn/start").length,1);
    const events=await phase(turn);
    assert(events.some(e=>e.type==="response.output_text.delta"));
    assert.equal(events.at(-1)?.type,"response.failed");
  } finally {turn.close();}
});

test("canceling a capacity wait prevents a later generation", async t => {
  t.mock.timers.enable({apis:["setTimeout"]});
  const transport=new Transport();
  const turn=await new OfficialAppServerResponsesAdapter(transport,{retryModelCapacity:true}).start({input:"count parcels"});
  transport.emit("turn/completed",{turn:{id:"turn-loop",status:"failed",error:{code:"server_overloaded"}}});
  turn.close(); t.mock.timers.tick(8000);
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(transport.calls.filter(c=>c.method==="turn/start").length,1);
});

test("successful continuation hides the intermediate capacity error and other errors fail immediately", async t => {
  t.mock.timers.enable({apis:["setTimeout"]});
  for (const code of ["server_overloaded","invalid_value"]) {
    const transport=new Transport();
    const base=transport.request.bind(transport);
    let attempts=0;
    transport.request=async (method,params={})=>{
      const result=await base(method,params);
      return method==="turn/start"?{turn:{id:"t"+(++attempts)}}:result;
    };
    const turn=await new OfficialAppServerResponsesAdapter(transport,{retryModelCapacity:true,experimentalRawEvents:false}).start({input:"read the existing receipt"});
    const error={code,message:code};
    transport.emit("turn/completed",{turnId:"t1",turn:{id:"t1",status:"failed",error}});
    t.mock.timers.tick(8000);
    await new Promise(resolve=>setImmediate(resolve));
    if(code==="server_overloaded"){
      assert.equal(attempts,2);
      transport.emit("turn/completed",{turnId:"t2",turn:{id:"t2",status:"completed"}});
    }else assert.equal(attempts,1);
    const end=(await phase(turn)).filter(e=>["response.completed","response.failed"].includes(e.type));
    assert.equal(end.length,1);
    assert.equal(end[0].type,code==="server_overloaded"?"response.completed":"response.failed");
    turn.close();
  }
});

test("a client desktop tool result completes its original standard CLI request", {timeout: 4000}, async () => {
  const transport = new Transport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const namespace = "mcp__codex_app", name = "read_thread_terminal";
  const tools = [{type:"custom",name:"exec"}, {...fn,name:"wait"}, {...fn,name:"request_user_input"},
    {type:"namespace",name:"collaboration",tools:[{...fn,name}]},
    {type:"namespace",name:namespace,tools:[{...fn,name}]}, {type:"web_search"}];
  const turn = await adapter.start({input:"Check the test client", tools, metadata:{session_id:"qa-desktop-receipt"}});
  try {
    const compat = turn.plan.toolCompatibility!;
    const alias = [...compat.namespaces].find(([,owner]) => owner === namespace)![0];
    transport.call(83, name, {q:"test"}, alias);
    transport.usage();
    const response = (await phase(turn)).find(e => e.type === "response.completed")!.response;
    const [call] = response.output;
    assert.equal(call.namespace, namespace);
    assert.equal(call.name, name);
    assert.equal(call.call_id, "call-83");
    assert.equal(transport.replies.length, 0);
    const receipt = {type:"function_call_output",call_id:call.call_id,output:"client-only test receipt"};
    await adapter.start({previous_response_id:response.id, input:[call,receipt]});
    assert.equal(transport.replies.length, 1);
    assert.equal(transport.replies[0].id, 83);
    assert(JSON.stringify(transport.replies[0].result).includes(receipt.output));
    assert.equal(transport.calls.filter(c => c.method === "turn/start").length, 1);
  } finally { turn.close(); }
});

test("a script receipt cannot resume a different script that has the same call ID", {timeout: 4000}, async () => {
  const transport = new Transport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const tools = [{type: "custom", name: "exec"}, {...fn, name: "wait"}, {...fn, name: "request_user_input"}];
  const turn = await adapter.start({input: "run the caller script", tools, metadata: {session_id: "pending-script"}});
  try {
    const alias = [...turn.plan.toolCompatibility!.aliases.keys()][0];
    transport.call(82, alias, {input: "first\n"}, "caller_tools");
    transport.usage();
    const terminal = (await phase(turn)).find(e => e.type === "response.completed")!.response;
    const [issued] = terminal.output;
    assert.equal(issued.type, "custom_tool_call");
    assert.equal(issued.input, "first\n");
    const receipt = {type: "custom_tool_call_output", call_id: issued.call_id, output: "real receipt"};
    const previous = {previous_response_id: terminal.id};
    await assert.rejects(adapter.start({...previous, input: [{...issued, input: "different"}, receipt]}),
      {message: "official_app_server_tool_call_input_mismatch"});
    assert.equal(transport.replies.length, 0);
    await adapter.start({...previous, input: [issued, receipt]});
    assert.equal(transport.replies.length, 1);
    assert.equal(transport.calls.filter(c => c.method === "turn/start").length, 1);
  } finally { turn.close(); }
});

for (const trailingInstruction of [
  {type: "agent_message", author: "child", recipient: "parent", content: [{type: "input_text", text: "exact notice"}]},
  {type: "message", role: "developer", content: [{type: "input_text", text: "exact appended instruction"}]},
]) test(`complete client receipts followed by ${trailingInstruction.role ?? trailingInstruction.type} release the pending tool wait before FIFO replay`, {timeout: 4000}, async () => {
  const transport = Object.assign(new Transport(), {clientOwnedRequestContext: true, preserveNativeReasoning: true});
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const request = {metadata: {session_id: "agent-after-tool"}, tools: [fn]};
  const user = {type: "message", role: "user", content: [{type: "input_text", text: "caller"}]};
  const first = await adapter.start({...request, input: [user]});
  transport.usage(); transport.call(51, "lookup", {q: "original"}); await phase(first);
  const input = [user, {type: "function_call", name: "lookup", call_id: "call-51", arguments: '{"q":"original"}'},
    {type: "function_call_output", call_id: "call-51", output: "exact client result"},
    trailingInstruction];
  const before = structuredClone(input);
  let next: OfficialAppServerAdapterTurn | undefined;
  try {
    next = await adapter.start({...request, input});
    assert.equal(transport.calls.filter(c => c.method === "turn/interrupt").length, 1);
    assert.deepEqual(transport.calls.filter(c => c.method === "thread/inject_items").at(-1)?.params.items, before);
    assert.deepEqual(transport.calls.filter(c => c.method === "turn/start").at(-1)?.params.input, []);
    assert.equal(transport.replies.length, 0, "must not manufacture a receipt in the superseded turn");
    assert.deepEqual(input, before);
  } finally { first.close(); next?.close(); }
});

test("complete client receipt history without a repeated tool catalog releases the pending wait", {timeout: 4000}, async () => {
  const transport = Object.assign(new Transport(), {clientOwnedRequestContext: true, preserveNativeReasoning: true});
  const observations: Json[] = [];
  const adapter = new OfficialAppServerResponsesAdapter(transport, {
    sessionRoutingObserver: {enabled: () => true, record: detail => { observations.push(detail); }},
  });
  const metadata = {session_id: "receipt-without-catalog"};
  const user = {type: "message", role: "user", content: [{type: "input_text", text: "caller"}]};
  const first = await adapter.start({metadata, tools: [fn], input: [user]});
  transport.usage(); transport.call(52, "lookup", {q: "original"}); await phase(first);
  const input = [user, {type: "function_call", name: "lookup", call_id: "call-52", arguments: '{"q":"original"}'},
    {type: "function_call_output", call_id: "call-52", output: "exact client result"},
    {type: "message", role: "developer", content: [{type: "input_text", text: "continue with this history"}]}];
  const before = structuredClone(input), controller = new AbortController();
  const timer = setTimeout(() => controller.abort(Error("receipt history remained queued behind its own tool")), 500);
  let next: OfficialAppServerAdapterTurn | undefined;
  try {
    next = await adapter.start({metadata, input}, undefined, controller.signal);
    assert.equal(transport.calls.filter(c => c.method === "turn/interrupt").length, 1);
    assert.deepEqual(transport.calls.filter(c => c.method === "thread/inject_items").at(-1)?.params.items, before);
    assert.equal(transport.calls.filter(c => c.method === "thread/start").at(-1)?.params.dynamicTools, undefined);
    assert.equal(transport.replies.length, 0, "do not fabricate a receipt or execute the historical call");
    assert.deepEqual(input, before);
    const observed = observations.find(detail => detail.stage === "supersede_wait");
    assert.equal(observed?.hasToolCatalog, false);
    assert.deepEqual(observed?.pending.map((entry: Json) => [entry.callPresent, entry.receiptPresent]), [[true, true]]);
    assert.ok(!JSON.stringify(observations).includes("exact client result"));
    assert.ok(!JSON.stringify(observations).includes("call-52"));
  } finally { clearTimeout(timer); first.close(); next?.close(); }
});

test("disabled or failing local routing observers cannot change native requests", async () => {
  const run = async (observer?: {enabled(): boolean; record(detail: Json): void}) => {
    const transport = new Transport();
    const adapter = new OfficialAppServerResponsesAdapter(transport, {sessionRoutingObserver: observer});
    const turn = await adapter.start({input: "unchanged", tools: [fn], metadata: {session_id: "observer-only"}});
    turn.close();
    return transport.calls;
  };
  const baseline = await run();
  assert.deepEqual(await run({enabled: () => false, record: () => { throw Error("disabled recorder called"); }}), baseline);
  assert.deepEqual(await run({enabled: () => true, record: () => { throw Error("disk unavailable"); }}), baseline);
});

test("call precedes usage: forward arguments immediately, end measured phase before downstream execution", {timeout: 4000}, async () => {
  const transport = new Transport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const turn = await adapter.start({input: "lookup", tools: [fn], metadata: {session_id: "call-before-usage"}});
  try {
    transport.call(81, "lookup", {q: "unchanged\nargument"});
    const events: Json[] = [];
    for (let i = 0; i < 4; i++) events.push((await turn.nextEvent())!);
    assert.deepEqual(events.map(e => e.type), ["response.created", "response.output_item.added",
      "response.function_call_arguments.delta", "response.function_call_arguments.done"]);
    assert.equal(events[1].item.call_id, "call-81");
    assert.equal(events[1].item.name, fn.name);
    assert.equal(events[3].arguments, JSON.stringify({q: "unchanged\nargument"}));
    assert.equal(transport.replies.length, 0);
    let ended = false;
    const remaining = phase(turn).then(value => { ended = true; return value; });
    // Cross the 25 ms batching boundary while native usage is still absent.
    await new Promise<void>(resolve => setTimeout(resolve, 75));
    assert.equal(ended, false, "must not complete with invented zero usage");
    transport.usage();
    const terminal = (await remaining).find(e => e.type === "response.completed");
    assert.ok(terminal, "native turn/completed and tool receipt are not needed to finish this HTTP phase");
    assert.equal(terminal.response.usage.total_tokens, 15);
    assert.equal(transport.replies.length, 0);
    assert.equal(transport.calls.filter(c => c.method === "turn/start").length, 1);
    await turn.submitToolOutput({type: "function_call_output", call_id: "call-81", output: "downstream only"});
    assert.deepEqual(transport.replies, [{id: 81, result: {success: true,
      contentItems: [{type: "inputText", text: "downstream only"}]}}]);
    transport.complete();
    await phase(turn);
  } finally { turn.close(); }
});

for (const mode of ["function", "namespace", "mixed"] as const) {
  test(`${mode}: caller executes after a complete phase; native call identity and arguments survive`, async () => {
    const tools = mode === "namespace" ? [{type: "namespace", name: "files", description: "文件", tools: [fn]}]
      : mode === "mixed" ? [fn, {type: "custom", name: "custom_script", description: "原始脚本说明"}] : [fn];
    const request = {model: "synthetic", metadata: {session_id: "loop"}, instructions: "Keep this exact instruction.", input: "Use caller lookup", tools};
    const plan = buildOfficialAppServerPlan(request);
    if (mode !== "mixed") {
      assert.equal(plan.threadStart?.params.config, undefined);
      assert.equal(plan.threadStart?.params.baseInstructions, request.instructions);
      assert.equal(plan.toolCompatibility, undefined);
      const tool: any = mode === "namespace" ? (plan.dynamicTools?.[0].tools as any[])[0] : plan.dynamicTools?.[0];
      assert.equal(tool.name, fn.name); assert.equal(tool.description, fn.description); assert.deepEqual(tool.inputSchema, fn.parameters);
    }
    const transport = new Transport(); const adapter = new OfficialAppServerResponsesAdapter(transport);
    const turn = await adapter.start(request);
    try {
      transport.usage(); transport.call(71, "lookup", {q: "原值\n\\path"}, mode === "namespace" ? "files" : undefined);
      const first = await phase(turn);
      const terminal = first.find(e => e.type === "response.completed")!;
      assert.ok(terminal); assert.equal(transport.replies.length, 0);
      const item = terminal.response.output.find((i: Json) => i.type === "function_call");
      assert.equal(item.name, "lookup"); assert.equal(item.call_id, "call-71");
      assert.equal(item.namespace, mode === "namespace" ? "files" : undefined);
      assert.deepEqual(JSON.parse(item.arguments), {q: "原值\n\\path"});
      const oldTurnId = turn.turnId;
      await assert.rejects(turn.submitToolOutput({type: "function_call_output", call_id: "wrong", output: "x"}), /call_id_unknown/);
      await assert.rejects(turn.submitToolOutput({type: "function_call_output", call_id: "call-71", output: [{type: "invalid"}]}), /content_unsupported/);
      assert.equal(turn.turnId, oldTurnId); assert.equal(transport.replies.length, 0);
      await turn.submitToolOutput({type: "function_call_output", call_id: "call-71", output: "下游原结果\n7"});
      assert.deepEqual(transport.replies, [{id: 71, result: {success: true, contentItems: [{type: "inputText", text: "下游原结果\n7"}]}}]);
      await assert.rejects(turn.submitToolOutput({type: "function_call_output", call_id: "call-71", output: "duplicate"}), /already_submitted/);
      assert.equal(transport.calls.filter(c => c.method === "turn/start").length, 1);
      transport.complete(); const last = await phase(turn);
      assert.ok(last.some(e => e.type === "response.completed"));
      assert.equal(transport.replies.length, 1);
    } finally { turn.close(); }
  });
}

test("same-session FIFO stays blocked during caller execution, while receipts bypass it", async () => {
  const transport = new Transport(); const adapter = new OfficialAppServerResponsesAdapter(transport);
  const request = {input: "caller", metadata: {session_id: "fifo-caller"}, tools: [fn]};
  const turn = await adapter.start(request);
  transport.usage(); transport.call(1, "lookup", {q: "a"}); await phase(turn);
  let entered = false; const waiting = adapter.start({...request, input: "next"}).then(t => {entered = true; return t;});
  await new Promise<void>(resolve => setImmediate(resolve)); assert.equal(entered, false);
  await turn.submitToolOutput({type: "function_call_output", call_id: "call-1", output: "a"});
  assert.equal(entered, false); transport.complete(); await phase(turn);
  const next = await waiting; assert.equal(entered, true); next.close(); turn.close();
});

test("cancelling a caller-wait phase interrupts the native turn and rejects late receipts", async () => {
  const transport = new Transport(); const adapter = new OfficialAppServerResponsesAdapter(transport);
  const turn = await adapter.start({input: "caller", metadata: {session_id: "cancel-caller"}, tools: [fn]});
  transport.usage(); transport.call(1, "lookup", {q: "a"}); await phase(turn); turn.close();
  await assert.rejects(turn.submitToolOutput({type: "function_call_output", call_id: "call-1", output: "late"}), /turn_not_active/);
  assert.equal(transport.calls.filter(c => c.method === "turn/interrupt").length, 1);
  assert.equal(transport.replies.length, 0);
});

for (const stream of [false, true]) {
  test(`/v1/responses ${stream ? "SSE" : "JSON"} receipt owns a new phase after the first response ended`, async () => {
    class HttpTransport extends Transport {
      override async request(method: string, params: Json = {}) {
        const result = await super.request(method, params);
        if (method === "turn/start") setImmediate(() => { this.usage(); this.call(9, "lookup", {q: "x"}); });
        return result;
      }
      override respondServerRequest(id: string | number, result: unknown) {
        super.respondServerRequest(id, result);
        setImmediate(() => {
          this.emit("rawResponseItem/completed", {item: {type: "message", id: "answer", role: "assistant", content: [{type: "output_text", text: "HTTP_RESULT_7"}]}});
          this.complete();
        });
      }
    }
    const transport = new HttpTransport(); const adapter = new OfficialAppServerResponsesAdapter(transport);
    const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter}); const base = await service.start();
    const post = async (body: Json) => {
      const response = await fetch(base+"/v1/responses", {method: "POST", headers: {"content-type": "application/json"}, body: JSON.stringify({...body, stream}), signal: AbortSignal.timeout(4000)});
      assert.equal(response.status, 200);
      if (!stream) return await response.json() as Json;
      assert.match(response.headers.get("content-type") ?? "", /text\/event-stream/);
      const events = (await response.text()).split("\n").filter(x => x.startsWith("data: ")).map(x => JSON.parse(x.slice(6)));
      return events.slice().reverse().find(e => e.type === "response.completed").response as Json;
    };
    try {
      const first = await post({metadata: {session_id: "http-tool-loop"}, model: "synthetic", input: "lookup", tools: [fn]});
      assert.equal(first.status, "completed"); assert.equal(first.output[0].name, "lookup");
      assert.equal(transport.replies.length, 0);
      assert.equal(transport.calls.filter(c => c.method === "turn/interrupt").length, 0);
      const final = await post({previous_response_id: first.id, input: [{type: "function_call_output", call_id: first.output[0].call_id, output: "7"}]});
      assert.equal(final.status, "completed"); assert.ok(JSON.stringify(final.output).includes("HTTP_RESULT_7"));
      assert.equal(transport.replies.length, 1); assert.equal(transport.calls.filter(c => c.method === "turn/start").length, 1);
    } finally { await service.stop(); }
  });
}

test("unkeyed concurrent duplicate receipts cannot reply twice while the native transport write awaits", {timeout: 4000}, async () => {
  let releaseWrite!: () => void;
  const writing = new Promise<void>(resolve => { releaseWrite = resolve; });
  class SlowTransport extends Transport {
    override async respondServerRequest(id: string | number, result: unknown) {
      super.respondServerRequest(id, result); await writing;
    }
  }
  const transport = new SlowTransport(); const adapter = new OfficialAppServerResponsesAdapter(transport);
  // Identified sessions already serialize control operations. Exercise the
  // exposed turn handle without that per-session queue as well.
  const turn = await adapter.start({input: "lookup", tools: [fn]});
  try {
    transport.usage(); transport.call(51, "lookup", {q: "race"}); await phase(turn);
    const receipt = {type: "function_call_output", call_id: "call-51", output: "original"};
    const first = turn.submitToolOutput(receipt);
    await assert.rejects(turn.submitToolOutput(receipt), /already_submitted/);
    assert.equal(transport.replies.length, 1);
    releaseWrite(); await first;
    transport.complete(); await phase(turn);
  } finally { releaseWrite(); turn.close(); }
});

test("SSE backpressure preserves a large tool call and the response terminal event", async () => {
  const original = "原始参数".repeat(100000);
  class LargeTransport extends Transport {
    override async request(method: string, params: Json = {}) {
      const result = await super.request(method, params);
      if (method === "turn/start") setImmediate(() => { this.usage(); this.call(52, "lookup", {q: original}); });
      return result;
    }
  }
  const transport = new LargeTransport();
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter: new OfficialAppServerResponsesAdapter(transport)});
  const base = await service.start();
  try {
    const response = await fetch(base + "/v1/responses", {method: "POST", headers: {"content-type": "application/json"},
      body: JSON.stringify({input: "lookup", metadata: {session_id: "large-tool"}, tools: [fn], stream: true}), signal: AbortSignal.timeout(6000)});
    assert.equal(response.status, 200);
    const events = (await response.text()).split("\n").filter(x => x.startsWith("data: ")).map(x => JSON.parse(x.slice(6)));
    const final = events.find(e => e.type === "response.completed");
    assert.ok(final, "socket backpressure must not truncate the stream before completion");
    assert.equal(JSON.parse(final.response.output.find((x: Json) => x.type === "function_call").arguments).q, original);
    assert.equal(transport.replies.length, 0);
    assert.equal(transport.calls.filter(c => c.method === "turn/interrupt").length, 0);
  } finally { await service.stop(); }
});
