import test from 'node:test';
import assert from 'node:assert/strict';
import {sign} from 'node:crypto';
import {DatabaseSync} from 'node:sqlite';
import {canonicalJSON,teamBytesDigest} from '../src/team/team-context-protocol';
import {completedSourceIDsAuthorizationBytes,completedSourceIDsReceiptBytes,completedSourceIDsPauseBinding,verifyCompletedSourceIDsRecovery,readCompletedSourceIDsRecovery,assertCompletedSourceIDsCandidate} from '../src/team/team-completed-source-ids-recovery';
import {TeamHandoffAckRecoveryJournal} from '../src/team/team-handoff-ack-recovery';
import {TeamPublicRuntime} from '../src/team/team-public-runtime';
import {TeamPublicBindingRegistry} from '../src/team/team-public-binding';
import {completedSourceIDsFixture} from './team-completed-source-ids-fixture';

test('completed signed receipt binds the actual candidate without a planning marker or raw rejection reconstruction',()=>{
 const f=completedSourceIDsFixture(),before=canonicalJSON({run:f.run,proof:f.proof,events:f.events});
 const value=verifyCompletedSourceIDsRecovery(f.proof,f.run,{events:f.events,cursor:70},f.now);
 assert.equal(value.candidateId,f.candidate.id);assert.ok(Object.isFrozen(value));assert.equal(canonicalJSON({run:f.run,proof:f.proof,events:f.events}),before);
 assert.deepEqual(assertCompletedSourceIDsCandidate(value,f.run),f.candidate);
 assert.throws(()=>assertCompletedSourceIDsCandidate(value,{...f.run,state:'planning'}));
});

test('completed receipt rejects identity, signature, audit, history and candidate substitutions',async t=>{
 for(const name of ['wrong-domain','wrong-key','signature','closure','wrong-request','old-ingress','no-binding','unknown-binding','wrong-attempt','rejection-code','missing-rejection',
  'missing-normalization','audit-tamper','candidate-content','candidate-id','candidate-commit','candidate-digest','other-pending','cursor','future-event','applied-after-expiry','not-yet-applied','too-early','proof-schema','thread'])await t.test(name,()=>{
  const f=completedSourceIDsFixture();let now=f.now;
  switch(name){
   case 'wrong-domain':f.receipt.signature=sign(null,Buffer.from('team-planner-prepared-ingress-authorization/v1\0'+completedSourceIDsAuthorizationBytes(f.authorization)),f.keys.privateKey).toString('base64');
    break;
   case 'wrong-key':f.receipt.historical_authority.PublicKey=Buffer.alloc(32).toString('base64');break;
   case 'signature':f.receipt.signature=Buffer.alloc(64).toString('base64');break;
   case 'closure':f.authorization.closure.owner_exited=false;break;
   case 'wrong-request':f.audit.request_digest='0'.repeat(64);break;
   case 'old-ingress':f.proof.ingressRepairBindingRaw='{}';break;
   case 'no-binding':delete f.proof.completedSourceIDsBindingRaw;break;
   case 'unknown-binding':f.proof.completedSourceIDsBindingRaw=canonicalJSON({...JSON.parse(f.proof.completedSourceIDsBindingRaw!),extra:true});break;
   case 'wrong-attempt':f.events[65].payload.attempt_id='other';break;
   case 'rejection-code':f.events[65].payload.code='team_plan_invalid';break;
   case 'missing-rejection':f.events[65].kind='historical';break;
   case 'missing-normalization':f.events[67].kind='historical';break;
   case 'audit-tamper':f.audit.source_acceptance_ids.adjustments[0].acceptance_id='other';break;
   case 'candidate-content':f.candidate.content+=' ';break;
   case 'candidate-id':f.candidate.id='9'.repeat(32);break;
   case 'candidate-commit':f.candidate.commit_id='9'.repeat(32);break;
   case 'candidate-digest':f.candidate.file_digest='0'.repeat(64);break;
   case 'other-pending':f.run.handoffs.push({...f.candidate,id:'other'});break;
   case 'cursor':f.run.event_sequence=71;break;
   case 'future-event':f.events.push({sequence:71,kind:'historical',payload:{}});break;
   case 'applied-after-expiry':f.receipt.applied_at=f.authorization.expires_at;break;
   case 'not-yet-applied':now=f.receipt.applied_at*1000-1;break;
   case 'too-early':now=f.authorization.issued_at*1000-1;break;
   case 'proof-schema':(f.proof as any).schema='other';break;
   case 'thread':f.run.session_id='other';break;
  }
  if(['wrong-domain','wrong-key','signature'].includes(name)){
   f.finalReceipt.authorization_receipt_digest=teamBytesDigest(completedSourceIDsReceiptBytes(f.receipt));
   f.proof.completedSourceIDsBindingRaw=completedSourceIDsPauseBinding(f.receipt,f.finalReceipt);
  }
  assert.throws(()=>verifyCompletedSourceIDsRecovery(f.proof,f.run,{events:f.events,cursor:70},now));
 });
});

test('completed historical signature stays valid after its issue window without changing the receipt or candidate',()=>{
 const f=completedSourceIDsFixture(Date.now()-3600000),before=canonicalJSON({proof:f.proof,run:f.run,events:f.events});
 assert.ok(Date.now()>=f.authorization.expires_at*1000);
 const value=verifyCompletedSourceIDsRecovery(f.proof,f.run,{events:f.events,cursor:70});
 assert.equal(value.candidateId,f.candidate.id);
 assert.equal(canonicalJSON({proof:f.proof,run:f.run,events:f.events}),before);
});

test('completed history pagination stays contiguous and bounded without write capability',async()=>{
 const f=completedSourceIDsFixture();let calls=0;
 await readCompletedSourceIDsRecovery(f.proof,f.run,async cursor=>{calls++;const events=f.events.slice(cursor,cursor+25);return {events,cursor:events.at(-1)!.sequence};});
 assert.equal(calls,3);
 for(const part of [{events:[],cursor:0},{events:[{sequence:2}],cursor:2},{events:f.events,cursor:69}])await assert.rejects(readCompletedSourceIDsRecovery(f.proof,f.run,async()=>part));
 await assert.rejects(readCompletedSourceIDsRecovery(f.proof,f.run,async cursor=>({events:[{sequence:cursor+1}],cursor:cursor+1})));
});

test('completed binding cannot mix old ingress or correction permission and is copied into one-use control',()=>{
 const f=completedSourceIDsFixture(),scope:any={accountScope:'scope'},identity={};
 const registry=new TeamPublicBindingRegistry({nativeHome:'D:/team-scratch/unused',resolveRollout:async()=>null,
  currentBridge:()=>({identity,scope:async()=>scope,assertScope:v=>assert.equal(v,scope)})});
 const intent={requestId:'request',threadId:'thread',model:'team:1',input:[]};
 assert.throws(()=>registry.originalRunResumeControl(intent,f.run.id,scope,undefined,{...f.proof,ingressRepairBindingRaw:'{}'}));
 assert.throws(()=>registry.originalRunResumeControl(intent,f.run.id,scope,{reportCorrectionAttemptId:'old'},f.proof));
 const control=registry.originalRunResumeControl(intent,f.run.id,scope,undefined,f.proof);
 f.proof.completedSourceIDsBindingRaw='changed after permission';registry.capture(intent,undefined,control);
 assert.throws(()=>registry.capture(intent,undefined,control),/control_changed/);
});

test('stop6 CAS is consumed once and a later pause, cancel or authorization stop wins',async t=>{
 for(const later of ['none','pause','cancel','authorization'] as const)await t.test(later,()=>{
  const f=completedSourceIDsFixture(),db=new DatabaseSync(':memory:');
  const identity={runId:f.run.id,candidateId:'old-candidate',commitId:f.proof.commitId,contextReceiptId:f.proof.contextReceiptId,baseReceiptId:'old-base',runVersion:2,workerEpoch:2,
   candidateRaw:'old handoff',fileDigest:'a'.repeat(64),payloadDigest:'b'.repeat(64),ownerInstanceId:'original',candidateKind:'role_result' as const};
  const store:any={registration:{accountScope:'scope',physical:{physicalId:'physical'},workspaceId:'workspace',workspaceEpoch:'epoch',projectKey:'project'},acknowledgeOutbox(){},
   handoffIntent:()=>({state:'committed',candidateRaw:identity.candidateRaw}),acceptedContext:()=>({receipt:{context_receipt_id:identity.contextReceiptId},rawBody:JSON.stringify({base_context_receipt_id:identity.baseReceiptId,client_instance_id:'client',session_id:'thread',workspace_id:'workspace',workspace_epoch:'epoch',handoff:{file_digest:identity.fileDigest,payload_digest:identity.payloadDigest}})})};
  try{
   const journal=new TeamHandoffAckRecoveryJournal(db as any,store,'client','thread');journal.stage(identity,0);journal.ack(identity.commitId,1);
   for(let n=1;n<=6;n++)journal.stop(identity.runId,'pause',n);
   f.proof.stopRaw=canonicalJSON({...db.prepare('SELECT * FROM team_handoff_ack_stops').get()});f.proof.stopDigest=teamBytesDigest(f.proof.stopRaw);
   const before=canonicalJSON(db.prepare('SELECT * FROM team_handoff_ack_recovery').all().map(row=>({...row}))),prefix=db.prepare('SELECT * FROM team_handoff_stop_events').all();
   const run={...f.run,session_id:'thread',client_instance_id:'client',workspace_id:'workspace',workspace_epoch:'epoch'};
   verifyCompletedSourceIDsRecovery(f.proof,run,{events:f.events,cursor:70});
   if(later!=='none')journal.stop(identity.runId,later,7);
   const file={read:()=>identity.candidateRaw,inspectCommit:()=>'durably_applied' as const};
   if(later!=='none'){assert.throws(()=>journal.resumeSystemPause(f.proof,journal.get(identity.commitId)!,run,file));assert.equal(journal.stopped(identity.runId),true);}
   else{journal.resumeSystemPause(f.proof,journal.get(identity.commitId)!,run,file);assert.equal(journal.stopped(identity.runId),false);
    assert.throws(()=>journal.resumeSystemPause(f.proof,journal.get(identity.commitId)!,run,file));}
   assert.equal(canonicalJSON(db.prepare('SELECT * FROM team_handoff_ack_recovery').all().map(row=>({...row}))),before);
   assert.deepEqual(db.prepare('SELECT * FROM team_handoff_stop_events ORDER BY sequence LIMIT 6').all(),prefix);
  }finally{db.close();}
 });
});

test('actual runtime reads completed receipt before the workspace CAS and rejects current authority loss',async t=>{
 for(const mode of ['valid','historical-valid','missing-receipt','changed-candidate','mixed-ingress','cancel','auth-rotation','capability-disabled','historical-cancel','historical-auth-rotation','historical-capability-disabled'] as const)await t.test(mode,async()=>{
  const historical=mode.startsWith('historical-'),valid=mode==='valid'||mode==='historical-valid';
  const f=completedSourceIDsFixture(Date.now()-(historical?3600000:0)),scope={accountScope:'scope'},controller=new AbortController(),calls:string[]=[];let generation='7';
  const run={...f.run,project_id:'project',session_id:'thread',client_instance_id:'client',workspace_id:'workspace',workspace_epoch:'epoch',budget:{max_model_steps:20,max_cost_quota:50000}};
  if(mode==='changed-candidate')run.handoffs=[{...f.candidate,commit_id:'changed'}];
  if(mode==='mixed-ingress')f.proof.ingressRepairBindingRaw='{}';
  const source={runId:run.id,projectId:'project',identity:{teamId:'1',threadId:'thread',clientInstanceId:'client',workspaceId:'workspace',workspaceEpoch:'epoch',clientTurnId:'original-turn'},inputRaw:'[]',
   initialContext:{receipt:{context_receipt_id:'receipt'},rawBody:'{}'},startBodyRaw:JSON.stringify({client_turn_id:'original-turn',idempotency_key:'original-turn',model:'team:1',context_receipt_id:'receipt',input:[],max_model_steps:20,max_cost_quota:50000})};
  const registry={originalRunResumeTarget:()=>source,recoverCompletedReports:async()=>{calls.push('recover-original-ACK');},openForOriginalRunResume:()=>{calls.push('workspace-CAS');throw Error('verified-CAS-boundary');}};
  const transport={teamContextCapabilities:async()=>['team-context/v1'],teamControl:async(request:any)=>{
   calls.push(request.action);let data:any=run;
   if(request.action==='run_events'){
    if(mode==='cancel'||mode==='historical-cancel')controller.abort(Error('current cancel'));
    if(mode==='auth-rotation'||mode==='historical-auth-rotation')generation='8';
    data=mode==='missing-receipt'?{events:[],cursor:0}:{events:f.events,cursor:70};
   }
   return {status:200,body:Buffer.from(JSON.stringify({success:true,data}))};
  }};
  const runtime=new TeamPublicRuntime({bindings:{} as any,localAppData:'D:/team-scratch/team-completed-source-ids',createWorkspaceRegistry:()=>registry as any,authGeneration:()=>generation,
   assertScope:()=>{},transport:()=>transport,readCapabilities:async()=>({status:200,body:JSON.stringify({success:true,data:{context_execution:{protocol:'team-context/v1',enabled:!mode.endsWith('capability-disabled')}}})})} as any);
  await assert.rejects((runtime as any).prepareOriginalRun({ownerScope:scope,signal:controller.signal},{threadId:'thread',physical:{},model:'team:1',originalRunResume:{runId:run.id,systemPauseResume:f.proof}}),valid?/verified-CAS-boundary/:undefined);
  if(valid)assert.deepEqual(calls,['run_get','run_events','recover-original-ACK','workspace-CAS']);
  else{assert.ok(!calls.includes('workspace-CAS'));assert.ok(!calls.includes('recover-original-ACK'));}
 });
});
