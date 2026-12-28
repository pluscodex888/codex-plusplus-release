import { AssistantAdmissionReceipts, type AdmissionTicket } from "./official-app-server-admission-lookup.js";
import { AssistantHttpDiagnostics } from "./assistant-http-diagnostics.js";
import { ADMISSION_NONCE_HEADER, initializationRejection } from "./official-app-server-admission-receipt.js";
import { createServer, type IncomingMessage, type Server, type ServerResponse } from "node:http";
import { createHash, timingSafeEqual } from "node:crypto";
import { readAssistantNativeAdmission, assistantNativeMaterial } from "./official-app-server-native-protocol.js";
import type { NativeStdioCapture, OfficialNativeRequestControl } from "./official-app-server-native-evidence.js";
import { LiteCallbackCatalogError } from "./current-lite-tool-catalog.js";
import {
  OfficialAppServerResponsesAdapter,
  bindOfficialHttpSession,
  officialRequestSessionId,
  officialChildThreadSessionId,
  responsesStandaloneToolOutput,
  formatResponsesSseEvent,
  type OfficialAppServerAdapterTurn,
  type ResponsesSseEvent,
} from "./official-app-server-responses-adapter.js";

type JsonObject = Record<string, unknown>;

export interface OfficialAppServerResponsesHttpServiceOptions {
  /** One adapter instance is shared for the lifetime of this service. */
  adapter: Pick<OfficialAppServerResponsesAdapter, "start" | "compactHistory" | "activeToolOutputTurn"
    | "readAccountInfo" | "compactSession" | "respondServerRequestForSession">;
  host?: string;
  port?: number;
  bearerToken: string;
  maxBodyBytes?: number;
  /** Used when a caller does not put metadata.session_id in the request. */
  defaultSessionId?: string;
  /** Optional control secret supplied by an embedding host. */
  nativeControlSecret?: string;
  /** Bounded acceptance metadata only; never current input or tool content. */
  admissionReceiptDirectory?: string;
  onAdmissionDiagnostic?: (code: string) => void;
  onHttpDiagnostic?: (detail: JsonObject) => void;
  /** Bounded, redacted authority metadata for the existing local diagnostics. */
  onNativeProof?: (detail: JsonObject) => void;
  /** Local replay retention only; never affects native thread ownership. */
  legacyRetention?: { now?: () => number; ttlMs?: number; maxBytes?: number; maxRecords?: number; statusGraceMs?: number; sweepMs?: number };
}

function object(value: unknown): value is JsonObject {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function errorMessage(value: unknown): string {
  return value instanceof Error ? value.message : String(value);
}

function errorStatus(value: unknown, fallback: number): number {
  const status = object(value) && typeof value.statusCode === "number" ? value.statusCode : undefined;
  return status !== undefined && Number.isInteger(status) && status >= 400 && status <= 599 ? status : fallback;
}

async function readBody(req: IncomingMessage, maxBytes: number): Promise<Buffer> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    const bytes = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    size += bytes.length;
    if (size > maxBytes) throw new Error("official_responses_http_body_too_large");
    chunks.push(bytes);
  }
  return Buffer.concat(chunks);
}

function sendJson(res: ServerResponse, status: number, body: JsonObject): void {
  const bytes = Buffer.from(JSON.stringify(body));
  res.statusCode = status;
  res.setHeader("content-type", "application/json");
  res.setHeader("content-length", bytes.byteLength);
  res.end(bytes);
}

function sendAccountJson(res: ServerResponse, status: number, body: unknown): void {
  const bytes = Buffer.from(JSON.stringify(body));
  res.statusCode = status;
  res.setHeader("content-type", "application/json; charset=utf-8");
  res.setHeader("cache-control", "no-store");
  res.setHeader("content-length", bytes.byteLength);
  res.end(bytes);
}

function accountError(error: unknown, secret?: string): { status: number; body: JsonObject } {
  const value = object(error) ? error : {};
  const status = typeof value.statusCode === "number" && Number.isInteger(value.statusCode) && value.statusCode >= 400 && value.statusCode <= 599 ? value.statusCode : 502;
  const code = typeof value.code === "string" && /^[a-z][a-z0-9_]{1,100}$/u.test(value.code) ? value.code : "server_assistant_account_info_failed";
  const message = (error instanceof Error ? error.message : code).split(secret ?? "\u0000").join("[REDACTED]")
    .replace(/Bearer\s+[^\s"',;}]*/giu, "Bearer [REDACTED]");
  const cause = { message, code, timeout: value.name === "TimeoutError" || value.code === "ETIMEDOUT" || value.statusCode === 408 || value.statusCode === 504,
    canceled: value.name === "AbortError" || value.code === "ABORT_ERR" };
  return { status, body: { error: { code, message, type: "server_assistant_error", server_assistant: { family: "server_assistant_failure", code, stage: "account_read", cause } } } };
}

function accountAccessError(status: number, code: string): { status: number; body: JsonObject } {
  return { status, body: { error: { code, message: code, type: "server_assistant_error", server_assistant: { family: "server_assistant_failure", code, stage: "account_read", cause: { message: code, code, timeout: false, canceled: false } } } } };
}

function loopback(address: string | undefined): boolean {
  return address === "127.0.0.1" || address === "::1" || address === "::ffff:127.0.0.1";
}

function admitted(req: IncomingMessage): boolean {
  return loopback(req.socket.remoteAddress) && req.headers.origin === undefined;
}

function sessionId(request: JsonObject, fallback?: string): string | undefined {
  return officialRequestSessionId(request) ?? fallback;
}

function responseFromEvents(events: readonly ResponsesSseEvent[]): JsonObject {
  const terminal = [...events].reverse().find(event => event.type === "response.completed" || event.type === "response.failed");
  if (terminal && object(terminal.response)) return terminal.response;
  const created = events.find(event => event.type === "response.created");
  if (created && object(created.response)) return { ...created.response, status: "in_progress" };
  return { id: "", object: "response", status: "in_progress", output: [] };
}

type LegacyTurnState = "open" | "completed" | "failed";

interface LegacyTurnRecord {
  nextEvent?: () => Promise<ResponsesSseEvent | undefined>;
  readonly runId: string;
  readonly sessionId: string;
  readonly threadId: string;
  readonly turnId: string;
  turn?: OfficialAppServerAdapterTurn;
  readonly events: string[];
  readonly waiters: Set<() => void>;
  readers?: number;
  bytes: number;
  state: LegacyTurnState;
  errorCode: string | null;
  nativeCapture?: NativeStdioCapture;
  nativeProof?: string;
  settledAt?: number;
  deliveredAt?: number;
  eventsExpired?: boolean;
}

function text(value: unknown): string | undefined {
  return typeof value === "string" && value.trim() ? value.trim() : undefined;
}

/** Adapt only Chat tool messages admitted by the legacy messages alias.
 * The canonical Responses input remains authoritative and is never rewritten.
 * Calls and actual receipts become separate ResponseItems without executing,
 * replaying, repairing missing receipts, or changing argument/result bytes. */
function legacyChatToolHistory(input: unknown): unknown {
  if (!Array.isArray(input)) return input;
  const result: unknown[] = [];
  for (const item of input) {
    if (!object(item) || item.type !== undefined) { result.push(item); continue; }
    if (item.role === "tool" && typeof item.tool_call_id === "string" && item.tool_call_id.length > 0
      && (typeof item.content === "string" || Array.isArray(item.content))) {
      const { role, content, tool_call_id, ...metadata } = item;
      result.push({ ...metadata, type: "function_call_output", call_id: tool_call_id, output: content });
      continue;
    }
    const calls = item.tool_calls;
    if (item.role !== "assistant" || !Array.isArray(calls) || calls.length === 0
      || !calls.every(call => object(call) && call.type === "function" && typeof call.id === "string" && call.id.length > 0
        && object(call.function) && typeof call.function.name === "string" && call.function.name.length > 0 && typeof call.function.arguments === "string"
        && (call.namespace === undefined || call.function.namespace === undefined || call.namespace === call.function.namespace))) {
      result.push(item); continue;
    }
    const { tool_calls, content, ...message } = item;
    if (content !== undefined && content !== null && content !== ""
      || Object.keys(message).some(key => key !== "role")) {
      result.push({ ...message, ...(content === undefined || content === null ? { content: [] } : { content }) });
    }
    for (const call of calls) {
      const { type, function: fn, ...identity } = call;
      result.push({ ...identity, ...fn, type: "function_call", call_id: call.id,
        id: call.id, name: fn.name, arguments: fn.arguments });
    }
  }
  return result;
}

/** Convert the existing server-assistant sync envelope into the isolated
 * Responses request without changing the external envelope or its headers. */
function legacyResponsesRequest(value: unknown): { request: JsonObject; sessionId: string } {
  if (!object(value)) throw Object.assign(new Error("invalid_session_sync_request"), { statusCode: 400 });
  const context = object(value.context) ? { ...value.context } : { ...value };
  const metadata = object(context.metadata) ? { ...context.metadata } : {};
  const clientMetadata = object(context.client_metadata) ? context.client_metadata : {};
  const routedSession = text(
    context.externalSessionId ?? context.session_id ?? metadata.externalSessionId ?? metadata.session_id
      ?? clientMetadata.session_id ?? clientMetadata.thread_id ?? value.templateThreadId,
  );
  const sessionId = officialChildThreadSessionId(context, routedSession) ?? routedSession;
  // CPA preserves client_metadata identities instead of adding session_id.
  // The template selects an assistant configuration; it is not the client's
  // conversation. Using it ahead of client_metadata merges independent FIFOs
  // and can strand a tool receipt behind another conversation's live turn.
  if (!sessionId) throw Object.assign(new Error("invalid_session_sync_request"), { statusCode: 400 });
  const input = context.input ?? legacyChatToolHistory(context.messages) ?? context.prompt;
  if (input === undefined) throw Object.assign(new Error("official_responses_input_required"), { statusCode: 400 });
  const request: JsonObject = { ...context, input, stream: true,
    metadata: { ...metadata, session_id: sessionId } };
  if (request.model === undefined && typeof value.targetModel === "string" && value.targetModel.trim()) request.model = value.targetModel.trim();
  delete request.externalSessionId;
  delete request.session_id;
  return { request, sessionId };
}

/**
 * Isolated Responses HTTP edge.  It is deliberately separate from the old
 * raw gateway: the adapter owns session/response state, while this class only
 * parses the official request shape and emits official-style JSON or SSE.
 *
 * A tool receipt is a control request.  It is submitted to the existing
 * adapter turn and returns a small in-progress JSON acknowledgement; it never
 * calls `nextEvent()`, so the original streaming response remains the sole
 * consumer of that turn's event queue.  No tool is executed here.
 */
export class OfficialAppServerResponsesHttpService {
  private readonly server: Server;
  private readonly legacyTurns = new Map<string, LegacyTurnRecord>();
  private readonly admissionReceipts: AssistantAdmissionReceipts;
  private readonly httpDiagnostics: AssistantHttpDiagnostics;
  private closing = false;
  private readonly retentionTimer: ReturnType<typeof setInterval>;
  private readonly retention: { now: () => number; ttlMs: number; maxBytes: number; maxRecords: number; statusGraceMs: number; sweepMs: number };

  constructor(private readonly options: OfficialAppServerResponsesHttpServiceOptions) {
    if (!options.bearerToken || !/^[A-Za-z0-9._~+\/-]{32,256}$/.test(options.bearerToken)) {
      throw new Error("assistant_bearer_token_required");
    }
    if (options.host !== undefined && options.host !== "127.0.0.1") {
      throw new Error("assistant_loopback_required");
    }
    this.retention = { now: Date.now, ttlMs: 30 * 60_000, maxBytes: 64 * 1024 * 1024,
      maxRecords: 2048, statusGraceMs: 60_000, sweepMs: 30_000, ...options.legacyRetention };
    for (const key of ["ttlMs", "maxBytes", "maxRecords", "statusGraceMs", "sweepMs"] as const)
      if (!Number.isSafeInteger(this.retention[key]) || this.retention[key] < 1) throw new Error("legacy_retention_invalid");
    this.httpDiagnostics = new AssistantHttpDiagnostics(options.onHttpDiagnostic);
    this.admissionReceipts = new AssistantAdmissionReceipts({ secret: options.nativeControlSecret ?? options.bearerToken,
      directory: options.admissionReceiptDirectory, retainsTurn: turnId => this.legacyTurns.has(turnId),
      onDiagnostic: options.onAdmissionDiagnostic });
    this.server = createServer((req, res) => {
      this.httpDiagnostics.observe(req, res);
      // This private CPA -> assistant hop is not the official model transport.
      // Do not pool a completed response: Node closes idle sockets after its
      // keep-alive timeout (+ buffer), while the caller can concurrently lease
      // that socket for a non-replayable POST and receive EOF before headers.
      // Closing after the response preserves long-running SSE/body delivery;
      // it neither cancels an active turn nor retries an uncertain dispatch.
      res.shouldKeepAlive = false;
      void this.handle(req, res).catch(error => {
        this.httpDiagnostics.record(req, "handler_error", { status: errorStatus(error, 502) });
        if (!res.headersSent) sendJson(res, errorStatus(error, 502), { error: error instanceof LiteCallbackCatalogError
          ? error.clientError : object(error) && object(error.officialError) ? error.officialError : errorMessage(error) });
        else res.destroy();
      }).finally(() => this.httpDiagnostics.record(req, "handler_returned", { responseEnded: res.writableEnded, responseDestroyed: res.destroyed }));
    });
    this.retentionTimer = setInterval(() => this.sweepLegacy(), this.retention.sweepMs);
    this.retentionTimer.unref();
  }

  async start(): Promise<string> {
    const host = "127.0.0.1";
    await new Promise<void>((resolve, reject) => {
      const onError = (error: Error) => { this.server.off("listening", onListening); reject(error); };
      const onListening = () => { this.server.off("error", onError); resolve(); };
      this.server.once("error", onError);
      this.server.once("listening", onListening);
      this.server.listen(this.options.port ?? 0, host);
    });
    const address = this.server.address();
    if (!address || typeof address === "string") throw new Error("official_responses_http_address_unavailable");
    return `http://${host}:${address.port}`;
  }

  async stop(): Promise<void> {
    if (this.closing) return;
    this.closing = true;
    await new Promise<void>(resolve => this.server.close(() => resolve()));
    clearInterval(this.retentionTimer);
    this.sweepLegacy();
  }

  private sweepLegacy(): void {
    const now = this.retention.now();
    let retainedBytes = 0;
    for (const [id, record] of this.legacyTurns) {
      // state can be terminal while proof generation / event collection still
      // runs. Only the producer's finally grants permission to retire data.
      if (record.settledAt !== undefined && !record.readers && now - record.settledAt >= this.retention.ttlMs) {
        record.events.length = 0;
        this.legacyTurns.delete(id);
      } else if (!record.eventsExpired) retainedBytes += record.bytes;
    }
    for (const [id, record] of this.legacyTurns) {
      if (record.settledAt === undefined || record.readers || record.deliveredAt === undefined) continue;
      if (retainedBytes > this.retention.maxBytes && !record.eventsExpired) {
        retainedBytes -= record.bytes;
        record.events.length = 0;
        record.eventsExpired = true;
      }
      // CPA may need /status after reading SSE (e.g. a proxy drops trailers).
      // Preserve the small terminal receipt even when its replay body expires.
      if (this.legacyTurns.size > this.retention.maxRecords && now - record.deliveredAt >= this.retention.statusGraceMs) {
        if (!record.eventsExpired) retainedBytes -= record.bytes;
        record.events.length = 0;
        this.legacyTurns.delete(id);
      }
    }
  }

  private authorized(req: IncomingMessage): boolean {
    if (!admitted(req)) return false;
    const value = req.headers.authorization;
    if (!value || !/^Bearer [A-Za-z0-9._~+\/-]{32,256}$/i.test(value)) return false;
    const digest = (token: string) => createHash("sha256").update(token).digest();
    return timingSafeEqual(digest(this.options.bearerToken), digest(value.slice(7)));
  }

  private notifyLegacy(record: LegacyTurnRecord): void {
    for (const wake of record.waiters) wake();
    record.waiters.clear();
  }

  private nativeControl(raw: Buffer, req: IncomingMessage, kind: "reply" | "compact", value: JsonObject): OfficialNativeRequestControl | undefined {
    const secret = this.options.nativeControlSecret;
    const admission = readAssistantNativeAdmission(raw, req.headers["x-aiopentool-assistant-native-control"], secret, kind);
    const context = object(value.context) ? value.context : value;
    const material = assistantNativeMaterial(admission, value.server_assistant_native_input,
      value.targetModel ?? context.model, value.server_assistant_native_candidates);
    return material && secret ? { material, secret } : undefined;
  }

  private observeNativeProof(proof: string): void {
    try {
      const p: unknown = JSON.parse(Buffer.from(proof.split(".")[0], "base64url").toString("utf8"));
      if (!object(p) || p.version !== 3 || p.transport !== "official_app_server_stdio") return;
      this.options.onNativeProof?.({ event: "native_stdio_authority_completed", version: p.version, kind: p.kind,
        request_id: p.request_id, control_sha256: p.control_sha256, body_sha256: p.body_sha256,
        domain: p.domain, model: p.model, selected: p.selected, selected_candidate_id: p.selected_candidate_id,
        selected_source_input_sha256: p.selected_source_input_sha256, output_sha256: p.output_sha256,
        execution: p.execution, run_id: p.run_id, turn_id: p.turn_id,
        proof_sha256: createHash("sha256").update(proof).digest("hex") });
    } catch { /* Diagnostics must never change a completed business response. */ }
  }

  private waitLegacy(record: LegacyTurnRecord): Promise<void> {
    if (record.state !== "open") return Promise.resolve();
    return new Promise(resolve => record.waiters.add(resolve));
  }

  private async consumeLegacy(record: LegacyTurnRecord): Promise<void> {
    let completedOutput = false;
    try {
      for (;;) {
        const event = await record.nextEvent!();
        if (!event) break;
        const chunk = formatResponsesSseEvent(event);
        if (event.type === "response.completed") completedOutput = true;
        record.events.push(chunk);
        record.bytes += Buffer.byteLength(chunk);
        if (event.type === "response.failed") {
          record.state = "failed";
          record.errorCode = "official_response_failed";
        } else if (event.type === "response.completed" && !record.nativeCapture) {
          record.state = "completed";
        }
        this.notifyLegacy(record);
      }
      if (record.state === "open") {
        if (!completedOutput) {
          record.state = "failed";
          record.errorCode = "official_response_terminal_missing";
          return;
        }
        if (record.nativeCapture && completedOutput) {
          const sha = createHash("sha256");
          for (const chunk of record.events) sha.update(chunk);
          const proof = await record.nativeCapture.complete(sha.digest("hex"), { runId: record.runId, turnId: record.turnId });
          if (proof) { record.nativeProof = proof; this.observeNativeProof(proof); }
        }
        record.state = "completed";
      }
    } catch (error) {
      record.state = "failed";
      record.errorCode = object(error) && typeof error.code === "string" ? error.code : "legacy_event_stream_failed";
    } finally {
      record.settledAt = this.retention.now();
      // A paused tool handoff may still belong to the adapter. Drop our copy,
      // never close/interrupt the handle or release its continuation lease.
      record.turn = undefined;
      record.nextEvent = undefined;
      record.nativeCapture = undefined;
      this.notifyLegacy(record);
      this.sweepLegacy();
    }
  }

  private async startLegacy(value: unknown, native?: OfficialNativeRequestControl, signal?: AbortSignal): Promise<JsonObject> {
    this.sweepLegacy();
    const { request, sessionId } = legacyResponsesRequest(value);
    const turn = await this.options.adapter.start(request, native, signal);
    // The adapter can withdraw an unentered FIFO slot. Once native start
    // has been sent, retain this same turn and its journal even if the
    // admission HTTP connection disappeared while awaiting the receipt.
    const turnId = text(turn.turnId);
    if (!turnId) throw Object.assign(new Error("official_response_turn_id_unavailable"), { statusCode: 502 });
    // A tool receipt can advance the same live handle to another native turn.
    // Keep its existing queue consumer and stream identity; a second consumer
    // would split the original response's events between two HTTP records.
    const existing = [...this.legacyTurns.values()].find(record => record.turn === turn
      && record.turnId === turnId && record.state === "open");
    if (existing) return { externalSessionId: sessionId, threadId: existing.threadId,
      turnId: existing.turnId, status: "accepted" };
    const record: LegacyTurnRecord = {
      runId: turnId,
      sessionId,
      threadId: turn.threadId,
      turnId,
      turn,
      nextEvent: turn.captureEventReader?.() ?? (() => turn.nextEvent()),
      events: [],
      waiters: new Set(),
      bytes: 0,
      state: "open",
      errorCode: null,
      ...(native && turn.nativeCapture?.controlSha256 === native.material.controlSha256 ? { nativeCapture: turn.nativeCapture } : {}),
    };
    this.legacyTurns.set(turnId, record);
    void this.consumeLegacy(record);
    return { externalSessionId: sessionId, threadId: record.threadId, turnId, status: "accepted",
      ...(record.nativeCapture ? { nativeControlSHA256: record.nativeCapture.controlSha256 } : {}) };
  }

  private async handleLegacyEvents(req: IncomingMessage, res: ServerResponse, turnId: string): Promise<void> {
    const record = this.legacyTurns.get(turnId);
    if (!record) { sendJson(res, 404, { error: { code: "raw_stream_not_found" } }); return; }
    if (record.eventsExpired) { sendJson(res, 410, { error: { code: "raw_stream_expired" } }); return; }
    const url = new URL(req.url ?? "/", "http://127.0.0.1");
    if ([...url.searchParams].some(([key, value]) => key !== "offset" || value !== "0")) {
      sendJson(res, 400, { error: { code: "raw_stream_resume_unsupported" } }); return;
    }
    res.writeHead(200, { "content-type": "text/event-stream; charset=utf-8", "cache-control": "no-store",
      "connection": "close", "x-accel-buffering": "no", "X-Codexpp-Raw-Run-Id": record.runId,
      "trailer": "X-Codexpp-Raw-State, X-Codexpp-Raw-Bytes, X-Codexpp-Raw-Error" });
    res.flushHeaders();
    record.readers = (record.readers ?? 0) + 1;
    this.httpDiagnostics.record(req, "stream_attached", { turnId: record.turnId, state: record.state, readers: record.readers });
    let detached = false;
    let fullyWritten = false;
    const detach = () => {
      if (detached) return;
      detached = true;
      record.readers = Math.max(0, (record.readers ?? 1) - 1);
      this.httpDiagnostics.record(req, "stream_detached", { turnId: record.turnId, state: record.state, readers: record.readers,
        responseDestroyed: res.destroyed, responseEnded: res.writableEnded, nativeCancelRequested: false });
      // A normal tool handoff/completion already ended this journal. Only an
      // abandoned open journal with no remaining reader owns cancellation.
      // A reader owns only its HTTP subscription. A disconnected transport
      // does not authorize interrupting an accepted native turn. Keep the
      // existing producer and journal; never start or answer tools here.
      this.notifyLegacy(record);
      if (fullyWritten) record.deliveredAt = this.retention.now();
      this.sweepLegacy();
    };
    res.once("close", detach);
    try {
      let offset = 0;
      while (!res.destroyed) {
        while (offset < record.events.length && !res.destroyed) {
          if (!res.write(record.events[offset++])) await new Promise<void>(resolve => {
            const done = () => { res.removeListener("drain", done); res.removeListener("close", done); resolve(); };
            res.once("drain", done); res.once("close", done);
          });
        }
        if (record.state !== "open" || res.destroyed) break;
        await this.waitLegacy(record);
      }
      if (!res.destroyed) {
        fullyWritten = true;
        res.addTrailers({ "X-Codexpp-Raw-State": record.state, "X-Codexpp-Raw-Bytes": String(record.bytes),
          ...(record.errorCode ? { "X-Codexpp-Raw-Error": record.errorCode } : {}) });
        res.end();
      }
    } finally {
      res.removeListener("close", detach);
      detach();
    }
  }

  private handleLegacyStatus(res: ServerResponse, turnId: string): void {
    const record = this.legacyTurns.get(turnId);
    if (!record) { sendJson(res, 404, { error: { code: "raw_stream_not_found" } }); return; }
    sendJson(res, 200, { runId: record.runId, turnId: record.turnId, bytes: record.bytes, state: record.state, errorCode: record.errorCode,
      ...(record.nativeProof ? { nativeProof: record.nativeProof } : {}) });
  }

  private async handle(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const path = new URL(req.url ?? "/", "http://127.0.0.1").pathname;
    const accountPath = path === "/codexpp/server-assistant/account/models" || path === "/codexpp/server-assistant/account/quota";
    if (accountPath) {
      let access: { status: number; body: JsonObject } | undefined;
      if (this.closing || !this.authorized(req)) access = accountAccessError(403, "local_service_only");
      else if (req.method !== "GET") access = accountAccessError(405, "get_required");
      if (access) { sendAccountJson(res, access.status, access.body); return; }
      try {
        const kind = path.endsWith("/models") ? "models" : "quota";
        sendAccountJson(res, 200, await this.options.adapter.readAccountInfo(kind));
      } catch (error) {
        const failure = accountError(error, this.options.bearerToken);
        sendAccountJson(res, failure.status, failure.body);
      }
      return;
    }
    if (this.closing || !this.authorized(req)) { sendJson(res, 404, { error: "not_found" }); return; }
    if (req.method === "GET" && path === "/health") {
      sendJson(res, 200, { ok: true, transport: "official-app-server", interface: "responses+sse" });
      return;
    }
    if (await this.admissionReceipts.handleLookup(req, res)) return;
    const legacySyncPath = "/codexpp/server-assistant/sessions/sync";
    const legacyEvents = /^\/codexpp\/server-assistant\/turns\/([A-Za-z0-9_-]{1,256})\/events(?:\?offset=0)?$/.exec(req.url ?? "");
    const legacyStatus = /^\/codexpp\/server-assistant\/turns\/([A-Za-z0-9_-]{1,256})\/status$/.exec(req.url ?? "");
    if (req.method === "POST" && path === legacySyncPath) {
      const admission = new AbortController();
      const disconnected = (cause: string) => { if (!res.writableEnded && !admission.signal.aborted) {
        this.httpDiagnostics.record(req, "admission_abort_requested", { cause });
        admission.abort(new Error("official_admission_disconnected"));
      } };
      const requestAborted = () => disconnected("request_aborted");
      // The admission response is only a receipt. Once the request body has
      // been read, a peer closing that receipt withdraws work still waiting
      // for the session FIFO while an already-dispatched turn remains
      // recoverable through its admission receipt and event endpoints.
      const responseClosed = () => {
        if (!res.writableEnded) {
          this.httpDiagnostics.record(req, "admission_response_closed", { responseDestroyed: res.destroyed });
          // The adapter keeps an already-dispatched native turn alive. Its
          // admission signal only withdraws a request that is still waiting
          // for the session FIFO, which is the case this close event needs to
          // release.
          disconnected("response_closed");
        }
      };
      req.once("aborted", requestAborted);
      // Once the request body is complete, peer loss closes the response rather
      // than aborting IncomingMessage. Withdraw only work still in the FIFO;
      // the adapter retains already-dispatched turns and their receipt journal.
      res.once("close", responseClosed);
      let raw: Buffer | undefined;
      let admissionTicket: AdmissionTicket | undefined;
      try {
        raw = await readBody(req, this.options.maxBodyBytes ?? 128 * 1024 * 1024);
        req.removeListener("aborted", requestAborted);
        const parsed = JSON.parse(raw.toString("utf8")) as unknown;
        const registration = this.admissionReceipts.begin(req.headers[ADMISSION_NONCE_HEADER], raw);
        if (registration.duplicate) { sendJson(res, 409, { error: { code: "admission_attempt_already_seen" } }); return; }
        admissionTicket = registration.ticket;
        const result = await this.startLegacy(parsed, object(parsed) ? this.nativeControl(raw, req, "reply", parsed) : undefined, admission.signal);
        this.httpDiagnostics.record(req, "admission_accepted", { turnId: String(result.turnId), threadId: String(result.threadId),
          signalAborted: admission.signal.aborted, responseDestroyed: res.destroyed });
        this.admissionReceipts.accepted(admissionTicket, result);
        if (!res.destroyed) sendJson(res, 200, result);
      } catch (error) {
        this.admissionReceipts.unknown(admissionTicket);
        if (!res.destroyed) {
          const rejected = raw && initializationRejection(error, raw, req.headers[ADMISSION_NONCE_HEADER],
            this.options.nativeControlSecret ?? this.options.bearerToken, legacySyncPath, admission.signal);
          if (rejected) sendJson(res, rejected.status, rejected.body);
          else if (error instanceof LiteCallbackCatalogError) {
            sendJson(res, error.statusCode, { error: error.clientError });
          } else sendJson(res, errorStatus(error, 400), { error: { code: errorMessage(error) } });
        }
      } finally {
        req.removeListener("aborted", requestAborted);
        res.removeListener("close", responseClosed);
      }
      return;
    }
    if (req.method === "GET" && legacyEvents) { await this.handleLegacyEvents(req, res, legacyEvents[1]); return; }
    if (req.method === "GET" && legacyStatus) { this.handleLegacyStatus(res, legacyStatus[1]); return; }
    const compactPath = path === "/codexpp/server-assistant/responses/compact" || path === "/v1/responses/compact";
    const raw = await readBody(req, this.options.maxBodyBytes ?? 128 * 1024 * 1024);
    if (req.method === 'POST' && (compactPath || path === '/v1/responses' || path === '/codexpp/server-assistant/responses')) {
    }
    let request: JsonObject;
    try {
      const parsed: unknown = JSON.parse(raw.toString("utf8"));
      if (!object(parsed)) throw new Error("official_responses_request_invalid");
      request = parsed;
      bindOfficialHttpSession(request, req.headers);
    } catch (error) {
      sendJson(res, 400, { error: errorMessage(error) });
      return;
    }
    if (compactPath) {
      if (req.method !== "POST") { sendJson(res, 405, { error: { code: "post_required" } }); return; }
      const abort = new AbortController();
      const disconnected = () => { if (!res.writableEnded) abort.abort(new Error("official_compact_client_disconnected")); };
      res.once("close", disconnected);
      try {
        const native = this.nativeControl(raw, req, "compact", request);
        if (native) native.onProof = proof => {
          res.setHeader("X-AiOpenTool-Assistant-Native-Proof", proof);
          this.observeNativeProof(proof);
        };
        sendJson(res, 200, await this.options.adapter.compactHistory(request, abort.signal, native));
      }
      catch (error) {
        if (error instanceof LiteCallbackCatalogError) {
          if (!res.destroyed) sendJson(res, error.statusCode, { error: error.clientError });
          return;
        }
        const value = object(error) ? error : {};
        if (object(value.officialError)) {
          if (!res.destroyed) sendJson(res, errorStatus(error, 502), { error: value.officialError });
          return;
        }
        const code = typeof value.code === "string" ? value.code : "official_compact_failed";
        if (!res.destroyed) sendJson(res, errorStatus(error, 502), { error: { code, message: code, type: "server_assistant_error",
          server_assistant: { family: "server_assistant_failure", code, stage: "compaction",
            generation_outcome: value.generation_outcome ?? "not_started" } } });
      } finally { res.removeListener("close", disconnected); }
      return;
    }
    if (req.method === "POST" && path === "/control/server-request") {
      const session = typeof request.session_id === "string" ? request.session_id : undefined;
      const requestId = typeof request.request_id === "string" || typeof request.request_id === "number" ? request.request_id : undefined;
      if (!session || requestId === undefined || (request.error !== undefined && !object(request.error))) {
        sendJson(res, 400, { error: "official_server_request_response_invalid" });
        return;
      }
      try {
        await this.options.adapter.respondServerRequestForSession(session, requestId, request.result, object(request.error) ? request.error : undefined);
        sendJson(res, 200, { ok: true, request_id: requestId });
      } catch (error) {
        sendJson(res, errorStatus(error, 409), { error: errorMessage(error) });
      }
      return;
    }
    if (req.method === "POST" && path === "/control/compact") {
      const session = typeof request.session_id === "string" ? request.session_id : undefined;
      if (!session) {
        sendJson(res, 400, { error: "official_compact_session_id_required" });
        return;
      }
      try {
        const result = await this.options.adapter.compactSession(session);
        sendJson(res, 200, { ok: true, result });
      } catch (error) {
        sendJson(res, errorStatus(error, 409), { error: errorMessage(error) });
      }
      return;
    }
    if (req.method !== "POST" || path !== "/v1/responses") { sendJson(res, 404, { error: "not_found" }); return; }
    const hasPrevious = request.previous_response_id !== undefined || request.previousResponseId !== undefined;
    if (!hasPrevious && !sessionId(request, this.options.defaultSessionId)) {
      sendJson(res, 400, { error: "official_responses_session_id_required" });
      return;
    }
    const toolReceipt = responsesStandaloneToolOutput(request);
    const activeToolTurn = toolReceipt !== undefined ? this.options.adapter.activeToolOutputTurn(request) : undefined;
    const previousPhaseTurnId = activeToolTurn?.turnId;
    const stream = request.stream === true;
    let turn: OfficialAppServerAdapterTurn;
    try { turn = await this.options.adapter.start(request); }
    catch (error) {
      const rejected = initializationRejection(error, raw, req.headers[ADMISSION_NONCE_HEADER],
        this.options.nativeControlSecret ?? this.options.bearerToken, path);
      if (rejected && !res.destroyed) { sendJson(res, rejected.status, rejected.body); return; }
      throw error;
    }
    if (activeToolTurn && turn.turnId === previousPhaseTurnId) {
      // The active streaming turn owns the queue.  Do not consume it here.
      const id = typeof request.response_id === "string" ? request.response_id
        : typeof request.previous_response_id === "string" ? request.previous_response_id : undefined;
      sendJson(res, 200, { id: id ?? null, object: "response", status: "in_progress", output: [] });
      return;
    }
    const nextEvent = turn.captureEventReader?.() ?? (() => turn.nextEvent());
    if (!stream) {
      const events: ResponsesSseEvent[] = [];
      for (;;) {
        const event = await nextEvent();
        if (!event) break;
        events.push(event);
        if (event.type === "response.completed" || event.type === "response.failed") break;
      }
      sendJson(res, 200, responseFromEvents(events));
      return;
    }
    res.statusCode = 200;
    res.setHeader("content-type", "text/event-stream");
    res.setHeader("cache-control", "no-cache");
    res.setHeader("connection", "close");
    res.flushHeaders();
    let disconnected = false;
    let responsePhaseCompleted = false;
    res.once("close", () => {
      // Transport detachment changes only this subscriber. The existing
      // consumer drains the accepted native turn without writing to it.
      if (!responsePhaseCompleted) disconnected = true;
    });
    for (;;) {
      const event = await nextEvent();
      if (!event) { responsePhaseCompleted = true; break; }
      if (!disconnected && !res.destroyed && !res.write(formatResponsesSseEvent(event))) {
        // A full socket buffer is backpressure, not the end of this phase.
        // Preserve all remaining items and its terminal event for the caller.
        const drained = await new Promise<boolean>(resolve => {
          const finish = (ok: boolean) => {
            res.off("drain", onDrain); res.off("close", onClose); res.off("error", onClose);
            resolve(ok);
          };
          const onDrain = () => finish(true);
          const onClose = () => finish(false);
          res.once("drain", onDrain); res.once("close", onClose); res.once("error", onClose);
          if (res.destroyed) finish(false);
        });
        if (!drained) disconnected = true;
      }
      if (event.type === "response.completed" || event.type === "response.failed") { responsePhaseCompleted = true; break; }
    }
    if (!res.destroyed && !res.writableEnded) res.end();
  }
}
