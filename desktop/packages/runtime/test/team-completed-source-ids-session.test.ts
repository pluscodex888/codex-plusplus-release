import test from 'node:test';
import assert from 'node:assert/strict';
import {canonicalJSON,teamBytesDigest,teamHandoffDigest,validateTeamContext} from '../src/team/team-context-protocol';
import {completedSourceIDsPauseBinding,completedSourceIDsReceiptBytes,verifyCompletedSourceIDsRecovery} from '../src/team/team-completed-source-ids-recovery';
import {TeamPublicRunSession,type TeamPublicRunSessionOptions} from '../src/team/team-public-run-session';
import {originalExecutionWorkspaceFixture} from './support/team-original-execution-workspace-fixture';
import {completedSourceIDsFixture} from './team-completed-source-ids-fixture';

test('completed candidate consumes stop6 and commits/ACKs once without old planner coordination or completed-tool replay',async t=>{
 const f=originalExecutionWorkspaceFixture(t),x=completedSourceIDsFixture(),base=f.file.read()!,oldAck=f.journal.get(f.run.handoffs[0].commit_id)!;
 assert.ok(oldAck);const source=f.registry.originalRunResumeTarget(f.physical,'thread',f.target.runId,()=>{})!;
 const next={...JSON.parse(base),revision:2,last_commit_id:x.candidate.commit_id,parent_digest:JSON.parse(base).payload_digest};delete next.payload_digest;
 const content=JSON.stringify({...next,payload_digest:teamHandoffDigest(JSON.stringify(next))});
 x.candidate={...x.candidate,run_version:1,base_receipt_id:oldAck.identity.contextReceiptId,base_file_digest:teamBytesDigest(base),content,file_digest:teamBytesDigest(content),payload_digest:teamHandoffDigest(content)};
 x.receipt.base_receipt_id=oldAck.identity.contextReceiptId;
 Object.assign(x.finalReceipt,{run_version:1,worker_epoch:1,base_receipt_id:x.receipt.base_receipt_id,file_digest:x.candidate.file_digest,payload_digest:x.candidate.payload_digest,
  authorization_receipt_digest:teamBytesDigest(completedSourceIDsReceiptBytes(x.receipt))});
 let run:any={...f.run,state:'awaiting_client_commit',event_sequence:70,input_snapshot_id:x.receipt.base_receipt_id,handoffs:[x.candidate]},generation='7';
 Object.assign(x.proof,{runVersion:1,workerEpoch:1,commitId:oldAck.identity.commitId,contextReceiptId:x.receipt.base_receipt_id,
  completedSourceIDsBindingRaw:completedSourceIDsPauseBinding(x.receipt,x.finalReceipt)});
 for(let n=1;n<=6;n++)f.journal.stop(f.target.runId,'pause',n);
 x.proof.stopRaw=canonicalJSON({...f.db.prepare('SELECT * FROM team_handoff_ack_stops').get()});x.proof.stopDigest=teamBytesDigest(x.proof.stopRaw);
 const stopPrefix=f.db.prepare('SELECT * FROM team_handoff_stop_events ORDER BY sequence').all();
 const verified=verifyCompletedSourceIDsRecovery(x.proof,run,{events:x.events,cursor:70});
 const beforeAck=canonicalJSON(f.journal.get(oldAck.identity.commitId));
 f.journal.resumeSystemPause(x.proof,oldAck,run,f.file);
 assert.throws(()=>f.journal.resumeSystemPause(x.proof,oldAck,run,f.file));
 const beforeOutbox=f.db.prepare('SELECT * FROM team_outbox ORDER BY rowid').all();
 const operations=canonicalJSON(f.db.prepare('SELECT * FROM team_operations ORDER BY rowid').all().map(row=>({...row})));
 const attempts=canonicalJSON(f.db.prepare('SELECT * FROM team_role_attempts ORDER BY rowid').all().map(row=>({...row})));
 f.workspace.store.claimOriginalAckCoordination(source.identity,oldAck.identity.commitId);
 f.workspace.store.failOriginalAckCoordination(source.identity,oldAck.identity.commitId,{status:503,code:'prior-observation-retained'});
 const oldCoord=f.workspace.store.originalAckCoordination(source.identity,oldAck.identity.commitId);
 const recovery=f.workspace.store.originalResumeCoordination(source.identity,oldAck.identity.commitId);
 const prior=recovery.journal.claim(recovery.bindingRaw,{sequence:62,payload:{receipt_sequence:60,deadline_at:Date.now()+360000}})!;recovery.journal.accepted(prior.key);
 const oldResume=canonicalJSON(recovery.journal.latest(recovery.bindingRaw));
 const calls:string[]=[];let writes=0,acks=0;
 const transport:any={teamContextCapabilities:async()=>['team-context/v1'],teamDispatch:async()=>assert.fail('completed tool dispatch'),teamControl:async(request:any)=>{
  calls.push(request.action);let data:any;
  if(request.action==='run_get')data=run;
  else if(request.action==='project_context'){
   writes++;const parsed=validateTeamContext(Buffer.from(request.body).toString(),'submit');
   data={project_id:source.projectId,context_receipt_id:'new-plan-receipt',snapshot_id:'new-plan-receipt',context_revision:3,digest:parsed.digest,workspace_epoch:f.workspace.store.registration.workspaceEpoch,history_bytes:2};
  }else if(request.action==='handoff_ack'){
   acks++;assert.equal(request.candidateId,x.candidate.id);assert.deepEqual(JSON.parse(Buffer.from(request.body).toString()),{commit_id:x.candidate.commit_id,context_receipt_id:'new-plan-receipt'});
   run={...run,state:'running',event_sequence:71,input_snapshot_id:'new-plan-receipt',handoffs:[]};data={};
  }else assert.fail('unrelated recovery operation: '+request.action);
  return {status:200,body:Buffer.from(JSON.stringify({success:true,data}))};
 }};
 const options:TeamPublicRunSessionOptions={binding:f.binding,workspace:f.workspace,transport,toolsCapabilities:{},initialHistoryRaw:f.workspace.store.publicRunHistory(f.target.runId,'thread'),budget:{maxModelSteps:12,maxCostQuota:50123,policyVersion:'original-policy'},
  assertScope(){},authGeneration:()=>generation,roleExecutor:{execute:async()=>assert.fail('completed model/tool replay')},
  acceptedRun:{source,reconcileAfterAck:{commitId:oldAck.identity.commitId},consumptionClientTurnId:'new-consumer',completedPlanRecovery:verified}};
 const session=new TeamPublicRunSession(options);session.prepareAcceptedRun();
 await session.advance(f.target.runId,new AbortController().signal);
 assert.equal(writes,1);assert.equal(acks,1);assert.equal(f.file.read(),content);assert.equal(f.journal.get(x.candidate.commit_id)?.state,'acked');
 await session.advance(f.target.runId,new AbortController().signal);
 assert.equal(writes,1);assert.equal(acks,1);assert.deepEqual(calls,['run_get','project_context','handoff_ack','run_get']);
 assert.equal(canonicalJSON(f.journal.get(oldAck.identity.commitId)),beforeAck);
 assert.deepEqual(f.db.prepare('SELECT * FROM team_handoff_stop_events ORDER BY sequence LIMIT 6').all(),stopPrefix);
 assert.deepEqual(f.db.prepare('SELECT * FROM team_outbox ORDER BY rowid LIMIT ?').all(beforeOutbox.length),beforeOutbox);
 assert.equal(canonicalJSON(f.db.prepare('SELECT * FROM team_operations ORDER BY rowid').all().map(row=>({...row}))),operations);
 assert.equal(canonicalJSON(f.db.prepare('SELECT * FROM team_role_attempts ORDER BY rowid').all().map(row=>({...row}))),attempts);
 assert.deepEqual(f.workspace.store.originalAckCoordination(source.identity,oldAck.identity.commitId),oldCoord);
 assert.equal(canonicalJSON(recovery.journal.latest(recovery.bindingRaw)),oldResume);
 generation='8';await assert.rejects(session.advance(f.target.runId,new AbortController().signal),/revoked/);
});
