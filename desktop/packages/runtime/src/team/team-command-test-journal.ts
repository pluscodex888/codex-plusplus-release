import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier, teamJSONDigest } from "./team-context-protocol";
import { assertTeamCommandTestAdmission, parseTeamCommandTestArgs, parseTeamCommandTestBinding, type TeamCommandTestAdmission } from "./team-command-test-contract";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlResponse, TeamControlTransport } from "./team-control-protocol";

export interface TeamCommandTestStart { operation_id: string; start_id: string; started_at_ms: number }
export interface TeamCommandTestStarted {
  operation_id: string; case_id: string; pid: number; process_created_at_100ns: string; sid: string; filter_ids: string[];
}
interface Row {
  bindingRaw: string; argsRaw: string; registrationId: string;
  state: "begin_requested" | "begin_authorized" | "worker_claimed" | "launch_claimed" | "terminal";
  start?: TeamCommandTestStart; launchChallenge?: string;
  worker?: { runtimeInstanceId: string; pid: number | null };
  started: { challenge: string; fact: TeamCommandTestStarted }[];
  terminal?: { raw: string; sha256: string; workerExit: unknown; payload: string };
  observation?: { state: "started" | "not_started"; start_id: string; started_at_ms: number; may_execute: false };
}
const invalid = (): never => { throw Error("team_command_test_journal_invalid"); };
function exact(v: any, keys: string): any {
  if (!v || typeof v !== "object" || Array.isArray(v) || Object.keys(v).sort().join(",") !== keys.split(",").sort().join(",")) invalid(); return v;
}
function id(v: unknown, n = 32): void { if (typeof v !== "string" || !new RegExp(`^[a-f0-9]{${n}}$`).test(v)) invalid(); }
function decimal(v: unknown): void { if (typeof v !== "string" || !/^[1-9][0-9]{0,19}$/.test(v) || BigInt(v) > 18446744073709551615n) invalid(); }
export function commandTestStarted(v: unknown): TeamCommandTestStarted {
  const s = exact(v, "operation_id,case_id,pid,process_created_at_100ns,sid,filter_ids"); id(s.operation_id);
  teamIdentifier(s.case_id);
  if (!Number.isSafeInteger(s.pid) || s.pid < 1 || s.pid > 4294967295 || typeof s.sid !== "string" || !/^S-1-15-2-[0-9]+(?:-[0-9]+){6}$/.test(s.sid)
    || !Array.isArray(s.filter_ids) || s.filter_ids.length !== 4 || new Set(s.filter_ids).size !== 4) invalid();
  for (const c of s.sid.substring(9).split("-")) if (!/^(?:0|[1-9][0-9]*)$/.test(c) || BigInt(c) > 4294967295n) invalid();
  decimal(s.process_created_at_100ns); for (const f of s.filter_ids) decimal(f); return structuredClone(s);
}
function responseBody(response: TeamControlResponse): any {
  if (response.status !== 200 || !response.body.length || response.body.length > 16384) invalid();
  const v = exact(parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(response.body), undefined, token => {
    if (!/^(?:0|[1-9][0-9]*)$/.test(token) || !Number.isSafeInteger(Number(token))) invalid();
  }), "success,data");
  if (v.success !== true) invalid(); return v.data;
}
interface Lease { readonly key: string; readonly start: TeamCommandTestStart; readonly journal: TeamCommandTestJournal }
const leases = new WeakSet<Lease>();

/** Immutable operation-local evidence in the existing workspace SQLite DB.
 * Reopening this journal never recreates an in-memory launch lease. */
export class TeamCommandTestJournal {
  private readonly scope: string;
  constructor(private readonly db: TeamSqliteDatabase, private readonly identity: { accountScope: string; workspaceId: string; workspaceEpoch: string }) {
    id(identity.accountScope, 64); teamIdentifier(identity.workspaceId); teamIdentifier(identity.workspaceEpoch);
    this.identity = Object.freeze({ accountScope: identity.accountScope, workspaceId: identity.workspaceId, workspaceEpoch: identity.workspaceEpoch });
    this.scope = teamBytesDigest(canonicalJSON(["team-command-test-journal/v1", this.identity]));
    db.exec(`CREATE TABLE IF NOT EXISTS team_command_test_starts (
      scope_key TEXT NOT NULL, operation_key TEXT NOT NULL, operation_id TEXT NOT NULL, raw TEXT NOT NULL, raw_sha256 TEXT NOT NULL,
      PRIMARY KEY(scope_key,operation_key), UNIQUE(scope_key,operation_id));`);
  }
  request(admission: TeamCommandTestAdmission, argsRaw: string): void {
    assertTeamCommandTestAdmission(admission);
    const b = admission.binding.document, args = parseTeamCommandTestArgs(argsRaw);
    if (b.workspace_id !== this.identity.workspaceId || b.workspace_epoch !== this.identity.workspaceEpoch
      || args.policy_digest !== b.policy_digest || args.spec_sha256 !== b.spec.sha256 || args.spec_path !== b.spec.path || args.submission_id !== b.source.submission_id) invalid();
    sqliteTransaction(this.db, () => {
      if (this.read(b.operation_key)) throw Error("team_command_test_reconcile_required");
      const row: Row = { bindingRaw: admission.binding.rawBody, argsRaw, registrationId: admission.registrationId, state: "begin_requested", started: [] };
      const raw = canonicalJSON(row); this.db.prepare("INSERT INTO team_command_test_starts VALUES(?,?,?,?,?)").run(this.scope, b.operation_key, b.operation_id, raw, teamBytesDigest(raw));
    });
  }
  authorize(key: string, response: TeamControlResponse): Lease {
    const data = exact(responseBody(response), "operation_id,may_execute,start_id,started_at_ms"); id(data.start_id);
    const row = this.read(key); if (!row) invalid(); const b = parseTeamCommandTestBinding(row!.bindingRaw).document;
    if (data.operation_id !== b.operation_id || data.may_execute !== true || !Number.isSafeInteger(data.started_at_ms)
      || data.started_at_ms < b.admitted_at_ms || data.started_at_ms >= b.expires_at_ms) invalid();
    const start = Object.freeze({ operation_id: data.operation_id, start_id: data.start_id, started_at_ms: data.started_at_ms });
    this.change(key, r => { if (r.state !== "begin_requested" || r.start || r.observation) invalid(); r.start = start; r.state = "begin_authorized"; });
    const lease = Object.freeze({ key, start, journal: this }); leases.add(lease); return lease;
  }
  claimWorker(lease: Lease): void {
    if (lease.journal !== this || !leases.delete(lease)) throw Error("team_command_test_reconcile_required");
    this.change(lease.key, r => { if (r.state !== "begin_authorized" || canonicalJSON(r.start) !== canonicalJSON(lease.start)) invalid(); r.state = "worker_claimed"; });
  }
  recordWorker(key: string, runtimeInstanceId: string, pid: number | null): void {
    teamIdentifier(runtimeInstanceId); if (pid !== null && (!Number.isSafeInteger(pid) || pid < 1 || pid > 4294967295)) invalid();
    // Diagnostic identity only. This PID is never reopened for termination.
    this.change(key, r => { if (r.state !== "worker_claimed" || r.worker) invalid(); r.worker = { runtimeInstanceId, pid }; });
  }
  claimLaunch(key: string, challenge: string): boolean {
    id(challenge); let claimed = false;
    this.change(key, r => {
      if (r.state === "launch_claimed" && r.launchChallenge === challenge) return;
      if (r.state !== "worker_claimed" || r.launchChallenge) invalid();
      r.launchChallenge = challenge; r.state = "launch_claimed"; claimed = true;
    }); return claimed;
  }
  recordStarted(key: string, challenge: string, value: unknown): boolean {
    id(challenge); const fact = commandTestStarted(value); let fresh = false;
    this.change(key, r => {
      const binding = parseTeamCommandTestBinding(r.bindingRaw), prior = r.started.find(s => s.fact.case_id === fact.case_id);
      if (r.state !== "launch_claimed" || fact.operation_id !== binding.document.operation_id) invalid();
      if (prior) { if (prior.challenge !== challenge || canonicalJSON(prior.fact) !== canonicalJSON(fact)) invalid(); return; }
      if (binding.spec.cases[r.started.length]?.caseId !== fact.case_id || challenge === r.launchChallenge || r.started.some(s => s.challenge === challenge)) invalid();
      r.started.push({ challenge, fact }); fresh = true;
    }); return fresh;
  }
  finish(key: string, raw: string, workerExit: unknown, payload: string): void {
    if (Buffer.byteLength(raw) > 600 * 1024 || Buffer.byteLength(payload) > 1048576) invalid();
    this.change(key, r => { if (r.state === "terminal") invalid();
      const b = parseTeamCommandTestBinding(r.bindingRaw).document, sent = parseTeamJSON(payload) as any;
      if (sent.run_id !== b.run_id || sent.operation_id !== b.operation_id || sent.client_instance_id !== b.client_instance_id) invalid();
      r.terminal = { raw, sha256: teamBytesDigest(raw), workerExit, payload }; r.state = "terminal"; });
  }
  observe(key: string, response: TeamControlResponse): unknown {
    const data = exact(responseBody(response), "operation_id,state,start_id,started_at_ms,may_execute");
    this.change(key, r => {
      const b = parseTeamCommandTestBinding(r.bindingRaw).document;
      if (data.operation_id !== b.operation_id || data.may_execute !== false || !["started", "not_started"].includes(data.state)) invalid();
      if (data.state === "started") { id(data.start_id); if (!Number.isSafeInteger(data.started_at_ms) || data.started_at_ms < b.admitted_at_ms || data.started_at_ms >= b.expires_at_ms) invalid(); }
      else if (data.start_id !== "" || data.started_at_ms !== 0) invalid();
      const prior = r.start ?? (r.observation?.state === "started" ? r.observation : undefined);
      if (prior && (data.state !== "started" || prior.start_id !== data.start_id || prior.started_at_ms !== data.started_at_ms)) invalid();
      r.observation = structuredClone(data);
    }); return data;
  }
  read(key: string): Readonly<Row> | undefined {
    id(key, 64); const row = this.db.prepare("SELECT raw,raw_sha256 FROM team_command_test_starts WHERE scope_key=? AND operation_key=?").get(this.scope, key);
    if (!row) return;
    if (typeof row.raw !== "string" || teamBytesDigest(row.raw) !== row.raw_sha256) invalid();
    const r = parseTeamJSON(row.raw as string) as Row, b = parseTeamCommandTestBinding(r.bindingRaw).document;
    if (b.operation_key !== key || b.workspace_id !== this.identity.workspaceId || b.workspace_epoch !== this.identity.workspaceEpoch) invalid();
    return r;
  }
  forGrant(runId: string, grantId: string): { key: string; row: Readonly<Row> }[] {
    id(runId); id(grantId);
    return this.db.prepare(`SELECT operation_key FROM team_command_test_starts WHERE scope_key=?
      AND json_extract(json_extract(raw,'$.bindingRaw'),'$.run_id')=? AND json_extract(json_extract(raw,'$.bindingRaw'),'$.grant_id')=?`)
      .all(this.scope, runId, grantId).map(v => { const key = String(v.operation_key), row = this.read(key); if (!row) return invalid(); return { key, row }; });
  }
  private change(key: string, edit: (row: Row) => void): void {
    sqliteTransaction(this.db, () => { const row = this.read(key); if (!row) invalid(); edit(row!);
      const raw = canonicalJSON(row); this.db.prepare("UPDATE team_command_test_starts SET raw=?,raw_sha256=? WHERE scope_key=? AND operation_key=?").run(raw, teamBytesDigest(raw), this.scope, key); });
  }
}

/** One absolute budget includes negotiation and Begin. A late reply cannot
 * authorize, write a journal row or produce a usable launch lease. */
export async function beginTeamCommandTest(p: { admission: TeamCommandTestAdmission; argsRaw: string; grantToken: string; journal: TeamCommandTestJournal;
  transport: TeamControlTransport; signal: AbortSignal; check(): void; now?: () => number }): Promise<Lease> {
  const b = p.admission.binding.document, now = p.now ?? Date.now, abort = new AbortController();
  const budget = Math.min(15000, b.expires_at_ms - now()); if (budget <= 0) invalid();
  const deadline = performance.now() + budget, cancel = () => abort.abort(p.signal.reason);
  const timer = setTimeout(() => abort.abort(Error("team_command_test_begin_timeout")), budget);
  const check = () => { abort.signal.throwIfAborted(); p.signal.throwIfAborted(); p.check(); if (performance.now() >= deadline || now() >= b.expires_at_ms) invalid(); };
  p.signal.addEventListener("abort", cancel, { once: true });
  let onAbort!: () => void;
  const stopped = new Promise<never>((_, reject) => { onAbort = () => reject(abort.signal.reason); abort.signal.addEventListener("abort", onAbort, { once: true }); });
  try {
    check(); p.journal.request(p.admission, p.argsRaw); check();
    const guarded: TeamControlTransport = {
      teamContextCapabilities: async () => { check(); const v = await p.transport.teamContextCapabilities(); check(); return v; },
      teamControl: async (r, s) => { check(); const v = await p.transport.teamControl(r, s); check(); return v; },
    };
    const response = await Promise.race([typedTeamClient(guarded)("operation_begin", Buffer.from(canonicalJSON({ operation_id: b.operation_id,
      grant_id: b.grant_id, grant_token: p.grantToken, client_instance_id: b.client_instance_id,
      request_digest: teamJSONDigest(p.argsRaw), binding_digest: p.admission.binding.digest })), { runId: b.run_id }, abort.signal), stopped]);
    check(); return p.journal.authorize(b.operation_key, response);
  } finally { clearTimeout(timer); p.signal.removeEventListener("abort", cancel); abort.signal.removeEventListener("abort", onAbort); }
}

/** Historical lookup only: no grant token, Begin, worker or fresh lease. */
export async function readTeamCommandTestStart(p: { key: string; journal: TeamCommandTestJournal; transport: TeamControlTransport; signal: AbortSignal; check(): void }): Promise<unknown> {
  const check = () => { p.signal.throwIfAborted(); p.check(); }; check();
  const row = p.journal.read(p.key); if (!row) invalid(); const b = parseTeamCommandTestBinding(row!.bindingRaw).document;
  const response = await commandTestHistoricalControl({ ...p, action: "operation_start_read", body: undefined,
    runId: b.run_id, candidateId: b.operation_id });
  check(); return p.journal.observe(p.key, response);
}

/** A finite query/result budget includes capabilities and suppresses late
 * transport completion even when the underlying adapter cannot cancel it. */
export async function commandTestHistoricalControl(p: { action: "operation_start_read" | "operation_result"; body?: Uint8Array;
  runId: string; candidateId?: string; transport: TeamControlTransport; signal: AbortSignal; check(): void }): Promise<TeamControlResponse> {
  const abort = new AbortController(), deadline = performance.now() + 5000, cancel = () => abort.abort(p.signal.reason);
  const timer = setTimeout(() => abort.abort(Error("team_command_test_control_timeout")), 5000);
  let listener!: () => void;
  const stopped = new Promise<never>((_, reject) => { listener = () => reject(abort.signal.reason); abort.signal.addEventListener("abort", listener, { once: true }); });
  const check = () => { abort.signal.throwIfAborted(); p.signal.throwIfAborted(); p.check(); if (performance.now() >= deadline) invalid(); };
  const guarded: TeamControlTransport = {
    teamContextCapabilities: async () => { check(); const v = await p.transport.teamContextCapabilities(); check(); return v; },
    teamControl: async (r, s) => { check(); const v = await p.transport.teamControl(r, s); check(); return v; },
  };
  p.signal.addEventListener("abort", cancel, { once: true });
  try { check(); const result = await Promise.race([typedTeamClient(guarded)(p.action, p.body, { runId: p.runId, ...(p.candidateId ? { candidateId: p.candidateId } : {}) }, abort.signal), stopped]); check(); return result; }
  finally { clearTimeout(timer); p.signal.removeEventListener("abort", cancel); abort.signal.removeEventListener("abort", listener); }
}
