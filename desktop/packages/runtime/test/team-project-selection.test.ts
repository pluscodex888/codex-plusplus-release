import test from "node:test";
import assert from "node:assert/strict";
import { DatabaseSync } from "node:sqlite";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { TeamContextStore, type TeamHandoffFilePort } from "../src/team/team-context-store";
import { TeamProjectSelection } from "../src/team/team-project-selection";
import { bindRegisteredTeamProject, listRegisteredTeamProjects } from "../src/team/team-project-selection-client";
import { teamBytesDigest, teamHandoffDigest } from "../src/team/team-context-protocol";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamControlRequest, TeamControlTransport } from "../src/team/team-control-protocol";

test("lost project binding reply survives restart and blocks duplicate automatic adoption", async t => {
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,"team-project-selection-")),workspace=join(root,"workspace");
  mkdirSync(join(workspace,".aiopentool"),{recursive:true});writeFileSync(join(workspace,".aiopentool","CONSTRAINTS.md"),"Fixture project rules");
  const unsigned={schema_version:1,project_key:"local-key",state_epoch:"handoff-epoch",revision:1,tasks:[]};
  const handoffRaw=JSON.stringify({...unsigned,payload_digest:teamHandoffDigest(JSON.stringify(unsigned))});
  const file:TeamHandoffFilePort={externalWriterCASVerified:false,read:()=>handoffRaw,compareAndReplace:()=>"unknown",inspectCommit:()=>"unknown"};
  const registration={accountScope:teamBytesDigest("owner"),workspaceId:"workspace-one",workspaceEpoch:"epoch-one",projectKey:"local-key",physical:resolvePhysicalWorkspace(workspace)};
  const dbPath=join(root,"sync.sqlite");let db=new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;
  t.after(()=>db.close());let store=new TeamContextStore(db,registration,file);
  const binding:PublicTeamBinding={requestId:"request",threadId:"thread",model:"team:11",clientTurnId:"turn",nativeTurnId:"native-turn",input:[],rolloutPath:"unused",
    physical:registration.physical,ownerScope:{accountScope:registration.accountScope,generation:1,owner:{authority:"https://example.com",answerUserId:"owner",relayUserId:"1"}}};
  const prepare=()=>preparePublicTeamContext({binding,store,clientInstanceId:"client",toolsCapabilities:{},handoffRaw,historyRaw:"[]",idempotencyKey:"selected-context"});
  const projectId="1".repeat(32), sent:TeamControlRequest[]=[];let loseReply=true;
  const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-project-metadata/v1"],teamControl:async request=>{
    sent.push(request);if(loseReply)throw Error("lost reply");
    return {status:200,body:Buffer.from(JSON.stringify({success:true,data:{project_id:projectId,team_id:"11",project_key:"local-key"}}))};
  }};
  const connect=(confirmed=true)=>bindRegisteredTeamProject({store,clientInstanceId:"client",teamId:"11",projectId,confirmed,transport,assertCurrent:()=>{}});
  await assert.rejects(connect(false),/confirmation_required/);assert.equal(sent.length,0);
  await assert.rejects(connect(),/lost reply/);assert.throws(prepare,/binding_pending/);
  db.close();db=new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;store=new TeamContextStore(db,registration,file);
  assert.throws(prepare,/binding_pending/);loseReply=false;assert.equal(await connect(),projectId);
  assert.equal(sent.length,2);assert.deepEqual(sent[0],sent[1],"same project and exact frozen bytes after restart");
  const context=prepare();assert.equal(context.action,"project_context");assert.equal(context.projectId,projectId);
  const envelope=JSON.parse(Buffer.from(context.body!).toString());assert.equal(envelope.project_id,projectId);assert.equal(envelope.project_key,"local-key");assert.equal(envelope.handoff.content,handoffRaw);
  assert.deepEqual(prepare(),context,"lost context reply also reuses the selected project");
  assert.throws(()=>store.registeredProjectSelection("client","11").prepare("2".repeat(32),true),/selection_conflict/);
  assert.equal(store.registeredProjectSelection("other-client","11").selectedProjectId(),undefined);
  assert.equal(store.registeredProjectSelection("client","12").selectedProjectId(),undefined);
  assert.equal(new TeamProjectSelection(db,{...registration,accountScope:teamBytesDigest("other-owner")},"client","11").selectedProjectId(),undefined);
  assert.equal(new TeamProjectSelection(db,{...registration,physical:{...registration.physical,physicalId:teamBytesDigest("other-physical")}},"client","11").selectedProjectId(),undefined);
});

test("wrong project receipt and changed account do not turn an intent into a binding", async () => {
  const db=new DatabaseSync(":memory:") as unknown as TeamSqliteDatabase;
  try {
    const registration={accountScope:teamBytesDigest("owner"),workspaceId:"workspace",workspaceEpoch:"epoch",projectKey:"local-key",physical:{physicalId:teamBytesDigest("physical"),canonicalRoot:"D:/fixture"}};
    const selection=new TeamProjectSelection(db,registration,"client","11"),id="1".repeat(32),raw=selection.prepare(id,true);
    for(const changed of [{project_id:"2".repeat(32)},{team_id:"12"},{project_key:"other-key"}]) {
      assert.throws(()=>selection.accept(id,raw,{project_id:id,team_id:"11",project_key:"local-key",...changed}),/receipt_mismatch/);
      assert.throws(()=>selection.selectedProjectId(),/binding_pending/);
    }
    let current=true;
    const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-project-metadata/v1"],teamControl:async()=>{current=false;return {status:200,body:Buffer.from('{"success":true,"data":{"items":[]}}')};}};
    await assert.rejects(listRegisteredTeamProjects(transport,()=>{if(!current)throw Error("account changed");}),/account changed/);
  } finally {db.close();}
});
