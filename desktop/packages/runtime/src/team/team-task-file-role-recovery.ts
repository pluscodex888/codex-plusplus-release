import { parseTeamJSON } from "./team-context-protocol";
import { TeamTaskFilePolicy } from "./team-task-file-policy";
import { TeamTaskFileReconciler, type TeamTaskFileReconciliation } from "./team-task-file-dispatcher";
import { typedTeamClient } from "./team-control-client";
import { decodeTeamControlJSON, type TeamControlTransport } from "./team-control-protocol";
import type { TeamContextStore } from "./team-context-store";
import type { TeamRoleAttempt } from "./team-role-attempt-store";
import type { TeamProtectedGrantStore } from "./team-protected-grant";
import type { TeamModelGrant } from "./team-owned-provider";
import { TEAM_COMPLETED_RESPONSE_SCHEMA, teamCompletedResponseDelivery, teamCompletedResponseDescriptor, verifyTeamCompletedResponseGrant } from "./team-completed-response-delivery";
import { teamTransportRecoveryGrantGeneration } from "./team-not-forwarded-recovery";

export interface TeamTaskFileRoleRecovery {
  operations: Array<{ operationKey: string } & TeamTaskFileReconciliation>;
  roleResumeRequired: boolean;
}
export class TeamTaskFileRoleRecoveryRequired extends Error {
  constructor(readonly recovery: TeamTaskFileRoleRecovery) { super("team_task_file_role_recovery_required"); }
}

function matchesTaskFileGrantGeneration(attempt: TeamRoleAttempt): boolean {
  const grant = attempt.grant!;
  if ((grant.grantSnapshot.transport_recovery as Record<string, unknown> | undefined)?.schema !== TEAM_COMPLETED_RESPONSE_SCHEMA)
    return grant.binding.threadGeneration === attempt.threadGeneration;
  try {
    const authority = verifyTeamCompletedResponseGrant(grant.grantSnapshot, attempt, "active");
    const delivery = teamCompletedResponseDelivery(attempt, teamCompletedResponseDescriptor(authority.completed_response));
    return !!delivery?.activatedAtMs && !!delivery.replyIntentAtMs
      && grant.binding.grantId === grant.grantSnapshot.grant_id
      && attempt.runtime?.nativeThreadId === authority.native_thread_id
      && grant.binding.threadGeneration === teamTransportRecoveryGrantGeneration(attempt, authority, grant.binding.grantId);
  } catch { return false; }
}

/** Restore only an original protected grant and original operation evidence.
 * There is no Worker, tool mapper or model callback in this interface. */
export async function reconcileTeamTaskFileRoleAttempt(p: {
  attempt: TeamRoleAttempt; run: Record<string, unknown>; store: TeamContextStore;
  grants: Pick<TeamProtectedGrantStore, "restore">; authGeneration: number;
  transport: TeamControlTransport; signal: AbortSignal; assertScope(): void;
}): Promise<TeamTaskFileRoleRecovery | undefined> {
  const a = p.attempt, b = a.grant?.binding;
  if (!b) return undefined;
  const requests = p.store.taskFileOperationKeysForGrant(a.seed.runId, b.grantId);
  if (!requests.length) return undefined; // Ordinary attempts retain their old recovery path.
  const journal = p.store.taskFileJournal();
  const check = () => { p.assertScope(); p.signal.throwIfAborted(); };
  check();
  const r = p.store.registration, run = p.run;
  if (b.authGeneration !== p.authGeneration || a.scope.authGeneration !== p.authGeneration
    || p.store.authRevoked("scope-" + p.authGeneration) || b.accountScope !== r.accountScope
    || b.workspaceId !== r.workspaceId || b.workspaceEpoch !== r.workspaceEpoch || b.physicalWorkspaceId !== r.physical.physicalId
    || b.projectKey !== r.projectKey || b.runId !== a.seed.runId || b.taskId !== a.seed.taskId
    || b.runVersion !== a.seed.runVersion || b.workerEpoch !== a.seed.workerEpoch || !matchesTaskFileGrantGeneration(a)
    || run.id !== b.runId || run.client_instance_id !== b.clientInstanceId || run.workspace_id !== b.workspaceId || run.workspace_epoch !== b.workspaceEpoch
    || !Number.isSafeInteger(run.version) || Number(run.version) < b.runVersion || !Number.isSafeInteger(run.worker_epoch) || Number(run.worker_epoch) < b.workerEpoch
    || !Array.isArray(run.tasks) || !run.tasks.some(task => task?.id === b.taskId && task.role_key === b.role)) throw Error("team_task_file_recovery_scope_mismatch");
  const credential = p.grants.restore(a.grant!.reference.ref, b);
  if (!credential) throw Error("team_task_file_recovery_credential_unavailable");
  const grant: TeamModelGrant = { run_id: b.runId, task_id: b.taskId, grant_id: b.grantId, grant_token: credential.token,
    client_instance_id: b.clientInstanceId, model: b.model, reasoning_effort: b.reasoningEffort, bundle_digest: b.bundleDigest };
  const bundle = parseTeamJSON(a.seed.bundleRaw) as Record<string, unknown>;
  if (bundle.project_id !== run.project_id || typeof run.project_id !== "string") throw Error("team_task_file_recovery_scope_mismatch");
  const taskFiles = { policy: new TeamTaskFilePolicy(bundle, grant, b.workspaceEpoch, b.runVersion), journal,
    authGeneration: "scope-" + b.authGeneration, projectId: run.project_id, workspaceId: b.workspaceId,
    workspaceEpoch: b.workspaceEpoch, planVersion: b.runVersion, workerEpoch: b.workerEpoch };
  const operations: TeamTaskFileRoleRecovery["operations"] = [], errors: unknown[] = [];
  for (const operationKey of requests) {
    check();
    try {
      const request = journal.request(operationKey);
      if (!request) throw Error("team_task_file_recovery_operation_missing");
      const observed = await bounded(p.signal, async (signal, assertActive) => new TeamTaskFileReconciler({ grant, transport: p.transport, taskFiles, signal,
        assertOwnerScope: () => { check(); assertActive(); } }).reconcile(operationKey, request.args));
      operations.push({ operationKey, ...observed });
    } catch (error) { errors.push(error); }
  }
  check();
  const recovery = { operations, roleResumeRequired: !["complete", "report-acked"].includes(a.state)
    || operations.some(operation => !["completed", "failed"].includes(operation.localState)) };
  if (errors.length) throw new AggregateError(errors, "team_task_file_recovery_incomplete", { cause: recovery });
  return recovery;
}

/** Request the existing coordinator to observe its real operation facts. A
 * successful response never upgrades an uncertain local role to complete. */
export async function coordinateTeamTaskFileRecovery(p: { runId: string; clientInstanceId: string; transport: TeamControlTransport; signal: AbortSignal; assertScope(): void }): Promise<void> {
  await bounded(p.signal, async (signal, assertActive) => {
    p.assertScope(); assertActive();
    const response = await typedTeamClient(p.transport)("run_reconcile", Buffer.from(JSON.stringify({ client_instance_id: p.clientInstanceId })), { runId: p.runId }, signal);
    p.assertScope(); assertActive();
    if (response.status !== 200 || decodeTeamControlJSON(response).success !== true) throw Error("team_task_file_coordinator_unconfirmed");
  });
}

async function bounded<T>(signal: AbortSignal, action: (signal: AbortSignal, assertActive: () => void) => Promise<T>): Promise<T> {
  const abort = new AbortController(), cancel = () => abort.abort(signal.reason);
  signal.addEventListener("abort", cancel, { once: true });
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    const stop = new Promise<never>((_, reject) => {
      abort.signal.addEventListener("abort", () => reject(abort.signal.reason), { once: true });
      timer = setTimeout(() => abort.abort(Error("team_task_file_recovery_timeout")), 5000);
    });
    if (signal.aborted) cancel();
    return await Promise.race([action(abort.signal, () => abort.signal.throwIfAborted()), stop]);
  } finally { if (timer) clearTimeout(timer); signal.removeEventListener("abort", cancel); }
}
