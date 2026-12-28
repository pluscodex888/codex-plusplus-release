import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import type { TeamDispatchRequest } from "./team-dispatch-protocol";

/** Supplied from the authenticated owner and accepted project/run binding.
 * authGeneration is the persisted login generation, never a connection counter. */
export interface TeamDispatchInboxScope {
  accountScope: string; authGeneration: string; projectId: string; projectKey: string;
  physicalWorkspaceId: string; workspaceId: string; workspaceEpoch: string;
  clientInstanceId: string; threadId: string; sessionId: string; runId: string;
  runVersion: string; workerEpoch: string;
}
const scopeKeys = ["accountScope", "authGeneration", "projectId", "projectKey", "physicalWorkspaceId", "workspaceId",
  "workspaceEpoch", "clientInstanceId", "threadId", "sessionId", "runId", "runVersion", "workerEpoch"] as const;
const states = new Set(["pending", "leased", "sent", "succeeded", "failed", "canceled"]);
const maxInt64 = 9223372036854775807n;
const fail = (code = "invalid"): never => { throw new Error("team_dispatch_inbox_" + code); };
const object = (value: unknown): Record<string, unknown> => value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : fail();
function identifier(value: unknown): string { return typeof value === "string" && /^[A-Za-z0-9_.:-]{1,128}$/.test(value) ? value : fail(); }
function compactId(value: unknown): string { return typeof value === "string" && /^[a-f0-9]{32}$/.test(value) ? value : fail(); }
function digest(value: unknown): string { return typeof value === "string" && /^[a-f0-9]{64}$/.test(value) ? value : fail(); }
export function dispatchDecimal(value: unknown, positive = false): string {
  if (typeof value !== "string" || !/^(0|[1-9][0-9]{0,18})$/.test(value) || BigInt(value) > maxInt64 || positive && value === "0") return fail();
  return value;
}
export function freezeDispatchInboxScope(scope: TeamDispatchInboxScope): Readonly<TeamDispatchInboxScope> {
  if (Object.keys(scope).length !== scopeKeys.length || scopeKeys.some(key => !(key in scope))) return fail("scope_invalid");
  for (const key of scopeKeys) identifier(scope[key]);
  digest(scope.accountScope); compactId(scope.projectId); compactId(scope.runId);
  dispatchDecimal(scope.authGeneration, true); dispatchDecimal(scope.runVersion); dispatchDecimal(scope.workerEpoch);
  return Object.freeze({ ...scope });
}
const scopeValues = (scope: TeamDispatchInboxScope) => scopeKeys.map(key => scope[key]);
export function dispatchInboxScopeDigest(scope: TeamDispatchInboxScope): string {
  return teamBytesDigest(JSON.stringify(["team-dispatch-inbox/v1", ...scopeValues(freezeDispatchInboxScope(scope))]));
}
export function dispatchInboxAckId(scope: TeamDispatchInboxScope, dispatchId: string, observedEventId: string): string {
  return "ack-" + teamBytesDigest(JSON.stringify(["team-dispatch-ack/v1", ...scopeValues(freezeDispatchInboxScope(scope)), compactId(dispatchId), dispatchDecimal(observedEventId, true)]));
}

/** The existing duplicate-key/Unicode parser exposes original number tokens.
 * Every numeric value below comes from that token, never String(a JS number).
 * Original Record/Event bytes are retained separately and never reserialized. */
export function parseDispatchJSON(raw: string): unknown {
  const numbers = new Map<string, string>();
  const value = parseTeamJSON(raw, (path, token) => { if (/^-?[0-9]/.test(token)) numbers.set(JSON.stringify(path), token); });
  const exact = (item: unknown, path: string[]): unknown => {
    if (typeof item === "number") return numbers.get(JSON.stringify(path)) ?? fail();
    if (Array.isArray(item)) return item.map((child, index) => exact(child, [...path, String(index)]));
    if (item !== null && typeof item === "object") {
      for (const [key, child] of Object.entries(item)) Object.defineProperty(item, key, { value: exact(child, [...path, key]), enumerable: true, writable: true, configurable: true });
    }
    return item;
  };
  return exact(value, []);
}
function noCredentials(value: unknown): void {
  if (Array.isArray(value)) { for (const child of value) noCredentials(child); return; }
  if (value === null || typeof value !== "object") return;
  for (const [key, child] of Object.entries(value)) {
    if (/(?:token|secret|password|authorization|credential)/i.test(key)) fail("credentials_forbidden");
    noCredentials(child);
  }
}
function document(value: unknown, empty = false): Record<string, unknown> | undefined {
  if (empty && value === "") return undefined;
  if (typeof value !== "string") return fail();
  const result = object(parseDispatchJSON(value)); noCredentials(result); return result;
}
export interface DispatchInboxRecord {
  id: string; taskId: string; taskRevision: string; eventSequence: string; requestDigest: string; requestRaw: string; raw: string;
}
export interface DispatchInboxEvent { id: string; dispatchId: string; sequence: string; state: string; raw: string }
export interface DispatchInboxPage { cursor: string; records: DispatchInboxRecord[]; events: DispatchInboxEvent[] }
export function decodeDispatchRecord(raw: string, scope: TeamDispatchInboxScope): DispatchInboxRecord {
  if (Buffer.byteLength(raw) > 4 * 1024 * 1024) return fail("too_large");
  const r = object(parseDispatchJSON(raw)); noCredentials(r);
  const id = compactId(r.ID), taskId = compactId(r.TaskID), taskRevision = dispatchDecimal(r.TaskRevision, true);
  if (r.RunID !== scope.runId || r.SessionID !== scope.sessionId || r.WorkspaceEpoch !== scope.workspaceEpoch
    || r.RunVersion !== scope.runVersion || r.WorkerEpoch !== scope.workerEpoch) return fail("scope_changed");
  if (!states.has(String(r.State))) return fail();
  const request = document(r.RequestJSON)!; document(r.ResultJSON, true);
  if (request.protocol_version !== "1" || request.run_id !== scope.runId || request.task_id !== taskId
    || request.client_instance_id !== scope.clientInstanceId || request.session_id !== scope.sessionId
    || request.workspace_epoch !== scope.workspaceEpoch || request.run_version !== scope.runVersion
    || request.worker_epoch !== scope.workerEpoch || request.task_revision !== taskRevision) return fail("scope_changed");
  dispatchDecimal(r.Revision, true); dispatchDecimal(r.CreatedAt); dispatchDecimal(r.UpdatedAt);
  return { id, taskId, taskRevision, eventSequence: dispatchDecimal(r.EventSequence, true), requestDigest: digest(r.RequestDigest), requestRaw: r.RequestJSON as string, raw };
}
export function decodeDispatchPage(raw: string, scope: TeamDispatchInboxScope, afterEventId: string): DispatchInboxPage {
  dispatchDecimal(afterEventId);
  if (Buffer.byteLength(raw) > 4 * 1024 * 1024) return fail("too_large");
  const fragments = new Map<string, string>();
  parseTeamJSON(raw, (path, token) => {
    if (path.length === 4 && path[0] === "data" && path[1] === "Items" && path[3] === "Record"
      || path.length === 5 && path[0] === "data" && path[1] === "Items" && path[3] === "Events") fragments.set(JSON.stringify(path), token);
  });
  const envelope = object(parseDispatchJSON(raw)), data = object(envelope.data);
  if (envelope.success !== true || !Array.isArray(data.Items) || data.Items.length > 100) return fail();
  const cursor = dispatchDecimal(data.Cursor), records: DispatchInboxRecord[] = [], events: DispatchInboxEvent[] = [];
  const ids = new Set<string>(), recordIds = new Set<string>();
  for (let i = 0; i < data.Items.length; i++) {
    const item = object(data.Items[i]), r = decodeDispatchRecord(fragments.get(JSON.stringify(["data", "Items", String(i), "Record"])) ?? fail(), scope);
    if (recordIds.has(r.id) || !Array.isArray(item.Events) || !item.Events.length) return fail();
    recordIds.add(r.id); records.push(r);
    for (let j = 0; j < item.Events.length; j++) {
      const e = object(item.Events[j]), id = dispatchDecimal(e.ID, true), sequence = dispatchDecimal(e.Sequence, true);
      if (events.length >= 100 || ids.has(id) || BigInt(id) <= BigInt(afterEventId) || e.DispatchID !== r.id
        || typeof e.State !== "string" || !states.has(e.State) && e.State !== "acknowledged"
        || BigInt(sequence) > BigInt(r.eventSequence)) return fail();
      digest(e.Digest); dispatchDecimal(e.CreatedAt); noCredentials(e);
      const payload = document(e.Payload)!;
      if (payload.dispatch_id !== r.id || payload.state !== e.State) return fail("scope_changed");
      ids.add(id); events.push({ id, dispatchId: r.id, sequence, state: e.State,
        raw: fragments.get(JSON.stringify(["data", "Items", String(i), "Events", String(j)])) ?? fail() });
    }
  }
  events.sort((a, b) => BigInt(a.id) < BigInt(b.id) ? -1 : 1);
  if (cursor !== (events.at(-1)?.id ?? afterEventId)) return fail("cursor_invalid");
  return { cursor, records, events };
}

export interface DispatchInboxAck { ackId: string; dispatchId: string; taskId: string; taskRevision: string; observedEventId: string }
/** Receipt facts only. No credential storage, role launch, timers or transport. */
export class TeamDispatchInboxStore {
  readonly scope: Readonly<TeamDispatchInboxScope>;
  readonly scopeDigest: string;
  constructor(private readonly db: TeamSqliteDatabase, scope: TeamDispatchInboxScope, private readonly assertCurrent: () => void) {
    this.scope = freezeDispatchInboxScope(scope); this.scopeDigest = dispatchInboxScopeDigest(this.scope); assertCurrent();
    db.exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=1500;");
    db.exec(`CREATE TABLE IF NOT EXISTS team_dispatch_inbox_scopes(scope_digest TEXT PRIMARY KEY,scope_json TEXT NOT NULL,cursor TEXT NOT NULL,frozen INTEGER NOT NULL DEFAULT 0);
      CREATE TABLE IF NOT EXISTS team_dispatch_inbox_records(scope_digest TEXT NOT NULL,dispatch_id TEXT NOT NULL,task_id TEXT NOT NULL,task_revision TEXT NOT NULL,request_digest TEXT NOT NULL,request_raw TEXT NOT NULL,event_sequence TEXT NOT NULL,raw TEXT NOT NULL,PRIMARY KEY(scope_digest,dispatch_id));
      CREATE TABLE IF NOT EXISTS team_dispatch_inbox_events(scope_digest TEXT NOT NULL,event_id TEXT NOT NULL,dispatch_id TEXT NOT NULL,sequence TEXT NOT NULL,raw TEXT NOT NULL,PRIMARY KEY(scope_digest,event_id),UNIQUE(scope_digest,dispatch_id,sequence));
      CREATE TABLE IF NOT EXISTS team_dispatch_inbox_acks(scope_digest TEXT NOT NULL,ack_id TEXT NOT NULL,dispatch_id TEXT NOT NULL,task_id TEXT NOT NULL,task_revision TEXT NOT NULL,observed_event_id TEXT NOT NULL,confirmed INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(scope_digest,ack_id));`);
    sqliteTransaction(db, () => {
      const raw = canonicalJSON(this.scope), existing = db.prepare("SELECT scope_json FROM team_dispatch_inbox_scopes WHERE scope_digest=?").get(this.scopeDigest);
      if (existing && existing.scope_json !== raw) fail("scope_changed");
      if (!existing) db.prepare("INSERT INTO team_dispatch_inbox_scopes(scope_digest,scope_json,cursor) VALUES(?,?,'0')").run(this.scopeDigest, raw);
    });
  }
  assertActive(): void {
    this.assertCurrent();
    if (this.db.prepare("SELECT frozen FROM team_dispatch_inbox_scopes WHERE scope_digest=?").get(this.scopeDigest)?.frozen !== 0) fail("frozen");
  }
  freeze(): void { this.db.prepare("UPDATE team_dispatch_inbox_scopes SET frozen=1 WHERE scope_digest=?").run(this.scopeDigest); }
  cursor(): string { this.assertActive(); return dispatchDecimal(this.db.prepare("SELECT cursor FROM team_dispatch_inbox_scopes WHERE scope_digest=?").get(this.scopeDigest)?.cursor); }
  acceptPage(afterEventId: string, raw: string): { inserted: number; cursor: string } {
    this.assertActive(); const page = decodeDispatchPage(raw, this.scope, afterEventId);
    return sqliteTransaction(this.db, () => {
      this.assertActive(); const current = this.cursor(), replay = afterEventId !== current;
      if (replay && BigInt(page.cursor) > BigInt(current)) fail("cursor_changed");
      let inserted = 0;
      for (const e of page.events) {
        const existing = this.db.prepare("SELECT raw FROM team_dispatch_inbox_events WHERE scope_digest=? AND event_id=?").get(this.scopeDigest, e.id);
        if (existing) { if (existing.raw !== e.raw) fail("event_conflict"); }
        else {
          if (replay) fail("event_missing");
          this.db.prepare("INSERT INTO team_dispatch_inbox_events VALUES(?,?,?,?,?)").run(this.scopeDigest, e.id, e.dispatchId, e.sequence, e.raw); inserted++;
        }
      }
      for (const r of page.records) this.saveRecord(r);
      this.assertCapacity();
      const latest = new Map<string, DispatchInboxEvent>();
      for (const event of page.events) if (event.state !== "acknowledged") latest.set(event.dispatchId, event);
      // A replay may use different page boundaries. All its events were
      // already receipted by the original transaction; do not mint more ACKs.
      for (const [dispatchId, event] of replay ? [] : latest) {
        const r = page.records.find(record => record.id === dispatchId)!;
        this.db.prepare("INSERT OR IGNORE INTO team_dispatch_inbox_acks(scope_digest,ack_id,dispatch_id,task_id,task_revision,observed_event_id) VALUES(?,?,?,?,?,?)")
          .run(this.scopeDigest, dispatchInboxAckId(this.scope, dispatchId, event.id), dispatchId, r.taskId, r.taskRevision, event.id);
      }
      if (!replay) this.db.prepare("UPDATE team_dispatch_inbox_scopes SET cursor=? WHERE scope_digest=?").run(page.cursor, this.scopeDigest);
      this.assertActive(); return { inserted, cursor: replay ? current : page.cursor };
    });
  }
  private assertCapacity(): void {
    const usage = this.db.prepare("SELECT COUNT(*) AS count,COALESCE(SUM(length(CAST(raw AS BLOB))),0) AS bytes FROM team_dispatch_inbox_events WHERE scope_digest=?").get(this.scopeDigest)!;
    const records = this.db.prepare("SELECT COALESCE(SUM(length(CAST(raw AS BLOB))+length(CAST(request_raw AS BLOB))),0) AS bytes FROM team_dispatch_inbox_records WHERE scope_digest=?").get(this.scopeDigest)!;
    if (Number(usage.count) > 10000 || Number(usage.bytes) + Number(records.bytes) > 32 * 1024 * 1024) fail("capacity");
  }
  private saveRecord(r: DispatchInboxRecord): void {
    const existing = this.db.prepare("SELECT * FROM team_dispatch_inbox_records WHERE scope_digest=? AND dispatch_id=?").get(this.scopeDigest, r.id);
    if (existing && (existing.task_id !== r.taskId || existing.task_revision !== r.taskRevision || existing.request_digest !== r.requestDigest || existing.request_raw !== r.requestRaw)) fail("record_conflict");
    if (existing && BigInt(String(existing.event_sequence)) > BigInt(r.eventSequence)) return;
    this.db.prepare(`INSERT INTO team_dispatch_inbox_records VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(scope_digest,dispatch_id)
      DO UPDATE SET event_sequence=excluded.event_sequence,raw=excluded.raw`).run(this.scopeDigest, r.id, r.taskId, r.taskRevision, r.requestDigest, r.requestRaw, r.eventSequence, r.raw);
  }
  record(dispatchId: string): DispatchInboxRecord | undefined {
    this.assertActive(); compactId(dispatchId);
    const row = this.db.prepare("SELECT raw FROM team_dispatch_inbox_records WHERE scope_digest=? AND dispatch_id=?").get(this.scopeDigest, dispatchId);
    return row ? decodeDispatchRecord(String(row.raw), this.scope) : undefined;
  }
  records(): DispatchInboxRecord[] {
    this.assertActive();
    return this.db.prepare("SELECT raw FROM team_dispatch_inbox_records WHERE scope_digest=? ORDER BY rowid").all(this.scopeDigest)
      .map(row => decodeDispatchRecord(String(row.raw), this.scope));
  }
  pendingAcks(): DispatchInboxAck[] {
    this.assertActive();
    return this.db.prepare("SELECT * FROM team_dispatch_inbox_acks WHERE scope_digest=? AND confirmed=0 ORDER BY rowid").all(this.scopeDigest)
      .map(r => ({ ackId: String(r.ack_id), dispatchId: String(r.dispatch_id), taskId: String(r.task_id), taskRevision: String(r.task_revision), observedEventId: String(r.observed_event_id) }));
  }
  confirmAck(ack: DispatchInboxAck, rawRecord: string): void {
    this.assertActive(); const r = decodeDispatchRecord(rawRecord, this.scope);
    if (r.id !== ack.dispatchId || r.taskId !== ack.taskId || r.taskRevision !== ack.taskRevision
      || ack.ackId !== dispatchInboxAckId(this.scope, r.id, ack.observedEventId)) fail("ack_invalid");
    sqliteTransaction(this.db, () => {
      this.assertActive();
      const existing = this.db.prepare("SELECT observed_event_id FROM team_dispatch_inbox_acks WHERE scope_digest=? AND ack_id=?").get(this.scopeDigest, ack.ackId);
      if (existing?.observed_event_id !== ack.observedEventId) fail("ack_missing");
      this.saveRecord(r);
      this.assertCapacity();
      this.db.prepare("UPDATE team_dispatch_inbox_acks SET confirmed=1 WHERE scope_digest=? AND ack_id=?").run(this.scopeDigest, ack.ackId);
    });
  }
  request(action: "watch", afterEventId: string): TeamDispatchRequest;
  request(action: "status" | "ack", record: Pick<DispatchInboxAck, "dispatchId" | "taskId" | "taskRevision"> & Partial<DispatchInboxAck>): TeamDispatchRequest;
  request(action: "watch" | "status" | "ack", value: string | (Pick<DispatchInboxAck, "dispatchId" | "taskId" | "taskRevision"> & Partial<DispatchInboxAck>)): TeamDispatchRequest {
    const s = this.scope;
    return { action, runId: s.runId, sessionId: s.sessionId, workspaceEpoch: s.workspaceEpoch, runVersion: s.runVersion, workerEpoch: s.workerEpoch,
      ...(typeof value === "string" ? { afterEventId: value, limit: 100 } : { dispatchId: value.dispatchId, taskId: value.taskId, taskRevision: value.taskRevision,
        ...(action === "ack" ? { ackId: value.ackId, observedEventId: value.observedEventId } : {}) }) };
  }
}
