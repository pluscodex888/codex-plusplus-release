export const TEAM_PROJECT_ASSISTANT_RECENT_PROGRESS_MS = 3 * 24 * 60 * 60 * 1000;
export const TEAM_PROJECT_ASSISTANT_MIN_REQUESTS_PER_HOUR = 10;

export interface TeamProjectAssistantSnapshot {
  projectId: string | null;
  workspaceFolder: string | null;
  /** Project-level pause switch. Missing is the compatibility default: on. */
  enabled?: boolean;
  lastBusinessProgressAtMs: number | null;
  requestsLastHour: number;
  nowMs: number;
}

export type TeamProjectAssistantPolicy = {
  bound: boolean;
  recentProgress: boolean;
  resident: boolean;
  inspectAllowed: boolean;
  modelSchedulingAllowed: false;
  readOnly: true;
  reason: "missing_binding" | "paused" | "stale_progress" | "request_floor" | "resident";
};

function nonEmpty(value: string | null): boolean {
  return typeof value === "string" && value.trim().length > 0;
}

/**
 * The resident assistant is deliberately a read-only presentation policy.
 * It never authorizes a model turn; callers may only use inspectAllowed for a
 * bounded status/read operation after the project has recent business work.
 */
export function evaluateTeamProjectAssistantPolicy(
  snapshot: TeamProjectAssistantSnapshot,
): TeamProjectAssistantPolicy {
  const bound = nonEmpty(snapshot.projectId) && nonEmpty(snapshot.workspaceFolder);
  const now = Number.isFinite(snapshot.nowMs) ? snapshot.nowMs : 0;
  const last = snapshot.lastBusinessProgressAtMs;
  const recentProgress = bound && Number.isFinite(last)
    && (last as number) <= now
    && now - (last as number) <= TEAM_PROJECT_ASSISTANT_RECENT_PROGRESS_MS;
  const enabled = snapshot.enabled !== false;
  const resident = enabled && bound && recentProgress;
  const enoughRequests = Number.isSafeInteger(snapshot.requestsLastHour)
    && snapshot.requestsLastHour >= TEAM_PROJECT_ASSISTANT_MIN_REQUESTS_PER_HOUR;
  return {
    bound,
    recentProgress,
    resident,
    inspectAllowed: resident && enoughRequests,
    modelSchedulingAllowed: false,
    readOnly: true,
    reason: !bound ? "missing_binding" : !enabled ? "paused" : !recentProgress ? "stale_progress" : !enoughRequests ? "request_floor" : "resident",
  };
}
