import { canonicalJSON } from "./team-context-protocol";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlTransport } from "./team-control-protocol";
import type { TeamModelGrant } from "./team-owned-provider";
import type { OwnedTeamToolCall, OwnedTeamToolResult, TeamOwnedToolDispatcherPorts } from "./team-owned-tool-dispatcher";
import { TeamTaskFilePolicyDigestRejected, type TeamTaskFilePolicy } from "./team-task-file-policy";
import type { TeamTaskFileJournal } from "./team-task-file-journal";
import { TeamTaskFileMeasurementError } from "./team-task-file-measurement";
import { taskFileInvalid, type TeamTaskFileContext } from "./team-task-file-contract";
import { teamToolReplyWithReceipt, type TeamToolEvidenceReceipt } from "./team-tool-result-receipt";

export interface TeamTaskFileDispatcherOptions {
  policy:TeamTaskFilePolicy; journal:TeamTaskFileJournal;
  authGeneration:string;projectId:string;workspaceId:string;workspaceEpoch:string;planVersion:number;workerEpoch:number;
}
export function taskFileDispatcherContext(options:TeamTaskFileDispatcherOptions,grant:TeamModelGrant,key:string,args:unknown):TeamTaskFileContext{
  const selected=options.policy.select(args),p=selected.policy;
  if(p.run_id!==grant.run_id||p.task_id!==grant.task_id||p.project_id!==options.projectId||p.workspace_epoch!==options.workspaceEpoch||p.plan_version!==options.planVersion)taskFileInvalid();
  return{operationKey:key,authGeneration:options.authGeneration,projectId:options.projectId,runId:grant.run_id,taskId:grant.task_id,
    grantId:grant.grant_id,clientInstanceId:grant.client_instance_id,workspaceId:options.workspaceId,workspaceEpoch:options.workspaceEpoch,
    planVersion:options.planVersion,workerEpoch:options.workerEpoch,bundleDigest:grant.bundle_digest,policyDigest:selected.digest,policy:p};
}
type RecoveryPorts={grant:TeamModelGrant;transport:TeamControlTransport;assertOwnerScope():void;taskFiles:TeamTaskFileDispatcherOptions;signal?:AbortSignal};
const reply=(value:OwnedTeamToolResult,receipt:TeamToolEvidenceReceipt)=>teamToolReplyWithReceipt(value,receipt);
export type TeamTaskFileReconciliation = Awaited<ReturnType<TeamTaskFileReconciler["reconcile"]>>;
export class TeamTaskFileReconciler {
  constructor(private readonly p:RecoveryPorts){}
  async admit(context:TeamTaskFileContext,args:unknown){const p=this.p;p.assertOwnerScope();
    const response=await typedTeamClient(p.transport)("operation_admit",Buffer.from(JSON.stringify({grant_id:p.grant.grant_id,grant_token:p.grant.grant_token,
      client_instance_id:p.grant.client_instance_id,operation_key:context.operationKey,tool_name:"verify_task_files",arguments:args})),{runId:p.grant.run_id},p.signal);
    if(response.status!==200)throw Error("team_operation_admission_denied");p.assertOwnerScope();
    return p.taskFiles.journal.observe(context,new TextDecoder("utf8",{fatal:true}).decode(response.body));
  }
  async flush(context:TeamTaskFileContext){this.p.assertOwnerScope();const acked=this.p.taskFiles.journal.acknowledged(context);if(acked)return acked;
    const result=this.p.taskFiles.journal.queue(context);if(result)await this.deliver(context.operationKey,result.payload);return this.p.taskFiles.journal.acknowledged(context);}
  async deliver(key:string,payload:string):Promise<void>{const p=this.p;p.assertOwnerScope();const request=p.taskFiles.journal.request(key);if(!request)taskFileInvalid();
    const context=taskFileDispatcherContext(p.taskFiles,p.grant,key,request!.args),expected=p.taskFiles.journal.result(context);
    if(!expected||expected.payload!==payload)taskFileInvalid();const{run_id:runId,...body}=JSON.parse(payload);if(runId!==p.grant.run_id)taskFileInvalid();
    const response=await typedTeamClient(p.transport)("operation_result",Buffer.from(JSON.stringify(body)),{runId},p.signal);
    if(response.status!==200)throw Error("team_operation_result_pending");p.assertOwnerScope();p.taskFiles.journal.acknowledge(context,new TextDecoder("utf8",{fatal:true}).decode(response.body));
  }
  async reconcile(key:string,args:unknown){const p=this.p,context=taskFileDispatcherContext(p.taskFiles,p.grant,key,args),local=p.taskFiles.journal.operation(context);
    if(!local)taskFileInvalid();p.assertOwnerScope();const acked=p.taskFiles.journal.acknowledged(context);
    if(acked)return{remoteState:JSON.parse(acked.payload).state as "completed"|"unknown",localState:local!.state,started:local!.started,...(acked.reply?{reply:reply(acked.reply,acked.receipt)}:{})};
    const observed=await this.admit(context,args),result=await this.flush(context);
    return{remoteState:observed.remoteState,localState:local!.state,started:local!.started,...(result?.reply?{reply:reply(result.reply,result.receipt)}:{})};
  }
}
export class TeamTaskFileDispatcher {
  private readonly options:TeamTaskFileDispatcherOptions;private readonly recovery:TeamTaskFileReconciler;
  constructor(private readonly p:TeamOwnedToolDispatcherPorts){if(!p.taskFiles)taskFileInvalid();this.options=p.taskFiles!;this.recovery=new TeamTaskFileReconciler({...p,taskFiles:this.options});}
  async execute(call:OwnedTeamToolCall,key:string):Promise<OwnedTeamToolResult>{const p=this.p,j=this.options.journal;
    p.assertOwnerScope();
    let context:TeamTaskFileContext;
    try{context=taskFileDispatcherContext(this.options,p.grant,key,call.args);}
    catch(error){
      if(!(error instanceof TeamTaskFilePolicyDigestRejected))throw error;
      return{success:false,contentItems:[{type:"inputText",text:canonicalJSON({schema:"team-task-file-argument-rejection/v1",state:"failed",
        admitted:false,executed:false,may_have_written:false,error_code:"team_task_file_policy_digest_mismatch",expected_policy_digest:error.expectedPolicyDigest,
        instruction:"Use the frozen task_file_policy input digest, not its input key suffix. Submit a new corrected tool call; the rejected call was not executed."})}]};
    }
    p.assertOwnerScope();const original=j.operation(context);let observed:Awaited<ReturnType<TeamTaskFileReconciler["admit"]>>|undefined;
    if(original){const acked=j.acknowledged(context);if(acked){if(acked.reply)return reply(acked.reply,acked.receipt);taskFileInvalid();}
      observed=await this.recovery.admit(context,call.args);const recovered=await this.recovery.flush(context);if(recovered?.reply)return reply(recovered.reply,recovered.receipt);
      if(original.state!=="prepared"||original.started!==false||observed.remoteState!=="admitted")taskFileInvalid();p.gate.assertAuthorized(original.operation);}
    const operation=p.operation(call,key);if(operation.operationId!==key||operation.tool!=="verify_task_files"||canonicalJSON(operation.args)!==canonicalJSON(call.args)
      ||original&&canonicalJSON(original.operation)!==canonicalJSON(operation))taskFileInvalid();
    let entered=false;
    let result:OwnedTeamToolResult;
    try{result=await p.gate.runTaskFile(operation,{prepare:input=>j.prepare(context,input),claim:(input,digest)=>j.claim(context,input,digest),finish:(state,result)=>j.finish(context,state,result)},
      async()=>{const admission=observed??await this.recovery.admit(context,call.args);if(admission.remoteState!=="admitted")taskFileInvalid();return admission;},
      async()=>{entered=true;p.assertOwnerScope();p.gate.assertAuthorized(operation);return p.execute(call);},
      error=>({success:false,error_code:error instanceof TeamTaskFileMeasurementError?error.code:"execution_unknown"}));
    }catch(error){if(entered)await this.recovery.flush(context);throw error;}
    const acknowledged=await this.recovery.flush(context);if(!acknowledged)taskFileInvalid();return reply(result,acknowledged!.receipt);
  }
  deliver(key:string,payload:string){return this.recovery.deliver(key,payload);}
  reconcile(key:string,args:unknown){return this.recovery.reconcile(key,args);}
}
