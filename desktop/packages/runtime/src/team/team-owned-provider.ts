import { createServer, type Server } from "node:http";
import { randomBytes } from "node:crypto";
import { once } from "node:events";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, TeamContextError } from "./team-context-protocol";
import type { TeamProviderHistory } from "./team-provider-history";
import { verifyTeamRoleLifetimeBinding, type TeamRoleLifetime } from "./team-role-lifetime";
import { teamReportCorrectionAuthority, type TeamReportCorrectionAuthority } from "./team-report-correction-grant";
import { teamTransportRecoveryAuthority, type TeamTransportRecoveryAuthority } from "./team-not-forwarded-recovery";
import { teamReportSuccessorAuthority, type TeamReportSuccessorAuthority } from "./team-report-successor";

export interface TeamDynamicTool { type: "function"; name: string; logicalName?: string; description: string; inputSchema: unknown }
export interface TeamModelGrant {
  execution_lifetime?: TeamRoleLifetime;
  report_correction?: TeamReportCorrectionAuthority;
  report_correction_successor?: TeamReportSuccessorAuthority;
  transport_recovery?: TeamTransportRecoveryAuthority;
  visual_execution?: import("./team-visual-operation-start").TeamVisualExecution;
  run_id: string; task_id: string; grant_id: string; grant_token: string; client_instance_id: string;
  model: string; reasoning_effort: string; bundle_digest: string;
}
export interface TeamOwnedProviderPorts {
  grant: TeamModelGrant;
  tools: readonly TeamDynamicTool[];
  /** A per-turn restriction; it can remove, never expand, the frozen tools. */
  allowTools?(): boolean;
  assertAuthority(): void;
  nextStepIdempotencyKey(): string;
  forward(body: string, signal: AbortSignal): Promise<Response>;
  /** An explicitly admitted saved response. Never reserve or resend its step. */
  recoverResponse?(body: string, signal: AbortSignal): Promise<Response | undefined>;
  onStep?(id: string): void;
  onCompletedResponse?(stepId: string, responseRaw: string, outputRaw: readonly string[]): void;
  onResponseObservation?(value:{requestKey:string;stepId:string|null;status:number;body:string;complete:boolean}, sentRequestBodyRaw: string):void;
  onLocalRejection?(value: TeamOwnedProviderRejection): void;
  /** The cold recovery path previews history without replacing its pending key. */
  prepareHistory?(nativeRaw: readonly string[], key: string): string;
  beforeForward?(body: string, signal: AbortSignal): Promise<void>;
  /** Trusted recovery adapter only; the provider revalidates capability and
   * tool restrictions after rebinding the saved payload to current authority. */
  retainedRequest?(prepared: string, requestKey: string): string;
  history?: TeamProviderHistory;
}
const LIMIT = 8 * 1024 * 1024;
// Only fixed local codes may enter diagnostics. Never serialize arbitrary
// exception messages, provider bodies, paths, credentials or stack traces.
const rejectionReasons = new Set([
  "team_model_request_too_large", "team_model_grant_mismatch", "team_provider_closed",
  "team_model_step_invalid", "team_model_step_missing", "team_model_response_too_large",
  "team_model_terminal_missing", "team_model_terminal_invalid", "team_model_item_invalid",
  "team_model_item_identity_changed", "team_model_tool_denied", "team_model_tool_namespace_denied",
  "team_model_builtin_tool_denied", "team_model_arguments_changed", "team_model_tool_delta_invalid",
  "team_model_tool_arguments_invalid", "team_model_event_after_terminal", "team_model_event_denied",
  "team_model_upstream_event_invalid",
  "team_model_early_output_denied", "team_model_request_requires_reconciliation",
  "team_native_history_prefix_shortened", "team_native_history_prefix_changed",
  "team_native_history_projection_changed", "team_image_reply_changed", "team_model_history_step_changed", "team_history_too_large",
  "team_model_transport_fact_changed", "team_model_transport_scope_changed",
  "team_role_attempt_not_forwarded_projection_changed", "team_not_forwarded_activation_denied",
  "team_not_forwarded_turn_unverified", "team_role_attempt_not_forwarded_activation_changed",
  "team_completed_response_activation_denied", "team_completed_response_turn_unverified", "team_completed_response_history_unverified",
  "team_role_attempt_completed_response_projection_changed", "team_role_attempt_completed_response_delivery_unknown",
  "team_role_attempt_completed_response_activation_changed", "team_completed_response_activation_required",
  "team_delivered_rejection_projection_changed", "team_delivered_rejection_activation_denied", "team_delivered_rejection_turn_unverified",
  "team_delivered_rejection_history_unverified", "team_delivered_rejection_activation_required",
  "team_role_attempt_delivered_rejection_projection_changed", "team_role_attempt_delivered_rejection_activation_changed",
  "team_role_attempt_delivered_rejection_send_unknown",
  "team_report_correction_history_unverified", "team_report_correction_prompt_changed", "team_report_correction_exhausted",
  "team_report_correction_turn_unverified", "team_role_attempt_report_correction_changed", "team_report_correction_clock_invalid",
  "team_report_preparation_input_changed",
  "team_report_successor_exhausted", "team_report_successor_turn_unverified", "team_report_successor_unverified",
  "team_report_successor_activation_denied", "team_report_successor_activation_required", "team_report_successor_ack_unconfirmed",
  "team_role_attempt_report_successor_projection_changed", "team_role_attempt_report_successor_activation_changed",
  "team_role_attempt_report_successor_reconciliation_required", "team_role_attempt_report_successor_send_unknown",
  "team_role_attempt_report_successor_expired", "team_role_attempt_report_successor_history_changed",
]);
type ProviderPhase = "request" | "prepare" | "authority" | "tool_serialization" | "forward"
  | "before_forward" | "response" | "response_authority" | "response_tool_serialization" | "validate_response" | "commit_response" | "reply";
export interface TeamOwnedProviderRejection { reason: string; phase: ProviderPhase; forwardInvoked: boolean; observedAtMs: number }
export function validTeamOwnedProviderRejection(value: TeamOwnedProviderRejection): boolean {
  return Object.keys(value).sort().join(",") === "forwardInvoked,observedAtMs,phase,reason"
    && (rejectionReasons.has(value.reason) || value.reason === "team_owned_provider_rejected")
    && ["request", "prepare", "authority", "tool_serialization", "before_forward", "forward", "response", "response_authority",
      "response_tool_serialization", "validate_response", "commit_response", "reply"].includes(value.phase)
    && typeof value.forwardInvoked === "boolean" && Number.isSafeInteger(value.observedAtMs) && value.observedAtMs > 0;
}

function providerRejectionReason(error: unknown): string {
  try {
    // Do not execute a custom message getter while handling another failure.
    const message = error instanceof Error ? Object.getOwnPropertyDescriptor(error, "message")?.value : undefined;
    if (typeof message === "string" && rejectionReasons.has(message)) return message;
  } catch { /* Uninspectable failures retain the stable generic reason. */ }
  return "team_owned_provider_rejected";
}

/** A private provider boundary for an owned app-server. Runtime feature flags
 * are advisory: only approved dynamic calls may cross back into that runtime.
 */
export class TeamOwnedProvider {
  readonly token = randomBytes(32).toString("hex");
  private server?: Server;
  private active = false;
  private closed = false;
  private activeRequest?: Promise<void>;
  private abort?: AbortController;
  private stepKey?: string;
  constructor(private readonly ports: TeamOwnedProviderPorts, private readonly serialToolCallsReady?: () => void) {
    if (ports.tools.some(tool => !/^team_[a-z0-9_]+$/.test(tool.name))
      || new Set(ports.tools.map(tool => tool.name)).size !== ports.tools.length) throw new Error("team_dynamic_tool_invalid");
  }
  async listen(): Promise<string> {
    if (this.closed || this.server) throw new Error("team_provider_closed");
    const server = createServer(async (req, res) => {
      if (this.closed) { res.writeHead(503).end(); return; }
      if (req.url !== "/v1/responses" || req.method !== "POST" || req.headers.authorization !== `Bearer ${this.token}`) { res.writeHead(403).end(); return; }
      if (this.active) { res.writeHead(409).end(); return; }
      this.active = true;
      let joined!: () => void;
      const request = this.activeRequest = new Promise<void>(resolve => { joined = resolve; });
      const abort = this.abort = new AbortController();
      const disconnect = () => { if (!res.writableEnded) abort.abort(); };
      res.on("close", disconnect);
      let phase: ProviderPhase = "request", forwardInvoked = false;
      try {
        const chunks: Buffer[] = []; let bytes = 0;
        for await (const chunk of req) { const part = Buffer.from(chunk); bytes += part.length; if (bytes > LIMIT) throw new Error("team_model_request_too_large"); chunks.push(part); }
        phase = "prepare";
        const body = this.prepare(Buffer.concat(chunks).toString("utf8"));
        const allowedTools = new Set((this.ports.allowTools?.() === false ? [] : this.ports.tools).map(tool => tool.name));
        phase = "authority";
        this.ports.assertAuthority();
        phase = "tool_serialization";
        this.serialToolCallsReady?.();
        phase = "before_forward";
        await this.ports.beforeForward?.(body, abort.signal);
        abort.signal.throwIfAborted();
        this.ports.assertAuthority();
        phase = "forward";
        const recovered = await this.ports.recoverResponse?.(body, abort.signal);
        let upstream: Response;
        if (recovered) upstream = recovered;
        else { forwardInvoked = true; upstream = await this.ports.forward(body, abort.signal); }
        phase = "response";
        const step = upstream.headers.get("X-AiOpenTool-Team-Step-Id");
        if (step) { if (!/^[a-f0-9]{32}$/.test(step)) throw new Error("team_model_step_invalid"); this.ports.history?.observeStep(step); this.ports.onStep?.(step); }
        const observe=(responseBody:string,complete:boolean)=>this.ports.onResponseObservation?.({requestKey:this.stepKey!,stepId:step,status:upstream.status,body:responseBody,complete},body);
        const raw = await readBounded(upstream, LIMIT,body=>observe(body,false));
        observe(raw,true);
        phase = "response_authority";
        this.ports.assertAuthority();
        phase = "response_tool_serialization";
        this.serialToolCallsReady?.();
        let deliveryRaw = raw;
        if (upstream.ok) {
          phase = "validate_response";
          deliveryRaw = validateTeamModelSSE(raw, allowedTools);
          phase = "commit_response";
          if (this.ports.onCompletedResponse) {
            if (!step) throw new Error("team_model_step_missing");
            const completed = completedTeamModelResponse(raw);
            this.ports.onCompletedResponse(step, completed.responseRaw, completed.outputRaw);
          }
          if(this.ports.history){const completed=completedTeamModelResponse(raw);this.ports.history.complete(this.stepKey!,completed.outputRaw);}
        }
        phase = "reply";
        res.writeHead(upstream.status, { "Content-Type": upstream.headers.get("Content-Type") ?? "text/event-stream", "Cache-Control": "no-store" });
        res.end(deliveryRaw);
      } catch (error) {
        const failure = { reason: providerRejectionReason(error), phase, forwardInvoked, observedAtMs: Date.now() };
        // Persist only this fixed-code fact before the native client reduces it
        // to a generic HTTP error. It never contains request/response bodies.
        try { this.ports.onLocalRejection?.(failure); } catch { /* Preserve the original failure; never forward after a journal error. */ }
        if (!res.headersSent) res.writeHead(502, { "Content-Type": "application/json", "Cache-Control": "no-store" });
        res.end(JSON.stringify({ error: { code: "team_owned_provider_rejected",
          message: "Team model response did not satisfy the owned execution boundary",
          reason: failure.reason, phase, forward_invoked: forwardInvoked } }));
      }
      finally { res.off("close", disconnect); this.active = false; if (this.abort === abort) this.abort = undefined;
        if (this.activeRequest === request) this.activeRequest = undefined; joined(); }
    });
    this.server = server; server.listen(0, "127.0.0.1"); await once(server, "listening");
    const address = server.address(); if (!address || typeof address === "string") throw new Error("team_provider_bind_failed");
    return `http://127.0.0.1:${address.port}/v1`;
  }
  close(): void { this.closed = true; this.abort?.abort(); this.server?.closeAllConnections(); this.server?.close(); }
  /** Closing sockets does not settle forward/body readers that ignore abort.
   * The original workspace must remain alive until their actual handler ends. */
  join(): Promise<void> { return this.activeRequest ?? Promise.resolve(); }
  prepare(raw: string): string {
    this.ports.assertAuthority();
    const nativeRaw:string[]=[];
    const body = parseTeamJSON(raw,(path,value)=>{if(path.length===2&&path[0]==="input"){const item=parseTeamJSON(value) as Record<string,unknown>;if(item?.type!=="additional_tools")nativeRaw.push(value);}}) as Record<string, unknown>, grant = this.ports.grant;
    const reasoning = body.reasoning as Record<string, unknown> | undefined;
    if (body.model !== grant.model || reasoning?.effort !== grant.reasoning_effort || !Array.isArray(body.input)
      || body.stream !== true || body.previous_response_id) throw new Error("team_model_grant_mismatch");
    // Keep all conversation/history items. Only replace this runtime's tool
    // advertisement, which includes un-gated builtin orchestration tools.
    body.input = body.input.filter(item => !item || typeof item !== "object" || item.type !== "additional_tools");
    const toolsAllowed = this.ports.allowTools?.() !== false;
    body.tools = (toolsAllowed ? this.ports.tools : []).map(tool => ({ type: "function", name: tool.name, description: tool.description, parameters: tool.inputSchema, strict: false }));
    if (!toolsAllowed) body.tool_choice = "none";
    // Multiple calls may be returned in one model response only when the
    // owning runtime has installed its bounded serial dispatcher. This flag
    // does not grant concurrent execution or change any tool authorization.
    this.serialToolCallsReady?.();
    if (this.closed) throw new Error("team_provider_closed");
    body.parallel_tool_calls = this.serialToolCallsReady !== undefined;
    this.stepKey=this.ports.nextStepIdempotencyKey();
    body.metadata = { ...(body.metadata && typeof body.metadata === "object" ? body.metadata : {}), aiopentool_team: JSON.stringify({
      protocol: "team-context/v1", run_id: grant.run_id, task_id: grant.task_id, grant_id: grant.grant_id,
      grant_token: grant.grant_token, client_instance_id: grant.client_instance_id,
      model_step_idempotency_key: this.stepKey, bundle_digest: grant.bundle_digest,
    }) };
    let prepared: string;
    if(this.ports.prepareHistory || this.ports.history){const input=this.ports.prepareHistory?.(nativeRaw,this.stepKey) ?? this.ports.history!.prepare(nativeRaw,this.stepKey);delete body.input;prepared=JSON.stringify(body).slice(0,-1)+',"input":'+input+"}";}
    else prepared=JSON.stringify(body);
    if (!this.ports.retainedRequest) return prepared;
    const retained=this.ports.retainedRequest(prepared,this.stepKey), parsed=parseTeamJSON(retained) as Record<string,any>;
    if (parsed.model!==grant.model || parsed.reasoning?.effort!==grant.reasoning_effort || parsed.stream!==true || parsed.previous_response_id
      || !Array.isArray(parsed.input) || canonicalJSON(parsed.tools)!==canonicalJSON(body.tools)
      || canonicalJSON(parsed.metadata?.aiopentool_team)!==canonicalJSON((body.metadata as Record<string,unknown>).aiopentool_team)
      || !toolsAllowed && parsed.tool_choice!=="none") throw Error("team_model_grant_mismatch");
    return retained;
  }
}

export function completedTeamModelResponse(sse: string): { responseRaw: string; outputRaw: string[] } {
  for (const frame of sse.replace(/\r\n/g, "\n").split("\n\n")) {
    const data = frame.split("\n").filter(line => line.startsWith("data:")).map(line => line.slice(5).trimStart()).join("\n");
    if (!data || data === "[DONE]") continue;
    let responseRaw = ""; const outputRaw: string[] = [];
    const event = parseTeamJSON(data, (path, raw) => {
      if (path.length === 1 && path[0] === "response") responseRaw = raw;
      if (path.length === 3 && path[0] === "response" && path[1] === "output") outputRaw.push(raw);
    }) as Record<string, unknown>;
    if (event.type === "response.completed") return { responseRaw, outputRaw };
  }
  throw new Error("team_model_terminal_missing");
}

export function verifyTeamRoleBundle(bundle: Record<string, unknown>, grant: TeamModelGrant): void {
  if (grant.report_correction_successor) {
    const successor = teamReportSuccessorAuthority(grant.report_correction_successor), correction = teamReportCorrectionAuthority(grant.report_correction);
    if (!successor || successor.state === "consumed" || correction?.state !== "consumed" || correction.id !== successor.correction_id
      || correction.deadline !== successor.deadline || grant.execution_lifetime || grant.transport_recovery) throw Error("team_report_successor_unverified");
  } else if (grant.transport_recovery) {
    if (grant.execution_lifetime || grant.report_correction || !teamTransportRecoveryAuthority(grant.transport_recovery)) throw Error("team_not_forwarded_recovery_invalid");
  } else if (grant.report_correction) {
    const correction = teamReportCorrectionAuthority(grant.report_correction);
    if (grant.execution_lifetime || correction?.state !== "ready") throw Error("team_report_correction_authority_changed");
  } else verifyTeamRoleLifetimeBinding(bundle, grant);
  const { bundle_digest: digest, ...content } = bundle;
  const role = bundle.role_snapshot as Record<string, unknown> | undefined;
  if (digest !== grant.bundle_digest || teamBytesDigest(canonicalJSON(content)) !== digest || bundle.ready !== true
    || bundle.run_id !== grant.run_id || bundle.task_id !== grant.task_id
    || role?.effective_model !== grant.model || role?.reasoning_effort !== grant.reasoning_effort) {
    throw new TeamContextError("team_role_bundle_invalid", "frozen role bundle does not match the issued grant", 409);
  }
}

/** Only the translator's proven empty Chat chunk shapes are informational. All
 * executable content remains in the normal Responses item/argument checks.
 * The nested wire copy must describe exactly the same chunk, not another SSE
 * stream hidden inside a nominally passive event. */
function validateEmptyUpstreamEvent(event: Record<string, unknown>): void {
  const record = (value: unknown): value is Record<string, unknown> => !!value && typeof value === "object" && !Array.isArray(value);
  const keys = (value: Record<string, unknown>, expected: string) => Object.keys(value).sort().join(",") === expected;
  const invalid = () => { throw Error("team_model_upstream_event_invalid"); };
  if (!keys(event, "sequence_number,type,upstream,upstream_sse") || !Number.isSafeInteger(event.sequence_number)
    || Number(event.sequence_number) < 0 || typeof event.upstream_sse !== "string" || Buffer.byteLength(event.upstream_sse) > 16384) invalid();
  const upstream = event.upstream;
  if (!record(upstream) || !keys(upstream, "choices,created,id,model,object,usage")) return invalid();
  if (upstream.object !== "chat.completion.chunk" || typeof upstream.id !== "string" || !upstream.id
    || typeof upstream.model !== "string" || !upstream.model || !Number.isSafeInteger(upstream.created) || Number(upstream.created) < 0
    || !Array.isArray(upstream.choices) || upstream.choices.length !== 1) invalid();
  const choice = (upstream.choices as unknown[])[0];
  if (!record(choice) || !keys(choice, "delta,finish_reason,index,logprobs") || choice.index !== 0
    || choice.finish_reason !== null || choice.logprobs !== null || !record(choice.delta)
    || choice.delta.role !== "assistant") return invalid();
  const emptyContent = keys(choice.delta, "content,role") && choice.delta.content === "";
  const nullFunction = keys(choice.delta, "function_call,role") && choice.delta.function_call === null && upstream.usage === null;
  if (!emptyContent && !nullFunction) return invalid();
  const counts = new Set(["prompt_tokens", "completion_tokens", "total_tokens", "prompt_cache_hit_tokens", "prompt_cache_miss_tokens",
    "cache_read_input_tokens", "cache_creation_input_tokens", "prompt_cache_write_tokens", "completion_thinking_tokens", "cached_tokens"]);
  const details = new Set(["accepted_prediction_tokens", "audio_tokens", "reasoning_tokens", "rejected_prediction_tokens", "cached_tokens"]);
  if (emptyContent) {
    if (!record(upstream.usage)) return invalid();
    for (const required of ["prompt_tokens", "completion_tokens", "total_tokens"]) if (!Object.hasOwn(upstream.usage, required)) invalid();
    for (const [key, value] of Object.entries(upstream.usage)) {
      if (counts.has(key)) { if (!Number.isSafeInteger(value) || Number(value) < 0) invalid(); }
      else if (key === "credit") { if (typeof value !== "number" || !Number.isFinite(value) || value < 0) invalid(); }
      else if (key === "quota") {
        // Passive account telemetry from the Chat translator, not a model item
        // or tool request. The entire metadata frame is omitted from delivery.
        const model = (v: unknown) => typeof v === "string" && /^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$/.test(v);
        if (!record(value) || !keys(value, "model,percent,reset_at,shared_models") || !model(value.model)
          || typeof value.percent !== "number" || !Number.isFinite(value.percent) || value.percent < 0 || value.percent > 100
          || typeof value.reset_at !== "string" || !/^[0-9]{1,16}$/.test(value.reset_at) || !Number.isSafeInteger(Number(value.reset_at))
          || !Array.isArray(value.shared_models) || value.shared_models.length > 128 || !value.shared_models.every(model)) invalid();
      }
      else if (key === "prompt_tokens_details" || key === "completion_tokens_details") {
        if (!record(value) || Object.entries(value).some(([name, count]) => !details.has(name) || !Number.isSafeInteger(count) || Number(count) < 0)) invalid();
      } else invalid();
    }
  }
  const lines = (event.upstream_sse as string).replace(/\r\n/g, "\n").split("\n");
  if (lines.some(line => line !== "" && !line.startsWith("data:"))) invalid();
  const data = lines.filter(line => line.startsWith("data:")).map(line => line.slice(5).trimStart()).join("\n");
  try { if (canonicalJSON(parseTeamJSON(data)) !== canonicalJSON(upstream)) invalid(); }
  catch { invalid(); }
}

/** Return a native delivery copy, preserving every non-metadata frame byte.
 * Callers persist and commit the original response, never this projection. */
export function validateTeamModelSSE(raw: string, allowed: ReadonlySet<string>): string {
  let completed = false;
  let responseId: string | undefined;
  const outputs = new Map<number, { type: string; id: unknown; callId: unknown; name: unknown; args: string; delta: string; hasDelta: boolean; done: boolean }>();
  const checkItem = (item: unknown, index: number, final: boolean) => {
    if (!item || typeof item !== "object" || !Number.isSafeInteger(index) || index < 0 || index > 1024) throw new Error("team_model_item_invalid");
    const value = item as Record<string, unknown>;
    if (value.namespace != null) throw new Error("team_model_tool_namespace_denied");
    const old = outputs.get(index);
    if (old && (old.type !== value.type || old.id !== value.id || old.callId !== value.call_id || old.name !== value.name)) throw new Error("team_model_item_identity_changed");
    if (value.type === "function_call") {
      if (typeof value.name !== "string" || !allowed.has(value.name) || typeof value.call_id !== "string" || typeof value.arguments !== "string") throw new Error("team_model_tool_denied");
      if (final) {
        parseTeamJSON(value.arguments);
        if (old && ((old.hasDelta && old.delta !== value.arguments) || (old.done && old.args !== value.arguments))) throw new Error("team_model_arguments_changed");
      }
    } else if (!["message", "reasoning"].includes(String(value.type))) throw new Error("team_model_builtin_tool_denied");
    outputs.set(index, { type: String(value.type), id: value.id, callId: value.call_id, name: value.name,
      args: String(value.arguments ?? ""), delta: old?.delta ?? "", hasDelta: old?.hasDelta ?? false, done: final || old?.done === true });
  };
  const passive = new Set(["response.output_text.delta", "response.output_text.done", "response.refusal.delta", "response.refusal.done",
    "response.content_part.added", "response.content_part.done", "response.output_text.annotation.added", "response.reasoning_summary_part.added",
    "response.reasoning_summary_part.done", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_text.delta", "response.reasoning_text.done"]);
  const frames = raw.split(/(\r?\n\r?\n)/);
  for (let frameIndex = 0; frameIndex < frames.length; frameIndex += 2) {
    const data = frames[frameIndex].split(/\r?\n/).filter(line => line.startsWith("data:")).map(line => line.slice(5).trimStart()).join("\n");
    if (!data || data === "[DONE]") continue;
    const event = parseTeamJSON(data) as Record<string, unknown>;
    if (completed) throw new Error("team_model_event_after_terminal");
    if (event.type === "response.output_item.added" || event.type === "response.output_item.done") checkItem(event.item, Number(event.output_index), event.type.endsWith("done"));
    else if (event.type === "response.function_call_arguments.delta") {
      const call = outputs.get(Number(event.output_index));
      if (!call || call.type !== "function_call" || call.done || typeof event.delta !== "string" || (event.item_id !== undefined && event.item_id !== call.id)) throw new Error("team_model_tool_delta_invalid");
      call.delta += event.delta; call.hasDelta = true;
    } else if (event.type === "response.function_call_arguments.done") {
      const call = outputs.get(Number(event.output_index));
      if (!call || call.type !== "function_call" || typeof event.arguments !== "string" || (event.item_id !== undefined && event.item_id !== call.id)
        || (event.name !== undefined && event.name !== call.name) || (call.hasDelta && event.arguments !== call.delta) || (call.done && call.args !== event.arguments)) throw new Error("team_model_tool_arguments_invalid");
      parseTeamJSON(event.arguments); call.args = event.arguments; call.done = true;
    } else if (event.type === "response.completed") {
      const response = event.response as Record<string, unknown>;
      if (!response || response.status !== "completed" || !Array.isArray(response.output) || response.output.length !== outputs.size) throw new Error("team_model_terminal_invalid");
      response.output.forEach((item, index) => checkItem(item, index, true)); completed = true;
    } else if (["response.created", "response.in_progress", "response.queued"].includes(String(event.type))) {
      const response = event.response as Record<string, unknown>;
      if (response?.output !== undefined && (!Array.isArray(response.output) || response.output.length !== 0)) throw new Error("team_model_early_output_denied");
      if (typeof response?.id === "string") {
        if (responseId !== undefined && responseId !== response.id) throw new Error("team_model_item_identity_changed");
        responseId = response.id;
      }
    } else if (event.type === "response.metadata") {
      // Provider metadata is preserved in the original transport and excluded
      // from the native delivery copy. It never grants a tool or output item.
      if (!responseId || event.response_id !== responseId || !Number.isSafeInteger(event.sequence_number)
        || Number(event.sequence_number) < 0 || !event.metadata || typeof event.metadata !== "object" || Array.isArray(event.metadata)
        || Object.keys(event).some(key => !["type", "response_id", "sequence_number", "metadata"].includes(key)))
        throw new Error("team_model_metadata_invalid");
      frames[frameIndex] = ""; if (frameIndex + 1 < frames.length) frames[frameIndex + 1] = "";
    } else if (event.type === "response.upstream_event") {
      validateEmptyUpstreamEvent(event);
      frames[frameIndex] = ""; if (frameIndex + 1 < frames.length) frames[frameIndex + 1] = "";
    } else if (!passive.has(String(event.type))) throw new Error("team_model_event_denied");
  }
  if (!completed) throw new Error("team_model_terminal_missing");
  return frames.join("");
}
async function readBounded(response: Response, limit: number,onPartial?:(raw:string)=>void): Promise<string> {
  if (!response.body) return "";
  const reader = response.body.getReader(), chunks: Uint8Array[] = []; let bytes = 0;
  try { for (;;) { const next = await reader.read(); if (next.done) break; bytes += next.value.byteLength; if (bytes > limit) throw new Error("team_model_response_too_large"); chunks.push(next.value); } }
  catch (error) { onPartial?.(new TextDecoder("utf8").decode(Buffer.concat(chunks))); await reader.cancel().catch(()=>{}); throw error; }
  return new TextDecoder("utf8", { fatal: true }).decode(Buffer.concat(chunks));
}
