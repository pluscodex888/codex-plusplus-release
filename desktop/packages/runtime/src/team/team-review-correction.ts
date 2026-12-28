import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamRoleAttempt, TeamRoleAttemptGrant, TeamRoleAttemptRuntime, TeamRoleAttemptStop, TeamRoleAttemptTerminal } from "./team-role-attempt-store";
import type { TeamRoleCleanupFact } from "./team-role-cleanup";
import type { TeamOwnedProviderRejection } from "./team-owned-provider";
import type { TeamOwnedRPCRejection } from "./team-owned-app-server";

export const TEAM_REVIEW_CORRECTION_SCHEMA = "team-review-decision-correction/v1";
export const TEAM_SOURCE_DESIGN_POLICY = "team-source-design-consumption/v2";
export interface TeamReviewCorrectionControl {
  attemptId: string; originalModelStepId: string; originalReviewDigest: string;
  sourceSubmissionId: string; sourceResultDigest: string;
  responseSHA256: string; historySHA256: string; rejectionResponseRaw: string;
}
export interface TeamReviewCorrectionAuthority {
  schema: typeof TEAM_REVIEW_CORRECTION_SCHEMA; correction_kind: "review_decision";
  source_design_policy: typeof TEAM_SOURCE_DESIGN_POLICY;
  id: string; original_grant_id: string; original_model_step_id: string; report_digest: string;
  rejection_code: "team_source_acceptance_invalid"; source_submission_id: string; source_result_digest: string;
  deadline: number; state: "ready" | "consumed" | "expired";
}
export function teamAcceptedReviewReceipt(raw: string, terminal: TeamRoleAttemptTerminal, runId: string, taskId: string): Record<string, unknown> {
  const response = parseTeamJSON(raw) as Record<string, unknown>, receipt = response.review_receipt as Record<string, unknown>;
  const result = parseTeamJSON(terminal.resultRaw) as Record<string, unknown>;
  if (response.success !== true || !receipt || Object.keys(receipt).sort().join(",") !== "decision,decision_digest,id,model_step_id,review_task_id,run_id,submission_id"
    || !id(receipt.id) || receipt.run_id !== runId || receipt.review_task_id !== taskId || receipt.model_step_id !== terminal.modelStepId
    || receipt.submission_id !== result.submission_id || receipt.decision !== result.decision || !["accept", "needs_revision"].includes(String(receipt.decision))
    || receipt.decision_digest !== teamBytesDigest(canonicalJSON(result))) return fail();
  return receipt;
}
export interface TeamReviewCorrectionIntent {
  control: TeamReviewCorrectionControl; recoveryKey: string; requestKey: string; createdAtMs: number;
  historyBindingId: string; sourceHistoryRaw: string;
  previous: { terminal: TeamRoleAttemptTerminal; grant: TeamRoleAttemptGrant; runtime: TeamRoleAttemptRuntime;
    stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact };
  preparation?: { runtimeInstanceId: string; grant: TeamRoleAttemptGrant; startedAtMs: number };
  proposal?: { runtime: TeamRoleAttemptRuntime; historyBeforeSHA256: string; historyAfterSHA256: string; inputSHA256: string };
  activatedAtMs?: number; sendIntentAtMs?: number; reviewAcceptedAtMs?: number;
  preparationCleanup?: TeamRoleCleanupFact; localRejection?: TeamOwnedProviderRejection; localRPCRejection?: TeamOwnedRPCRejection;
}
const fail = (): never => { throw Error("team_review_correction_unverified"); };
const id = (v: unknown): v is string => typeof v === "string" && /^[a-f0-9]{32}$/.test(v);
const sha = (v: unknown): v is string => typeof v === "string" && /^[a-f0-9]{64}$/.test(v);
export function teamReviewCorrectionAuthority(value: unknown): TeamReviewCorrectionAuthority {
  if (!value || typeof value !== "object" || Array.isArray(value)) return fail();
  const v = value as Record<string, unknown>;
  if (Object.keys(v).sort().join(",") !== "correction_kind,deadline,id,original_grant_id,original_model_step_id,rejection_code,report_digest,schema,source_design_policy,source_result_digest,source_submission_id,state"
    || v.schema !== TEAM_REVIEW_CORRECTION_SCHEMA || v.correction_kind !== "review_decision" || v.source_design_policy !== TEAM_SOURCE_DESIGN_POLICY
    || v.rejection_code !== "team_source_acceptance_invalid" || !id(v.id) || !id(v.original_grant_id) || !id(v.original_model_step_id)
    || !id(v.source_submission_id) || !sha(v.report_digest) || !sha(v.source_result_digest)
    || !Number.isSafeInteger(v.deadline) || Number(v.deadline) <= 0 || !["ready", "consumed", "expired"].includes(String(v.state))) return fail();
  return v as unknown as TeamReviewCorrectionAuthority;
}
export function verifyTeamReviewCorrectionControl(control: TeamReviewCorrectionControl, attempt: TeamRoleAttempt, terminal: TeamRoleAttemptTerminal): void {
  if (!control || Object.keys(control).sort().join(",") !== "attemptId,historySHA256,originalModelStepId,originalReviewDigest,rejectionResponseRaw,responseSHA256,sourceResultDigest,sourceSubmissionId"
    || control.attemptId !== attempt.id || control.originalModelStepId !== terminal.modelStepId
    || control.originalReviewDigest !== teamBytesDigest(canonicalJSON(parseTeamJSON(terminal.resultRaw)))
    || control.responseSHA256 !== teamBytesDigest(terminal.responseRaw) || control.historySHA256 !== teamBytesDigest(terminal.historyRaw)
    || !id(control.sourceSubmissionId) || !sha(control.sourceResultDigest)) fail();
  const result = parseTeamJSON(terminal.resultRaw) as Record<string, unknown>;
  const rejected = parseTeamJSON(control.rejectionResponseRaw) as Record<string, any>;
  if (result.submission_id !== control.sourceSubmissionId || result.result_digest !== control.sourceResultDigest
    || !["accept", "needs_revision"].includes(String(result.decision)) || rejected.success === true
    || rejected.error?.code !== "team_source_acceptance_invalid") fail();
}
export function verifyTeamReviewCorrectionGrant(grant: Record<string, unknown>, attempt: TeamRoleAttempt, allowExpired = false): TeamReviewCorrectionAuthority {
  const intent = attempt.reviewCorrection; if (!intent) return fail();
  const a = teamReviewCorrectionAuthority(grant.report_correction), previous = intent.previous.grant;
  verifyTeamReviewCorrectionControl(intent.control, attempt, intent.previous.terminal);
  if ((a.state !== "ready" && !(allowExpired && a.state === "expired")) || a.original_grant_id !== previous.binding.grantId
    || a.original_model_step_id !== intent.control.originalModelStepId || a.report_digest !== intent.control.originalReviewDigest
    || a.source_submission_id !== intent.control.sourceSubmissionId || a.source_result_digest !== intent.control.sourceResultDigest
    || !id(grant.grant_id) || grant.grant_id === previous.binding.grantId || grant.execution_lifetime !== undefined
    || !Number.isSafeInteger(grant.expires_at) || Number(grant.expires_at) <= 0 || Number(grant.expires_at) > a.deadline
    || !Array.isArray(grant.allowed_tools) || grant.allowed_tools.length || !Array.isArray(grant.write_paths) || grant.write_paths.length) return fail();
  for (const key of ["run_id", "task_id", "client_instance_id", "workspace_id", "workspace_epoch", "run_version", "worker_epoch", "model", "reasoning_effort", "bundle_digest", "capabilities_digest"])
    if (grant[key] !== previous.grantSnapshot[key]) return fail();
  return a;
}
export function teamReviewCorrectionPrompt(attempt: TeamRoleAttempt): string {
  const intent = attempt.reviewCorrection; if (!intent) return fail();
  verifyTeamReviewCorrectionControl(intent.control, attempt, intent.previous.terminal);
  return "Correct only the previous review decision for the same assigned source submission, using the existing frozen inputs and already completed verification evidence in this thread. "
    + "Do not call tools, read or write files, repeat verification, implement work, plan again, or produce your own RoleResult. Return exactly one complete TeamReviewDecision JSON object for the same target. "
    + "Determine the applicable requirements from the existing frozen inputs and the latest accepted modification task. Distinguish requirements explicitly changed by that task from retained technical-design documents; do not assume that a version changed or that an older document was rewritten. Where an accepted modification explicitly supersedes an older requirement, apply that change without attributing it to the older BODY. Preserve requirements that were not changed. "
    + "Assess the current artifact against that combined contract truthfully. If evidence is insufficient or the artifact fails it, retain that limitation or reject; do not invent evidence or force acceptance. "
    + "If the saved source report request contains the exact design BODY, that establishes delivery at report time only, not reading before implementation or design adoption; verify this from the saved evidence rather than assuming it. Delivery read-back references remain artifact evidence, never design-read receipts. The submission envelope selects the server's source_design_policy; do not add policy fields to your decision or fabricate historical tool calls. "
    + "Preserve genuine evidence references and correct inaccurate assessments. One review only; stop after this response.\nOriginal rejected review: " + intent.previous.terminal.resultRaw
    + "\nOriginal server rejection: " + intent.control.rejectionResponseRaw;
}
