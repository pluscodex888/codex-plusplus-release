import { randomBytes, timingSafeEqual } from "node:crypto";
import { validateTeamRoleLifetimeGrant } from "./team-role-lifetime";
import { createPlatformCredentialStorage, type WindowsDpapiTransform } from "../platform-credential-storage";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { decodeDispatchRecord, dispatchDecimal, dispatchInboxScopeDigest, freezeDispatchInboxScope, parseDispatchJSON,
  type DispatchInboxRecord, type TeamDispatchInboxScope } from "./team-dispatch-inbox-store";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";

const schema = "team-grant-request/v1", magic = Buffer.from("codexpp-dpapi-v1\0"), maxBytes = 256 * 1024;
const fail = (code: string): never => { throw new Error("team_grant_request_" + code); };
export interface TeamGrantRequestBinding {
  scope: Readonly<TeamDispatchInboxScope>; dispatchId: string; taskId: string; taskRevision: string;
  requestRaw: string; requestDigest: string; capabilitiesDigest: string;
}
export interface TeamGrantRequestFact { ref: string; binding: TeamGrantRequestBinding; state: "prepared" | "observed" | "leased" | "claimed" | "finished" | "revoked" }
/** Go nil slices encode as null. They grant no tools or write paths. Missing
 * fields and scalar values remain malformed, never an empty-authority fallback. */
export function teamGrantPermissionList(value: unknown): string[] {
  if (value === null) return [];
  if (!Array.isArray(value) || value.length > 1024 || !value.every(item => typeof item === "string" && item.length > 0 && item.length <= 4096)) return fail("grant_invalid");
  return value as string[];
}
function bindingFor(scope: TeamDispatchInboxScope, record: DispatchInboxRecord, capabilitiesDigest: string): TeamGrantRequestBinding {
  const r = decodeDispatchRecord(record.raw, scope), envelope = parseDispatchJSON(r.requestRaw) as Record<string, unknown>;
  if (!/^[a-f0-9]{64}$/.test(capabilitiesDigest)) fail("binding_invalid");
  for (const key of ["bundle_digest", "config_snapshot_digest", "goal_anchor_digest"]) if (typeof envelope[key] !== "string" || !/^[a-f0-9]{64}$/.test(envelope[key] as string)) fail("binding_invalid");
  for (const key of ["bundle_id", "input_snapshot_id"]) if (typeof envelope[key] !== "string" || !/^[a-f0-9]{32}$/.test(envelope[key] as string)) fail("binding_invalid");
  for (const key of ["role_key", "model", "reasoning_effort"]) if (typeof envelope[key] !== "string" || !envelope[key] || Buffer.byteLength(envelope[key] as string) > 256 || /[\u0000-\u001f]/.test(envelope[key] as string)) fail("binding_invalid");
  return { scope: freezeDispatchInboxScope(scope), dispatchId: r.id, taskId: r.taskId, taskRevision: r.taskRevision,
    requestRaw: r.requestRaw, requestDigest: r.requestDigest, capabilitiesDigest };
}
function equalSecret(a: string, b: string): boolean { return a.length === b.length && timingSafeEqual(Buffer.from(a), Buffer.from(b)); }
function noSecret(value: unknown): void {
  if (!value || typeof value !== "object") return;
  for (const [key, child] of Object.entries(value)) { if (/token|password|secret|authorization|credential/i.test(key)) fail("secret_in_fact"); noSecret(child); }
}
/** One atomic, DPAPI-protected request identity exists before any grant send.
 * A durable execution claim is deliberately not a permission to restart work. */
export class TeamGrantRequestJournal {
  readonly scope: Readonly<TeamDispatchInboxScope>;
  private readonly scopeDigest: string;
  private readonly storage;
  constructor(private readonly db: TeamSqliteDatabase, scope: TeamDispatchInboxScope, private readonly assertCurrent: () => void,
    options: { dpapiTransform?: WindowsDpapiTransform } = {}) {
    this.scope = freezeDispatchInboxScope(scope); this.scopeDigest = dispatchInboxScopeDigest(this.scope);
    this.storage = createPlatformCredentialStorage(null, "win32", options.dpapiTransform); this.check();
    db.exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=1500;");
    db.exec(`CREATE TABLE IF NOT EXISTS team_grant_requests(ref TEXT PRIMARY KEY,scope_digest TEXT NOT NULL,auth_generation TEXT NOT NULL,
      dispatch_id TEXT NOT NULL,binding_json TEXT NOT NULL,binding_digest TEXT NOT NULL,ciphertext BLOB,state TEXT NOT NULL,
      grant_json TEXT,observation_json TEXT,UNIQUE(scope_digest,dispatch_id),
      CHECK((state='revoked' AND ciphertext IS NULL) OR (state!='revoked' AND ciphertext IS NOT NULL)));`);
  }
  check(): void { this.assertCurrent(); }
  prepare(record: DispatchInboxRecord, capabilitiesDigest: string): TeamGrantRequestFact {
    this.check(); const binding = bindingFor(this.scope, record, capabilitiesDigest), raw = canonicalJSON(binding);
    if (Buffer.byteLength(raw) > maxBytes / 2) fail("binding_invalid");
    const ref = "team-grant-request:" + teamBytesDigest(canonicalJSON([schema, this.scopeDigest, binding.dispatchId]));
    return sqliteTransaction(this.db, () => {
      this.check(); const existing = this.db.prepare("SELECT * FROM team_grant_requests WHERE ref=?").get(ref);
      if (existing) {
        if (existing.scope_digest !== this.scopeDigest || existing.binding_json !== raw || existing.binding_digest !== teamBytesDigest(raw)) fail("binding_changed");
        if (existing.state === "revoked") fail("revoked");
        this.decrypt(existing); return this.fact(existing);
      }
      const token = randomBytes(32).toString("hex"), plain = canonicalJSON({ schema, ref, binding, token });
      let ciphertext: Buffer;
      try {
        ciphertext = this.storage.encryptString(plain);
        if (!ciphertext.subarray(0, magic.length).equals(magic) || ciphertext.length > maxBytes || this.storage.decryptString(ciphertext) !== plain) throw Error();
      } catch { return fail("protection_failed"); }
      this.check();
      this.db.prepare("INSERT INTO team_grant_requests(ref,scope_digest,auth_generation,dispatch_id,binding_json,binding_digest,ciphertext,state) VALUES(?,?,?,?,?,?,?,'prepared')")
        .run(ref, this.scopeDigest, this.scope.authGeneration, binding.dispatchId, raw, teamBytesDigest(raw), ciphertext);
      return { ref, binding, state: "prepared" };
    });
  }
  find(dispatchId: string): TeamGrantRequestFact | undefined {
    this.check(); const row = this.db.prepare("SELECT * FROM team_grant_requests WHERE scope_digest=? AND dispatch_id=?").get(this.scopeDigest, dispatchId);
    return row ? this.fact(row) : undefined;
  }
  token(ref: string): string { this.check(); return this.decrypt(this.row(ref)); }
  private row(ref: string): Record<string, unknown> {
    const row = this.db.prepare("SELECT * FROM team_grant_requests WHERE ref=? AND scope_digest=?").get(ref, this.scopeDigest);
    if (!row || row.state === "revoked") return fail("revoked"); return row;
  }
  private fact(row: Record<string, unknown>): TeamGrantRequestFact {
    const raw = String(row.binding_json);
    if (row.scope_digest !== this.scopeDigest || row.binding_digest !== teamBytesDigest(raw)) fail("corrupt");
    const binding = parseTeamJSON(raw) as TeamGrantRequestBinding;
    if (canonicalJSON(binding.scope) !== canonicalJSON(this.scope)) fail("binding_changed");
    return { ref: String(row.ref), binding, state: row.state as TeamGrantRequestFact["state"] };
  }
  private decrypt(row: Record<string, unknown>): string {
    try {
      const fact = this.fact(row), encrypted = Buffer.from(row.ciphertext as Uint8Array);
      if (!encrypted.subarray(0, magic.length).equals(magic) || encrypted.length > maxBytes) throw Error();
      const plain = this.storage.decryptString(encrypted);
      if (Buffer.byteLength(plain) > maxBytes) throw Error();
      const value = parseTeamJSON(plain) as Record<string, unknown>;
      if (value.schema !== schema || value.ref !== fact.ref || canonicalJSON(value.binding) !== canonicalJSON(fact.binding)
        || typeof value.token !== "string" || !/^[a-f0-9]{64}$/.test(value.token)) throw Error();
      return value.token;
    } catch { return fail("corrupt"); }
  }
  observe(ref: string, descriptor: Record<string, unknown>): void {
    this.check(); noSecret(descriptor);
    if (descriptor.schema !== "team-grant-recovery/v1" || descriptor.execution_authorized !== false) fail("observation_invalid");
    this.mutate(ref, row => {
      if (!["prepared", "observed", "leased"].includes(String(row.state))) fail("recovery_required");
      validateTeamGrantBinding(descriptor, this.fact(row).binding, true);
      this.db.prepare("UPDATE team_grant_requests SET observation_json=?,state='observed' WHERE ref=?").run(canonicalJSON(descriptor), ref);
    });
  }
  recordGrant(ref: string, grant: Record<string, unknown>): void {
    this.check(); const token = this.token(ref);
    if (typeof grant.token !== "string" || !equalSecret(token, grant.token) || grant.execution_authorized === false) fail("grant_invalid");
    const { token: omitted, ...snapshot } = grant; noSecret(snapshot);
    this.mutate(ref, row => {
      if (!["prepared", "observed", "leased"].includes(String(row.state))) fail("recovery_required");
      validateTeamGrantBinding(grant, this.fact(row).binding, false);
      const prior = row.grant_json ? parseTeamJSON(String(row.grant_json)) as Record<string, unknown> : undefined;
      if (prior && (prior.grant_id !== snapshot.grant_id || prior.dispatch_id !== snapshot.dispatch_id)) fail("grant_changed");
      if (prior && canonicalJSON(prior.execution_lifetime ?? null) !== canonicalJSON(snapshot.execution_lifetime ?? null)) fail("grant_changed");
      this.db.prepare("UPDATE team_grant_requests SET grant_json=?,state='leased' WHERE ref=?").run(canonicalJSON(snapshot), ref);
    });
  }
  claimExecution(ref: string): void {
    this.mutate(ref, row => {
      if (row.state !== "leased" || !row.grant_json) fail("recovery_required");
      this.db.prepare("UPDATE team_grant_requests SET state='claimed' WHERE ref=?").run(ref);
    });
  }
  finishExecution(ref: string): void {
    this.mutate(ref, row => {
      if (row.state !== "claimed") fail("recovery_required");
      this.db.prepare("UPDATE team_grant_requests SET state='finished' WHERE ref=?").run(ref);
    });
  }
  private mutate(ref: string, mutation: (row: Record<string, unknown>) => void): void {
    this.check(); sqliteTransaction(this.db, () => { this.check(); mutation(this.row(ref)); this.check(); });
  }
}

export function validateTeamGrantBinding(reply: Record<string, unknown>, binding: TeamGrantRequestBinding, observation: boolean): void {
  validateTeamRoleLifetimeGrant(reply);
  const s = binding.scope, envelope = parseDispatchJSON(binding.requestRaw) as Record<string, unknown>;
  const expected: Record<string, unknown> = { dispatch_id: binding.dispatchId, run_id: s.runId, task_id: binding.taskId,
    client_instance_id: s.clientInstanceId, workspace_epoch: s.workspaceEpoch, run_version: s.runVersion, worker_epoch: s.workerEpoch,
    bundle_digest: envelope.bundle_digest, ...(observation ? { session_id: s.sessionId, task_revision: binding.taskRevision }
      : { workspace_id: s.workspaceId, capabilities_digest: binding.capabilitiesDigest, role_key: envelope.role_key, model: envelope.model, reasoning_effort: envelope.reasoning_effort }) };
  for (const [key, value] of Object.entries(expected)) if (reply[key] !== value) fail("grant_binding_changed");
  if (typeof reply.grant_id !== "string" || !/^[a-f0-9]{32}$/.test(reply.grant_id)) fail("grant_invalid");
  dispatchDecimal(reply.expires_at, true);
  if (observation) {
    if (reply.schema !== "team-grant-recovery/v1" || reply.execution_authorized !== false || typeof reply.renewal_required !== "boolean") fail("observation_invalid");
    noSecret(reply);
    if ("allowed_tools" in reply || "write_paths" in reply) fail("observation_invalid");
  } else {
    if (reply.execution_authorized === false || reply.schema === "team-grant-recovery/v1" || typeof reply.token !== "string" || !/^[a-f0-9]{64}$/.test(reply.token)) fail("grant_invalid");
    for (const key of ["allowed_tools", "write_paths"]) teamGrantPermissionList(reply[key]);
  }
}

/** Used inside the caller's existing logout transaction, never nested. */
export function eraseTeamGrantRequestsInTransaction(db: TeamSqliteDatabase, authGeneration: string): void {
  if (db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_grant_requests'").get())
    db.prepare("UPDATE team_grant_requests SET ciphertext=NULL,state='revoked' WHERE auth_generation=?").run(authGeneration);
}
