import { parseTeamJSON } from "./team-context-protocol";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlTransport } from "./team-control-protocol";
import { TeamVisualDesignCandidateHTTPError } from "./team-visual-design-candidate-client";
import type { TeamVisualSourceGuard } from "./team-visual-source-ipc";

// Independent read capability. The seven signed-decision methods stay unchanged.
export const TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD = "team.visual_mobile.decision_directory" as const;
export interface TeamVisualMobileDecisionDirectoryParams {
  expectedRuntimeInstanceId: string; expectedAppServerInstanceId: string; threadId: string;
  projectId: string; afterDecisionId: string;
}
export interface TeamVisualDecisionSummary {
  decision_id: string; scope_id: string; candidate_id: string; recorded_version: number;
  decision: "approve" | "reject" | "revoke"; created_at_ms: number;
}
export interface TeamVisualMobileDecisionDirectoryResult {
  schema: "team-visual-decision-directory/v1"; projectId: string;
  decisions: TeamVisualDecisionSummary[]; nextDecisionId: string;
}
export interface TeamVisualMobileDecisionDirectoryContext {
  transport: TeamControlTransport; signal: AbortSignal; assertCurrent(): void;
}
const UUID = /^[a-f0-9]{8}-[a-f0-9]{4}-[1-8][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/;
const ID = /^[a-f0-9]{32}$/, LABEL = /^[A-Za-z0-9_.:-]{1,128}$/;
function invalid(): never { throw Object.assign(Error("team_visual_decision_directory_invalid"), { code: "INVALID_INPUT" }); }
const matches = (v: unknown, re: RegExp): v is string => typeof v === "string" && !/[\r\n]/.test(v) && re.test(v);
const cursor = (v: unknown): v is string => v === "" || matches(v, ID);
const positive = (v: unknown): v is number => typeof v === "number" && Number.isSafeInteger(v) && v > 0;
function exact(value: unknown, fields: string): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  const ds = Object.getOwnPropertyDescriptors(value), keys = fields.split(",").sort();
  if (Reflect.ownKeys(value).length !== keys.length || Object.keys(ds).sort().join(",") !== keys.join(",")
    || Object.values(ds).some(d => !Object.hasOwn(d, "value"))) invalid();
  return Object.fromEntries(keys.map(k => [k, ds[k].value]));
}
/** Snapshot before the first await: no owner claims, URLs, getters or signing fields. */
export function validateTeamVisualMobileDecisionDirectoryParams(value: unknown): TeamVisualMobileDecisionDirectoryParams {
  const p = exact(value, "expectedRuntimeInstanceId,expectedAppServerInstanceId,threadId,projectId,afterDecisionId");
  if (!matches(p.expectedRuntimeInstanceId, UUID) || !matches(p.expectedAppServerInstanceId, UUID)
    || !matches(p.threadId, LABEL) || !matches(p.projectId, ID) || !cursor(p.afterDecisionId)) invalid();
  return p as unknown as TeamVisualMobileDecisionDirectoryParams;
}
export function validateTeamVisualMobileDecisionDirectoryResult(value: unknown,
  p: TeamVisualMobileDecisionDirectoryParams): TeamVisualMobileDecisionDirectoryResult {
  const r = exact(value, "schema,projectId,decisions,nextDecisionId");
  if (r.schema !== "team-visual-decision-directory/v1" || r.projectId !== p.projectId || !cursor(r.nextDecisionId)
    || !Array.isArray(r.decisions) || r.decisions.length > 20) invalid();
  const ds = Object.getOwnPropertyDescriptors(r.decisions), count = r.decisions.length;
  if (Reflect.ownKeys(r.decisions).length !== count + 1 || Object.values(ds).some(d => !Object.hasOwn(d, "value"))) invalid();
  const decisions: TeamVisualDecisionSummary[] = [], ids = new Set<string>();
  for (let i = 0; i < count; i++) {
    const row = exact(ds[String(i)]?.value, "decision_id,scope_id,candidate_id,recorded_version,decision,created_at_ms");
    if (!matches(row.decision_id, ID) || !matches(row.scope_id, ID) || !matches(row.candidate_id, ID)
      || !positive(row.recorded_version) || !positive(row.created_at_ms) || !["approve", "reject", "revoke"].includes(row.decision as string)
      || ids.has(row.decision_id) || row.decision_id === p.afterDecisionId) invalid();
    const previous = decisions[i - 1];
    if (previous && !(row.created_at_ms < previous.created_at_ms
      || row.created_at_ms === previous.created_at_ms && row.decision_id < previous.decision_id)) invalid();
    ids.add(row.decision_id); decisions.push(row as unknown as TeamVisualDecisionSummary);
  }
  if (r.nextDecisionId !== "" && (count !== 20 || r.nextDecisionId !== decisions[count - 1].decision_id)) invalid();
  return { schema: "team-visual-decision-directory/v1", projectId: p.projectId, decisions, nextDecisionId: r.nextDecisionId };
}
/** History summaries only: no journal, gallery, signer, nonce, grant or execution permission. */
export class TeamVisualMobileDecisionDirectoryIPC {
  constructor(private readonly ports: {
    context(projectId: string, guard: TeamVisualSourceGuard): Promise<TeamVisualMobileDecisionDirectoryContext>;
  }) {}
  async call(value: unknown, guard: TeamVisualSourceGuard): Promise<TeamVisualMobileDecisionDirectoryResult> {
    const p = validateTeamVisualMobileDecisionDirectoryParams(value);
    const checkGuard = () => { guard.assertCurrent(); guard.assertCallCurrent(); };
    checkGuard(); const context = await this.ports.context(p.projectId, guard); checkGuard();
    const check = () => { checkGuard(); context.signal.throwIfAborted(); context.assertCurrent(); };
    check(); const response = await typedTeamClient({
      teamContextCapabilities: async () => { check(); const v = await context.transport.teamContextCapabilities(); check(); return v; },
      teamControl: async (request, signal) => { check(); const v = await context.transport.teamControl(request, signal); check(); return v; },
    })("visual_decision_directory", undefined, { projectId: p.projectId, candidateId: p.afterDecisionId }, context.signal);
    check(); if (response.status !== 200) throw new TeamVisualDesignCandidateHTTPError(response);
    if (!response.body.byteLength || response.body.byteLength > 65536) invalid();
    const envelope = exact(parseTeamJSON(new TextDecoder("utf8", { fatal: true, ignoreBOM: true }).decode(response.body), (_path, token) => {
      if (/^-?\d/.test(token) && (!/^(?:0|[1-9][0-9]*)$/.test(token) || !Number.isSafeInteger(Number(token)))) invalid();
    }), "success,data");
    if (envelope.success !== true) invalid();
    const page = exact(envelope.data, "schema,project_id,decisions,next_decision_id");
    return validateTeamVisualMobileDecisionDirectoryResult({ schema: page.schema, projectId: page.project_id,
      decisions: page.decisions, nextDecisionId: page.next_decision_id }, p);
  }
}
