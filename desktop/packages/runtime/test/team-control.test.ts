import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { createServer } from "node:http";
import { parse } from "protobufjs";
import { TEAM_CONTROL_BODY_LIMIT, TEAM_COMMAND_RUNTIME_REGISTRATION_BODY_LIMIT, TEAM_CONTROL_ACTIONS, TEAM_TASK_BUDGET_RECOVERY_BODY_LIMIT, TEAM_TASK_BUDGET_RECOVERY_PROTOCOL, encodeTeamControl, validateTeamControl, type TeamControlTransport } from "../src/team/team-control-protocol";
import { TeamControlMultiplexer, typedTeamClient } from "../src/team/team-control-client";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES } from "../src/team/public-team-turn-adapter";
import { teamModelMetadata, isolatedTeamCatalogEntry } from "../src/team/team-model-metadata";
import { AiOpenToolBridgeSidecarClient } from "../src/aiopentool-bridge-sidecar";
import { AiOpenToolBridgeClient } from "../src/aiopentool-bridge-client";
import { buildManagedCodexModelCatalog } from "../src/model-catalog-compat";

const id = "85f6a011239ce3fd53df4b9a2ae16b35";
test("control wire matches stable field numbers and keeps body bytes", () => {
  assert.equal(Buffer.from(encodeTeamControl({action:"run_start",body:Buffer.from("{}")})).toString("hex"), "0801120972756e5f737461727432027b7d3800");
  for (const action of TEAM_CONTROL_ACTIONS) {
    if (action === "project_list") { validateTeamControl({action, body: Buffer.from("{}")}); continue; }
    if (action === "project_workspace_bind") { validateTeamControl({action, projectId: id, body: Buffer.from("{}")}); continue; }
    if (action === "project_capabilities") {validateTeamControl({action});continue;}
    if (action === "project_resident_setting") {validateTeamControl({action,projectId:id,body:Buffer.from("{}")});continue;}
    if (action === "recovery_capabilities") {validateTeamControl({action});continue;}
    if (action === "flow_check_claim") {
      validateTeamControl({ action, runId: id, candidateId: id + id, body: Buffer.from(JSON.stringify({
        schema: "team-flow-check-claim/v1", claim_key: "claim-key", grant_token: "g".repeat(32), client_instance_id: "client-1",
      })) }); continue;
    }
    if (action === "command_runtime_register") { validateTeamControl({ action, body: Buffer.from("{}") }); continue; }
    if (action === "task_budget_recover") { validateTeamControl({ action, runId: id, taskId: id, body: Buffer.from("{}") }); continue; }
    if (action === "visual_decision_directory") { validateTeamControl({ action, projectId: id }); continue; }
    if (action === "operation_start_read") {
      validateTeamControl({ action, runId: id, candidateId: id });
      continue;
    }
    if (["visual_decision_get", "visual_decision_lookup", "visual_decision_revoke", "visual_decision_revoke_context", "visual_decision_submit"].includes(action)) {
      validateTeamControl({ action, ...(action === "visual_decision_submit" ? { runId: id } : { projectId: id }), candidateId: id,
        ...(["visual_decision_submit", "visual_decision_revoke", "visual_decision_revoke_context"].includes(action) ? { body: Buffer.from("{}") } : {}) });
      continue;
    }
    if (action === "handoff_visual_recovery_get" || action === "handoff_visual_recovery_record") {
      validateTeamControl({ action, runId: id, candidateId: id,
        ...(action === "handoff_visual_recovery_record" ? { body: Buffer.from("{}") } : {}) });
      continue;
    }
    const bridge = ["session_bridge_prepare","session_bridge_read","session_bridge_ack","session_bridge_history_import","session_bridge_history_read"].includes(action);
    const get = action === "run_waits_get" || action === "run_flow_checks_get" || action === "run_get" || action === "run_events" || action === "role_bundle_get" || action === "session_bridge_read" || action === "session_bridge_history_read" || action === "context_receipt_read" || ["visual_design_candidates_list", "visual_design_candidate_get", "visual_design_candidate_sources_get"].includes(action);
    validateTeamControl({ action, ...(bridge ? (action === "session_bridge_prepare" ? {} : {bridgeId:"f685c4fe-a8e6-417b-ad17-39e5cf268b91"}) : action === "context_receipt_read" ? {contextReceiptId:id} : action === "project_context" ? {projectId:id} : ["project_adopt","run_start","evaluation_run_start","run_lookup","visual_display_receipt_record"].includes(action) ? {} : {runId:id}), ...(["handoff_ack","handoff_ack_recover","handoff_ack_validate"].includes(action) || ["visual_design_candidate_get", "visual_design_candidate_sources_get", "visual_display_challenge_create", "visual_display_receipt_record"].includes(action) ? {candidateId:id}:{}), ...(action === "role_bundle_get" ? {taskId:id}:{}), ...(action === "image_artifact_ack" ? {artifactId:id}:{}), ...(get ? {} : {body:Buffer.from("{\n  \"preserve\": true }")}) });
  }
  assert.throws(() => validateTeamControl({action:"run_start",body:Buffer.from("{}"),runId:id}));
  assert.throws(() => validateTeamControl({action:"run_events",runId:id,afterSequence:"9223372036854775808"}));
  assert.throws(() => validateTeamControl({action:"run_get",runId:id,body:Buffer.from("{}")}));
  assert.throws(() => encodeTeamControl({action:"run_start",body:Buffer.alloc(TEAM_CONTROL_BODY_LIMIT+1)}));
  const bundleWire = Buffer.from(encodeTeamControl({ action: "role_bundle_get", runId: id, taskId: id }));
  assert.equal(bundleWire.subarray(-34).toString("hex"), "4220" + Buffer.from(id).toString("hex"));
  assert.throws(() => validateTeamControl({ action: "run_get", runId: id, taskId: id }));
  validateTeamControl({ action: "session_bridge_history_import", bridgeId: "f685c4fe-a8e6-417b-ad17-39e5cf268b91", body: Buffer.from("{\"history\":[]}") });
  assert.throws(() => validateTeamControl({ action: "session_bridge_history_import", bridgeId: "f685c4fe-a8e6-417b-ad17-39e5cf268b91" }));
  assert.throws(() => validateTeamControl({ action: "session_bridge_history_import", bridgeId: "f685c4fe-a8e6-417b-ad17-39e5cf268b91", body: new Uint8Array() }));
});

test("original ACK delivery requires its own negotiated capability and preserves bytes", async () => {
  const sent: unknown[] = [], raw=Buffer.from('{"commit_id":"original","context_receipt_id":"receipt"}');
  let capabilities=["team-context/v1"];
  const transport:TeamControlTransport={teamContextCapabilities:async()=>capabilities,
    teamControl:async request=>{sent.push(request);return {status:200,body:Buffer.from("{}")};}};
  await assert.rejects(typedTeamClient(transport)("handoff_ack_recover",raw,{runId:id,candidateId:id}),/not_negotiated/);
  assert.equal(sent.length,0);
  capabilities=[...capabilities,"team-handoff-ack-recovery/v1"];
  await typedTeamClient(transport)("handoff_ack_recover",raw,{runId:id,candidateId:id});
  assert.deepEqual(sent,[{action:"handoff_ack_recover",runId:id,candidateId:id,body:raw}]);
});

test("read-only ACK validation requires its separate capability and keeps the original bytes", async () => {
  const raw = Buffer.from('{ "commit_id": "original", "context_receipt_id": "receipt" }');
  let capabilities = ["team-context/v1", "team-handoff-ack-recovery/v1"];
  const sent: unknown[] = [];
  const transport: TeamControlTransport = { teamContextCapabilities: async () => capabilities,
    teamControl: async request => { sent.push(request); return { status: 422, body: Buffer.from("{}") }; } };
  await assert.rejects(typedTeamClient(transport)("handoff_ack_validate", raw, { runId: id, candidateId: id }), /not_negotiated/);
  assert.equal(sent.length, 0);
  capabilities.push("team-handoff-ack-validation/v1");
  const response = await typedTeamClient(transport)("handoff_ack_validate", raw, { runId: id, candidateId: id });
  assert.equal(response.status, 422);
  assert.deepEqual(sent, [{ action: "handoff_ack_validate", runId: id, candidateId: id, body: raw }]);
  assert.throws(() => validateTeamControl({ action: "handoff_ack_validate", runId: id, body: raw }), /selectors/);
  assert.throws(() => validateTeamControl({ action: "handoff_ack_validate", runId: id, candidateId: id, taskId: id, body: raw }), /selectors/);
});

test("command runtime registration is pre-context and bounded independently of old controls", () => {
  const request = { action: "command_runtime_register" as const, body: Buffer.from("{}") };
  assert.equal(TEAM_COMMAND_RUNTIME_REGISTRATION_BODY_LIMIT, 32768);
  for (const size of [1, 32768]) assert.doesNotThrow(() => encodeTeamControl({ ...request, body: Buffer.alloc(size) }));
  for (const body of [undefined, Buffer.alloc(0), Buffer.alloc(32769)])
    assert.throws(() => encodeTeamControl({ ...request, body }), /body_invalid/);
  for (const extra of [{ projectId: id }, { runId: id }, { candidateId: id }, { taskId: id }, { artifactId: id },
    { bridgeId: "f685c4fe-a8e6-417b-ad17-39e5cf268b91" }, { contextReceiptId: id }, { afterSequence: "1" }])
    assert.throws(() => encodeTeamControl({ ...request, ...extra }), /selectors_invalid|cursor_invalid/);
  assert.doesNotThrow(() => encodeTeamControl({ action: "run_start", body: Buffer.alloc(TEAM_CONTROL_BODY_LIMIT) }));
});

test("task budget recovery binds run and task with a small body and its own capability", async () => {
  const body = Buffer.from('{ "decision_key": "decision", "rejected_request_key": "old", "new_recovery_key": "new" }');
  const request = { action: "task_budget_recover" as const, runId: id, taskId: id, body };
  assert.equal(TEAM_TASK_BUDGET_RECOVERY_BODY_LIMIT, 8192);
  assert.doesNotThrow(() => encodeTeamControl({ ...request, body: Buffer.alloc(8192) }));
  for (const body of [undefined, Buffer.alloc(0), Buffer.alloc(8193)])
    assert.throws(() => encodeTeamControl({ ...request, body }), /body_invalid/);
  for (const selectors of [{ runId: undefined }, { taskId: undefined }, { projectId: id }, { candidateId: id },
    { artifactId: id }, { contextReceiptId: id }, { bridgeId: "f685c4fe-a8e6-417b-ad17-39e5cf268b91" }, { afterSequence: "1" }])
    assert.throws(() => encodeTeamControl({ ...request, ...selectors }), /selectors_invalid|cursor_invalid/);
  const sent: unknown[] = [];
  let capabilities = ["team-context/v1", "team-handoff-ack-recovery/v1", "team-handoff-ack-validation/v1"];
  const transport: TeamControlTransport = { teamContextCapabilities: async () => capabilities,
    teamControl: async request => { sent.push(request); return { status: 409, body: Buffer.from("original-budget-fact") }; } };
  await assert.rejects(typedTeamClient(transport)(request.action, body, { runId: id, taskId: id }), /not_negotiated/);
  capabilities = [TEAM_TASK_BUDGET_RECOVERY_PROTOCOL];
  await assert.rejects(typedTeamClient(transport)(request.action, body, { runId: id, taskId: id }), /not_negotiated/);
  assert.equal(sent.length, 0);
  capabilities.push("team-context/v1");
  const response = await typedTeamClient(transport)(request.action, body, { runId: id, taskId: id });
  assert.deepEqual(sent, [request]); assert.equal(response.status, 409);
  assert.equal(Buffer.from(response.body).toString(), "original-budget-fact");
  const abort = new AbortController(); abort.abort(new Error("stopped-before-budget-decision"));
  await assert.rejects(typedTeamClient(transport)(request.action, body, { runId: id, taskId: id }, abort.signal), /stopped-before/);
  assert.equal(sent.length, 1);
});

test("task budget recovery bounds capability negotiation and never sends after timeout", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let release!: (value: string[]) => void, sent = 0;
  const transport: TeamControlTransport = {
    teamContextCapabilities: () => new Promise(resolve => { release = resolve; }),
    teamControl: async () => { sent++; return { status: 200, body: Buffer.from("{}") }; },
  };
  const pending = typedTeamClient(transport)("task_budget_recover", Buffer.from("{}"), { runId: id, taskId: id });
  const rejected = assert.rejects(pending, /team_task_budget_recovery_timeout/);
  t.mock.timers.tick(14_999); assert.equal(sent, 0);
  t.mock.timers.tick(1); await rejected;
  release(["team-context/v1", TEAM_TASK_BUDGET_RECOVERY_PROTOCOL]);
  await Promise.resolve(); await Promise.resolve(); assert.equal(sent, 0);
});

test("task budget recovery aborts an in-flight decision and rejects a late response", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let release!: (value: { status: number; body: Uint8Array }) => void;
  let transportSignal: AbortSignal | undefined;
  const transport: TeamControlTransport = {
    teamContextCapabilities: async () => ["team-context/v1", TEAM_TASK_BUDGET_RECOVERY_PROTOCOL],
    teamControl: async (_request, signal) => { transportSignal = signal; return new Promise(resolve => { release = resolve; }); },
  };
  const pending = typedTeamClient(transport)("task_budget_recover", Buffer.from("{}"), { runId: id, taskId: id });
  const rejected = assert.rejects(pending, /team_task_budget_recovery_timeout/);
  await Promise.resolve(); assert.equal(transportSignal?.aborted, false);
  t.mock.timers.tick(15_000); await rejected; assert.equal(transportSignal?.aborted, true);
  release({ status: 200, body: Buffer.from('{"state":"ready"}') });
  await Promise.resolve(); await Promise.resolve();
});

test("context snapshot GET and image ACK selectors keep additive wire fields isolated", () => {
  const wire = Buffer.from(encodeTeamControl({ action: "context_receipt_read", contextReceiptId: id }));
  assert.equal(wire.subarray(-34).toString("hex"), "5a20" + Buffer.from(id).toString("hex"));
  const image = Buffer.from(encodeTeamControl({ action: "image_artifact_ack", runId: id, artifactId: id, body: Buffer.from("{}") }));
  assert.equal(image.subarray(-34).toString("hex"), "4a20" + Buffer.from(id).toString("hex"));
  for (const extra of [{ runId: id }, { projectId: id }, { artifactId: id }, { bridgeId: "f685c4fe-a8e6-417b-ad17-39e5cf268b91" }, { body: Buffer.from("{}") }, { afterSequence: "1" }]) {
    assert.throws(() => validateTeamControl({ action: "context_receipt_read", contextReceiptId: id, ...extra }));
  }
  assert.throws(() => validateTeamControl({ action: "context_receipt_read" }));
  assert.throws(() => validateTeamControl({ action: "run_get", runId: id, contextReceiptId: id }));
  assert.throws(() => validateTeamControl({ action: "image_artifact_ack", runId: id, body: Buffer.from("{}") }));
});

test("independent control slots reserve stop and abort uses 83 without replay", async () => {
  const sent: {id:string;method:number;payload:Uint8Array}[]=[];
  const mux=new TeamControlMultiplexer((id,method,payload)=>sent.push({id,method,payload}));
  const abort=new AbortController();
  const pending=Array.from({length:4},(_,i)=>mux.request({action:"run_events",runId:id},i===0?abort.signal:undefined).catch(error=>error));
  await assert.rejects(mux.request({action:"run_get",runId:id}),/busy/);
  const stop=mux.request({action:"run_cancel",runId:id,body:Buffer.from("{}")} ).catch(error=>error);
  await assert.rejects(mux.request({action:"run_cancel",runId:id,body:Buffer.from("{}")} ),/busy/);
  abort.abort(new Error("observe-only"));
  assert.equal(sent.at(-1)?.method,83); assert.equal(sent.length,6);
  mux.close(); await Promise.all([...pending,stop]); assert.equal(mux.active,false);
});

test("control responses require ID/method/status and never truncate", async () => {
  let requestId="";
  const mux=new TeamControlMultiplexer(id=>{requestId=id});
  const result=mux.request({action:"run_get",runId:id});
  mux.accept(requestId,21,{eventType:"json",upstreamStatus:200,data:Buffer.from("ignored")},true);
  mux.accept(requestId,82,{eventType:"json",upstreamStatus:409,data:Buffer.from("first")},false);
  mux.accept(requestId,82,{eventType:"json",upstreamStatus:409,data:Buffer.from("last")},true);
  assert.deepEqual(await result,{status:409,body:Buffer.from("firstlast")});
  const oversize=mux.request({action:"run_get",runId:id});
  const rejected=assert.rejects(oversize,/too_large/);
  mux.accept(requestId,82,{eventType:"json",upstreamStatus:200,data:Buffer.alloc(TEAM_CONTROL_BODY_LIMIT+1)},true); await rejected;
});

test("typed client needs explicit negotiation and preserves failed status", async () => {
  let calls=0;
  const transport:TeamControlTransport={teamContextCapabilities:async()=>[],teamControl:async()=>{calls++;return {status:409,body:Buffer.from("raw")}}};
  await assert.rejects(typedTeamClient(transport)("run_get",undefined,{runId:id}),/not_negotiated/); assert.equal(calls,0);
  transport.teamContextCapabilities=async()=>["team-context/v1"];
  assert.equal((await typedTeamClient(transport)("run_get",undefined,{runId:id})).status,409);
});

test("public adapter leaves ordinary requests untouched and blocks team before bridge/billing", async () => {
  const adapter=new PublicTeamTurnAdapter({requiredCapabilities:()=>REQUIRED_TEAM_CAPABILITIES,transport:()=>{throw new Error("must not connect")}});
  const input={request:{model:"gpt-6-astra"},rawBody:"{}",signal:new AbortController().signal,compact:false};
  assert.equal(await adapter.handle(input),null);
  const response=await adapter.handle({...input,request:{model:"team:1"}});
  assert.equal(response?.status,503); assert.equal((await response?.json()).error.code,"team_runtime_capabilities_missing");
});

test("injected public host submits context and observes durable run through typed controls", async () => {
  const calls:string[]=[];
  const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async request=>{
    calls.push(request.action);
    const data=request.action==="project_adopt"?{receipt_id:"receipt"}:request.action==="run_start"?{run_id:id}:{events:[{sequence:1,kind:"verified_terminal",payload:{}}],cursor:1};
    return {status:200,body:Buffer.from(JSON.stringify({success:true,data}))};
  }};
  const adapter=new PublicTeamTurnAdapter({requiredCapabilities:()=>Object.fromEntries(Object.keys(REQUIRED_TEAM_CAPABILITIES).map(key=>[key,true])) as unknown as {[K in keyof typeof REQUIRED_TEAM_CAPABILITIES]:boolean},transport:()=>transport,
    ownerScope:async()=>({owner:{authority:"https://relay.invalid/v1",answerUserId:"answer-fixture",relayUserId:"1"},accountScope:"fixture",generation:1}),
    assertOwnerScope:()=>{},
    prepare:async input=>{assert.equal(input.rawBody," raw-history-bytes ");return {context:{action:"project_adopt",body:Buffer.from("opaque-history")},startBody:receipt=>{assert.equal(receipt.receipt_id,"receipt");return Buffer.from("{}");}}},
    projectEvents:(_run,events)=>({sse:"event: response.completed\ndata: {}\n\n",terminal:events[0]?.kind==="verified_terminal"})});
  const response=await adapter.handle({request:{model:"team:1"},rawBody:" raw-history-bytes ",signal:new AbortController().signal,compact:false});
  assert.match(await response!.text(),/response.completed/); assert.deepEqual(calls,["project_adopt","run_start","run_events"]);
});

test("team catalog retains metadata and excludes inherited physical execution fields", () => {
  const metadata=teamModelMetadata({protocol:"team-context/v1",execution_enabled:false,snapshot_digest:"abc",secret:"not-metadata"});
  const row=isolatedTeamCatalogEntry("team:1","Example",metadata);
  assert.equal(row.kind,"team"); assert.equal(row.shell_type,undefined); assert.equal(row.supported_in_api,false);
  assert.equal(metadata?.snapshot_digest,"abc"); assert.equal(metadata?.secret,undefined);
  const catalog=buildManagedCodexModelCatalog({source:{models:[{slug:"physical",shell_type:"shell_command",apply_patch_tool_type:"freeform",auto_compact_token_limit:9000},{slug:"team:1",team:metadata}]},activeModel:"team:1",managedModels:[{model:"team:1"}],authoritativeManagedModelsOnly:true,preferBaseToolRuntimeMetadata:true});
  const team=catalog?.catalog.models[0]; assert.equal(team?.shell_type,undefined); assert.equal(team?.auto_compact_token_limit,undefined);assert.equal((team?.team as Record<string,unknown>)?.snapshot_digest,"abc");
});

test("public observer cancellation waits for durable role cleanup without business cancel",async()=>{
  const actions:string[]=[];let closed=0,aborted=false,release!:()=>void,entered!:()=>void;
  const enteredRole=new Promise<void>(resolve=>entered=resolve),persisted=new Promise<void>(resolve=>release=resolve);
  const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async request=>{
    actions.push(request.action);return{status:200,body:Buffer.from(JSON.stringify({success:true,data:request.action==="run_start"?{run_id:id}:{receipt_id:"fixture"}}))};}};
  const adapter=new PublicTeamTurnAdapter({requiredCapabilities:()=>Object.fromEntries(Object.keys(REQUIRED_TEAM_CAPABILITIES).map(key=>[key,true])) as never,transport:()=>transport,
    ownerScope:async()=>({owner:{authority:"https://relay.invalid",answerUserId:"a",relayUserId:"1"},accountScope:"fixture",generation:1}),assertOwnerScope(){},
    prepare:async()=>({context:{action:"project_adopt",body:Buffer.from("{}")},startBody:()=>Buffer.from("{}"),
      beforeEvents:async(_run,signal)=>{entered();await new Promise<void>(resolve=>signal.addEventListener("abort",()=>{aborted=true;resolve();},{once:true}));await persisted;throw new Error("observer detached after facts persisted");},
      projectEvents:()=>({sse:"",terminal:false}),close:()=>{closed++;}})});
  const response=await adapter.handle({request:{model:"team:1"},rawBody:"{}",signal:new AbortController().signal,compact:false});await enteredRole;
  const cancel=response!.body!.cancel("disconnect");await Promise.resolve();assert.equal(aborted,true);assert.equal(closed,0);
  release();await cancel;assert.equal(closed,1);assert.deepEqual(actions,["project_adopt","run_start"]);
});

test("disabled sidecar execution keeps project discovery but rejects task sends",async()=>{
  let calls=0;
  const server=createServer((req,res)=>{
    calls++;assert.equal(req.url,"/_codexpp/team/capabilities");
    assert.equal(req.headers["x-codexpp-bridge-local-token"],"local-test");
    res.setHeader("Content-Type","application/json");
    res.end(JSON.stringify({capabilities:["team-context/v1","team-project-metadata/v1"]}));
  });
  await new Promise<void>(resolve=>server.listen(0,"127.0.0.1",resolve));
  const address=server.address();assert.ok(address&&typeof address==="object");
  const client=new AiOpenToolBridgeSidecarClient({sidecar:{bridgeLocalEndpoint:async()=>({host:"127.0.0.1",port:address.port,localToken:"local-test"})} as never,baseURL:"https://relay.invalid",statePath:"fixture-state",keyFile:"fixture-key",deviceID:"fixture-device",clientVersion:"test",platform:"windows",route:()=>({route:"direct"})});
  try {
    assert.deepEqual(await client.teamContextCapabilities(),["team-project-metadata/v1"]);
    for(const action of ["run_start","evaluation_run_start"] as const)
      await assert.rejects(client.teamControl({action,body:Buffer.from("{}")} ),/disabled/);
    assert.equal(calls,1,"execution-off requests never reach the worker");
  } finally {await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});

test("unique public team branch is before ordinary usage capture and proxy",()=>{
  const source=readFileSync(resolve(__dirname,"../../../integration/packages/runtime/src/main.ts.inc"),"utf8");
  const handler=source.slice(source.indexOf("async function handleCodexModelBridgeRequest("),source.indexOf("function sendCodexModelBridgeFailure("));
  assert.ok(handler.indexOf("if (isPublicTeamModel(request.model))") < handler.indexOf("new ClientUsageCapture("));
  assert.ok(handler.indexOf("publicTeamTurnAdapter.handle(") < handler.indexOf("proxyCodexResponseRequest("));
});

test("sidecar typed control crosses only authenticated local IPC with unchanged protobuf",async t=>{
  for (const action of ["run_start", "evaluation_run_start", "command_runtime_register", "handoff_ack_recover", "handoff_ack_validate", "task_budget_recover"] as const) await t.test(action, async () => {
  const rawBody = Buffer.from("{\n\"input\":[]}");
  const body = action === "command_runtime_register" ? Buffer.concat([rawBody, Buffer.alloc(32768 - rawBody.length, 32)]) : rawBody;
  const handoff = action === "handoff_ack_recover" || action === "handoff_ack_validate";
  const selectors=handoff?{runId:id,candidateId:id}:action==="task_budget_recover"?{runId:id,taskId:id}:{};
  const request={action,body,...selectors};
  const expected=Buffer.from(encodeTeamControl(request));let calls=0;
  const server=createServer(async(req,res)=>{
    calls++;assert.equal(req.headers.authorization,undefined);assert.equal(req.headers["x-codexpp-bridge-local-token"],"local-test");
    const config=JSON.parse(Buffer.from(String(req.headers["x-codexpp-bridge-config"]),"base64url").toString());assert.equal(config.team_context_enabled,true);
    if(req.url==="/_codexpp/team/capabilities"){res.setHeader("Content-Type","application/json");res.end(JSON.stringify({capabilities:["team-context/v1",...(action==="handoff_ack_recover"?["team-handoff-ack-recovery/v1"]:action==="handoff_ack_validate"?["team-handoff-ack-validation/v1"]:action==="task_budget_recover"?[TEAM_TASK_BUDGET_RECOVERY_PROTOCOL]:[])]}));return;}
    assert.equal(req.url,"/_codexpp/team/control");const chunks:Buffer[]=[];for await(const chunk of req)chunks.push(Buffer.from(chunk));assert.deepEqual(Buffer.concat(chunks),expected);res.writeHead(409);res.end("{\n\"conflict\":true}");
  });
  await new Promise<void>(resolve=>server.listen(0,"127.0.0.1",resolve));const address=server.address();assert.ok(address&&typeof address==="object");
  const client=new AiOpenToolBridgeSidecarClient({teamContextEnabled:true,sidecar:{bridgeLocalEndpoint:async()=>({host:"127.0.0.1",port:address.port,localToken:"local-test"})} as never,baseURL:"https://relay.invalid",statePath:"fixture-state",keyFile:"fixture-key",deviceID:"fixture-device",clientVersion:"test",platform:"windows",route:()=>({route:"direct"})});
  try {const response=await typedTeamClient(client)(request.action,request.body,selectors);assert.equal(response.status,409);assert.equal(Buffer.from(response.body).toString(),"{\n\"conflict\":true}");assert.equal(calls,2);}
  finally {await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
  });
});

test("direct client control uses dedicated encrypted frame budget and active lifecycle",async()=>{
  const frameType=parse('syntax="proto3";message Frame { uint32 protocol_version=1; string session_id=2; string connection_id=3; string request_id=4; uint32 method=5; uint64 sequence=6; uint64 ack_sequence=7; int64 timestamp_ms=8; bytes nonce=9; bytes ciphertext=10; bytes signature=11; bool final=12; }').root.lookupType("Frame");
  const client=new AiOpenToolBridgeClient({teamContextEnabled:true,baseURL:"https://fixture.invalid",deviceID:"fixture",clientVersion:"test",platform:"windows"});
  let frame:Record<string,unknown>|undefined;
  const connection={session:{id:"session",expiresAt:Date.now()+60000,keys:{wsC2S:Buffer.alloc(32),wsS2C:Buffer.alloc(32),sign:Buffer.alloc(32)}},socket:{readyState:1,send:(bytes:Uint8Array)=>{frame=frameType.toObject(frameType.decode(bytes))},close(){}},connectionID:"connection",clientSequence:0,serverSequence:0,maxFrameBytes:1024,closed:false,teamContextNegotiated:true,teamHandoffAckValidationNegotiated:false,teamTaskBudgetRecoveryNegotiated:false,teamControls:undefined as TeamControlMultiplexer|undefined};
  connection.teamControls=new TeamControlMultiplexer((id,method,payload)=>client["sendFrame"](connection as never,id,method,payload));
  client["ensureConnection"]=(async()=>connection) as never;client["connection"]=connection as never;
  const promise=client.teamControl({action:"run_start",body:Buffer.alloc(TEAM_CONTROL_BODY_LIMIT)});await Promise.resolve();await Promise.resolve();
  assert.equal(frame?.method,82);assert.ok((frame?.ciphertext as Uint8Array).byteLength>1024);assert.equal(client.hasActiveRequests(),true);
  connection.teamControls.accept(String(frame?.requestId),82,{eventType:"json",upstreamStatus:409,data:Buffer.from("raw")},true);
  assert.equal((await promise).status,409);assert.equal(client.hasActiveRequests(),false);
  assert.throws(()=>client["sendFrame"](connection as never,"ordinary-id",20,Buffer.alloc(1024)),/frame_limit/);
  const validation = {action:"handoff_ack_validate" as const,runId:id,candidateId:id,body:Buffer.from("{}")};
  const previous = frame;
  await assert.rejects(client.teamControl(validation), /not_negotiated/); assert.equal(frame,previous);
  connection.teamHandoffAckValidationNegotiated = true;
  const check = client.teamControl(validation);await Promise.resolve();await Promise.resolve();
  assert.notEqual(frame,previous);assert.equal(frame?.method,82);
  connection.teamControls.accept(String(frame?.requestId),82,{eventType:"json",upstreamStatus:422,data:Buffer.from("original-422")},true);
  assert.equal(Buffer.from((await check).body).toString(),"original-422");assert.equal(client.hasActiveRequests(),false);
  const budget = { action: "task_budget_recover" as const, runId: id, taskId: id, body: Buffer.from("{}") };
  const beforeBudget = frame;
  await assert.rejects(client.teamControl(budget), /not_negotiated/); assert.equal(frame, beforeBudget);
  assert.ok(!(await client.teamContextCapabilities()).includes(TEAM_TASK_BUDGET_RECOVERY_PROTOCOL));
  connection.teamTaskBudgetRecoveryNegotiated = true;
  assert.ok((await client.teamContextCapabilities()).includes(TEAM_TASK_BUDGET_RECOVERY_PROTOCOL));
  const budgetCheck = client.teamControl(budget); await Promise.resolve(); await Promise.resolve();
  assert.notEqual(frame, beforeBudget); assert.equal(frame?.method, 82);
  connection.teamControls.accept(String(frame?.requestId), 82, {eventType:"json", upstreamStatus:409, data:Buffer.from("original-decision")}, true);
  assert.equal(Buffer.from((await budgetCheck).body).toString(), "original-decision"); assert.equal(client.hasActiveRequests(),false);
});
