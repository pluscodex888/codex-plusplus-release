import { parseTeamJSON } from "./team-context-protocol";
import { TEAM_CONTEXT_PROTOCOL, TEAM_CONTROL_BODY_LIMIT, type TeamControlResponse } from "./team-control-protocol";
import { TEAM_DISPATCH_PROTOCOL, encodeTeamDispatch, type TeamDispatchRequest, type TeamDispatchTransport } from "./team-dispatch-protocol";
import { decodeDispatchRecord, parseDispatchJSON, TeamDispatchInboxStore, type DispatchInboxRecord } from "./team-dispatch-inbox-store";

export class TeamDispatchInboxResponseError extends Error {
  constructor(readonly status: number, readonly code: string, readonly action: TeamDispatchRequest["action"]) {
    super("team_dispatch_inbox_response:" + code); // Never include server bodies/credentials in errors.
  }
}
/** Explicit operations; no watch loop, auto reconnect, execution or token journal. */
export class TeamDispatchInboxClient {
  private busy = false;
  constructor(private readonly store: TeamDispatchInboxStore, private readonly transport: TeamDispatchTransport) {}
  private async exclusive<T>(work: () => Promise<T>): Promise<T> {
    if (this.busy) throw new Error("team_dispatch_inbox_busy");
    this.busy = true;
    try { return await work(); } finally { this.busy = false; }
  }
  private async call(request: TeamDispatchRequest, signal?: AbortSignal): Promise<string> {
    this.store.assertActive(); signal?.throwIfAborted(); encodeTeamDispatch(request);
    const capabilities = await this.transport.teamContextCapabilities();
    this.store.assertActive(); signal?.throwIfAborted();
    if (!capabilities.includes(TEAM_CONTEXT_PROTOCOL) || !capabilities.includes(TEAM_DISPATCH_PROTOCOL)) throw new Error("team_protocol_not_negotiated");
    const response: TeamControlResponse = await this.transport.teamDispatch(request, signal);
    this.store.assertActive(); signal?.throwIfAborted();
    if (!Number.isInteger(response.status) || response.status < 100 || response.status > 599) throw new Error("team_dispatch_inbox_invalid");
    if (!(response.body instanceof Uint8Array) || response.body.byteLength > TEAM_CONTROL_BODY_LIMIT) throw new Error("team_dispatch_inbox_too_large");
    const raw = new TextDecoder("utf-8", { fatal: true }).decode(response.body), envelope = parseDispatchJSON(raw) as Record<string, unknown>;
    if (!envelope || typeof envelope !== "object" || Array.isArray(envelope)) throw new Error("team_dispatch_inbox_invalid");
    if (response.status < 200 || response.status >= 300 || envelope.success !== true) {
      const code = (envelope.error as Record<string, unknown> | undefined)?.code;
      throw new TeamDispatchInboxResponseError(response.status, typeof code === "string" && /^[A-Za-z0-9_]{1,128}$/.test(code) ? code : "upstream_error", request.action);
    }
    return raw;
  }
  watchOnce(signal?: AbortSignal): Promise<{ inserted: number; cursor: string }> {
    return this.exclusive(async () => {
      const cursor = this.store.cursor(), raw = await this.call(this.store.request("watch", cursor), signal);
      return this.store.acceptPage(cursor, raw);
    });
  }
  status(dispatchId: string, signal?: AbortSignal): Promise<DispatchInboxRecord> {
    return this.exclusive(async () => {
      const record = this.store.record(dispatchId);
      if (!record) throw new Error("team_dispatch_inbox_record_missing");
      const raw = await this.call(this.store.request("status", { dispatchId, taskId: record.taskId, taskRevision: record.taskRevision }), signal);
      const result = decodeDispatchRecord(dataRaw(raw), this.store.scope);
      if (result.id !== dispatchId || result.taskId !== record.taskId || result.taskRevision !== record.taskRevision || result.requestDigest !== record.requestDigest
        || result.requestRaw !== record.requestRaw) throw new Error("team_dispatch_inbox_scope_changed");
      return result;
    });
  }
  flushAcks(signal?: AbortSignal): Promise<number> {
    return this.exclusive(async () => {
      let confirmed = 0;
      for (const ack of this.store.pendingAcks().slice(0, 100)) {
        const raw = await this.call(this.store.request("ack", ack), signal);
        this.store.confirmAck(ack, dataRaw(raw)); confirmed++;
      }
      return confirmed;
    });
  }
}
function dataRaw(raw: string): string {
  let data: string | undefined;
  parseTeamJSON(raw, (path, token) => { if (path.length === 1 && path[0] === "data") data = token; });
  if (!data) throw new Error("team_dispatch_inbox_invalid"); return data;
}
