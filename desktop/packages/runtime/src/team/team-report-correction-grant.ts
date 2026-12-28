import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamRoleAttempt } from "./team-role-attempt-store";
import { TEAM_REVIEW_CORRECTION_SCHEMA, teamReviewCorrectionAuthority, verifyTeamReviewCorrectionGrant, type TeamReviewCorrectionAuthority } from "./team-review-correction";
import { TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA, teamAcceptedReviewReportAuthority, verifyTeamAcceptedReviewReportGrant, type TeamAcceptedReviewReportAuthority } from "./team-accepted-review-report";

export interface TeamRoleResultCorrectionAuthority {
  schema: "team-report-correction/v1"; id: string; original_grant_id: string; original_model_step_id: string;
  report_digest: string; rejection_code: "team_role_evidence_required"; deadline: number; state: "ready" | "consumed" | "expired";
}
export type TeamReportCorrectionAuthority = TeamRoleResultCorrectionAuthority | TeamReviewCorrectionAuthority | TeamAcceptedReviewReportAuthority;
export function teamReportCorrectionAuthority(value: unknown): TeamReportCorrectionAuthority | undefined {
  if (value === undefined) return undefined;
  if (!value || typeof value !== "object" || Array.isArray(value)) throw Error("team_report_correction_authority_invalid");
  const v = value as Record<string, unknown>;
  if (v.schema === TEAM_REVIEW_CORRECTION_SCHEMA) return teamReviewCorrectionAuthority(v);
  if (v.schema === TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA) return teamAcceptedReviewReportAuthority(v);
  if (Object.keys(v).sort().join(",") !== "deadline,id,original_grant_id,original_model_step_id,rejection_code,report_digest,schema,state"
    || v.schema !== "team-report-correction/v1" || v.rejection_code !== "team_role_evidence_required"
    || !["id", "original_grant_id", "original_model_step_id"].every(k => typeof v[k] === "string" && /^[a-f0-9]{32}$/.test(v[k] as string))
    || typeof v.report_digest !== "string" || !/^[a-f0-9]{64}$/.test(v.report_digest)
    || !Number.isSafeInteger(v.deadline) || Number(v.deadline) <= 0 || !["ready", "consumed", "expired"].includes(String(v.state)))
    throw Error("team_report_correction_authority_invalid");
  return v as unknown as TeamReportCorrectionAuthority;
}
export function teamReportCorrectionDigest(attempt: TeamRoleAttempt): string {
  if (attempt.acceptedReviewReport) return attempt.acceptedReviewReport.control.originalReviewDigest;
  if (attempt.reviewCorrection) return attempt.reviewCorrection.control.originalReviewDigest;
  return teamBytesDigest(canonicalJSON(parseTeamJSON(attempt.reportRejections![0].terminal.resultRaw)));
}
export function teamReportCorrectionGrantGeneration(attempt: TeamRoleAttempt, authority: TeamReportCorrectionAuthority, grantId?: string): string {
  // A separate protected credential slot; native thread/history generation stays unchanged.
  return attempt.threadGeneration + ":report-correction:" + authority.id + (grantId ? ":grant:" + grantId : "");
}
export function verifyTeamReportCorrectionGrant(grant: Record<string, unknown>, attempt: TeamRoleAttempt, allowExpiredObservation = false): TeamReportCorrectionAuthority {
  if ((grant.report_correction as Record<string, unknown> | undefined)?.schema === TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA)
    return verifyTeamAcceptedReviewReportGrant(grant, attempt, allowExpiredObservation);
  if ((grant.report_correction as Record<string, unknown> | undefined)?.schema === TEAM_REVIEW_CORRECTION_SCHEMA)
    return verifyTeamReviewCorrectionGrant(grant, attempt, allowExpiredObservation);
  const authority = teamReportCorrectionAuthority(grant.report_correction), original = attempt.reportCorrection?.originalGrant ?? attempt.grant!;
  if (!authority || (authority.state !== "ready" && !(allowExpiredObservation && authority.state === "expired")) || authority.original_grant_id !== original.binding.grantId
    || authority.original_model_step_id !== attempt.reportRejections![0].terminal.modelStepId
    || authority.report_digest !== teamReportCorrectionDigest(attempt) || grant.execution_lifetime !== undefined
    || typeof grant.grant_id !== "string" || !/^[a-f0-9]{32}$/.test(grant.grant_id)
    || grant.grant_id === original.binding.grantId || !Number.isSafeInteger(grant.expires_at)
    || Number(grant.expires_at) > authority.deadline || Number(grant.expires_at) <= 0
    || !Array.isArray(grant.allowed_tools) || grant.allowed_tools.length || !Array.isArray(grant.write_paths) || grant.write_paths.length)
    throw Error("team_report_correction_authority_changed");
  for (const key of ["run_id", "task_id", "client_instance_id", "workspace_id", "workspace_epoch", "run_version", "worker_epoch", "model", "reasoning_effort", "bundle_digest", "capabilities_digest"])
    if (grant[key] !== original.grantSnapshot[key]) throw Error("team_report_correction_authority_changed");
  return authority;
}
