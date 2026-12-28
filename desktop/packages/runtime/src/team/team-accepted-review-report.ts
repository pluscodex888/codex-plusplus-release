import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { TEAM_SOURCE_DESIGN_POLICY, teamAcceptedReviewReceipt, type TeamReviewCorrectionControl, type TeamReviewCorrectionIntent } from "./team-review-correction";
import type { TeamRoleAttempt, TeamRoleAttemptReview } from "./team-role-attempt-store";

export const TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA = "team-accepted-review-report/v1" as const;
export interface TeamAcceptedReviewReportControl extends Omit<TeamReviewCorrectionControl, "rejectionResponseRaw"> { acceptedReviewId: string }
export interface TeamAcceptedReviewReportIntent extends Omit<TeamReviewCorrectionIntent, "control" | "previous"> {
  control: TeamAcceptedReviewReportControl;
  previous: Omit<TeamReviewCorrectionIntent["previous"], "terminal"> & { terminal: TeamRoleAttemptReview };
}
export interface TeamAcceptedReviewReportAuthority {
  schema: typeof TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA; correction_kind: "accepted_review_report";
  source_design_policy: typeof TEAM_SOURCE_DESIGN_POLICY; accepted_review_id: string;
  id: string; original_grant_id: string; original_model_step_id: string; report_digest: string;
  rejection_code: ""; source_submission_id: string; source_result_digest: string;
  deadline: number; state: "ready" | "consumed" | "expired";
}
const fail = (): never => { throw Error("team_accepted_review_report_unverified"); };
export function teamAcceptedReviewReportAuthority(value: unknown): TeamAcceptedReviewReportAuthority {
  if (!value || typeof value !== "object" || Array.isArray(value)) return fail();
  const a = value as Record<string, unknown>;
  if (Object.keys(a).sort().join(",") !== "accepted_review_id,correction_kind,deadline,id,original_grant_id,original_model_step_id,rejection_code,report_digest,schema,source_design_policy,source_result_digest,source_submission_id,state"
    || a.schema !== TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA || a.correction_kind !== "accepted_review_report" || a.source_design_policy !== TEAM_SOURCE_DESIGN_POLICY || a.rejection_code !== ""
    || !["id","original_grant_id","original_model_step_id","source_submission_id","accepted_review_id"].every(k=>typeof a[k] === "string" && /^[a-f0-9]{32}$/.test(a[k] as string))
    || !["report_digest","source_result_digest"].every(k=>typeof a[k] === "string" && /^[a-f0-9]{64}$/.test(a[k] as string))
    || !Number.isSafeInteger(a.deadline) || Number(a.deadline) <= 0 || !["ready","consumed","expired"].includes(String(a.state))) return fail();
  return a as unknown as TeamAcceptedReviewReportAuthority;
}
export function verifyTeamAcceptedReviewReportControl(control: TeamAcceptedReviewReportControl, attempt: TeamRoleAttempt, terminal: TeamRoleAttemptReview): void {
  const receipt = teamAcceptedReviewReceipt(terminal.serverReceiptRaw, terminal, attempt.seed.runId, attempt.seed.taskId);
  const result = parseTeamJSON(terminal.resultRaw) as Record<string, unknown>;
  if (receipt.decision !== "accept" || !control || Object.keys(control).sort().join(",") !== "acceptedReviewId,attemptId,historySHA256,originalModelStepId,originalReviewDigest,responseSHA256,sourceResultDigest,sourceSubmissionId"
    || control.attemptId !== attempt.id || control.acceptedReviewId !== receipt.id || control.originalModelStepId !== terminal.modelStepId
    || control.originalReviewDigest !== teamBytesDigest(canonicalJSON(result)) || control.responseSHA256 !== teamBytesDigest(terminal.responseRaw)
    || control.historySHA256 !== teamBytesDigest(terminal.historyRaw) || control.sourceSubmissionId !== result.submission_id || control.sourceResultDigest !== result.result_digest) fail();
}
export function verifyTeamAcceptedReviewReportGrant(grant: Record<string, unknown>, attempt: TeamRoleAttempt, allowExpired = false): TeamAcceptedReviewReportAuthority {
  const intent=attempt.acceptedReviewReport;if(!intent)return fail();
  verifyTeamAcceptedReviewReportControl(intent.control,attempt,intent.previous.terminal);
  const a=teamAcceptedReviewReportAuthority(grant.report_correction),previous=intent.previous.grant;
  if ((a.state!=="ready"&&!(allowExpired&&a.state==="expired")) || a.original_grant_id!==previous.binding.grantId
    || a.original_model_step_id!==intent.control.originalModelStepId || a.report_digest!==intent.control.originalReviewDigest
    || a.accepted_review_id!==intent.control.acceptedReviewId || a.source_submission_id!==intent.control.sourceSubmissionId || a.source_result_digest!==intent.control.sourceResultDigest
    || typeof grant.grant_id!=="string" || !/^[a-f0-9]{32}$/.test(grant.grant_id) || grant.grant_id===previous.binding.grantId || grant.execution_lifetime!==undefined
    || grant.report_correction_successor!==undefined || grant.transport_recovery!==undefined
    || !Number.isSafeInteger(grant.expires_at) || Number(grant.expires_at)<=0 || Number(grant.expires_at)>a.deadline
    || !Array.isArray(grant.allowed_tools)||grant.allowed_tools.length||!Array.isArray(grant.write_paths)||grant.write_paths.length) return fail();
  for(const key of ["run_id","task_id","client_instance_id","workspace_id","workspace_epoch","run_version","worker_epoch","model","reasoning_effort","bundle_digest","capabilities_digest"])
    if(grant[key]!==previous.grantSnapshot[key])return fail();
  return a;
}
export function teamAcceptedReviewReportPrompt(attempt: TeamRoleAttempt): string {
  const intent=attempt.acceptedReviewReport;if(!intent)return fail();
  verifyTeamAcceptedReviewReportControl(intent.control,attempt,intent.previous.terminal);
  return "The server stored your previous review decision. It did not complete your own assigned role. Use the same task, original frozen bundle and existing thread evidence to return your own complete RoleResult now. "
    + "This separate authorization permits exactly one report request and no tools. Do not repeat the review, verification, planning or file work; do not change earlier decisions or manufacture missing evidence. "
    + "If the preserved evidence cannot establish your task's completion, state that limitation accurately using the required RoleResult contract. Return only the full JSON object; stop after it.";
}
