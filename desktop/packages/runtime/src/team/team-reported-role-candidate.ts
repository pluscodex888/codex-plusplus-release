import { parseTeamJSON } from "./team-context-protocol";
import type { TeamRoleAttempt } from "./team-role-attempt-store";

/** A delivery selector, never a role/model execution authorization. */
export interface TeamReportedRoleCandidate {
  attemptId: string; runId: string; taskId: string; candidateId: string; commitId: string;
  runVersion: number; workerEpoch: number; sourceEventSequence: number;
  baseReceiptId: string; fileDigest: string; payloadDigest: string;
}

export function assertReportedRoleCandidate(expected: TeamReportedRoleCandidate, attempt: TeamRoleAttempt | undefined,
  run: Record<string, unknown>): Record<string, unknown> {
  const invalid = (): never => { throw Error("team_reported_role_candidate_unverified"); };
  const saved=attempt?.savedResultAcknowledgement;
  if (!attempt || attempt.id !== expected.attemptId || (!saved && (attempt.state !== "report-acked" || !attempt.terminal || !attempt.report || !attempt.serverReceiptRaw))
    || (saved && (saved.schema!=="team-saved-result-acknowledgement/v1" || attempt.state!=="unknown" || !attempt.acceptedReviewReport || saved.requestKey!==attempt.acceptedReviewReport.requestKey))
    || attempt.seed.runId !== expected.runId || attempt.seed.taskId !== expected.taskId || attempt.seed.runVersion !== expected.runVersion || attempt.seed.workerEpoch !== expected.workerEpoch
    || run.id !== expected.runId || run.version !== expected.runVersion || run.worker_epoch !== expected.workerEpoch
    || !Number.isSafeInteger(expected.sourceEventSequence) || expected.sourceEventSequence < 1 || !Number.isSafeInteger(run.event_sequence) || Number(run.event_sequence) < expected.sourceEventSequence
    || !["running", "planning", "completed"].includes(String(run.state)) || !Array.isArray(run.tasks) || !Array.isArray(run.handoffs)) return invalid();
  const task = run.tasks.find(value => value?.id === expected.taskId);
  const candidates = run.handoffs.filter(value => value?.id === expected.candidateId);
  if (!task || task.role_key !== attempt.seed.role || candidates.length !== 1) return invalid();
  const candidate = candidates[0], receipt = parseTeamJSON(saved?.receiptRaw??attempt.serverReceiptRaw!) as Record<string, unknown>;
  const data = receipt?.data as Record<string, unknown> | undefined;
  if (receipt?.success !== true || !data || candidate.kind !== "role_result" || candidate.task_id !== expected.taskId || candidate.run_version !== expected.runVersion
    || candidate.commit_id !== expected.commitId || candidate.base_receipt_id !== expected.baseReceiptId || candidate.file_digest !== expected.fileDigest || candidate.payload_digest !== expected.payloadDigest
    || data.candidate_id !== expected.candidateId || data.commit_id !== expected.commitId || data.file_digest !== expected.fileDigest || data.payload_digest !== expected.payloadDigest || data.content !== candidate.content
    || (!candidate.committed_receipt_id && (run.state !== "running" || task.state !== "awaiting_client_commit"))) return invalid();
  return candidate;
}
