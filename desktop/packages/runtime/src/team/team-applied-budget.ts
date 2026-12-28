import type { TeamPublicRunSourceSeed } from "./team-context-store";

export interface FrozenTeamBudget { maxModelSteps:number; maxCostQuota:number; policyVersion?:string; roleLifetime?:boolean }

/** Consume only an authenticated run projection. Never creates an adjustment,
 * edits the start journal, or uses discovery defaults as permission. */
export function appliedTeamRunBudget(original:FrozenTeamBudget,source:TeamPublicRunSourceSeed,run:Record<string,unknown>):FrozenTeamBudget {
 const reject=()=>{throw Error("team_original_resume_budget_adjustment_invalid");};
 const b=run.budget as Record<string,unknown>|undefined;
 const i=source.identity;
 if(!b||run.id!==source.runId||run.project_id!==source.projectId||run.session_id!==i.threadId
  ||run.client_instance_id!==i.clientInstanceId||run.workspace_id!==i.workspaceId||run.workspace_epoch!==i.workspaceEpoch
  ||b.max_cost_quota!==original.maxCostQuota)reject();
 if(b!.max_model_steps===original.maxModelSteps&&run.budget_adjustment===undefined)return {...original};
 const a=run.budget_adjustment as Record<string,unknown>|undefined;
 if(!a||a.schema!=="team-applied-budget-adjustment/v1"||a.run_id!==source.runId
  ||original.policyVersion!==undefined&&b!.policy_version!==original.policyVersion
  ||typeof a.decision_id!=="string"||!a.decision_id||typeof a.decision_digest!=="string"||!/^[a-f0-9]{64}$/.test(a.decision_digest)
  ||a.previous_max_model_steps!==original.maxModelSteps||a.max_cost_quota!==original.maxCostQuota
  ||a.max_model_steps!==b!.max_model_steps||!Number.isSafeInteger(a.max_model_steps)||Number(a.max_model_steps)<=original.maxModelSteps||Number(a.max_model_steps)>100
  ||!Number.isSafeInteger(a.event_sequence)||Number(a.event_sequence)<=0||!Number.isSafeInteger(run.event_sequence)||Number(a.event_sequence)>Number(run.event_sequence)
  ||!Number.isSafeInteger(a.started_model_steps_at_decision)||Number(a.started_model_steps_at_decision)<0
  ||!Number.isSafeInteger(b!.started_model_steps)||Number(b!.started_model_steps)<Number(a.started_model_steps_at_decision)||Number(b!.started_model_steps)>Number(a.max_model_steps))reject();
 return {...original,maxModelSteps:Number(a!.max_model_steps)};
}
