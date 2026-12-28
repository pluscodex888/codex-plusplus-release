export const TEAM_FLOW_OBSERVATIONS_READ = "codexpp:team-flow-observations-read-v1";
/** Invalidation only. The receiving renderer must reread through fresh scope checks. */
export const TEAM_FLOW_CONTEXT_AVAILABLE = "codexpp:team-flow-context-available-v1";
export const TEAM_FLOW_OBSERVATIONS_SCHEMA = "team-flow-observations/v1";
export interface TeamFlowObservationsRequest { threadId: string }
export interface TeamFlowObservationItem {
  checkId: string;
  state: "unknown" | "deferred";
  stepId: string;
  requestDigest: string;
  claimDeadlineAtMs: number | null;
  reason: string;
  resumeCondition: "reconcile_original_model_facts_without_resend" | "reconcile_original_claim_before_explicit_resume";
}
/** Diagnostic data only. A deadline or identity here grants no execution,
 * recovery, cancellation, document write or model resend authority. */
export interface TeamFlowObservationsPage {
  schema: typeof TEAM_FLOW_OBSERVATIONS_SCHEMA;
  threadId: string;
  observedAtMs: number;
  authorization: "none";
  source: "existing_runtime";
  truncated: boolean;
  runs: Array<{ runId?: string; lastError?: string; items: TeamFlowObservationItem[] }>;
}
