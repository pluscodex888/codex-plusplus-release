import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamRoleAttempt } from "./team-role-attempt-store";
import type { TeamCompletedResponseDescriptor } from "./team-completed-response-delivery";

export const TEAM_ORDINARY_COMPLETED_RESPONSE_SCHEMA = "team-role-ordinary-completed-response-continuation/v1";
/** Original audit bytes are separate from the immutable failed local transport. */
export interface TeamOrdinaryCompletedResponse {
  receipt: Record<string, unknown>;
  transportBody: string;
}
const fail = (): never => { throw Error("team_ordinary_completed_response_unverified"); };
export function verifyTeamOrdinaryCompletedResponse(attempt: TeamRoleAttempt, descriptor: TeamCompletedResponseDescriptor,
  saved: TeamOrdinaryCompletedResponse): void {
  const r = saved?.receipt;
  if (!r || r.schema !== "team-role-historical-completion-reconciliation/v1" || r.state !== "completed" || r.run_state !== "paused"
    || !Number.isSafeInteger(r.finished_sequence) || !Number.isSafeInteger(r.receipt_sequence)
    || Number(r.finished_sequence) <= 0 || Number(r.receipt_sequence) <= Number(r.finished_sequence)
    || !Number.isSafeInteger(r.actual_quota) || Number(r.actual_quota) < 0
    || typeof r.completed_at !== "string" || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(r.completed_at)
    || !Number.isFinite(Date.parse(r.completed_at))
    || typeof saved.transportBody !== "string" || Buffer.byteLength(saved.transportBody) > 8 * 1024 * 1024
    || teamBytesDigest(saved.transportBody) !== descriptor.transport_sha256) fail();
  for (const [key, value] of Object.entries({ run_id: attempt.seed.runId, task_id: attempt.seed.taskId,
    run_version: attempt.seed.runVersion, worker_epoch: attempt.seed.workerEpoch, grant_id: descriptor.source_grant_id,
    step_id: descriptor.step_id, request_key: descriptor.request_key, request_digest: descriptor.request_digest,
    response_digest: descriptor.response_digest, evidence_digest: descriptor.evidence_digest })) if (r[key] !== value) fail();
}
export function teamOrdinaryCompletedResponseRecoveryKey(attempt: TeamRoleAttempt, descriptor: TeamCompletedResponseDescriptor,
  saved: TeamOrdinaryCompletedResponse): string {
  verifyTeamOrdinaryCompletedResponse(attempt, descriptor, saved);
  return teamBytesDigest(canonicalJSON([TEAM_ORDINARY_COMPLETED_RESPONSE_SCHEMA, attempt.id, descriptor.step_id,
    descriptor.evidence_digest, saved.receipt.receipt_sequence]));
}
export function teamOrdinaryCompletedResponseHistoryBinding(attempt: TeamRoleAttempt): string {
  const g = attempt.completedResponseDelivery?.previous.grant ?? attempt.grant;
  if (!g) return fail();
  return teamBytesDigest(canonicalJSON({ owner_scope: attempt.scope.accountScope, run_id: attempt.seed.runId,
    task_id: attempt.seed.taskId, bundle_digest: g.binding.bundleDigest, worker_epoch: attempt.seed.workerEpoch,
    run_version: attempt.seed.runVersion, thread_generation: attempt.threadGeneration }));
}
