import { randomUUID } from "node:crypto";
import { TEAM_PROJECT_METADATA_PROTOCOL, isTeamProjectMetadataAction } from "./team-control-protocol";
import { recordTeamRoleLifetimeSend } from "./team-role-lifetime";
import { isTeamResultRecoveryAction, TEAM_RESULT_RECOVERY_PROTOCOL, isTeamDiagnosticAction, TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL, TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL, TEAM_TASK_BUDGET_RECOVERY_PROTOCOL } from "./team-control-protocol";
import { TEAM_DISPATCH_METHOD, TEAM_DISPATCH_CANCEL_METHOD, encodeTeamDispatch, type TeamDispatchRequest } from "./team-dispatch-protocol";
import { TEAM_CONTEXT_PROTOCOL, TEAM_CONTROL_BODY_LIMIT, TEAM_CONTROL_METHOD, TEAM_CONTROL_CANCEL_METHOD, encodeTeamControl, encodeTeamControlCancel, validateTeamControl, type TeamControlAction, type TeamControlRequest, type TeamControlResponse, type TeamControlTransport } from "./team-control-protocol";

export function typedTeamClient(transport: TeamControlTransport) {
  return async (action: TeamControlAction, body: Uint8Array | undefined, selectors: Omit<TeamControlRequest, "action" | "body"> = {}, signal?: AbortSignal): Promise<TeamControlResponse> => {
    const request = { ...selectors, action, body };
    validateTeamControl(request);
    if (action === "flow_check_claim" || action === "task_budget_recover") {
      // One fixed budget includes capability negotiation. A late negotiation
      // cannot send a claim after its caller has timed out or canceled.
      const abort = new AbortController();
      const budgetRecovery = action === "task_budget_recover";
      const errorPrefix = budgetRecovery ? "team_task_budget_recovery" : "team_flow_claim";
      let rejectStop!: (reason: unknown) => void;
      const stopped = new Promise<never>((_, reject) => { rejectStop = reject; });
      const stop = (reason: unknown) => { abort.abort(reason); rejectStop(reason); };
      const cancel = () => stop(signal?.reason ?? new Error(errorPrefix + "_canceled"));
      const timer = setTimeout(() => stop(new Error(errorPrefix + "_timeout")), budgetRecovery ? 15_000 : 9_000);
      signal?.addEventListener("abort", cancel, { once: true });
      try {
        signal?.throwIfAborted();
        return await Promise.race([(async () => {
          const capabilities = await transport.teamContextCapabilities(abort.signal);
          if (!capabilities.includes(TEAM_CONTEXT_PROTOCOL)
            || budgetRecovery && !capabilities.includes(TEAM_TASK_BUDGET_RECOVERY_PROTOCOL)) throw new Error("team_protocol_not_negotiated");
          abort.signal.throwIfAborted(); signal?.throwIfAborted();
          const response = await transport.teamControl(request, abort.signal);
          abort.signal.throwIfAborted(); signal?.throwIfAborted();
          return response;
        })(), stopped]);
      } finally { clearTimeout(timer); signal?.removeEventListener("abort", cancel); }
    }
    const capabilities = await transport.teamContextCapabilities(signal);
    const recovery = isTeamResultRecoveryAction(action) && capabilities.includes(TEAM_RESULT_RECOVERY_PROTOCOL);
    const metadata = isTeamProjectMetadataAction(action);
    if ((metadata ? !capabilities.includes(TEAM_PROJECT_METADATA_PROTOCOL) : !capabilities.includes(TEAM_CONTEXT_PROTOCOL) && !recovery)
      || action === "handoff_ack_recover" && !capabilities.includes(TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL)
      || action === "handoff_ack_validate" && !capabilities.includes(TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL)) throw new Error("team_protocol_not_negotiated");
    signal?.throwIfAborted();
    const sent = performance.now();
    const response = await transport.teamControl(request, signal);
    if (action === "grant_issue") recordTeamRoleLifetimeSend(response, sent);
    return response;
  };
}

interface Pending {
  method: number;
  urgent: boolean; diagnostic: boolean; flowClaim: boolean; chunks: Uint8Array[]; bytes: number; status?: number;
  finish: (error?: unknown, response?: TeamControlResponse) => void;
}
/** Owned by one authenticated connection. No reconnect replay or model slots. */
export class TeamControlMultiplexer {
  private pending = new Map<string, Pending>();
  private closed = false;
  constructor(private readonly send: (id: string, method: number, payload: Uint8Array) => void) {}
  get active(): boolean { return this.pending.size > 0; }

  request(request: TeamControlRequest, signal?: AbortSignal): Promise<TeamControlResponse> {
    const payload = encodeTeamControl(request);
    return this.start(payload, TEAM_CONTROL_METHOD, TEAM_CONTROL_CANCEL_METHOD, request.action === "run_cancel", signal, isTeamDiagnosticAction(request.action), request.action === "flow_check_claim");
  }

  requestDispatch(request: TeamDispatchRequest, signal?: AbortSignal): Promise<TeamControlResponse> {
    return this.start(encodeTeamDispatch(request), TEAM_DISPATCH_METHOD, TEAM_DISPATCH_CANCEL_METHOD, false, signal);
  }

  private start(payload: Uint8Array, method: number, cancelMethod: number, urgent: boolean, signal?: AbortSignal, diagnostic = false, flowClaim = false): Promise<TeamControlResponse> {
    if (this.closed) return Promise.reject(new Error("team_connection_closed"));
    if (signal?.aborted) return Promise.reject(signal.reason);
    const same = [...this.pending.values()].filter(row => row.urgent === urgent && row.diagnostic === diagnostic && row.flowClaim === flowClaim).length;
    if (same >= (urgent || diagnostic || flowClaim ? 1 : 4)) return Promise.reject(new Error("team_control_busy"));
    return new Promise((resolve, reject) => {
      const id = randomUUID();
      let settled = false;
      const abort = () => {
        try { this.send(randomUUID(), cancelMethod, encodeTeamControlCancel(id)); } catch { /* no new connection */ }
        pending.finish(signal?.reason ?? new Error("team_control_timeout"));
      };
      // The gateway cancels diagnostics at seven seconds; this local ceiling
      // also covers a missing terminal frame without waiting for the main turn.
      const timer = setTimeout(abort, diagnostic || flowClaim ? 9_000 : 15_000);
      const pending: Pending = { method, urgent, diagnostic, flowClaim, chunks: [], bytes: 0, finish: (error, response) => {
        if (settled) return;
        settled = true; clearTimeout(timer); signal?.removeEventListener("abort", abort);
        this.pending.delete(id); pending.chunks = [];
        if (error) reject(error); else resolve(response!);
      } };
      this.pending.set(id, pending);
      signal?.addEventListener("abort", abort, { once: true });
      try { this.send(id, method, payload); } catch (error) { pending.finish(error); }
    });
  }

  accept(id: string, method: number, event: { eventType?: unknown; upstreamStatus?: unknown; data?: unknown }, final: boolean): void {
    const pending = this.pending.get(id);
    if (!pending || method !== pending.method) return;
    const status = Number(event.upstreamStatus);
    if (event.eventType !== "json" || !Number.isInteger(status) || status < 100 || status > 599
      || pending.status !== undefined && pending.status !== status || !(event.data instanceof Uint8Array)) {
      pending.finish(new Error("team_control_response_invalid")); return;
    }
    pending.status = status; pending.bytes += event.data.byteLength;
    if (pending.bytes > TEAM_CONTROL_BODY_LIMIT) { pending.finish(new Error("team_control_response_too_large")); return; }
    pending.chunks.push(Uint8Array.from(event.data));
    if (final) pending.finish(undefined, { status, body: Buffer.concat(pending.chunks, pending.bytes) });
  }
  close(error: unknown = new Error("team_connection_closed")): void {
    this.closed = true;
    for (const pending of [...this.pending.values()]) pending.finish(error);
  }
}
