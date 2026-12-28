import { typedTeamClient } from "./team-control-client";
import { redactDiagnosticString } from "../diagnostic-sanitizer";
import { decodeTeamControlJSON, type TeamControlTransport } from "./team-control-protocol";
import { parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamProtectedGrantStore } from "./team-protected-grant";
import type { TeamRoleAttempt, TeamRoleAttemptStore } from "./team-role-attempt-store";

/** A server error is not an ACK. Timeout/server-failure responses also cannot
 * establish whether the immutable report was committed before the failure.
 * "rejected" describes only this submission response, not whether an earlier
 * submission committed. Neither state authorizes replay or outbox deletion. */
export class TeamRoleResultResponseError extends Error {
  readonly deliveryState: "rejected" | "unconfirmed";
  constructor(readonly status: number, readonly code: string, message: string,
    readonly retryable?: boolean, readonly requestId?: string) {
    super(message || code); this.name = "TeamRoleResultResponseError";
    this.deliveryState = status >= 400 && status < 500 && status !== 408 ? "rejected" : "unconfirmed";
  }
}

/** Retransmits one already completed report. It never renews execution authority,
 * launches a role, or repeats a model/tool operation. The server validates both
 * the original completed step and the current assignment (or its stored ACK). */
export async function deliverTeamRoleResult(p: {
  attempt: TeamRoleAttempt; attempts: Pick<TeamRoleAttemptStore, "ackReport"> & Partial<Pick<TeamRoleAttemptStore, "recordReportRejected">>;
  grants: Pick<TeamProtectedGrantStore, "restore">; run: Record<string, unknown>;
  transport: TeamControlTransport; signal: AbortSignal; assertScope(): void;
}): Promise<Record<string, unknown>> {
  const { attempt: a, run } = p, b = a.grant?.binding;
  p.assertScope(); p.signal.throwIfAborted();
  if (a.state !== "complete" || !a.report || !a.terminal || !a.stopped || !a.grant || !b
    || run.id !== b.runId || run.client_instance_id !== b.clientInstanceId
    || run.workspace_id !== b.workspaceId || run.workspace_epoch !== b.workspaceEpoch
    || !Number.isSafeInteger(run.version) || Number(run.version) < b.runVersion
    || !Number.isSafeInteger(run.worker_epoch) || Number(run.worker_epoch) < b.workerEpoch
    || !Array.isArray(run.tasks) || !run.tasks.some(t => t?.id === b.taskId && t.role_key === b.role)) {
    throw new Error("team_role_report_scope_mismatch");
  }
  let resultRaw: string | undefined;
  const report = parseTeamJSON(a.report.bodyRaw, (path, raw) => { if (path.length === 1 && path[0] === "result") resultRaw = raw; }) as Record<string, unknown>;
  if (!report || typeof report !== "object" || Array.isArray(report)
    || Object.keys(report).sort().join(",") !== "client_instance_id,grant_id,model_step_id,result"
    || a.report.digest !== teamBytesDigest(a.report.bodyRaw) || report.grant_id !== b.grantId
    || report.client_instance_id !== b.clientInstanceId || report.model_step_id !== a.terminal.modelStepId
    || resultRaw !== a.terminal.resultRaw) throw new Error("team_role_report_changed");
  const credential = p.grants.restore(a.grant.reference.ref, b);
  if (!credential) throw new Error("team_role_report_credential_unavailable");
  // A lost ACK may be followed by a server version advance. This is only the
  // original immutable report, never a grant renewal. New API accepts a stored
  // submission by exact result digest/step; otherwise its grant fence denies it.
  // Preserve the exact frozen result bytes; token exists only in this request.
  const body = '{"grant_token":' + JSON.stringify(credential.token) + ',' + a.report.bodyRaw.slice(1);
  const abort = new AbortController(), cancel = () => abort.abort(p.signal.reason);
  p.signal.addEventListener("abort", cancel, { once: true });
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    const stopped = new Promise<never>((_, reject) => {
      abort.signal.addEventListener("abort", () => reject(abort.signal.reason), { once: true });
      timer = setTimeout(() => abort.abort(new Error("team_role_report_timeout")), 5000);
    });
    if (p.signal.aborted) cancel();
    const response = await Promise.race([typedTeamClient(p.transport)("role_result", Buffer.from(body), { runId: b.runId }, abort.signal), stopped]);
    p.assertScope(); p.signal.throwIfAborted(); abort.signal.throwIfAborted();
    const payload = decodeTeamControlJSON(response);
    if (response.status !== 200 || payload.success !== true) {
      // Diagnose only a complete, unambiguous error envelope. Retain neither
      // response bytes nor the request credential on the propagated Error.
      parseTeamJSON(new TextDecoder("utf-8", { fatal: true }).decode(response.body));
      const error = payload.error && typeof payload.error === "object" && !Array.isArray(payload.error)
        ? payload.error as Record<string, unknown> : undefined;
      const code = error?.code;
      if (typeof code === "string" && /^[a-z0-9_]{1,128}$/.test(code)
        && !/[a-f0-9]{64}/i.test(code) && !code.includes(credential.token)) {
        const message = typeof error?.message === "string"
          ? redactDiagnosticString(error.message.split(credential.token).join("[redacted]"))
            .replace(/[a-f0-9]{64}/gi, "[redacted]").replace(/Bearer\s+\S+/gi, "Bearer [redacted]")
            .replace(/<[^>]*>|[\u0000-\u001f]/g, " ").slice(0, 2000).trim() : "";
        const requestId = error?.request_id ?? payload.request_id;
        if (response.status === 422 && code === "team_role_evidence_required") {
          const raw = new TextDecoder("utf-8", { fatal: true }).decode(response.body);
          if (raw.includes(credential.token)) throw Error("team_response_contains_credential");
          p.attempts.recordReportRejected?.(a.id, a.report.digest, response.status, raw);
        }
        throw new TeamRoleResultResponseError(response.status, code, message,
          typeof error?.retryable === "boolean" ? error.retryable : undefined,
          typeof requestId === "string" && /^[A-Za-z0-9_.:-]{1,128}$/.test(requestId)
            && !/[a-f0-9]{64}/i.test(requestId) && !requestId.includes(credential.token) ? requestId : undefined);
      }
      throw new Error("team_role_report_unconfirmed");
    }
    const data = payload.data === undefined ? {} : payload.data;
    if (!data || typeof data !== "object" || Array.isArray(data)) throw new Error("team_role_report_invalid");
    const result = data as Record<string, unknown>;
    if (result.kind === "assistant_reply" && (!run.workstream_id || !run.parent_run_id
      || (result.state === "completed" ? result.completion_scope !== "turn" : result.completion_scope !== undefined && result.completion_scope !== "turn")
      || !["completed", "running", "awaiting_user", "awaiting_assistant", "needs_rebase"].includes(String(result.state)))) {
      throw new Error("team_workstream_reply_invalid");
    }
    const receiptRaw = new TextDecoder("utf-8", { fatal: true }).decode(response.body);
    parseTeamJSON(receiptRaw);
    p.attempts.ackReport(a.id, a.report.digest, receiptRaw);
    return result;
  } finally {
    if (timer) clearTimeout(timer); p.signal.removeEventListener("abort", cancel);
  }
}
