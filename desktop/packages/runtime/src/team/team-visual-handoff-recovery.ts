import { canonicalJSON, parseTeamJSON, teamBytesDigest, validateTeamContext, validateTeamHandoff } from "./team-context-protocol";
import { readTeamContextFile } from "./team-context-files";
import type { TeamContextStore, TeamHandoffFilePort } from "./team-context-store";
import { resolvePhysicalWorkspace, sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlResponse, TeamControlTransport } from "./team-control-protocol";

const SCHEMA = "team-visual-handoff-recovery/v1", ID = /^[a-f0-9]{32}$/, SHA = /^[a-f0-9]{64}$/;
export interface TeamVisualHandoffRecovery {
  schema: typeof SCHEMA; run_id: string; candidate_id: string; commit_id: string; base_receipt_id: string;
  file_digest: string; payload_digest: string; grant_id: string; revoke_decision_id: string;
  disposition: "recovery_required" | "withdrawn_local_committed"; context_receipt_id: string;
  semantic_accepted: false; may_execute: false; quiescence_pending: boolean; reconciliation_deferred: boolean; replayed: boolean;
}
interface SavedRequest { schema: typeof SCHEMA; commit_id: string; context_receipt_id: string; file_digest: string }
interface Intent { scope: string; fact: TeamVisualHandoffRecovery; requestRaw: string; digest: string }
const FACT_FIELDS = ["schema", "run_id", "candidate_id", "commit_id", "base_receipt_id", "file_digest", "payload_digest", "grant_id", "revoke_decision_id"] as const;
export function visualHandoffRecoveryRequired(): never { throw Object.assign(Error("team_handoff_recovery_required"), { code: "team_handoff_recovery_required" }); }
function object(value: unknown): Record<string, unknown> { if (!value || typeof value !== "object" || Array.isArray(value)) visualHandoffRecoveryRequired(); return value as Record<string, unknown>; }
function exact(value: unknown, keys: readonly string[]): Record<string, unknown> {
  const v = object(value); if (Object.keys(v).sort().join(",") !== [...keys].sort().join(",")) visualHandoffRecoveryRequired(); return v;
}
function id(value: unknown, pattern = ID): string { if (typeof value !== "string" || value.length !== (pattern === ID ? 32 : 64) || !pattern.test(value)) visualHandoffRecoveryRequired(); return value; }
export function readTeamVisualHandoffRecovery(value: unknown): TeamVisualHandoffRecovery {
  const r = exact(value, [...FACT_FIELDS, "disposition", "context_receipt_id", "semantic_accepted", "may_execute", "quiescence_pending", "reconciliation_deferred", "replayed"]);
  if (r.schema !== SCHEMA || r.semantic_accepted !== false || r.may_execute !== false
    || [r.quiescence_pending, r.reconciliation_deferred, r.replayed].some(v => typeof v !== "boolean")) visualHandoffRecoveryRequired();
  for (const k of ["run_id", "candidate_id", "commit_id", "base_receipt_id", "grant_id", "revoke_decision_id"]) id(r[k]);
  id(r.file_digest, SHA); id(r.payload_digest, SHA);
  if (r.disposition === "withdrawn_local_committed") id(r.context_receipt_id);
  else if (r.disposition !== "recovery_required" || r.context_receipt_id !== "") visualHandoffRecoveryRequired();
  return structuredClone(r) as unknown as TeamVisualHandoffRecovery;
}
function sameFact(a: TeamVisualHandoffRecovery, b: TeamVisualHandoffRecovery): boolean { return FACT_FIELDS.every(k => a[k] === b[k]); }
function responseFact(response: TeamControlResponse, expected: TeamVisualHandoffRecovery): TeamVisualHandoffRecovery {
  if (response.status !== 200 || response.body.byteLength > 16384) visualHandoffRecoveryRequired();
  const e = exact(parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(response.body)), ["success", "data"]);
  const fact = readTeamVisualHandoffRecovery(e.data);
  if (e.success !== true || !sameFact(expected, fact)) visualHandoffRecoveryRequired(); return fact;
}
function digest(i: Omit<Intent, "digest">): string { return teamBytesDigest(canonicalJSON(i)); }

/** One workspace's saved-fact journal. It holds neither a grant nor permission
 * to write HANDOFF/context. A persisted sent row never permits another POST. */
export class TeamVisualHandoffRecoveryJournal {
  constructor(private readonly db: TeamSqliteDatabase, private readonly store: TeamContextStore,
    private readonly clientInstanceId: string, private readonly threadId: string) {}
  private scope(): string { const r = this.store.registration; return canonicalJSON([r.accountScope, r.physical.physicalId,
    r.workspaceId, r.workspaceEpoch, r.projectKey, this.clientInstanceId, this.threadId]); }
  private exists(): boolean { return !!this.db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_visual_handoff_recoveries'").get(); }
  private read(row: Record<string, unknown>): Intent {
    const i = exact(parseTeamJSON(String(row.intent_raw)), ["scope", "fact", "requestRaw", "digest"]) as unknown as Intent;
    const fact = readTeamVisualHandoffRecovery(i.fact);
    if (i.scope !== this.scope() || i.digest !== digest({ scope: i.scope, fact, requestRaw: i.requestRaw })
      || row.candidate_id !== fact.candidate_id || row.run_id !== fact.run_id || row.thread_id !== this.threadId
      || !["sent", "recorded", "resolved"].includes(String(row.stage))) visualHandoffRecoveryRequired();
    return i;
  }
  pending(runId: string): TeamVisualHandoffRecovery | undefined {
    if (!this.exists()) return;
    const row = this.db.prepare("SELECT * FROM team_visual_handoff_recoveries WHERE run_id=? AND thread_id=? AND stage!='resolved' ORDER BY candidate_id LIMIT 1").get(id(runId), this.threadId);
    return row ? this.read(row).fact : undefined;
  }
  /** Existing pending HANDOFF outboxes discover pre-upgrade rows. Sent reports
   * retain candidate IDs after the server removes them from run_get. */
  recoveryRunIds(): string[] {
    const ids = new Set<string>();
    if (this.exists()) for (const row of this.db.prepare("SELECT * FROM team_visual_handoff_recoveries WHERE thread_id=? AND stage!='resolved' ORDER BY run_id,candidate_id").all(this.threadId)) ids.add(this.read(row).fact.run_id);
    // The original accepted/pending context retains client_turn_id. Follow
    // that exact immutable source instead of polling every historical run on
    // this thread. A missing persisted context cannot be manufactured here.
    const rows = this.db.prepare(`SELECT s.run_id,s.thread_id FROM team_outbox o
      JOIN team_context_submissions c ON c.idempotency_key='handoff:'||o.event_id
      JOIN team_public_run_sources s ON s.client_turn_id=json_extract(c.raw_body,'$.client_turn_id')
      WHERE o.kind='handoff_committed' AND o.status='pending' AND s.thread_id=?`).all(this.threadId);
    for (const row of rows) ids.add(id(row.run_id));
    return [...ids];
  }
  private proof(run: Record<string, unknown>, fact: TeamVisualHandoffRecovery, file: Pick<TeamHandoffFilePort, "read" | "inspectCommit">): SavedRequest {
    const r = this.store.registration, physical = resolvePhysicalWorkspace(r.physical.canonicalRoot);
    if (physical.physicalId !== r.physical.physicalId || physical.canonicalRoot !== r.physical.canonicalRoot
      || run.id !== fact.run_id || run.session_id !== this.threadId || run.client_instance_id !== this.clientInstanceId
      || run.workspace_id !== r.workspaceId || run.workspace_epoch !== r.workspaceEpoch
      || !this.store.publicRunHistory(fact.run_id, this.threadId)) visualHandoffRecoveryRequired();
    const project = id(run.project_id), intent = this.store.handoffIntent(fact.commit_id), accepted = this.store.acceptedContext("handoff:" + fact.commit_id);
    if (!intent || !accepted || intent.state !== "committed" || intent.observedDigest !== fact.file_digest
      || intent.candidateFileDigest !== fact.file_digest || teamBytesDigest(intent.candidateRaw) !== fact.file_digest
      || file.read() !== intent.candidateRaw || file.inspectCommit(fact.commit_id) !== "durably_applied") visualHandoffRecoveryRequired();
    const candidate = validateTeamHandoff(intent.candidateRaw), base = validateTeamHandoff(intent.baseRaw);
    if (candidate.lastCommitId !== fact.commit_id || candidate.payloadDigest !== fact.payload_digest || candidate.projectKey !== r.projectKey
      || candidate.epoch !== base.epoch || candidate.revision !== base.revision + 1 || candidate.parentDigest !== base.payloadDigest
      || intent.baseFileDigest !== base.fileDigest) visualHandoffRecoveryRequired();
    const parsed = validateTeamContext(accepted.rawBody, "submit"), e = parsed.envelope, receipt = accepted.receipt, handoff = object(e.handoff);
    const sources = this.db.prepare("SELECT identity_json FROM team_public_run_sources WHERE run_id=? AND thread_id=?").all(fact.run_id, this.threadId);
    if (sources.length !== 1) visualHandoffRecoveryRequired();
    const source = object(parseTeamJSON(String(sources[0].identity_json)));
    const seeded = this.store.publicRunSourceSeed(source as unknown as import("./team-context-store").TeamPublicRunSourceIdentity);
    if (!seeded || seeded.runId !== fact.run_id || seeded.projectId !== project || source.teamId !== e.team_id) visualHandoffRecoveryRequired();
    const row = this.db.prepare("SELECT * FROM team_context_submissions WHERE idempotency_key=? AND state='accepted'").get("handoff:" + fact.commit_id);
    const head = this.store.currentContextReceipt(this.clientInstanceId, String(e.team_id), this.threadId, "native");
    if (!row || row.request_digest !== parsed.digest || row.original_history !== parsed.originalHistoryJson
      || row.base_receipt !== fact.base_receipt_id || row.base_digest !== e.base_digest
      || row.context_binding !== teamBytesDigest(JSON.stringify([this.clientInstanceId, e.team_id, this.threadId, "native"]))
      || e.project_id !== project || e.client_instance_id !== this.clientInstanceId || e.session_id !== this.threadId || e.branch_id !== "native"
      || e.workspace_id !== r.workspaceId || e.workspace_epoch !== r.workspaceEpoch || e.project_key !== r.projectKey
      || e.base_context_receipt_id !== fact.base_receipt_id || handoff.content !== intent.candidateRaw
      || handoff.file_digest !== fact.file_digest || handoff.payload_digest !== fact.payload_digest
      || !head || head.projectId !== project || head.receiptId !== receipt.context_receipt_id || head.digest !== receipt.digest || head.revision !== receipt.context_revision
      || receipt.workspace_epoch !== r.workspaceEpoch || receipt.snapshot_id !== receipt.context_receipt_id
      || fact.context_receipt_id !== "" && fact.context_receipt_id !== receipt.context_receipt_id) visualHandoffRecoveryRequired();
    id(receipt.context_receipt_id); id(receipt.digest, SHA);
    // Reuse strict persisted mirror validation, then re-read only declared
    // original project documents. No guessed path, enrollment or new context.
    const constraints = this.store.acceptedSnapshotConstraints(receipt.snapshot_id, this.clientInstanceId, String(e.team_id), this.threadId, project);
    const files = this.store.currentContextFiles(this.clientInstanceId, String(e.team_id), this.threadId, "native");
    for (const expected of [...constraints, ...files]) if (expected.scope === "project") {
      const actual = readTeamContextFile(r.physical, expected.path);
      if (canonicalJSON(actual) !== canonicalJSON(expected)) visualHandoffRecoveryRequired();
    }
    return { schema: SCHEMA, commit_id: fact.commit_id, context_receipt_id: receipt.context_receipt_id, file_digest: fact.file_digest };
  }
  async recover(run: Record<string, unknown>, value: unknown, ports: { file: Pick<TeamHandoffFilePort, "read" | "inspectCommit">;
    transport: TeamControlTransport; signal: AbortSignal; assertCurrent(): void }): Promise<void> {
    const fact = readTeamVisualHandoffRecovery(value), check = () => { ports.signal.throwIfAborted(); ports.assertCurrent(); };
    check(); const requestRaw = canonicalJSON(this.proof(run, fact, ports.file));
    const prove = () => { check(); if (canonicalJSON(this.proof(run, fact, ports.file)) !== requestRaw) visualHandoffRecoveryRequired(); check(); };
    const guarded: TeamControlTransport = {
      teamContextCapabilities: async () => { prove(); const v = await ports.transport.teamContextCapabilities(); prove(); return v; },
      teamControl: async (r, s) => { prove(); const v = await ports.transport.teamControl(r, s); prove(); return v; },
    };
    const call = async (action: "handoff_visual_recovery_get" | "handoff_visual_recovery_record") => {
      prove(); const response = await typedTeamClient(guarded)(action, action.endsWith("record") ? Buffer.from(requestRaw) : undefined,
        { runId: fact.run_id, candidateId: fact.candidate_id }, ports.signal); prove(); return responseFact(response, fact);
    };
    let current = await call("handoff_visual_recovery_get");
    // Claim immediately before the sole possible POST. Original bytes and
    // scope remain immutable, including after process/connection restart.
    const fresh = sqliteTransaction(this.db, () => {
      this.db.exec("CREATE TABLE IF NOT EXISTS team_visual_handoff_recoveries(candidate_id TEXT PRIMARY KEY,run_id TEXT NOT NULL,thread_id TEXT NOT NULL,stage TEXT NOT NULL CHECK(stage IN ('sent','recorded','resolved')),intent_raw TEXT NOT NULL,response_raw TEXT); CREATE INDEX IF NOT EXISTS team_visual_handoff_recovery_pending ON team_visual_handoff_recoveries(thread_id,run_id,stage,candidate_id)");
      const row = this.db.prepare("SELECT * FROM team_visual_handoff_recoveries WHERE candidate_id=?").get(fact.candidate_id);
      if (row) { const prior = this.read(row); if (!sameFact(prior.fact, fact) || prior.requestRaw !== requestRaw) visualHandoffRecoveryRequired(); return false; }
      const data = { scope: this.scope(), fact, requestRaw }, raw = canonicalJSON({ ...data, digest: digest(data) });
      this.db.prepare("INSERT INTO team_visual_handoff_recoveries VALUES(?,?,?,'sent',?,NULL)").run(fact.candidate_id, fact.run_id, this.threadId, raw); return true;
    });
    if (current.disposition === "recovery_required") {
      if (!fresh) visualHandoffRecoveryRequired();
      current = await call("handoff_visual_recovery_record");
    }
    const request = parseTeamJSON(requestRaw) as unknown as SavedRequest;
    if (current.disposition !== "withdrawn_local_committed" || current.context_receipt_id !== request.context_receipt_id) visualHandoffRecoveryRequired();
    prove();
    this.db.prepare("UPDATE team_visual_handoff_recoveries SET stage='recorded',response_raw=? WHERE candidate_id=? AND stage!='resolved'").run(canonicalJSON(current), fact.candidate_id);
    if (current.quiescence_pending || current.reconciliation_deferred) visualHandoffRecoveryRequired();
    // This existing coordinator progresses assistant gaps; it grants nothing.
    const response = await typedTeamClient(guarded)("run_reconcile", Buffer.from(canonicalJSON({ client_instance_id: this.clientInstanceId })), { runId: fact.run_id }, ports.signal);
    prove();
    if (response.status !== 200 || response.body.byteLength > 65536 || object(parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(response.body))).success !== true) visualHandoffRecoveryRequired();
    sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT * FROM team_visual_handoff_recoveries WHERE candidate_id=?").get(fact.candidate_id);
      if (!row || !sameFact(this.read(row).fact, fact)) visualHandoffRecoveryRequired();
      this.db.prepare("UPDATE team_visual_handoff_recoveries SET stage='resolved' WHERE candidate_id=?").run(fact.candidate_id);
      // Receipt acknowledges only this saved fact. It never marks a role or
      // task complete, restores credentials, or releases a workspace lock.
      this.store.acknowledgeOutbox(fact.commit_id);
    });
  }
}

export async function recoverTeamVisualHandoff(input: { store: TeamContextStore; file: Pick<TeamHandoffFilePort, "read" | "inspectCommit">;
  clientInstanceId: string; threadId: string; run: Record<string, unknown>; transport: TeamControlTransport; signal: AbortSignal; assertCurrent(): void }): Promise<boolean> {
  const journal = input.store.visualHandoffRecoveryJournal(input.clientInstanceId, input.threadId);
  const pending = journal.pending(String(input.run.id)), hints = input.run.handoff_recoveries;
  if (hints !== undefined && (!Array.isArray(hints) || hints.length > 128)) visualHandoffRecoveryRequired();
  const fact = pending ?? (hints as unknown[] | undefined)?.[0];
  if (!fact) return false;
  await journal.recover(input.run, fact, input); return true;
}
