import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlResponse, TeamControlTransport } from "./team-control-protocol";
import type { TeamContextStore } from "./team-context-store";
import type { TeamRoleAttempt } from "./team-role-attempt-store";

export interface TeamVisualExecution { readonly schema: "team-visual-operation-begin/v1"; readonly binding_digest: string; readonly begin_required: true }
const invalid = (): never => { throw Error("team_visual_operation_invalid"); };
const hex = (v: unknown, n: number) => typeof v === "string" && v.length === n && !/[^a-f0-9]/.test(v);
const exact = (v: any, names: string) => { if (!v || typeof v !== "object" || Array.isArray(v)
  || Object.keys(v).sort().join(",") !== names.split(",").sort().join(",")) invalid(); return v; };
export function teamVisualExecution(value: unknown): TeamVisualExecution | undefined {
  if (value === undefined) return undefined;
  const v = exact(value, "schema,binding_digest,begin_required");
  if (v.schema !== "team-visual-operation-begin/v1" || !hex(v.binding_digest, 64) || v.begin_required !== true) invalid();
  return Object.freeze({ schema: v.schema, binding_digest: v.binding_digest, begin_required: true });
}
export interface TeamVisualOperationStartContext {
  operationKey: string; operationId: string; runId: string; taskId: string; grantId: string;
  clientInstanceId: string; bindingDigest: string; requestDigest: string;
}
export interface StartFact { operation_id: string; start_id: string; started_at_ms: number }
export interface TeamVisualOperationStartRead extends StartFact { state: "not_started" | "started"; may_execute: false }
type StartRow = { context: TeamVisualOperationStartContext; state: "start_requested" | "start_authorized" | "dispatch_claimed";
  authorization?: StartFact; observation?: TeamVisualOperationStartRead;
  publication?: { captureDigest: string; raw: string; sha256: string } };
function context(value: TeamVisualOperationStartContext): TeamVisualOperationStartContext {
  exact(value, "operationKey,operationId,runId,taskId,grantId,clientInstanceId,bindingDigest,requestDigest");
  for (const name of ["operationId", "runId", "taskId", "grantId"] as const) if (!hex(value[name], 32)) invalid();
  for (const name of ["operationKey", "bindingDigest", "requestDigest"] as const) if (!hex(value[name], 64)) invalid();
  teamIdentifier(value.clientInstanceId); return structuredClone(value);
}
function result(response: TeamControlResponse, operationId: string, read: boolean): StartFact | TeamVisualOperationStartRead {
  if (response.status !== 200) throw Error(read ? "team_operation_start_read_failed" : "team_operation_begin_denied");
  if (!response.body.byteLength || response.body.byteLength > 16384) invalid();
  const envelope = exact(parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(response.body), (_path, token) => {
    if (/^-?\d/.test(token) && (!/^(?:0|[1-9][0-9]*)$/.test(token) || !Number.isSafeInteger(Number(token)))) invalid();
  }), "success,data");
  if (envelope.success !== true) invalid();
  const data = exact(envelope.data, read ? "operation_id,state,start_id,started_at_ms,may_execute" : "operation_id,may_execute,start_id,started_at_ms");
  if (data.operation_id !== operationId || data.may_execute !== !read) invalid();
  if (read && data.state !== "started" && data.state !== "not_started") invalid();
  if (read && data.state === "not_started") {
    if (data.start_id !== "" || data.started_at_ms !== 0) invalid();
  } else if (!hex(data.start_id, 32) || !Number.isSafeInteger(data.started_at_ms) || data.started_at_ms <= 0) invalid();
  return data;
}

/** Stores only non-secret identities and facts in the existing workspace DB.
 * An on-disk authorized row is never sufficient to resume a file mutation. */
export class TeamVisualOperationStartJournal {
  private readonly scope: string;
  private readonly fresh = new Set<string>();
  constructor(private readonly db: TeamSqliteDatabase, identity: { accountScope: string; workspaceId: string; workspaceEpoch: string }) {
    if (!hex(identity.accountScope, 64)) invalid(); teamIdentifier(identity.workspaceId); teamIdentifier(identity.workspaceEpoch);
    this.scope = teamBytesDigest(canonicalJSON(["team-visual-operation-start/v1", identity.accountScope, identity.workspaceId, identity.workspaceEpoch]));
    db.exec(`CREATE TABLE IF NOT EXISTS team_visual_operation_starts (
      scope_key TEXT NOT NULL, operation_key TEXT NOT NULL, operation_id TEXT NOT NULL, raw TEXT NOT NULL, raw_sha256 TEXT NOT NULL,
      run_id TEXT NOT NULL, grant_id TEXT NOT NULL,
      PRIMARY KEY(scope_key,operation_key), UNIQUE(scope_key,operation_id));
      CREATE INDEX IF NOT EXISTS team_visual_start_grant ON team_visual_operation_starts(scope_key,run_id,grant_id);`);
  }
  request(value: TeamVisualOperationStartContext): void {
    const c = context(value);
    sqliteTransaction(this.db, () => {
      if (this.row(c.operationKey)) throw Error("team_operation_start_reconcile_required");
      this.save({ context: c, state: "start_requested" }, true);
    });
  }
  authorize(value: TeamVisualOperationStartContext, response: TeamControlResponse): StartFact {
    const c = context(value), fact = result(response, c.operationId, false) as StartFact;
    sqliteTransaction(this.db, () => {
      const row = this.match(c);
      if (row.state !== "start_requested" || row.authorization || row.observation) invalid();
      row.authorization = structuredClone(fact); row.state = "start_authorized"; this.save(row);
    });
    this.fresh.add(c.operationKey); return fact;
  }
  claimDispatch(value: TeamVisualOperationStartContext): void {
    const c = context(value);
    if (!this.fresh.delete(c.operationKey)) throw Error("team_operation_start_reconcile_required");
    sqliteTransaction(this.db, () => {
      const row = this.match(c); if (row.state !== "start_authorized" || !row.authorization) invalid();
      row.state = "dispatch_claimed"; this.save(row);
    });
  }
  read(operationKey: string): Readonly<StartRow> | undefined { if (!hex(operationKey, 64)) invalid(); return this.row(operationKey); }
  forGrant(runId: string, grantId: string): Readonly<StartRow>[] {
    if (!hex(runId, 32) || !hex(grantId, 32)) invalid();
    return this.db.prepare("SELECT operation_key FROM team_visual_operation_starts WHERE scope_key=? AND run_id=? AND grant_id=?")
      .all(this.scope, runId, grantId).map(row => {
        const found = this.read(String(row.operation_key));
        if (!found || found.context.runId !== runId || found.context.grantId !== grantId) invalid(); return found!;
      });
  }
  observe(operationKey: string, response: TeamControlResponse): TeamVisualOperationStartRead {
    const row = this.row(operationKey); if (!row) invalid();
    const fact = result(response, row!.context.operationId, true) as TeamVisualOperationStartRead;
    sqliteTransaction(this.db, () => {
      const current = this.match(row!.context), prior = current.authorization ?? (current.observation?.state === "started" ? current.observation : undefined);
      if (prior && (fact.state !== "started" || prior.start_id !== fact.start_id || prior.started_at_ms !== fact.started_at_ms)) invalid();
      current.observation = structuredClone(fact); this.save(current);
    });
    return fact;
  }
  /** Additive file observations keep the original Begin and unknown result.
   * They never restore dispatch eligibility or manufacture a result ACK. */
  observeCapturePublication(operationKey: string, captureDigest: string, value: unknown): void {
    if (!hex(captureDigest, 64)) invalid();
    const raw = canonicalJSON(value), p = value as any;
    if (Buffer.byteLength(raw) > 32768 || p?.schema !== "team-runtime-page-capture-publication/v1" || p.operation_key !== operationKey || p.binding_digest !== captureDigest) invalid();
    sqliteTransaction(this.db, () => {
      const row = this.row(operationKey); if (!row) invalid();
      const start = row!.authorization ?? (row!.observation?.state === "started" ? row!.observation : undefined), c = row!.context;
      if (!start || canonicalJSON(p.execution) !== canonicalJSON({ operation_id: c.operationId, grant_id: c.grantId,
        visual_binding_digest: c.bindingDigest, start_id: start.start_id })) invalid();
      if (row!.publication) {
        if (row!.publication.captureDigest !== captureDigest || teamBytesDigest(row!.publication.raw) !== row!.publication.sha256) invalid();
        const previous = parseTeamJSON(row!.publication.raw) as any;
        if (previous.state !== "no_plan" && (p.state === "no_plan" || previous.files.length !== p.files.length
          || previous.files.some((f: any, i: number) => f.path !== p.files[i].path || f.expected_sha256 !== p.files[i].expected_sha256
            || f.expected_size_bytes !== p.files[i].expected_size_bytes))) invalid();
      }
      row!.publication = { captureDigest, raw, sha256: teamBytesDigest(raw) }; this.save(row!);
    });
  }
  private match(c: TeamVisualOperationStartContext): StartRow {
    const row = this.row(c.operationKey); if (!row || canonicalJSON(row.context) !== canonicalJSON(c)) invalid(); return row!;
  }
  private row(key: string): StartRow | undefined {
    const row = this.db.prepare("SELECT raw,raw_sha256 FROM team_visual_operation_starts WHERE scope_key=? AND operation_key=?").get(this.scope, key);
    if (!row) return undefined;
    if (typeof row.raw !== "string" || teamBytesDigest(row.raw) !== row.raw_sha256) invalid();
    const parsed = parseTeamJSON(row.raw as string) as StartRow; context(parsed.context);
    if (parsed.context.operationKey !== key || !["start_requested", "start_authorized", "dispatch_claimed"].includes(parsed.state)) invalid();
    return parsed;
  }
  private save(row: StartRow, insert = false): void {
    const raw = canonicalJSON(row), sha = teamBytesDigest(raw);
    if (insert) this.db.prepare("INSERT INTO team_visual_operation_starts VALUES(?,?,?,?,?,?,?)").run(this.scope, row.context.operationKey, row.context.operationId, raw, sha, row.context.runId, row.context.grantId);
    else this.db.prepare("UPDATE team_visual_operation_starts SET raw=?,raw_sha256=? WHERE scope_key=? AND operation_key=?")
      .run(raw, sha, this.scope, row.context.operationKey);
  }
}

/** Existing role recovery calls this without restoring an expired grant token.
 * The journal observation cannot mark a role complete or relaunch a tool. */
export async function recoverTeamVisualOperationStarts(p: { attempt: TeamRoleAttempt; run: Record<string, unknown>; store: TeamContextStore;
  authGeneration: number; transport: TeamControlTransport; signal: AbortSignal; assertScope(): void }): Promise<void> {
  const a = p.attempt, b = a.grant?.binding;
  if (!b) return;
  const journal = p.store.visualOperationStartJournal(), rows = journal.forGrant(a.seed.runId, b.grantId);
  if (!rows.length) return;
  const r = p.store.registration, run = p.run, visual = teamVisualExecution(a.grant!.grantSnapshot.visual_execution);
  // authGeneration is process-local. Current authority is checked by the
  // caller's live connection closure; the historical generation stays frozen.
  const check = () => { p.assertScope(); p.signal.throwIfAborted(); };
  check();
  if (!visual || a.grant!.reference.bindingDigest !== teamBytesDigest(canonicalJSON(b))
    || b.accountScope !== r.accountScope || b.workspaceId !== r.workspaceId || b.workspaceEpoch !== r.workspaceEpoch
    || b.physicalWorkspaceId !== r.physical.physicalId || b.projectKey !== r.projectKey
    || b.runVersion !== a.seed.runVersion || b.workerEpoch !== a.seed.workerEpoch || b.threadGeneration !== a.threadGeneration || b.role !== a.seed.role
    || b.runId !== a.seed.runId || b.taskId !== a.seed.taskId
    || run.id !== b.runId || run.client_instance_id !== b.clientInstanceId || run.workspace_id !== b.workspaceId || run.workspace_epoch !== b.workspaceEpoch
    || !Number.isSafeInteger(run.version) || Number(run.version) < b.runVersion || !Number.isSafeInteger(run.worker_epoch) || Number(run.worker_epoch) < b.workerEpoch
    || !Array.isArray(run.tasks) || !run.tasks.some(task => task?.id === b.taskId && task.role_key === b.role)) invalid();
  for (const key of Object.keys(a.scope) as (keyof typeof a.scope)[]) if (a.scope[key] !== b[key]) invalid();
  for (const row of rows) {
    check();
    if (row.context.taskId !== b.taskId || row.context.clientInstanceId !== b.clientInstanceId || row.context.bindingDigest !== visual!.binding_digest) invalid();
    if (row.observation?.state === "started") continue; // An immutable start fact is reusable evidence.
    const abort = new AbortController(), cancel = () => abort.abort(p.signal.reason);
    p.signal.addEventListener("abort", cancel, { once: true });
    const timer = setTimeout(() => abort.abort(Error("team_operation_start_read_timeout")), 5000);
    let rejectAbort!: () => void;
    const stop = new Promise<never>((_, reject) => { rejectAbort = () => reject(abort.signal.reason); abort.signal.addEventListener("abort", rejectAbort, { once: true }); });
    try {
      if (p.signal.aborted) cancel();
      await Promise.race([readTeamVisualOperationStart({ operationKey: row.context.operationKey, journal, transport: p.transport, signal: abort.signal, check }), stop]);
    } finally { clearTimeout(timer); p.signal.removeEventListener("abort", cancel); abort.signal.removeEventListener("abort", rejectAbort); }
  }
}

export async function beginTeamVisualOperation(input: { context: TeamVisualOperationStartContext; grantToken: string;
  journal: TeamVisualOperationStartJournal; transport: TeamControlTransport; check(): void; signal?: AbortSignal }): Promise<StartFact> {
  const p = input, c = context(p.context), check = () => { p.signal?.throwIfAborted(); p.check(); };
  check(); p.journal.request(c); check();
  const guarded: TeamControlTransport = {
    teamContextCapabilities: async () => { check(); const v = await p.transport.teamContextCapabilities(); check(); return v; },
    teamControl: async (r, signal) => { check(); const v = await p.transport.teamControl(r, signal); check(); return v; },
  };
  const response = await typedTeamClient(guarded)("operation_begin", Buffer.from(canonicalJSON({ operation_id: c.operationId, grant_id: c.grantId,
    grant_token: p.grantToken, client_instance_id: c.clientInstanceId, request_digest: c.requestDigest, binding_digest: c.bindingDigest })), { runId: c.runId }, p.signal);
  check(); const fact = p.journal.authorize(c, response); check(); p.journal.claimDispatch(c); check();
  return Object.freeze({ operation_id: fact.operation_id, start_id: fact.start_id, started_at_ms: fact.started_at_ms });
}

/** Reconciliation reports a server start fact; it never calls Begin, signs a
 * new request, restores fresh authorization or executes a local handler. */
export async function readTeamVisualOperationStart(input: { operationKey: string; journal: TeamVisualOperationStartJournal;
  transport: TeamControlTransport; check(): void; signal?: AbortSignal }): Promise<TeamVisualOperationStartRead> {
  const p = input, check = () => { p.signal?.throwIfAborted(); p.check(); };
  check(); const row = p.journal.read(p.operationKey); if (!row) invalid();
  const guarded: TeamControlTransport = {
    teamContextCapabilities: async () => { check(); const v = await p.transport.teamContextCapabilities(); check(); return v; },
    teamControl: async (r, signal) => { check(); const v = await p.transport.teamControl(r, signal); check(); return v; },
  };
  const response = await typedTeamClient(guarded)("operation_start_read", undefined, { runId: row!.context.runId, candidateId: row!.context.operationId }, p.signal);
  check(); return p.journal.observe(p.operationKey, response);
}
