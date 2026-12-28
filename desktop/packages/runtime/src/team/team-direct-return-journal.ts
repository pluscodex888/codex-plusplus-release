import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamDigest, teamIdentifier, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import type { TeamWorkspaceRegistration, TeamPublicRunSourceScope } from "./team-context-store";
import type { TeamDirectModeBoundaryInput } from "./team-direct-mode-boundary-host-adapter";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";

export interface TeamDirectReturnSeed {
  version: 1; scope: TeamPublicRunSourceScope; transitionId: string; historyImportId: string;
  targetModel: string; sourceDigest: string; sourceTurnIds: string[];
  nativeBaselineRaw: string; historyRaw: string;
}
export interface TeamDirectReturnCheckpoint {
  seed: TeamDirectReturnSeed; boundary?: TeamDirectModeBoundaryInput; state: "prepared" | "committed";
}
export interface TeamDirectReturnLease {
  version: 1; executionId: string; scope: TeamPublicRunSourceScope; phase: "admitted" | "observed";
  sourceDigest?: string; observedHistoryDigest?: string;
}

/** Frozen bytes precede the first network call. A retry can reuse the original
 * context and import identity even after the process and workspace lease close. */
export class TeamDirectReturnJournal {
  constructor(private readonly db: TeamSqliteDatabase, private readonly registration: TeamWorkspaceRegistration, initialize = true) {
    if (initialize) db.exec(`CREATE TABLE IF NOT EXISTS team_direct_return_checkpoints(
      transition_id TEXT PRIMARY KEY,thread_id TEXT NOT NULL,seed_json TEXT NOT NULL,seed_digest TEXT NOT NULL,
      boundary_json TEXT,boundary_digest TEXT,state TEXT NOT NULL CHECK(state IN ('prepared','committed')));
      CREATE UNIQUE INDEX IF NOT EXISTS team_direct_return_pending_thread ON team_direct_return_checkpoints(thread_id) WHERE state='prepared';
      CREATE TABLE IF NOT EXISTS team_direct_return_leases(thread_id TEXT PRIMARY KEY,lease_json TEXT NOT NULL,lease_digest TEXT NOT NULL);`);
  }
  /** Written under the OS controller lease BEFORE acquiring the logical lock.
   * It closes the crash window before readTarget/the first await, without
   * granting permission to replay any later native or network claim. */
  admitLease(value: TeamDirectReturnLease): void {
    this.validateLease(value);
    if (value.phase !== "admitted") throw new Error("team_return_checkpoint_corrupt");
    const pending = this.pending(value.scope.threadId);
    if (pending && pending.seed.transitionId !== value.executionId) throw new Error("team_return_checkpoint_pending");
    this.writeLease(value);
  }
  /** Update the same tiny lease record after proving a deduplicated direct
   * send needs no team mutation. Never stores another full history copy. */
  observeNoop(value: Omit<TeamDirectReturnLease, "phase">): void {
    const observed: TeamDirectReturnLease = { ...value, phase: "observed" };
    this.validateLease(observed);
    if (this.pending(value.scope.threadId)) throw new Error("team_return_checkpoint_pending");
    const current = this.lease(value.scope.threadId);
    if (!current || current.executionId !== value.executionId || canonicalJSON(current.scope) !== canonicalJSON(value.scope)) throw new Error("team_return_checkpoint_changed");
    this.writeLease(observed);
  }
  private writeLease(value: TeamDirectReturnLease): void {
    const raw = canonicalJSON(value);
    this.db.prepare("INSERT INTO team_direct_return_leases VALUES(?,?,?) ON CONFLICT(thread_id) DO UPDATE SET lease_json=excluded.lease_json,lease_digest=excluded.lease_digest")
      .run(value.scope.threadId, raw, teamBytesDigest(raw));
  }
  lease(threadId: string): TeamDirectReturnLease | undefined {
    teamIdentifier(threadId);
    if (!this.db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_direct_return_leases'").get()) return undefined;
    const row = this.db.prepare("SELECT * FROM team_direct_return_leases WHERE thread_id=?").get(threadId);
    if (!row) return undefined;
    if (teamBytesDigest(String(row.lease_json)) !== row.lease_digest) throw new Error("team_return_checkpoint_corrupt");
    const value = parseTeamJSON(String(row.lease_json)) as unknown as TeamDirectReturnLease;
    this.validateLease(value); if (value.scope.threadId !== threadId) throw new Error("team_return_checkpoint_corrupt"); return value;
  }
  pending(threadId: string): TeamDirectReturnCheckpoint | undefined {
    teamIdentifier(threadId);
    if (!this.db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_direct_return_checkpoints'").get()) return undefined;
    const row = this.db.prepare("SELECT transition_id FROM team_direct_return_checkpoints WHERE thread_id=? AND state='prepared'").get(threadId);
    return row ? this.read(String(row.transition_id)) : undefined;
  }
  latest(threadId: string): TeamDirectReturnCheckpoint | undefined {
    teamIdentifier(threadId);
    if (!this.db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_direct_return_checkpoints'").get()) return undefined;
    const row = this.db.prepare("SELECT transition_id FROM team_direct_return_checkpoints WHERE thread_id=? ORDER BY rowid DESC LIMIT 1").get(threadId);
    return row ? this.read(String(row.transition_id)) : undefined;
  }
  read(transitionId: string): TeamDirectReturnCheckpoint | undefined {
    const row = this.db.prepare("SELECT * FROM team_direct_return_checkpoints WHERE transition_id=?").get(teamIdentifier(transitionId));
    if (!row) return undefined;
    if (teamBytesDigest(String(row.seed_json)) !== row.seed_digest) throw new Error("team_return_checkpoint_corrupt");
    const seed = parseTeamJSON(String(row.seed_json)) as unknown as TeamDirectReturnSeed;
    this.validate(seed);
    if (seed.transitionId !== transitionId || seed.scope.threadId !== row.thread_id || !["prepared", "committed"].includes(String(row.state))) throw new Error("team_return_checkpoint_corrupt");
    let boundary: TeamDirectModeBoundaryInput | undefined;
    if (row.boundary_json !== null) {
      if (teamBytesDigest(String(row.boundary_json)) !== row.boundary_digest) throw new Error("team_return_checkpoint_corrupt");
      boundary = parseTeamJSON(String(row.boundary_json)) as unknown as TeamDirectModeBoundaryInput;
      this.validateBoundary(seed, boundary);
    }
    if (row.state === "committed") {
      if (!boundary) throw new Error("team_return_checkpoint_corrupt");
      const mode = this.db.prepare("SELECT state,history_digest FROM team_mode_transition_intents WHERE transition_id=?").get(transitionId);
      const history = this.db.prepare("SELECT state,source_history_digest,server_cache_confirmed FROM team_history_import_intents WHERE import_id=?").get(seed.historyImportId);
      if (mode?.state !== "committed" || history?.state !== "committed" || history.server_cache_confirmed !== 1
        || mode.history_digest !== teamBytesDigest(boundary.historyRaw) || history.source_history_digest !== mode.history_digest) throw new Error("team_return_checkpoint_corrupt");
    }
    return { seed, boundary, state: row.state as TeamDirectReturnCheckpoint["state"] };
  }
  freeze(seed: TeamDirectReturnSeed): TeamDirectReturnCheckpoint {
    this.validate(seed); const raw = canonicalJSON(seed);
    return sqliteTransaction(this.db, () => {
      const prior = this.read(seed.transitionId);
      if (prior) { if (canonicalJSON(prior.seed) !== raw) throw new Error("team_return_checkpoint_changed"); return prior; }
      if (this.pending(seed.scope.threadId)) throw new Error("team_return_checkpoint_pending");
      this.db.prepare("INSERT INTO team_direct_return_checkpoints VALUES(?,?,?,?,NULL,NULL,'prepared')")
        .run(seed.transitionId, seed.scope.threadId, raw, teamBytesDigest(raw));
      return this.read(seed.transitionId)!;
    });
  }
  bindBoundary(transitionId: string, boundary: TeamDirectModeBoundaryInput): TeamDirectReturnCheckpoint {
    return sqliteTransaction(this.db, () => {
      const prior = this.read(transitionId); if (!prior) throw new Error("team_return_checkpoint_missing");
      this.validateBoundary(prior.seed, boundary); const raw = canonicalJSON(boundary);
      if (prior.boundary) { if (canonicalJSON(prior.boundary) !== raw) throw new Error("team_return_checkpoint_changed"); return prior; }
      this.db.prepare("UPDATE team_direct_return_checkpoints SET boundary_json=?,boundary_digest=? WHERE transition_id=?")
        .run(raw, teamBytesDigest(raw), transitionId);
      return this.read(transitionId)!;
    });
  }
  commit(transitionId: string): void {
    sqliteTransaction(this.db, () => {
      const prior = this.read(transitionId); if (!prior?.boundary) throw new Error("team_return_checkpoint_missing");
      this.db.prepare("UPDATE team_direct_return_checkpoints SET state='committed' WHERE transition_id=?").run(transitionId);
      this.read(transitionId); // Verified native and remote journals must exist before committing.
    });
  }
  private validate(seed: TeamDirectReturnSeed): void {
    const r = this.registration, s = seed?.scope;
    if (seed?.version !== 1 || !s || s.accountScope !== r.accountScope || s.workspaceId !== r.workspaceId || s.workspaceEpoch !== r.workspaceEpoch) throw new Error("team_return_checkpoint_scope_mismatch");
    [s.clientInstanceId, s.threadId, seed.transitionId, seed.historyImportId].forEach(teamIdentifier);
    if (typeof seed.targetModel !== "string" || !seed.targetModel || seed.targetModel !== seed.targetModel.trim()
      || seed.targetModel.length > 256 || /[\u0000-\u001f\u007f]/.test(seed.targetModel) || /^team:/i.test(seed.targetModel)) throw new Error("team_return_target_invalid");
    teamDigest(seed.sourceDigest);
    if (!Array.isArray(seed.sourceTurnIds) || !seed.sourceTurnIds.length || new Set(seed.sourceTurnIds).size !== seed.sourceTurnIds.length) throw new Error("team_return_checkpoint_corrupt");
    seed.sourceTurnIds.forEach(teamIdentifier);
    for (const raw of [seed.nativeBaselineRaw, seed.historyRaw]) {
      if (typeof raw !== "string" || Buffer.byteLength(raw) > TEAM_HISTORY_BYTE_BUDGET || !Array.isArray(parseTeamJSON(raw))) throw new Error("team_return_history_invalid");
    }
  }
  private validateLease(value: TeamDirectReturnLease): void {
    const r = this.registration, s = value?.scope;
    if (value?.version !== 1 || !s || s.accountScope !== r.accountScope || s.workspaceId !== r.workspaceId || s.workspaceEpoch !== r.workspaceEpoch) throw new Error("team_return_checkpoint_scope_mismatch");
    [value.executionId, s.clientInstanceId, s.threadId].forEach(teamIdentifier);
    if (value.phase === "observed") { teamDigest(value.sourceDigest); teamDigest(value.observedHistoryDigest); }
    else if (value.phase !== "admitted" || value.sourceDigest !== undefined || value.observedHistoryDigest !== undefined) throw new Error("team_return_checkpoint_corrupt");
  }
  private validateBoundary(seed: TeamDirectReturnSeed, value: TeamDirectModeBoundaryInput): void {
    if (!value || value.transitionId !== seed.transitionId || value.historyImportId !== seed.historyImportId || value.targetModel !== seed.targetModel
      || value.fromMode !== "team" || value.toMode !== "direct" || value.sessionId !== seed.scope.threadId || value.sourceThreadId !== seed.scope.threadId
      || value.targetThreadId !== seed.scope.threadId || value.clientInstanceId !== seed.scope.clientInstanceId
      || value.targetBaselineDigest !== teamBytesDigest(seed.nativeBaselineRaw)) throw new Error("team_return_checkpoint_changed");
    [value.projectId, value.sourceReceiptId, value.teamId].forEach(teamIdentifier); teamDigest(value.sourceDigest);
    if (typeof value.historyRaw !== "string" || Buffer.byteLength(value.historyRaw) > TEAM_HISTORY_BYTE_BUDGET
      || historyIdentity(value.historyRaw) !== historyIdentity(seed.historyRaw)) throw new Error("team_return_checkpoint_changed");
  }
}

// Wire whitespace/escaping may change in the accepted Go mirror. Numeric
// tokens must not be compared after JavaScript's unsafe-integer rounding.
function historyIdentity(raw: string): string {
  const numbers: Array<[string, string]> = [];
  const value = parseTeamJSON(raw, (path, token) => { if (/^-?[0-9]/.test(token)) numbers.push([JSON.stringify(path), token]); });
  numbers.sort((a, b) => a[0].localeCompare(b[0]));
  return canonicalJSON([value, numbers]);
}
