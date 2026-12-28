import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import type { TeamVisualDesignCandidate, TeamVisualDesignCandidateSource } from "./team-visual-design-candidate-client";
import { parseVisualCandidateDraft } from "./team-visual-candidate-draft";

export interface VisualRegistrationScope {
  accountScope: string; authGeneration: string; physicalWorkspaceId: string; workspaceId: string;
  workspaceEpoch: string; projectKey: string; clientInstanceId: string; sessionId: string;
}
export interface VisualRegistrationIntent {
  key: string; source: TeamVisualDesignCandidateSource; draftRaw: string; registryEntryRaw: string;
  manifestRaw: string; candidate?: TeamVisualDesignCandidate;
}
export type VisualRegistrationStatus = "waiting_sources" | "registration_pending" | "registered" | "invalid_draft_v1"
  | "registration_precondition_failed" | "authorization_required" | "registration_outcome_unknown" | "registration_failed"
  | "source_read_failed" | "source_validation_failed";
export interface VisualRegistrationIssue {
  status: VisualRegistrationStatus; stage: "context" | "documents" | "images" | "register" | "reconcile" | "sources" | "source_validation";
  code: string; httpStatus?: number;
}
export function visualRegistrationIssueText(issue: VisualRegistrationIssue): string {
  if (issue.code === "team_visual_registration_replay_exhausted")
    return "登记发送尝试已达上限，已停止自动登记。原请求已保留；请核查服务端登记记录，必要时提交经修正的新草稿版本。";
  const labels: Partial<Record<VisualRegistrationStatus, string>> = {
    waiting_sources: "设计素材或来源回执不完整", registration_precondition_failed: "设计登记的任务、岗位或上下文条件不匹配",
    authorization_required: "设计登记的账号权限或通道授权不可用", registration_outcome_unknown: "设计登记结果未知，保留原请求等待核对",
    source_read_failed: "设计候选已登记，来源读取暂不可用", source_validation_failed: "设计候选已登记，来源校验未通过",
    registration_failed: "设计登记请求未通过校验", invalid_draft_v1: "设计草稿格式不符合要求",
  };
  return (labels[issue.status] ?? "设计登记状态待核对") + "（" + issue.code + "）";
}
const fail = (): never => { throw Error("team_visual_registration_journal_conflict"); };

/** Non-secret proposal outbox. Exact bytes precede the first registration RPC;
 * an unknown reply is read back first; at most one identical idempotent replay
 * is allowed. No replay creates approval or executes a model/tool. */
export class TeamVisualCandidateJournal {
  private readonly scopeKey: string;
  readonly scope: Readonly<VisualRegistrationScope>;
  constructor(private readonly db: TeamSqliteDatabase, scope: VisualRegistrationScope) {
    if (Object.values(scope).some(v => typeof v !== "string" || !v || v.length > 512)) fail();
    this.scope = Object.freeze({ ...scope });
    this.scopeKey = teamBytesDigest(canonicalJSON(scope));
    db.exec(`CREATE TABLE IF NOT EXISTS team_visual_registration_intents(
      scope_key TEXT NOT NULL,intent_key TEXT NOT NULL,run_id TEXT NOT NULL,body TEXT NOT NULL,body_sha TEXT NOT NULL,
      response TEXT,PRIMARY KEY(scope_key,intent_key));
      CREATE TABLE IF NOT EXISTS team_visual_registration_observations(
      scope_key TEXT NOT NULL,observation_key TEXT NOT NULL,status TEXT NOT NULL,PRIMARY KEY(scope_key,observation_key));
      CREATE TABLE IF NOT EXISTS team_visual_registration_delivery(
      scope_key TEXT NOT NULL,intent_key TEXT NOT NULL,sends INTEGER NOT NULL,next_lookup_at INTEGER NOT NULL,
      PRIMARY KEY(scope_key,intent_key));
      CREATE TABLE IF NOT EXISTS team_visual_registration_issues(
      scope_key TEXT NOT NULL,observation_key TEXT NOT NULL,run_id TEXT NOT NULL,issue_key TEXT NOT NULL,
      detail TEXT NOT NULL,first_seen INTEGER NOT NULL,last_seen INTEGER NOT NULL,occurrences INTEGER NOT NULL,
      PRIMARY KEY(scope_key,observation_key,issue_key));`);
  }
  key(runId: string, baseline: string, revision: number): string { return teamBytesDigest(canonicalJSON([runId, baseline, revision])); }
  get(key: string): VisualRegistrationIntent | undefined {
    const row = this.db.prepare("SELECT * FROM team_visual_registration_intents WHERE scope_key=? AND intent_key=?").get(this.scopeKey, key);
    if (!row) return undefined;
    if (typeof row.body !== "string" || teamBytesDigest(row.body) !== row.body_sha) fail();
    const intent = parseTeamJSON(row.body as string) as unknown as VisualRegistrationIntent;
    const draft = parseVisualCandidateDraft(intent.draftRaw), manifest = parseTeamJSON(intent.manifestRaw) as Record<string, any>;
    if (intent.key !== key || intent.source.runId !== row.run_id || intent.source.clientInstanceId !== this.scope.clientInstanceId
      || intent.source.workspaceId !== this.scope.workspaceId || intent.source.workspaceEpoch !== this.scope.workspaceEpoch || intent.source.sessionId !== this.scope.sessionId
      || key !== this.key(intent.source.runId, draft.baseline_id, draft.revision) || manifest.schema !== "team-visual-design-manifest/v1"
      || canonicalJSON({ ...draft, schema: manifest.schema, scope: manifest.scope, input_snapshot_id: intent.source.inputSnapshotId,
        goal_anchor_digest: intent.source.goalAnchorDigest }) !== canonicalJSON(manifest)) fail();
    if (row.response !== null) intent.candidate = parseTeamJSON(String(row.response)) as unknown as TeamVisualDesignCandidate;
    return intent;
  }
  prepare(intent: Omit<VisualRegistrationIntent, "candidate">): VisualRegistrationIntent {
    const body = canonicalJSON(intent);
    if (Buffer.byteLength(body) > 256 * 1024 || Buffer.byteLength(intent.manifestRaw) > 65536) fail();
    return sqliteTransaction(this.db, () => {
      const prior = this.get(intent.key);
      if (prior) {
        const { candidate: _candidate, ...original } = prior;
        if (canonicalJSON(original) !== body) fail();
        return prior;
      }
      this.db.prepare("INSERT INTO team_visual_registration_intents VALUES(?,?,?,?,?,NULL)")
        .run(this.scopeKey, intent.key, intent.source.runId, body, teamBytesDigest(body));
      this.db.prepare("INSERT INTO team_visual_registration_delivery VALUES(?,?,0,0)").run(this.scopeKey, intent.key);
      return this.get(intent.key)!;
    });
  }
  acknowledge(key: string, candidate: TeamVisualDesignCandidate): void {
    sqliteTransaction(this.db, () => {
      const original = this.get(key); if (!original || candidate.manifest_raw !== original.manifestRaw) fail();
      const raw = canonicalJSON(candidate);
      if (original!.candidate && canonicalJSON(original!.candidate) !== raw) fail();
      this.db.prepare("UPDATE team_visual_registration_intents SET response=? WHERE scope_key=? AND intent_key=? AND response IS NULL")
        .run(raw, this.scopeKey, key);
    });
  }
  pending(runId: string): VisualRegistrationIntent[] {
    return this.db.prepare("SELECT intent_key FROM team_visual_registration_intents WHERE scope_key=? AND run_id=? AND response IS NULL ORDER BY rowid LIMIT 32")
      .all(this.scopeKey, runId).map(r => this.get(String(r.intent_key))!);
  }
  note(key: string, status: VisualRegistrationStatus): void {
    this.db.prepare("INSERT INTO team_visual_registration_observations VALUES(?,?,?) ON CONFLICT(scope_key,observation_key) DO UPDATE SET status=excluded.status")
      .run(this.scopeKey, key, status);
  }
  issue(key: string, runId: string, issue: VisualRegistrationIssue): void {
    if (!/^[a-z][a-z0-9_]{0,127}$/.test(issue.code)
      || issue.httpStatus !== undefined && (!Number.isInteger(issue.httpStatus) || issue.httpStatus < 100 || issue.httpStatus > 599)) fail();
    const safe: VisualRegistrationIssue = { status: issue.status, stage: issue.stage, code: issue.code,
      ...(issue.httpStatus === undefined ? {} : { httpStatus: issue.httpStatus }) };
    const raw = canonicalJSON(safe), digest = teamBytesDigest(raw), now = Date.now();
    sqliteTransaction(this.db, () => {
      this.note(key, issue.status);
      this.db.prepare(`INSERT INTO team_visual_registration_issues VALUES(?,?,?,?,?,?,?,1)
        ON CONFLICT(scope_key,observation_key,issue_key) DO UPDATE SET last_seen=excluded.last_seen,occurrences=occurrences+1`)
        .run(this.scopeKey, key, runId, digest, raw, now, now);
    });
  }
  issues(runId: string): VisualRegistrationIssue[] {
    return this.db.prepare(`SELECT i.detail FROM team_visual_registration_issues i
      JOIN team_visual_registration_observations o ON o.scope_key=i.scope_key AND o.observation_key=i.observation_key
      WHERE i.scope_key=? AND i.run_id=? AND o.status NOT IN ('registered','registration_pending')
      AND json_extract(i.detail,'$.status')=o.status ORDER BY i.last_seen DESC LIMIT 32`)
      .all(this.scopeKey, runId).map(row => parseTeamJSON(String(row.detail)) as unknown as VisualRegistrationIssue);
  }
  sendAttempts(key: string): number {
    const row = this.db.prepare("SELECT sends FROM team_visual_registration_delivery WHERE scope_key=? AND intent_key=?").get(this.scopeKey, key);
    if (row) return Number(row.sends);
    // Old outboxes had no send counter. A pending RPC may already have arrived.
    return this.get(key) ? 1 : 0;
  }
  claimSend(key: string): boolean {
    return sqliteTransaction(this.db, () => {
      const sends = this.sendAttempts(key);
      if (sends >= 2) return false;
      this.db.prepare(`INSERT INTO team_visual_registration_delivery VALUES(?,?,?,0)
        ON CONFLICT(scope_key,intent_key) DO UPDATE SET sends=excluded.sends`)
        .run(this.scopeKey, key, sends + 1);
      this.note(key, "registration_pending");
      return true;
    });
  }
  claimLookup(key: string): boolean {
    return sqliteTransaction(this.db, () => {
      const now = Date.now();
      const row = this.db.prepare("SELECT next_lookup_at FROM team_visual_registration_delivery WHERE scope_key=? AND intent_key=?").get(this.scopeKey, key);
      if (row && Number(row.next_lookup_at) > now) return false;
      this.db.prepare(`INSERT INTO team_visual_registration_delivery VALUES(?,?,?,?)
        ON CONFLICT(scope_key,intent_key) DO UPDATE SET next_lookup_at=excluded.next_lookup_at`)
        .run(this.scopeKey, key, this.sendAttempts(key), now + 30000);
      return true;
    });
  }
  status(key: string): string | undefined {
    return this.db.prepare("SELECT status FROM team_visual_registration_observations WHERE scope_key=? AND observation_key=?").get(this.scopeKey, key)?.status as string | undefined;
  }
  intents(runId: string): VisualRegistrationIntent[] {
    return this.db.prepare("SELECT intent_key FROM team_visual_registration_intents WHERE scope_key=? AND run_id=? ORDER BY rowid LIMIT 32")
      .all(this.scopeKey, runId).map(r => this.get(String(r.intent_key))!);
  }
  recoverable(runId: string): VisualRegistrationIntent[] {
    return this.db.prepare(`SELECT i.intent_key FROM team_visual_registration_intents i
      LEFT JOIN team_visual_registration_observations o ON o.scope_key=i.scope_key AND o.observation_key=i.intent_key
      WHERE i.scope_key=? AND i.run_id=? AND (o.status IS NULL OR o.status NOT IN ('registered','authorization_required','registration_precondition_failed','registration_failed'))
      ORDER BY i.rowid LIMIT 32`)
      .all(this.scopeKey, runId).map(r => this.get(String(r.intent_key))!);
  }
}
