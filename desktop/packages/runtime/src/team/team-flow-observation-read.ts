import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { TEAM_FLOW_OBSERVATIONS_SCHEMA, type TeamFlowObservationItem, type TeamFlowObservationsPage } from "./team-flow-observation-contract";

export interface TeamFlowObservationReadPorts {
  ownerScope(signal: AbortSignal): Promise<TeamOwnerScopeSnapshot>;
  assertScope(scope: TeamOwnerScopeSnapshot): void;
  // The caller supplies only its already-existing runtime. No constructor,
  // registry, database-open or model transport belongs to this read port.
  readExisting(scope: TeamOwnerScopeSnapshot, threadId: string): unknown;
}
const LIMIT = 100;
function record(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw Error("team_flow_observation_invalid");
  return value as Record<string, unknown>;
}
function hex(value: unknown, length: number): string {
  if (typeof value !== "string" || value.length !== length || !/^[a-f0-9]+$/.test(value)) throw Error("team_flow_observation_invalid");
  return value;
}
function reason(value: unknown): string {
  // Error.message may contain paths, response bodies or credentials. Only
  // stable protocol codes can cross this diagnostic boundary.
  return typeof value === "string" && /^(?:team_[a-z0-9_]{1,80}|original_model_send_outcome_unknown|original_claim_requires_reconciliation|original_claim_expired|claim_query_budget_exhausted)$/.test(value)
    ? value : "team_flow_observation_unavailable";
}
export function parseTeamFlowObservationsRequest(value: unknown): { threadId: string } {
  const request = record(value);
  if (Object.keys(request).length !== 1 || Object.keys(request)[0] !== "threadId" || typeof request.threadId !== "string" || !/^[A-Za-z0-9_.:-]{1,128}$/.test(request.threadId)) {
    throw Error("team_flow_observation_request_invalid");
  }
  return Object.freeze({ threadId: request.threadId });
}
/** Reads a frozen view only after owner resolution, then checks both source
 * and owner again. Timeout abandons the read; a late owner reply cannot read. */
export async function readTeamFlowObservations(
  ports: TeamFlowObservationReadPorts, value: unknown, isViewCurrent: () => boolean,
  signal: AbortSignal = AbortSignal.timeout(5_000),
): Promise<TeamFlowObservationsPage> {
  const { threadId } = parseTeamFlowObservationsRequest(value);
  const current = () => {
    signal.throwIfAborted();
    if (!isViewCurrent()) throw Error("team_flow_observation_view_changed");
  };
  current();
  let abort: (() => void) | undefined;
  const expired = new Promise<never>((_, reject) => {
    abort = () => reject(Error("team_flow_observation_timeout"));
    signal.addEventListener("abort", abort, { once: true });
  });
  let scope: TeamOwnerScopeSnapshot;
  try { scope = await Promise.race([ports.ownerScope(signal), expired]); }
  finally { if (abort) signal.removeEventListener("abort", abort); }
  current(); ports.assertScope(scope);
  const rows = ports.readExisting(scope, threadId);
  if (!Array.isArray(rows)) throw Error("team_flow_observation_invalid");
  let remaining = LIMIT, truncated = rows.length > LIMIT;
  const runs: TeamFlowObservationsPage["runs"] = [];
  for (const raw of rows.slice(0, LIMIT)) {
    const row = record(raw);
    if (!Array.isArray(row.items)) throw Error("team_flow_observation_invalid");
    const items: TeamFlowObservationItem[] = [];
    truncated ||= row.items.length > remaining;
    for (const value of row.items.slice(0, remaining)) {
      const item = record(value), state = item.state;
      if (state !== "unknown" && state !== "deferred") throw Error("team_flow_observation_invalid");
      const deadline = item.claimDeadlineAtMs;
      if (deadline !== null && (!Number.isSafeInteger(deadline) || (deadline as number) <= 0)) throw Error("team_flow_observation_invalid");
      items.push({ checkId: hex(item.checkId, 64), state, stepId: item.stepId === "" ? "" : hex(item.stepId, 32),
        requestDigest: hex(item.requestDigest, 64), claimDeadlineAtMs: deadline as number | null, reason: reason(item.reason),
        resumeCondition: state === "unknown" ? "reconcile_original_model_facts_without_resend" : "reconcile_original_claim_before_explicit_resume" });
    }
    remaining -= items.length;
    runs.push({ ...(row.runId !== undefined ? { runId: hex(row.runId, 32) } : {}),
      ...(row.lastError !== undefined ? { lastError: reason(row.lastError) } : {}), items });
  }
  ports.assertScope(scope); current();
  return { schema: TEAM_FLOW_OBSERVATIONS_SCHEMA, threadId, observedAtMs: Date.now(), authorization: "none", source: "existing_runtime", truncated, runs };
}
