import test from 'node:test';
import assert from 'node:assert/strict';
import {TeamPublicRunSession} from '../src/team/team-public-run-session';
// Exercise the actual advance consumer: the budget helper alone previously
// passed while advance tried to canonicalize an absent adjustment as JSON.
for(const changed of [false,true])test(changed?'resume rejects an unexplained budget increase':'resume without a budget adjustment reaches the next coordinator stage',async()=>{
 const source={runId:'run',projectId:'project',startBodyRaw:JSON.stringify({max_model_steps:10,max_cost_quota:50000}),identity:{threadId:'thread',clientInstanceId:'client',workspaceId:'workspace',workspaceEpoch:'epoch'}};
 const observation={id:'run',project_id:'project',session_id:'thread',client_instance_id:'client',workspace_id:'workspace',workspace_epoch:'epoch',tasks:[],handoffs:[],budget:{max_model_steps:10,max_cost_quota:50000}};
 let journalReads=0;const next=Error('reached_next_coordinator_stage');
 const options:any={binding:{threadId:'thread',clientTurnId:'turn'},budget:{maxModelSteps:10,maxCostQuota:50000},initialHistoryRaw:'[]',assertScope:()=>{},authGeneration:()=> '7',roleExecutor:{},
  workspace:{clientInstanceId:'client',assertWriteOwnership:()=>{},store:{registration:{workspaceId:'workspace',workspaceEpoch:'epoch'},authRevoked:()=>false,
   handoffAckRecoveryJournal:()=>{if(++journalReads===2)throw next;return {pending:()=>[]}}}},
  acceptedRun:{source,budgetObservation:observation,roleNotForwardedRecovery:{}}};
 const session:any=new TeamPublicRunSession(options);session.runId='run';session.grantGeneration='7';
 session.call=async()=>({...observation,budget:{...observation.budget,max_model_steps:changed?11:10}});
 await assert.rejects(session.advance('run',new AbortController().signal),e=>changed?(e as Error).message==='team_original_resume_budget_adjustment_invalid':e===next);
 assert.equal(journalReads,changed?1:2);
});
