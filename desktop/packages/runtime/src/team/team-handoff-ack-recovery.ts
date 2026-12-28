import { canonicalJSON, parseTeamJSON, teamBytesDigest, validateTeamHandoff } from "./team-context-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import type { TeamContextStore, TeamHandoffFilePort } from "./team-context-store";
import { typedTeamClient } from "./team-control-client";
import { decodeTeamControlJSON, TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL, type TeamControlTransport } from "./team-control-protocol";
import type { TeamRoleAttempt } from "./team-role-attempt-store";
import { verifyTeamTransportRecoveryGrant } from "./team-not-forwarded-recovery";
import { verifyTeamReportSuccessorGrant } from "./team-report-successor";

export interface TeamHandoffAckIdentity {
  runId: string; candidateId: string; commitId: string; contextReceiptId: string;
  baseReceiptId: string; runVersion: number; workerEpoch:number; candidateRaw: string; fileDigest: string; payloadDigest: string;
  ownerInstanceId: string;
  authGeneration?: string;
  candidateKind: "role_result" | "plan" | "project_result";
}
function confirmsHandoff(identity: TeamHandoffAckIdentity, event: Record<string,unknown>): boolean {
  const payload=event.payload as Record<string,unknown> | undefined;
  return payload?.candidate_id===identity.candidateId && payload?.context_receipt_id===identity.contextReceiptId
    && (identity.candidateKind==="role_result" && event.kind==="handoff.locally_committed" && payload.semantic_accepted===false
      || identity.candidateKind==="plan" && event.kind==="handoff.accepted" && typeof payload.state==="string"
      || identity.candidateKind==="project_result" && event.kind==="project.completed");
}
/** Admission is carried only by the explicit one-use original-run control.
 * An active run projection alone is never permission to remove a local stop. */
export interface TeamSystemPauseResumeProof {
  schema: "team-system-pause-resume/v1";
  runId: string; threadId: string; commitId: string; contextReceiptId: string;
  stopRaw: string; stopDigest: string; stopEventSequence: number;
  evidenceDigest: string; runVersion: number; workerEpoch: number; authorizedEventSequence: number;
  /** Optional signed ingress-repair scope. A current server marker must be
   * verified before the original stop can be consumed; this is not a grant. */
  ingressRepairBindingRaw?: string;
  /** Completed, already billed response projected into one new plan candidate.
   * Its independent signed receipt is verified before consuming this pause. */
  completedSourceIDsBindingRaw?: string;
}
export interface TeamHandoffAckCheckpoint {
  identity: TeamHandoffAckIdentity; scope: string; bodyRaw: string; digest: string;
  state: "pending" | "acked" | "suppressed";
  classification: "pending" | "unknown" | "protocol_conflict" | "local_conflict";
  failureCount: number; sendCount: number; failedSendCount:number; checkCount: number; checkFailureCount:number; pollCount:number; lastCheckAt:number|null;
  firstUnresolvedAt: number; lastAttemptAt: number | null; nextAttemptAt: number;
  eventCursor: number;
  ackEventRaw?: string;
}
export const TEAM_HANDOFF_RECOVERY_MAX_INTERVAL_MS = 3_600_000;
export function handoffRecoveryDelay(failures: number): number {
  return Math.min(TEAM_HANDOFF_RECOVERY_MAX_INTERVAL_MS, 5000 * 2 ** Math.min(20, Math.max(0, failures - 1)));
}
interface TeamHandoffRepairPermit {
  checkpointDigest: string; failureCount: number; sendCount: number;
  evidenceDigest: string; validationPolicy: string; bodyDigest: string;
}
export class TeamHandoffAckResponseError extends Error {
  constructor(readonly status: number, readonly code: string) { super("team_control_handoff_ack_failed"); }
}
export class TeamHandoffRecoverySaved extends Error {
  constructor(readonly checkpoint: TeamHandoffAckCheckpoint, original?: unknown) {
    super(original instanceof Error ? original.message : "team_handoff_ack_recovery_pending");
  }
}
export async function untilStopped<T>(work:Promise<T>,signal:AbortSignal):Promise<T>{
  let reject!:(reason:unknown)=>void;
  const stopped=new Promise<never>((_,r)=>{reject=r;}),abort=()=>reject(signal.reason);
  signal.addEventListener("abort",abort,{once:true});
  try{signal.throwIfAborted();return await Promise.race([work,stopped]);}
  finally{signal.removeEventListener("abort",abort);}
}

/** Delivery facts in the original context DB. No grant, tool or model capability. */
export class TeamHandoffAckRecoveryJournal {
  constructor(private readonly db: TeamSqliteDatabase, private readonly store: TeamContextStore,
    private readonly clientInstanceId: string, private readonly threadId: string) {
    db.exec(`CREATE TABLE IF NOT EXISTS team_handoff_ack_recovery(
      commit_id TEXT PRIMARY KEY,run_id TEXT NOT NULL,thread_id TEXT NOT NULL,scope TEXT NOT NULL,state_json TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_handoff_ack_recovery_events(
      sequence INTEGER PRIMARY KEY AUTOINCREMENT,commit_id TEXT NOT NULL,at_ms INTEGER NOT NULL,kind TEXT NOT NULL,detail_json TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_handoff_ack_stops(run_id TEXT PRIMARY KEY,thread_id TEXT NOT NULL,reason TEXT NOT NULL,at_ms INTEGER NOT NULL);
      CREATE TABLE IF NOT EXISTS team_handoff_stop_events(sequence INTEGER PRIMARY KEY AUTOINCREMENT,
        run_id TEXT NOT NULL,thread_id TEXT NOT NULL,at_ms INTEGER NOT NULL,kind TEXT NOT NULL,detail_json TEXT NOT NULL);
      CREATE INDEX IF NOT EXISTS team_handoff_ack_due ON team_handoff_ack_recovery(thread_id,scope,json_extract(state_json,'$.nextAttemptAt'),json_extract(state_json,'$.firstUnresolvedAt'),commit_id);`);
  }
  private scope(): string { const r = this.store.registration; return canonicalJSON([r.accountScope, r.physical.physicalId,
    r.workspaceId, r.workspaceEpoch, r.projectKey, this.clientInstanceId, this.threadId]); }
  private decode(row: Record<string, unknown>): TeamHandoffAckCheckpoint {
    const value = parseTeamJSON(String(row.state_json)) as unknown as TeamHandoffAckCheckpoint;
    if (row.scope !== this.scope() || value.scope !== this.scope() || row.thread_id !== this.threadId
      || row.commit_id !== value.identity.commitId || row.run_id !== value.identity.runId
      || value.digest !== teamBytesDigest(canonicalJSON({ scope: value.scope, identity: value.identity, bodyRaw: value.bodyRaw }))
      || value.bodyRaw !== JSON.stringify({ commit_id: value.identity.commitId, context_receipt_id: value.identity.contextReceiptId })) throw Error("team_handoff_recovery_corrupt");
    if(value.ackEventRaw&&!confirmsHandoff(value.identity,parseTeamJSON(value.ackEventRaw) as Record<string,unknown>))throw Error("team_handoff_recovery_corrupt");
    return value;
  }
  get(commitId: string): TeamHandoffAckCheckpoint | undefined {
    const row = this.db.prepare("SELECT * FROM team_handoff_ack_recovery WHERE commit_id=?").get(commitId);
    return row && this.decode(row);
  }
  pending(runId?: string): TeamHandoffAckCheckpoint[] {
    return this.db.prepare(`SELECT * FROM team_handoff_ack_recovery WHERE thread_id=? AND scope=?
      AND json_extract(state_json,'$.state') IN ('pending','suppressed') AND (? IS NULL OR run_id=?)
      ORDER BY json_extract(state_json,'$.nextAttemptAt'),json_extract(state_json,'$.firstUnresolvedAt'),commit_id LIMIT 200`)
      .all(this.threadId,this.scope(),runId??null,runId??null).map(r=>this.decode(r));
  }
  stopped(runId: string): boolean { return !!this.db.prepare("SELECT 1 FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=?").get(runId, this.threadId); }
  stopThread(reason: "cancel" | "pause" | "authorization", now = Date.now()): void {
    const runs=this.db.prepare("SELECT run_id FROM team_public_run_sources WHERE thread_id=? AND run_id IS NOT NULL").all(this.threadId);
    for(const row of runs)this.stop(String(row.run_id),reason,now);
  }
  stop(runId: string, reason: "cancel" | "pause" | "authorization", now = Date.now()): void {
    sqliteTransaction(this.db, () => {
      const prior=this.db.prepare("SELECT * FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=?").get(runId,this.threadId);
      this.db.prepare("INSERT INTO team_handoff_stop_events(run_id,thread_id,at_ms,kind,detail_json) VALUES(?,?,?,?,?)")
        .run(runId,this.threadId,now,"stop",canonicalJSON({reason,prior:prior?{...prior}:null}));
      // A later cancel/logout must never be hidden behind a previous pause.
      if(!prior || prior.reason==="pause" || reason==="authorization")
        this.db.prepare("INSERT OR REPLACE INTO team_handoff_ack_stops VALUES(?,?,?,?)").run(runId,this.threadId,reason,now);
      for (const p of this.pending(runId)) { p.state = "suppressed"; this.write(p, "suppressed", { reason }, now); }
    });
  }
  resumeSystemPause(proof:TeamSystemPauseResumeProof, checkpoint:TeamHandoffAckCheckpoint,
    run:Record<string,unknown>,file:Pick<TeamHandoffFilePort,"read"|"inspectCommit">,now=Date.now()):void {
    sqliteTransaction(this.db,()=>{
      const i=checkpoint.identity,stop=this.db.prepare("SELECT * FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=?").get(i.runId,this.threadId);
      const stopRaw=stop&&canonicalJSON({...stop}),sequence=this.db.prepare("SELECT COALESCE(MAX(sequence),0) AS n FROM team_handoff_stop_events WHERE run_id=? AND thread_id=?").get(i.runId,this.threadId)!.n;
      if(proof.schema!=="team-system-pause-resume/v1"||!stop||stop.reason!=="pause"||stopRaw!==proof.stopRaw
        ||proof.completedSourceIDsBindingRaw!==undefined&&(proof.ingressRepairBindingRaw!==undefined||run.state!=="awaiting_client_commit")
        ||teamBytesDigest(stopRaw)!==proof.stopDigest||sequence!==proof.stopEventSequence
        ||!/^[a-f0-9]{64}$/.test(proof.evidenceDigest)||checkpoint.state!=="acked"||this.pending(i.runId).length
        ||proof.runId!==i.runId||proof.threadId!==this.threadId||proof.commitId!==i.commitId||proof.contextReceiptId!==i.contextReceiptId
        ||run.version!==proof.runVersion||run.worker_epoch!==proof.workerEpoch||run.event_sequence!==proof.authorizedEventSequence
        ||run.input_snapshot_id!==i.contextReceiptId||!["planning","running","awaiting_client_commit"].includes(String(run.state)))
        throw Error("team_system_pause_resume_unproven");
      this.prove(checkpoint,run,file);
      this.db.prepare("DELETE FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=? AND reason='pause' AND at_ms=?")
        .run(i.runId,this.threadId,stop.at_ms);
      if(Number(this.db.prepare("SELECT changes() AS n").get()!.n)!==1)throw Error("team_system_pause_resume_changed");
      this.db.prepare("INSERT INTO team_handoff_stop_events(run_id,thread_id,at_ms,kind,detail_json) VALUES(?,?,?,?,?)")
        .run(i.runId,this.threadId,now,"system-pause-resumed",canonicalJSON({originalStopRaw:stopRaw,proof,
          checkpointDigest:checkpoint.digest,runState:run.state,semanticAccepted:false}));
    });
  }
  /** Consume only a system pause after the explicit successor grant activation
   * has been committed to this same attempt. Never accepts cancel/logout. */
  resumeAfterRoleTransportRecovery(attempt: TeamRoleAttempt, checkpoint: TeamHandoffAckCheckpoint,
    run: Record<string, unknown>, file: Pick<TeamHandoffFilePort, "read" | "inspectCommit">, now = Date.now()): void {
    this.resumeAfterRoleActivation(attempt, checkpoint, run, file, now, false);
  }
  resumeAfterReportSuccessor(attempt: TeamRoleAttempt, checkpoint: TeamHandoffAckCheckpoint,
    run: Record<string, unknown>, file: Pick<TeamHandoffFilePort, "read" | "inspectCommit">, now = Date.now()): void {
    this.resumeAfterRoleActivation(attempt, checkpoint, run, file, now, true);
  }
  assertReportSuccessorPause(attempt: TeamRoleAttempt, checkpoint: TeamHandoffAckCheckpoint,
    run: Record<string, unknown>, file: Pick<TeamHandoffFilePort, "read" | "inspectCommit">): void {
    const intent=attempt.reportSuccessor,receipt=intent?.receipt.result as Record<string,unknown>|undefined;
    if(!intent||!receipt||intent.activatedAtMs||attempt.state!=="unknown"||checkpoint.identity.runId!==attempt.seed.runId
      ||checkpoint.state!=="acked"||!["plan","role_result"].includes(checkpoint.identity.candidateKind)||this.pending(attempt.seed.runId).length
      ||run.id!==attempt.seed.runId||run.state!=="paused"||run.version!==attempt.seed.runVersion||run.worker_epoch!==attempt.seed.workerEpoch
      ||run.input_snapshot_id!==checkpoint.identity.contextReceiptId||!Number.isSafeInteger(run.event_sequence)
      ||Number(run.event_sequence)<Number(receipt.receipt_sequence))throw Error("team_report_successor_pause_unproven");
    const stop=this.db.prepare("SELECT reason FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=?").get(run.id,this.threadId);
    if(stop&&stop.reason!=="pause")throw Error("team_report_successor_pause_unproven");
    this.prove(checkpoint,run,file);
  }
  private resumeAfterRoleActivation(attempt: TeamRoleAttempt, checkpoint: TeamHandoffAckCheckpoint,
    run: Record<string, unknown>, file: Pick<TeamHandoffFilePort, "read" | "inspectCommit">, now: number, reportSuccessor: boolean): void {
    sqliteTransaction(this.db, () => {
      // This feature owns a local pause marker only. If no marker exists,
      // activation must not acquire an unrelated old handoff prerequisite.
      const stop = this.db.prepare("SELECT * FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=?").get(attempt.seed.runId, this.threadId);
      if (!stop) return;
      if (stop.reason !== "pause") throw Error("team_not_forwarded_pause_unproven");
      const intent = reportSuccessor ? attempt.reportSuccessor : attempt.notForwardedResume;
      const receipt = (reportSuccessor ? intent?.receipt.result : intent?.receipt) as Record<string, unknown> | undefined;
      if (!intent?.activatedAtMs || !intent.previous || attempt.state !== "running" || !attempt.grant
        || checkpoint.identity.runId !== attempt.seed.runId || checkpoint.state !== "acked" || !["plan", "role_result"].includes(checkpoint.identity.candidateKind)
        || this.pending(attempt.seed.runId).length || run.id !== attempt.seed.runId || run.state !== "running"
        || run.version !== attempt.seed.runVersion || run.worker_epoch !== attempt.seed.workerEpoch
        || run.input_snapshot_id !== checkpoint.identity.contextReceiptId || !Number.isSafeInteger(run.event_sequence)
        || !receipt || Number(run.event_sequence) < Number(receipt.receipt_sequence)) throw Error("team_not_forwarded_pause_unproven");
      const authority = reportSuccessor ? verifyTeamReportSuccessorGrant(attempt.grant.grantSnapshot, attempt, attempt.reportSuccessor!, "active")
        : verifyTeamTransportRecoveryGrant(attempt.grant.grantSnapshot, attempt, attempt.notForwardedResume!, "active");
      if (authority.deadline * 1000 <= now) throw Error("team_not_forwarded_pause_unproven");
      this.prove(checkpoint, run, file);
      this.db.prepare("DELETE FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=? AND reason='pause' AND at_ms=?").run(run.id, this.threadId, stop.at_ms);
      if (Number(this.db.prepare("SELECT changes() AS n").get()!.n) !== 1) throw Error("team_not_forwarded_pause_changed");
      this.db.prepare("INSERT INTO team_handoff_stop_events(run_id,thread_id,at_ms,kind,detail_json) VALUES(?,?,?,?,?)")
        .run(run.id, this.threadId, now, reportSuccessor ? "report-successor-pause-resumed" : "role-transport-pause-resumed", canonicalJSON({ originalStop: { ...stop },
          leaseId: authority.id, attemptId: attempt.id, originalStepId: receipt.step_id, evidenceDigest: receipt.evidence_digest,
          checkpointDigest: checkpoint.digest, eventSequence: run.event_sequence }));
    });
  }
  private write(value: TeamHandoffAckCheckpoint, kind: string, detail: Record<string, unknown>, now: number): void {
    this.db.prepare("UPDATE team_handoff_ack_recovery SET state_json=? WHERE commit_id=?").run(canonicalJSON(value), value.identity.commitId);
    this.db.prepare("INSERT INTO team_handoff_ack_recovery_events(commit_id,at_ms,kind,detail_json) VALUES(?,?,?,?)")
      .run(value.identity.commitId, now, kind, canonicalJSON({...detail,sendNumber:value.sendCount,checkNumber:value.checkCount}));
  }
  stage(identity: TeamHandoffAckIdentity, now = Date.now()): TeamHandoffAckCheckpoint {
    return sqliteTransaction(this.db, () => {
      const scope = this.scope(), bodyRaw = JSON.stringify({ commit_id: identity.commitId, context_receipt_id: identity.contextReceiptId });
      const digest = teamBytesDigest(canonicalJSON({ scope, identity, bodyRaw })), prior = this.get(identity.commitId);
      if (prior) {
        const originalOwner={...identity,ownerInstanceId:prior.identity.ownerInstanceId};
        // An old checkpoint cannot gain a login-generation proof during retry.
        if (prior.identity.authGeneration === undefined) delete originalOwner.authGeneration;
        if (prior.digest !== teamBytesDigest(canonicalJSON({scope,identity:originalOwner,bodyRaw}))) throw Error("team_handoff_recovery_identity_changed");
        return prior;
      }
      if (this.stopped(identity.runId)) throw Error("team_handoff_recovery_stopped");
      const value: TeamHandoffAckCheckpoint = { identity: structuredClone(identity), scope, bodyRaw, digest, state: "pending", classification: "pending",
        failureCount: 0, sendCount: 0,failedSendCount:0, checkCount: 0,checkFailureCount:0,pollCount:0,lastCheckAt:null, firstUnresolvedAt: now, lastAttemptAt: null, nextAttemptAt: now,eventCursor:0 };
      this.db.prepare("INSERT INTO team_handoff_ack_recovery VALUES(?,?,?,?,?)").run(identity.commitId, identity.runId, this.threadId, scope, canonicalJSON(value));
      this.write(value, "prepared", {}, now); return value;
    });
  }
  private change(commitId: string, kind: string, mutate: (p: TeamHandoffAckCheckpoint) => Record<string, unknown>, now = Date.now()): TeamHandoffAckCheckpoint {
    return sqliteTransaction(this.db, () => { const p = this.get(commitId); if (!p) throw Error("team_handoff_recovery_missing");
      const detail = mutate(p); this.write(p, kind, detail, now); return p; });
  }
  check(commitId: string, now = Date.now()): TeamHandoffAckCheckpoint { return this.change(commitId, "check", p => { p.checkCount++;p.lastCheckAt=now; return {}; }, now); }
  checkFailed(commitId:string,now=Date.now()):void{this.change(commitId,"check-failure",p=>{p.checkFailureCount++;p.nextAttemptAt=now+handoffRecoveryDelay(p.checkFailureCount);return {};},now);}
  observationFailed(commitId:string, failure:{status?:number;code?:string}, now=Date.now()):TeamHandoffAckCheckpoint {
    return this.change(commitId,"observation-failure",p=>{
      p.checkFailureCount++;p.nextAttemptAt=now+handoffRecoveryDelay(p.checkFailureCount);
      return {action:"run_events",ownerInstanceId:p.identity.ownerInstanceId,...failure,
        nextAction:"query-original-run-and-events",nextAttemptAt:p.nextAttemptAt};
    },now);
  }
  events(commitId:string, events:unknown[],cursor:unknown, now=Date.now()):boolean {
    let confirmed=false;
    this.change(commitId,"events",p=>{
      let sequence=p.eventCursor;
      if(events.length>200)throw Error("team_handoff_recovery_events_invalid");
      for(const raw of events){
        const event=raw as Record<string,unknown>;
        if(!Number.isSafeInteger(event?.sequence)||Number(event.sequence)<=sequence)throw Error("team_handoff_recovery_events_invalid");
        sequence=Number(event.sequence);
        if(confirmsHandoff(p.identity,event)){confirmed=true;p.ackEventRaw=canonicalJSON(event);}
      }
      if(!Number.isSafeInteger(cursor)||cursor!==sequence)throw Error("team_handoff_recovery_events_invalid");
      p.eventCursor=sequence; return {cursor:sequence,confirmed,semanticAccepted:false};
    },now);return confirmed;
  }
  defer(commitId: string, now = Date.now()): TeamHandoffAckCheckpoint { return this.change(commitId, "unresolved", p => {
    p.pollCount++; p.nextAttemptAt=now+handoffRecoveryDelay(p.pollCount); return { classification:p.classification }; }, now); }
  /** Only the actual saved 422 is eligible. A generic 4xx, a clock tick, or a
   * new process/build cannot unlock an unchanged request. Legacy ledgers keep
   * their original failure in the append-only event table. */
  needsDesignValidation(commitId: string): boolean {
    const p = this.get(commitId);
    if (!p || p.state !== "pending" || p.classification !== "protocol_conflict" || p.identity.candidateKind !== "role_result") return false;
    const row = this.db.prepare("SELECT detail_json FROM team_handoff_ack_recovery_events WHERE commit_id=? AND kind='failure' AND json_extract(detail_json,'$.duplicateObservation') IS NULL ORDER BY sequence DESC LIMIT 1").get(commitId);
    const failure = row && parseTeamJSON(String(row.detail_json)) as Record<string, unknown> | undefined;
    return failure?.status === 422 && failure.code === "team_design_document_invalid";
  }
  repairPermit(checkpoint: TeamHandoffAckCheckpoint, value: Record<string, unknown>): TeamHandoffRepairPermit {
    const i = checkpoint.identity, r = this.store.registration;
    if (value.schema !== TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL || value.ready !== true
      || value.run_id !== i.runId || value.candidate_id !== i.candidateId || value.commit_id !== i.commitId
      || value.context_receipt_id !== i.contextReceiptId || value.body_sha256 !== teamBytesDigest(checkpoint.bodyRaw)
      || value.run_version !== i.runVersion || value.worker_epoch !== i.workerEpoch
      || value.client_instance_id !== this.clientInstanceId || value.session_id !== this.threadId
      || value.workspace_id !== r.workspaceId || value.workspace_epoch !== r.workspaceEpoch
      || typeof value.evidence_digest !== "string" || !/^[a-f0-9]{64}$/.test(value.evidence_digest)
      || typeof value.validation_policy !== "string" || !/^[a-z0-9][a-z0-9_./-]{0,127}$/.test(value.validation_policy))
      throw Error("team_handoff_repair_proof_invalid");
    return { checkpointDigest: checkpoint.digest, failureCount: checkpoint.failureCount, sendCount: checkpoint.sendCount,
      evidenceDigest: value.evidence_digest, validationPolicy: value.validation_policy, bodyDigest: String(value.body_sha256) };
  }
  private repairUnused(p: TeamHandoffAckCheckpoint, repair: TeamHandoffRepairPermit): boolean {
    return this.needsDesignValidation(p.identity.commitId) && repair.checkpointDigest === p.digest
      && repair.failureCount === p.failureCount && repair.sendCount === p.sendCount
      && !this.db.prepare(`SELECT 1 FROM team_handoff_ack_recovery_events WHERE commit_id=? AND kind='repair-retry-consumed'
        AND json_extract(detail_json,'$.evidenceDigest')=? LIMIT 1`).get(p.identity.commitId, repair.evidenceDigest);
  }
  repairAvailable(commitId: string, repair: TeamHandoffRepairPermit): boolean {
    const p = this.get(commitId); return !!p && this.repairUnused(p, repair);
  }
  validationFailed(commitId: string, status: number | undefined, code: unknown, now: number): void {
    this.change(commitId, "repair-validation-failed", p => {
      p.checkFailureCount++; p.nextAttemptAt = now + handoffRecoveryDelay(p.checkFailureCount);
      return { ...(status === undefined ? {} : { status }), code: typeof code === "string" && /^[a-z0-9_]{1,128}$/.test(code)
        ? code : "team_handoff_validation_unconfirmed", nextAction: "validate-original-ack", nextAttemptAt: p.nextAttemptAt };
    }, now);
  }
  sent(commitId: string, now = Date.now(), repair?: TeamHandoffRepairPermit): void { this.change(commitId, "sent", p => {
    if (p.state !== "pending" || this.stopped(p.identity.runId) || p.classification === "local_conflict"
      || p.classification === "protocol_conflict" && (!repair || !this.repairUnused(p, repair))
      || repair && !this.repairUnused(p, repair)
      || p.nextAttemptAt > now) throw Error("team_handoff_recovery_not_sendable");
    if (repair) this.write(p, "repair-retry-consumed", { ...repair, nextAction: "send-original-ack-once" }, now);
    // The permit clears one deterministic rejection, not the idempotent
    // delivery protocol. A lost ACK stays unknown and must first reconcile
    // exact events; it may redeliver the same commit under the normal backoff.
    // Another definite 422 needs different verified evidence, never this one.
    p.sendCount++; p.lastAttemptAt=now; p.classification="unknown";
    // A crash after this record is an unknown send, never a new execution.
    p.nextAttemptAt=now+handoffRecoveryDelay(p.failureCount+1); return {}; }, now); }
  failed(commitId: string, error: unknown, now = Date.now()): TeamHandoffAckCheckpoint {
    return this.change(commitId, "failure", p => {
      if(p.failedSendCount===p.sendCount)return {duplicateObservation:true};
      p.failedSendCount=p.sendCount;
      const status = error instanceof TeamHandoffAckResponseError ? error.status : undefined;
      const known=error instanceof Error ? String((error as Error & {code?:unknown}).code??error.message) : "";
      const code = error instanceof TeamHandoffAckResponseError && /^[a-z0-9_]{1,128}$/.test(error.code) ? error.code
        : /^(?:ECONNRESET|ECONNREFUSED|ETIMEDOUT|ABORT_ERR|team_handoff_[a-z_]{1,80})$/.test(known)?known:"transport_unconfirmed";
      if(!["protocol_conflict","local_conflict"].includes(p.classification))
        p.classification = status !== undefined && status >= 400 && status < 500 && status !== 408 && status !== 429 ? "protocol_conflict" : "unknown";
      p.failureCount++; p.lastAttemptAt=now; p.nextAttemptAt=now+handoffRecoveryDelay(p.failureCount);
      return { classification:p.classification, ...(status === undefined ? {} : {status}), ...(code ? {code} : {}) };
    }, now);
  }
  conflict(commitId: string, now = Date.now()): TeamHandoffAckCheckpoint { return this.change(commitId, "local-conflict", p => {
    p.classification="local_conflict"; p.pollCount++; p.nextAttemptAt=now+handoffRecoveryDelay(p.pollCount); return {}; }, now); }
  ack(commitId: string, now = Date.now()): void {
    sqliteTransaction(this.db, () => { const p=this.get(commitId); if(!p)throw Error("team_handoff_recovery_missing");
      p.state="acked"; this.write(p,"acked",{},now); this.store.acknowledgeOutbox(commitId); });
  }
  /** Older clients sent final project ACKs without this journal. Consume only
   * the authenticated terminal run's exact accepted local context. There is
   * no reconstructed send, no new candidate and no permission to touch files. */
  confirmLegacyCompletedProject(run: Record<string,unknown>, now = Date.now()): number {
    if(run.state!=="completed")return 0;
    return sqliteTransaction(this.db,()=>{
      let confirmed=0;
      for(const item of this.store.pendingOutbox()){
        if(item.kind!=="handoff_committed"||this.get(item.eventId))continue;
        const accepted=this.store.acceptedContext("handoff:"+item.eventId);
        // A workspace can retain other runs' pending entries. Select this
        // terminal run's exact receipt before inspecting their internal data.
        if(!accepted||accepted.receipt.context_receipt_id!==run.input_snapshot_id)continue;
        const intent=this.store.handoffIntent(item.eventId);
        if(!intent)throw Error("team_legacy_project_ack_unproven");
        const content=parseTeamJSON(intent.candidateRaw) as Record<string,unknown>;
        const outcome=content.project_outcome as Record<string,unknown>|undefined;
        if(!outcome||outcome.run_id!==run.id)continue;
        const r=this.store.registration,parsed=validateTeamHandoff(intent.candidateRaw);
        const envelope=accepted&&parseTeamJSON(accepted.rawBody) as Record<string,unknown>;
        const handoff=envelope?.handoff as Record<string,unknown>|undefined;
        const payload=parseTeamJSON(item.payload) as Record<string,unknown>;
        if(outcome.state!=="accepted"||intent.state!=="committed"||parsed.lastCommitId!==item.eventId
          ||intent.candidateFileDigest!==parsed.fileDigest||intent.observedDigest!==parsed.fileDigest
          ||run.session_id!==this.threadId||run.client_instance_id!==this.clientInstanceId
          ||run.workspace_id!==r.workspaceId||run.workspace_epoch!==r.workspaceEpoch
          ||!accepted||accepted.receipt.context_receipt_id!==run.input_snapshot_id
          ||accepted.receipt.project_id!==run.project_id||accepted.receipt.workspace_epoch!==r.workspaceEpoch
          ||envelope?.project_id!==run.project_id||envelope?.session_id!==this.threadId
          ||envelope?.client_instance_id!==this.clientInstanceId||envelope?.workspace_id!==r.workspaceId
          ||envelope?.workspace_epoch!==r.workspaceEpoch||handoff?.content!==intent.candidateRaw
          ||handoff?.file_digest!==parsed.fileDigest||handoff?.payload_digest!==parsed.payloadDigest
          ||payload.commit_id!==item.eventId||payload.workspace_id!==r.workspaceId||payload.workspace_epoch!==r.workspaceEpoch
          ||payload.committed_state_epoch!==parsed.epoch||payload.committed_revision!==parsed.revision
          ||payload.committed_file_digest!==parsed.fileDigest||payload.committed_payload_digest!==parsed.payloadDigest)
          throw Error("team_legacy_project_ack_unproven");
        this.store.acknowledgeOutbox(item.eventId);
        this.db.prepare("INSERT INTO team_handoff_ack_recovery_events(commit_id,at_ms,kind,detail_json) VALUES(?,?,?,?)")
          .run(item.eventId,now,"legacy-project-completion-confirmed",canonicalJSON({runId:run.id,projectId:run.project_id,
            contextReceiptId:run.input_snapshot_id,fileDigest:parsed.fileDigest,scope:this.scope(),
            source:"authenticated_completed_run_and_committed_context",historicalSendCount:"unknown",newSends:0}));
        confirmed++;
      }
      return confirmed;
    });
  }
  /** Completed ACKs survive later acknowledged CAS updates. Every historical
   * link remains immutable; only the current head is compared with the file.
   * This grants no pending-delivery or pause-recovery permission. */
  proveAcknowledgedChain(p: TeamHandoffAckCheckpoint, run: Record<string, unknown>, file: Pick<TeamHandoffFilePort, "read" | "inspectCommit">): void {
    if (p.state !== "acked" || this.pending(p.identity.runId).length) throw Error("team_handoff_recovery_lineage_changed");
    const checkpoints = this.db.prepare("SELECT * FROM team_handoff_ack_recovery WHERE run_id=? AND thread_id=? ORDER BY rowid")
      .all(p.identity.runId, this.threadId).map(row => this.decode(row));
    const index = checkpoints.findIndex(value => value.identity.commitId === p.identity.commitId);
    if (index < 0 || canonicalJSON(checkpoints[index]) !== canonicalJSON(p)) throw Error("team_handoff_recovery_lineage_changed");
    const chain = checkpoints.slice(index);
    for (let n = 0; n < chain.length; n++) {
      const value = chain[n], prior = chain[n - 1], intent = this.store.handoffIntent(value.identity.commitId);
      if (value.state !== "acked" || prior && (value.identity.baseReceiptId !== prior.identity.contextReceiptId
        || intent?.baseRaw !== prior.identity.candidateRaw)) throw Error("team_handoff_recovery_lineage_changed");
      if (value.identity.authGeneration ? this.store.authRevoked(value.identity.authGeneration)
        : this.db.prepare("SELECT 1 FROM team_auth_tombstones LIMIT 1").get()) throw Error("team_original_resume_authorization_revoked");
      this.prove(value, run, file, n === chain.length - 1);
    }
  }
  prove(p: TeamHandoffAckCheckpoint, run: Record<string,unknown>, file: Pick<TeamHandoffFilePort,"read"|"inspectCommit">,currentFile=true): void {
    const r=this.store.registration, i=p.identity, accepted=this.store.acceptedContext("handoff:"+i.commitId), intent=this.store.handoffIntent(i.commitId);
    const envelope=accepted && parseTeamJSON(accepted.rawBody) as Record<string,unknown>, handoff=envelope?.handoff as Record<string,unknown>|undefined;
    if(run.id!==i.runId || run.session_id!==this.threadId || run.client_instance_id!==this.clientInstanceId || run.workspace_id!==r.workspaceId
      || run.workspace_epoch!==r.workspaceEpoch || !intent || intent.state!=="committed" || intent.candidateRaw!==i.candidateRaw
      || !accepted || accepted.receipt.context_receipt_id!==i.contextReceiptId || envelope?.base_context_receipt_id!==i.baseReceiptId
      || envelope?.client_instance_id!==this.clientInstanceId || envelope?.session_id!==this.threadId || envelope?.workspace_id!==r.workspaceId
      || envelope?.workspace_epoch!==r.workspaceEpoch || handoff?.file_digest!==i.fileDigest || handoff?.payload_digest!==i.payloadDigest
      || currentFile&&(file.read()!==i.candidateRaw || file.inspectCommit(i.commitId)!=="durably_applied")) throw Error("team_handoff_recovery_proof_changed");
  }
}

/** A coordinator fences old execution before publishing its replacement plan.
 * This is a wait, not cancellation, and never clears an existing local stop. */
export function isTeamContextContinuationWait(run: Record<string, unknown>): boolean {
  return run.state === "awaiting_quiescence" && run.next_action === "reconcile_context_continuation"
    && typeof run.context_continuation_id === "string" && /^[a-f0-9]{32}$/.test(run.context_continuation_id);
}

/** Exact receipt delivery only. Caller owns a current physical lease; no writes to HANDOFF. */
export async function recoverTeamHandoffAck(p: { journal: TeamHandoffAckRecoveryJournal; checkpoint: TeamHandoffAckCheckpoint;
  run: Record<string,unknown>; file: Pick<TeamHandoffFilePort,"read"|"inspectCommit">; transport: TeamControlTransport;
  signal: AbortSignal; assertCurrent(): void; maySend?: () => boolean; now?: number; receiptOnly?: boolean }): Promise<boolean> {
  const now=p.now??Date.now(), i=p.checkpoint.identity;
  p.assertCurrent(); p.signal.throwIfAborted();
  if (p.checkpoint.state==="acked") return false;
  // Neither send an old ACK nor permanently cancel the upcoming plan while
  // the service is reconciling the old assignments.
  if (isTeamContextContinuationWait(p.run)) return false;
  if (["paused","cancel_requested","awaiting_quiescence","canceled","failed"].includes(String(p.run.state))) {
    p.journal.stop(i.runId,p.run.state==="paused"?"pause":"cancel",now);
  }
  if(p.checkpoint.nextAttemptAt>now)return false;
  p.journal.check(i.commitId,now);
  try { p.journal.prove(p.checkpoint,p.run,p.file,false); } catch { p.journal.conflict(i.commitId,now); return false; }
  if(p.checkpoint.ackEventRaw){p.journal.ack(i.commitId,now);return true;}
  const observer=new AbortController(), observeSignal=AbortSignal.any([p.signal,observer.signal]);
  const observeTimer=setTimeout(()=>observer.abort(Error("team_handoff_event_timeout")),5000);
  let sent=false;
  try {
    const guarded:TeamControlTransport={teamContextCapabilities:()=>p.transport.teamContextCapabilities(),teamControl:(r,s)=>{p.assertCurrent();observeSignal.throwIfAborted();return p.transport.teamControl(r,s);}};
    const response=await untilStopped(typedTeamClient(guarded)("run_events",undefined,{runId:i.runId,afterSequence:String(p.checkpoint.eventCursor)},observeSignal),observeSignal);
    p.assertCurrent();observeSignal.throwIfAborted();
    if([401,403].includes(response.status))throw new TeamHandoffAckResponseError(response.status,"team_handoff_authorization_rejected");
    const envelope=decodeTeamControlJSON(response),data=envelope.data as Record<string,unknown>;
    if(response.status!==200||envelope.success!==true||!Array.isArray(data?.events))throw Error("team_handoff_event_unconfirmed");
    if(p.journal.events(i.commitId,data.events,data.cursor,now)){
      p.journal.prove(p.checkpoint,p.run,p.file,false);p.journal.ack(i.commitId,now);return true;
    }
  }catch(error){if(p.signal.aborted||error instanceof TeamHandoffAckResponseError&&[401,403].includes(error.status))throw error;p.journal.checkFailed(i.commitId,now);return false;}
  finally{clearTimeout(observeTimer);}
  if(p.checkpoint.classification === "local_conflict") { p.journal.defer(i.commitId,now); return false; }
  if (p.journal.stopped(i.runId) || !p.maySend?.() || p.run.version!==i.runVersion || p.run.worker_epoch!==i.workerEpoch || !["running","awaiting_client_commit"].includes(String(p.run.state))) {
    p.journal.defer(i.commitId,now); return false;
  }
  if (p.receiptOnly && i.candidateKind !== "role_result") { p.journal.defer(i.commitId,now); return false; }
  try{p.journal.prove(p.checkpoint,p.run,p.file);}catch{p.journal.conflict(i.commitId,now);return false;}
  let repair: TeamHandoffRepairPermit | undefined;
  if (p.checkpoint.classification === "protocol_conflict") {
    if (!p.journal.needsDesignValidation(i.commitId)) { p.journal.defer(i.commitId, now); return false; }
    const validation = new AbortController(), validationSignal = AbortSignal.any([p.signal, validation.signal]);
    const validationTimer = setTimeout(() => validation.abort(Error("team_handoff_validation_timeout")), 5000);
    try {
      const guarded: TeamControlTransport = { teamContextCapabilities: () => p.transport.teamContextCapabilities(), teamControl: (request, signal) => {
        p.assertCurrent(); validationSignal.throwIfAborted();
        if (p.journal.stopped(i.runId) || !p.maySend?.()) throw Error("team_handoff_recovery_authority_expired");
        p.journal.prove(p.checkpoint, p.run, p.file); return p.transport.teamControl(request, signal);
      } };
      const response = await untilStopped(typedTeamClient(guarded)("handoff_ack_validate", Buffer.from(p.checkpoint.bodyRaw),
        { runId: i.runId, candidateId: i.candidateId }, validationSignal), validationSignal);
      p.assertCurrent(); validationSignal.throwIfAborted();
      if ([401, 403].includes(response.status)) throw new TeamHandoffAckResponseError(response.status, "team_handoff_authorization_rejected");
      const body = decodeTeamControlJSON(response);
      if (response.status !== 200 || body.success !== true) {
        p.journal.validationFailed(i.commitId, response.status, (body.error as Record<string, unknown> | undefined)?.code, now); return false;
      }
      repair = p.journal.repairPermit(p.checkpoint, body.data as Record<string, unknown>);
      if (!p.journal.repairAvailable(i.commitId, repair)) { p.journal.defer(i.commitId, now); return false; }
    } catch (error) {
      if (p.signal.aborted || error instanceof TeamHandoffAckResponseError && [401, 403].includes(error.status)) throw error;
      p.journal.validationFailed(i.commitId, undefined, error instanceof Error ? error.message : undefined, now); return false;
    } finally { clearTimeout(validationTimer); }
  }
  const controller=new AbortController(), combined=AbortSignal.any([p.signal,controller.signal]);
  const timer=setTimeout(()=>controller.abort(Error("team_handoff_ack_timeout")),5000);
  try {
    const transport:TeamControlTransport={teamContextCapabilities:()=>p.transport.teamContextCapabilities(),teamControl:(request,signal)=>{
      p.assertCurrent(); combined.throwIfAborted();
      if (p.journal.stopped(i.runId)||!p.maySend?.()||p.run.version!==i.runVersion||p.run.worker_epoch!==i.workerEpoch) throw Error("team_handoff_recovery_authority_expired");
      p.journal.prove(p.checkpoint,p.run,p.file);
      p.journal.sent(i.commitId,now,repair);sent=true; return p.transport.teamControl(request,signal);
    }};
    const response=await untilStopped(typedTeamClient(transport)(p.receiptOnly ? "handoff_ack_recover" : "handoff_ack",Buffer.from(p.checkpoint.bodyRaw),{runId:i.runId,candidateId:i.candidateId},combined),combined);
    p.assertCurrent(); combined.throwIfAborted();
    if([401,403].includes(response.status))throw new TeamHandoffAckResponseError(response.status,"team_handoff_authorization_rejected");
    const body=decodeTeamControlJSON(response);
    if(response.status!==200 || body.success!==true)throw new TeamHandoffAckResponseError(response.status,String((body.error as Record<string,unknown>)?.code??""));
    if (p.receiptOnly) {
      const fact = body.data as Record<string,unknown> | undefined;
      if (!fact || fact.ack_only !== true || fact.coordination_deferred !== true || fact.semantic_accepted !== false
        || fact.run_id !== i.runId || fact.candidate_id !== i.candidateId || fact.commit_id !== i.commitId
        || fact.context_receipt_id !== i.contextReceiptId) throw Error("team_handoff_recovery_receipt_unconfirmed");
    }
    p.journal.prove(p.checkpoint,p.run,p.file); p.journal.ack(i.commitId,now); return true;
  } catch(error) {
    if(p.signal.aborted)throw error;
    // Only the successful durable write makes this error recoverable.
    if(sent)p.journal.failed(i.commitId,error,now);else p.journal.checkFailed(i.commitId,now);
    if(error instanceof TeamHandoffAckResponseError&&[401,403].includes(error.status))throw error;
    return false;
  } finally { clearTimeout(timer); }
}
