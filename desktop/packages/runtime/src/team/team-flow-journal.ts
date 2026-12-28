import { randomBytes } from "node:crypto";
import { createPlatformCredentialStorage, type WindowsDpapiTransform } from "../platform-credential-storage";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamDigest } from "./team-context-protocol";
import { freezeDispatchInboxScope, parseDispatchJSON, type TeamDispatchInboxScope } from "./team-dispatch-inbox-store";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";

export type TeamFlowState = "prepared" | "claimed" | "sent" | "complete" | "acked" | "not_sent";
export interface TeamFlowRecord {
  checkId: string; scope: Readonly<TeamDispatchInboxScope>; state: TeamFlowState;
  requestRaw: string; claimRaw?: string; bundleRaw?: string; historyRaw: string;
  responseRaw?: string; resultRaw?: string; candidateRaw?: string;
  notSentReceiptRaw?: string;
}
const magic = Buffer.from("codexpp-dpapi-v1\0"), limit = 12 * 1024 * 1024;
/** Secrets, original request/reply bytes and response facts share one FULL
 * SQLite transaction. A sent row never returns to a launchable state. */
export class TeamFlowJournal {
  private readonly storage;
  readonly scope: Readonly<TeamDispatchInboxScope>;
  private readonly scopeRaw: string;
  constructor(private readonly db: TeamSqliteDatabase, scope: TeamDispatchInboxScope, private readonly check: () => void,
    options: { dpapiTransform?: WindowsDpapiTransform } = {}) {
    this.scope = freezeDispatchInboxScope(scope); this.scopeRaw = canonicalJSON(this.scope);
    this.storage = createPlatformCredentialStorage(null, "win32", options.dpapiTransform);
    check(); db.exec("PRAGMA synchronous=FULL; PRAGMA busy_timeout=1500;");
    db.exec(`CREATE TABLE IF NOT EXISTS team_flow_requests(id TEXT PRIMARY KEY,scope_digest TEXT NOT NULL,
      check_id TEXT NOT NULL,state TEXT NOT NULL,ciphertext BLOB NOT NULL);`);
  }
  private id(checkId: string): string { teamDigest(checkId); return teamBytesDigest(canonicalJSON([this.scope.accountScope,
    this.scope.physicalWorkspaceId, this.scope.clientInstanceId, this.scope.runId, checkId])); }
  read(checkId: string): TeamFlowRecord | undefined {
    this.check(); const row = this.db.prepare("SELECT * FROM team_flow_requests WHERE id=?").get(this.id(checkId));
    if (!row) return;
    if (row.check_id !== checkId) throw Error("team_flow_journal_scope_changed");
    const bytes = Buffer.from(row.ciphertext as Uint8Array);
    if (bytes.length > limit || !bytes.subarray(0, magic.length).equals(magic)) throw Error("team_flow_journal_corrupt");
    const value = parseTeamJSON(this.storage.decryptString(bytes)) as TeamFlowRecord;
    this.check();
    if (row.scope_digest !== teamBytesDigest(canonicalJSON(value.scope)) || value.checkId !== checkId || value.state !== row.state
      || !["prepared", "claimed", "sent", "complete", "acked", "not_sent"].includes(value.state)
      || value.state === "not_sent" && !value.notSentReceiptRaw) throw Error("team_flow_journal_corrupt");
    freezeDispatchInboxScope(value.scope);
    for (const key of Object.keys(this.scope) as Array<keyof TeamDispatchInboxScope>)
      if (key !== "runVersion" && key !== "workerEpoch" && value.scope[key] !== this.scope[key]) throw Error("team_flow_journal_scope_changed");
    return value;
  }
  prepare(checkId: string, historyRaw: string): TeamFlowRecord {
    return sqliteTransaction(this.db, () => {
      const prior = this.read(checkId); if (prior) return prior;
      if (!Array.isArray(parseTeamJSON(historyRaw)) || Buffer.byteLength(historyRaw) > 2 * 1024 * 1024) throw Error("team_flow_history_invalid");
      const requestRaw = JSON.stringify({ schema: "team-flow-check-claim/v1", client_instance_id: this.scope.clientInstanceId,
        claim_key: randomBytes(24).toString("hex"), grant_token: randomBytes(32).toString("hex") });
      const value: TeamFlowRecord = { checkId, scope: this.scope, state: "prepared", requestRaw, historyRaw };
      const encrypted = this.encrypt(value); this.check();
      this.db.prepare("INSERT INTO team_flow_requests(id,scope_digest,check_id,state,ciphertext) VALUES(?,?,?,?,?)")
        .run(this.id(checkId), teamBytesDigest(this.scopeRaw), checkId, value.state, encrypted);
      return value;
    });
  }
  transition(record: TeamFlowRecord, state: TeamFlowState, patch: Partial<Pick<TeamFlowRecord, "claimRaw" | "bundleRaw" | "responseRaw" | "resultRaw" | "candidateRaw">> = {}, guard: () => void = () => {}): TeamFlowRecord {
    const allowed = { prepared: "claimed", claimed: "sent", sent: "complete", complete: "acked", acked: "", not_sent: "" };
    return sqliteTransaction(this.db, () => {
      const current = this.read(record.checkId);
      if (!current || canonicalJSON(current) !== canonicalJSON(record)
        || allowed[current.state] !== state && !(state === "complete" && current.state === "complete" && Object.keys(patch).join() === "candidateRaw")) throw Error("team_flow_transition_conflict");
      guard(); const value = { ...current, ...patch, state }, encrypted = this.encrypt(value); this.check(); guard();
      this.db.prepare("UPDATE team_flow_requests SET state=?,ciphertext=? WHERE id=? AND state=?")
        .run(state, encrypted, this.id(record.checkId), current.state);
      return value;
    });
  }
  /** Only the authenticated original-check observation supplies this receipt.
   * It closes a send intent without returning it to a launchable state. */
  settleNotSent(record: TeamFlowRecord, receiptRaw: string): TeamFlowRecord {
    if (!record.claimRaw || Buffer.byteLength(receiptRaw) > 8192) throw Error("team_flow_not_sent_unverified");
    const proof = parseDispatchJSON(receiptRaw) as Record<string, unknown>;
    const envelope = parseDispatchJSON(record.claimRaw) as { data?: Record<string, unknown> };
    const claim = envelope?.data, grant = claim?.grant as Record<string, unknown> | undefined;
    if (!proof || Array.isArray(proof) || !claim || !grant) throw Error("team_flow_not_sent_unverified");
    const expected: Record<string, unknown> = {schema:"team-flow-not-sent/v1",state:"not_sent_settled",
      check_id:record.checkId,run_id:record.scope.runId,task_id:grant.task_id,step_id:claim.step_id,
      grant_id:grant.grant_id,dispatch_id:grant.dispatch_id,model_step_idempotency_key:claim.model_step_idempotency_key,
      client_instance_id:record.scope.clientInstanceId,session_id:record.scope.sessionId,workspace_epoch:record.scope.workspaceEpoch,
      run_version:record.scope.runVersion,worker_epoch:record.scope.workerEpoch,sent_at:"0",actual_quota:"0",reserved_quota:"0",billing_confirmed:true};
    if (Object.keys(proof).sort().join() !== [...Object.keys(expected),"settled_at"].sort().join()
      || Object.entries(expected).some(([key,value])=>value === undefined || proof[key] !== value)
      || typeof proof.settled_at !== "string" || !/^[1-9][0-9]{0,15}$/.test(proof.settled_at)) throw Error("team_flow_not_sent_unverified");
    return sqliteTransaction(this.db,()=>{
      const current=this.read(record.checkId);
      if (current?.state === "not_sent" && current.notSentReceiptRaw === receiptRaw) return current;
      if (!current || canonicalJSON(current)!==canonicalJSON(record) || !["claimed","sent"].includes(current.state)) throw Error("team_flow_transition_conflict");
      const value:TeamFlowRecord={...current,state:"not_sent",notSentReceiptRaw:receiptRaw};
      const encrypted=this.encrypt(value);this.check();
      this.db.prepare("UPDATE team_flow_requests SET state=?,ciphertext=? WHERE id=? AND state=?")
        .run(value.state,encrypted,this.id(record.checkId),current.state);
      return value;
    });
  }
  private encrypt(value: TeamFlowRecord): Buffer {
    this.check(); const raw = canonicalJSON(value);
    if (Buffer.byteLength(raw) > limit - 4096) throw Error("team_flow_journal_too_large");
    const bytes = this.storage.encryptString(raw);
    if (bytes.length > limit || !bytes.subarray(0, magic.length).equals(magic) || this.storage.decryptString(bytes) !== raw)
      throw Error("team_flow_protection_failed");
    this.check(); return bytes;
  }
}
