import { typedTeamClient } from "./team-control-client";
import { parseTeamJSON } from "./team-context-protocol";
import { bindTeamRoleLifetimeClock, copyTeamRoleLifetimeClock, teamRoleLifetime } from "./team-role-lifetime";
import { TEAM_CONTROL_BODY_LIMIT, type TeamControlTransport } from "./team-control-protocol";
import { dispatchDecimal, parseDispatchJSON, type DispatchInboxRecord } from "./team-dispatch-inbox-store";
import { TeamGrantRequestJournal, teamGrantPermissionList, validateTeamGrantBinding, type TeamGrantRequestFact } from "./team-grant-request-journal";

export class TeamGrantRequestError extends Error {
  constructor(readonly status: number, readonly code: string, message?: string, readonly requestId?: string) { super(message || code); }
}
/** No automatic model/tool start: returns a current execution grant only after
 * the request secret and every server response have durable matching records. */
export class TeamGrantRequestClient {
  constructor(private readonly journal: TeamGrantRequestJournal, private readonly transport: TeamControlTransport) {}
  async acquire(record: DispatchInboxRecord, capabilitiesDigest: string, signal: AbortSignal): Promise<{ request: TeamGrantRequestFact; grant: Record<string, unknown> }> {
    signal.throwIfAborted(); const existed = this.journal.find(record.id) !== undefined, request = this.journal.prepare(record, capabilitiesDigest);
    if (request.state === "claimed" || request.state === "finished" || request.state === "revoked") throw Error("team_grant_request_recovery_required");
    const token = this.journal.token(request.ref), b = request.binding, scope = b.scope;
    const original = { task_id: b.taskId, client_instance_id: scope.clientInstanceId, dispatch_id: b.dispatchId, grant_token: token };
    let grant: Record<string, unknown>;
    try { grant = await this.call(original, signal); }
    catch (error) {
      const gateClosed = error instanceof TeamGrantRequestError && error.status === 503 && error.code === "team_execution_disabled";
      if (!existed || !(error instanceof TeamGrantRequestError) || !(error.status === 409 && error.code === "team_grant_denied" || gateClosed)) throw error;
      const envelope = parseDispatchJSON(b.requestRaw) as Record<string, unknown>;
      // Encode numeric fields directly from validated decimal tokens. A JSON
      // number is required by Go; never pass them through Number/stringify.
      const recover = `{"session_id":${JSON.stringify(scope.sessionId)},"workspace_epoch":${JSON.stringify(scope.workspaceEpoch)},"run_version":${dispatchDecimal(scope.runVersion)},"worker_epoch":${dispatchDecimal(scope.workerEpoch)},"task_revision":${dispatchDecimal(b.taskRevision, true)},"bundle_digest":${JSON.stringify(envelope.bundle_digest)}}`;
      const body = JSON.stringify(original).slice(0, -1) + ',"recover_grant":' + recover + "}";
      const observed = await this.call(body, signal);
      this.journal.observe(request.ref, observed); // observation can never be claimed
      if (gateClosed) throw error; // retain facts while execution/renewal stays disabled
      grant = observed.renewal_required === true
        ? await this.call({ renew_grant_id: observed.grant_id, grant_token: token, client_instance_id: scope.clientInstanceId }, signal)
        : await this.call(original, signal);
      if (grant.grant_id !== observed.grant_id || grant.dispatch_id !== observed.dispatch_id) throw Error("team_grant_request_grant_changed");
    }
    this.journal.check(); signal.throwIfAborted(); validateTeamGrantBinding(grant, b, false);
    if (BigInt(dispatchDecimal(grant.expires_at, true)) * 1000n <= BigInt(Date.now())) throw Error("team_grant_request_expired");
    this.journal.recordGrant(request.ref, grant);
    // Existing role/tool executors use safe JS integers. Preserve full int64
    // in the journal/wire and fail closed at this legacy execution boundary.
    const executable: Record<string, unknown> = { ...grant, allowed_tools: teamGrantPermissionList(grant.allowed_tools), write_paths: teamGrantPermissionList(grant.write_paths) };
    for (const key of ["run_version", "worker_epoch", "expires_at"]) {
      const exact = dispatchDecimal(grant[key]);
      if (BigInt(exact) > BigInt(Number.MAX_SAFE_INTEGER) || key === "expires_at" && BigInt(exact) * 1000n > BigInt(Number.MAX_SAFE_INTEGER)) throw Error("team_grant_execution_integer_out_of_range");
      executable[key] = Number(exact);
    }
    copyTeamRoleLifetimeClock(grant, executable);
    return { request, grant: executable };
  }
  private async call(body: Record<string, unknown> | string, signal: AbortSignal): Promise<Record<string, unknown>> {
    this.journal.check(); signal.throwIfAborted();
    const response = await typedTeamClient(this.transport)("grant_issue", Buffer.from(typeof body === "string" ? body : JSON.stringify(body)), { runId: this.journal.scope.runId }, signal);
    this.journal.check(); signal.throwIfAborted();
    if (response.body.byteLength > TEAM_CONTROL_BODY_LIMIT) throw Error("team_grant_response_too_large");
    const raw = new TextDecoder("utf-8", { fatal: true }).decode(response.body);
    const value = parseDispatchJSON(raw) as Record<string, unknown>;
    if (!value || typeof value !== "object" || Array.isArray(value)) throw Error("team_grant_response_invalid");
    if (response.status !== 200 || value.success !== true) {
      const error = value.error as Record<string, unknown> | undefined, code = error?.code;
      const message = typeof error?.message === "string" ? error.message.replace(/[a-f0-9]{64}/gi, "[redacted]")
        .replace(/Bearer\s+\S+/gi, "Bearer [redacted]").replace(/<[^>]*>|[\u0000-\u001f]/g, " ").slice(0, 2000).trim() : undefined;
      const requestId = error?.request_id ?? value.request_id;
      throw new TeamGrantRequestError(response.status, typeof code === "string" && /^[a-z0-9_]{1,128}$/.test(code) && !/[a-f0-9]{64}/i.test(code) ? code : "team_grant_response_denied",
        message, typeof requestId === "string" && /^[A-Za-z0-9_.:-]{1,128}$/.test(requestId) && !/[a-f0-9]{64}/i.test(requestId) ? requestId : undefined);
    }
    if (!value.data || typeof value.data !== "object" || Array.isArray(value.data)) throw Error("team_grant_response_invalid");
    const grant = value.data as Record<string, unknown>;
    if (grant.execution_lifetime !== undefined) {
      // Dispatch parsing preserves int64 decimal tokens as strings. Read the
      // lifetime fields from the strict wire parser so JSON strings cannot
      // masquerade as the new protocol's safe-integer seconds.
      const wire = (parseTeamJSON(raw) as Record<string, any>).data;
      grant.execution_lifetime = teamRoleLifetime(wire.execution_lifetime);
      grant.server_now = wire.server_now;
    }
    bindTeamRoleLifetimeClock(grant, response);
    return grant;
  }
}
