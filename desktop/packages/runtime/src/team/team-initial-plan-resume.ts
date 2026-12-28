import {canonicalJSON,parseTeamJSON,teamBytesDigest,validateTeamHandoff} from "./team-context-protocol";
import type {TeamContextStore,TeamHandoffFilePort,TeamPublicRunSourceSeed} from "./team-context-store";
import {sqliteTransaction,type TeamSqliteDatabase} from "./team-workspace-lock";

export interface TeamInitialPlanResume { run:Record<string,unknown>; authGeneration:string }
const object=(v:unknown)=>v&&typeof v==="object"&&!Array.isArray(v)?v as Record<string,unknown>:undefined;
const denied=()=>{throw Error("team_initial_plan_resume_unproven");};

/** Read from the authenticated original-run endpoint, never model output. */
export function initialTeamPlan(source:TeamPublicRunSourceSeed,run:Record<string,unknown>):Record<string,unknown> {
 const i=source.identity,receipt=source.initialContext?.receipt;
 if(!source.runId||!receipt||!source.initialContext||run.id!==source.runId||run.project_id!==source.projectId
  ||run.session_id!==i.threadId||run.client_instance_id!==i.clientInstanceId||run.workspace_id!==i.workspaceId||run.workspace_epoch!==i.workspaceEpoch
  ||run.version!==1||run.worker_epoch!==1||!["awaiting_client_commit","running"].includes(String(run.state))
  ||!Number.isSafeInteger(run.event_sequence)||Number(run.event_sequence)<1||run.parent_run_id||run.workstream_kind==="intake"
  ||!Array.isArray(run.handoffs)||run.handoffs.length>1||!Array.isArray(run.tasks))denied();
 // The established handoffs array contains proposed candidates only and
 // historically omitted state. Accepted initial plans have a separate receipt.
 const proposed=(run.handoffs as unknown[])[0];
 const candidate=proposed?{state:"proposed",...object(proposed)}:object(run.initial_plan);
 if(!candidate||candidate.kind!=="plan"||candidate.run_version!==1||!["proposed","accepted"].includes(String(candidate.state))
  ||candidate.base_receipt_id!==receipt!.context_receipt_id||typeof candidate.content!=="string"
  ||(run.tasks as unknown[]).some(v=>{const task=object(v);return !task||!["pending","ready"].includes(String(task.state))||task.started_model_steps!==undefined&&task.started_model_steps!==0;}))denied();
 const envelope=object(parseTeamJSON(source.initialContext!.rawBody)),base=object(envelope?.handoff);
 if(!base||candidate!.base_file_digest!==base.file_digest)denied();
 const parsed=validateTeamHandoff(candidate!.content as string);
 if(parsed.fileDigest!==candidate!.file_digest||parsed.payloadDigest!==candidate!.payload_digest||parsed.lastCommitId!==candidate!.commit_id)denied();
 if(candidate!.state==="proposed"&&(run.state!=="awaiting_client_commit"||(run.tasks as unknown[]).length!==0||run.input_snapshot_id!==receipt!.context_receipt_id))denied();
 if(candidate!.state==="accepted"&&(run.state!=="running"||run.input_snapshot_id!==candidate!.committed_receipt_id||typeof candidate!.committed_receipt_id!=="string"))denied();
 return candidate!;
}

/** Called while holding the workspace controller lease. Only this run's
 * initial plan is eligible; no old role result or model step is revived. */
export function assertInitialPlanLocal(db:TeamSqliteDatabase,store:TeamContextStore,source:TeamPublicRunSourceSeed,file:TeamHandoffFilePort,control:TeamInitialPlanResume):string {
 const candidate=initialTeamPlan(source,control.run),i=source.identity;
 if(!/^\d+$/.test(control.authGeneration)||store.authRevoked(control.authGeneration)||db.prepare("SELECT 1 FROM team_auth_tombstones LIMIT 1").get())denied();
 const stop=db.prepare("SELECT * FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=?").get(source.runId,i.threadId);
 if(stop&&stop.reason!=="pause")denied();
 if(db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_role_attempts'").get())for(const row of db.prepare("SELECT state_json FROM team_role_attempts").all()){
  const attempt=object(parseTeamJSON(String(row.state_json)));if(object(attempt?.seed)?.runId===source.runId)denied();
 }
 const journal=store.handoffAckRecoveryJournal(i.clientInstanceId,i.threadId);
 if(journal.pending(source.runId!).length)denied();
 const rows=db.prepare("SELECT commit_id FROM team_handoff_ack_recovery WHERE run_id=? AND thread_id=?").all(source.runId,i.threadId);
 if(candidate.state==="accepted"){
  const ack=journal.get(String(candidate.commit_id));
  if(rows.length!==1||!ack||ack.state!=="acked"||ack.identity.candidateKind!=="plan"||ack.identity.contextReceiptId!==candidate.committed_receipt_id)denied();
  journal.prove(ack!,control.run,file,false);return String(candidate.commit_id);
 }
 const base=object(object(parseTeamJSON(source.initialContext!.rawBody))?.handoff);
 if(rows.length||file.read()!==base?.content||teamBytesDigest(file.read()!)!==candidate.base_file_digest)denied();
 if(store.publicRunHistory(source.runId!,i.threadId)!==source.initialHistoryRaw)denied();
 return "";
}

export function resumeInitialPlanPause(db:TeamSqliteDatabase,store:TeamContextStore,source:TeamPublicRunSourceSeed,file:TeamHandoffFilePort,control:TeamInitialPlanResume):void {
 sqliteTransaction(db,()=>{
  assertInitialPlanLocal(db,store,source,file,control);
  const stop=db.prepare("SELECT * FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=?").get(source.runId,source.identity.threadId);
  if(!stop)return;
  const candidate=initialTeamPlan(source,control.run);
  db.prepare("DELETE FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=? AND reason='pause' AND at_ms=?").run(source.runId,source.identity.threadId,stop.at_ms);
  if(Number(db.prepare("SELECT changes() AS n").get()!.n)!==1)denied();
  db.prepare("INSERT INTO team_handoff_stop_events(run_id,thread_id,at_ms,kind,detail_json) VALUES(?,?,?,?,?)")
   .run(source.runId,source.identity.threadId,Date.now(),"initial-plan-resumed",canonicalJSON({originalStop:{...stop},candidateId:candidate.id,eventSequence:control.run.event_sequence,sourceReceipt:source.initialContext!.receipt.context_receipt_id,authGeneration:control.authGeneration,handler:"resumeInitialPlanPause"}));
 });
}
