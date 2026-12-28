import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import type { TeamPublicRunSourceSeed } from "./team-context-store";

export interface TeamEvaluationInput {
  idempotency_key: string;
  project_definition: string;
  acceptance_criteria: string[];
  models: string[];
  weights: { quality: number; cost: number; time: number };
}

function invalid(): never { throw Error("team_evaluation_start_conflict"); }
const object = (v: unknown): Record<string, unknown> => v && typeof v === "object" && !Array.isArray(v) ? v as Record<string, unknown> : invalid();
const text = (v: unknown, n: number): v is string => typeof v === "string" && !!v.trim() && Buffer.byteLength(v) <= n && !v.includes("\0");

function definitionRaw(input: TeamEvaluationInput): string {
  const v = object(input), w = object(v.weights);
  if (Object.keys(v).sort().join() !== "acceptance_criteria,idempotency_key,models,project_definition,weights"
    || Object.keys(w).sort().join() !== "cost,quality,time" || !text(v.idempotency_key,128) || !text(v.project_definition,32768)
    || !Array.isArray(v.acceptance_criteria) || v.acceptance_criteria.length < 1 || v.acceptance_criteria.length > 64
    || !v.acceptance_criteria.every(x => text(x,2048)) || new Set(v.acceptance_criteria).size !== v.acceptance_criteria.length
    || !Array.isArray(v.models) || v.models.length < 1 || v.models.length > 5 || new Set(v.models).size !== v.models.length
    || !v.models.every(x => text(x,128) && x === x.trim() && !/[\x00-\x1f\x7f]/.test(x))
    || ![w.quality,w.cost,w.time].every(x => Number.isInteger(x) && Number(x) >= 0 && Number(x) <= 100)
    || Number(w.quality) <= 0 || Number(w.cost) <= 0 || Number(w.quality)+Number(w.cost)+Number(w.time) !== 100
    || Number(w.quality) < Number(w.time) || Number(w.cost) < Number(w.time)) invalid();
  return canonicalJSON(input);
}

/** Scoped to the existing account/workspace database; never owns an executor. */
export class TeamEvaluationStartJournal {
  private readonly key: string;
  private readonly identity: string;
  constructor(private readonly db: TeamSqliteDatabase, private readonly seed: () => TeamPublicRunSourceSeed) {
    const source = seed();
    this.key = source.identity.clientTurnId;
    this.identity = teamBytesDigest(canonicalJSON(source.identity));
  }
  prepare(input?: TeamEvaluationInput): boolean {
    const exists = this.db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_evaluation_starts'").get();
    if (!exists && input === undefined) return false;
    this.db.exec(`CREATE TABLE IF NOT EXISTS team_evaluation_starts(
      client_turn_id TEXT PRIMARY KEY, identity_sha TEXT NOT NULL, definition_raw TEXT NOT NULL,
      definition_sha TEXT NOT NULL, start_raw TEXT, start_sha TEXT, receipt_raw TEXT, receipt_sha TEXT)`);
    return sqliteTransaction(this.db, () => {
      const row = this.read();
      if (row) {
        if (input !== undefined && definitionRaw(input) !== row.definition_raw) invalid();
        return true;
      }
      if (input === undefined) return false;
      const source = this.seed();
      if (source.startBodyRaw !== undefined || source.runId) invalid();
      const raw = definitionRaw(input);
      this.db.prepare("INSERT INTO team_evaluation_starts(client_turn_id,identity_sha,definition_raw,definition_sha) VALUES(?,?,?,?)")
        .run(this.key,this.identity,raw,teamBytesDigest(raw));
      return true;
    });
  }
  private read() {
    const row = this.db.prepare("SELECT * FROM team_evaluation_starts WHERE client_turn_id=?").get(this.key);
    if (!row) return;
    if (row.identity_sha !== this.identity || teamBytesDigest(String(row.definition_raw)) !== row.definition_sha
      || definitionRaw(parseTeamJSON(String(row.definition_raw)) as unknown as TeamEvaluationInput) !== row.definition_raw) invalid();
    for (const name of ["start", "receipt"]) {
      if ((row[name+"_raw"] == null) !== (row[name+"_sha"] == null)
        || row[name+"_raw"] != null && teamBytesDigest(String(row[name+"_raw"])) !== row[name+"_sha"]) invalid();
    }
    return row;
  }
  start(raw: string): Uint8Array {
    return sqliteTransaction(this.db, () => {
      const row = this.read();
      if (!row || this.seed().startBodyRaw !== raw) invalid();
      const wrapper = canonicalJSON({ start: parseTeamJSON(raw), evaluation: parseTeamJSON(String(row.definition_raw)) });
      if (row.start_raw != null && row.start_raw !== wrapper) invalid();
      if (row.start_raw == null) this.db.prepare("UPDATE team_evaluation_starts SET start_raw=?,start_sha=? WHERE client_turn_id=?")
        .run(wrapper,teamBytesDigest(wrapper),this.key);
      return Buffer.from(wrapper);
    });
  }
  /** A lost start response is recoverable only before any accepted local run. */
  pendingStart(): boolean {
    const row = this.read(), source = this.seed();
    if (!row?.start_raw || source.runId || !source.startBodyRaw) return false;
    const wrapper = object(parseTeamJSON(String(row.start_raw)));
    return canonicalJSON(wrapper.start) === canonicalJSON(parseTeamJSON(source.startBodyRaw))
      && canonicalJSON(wrapper.evaluation) === row.definition_raw;
  }
  accept(data: Record<string, unknown>): Record<string, unknown> {
    return sqliteTransaction(this.db, () => {
      const row = this.read(), run = object(data.run), view = object(data.evaluation);
      if (!row?.start_raw || !/^[a-f0-9]{32}$/.test(String(run.run_id)) || run.amendment === true
        || !text(view.content,1024*1024) || teamBytesDigest(view.content) !== view.sha256
        || !/^[a-f0-9]{32}$/.test(String(view.id)) || !/^[a-f0-9]{32}$/.test(String(view.document_version_id))) invalid();
      const plan = object(parseTeamJSON(String(view.content))), source = this.seed();
      const frozen = object(parseTeamJSON(String(row.start_raw))), start = object(frozen.start);
      if (plan.schema !== "team-evaluation-plan/v1" || plan.project_id !== source.initialContext?.receipt.project_id
        || canonicalJSON(plan.input) !== canonicalJSON({ ...object(frozen.evaluation), run_id: run.run_id })
        || !Number.isSafeInteger(plan.max_model_steps) || Number(plan.max_model_steps) < 1 || Number(plan.max_model_steps) > Number(start.max_model_steps)
        || !Number.isSafeInteger(plan.max_cost_quota) || Number(plan.max_cost_quota) < 1 || Number(plan.max_cost_quota) > Number(start.max_cost_quota)) invalid();
      // Archive status may advance later; immutable plan identity cannot change.
      const raw = canonicalJSON({ run_id: run.run_id, id: view.id, sha256: view.sha256, content: view.content, document_version_id: view.document_version_id });
      if (row.receipt_raw != null && row.receipt_raw !== raw) invalid();
      if (row.receipt_raw == null) this.db.prepare("UPDATE team_evaluation_starts SET receipt_raw=?,receipt_sha=? WHERE client_turn_id=?")
        .run(raw,teamBytesDigest(raw),this.key);
      return run;
    });
  }
}
