import { randomUUID } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";

type Facts = Record<string, string | number | boolean | null>;
type State = { id: string; started: bigint; route: string; method: string; parent: string | null; ended: boolean };
const id = (value: unknown): string | null => typeof value === "string" && /^[A-Za-z0-9_.:-]{8,160}$/.test(value) ? value : null;
const code = (error: unknown): string | null => error !== null && typeof error === "object" && "code" in error
  && typeof error.code === "string" && /^[A-Z0-9_]{1,64}$/.test(error.code) ? error.code : null;

/** Observe private HTTP lifecycle without reading bodies or changing cancellation. */
export class AssistantHttpDiagnostics {
  private readonly instance = randomUUID();
  private sequence = 0;
  private requests = 0;
  private active = 0;
  private readonly states = new WeakMap<IncomingMessage, State>();
  constructor(private readonly sink?: (facts: Record<string, unknown>) => void) {}

  record(req: IncomingMessage, event: string, facts: Facts = {}): void {
    const state = this.states.get(req);
    if (!state || !this.sink) return;
    // Never let an unavailable diagnostic sink affect the business request.
    const monotonic = process.hrtime.bigint();
    try { this.sink({ schema: "assistant-http-lifecycle/v1", event, instance: this.instance,
      pid: process.pid, sequence: ++this.sequence, at: new Date().toISOString(), monotonicNs: monotonic.toString(),
      requestId: state.id, parentAttemptId: state.parent, route: state.route, method: state.method,
      elapsedNs: (monotonic - state.started).toString(), activeHttpRequests: this.active,
      requestComplete: req.complete, requestAborted: req.aborted, ...facts }); } catch { /* observe only */ }
  }

  observe(req: IncomingMessage, res: ServerResponse): void {
    if (!this.sink) return;
    const path = (req.url ?? "").split("?", 1)[0];
    const route = /^\/codexpp\/server-assistant\/turns\/[A-Za-z0-9_-]{1,256}\/(events|status)$/.test(path)
      ? path.endsWith("/events") ? "events" : "status"
      : path === "/codexpp/server-assistant/sessions/sync" ? "sync"
      : ["/v1/responses", "/codexpp/server-assistant/responses"].includes(path) ? "responses"
      : ["/v1/responses/compact", "/codexpp/server-assistant/responses/compact"].includes(path) ? "compact" : null;
    if (!route) return;
    const state: State = { id: `${this.instance}:${++this.requests}`, started: process.hrtime.bigint(), route,
      method: req.method ?? "", parent: id(req.headers["x-relay-attempt-id"]), ended: false };
    this.states.set(req, state); this.active++;
    this.record(req, "request_start");
    const endActive = () => { if (!state.ended) { state.ended = true; this.active--; } };
    req.once("end", () => this.record(req, "request_body_end"));
    req.once("aborted", () => this.record(req, "request_aborted"));
    req.once("error", error => this.record(req, "request_error", { errorCode: code(error) }));
    const socketEnd = () => this.record(req, "socket_peer_end");
    const socketError = (error: Error) => this.record(req, "socket_error", { errorCode: code(error) });
    const socketClose = (hadError: boolean) => {
      this.record(req, "socket_close", { hadError });
      req.socket.removeListener("end", socketEnd); req.socket.removeListener("error", socketError);
    };
    req.socket.once("end", socketEnd); req.socket.once("error", socketError); req.socket.once("close", socketClose);
    res.once("finish", () => { endActive(); this.record(req, "response_finish", { status: res.statusCode, writableFinished: res.writableFinished }); });
    res.once("close", () => { endActive(); this.record(req, "response_close", { status: res.statusCode,
      headersSent: res.headersSent, writableEnded: res.writableEnded, writableFinished: res.writableFinished,
      cause: res.writableFinished ? "normal_response_close" : "transport_closed_before_response_finish" }); });
  }
}
