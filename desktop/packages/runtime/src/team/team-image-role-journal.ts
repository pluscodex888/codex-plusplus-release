import { randomUUID } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import type { TeamProtectedGrantBinding, TeamProtectedGrantReference } from "./team-protected-grant";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";

export interface TeamImageScope {
  accountScope: string; workspaceId: string; workspaceEpoch: string; physicalWorkspaceId: string;
  projectKey: string; clientInstanceId: string;
}
export interface TeamImageSeed {
  runId: string; taskId: string; runVersion: number; workerEpoch: number; threadId: string;
  bundleRaw: string; historyRaw: string; requestRaw: string;
}
export interface TeamImageAttempt {
  id: string; scope: TeamImageScope; seed: TeamImageSeed; state: "prepared" | "sent" | "response" | "reported";
  grant?: { reference: TeamProtectedGrantReference; binding: TeamProtectedGrantBinding };
}
export interface TeamImageFileFact {
  artifactId: string; commitId: string; path: string; sha256: string; sizeBytes: number; mimeType: string;
}
export const TEAM_IMAGE_RESPONSE_BYTE_BUDGET = 90 * 1024 * 1024;

/** A paid image request is independent of a native Responses turn. No synthetic
 * native thread, process exit or Responses completion is recorded here. */
export class TeamImageRoleJournal {
  private readonly scopeKey: string;
  constructor(private readonly db: TeamSqliteDatabase, readonly scope: TeamImageScope) {
    for (const value of Object.values(scope)) teamIdentifier(value);
    this.scopeKey = teamBytesDigest(canonicalJSON(scope));
    db.exec(`CREATE TABLE IF NOT EXISTS team_image_role_attempts (
      id TEXT PRIMARY KEY, scope_key TEXT NOT NULL, slot TEXT NOT NULL UNIQUE, state TEXT NOT NULL, state_json TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_image_role_facts (
        attempt_id TEXT NOT NULL, fact_key TEXT NOT NULL, raw TEXT NOT NULL, digest TEXT NOT NULL, PRIMARY KEY(attempt_id,fact_key));`);
  }
  begin(seed: TeamImageSeed): { fresh: boolean; attempt: TeamImageAttempt } {
    [seed.runId, seed.taskId, seed.threadId].forEach(teamIdentifier);
    for (const value of [seed.runVersion, seed.workerEpoch]) if (!Number.isSafeInteger(value) || value < 0) fail("seed_invalid");
    for (const raw of [seed.bundleRaw, seed.historyRaw, seed.requestRaw]) bounded(raw, TEAM_HISTORY_BYTE_BUDGET);
    if (!Array.isArray(parseTeamJSON(seed.historyRaw))) fail("seed_invalid");
    const slot = teamBytesDigest(canonicalJSON([this.scopeKey, seed.runId, seed.taskId]));
    return sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT * FROM team_image_role_attempts WHERE slot=?").get(slot);
      if (row) {
        const attempt = this.decode(row);
        if (canonicalJSON(attempt.seed) !== canonicalJSON(seed)) fail("seed_changed");
        return { fresh: false, attempt };
      }
      const attempt: TeamImageAttempt = { id: randomUUID(), scope: this.scope, seed: structuredClone(seed), state: "prepared" };
      this.db.prepare("INSERT INTO team_image_role_attempts VALUES(?,?,?,?,?)").run(attempt.id, this.scopeKey, slot, attempt.state, JSON.stringify(attempt));
      return { fresh: true, attempt };
    });
  }
  read(id: string): TeamImageAttempt {
    const row = this.db.prepare("SELECT * FROM team_image_role_attempts WHERE id=?").get(teamIdentifier(id));
    if (!row) fail("missing"); return this.decode(row!);
  }
  pending(runId: string): TeamImageAttempt[] {
    teamIdentifier(runId);
    return this.db.prepare("SELECT * FROM team_image_role_attempts WHERE scope_key=? ORDER BY rowid").all(this.scopeKey)
      .map(row => this.decode(row)).filter(a => a.seed.runId === runId && a.state !== "reported");
  }
  attachGrant(id: string, grant: NonNullable<TeamImageAttempt["grant"]>): void {
    this.change(id, a => {
      const b = grant.binding;
      for (const key of Object.keys(this.scope) as (keyof TeamImageScope)[]) if (b[key] !== this.scope[key]) fail("scope_changed");
      if (b.role !== "art" || b.runId !== a.seed.runId || b.taskId !== a.seed.taskId || b.runVersion !== a.seed.runVersion
        || b.workerEpoch !== a.seed.workerEpoch || b.threadGeneration !== a.id || b.allowedTools.length
        || grant.reference.bindingDigest !== teamBytesDigest(canonicalJSON(b))) fail("grant_invalid");
      if (a.grant && canonicalJSON(a.grant) !== canonicalJSON(grant)) fail("grant_changed");
      if (!a.grant && a.state !== "prepared") fail("grant_invalid");
      a.grant = structuredClone(grant);
    });
  }
  /** Only the caller winning this durable claim may send. Reopen cannot mint
   * another request even when the prior network result is completely unknown. */
  claimSend(id: string): boolean {
    let claimed = false;
    this.change(id, a => { if (a.state === "prepared" && a.grant) { a.state = "sent"; claimed = true; } });
    return claimed;
  }
  response(id: string, stepId: string, raw: string): void {
    if (!/^[a-f0-9]{32}$/.test(stepId)) fail("step_invalid");
    bounded(raw, TEAM_IMAGE_RESPONSE_BYTE_BUDGET);
    this.change(id, a => {
      if (!["sent", "response"].includes(a.state)) fail("response_invalid");
      this.putFact(id, "response", JSON.stringify({ stepId, raw })); a.state = "response";
    });
  }
  fact(id: string, key: string, raw: string): void {
    this.read(id); teamIdentifier(key); bounded(raw, TEAM_IMAGE_RESPONSE_BYTE_BUDGET * 2);
    sqliteTransaction(this.db, () => this.putFact(id, key, raw));
  }
  get(id: string, key: string): string | undefined {
    this.read(id); teamIdentifier(key);
    const row = this.db.prepare("SELECT raw,digest FROM team_image_role_facts WHERE attempt_id=? AND fact_key=?").get(id, key);
    if (!row) return undefined;
    if (typeof row.raw !== "string" || teamBytesDigest(row.raw) !== row.digest) fail("fact_changed");
    return row.raw;
  }
  reportAcknowledged(id: string, receipt: string): void {
    bounded(receipt, TEAM_HISTORY_BYTE_BUDGET);
    if ((parseTeamJSON(receipt) as Record<string, unknown>)?.success !== true) fail("report_unconfirmed");
    this.change(id, a => {
      if (!["response", "reported"].includes(a.state) || !this.get(id, "report")) fail("report_unconfirmed");
      this.putFact(id, "report-ack", receipt); a.state = "reported";
    });
  }
  assertReported(id: string): void {
    const a = this.read(id), response = this.get(id, "response"), report = this.get(id, "report"), ack = this.get(id, "report-ack");
    if (a.state !== "reported" || !a.grant || !response || !report || !ack) fail("report_unconfirmed");
    const terminal = parseTeamJSON(response) as Record<string, unknown>, result = parseTeamJSON(report) as Record<string, any>;
    if (result.modelStepId !== terminal.stepId || result.result?.task_id !== a.seed.taskId || result.result?.role_key !== "art"
      || (parseTeamJSON(ack) as Record<string, unknown>)?.success !== true || typeof result.historyRaw !== "string"
      || !Array.isArray(parseTeamJSON(result.historyRaw))) fail("report_unconfirmed");
  }
  private decode(row: Record<string, unknown>): TeamImageAttempt {
    const a = parseTeamJSON(String(row.state_json)) as unknown as TeamImageAttempt;
    if (row.scope_key !== this.scopeKey || canonicalJSON(a.scope) !== canonicalJSON(this.scope)
      || row.id !== a.id || row.state !== a.state || !["prepared", "sent", "response", "reported"].includes(a.state)) fail("scope_changed");
    return a;
  }
  private change(id: string, change: (a: TeamImageAttempt) => void): void {
    sqliteTransaction(this.db, () => {
      const a = this.read(id); change(a);
      this.db.prepare("UPDATE team_image_role_attempts SET state=?,state_json=? WHERE id=? AND scope_key=?")
        .run(a.state, JSON.stringify(a), id, this.scopeKey);
    });
  }
  private putFact(id: string, key: string, raw: string): void {
    const prior = this.get(id, key);
    if (prior !== undefined) { if (prior !== raw) fail("fact_changed"); return; }
    this.db.prepare("INSERT INTO team_image_role_facts VALUES(?,?,?,?)").run(id, key, raw, teamBytesDigest(raw));
  }
}
function bounded(raw: string, limit: number): void {
  if (typeof raw !== "string" || Buffer.byteLength(raw) > limit) fail("bytes_exceeded"); parseTeamJSON(raw);
}
function fail(code: string): never { throw new Error("team_image_" + code); }
