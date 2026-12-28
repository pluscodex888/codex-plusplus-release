import { TEAM_CONTEXT_PROTOCOL, decodeTeamControlJSON, type TeamControlRequest, type TeamControlTransport } from "./team-control-protocol";
import { typedTeamClient } from "./team-control-client";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { preparedTeamRuntimeCapabilities } from "./team-runtime-capabilities";
import { untilStopped } from "./team-handoff-ack-recovery";

export const REQUIRED_TEAM_CAPABILITIES = Object.freeze({ durableContext: false, rawHistory: false, preToolGate: false, roleThreads: false, handoffFileCAS: false, publicEventProjection: false });
export type TeamRequiredCapabilities = { readonly [K in keyof typeof REQUIRED_TEAM_CAPABILITIES]: boolean };
export interface PreparedTeamTurnLifecycle {
  runAccepted?: (accepted: Record<string, unknown>) => void;
  /** Starts only after both server acceptance and its local durable binding. */
  start?: (runId: string, signal: AbortSignal) => void;
  beforeEvents?: (runId: string, signal: AbortSignal) => Promise<void>;
  /** Original live ACK owner only; never starts a run or renews authority. */
  recoverObservationFailure?: (runId: string, error: unknown, signal: AbortSignal) => Promise<boolean>;
  projectEvents?: (runId: string, events: readonly Record<string, unknown>[]) => { sse: string; terminal: boolean };
  close?: () => void | Promise<void>;
}
export interface PreparedNewTeamTurn extends PreparedTeamTurnLifecycle {
  kind?: "newRun";
  context: TeamControlRequest;
  startBody: (receipt: Record<string, unknown>) => Uint8Array;
  startAction?: "run_start" | "evaluation_run_start";
  acceptStartResponse?: (data: Record<string, unknown>) => Record<string, unknown>;
  acceptReceipt?: (receipt: Record<string, unknown>) => void;
}
export interface PreparedAcceptedTeamTurn extends PreparedTeamTurnLifecycle {
  kind: "acceptedRun";
  acceptedRun: { runId: string };
}
/** Existing callers preparing admission retain their narrower public type. */
export type PreparedPublicTeamTurn = PreparedNewTeamTurn;
export type AnyPreparedPublicTeamTurn = PreparedNewTeamTurn | PreparedAcceptedTeamTurn;
export interface PublicTeamTurnInput {
  request: Record<string, unknown>; rawBody: string; signal: AbortSignal; compact: boolean;
  headers?: Readonly<Record<string, string | string[] | undefined>>;
}
/** Supplied only by the trusted native host. The runtime resolves the parent
 * and workspace from its accepted session, never from a Responses body. */
export interface PublicTeamSideTurnInput {
  threadId: string; parentRunId: string; messageId: string;
  input: readonly unknown[]; signal: AbortSignal;
  // Trusted local journal callback; never serialized into a model/control body.
  // Synchronous persistence must finish before these exact UTF-8 bytes are sent.
  onRunStartPrepared?: (rawBody: string) => void;
  // It must durably bind the accepted child before role execution begins.
  onRunAccepted?: (runId: string) => void;
}
export interface PublicTeamTurnPorts {
  requiredCapabilities: () => TeamRequiredCapabilities;
  /** Trusted host opt-in permits local preparation, not server admission. */
  allowTrustedPreparation?: () => boolean;
  transport: () => TeamControlTransport;
  ownerScope?: (signal: AbortSignal) => Promise<TeamOwnerScopeSnapshot>;
  assertOwnerScope?: (scope: TeamOwnerScopeSnapshot) => void;
  prepare?: (input: PublicTeamTurnInput & { ownerScope: TeamOwnerScopeSnapshot }) => Promise<AnyPreparedPublicTeamTurn>;
  prepareSideTurn?: (input: PublicTeamSideTurnInput & { ownerScope: TeamOwnerScopeSnapshot }) => Promise<AnyPreparedPublicTeamTurn>;
  // The runtime-specific projection must preserve public response/turn identity.
  // Terminal is asserted only from a verified durable server event.
  projectEvents?: (runId: string, events: readonly Record<string, unknown>[]) => { sse: string; terminal: boolean };
}

export function isPublicTeamModel(value: unknown): boolean { return typeof value === "string" && value.trim().toLowerCase().startsWith("team:"); }

/** The sole public turn branch. It never invokes an ordinary model fallback. */
export class PublicTeamTurnAdapter {
  constructor(private readonly ports: PublicTeamTurnPorts) {}
  async handle(input: PublicTeamTurnInput): Promise<Response | null> {
    if (!isPublicTeamModel(input.request.model)) return null;
    if (input.compact) return failure("team_compaction_unsupported", 409);
    if (input.request.stream === false) return failure("team_response_mode_unsupported", 409);
    return this.execute(input.signal, this.ports.prepare && (scope => this.ports.prepare!({ ...input, ownerScope: scope })));
  }
  async handleSideTurn(input: PublicTeamSideTurnInput): Promise<Response> {
    return this.execute(input.signal, this.ports.prepareSideTurn && (scope => this.ports.prepareSideTurn!({ ...input, ownerScope: scope })), true, input.onRunAccepted, input.onRunStartPrepared);
  }
  private async execute(signal: AbortSignal, prepare?: (scope: TeamOwnerScopeSnapshot) => Promise<AnyPreparedPublicTeamTurn>, sideTurn = false, onRunAccepted?: (runId: string) => void, onRunStartPrepared?: (rawBody: string) => void): Promise<Response> {
    const required = this.ports.requiredCapabilities();
    const missing = Object.keys(REQUIRED_TEAM_CAPABILITIES).filter(key => required[key as keyof TeamRequiredCapabilities] !== true);
    const needsPreparedProof = missing.length > 0;
    if ((needsPreparedProof && this.ports.allowTrustedPreparation?.() !== true) || !prepare || !this.ports.ownerScope || !this.ports.assertOwnerScope) return failure("team_runtime_capabilities_missing", 503, missing);
    let prepared: AnyPreparedPublicTeamTurn | undefined;
    const assertPrepared = () => {
      if (!needsPreparedProof) return;
      const facts = prepared && this.ports.allowTrustedPreparation?.() === true ? preparedTeamRuntimeCapabilities(prepared) : REQUIRED_TEAM_CAPABILITIES;
      const absent = Object.keys(REQUIRED_TEAM_CAPABILITIES).filter(key => facts[key as keyof TeamRequiredCapabilities] !== true);
      if (absent.length) throw new PreparedCapabilitiesMissing(absent);
    };
    try {
      if (signal.aborted) throw signal.reason;
      const transport = this.ports.transport();
      if (!(await transport.teamContextCapabilities()).includes(TEAM_CONTEXT_PROTOCOL)) return failure("team_protocol_not_negotiated", 409);
      const ownerScope = await this.ports.ownerScope(signal);
      const assertScope = this.ports.assertOwnerScope;
      const typedCall = typedTeamClient({
        teamContextCapabilities: () => transport.teamContextCapabilities(),
        teamControl: (request, signal) => {
          signal?.throwIfAborted();
          // Negotiation can await after the outer preparation check. Recheck
          // at the actual context/start send boundary, not only before it.
          if (needsPreparedProof && ["project_adopt", "project_context", "run_start", "evaluation_run_start"].includes(request.action)) assertPrepared();
          return transport.teamControl(request, signal);
        },
      });
      const call: typeof typedCall = async (...args) => { assertScope(ownerScope); const result = await typedCall(...args); assertScope(ownerScope); return result; };
      assertScope(ownerScope);
      prepared = await prepare(ownerScope);
      assertPrepared();
      const projectEvents = prepared.projectEvents ?? this.ports.projectEvents;
      if (!projectEvents) throw new Error("team_public_projection_missing");
      let accepted: Record<string, unknown>;
      if (prepared.kind === "acceptedRun") {
        if (sideTurn) throw new Error("team_side_resume_unsupported");
        // The trusted preparation has already checked the durable source and
        // current authority. Attaching an observer never replays admission.
        assertScope(ownerScope); signal.throwIfAborted();
        accepted = { run_id: prepared.acceptedRun.runId };
      } else {
        if (!["project_adopt", "project_context"].includes(prepared.context.action)) throw new Error("team_context_submission_invalid");
        if (sideTurn && prepared.context.action !== "project_context") throw new Error("team_side_project_mismatch");
        const contextResponse = await call(prepared.context.action, prepared.context.body, prepared.context, signal);
        if (contextResponse.status < 200 || contextResponse.status >= 300) { await prepared.close?.(); return upstreamResponse(contextResponse); }
        const receipt = responseData(decodeTeamControlJSON(contextResponse));
        prepared.acceptReceipt?.(receipt);
        const startBody = Buffer.from(prepared.startBody(receipt));
        assertPrepared();
        onRunStartPrepared?.(new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(startBody));
        const startAction = prepared.startAction ?? "run_start";
        if (sideTurn && startAction !== "run_start") throw Error("team_evaluation_side_turn_forbidden");
        const startResponse = await call(startAction, startBody, {}, signal);
        if (startResponse.status < 200 || startResponse.status >= 300) { await prepared.close?.(); return upstreamResponse(startResponse); }
        const startData = responseData(decodeTeamControlJSON(startResponse));
        accepted = prepared.acceptStartResponse ? prepared.acceptStartResponse(startData) : startData;
      }
      if (typeof accepted.run_id !== "string" || !/^[a-f0-9]{32}$/.test(accepted.run_id)) throw new Error("team_run_identity_invalid");
      const runId = accepted.run_id;
      prepared.runAccepted?.(accepted);
      onRunAccepted?.(runId);
      const observer = new AbortController();
      let cursor = "0";
      const lifecycle = prepared;
      let closed=false,inFlight:Promise<void>|undefined,closing:Promise<void>|undefined;
      const cleanup = () => {
        if(closing)return closing;
        closed=true;signal.removeEventListener("abort", abort);
        return closing=Promise.resolve().then(()=>lifecycle.close?.());
      };
      const abort = () => { observer.abort(signal.reason); void Promise.resolve(inFlight).then(cleanup,cleanup).catch(()=>{}); };
      signal.addEventListener("abort", abort, { once: true });
      if (signal.aborted) abort();
      else lifecycle.start?.(runId, observer.signal);
      const body = new ReadableStream<Uint8Array>({
        pull: controller => {
          inFlight=(async()=>{
          try {
            for (;;) {
              observer.signal.throwIfAborted(); if(closed)return;
              await lifecycle.beforeEvents?.(runId, observer.signal);
              let response: Awaited<ReturnType<typeof call>>;
              const io = new AbortController(), ioSignal = AbortSignal.any([observer.signal, io.signal]);
              // The existing control multiplexer has a 15-second ceiling. Keep
              // it around negotiation too, including transports ignoring abort.
              const ioTimer = setTimeout(() => io.abort(Error("team_events_timeout")), 15000);
              try {
                response = await untilStopped(call("run_events", undefined, { runId, afterSequence: cursor }, ioSignal), ioSignal);
                if (response.status < 200 || response.status >= 300)
                  throw Object.assign(new Error(`team_events_http_${response.status}`), { status: response.status });
              } catch (error) {
                clearTimeout(ioTimer);
                observer.signal.throwIfAborted();
                if (await lifecycle.recoverObservationFailure?.(runId, error, observer.signal)) continue;
                throw error;
              } finally { clearTimeout(ioTimer); }
              const data = responseData(decodeTeamControlJSON(response));
              if (!Array.isArray(data.events)) throw new Error("team_events_invalid");
              let next = BigInt(cursor);
              const events = data.events.map(event => {
                const value = responseData({ data: event });
                if (!Number.isSafeInteger(value.sequence) || Number(value.sequence) <= Number(next)) throw new Error("team_event_sequence_invalid");
                next = BigInt(value.sequence as number); return value;
              });
              if (!Number.isSafeInteger(data.cursor) || BigInt(data.cursor as number) !== next) throw new Error("team_event_cursor_invalid");
              const projected = projectEvents(runId, events);
              if (projected.sse) controller.enqueue(new TextEncoder().encode(projected.sse));
              cursor = String(next);
              if (projected.terminal) { await cleanup(); controller.close(); return; }
              if (projected.sse) return;
              await observerDelay(observer.signal);
            }
          } catch (error) { observer.abort(error); await cleanup(); controller.error(error); }
          })();return inFlight;
        },
        // Keep the durable store open until the in-flight role has stopped and
        // persisted its actual operation facts. Detach never sends run_cancel.
        cancel: async reason => { observer.abort(reason);await inFlight;await cleanup(); },
      });
      return new Response(body, { headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-store" } });
    } catch (error) {
      await prepared?.close?.();
      if (signal.aborted) throw error;
      if (error instanceof PreparedCapabilitiesMissing) return failure("team_runtime_capabilities_missing", 503, error.missing);
      return failure("team_public_turn_failed", 502);
    }
  }
}

class PreparedCapabilitiesMissing extends Error {
  constructor(readonly missing: string[]) { super("team_runtime_capabilities_missing"); }
}

function responseData(value: Record<string, unknown>): Record<string, unknown> {
  const data = value.data;
  if (!data || typeof data !== "object" || Array.isArray(data)) throw new Error("team_response_invalid");
  return data as Record<string, unknown>;
}
function failure(code: string, status: number, missing?: readonly string[]): Response {
  return Response.json({ error: { code, message: code, retryable: false, ...(missing ? { missing_capabilities: missing } : {}) } }, { status });
}
function upstreamResponse(response: { status: number; body: Uint8Array }): Response {
  return new Response(Buffer.from(response.body), { status: response.status, headers: { "Content-Type": "application/json" } });
}
function observerDelay(signal: AbortSignal): Promise<void> {
  return new Promise((resolve,reject) => {
    if (signal.aborted) { reject(signal.reason); return; }
    const abort = () => { clearTimeout(timer); reject(signal.reason); };
    const timer = setTimeout(() => { signal.removeEventListener("abort", abort); resolve(); }, 500);
    signal.addEventListener("abort", abort, { once: true });
  });
}
