import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { DatabaseSync } from "node:sqlite";
import { TeamEvaluationStartJournal, type TeamEvaluationInput } from "../src/team/team-evaluation-start";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { TeamPublicRunSourceSeed } from "../src/team/team-context-store";
import { encodeTeamControl, isTeamProjectMetadataAction, isTeamResultRecoveryAction } from "../src/team/team-control-protocol";

const definition: TeamEvaluationInput = { idempotency_key:"eval",project_definition:"Fixed project",acceptance_criteria:["Check behavior"],models:["glm-5.3-flash"],weights:{quality:45,cost:40,time:15} };
const runID = "1".repeat(32), projectID = "2".repeat(32);
function fixture(t: TestContext) {
  const db = new DatabaseSync(":memory:"); t.after(()=>db.close());
  const source = {identity:{clientTurnId:"turn",accountScope:"a".repeat(64),workspaceId:"workspace",workspaceEpoch:"epoch",clientInstanceId:"client",threadId:"thread",nativeTurnId:"native",teamId:"1"},initialContext:{receipt:{project_id:projectID}}} as TeamPublicRunSourceSeed;
  const journal = new TeamEvaluationStartJournal(db as unknown as TeamSqliteDatabase,()=>source);
  const start = JSON.stringify({model:"team:1",idempotency_key:"turn",client_turn_id:"turn",context_receipt_id:"receipt",input:[],max_model_steps:8,max_cost_quota:50000});
  function prepare() { journal.prepare(definition); source.startBodyRaw=start; return journal.start(start); }
  function response(change?: (plan: Record<string,any>)=>void) {
    const plan = {schema:"team-evaluation-plan/v1",input:{...definition,run_id:runID},project_id:projectID,max_model_steps:8,max_cost_quota:50000};
    change?.(plan);const content=JSON.stringify(plan);
    return {run:{run_id:runID},evaluation:{id:"3".repeat(32),document_version_id:"4".repeat(32),content,sha256:teamBytesDigest(content)}};
  }
  return {db,source,journal,start,prepare,response};
}

test("evaluation journal preserves exact startup and immutable receipt across replay",t=>{
  const f=fixture(t);assert.equal(f.journal.prepare(),false);
  const wire=f.prepare();assert.equal(f.journal.prepare(),true);assert.equal(f.journal.pendingStart(),true);
  assert.deepEqual(f.journal.start(f.start),wire);
  assert.deepEqual(f.journal.accept(f.response()),{run_id:runID});
  assert.deepEqual(f.journal.accept({...f.response(),run:{run_id:runID,state:"completed"}}),{run_id:runID,state:"completed"});
  assert.throws(()=>f.journal.prepare({...definition,project_definition:"changed"}),/conflict/);
  f.source.runId=runID;assert.equal(f.journal.pendingStart(),false);
});

test("evaluation journal rejects retroactive evaluation and changed original budget",t=>{
  const f=fixture(t);f.source.startBodyRaw=f.start;
  assert.throws(()=>f.journal.prepare(definition),/conflict/);
  delete f.source.startBodyRaw;f.prepare();
  f.source.startBodyRaw=f.start.replace('50000','99999');
  assert.throws(()=>f.journal.start(f.source.startBodyRaw!),/conflict/);
});

test("evaluation acceptance rejects other projects, runs, definitions, budgets and corrupt receipts",t=>{
  const f=fixture(t);f.prepare();
  for(const mutate of [
    (p:any)=>p.project_id="another-project",(p:any)=>p.input.run_id="9".repeat(32),
    (p:any)=>p.input.project_definition="replacement",(p:any)=>p.max_model_steps=9,
    (p:any)=>p.max_cost_quota=50001,(p:any)=>p.max_cost_quota=0,
  ]) assert.throws(()=>f.journal.accept(f.response(mutate)),/conflict/);
  const corrupt=f.response();corrupt.evaluation.sha256="0".repeat(64);
  assert.throws(()=>f.journal.accept(corrupt),/conflict/);
  assert.equal(f.db.prepare("SELECT receipt_raw FROM team_evaluation_starts").get()!.receipt_raw,null);
  f.journal.accept(f.response());
  const replacement=f.response();replacement.evaluation.id="5".repeat(32);
  assert.throws(()=>f.journal.accept(replacement),/conflict/);
});

test("evaluation journal detects corrupted persistence and cross-account reads",t=>{
  const f=fixture(t);f.prepare();
  const other=new TeamEvaluationStartJournal(f.db as unknown as TeamSqliteDatabase,()=>({...f.source,identity:{...f.source.identity,accountScope:"b".repeat(64)}}));
  assert.throws(()=>other.prepare(),/conflict/);
  f.db.prepare("UPDATE team_evaluation_starts SET start_sha=?").run("0".repeat(64));
  assert.throws(()=>f.journal.pendingStart(),/conflict/);
});

test("evaluation control is a bounded execution write, never recovery or project metadata authority",()=>{
  const action="evaluation_run_start";
  assert.ok(encodeTeamControl({action,body:Buffer.from('{}')}).length>0);
  assert.equal(isTeamProjectMetadataAction(action),false);assert.equal(isTeamResultRecoveryAction(action),false);
  assert.throws(()=>encodeTeamControl({action,runId:runID,body:Buffer.from('{}')}));
  assert.throws(()=>encodeTeamControl({action}));
});
