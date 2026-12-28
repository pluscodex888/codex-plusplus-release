import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { DatabaseSync } from "node:sqlite";
import { randomUUID, generateKeyPairSync, verify } from "node:crypto";
import { mkdtempSync, rmSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { resolve, join } from "node:path";
import { TeamVisualDecisionJournal } from "../src/team/team-visual-decision-journal";
import { existingTeamVisualDecisionIdentity } from "../src/team/team-visual-decision-identity";
import { TeamVisualMobileDecisionIPC, validateTeamVisualMobileDecisionParams, validateTeamVisualMobileDecisionResult,
  type TeamVisualMobileDecisionMethod, type TeamVisualMobileDecisionReady, type TeamVisualMobileRevokeReady } from "../src/team/team-visual-mobile-decision-ipc";
import { readTeamVisualMobileDecisionRecord, mobileDecisionKey } from "../src/team/team-visual-mobile-decision-client";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { parseTeamVisualSourceFrame } from "../src/team/team-visual-source-ipc";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamControlRequest, TeamControlResponse } from "../src/team/team-control-protocol";
import { ipcSetup } from "./team-visual-mobile-display-client.test";
import { id, sha } from "./team-visual-design-sources-fixture";
import { TeamVisualMetadataGallery } from "../src/team/team-visual-design-gallery";

// Synthetic server observations only. Real SQLite/Node Ed25519 and production
// mobile display capture/journal are used; no device/phone/person is asserted.
const envelope = (data: unknown): TeamControlResponse => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
const missing = (): TeamControlResponse => ({ status: 404, body: Buffer.from('{"success":false,"error":{"code":"team_visual_decision_not_found","message":"absent"}}') });
async function fixture(t: TestContext, displayed = true, metadata = false) {
  const display = await ipcSetup(t, metadata), { f, guard } = display;
  await display.ipc.call("team.visual_mobile.open", display.open, guard);
  if (displayed) {
    if (TeamVisualMetadataGallery.is(f.gallery)) await f.gallery.prepareOriginals();
    await display.ipc.call("team.visual_mobile.displayed", display.displayed, guard);
  }
  f.clock(f.ports.now!()+10);
  const temp = resolve(process.env.TEMP!); assert.match(temp,/^[DG]:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp,"mobile-decision-")), path = join(root,"facts.sqlite");
  const db = new DatabaseSync(path), journal = new TeamVisualDecisionJournal(db,sha("a"),f.source.projectId);
  const keys = generateKeyPairSync("ed25519"), pem = keys.privateKey.export({type:"pkcs8",format:"pem"});
  let owner = true, signCount = 0, currentVersion = 0;
  const records = new Map<string,any>(), requests:TeamControlRequest[]=[];
  const hooks:{sign?:()=>Promise<void>; send?:(r:TeamControlRequest,s?:AbortSignal)=>Promise<void>; response?:(r:TeamControlRequest,v:TeamControlResponse)=>TeamControlResponse; context?:()=>Promise<void>; capability?:()=>Promise<void>}={};
  const assertCurrent=()=>{if(!owner)throw Error("owner_changed");};
  const identity=existingTeamVisualDecisionIdentity({readExistingKey:()=>Buffer.from(pem),assertHost:assertCurrent});
  const transport={teamContextCapabilities:async()=>{await hooks.capability?.();return["team-context/v1"];},teamControl:async(r:TeamControlRequest,s?:AbortSignal)=>{
    requests.push({...r,body:r.body&&Uint8Array.from(r.body)}); await hooks.send?.(r,s);
    let result:TeamControlResponse;
    if(r.action==="visual_decision_lookup")result=records.has(r.candidateId!)?envelope(records.get(r.candidateId!)):missing();
    else if(r.action==="visual_decision_get"||r.action==="visual_decision_revoke_context"){
      const record=[...records.values()].find(v=>v.decision_id===r.candidateId); assert.ok(record);
      result=r.action==="visual_decision_get"?envelope(record):envelope({schema:"team-visual-revoke-context/v1",project_id:f.source.projectId,
        session_id:"original-approve-session",device_binding_digest:sha("e"),issued_at_ms:f.ports.now!(),expires_at_ms:f.ports.now!()+60000,decision:record});
    }else{
      assert.ok(r.action==="visual_decision_submit"||r.action==="visual_decision_revoke");
      const raw=Buffer.from(r.body!).toString(), body=JSON.parse(raw), revoke=r.action==="visual_decision_revoke", payload=revoke?body.payload:body.native_event_payload;
      assert.equal(verify(null,Buffer.from((revoke?"team-visual-revoke-event/v1\n":"team-visual-user-event/v1\n")+teamBytesDigest(canonicalJSON(payload))),keys.publicKey,Buffer.from(body.device_signature,"base64")),true);
      const value=revoke?payload:body.decision==="approve"?JSON.parse(body.decision_raw):body.reject_payload;
      const decision=revoke?"revoke":body.decision, version=++currentVersion, decisionId=version.toString(16).repeat(32);
      const requirements=revoke?["error","layout"]:value.requirement_ids;
      const record={decision_id:decisionId,scope_id:id("7"),candidate_id:f.candidate.candidate_id,recorded_version:version,decision,
        state_ids:value.state_ids,requirement_ids:requirements,request_raw_sha256:teamBytesDigest(raw),created_at_ms:f.ports.now!(),replayed:false,current_scope_version:version,
        effective_states:value.state_ids.map((state:string)=>({state_id:state,page_id:"page",candidate_id:f.candidate.candidate_id,decision_id:decisionId,
          decision_version:version,manifest_digest:f.candidate.digest,state_inputs_digest:sha("f"),requirement_ids:state==="default"?["layout"]:["error","layout"],state:decision==="approve"?"approved":decision==="reject"?"rejected":"revoked"}))};
      records.set(value.idempotency_key,record); result=envelope(record);
    }
    return hooks.response?.(r,result)??result;
  }};
  const build=(j=journal,noReview=false)=>new TeamVisualMobileDecisionIPC({reviews:noReview?{captureDecision:()=>{throw Error("no old review");}}:display.ipc,now:f.ports.now,
    context:async(project,g)=>{await hooks.context?.();assert.equal(project,j.projectId);g.assertCurrent();return{journal:j,transport,signal:f.abort.signal,assertCurrent};},
    identity:()=>({...identity,sign:async(message,check)=>{await hooks.sign?.();check();signCount++;return identity.sign(message,check);}})});
  const ipc=build(),scope={expectedRuntimeInstanceId:display.scope.expectedRuntimeInstanceId,expectedAppServerInstanceId:display.scope.expectedAppServerInstanceId,threadId:display.scope.threadId};
  const route={routeLeaseId:randomUUID(),routeAuthorizationExpiresAtMs:"18446744073709551615"};
  const prepare=async(decision:"approve"|"reject"="approve")=>await ipc.call("team.visual_mobile.prepare_decision",{...scope,...route,reviewSessionId:f.reviewSessionId,decision},guard) as TeamVisualMobileDecisionReady;
  const tap=(ready:TeamVisualMobileDecisionReady)=>({...scope,routeLeaseId:route.routeLeaseId,projectId:f.source.projectId,reviewSessionId:f.reviewSessionId,presentationId:f.presentationId,
    displayGeneration:1,decision:ready.decision,actionNonce:ready.actionNonce,commandId:randomUUID(),eventId:randomUUID(),inputText:"确认当前设计",tapAtMs:f.ports.now!(),foregroundGeneration:1});
  t.after(()=>{ipc.dispose();db.close();assert.ok(resolve(root).startsWith(temp+"\\"));rmSync(root,{recursive:true,force:true});});
  return{...display,reviews:display.ipc,ipc,scope,route,prepare,tap,requests,records,hooks,journal,path,build,transport,signCount:()=>signCount,changeOwner:()=>{owner=false;}};
}

test("mobile decision production display capture approves original source and full scope using real Ed25519 and durable raw",async t=>{
  const f=await fixture(t),ready=await f.prepare(),event=f.tap(ready);
  assert.equal(ready.expiresAtMs,f.f.ports.now!()+60000);assert.equal(ready.sourceRunId,f.f.source.runId);assert.ok(ready.displayReceiptId);
  const result=await f.ipc.call("team.visual_mobile.decide",event,f.guard);assert.equal(result.schema,"team-visual-decision-recorded/v1");
  const request=f.requests.at(-1)!,raw=Buffer.from(request.body!).toString(),body=JSON.parse(raw),decision=JSON.parse(body.decision_raw);
  assert.equal(request.runId,f.f.source.runId);assert.equal(body.native_event_payload.display_run_id,id("9"));assert.equal(body.native_event_payload.surface_kind,"windows_mobile");
  assert.deepEqual(decision.scope,JSON.parse(f.f.candidate.manifest_raw).scope);assert.deepEqual(decision.state_ids,ready.stateIds);
  assert.equal(decision.idempotency_key,mobileDecisionKey(event.commandId));assert.equal(decision.source_event.client_turn_id,"mobile_visual:"+event.eventId);
  assert.equal(f.journal.read(mobileDecisionKey(event.commandId))?.requestRaw,raw);assert.equal(f.signCount(),1);
});

test("mobile decision reject needs challenge but no display receipt; approve cannot invent one",async t=>{
  const f=await fixture(t,false);await assert.rejects(f.prepare());
  const ready=await f.prepare("reject");assert.equal(ready.displayReceiptId,null);
  await f.ipc.call("team.visual_mobile.decide",f.tap(ready),f.guard);
  const body=JSON.parse(Buffer.from(f.requests.at(-1)!.body!).toString());assert.equal(body.decision_raw,"");assert.equal(body.native_event_payload.display_receipt_id,"");
  assert.deepEqual(body.reject_payload.state_ids,ready.stateIds);
  const shown=await fixture(t,true);assert.equal((await shown.prepare("reject")).displayReceiptId,null);
});

test("mobile metadata missing originals still records a signed reject and its lost ACK recovers by the original journal key only",async t=>{
  const f=await fixture(t,false,true);assert.ok(TeamVisualMetadataGallery.is(f.f.gallery));unlinkSync(f.f.path);
  await assert.rejects(f.f.gallery.prepareOriginals());assert.equal(f.f.inspections(),0);
  await assert.rejects(f.prepare("approve"));assert.equal(f.requests.length,0);assert.equal(f.signCount(),0);
  const ready=await f.prepare("reject"),event=f.tap(ready);assert.equal(ready.displayReceiptId,null);
  f.hooks.response=(r,v)=>{if(r.action==="visual_decision_submit")throw Error("metadata reject ACK lost");return v;};
  await assert.rejects(f.ipc.call("team.visual_mobile.decide",event,f.guard),/ACK lost/);
  const stored=f.journal.read(mobileDecisionKey(event.commandId));assert.equal(stored?.state,"sent");
  const raw=Buffer.from(f.requests[0].body!).toString(),body=JSON.parse(raw);assert.equal(stored?.requestRaw,raw);
  assert.equal(body.decision,"reject");assert.equal(body.decision_raw,"");assert.equal(body.native_event_payload.display_receipt_id,"");
  assert.deepEqual(body.reject_payload.state_ids,ready.stateIds);assert.equal(body.native_event_payload.surface_kind,"windows_mobile");
  f.ipc.dispose();const db=new DatabaseSync(f.path),restarted=f.build(new TeamVisualDecisionJournal(db,sha("a"),f.f.source.projectId),true);
  try {const result=await restarted.call("team.visual_mobile.decide",{...event,routeLeaseId:randomUUID(),actionNonce:randomUUID()},f.guard);
    assert.equal(result.schema,"team-visual-decision-recorded/v1");assert.deepEqual(f.requests.map(r=>r.action),["visual_decision_submit","visual_decision_lookup"]);
    assert.equal(f.signCount(),1);assert.equal(f.f.signatures(),0);assert.equal(f.f.requests.length,1);
  }finally{restarted.dispose();db.close();}
});

test("mobile metadata bytes failure after a prepared approve nonce blocks its tap before any new signature or journal reservation",async t=>{
  const f=await fixture(t,true,true),event=f.tap(await f.prepare("approve"));
  writeFileSync(f.f.path,Buffer.from("changed original"));
  await assert.rejects(f.ipc.call("team.visual_mobile.decide",event,f.guard));
  assert.equal(f.journal.read(mobileDecisionKey(event.commandId)),undefined);assert.equal(f.requests.length,0);assert.equal(f.signCount(),0);
  const reject=await f.prepare("reject");await f.ipc.call("team.visual_mobile.decide",f.tap(reject),f.guard);
  assert.equal(f.requests.length,1);assert.equal(JSON.parse(Buffer.from(f.requests[0].body!).toString()).decision,"reject");
});

test("mobile metadata approve preparation after a receipt reports classified byte failure and preserves the earlier reject nonce",async t=>{
  const f=await fixture(t,true,true),ready=await f.prepare("reject"),event=f.tap(ready);
  writeFileSync(f.f.path,Buffer.from("changed after real receipt"));
  await assert.rejects(f.prepare("approve"),{code:"VISUAL_ORIGINALS_UNAVAILABLE"});
  assert.equal(f.requests.length,0);assert.equal(f.signCount(),0);
  await f.ipc.call("team.visual_mobile.decide",event,f.guard);
  assert.equal(f.journal.read(mobileDecisionKey(event.commandId))?.state,"recorded");
  assert.equal(f.signCount(),1);assert.equal(JSON.parse(Buffer.from(f.requests[0].body!).toString()).decision,"reject");
  const changedOwner=await fixture(t,true,true);
  writeFileSync(changedOwner.f.path,Buffer.from("changed original"));changedOwner.f.changeOwner();
  await assert.rejects(changedOwner.prepare("approve"),error=>(error as {code?:string}).code!=="VISUAL_ORIGINALS_UNAVAILABLE");
  assert.equal(changedOwner.requests.length,0);assert.equal(changedOwner.signCount(),0);
});

test("mobile decision unknown ACK and restart only GET original command; no sign, version advance or rePOST",async t=>{
  const f=await fixture(t),event=f.tap(await f.prepare());f.hooks.response=(r,v)=>{if(r.action==="visual_decision_submit")throw Error("lost ACK");return v;};
  await assert.rejects(f.ipc.call("team.visual_mobile.decide",event,f.guard),/lost ACK/);assert.equal(f.journal.read(mobileDecisionKey(event.commandId))?.state,"sent");
  f.ipc.dispose();const db=new DatabaseSync(f.path),restarted=f.build(new TeamVisualDecisionJournal(db,sha("a"),f.f.source.projectId));
  try{const response=await restarted.call("team.visual_mobile.decide",{...event,routeLeaseId:randomUUID(),actionNonce:randomUUID()},f.guard);
    assert.equal(response.schema,"team-visual-decision-recorded/v1");assert.deepEqual(f.requests.map(r=>r.action),["visual_decision_submit","visual_decision_lookup"]);assert.equal(f.signCount(),1);
  }finally{restarted.dispose();db.close();}
});

test("mobile decision close before prepare and during context/sign/capability awaits invalidates without sending",async t=>{
  for(const phase of ["before","context","sign","capability"])await t.test(phase,async t=>{
    const f=await fixture(t),close=()=>f.ipc.call("team.visual_mobile.decision_close",{...f.scope,routeLeaseId:f.route.routeLeaseId},f.guard);
    if(phase==="before"){await close();await assert.rejects(f.prepare());return;}
    const event=f.tap(await f.prepare());f.hooks[phase as "context"|"sign"|"capability"]=async()=>{await close();};
    await assert.rejects(f.ipc.call("team.visual_mobile.decide",event,f.guard));assert.equal(f.requests.length,0);
    const row=f.journal.read(mobileDecisionKey(event.commandId));if(phase==="capability")assert.equal(row?.state,"sent");else assert.equal(row,undefined);
  });
});

test("mobile decision in-flight POST abort retains sent fact; new route can only lookup",async t=>{
  const f=await fixture(t),event=f.tap(await f.prepare());let entered!:()=>void;const pending=new Promise<void>(r=>entered=r);
  f.hooks.send=async(r,signal)=>{if(r.action!=="visual_decision_submit")return;entered();await new Promise<void>((_,reject)=>signal!.addEventListener("abort",()=>reject(Error("route aborted")),{once:true}));};
  const write=f.ipc.call("team.visual_mobile.decide",event,f.guard);const rejected=assert.rejects(write,/route aborted/);await pending;
  await f.ipc.call("team.visual_mobile.decision_close",{...f.scope,routeLeaseId:f.route.routeLeaseId},f.guard);await rejected;
  assert.equal(f.journal.read(mobileDecisionKey(event.commandId))?.state,"sent");
  await assert.rejects(f.ipc.call("team.visual_mobile.decide",{...event,routeLeaseId:randomUUID()},f.guard),/RECONCILE_REQUIRED/);
  assert.deepEqual(f.requests.map(r=>r.action),["visual_decision_submit","visual_decision_lookup"]);
});

test("mobile revoke uses fresh device context and original approve session without old review; records NA sorted states",async t=>{
  const f=await fixture(t);await f.ipc.call("team.visual_mobile.decide",f.tap(await f.prepare()),f.guard);
  const original=[...f.records.values()][0];
  // Remove only the display capture. Independent decision owner transport lives.
  f.ipc.dispose();const ipc=f.build(f.journal,true);t.after(()=>ipc.dispose());
  const ready=await ipc.call("team.visual_mobile.prepare_revoke",{...f.scope,...f.route,projectId:f.f.source.projectId,decisionId:original.decision_id,stateIds:["error","default"]},f.guard) as TeamVisualMobileRevokeReady;
  assert.deepEqual(ready.stateIds,["default","error"]);
  const event={...f.scope,routeLeaseId:f.route.routeLeaseId,projectId:f.f.source.projectId,actionNonce:ready.actionNonce,commandId:randomUUID(),eventId:randomUUID(),inputText:"撤回",tapAtMs:f.f.ports.now!(),foregroundGeneration:2};
  await ipc.call("team.visual_mobile.revoke",event,f.guard);const request=f.requests.at(-1)!,body=JSON.parse(Buffer.from(request.body!).toString());
  assert.equal(request.runId,undefined);assert.equal(body.payload.session_id,"original-approve-session");assert.equal(body.payload.device_binding_digest,sha("e"));
  assert.deepEqual(body.payload.state_ids,["default","error"]);assert.equal(body.payload.surface_kind,"windows_mobile");assert.equal(f.journal.read(mobileDecisionKey(event.commandId))?.sourceRunId,"");
});

test("mobile decision late prepare_revoke cannot resurrect route closed during server read",async t=>{
  const f=await fixture(t);await f.ipc.call("team.visual_mobile.decide",f.tap(await f.prepare()),f.guard);const record=[...f.records.values()][0];
  f.hooks.send=async r=>{if(r.action==="visual_decision_revoke_context")await f.ipc.call("team.visual_mobile.decision_close",{...f.scope,routeLeaseId:f.route.routeLeaseId},f.guard);};
  await assert.rejects(f.ipc.call("team.visual_mobile.prepare_revoke",{...f.scope,...f.route,projectId:f.f.source.projectId,decisionId:record.decision_id,stateIds:record.state_ids},f.guard));
});

test("mobile decision scope, expiry, original review close and account changes reject before signature",async t=>{
  for(const kind of ["identity","project","route","expiry","owner","review"])await t.test(kind,async t=>{
    const f=await fixture(t),event=f.tap(await f.prepare());let guard=f.guard;
    if(kind==="identity")guard={...guard,identity:{}};if(kind==="project")event.projectId=id("0");if(kind==="route")event.routeLeaseId=randomUUID();
    if(kind==="expiry")f.f.clock(f.f.ports.now!()+60000);if(kind==="owner")f.changeOwner();
    if(kind==="review")await f.reviews.call("team.visual_mobile.close",{...f.scope,leaseId:f.displayed.leaseId,galleryId:f.displayed.galleryId,reviewSessionId:f.f.reviewSessionId},guard);
    await assert.rejects(f.ipc.call("team.visual_mobile.decide",event,guard));assert.equal(f.signCount(),0);assert.equal(f.requests.length,0);
  });
});

test("mobile decision strict private selectors reject raw/sign/unsafe scopes/getters and U64 overflow",()=>{
  const p={expectedRuntimeInstanceId:randomUUID(),expectedAppServerInstanceId:randomUUID(),threadId:"thread",reviewSessionId:randomUUID(),decision:"approve",routeLeaseId:randomUUID(),routeAuthorizationExpiresAtMs:"18446744073709551615"};
  assert.deepEqual(validateTeamVisualMobileDecisionParams("team.visual_mobile.prepare_decision",p),p);
  for(const extra of [{raw:"{}"},{signature:"bad"},{routeAuthorizationExpiresAtMs:18446744073709551615},{routeAuthorizationExpiresAtMs:"18446744073709551616"},{projectId:id("1")}])assert.throws(()=>validateTeamVisualMobileDecisionParams("team.visual_mobile.prepare_decision",{...p,...extra}));
  const getter={...p};Object.defineProperty(getter,"decision",{get(){throw Error("getter ran");}});assert.throws(()=>validateTeamVisualMobileDecisionParams("team.visual_mobile.prepare_decision",getter),/INVALID_INPUT/);
});

test("mobile decision raw reply rejects duplicate/null/rounded integers/order/old different decision and mismatched SHA",async t=>{
  for(const kind of ["duplicate","fraction","unsafe","null","order","different","sha"])await t.test(kind,async t=>{
    const f=await fixture(t),event=f.tap(await f.prepare());f.hooks.response=(r,v)=>{
      if(r.action!=="visual_decision_submit")return v;let raw=Buffer.from(v.body).toString();const data=JSON.parse(raw);
      if(kind==="duplicate")raw=raw.replace('"success":true','"success":true,"success":true');
      else if(kind==="fraction")raw=raw.replace('"recorded_version":1','"recorded_version":1.0000000000000001');
      else if(kind==="unsafe")raw=raw.replace('"recorded_version":1','"recorded_version":9007199254740993');
      else{if(kind==="null")data.data.effective_states=null;if(kind==="order")data.data.effective_states.reverse();if(kind==="different")data.data.effective_states[0].decision_id=id("f");if(kind==="sha")data.data.request_raw_sha256=sha("0");raw=JSON.stringify(data);}
      return{...v,body:Buffer.from(raw)};
    };await assert.rejects(f.ipc.call("team.visual_mobile.decide",event,f.guard));assert.equal(f.journal.read(mobileDecisionKey(event.commandId))?.state,"sent");
  });
});

test("mobile account registry journal opens without workspace/run and persists only its own project facts",async t=>{
  const temp=resolve(process.env.TEMP!),root=mkdtempSync(join(temp,"decision-registry-"));let calls=0;
  const create=()=>new TeamPublicWorkspaceRegistry({localAppData:root,accountScope:sha("a"),openDatabase:path=>new DatabaseSync(path),createFile:()=>{calls++;throw Error("no workspace writes");}});
  const registry=create();try{const journal=registry.mobileVisualDecisionJournal(id("b"));assert.equal(journal.projectId,id("b"));assert.equal(journal.read("mobile_decision:"+randomUUID()),undefined);assert.equal(calls,0);}finally{registry.close();}
  assert.ok(resolve(root).startsWith(temp+"\\"));rmSync(root,{recursive:true,force:true});
});

test("mobile decision consumes frozen public exact JSON golden vectors with private route fields added only by Host",async t=>{
  const fixture=JSON.parse(readFileSync("packages/runtime/test/fixtures/team-visual-mobile-decision-wire.json","utf8"));
  for(const vector of fixture.cases)await t.test(vector.name,()=>{
    const check=()=>{
      if(Buffer.byteLength(vector.raw)>65536)throw Error("budget");parseTeamVisualSourceFrame(vector.raw);
      const v=JSON.parse(vector.raw),method=vector.action.replace("team.visual_review.","team.visual_mobile.") as TeamVisualMobileDecisionMethod;
      if(vector.direction==="request"){
        if(method.endsWith(".prepare_decision")||method.endsWith(".prepare_revoke")){v.routeLeaseId="99999999-9999-4999-8999-999999999999";v.routeAuthorizationExpiresAtMs="18446744073709551615";}
        if(method.endsWith(".decide")||method.endsWith(".revoke"))v.routeLeaseId="99999999-9999-4999-8999-999999999999";
        validateTeamVisualMobileDecisionParams(method,v);
      }else{
        const p={expectedRuntimeInstanceId:randomUUID(),expectedAppServerInstanceId:randomUUID(),threadId:"thread",projectId:v.projectId,reviewSessionId:v.reviewSessionId,
          decision:v.decision,commandId:v.commandId,eventId:v.eventId,decisionId:v.record?.decision_id,stateIds:v.stateIds};
        validateTeamVisualMobileDecisionResult(method,v,p);
      }
    };
    if(vector.valid)assert.doesNotThrow(check);else assert.throws(check);
  });
});

test("mobile decision main project hint does not refresh ordinary threads and fences async owner before read-only DB proof",async()=>{
  const ts=await import("typescript"),{runInNewContext}=await import("node:vm");
  const raw=readFileSync("packages/runtime/src/main.ts","utf8"),ast=ts.createSourceFile("main.ts",raw,ts.ScriptTarget.Latest,true);
  const node=ast.statements.find(n=>ts.isFunctionDeclaration(n)&&n.name?.text==="currentTeamVisualMobileDecisionProject");assert.ok(node);
  let known=false,refreshes=0,proofs=0,ownerCurrent=true;const owner={accountScope:sha("a")};
  const client={teamAccountScope:async()=>{refreshes++;return owner;},isTeamAccountScopeCurrent:()=>ownerCurrent};
  const context={TEAM_VISUAL_MOBILE_DECISION_IPC_ENABLED:true,TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_IPC_ENABLED:false,TEAM_CONTEXT_TRANSPORT_ENABLED:true,process:{env:{LOCALAPPDATA:"D:/team-scratch/synthetic"}},isAbsolute:()=>true,
    currentAiOpenToolBridgeClient:()=>client,currentTeamBridgeClient:()=>client,currentOfficialClientRuntimeFingerprintSelection:()=>({mode:"exact",rule:{id:"chatgpt-26.911.7940"}}),
    WINDOWS_TEAM_SCHEMA_FINGERPRINT:{fingerprintId:"chatgpt-26.911.7940"},getActiveAgentProvider:()=>"relay",getAgentProviderConfigForBridge:()=>({}),isAiOpenToolBenefitRelayConfig:()=>true,
    optionalRequire:()=>({DatabaseSync:class{constructor(_path:string,options:{readOnly:boolean}){assert.equal(options.readOnly,true);}}}),
    readTeamDirectReturnHint:()=>known,readTeamVisualDecisionProject:(_root:string,account:string,_thread:string,open:(p:string)=>unknown,check:()=>void)=>{check();assert.equal(account,owner.accountScope);open("synthetic-existing");proofs++;return id("e");}};
  const compiled=ts.transpileModule(node.getText(ast),{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.CommonJS}}).outputText;
  const hint=runInNewContext(compiled+'\ncurrentTeamVisualMobileDecisionProject',context) as (thread:string)=>Promise<string|undefined>;
  assert.equal(await hint("ordinary"),undefined);assert.equal(refreshes,0);known=true;assert.equal(await hint("team"),id("e"));assert.equal(proofs,1);
  client.teamAccountScope=async()=>{refreshes++;ownerCurrent=false;return owner;};assert.equal(await hint("team"),undefined);assert.equal(proofs,1);
  context.TEAM_VISUAL_MOBILE_DECISION_IPC_ENABLED=false;assert.equal(await hint("team"),undefined);assert.equal(refreshes,2);
  ownerCurrent=true;client.teamAccountScope=async()=>{refreshes++;return owner;};context.TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_IPC_ENABLED=true;
  assert.equal(await hint("team"),id("e"));assert.equal(proofs,2);assert.equal(refreshes,3);
});
