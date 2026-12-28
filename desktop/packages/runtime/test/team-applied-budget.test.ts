import test from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {appliedTeamRunBudget} from "../src/team/team-applied-budget";
import type {TeamPublicRunSourceSeed} from "../src/team/team-context-store";

const original={maxModelSteps:12,maxCostQuota:50000,policyVersion:"policy",roleLifetime:true};
const source={runId:"run",projectId:"project",identity:{threadId:"thread",clientInstanceId:"client",workspaceId:"workspace",workspaceEpoch:"epoch"}} as TeamPublicRunSourceSeed;
function observation(){return {id:"run",project_id:"project",session_id:"thread",client_instance_id:"client",workspace_id:"workspace",workspace_epoch:"epoch",event_sequence:18,
 budget:{max_model_steps:20,max_cost_quota:50000,started_model_steps:4,policy_version:"policy"},
 budget_adjustment:{schema:"team-applied-budget-adjustment/v1",run_id:"run",decision_id:"decision",decision_digest:"a".repeat(64),event_sequence:15,previous_max_model_steps:12,max_model_steps:20,max_cost_quota:50000,started_model_steps_at_decision:3}};}
test("applied adjustment changes only effective call cap, never frozen source",()=>{
 const before=JSON.stringify(source),run=observation();
 assert.deepEqual(appliedTeamRunBudget(original,source,run),{...original,maxModelSteps:20});
 assert.equal(JSON.stringify(source),before);assert.equal(original.maxModelSteps,12);
});
test("unchanged run requires no adjustment or historical replay",()=>{
 const run:any=observation();delete run.budget_adjustment;run.budget.max_model_steps=12;
 assert.deepEqual(appliedTeamRunBudget(original,source,run),original);
});
for(const mode of ["missing","wrong_run","wrong_project","wrong_workspace","changed_cost","wrong_origin","regressed_usage","future_event","missing_digest","changed_policy","over_limit","wrong_effective_cap"]){
 test("reject inconsistent budget authority: "+mode,()=>{
  const run:any=observation();
  switch(mode){
   case "missing":delete run.budget_adjustment;break;
   case "wrong_run":run.id="other";break;
   case "wrong_project":run.project_id="other";break;
   case "wrong_workspace":run.workspace_epoch="other";break;
   case "changed_cost":run.budget.max_cost_quota=60000;break;
   case "wrong_origin":run.budget_adjustment.previous_max_model_steps=11;break;
   case "regressed_usage":run.budget.started_model_steps=2;break;
   case "future_event":run.budget_adjustment.event_sequence=19;break;
   case "missing_digest":delete run.budget_adjustment.decision_digest;break;
   case "changed_policy":run.budget.policy_version="new";break;
   case "over_limit":run.budget_adjustment.max_model_steps=run.budget.max_model_steps=101;break;
   case "wrong_effective_cap":run.budget.max_model_steps=21;break;
  }
  assert.throws(()=>appliedTeamRunBudget(original,source,run),/budget_adjustment_invalid/);
 });
}
test("actual original run consumes server projection without rewriting startup",{skip:!process.env.TEAM_APPLIED_BUDGET_PROJECTION},()=>{
 const run=JSON.parse(readFileSync(process.env.TEAM_APPLIED_BUDGET_PROJECTION!,"utf8"));
 const input=JSON.parse(readFileSync(process.env.TEAM_APPLIED_BUDGET_ORIGINAL!,"utf8"));
 const before=JSON.stringify(input.source);
 assert.deepEqual(appliedTeamRunBudget(input.original,input.source,run),{...input.original,maxModelSteps:20});
 assert.equal(run.budget.started_model_steps,4);assert.equal(JSON.stringify(input.source),before);
});
