import test,{type TestContext} from "node:test";
import assert from "node:assert/strict";
import {DatabaseSync} from "node:sqlite";
import {TeamHandoffAckRecoveryJournal} from "../src/team/team-handoff-ack-recovery";
import {teamHandoffDigest,validateTeamHandoff} from "../src/team/team-context-protocol";
import type {TeamContextStore} from "../src/team/team-context-store";
import type {TeamSqliteDatabase} from "../src/team/team-workspace-lock";

function fixture(t:TestContext){
 const db=new DatabaseSync(":memory:");t.after(()=>db.close());
 const commit="commit",run={id:"run",state:"completed",project_id:"project",input_snapshot_id:"receipt",session_id:"thread",client_instance_id:"client",workspace_id:"workspace",workspace_epoch:"epoch"};
 const content={schema_version:1,state_epoch:"state",revision:2,project_key:"project",last_commit_id:commit,project_outcome:{state:"accepted",run_id:run.id}};
 const raw=JSON.stringify({...content,payload_digest:teamHandoffDigest(JSON.stringify(content))}),parsed=validateTeamHandoff(raw);
 const intent={commitId:commit,state:"committed",candidateRaw:raw,candidateFileDigest:parsed.fileDigest,observedDigest:parsed.fileDigest};
 const envelope={project_id:run.project_id,session_id:"thread",client_instance_id:"client",workspace_id:"workspace",workspace_epoch:"epoch",handoff:{content:raw,file_digest:parsed.fileDigest,payload_digest:parsed.payloadDigest}};
 const receipt={project_id:"project",context_receipt_id:"receipt",workspace_epoch:"epoch"};
 const payload={commit_id:commit,workspace_id:"workspace",workspace_epoch:"epoch",committed_state_epoch:parsed.epoch,committed_revision:parsed.revision,committed_file_digest:parsed.fileDigest,committed_payload_digest:parsed.payloadDigest};
 let pending=true,acked=0;
 const store={registration:{accountScope:"a".repeat(64),workspaceId:"workspace",workspaceEpoch:"epoch",projectKey:"project",physical:{physicalId:"physical"}},
  pendingOutbox:()=>pending?[{eventId:commit,kind:"handoff_committed",payload:JSON.stringify(payload)}]:[],handoffIntent:()=>intent,
  acceptedContext:()=>({rawBody:JSON.stringify(envelope),receipt}),acknowledgeOutbox(){pending=false;acked++;}} as unknown as TeamContextStore;
 const journal=new TeamHandoffAckRecoveryJournal(db as unknown as TeamSqliteDatabase,store,"client","thread");
 return {run,intent,envelope,receipt,payload,journal,commit,get acked(){return acked;},events:()=>db.prepare("SELECT kind,detail_json FROM team_handoff_ack_recovery_events").all()};
}
test("legacy final ACK consumes matching durable result once without inventing a send",t=>{
 const f=fixture(t);assert.equal(f.journal.confirmLegacyCompletedProject(f.run),1);assert.equal(f.acked,1);
 assert.equal(f.journal.confirmLegacyCompletedProject(f.run),0);assert.equal(f.journal.get(f.commit),undefined);
 assert.equal(f.events().length,1);const detail=JSON.parse(String(f.events()[0].detail_json));assert.equal(detail.historicalSendCount,"unknown");assert.equal(detail.newSends,0);
});
for(const key of ["project_id","session_id","client_instance_id","workspace_id","workspace_epoch"] as const)
test("legacy final ACK rejects changed server "+key,t=>{
 const f=fixture(t);f.run[key]="other";assert.throws(()=>f.journal.confirmLegacyCompletedProject(f.run),/team_legacy_project_ack_unproven/);assert.equal(f.acked,0);assert.equal(f.events().length,0);
});
for(const key of ["project_id","session_id","client_instance_id","workspace_id","workspace_epoch"] as const)
test("legacy final ACK rejects changed context "+key,t=>{
 const f=fixture(t);f.envelope[key]="other";assert.throws(()=>f.journal.confirmLegacyCompletedProject(f.run),/team_legacy_project_ack_unproven/);assert.equal(f.acked,0);
});
for(const key of ["candidateFileDigest","observedDigest","state"] as const)
test("legacy final ACK rejects changed commit "+key,t=>{
 const f=fixture(t);f.intent[key]="other";assert.throws(()=>f.journal.confirmLegacyCompletedProject(f.run),/team_legacy_project_ack_unproven/);assert.equal(f.acked,0);
});
test("unrelated or nonterminal run cannot consume legacy final ACK",t=>{
 const f=fixture(t);assert.equal(f.journal.confirmLegacyCompletedProject({...f.run,state:"running"}),0);assert.equal(f.journal.confirmLegacyCompletedProject({...f.run,id:"other"}),0);assert.equal(f.acked,0);
});
test("another receipt's pending data cannot block or confirm the completed run",t=>{
 const f=fixture(t);f.intent.candidateRaw="unreadable unrelated content";
 assert.equal(f.journal.confirmLegacyCompletedProject({...f.run,input_snapshot_id:"another-receipt"}),0);assert.equal(f.acked,0);
});
test("legacy final ACK rejects mismatched outbox and handoff body",t=>{
 const f=fixture(t);f.payload.committed_file_digest="wrong";assert.throws(()=>f.journal.confirmLegacyCompletedProject(f.run),/team_legacy_project_ack_unproven/);assert.equal(f.acked,0);
 f.payload.committed_file_digest=f.intent.candidateFileDigest;f.envelope.handoff.content="different";assert.throws(()=>f.journal.confirmLegacyCompletedProject(f.run),/team_legacy_project_ack_unproven/);assert.equal(f.acked,0);
});
