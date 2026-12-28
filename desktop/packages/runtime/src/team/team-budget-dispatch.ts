import { typedTeamClient } from "./team-control-client";
import { decodeTeamControlJSON, type TeamControlTransport } from "./team-control-protocol";
import { untilStopped } from "./team-handoff-ack-recovery";
import type { TeamRoleAttempt } from "./team-role-attempt-store";
import { verifyTeamTransportRecoveryGrant } from "./team-not-forwarded-recovery";

export function teamBudgetTransportAuthority(grant: Record<string, unknown>, attempt: TeamRoleAttempt) {
  const intent = attempt.notForwardedResume;
  if (!intent?.activatedAtMs || !intent.previous || !attempt.budgetWait
    || attempt.budgetWait.requestKey === intent.requestKey || grant.grant_id !== attempt.grant?.binding.grantId)
    throw Error("team_budget_transport_first_request_unconfirmed");
  return verifyTeamTransportRecoveryGrant(grant, attempt, intent, "active");
}

export interface TeamBudgetDispatchControl { attemptId: string; rejectionEventId: number; targetRemainingModelSteps: number }
const record = (value: unknown): Record<string, unknown> => value && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : {};
const integer = (value: unknown): value is number => Number.isSafeInteger(value) && Number(value) >= 0;

/** One bounded allocation proposal after a stopped ordinary role. This does
 * not authorize a model request: task_budget_recover owns the locked decision. */
export async function prepareTeamBudgetDispatch(p: {
  original: TeamRoleAttempt; run: Record<string, unknown>; grant: Record<string, unknown>;
  transport: TeamControlTransport; signal: AbortSignal; assertCurrent(): void;
}): Promise<TeamBudgetDispatchControl | undefined> {
  p.assertCurrent(); p.signal.throwIfAborted();
  const a = p.original, wait = a.budgetWait, evidence = wait?.requestEvidence;
  if (!wait || !evidence || !a.grant || p.grant.report_correction
    || p.grant.report_correction_successor || p.grant.execution_authorized === false
    || p.grant.grant_id !== a.grant.binding.grantId || !integer(p.run.event_sequence)) return;
  if (p.grant.transport_recovery) {
    try { teamBudgetTransportAuthority(p.grant, a); } catch { return; }
  }
  const timeout = new AbortController(), signal = AbortSignal.any([p.signal, timeout.signal]);
  const timer = setTimeout(() => timeout.abort(Error("team_budget_dispatch_observation_timeout")), 5000);
  const call = async (action: "run_get" | "run_events", afterSequence?: string) => {
    const response = await untilStopped(typedTeamClient(p.transport)(action, undefined,
      { runId: a.seed.runId, ...(afterSequence === undefined ? {} : { afterSequence }) }, signal), signal);
    p.assertCurrent(); signal.throwIfAborted();
    const payload = decodeTeamControlJSON(response);
    if (response.status !== 200 || payload.success !== true) throw Error("team_budget_dispatch_observation_failed");
    return record(payload.data);
  };
  try {
    const run = await call("run_get"), b = record(run.budget), before = record(p.run.budget);
    if (run.id !== a.seed.runId || run.state !== "running" || run.version !== a.seed.runVersion
      || run.worker_epoch !== a.seed.workerEpoch || run.session_id !== p.run.session_id
      || run.workspace_id !== a.scope.workspaceId || run.workspace_epoch !== a.scope.workspaceEpoch
      || run.client_instance_id !== a.scope.clientInstanceId || !integer(run.event_sequence)
      || ![b.max_model_steps, b.started_model_steps, b.max_cost_quota, b.settled_quota, b.reserved_quota].every(integer)
      || b.max_model_steps !== before.max_model_steps || b.max_cost_quota !== before.max_cost_quota
      || Number(b.max_model_steps) <= Number(b.started_model_steps)
      || Number(b.reserved_quota) !== 0 || Number(b.max_cost_quota) <= Number(b.settled_quota)) return;
    const tasks = Array.isArray(run.tasks) ? run.tasks.map(record) : [];
    const matches = tasks.filter(task => task.id === a.seed.taskId);
    if (matches.length !== 1 || matches[0].state !== "running") return;
    const expected = { schema: "team-role-budget-rejection/v1", rejected_request_key: wait.requestKey,
      client_canonical_version: evidence.clientCanonicalVersion, client_canonical_digest: evidence.clientCanonicalDigest,
      run_id: run.id, task_id: a.seed.taskId, grant_id: a.grant.binding.grantId,
      session_id: run.session_id, client_instance_id: run.client_instance_id, workspace_id: run.workspace_id,
      workspace_epoch: run.workspace_epoch, run_version: run.version, worker_epoch: run.worker_epoch,
      task_revision: matches[0].version, bundle_digest: a.grant.binding.bundleDigest,
      rejected_step_state: "not_created", authorization: "none" };
    let cursor = p.run.event_sequence, rejection: number | undefined;
    // Only events after this execution's input snapshot; no historical scan.
    for (let page = 0; cursor < run.event_sequence && page < 4; page++) {
      const data = await call("run_events", String(cursor));
      if (!Array.isArray(data.events) || !data.events.length || data.events.length > 200) return;
      for (const value of data.events) {
        const event = record(value);
        if (!integer(event.sequence) || event.sequence !== cursor + 1 || event.sequence > run.event_sequence) return;
        cursor = event.sequence;
        if (event.kind !== "task.budget_request_rejected") continue;
        const payload = record(event.payload), request = record(payload.request);
        if (!Object.entries(expected).every(([key, value]) => request[key] === value)) continue;
        if (payload.http_status !== 409 || payload.code !== "team_budget_exhausted"
          || !integer(event.id) || event.id < 1 || rejection !== undefined) return;
        rejection = event.id; // Never use sequence or budget_event_id here.
      }
      if (data.cursor !== cursor) return;
    }
    if (cursor !== run.event_sequence || rejection === undefined) return;
    return { attemptId: a.id, rejectionEventId: rejection,
      targetRemainingModelSteps: Math.min(2, Number(b.max_model_steps) - Number(b.started_model_steps)) };
  } finally { clearTimeout(timer); }
}
