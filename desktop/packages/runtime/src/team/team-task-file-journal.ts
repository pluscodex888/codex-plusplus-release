import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamJSONDigest } from "./team-context-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import type { TeamContextStore, TeamWorkspaceRegistration } from "./team-context-store";
import type { TeamToolOperation } from "./team-pre-tool-gate";
import { teamOwnedToolResultPayload, type OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import { parseTeamTaskFileAdmission, parseTeamTaskFileArgs, parseTeamTaskFileBinding, taskFileExact, taskFileInvalid, taskFileJSON,
  type TeamTaskFileContext, type TeamTaskFileAdmission, type TeamTaskFileRemoteState } from "./team-task-file-contract";

/** Independent nullable columns on the original operation/admission journal.
 * No image row acquires a file-verification meaning or a never-started default. */
export class TeamTaskFileJournal {
  constructor(private readonly db:TeamSqliteDatabase, readonly registration:TeamWorkspaceRegistration,
    private readonly store:Pick<TeamContextStore,"authRevoked"|"queueToolResult">){
    sqliteTransaction(db,()=>{
      const columns=db.prepare("PRAGMA table_info(team_operation_admissions)").all();
      for(const column of ["file_binding_json","file_binding_sha256","file_receipt_json"])
        if(!columns.some(row=>row.name===column))db.exec(`ALTER TABLE team_operation_admissions ADD COLUMN ${column} TEXT`);
      if(!db.prepare("PRAGMA table_info(team_operations)").all().some(row=>row.name==="file_started"))db.exec("ALTER TABLE team_operations ADD COLUMN file_started INTEGER");
    });
  }
  private validate(context:TeamTaskFileContext,operation:TeamToolOperation):void{
    if(context.workspaceId!==this.registration.workspaceId||context.workspaceEpoch!==this.registration.workspaceEpoch
      ||operation.operationId!==context.operationKey||operation.ownerScope!==this.registration.accountScope||operation.authGeneration!==context.authGeneration
      ||operation.executionId!==context.runId||operation.workspaceEpoch!==context.workspaceEpoch||operation.grantId!==context.grantId
      ||operation.assignmentRevision!==String(context.planVersion)||operation.grantRevision!==String(context.workerEpoch)
      ||operation.tool!=="verify_task_files"||operation.effect!=="read")taskFileInvalid();
    const args=parseTeamTaskFileArgs(operation.args),p=context.policy;
    if(args.policy_digest!==context.policyDigest||args.spec_sha256!==p.spec.sha256||args.spec_path!==p.spec.path||args.submission_id!==p.target.submission_id)taskFileInvalid();
  }
  operation(context:TeamTaskFileContext):{state:string;started:boolean|null;operation:TeamToolOperation;resultRaw:string|null}|undefined{
    const row=this.db.prepare("SELECT * FROM team_operations WHERE operation_id=?").get(context.operationKey);if(!row)return undefined;
    if(typeof row.input_json!=="string"||row.input_digest!==teamBytesDigest(row.input_json)||row.execution_id!==context.runId)taskFileInvalid();
    const operation=parseTeamJSON(row.input_json as string) as unknown as TeamToolOperation;this.validate(context,operation);
    if(row.file_started!==null&&row.file_started!==0&&row.file_started!==1)taskFileInvalid();
    return{state:String(row.state),started:row.file_started===null?null:row.file_started===1,operation,resultRaw:row.result_json as string|null};
  }
  request(key:string):{args:unknown}|undefined{
    const row=this.db.prepare("SELECT input_json,input_digest FROM team_operations WHERE operation_id=?").get(key);if(!row)return undefined;
    const operation=parseTeamJSON(String(row.input_json)) as unknown as TeamToolOperation;if(operation.tool!=="verify_task_files")return undefined;
    if(row.input_digest!==teamBytesDigest(String(row.input_json))||operation.operationId!==key||operation.ownerScope!==this.registration.accountScope
      ||operation.workspaceEpoch!==this.registration.workspaceEpoch)taskFileInvalid();return{args:parseTeamTaskFileArgs(operation.args)};
  }
  keysForGrant(runId:string,grantId:string):string[]{return this.db.prepare("SELECT operation_id FROM team_operations WHERE execution_id=? AND json_extract(input_json,'$.grantId')=? AND json_extract(input_json,'$.tool')='verify_task_files' ORDER BY rowid").all(runId,grantId).map(row=>String(row.operation_id));}
  prepare(context:TeamTaskFileContext,input:string):void{
    const operation=parseTeamJSON(input) as unknown as TeamToolOperation;this.validate(context,operation);
    sqliteTransaction(this.db,()=>{
      const original=this.operation(context);if(original){if(original.started===null||canonicalJSON(original.operation)!==input)taskFileInvalid();return;}
      this.db.prepare("INSERT INTO team_operations(operation_id,input_digest,execution_id,input_json,state,result_json,file_started) VALUES(?,?,?,?,'prepared',NULL,0)")
        .run(context.operationKey,teamBytesDigest(input),context.runId,input);
    });
  }
  admission(context:TeamTaskFileContext):TeamTaskFileAdmission|undefined{
    if(!this.operation(context))taskFileInvalid();
    const row=this.db.prepare("SELECT * FROM team_operation_admissions WHERE operation_key=?").get(context.operationKey);
    if(!row||row.file_binding_json===null&&row.file_binding_sha256===null&&row.file_receipt_json===null)return undefined;
    if(typeof row.file_binding_json!=="string"||typeof row.file_binding_sha256!=="string"||typeof row.remote_id!=="string")taskFileInvalid();
    return{operationId:row.remote_id as string,operationKey:context.operationKey,bindingJSON:row.file_binding_json as string,bindingSHA256:row.file_binding_sha256 as string,
      binding:parseTeamTaskFileBinding(row.file_binding_json as string,row.file_binding_sha256 as string,context,row.remote_id as string)};
  }
  observe(context:TeamTaskFileContext,raw:string):TeamTaskFileAdmission&{remoteState:TeamTaskFileRemoteState}{
    const observed=parseTeamTaskFileAdmission(raw,context);
    sqliteTransaction(this.db,()=>{
      if(!this.operation(context))taskFileInvalid();const old=this.admission(context);
      if(old){if(old.operationId!==observed.operationId||old.bindingJSON!==observed.bindingJSON||old.bindingSHA256!==observed.bindingSHA256)taskFileInvalid();return;}
      const existing=this.db.prepare("SELECT * FROM team_operation_admissions WHERE operation_key=?").get(context.operationKey);
      if(existing&&(existing.remote_id!==observed.operationId||existing.file_receipt_json!==null||existing.self_binding_json!==null))taskFileInvalid();
      this.db.prepare("INSERT OR IGNORE INTO team_operation_admissions(operation_key,remote_id) VALUES(?,?)").run(context.operationKey,observed.operationId);
      this.db.prepare("UPDATE team_operation_admissions SET file_binding_json=?,file_binding_sha256=? WHERE operation_key=?").run(observed.bindingJSON,observed.bindingSHA256,context.operationKey);
    });return observed;
  }
  claim(context:TeamTaskFileContext,input:string,digest:string):void{
    sqliteTransaction(this.db,()=>{
      const operation=this.operation(context),admission=this.admission(context);
      if(!operation||operation.state!=="prepared"||operation.started!==false||canonicalJSON(operation.operation)!==input
        ||this.store.authRevoked(context.authGeneration)||!admission||admission.bindingSHA256!==digest)taskFileInvalid();
      this.db.prepare("UPDATE team_operations SET file_started=1 WHERE operation_id=? AND state='prepared' AND file_started=0").run(context.operationKey);
    });
  }
  finish(context:TeamTaskFileContext,state:"completed"|"unknown",result:unknown):void{
    sqliteTransaction(this.db,()=>{const original=this.operation(context),raw=canonicalJSON(result);
      if(!original||original.started!==true)taskFileInvalid();
      if(original.state!=="prepared"){if(original.state!==state||original.resultRaw!==raw)taskFileInvalid();return;}
      this.db.prepare("UPDATE team_operations SET state=?,result_json=? WHERE operation_id=? AND state='prepared'").run(state,raw,context.operationKey);
    });
  }
  result(context:TeamTaskFileContext):{payload:string;reply?:OwnedTeamToolResult}|undefined{
    const operation=this.operation(context);if(!operation||operation.state==="prepared")return undefined;
    if(operation.started!==true||typeof operation.resultRaw!=="string")taskFileInvalid();const admission=this.admission(context);if(!admission)taskFileInvalid();
    const saved=parseTeamJSON(operation.resultRaw!) as unknown as OwnedTeamToolResult;
    let result:unknown=saved,reply:OwnedTeamToolResult|undefined;
    if(operation.state==="completed"){
      if(saved.success!==true||!Array.isArray(saved.contentItems)||!saved.operationFacts)taskFileInvalid();
      result=teamOwnedToolResultPayload(saved);reply=saved;
    }else{taskFileExact(saved,"success,error_code");if(saved.success!==false)taskFileInvalid();}
    return{payload:canonicalJSON({run_id:context.runId,operation_id:admission!.operationId,client_instance_id:context.clientInstanceId,state:operation.state,result}),...(reply?{reply}:{})};
  }
  queue(context:TeamTaskFileContext):ReturnType<TeamTaskFileJournal["result"]>{const result=this.result(context);if(result)this.store.queueToolResult(context.operationKey,result.payload);return result;}
  private validateReceipt(context:TeamTaskFileContext,value:unknown,admission:TeamTaskFileAdmission,expected:{payload:string}):string {
    const receipt=taskFileExact(taskFileJSON(JSON.stringify(value),4096),"schema,operation_id,operation_key,binding_digest,result_digest,state");
    const result=JSON.parse(expected.payload);
    if(receipt.schema!=="team-task-file-receipt/v1"||receipt.operation_id!==admission.operationId||receipt.operation_key!==context.operationKey
      ||receipt.binding_digest!==admission.bindingSHA256||receipt.result_digest!==teamJSONDigest(JSON.stringify(result.result))||receipt.state!==result.state)taskFileInvalid();
    return canonicalJSON(receipt);
  }
  /** A saved ACK is reusable only together with the original local evidence.
   * This does not acquire execution authority or change any journal state. */
  acknowledged(context:TeamTaskFileContext):(NonNullable<ReturnType<TeamTaskFileJournal["result"]>> & {receipt: import("./team-tool-result-receipt").TeamToolEvidenceReceipt})|undefined{
    return sqliteTransaction(this.db,()=>{
      const operation=this.operation(context);if(!operation)taskFileInvalid();
      const outbox=this.db.prepare("SELECT kind,payload,status FROM team_outbox WHERE event_id=?").get(context.operationKey);
      const row=this.db.prepare("SELECT file_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(context.operationKey);
      const saved=row?.file_receipt_json;
      if(outbox?.status!=="acked" && (saved===undefined||saved===null))return undefined;
      if(outbox?.status!=="acked"||outbox.kind!=="tool_result"||typeof saved!=="string")taskFileInvalid();
      const admission=this.admission(context),expected=this.result(context);
      if(!admission||!expected||outbox.payload!==expected.payload)taskFileInvalid();
      if(this.validateReceipt(context,parseTeamJSON(saved as string),admission!,expected!)!==saved)taskFileInvalid();
      return {...expected!,receipt:parseTeamJSON(saved as string) as unknown as import("./team-tool-result-receipt").TeamToolEvidenceReceipt};
    });
  }
  acknowledge(context:TeamTaskFileContext,raw:string):void{
    sqliteTransaction(this.db,()=>{
      const admission=this.admission(context),expected=this.result(context);if(!admission||!expected)taskFileInvalid();
      const row=this.db.prepare("SELECT * FROM team_outbox WHERE event_id=?").get(context.operationKey);
      if(row?.kind!=="tool_result"||row.payload!==expected.payload)taskFileInvalid();
      if(Buffer.byteLength(raw)>262144)taskFileInvalid();
      const response=parseTeamJSON(raw) as Record<string,unknown>;
      if(response.success!==true||Object.keys(response).some(k=>!["success","issue_observation","issue_observation_deferred","task_file_receipt"].includes(k)))taskFileInvalid();
      const frozen=this.validateReceipt(context,response.task_file_receipt,admission!,expected!);
      const prior=this.db.prepare("SELECT file_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(context.operationKey);
      if(prior?.file_receipt_json!==null&&prior?.file_receipt_json!==frozen)taskFileInvalid();
      this.db.prepare("UPDATE team_operation_admissions SET file_receipt_json=? WHERE operation_key=?").run(frozen,context.operationKey);
      this.db.prepare("UPDATE team_outbox SET status='acked' WHERE event_id=?").run(context.operationKey);
    });
  }
}
