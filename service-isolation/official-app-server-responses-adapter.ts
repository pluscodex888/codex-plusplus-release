import { createHash, randomUUID } from "node:crypto";
import { currentLiteToolCatalog, hasUnscopedCallbackPair, leadingLiteToolCatalog, prepareLiteIngress } from "./current-lite-tool-catalog.js";
import { currentLiteInstructions, type CurrentInstructionConfig } from "./current-lite-instructions.js";
import { explicitAbortedTurnIndex, isHandoffSkillsRefresh, newClientTurnReplacesAbsentTools, replacesExplicitAbortedTurn } from "./interrupted-turn-handoff.js";
import type { JsonRpcId, JsonRpcNotification, JsonRpcServerRequest, OfficialStdioIdentity, OfficialStdioObservation } from "./official-app-server-http-bridge.js";
import { readOfficialAppServerAccountInfo, type OfficialAccountInfoKind } from "./official-app-server-account-info.js";
import { compactOfficialHistory, type OfficialCompactOptions } from "./official-app-server-compact.js";
import { callbackMappingHistory, trimCompactHistory, isLocalHistoryTrim, localTrimStreamItems } from "./compact-history-fallback.js";
import { isActiveUserRequest, type AssistantUserRequestPacer } from "./assistant-user-request-pacer.js";
import { withoutAutomaticRetries } from "./assistant-no-retry-policy.js";
import { NativeStdioCapture, prepareNativeExecution, type OfficialNativeRequestControl } from "./official-app-server-native-evidence.js";
import { assistantNativeRequiredFailure } from "./official-app-server-native-protocol.js";
import { OfficialToolCompatibility } from "./official-app-server-tool-compat.js";
import { omitMalformedEncryptedOutput, restoreHistoricalNamespaceDescriptions, restoreHistoricalToolIdentity } from "./official-app-server-history.js";

type JsonObject = Record<string, unknown>;

export interface OfficialAppServerResponsesTransport {
  /** Explicit offline native candidate capability; never enables itself. */
  readonly nativeToolDelegation?: boolean;
  /** Candidate-only capability for preserving Responses custom tool
   * declarations as app-server `custom` dynamic tools. The installed
   * production app-server does not advertise this capability. */
  readonly nativeRawCustomTools?: boolean;
  /** Local native extension that preserves the complete caller tools subtree. */
  readonly nativeRawToolCatalog?: boolean;
  /** @deprecated Reasoning is now always preserved. Kept for transport
   * compatibility only; never serialized onto the wire. */
  readonly preserveNativeReasoning?: boolean;
  /** A standalone Responses input owns its entire context. Do not append a
   * hidden native history based only on the external session routing key. */
  readonly clientOwnedRequestContext?: boolean;
  cancelNativeDelegation?(threadId: string, turnId?: string): void;
  /** Local lifetime fence; never serialized. Release after consuming rollout. */
  retainThreadForRead?(threadId: string): () => void;
  /** Bounded live-only lease. Expiry must not reload persisted native history. */
  retainThreadForContinuation?(threadId: string): { release(): void; isRetained(): boolean; claim(): { release(): void } | undefined };
  /** Local mapping recovery from the caller's current, already validated
   * history. This is not an app-server RPC or an upstream request field. */
  restoreRequestMappings?(threadId: string, items: readonly JsonObject[], tools?: unknown, options?: { retainHistory: boolean }): Promise<void>;
  ensureCurrentInstructions?(threadId: string, config: CurrentInstructionConfig): Promise<boolean>;
  request(method: string, params?: JsonObject, observation?: OfficialStdioObservation): Promise<unknown>;
  nativeIdentity?(): OfficialStdioIdentity | undefined;
  /** Deterministic local RPC conversion shared with the transport writer.
   * Evidence must hash the actual written frame, never reconstruct a frame. */
  nativeStdioRequestParams?(method: string, params: JsonObject): JsonObject;
  subscribe(listener: (notification: JsonRpcNotification) => void): () => void;
  /** Optional JSON-RPC requests initiated by app-server (tool calls and
   * approval/user-input requests).  Older test transports may omit it. */
  subscribeServerRequest?(listener: (request: JsonRpcServerRequest) => void): () => void;
  /** Send a JSON-RPC result for a server-initiated request. */
  respondServerRequest?(id: JsonRpcId, result?: unknown, error?: JsonObject): void | Promise<void>;
  /** Launcher lifecycle hooks; older fixture transports may omit them. */
  start?(): Promise<void>;
  isClosed?(): boolean;
  close?(): void | Promise<void>;
}

export interface OfficialAppServerToolCall {
  requestId: JsonRpcId;
  callId: string;
  threadId: string;
  turnId: string;
  name: string;
  namespace?: string;
  arguments: unknown;
}

export interface OfficialAppServerToolResult {
  success: boolean;
  contentItems?: JsonObject[] | null;
}

export interface OfficialResponsesAdapterOptions {
  activeUserRequestPacer?: AssistantUserRequestPacer;
  disableAutomaticRetries?: boolean;
  /** Resume confirmed model-capacity failures on the same loaded thread. */
  retryModelCapacity?: boolean;
  useCliHeaders?: boolean;
  requireCallerRegistration?: boolean;
  responsesTransport?: "websocket" | "http";
  cwd?: string;
  model?: string;
  externalSessionId?: string;
  threadSource?: string;
  ephemeral?: boolean;
  /** Preserve the complete raw Responses history. Enabled by default; set
   * false only for a deliberately text-only compatibility caller. */
  allowRawHistory?: boolean;
  /** Request the app-server's experimental raw-item completion events.  The
   * isolated full-history service enables this by default; the ordinary
   * desktop app-server path leaves it disabled. */
  experimentalRawEvents?: boolean;
  /** Manual official compaction waits for its turn/completed notification so
   * the same-session FIFO cannot send a new turn into a compacting thread. */
  compactionTimeoutMs?: number;
  /** Stable hashed official owner supplied by the authenticated launcher. */
  accountOwner?: string;
  /** Start the launcher-owned native client only after official login exists. */
  beforeRequest?: () => Promise<void>;
  /** Prepare a fresh native process before this caller owns a session queue.
   * The queued beforeRequest check still fences account/process changes. */
  beforeAdmission?: () => Promise<void>;
  /** Local diagnostics only; never serialized as request/response metadata. */
  sessionRoutingObserver?: {
    enabled(): boolean;
    record(detail: JsonObject): void;
  };
  /** Internal candidate capability. Never inferred from a request and never
   * serialized to the public Responses API. */
  nativeRawCustomTools?: boolean;
  nativeRawToolCatalog?: boolean;
  nativeCurrentInstructions?: boolean;
  /** Launcher-owned native rollout/account boundary for stateless compact. */
  compact?: OfficialCompactOptions;
}

const MAX_SESSION_QUEUE_DEPTH = 16;

/** A Responses compaction item is a complete replacement boundary.  The
 * client owns its opaque encrypted checkpoint, so it cannot be compared with
 * the prefix cached on the previous app-server thread.  Starting a fresh
 * thread lets the canonical returned window be injected verbatim and keeps
 * the following user turn on that new thread. */
function containsClientOwnedCompaction(request: JsonObject): boolean {
  return Array.isArray(request.input) && request.input.some(item =>
    object(item) && item.type === "compaction" && typeof item.encrypted_content === "string"
    && item.encrypted_content.length > 0);
}

function sessionQueueFullError(): Error & { code: string; statusCode: number } {
  const error = new Error("official_app_server_session_queue_full") as Error & { code: string; statusCode: number };
  error.code = "official_app_server_session_queue_full";
  error.statusCode = 429;
  return error;
}

export interface OfficialAppServerPlan {
  currentInstructions?: CurrentInstructionConfig;
  threadStart?: { method: "thread/start"; params: JsonObject };
  historyInject?: { method: "thread/inject_items"; params: JsonObject };
  turnStart: { method: "turn/start"; params: JsonObject };
  turnSteer?: { method: "turn/steer"; params: JsonObject };
  mappedInput: JsonObject[];
  historyItems?: JsonObject[];
  /** Raw tool receipt consumed by app-server's `turn/start.toolOutput`. */
  toolOutput?: JsonObject;
  /** Items which are represented by this plan after inject/start complete. */
  consumedItems?: JsonObject[];
  /** Responses function/namespace tools sent only at official thread creation. */
  dynamicTools?: JsonObject[];
  toolCompatibility?: OfficialToolCompatibility;
}

export interface ResponsesSseEvent {
  type: string;
  [key: string]: unknown;
}

export interface OfficialAppServerAdapterTurn {
  threadId: string;
  turnId?: string;
  plan: OfficialAppServerPlan;
  unsubscribe: () => void;
  nextEvent(): Promise<ResponsesSseEvent | undefined>;
  /** Bind a reader to this HTTP phase before a tool receipt opens the next. */
  captureEventReader?(): () => Promise<ResponsesSseEvent | undefined>;
  respondServerRequest(requestId: JsonRpcId, result?: unknown, error?: JsonObject): Promise<void>;
  respondToolCall(requestId: JsonRpcId, result: OfficialAppServerToolResult): Promise<void>;
  /** Submit a raw Responses function/custom-tool output to the official turn. */
  submitToolOutput(item: JsonObject): Promise<unknown>;
  /** Steer the active official turn with a new user input. */
  steer(input: unknown[]): Promise<unknown>;
  close(): void;
  /** Internal typed stdio evidence, never serialized as a Responses item. */
  nativeCapture?: NativeStdioCapture;
  pendingToolCallIds?: () => string[];
}

type InternalOfficialAppServerAdapterTurn = OfficialAppServerAdapterTurn & {
  /** Resolves when this turn's terminal notification or close is observed. */
  completion: Promise<void>;
  /** Existing desktop context identity; local scheduling only. */
  clientContextWindow?: string;
  /** Local ownership proof for metadata-free native abort notices. */
  clientRequestIdentity?: { turnId: string; inputCount: number; inputSha256: string };
  /** Compare interruption history with reasoning actually emitted by this turn. */
  emittedReasoningIdentities?: () => Set<string>;
  /** A full client snapshot can acknowledge only this exact live tool wait. */
  clientSnapshotReceipts?: (request: JsonObject) => { ready: boolean; receipts: JsonObject[]; userInput?: JsonObject[] } | undefined;
  conflictsWithPendingScript?: (request: JsonObject) => boolean;
  submitClientSnapshot?: (request: JsonObject) => Promise<void>;
  interruptionFailure?: () => unknown;
  clientContinuationConfiguration?: string;
  clientSummaryHandoffConfiguration?: string;
};

type SessionHandoff<T> = { value: T; resume: () => Promise<void> };
type ClientThreadCheckpoint = {
  threadId: string;
  outcome: "completed" | "failed" | "interrupted";
  configuration: string;
  history: string[];
  tools: string;
  lease: { release(): void; isRetained(): boolean; claim(): { release(): void } | undefined };
};

function itemFingerprint(value: unknown): string {
  // Equality of JSON objects is independent of key insertion order. This is a
  // local ownership proof only; never replace the caller's serialized payload.
  const ordered = (item: unknown): unknown => Array.isArray(item) ? item.map(ordered)
    : object(item) ? Object.fromEntries(Object.keys(item).sort().map(key => [key, ordered(item[key])])) : item;
  return createHash("sha256").update(JSON.stringify(ordered(value))).digest("hex");
}

const nativeMetadataItems = new Set(["message", "agent_message", "reasoning", "local_shell_call",
  "function_call", "tool_search_call", "function_call_output", "custom_tool_call", "custom_tool_call_output",
  "tool_search_output", "web_search_call", "image_generation_call", "compaction", "context_compaction"]);
function historyItemFingerprint(item: JsonObject): string {
  if (!nativeMetadataItems.has(String(item.type))) return itemFingerprint(item);
  // Match pinned official client.rs response_items_equal_ignoring_internal_metadata:
  // warehouse metadata can change, but actual tool-result metadata and its call
  // binding cannot. Message IDs, content, ciphertext and array order stay exact.
  const metadata = item.internal_chat_message_metadata_passthrough;
  if (metadata != null && !object(metadata)) return itemFingerprint(item);
  const calls = object(metadata) ? metadata.executed_tool_calls : undefined;
  if (calls != null && (!Array.isArray(calls) || calls.some(call => !object(call)))) return itemFingerprint(item);
  const results = Array.isArray(calls) ? calls.flatMap((call, index) =>
    call.tool_result_metadata == null ? [] : [[index, call.name, call.arguments, call.tool_result_metadata]]) : [];
  const {internal_chat_message_metadata_passthrough: _metadata, ...content} = item;
  // The native response omits optional reasoning content; the client's typed
  // history serializer can emit null for that same absent value. Canonicalize
  // only this optional field in the comparison copy, never in the wire item.
  if (content.type === "reasoning" && content.content === null) delete content.content;
  return itemFingerprint([content, results]);
}

// History is an observation of an existing conversation, not permission to
// continue it. Locate an append boundary when possible; never replay a changed
// or shortened old snapshot into the live native thread. The current input is
// carried separately by turn/start. Missing anchors do not reject that turn.
function continuingHistorySuffix(previous: JsonObject[], incoming: JsonObject[], retainedHashes?: string[]): JsonObject[] {
  if (!previous.length && !retainedHashes?.length) return incoming;
  const last = previous[previous.length - 1];
  const fingerprint = last ? historyItemFingerprint(last) : retainedHashes!.at(-1);
  const index = incoming.findLastIndex(item =>
    (typeof last?.id === "string" && last.id && item.id === last.id && item.type === last.type)
    || (typeof last?.call_id === "string" && last.call_id && item.call_id === last.call_id && item.type === last.type)
    || historyItemFingerprint(item) === fingerprint);
  if (index >= 0) return incoming.slice(index + 1).filter(item => !["compaction", "context_compaction"].includes(String(item.type)));
  // Preserve newly appended developer/system context even when every old item
  // has been rewritten. Do not guess that unmatched old tool calls are new.
  let start = incoming.length;
  while (start && incoming[start - 1].type === "message" && ["developer", "system"].includes(String(incoming[start - 1].role))) start--;
  const known = new Set(retainedHashes ?? previous.map(historyItemFingerprint));
  return incoming.slice(start).filter(item => !known.has(historyItemFingerprint(item)));
}

function object(value: unknown): value is JsonObject {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function string(value: unknown, name: string): string {
  if (typeof value !== "string" || !value.trim()) throw new Error(`official_app_server_${name}_invalid`);
  return value;
}

function optionalString(value: unknown, name: string): string | undefined {
  if (value == null) return undefined;
  return string(value, name);
}

// HTTP headers are local routing hints only. Keeping the association outside
// the request object prevents a session hint becoming a provider JSON field.
const httpRequestSessions = new WeakMap<JsonObject, string>();
export function bindOfficialHttpSession(request: JsonObject, headers: Record<string, unknown>): void {
  const value = headers["thread-id"] ?? headers["session-id"];
  if (typeof value === "string" && value.trim() && value.length <= 1024 && !value.includes(",")) httpRequestSessions.set(request, value);
}

export function prepareOfficialLiteIngress(request: JsonObject): JsonObject {
  const prepared = prepareLiteIngress(request);
  const headerSession = httpRequestSessions.get(request);
  if (prepared !== request && headerSession !== undefined) httpRequestSessions.set(prepared, headerSession);
  return prepared;
}

/** Native children inherit the root session/cache identity. Only the explicit
 * collab_spawn tuple proves a different conversation; window/turn/cache IDs
 * are not new session identities. This key is local scheduling only. */
export function officialChildThreadSessionId(request: JsonObject, routedSession?: string): string | undefined {
  const metadata = object(request.client_metadata) ? request.client_metadata : undefined;
  if (!metadata || metadata["x-openai-subagent"] !== "collab_spawn") return;
  const thread = metadata.thread_id, parent = metadata["x-codex-parent-thread-id"];
  if (typeof thread !== "string" || !thread.trim() || thread.length > 1024
    || typeof parent !== "string" || !parent.trim() || thread === parent
    || metadata.session_id !== parent) return;
  // A separately supplied external scope is not an inherited parent identity.
  // Preserve it rather than merging it into an unrelated client thread.
  if (routedSession && routedSession !== parent && routedSession !== thread) return;
  return thread;
}

export function officialRequestSessionId(request: JsonObject): string | undefined {
  const metadata = object(request.metadata) ? request.metadata : {};
  const clientMetadata = object(request.client_metadata) ? request.client_metadata : {};
  const routed = optionalString(metadata.session_id ?? metadata.externalSessionId
    ?? clientMetadata.thread_id ?? clientMetadata.session_id ?? httpRequestSessions.get(request), "session_id");
  return officialChildThreadSessionId(request, routed) ?? routed;
}

function canonicalClientWindowNumber(metadata: JsonObject, value: JsonObject, session: string): number | undefined {
  // The desktop's current identity is window_id = session_id + ':' + ordinal.
  // This is an internal routing hint, never a model payload field. Require the
  // matching session and (when supplied) matching outer window identity; do not
  // treat an arbitrary assistant-ended history as a replacement window.
  const id = value.window_id;
  if (typeof id !== "string" || !id.startsWith(`${session}:`)
    || (metadata["x-codex-window-id"] !== undefined && metadata["x-codex-window-id"] !== id)) return;
  const ordinal = id.slice(session.length + 1);
  if (!/^[1-9][0-9]*$/.test(ordinal)) return;
  const number = Number(ordinal);
  if (Number.isSafeInteger(number)) return number;
}

function clientContextWindow(request: JsonObject, session: string | undefined): string | undefined {
  const metadata = object(request.client_metadata) ? request.client_metadata : undefined;
  const encoded = metadata?.["x-codex-turn-metadata"];
  if (!session || typeof encoded !== "string") return;
  try {
    const value: unknown = JSON.parse(encoded);
    if (object(value) && (value.session_id ?? value.thread_id) === session) {
      if (typeof value.context_window_id === "string" && value.context_window_id.length > 0)
        return value.context_window_id;
      if (canonicalClientWindowNumber(metadata!, value, session) !== undefined)
        return value.window_id as string;
    }
  } catch { /* Optional client metadata is not an admission requirement. */ }
}

function clientRequestIdentity(request: JsonObject): InternalOfficialAppServerAdapterTurn["clientRequestIdentity"] {
  const turnId = object(request.client_metadata) ? request.client_metadata.turn_id : undefined;
  if (typeof turnId !== "string" || !turnId || !Array.isArray(request.input)) return;
  return { turnId, inputCount: request.input.length,
    inputSha256: createHash("sha256").update(JSON.stringify(request.input)).digest("hex") };
}

function interruptionReasoningIdentity(item: unknown): string | undefined {
  if (!object(item) || item.type !== "reasoning" || typeof item.id !== "string" || !item.id
    || typeof item.encrypted_content !== "string" || !item.encrypted_content) return;
  // Native metadata is omitted and optional content is serialized as null by
  // the client. Compare actual opaque bytes and summaries without altering input.
  return createHash("sha256").update(JSON.stringify([item.id, item.encrypted_content,
    item.summary ?? [], item.content ?? null])).digest("hex");
}

function plainAbortPair(notice: unknown, current: unknown): boolean {
  if (!object(notice) || notice.type !== "message" || notice.role !== "developer"
    || notice.internal_chat_message_metadata_passthrough !== undefined
    || !Array.isArray(notice.content) || notice.content.length !== 1
    || !object(notice.content[0]) || notice.content[0].type !== "input_text"
    || notice.content[0].text !== "<turn_aborted>\nThe previous turn was interrupted on purpose. Any running unified exec processes may still be running in the background. If any tools/commands were aborted, they may have partially executed.\n</turn_aborted>"
    || !object(current) || current.type !== "message" || current.role !== "user") return false;
  return true;
}

function replacesPlainAbortedTurn(request: JsonObject, input: unknown[], active: InternalOfficialAppServerAdapterTurn): boolean {
  const previous = active.clientRequestIdentity;
  const turnId = object(request.client_metadata) ? request.client_metadata.turn_id : undefined;
  if (!previous || typeof turnId !== "string" || !turnId || turnId === previous.turnId
    || input.length < previous.inputCount + 2) return false;
  if (createHash("sha256").update(JSON.stringify(input.slice(0, previous.inputCount))).digest("hex") !== previous.inputSha256) return false;
  let index = previous.inputCount;
  const emitted = active.emittedReasoningIdentities?.() ?? new Set<string>();
  while (index < input.length) {
    const identity = interruptionReasoningIdentity(input[index]);
    if (!identity || !emitted.delete(identity)) break;
    index++;
  }
  // A queued continuation can itself be interrupted. Every remaining pair
  // must be the exact native notice followed by its user message. Arbitrary
  // messages, tool calls/receipts and unobserved provider output cannot hand off.
  if (index === input.length) return false;
  for (; index < input.length;) {
    const notice = input[index++];
    while (index < input.length && isHandoffSkillsRefresh(input[index], turnId, false)) index++;
    if (!plainAbortPair(notice, input[index++])) return false;
  }
  return true;
}

// A goal continuation is a new client turn, not a claim that the user clicked
// stop. After a lost tool delivery it must not wait for a receipt the client
// never received. Prove its predecessor and every appended provider item;
// interrupt the old wait without fabricating a receipt or replaying its tool.
function replacesGoalToolWait(request: JsonObject, input: unknown[], active: InternalOfficialAppServerAdapterTurn): boolean {
  const previous = active.clientRequestIdentity;
  const turnId = object(request.client_metadata) ? request.client_metadata.turn_id : undefined;
  if (!previous || typeof turnId !== "string" || !turnId || turnId === previous.turnId
    || !(active.pendingToolCallIds?.().length) || input.length <= previous.inputCount) return false;
  if (createHash("sha256").update(JSON.stringify(input.slice(0, previous.inputCount))).digest("hex") !== previous.inputSha256) return false;
  let index = previous.inputCount;
  const emitted = new Set(active.emittedReasoningIdentities?.() ?? []);
  while (index < input.length - 1) {
    const identity = interruptionReasoningIdentity(input[index]);
    if (!identity || !emitted.delete(identity)) return false;
    index++;
  }
  const current = input[index];
  if (!object(current) || current.type !== "message" || current.role !== "user"
    || !object(current.internal_chat_message_metadata_passthrough)) return false;
  const metadata = current.internal_chat_message_metadata_passthrough;
  return metadata.turn_id === turnId && Array.isArray(metadata.content_item_kinds)
    && metadata.content_item_kinds.length === 1 && metadata.content_item_kinds[0] === "goal.internal_context";
}

function clientReplacementHistoryResume(request: JsonObject, session: string | undefined): boolean {
  if (!Array.isArray(request.input)) return false;
  const items = request.input.filter(object);
  const last = items.findLast(item => !(item.type === "message" && item.role === "developer"));
  if (last?.type !== "message" || last.role !== "assistant"
    || !items.some(item => item.type === "message" && item.role === "user")) return false;
  const contextWindow = clientContextWindow(request, session);
  // Some desktop builds omit x-codex-turn-metadata when they resend a
  // complete replacement history. The official assistant message carries its
  // own immutable turn metadata in that shape; use it as the local admission
  // proof instead of rejecting the otherwise complete history. This changes
  // only routing, never the injected item bytes or provider payload.
  const passthrough = object(last.internal_chat_message_metadata_passthrough)
    ? last.internal_chat_message_metadata_passthrough : undefined;
  const hasOfficialTailMetadata = typeof passthrough?.turn_id === "string"
    && passthrough.turn_id.length > 0;
  // A readable compaction summary can end the first numbered client window.
  // Its ordinal is a client-local counter, not proof that current input is
  // missing. The session-bound window identity (or original tail metadata)
  // identifies the replacement; inject it unchanged and resume empty input.
  return !!contextWindow || hasOfficialTailMetadata;
}

const RAW_RESPONSE_ITEM_TYPES = new Set([
  "additional_tools", "message", "agent_message", "reasoning", "local_shell_call",
  "function_call", "tool_search_call", "function_call_output", "custom_tool_call",
  "custom_tool_call_output", "tool_search_output", "web_search_call",
  "image_generation_call", "compaction", "configuration_update", "compaction_trigger",
  "context_compaction", "other",
]);

/** Validate only the official Responses item discriminator and retain the
 * complete source object. In particular, reasoning encrypted_content and
 * tool metadata must reach `thread/inject_items` without projection. */
export function validateRawResponsesItem(value: unknown, index = -1): JsonObject {
  if (!object(value) || typeof value.type !== "string" || !RAW_RESPONSE_ITEM_TYPES.has(value.type)) {
    throw new Error(`official_app_server_raw_item_unsupported${index >= 0 ? `_at_${index}` : ""}`);
  }
  const suffix = index >= 0 ? `_at_${index}` : "";
  if (value.type === "message") {
    if (typeof value.role !== "string") throw new Error(`official_app_server_message_role_invalid${suffix}`);
    // The current user message may use the Responses shorthand string. Any
    // assistant message that is injected as history must already be the
    // official ResponseItem content array; do not invent a new item shape.
    if (value.role !== "user" && !Array.isArray(value.content)) {
      throw new Error(`official_app_server_message_content_invalid${suffix}`);
    }
  } else if (value.type === "agent_message" && !Array.isArray(value.content)) {
    throw new Error(`official_app_server_agent_message_content_invalid${suffix}`);
  } else if (value.type === "reasoning" && (!Array.isArray(value.summary) || (Object.hasOwn(value, "encrypted_content") && value.encrypted_content !== null && typeof value.encrypted_content !== "string"))) {
    throw new Error(`official_app_server_reasoning_invalid${suffix}`);
  } else if (value.type === "function_call" && (typeof value.name !== "string" || typeof value.arguments !== "string" || typeof value.call_id !== "string")) {
    throw new Error(`official_app_server_function_call_invalid${suffix}`);
  } else if (value.type === "function_call_output" && (typeof value.output !== "string" && !Array.isArray(value.output))) {
    throw new Error(`official_app_server_function_call_output_invalid${suffix}`);
  } else if (value.type === "custom_tool_call" && (typeof value.name !== "string" || typeof value.input !== "string" || typeof value.call_id !== "string")) {
    throw new Error(`official_app_server_custom_tool_call_invalid${suffix}`);
  } else if (value.type === "custom_tool_call_output" && (typeof value.output !== "string" && !Array.isArray(value.output))) {
    throw new Error(`official_app_server_custom_tool_output_invalid${suffix}`);
  } else if (value.type === "tool_search_output" && (typeof value.call_id !== "string" || typeof value.status !== "string"
    || typeof value.execution !== "string" || !Array.isArray(value.tools))) {
    throw new Error(`official_app_server_tool_search_output_invalid${suffix}`);
  }
  return normalizeRawItemForInjection(restoreHistoricalNamespaceDescriptions(restoreHistoricalToolIdentity(omitMalformedEncryptedOutput(value))));
}

export function validateRawResponsesItems(value: unknown): JsonObject[] {
  if (!Array.isArray(value)) throw new Error("official_app_server_raw_history_required");
  return value.map((item, index) => {
    // The public Responses request accepts the message shorthand
    // `{role, content}`.  Give it the official ResponseItem discriminator
    // before applying raw-history validation. Non-user shorthand text also
    // needs the native ResponseItem content array, just as user text does at
    // injection. Explicit message text uses the same representation. Preserve
    // source text and metadata; structured items keep their identity and validation.
    const normalized = object(item) && (item.type === undefined || (item.type === "message" && typeof item.content === "string")) && typeof item.role === "string"
      ? {
        ...item, type: "message",
        ...(typeof item.content === "string" && ["assistant", "system", "developer"].includes(item.role)
          ? { content: [{ type: item.role === "assistant" ? "output_text" : "input_text", text: item.content }] }
          : {}),
      }
      : item;
    return validateRawResponsesItem(normalized, index);
  });
}

function normalizeRawItemForInjection(item: JsonObject): JsonObject {
  // Cross-provider body projection belongs to CPA/New API. Preserve readable
  // and opaque reasoning equally, regardless of transport capability flags.
  // Preservation does not prove that foreign reasoning is accepted upstream.
  // Responses accepts a string shorthand for a user message, while the
  // app-server ResponseItem schema requires message.content to be an array.
  // Normalize only this wire-shape difference; all other fields remain raw.
  let normalized = item;
  if (normalized.type === "message" && normalized.role === "user" && typeof normalized.content === "string") {
    normalized = { ...normalized, content: [{ type: "input_text", text: normalized.content }] };
  }
  // A caller-owned custom call can be restored by an older client as a
  // function_call while retaining its ctc_* item id. Responses rejects that
  // mixed identity because function calls require an fc_* id. The call_id is
  // the stable receipt binding, so remove only the invalid optional item id.
  if ((normalized.type === "function_call" || normalized.type === "function_call_output")
    && Object.hasOwn(normalized, "id") && (typeof normalized.id !== "string"
      || !normalized.id.startsWith(normalized.type === "function_call" ? "fc" : "fco"))) {
    const { id: _invalidId, ...withoutInvalidId } = normalized;
    normalized = withoutInvalidId;
  }
  return normalized;
}

function userInputContainsImage(item: JsonObject): boolean {
  if (item.type !== "message" || item.role !== "user" || !Array.isArray(item.content)) return false;
  return item.content.some(part => object(part) && part.type === "input_image");
}

/** Only complete caller-owned call/result pairs can restart a native turn as
 * history. A live dynamic call is answered earlier by start(), using its RPC
 * request id. Never invent an identity for a bare toolOutput notification. */
function hasCompleteToolReceiptHistory(items: readonly JsonObject[]): boolean {
  const calls = new Map<string, string>();
  const answered = new Set<string>();
  for (const item of items) {
    const isCall = item.type === "function_call" || item.type === "custom_tool_call"
      || (item.type === "tool_search_call" && item.execution === "client");
    const isOutput = item.type === "function_call_output" || item.type === "custom_tool_call_output"
      || (item.type === "tool_search_output" && item.execution === "client");
    if (!isCall && !isOutput) continue;
    if (typeof item.call_id !== "string" || !item.call_id) return false;
    if (isCall) {
      if (calls.has(item.call_id)) return false;
      calls.set(item.call_id, item.type === "tool_search_call" ? "tool_search_output" : `${item.type}_output`);
    } else {
      if (calls.get(item.call_id) !== item.type || answered.has(item.call_id)) return false;
      answered.add(item.call_id);
    }
  }
  return calls.size > 0 && answered.size === calls.size;
}

/** Preserve the raw output body while adapting its active-turn envelope. */
export function mapResponsesToolOutputToAppServer(item: JsonObject, history: readonly JsonObject[] = [],
  liveCall?: Pick<OfficialAppServerToolCall, "name" | "namespace">): JsonObject {
  item = omitMalformedEncryptedOutput(item);
  const namedOutput = item.type === undefined && (typeof item.name === "string" || liveCall !== undefined)
    && Object.hasOwn(item, "output");
  if (!namedOutput && item.type !== "function_call_output" && item.type !== "custom_tool_call_output") {
    throw new Error("official_app_server_tool_output_item_required");
  }
  if (!Object.hasOwn(item, "output")) throw new Error("official_app_server_tool_output_required");
  if (typeof item.output !== "string" && !Array.isArray(item.output)) throw new Error("official_app_server_tool_output_invalid");
  const callId = item.call_id;
  const callType = item.type === "custom_tool_call_output" ? "custom_tool_call" : "function_call";
  const call = liveCall ?? (typeof callId === "string" && callId ? history.findLast(previous =>
    previous.call_id === callId && (previous.type === callType || (namedOutput && previous.type === "custom_tool_call"))) : undefined);
  const name = typeof item.name === "string" && (namedOutput || item.name.trim()) ? item.name : call?.name;
  if (typeof name !== "string" || (!namedOutput && !name.trim())) throw new Error("official_app_server_tool_output_name_required");
  const inferredNamespace = call?.name === name ? call.namespace : undefined;
  const namespace = typeof item.namespace === "string" ? item.namespace : inferredNamespace;
  return {
    name,
    output: item.output,
    ...(typeof namespace === "string" && namespace ? { namespace } : {}),
    ...(typeof item.retain === "boolean" ? { retain: item.retain } : {}),
  };
}

function mapDynamicFunctionTool(value: unknown, index: number, prefix = "tool"): JsonObject {
  if (!object(value) || (value.type !== "function" && value.type !== undefined) || Array.isArray(value.tools)) {
    throw new Error(`official_app_server_tool_unsupported_at_${prefix}_${index}`);
  }
  const name = string(value.name, "tool_name");
  const description = typeof value.description === "string" ? value.description : "";
  const inputSchema = Object.hasOwn(value, "parameters") ? value.parameters
    : Object.hasOwn(value, "inputSchema") ? value.inputSchema
      : Object.hasOwn(value, "input_schema") ? value.input_schema : value.schema;
  if (inputSchema === undefined) throw new Error(`official_app_server_tool_schema_required_at_${prefix}_${index}`);
  return {
    type: "function",
    name,
    description,
    inputSchema,
    ...(typeof value.deferLoading === "boolean" ? { deferLoading: value.deferLoading } : {}),
  };
}

function mapDynamicRawTool(value: unknown, index: number, prefix = "tool"): JsonObject {
  if (!object(value) || value.type !== "custom" || Array.isArray(value.tools)) {
    throw new Error(`official_app_server_tool_unsupported_at_${prefix}_${index}`);
  }
  const name = string(value.name, "tool_name");
  const description = typeof value.description === "string" ? value.description : "";
  const format = object(value.format) ? value.format : undefined;
  if (!format || typeof format.type !== "string" || !format.type
    || typeof format.syntax !== "string" || !format.syntax
    || typeof format.definition !== "string" || !format.definition) {
    throw new Error(`official_app_server_custom_tool_format_required_at_${prefix}_${index}`);
  }
  const allowed = new Set(["type", "name", "description", "format", "deferLoading"]);
  if (Object.keys(value).some(key => !allowed.has(key))) {
    throw new Error(`official_app_server_custom_tool_field_unsupported_at_${prefix}_${index}`);
  }
  return {
    type: "custom", name, description,
    format: { type: format.type, syntax: format.syntax, definition: format.definition },
    ...(value.deferLoading === true ? { deferLoading: true } : {}),
  };
}

function mapDynamicTool(value: unknown, index: number, prefix: string, allowRawCustom: boolean): JsonObject {
  if (object(value) && value.type === "custom") {
    if (!allowRawCustom) throw new Error(`official_app_server_tool_unsupported_at_${prefix}_${index}`);
    return mapDynamicRawTool(value, index, prefix);
  }
  return mapDynamicFunctionTool(value, index, prefix);
}

/**
 * Responses function tools are represented by app-server DynamicToolSpec only
 * at thread/start.  Built-in Responses tools have no equivalent in this
 * protocol and are rejected rather than silently disappearing.  Namespace is
 * accepted for callers already using the app-server extension shape.
 */
export function mapResponsesToolsToAppServerDynamicTools(value: unknown, options: { allowRawCustom?: boolean } = {}): JsonObject[] | undefined {
  if (value === undefined || value === null) return undefined;
  if (!Array.isArray(value)) throw new Error("official_app_server_tools_invalid");
  return value.map((entry, index) => {
    if (object(entry) && (entry.type === "namespace" || (entry.type === undefined && Array.isArray(entry.tools)))) {
      const name = string(entry.name, "tool_namespace_name");
      const description = typeof entry.description === "string" ? entry.description : "";
      if (!Array.isArray(entry.tools) || entry.tools.length === 0) {
        throw new Error(`official_app_server_tool_namespace_empty_at_${index}`);
      }
      return {
        type: "namespace",
        name,
        description,
        tools: entry.tools.map((tool, toolIndex) => mapDynamicTool(tool, toolIndex, `namespace_${index}`, options.allowRawCustom === true)),
      };
    }
    return mapDynamicTool(entry, index, "tool", options.allowRawCustom === true);
  });
}

function textInput(text: string): JsonObject {
  return { type: "text", text };
}

function inputFileProjectionRequired(): never {
  // UserInput cannot represent Responses input_file. Never turn a URL into
  // file contents or decode arbitrary binary as text. The destination adapter
  // in CPA/New API must supply the supported representation before this RPC.
  throw Object.assign(new Error("official_app_server_input_file_requires_target_adapter"), {
    code: "official_app_server_input_file_requires_target_adapter", statusCode: 400,
  });
}

/**
 * Map the small, unambiguous part of Responses input understood by
 * app-server's `turn/start`.  app-server UserInput has no assistant/tool/
 * reasoning history representation, so accepting those items would silently
 * change the conversation.  They are rejected instead of being projected.
 */
export function mapResponsesInputToAppServerInput(input: unknown): JsonObject[] {
  if (!Array.isArray(input) || input.length === 0) throw new Error("official_app_server_input_required");
  const result: JsonObject[] = [];
  for (const item of input) {
    if (typeof item === "string") { result.push(textInput(item)); continue; }
    if (!object(item)) throw new Error("official_app_server_input_item_invalid");
    if (item.type === "message") {
      if (item.role !== "user") throw new Error("official_app_server_history_unsupported");
      const content = item.content;
      if (typeof content === "string") { result.push(textInput(content)); continue; }
      if (!Array.isArray(content) || content.length === 0) throw new Error("official_app_server_message_content_invalid");
      for (const part of content) {
        if (typeof part === "string") { result.push(textInput(part)); continue; }
        if (!object(part)) throw new Error("official_app_server_content_item_invalid");
        if (part.type === "input_text" || part.type === "text") {
          result.push(textInput(string(part.text, "input_text"))); continue;
        }
        if (part.type === "input_image") {
          const imageUrl = object(part.image_url) ? part.image_url.url : part.image_url;
          if (typeof imageUrl !== "string" || !imageUrl) throw new Error("official_app_server_image_url_invalid");
          result.push({ type: "image", url: imageUrl, ...(typeof part.detail === "string" ? { detail: part.detail } : {}) }); continue;
        }
        if (part.type === "input_audio") {
          // Responses input_audio normally carries base64 bytes, while
          // app-server accepts a URL. Never reinterpret bytes as a URL.
          const audioUrl = object(part.input_audio) ? undefined : part.audio_url;
          if (typeof audioUrl !== "string" || !audioUrl) throw new Error("official_app_server_audio_url_invalid");
          result.push({ type: "audio", url: audioUrl }); continue;
        }
        if (part.type === "input_file") {
          inputFileProjectionRequired();
        }
        throw new Error("official_app_server_content_item_unsupported");
      }
      continue;
    }
    // The native API can already hand app-server a compatible UserInput item.
    // Keep only explicitly supported variants and do not pass arbitrary fields.
    if (item.type === "input_text" || item.type === "text") {
      result.push(textInput(string(item.text, "input_text"))); continue;
    }
    if (item.type === "input_image") {
      const imageUrl = object(item.image_url) ? item.image_url.url : item.image_url;
      if (typeof imageUrl !== "string" || !imageUrl) throw new Error("official_app_server_image_url_invalid");
      result.push({ type: "image", url: imageUrl, ...(typeof item.detail === "string" ? { detail: item.detail } : {}) }); continue;
    }
    if (item.type === "input_file") {
      inputFileProjectionRequired();
    }
    throw new Error("official_app_server_history_unsupported");
  }
  if (!result.length) throw new Error("official_app_server_input_required");
  return result;
}

function responseReasoning(request: JsonObject): { effort?: string; summary?: string } {
  const reasoning = object(request.reasoning) ? request.reasoning : undefined;
  const effort = optionalString(reasoning?.effort, "reasoning_effort");
  const summaryValue = optionalString(reasoning?.summary, "reasoning_summary");
  if (summaryValue && !new Set(["auto", "concise", "detailed", "none"]).has(summaryValue)) {
    throw new Error("official_app_server_reasoning_summary_invalid");
  }
  return { ...(effort ? { effort } : {}), ...(summaryValue ? { summary: summaryValue } : {}) };
}

function responseThreadStart(request: JsonObject, options: OfficialResponsesAdapterOptions, dynamicTools?: JsonObject[]): JsonObject {
  const model = optionalString(options.model ?? request.model, "model");
  const cwd = optionalString(options.cwd ?? request.cwd, "cwd");
  // Instructions are optional text, not an identifier. An explicit empty
  // string is valid and must remain distinct from an omitted override.
  const instructions = request.instructions;
  if (instructions != null && typeof instructions !== "string") throw new Error("official_app_server_instructions_invalid");
  return {
    ...(model ? { model } : {}),
    ...(cwd ? { cwd } : {}),
    ...(typeof instructions === "string" ? { baseInstructions: instructions } : {}),
    ...(dynamicTools ? { dynamicTools } : {}),
    ...(options.threadSource ? { threadSource: options.threadSource } : {}),
    ...(options.ephemeral === undefined ? {} : { ephemeral: options.ephemeral }),
    // The official app-server gates rawResponseItem/completed notifications
    // behind this experimental thread option.  Keep the raw item itself
    // untouched and project it only at the Responses edge.
    ...(options.experimentalRawEvents === undefined || options.experimentalRawEvents
      ? { experimentalRawEvents: true }
      : {}),
  };
}

function responseThreadId(result: unknown): string {
  if (!object(result)) throw new Error("official_app_server_thread_start_invalid");
  const thread = object(result.thread) ? result.thread : undefined;
  const id = thread?.id ?? result.threadId ?? result.id;
  return string(id, "thread_id");
}

function responseTurnId(result: unknown): string | undefined {
  if (!object(result)) return undefined;
  const turn = object(result.turn) ? result.turn : undefined;
  const id = turn?.id ?? result.turnId ?? result.id;
  return typeof id === "string" && id ? id : undefined;
}

export function buildOfficialAppServerPlan(request: JsonObject, threadId?: string, options: OfficialResponsesAdapterOptions = {}, _preserveNativeReasoning = true, resumeClientHistory = false): OfficialAppServerPlan {
  if (request.previous_response_id != null) throw new Error("official_app_server_external_ancestry_unsupported");
  if (request.background === true) throw new Error("official_app_server_background_unsupported");
  const rawCatalog = options.nativeRawToolCatalog === true;
  if (rawCatalog && request.tools != null && (!Array.isArray(request.tools) || request.tools.some(tool => !object(tool) || typeof tool.type !== "string"))) {
    throw new Error("official_app_server_tools_invalid");
  }
  const toolCompatibility = !rawCatalog && Array.isArray(request.tools) ? new OfficialToolCompatibility(request.tools, {
    preserveRawCustom: options.nativeRawCustomTools === true,
    registerCallerCallbacks: request.tool_choice == null || request.tool_choice === "auto",
  }) : undefined;
  const compatible = toolCompatibility?.enabled ? toolCompatibility : undefined;
  const sourceInput = typeof request.input === "string"
    ? [{ type: "message", role: "user", content: request.input }]
    : request.input;
  if (!Array.isArray(sourceInput) || sourceInput.length === 0) throw new Error("official_app_server_input_required");
  const leadingTools = rawCatalog ? leadingLiteToolCatalog(request) : undefined;
  const dynamicTools = rawCatalog ? [{ type: "rawCatalog", tools: structuredClone(leadingTools?.tools ?? request.tools ?? []) }] : mapResponsesToolsToAppServerDynamicTools(compatible?.tools ?? request.tools, {
    allowRawCustom: options.nativeRawCustomTools === true,
  });
  if (!threadId && options.requireCallerRegistration && !compatible?.callerRegistration) {
    throw Object.assign(new Error("official_app_server_caller_registration_required"), {statusCode:409});
  }
  const nativeInput = compatible ? compatible.nativeHistory(sourceInput) : sourceInput;
  const rawItems = options.allowRawHistory !== false ? validateRawResponsesItems(nativeInput) : undefined;
  const currentInstructions = rawCatalog && options.nativeCurrentInstructions === true ? currentLiteInstructions(request) : undefined;
  const injectedRawItems = rawItems?.flatMap((item, index) =>
    (index === 0 && leadingTools?.consume) || currentInstructions?.indexes.includes(index) ? [] : [normalizeRawItemForInjection(item)]);
  // A consumed prefix still updates the request's current tool mappings,
  // including on a reused thread with no remaining history to inject.
  let historyItems: JsonObject[] | undefined = leadingTools !== undefined ? [] : undefined;
  let currentInput: unknown[] = sourceInput;
  let toolOutput: JsonObject | undefined;
  let replayingHistory = false;
  if (resumeClientHistory && injectedRawItems && !object(request.tool_output)) {
    // A new desktop context window can contain readable summary/history rather
    // than an opaque compaction item. Resume that exact ordered replacement;
    // never append a synthetic user message or replay a removed tool.
    historyItems = injectedRawItems;
    currentInput = [];
    replayingHistory = true;
  } else if (injectedRawItems?.length === 0) {
    // All input was moved to current configuration. A fresh turn still
    // requires an actionable input; only a verified history resume can run empty.
    throw new Error("official_app_server_current_input_required");
  } else if (injectedRawItems && injectedRawItems.length > 1) {
    const last = injectedRawItems.at(-1)!;
    if (last.type === "message" && last.role === "user") {
      historyItems = injectedRawItems.slice(0, -1);
      currentInput = [last];
    } else if (isToolReceiptItem(last)) {
      if (!object(request.tool_output) && hasCompleteToolReceiptHistory(injectedRawItems)) {
        // Without a live RPC waiter this is historical replay, not a desktop
        // toolOutput notification. Native toolOutput omits call_id and causes
        // the preceding call to be repaired as "aborted". Inject the complete
        // pairs once, then start with empty input to preserve their identities.
        historyItems = injectedRawItems;
        replayingHistory = true;
      } else {
        if (last.type === "tool_search_output") throw new Error("official_app_server_tool_search_receipt_without_call");
        historyItems = injectedRawItems.slice(0, -1);
        toolOutput = mapResponsesToolOutputToAppServer(last, historyItems);
      }
      currentInput = [];
    } else if (last.type === "message" && last.role === "developer" && !object(request.tool_output)
      && isToolReceiptItem(injectedRawItems.findLast(item => !(item.type === "message" && item.role === "developer")))
      && hasCompleteToolReceiptHistory(injectedRawItems)) {
      // The desktop can append developer instructions after real tool receipts.
      // Those instructions are not a new user input and must not hide the
      // completed continuation. Inject the entire original sequence once;
      // never reorder instructions, drop receipt images, or replay a tool.
      historyItems = injectedRawItems;
      currentInput = [];
      replayingHistory = true;
    } else if (last.type === "message" && last.role === "developer" && !object(request.tool_output)
      && injectedRawItems.findLast(item => !(item.type === "message" && item.role === "developer"))?.type === "message"
      && injectedRawItems.findLast(item => !(item.type === "message" && item.role === "developer"))?.role === "user") {
      // The desktop also appends developer context after a new user message.
      // A user message carrying an image must remain the current app-server
      // input: thread/inject_items preserves the raw item but does not make an
      // image part available to the model for the newly started turn. Keep the
      // developer tail in the injected prefix (its role and bytes remain
      // intact), while sending the image-bearing user item through turn/start.
      const userIndex = injectedRawItems.findLastIndex(item => !(item.type === "message" && item.role === "developer"));
      const user = injectedRawItems[userIndex]!;
      mapResponsesInputToAppServerInput([user]);
      if (userInputContainsImage(user)) {
        historyItems = [...injectedRawItems.slice(0, userIndex), ...injectedRawItems.slice(userIndex + 1)];
        currentInput = [user];
      } else {
        historyItems = injectedRawItems;
        currentInput = [];
        replayingHistory = true;
      }
    } else if ((last.type === "compaction" || last.type === "agent_message") && !object(request.tool_output)) {
      // A native post-compaction continuation has no new user message. Keep
      // the complete replacement window (including its final opaque checkpoint)
      // and resume via inject_items + turn/start(input: []), not turn/steer.
      // Agent messages also trigger native continuation without a new user
      // message. Retain author/recipient and opaque content without projection.
      // Do not append synthetic text or reorder any supplied item.
      historyItems = injectedRawItems;
      currentInput = [];
      replayingHistory = true;
    } else {
      throw new Error("official_app_server_current_input_required");
    }
  } else if (injectedRawItems && injectedRawItems.length === 1) {
    const only = injectedRawItems[0];
    if (only.type === "message" && only.role === "user") currentInput = [only];
    else if (isToolReceiptItem(only)) {
      if (only.type === "tool_search_output") throw new Error("official_app_server_tool_search_receipt_without_call");
      toolOutput = mapResponsesToolOutputToAppServer(only);
      currentInput = [];
    } else if ((only.type === "compaction" || only.type === "agent_message") && !object(request.tool_output)) {
      historyItems = injectedRawItems;
      currentInput = [];
      replayingHistory = true;
    } else throw new Error("official_app_server_current_input_required");
  }
  const mappedInput = currentInput.length ? mapResponsesInputToAppServerInput(currentInput) : [];
  const selectedModel = optionalString(options.model ?? request.model, "model");
  const reasoning = responseReasoning(request);
  const additionalContext = object(request.additionalContext) ? request.additionalContext
    : object(request.additional_context) ? request.additional_context : undefined;
  const responsesapiClientMetadata = object(request.responsesapiClientMetadata) ? request.responsesapiClientMetadata
    : object(request.responses_api_client_metadata) ? request.responses_api_client_metadata : undefined;
  const clientUserMessageId = optionalString(request.clientUserMessageId ?? request.client_user_message_id, "client_user_message_id");
  const turnParams: JsonObject = {
    threadId: threadId ?? "",
    input: mappedInput,
    ...(selectedModel ? { model: selectedModel } : {}),
    ...(reasoning.effort ? { effort: reasoning.effort } : {}),
    ...(reasoning.summary ? { summary: reasoning.summary } : {}),
    ...(typeof request.cwd === "string" && request.cwd ? { cwd: request.cwd } : {}),
    ...(object(request.tool_output) ? { toolOutput: request.tool_output } : {}),
    ...(toolOutput ? { toolOutput } : {}),
    ...(additionalContext ? { additionalContext } : {}),
    ...(responsesapiClientMetadata ? { responsesapiClientMetadata } : {}),
    ...(clientUserMessageId ? { clientUserMessageId } : {}),
  };
  const requestedTurnId = optionalString(request.expected_turn_id ?? request.turn_id ?? (object(request.metadata) ? request.metadata.turn_id ?? request.metadata.turnId : undefined), "turn_id");
  // Official desktop JS uses turn/start(input: [], toolOutput) for a tool
  // receipt, even when an active turn id is present. turn/steer is reserved
  // for new user input while the active turn is running.
  const steer = !replayingHistory && !toolOutput && !object(request.tool_output) && (request.steer === true || requestedTurnId !== undefined);
  const turnSteer = steer && requestedTurnId ? {
    method: "turn/steer" as const,
    params: {
      threadId: threadId ?? "", expectedTurnId: requestedTurnId, input: mappedInput,
      ...(additionalContext ? { additionalContext } : {}),
      ...(responsesapiClientMetadata ? { responsesapiClientMetadata } : {}),
      ...(clientUserMessageId ? { clientUserMessageId } : {}),
    },
  } : undefined;
  return {
    ...(currentInstructions ? { currentInstructions: currentInstructions.config } : {}),
    ...(!threadId ? { threadStart: { method: "thread/start", params: { ...responseThreadStart(request, options, dynamicTools),
      ...(currentInstructions?.config ?? {}),
      ...(compatible?.requiresCompatibilityConfig ? { config: compatible.config(), environments: [], sandbox: "read-only", approvalPolicy: "never",
        // The native delegate receives the original call; wrapper instructions
        // apply only to the legacy client_custom_ conversion, never raw tools.
        ...(options.nativeRawCustomTools === true ? {} : {
          baseInstructions: [typeof request.instructions === "string" ? request.instructions : "", compatible.instructions()].filter(Boolean).join("\n\n") }) } : {}) } } } : {}),
    ...(compatible ? { toolCompatibility: compatible } : {}),
    ...(historyItems?.length && threadId ? { historyInject: { method: "thread/inject_items", params: { threadId, items: historyItems } } } : {}),
    turnStart: { method: "turn/start", params: turnParams },
    ...(turnSteer ? { turnSteer } : {}),
    mappedInput,
    ...(historyItems ? { historyItems } : {}),
    ...(toolOutput ? { toolOutput } : {}),
    ...(rawItems ? { consumedItems: rawItems } : {}),
    ...(dynamicTools ? { dynamicTools } : {}),
  };
}

function sseEvent(type: string, responseId: string, extra: JsonObject = {}): ResponsesSseEvent {
  return { type, response_id: responseId, ...extra };
}

interface NotificationProjectionState {
  responseId: string;
  model?: string;
  itemId: string;
  text: string;
  outputStarted: boolean;
  completed: boolean;
  nextOutputIndex?: number;
  functionCalls?: Map<string, { outputIndex: number; callId: string; name: string; arguments: string; namespace?: string }>;
  reasoningText?: string;
  outputItems?: JsonObject[];
  outputItemIndexes?: Map<string, number>;
  outputItemClosed?: Set<string>;
  // Already executed by the native server. These are history, not commands
  // for the downstream client to execute again.
  nativeImageCalls?: Map<string, JsonObject>;
  nativeImageReceipts?: Set<string>;
  rawMessageSeen?: boolean;
  searchOutput?: "action" | "sources";
  includeSearchResults?: boolean;
  inputItemIds?: Set<string>;
  turnId?: string;
  rawEvents?: JsonObject[];
  nativeUsageByResponse?: Map<string, { threadId: string; turnId: string; usage: JsonObject }>;
  nativeUsageInvalid?: boolean;
}

// rawResponse/completed is per physical response. thread/tokenUsage/updated is
// a history estimate and must never become a billable response usage object.
function nativeUsageCounter(...aliases: unknown[]): number | undefined {
  const supplied = aliases.filter(value => value !== undefined);
  if (!supplied.length || !supplied.every(value => Number.isSafeInteger(value) && Number(value) >= 0 && value === supplied[0])) return undefined;
  return supplied[0] as number;
}

function rememberNativeUsage(params: JsonObject, state: NotificationProjectionState): void {
  const { threadId, turnId, responseId } = params;
  if (![threadId, turnId, responseId].every(value => typeof value === "string" && value.length > 0 && value.length <= 256)
    || !object(params.usage)) { state.nativeUsageInvalid = true; return; }
  const value = params.usage;
  const inputDetails = value.input_tokens_details, outputDetails = value.output_tokens_details;
  if ((inputDetails !== undefined && !object(inputDetails)) || (outputDetails !== undefined && !object(outputDetails))) {
    state.nativeUsageInvalid = true; return;
  }
  const inputDetailsObject = object(inputDetails) ? inputDetails : undefined;
  const outputDetailsObject = object(outputDetails) ? outputDetails : undefined;
  const usage = {
    input_tokens: nativeUsageCounter(value.input_tokens, value.inputTokens),
    output_tokens: nativeUsageCounter(value.output_tokens, value.outputTokens),
    total_tokens: nativeUsageCounter(value.total_tokens, value.totalTokens),
    // The official raw completion carries these counters. Do not invent zero
    // for a missing cache count: that could charge cached input as uncached.
    input_tokens_details: { cached_tokens: nativeUsageCounter(value.cached_input_tokens, value.cachedInputTokens, inputDetailsObject?.cached_tokens) },
    output_tokens_details: { reasoning_tokens: nativeUsageCounter(value.reasoning_output_tokens, value.reasoningOutputTokens, outputDetailsObject?.reasoning_tokens) },
  };
  if (![usage.input_tokens, usage.output_tokens, usage.total_tokens, usage.input_tokens_details.cached_tokens,
    usage.output_tokens_details.reasoning_tokens].every(n => Number.isSafeInteger(n) && Number(n) >= 0)
    || Number(usage.total_tokens) !== Number(usage.input_tokens) + Number(usage.output_tokens)
    || Number(usage.input_tokens_details.cached_tokens) > Number(usage.input_tokens)
    || Number(usage.output_tokens_details.reasoning_tokens) > Number(usage.output_tokens)) {
    state.nativeUsageInvalid = true; return;
  }
  const record = { threadId: threadId as string, turnId: turnId as string, usage };
  const records = state.nativeUsageByResponse ??= new Map();
  const previous = records.get(responseId as string);
  if (previous && JSON.stringify(previous) !== JSON.stringify(record)) state.nativeUsageInvalid = true;
  else records.set(responseId as string, record);
}

function completedNativeUsage(state: NotificationProjectionState): JsonObject | undefined {
  if (state.nativeUsageInvalid || !state.nativeUsageByResponse?.size) return undefined;
  let input = 0, output = 0, total = 0, cached = 0, reasoning = 0;
  for (const { usage } of state.nativeUsageByResponse.values()) {
    input += Number(usage.input_tokens); output += Number(usage.output_tokens); total += Number(usage.total_tokens);
    cached += Number((usage.input_tokens_details as JsonObject).cached_tokens);
    reasoning += Number((usage.output_tokens_details as JsonObject).reasoning_tokens);
  }
  if (![input, output, total, cached, reasoning].every(Number.isSafeInteger) || total !== input + output) return undefined;
  return { input_tokens: input, output_tokens: output, total_tokens: total,
    input_tokens_details: { cached_tokens: cached }, output_tokens_details: { reasoning_tokens: reasoning } };
}

function jsonText(value: unknown): string {
  // item/tool/call.arguments is a JSON value (including string scalars),
  // not an already serialized Responses arguments field. Native delegated
  // calls retain originalItem above this boundary and must not use this helper.
  try { return JSON.stringify(value) ?? "null"; } catch { return "null"; }
}

/** Return the final tool receipt in a Responses request, if it is a
 * continuation of an app-server tool call.  The HTTP service uses this only
 * to avoid opening a second consumer on the original SSE stream. */
function isToolReceiptItem(item: unknown): item is JsonObject & { type: "function_call_output" | "custom_tool_call_output" | "tool_search_output" } {
  return object(item) && (item.type === "function_call_output" || item.type === "custom_tool_call_output"
    || (item.type === "tool_search_output" && item.execution === "client"));
}

export function responsesStandaloneToolOutput(request: JsonObject): JsonObject | undefined {
  if (object(request.tool_output)) return request.tool_output;
  if (!Array.isArray(request.input) || request.input.length === 0) return undefined;
  const item = request.input.at(-1);
  if (!isToolReceiptItem(item)) return undefined;
  // This is a discriminator, not a wire-format conversion. Legacy RPC name
  // resolution happens in mapResponsesToolOutputToAppServer/submitToolOutput;
  // native delegation must receive the caller's original receipt fields.
  return item;
}

// Keep the internal call site explicit while exposing the same exact
// discriminator to the isolated HTTP service.
const standaloneToolOutput = responsesStandaloneToolOutput;

function ensureResponseCreated(state: NotificationProjectionState): ResponsesSseEvent[] {
  if (state.outputStarted) return [];
  state.outputStarted = true;
  return [sseEvent("response.created", state.responseId, { response: { id: state.responseId, object: "response", status: "in_progress", model: state.model ?? null } })];
}

function completedStandaloneSearch(item: JsonObject, state: NotificationProjectionState): JsonObject | undefined {
  const mode = state.searchOutput;
  if (!mode || item.type !== "webSearch" || typeof item.id !== "string" || !item.id
    || !Array.isArray(item.results) || !object(item.action)) return undefined;
  const native = item.action;
  let action: JsonObject | undefined;
  if (native.type === "search") {
    const queries = Array.isArray(native.queries) && native.queries.every(q => typeof q === "string") ? native.queries : [];
    const query = typeof native.query === "string" ? native.query : item.query;
    if (!queries.length && (typeof query !== "string" || !query)) return undefined;
    action = { type: "search", queries: queries.length ? queries : [query] };
    if (typeof native.query === "string") action.query = native.query;
    if (mode === "sources") {
      const urls = new Set<string>();
      for (const result of item.results) {
        if (!object(result)) continue;
        const url = result.type === "image_result" ? result.source_website_url : result.url;
        if (typeof url === "string" && URL.canParse(url)
          && ["http:", "https:"].includes(new URL(url).protocol)) urls.add(url);
      }
      action.sources = [...urls].map(url => ({ type: "url", url }));
    }
  } else if (native.type === "openPage" && typeof native.url === "string") {
    action = { type: "open_page", url: native.url };
  } else if (native.type === "findInPage" && typeof native.url === "string" && typeof native.pattern === "string") {
    action = { type: "find_in_page", url: native.url, pattern: native.pattern };
  } else if (native.type !== "other" || !state.includeSearchResults) {
    return undefined;
  }
  return { type: "web_search_call", id: item.id, status: "completed", ...(action ? { action } : {}),
    ...(state.includeSearchResults ? { results: structuredClone(item.results) } : {}) };
}

function responseOutputCandidate(item: JsonObject): JsonObject | undefined {
  if (item.type === "message") return item.role === "assistant" ? item : undefined;
  if (item.type === "reasoning" || item.type === "function_call" || item.type === "custom_tool_call"
    || item.type === "tool_search_call" || item.type === "web_search_call" || item.type === "image_generation_call"
    || item.type === "local_shell_call" || item.type === "compaction") return item;
  return undefined;
}

function isNativeImageCall(item: JsonObject | undefined): boolean {
  return item?.type === "function_call" && item.namespace === "image_gen"
    && item.name === "imagegen" && typeof item.call_id === "string" && !!item.call_id;
}

function isNativeImageReceipt(item: JsonObject | undefined, state: NotificationProjectionState): boolean {
  return item?.type === "function_call_output" && typeof item.call_id === "string"
    && state.nativeImageCalls?.has(item.call_id) === true;
}

function rememberOutputItem(state: NotificationProjectionState, item: JsonObject): { outputIndex: number; first: boolean } {
  const key = typeof item.id === "string" && item.id ? item.id : JSON.stringify(item);
  const indexes = state.outputItemIndexes ??= new Map();
  const existing = indexes.get(key);
  if (existing !== undefined) return { outputIndex: existing, first: false };
  const outputIndex = state.nextOutputIndex ?? 0;
  state.nextOutputIndex = outputIndex + 1;
  indexes.set(key, outputIndex);
  (state.outputItems ??= []).push(item);
  return { outputIndex, first: true };
}

function toolCallFromServerRequest(request: JsonRpcServerRequest, fallbackTurnId?: string): OfficialAppServerToolCall | undefined {
  if (request.method !== "item/tool/call" && request.method !== "codexpp/tool/call") return undefined;
  const params = object(request.params) ? request.params : {};
  const callId = typeof params.callId === "string" ? params.callId : undefined;
  const rawName = request.method === "codexpp/tool/call" ? params.name : params.tool;
  const name = typeof rawName === "string" ? rawName : undefined;
  const threadId = typeof params.threadId === "string" ? params.threadId : undefined;
  const turnId = typeof params.turnId === "string" ? params.turnId : fallbackTurnId;
  if (!callId || !name || !threadId || !turnId) return undefined;
  return {
    requestId: request.id,
    callId,
    threadId,
    turnId,
    name,
    ...(typeof params.namespace === "string" ? { namespace: params.namespace } : {}),
    arguments: params.arguments,
  };
}

function projectToolCallRequest(request: JsonRpcServerRequest, state: NotificationProjectionState, fallbackTurnId?: string): ResponsesSseEvent[] {
  const call = toolCallFromServerRequest(request, fallbackTurnId);
  if (!call) return [sseEvent("app_server.request", state.responseId, { request_id: request.id, method: request.method, params: request.params ?? {} })];
  if (request.method === "codexpp/tool/call") {
    const original = request.params?.originalItem;
    if (!object(original)) throw new Error("native_delegation_original_item_required");
    const item = structuredClone(original);
    const events = ensureResponseCreated(state);
    const { outputIndex, first } = rememberOutputItem(state, item);
    if (first) events.push(sseEvent("response.output_item.added", state.responseId, { output_index: outputIndex, item }));
    const field = item.type === "function_call" ? "arguments" : item.type === "custom_tool_call" ? "input" : undefined;
    if (field && typeof item[field] === "string") {
      const prefix = field === "arguments" ? "response.function_call_arguments" : "response.custom_tool_call_input";
      events.push(sseEvent(`${prefix}.delta`, state.responseId, { item_id: item.id, output_index: outputIndex, delta: item[field] }));
      events.push(sseEvent(`${prefix}.done`, state.responseId, { item_id: item.id, output_index: outputIndex, [field]: item[field] }));
    }
    return events;
  }
  const events = ensureResponseCreated(state);
  const argumentsText = jsonText(call.arguments);
  const item = {
    id: call.callId,
    type: "function_call",
    call_id: call.callId,
    name: call.name,
    arguments: argumentsText,
    ...(call.namespace ? { namespace: call.namespace } : {}),
    status: "in_progress",
  };
  const remembered = rememberOutputItem(state, item);
  const outputIndex = remembered.outputIndex;
  (state.functionCalls ??= new Map()).set(String(request.id), { outputIndex, callId: call.callId, name: call.name, arguments: argumentsText, ...(call.namespace ? { namespace: call.namespace } : {}) });
  if (remembered.first) events.push(sseEvent("response.output_item.added", state.responseId, { output_index: outputIndex, item }));
  events.push(sseEvent("response.function_call_arguments.delta", state.responseId, { item_id: call.callId, output_index: outputIndex, delta: argumentsText }));
  events.push(sseEvent("response.function_call_arguments.done", state.responseId, { item_id: call.callId, output_index: outputIndex, arguments: argumentsText }));
  return events;
}

function mapAppServerContentItemsToResponses(items: JsonObject[]): JsonObject[] {
  return items.map((item, index) => {
    const type = item.type;
    if (type === "inputText") {
      return { type: "input_text", text: string(item.text, `tool_output_text_${index}`) };
    }
    if (type === "inputImage") {
      const imageUrl = item.imageUrl ?? item.image_url;
      return {
        type: "input_image",
        image_url: string(imageUrl, `tool_output_image_${index}`),
        ...(typeof item.detail === "string" ? { detail: item.detail } : {}),
      };
    }
    if (type === "inputAudio") {
      const audioUrl = item.audioUrl ?? item.audio_url;
      return { type: "input_audio", audio_url: string(audioUrl, `tool_output_audio_${index}`) };
    }
    throw new Error(`official_app_server_tool_output_content_unsupported_at_${index}`);
  });
}

function projectToolCallResolved(request: JsonRpcServerRequest, result: OfficialAppServerToolResult, state: NotificationProjectionState): ResponsesSseEvent[] {
  const call = state.functionCalls?.get(String(request.id));
  if (!call) return [sseEvent("app_server.request.resolved", state.responseId, { request_id: request.id, result })];
  state.functionCalls?.delete(String(request.id));
  (state.outputItemClosed ??= new Set()).add(call.callId);
  const completedCall = {
    id: call.callId, type: "function_call", call_id: call.callId, name: call.name,
    arguments: call.arguments, ...(call.namespace ? { namespace: call.namespace } : {}),
    status: result.success ? "completed" : "failed",
  };
  if (state.outputItems) state.outputItems[call.outputIndex] = completedCall;
  const events: ResponsesSseEvent[] = [sseEvent("response.output_item.done", state.responseId, {
    output_index: call.outputIndex,
    item: completedCall,
  })];
  const responsesContentItems = mapAppServerContentItemsToResponses(result.contentItems ?? []);
  const output = responsesContentItems.length === 1 && responsesContentItems[0].type === "input_text"
    ? responsesContentItems[0].text
    : responsesContentItems;
  const outputIndex = state.nextOutputIndex ?? call.outputIndex + 1;
  state.nextOutputIndex = outputIndex + 1;
  const outputItem = { id: `${call.callId}_output`, type: "function_call_output", call_id: call.callId, output };
  (state.outputItems ??= []).push(outputItem);
  (state.outputItemIndexes ??= new Map()).set(outputItem.id, outputIndex);
  events.push(sseEvent("response.output_item.added", state.responseId, { output_index: outputIndex, item: outputItem }));
  events.push(sseEvent("response.output_item.done", state.responseId, { output_index: outputIndex, item: outputItem }));
  events.push(sseEvent("app_server.request.resolved", state.responseId, { request_id: request.id, result }));
  return events;
}

/** Project only the known app-server notifications into semantic Responses
 * events. The projection is intentionally not advertised as byte-equivalent
 * to the frozen raw SSE protocol. */
const capacityRetryDelayMs = 8_000;
const maxCapacityRetries = 3;

function isNativeCapacityError(notification: JsonRpcNotification): boolean {
  if (notification.method !== "error" && notification.method !== "codexpp/transport/error") return false;
  const params = notification.params;
  if (!params || typeof params !== "object") return false;
  if (!params.error || typeof params.error !== "object") return false;
  const error = params.error as Record<string, unknown>;
  return error.codexErrorInfo === "serverOverloaded"
    || error.code === "server_overloaded"
    || error.message === "Selected model is at capacity. Please try a different model."
    || error.additionalDetails === "Selected model is at capacity. Please try a different model."
    || error.additionalDetails === "stream disconnected before completion: Selected model is at capacity. Please try a different model.";
}

export function projectAppServerNotification(notification: JsonRpcNotification, state: NotificationProjectionState, disableAutomaticRetries = false): ResponsesSseEvent[] {
  const params = object(notification.params) ? notification.params : {};
  if (state.completed) return [];
  if (notification.method === "item/agentMessage/delta") {
    const delta = typeof params.delta === "string" ? params.delta : "";
    if (!delta) return [];
    const messageItemId = typeof params.itemId === "string" && params.itemId ? params.itemId : state.itemId;
    if (state.inputItemIds?.has(messageItemId) || state.outputItemClosed?.has(messageItemId)) return [];
    state.itemId = messageItemId;
    const events = ensureResponseCreated(state);
    const message = { id: messageItemId, type: "message", role: "assistant", content: [] };
    const remembered = rememberOutputItem(state, message);
    const outputIndex = remembered.outputIndex;
    if (remembered.first) {
      events.push(sseEvent("response.output_item.added", state.responseId, { output_index: outputIndex, item: message }));
      events.push(sseEvent("response.content_part.added", state.responseId, { item_id: messageItemId, output_index: outputIndex, content_index: 0, part: { type: "output_text", text: "" } }));
    }
    const messageOutput = state.outputItems?.[outputIndex];
    if (messageOutput?.type === "message" && messageOutput.role === "assistant") {
      const previousText = Array.isArray(messageOutput.content) ? messageOutput.content
        .map(part => object(part) && part.type === "output_text" && typeof part.text === "string" ? part.text : "").join("") : "";
      state.text = previousText + delta;
      messageOutput.content = [{ type: "output_text", text: state.text }];
    }
    events.push(sseEvent("response.output_text.delta", state.responseId, { item_id: messageItemId, output_index: outputIndex, content_index: 0, delta }));
    return events;
  }
  if (notification.method === "item/reasoning/summaryTextDelta" || notification.method === "item/reasoning/textDelta") {
    const delta = typeof params.delta === "string" ? params.delta : "";
    if (!delta) return [];
    const events = ensureResponseCreated(state);
    state.reasoningText = `${state.reasoningText ?? ""}${delta}`;
    const itemId = typeof params.itemId === "string" ? params.itemId : `reasoning_${state.responseId}`;
    const indexes = state.outputItemIndexes ??= new Map();
    if (!indexes.has(itemId)) {
      const outputIndex = state.nextOutputIndex ?? 0;
      state.nextOutputIndex = outputIndex + 1;
      indexes.set(itemId, outputIndex);
      const reasoning = { id: itemId, type: "reasoning", status: "in_progress", summary: [] };
      (state.outputItems ??= []).push(reasoning);
      events.push(sseEvent("response.output_item.added", state.responseId, { output_index: outputIndex, item: reasoning }));
      if (notification.method === "item/reasoning/summaryTextDelta") {
        events.push(sseEvent("response.reasoning_summary_part.added", state.responseId, { item_id: itemId, output_index: outputIndex, summary_index: params.summaryIndex ?? 0, part: { type: "summary_text", text: "" } }));
      }
    }
    const outputIndex = indexes.get(itemId) ?? params.outputIndex ?? 0;
    const reasoningItem = state.outputItems?.[outputIndex];
    if (reasoningItem) {
      if (notification.method === "item/reasoning/summaryTextDelta") {
        const summaryIndex = typeof params.summaryIndex === "number" ? params.summaryIndex : 0;
        const summary = Array.isArray(reasoningItem.summary) ? [...reasoningItem.summary] : [];
        const previous = object(summary[summaryIndex]) && typeof summary[summaryIndex].text === "string" ? summary[summaryIndex].text : "";
        summary[summaryIndex] = { type: "summary_text", text: `${previous}${delta}` };
        reasoningItem.summary = summary;
      } else {
        const content = Array.isArray(reasoningItem.content) ? [...reasoningItem.content] : [];
        const previous = object(content[0]) && typeof content[0].text === "string" ? content[0].text : "";
        content[0] = { type: "reasoning_text", text: `${previous}${delta}` };
        reasoningItem.content = content;
      }
    }
    events.push(sseEvent(notification.method === "item/reasoning/textDelta" ? "response.reasoning_text.delta" : "response.reasoning_summary_text.delta", state.responseId, { item_id: itemId, output_index: outputIndex, summary_index: params.summaryIndex ?? 0, delta }));
    return events;
  }
  if (notification.method === "item/reasoning/summaryPartAdded") {
    const events = ensureResponseCreated(state);
    const itemId = typeof params.itemId === "string" ? params.itemId : `reasoning_${state.responseId}`;
    const indexes = state.outputItemIndexes ??= new Map();
    if (!indexes.has(itemId)) {
      const outputIndex = state.nextOutputIndex ?? 0;
      state.nextOutputIndex = outputIndex + 1;
      indexes.set(itemId, outputIndex);
      const reasoning = { id: itemId, type: "reasoning", status: "in_progress", summary: [] };
      (state.outputItems ??= []).push(reasoning);
      events.push(sseEvent("response.output_item.added", state.responseId, { output_index: outputIndex, item: reasoning }));
    }
    const outputIndex = indexes.get(itemId) ?? 0;
    const reasoningItem = state.outputItems?.[outputIndex];
    if (reasoningItem) {
      const summaryIndex = typeof params.summaryIndex === "number" ? params.summaryIndex : 0;
      const summary = Array.isArray(reasoningItem.summary) ? [...reasoningItem.summary] : [];
      if (!object(summary[summaryIndex])) summary[summaryIndex] = { type: "summary_text", text: "" };
      reasoningItem.summary = summary;
    }
    events.push(sseEvent("response.reasoning_summary_part.added", state.responseId, {
      item_id: itemId,
      output_index: outputIndex,
      summary_index: typeof params.summaryIndex === "number" ? params.summaryIndex : 0,
      part: { type: "summary_text", text: "" },
    }));
    return events;
  }
  if (notification.method === "rawResponse/completed") {
    const events = ensureResponseCreated(state);
    (state.rawEvents ??= []).push(params);
    rememberNativeUsage(params, state);
    // RPC diagnostics are local state, not public Responses SSE events.
    return events;
  }
  if (notification.method === "item/completed" || notification.method === "rawResponseItem/completed") {
    let item = object(params.item) ? params.item : undefined;
    if (notification.method === "item/completed") {
      // Standalone search delivers its result list only in the completed UI
      // notification. Other UI items have their own raw Responses counterpart.
      if (!item || !params.turnId || (state.turnId && params.turnId !== state.turnId)) return [];
      item = completedStandaloneSearch(item, state);
      if (!item || state.outputItemClosed?.has(String(item.id))) return [];
    }
    const itemMetadata = item && object(item.internal_chat_message_metadata_passthrough)
      ? item.internal_chat_message_metadata_passthrough : undefined;
    const itemTurnId = typeof itemMetadata?.turn_id === "string" ? itemMetadata.turn_id : undefined;
    const currentTurnId = state.turnId ?? (typeof params.turnId === "string" ? params.turnId : undefined);
    if (item && ((item.type === "message" && item.role !== "assistant")
      || (typeof item.id === "string" && state.inputItemIds?.has(item.id))
      || (itemTurnId && currentTurnId && itemTurnId !== currentTurnId))) {
      // Raw native notifications also report consumed input. Its role/item/turn
      // provenance must not become model output. Do not compare message text:
      // the current model may legitimately repeat an earlier answer.
      return [];
    }
    if (item && isNativeImageCall(item)) {
      (state.nativeImageCalls ??= new Map()).set(String(item.call_id), structuredClone(item));
      return [];
    }
    if (item && isNativeImageReceipt(item, state)) {
      const received = state.nativeImageReceipts ??= new Set<string>();
      if (received.has(String(item.call_id))) return [];
      const call = state.nativeImageCalls!.get(String(item.call_id))!;
      // Keep both original objects, including native item IDs and opaque
      // metadata. Publishing output_item.done for this call would dispatch
      // it a second time in the official consumer. Completed output is the
      // history handoff; the client must import it without tool execution.
      rememberOutputItem(state, call);
      rememberOutputItem(state, structuredClone(item));
      received.add(String(item.call_id));
      return ensureResponseCreated(state);
    }
    const candidate = item ? responseOutputCandidate(item) : undefined;
    if (candidate) {
      const events = ensureResponseCreated(state);
      const remembered = rememberOutputItem(state, candidate);
      if (candidate.type === "message" && candidate.role === "assistant") state.rawMessageSeen = true;
      const key = typeof candidate.id === "string" && candidate.id ? candidate.id : JSON.stringify(candidate);
      const closed = state.outputItemClosed ??= new Set();
      if (!remembered.first && state.outputItems) {
        const previous = state.outputItems[remembered.outputIndex];
        state.outputItems[remembered.outputIndex] = candidate;
        if (closed.has(key) && candidate.type === "reasoning" && itemFingerprint(previous) !== itemFingerprint(candidate)) {
          events.push(sseEvent("response.output_item.done", state.responseId, { output_index: remembered.outputIndex, item: candidate }));
        }
      }
      if (!closed.has(key)) {
        if (remembered.first) events.push(sseEvent("response.output_item.added", state.responseId, { output_index: remembered.outputIndex, item: candidate }));
        if (candidate.type === "reasoning" && Array.isArray(candidate.summary)) {
          for (const [summaryIndex, part] of candidate.summary.entries()) {
            if (!object(part) || typeof part.text !== "string") continue;
            const position = { item_id: candidate.id, output_index: remembered.outputIndex, summary_index: summaryIndex };
            events.push(sseEvent("response.reasoning_summary_text.done", state.responseId, { ...position, text: part.text }));
            events.push(sseEvent("response.reasoning_summary_part.done", state.responseId, { ...position, part: { type: "summary_text", text: part.text } }));
          }
        }
        events.push(sseEvent("response.output_item.done", state.responseId, { output_index: remembered.outputIndex, item: candidate }));
        closed.add(key);
      }
      return events;
    }
    if (item) {
      const events = ensureResponseCreated(state);
      const remembered = rememberOutputItem(state, item);
      const key = typeof item.id === "string" && item.id ? item.id : JSON.stringify(item);
      const closed = state.outputItemClosed ??= new Set();
      if (!closed.has(key)) {
        // Preserve an actual raw upstream item in the completed output, but
        // never invent an app_server.* wire event for an unknown item type.
        closed.add(key);
      }
      return events;
    }
  }
  if (notification.method === "turn/completed") {
    const turn = object(params.turn) ? params.turn : params;
    const status = typeof turn.status === "string" ? turn.status : "completed";
    state.completed = true;
    state.nativeImageCalls?.clear();
    state.nativeImageReceipts?.clear();
    if (status !== "completed") {
      const error = object(turn.error) ? turn.error : { message: `app_server_turn_${status}` };
      return [...ensureResponseCreated(state), sseEvent("response.failed", state.responseId, { response: { id: state.responseId, object: "response", status: "failed", error } })];
    }
    const events: ResponsesSseEvent[] = ensureResponseCreated(state);
    for (const [textIndex, textItem] of (state.outputItems ?? []).entries()) {
      if (textItem.type !== "message" || textItem.role !== "assistant" || typeof textItem.id !== "string"
        || state.outputItemClosed?.has(textItem.id)) continue;
      const text = Array.isArray(textItem.content) ? textItem.content
        .map(part => object(part) && part.type === "output_text" && typeof part.text === "string" ? part.text : "").join("") : "";
      if (!text) continue;
      events.push(sseEvent("response.output_text.done", state.responseId, { item_id: textItem.id, output_index: textIndex, content_index: 0, text }));
      events.push(sseEvent("response.content_part.done", state.responseId, { item_id: textItem.id, output_index: textIndex, content_index: 0, part: { type: "output_text", text } }));
      events.push(sseEvent("response.output_item.done", state.responseId, { output_index: textIndex, item: textItem }));
      (state.outputItemClosed ??= new Set()).add(textItem.id);
    }
    const output = state.outputItems?.length
      ? state.outputItems
      : state.outputStarted && state.text.length > 0
        ? [{ id: state.itemId, type: "message", role: "assistant", content: [{ type: "output_text", text: state.text }] }]
        : [];
    const usage = completedNativeUsage(state);
    events.push(sseEvent("response.completed", state.responseId, { response: { id: state.responseId, object: "response", status: "completed", model: state.model ?? null, output,
      ...(usage ? { usage } : {}) } }));
    return events;
  }
  if (notification.method === "error" || notification.method === "codexpp/transport/error") {
    // Capacity is terminal for this caller: publish the original error now.
    // Other retryable transport errors still follow the official retry policy.
    if (params.willRetry === true && !isNativeCapacityError(notification) && !disableAutomaticRetries) return [];
    state.completed = true;
    state.nativeImageCalls?.clear();
    state.nativeImageReceipts?.clear();
    const originalError = object(params.error) ? params.error : params;
    // Some native capacity failures use responseStreamDisconnected plus a
    // reconnect progress message. Preserve that original payload, but give
    // the known terminal capacity reason its existing stable wire code.
    // An explicit vendor code always wins; no text-based generic retry.
    const error = isNativeCapacityError(notification)
      && (originalError.code == null || originalError.code === "")
      ? { ...originalError, code: "server_overloaded" }
      : originalError;
    return [...ensureResponseCreated(state), sseEvent("response.failed", state.responseId, { response: { id: state.responseId, object: "response", status: "failed", error } })];
  }
  return [];
}

export function formatResponsesSseEvent(event: ResponsesSseEvent): string {
  return `event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`;
}

function createQueue<T>() {
  const values: T[] = [];
  const waiters: Array<(value: T | undefined) => void> = [];
  let ended = false;
  return {
    push(value: T) { const waiter = waiters.shift(); if (waiter) waiter(value); else values.push(value); },
    next(): Promise<T | undefined> { return values.length ? Promise.resolve(values.shift()) : ended ? Promise.resolve(undefined) : new Promise(resolve => waiters.push(resolve)); },
    end() { ended = true; while (waiters.length) waiters.shift()!(undefined); },
  };
}

export class OfficialAppServerResponsesAdapter {
  private readonly sessions = new Map<string, string>();
  private readonly injectedHistory = new Map<string, JsonObject[]>();
  /**
   * The app-server thread is stateful: a completed user turn and its native
   * output are already resident in the thread.  A downstream Responses client
   * may nevertheless send its complete history again on the next request.
   * Keep that acknowledged boundary locally so only a genuinely new suffix
   * is injected.  This map is adapter state only; it is never serialized to
   * the official RPC or Responses response.
   */
  private readonly confirmedHistory = new Map<string, JsonObject[]>();
  /** Only the latest proven completed boundary per session; never saved bodies. */
  private readonly reusableClientThreads = new Map<string, ClientThreadCheckpoint>();
  private readonly threadDynamicTools = new Map<string, { tools: JsonObject[]; cacheOnly: boolean }>();
  private readonly sessionActiveTurns = new Map<string, string>();
  /** One FIFO tail per exact external session, matching the server-assistant
   * session-thread fix from b4f6fbb1. Different sessions never wait on this
   * map; control receipts use the separate controlTails queue below so an
   * active turn can receive its tool result without deadlocking the FIFO. */
  private readonly sessionTails = new Map<string, Promise<void>>();
  private readonly sessionWaiters = new Map<string, Set<() => void>>();
  /** Number of ordinary starts/compactions occupying each session FIFO,
   * including the active operation.  Tool receipts intentionally do not use
   * this counter: they are control messages required to finish the active
   * turn and must not deadlock behind it. */
  private readonly sessionQueueDepth = new Map<string, number>();
  private readonly controlTails = new Map<string, Promise<void>>();
  private readonly activeTurns = new Map<string, InternalOfficialAppServerAdapterTurn>();
  private readonly toolCallNames = new Map<string, { name: string; namespace?: string }>();
  private readonly responses = new Map<string, { session?: string; threadId: string; turnId?: string }>();
  private responseSequence = 0;
  private transportReplaced = false;

  constructor(private transport: OfficialAppServerResponsesTransport, private readonly options: OfficialResponsesAdapterOptions = {}) {}

  /**
   * Replace the native transport after the authenticated desktop account has
   * changed.  The transport is an account boundary: thread ids, response ids,
   * tool mappings and history snapshots from the previous account must never
   * be reused with the new app-server process.  The launcher calls this only
   * while the adapter is idle, so this changes local lifecycle state and does
   * not alter any official RPC or Responses field.
   */
  replaceTransport(transport: OfficialAppServerResponsesTransport): void {
    if (!this.isIdle()) throw Object.assign(new Error("official_account_changed_busy"), {
      code: "official_account_changed_busy", statusCode: 409,
    });
    this.sessions.clear();
    this.injectedHistory.clear();
    this.confirmedHistory.clear();
    for (const checkpoint of this.reusableClientThreads.values()) checkpoint.lease.release();
    this.reusableClientThreads.clear();
    this.threadDynamicTools.clear();
    this.sessionActiveTurns.clear();
    this.sessionTails.clear();
    this.sessionQueueDepth.clear();
    this.controlTails.clear();
    this.activeTurns.clear();
    this.toolCallNames.clear();
    this.responses.clear();
    this.responseSequence = 0;
    this.transport = transport;
    this.transportReplaced = true;
  }

  /** True only when no request, turn, or per-session queue still owns the
   * current native account boundary. */
  isIdle(): boolean {
    return this.activeTurns.size === 0
      && this.sessionQueueDepth.size === 0
      && this.sessionTails.size === 0
      && this.controlTails.size === 0;
  }

  hasResponseId(id: unknown): boolean { return typeof id === "string" && this.responses.has(id); }
  hasSession(session: string): boolean { return this.sessions.has(session); }
  sessionBusy(session: string): boolean {
    return this.activeTurns.has(session) || this.sessionTails.has(session) || this.controlTails.has(session);
  }

  private nativeRawCustomTools(): boolean {
    return this.transport.nativeToolDelegation === true && this.transport.nativeRawCustomTools === true;
  }

  private planOptions(request?: JsonObject): OfficialResponsesAdapterOptions {
    const hasFlatCallbacks = Array.isArray(request?.tools) && hasUnscopedCallbackPair(request.tools);
    return { ...this.options,
      ...(this.nativeRawCustomTools() ? { nativeRawCustomTools: true } : {}),
      ...(this.transport.ensureCurrentInstructions ? { nativeCurrentInstructions: true } : {}),
      ...(this.transport.nativeToolDelegation === true && this.transport.nativeRawToolCatalog === true && !hasFlatCallbacks
        ? { nativeRawToolCatalog: true } : {}) };
  }

  private historyBoundary(threadId: string): JsonObject[] {
    return this.confirmedHistory.get(threadId) ?? this.injectedHistory.get(threadId) ?? [];
  }

  private clientReuseConfiguration(request: JsonObject, session: string | undefined, completed = false, clearSummary = false): string {
    // These fields select the caller/HTTP phase, not native execution settings.
    // History/window identity is not a reuse gate. Only explicitly supported
    // per-turn model/effort/summary overrides may change on a completed thread.
    const configuration = { ...request };
    for (const key of ["input", "metadata", "client_metadata", "response_id", "responseId", "previous_response_id", "previousResponseId", "stream"]) delete configuration[key];
    // A completed thread accepts an explicit model through official turn/start.
    // Preserve presence, but let that RPC update the model without changing the
    // thread. An active tool waiter still requires its original model/config.
    if (completed && typeof configuration.model === "string") configuration.model = true;
    if (completed && object(configuration.reasoning)) {
      configuration.reasoning = { ...configuration.reasoning };
      for (const key of ["effort", "summary"]) {
        if (typeof (configuration.reasoning as JsonObject)[key] === "string") (configuration.reasoning as JsonObject)[key] = true;
      }
      if (clearSummary) delete (configuration.reasoning as JsonObject).summary;
    }
    // Only the explicit interrupted-turn path may clear summary delivery. It
    // sends official turn/start summary:none, which also suppresses the native
    // sequential-cutoff stream option. Other settings retain their identity.
    if (clearSummary && object(configuration.stream_options)
      && Object.keys(configuration.stream_options).length === 1
      && configuration.stream_options.reasoning_summary_delivery === "sequential_cutoff") delete configuration.stream_options;
    return itemFingerprint([configuration,
      this.options.model, this.options.cwd, this.options.threadSource, this.options.ephemeral,
      this.options.accountOwner, this.transport.nativeIdentity?.()]);
  }

  private discardClientThreadCheckpoint(session: string): void {
    const checkpoint = this.reusableClientThreads.get(session);
    this.reusableClientThreads.delete(session);
    checkpoint?.lease.release();
  }

  private rememberThreadTools(threadId: string, plan: OfficialAppServerPlan): void {
    this.threadDynamicTools.set(threadId, { tools: plan.dynamicTools ?? [], cacheOnly: plan.toolCompatibility?.webSearchMode === "cached" });
  }

  private checkReceiptSearchMode(threadId: string, tools: unknown): void {
    if (this.transport.nativeRawToolCatalog || !Array.isArray(tools)) return;
    const cacheOnly = this.threadDynamicTools.get(threadId)?.cacheOnly === true;
    if (!cacheOnly && !tools.some(t => object(t) && t.external_web_access === false && (t.type === "web_search" || t.type === "web_search_preview"))) return;
    if (cacheOnly !== (new OfficialToolCompatibility(tools).webSearchMode === "cached")) {
      throw new Error("official_app_server_dynamic_tools_change_unsupported");
    }
  }

  private async resumeClientSnapshot(active: InternalOfficialAppServerAdapterTurn, request: JsonObject, session: string | undefined): Promise<void> {
    this.checkReceiptSearchMode(active.threadId, request.tools);
    await this.options.beforeRequest?.();
    if (active.submitClientSnapshot) return active.submitClientSnapshot(request);
    const continuation = active.clientSnapshotReceipts?.(request);
    if (!continuation?.ready || (session && this.activeTurns.get(session) !== active)) {
      throw new Error("official_app_server_client_snapshot_wait_changed");
    }
    // submitToolOutput owns the once-only write reservation and the new HTTP
    // phase. Never retry a partially written batch or submit a historical call.
    for (const receipt of continuation.receipts) await active.submitToolOutput(receipt);
  }

  private saveHistoryBoundary(threadId: string, items: JsonObject[]): void {
    const snapshot = items.map(item => structuredClone(item));
    this.confirmedHistory.set(threadId, snapshot);
    // Keep the older cache in sync for callers and evidence that still read it.
    this.injectedHistory.set(threadId, snapshot);
  }

  private appendHistoryBoundary(threadId: string, items: JsonObject[]): void {
    if (!items.length) return;
    const next = this.historyBoundary(threadId).map(item => structuredClone(item));
    for (const item of items) {
      const duplicateReceipt = typeof item.call_id === "string" && item.call_id
        && next.some(previous => previous.call_id === item.call_id && previous.type === item.type);
      const duplicateTail = next.length > 0 && JSON.stringify(next.at(-1)) === JSON.stringify(item);
      if (!duplicateReceipt && !duplicateTail) next.push(structuredClone(item));
    }
    this.saveHistoryBoundary(threadId, next);
  }

  async compactHistory(request: JsonObject, signal?: AbortSignal, native?: OfficialNativeRequestControl,
    streamCapture?: (capture: NativeStdioCapture | undefined) => void): Promise<JsonObject> {
    signal?.throwIfAborted();
    if (this.transport.nativeRawToolCatalog) request = prepareOfficialLiteIngress(request);
    if (this.options.beforeAdmission) await this.options.beforeAdmission();
    signal?.throwIfAborted();
    let session = this.options.externalSessionId ?? officialRequestSessionId(request);
    if (this.transport.clientOwnedRequestContext && Array.isArray(request.input)) {
      const input = request.input;
      const includesCompletedWait = (turn: OfficialAppServerAdapterTurn) => {
        const ids = turn.pendingToolCallIds?.() ?? [];
        return ids.length > 0 && ids.every(id =>
          input.some(item => object(item) && item.call_id === id
            && ["function_call", "custom_tool_call", "tool_search_call"].includes(String(item.type)))
          && input.some(item => object(item) && item.call_id === id && isToolReceiptItem(item)));
      };
      // Official compact bodies carry history, not a session identifier. Route
      // an unscoped body only when its completed call/receipt pairs identify a
      // unique live wait. This is internal routing; never synthesize metadata
      // or validate/replace the client's history against cached content.
      if (!session) {
        const owners = [...this.activeTurns].filter(([, turn]) => includesCompletedWait(turn));
        if (owners.length > 1) throw Object.assign(new Error("official_compact_session_ambiguous"), {
          code: "official_compact_session_ambiguous", statusCode: 409,
        });
        session = owners[0]?.[0];
      }
      const active = session ? this.activeTurns.get(session) : undefined;
      // The client has already executed these tools. Compact owns the complete
      // receipt history, so the old native RPC must not keep waiting for a
      // separate receipt request that the client will never send. Close only
      // that wait, then retain FIFO through compaction and the next request.
      if (active && includesCompletedWait(active)) active.close();
    }
    return this.enqueueSessionOperation(session, async () => {
      signal?.throwIfAborted();
      await this.options.beforeRequest?.();
      return this.compactHistoryLocked(request, signal, native, streamCapture);
    }, undefined, signal, () => this.releaseClientToolWait(session, request, native, signal));
  }

  private async compactHistoryLocked(request: JsonObject, signal?: AbortSignal, native?: OfficialNativeRequestControl,
    streamCapture?: (capture: NativeStdioCapture | undefined) => void): Promise<JsonObject> {
    for (let retries = 0;; retries++) {
      try { return await this.compactHistoryAttempt(request, signal, native, streamCapture); }
      catch (error) {
        if (!this.options.retryModelCapacity || retries >= maxCapacityRetries || !object(error) || error.code !== "server_overloaded") throw error;
        const {setTimeout: delay} = await import("node:timers/promises");
        await delay(capacityRetryDelayMs, undefined, {signal});
      }
    }
  }

  private async compactHistoryAttempt(request: JsonObject, signal?: AbortSignal, native?: OfficialNativeRequestControl,
    streamCapture?: (capture: NativeStdioCapture | undefined) => void): Promise<JsonObject> {
    signal?.throwIfAborted();
    if (!this.options.compact) throw Object.assign(new Error("official_compact_not_configured"), { statusCode: 503 });
    const prepared = native ? await prepareNativeExecution(this.transport, request, native) : { request };
    const capture = "capture" in prepared ? prepared.capture : undefined;
    streamCapture?.(capture);
    let result: JsonObject;
    const compactRequest = { ...prepared.request, ...(Array.isArray(prepared.request.input)
      ? { input: prepared.request.input.map(item => object(item) ? normalizeRawItemForInjection(item) : item) } : {}) };
    try { result = await compactOfficialHistory(this.transport, compactRequest, this.options.compact, signal, capture); }
    catch (error) {
      if (object(error) && error.historyInspectionFailed === true) {
        signal?.throwIfAborted();
        this.options.compact.assertCurrent();
        capture?.invalidate();
        streamCapture?.(undefined);
        // The immutable caller input, never an untrusted on-disk history or
        // optional native selection, supplies the fallback replacement.
        const fallback = trimCompactHistory(request, error.generation_outcome === "not_started");
        try { this.options.compact.onHistoryFallback?.({reason: typeof error.code === "string" ? error.code : "history_read_failed", ...fallback.diagnostic}); }
        catch { /* Continuity does not depend on diagnostic storage. */ }
        return fallback.result;
      }
      if (!object(error) || error.message !== "official_compact_native_selection_changed_before_dispatch"
        || error.generation_outcome !== "not_started") throw error;
      // The unused selected thread has been closed by compactOfficialHistory.
      // Only the original readable input may proceed under the new identity.
      streamCapture?.(undefined);
      return compactOfficialHistory(this.transport, request, this.options.compact, signal);
    }
    const proof = streamCapture ? undefined : await capture?.complete(createHash("sha256").update(JSON.stringify(result)).digest("hex"));
    if (proof) native?.onProof?.(proof);
    return result;
  }

  /** Account/model/rate-limit reads stay on the same official app-server
   * connection as turns.  The external HTTP shape is owned by the HTTP edge. */
  async readAccountInfo(kind: OfficialAccountInfoKind): Promise<unknown> {
    if (this.options.beforeAdmission) await this.options.beforeAdmission();
    await this.options.beforeRequest?.();
    // Adopt a login completed after service startup at the native identity boundary.
    this.options.compact?.assertCurrent();
    return readOfficialAppServerAccountInfo(kind, this.transport, { owner: this.options.accountOwner });
  }

  /** Whether a tool receipt can be delivered through the currently active
   * turn.  The HTTP edge checks this before calling start so a receipt request
   * does not accidentally acknowledge a newly queued continuation, whose
   * output must have its own SSE/JSON consumer. */
  hasActiveToolOutput(request: JsonObject): boolean {
    return this.activeToolOutputTurn(request) !== undefined;
  }

  /** Internal HTTP consumer routing only; never serialized in Responses JSON. */
  activeToolOutputTurn(request: JsonObject): OfficialAppServerAdapterTurn | undefined {
    if (!responsesStandaloneToolOutput(request)) return undefined;
    let session = this.options.externalSessionId ?? officialRequestSessionId(request);
    const previousResponseId = request.previous_response_id ?? request.previousResponseId;
    if (previousResponseId != null) {
      const previous = this.responses.get(String(previousResponseId));
      session ??= previous?.session;
    }
    return typeof session === "string" ? this.activeTurns.get(session) : undefined;
  }

  async start(request: JsonObject, native?: OfficialNativeRequestControl, admissionSignal?: AbortSignal): Promise<OfficialAppServerAdapterTurn> {
    admissionSignal?.throwIfAborted();
    if (this.transport.nativeRawToolCatalog) request = prepareOfficialLiteIngress(request);
    if (this.options.beforeAdmission) await this.options.beforeAdmission();
    admissionSignal?.throwIfAborted();
    let session = this.options.externalSessionId ?? officialRequestSessionId(request);
    let requestForStart = request;
    let previousThreadId: string | undefined;
    const previousResponseId = request.previous_response_id ?? request.previousResponseId;
    if (previousResponseId != null) {
      const previous = this.responses.get(string(previousResponseId, "previous_response_id"));
      if (!previous) throw new Error("official_app_server_previous_response_unknown");
      if (session && previous.session && session !== previous.session) throw new Error("official_app_server_previous_response_session_mismatch");
      session ??= previous.session;
      if (!session) throw new Error("official_app_server_previous_response_session_required");
      // Keep this request's continuation target private until its FIFO slot
      // executes. Queued or rejected requests must not retarget other work.
      previousThreadId = previous.threadId;
      requestForStart = { ...request };
      delete requestForStart.previous_response_id;
      delete requestForStart.previousResponseId;
      // Once ancestry is resolved locally, the first item of a delta is
      // still history. Preserve the absence of a current tool registration
      // across planning and mapping restoration. JSON omits undefined.
      if (this.transport.nativeRawToolCatalog && leadingLiteToolCatalog(requestForStart)) {
        requestForStart.tools = undefined;
      }
    }
    const toolOutput = standaloneToolOutput(requestForStart);
    const active = session ? this.activeTurns.get(session) : undefined;
    const matchingClientReceipts = native ? undefined : active?.clientSnapshotReceipts?.(requestForStart);
    if (active && matchingClientReceipts?.ready) {
      await this.resumeClientSnapshot(active, requestForStart, session);
      return active;
    }
    const explicitHandoffIndex = active && Array.isArray(requestForStart.input)
      ? explicitAbortedTurnIndex(requestForStart, requestForStart.input, active.clientRequestIdentity?.turnId, active.pendingToolCallIds?.() ?? []) : -1;
    const replacesAbsentToolWait = !!active && this.transport.nativeToolDelegation === true && Array.isArray(requestForStart.input)
      && newClientTurnReplacesAbsentTools(requestForStart, requestForStart.input,
        active.clientRequestIdentity?.turnId, active.pendingToolCallIds?.() ?? [], this.transport.nativeRawToolCatalog === true);
    const clearsHandoffSummary = explicitHandoffIndex >= 0 && object(requestForStart.reasoning)
      && requestForStart.reasoning.summary == null && requestForStart.stream_options == null
      && this.clientReuseConfiguration(requestForStart, session, true, true) === active?.clientSummaryHandoffConfiguration;
    if (active && !native && previousResponseId == null && this.transport.clientOwnedRequestContext
      && this.transport.nativeToolDelegation && isActiveUserRequest(requestForStart)
      && (explicitHandoffIndex >= 0 || replacesAbsentToolWait || (!active.clientRequestIdentity && !clientRequestIdentity(requestForStart)))
      && (this.clientReuseConfiguration(requestForStart, session, true) === active.clientContinuationConfiguration || clearsHandoffSummary)
      && itemFingerprint(buildOfficialAppServerPlan(requestForStart, active.threadId, this.planOptions(requestForStart)).dynamicTools ?? []) === itemFingerprint(active.plan.dynamicTools ?? [])) {
      // Both explicit native aborts and legacy user handoffs release an old
      // undelivered tool wait. Preserve the loaded thread, inject only the new
      // instruction/user tail, and dispatch the current input exactly once.
      const transport = this.transport;
      const lease = transport.retainThreadForContinuation?.(active.threadId);
      const held = lease?.claim();
      if (held) {
        const input = Array.isArray(requestForStart.input) ? requestForStart.input.filter(object).map(normalizeRawItemForInjection) : [];
        const oldInput = active.plan.consumedItems ?? [];
        // Keep the newly appended instruction/user tail without reinjecting
        // old assistant output or executing historical tool calls.
        let tail = input.length - 1;
        while (tail > 0 && input[tail - 1].type === "message" && ["user", "developer", "system"].includes(String(input[tail - 1].role))) tail--;
        const oldHashes = new Set(oldInput.map(historyItemFingerprint));
        const history = explicitHandoffIndex >= 0 ? input.slice(explicitHandoffIndex, -1)
          : input.slice(Math.max(0, tail), -1).filter(item => !oldHashes.has(historyItemFingerprint(item)));
        try {
          const observer = this.options.sessionRoutingObserver;
          if (observer?.enabled()) observer.record({stage: "client_thread_user_handoff", threadId: active.threadId,
            sessionSha256: session ? createHash("sha256").update(session).digest("hex") : null,
            reason: explicitHandoffIndex >= 0 ? "explicit_aborted_turn" : replacesAbsentToolWait
              ? "new_client_turn_without_pending_call" : "legacy_user_input_without_turn_metadata",
            summaryCleared: clearsHandoffSummary, pendingCount: active.pendingToolCallIds?.().length ?? 0,
            historyPolicy: "native_thread_continuity"});
        } catch { /* Diagnostics cannot change continuation behavior. */ }
        active.close();
        try {
          return await this.enqueueSessionStart(session, async () => {
            await active.completion;
            if (active.interruptionFailure?.()) throw active.interruptionFailure();
            if (this.transport !== transport) throw new Error("official_account_changed");
            await this.options.beforeRequest?.();
            this.rememberThreadTools(active.threadId, active.plan);
            return this.startLocked(requestForStart, session, undefined, active.threadId, false, admissionSignal, history, clearsHandoffSummary);
          }, admissionSignal);
        } finally { held.release(); lease?.release(); }
      }
      lease?.release();
    }
    let resumeClientHistory = !active && previousResponseId == null
      && this.transport.clientOwnedRequestContext === true && clientReplacementHistoryResume(requestForStart, session);
    const observeRouting = (stage: string, input: unknown = requestForStart.input) => {
      try {
        const observer = this.options.sessionRoutingObserver;
        if (!observer?.enabled()) return;
        const items = Array.isArray(input) ? input.filter(object) : [];
        const pendingIds = active?.pendingToolCallIds?.() ?? [];
        const hash = (value: string) => createHash("sha256").update(value).digest("hex");
        observer.record({ stage, sessionSha256: session ? hash(session) : null,
          requestSha256: hash(JSON.stringify(requestForStart)),
          clientTurnId: object(requestForStart.client_metadata) && typeof requestForStart.client_metadata.turn_id === 'string'
            ? requestForStart.client_metadata.turn_id.slice(0,160) : null,
          previousClientTurnId: active?.clientRequestIdentity?.turnId ?? null,
          clientOwnedRequestContext: this.transport.clientOwnedRequestContext === true,
          hasActiveTurn: !!active, hasPreviousResponse: previousResponseId != null,
          hasToolCatalog: Array.isArray(requestForStart.tools), inputCount: items.length,
          pendingCount: pendingIds.length, pendingTruncated: pendingIds.length > 64,
          pending: pendingIds.slice(0, 64).map(id => ({ callIdSha256: hash(id),
            callPresent: items.some(item => item.call_id === id && ["function_call", "custom_tool_call", "tool_search_call"].includes(String(item.type))),
            receiptPresent: items.some(item => item.call_id === id && isToolReceiptItem(item)) })),
          compactionCount: items.filter(item => item.type === "compaction").length });
      } catch { /* Diagnostics cannot reject, delay asynchronously, or retry a request. */ }
    };
    observeRouting("received");
    const completeReceiptHistory = Array.isArray(requestForStart.input)
      && requestForStart.input.every(object) && hasCompleteToolReceiptHistory(requestForStart.input);
    if (this.transportReplaced && toolOutput && !completeReceiptHistory && !active && (!session || !this.sessions.has(session))) {
      // A receipt proves caller-side execution, not a new native call. After
      // losing the owning process require self-contained history or a current
      // live binding; never invent a fresh thread for an orphan toolOutput.
      throw Object.assign(new Error("official_app_server_tool_output_context_lost"), { statusCode: 409 });
    }
    if (active && !matchingClientReceipts && this.transport.clientOwnedRequestContext && previousResponseId == null
      && Array.isArray(requestForStart.input)) {
      // A self-contained client snapshot owns its history, including edits or
      // omissions made while a tool ran. Native inject_items only appends; it
      // cannot replace a live turn's history. End that wait without sending a
      // fabricated receipt, then consume the supplied call/result in FIFO on
      // a fresh native thread. Receipt-only continuations keep the live wait.
      // Tool declarations are optional on the next request. Their omission
      // does not invalidate a complete historical call/receipt pair, and must
      // not strand that receipt behind the native turn waiting for it. Do not
      // restore the old catalog: the new request still owns its tools exactly.
      let input = requestForStart.input;
      const pendingIds = active.pendingToolCallIds?.() ?? [];
      if (native && pendingIds.length) {
        // The authenticated envelope can carry readable common history here
        // and its opaque replacement in a separate native candidate. Decide
        // whether that candidate supersedes this wait only after the existing
        // account/domain selection, otherwise the new checkpoint is invisible
        // until startLocked, which is itself queued behind this old wait.
        // Keep requestForStart intact: startLocked rechecks identity and owns
        // actual selection/proof when its FIFO slot begins.
        const selected = await prepareNativeExecution(this.transport, requestForStart, native);
        admissionSignal?.throwIfAborted();
        if (session && this.activeTurns.get(session) !== active) return this.start(request, native, admissionSignal);
        if (Array.isArray(selected.request.input)) input = selected.request.input;
      }
      observeRouting("selected", input);
      const completePair = (id: unknown) => typeof id === "string"
        && input.some(item => object(item) && item.call_id === id
          && ["function_call", "custom_tool_call", "tool_search_call"].includes(String(item.type)))
        && input.some(item => object(item) && item.call_id === id && isToolReceiptItem(item));
      // Agent notifications may follow the real receipts. Looking only at the
      // last input item queues those receipts behind the turn waiting for them.
      // This is routing, not cached-body validation: the client snapshot owns
      // the complete replacement, including edits and its trailing notification.
      const containsReceipts = pendingIds.length > 0 && pendingIds.every(completePair);
      // The caller may compact immediately after executing a published tool.
      // Its new opaque checkpoint replaces the call/receipt pair, so waiting
      // for that removed pair would strand this snapshot behind the old turn.
      // Only a new checkpoint can supersede a tool wait; an ordinary request
      // retaining the previous checkpoint must still respect the session FIFO.
      const previousCheckpoints = (active.plan.historyItems ?? []).filter(item => item.type === "compaction");
      const replacesToolWait = pendingIds.length > 0
        && pendingIds.every(id => !input.some(item => object(item) && item.call_id === id))
        && input.some(item => object(item) && item.type === "compaction"
          && typeof item.encrypted_content === "string" && item.encrypted_content.length > 0
          && !previousCheckpoints.some(previous => previous.encrypted_content === item.encrypted_content));
      const nextWindow = clientContextWindow(requestForStart, session);
      const replacesContextWindow = pendingIds.length > 0 && !!nextWindow && !!active.clientContextWindow
        && nextWindow !== active.clientContextWindow
        && pendingIds.every(id => !input.some(item => object(item) && item.call_id === id));
      const previousClientItem = active.plan.consumedItems?.at(-1);
      const previousClientMetadata = previousClientItem && object(previousClientItem.internal_chat_message_metadata_passthrough)
        ? previousClientItem.internal_chat_message_metadata_passthrough : undefined;
      const previousClientTurnId = previousClientItem?.type === "message" && previousClientItem.role === "user"
        ? previousClientMetadata?.turn_id : undefined;
      const currentClientItem = input.at(-1);
      const replacesInterruptedGeneration = pendingIds.length === 0
        && typeof previousClientTurnId === "string" && previousClientTurnId.length > 0
        && object(currentClientItem) && currentClientItem.type === "message" && currentClientItem.role === "user"
        && object(currentClientItem.internal_chat_message_metadata_passthrough)
        && typeof currentClientItem.internal_chat_message_metadata_passthrough.turn_id === "string"
        && currentClientItem.internal_chat_message_metadata_passthrough.turn_id !== previousClientTurnId
        && input.some((item, index) => index < input.length - 1 && object(item)
          && item.type === "message" && item.role === "developer"
          && object(item.internal_chat_message_metadata_passthrough)
          && item.internal_chat_message_metadata_passthrough.turn_id === previousClientTurnId
          && Array.isArray(item.internal_chat_message_metadata_passthrough.content_item_kinds)
          && item.internal_chat_message_metadata_passthrough.content_item_kinds.length === 1
          && item.internal_chat_message_metadata_passthrough.content_item_kinds[0] === "generic.turn_aborted");
      const replacesPlainAbort = replacesPlainAbortedTurn(requestForStart, input, active);
      const replacesGoalWait = replacesGoalToolWait(requestForStart, input, active);
      const replacesExplicitAbort = replacesExplicitAbortedTurn(requestForStart, input,
        active.clientRequestIdentity?.turnId ?? previousClientTurnId, pendingIds);
      const replacesAbsentTools = this.transport.nativeToolDelegation === true && newClientTurnReplacesAbsentTools(requestForStart, input,
        active.clientRequestIdentity?.turnId ?? previousClientTurnId, pendingIds, this.transport.nativeRawToolCatalog === true);
      if ((toolOutput && completePair(toolOutput.call_id)) || containsReceipts || replacesToolWait || replacesContextWindow || replacesInterruptedGeneration || replacesPlainAbort || replacesGoalWait || replacesExplicitAbort || replacesAbsentTools) {
        admissionSignal?.throwIfAborted();
        observeRouting("supersede_wait", input);
        active.close();
        return this.enqueueSessionStart(session, async () => {
          await active.completion;
          await this.options.beforeRequest?.();
          return this.startLocked(requestForStart, session, native, undefined, replacesContextWindow, admissionSignal);
        }, admissionSignal);
      }
    }
    if (active && toolOutput && !matchingClientReceipts) {
      if (active.conflictsWithPendingScript?.(requestForStart)) {
        throw Object.assign(new Error("official_app_server_tool_call_input_mismatch"), {statusCode: 409});
      }
      this.checkReceiptSearchMode(active.threadId, requestForStart.tools);
      observeRouting("submit_receipt");
      await this.options.beforeRequest?.();
      // A downstream HTTP request may arrive as a new Responses request while
      // the official turn is waiting for its tool receipt.  Route it through
      // the existing control path instead of placing it behind the strict
      // FIFO gate (which would deadlock the active turn).
      const pendingIds = new Set(active.pendingToolCallIds?.() ?? []);
      const receipts = pendingIds.size && Array.isArray(requestForStart.input)
        ? requestForStart.input.filter((item): item is JsonObject => object(item)
          && isToolReceiptItem(item)
          && typeof item.call_id === "string" && pendingIds.has(item.call_id)) : [];
      for (const receipt of receipts.length ? receipts : [toolOutput]) await active.submitToolOutput(receipt);
      if (Array.isArray(requestForStart.input)) {
        const rawInput = requestForStart.input.filter(object).map(item => normalizeRawItemForInjection(item));
        const rawOutput = rawInput.at(-1);
        if (isToolReceiptItem(rawOutput)) {
          const previous = this.historyBoundary(active.threadId);
          const prefixMatches = rawInput.length >= previous.length
            && previous.every((item, index) => JSON.stringify(item) === JSON.stringify(rawInput[index]));
          if (prefixMatches) this.saveHistoryBoundary(active.threadId, rawInput);
          else this.appendHistoryBoundary(active.threadId, [rawOutput]);
        }
      }
      return active;
    }
    observeRouting("enqueue_start");
    return this.enqueueSessionStart(session, async () => {
      await this.options.beforeRequest?.();
      return this.startLocked(requestForStart, session, previousResponseId == null ? native : undefined, previousThreadId, resumeClientHistory, admissionSignal);
    }, admissionSignal, previousResponseId == null ? async () => {
      const waiting = session ? this.activeTurns.get(session) : undefined;
      const continuation = !native && waiting?.clientSnapshotReceipts?.(requestForStart);
      if (waiting && continuation) {
        // A matching early receipt waits for the measured HTTP phase boundary.
        // Adoption resolves this caller while retaining the existing FIFO link.
        return continuation.ready ? { value: waiting,
          resume: () => this.resumeClientSnapshot(waiting, requestForStart, session) } : undefined;
      }
      resumeClientHistory = await this.releaseClientToolWait(session, requestForStart, native, admissionSignal) || resumeClientHistory;
    } : undefined);
  }

  /** Re-evaluate when a native tool notification arrives AFTER admission was
   * queued. Control handoff breaks the dependency cycle; model/compact work
   * still executes strictly in the original per-session FIFO. */
  private async releaseClientToolWait(session: string | undefined, request: JsonObject,
    native?: OfficialNativeRequestControl, signal?: AbortSignal): Promise<boolean> {
    signal?.throwIfAborted();
    if (!session || !this.transport.clientOwnedRequestContext || !Array.isArray(request.input)) return false;
    const active = this.activeTurns.get(session);
    if (!active?.pendingToolCallIds?.().length) return false;
    const selected = native ? (await prepareNativeExecution(this.transport, request, native)).request : request;
    signal?.throwIfAborted();
    if (this.activeTurns.get(session) !== active || !Array.isArray(selected.input)) return false;
    const input = selected.input, ids = active.pendingToolCallIds?.() ?? [];
    if (!ids.length) return false;
    const pairs = ids.every(id => input.some(item => object(item) && item.call_id === id
      && ["function_call", "custom_tool_call", "tool_search_call"].includes(String(item.type)))
      && input.some(item => object(item) && item.call_id === id && isToolReceiptItem(item)));
    const absent = ids.every(id => !input.some(item => object(item) && item.call_id === id));
    const window = clientContextWindow(request, session);
    const newWindow = absent && !!window && !!active.clientContextWindow && window !== active.clientContextWindow;
    const checkpoint = absent && input.some(item => object(item) && item.type === "compaction"
      && typeof item.encrypted_content === "string" && item.encrypted_content.length > 0
      && !(active.plan.historyItems ?? []).some(old => old.type === "compaction" && old.encrypted_content === item.encrypted_content));
    const replacesAbsentTools = this.transport.nativeToolDelegation === true && newClientTurnReplacesAbsentTools(request, input, active.clientRequestIdentity?.turnId, ids, this.transport.nativeRawToolCatalog === true);
    if (pairs || newWindow || checkpoint || replacesAbsentTools) active.close();
    return newWindow;
  }

  private notifySessionWaiters(session: string | undefined): void {
    if (session) for (const wake of this.sessionWaiters.get(session) ?? []) wake();
  }

  /** Trigger the official app-server compaction operation for an existing
   * logical session. The JSON-RPC request returns immediately in the official
   * protocol; this method keeps that session's FIFO occupied until the
   * corresponding turn/completed notification arrives. */
  async compactSession(sessionId: string): Promise<unknown> {
    if (this.options.beforeAdmission) await this.options.beforeAdmission();
    const session = string(sessionId, "session_id");
    this.reserveSessionQueue(session);
    const previous = this.sessionTails.get(session) ?? Promise.resolve();
    let release!: () => void;
    const current = new Promise<void>(resolve => { release = resolve; });
    this.sessionTails.set(session, current);
    const result = previous.then(async () => {
      await this.options.beforeRequest?.();
      const threadId = this.sessions.get(session);
      if (!threadId) throw new Error("official_app_server_session_thread_not_found");
      const timeoutMs = Math.max(1_000, Math.min(this.options.compactionTimeoutMs ?? 300_000, 300_000));
      return new Promise<unknown>((resolve, reject) => {
        let settled = false;
        let compactTurnId: string | undefined;
        const timer = setTimeout(() => {
          if (compactTurnId) void this.transport.request("turn/interrupt", { threadId, turnId: compactTurnId }).catch(() => {});
          finish(new Error("official_app_server_compaction_timeout"), true);
        }, timeoutMs);
        timer.unref();
        const unsubscribe = this.transport.subscribe(notification => {
          const params = object(notification.params) ? notification.params : {};
          const turn = object(params.turn) ? params.turn : {};
          if (params.threadId !== threadId && turn.threadId !== threadId) return;
          if (notification.method === "turn/started" && typeof turn.id === "string") { compactTurnId = turn.id; return; }
          if (notification.method !== "turn/completed" || !compactTurnId || turn.id !== compactTurnId) return;
          if (turn.status !== "completed" || turn.error) finish(new Error("official_app_server_compaction_failed"), true);
          else finish({});
        });
        const finish = (value: unknown, error = false) => {
          if (settled) return;
          settled = true;
          clearTimeout(timer);
          unsubscribe();
          if (error) reject(value);
          else resolve(value);
        };
        void this.transport.request("thread/compact/start", { threadId }).catch(error => finish(error, true));
      });
    });
    return result.finally(() => {
      release();
      if (this.sessionTails.get(session) === current) this.sessionTails.delete(session);
      this.releaseSessionQueue(session);
    });
  }

  /** Deliver a downstream tool receipt to the active turn for one session.
   * No tool is executed in this process. */
  async submitToolOutputForSession(session: string, item: JsonObject): Promise<OfficialAppServerAdapterTurn> {
    const active = this.activeTurns.get(string(session, "session_id"));
    if (!active) throw new Error("official_app_server_active_turn_not_found");
    await active.submitToolOutput(item);
    return active;
  }

  /** Forward a tool/approval result produced by the downstream client.  This
   * is intentionally a control-plane operation; this process never executes
   * the requested tool itself. */
  async respondServerRequestForSession(session: string, requestId: JsonRpcId, result?: unknown, error?: JsonObject): Promise<void> {
    const active = this.activeTurns.get(string(session, "session_id"));
    if (!active) throw new Error("official_app_server_active_turn_not_found");
    await active.respondServerRequest(requestId, result, error);
  }

  private enqueueSessionStart(session: string | undefined, operation: () => Promise<InternalOfficialAppServerAdapterTurn>, signal?: AbortSignal, handoff?: () => Promise<SessionHandoff<InternalOfficialAppServerAdapterTurn> | void>): Promise<OfficialAppServerAdapterTurn> {
    return this.enqueueSessionOperation(session, operation, turn => turn.completion, signal, handoff);
  }

  private enqueueSessionOperation<T>(session: string | undefined, operation: () => Promise<T>,
    completion: (value: T) => Promise<void> = () => Promise.resolve(), signal?: AbortSignal,
    handoff?: () => Promise<unknown>): Promise<T> {
    signal?.throwIfAborted();
    if (!session) return operation();
    this.reserveSessionQueue(session);
    const previous = this.sessionTails.get(session) ?? Promise.resolve();
    let release!: () => void;
    const current = new Promise<void>(resolve => { release = resolve; });
    this.sessionTails.set(session, current);
    let resolveResult!: (value: T) => void;
    let rejectResult!: (reason?: unknown) => void;
    const result = new Promise<T>((resolve, reject) => { resolveResult = resolve; rejectResult = reject; });
    // Cancellation only withdraws work that has not entered its FIFO slot.
    // Keep the ordering link until its predecessor finishes; releasing it now
    // would let later requests overtake the still-active native turn.
    let waiting = true, checking = false, dirty = false, failed = false, counted = true, adopted = false;
    const releaseCount = () => { if (counted) { counted = false; this.releaseSessionQueue(session); } };
    const detach = () => {
      waiting = false;
      const waiters = this.sessionWaiters.get(session);
      waiters?.delete(wake);
      if (!waiters?.size) this.sessionWaiters.delete(session);
      signal?.removeEventListener("abort", aborted);
    };
    const wake = () => {
      if (!waiting || !handoff) return;
      dirty = true;
      if (checking) return;
      checking = true;
      void (async () => {
        try { while (waiting && dirty) {
          dirty = false;
          const transfer = await handoff();
          if (waiting && object(transfer) && "value" in transfer && typeof transfer.resume === "function") {
            // Set this before writing any receipt: a synchronous completion can
            // release the predecessor immediately. It must not dispatch twice.
            adopted = true; detach(); releaseCount();
            await transfer.resume();
            resolveResult(transfer.value as T);
          }
        } }
        catch (error) { failed = true; detach(); releaseCount(); rejectResult(error); }
        finally { checking = false; }
      })();
    };
    const aborted = () => { detach(); releaseCount(); rejectResult(signal?.reason ?? new Error("official_admission_canceled")); };
    if (handoff) {
      const waiters = this.sessionWaiters.get(session) ?? new Set<() => void>();
      waiters.add(wake); this.sessionWaiters.set(session, waiters); wake();
    }
    signal?.addEventListener("abort", aborted, { once: true });
    void previous.then(async () => {
      try {
        detach();
        signal?.throwIfAborted();
        if (failed || adopted) return;
        const turn = await operation();
        resolveResult(turn);
        await completion(turn);
      } catch (error) {
        rejectResult(error);
      } finally {
        release();
        if (this.sessionTails.get(session) === current) this.sessionTails.delete(session);
        releaseCount();
      }
    });
    return result;
  }

  private reserveSessionQueue(session: string): void {
    const depth = this.sessionQueueDepth.get(session) ?? 0;
    if (depth >= MAX_SESSION_QUEUE_DEPTH) throw sessionQueueFullError();
    this.sessionQueueDepth.set(session, depth + 1);
  }

  private releaseSessionQueue(session: string): void {
    const depth = this.sessionQueueDepth.get(session) ?? 0;
    if (depth <= 1) this.sessionQueueDepth.delete(session);
    else this.sessionQueueDepth.set(session, depth - 1);
  }

  private withControlQueue<T>(session: string | undefined, operation: () => Promise<T>): Promise<T> {
    if (!session) return operation();
    const previous = this.controlTails.get(session) ?? Promise.resolve();
    const current = previous.then(operation, operation);
    const tail = current.then(() => undefined, () => undefined);
    this.controlTails.set(session, tail);
    return current.finally(() => {
      if (this.controlTails.get(session) === tail) this.controlTails.delete(session);
    });
  }

  private async startLocked(request: JsonObject, session?: string, native?: OfficialNativeRequestControl, previousThreadId?: string, resumeClientHistory = false, admissionSignal?: AbortSignal, continuationHistory?: JsonObject[], clearContinuationSummary = false): Promise<InternalOfficialAppServerAdapterTurn> {
    if (Array.isArray(request.input) && request.input.some(item => object(item) && item.type === "compaction_trigger")) {
      // New official clients send compaction_trigger on /responses. Reuse the
      // already tested native compact operation; do not start a chat/tool turn.
      let capture: NativeStdioCapture | undefined;
      // startLocked already owns this session's FIFO slot; do not enqueue twice.
      const result = await this.compactHistoryLocked({ ...request, stream: false }, admissionSignal, native, value => { capture = value; });
      const responseId = String(result.id), threadId = `compact-${randomUUID()}`, turnId = `compact-${randomUUID()}`;
      const queue = createQueue<ResponsesSseEvent>();
      // /responses v2 returns the generated checkpoint only. The native
      // replacement_history also contains retained user/developer messages,
      // which the requesting client already retains around this checkpoint.
      // The legacy /responses/compact operation still returns the full window.
      const output = isLocalHistoryTrim(result) ? localTrimStreamItems(result)
        : (Array.isArray(result.output) ? result.output : []).filter(item => object(item) && item.type === "compaction");
      const response = { ...result, output, object: "response", status: "completed", model: request.model };
      queue.push(sseEvent("response.created", responseId, { response: { ...response, status: "in_progress", output: [] } }));
      for (let index = 0; index < output.length; index++) {
        queue.push(sseEvent("response.output_item.added", responseId, { output_index: index, item: output[index] }));
        queue.push(sseEvent("response.output_item.done", responseId, { output_index: index, item: output[index] }));
      }
      queue.push(sseEvent("response.completed", responseId, { response })); queue.end();
      const unsupported = async () => { throw new Error("official_compact_has_no_tool_turn"); };
      return { threadId, turnId, plan: { mappedInput: [], turnStart: { method: "turn/start", params: {} } },
        nextEvent: () => queue.next(), unsubscribe() {}, close() {}, respondServerRequest: unsupported,
        respondToolCall: unsupported, submitToolOutput: unsupported, steer: unsupported,
        completion: Promise.resolve(), ...(capture ? { nativeCapture: capture } : {}) };
    }
    const commonRequest = request;
    let knownThread = previousThreadId ?? (session ? this.sessions.get(session) : undefined);
    const activeTurnId = session ? this.sessionActiveTurns.get(session) : undefined;
    // Keep the external session FIFO, but seed standalone requests from their
    // current client snapshot. inject_items appends; it cannot replace an old
    // native thread's shortened/edited history. Explicit previous_response_id
    // and live tool receipts retain their separate continuation semantics.
    if (this.transport.clientOwnedRequestContext && !previousThreadId && !activeTurnId) knownThread = undefined;
    let nativeCapture: NativeStdioCapture | undefined;
    // A carried replacement is a complete client view, not a prefix to append
    // to an old hidden thread. Active tool/approval continuations above retain
    // their original thread and never enter this optional fresh-thread branch.
    if ((native || containsClientOwnedCompaction(request)) && continuationHistory === undefined && !activeTurnId && !standaloneToolOutput(request)) {
      if (native) {
        const prepared = await prepareNativeExecution(this.transport, request, native);
        request = prepared.request;
        nativeCapture = prepared.capture;
      }
      // The authenticated full replacement boundary is independent of this
      // optional cache proof. Missing account routing still starts the new
      // complete readable view without the old prefix-only history gate.
      knownThread = undefined;
    }
    // Compatibility runs keep native orchestration internal. A new user turn
    // is seeded from the complete client-owned view, never a hidden prefix.
    if (!this.transport.nativeToolDelegation && Array.isArray(request.tools)
      && request.tools.some(t => object(t) && t.type === "custom")) knownThread = undefined;
    let plan = buildOfficialAppServerPlan(request, knownThread, this.planOptions(request), true, resumeClientHistory);
    if (continuationHistory !== undefined) plan.historyItems = continuationHistory;
    if (clearContinuationSummary) plan.turnStart.params.summary = "none";
    const clientConfiguration = this.clientReuseConfiguration(request, session);
    const completedConfiguration = this.clientReuseConfiguration(request, session, true);
    let completedBoundary: ClientThreadCheckpoint | undefined;
    let continuationOperation: { release(): void } | undefined;
    try {
    if (session && this.transport.clientOwnedRequestContext && this.transport.nativeToolDelegation
      && !native && !previousThreadId && !activeTurnId) {
      const checkpoint = this.reusableClientThreads.get(session);
      this.reusableClientThreads.delete(session);
      if (checkpoint?.lease.isRetained() && checkpoint.configuration === completedConfiguration
        && checkpoint.tools === itemFingerprint(plan.dynamicTools ?? [])
        && (continuationOperation = checkpoint.lease.claim())) {
        completedBoundary = checkpoint;
        knownThread = checkpoint.threadId;
        delete plan.threadStart;
        plan.turnStart.params.threadId = knownThread;
        if (plan.turnSteer) plan.turnSteer.params.threadId = knownThread;
        this.rememberThreadTools(knownThread, plan);
        try {
          const observer = this.options.sessionRoutingObserver;
          if (observer?.enabled()) observer.record({stage: "client_thread_reused", phase: checkpoint.outcome,
            threadId: knownThread, sessionSha256: createHash("sha256").update(session).digest("hex"),
            historyPolicy: "native_thread_continuity", incomingCount: plan.historyItems?.length ?? 0});
        } catch { /* Diagnostics cannot change continuation behavior. */ }
      } else checkpoint?.lease.release();
    }
    if (this.transport.nativeToolDelegation && plan.toolCompatibility?.hasLegacyMapping) {
      // The legacy compatibility mapper rewrites custom names/descriptions.
      // Do not combine it with a path claiming original-item preservation.
      throw new Error("native_delegation_tool_declaration_mapping_unresolved");
    }
    if (nativeCapture && plan.threadStart) plan.threadStart.params = { ...plan.threadStart.params,
      modelProvider: "openai", config: { ...(object(plan.threadStart.params.config) ? plan.threadStart.params.config : {}), openai_base_url: "https://chatgpt.com/backend-api/codex" } };
    if (this.options.disableAutomaticRetries && plan.threadStart) plan.threadStart.params = withoutAutomaticRetries(plan.threadStart.params, this.options.responsesTransport, this.options.useCliHeaders);
    const rpc = (method: string, params: JsonObject) => nativeCapture
      ? nativeCapture.request(method, params) : this.transport.request(method, params);
    let threadId = knownThread;
    if (!threadId) {
      const started = await rpc("thread/start", plan.threadStart!.params);
      threadId = responseThreadId(started);
      if (nativeCapture) {
        if (!object(started) || !object(started.thread) || started.model !== request.model
          || started.thread.modelProvider !== "openai" || !object(started.thread.status) || started.thread.status.type !== "idle"
          || !Array.isArray(started.thread.turns) || started.thread.turns.length) {
          // A missing optional identity projection is not a new business
          // rejection. Nothing has been injected or dispatched yet: withdraw
          // native authority and restore the common request before turn/start.
          if (native?.material.claims.require_domain) throw assistantNativeRequiredFailure();
          nativeCapture.invalidate(); nativeCapture = undefined;
          request = commonRequest;
          plan = buildOfficialAppServerPlan(request, threadId, this.planOptions(request), true, resumeClientHistory);
        } else {
          // thread.model is nullable historical metadata, not per-turn model
          // telemetry. The top-level started.model is the resolved setting.
          nativeCapture.setThread(threadId);
        }
      }
      if (session) this.sessions.set(session, threadId);
      this.rememberThreadTools(threadId, plan);
      plan.turnStart.params.threadId = threadId;
      if (plan.turnSteer) plan.turnSteer.params.threadId = threadId;
    } else if (Object.hasOwn(request, "tools") && request.tools != null) {
      const knownTools = this.threadDynamicTools.get(threadId);
      if (!knownTools || knownTools.cacheOnly !== (plan.toolCompatibility?.webSearchMode === "cached")
        || JSON.stringify(knownTools.tools) !== JSON.stringify(plan.dynamicTools ?? [])) {
        throw new Error("official_app_server_dynamic_tools_change_unsupported");
      }
    }
    if (plan.currentInstructions && !await this.transport.ensureCurrentInstructions?.(threadId, plan.currentInstructions)) {
      // An active native turn cannot be reconfigured without interruption.
      // Keep the original history for this request; apply configuration when idle.
      plan = buildOfficialAppServerPlan(request, threadId, { ...this.planOptions(request), nativeCurrentInstructions: false }, true, resumeClientHistory);
    }
    if (plan.historyItems) {
      const previous = this.historyBoundary(threadId);
      const suffix = continuingHistorySuffix(previous, plan.historyItems, completedBoundary?.history);
      // A completed continuation retains fingerprints here, while the bounded
      // native map still owns real receipts. Do not replace that map with a
      // shortened/rewritten client snapshot. Add only what enters this thread.
      const nativeHistory = [...previous, ...suffix];
      const retainMappings = Boolean(completedBoundary) || previous.length > 0;
      await this.transport.restoreRequestMappings?.(threadId, callbackMappingHistory(nativeHistory, retainMappings ? previous.length : 0),
        this.transport.nativeRawToolCatalog === true ? currentLiteToolCatalog(request) : request.tools,
        { retainHistory: retainMappings });
      if (suffix.length) {
        plan.historyInject = { method: "thread/inject_items", params: { threadId, items: suffix } };
        await rpc("thread/inject_items", plan.historyInject.params);
      } else {
        delete plan.historyInject;
      }
      this.saveHistoryBoundary(threadId, nativeHistory);
    }
    nativeCapture?.setInput(plan.historyItems ?? [], plan.turnStart.params.input);
    let queue = createQueue<ResponsesSseEvent>();
    const requestedResponseId = request.response_id ?? request.responseId;
    let responseId = requestedResponseId == null
      ? `resp_app_server_${threadId}_${++this.responseSequence}`
      : string(requestedResponseId, "response_id");
    let state: NotificationProjectionState = { responseId, model: typeof request.model === "string" ? request.model : undefined, itemId: `${responseId}_message`, text: "", outputStarted: false, completed: false, nextOutputIndex: 0, functionCalls: new Map() };
    const compatibility = plan.toolCompatibility;
    if (!nativeCapture && Array.isArray(request.tools) && request.tools.some(tool => object(tool)
      && (tool.type === "web_search" || tool.type === "web_search_preview"))) {
      state.searchOutput = Array.isArray(request.include) && request.include.includes("web_search_call.action.sources") ? "sources" : "action";
      state.includeSearchResults = Array.isArray(request.include) && request.include.includes("web_search_call.results");
    }
    // Caller function/namespace RPCs need the same phase boundary as custom
    // tools, without opting into custom tool configuration or instructions.
    const clientToolLoop = Boolean(this.transport.nativeToolDelegation || compatibility || plan.dynamicTools?.length);
    let pausedForClient = false;
    let wireTurnId: string | undefined;
    let pauseTimer: ReturnType<typeof setTimeout> | undefined;
    let nativeResponsePending = false;
    let nativeGeneration = 0;
    let billedNativeGeneration = 0;
    // Native reasoning may finish before a caller-owned tool pauses this
    // response. The pause also completes output items; emit an identical
    // reasoning terminal only once, without hiding changed native payloads.
    // Keep only one fingerprint per output slot, scoped to this adapter turn.
    const emittedReasoningDone = new Map<number, string>();
    let publishedModelEvent = false;
    const emit = (events: ResponsesSseEvent[]) => {
      for (const event of compatibility ? compatibility.clientEvents(events) as ResponsesSseEvent[] : events) {
        if (event.type !== "response.created") publishedModelEvent = true;
        if (event.type === "response.output_item.done" && object(event.item) && event.item.type === "reasoning"
          && Number.isSafeInteger(event.output_index) && (event.output_index as number) >= 0) {
          const index = event.output_index as number;
          const fingerprint = createHash("sha256").update(JSON.stringify([event.response_id, event.item])).digest("hex");
          if (emittedReasoningDone.get(index) === fingerprint) continue;
          emittedReasoningDone.set(index, fingerprint);
        }
        queue.push(event);
      }
    };
    state.inputItemIds = new Set((plan.historyItems ?? []).flatMap(item => typeof item.id === "string" && item.id ? [item.id] : []));
    this.responses.set(responseId, { session, threadId });
    let resolveCompletion!: () => void;
    const completion = new Promise<void>(resolve => { resolveCompletion = resolve; });
    const toolMappingKeys = new Set<string>();
    const completeTurn = () => {
      if (this.transport.clientOwnedRequestContext) {
        // These body copies served only the current native execution. A later
        // client snapshot supplies its own history; keep no completed-body
        // cache that could override it or accumulate per replacement thread.
        this.injectedHistory.delete(threadId);
        this.confirmedHistory.delete(threadId);
        this.threadDynamicTools.delete(threadId);
        for (const key of toolMappingKeys) this.toolCallNames.delete(key);
        toolMappingKeys.clear();
        if (session && this.sessionActiveTurns.get(session) === turnId) this.sessionActiveTurns.delete(session);
      }
      resolveCompletion();
    };
    let releaseActiveTurn = () => {};
    let closed = false;
    let interruptionFailure: unknown;
    let terminalCheckpointPublished = false;
    let failedTerminalTimer: ReturnType<typeof setTimeout> | undefined;
    let clientReuseInvalidated = false;
    let continuationLease = completedBoundary?.lease;
    const pendingServerRequests = new Map<JsonRpcId, JsonRpcServerRequest>();
    const submittedClientCalls = new Set<string>();
    const submittingClientCalls = new Set<string>();
    const deferredClientCalls: JsonRpcServerRequest[] = [];
    let turnId: string | undefined;
    let startAcknowledged = false;
    // Configuration and developer tool declarations can arrive before sampling. Only
    // caller-visible output, actual model work, or a tool operation forbids retry.
    const hasCapacityRetryWork = () => publishedModelEvent || pendingServerRequests.size > 0
      || submittedClientCalls.size > 0 || Boolean(state.rawEvents?.length || state.nativeImageCalls?.size)
      || Boolean(state.outputItems?.some(item => item.type !== "configuration_update"
        && !(item.type === "additional_tools" && item.role === "developer" && Array.isArray(item.tools))));
    let capacityAttempts = 0;
    let capacityFailure: JsonRpcNotification | undefined;
    let capacityTimer: ReturnType<typeof setTimeout> | undefined;
    let retryStarting = false;
    let retryLease: ReturnType<NonNullable<typeof this.transport.retainThreadForContinuation>> | undefined;
    const clearCapacityWait = () => {
      if (capacityTimer) clearTimeout(capacityTimer);
      capacityTimer = undefined;
      capacityFailure = undefined;
      retryLease?.release();
      retryLease = undefined;
    };
    const earlyNativeEvents: JsonRpcNotification[] = [];
    let pendingCompletion: JsonRpcNotification | undefined;
    let completionTimer: ReturnType<typeof setTimeout> | undefined;
    // A client-tool response is exposed before the native turn completes. Its
    // input/call items are committed at that pause; the later receipt
    // continuation must append only its new output, rather than replaying the
    // original user message a second time.
    let historyCommittedAtClientPause = false;
    const currentTurnHistoryInput = (): JsonObject[] => {
      const consumed = plan.consumedItems ?? [];
      const last = consumed.at(-1);
      if (plan.mappedInput.length && last && last.type === "message" && last.role === "user") {
        return [normalizeRawItemForInjection(last)];
      }
      // turn/start.toolOutput consumes the receipt into the native thread. It
      // is not present in plan.historyItems (unlike historical replay, where
      // the complete receipt pair is injected and input is empty).
      if (plan.toolOutput && last && isToolReceiptItem(last)) {
        return [normalizeRawItemForInjection(last)];
      }
      return [];
    };
    const commitCompletedHistory = (includeTurnInput: boolean): void => {
      const supplied = plan.historyItems ?? [];
      const previous = this.historyBoundary(threadId);
      let base = previous;
      if (supplied.length) {
        const suppliedMatches = previous.length <= supplied.length
          && previous.every((item, index) => JSON.stringify(item) === JSON.stringify(supplied[index]));
        if (suppliedMatches) base = supplied;
      }
      const additions = [
        ...(includeTurnInput ? currentTurnHistoryInput() : []),
        ...(state.outputItems ?? []),
      ];
      this.saveHistoryBoundary(threadId, [...base, ...additions]);
    };
    const clearCompletionTimer = () => { if (completionTimer) clearTimeout(completionTimer); completionTimer = undefined; };
    const retainTerminalThread = (notification: JsonRpcNotification): void => {
      const params = notification.params;
      const outcome = object(params) && object(params.turn) ? params.turn.status : undefined;
      if (notification.method !== "turn/completed" || !["completed", "failed", "interrupted"].includes(String(outcome))) return;
      // This is a native terminal confirmation, not a fabricated successful
      // response. Never retain a thread with unresolved client tool ownership.
      if (outcome !== "completed" && pendingServerRequests.size) return;
      commitCompletedHistory(!historyCommittedAtClientPause);
      if (session && !native && !clientReuseInvalidated && this.transport.clientOwnedRequestContext
        && this.transport.nativeToolDelegation) {
        if (!continuationLease?.isRetained()) {
          try {
            const lease = this.transport.retainThreadForContinuation?.(threadId);
            continuationLease?.release(); continuationLease = lease;
          } catch { continuationLease?.release(); continuationLease = undefined; }
        }
        if (continuationLease?.isRetained()) {
          this.discardClientThreadCheckpoint(session);
          this.reusableClientThreads.set(session, { threadId, outcome: outcome as ClientThreadCheckpoint["outcome"],
            configuration: completedConfiguration, history: this.historyBoundary(threadId).map(historyItemFingerprint),
            tools: itemFingerprint(plan.dynamicTools ?? []), lease: continuationLease });
          continuationLease = undefined;
          terminalCheckpointPublished = true;
          if (this.reusableClientThreads.size > 256) this.discardClientThreadCheckpoint(this.reusableClientThreads.keys().next().value!);
        }
      }
    };
    const finishFailedTerminal = (notification?: JsonRpcNotification) => {
      if (!failedTerminalTimer) return;
      clearTimeout(failedTerminalTimer); failedTerminalTimer = undefined;
      if (notification) retainTerminalThread(notification);
      else {
        this.transport.cancelNativeDelegation?.(threadId, turnId);
        if (turnId) void this.transport.request("turn/interrupt", {threadId, turnId}).catch(() => {});
      }
      try {
        const observer = this.options.sessionRoutingObserver;
        if (observer?.enabled()) observer.record({stage: "client_thread_failure_recovery", threadId,
          turnId, retained: terminalCheckpointPublished,
          reason: notification ? (terminalCheckpointPublished ? "native_terminal_confirmed" : "native_thread_not_retained") : "native_terminal_unconfirmed"});
      } catch { /* Recovery never depends on diagnostics. */ }
      unsubscribe(); unsubscribeServerRequest?.();
      releaseActiveTurn(); completeTurn();
    };
    const projectAndQueue = (notification: JsonRpcNotification) => {
      const stopCapacityRetry = (isNativeCapacityError(notification) || this.options.disableAutomaticRetries) && notification.params?.willRetry === true;
      const capacityTurnId = turnId;
      const interrupt = stopCapacityRetry && capacityTurnId
        ? Promise.resolve().then(() => this.transport.request("turn/interrupt", { threadId, turnId: capacityTurnId })).catch(() => undefined)
        : undefined;
      if (stopCapacityRetry) nativeCapture?.invalidate();
      emit(projectAppServerNotification(notification, state, this.options.disableAutomaticRetries));
      retainTerminalThread(notification);
      if (state.completed) {
        clearCapacityWait();
        continuationLease?.release(); continuationLease = undefined;
        clearCompletionTimer(); pendingCompletion = undefined;
        queue.end();
        // Native error normally precedes turn/completed. Return the original
        // SSE error immediately, but keep this session's FIFO and listener for
        // a bounded terminal ACK. No generation is retried or replayed here.
        if (notification.method === "error" && notification.params?.threadId === threadId
          && notification.params?.turnId === turnId && turnId && session && !native && !clientReuseInvalidated
          && !pendingServerRequests.size && this.transport.clientOwnedRequestContext
          && this.transport.nativeToolDelegation) {
          failedTerminalTimer = setTimeout(() => finishFailedTerminal(), 1_000);
          unsubscribeServerRequest?.();
          return;
        }
        // Close the response immediately; release FIFO only after interrupt ACK.
        const finish = () => { releaseActiveTurn(); completeTurn(); };
        if (interrupt) void interrupt.finally(finish); else finish();
        unsubscribe(); unsubscribeServerRequest?.();
      }
    };
    const handleNotification = (notification: JsonRpcNotification) => {
      if (failedTerminalTimer) {
        const params = notification.params;
        if (notification.method === "turn/completed" && params?.threadId === threadId
          && object(params.turn) && params.turn.id === turnId
          && ["completed", "failed", "interrupted"].includes(String(params.turn.status))) finishFailedTerminal(notification);
        else if (notification.method === "codexpp/transport/error" && params?.threadId === threadId) finishFailedTerminal();
        return;
      }
      if (closed || state.completed) return;
      const params = object(notification.params) ? notification.params : {};
      const notificationThread = typeof params.threadId === "string" ? params.threadId : undefined;
      if (notificationThread && notificationThread !== threadId) return;
      // Native compaction changes history, not the identity of this thread.
      if (!startAcknowledged && (retryStarting || notification.method === "rawResponse/completed" || notification.method === "turn/completed" || isNativeCapacityError(notification))) {
        // ACK establishes the actual turn. A late notification from an older
        // turn on this thread must not be charged while turn/start is pending.
        if (earlyNativeEvents.length < 256) earlyNativeEvents.push(notification);
        else state.nativeUsageInvalid = true;
        return;
      }
      const notificationTurn = typeof params.turnId === "string" ? params.turnId
        : object(params.turn) && typeof params.turn.id === "string" ? params.turn.id : undefined;
      if (notificationTurn && turnId && notificationTurn !== turnId) return;
      if (notificationTurn && !turnId && activeTurnId && notificationTurn !== activeTurnId) return;
      if (!notificationThread && !notificationTurn && session && turnId && this.sessionActiveTurns.get(session) !== turnId) return;
      if (this.options.retryModelCapacity && turnId && notificationTurn === turnId && notificationThread === threadId) {
        const terminal = notification.method === "turn/completed" && object(params.turn) ? params.turn : undefined;
        const failure = terminal?.status === "failed" && object(terminal.error)
          ? {method:"error", params:{threadId, turnId, error:terminal.error}} : notification;
        if (isNativeCapacityError(failure) && capacityAttempts >= maxCapacityRetries && terminal) {
          projectAndQueue(failure); return;
        }
        if (isNativeCapacityError(failure) && capacityAttempts < maxCapacityRetries && !pausedForClient
          && !hasCapacityRetryWork()
          && !native?.material.claims.require_domain && !capacityFailure) {
          try { retryLease = this.transport.retainThreadForContinuation?.(threadId); }
          catch { projectAndQueue(failure); return; }
          capacityFailure = failure;
          if (params.willRetry === true) {
            // Stop the CLI's own reconnect before starting our timed attempt.
            void this.transport.request("turn/interrupt", {threadId,turnId}).catch(() => {});
          }
          // An error without a matching terminal does not prove the previous attempt stopped.
          capacityTimer = setTimeout(() => { if (capacityFailure && !closed) projectAndQueue(capacityFailure); }, capacityRetryDelayMs);
        }
        if (capacityFailure && (isNativeCapacityError(failure) || terminal)) {
          if (!terminal || retryStarting) return;
          if (terminal.status === "failed" || terminal.status === "interrupted") {
            if (terminal.status === "failed" && terminal.error && !isNativeCapacityError(failure)) {
              clearCapacityWait();
            } else {
              if (capacityTimer) clearTimeout(capacityTimer);
              retryStarting = true;
              capacityAttempts++;
              const originalFailure = capacityFailure;
              const failedId = turnId;
              capacityTimer = setTimeout(async () => {
                if (closed || state.completed) return;
                startAcknowledged = false;
                try {
                  if (hasCapacityRetryWork()) throw Error("capacity_retry_output_started");
                  if (retryLease && !retryLease.isRetained()) throw Error("capacity_retry_thread_unavailable");
                  const {input,toolOutput,clientUserMessageId,additionalContext,...settings} = plan.turnStart.params;
                  // Drop only unpublished input metadata from the failed
                  // attempt. Keep the one response.created and the native thread.
                  delete state.outputItems;
                  delete state.outputItemIndexes;
                  delete state.outputItemClosed;
                  state.nextOutputIndex = 0;
                  const result = await rpc("turn/start", {...settings,threadId,input:[]});
                  const next = responseTurnId(result);
                  if (!next || next === failedId) throw Error("capacity_retry_turn_unconfirmed");
                  if (closed || state.completed) {
                    await this.transport.request("turn/interrupt",{threadId,turnId:next});
                    return;
                  }
                  turnId = next;
                  state.turnId = next;
                  nativeCapture?.setTurn(next);
                  if (session) this.sessionActiveTurns.set(session,next);
                  const record = this.responses.get(responseId);
                  if (record) record.turnId = next;
                  clearCapacityWait();
                  retryStarting = false;
                  startAcknowledged = true;
                  for (const event of earlyNativeEvents.splice(0)) handleNotification(event);
                } catch {
                  if (!closed && !state.completed) projectAndQueue(originalFailure);
                }
              }, capacityRetryDelayMs);
              return;
            }
          } else { clearCapacityWait(); }
        }
      }
      if (notification.method === "turn/completed" && object(params.turn) && params.turn.status === "completed"
        && !native && !clientReuseInvalidated && this.transport.clientOwnedRequestContext && this.transport.nativeToolDelegation) {
        // The transport archives after notifying listeners. Acquire while the
        // real completed thread is still loaded, before the usage grace period.
        try {
          const lease = this.transport.retainThreadForContinuation?.(threadId);
          continuationLease?.release(); continuationLease = lease;
        } catch { continuationLease?.release(); continuationLease = undefined; }
      }
      if (notification.method === "rawResponse/completed" && (notificationThread !== threadId || !notificationTurn || !turnId)) return;
      if (notification.method === "codexpp/transport/error") {
        // Internal adapter lifecycle failure, not an official stdio frame or
        // upstream response. Do not include it in native wire evidence.
        projectAndQueue(notification);
        return;
      }
      nativeCapture?.observe(notification);
      if (clientToolLoop && notification.method === "rawResponse/completed") nativeResponsePending = false;
      if (clientToolLoop && (notification.method === "rawResponseItem/completed" || notification.method === "item/completed")) {
        const item = object(params.item) ? params.item : undefined;
        if (notification.method === "rawResponseItem/completed" && this.transport.nativeToolDelegation
          && ["custom_tool_call", "function_call", "tool_search_call"].includes(String(item?.type))) {
          // One physical response can publish several calls before all of its
          // execution waits are delivered. Charge its usage once, even when
          // a later RPC is exposed in a separate downstream HTTP phase.
          if (!nativeResponsePending) nativeGeneration++;
          nativeResponsePending = true;
        } else if (notification.method === "rawResponseItem/completed" && item?.type === "custom_tool_call") { nativeResponsePending = true; nativeGeneration++; }
        if (notification.method === "rawResponseItem/completed"
          && (isNativeImageCall(item) || isNativeImageReceipt(item, state))) {
          projectAndQueue(notification);
          return;
        }
        // Native Code Mode wraps dynamic calls in its own exec. Only the
        // actual item/tool/call is a caller action; its wrapper is not.
        if (item && ["custom_tool_call", "custom_tool_call_output", "function_call", "function_call_output", "dynamicToolCall"].includes(String(item.type))) return;
        if (this.transport.nativeToolDelegation && item?.execution === "client"
          && (item.type === "tool_search_call" || item.type === "tool_search_output")) return;
      }
      if (notification.method === "turn/completed" && session && notificationTurn && this.sessionActiveTurns.get(session) === notificationTurn) {
        this.sessionActiveTurns.delete(session);
      }
      if (notification.method === "turn/completed" && object(params.turn) && params.turn.status === "completed"
        && this.options.experimentalRawEvents !== false) {
        // Keep the real subscription/iterator open if adjacent native terminal
        // notifications arrive in reverse order. This bounded grace is not a
        // usage guarantee: on expiry publish the original unknown-usage result.
        if (!pendingCompletion) {
          pendingCompletion = notification;
          completionTimer = setTimeout(() => {
            const terminal = pendingCompletion; pendingCompletion = undefined;
            if (!closed && !state.completed && terminal) projectAndQueue(terminal);
          }, 1_000);
        }
        return;
      }
      projectAndQueue(notification);
      if (notification.method === "rawResponse/completed" && pendingCompletion && completedNativeUsage(state)) {
        const terminal = pendingCompletion;
        projectAndQueue(terminal);
      }
    };
    const unsubscribe = this.transport.subscribe(handleNotification);
    const publishClientCall = (requestFromServer: JsonRpcServerRequest) => {
      emit(projectToolCallRequest(requestFromServer, state, turnId));
      const toolCall = toolCallFromServerRequest(requestFromServer, turnId);
      if (toolCall) {
        const key = JSON.stringify([threadId, toolCall.callId]);
        toolMappingKeys.add(key);
        this.toolCallNames.set(key, { name: toolCall.name, ...(toolCall.namespace ? { namespace: toolCall.namespace } : {}) });
      }
      if (clientToolLoop && toolCall && !pauseTimer) {
       const waitingSince = Date.now();
       const pauseWhenMeasured = () => {
        pauseTimer = undefined;
        if (closed || state.completed || pausedForClient) return;
        const measured = completedNativeUsage(state);
        const sharedNativeResponse = nativeGeneration > 0 && nativeGeneration === billedNativeGeneration;
        if (nativeResponsePending || (!measured && !sharedNativeResponse)) {
          if (Date.now() - waitingSince < 10_000) { pauseTimer = setTimeout(pauseWhenMeasured, 25); return; }
          projectAndQueue({ method: "error", params: { error: { message: "official_app_server_tool_response_usage_unconfirmed" } } });
          if (turnId) void this.transport.request("turn/interrupt", { threadId, turnId }).catch(() => {});
          return;
        }
        // Complete the model response so the caller can execute its tools.
        // Keep the native RPC turn pending until the real receipts arrive.
        pausedForClient = true;
        const output: JsonObject[] = (state.outputItems ?? []).map(item => this.transport.nativeToolDelegation ? { ...item } : { ...item, status: "completed" });
        // The downstream client now owns these exact call items. Record the
        // boundary before ending this HTTP phase; no network field changes.
        commitCompletedHistory(!historyCommittedAtClientPause);
        historyCommittedAtClientPause = true;
        for (let i = 0; i < output.length; i++) {
          if (isNativeImageCall(output[i]) || isNativeImageReceipt(output[i], state)) continue;
          const key = typeof output[i].id === "string" && output[i].id ? output[i].id as string : JSON.stringify(output[i]);
          // Raw completion may already have handed this exact item to the
          // caller. Repeating done makes the client append a duplicate history
          // message, breaking the next thread-continuation proof.
          if (state.outputItemClosed?.has(key)) continue;
          emit([sseEvent("response.output_item.done", responseId, { output_index: i, item: output[i] })]);
          (state.outputItemClosed ??= new Set()).add(key);
        }
        // A second concurrent RPC can belong to the already reported native
        // response. Its control-only HTTP phase has no additional inference.
        const usage = measured ?? { input_tokens: 0, output_tokens: 0, total_tokens: 0,
          input_tokens_details: { cached_tokens: 0 }, output_tokens_details: { reasoning_tokens: 0 } };
        billedNativeGeneration = nativeGeneration;
        emit([sseEvent("response.completed", responseId, { response: { id: responseId, object: "response", status: "completed", model: state.model, output, ...(usage ? { usage } : {}) } })]);
        queue.end();
        this.notifySessionWaiters(session);
       };
       pauseTimer = setTimeout(pauseWhenMeasured, 25);
      }
    };
    const unsubscribeServerRequest = this.transport.subscribeServerRequest?.(requestFromServer => {
      const params = object(requestFromServer.params) ? requestFromServer.params : {};
      const requestThread = typeof params.threadId === "string" ? params.threadId : undefined;
      if (requestThread && requestThread !== threadId) return;
      const requestTurn = typeof params.turnId === "string" ? params.turnId : undefined;
      if (requestTurn && turnId && requestTurn !== turnId) return;
      if (requestTurn && !turnId && activeTurnId && requestTurn !== activeTurnId) return;
      if (!requestThread && !requestTurn && session && turnId && this.sessionActiveTurns.get(session) !== turnId) return;
      if (compatibility?.callerRegistration && requestFromServer.method === "item/tool/call"
        && (requestThread !== threadId || typeof params.callId !== "string" || !params.callId.trim()
          || !compatibility.callerRegistration.owns(params.namespace, params.tool))) {
        if (requestThread === threadId) {
          void Promise.resolve(this.transport.respondServerRequest?.(requestFromServer.id, undefined,
            { code: -32602, message: "Tool is not registered for this caller." })).catch(() => {});
        }
        return;
      }
      pendingServerRequests.set(requestFromServer.id, requestFromServer);
      // A concurrent native call may arrive after this HTTP response ended.
      // Retain it for the next response; writing into the ended queue loses it.
      if (clientToolLoop && pausedForClient) deferredClientCalls.push(requestFromServer);
      else publishClientCall(requestFromServer);
      this.notifySessionWaiters(session);
    });
    try {
      if (nativeCapture && !await nativeCapture.identityMatches()) {
        nativeCapture.invalidate();
        if (native?.material.claims.require_domain) throw assistantNativeRequiredFailure();
        if (nativeCapture.selection.selected === "native") {
          // No inference has begun. A changed principal must never receive the
          // old account's checkpoint: use a fresh common-only thread instead.
          unsubscribe(); unsubscribeServerRequest?.(); queue.end(); completeTurn();
          if (session && this.sessions.get(session) === threadId) this.sessions.delete(session);
          this.injectedHistory.delete(threadId); this.confirmedHistory.delete(threadId); this.threadDynamicTools.delete(threadId); this.responses.delete(responseId);
          void this.transport.request("thread/delete", { threadId }).catch(() => {});
          return this.startLocked(commonRequest, session, undefined, undefined, false, admissionSignal);
        }
        nativeCapture = undefined;
      }
      const method = plan.turnSteer ? plan.turnSteer.method : plan.turnStart.method;
      const params = plan.turnSteer ? plan.turnSteer.params : plan.turnStart.params;
      const dispatch = () => { admissionSignal?.throwIfAborted(); return rpc(method, params); };
      const started = this.options.activeUserRequestPacer && isActiveUserRequest(commonRequest)
        ? await this.options.activeUserRequestPacer.run(dispatch, admissionSignal) : await dispatch();
      turnId = responseTurnId(started);
      wireTurnId = turnId;
      state.turnId = turnId;
      if (turnId) nativeCapture?.setTurn(turnId);
      if (session && turnId) this.sessionActiveTurns.set(session, turnId);
      startAcknowledged = true;
      for (const notification of earlyNativeEvents.splice(0)) handleNotification(notification);
      const responseRecord = this.responses.get(responseId);
      if (responseRecord && turnId) responseRecord.turnId = turnId;
      const consumedTool = plan.consumedItems?.at(-1);
      if (plan.toolOutput && consumedTool && (consumedTool.type === "function_call_output" || consumedTool.type === "custom_tool_call_output")) {
        // turn/start.toolOutput is itself consumed into the official thread.
        // Keep it in the logical cache so a later full-session request does
        // not inject the same receipt a second time.
        this.appendHistoryBoundary(threadId, [consumedTool]);
      }
    } catch (error) {
      clearCompletionTimer(); unsubscribe(); unsubscribeServerRequest?.(); queue.end(); completeTurn(); throw error;
    }
    const respondServerRequest = async (requestId: JsonRpcId, result?: unknown, error?: JsonObject): Promise<void> => {
      // Server-request replies are control messages for the active turn. Keep
      // them in the same short per-session queue as toolOutput/steer so two
      // downstream replies cannot overtake each other or race the stream
      // projection. The ordinary start FIFO remains blocked on turn completion.
      return this.withControlQueue(session, async () => {
        nativeCapture?.invalidate(); // Preserve control semantics; no incomplete single-turn proof.
        if (!this.transport.respondServerRequest) throw new Error("official_app_server_server_request_response_unsupported");
        const requestFromServer = pendingServerRequests.get(requestId);
        await Promise.resolve(this.transport.respondServerRequest(requestId, result, error));
        if (requestFromServer) {
          pendingServerRequests.delete(requestId);
          if (requestFromServer.method === "item/tool/call" && result && object(result) && typeof result.success === "boolean") {
            for (const event of projectToolCallResolved(requestFromServer, result as unknown as OfficialAppServerToolResult, state)) queue.push(event);
          } else {
            queue.push(sseEvent("app_server.request.resolved", responseId, { request_id: requestId, result: result ?? null }));
          }
        }
      });
    };
    const submitToolOutputUnlocked = async (item: JsonObject): Promise<unknown> => {
      item = restoreHistoricalNamespaceDescriptions(omitMalformedEncryptedOutput(item));
        if (closed || state.completed || pendingCompletion) throw new Error("official_app_server_turn_not_active");
        nativeCapture?.invalidate();
        const callId = typeof item.call_id === "string" ? item.call_id : undefined;
        const isToolRequest = (r: JsonRpcServerRequest) => r.method === "item/tool/call" || r.method === "codexpp/tool/call";
        const pending = clientToolLoop && callId ? [...pendingServerRequests].find(([, r]) => isToolRequest(r) && r.params?.callId === callId) : undefined;
        if (clientToolLoop && callId && (submittedClientCalls.has(callId) || submittingClientCalls.has(callId))) throw new Error("official_app_server_tool_receipt_already_submitted");
        if (clientToolLoop && !pending && [...pendingServerRequests.values()].some(isToolRequest)) {
          throw new Error("official_app_server_tool_receipt_call_id_unknown");
        }
        if (pending) {
          if (!this.transport.respondServerRequest) throw new Error("official_app_server_server_request_response_unsupported");
          const delegated = pending[1].method === "codexpp/tool/call";
          if (delegated) {
            const original = pending[1].params?.originalItem;
            const kind = object(original) ? original.type : undefined;
            const allowed = kind === "custom_tool_call" ? ["custom_tool_call_output"]
              : kind === "tool_search_call" ? ["tool_search_output"] : ["function_call_output", "mcp_tool_call_output"];
            if (!allowed.includes(String(item.type))) throw new Error("native_delegation_receipt_kind_mismatch");
            if (kind === "tool_search_call" && (item.execution !== (original as JsonObject).execution
              || typeof item.status !== "string" || !Array.isArray(item.tools))) throw new Error("native_delegation_receipt_content_invalid");
            if (kind === "custom_tool_call" && item.name != null && item.name !== (original as JsonObject).name) throw new Error("native_delegation_receipt_name_mismatch");
            if (kind !== "tool_search_call" && typeof item.output !== "string" && !Array.isArray(item.output)) throw new Error("native_delegation_receipt_content_invalid");
          }
          // Validate before advancing the response phase. A malformed receipt
          // must leave the original pending call and ended iterator untouched.
          const contentItems = delegated ? undefined : typeof item.output === "string" ? [{ type: "inputText", text: item.output }]
            : Array.isArray(item.output) ? item.output.map(part => {
              if (object(part) && (part.type === "input_text" || part.type === "output_text" || part.type === "text") && typeof part.text === "string") return { type: "inputText", text: part.text };
              if (object(part) && part.type === "input_image" && typeof part.image_url === "string") return { type: "inputImage", imageUrl: part.image_url };
              throw new Error("official_app_server_tool_receipt_content_unsupported");
            }) : undefined;
          if (!delegated && !contentItems) throw new Error("official_app_server_tool_receipt_content_invalid");
          if (pausedForClient) {
            capacityAttempts = 0;
            queue = createQueue<ResponsesSseEvent>(); pausedForClient = false;
            responseId = `resp_app_server_${threadId}_${++this.responseSequence}`;
            wireTurnId = `raw-${randomUUID()}`;
            state = { responseId, model: state.model, turnId, itemId: `${responseId}_message`, text: "", outputStarted: false, completed: false, nextOutputIndex: 0, functionCalls: new Map(),
              nativeImageCalls: state.nativeImageCalls, nativeImageReceipts: state.nativeImageReceipts,
              searchOutput: state.searchOutput, includeSearchResults: state.includeSearchResults };
            this.responses.set(responseId, { session, threadId, turnId });
            for (const deferred of deferredClientCalls.splice(0)) publishClientCall(deferred);
          }
          // Reserve synchronously: another HTTP receipt can enter while the
          // transport is writing. A failed write has unknown delivery status;
          // keep the reservation rather than retransmitting that tool result.
          submittingClientCalls.add(callId!);
          await Promise.resolve(this.transport.respondServerRequest(pending[0], delegated
            ? { success: true, responseItem: structuredClone(item) } : { success: true, contentItems }));
          pendingServerRequests.delete(pending[0]);
          submittedClientCalls.add(callId!);
          submittingClientCalls.delete(callId!);
          this.appendHistoryBoundary(threadId, [normalizeRawItemForInjection(item)]);
          return { turn: { id: wireTurnId, status: "inProgress" } };
        }
        const knownCall = callId ? this.toolCallNames.get(JSON.stringify([threadId, callId])) : undefined;
        const toolOutput = mapResponsesToolOutputToAppServer(item, plan.historyItems ?? [], knownCall);
        const continuation = plan.turnStart.params;
        const result = await this.transport.request("turn/start", {
          threadId,
          input: [],
          toolOutput,
          ...(object(continuation.additionalContext) ? { additionalContext: continuation.additionalContext } : {}),
          ...(object(continuation.responsesapiClientMetadata) ? { responsesapiClientMetadata: continuation.responsesapiClientMetadata } : {}),
          ...(typeof continuation.clientUserMessageId === "string" ? { clientUserMessageId: continuation.clientUserMessageId } : {}),
        });
          this.appendHistoryBoundary(threadId, [normalizeRawItemForInjection(item)]);
        const nextTurnId = responseTurnId(result);
        if (nextTurnId) {
          turnId = nextTurnId;
          if (session) this.sessionActiveTurns.set(session, nextTurnId);
        }
        return result;
    };
    const submitToolOutput = (item: JsonObject): Promise<unknown> =>
      this.withControlQueue(session, () => submitToolOutputUnlocked(item));
    const steer = async (input: unknown[]): Promise<unknown> => {
      return this.withControlQueue(session, async () => {
        if (closed || state.completed || pendingCompletion) throw new Error("official_app_server_turn_not_active");
        nativeCapture?.invalidate();
        const expectedTurnId = session ? this.sessionActiveTurns.get(session) ?? turnId : turnId;
        if (!expectedTurnId) throw new Error("official_app_server_turn_id_required");
        const continuation = plan.turnStart.params;
        const result = await this.transport.request("turn/steer", {
          threadId,
          expectedTurnId,
          input: mapResponsesInputToAppServerInput(input),
          ...(object(continuation.additionalContext) ? { additionalContext: continuation.additionalContext } : {}),
          ...(object(continuation.responsesapiClientMetadata) ? { responsesapiClientMetadata: continuation.responsesapiClientMetadata } : {}),
          ...(typeof continuation.clientUserMessageId === "string" ? { clientUserMessageId: continuation.clientUserMessageId } : {}),
        });
        const nextTurnId = responseTurnId(result);
        if (nextTurnId) {
          turnId = nextTurnId;
          if (session) this.sessionActiveTurns.set(session, nextTurnId);
        }
        return result;
      });
    };
    // A receipt-only continuation uses its existing call ID. When the caller
    // also supplies the script it ran, bind that receipt to the same script.
    const conflictsWithPendingScript = (candidate: JsonObject): boolean => {
      if (!Array.isArray(candidate.input) || !candidate.input.some(i => object(i) && i.type === "custom_tool_call")) return false;
      const expected = new Map<string, string>();
      for (const rpc of pendingServerRequests.values()) {
        const params = rpc.params;
        if (!params || typeof params.callId !== "string") continue;
        let item = rpc.method === "codexpp/tool/call" ? params.originalItem : undefined;
        if (rpc.method === "item/tool/call" && typeof params.tool === "string" && compatibility?.aliases.has(params.tool)) {
          item = compatibility.clientItem({type: "function_call", name: params.tool, namespace: params.namespace, arguments: params.arguments});
        }
        if (object(item) && item.type === "custom_tool_call" && typeof item.input === "string") expected.set(params.callId, item.input);
      }
      if (!expected.size) return false;
      const different = new Set<string>();
      for (const item of candidate.input) {
        if (!object(item) || typeof item.call_id !== "string" || !expected.has(item.call_id)) continue;
        if (isToolReceiptItem(item) && different.has(item.call_id)) return true;
        if (item.type === "custom_tool_call" && typeof item.input === "string") {
          if (item.input === expected.get(item.call_id)) different.delete(item.call_id);
          else different.add(item.call_id);
        }
      }
      return object(candidate.tool_output) && typeof candidate.tool_output.call_id === "string" && different.has(candidate.tool_output.call_id);
    };
    let handle!: InternalOfficialAppServerAdapterTurn;
    releaseActiveTurn = () => {
      if (session && this.activeTurns.get(session) === handle) this.activeTurns.delete(session);
    };
    const finishTurn = () => {
      releaseActiveTurn();
      completeTurn();
    };
    handle = {
      threadId,
      interruptionFailure: () => interruptionFailure,
      clientContinuationConfiguration: completedConfiguration,
      clientSummaryHandoffConfiguration: this.clientReuseConfiguration(request, session, true, true),
      clientContextWindow: clientContextWindow(request, session),
      clientRequestIdentity: clientRequestIdentity(request),
      conflictsWithPendingScript,
      clientSnapshotReceipts: candidate => {
        const reject = (reason: string, detail: JsonObject = {}) => {
          try {
            const observer = this.options.sessionRoutingObserver;
            if (observer?.enabled()) observer.record({ stage: "client_thread_reuse_rejected", reason, threadId,
              sessionSha256: session ? createHash("sha256").update(session).digest("hex") : null, ...detail });
          } catch { /* Local diagnostics cannot change continuation behavior. */ }
          return undefined;
        };
        if (!this.transport.clientOwnedRequestContext || !this.transport.nativeToolDelegation
          || native || nativeCapture || closed || state.completed || pendingCompletion || clientReuseInvalidated) return reject("turn_not_reusable");
        if (this.clientReuseConfiguration(candidate, session) !== clientConfiguration) return reject("configuration_changed");
        const ids = [...pendingServerRequests.values()].flatMap(r =>
          ["item/tool/call", "codexpp/tool/call"].includes(r.method) && typeof r.params?.callId === "string" ? [r.params.callId] : []);
        if (new Set(ids).size !== ids.length) return reject("duplicate_pending_call");
        let incoming: JsonObject[] | undefined;
        try {
          incoming = buildOfficialAppServerPlan(candidate, undefined, this.planOptions(candidate)).consumedItems?.map(normalizeRawItemForInjection);
        } catch { return reject("snapshot_plan_invalid"); }
        if (!incoming) return reject("snapshot_items_missing");
        if (conflictsWithPendingScript(candidate)) return reject("pending_script_input_changed");
        // Unrelated history edits do not change which native RPC owns a receipt.
        const receipts = incoming.filter(item => isToolReceiptItem(item)
          && typeof item.call_id === "string" && ids.includes(item.call_id));
        if (!ids.length) {
          // Admission can beat the native RPC notification. Wait for the real
          // pending call, without validating a historical prefix or replaying it.
          return !pausedForClient && isToolReceiptItem(incoming.at(-1))
            ? { ready: false, receipts: [] } : undefined;
        }
        if (receipts.length !== ids.length) return reject("receipt_count_changed", {pendingCount: ids.length, receiptCount: receipts.length});
        const seen = new Set<string>();
        for (const item of receipts) {
          if (!isToolReceiptItem(item) || typeof item.call_id !== "string" || !ids.includes(item.call_id) || seen.has(item.call_id)) return reject("receipt_binding_changed");
          seen.add(item.call_id);
        }
        const lastReceipt = incoming.findLastIndex(item => receipts.includes(item));
        const userInput = incoming.slice(lastReceipt + 1);
        if (userInput.length) {
          // Official steer queues one user input while tools are suspended. It
          // is consumed after the genuine receipts, before the next inference.
          // Do not flatten multiple messages or silently drop developer items.
          if (userInput.length !== 1 || userInput[0].type !== "message" || userInput[0].role !== "user")
            return reject("continuation_suffix_unsupported", {suffixCount: userInput.length});
          try { mapResponsesInputToAppServerInput(userInput); } catch { return reject("continuation_user_input_unsupported"); }
        }
        return { ready: pausedForClient, receipts, ...(userInput.length ? {userInput} : {}) };
      },
      submitClientSnapshot: candidate => this.withControlQueue(session, async () => {
        const continuation = handle.clientSnapshotReceipts?.(candidate);
        if (!continuation?.ready || (session && this.activeTurns.get(session) !== handle))
          throw new Error("official_app_server_client_snapshot_wait_changed");
        try {
          if (continuation.userInput?.length) {
            const expectedTurnId = session ? this.sessionActiveTurns.get(session) ?? turnId : turnId;
            if (!expectedTurnId) throw new Error("official_app_server_turn_id_required");
            const current = buildOfficialAppServerPlan(candidate, threadId, this.planOptions(candidate)).turnStart.params;
            const dispatchSteer = () => this.transport.request("turn/steer", {threadId, expectedTurnId,
              input: mapResponsesInputToAppServerInput(continuation.userInput),
              ...(object(current.additionalContext) ? {additionalContext: current.additionalContext} : {}),
              ...(object(current.responsesapiClientMetadata) ? {responsesapiClientMetadata: current.responsesapiClientMetadata} : {}),
              ...(typeof current.clientUserMessageId === "string" ? {clientUserMessageId: current.clientUserMessageId} : {})});
            if (this.options.activeUserRequestPacer && isActiveUserRequest(candidate))
              await this.options.activeUserRequestPacer.run(dispatchSteer);
            else await dispatchSteer();
          }
          for (const receipt of continuation.receipts) await submitToolOutputUnlocked(receipt);
          try {
            const observer = this.options.sessionRoutingObserver;
            if (observer?.enabled()) observer.record({stage: "client_thread_reused", phase: "tool_receipts", threadId,
              sessionSha256: session ? createHash("sha256").update(session).digest("hex") : null,
              historyPolicy: "native_thread_continuity", receiptCount: continuation.receipts.length});
          } catch { /* Diagnostics cannot change continuation behavior. */ }
          if (continuation.userInput?.length) {
            this.appendHistoryBoundary(threadId, continuation.userInput);
            handle.clientRequestIdentity = clientRequestIdentity(candidate);
          }
        } catch (error) {
          // A steer/reply may already be accepted. Never retry either control
          // operation or reuse an unproven partially written snapshot.
          clientReuseInvalidated = true;
          throw error;
        }
      }),
      emittedReasoningIdentities: () => new Set((state.outputItems ?? [])
        .map(interruptionReasoningIdentity).filter((identity): identity is string => !!identity)),
      ...(nativeCapture ? { nativeCapture } : {}),
      get turnId() { return wireTurnId; },
      plan,
      unsubscribe,
      nextEvent: () => queue.next(),
      captureEventReader: () => { const phaseQueue = queue; return () => phaseQueue.next(); },
      pendingToolCallIds: () => [...pendingServerRequests.values()].flatMap(r => (r.method === "item/tool/call" || r.method === "codexpp/tool/call") && typeof r.params?.callId === "string" ? [r.params.callId] : []),
      respondServerRequest,
      respondToolCall: async (requestId, result) => {
        if (!result || typeof result.success !== "boolean" || (result.contentItems !== undefined && result.contentItems !== null && !Array.isArray(result.contentItems))) throw new Error("official_app_server_tool_result_invalid");
        await respondServerRequest(requestId, { success: result.success, contentItems: result.contentItems ?? [] });
      },
      submitToolOutput,
      steer,
      completion,
      close: () => {
        nativeCapture?.invalidate();
        if (closed) return;
        closed = true;
        clearCapacityWait();
        // HTTP failure cleanup must not detach the outstanding native terminal
        // listener. It self-releases on the exact ACK or its bounded timeout.
        if (failedTerminalTimer) return;
        continuationLease?.release(); continuationLease = undefined;
        if (!terminalCheckpointPublished && session && this.reusableClientThreads.get(session)?.threadId === threadId) this.discardClientThreadCheckpoint(session);
        if (terminalCheckpointPublished) { unsubscribe(); unsubscribeServerRequest?.(); queue.end(); return; }
        this.transport.cancelNativeDelegation?.(threadId, turnId);
        if (pauseTimer) clearTimeout(pauseTimer);
        clearCompletionTimer(); pendingCompletion = undefined;
        unsubscribe(); unsubscribeServerRequest?.(); queue.end();
        const closingTurnId = turnId;
        if (closingTurnId) {
          void this.transport.request("turn/interrupt", { threadId, turnId: closingTurnId })
            .catch(error => { interruptionFailure = error; })
            .finally(() => {
              if (session && this.sessionActiveTurns.get(session) === closingTurnId) this.sessionActiveTurns.delete(session);
              finishTurn();
            });
          return;
        }
        if (session && closingTurnId && this.sessionActiveTurns.get(session) === closingTurnId) this.sessionActiveTurns.delete(session);
        finishTurn();
      },
    };
    // Commit the resolved continuation target only after start succeeded.
    if (session && previousThreadId) this.sessions.set(session, threadId);
    if (session && !state.completed && !closed) {
      this.activeTurns.set(session, handle);
      this.notifySessionWaiters(session);
    }
    return handle;
    } finally {
      // Keep a claimed live thread loaded across mapping, injection, pacing
      // and the native start receipt, including every failure exit.
      continuationOperation?.release();
    }
  }
}
