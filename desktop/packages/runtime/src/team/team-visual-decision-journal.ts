import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";

export interface TeamVisualDecisionIntent {
  idempotencyKey: string; eventId: string; projectId: string; scopeId: string; candidateId: string; sourceRunId: string;
  sessionId: string; decision: "approve" | "reject" | "revoke"; stateIds: string[]; requirementIds: string[];
  manifestDigest: string; expectedVersion: number; requestRaw: string; requestSHA256: string;
  state: "prepared" | "sent" | "recorded"; responseRaw?: string;
}
const invalid = (): never => { throw Error("team_visual_decision_journal_invalid"); };
const hex = (v: unknown, length: number) => typeof v === "string" && v.length === length && !/[^a-f0-9]/.test(v);
/** Same workspace SQLite and owner boundary as context sync. Historical user
 * decisions intentionally survive epoch/run changes. Never replays a write. */
export class TeamVisualDecisionJournal {
  private readonly scope: string;
  constructor(private readonly db: TeamSqliteDatabase, readonly accountScope: string, readonly projectId: string) {
    if (!hex(accountScope, 64) || !hex(projectId, 32)) invalid();
    this.scope = teamBytesDigest(canonicalJSON(["team-visual-decision-journal/v1", accountScope, projectId]));
    db.exec(`CREATE TABLE IF NOT EXISTS team_visual_decision_intents (
      scope_key TEXT NOT NULL, idempotency_key TEXT NOT NULL, event_id TEXT NOT NULL,
      candidate_id TEXT NOT NULL, state TEXT NOT NULL, raw TEXT NOT NULL, raw_sha256 TEXT NOT NULL,
      PRIMARY KEY(scope_key,idempotency_key), UNIQUE(scope_key,event_id));
      CREATE INDEX IF NOT EXISTS team_visual_decision_candidate ON team_visual_decision_intents(scope_key,candidate_id);`);
  }
  prepare(value: Omit<TeamVisualDecisionIntent, "requestSHA256" | "state" | "responseRaw">): TeamVisualDecisionIntent {
    const seed = structuredClone(value);
    teamIdentifier(seed.idempotencyKey); teamIdentifier(seed.eventId); teamIdentifier(seed.sessionId);
    if (seed.projectId !== this.projectId || !hex(seed.scopeId, 32) || !hex(seed.candidateId, 32) || !(hex(seed.sourceRunId, 32) || seed.decision === "revoke" && seed.sourceRunId === "") || !hex(seed.manifestDigest, 64)
      || !["approve", "reject", "revoke"].includes(seed.decision) || !Number.isSafeInteger(seed.expectedVersion) || seed.expectedVersion < 0
      || typeof seed.requestRaw !== "string" || !seed.requestRaw || Buffer.byteLength(seed.requestRaw) > 32768) invalid();
    for (const list of [seed.stateIds, seed.requirementIds]) {
      if (!Array.isArray(list) || !list.length || list.length > 128 || new Set(list).size !== list.length) invalid();
      list.forEach(teamIdentifier);
    }
    parseTeamJSON(seed.requestRaw);
    const intent: TeamVisualDecisionIntent = { ...seed, requestSHA256: teamBytesDigest(seed.requestRaw), state: "prepared" };
    return sqliteTransaction(this.db, () => {
      const old = this.read(seed.idempotencyKey);
      if (old) {
        const { requestSHA256, state, responseRaw, ...prior } = old;
        if (canonicalJSON(prior) !== canonicalJSON(seed)) invalid();
        return old;
      }
      this.save(intent, true); return structuredClone(intent);
    });
  }
  read(key: string): TeamVisualDecisionIntent | undefined {
    teamIdentifier(key);
    const row = this.db.prepare("SELECT raw,raw_sha256 FROM team_visual_decision_intents WHERE scope_key=? AND idempotency_key=?").get(this.scope, key);
    return row ? this.decode(row) : undefined;
  }
  recent(candidateId: string): TeamVisualDecisionIntent[] {
    if (!hex(candidateId, 32)) invalid();
    return this.db.prepare("SELECT raw,raw_sha256 FROM team_visual_decision_intents WHERE scope_key=? AND candidate_id=? ORDER BY rowid DESC LIMIT 50")
      .all(this.scope, candidateId).map(row => this.decode(row));
  }
  claimSend(key: string): boolean {
    return sqliteTransaction(this.db, () => {
      const value = this.read(key); if (!value || value.state !== "prepared") return false;
      value.state = "sent"; this.save(value); return true;
    });
  }
  record(key: string, responseRaw: string): void {
    if (!responseRaw || Buffer.byteLength(responseRaw) > 65536) invalid();
    const response = parseTeamJSON(responseRaw) as any;
    sqliteTransaction(this.db, () => {
      const value = this.read(key);
      if (!value || value.state === "prepared" || response.request_raw_sha256 !== value.requestSHA256) invalid();
      // Lookup may return a newer effective projection, never another original record.
      if (value!.responseRaw) {
        const old = parseTeamJSON(value!.responseRaw) as any;
        for (const field of ["decision_id", "scope_id", "candidate_id", "recorded_version", "decision", "created_at_ms", "request_raw_sha256", "state_ids", "requirement_ids"])
          if (canonicalJSON(response[field]) !== canonicalJSON(old[field])) invalid();
        if (response.current_scope_version < old.current_scope_version
          || (response.current_scope_version === old.current_scope_version
            && canonicalJSON(response.effective_states) !== canonicalJSON(old.effective_states))) invalid();
      }
      value!.state = "recorded"; value!.responseRaw = responseRaw; this.save(value!);
    });
  }
  private decode(row: Record<string, unknown>): TeamVisualDecisionIntent {
    if (typeof row.raw !== "string" || teamBytesDigest(row.raw) !== row.raw_sha256) invalid();
    const result = parseTeamJSON(row.raw as string) as TeamVisualDecisionIntent;
    if (result.projectId !== this.projectId || teamBytesDigest(result.requestRaw) !== result.requestSHA256) invalid();
    return result;
  }
  private save(value: TeamVisualDecisionIntent, insert = false): void {
    const raw = canonicalJSON(value), hash = teamBytesDigest(raw);
    if (insert) this.db.prepare("INSERT INTO team_visual_decision_intents VALUES(?,?,?,?,?,?,?)")
      .run(this.scope, value.idempotencyKey, value.eventId, value.candidateId, value.state, raw, hash);
    else this.db.prepare("UPDATE team_visual_decision_intents SET state=?,raw=?,raw_sha256=? WHERE scope_key=? AND idempotency_key=?")
      .run(value.state, raw, hash, this.scope, value.idempotencyKey);
  }
}
