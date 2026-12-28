import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync, unlinkSync, renameSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { canonicalJSON, teamBytesDigest, teamJSONDigest } from "../src/team/team-context-protocol";
import { TeamContextStore, ReadOnlyTeamHandoffFile } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamPreToolGate, type TeamToolAuthority, type TeamToolOperation } from "../src/team/team-pre-tool-gate";
import { TeamOwnedToolDispatcher, type OwnedTeamToolCall } from "../src/team/team-owned-tool-dispatcher";
import { TeamTaskFilePolicy, parseTeamTaskFilePolicy } from "../src/team/team-task-file-policy";
import { taskFileDispatcherContext, type TeamTaskFileDispatcherOptions } from "../src/team/team-task-file-dispatcher";
import { evaluateTeamTaskFiles, measureTeamTaskFiles } from "../src/team/team-task-file-measurement";
import { parseTeamTaskFileSpec, parseTeamTaskFileArgs, parseTeamTaskFileAdmission } from "../src/team/team-task-file-contract";

const path = (name:string)=>resolve("packages/runtime/test/fixtures/team-task-file-v1",name);
const golden=(name:string)=>readFileSync(path(name+".json"),"utf8");
function fixture(t:TestContext){
  const temp=resolve(process.env.TEMP??"");assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,"task-file-")),project=join(root,"project"),dbPath=join(root,"sync.sqlite");
  mkdirSync(join(project,"verification"),{recursive:true});
  const body=golden("policy"),p=JSON.parse(body),b=JSON.parse(golden("binding")),digest=teamBytesDigest(body);
  writeFileSync(join(project,p.spec.path),p.spec.body);writeFileSync(join(project,"README.md"),readFileSync(path("README-input.txt")));
  const content={ready:true,project_id:b.project_id,run_id:p.run_id,task_id:p.task_id,workspace_epoch:p.workspace_epoch,
    input_snapshot_id:p.input_snapshot_id,input_digest:"a".repeat(64),acceptance_ids:p.reviewer_coverage.map((v:any)=>v.acceptance_id),allowed_tools:["verify_task_files"],
    role_snapshot:{role_key:"reviewer",effective_model:"gpt-6.1-sol",reasoning_effort:"high"},review_targets:[p.target],inputs:[
      {key:"task_file_policy_"+teamBytesDigest(p.target.task_id+"\0"+p.spec_origin.input_ref),source:p.spec_origin.input_ref,version:digest,digest,state:"loaded",body},
      {key:"history",source:"history:committed",state:"loaded",body:{score:0.25}},
    ]};
  const bundle={...content,bundle_digest:teamBytesDigest(canonicalJSON(content))};
  const grant={run_id:b.run_id,task_id:b.task_id,grant_id:b.grant_id,grant_token:"synthetic-only",client_instance_id:b.client_instance_id,
    model:"gpt-6.1-sol",reasoning_effort:"high",bundle_digest:bundle.bundle_digest};
  const policy=new TeamTaskFilePolicy(bundle,grant,b.workspace_epoch,1),physical=resolvePhysicalWorkspace(project);
  const registration={accountScope:teamBytesDigest("task-file-fixture-account"),workspaceId:b.workspace_id,workspaceEpoch:b.workspace_epoch,projectKey:"file-fixture",physical};
  let db=new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;
  let store=new TeamContextStore(db,registration,new ReadOnlyTeamHandoffFile(join(project,".aiopentool","HANDOFF.json")));
  const authority:TeamToolAuthority={ownerScope:registration.accountScope,authGeneration:"file-generation",executionId:b.run_id,workspaceEpoch:b.workspace_epoch,
    grantId:b.grant_id,grantRevision:"1",assignmentRevision:"1",expiresAtMs:Date.now()+30000,frozen:false,allowedTools:["verify_task_files"],allowedEffects:["read"],
    canonicalWriteRoots:[],allowedProcessHandles:[],executionBoundaryVerified:true,stdinBoundaryVerified:false};
  const call:OwnedTeamToolCall={threadId:"file-thread",turnId:"file-turn",callId:"file-call",tool:"team_verify_task_files",args:JSON.parse(golden("request"))};
  const key=teamBytesDigest(canonicalJSON([grant.run_id,grant.task_id,call.threadId,call.turnId,call.callId]));
  const remote={bindingRaw:"",state:"admitted",admits:0,results:[] as string[],loseAdmission:false,loseResult:false,omitReceipt:false};
  const metrics={mapped:0,executed:0,ownerActive:true,afterRead:undefined as ((path:string)=>void)|undefined,
    afterMeasure:undefined as (()=>void)|undefined,barrier:undefined as Promise<void>|undefined,onExecution:undefined as (()=>void)|undefined};
  const abort=new AbortController();let options:TeamTaskFileDispatcherOptions,dispatcher:TeamOwnedToolDispatcher;
  const operation=(input:OwnedTeamToolCall,id:string):TeamToolOperation=>({operationId:id,ownerScope:registration.accountScope,authGeneration:authority.authGeneration,
    executionId:authority.executionId,workspaceEpoch:authority.workspaceEpoch,grantId:authority.grantId,grantRevision:"1",assignmentRevision:"1",tool:input.tool,
    effect:"read",canonicalPaths:[resolve(project,p.spec.path),resolve(project,"README.md")],args:input.args});
  function connect(){
    options={policy,journal:store.taskFileJournal(),authGeneration:authority.authGeneration,projectId:b.project_id,workspaceId:b.workspace_id,workspaceEpoch:b.workspace_epoch,planVersion:1,workerEpoch:1};
    const gate=new TeamPreToolGate(()=>authority,store,()=>{});
    dispatcher=new TeamOwnedToolDispatcher({grant,gate,journal:store,taskFiles:options,toolAliases:{team_verify_task_files:"verify_task_files"},
      assertOwnerScope(){if(!metrics.ownerActive)throw Error("owner revoked");},operation(input,id){metrics.mapped++;return operation(input,id);},
      async execute(input){metrics.executed++;metrics.onExecution?.();if(metrics.barrier)await metrics.barrier;
        const context=taskFileDispatcherContext(options,grant,key,input.args);assert.equal(options.journal.operation(context)!.started,true);
        const facts=measureTeamTaskFiles({physical,selected:policy.select(input.args),admission:options.journal.admission(context)!,signal:abort.signal,
          assertAuthority:()=>gate.assertAuthorized(operation(input,key)),afterRead:metrics.afterRead});metrics.afterMeasure?.();
        return{success:true,contentItems:[{type:"inputText" as const,text:JSON.stringify({status:facts.status})}],operationFacts:facts};
      },transport:{teamContextCapabilities:async()=>["team-context/v1"],teamControl:async request=>{
        const requestBody=JSON.parse(Buffer.from(request.body!).toString("utf8"));assert.equal(request.runId,grant.run_id);
        if(request.action==="operation_admit"){
          remote.admits++;assert.equal(requestBody.tool_name,"verify_task_files");assert.deepEqual(requestBody.arguments,call.args);
          const binding=JSON.stringify({...b,operation_key:requestBody.operation_key,bundle_digest:bundle.bundle_digest});
          if(remote.bindingRaw)assert.equal(binding,remote.bindingRaw);else remote.bindingRaw=binding;
          if(remote.loseAdmission){remote.loseAdmission=false;throw Error("admission ACK lost");}
          return{status:200,body:Buffer.from(JSON.stringify({success:true,data:{operation_id:b.operation_id,operation_key:requestBody.operation_key,state:remote.state,
            task_file_admission:{schema:"team-task-file-admission/v1",binding_json:binding,binding_sha256:teamBytesDigest(binding)}}}))};
        }
        assert.equal(request.action,"operation_result");assert.equal(requestBody.operation_id,b.operation_id);
        const raw=canonicalJSON(requestBody);if(remote.results.length)assert.equal(raw,remote.results[0]);remote.results.push(raw);remote.state=requestBody.state;
        if(remote.loseResult){remote.loseResult=false;throw Error("result ACK lost");}
        const receipt={schema:"team-task-file-receipt/v1",operation_id:b.operation_id,operation_key:key,binding_digest:teamBytesDigest(remote.bindingRaw),
          result_digest:teamJSONDigest(JSON.stringify(requestBody.result)),state:requestBody.state};
        return{status:200,body:Buffer.from(JSON.stringify({success:true,...(remote.omitReceipt?{}:{task_file_receipt:receipt})}))};
      }}});
  }
  connect();t.after(()=>{store.close();assert.ok(resolve(root).startsWith(temp+"\\"));/* retain bounded fixture for evidence */});
  return{project,policy,grant,call,key,remote,metrics,authority,abort,operation,registration,bundle,
    get store(){return store;},get db(){return db;},get options(){return options;},get dispatcher(){return dispatcher;},
    context(){return taskFileDispatcherContext(options,grant,key,call.args);},
    reopen(){store.close();db=new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;store=new TeamContextStore(db,registration,new ReadOnlyTeamHandoffFile(join(project,".aiopentool","HANDOFF.json")));connect();},
  };
}

test("task file shared byte fixtures and pure parity (not execution evidence)",async t=>{
  const raw=readFileSync(path("parity.json"));assert.equal(teamBytesDigest(raw),"a09c65d30fc46a800cb54f6282f930f09c1691f12a229f51a2a7c41422b895d7");
  const data=JSON.parse(raw.toString("utf8"));assert.equal(data.execution_evidence,false);
  for(const v of data.vectors)await t.test(v.name,()=>assert.deepEqual(evaluateTeamTaskFiles(parseTeamTaskFileSpec(v.spec_raw),v.source_files,v.files),{checks:v.expected_checks,status:v.expected_status}));
  for(const v of data.invalid_specs)await t.test(v.name,()=>assert.throws(()=>parseTeamTaskFileSpec(new TextDecoder("utf8",{fatal:true}).decode(Buffer.from(v.raw_base64,"base64")))));
});
test("task file golden strict policy/admission preserves independent authority and fractional history",t=>{
  const f=fixture(t),context={...f.context(),operationKey:JSON.parse(golden("binding")).operation_key,bundleDigest:JSON.parse(golden("binding")).bundle_digest};
  const admission=JSON.stringify({success:true,data:{operation_id:JSON.parse(golden("binding")).operation_id,operation_key:context.operationKey,state:"admitted",task_file_admission:JSON.parse(golden("admission"))}});
  assert.equal(parseTeamTaskFileAdmission(admission,context).remoteState,"admitted");
  assert.throws(()=>parseTeamTaskFileArgs({...f.call.args as object,mode:"self"}));
  assert.throws(()=>parseTeamTaskFilePolicy(golden("policy")+" ",f.context().policyDigest));
  const selected=f.policy.select(f.call.args);selected.policy.files[0].source_sha256="0".repeat(64);
  assert.notEqual(f.policy.select(f.call.args).policy.files[0].source_sha256,"0".repeat(64));
});
test("task file actual bytes complete only after independent receipt",async t=>{
  const f=fixture(t),reply=await f.dispatcher.execute(f.call);assert.equal(reply.success,true);assert.equal(reply.operationFacts,undefined);
  const result=JSON.parse(f.remote.results[0]).result;assert.equal(result.facts.status,"pass");assert.deepEqual(result.facts.files,JSON.parse(golden("result")).facts.files);
  assert.deepEqual(f.store.pendingOutbox(),[]);assert.equal(f.metrics.executed,1);assert.equal(f.options.journal.operation(f.context())!.state,"completed");
  const note=JSON.parse((reply.contentItems.at(-1) as any).text);assert.equal(note.receipt.schema,"team-task-file-receipt/v1");
  assert.equal(note.evidence.version,teamJSONDigest(JSON.stringify(result)));assert.equal(JSON.stringify(result).includes("team-tool-evidence"),false);
});
test("task file stable missing, large and source changes are completed failures",async t=>{
  for(const kind of ["missing","too_large","wrong_hash"])await t.test(kind,async sub=>{
    const f=fixture(sub),file=join(f.project,"README.md");if(kind==="missing")unlinkSync(file);else writeFileSync(file,kind==="too_large"?Buffer.alloc(65537):"new bytes");
    await f.dispatcher.execute(f.call);const result=JSON.parse(f.remote.results[0]).result;assert.equal(result.success,true);assert.equal(result.facts.status,"fail");
    assert.equal(result.facts.files[0].state,kind==="wrong_hash"?"loaded":kind);assert.ok(result.facts.checks.every((v:any)=>v.status==="fail"));
  });
});
test("task file mutation and cancellation during actual measurement remain unknown",async t=>{
  for(const kind of ["file_changed","canceled"])await t.test(kind,async sub=>{
    const f=fixture(sub);f.metrics.afterRead=name=>{if(name==="README.md"){if(kind==="canceled")f.abort.abort();else writeFileSync(join(f.project,name),"changed while measuring");}};
    await assert.rejects(f.dispatcher.execute(f.call),new RegExp(kind));assert.equal(f.options.journal.operation(f.context())!.state,"unknown");
    assert.deepEqual(JSON.parse(f.remote.results[0]).result,{success:false,error_code:kind});f.reopen();await assert.rejects(f.dispatcher.execute(f.call));assert.equal(f.metrics.executed,1);
  });
});
test("task file lost admission ACK preserves explicit never_started through SQLite reopen",async t=>{
  const f=fixture(t);f.remote.loseAdmission=true;await assert.rejects(f.dispatcher.execute(f.call),/admission ACK lost/);
  assert.equal(f.options.journal.operation(f.context())!.started,false);assert.equal(f.metrics.executed,0);f.reopen();await f.dispatcher.execute(f.call);assert.equal(f.metrics.executed,1);
});
test("task file lost result ACK restores frozen result after expiry and changed files",async t=>{
  const f=fixture(t);f.remote.loseResult=true;await assert.rejects(f.dispatcher.execute(f.call),/result ACK lost/);
  assert.equal(f.remote.results.length,1);const saved=f.store.pendingOutbox()[0];f.authority.expiresAtMs=Date.now()-1;
  writeFileSync(join(f.project,"README.md"),"different now");f.reopen();const mapped=f.metrics.mapped;
  const recovered=await f.dispatcher.reconcileTaskFiles(f.call);assert.equal(f.metrics.mapped,mapped);assert.equal(f.metrics.executed,1);assert.deepEqual(f.store.pendingOutbox(),[]);
  assert.equal(JSON.parse((recovered.reply!.contentItems.at(-1) as any).text).receipt.schema,"team-task-file-receipt/v1");
  assert.equal(f.db.prepare("SELECT payload FROM team_outbox WHERE event_id=?").get(f.key)!.payload,saved.payload);
});
test("task file missing receipt cannot ACK and prepared/unknown cannot borrow completed outbox",async t=>{
  const f=fixture(t);f.remote.omitReceipt=true;await assert.rejects(f.dispatcher.execute(f.call));const pending=f.store.pendingOutbox()[0];assert.ok(pending);
  await assert.rejects(f.dispatcher.deliverResult(f.key,pending.payload+" "));
  f.remote.omitReceipt=false;f.db.prepare("UPDATE team_operations SET state='prepared' WHERE operation_id=?").run(f.key);
  await assert.rejects(f.dispatcher.deliverResult(f.key,pending.payload));
  f.db.prepare("UPDATE team_operations SET state='unknown' WHERE operation_id=?").run(f.key);await assert.rejects(f.dispatcher.deliverResult(f.key,pending.payload));
  f.db.prepare("UPDATE team_operations SET state='completed' WHERE operation_id=?").run(f.key);await f.dispatcher.deliverResult(f.key,pending.payload);assert.deepEqual(f.store.pendingOutbox(),[]);
});
test("task file concurrent duplicate cannot change claimed winner to unknown",{timeout:10000},async t=>{
  const f=fixture(t);let release!:()=>void,began!:()=>void;const started=new Promise<void>(r=>began=r);f.metrics.onExecution=began;f.metrics.barrier=new Promise<void>(r=>release=r);
  const first=f.dispatcher.execute(f.call),second=f.dispatcher.execute(f.call),settled=Promise.allSettled([first,second]);
  try{await started;await Promise.race([first.catch(()=>{}),second.catch(()=>{})]);assert.equal(f.metrics.executed,1);assert.equal(f.remote.results.length,0);
    assert.equal(f.options.journal.operation(f.context())!.state,"prepared");}finally{release();}
  assert.equal((await settled).filter(v=>v.status==="fulfilled").length,1);assert.equal(f.options.journal.operation(f.context())!.state,"completed");
});
test("task file expired/NULL/started original operations cannot remeasure",async t=>{
  for(const kind of ["expired","legacy","started"])await t.test(kind,async sub=>{
    const f=fixture(sub);f.remote.loseAdmission=true;await assert.rejects(f.dispatcher.execute(f.call));await f.dispatcher.reconcileTaskFiles(f.call);
    if(kind==="expired")f.authority.expiresAtMs=Date.now()-1;else f.db.prepare("UPDATE team_operations SET file_started=? WHERE operation_id=?").run(kind==="legacy"?null:1,f.key);
    f.reopen();await assert.rejects(f.dispatcher.execute(f.call));assert.equal(f.metrics.executed,0);assert.equal(f.options.journal.operation(f.context())!.state,"prepared");
  });
});
test("task file post-measurement authority revocation cannot complete",async t=>{
  const f=fixture(t);f.metrics.afterMeasure=()=>{f.authority.frozen=true;};await assert.rejects(f.dispatcher.execute(f.call));
  assert.equal(f.options.journal.operation(f.context())!.state,"unknown");assert.deepEqual(JSON.parse(f.remote.results[0]).result,{success:false,error_code:"execution_unknown"});
});

test("task file actual raw reads preserve binary, BOM, astral, CRLF, NUL and empty bytes",async t=>{
  const parity=JSON.parse(readFileSync(path("parity.json"),"utf8"));
  for(const name of ["binary_sha_valid_utf8_checks_fail","bom_crlf_cjk_astral_nul","empty_file_exact_empty"])await t.test(name,sub=>{
    const f=fixture(sub),v=parity.vectors.find((v:any)=>v.name===name),p=structuredClone(f.context().policy),s=parseTeamTaskFileSpec(v.spec_raw);
    p.spec.body=v.spec_raw;p.spec.sha256=teamBytesDigest(v.spec_raw);p.files=v.source_files.map((v:any)=>({...v,source_operation_id:"2".repeat(32),source_artifact_ref:"artifact:"+"2".repeat(32)+":"+v.path}));
    for(const row of [...p.source_coverage,...p.reviewer_coverage]){row.coverage_id=s.coverage[0].coverage_id;row.check_ids=s.coverage[0].check_ids;}
    const body=JSON.stringify(p),selected=parseTeamTaskFilePolicy(body,teamBytesDigest(body)),context={...f.context(),policy:p,policyDigest:selected.digest};
    const binding=JSON.stringify({...JSON.parse(golden("binding")),operation_key:f.key,bundle_digest:context.bundleDigest,policy_digest:selected.digest,spec_sha256:p.spec.sha256,
      files:p.files,source_coverage:p.source_coverage,reviewer_coverage:p.reviewer_coverage});
    const admission=parseTeamTaskFileAdmission(JSON.stringify({success:true,data:{operation_id:"3".repeat(32),operation_key:f.key,state:"admitted",
      task_file_admission:{schema:"team-task-file-admission/v1",binding_json:binding,binding_sha256:teamBytesDigest(binding)}}}),context);
    writeFileSync(join(f.project,p.spec.path),p.spec.body);writeFileSync(join(f.project,s.files[0].path),Buffer.from(v.files[0].raw_base64,"base64"));
    const facts=measureTeamTaskFiles({physical:f.registration.physical,selected,admission,signal:f.abort.signal,assertAuthority(){}});
    assert.deepEqual(facts.files,v.files);assert.deepEqual(facts.checks,v.expected_checks);assert.equal(facts.status,v.expected_status);
  });
});
test("task file root replacement after claim before measurement is unknown",async t=>{
  const f=fixture(t);f.metrics.onExecution=()=>{assert.match(f.project,/^D:\\team-scratch\\/i);renameSync(f.project,f.project+"-old");mkdirSync(f.project);};
  await assert.rejects(f.dispatcher.execute(f.call),/root_changed/);assert.deepEqual(JSON.parse(f.remote.results[0]).result,{success:false,error_code:"root_changed"});
});
test("task file legal large coverage binding uses the full contract budget",t=>{
  const f=fixture(t),p=structuredClone(f.context().policy),s=JSON.parse(p.spec.body);
  const ids=Array.from({length:32},(_,i)=>"check_"+String(i).padStart(2,"0")+"_"+"x".repeat(55));
  s.checks=ids.map(check_id=>({check_id,file_id:s.files[0].file_id,kind:"sha256",expected_sha256:p.files[0].source_sha256}));
  s.coverage=[{coverage_id:"large_coverage",check_ids:ids}];p.spec.body=JSON.stringify(s);p.spec.sha256=teamBytesDigest(p.spec.body);
  p.source_coverage=Array.from({length:20},(_,i)=>({task_id:p.target.task_id,acceptance_id:"source_"+i,coverage_id:"large_coverage",check_ids:ids}));
  p.reviewer_coverage=Array.from({length:20},(_,i)=>({task_id:p.task_id,acceptance_id:"review_"+i,coverage_id:"large_coverage",check_ids:ids}));
  const rawPolicy=JSON.stringify(p),selected=parseTeamTaskFilePolicy(rawPolicy,teamBytesDigest(rawPolicy)),context={...f.context(),policy:p,policyDigest:selected.digest};
  assert.ok(Buffer.byteLength(p.spec.body)<32768);assert.ok(Buffer.byteLength(rawPolicy)<131072);
  const binding=JSON.stringify({...JSON.parse(golden("binding")),operation_key:f.key,bundle_digest:context.bundleDigest,policy_digest:selected.digest,spec_sha256:p.spec.sha256,
    source_coverage:p.source_coverage,reviewer_coverage:p.reviewer_coverage});assert.ok(Buffer.byteLength(binding)>65536);
  const response=JSON.stringify({success:true,data:{operation_id:"3".repeat(32),operation_key:f.key,state:"admitted",task_file_admission:{
    schema:"team-task-file-admission/v1",binding_json:binding,binding_sha256:teamBytesDigest(binding)}}});
  assert.equal(parseTeamTaskFileAdmission(response,context).bindingJSON,binding);
});
test("task file validated durable ACK needs no later HTTP or measurement",async t=>{
  const f=fixture(t);await f.dispatcher.execute(f.call);f.reopen();f.authority.expiresAtMs=Date.now()-1;
  writeFileSync(join(f.project,"README.md"),"changed after acknowledged measurement");
  const before={admits:f.remote.admits,results:f.remote.results.length,mapped:f.metrics.mapped,executed:f.metrics.executed};
  await f.dispatcher.reconcileTaskFiles(f.call);await f.dispatcher.execute(f.call);
  assert.deepEqual({admits:f.remote.admits,results:f.remote.results.length,mapped:f.metrics.mapped,executed:f.metrics.executed},before);
});
test("task file corrupt ACK evidence cannot become fresh or executable",async t=>{
  for(const field of ["receipt","outbox","result","owner"])await t.test(field,async sub=>{
    const f=fixture(sub);await f.dispatcher.execute(f.call);const requests=f.remote.admits+f.remote.results.length;
    if(field==="receipt")f.db.prepare("UPDATE team_operation_admissions SET file_receipt_json=json_set(file_receipt_json,'$.result_digest',?) WHERE operation_key=?").run("0".repeat(64),f.key);
    if(field==="outbox")f.db.prepare("UPDATE team_outbox SET payload=payload||' ' WHERE event_id=?").run(f.key);
    if(field==="result")f.db.prepare("UPDATE team_operations SET result_json=json_set(result_json,'$.operationFacts.status','fail') WHERE operation_id=?").run(f.key);
    if(field==="owner")f.db.prepare("UPDATE team_operations SET input_json=json_set(input_json,'$.ownerScope',?) WHERE operation_id=?").run("0".repeat(64),f.key);
    await assert.rejects(f.dispatcher.reconcileTaskFiles(f.call));await assert.rejects(f.dispatcher.execute(f.call));
    assert.equal(f.remote.admits+f.remote.results.length,requests);assert.equal(f.metrics.executed,1);
  });
});
