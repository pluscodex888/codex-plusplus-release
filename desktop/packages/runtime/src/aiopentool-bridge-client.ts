import { createHash, createHmac, diffieHellman, generateKeyPairSync, hkdfSync, randomBytes, randomUUID, createPrivateKey, createPublicKey, type KeyObject } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, renameSync, unlinkSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import { routingBridgeRequest } from "./user-routing-bridge";
import { CLIENT_HISTORY_COMMON_CAPABILITY, CLIENT_HISTORY_COMMON_HEADER, CLIENT_HISTORY_COMMON_ACCEPT, CLIENT_HISTORY_STREAM_NONCE, clientHistoryCommonSupported, clientHistoryReceipt, clientHistoryReceiptHeaders, clientHistoryReceiptComment, type ClientHistoryReceipt } from "./client-history-common";
import { CHECKPOINT_IMPORTS_HEADER, CHECKPOINT_IMPORT_TRANSPORT_CAPABILITY, checkpointImportBridgeRequest, checkpointImportIDs, checkpointImportSession, requireCheckpointImportTransport } from "./client-checkpoint-import";
import { CONTEXT_SUMMARY_ACCEPT, CONTEXT_SUMMARY_PROTOCOL, CONTEXT_SUMMARY_STATUS_PATH, contextSummaryReceipt, contextSummaryReceiptHeaders, contextSummaryStatusQuery, ContextSummaryPreservedError, type ContextSummaryReceipt } from "./context-summary-client-policy";
import { TeamControlMultiplexer } from "./team/team-control-client";
import { TEAM_DISPATCH_PROTOCOL, type TeamDispatchRequest } from "./team/team-dispatch-protocol";
import { TeamReadMultiplexer } from "./team/team-read-client";
import { readTeamControlOwnerScope, TeamOwnerScopeSession, type TeamOwnerScopeSnapshot } from "./team/team-owner-scope";
import { TEAM_READ_PROTOCOL, type TeamReadResource, type TeamReadResponse } from "./team/team-read-protocol";
import { TEAM_PROJECT_METADATA_PROTOCOL, isTeamProjectMetadataAction, TEAM_RESULT_RECOVERY_PROTOCOL, isTeamResultRecoveryAction, TEAM_CONTEXT_PROTOCOL, TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL, TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL, TEAM_TASK_BUDGET_RECOVERY_PROTOCOL, TEAM_CONTROL_PAYLOAD_LIMIT, type TeamControlRequest, type TeamControlResponse } from "./team/team-control-protocol";
import { beginModelListTrace, type ModelListReporter } from "./model-list-diagnostics";
import { parse } from "protobufjs";
import WebSocket from "ws";
import { openAiOpenToolBridgePayload, sealAiOpenToolBridgePayload } from "./aiopentool-bridge-crypto";
import { createDirectAiOpenToolBridgeTransport, type AiOpenToolBridgeTransport } from "./aiopentool-bridge-transport";
import { MODEL_IDENTITY_TRANSPORT, captureModelIdentityCompatibility, readModelIdentityProposal,
  projectModelIdentityBody, type ModelIdentityProposal, type ServerCompatibilityBinding } from "./server-compatibility-capabilities";
import {
  IMAGE_DELIVERY_ACCEPT,
  IMAGE_DELIVERY_CAPABILITY,
  normalizeImageDeliverySelection,
  sameImageDeliverySelection,
  validateImageDeliveryResponse,
  type ImageDeliverySelection,
} from "./image-delivery";

const PROTO = `syntax = "proto3"; package bridge.v2;
enum Method { METHOD_UNSPECIFIED=0; SYSTEM_HELLO=1; SYSTEM_HEARTBEAT=2; SYSTEM_ACK=3; WS_TICKET=4; CONTEXT_OPEN=10; CONTEXT_APPEND=11; CONTEXT_COMMIT=12; CONTEXT_CLOSE=13; MODEL_LIST=20; MODEL_RESPONSES=21; MODEL_CHAT_COMPLETIONS=22; MODEL_CANCEL=23; MODEL_RESPONSES_COMPACT=24; CONTEXT_SUMMARY_STATUS=25; MODEL_CONTEXT_SUMMARY_CAPABILITIES=26; MODEL_CHECKPOINT_IMPORT=27; MODEL_CHECKPOINT_IMPORT_RECEIPT=28; IMAGE_GENERATIONS=30; IMAGE_QUEUE_GET=31; IMAGE_DELIVERY_PROFILE=32; NOTICE_SUBSCRIBE=40; DEVICE_REWARD_CLAIM=50; USER_ROUTING_CAPABILITIES=70; USER_ROUTING_LEVEL=71; USER_ROUTING_CHANNELS=72; USER_ROUTING_REGISTER=73; USER_ROUTING_OPTIONS=74; USER_ROUTING_ADMISSIONS=75; USER_ROUTING_RESTORE=76; USER_ROUTING_EVENTS=77; TEAM_READ=80; TEAM_READ_CANCEL=81; TEAM_CONTROL=82; TEAM_CONTROL_CANCEL=83; }
message EncryptedFrame { uint32 protocol_version=1; string session_id=2; string connection_id=3; string request_id=4; Method method=5; uint64 sequence=6; uint64 ack_sequence=7; int64 timestamp_ms=8; bytes nonce=9; bytes ciphertext=10; bytes signature=11; bool final=12; }
message ClientHello { string client_version=1; string platform=2; string device_id=3; repeated string capabilities=4; uint32 terminal_route_wire_version=5; }
message ServerHello { string connection_id=1; int64 server_time_ms=2; uint32 heartbeat_seconds=3; uint32 max_concurrent_streams=4; uint32 max_frame_bytes=5; uint32 max_context_bytes=6; repeated string capabilities=7; uint32 terminal_route_wire_version=8; }
message WSTicket { string ticket=1; int64 expires_at_ms=2; string websocket_path=3; }
message ContextAppend { string conversation_id=1; uint64 expected_revision=2; bytes content=3; bytes content_sha256=4; string idempotency_key=5; bool replace=6; }
message ContextState { string conversation_id=1; uint64 revision=2; bytes content_sha256=3; }
message ContextClose { string conversation_id=1; }
message ModelRequest { string conversation_id=1; uint64 expected_context_revision=2; string model=3; bytes request_body=4; string idempotency_key=5; uint64 resume_from_event=6; repeated string image_delivery_accept=7; string codex_session_id=8; string context_summary_accept=9; string checkpoint_imports=10; uint32 model_identity_prompt_version=11; uint32 client_history_operation=12; uint32 client_history_accept=13; }
message ClientHistoryReceipt { uint32 version=1; string cycle=2; string common_status=3; string native_status=4; string commit=5; string base_sha256=6; string packet_sha256=7; uint32 operation=8; }
message ImageDeliverySelection { string final_mode=1; string partial_mode=2; string protocol=3; uint64 domain_revision=4; }
message StreamEvent { string conversation_id=1; uint64 context_revision=2; uint64 event_index=3; string event_type=4; bytes data=5; int32 upstream_status=6; string error_code=7; ImageDeliverySelection image_delivery=8; string team_model_step_id=9; string context_summary_protocol=10; string context_summary_job_id=11; string context_summary_state=12; ClientHistoryReceipt client_history=13; }
message CancelRequest { string target_request_id=1; }`;

const root = parse(PROTO).root;
const Frame = root.lookupType("bridge.v2.EncryptedFrame");
const Hello = root.lookupType("bridge.v2.ClientHello");
const ServerHello = root.lookupType("bridge.v2.ServerHello");
const Ticket = root.lookupType("bridge.v2.WSTicket");
const ContextAppend = root.lookupType("bridge.v2.ContextAppend");
const ContextState = root.lookupType("bridge.v2.ContextState");
const ContextClose = root.lookupType("bridge.v2.ContextClose");
const ModelRequest = root.lookupType("bridge.v2.ModelRequest");
const StreamEvent = root.lookupType("bridge.v2.StreamEvent");

export interface Keys { httpRequest: Buffer; httpResponse: Buffer; wsC2S: Buffer; wsS2C: Buffer; sign: Buffer }
interface Session { id: string; keys: Keys; expiresAt: number }
interface BridgeRequest {
  clientHistoryAccept?: 1;
  clientHistoryOperation?: 1;
  clientHistoryConnection?: number;
  responseByteLimit?: number;
  modelIdentityProposal?: Readonly<ModelIdentityProposal>;
  modelIdentityPromptVersion?: 1;
  modelIdentityConnection?: number;
  modelIdentityOriginalBody?: Buffer;
  contextSummaryAccept?: string;
  checkpointImports?: string;
  teamModelMarker?: boolean;
  method: number;
  body: Buffer;
  idempotencyKey: string;
  singleResponse: boolean;
  retryMode: "none" | "safe" | "resume";
  chunkable: boolean;
  contextID?: string;
  contextSessionID?: string;
  codexSessionID?: string;
  contextRevision?: number;
  imageDeliveryRequested?: boolean;
}

interface PendingControlRequest {
  requestID: string;
  method: number;
  payload: Buffer;
  signal?: AbortSignal | null;
  abortHandler?: () => void;
  resolve: (state: Record<string, unknown>) => void;
  reject: (error: unknown) => void;
  settled: boolean;
  sent: boolean;
  retryCount: number;
  connectionGeneration: number;
  sessionID: string;
  timeout?: ReturnType<typeof setTimeout>;
}

interface PendingRequest {
  clientHistoryNonce?: string;
  clientHistoryReceipt?: ClientHistoryReceipt;
  clientHistoryReceiptInvalid?: boolean;
  responseBytes?: number;
  contextSummaryReceipt?: ContextSummaryReceipt;
  teamModel?: boolean;
  resolveStreamHeaders?: (stepId: string) => void;
  rejectStreamHeaders?: (error: unknown) => void;
  modelListTrace?: ReturnType<typeof beginModelListTrace>;
  requestID: string;
  request: BridgeRequest;
  signal?: AbortSignal | null;
  abortHandler?: () => void;
  streamController?: ReadableStreamDefaultController<Uint8Array>;
  resolveSingle?: (response: Response) => void;
  rejectSingle?: (error: unknown) => void;
  chunks: Buffer[];
  upstreamStatus: number;
  settled: boolean;
  sent: boolean;
  everSent: boolean;
  streamQueued: boolean;
  retryAsResume: boolean;
  retryCount: number;
  lastEventIndex: number;
  connectionGeneration: number;
  imageDeliverySelection: ImageDeliverySelection | null;
  teamModelStepId?: string;
  receivedEventCount?: number;
}

interface PendingPreparation {
  resolve: (release: () => void) => void;
  reject: (error: unknown) => void;
  signal?: AbortSignal | null;
  abortHandler?: () => void;
}

interface BridgeConnection {
  clientHistoryNegotiated?: boolean;
  teamReads?: TeamReadMultiplexer;
  teamControls?: TeamControlMultiplexer;
  teamContextNegotiated?: boolean;
  teamResultRecoveryNegotiated?: boolean;
  teamProjectMetadataNegotiated?: boolean;
  teamDispatchNegotiated?: boolean;
  teamHandoffAckRecoveryNegotiated?: boolean;
  teamHandoffAckValidationNegotiated?: boolean;
  teamTaskBudgetRecoveryNegotiated?: boolean;
  session: Session;
  socket: WebSocket;
  generation: number;
  connectionID: string;
  clientSequence: number;
  serverSequence: number;
  helloRequestID: string;
  ready: boolean;
  closed: boolean;
  intentionalClose: boolean;
  heartbeatSeconds: number;
  maxConcurrentStreams: number;
  maxFrameBytes: number;
  maxContextBytes: number;
  supportsChunkedRequests: boolean;
  imageDeliveryNegotiated: boolean;
  checkpointImportNegotiated: boolean;
  modelIdentityNegotiated: boolean;
  modelIdentityCapabilities?: Map<string, Promise<unknown>>;
  imageDeliveryState: "unknown" | "enabled" | "disabled";
  imageDeliveryProbe?: Promise<boolean>;
  heartbeatRequests: Map<string, number>;
  heartbeatTimer?: ReturnType<typeof setInterval>;
  sessionRefreshTimer?: ReturnType<typeof setTimeout>;
  resolveReady: (connection: BridgeConnection) => void;
  rejectReady: (error: unknown) => void;
}

const BRIDGE_CONNECT_TIMEOUT_MS = 30_000;
const BRIDGE_REQUEST_RECONNECT_LIMIT = 2;
const BRIDGE_RECONNECT_DELAYS_MS = [1_000, 2_000, 5_000, 10_000, 30_000];
const MAX_NODE_TIMER_DELAY_MS = 2_000_000_000;
const DEFAULT_BRIDGE_MAX_CONCURRENT_STREAMS = 4;
const MAX_BRIDGE_QUEUED_STREAMS = 64;
const DEFAULT_BRIDGE_MAX_FRAME_BYTES = 1 << 20;
// Context length is governed by the selected model's token window, not by a
// local byte budget. A zero/absent gateway capability means no business-byte
// ceiling; frame sizing still controls chunking.
const DEFAULT_BRIDGE_MAX_CONTEXT_BYTES = Number.MAX_SAFE_INTEGER;

const UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

export interface BridgeClientOptions {
  teamContextEnabled?: boolean;
  teamResultRecoveryEnabled?: boolean;
  teamDispatchEnabled?: boolean;
  onModelListDiagnostic?: ModelListReporter;
  baseURL: string;
  accessToken?: string;
  deviceID: string;
  clientVersion: string;
  platform: "windows" | "macos";
  keyFile?: string;
  credentialStorage?: BridgeCredentialStorage;
  sessionProvider?: BridgeSessionProvider;
  transport?: AiOpenToolBridgeTransport;
  transportOwnership?: "client" | "external";
  onWebSocketCreated?: () => void;
  onPayloadDiagnostic?: (detail: BridgePayloadDiagnostic) => void;
  onConnectionDiagnostic?: (detail: BridgeConnectionDiagnostic) => void;
  onPrivateKeyRecovery?: () => void;
}

export interface BridgeConnectionDiagnostic {
  phase: "session" | "ticket" | "websocket" | "hello";
  status: "started" | "ok" | "failed";
  elapsedMs?: number;
  error?: string;
  errorCode?: string;
  transportPhase?: "connect" | "response";
  requestDispatched?: boolean;
  httpStatus?: number;
  maxConcurrentStreams?: number;
  maxFrameBytes?: number;
  maxContextBytes?: number;
  supportsChunkedRequests?: boolean;
}

export interface BridgeSessionProvider {
  createSession(signal?: AbortSignal | null): Promise<{
    sessionID: string;
    expiresAt: number;
    keys: Keys;
  }>;
}

export interface BridgePayloadDiagnostic {
  mode: "inline" | "chunked";
  bodyBytes: number;
  encodedFrameBytes?: number;
  maxFrameBytes: number;
  maxContextBytes: number;
  chunkCount?: number;
}

export interface BridgeCredentialStorage {
  isEncryptionAvailable(): boolean;
  encryptString(value: string): Buffer;
  decryptString(value: Buffer): string;
}

export class AiOpenToolBridgeClient {
  private readonly teamOwnerScope = new TeamOwnerScopeSession();
  teamAccountScope(signal?: AbortSignal) { return this.teamOwnerScope.refresh(this, "aiopentool-benefit", signal, () => readTeamControlOwnerScope(this, signal)); }
  isTeamAccountScopeCurrent(scope: TeamOwnerScopeSnapshot) { return this.teamOwnerScope.isCurrent(scope); }
  private session: Session | null = null;
  private privateKey: KeyObject | null = null;
  private connection: BridgeConnection | null = null;
  private connectPromise: Promise<BridgeConnection> | null = null;
  private pending = new Map<string, PendingRequest>();
  private streamQueue: string[] = [];
  private drainingStreamQueue = false;
  private controlPending = new Map<string, PendingControlRequest>();
  private contextsToClose = new Map<string, string>();
  private uploadingContexts = new Set<string>();
  private preparationQueue: PendingPreparation[] = [];
  private preparationSlots = new Set<symbol>();
  private desiredConnected = false;
  private generation = 0;
  private reconnectAttempt = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly transport: AiOpenToolBridgeTransport;
  constructor(private options: BridgeClientOptions) {
    this.transport = options.transport ?? createDirectAiOpenToolBridgeTransport();
  }

  async teamContextCapabilities(signal?: AbortSignal): Promise<readonly string[]> {
    signal?.throwIfAborted();
    this.desiredConnected = true;
    const connection = await waitForSignal(this.ensureConnection(), signal);
    return [...(connection.teamProjectMetadataNegotiated ? [TEAM_PROJECT_METADATA_PROTOCOL] : []), ...(connection.teamResultRecoveryNegotiated ? [TEAM_RESULT_RECOVERY_PROTOCOL] : []), ...(connection.teamContextNegotiated ? [TEAM_CONTEXT_PROTOCOL, ...(connection.teamDispatchNegotiated ? [TEAM_DISPATCH_PROTOCOL] : []),
      ...(connection.teamHandoffAckRecoveryNegotiated ? [TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL] : []),
      ...(connection.teamHandoffAckValidationNegotiated ? [TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL] : []),
      ...(connection.teamTaskBudgetRecoveryNegotiated ? [TEAM_TASK_BUDGET_RECOVERY_PROTOCOL] : [])] : [])];
  }

  async teamRead(resource: TeamReadResource, teamId?: string, signal?: AbortSignal): Promise<TeamReadResponse> {
    if (!this.options.teamContextEnabled) throw new Error("team_context_disabled");
    this.desiredConnected = true;
    const connection = await waitForSignal(this.ensureConnection(), signal);
    if (!connection.teamReads) throw new Error("team_read_protocol_not_negotiated");
    return connection.teamReads.request(resource, teamId, signal);
  }

  async teamControl(request: TeamControlRequest, signal?: AbortSignal): Promise<TeamControlResponse> {
    if (!this.options.teamContextEnabled && !isTeamProjectMetadataAction(request.action) && !(this.options.teamResultRecoveryEnabled && isTeamResultRecoveryAction(request.action))) throw new Error("team_context_disabled");
    this.desiredConnected = true;
    const connection = await waitForSignal(this.ensureConnection(), signal);
    if (!connection.teamControls) throw new Error("team_protocol_not_negotiated");
    if (isTeamProjectMetadataAction(request.action) && !connection.teamProjectMetadataNegotiated) throw new Error("team_project_metadata_not_negotiated");
    if (!connection.teamContextNegotiated && !(connection.teamProjectMetadataNegotiated && isTeamProjectMetadataAction(request.action)) && !(connection.teamResultRecoveryNegotiated && isTeamResultRecoveryAction(request.action))) throw new Error("team_result_recovery_only");
    if (request.action === "recovery_capabilities" && !connection.teamResultRecoveryNegotiated) throw new Error("team_result_recovery_not_negotiated");
    if (request.action === "handoff_ack_recover" && !connection.teamHandoffAckRecoveryNegotiated) throw new Error("team_protocol_not_negotiated");
    if (request.action === "handoff_ack_validate" && !connection.teamHandoffAckValidationNegotiated) throw new Error("team_protocol_not_negotiated");
    if (request.action === "task_budget_recover" && !connection.teamTaskBudgetRecoveryNegotiated) throw new Error("team_protocol_not_negotiated");
    return connection.teamControls.request(request, signal);
  }

  async teamDispatch(request: TeamDispatchRequest, signal?: AbortSignal): Promise<TeamControlResponse> {
    if (!this.options.teamContextEnabled || !this.options.teamDispatchEnabled) throw new Error("team_dispatch_disabled");
    this.desiredConnected = true;
    const connection = await waitForSignal(this.ensureConnection(), signal);
    if (!connection.teamControls || !connection.teamDispatchNegotiated) throw new Error("team_protocol_not_negotiated");
    return connection.teamControls.requestDispatch(request, signal);
  }

  async fetch(path: string, init: RequestInit): Promise<Response> {
    const request = this.resolveRequest(path, init);
    this.desiredConnected = true;
    let connection = await waitForSignal(this.ensureConnection(), init.signal);
    const needsContext = request.chunkable && this.encodedFrameLength(
      connection, randomUUID(), request.method,
      ModelRequest.encode(modelRequestFields(request, request.retryMode === "resume" ? Number.MAX_SAFE_INTEGER : 0)).len,
    ) > connection.maxFrameBytes;
    const release = needsContext ? await this.acquirePreparationSlot(init.signal) : () => {};
    try {
      connection = await waitForSignal(this.ensureConnection(), init.signal);
      const prepared = await this.prepareRequest(connection, request, init.signal);
      try {
        connection = await waitForSignal(this.ensureConnection(), init.signal);
        if (init.signal?.aborted) throw init.signal.reason ?? new Error("bridge request aborted");
      } catch (error) {
        if (prepared.contextID) this.queueContextClose(prepared.contextID, prepared.contextSessionID!);
        throw error;
      }
      return prepared.singleResponse
        ? this.startSingleRequest(connection, prepared, init.signal)
        : this.startStreamingRequest(connection, prepared, init.signal);
    } finally {
      release();
    }
  }

  async startResident(): Promise<void> {
    this.desiredConnected = true;
    await this.ensureConnection();
  }

  async stopResident(): Promise<void> {
    this.clear();
  }

  hasActiveRequests(): boolean {
    return Boolean(this.connection?.teamReads?.active || this.connection?.teamControls?.active) || this.pending.size > 0 || this.controlPending.size > 0 || this.preparationQueue.length > 0 || this.preparationSlots.size > 0;
  }

  clear(): void {
    this.teamOwnerScope.invalidate();
    this.desiredConnected = false;
    this.session = null;
    this.clearReconnectTimer();
    const connection = this.connection;
    this.connection = null;
    if (connection) {
      connection.teamControls?.close(new Error("team_account_or_connection_reset"));
      connection.teamReads?.close(new Error("team_account_or_connection_reset"));
      connection.intentionalClose = true;
      this.stopConnectionTimers(connection);
      try { connection.socket.close(1000, "bridge reset"); } catch {}
    }
    for (const pending of [...this.pending.values()]) {
      this.finishPending(pending, new Error("AiOpenTool bridge was reset."));
    }
    for (const pending of [...this.controlPending.values()]) {
      this.finishControlPending(pending, new Error("AiOpenTool bridge was reset."));
    }
    for (const pending of this.preparationQueue.splice(0)) {
      if (pending.abortHandler) pending.signal?.removeEventListener("abort", pending.abortHandler);
      pending.reject(new Error("AiOpenTool bridge was reset."));
    }
    this.preparationSlots.clear();
    this.contextsToClose.clear();
    this.streamQueue = [];
    if (this.options.transportOwnership !== "external") this.transport.close();
  }

  private resolveRequest(path: string, init: RequestInit): BridgeRequest {
    const pathname = path.split(/[?#]/, 1)[0].replace(/\/+$/, "") || "/";
    const method = String(init.method ?? "GET").toUpperCase();
    const body = requestBodyBuffer(init.body);
    const commonHeader = new Headers(init.headers).get(CLIENT_HISTORY_COMMON_HEADER);
    if (commonHeader !== null && (commonHeader !== "v1" || method !== "POST" || pathname !== "/v1/responses/compact")) throw new Error("client_history_operation_invalid");
    const codexSessionID = checkpointImportSession(new Headers(init.headers));
    const clientHistoryAccept = new Headers(init.headers).get(CLIENT_HISTORY_COMMON_ACCEPT) === "v1" && !!codexSessionID ? 1 as const : undefined;
    const checkpointImports = checkpointImportIDs(new Headers(init.headers).get(CHECKPOINT_IMPORTS_HEADER));
    const contextSummaryAccept = new Headers(init.headers).get(CONTEXT_SUMMARY_ACCEPT) === CONTEXT_SUMMARY_PROTOCOL ? CONTEXT_SUMMARY_PROTOCOL : undefined;
    const single = (
      rpcMethod: number,
      requestBody = body,
      idempotencyKey: string = randomUUID(),
      retryMode: BridgeRequest["retryMode"] = "none",
      chunkable = false,
    ): BridgeRequest => ({
      method: rpcMethod,
      body: requestBody,
      idempotencyKey,
      singleResponse: true,
      retryMode,
      chunkable,
      codexSessionID,
      contextSummaryAccept,
    });
    const checkpointRoute = checkpointImportBridgeRequest(path, method, body, codexSessionID);
    if (checkpointRoute) return single(checkpointRoute.method, checkpointRoute.body, randomUUID(), "none", checkpointRoute.chunkable);
    if (method === "GET" && pathname === CONTEXT_SUMMARY_STATUS_PATH && !body.length) {
      return single(25, Buffer.from(JSON.stringify(contextSummaryStatusQuery(path))));
    }
    if (method === "GET" && /\/v1\/models$/i.test(pathname)) return single(20, Buffer.alloc(0), randomUUID(), "safe");
    const routing = routingBridgeRequest(path, method, body);
    if (routing) {
      const key = routing.rpc === 75 ? new Headers(init.headers).get("Idempotency-Key") : randomUUID();
      if (!key) throw new Error("IDEMPOTENCY_KEY_REQUIRED");
      return single(routing.rpc, routing.body, key, method === "GET" ? "safe" : "none");
    }
    if (method === "POST" && /\/v1\/responses\/compact$/i.test(pathname)) return { ...single(24, body, randomUUID(), "none", true), checkpointImports, clientHistoryAccept,
      ...(commonHeader ? { clientHistoryOperation: 1 as const, responseByteLimit: 17 << 20 } : {}) };
    if (method === "POST" && /\/v1\/chat\/completions$/i.test(pathname)) {
      return { method: 22, body, idempotencyKey: randomUUID(), singleResponse: false, retryMode: "resume", chunkable: true, codexSessionID };
    }
    if (method === "POST" && /\/v1\/responses$/i.test(pathname)) {
      let teamModelMarker = false, inlineCompaction = false, jsonResponse = false;
      try {
        const value = JSON.parse(body.toString("utf8"));
        jsonResponse = value?.stream !== true;
        teamModelMarker = value?.metadata?.aiopentool_team != null;
        inlineCompaction = value?.stream === false && Array.isArray(value.input)
          && value.input.some((item: unknown) => !!item && typeof item === "object" && (item as Record<string, unknown>).type === "compaction_trigger");
      } catch {}
      // Inline compact is a completed JSON response. Wait for the final frame
      // carrying the optional receipt; never reconnect/replay a paid compact.
      return { method: 21, body, idempotencyKey: randomUUID(), singleResponse: inlineCompaction || !!clientHistoryAccept && jsonResponse, retryMode: inlineCompaction || !!clientHistoryAccept && jsonResponse ? "none" : "resume", clientHistoryAccept,
        ...(inlineCompaction ? { responseByteLimit: 17 << 20 } : {}), chunkable: true, codexSessionID, teamModelMarker, contextSummaryAccept, checkpointImports, modelIdentityProposal: readModelIdentityProposal(init) };
    }
    if (method === "POST" && /\/v1\/images\/generations$/i.test(pathname)) {
      let teamModelMarker = false;
      try { teamModelMarker = JSON.parse(body.toString("utf8"))?.metadata?.aiopentool_team != null; } catch {}
      const queueID = (teamModelMarker ? new Headers(init.headers).get("Idempotency-Key")?.trim() : undefined)
        || new Headers(init.headers).get("X-Image-Queue-ID")?.trim() || randomUUID();
      if (!UUID_PATTERN.test(queueID)) throw new Error("AiOpenTool bridge image queue id is invalid.");
      return { ...single(30, body, queueID, "none", teamModelMarker), teamModelMarker };
    }
    if (method === "GET" && /\/v1\/image-delivery\/profile$/i.test(pathname)) {
      return single(32, Buffer.from("{}"), randomUUID(), "safe");
    }
    const queueMatch = /^\/v1\/images\/queue\/([^/]+)$/i.exec(pathname);
    if (method === "GET" && queueMatch) {
      const queueID = decodeURIComponent(queueMatch[1]);
      if (!UUID_PATTERN.test(queueID)) throw new Error("AiOpenTool bridge image queue id is invalid.");
      return single(31, Buffer.from(JSON.stringify({ queue_id: queueID })), randomUUID(), "safe");
    }
    if (method === "GET" && /\/api\/notice$/i.test(pathname)) {
      return single(40, Buffer.from("{}"), randomUUID(), "safe");
    }
    if (method === "POST" && /\/bridge\/device-reward\/claim$/i.test(pathname)) {
      return single(50);
    }
    throw new Error(`AiOpenTool bridge path is not allowed: ${method} ${pathname}`);
  }

  private async prepareModelIdentity(connection: BridgeConnection, request: BridgeRequest,
    signal?: AbortSignal | null): Promise<BridgeRequest> {
    if (request.method !== 21 || !request.modelIdentityProposal || !request.codexSessionID
      || !connection.modelIdentityNegotiated || !connection.checkpointImportNegotiated) return request;
    const projected = projectModelIdentityBody(request.body, request.modelIdentityProposal);
    if (!projected) return request;
    const scope: ServerCompatibilityBinding = { route: "aiopentool", authenticated: true,
      transportNegotiated: true, endpoint: this.options.baseURL, account: connection.session.id,
      source: "aiopentool", session: request.codexSessionID,
      authenticationGeneration: `${connection.session.id}:${connection.generation}`, requestId: request.idempotencyKey };
    const cache = connection.modelIdentityCapabilities ??= new Map();
    let read = cache.get(request.codexSessionID);
    if (!read) {
      if (cache.size >= 64) return request;
      const session = request.codexSessionID;
      read = (async () => {
        const timeout = AbortSignal.timeout(4000);
        const response = await this.startSingleRequest(connection, {
          method: 26, body: Buffer.from("{}"), codexSessionID: session, idempotencyKey: randomUUID(),
          singleResponse: true, retryMode: "none", chunkable: false, responseByteLimit: 1 << 20,
        }, timeout);
        if (response.status !== 200) { await response.body?.cancel(); throw new Error("identity_capability_unavailable"); }
        const reader = response.body?.getReader(), chunks: Uint8Array[] = []; let size = 0;
        if (reader) try {
          for (;;) { const part = await reader.read(); if (part.done) break;
            size += part.value.byteLength;
            if (size > 1 << 20) { await reader.cancel(); throw new Error("identity_capability_too_large"); }
            chunks.push(part.value);
          }
        } finally { reader.releaseLock(); }
        return JSON.parse(Buffer.concat(chunks, size).toString("utf8")) as unknown;
      })();
      cache.set(session, read);
      void read.catch(() => { if (cache.get(session) === read) cache.delete(session); });
    }
    try {
      const value = await waitForSignal(read, signal);
      signal?.throwIfAborted();
      if (this.connection !== connection || connection.closed || !connection.ready) return request;
      if (captureModelIdentityCompatibility(value, scope).decide(scope).owner !== "server") {
        if (cache.get(request.codexSessionID) === read) cache.delete(request.codexSessionID);
        return request;
      }
      return { ...request, body: projected, modelIdentityOriginalBody: request.body,
        modelIdentityPromptVersion: 1, modelIdentityConnection: connection.generation };
    } catch {
      signal?.throwIfAborted();
      return request; // Metadata failure has never sent this model request.
    }
  }

  private async prepareRequest(
    connection: BridgeConnection,
    request: BridgeRequest,
    signal?: AbortSignal | null,
  ): Promise<BridgeRequest> {
    requireCheckpointImportTransport(request.method, request.checkpointImports, connection.checkpointImportNegotiated);
    if (request.clientHistoryOperation && !connection.clientHistoryNegotiated) throw new Error("client_history_transport_unsupported");
    if (request.clientHistoryOperation || request.clientHistoryAccept) {
      if (!request.codexSessionID) throw new Error("client_history_session_missing");
      // Scope the backend capability to the exact authenticated connection
      // that will carry this operation, including after a reconnect since the
      // scheduler's advisory capability read. No model request is sent here.
      try {
        if (!connection.clientHistoryNegotiated) throw new Error("client_history_transport_unsupported");
        const response = await this.startSingleRequest(connection, {
          method: 26, body: Buffer.from("{}"), codexSessionID: request.codexSessionID, idempotencyKey: randomUUID(),
          singleResponse: true, retryMode: "none", chunkable: false, responseByteLimit: 64 << 10,
        }, signal ? AbortSignal.any([signal, AbortSignal.timeout(4000)]) : AbortSignal.timeout(4000));
        if (!response.ok || !clientHistoryCommonSupported(await response.json())
          || this.connection !== connection || connection.closed || !connection.ready) throw new Error("client_history_transport_unsupported");
        request = { ...request, clientHistoryConnection: connection.generation };
      } catch (error) {
        if (request.clientHistoryOperation) throw error;
        signal?.throwIfAborted();
        // Optional client-owned sidecar negotiation cannot stop the native lane.
        request = { ...request, clientHistoryAccept: undefined, clientHistoryConnection: undefined };
      }
    }
    request = await this.prepareModelIdentity(connection, request, signal);
    if (request.method === 32 && !connection.imageDeliveryNegotiated) {
      throw new Error("image_delivery_capability_not_negotiated");
    }
    if (request.method === 30) {
      if (request.teamModelMarker && !connection.teamContextNegotiated) throw new Error("team_protocol_not_negotiated");
      request = {
        ...request,
        // Team artifacts bind the original provider response digest. CDN
        // rewriting belongs to ordinary image delivery, not this frozen proof.
        imageDeliveryRequested: request.teamModelMarker ? false : await this.resolveImageDeliveryEnabled(connection, signal),
      };
    }
    if (!request.chunkable) return request;
    const inlinePayloadBytes = ModelRequest.encode(modelRequestFields(request, request.retryMode === "resume" ? Number.MAX_SAFE_INTEGER : 0)).len;
    const encodedFrameBytes = this.encodedFrameLength(
      connection,
      randomUUID(),
      request.method,
      inlinePayloadBytes,
    );
    if (encodedFrameBytes <= connection.maxFrameBytes) {
      this.options.onPayloadDiagnostic?.({
        mode: "inline",
        bodyBytes: request.body.length,
        encodedFrameBytes,
        maxFrameBytes: connection.maxFrameBytes,
        maxContextBytes: connection.maxContextBytes,
      });
      return request;
    }
    if (!connection.supportsChunkedRequests) {
      throw new Error(
        `bridge_context_unavailable: AiOpenTool bridge request is ${request.body.length} bytes, but the connected bridge does not support chunked requests. Deploy the bridge server update before retrying.`,
      );
    }
    if (connection.maxContextBytes > 0 && request.body.length > connection.maxContextBytes) {
      throw new Error("BRIDGE_CONTEXT_LIMIT_EXCEEDED");
    }
    const contextID = randomUUID();
    const contextSessionID = connection.session.id;
    this.options.onPayloadDiagnostic?.({
      mode: "chunked",
      bodyBytes: request.body.length,
      encodedFrameBytes,
      maxFrameBytes: connection.maxFrameBytes,
      maxContextBytes: connection.maxContextBytes,
    });

    let revision = 0;
    const uploadedDigest = createHash("sha256");
    this.uploadingContexts.add(contextID);
    try {
      for (let offset = 0; offset < request.body.length;) {
        const active = await waitForSignal(this.ensureConnection(), signal);
        if (active.session.id !== contextSessionID) throw contextSessionChangedError();
        if (!active.supportsChunkedRequests) throw new Error("bridge_context_unavailable: context upload is unavailable on the reconnected server.");
        if (active.maxContextBytes > 0 && request.body.length > active.maxContextBytes) throw new Error("BRIDGE_CONTEXT_LIMIT_EXCEEDED");
        const maximumChunkBytes = this.contextChunkBytes(active, contextID, revision, request.body.length - offset);
        const content = request.body.subarray(
          offset,
          Math.min(request.body.length, offset + maximumChunkBytes),
        );
        const state = await this.appendContextChunk(
          active,
          contextID,
          revision,
          content,
          offset === 0,
          signal,
        );
        const nextRevision = Number(state.revision ?? 0);
        const returnedContextID = String(state.conversationId ?? state.conversation_id ?? "");
        if (returnedContextID !== contextID || nextRevision !== revision + 1) {
          throw new Error("bridge_context_revision_invalid: AiOpenTool bridge context upload returned an invalid revision.");
        }
        uploadedDigest.update(content);
        const acknowledgedDigest = Buffer.from((state.contentSha256 ?? state.content_sha256 ?? []) as Uint8Array);
        if (!acknowledgedDigest.equals(uploadedDigest.copy().digest())) {
          throw new Error("bridge_context_digest_mismatch: AiOpenTool bridge context upload returned an invalid content digest.");
        }
        revision = nextRevision;
        offset += content.length;
      }
    } catch (error) {
      this.queueContextClose(contextID, contextSessionID);
      throw error;
    } finally {
      this.uploadingContexts.delete(contextID);
    }
    return {
      ...request,
      body: Buffer.alloc(0),
      contextID,
      contextSessionID,
      contextRevision: revision,
    };
  }

  private async resolveImageDeliveryEnabled(
    connection: BridgeConnection,
    signal?: AbortSignal | null,
  ): Promise<boolean> {
    if (!connection.imageDeliveryNegotiated) return false;
    if (connection.imageDeliveryState === "enabled") return true;
    if (connection.imageDeliveryState === "disabled") return false;
    if (!connection.imageDeliveryProbe) {
      const profileRequest = this.resolveRequest("/v1/image-delivery/profile", { method: "GET" });
      const probe = this.startSingleRequest(
        connection,
        profileRequest,
        AbortSignal.timeout(BRIDGE_CONNECT_TIMEOUT_MS),
      ).then(async (response) => {
        if (!response.ok) return true;
        try {
          const profile = await response.json() as Record<string, unknown>;
          return profile.enabled !== false;
        } catch {
          return true;
        }
      }, () => true).then((enabled) => {
        connection.imageDeliveryState = enabled ? "enabled" : "disabled";
        return enabled;
      }).finally(() => {
        if (connection.imageDeliveryProbe === probe) connection.imageDeliveryProbe = undefined;
      });
      connection.imageDeliveryProbe = probe;
    }
    return waitForSignal(connection.imageDeliveryProbe, signal);
  }

  private appendContextChunk(
    connection: BridgeConnection,
    contextID: string,
    expectedRevision: number,
    content: Buffer,
    replace: boolean,
    signal?: AbortSignal | null,
  ): Promise<Record<string, unknown>> {
    const payload = Buffer.from(ContextAppend.encode({
      conversationId: contextID,
      expectedRevision,
      content,
      contentSha256: createHash("sha256").update(content).digest(),
      idempotencyKey: randomUUID(),
      replace,
    }).finish());
    return this.startControlRequest(connection, 11, payload, signal);
  }

  private encodedFrameLength(
    connection: BridgeConnection,
    requestID: string,
    method: number,
    payload: Uint8Array | number,
  ): number {
    return this.encodedFrameLengthForPayloadBytes(connection, requestID, method, typeof payload === "number" ? payload : payload.length);
  }

  private encodedFrameLengthForPayloadBytes(
    connection: BridgeConnection, requestID: string, method: number, payloadBytes: number,
  ): number {
    // Use the actual protobuf encoder for all metadata and reserve the largest
    // safe sequence/ack/timestamp representation. Queuing and concurrent streams
    // may advance them between preparation and send. AEAD adds exactly 16 bytes.
    const emptyFrameBytes = Frame.encode({
      protocolVersion: 2, sessionId: connection.session.id, connectionId: connection.connectionID,
      requestId: requestID, method, sequence: Number.MAX_SAFE_INTEGER,
      ackSequence: Number.MAX_SAFE_INTEGER, timestampMs: Number.MAX_SAFE_INTEGER,
      nonce: Buffer.alloc(12), ciphertext: Buffer.alloc(16), signature: Buffer.alloc(32), final: true,
    }).len;
    return emptyFrameBytes + payloadBytes + unsignedVarintBytes(payloadBytes + 16) - 1;
  }

  private contextChunkBytes(connection: BridgeConnection, contextID: string, revision: number, remaining: number): number {
    const emptyPayloadBytes = ContextAppend.encode({
      conversationId: contextID, expectedRevision: revision, content: Buffer.alloc(0),
      contentSha256: Buffer.alloc(32), idempotencyKey: randomUUID(), replace: revision === 0,
    }).len;
    let lower = 0, upper = Math.min(remaining, connection.maxFrameBytes);
    const requestID = randomUUID();
    while (lower < upper) {
      const candidate = Math.ceil((lower + upper) / 2);
      const payloadBytes = emptyPayloadBytes + candidate + unsignedVarintBytes(candidate) - 1;
      if (this.encodedFrameLengthForPayloadBytes(connection, requestID, 11, payloadBytes) <= connection.maxFrameBytes) lower = candidate;
      else upper = candidate - 1;
    }
    if (lower === 0) throw new BridgeFrameLimitError("bridge_frame_limit_exceeded: AiOpenTool bridge frame limit cannot fit a context chunk.");
    return lower;
  }

  private async ensureConnection(): Promise<BridgeConnection> {
    const active = this.connection;
    if (active?.ready && !active.closed && active.socket.readyState === WebSocket.OPEN) return active;
    if (this.connectPromise) return this.connectPromise;
    this.clearReconnectTimer();
    const promise = this.openConnection();
    this.connectPromise = promise;
    try {
      return await promise;
    } finally {
      if (this.connectPromise === promise) this.connectPromise = null;
      if (this.desiredConnected && !this.connection?.ready) this.scheduleReconnect();
    }
  }

  private async openConnection(): Promise<BridgeConnection> {
    const signal = AbortSignal.timeout(BRIDGE_CONNECT_TIMEOUT_MS);
    const session = await this.connectionPhase("session", () => this.ensureSession(signal));
    const ticket = await this.connectionPhase("ticket", () => this.createTicket(session, signal));
    if (!this.desiredConnected) throw new Error("AiOpenTool bridge connection is no longer required.");
    const wsURL = new URL("/bridge/v2/ws", this.options.baseURL);
    wsURL.protocol = wsURL.protocol === "https:" ? "wss:" : "ws:";
    wsURL.searchParams.set("t", ticket);
    if (typeof WebSocket !== "function") throw new Error("This Codex runtime does not provide WebSocket support.");
    const socket = this.transport.createWebSocket(wsURL);
    const websocketStartedAt = Date.now();
    this.options.onConnectionDiagnostic?.({ phase: "websocket", status: "started" });
    this.options.onWebSocketCreated?.();
    socket.binaryType = "arraybuffer";
    let resolveReady!: (connection: BridgeConnection) => void;
    let rejectReady!: (error: unknown) => void;
    const readyPromise = new Promise<BridgeConnection>((resolve, reject) => {
      resolveReady = resolve;
      rejectReady = reject;
    });
    const connection: BridgeConnection = {
      session,
      socket,
      generation: ++this.generation,
      connectionID: "",
      clientSequence: 0,
      serverSequence: 0,
      helloRequestID: randomUUID(),
      ready: false,
      closed: false,
      intentionalClose: false,
      heartbeatSeconds: 60,
      maxConcurrentStreams: DEFAULT_BRIDGE_MAX_CONCURRENT_STREAMS,
      maxFrameBytes: DEFAULT_BRIDGE_MAX_FRAME_BYTES,
      maxContextBytes: DEFAULT_BRIDGE_MAX_CONTEXT_BYTES,
      supportsChunkedRequests: false,
      imageDeliveryNegotiated: false,
        checkpointImportNegotiated: false,
        modelIdentityNegotiated: false,
      imageDeliveryState: "unknown",
      heartbeatRequests: new Map(),
      resolveReady,
      rejectReady,
    };
    this.connection = connection;
    socket.onopen = () => {
      this.options.onConnectionDiagnostic?.({
        phase: "websocket",
        status: "ok",
        elapsedMs: Date.now() - websocketStartedAt,
      });
      const helloStartedAt = Date.now();
      this.options.onConnectionDiagnostic?.({ phase: "hello", status: "started" });
      try {
        this.sendFrame(
          connection,
          connection.helloRequestID,
          1,
          Hello.encode({
            clientVersion: this.options.clientVersion,
            platform: this.options.platform,
            deviceId: this.options.deviceID,
            capabilities: [TEAM_PROJECT_METADATA_PROTOCOL, ...(this.options.teamResultRecoveryEnabled ? [TEAM_RESULT_RECOVERY_PROTOCOL] : []), IMAGE_DELIVERY_CAPABILITY, CHECKPOINT_IMPORT_TRANSPORT_CAPABILITY, CLIENT_HISTORY_COMMON_CAPABILITY, MODEL_IDENTITY_TRANSPORT, ...(this.options.teamContextEnabled ? [TEAM_CONTEXT_PROTOCOL, TEAM_READ_PROTOCOL, TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL, TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL, TEAM_TASK_BUDGET_RECOVERY_PROTOCOL, ...(this.options.teamDispatchEnabled ? [TEAM_DISPATCH_PROTOCOL] : [])] : [])],
          }).finish(),
          true,
        );
        (connection as BridgeConnection & { helloStartedAt?: number }).helloStartedAt = helloStartedAt;
      } catch (error) {
        this.closeBrokenConnection(connection, error);
      }
    };
    socket.onmessage = (event) => this.handleSocketMessage(connection, event.data);
    socket.onerror = () => {
      if (!connection.closed) this.closeBrokenConnection(connection, new Error("bridge websocket failed"));
    };
    socket.onclose = (event) => this.handleSocketClose(connection, event.code);
    return waitForSignal(readyPromise, signal).catch((error) => {
      this.closeBrokenConnection(connection, error);
      throw error;
    });
  }

  private handleSocketMessage(connection: BridgeConnection, data: unknown): void {
    if (connection.closed || this.connection !== connection) return;
    try {
      const bytes = websocketMessageBytes(data);
      const frame = Frame.toObject(Frame.decode(bytes), { bytes: Buffer, longs: Number }) as Record<string, unknown>;
      const sequence = Number(frame.sequence);
      if (sequence !== connection.serverSequence + 1) throw new Error("bridge server sequence mismatch");
      if (String(frame.sessionId ?? frame.session_id ?? "") !== connection.session.id) {
        throw new Error("bridge server session mismatch");
      }
      const plain = openFrame(connection.session, frame, "s2c", connection.session.keys.wsS2C);
      connection.serverSequence = sequence;
      const method = Number(frame.method);
      const requestID = String(frame.requestId ?? frame.request_id ?? "");
      if (!connection.ready) {
        if (method !== 1 || requestID !== connection.helloRequestID) throw new Error("bridge hello mismatch");
        const hello = ServerHello.toObject(ServerHello.decode(plain), { longs: Number }) as Record<string, unknown>;
        connection.connectionID = String(hello.connectionId ?? hello.connection_id ?? "");
        if (!connection.connectionID) throw new Error("bridge connection id missing");
        connection.heartbeatSeconds = Math.max(10, Number(hello.heartbeatSeconds ?? hello.heartbeat_seconds ?? 60) || 60);
        connection.maxConcurrentStreams = positiveSafeInteger(
          Number(hello.maxConcurrentStreams ?? hello.max_concurrent_streams ?? 0),
          DEFAULT_BRIDGE_MAX_CONCURRENT_STREAMS,
        );
        const advertisedMaxFrameBytes = Number(hello.maxFrameBytes ?? hello.max_frame_bytes ?? 0);
        const advertisedMaxContextBytes = Number(hello.maxContextBytes ?? hello.max_context_bytes ?? 0);
        const capabilities = Array.isArray(hello.capabilities)
          ? hello.capabilities.map(String)
          : [];
        connection.imageDeliveryNegotiated = capabilities.includes(IMAGE_DELIVERY_CAPABILITY);
        connection.checkpointImportNegotiated = capabilities.includes(CHECKPOINT_IMPORT_TRANSPORT_CAPABILITY);
        connection.clientHistoryNegotiated = capabilities.includes(CLIENT_HISTORY_COMMON_CAPABILITY);
        connection.modelIdentityNegotiated = capabilities.includes(MODEL_IDENTITY_TRANSPORT);
        if (this.options.teamContextEnabled && capabilities.includes(TEAM_READ_PROTOCOL)) {
          connection.teamReads = new TeamReadMultiplexer((id, method, payload) => this.sendFrame(connection, id, method, payload));
        }
        connection.teamContextNegotiated = Boolean(this.options.teamContextEnabled && capabilities.includes(TEAM_CONTEXT_PROTOCOL));
        connection.teamResultRecoveryNegotiated = Boolean(this.options.teamResultRecoveryEnabled && capabilities.includes(TEAM_RESULT_RECOVERY_PROTOCOL));
        connection.teamProjectMetadataNegotiated = capabilities.includes(TEAM_PROJECT_METADATA_PROTOCOL);
        if (connection.teamContextNegotiated || connection.teamResultRecoveryNegotiated || connection.teamProjectMetadataNegotiated) {
          connection.teamControls = new TeamControlMultiplexer((id, method, payload) => this.sendFrame(connection, id, method, payload));
          connection.teamDispatchNegotiated = Boolean(connection.teamContextNegotiated && this.options.teamDispatchEnabled && capabilities.includes(TEAM_DISPATCH_PROTOCOL));
          connection.teamHandoffAckRecoveryNegotiated = capabilities.includes(TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL);
          connection.teamHandoffAckValidationNegotiated = capabilities.includes(TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL);
          connection.teamTaskBudgetRecoveryNegotiated = capabilities.includes(TEAM_TASK_BUDGET_RECOVERY_PROTOCOL);
        }
        connection.supportsChunkedRequests = advertisedMaxFrameBytes > 0;
        connection.maxFrameBytes = positiveSafeInteger(advertisedMaxFrameBytes, DEFAULT_BRIDGE_MAX_FRAME_BYTES);
        connection.maxContextBytes = advertisedMaxContextBytes > 0
          ? positiveSafeInteger(advertisedMaxContextBytes, DEFAULT_BRIDGE_MAX_CONTEXT_BYTES)
          : DEFAULT_BRIDGE_MAX_CONTEXT_BYTES;
        connection.ready = true;
        const helloStartedAt = (connection as BridgeConnection & { helloStartedAt?: number }).helloStartedAt;
        this.options.onConnectionDiagnostic?.({
          phase: "hello",
          status: "ok",
          ...(helloStartedAt ? { elapsedMs: Date.now() - helloStartedAt } : {}),
          maxConcurrentStreams: connection.maxConcurrentStreams,
          maxFrameBytes: connection.maxFrameBytes,
          maxContextBytes: connection.maxContextBytes,
          supportsChunkedRequests: connection.supportsChunkedRequests,
        });
        this.reconnectAttempt = 0;
        this.startConnectionTimers(connection);
        connection.resolveReady(connection);
        this.flushContextClosures(connection);
        this.resendPendingRequests(connection);
        return;
      }
      if (String(frame.connectionId ?? frame.connection_id ?? "") !== connection.connectionID) {
        throw new Error("bridge connection identity mismatch");
      }
      if (method === 3 && connection.heartbeatRequests.delete(requestID)) return;
      if (method === 80 || method === 81) {
        const event = StreamEvent.toObject(StreamEvent.decode(plain), { bytes: Buffer }) as Record<string, unknown>;
        connection.teamReads?.accept({ requestId: requestID, method, eventType: String(event.eventType ?? ""), upstreamStatus: Number(event.upstreamStatus), data: event.data as Uint8Array, final: frame.final === true });
        return;
      }
      if (method === 82 || method === 83 || method === 84 || method === 85) {
        const event = StreamEvent.toObject(StreamEvent.decode(plain), { bytes: Buffer }) as Record<string, unknown>;
        connection.teamControls?.accept(requestID, method, event, frame.final === true);
        return;
      }
      const control = this.controlPending.get(requestID);
      if (control) {
        if (control.connectionGeneration !== connection.generation || control.sessionID !== connection.session.id) return;
        if (method !== 12 || frame.final !== true) {
          if (method === control.method && frame.final === true) {
            const item = StreamEvent.toObject(StreamEvent.decode(plain)) as Record<string, unknown>;
            const errorCode = String(item.errorCode ?? item.error_code ?? "");
            if (errorCode) {
              this.finishControlPending(control, new Error(errorCode));
              return;
            }
          }
          this.finishControlPending(control, new Error("bridge_context_response_invalid: AiOpenTool bridge context upload returned an invalid response."));
          return;
        }
        const state = ContextState.toObject(ContextState.decode(plain), { bytes: Buffer, longs: Number }) as Record<string, unknown>;
        this.finishControlPending(control, undefined, state);
        return;
      }
      const pending = this.pending.get(requestID);
      if (!pending || pending.settled || pending.connectionGeneration !== connection.generation) return;
      const item = StreamEvent.toObject(StreamEvent.decode(plain), { bytes: Buffer, longs: Number }) as Record<string, unknown>;
      const eventIndex = Number(item.eventIndex ?? item.event_index ?? 0);
      if (item.clientHistory) {
        const raw = item.clientHistory as Record<string, unknown>;
        const receipt = clientHistoryReceipt({ ...raw, operation: raw.operation ?? 0, baseSha256: raw.baseSha256 ?? "" });
        if (pending.clientHistoryReceiptInvalid || !connection.clientHistoryNegotiated || !receipt || (pending.clientHistoryReceipt && JSON.stringify(pending.clientHistoryReceipt) !== JSON.stringify(receipt))) {
          if (pending.request.clientHistoryOperation) {
            this.finishPending(pending, new Error("client_history_receipt_invalid")); return;
          }
          // Optional bookkeeping must never reject a valid native response.
          pending.clientHistoryReceipt = undefined;
          pending.clientHistoryReceiptInvalid = true;
        } else {
          pending.clientHistoryReceipt = receipt;
        }
      }
      const summary = contextSummaryReceipt(new Headers({
        "X-AiOpenTool-Context-Summary": String(item.contextSummaryProtocol ?? ""),
        "X-AiOpenTool-Summary-Job": String(item.contextSummaryJobId ?? ""),
        "X-AiOpenTool-Summary-State": String(item.contextSummaryState ?? ""),
      }));
      if (summary) {
        if (pending.contextSummaryReceipt?.jobId && summary.jobId && pending.contextSummaryReceipt.jobId !== summary.jobId) {
          this.finishPending(pending, new ContextSummaryPreservedError(pending.contextSummaryReceipt)); return;
        }
        pending.contextSummaryReceipt = summary;
      }
      const teamStep = String(item.teamModelStepId ?? item.team_model_step_id ?? "");
      if (teamStep && (!pending.teamModel || (pending.receivedEventCount ?? 0) !== 0 || !/^[a-f0-9]{32}$/.test(teamStep))) {
        this.finishPending(pending, new Error("team_model_step_invalid")); return;
      }
      pending.receivedEventCount = (pending.receivedEventCount ?? 0) + 1;
      if (teamStep) pending.teamModelStepId = teamStep;
      if (eventIndex > pending.lastEventIndex) pending.lastEventIndex = eventIndex;
      const errorCode = String(item.errorCode ?? item.error_code ?? "");
      if (errorCode && !pending.contextSummaryReceipt) {
        this.finishPending(pending, new Error(errorCode));
        return;
      }
      const status = Number(item.upstreamStatus ?? item.upstream_status ?? (errorCode ? 503 : 200)) || 200;
      pending.upstreamStatus = status;
      pending.resolveStreamHeaders?.(teamStep);
      pending.resolveStreamHeaders = undefined;
      pending.rejectStreamHeaders = undefined;
      if (item.imageDelivery ?? item.image_delivery) {
        const selection = normalizeImageDeliverySelection(item.imageDelivery ?? item.image_delivery);
        if (!selection || (pending.imageDeliverySelection && !sameImageDeliverySelection(
          pending.imageDeliverySelection,
          selection,
        ))) {
          this.finishPending(pending, new Error("image_delivery_protocol_mismatch"));
          return;
        }
        pending.imageDeliverySelection = selection;
      }
      const chunk = Buffer.from(item.data as Uint8Array ?? (errorCode ? Buffer.from(JSON.stringify({ error: { code: errorCode } })) : []));
      if (chunk.length > 0) {
        if (pending.request.responseByteLimit !== undefined) {
          pending.responseBytes = (pending.responseBytes ?? 0) + chunk.length;
          if (pending.responseBytes > pending.request.responseByteLimit) {
            this.finishPending(pending, new Error(pending.request.clientHistoryOperation || pending.request.method === 21
              ? "client_history_response_too_large" : "identity_capability_too_large"));
            return;
          }
        }
        if (pending.request.singleResponse) pending.chunks.push(chunk);
        else pending.streamController?.enqueue(new Uint8Array(chunk));
      }
      if (frame.final === true || errorCode) this.finishPending(pending);
    } catch (error) {
      this.closeBrokenConnection(connection, error);
    }
  }

  private startControlRequest(
    connection: BridgeConnection,
    method: number,
    payload: Buffer,
    signal?: AbortSignal | null,
  ): Promise<Record<string, unknown>> {
    return new Promise<Record<string, unknown>>((resolve, reject) => {
      const pending: PendingControlRequest = {
        requestID: randomUUID(),
        method,
        payload,
        signal,
        resolve,
        reject,
        settled: false,
        sent: false,
        retryCount: 0,
        connectionGeneration: 0,
        sessionID: connection.session.id,
      };
      this.controlPending.set(pending.requestID, pending);
      pending.timeout = setTimeout(() => {
        this.finishControlPending(pending, new Error("bridge_context_ack_timeout: AiOpenTool bridge context upload acknowledgement timed out."));
      }, BRIDGE_CONNECT_TIMEOUT_MS);
      this.attachControlAbort(pending);
      if (pending.settled) return;
      try {
        this.sendControlRequest(connection, pending);
      } catch (error) {
        this.finishControlPending(pending, error);
      }
    });
  }

  private attachControlAbort(pending: PendingControlRequest): void {
    if (!pending.signal) return;
    const abort = () => {
      if (!pending.settled) {
        this.finishControlPending(
          pending,
          pending.signal?.reason ?? new Error("bridge request aborted"),
        );
      }
    };
    pending.abortHandler = abort;
    if (pending.signal.aborted) abort();
    else pending.signal.addEventListener("abort", abort, { once: true });
  }

  private sendControlRequest(connection: BridgeConnection, pending: PendingControlRequest): void {
    if (pending.settled) return;
    if (pending.sessionID !== connection.session.id) throw contextSessionChangedError();
    this.sendFrame(connection, pending.requestID, pending.method, pending.payload);
    pending.sent = true;
    pending.connectionGeneration = connection.generation;
  }

  private finishControlPending(
    pending: PendingControlRequest,
    error?: unknown,
    state?: Record<string, unknown>,
  ): void {
    if (pending.settled) return;
    pending.settled = true;
    if (pending.timeout) clearTimeout(pending.timeout);
    this.controlPending.delete(pending.requestID);
    if (pending.signal && pending.abortHandler) {
      pending.signal.removeEventListener("abort", pending.abortHandler);
    }
    if (error !== undefined) pending.reject(error);
    else pending.resolve(state ?? {});
  }

  private startSingleRequest(
    connection: BridgeConnection,
    request: BridgeRequest,
    signal?: AbortSignal | null,
  ): Promise<Response> {
    return new Promise<Response>((resolve, reject) => {
      const pending = this.createPendingRequest(request, signal);
      pending.resolveSingle = resolve;
      pending.rejectSingle = reject;
      pending.teamModel = Boolean(connection.teamContextNegotiated && request.teamModelMarker);
      this.pending.set(pending.requestID, pending);
      this.attachAbort(pending);
      try {
        this.schedulePendingRequest(connection, pending);
      } catch (error) {
        this.finishPending(pending, error);
      }
    });
  }

  private startStreamingRequest(
    connection: BridgeConnection,
    request: BridgeRequest,
    signal?: AbortSignal | null,
  ): Response | Promise<Response> {
    let streamController!: ReadableStreamDefaultController<Uint8Array>;
    const stream = new ReadableStream<Uint8Array>({
      start(controller) { streamController = controller; },
    });
    const pending = this.createPendingRequest(request, signal);
    pending.streamController = streamController;
    if (request.clientHistoryAccept) pending.clientHistoryNonce = randomBytes(16).toString("hex");
    pending.teamModel = Boolean(connection.teamContextNegotiated && request.teamModelMarker);
    const headers = { "Content-Type": "text/event-stream; charset=utf-8", "Cache-Control": "no-cache",
      ...(pending.clientHistoryNonce ? { [CLIENT_HISTORY_STREAM_NONCE]: pending.clientHistoryNonce } : {}) };
    const response = pending.teamModel || request.contextSummaryAccept ? new Promise<Response>((resolve, reject) => {
      pending.resolveStreamHeaders = stepId => resolve(new Response(stream, { status: pending.upstreamStatus,
        headers: { ...headers, ...contextSummaryReceiptHeaders(pending.contextSummaryReceipt), ...clientHistoryReceiptHeaders(pending.clientHistoryReceipt), ...(stepId ? { "X-AiOpenTool-Team-Step-Id": stepId } : {}) } }));
      pending.rejectStreamHeaders = reject;
    }) : new Response(stream, { status: 200, headers });
    this.pending.set(pending.requestID, pending);
    this.attachAbort(pending);
    try {
      this.schedulePendingRequest(connection, pending);
    } catch (error) {
      this.finishPending(pending, error);
    }
    return response;
  }

  private createPendingRequest(request: BridgeRequest, signal?: AbortSignal | null): PendingRequest {
    return {
      requestID: randomUUID(),
      request,
      signal,
      chunks: [],
      upstreamStatus: 200,
      settled: false,
      sent: false,
      everSent: false,
      streamQueued: false,
      retryAsResume: false,
      retryCount: 0,
      lastEventIndex: 0,
      connectionGeneration: 0,
      imageDeliverySelection: null,
    };
  }

  private attachAbort(pending: PendingRequest): void {
    if (!pending.signal) return;
    const abort = () => {
      if (pending.settled) return;
      const connection = this.connection;
      if (pending.sent && connection?.ready && connection.socket.readyState === WebSocket.OPEN) {
        try {
          this.sendFrame(
            connection,
            randomUUID(),
            23,
            root.lookupType("bridge.v2.CancelRequest").encode({ targetRequestId: pending.requestID }).finish(),
          );
        } catch {}
      }
      this.finishPending(pending, pending.signal?.reason ?? new Error("bridge request aborted"));
    };
    pending.abortHandler = abort;
    if (pending.signal.aborted) abort();
    else pending.signal.addEventListener("abort", abort, { once: true });
  }

  private sendPendingRequest(connection: BridgeConnection, pending: PendingRequest, resume: boolean): void {
    if (pending.settled) return;
    if (!resume && pending.request.modelIdentityPromptVersion
      && (pending.request.modelIdentityConnection !== connection.generation || !connection.modelIdentityNegotiated)) {
      if (pending.request.contextID) throw contextSessionChangedError();
      pending.request = { ...pending.request, body: pending.request.modelIdentityOriginalBody!,
        modelIdentityPromptVersion: undefined, modelIdentityConnection: undefined };
    }
    requireCheckpointImportTransport(pending.request.method, pending.request.checkpointImports, connection.checkpointImportNegotiated);
    if (pending.request.clientHistoryOperation && !connection.clientHistoryNegotiated) throw new Error("client_history_transport_unsupported");
    if (pending.request.clientHistoryOperation && pending.request.clientHistoryConnection !== connection.generation) throw new Error("client_history_connection_changed");
    if (!resume && pending.request.clientHistoryAccept && (!connection.clientHistoryNegotiated
      || pending.request.clientHistoryConnection !== connection.generation)) {
      pending.request = { ...pending.request, clientHistoryAccept: undefined };
    }
    if (pending.request.contextID && pending.request.contextSessionID !== connection.session.id) throw contextSessionChangedError();
    if ((pending.request.imageDeliveryRequested || pending.request.method === 32) && !connection.imageDeliveryNegotiated) {
      throw new Error("image_delivery_capability_not_negotiated");
    }
    const payload = encodeModelRequest(pending.request, resume ? Math.max(1, pending.lastEventIndex + 1) : 0);
    this.sendFrame(connection, pending.requestID, pending.request.method, payload);
    pending.sent = true;
    pending.everSent = true;
    pending.streamQueued = false;
    pending.retryAsResume = false;
    pending.connectionGeneration = connection.generation;
  }

  private schedulePendingRequest(connection: BridgeConnection, pending: PendingRequest): void {
    if (!usesConcurrentStreamSlot(pending.request.method)) {
      this.sendPendingRequest(connection, pending, pending.retryAsResume);
      return;
    }
    if (!pending.streamQueued) {
      if (this.streamQueue.length >= MAX_BRIDGE_QUEUED_STREAMS) {
        throw new Error("AiOpenTool bridge request queue is full. Please wait for an active request to finish.");
      }
      pending.streamQueued = true;
      this.streamQueue.push(pending.requestID);
    }
    this.drainStreamQueue();
  }

  private activeConcurrentStreams(connection: BridgeConnection): number {
    let active = this.preparationSlots.size;
    for (const pending of this.pending.values()) {
      if (
        !pending.settled &&
        pending.sent &&
        pending.connectionGeneration === connection.generation &&
        usesConcurrentStreamSlot(pending.request.method)
      ) {
        active += 1;
      }
    }
    return active;
  }

  private drainStreamQueue(): void {
    if (this.drainingStreamQueue) return;
    const connection = this.connection;
    if (!connection?.ready || connection.closed || connection.socket.readyState !== WebSocket.OPEN) return;
    this.drainingStreamQueue = true;
    try {
      while (this.activeConcurrentStreams(connection) < connection.maxConcurrentStreams) {
        const requestID = this.streamQueue.shift();
        if (!requestID) break;
        const pending = this.pending.get(requestID);
        if (!pending || pending.settled) continue;
        pending.streamQueued = false;
        if (pending.signal?.aborted) {
          this.finishPending(pending, pending.signal.reason ?? new Error("bridge request aborted"));
          continue;
        }
        if (pending.everSent) {
          if (pending.retryCount >= BRIDGE_REQUEST_RECONNECT_LIMIT) {
            this.finishPending(pending, new Error("AiOpenTool bridge reconnect limit reached."));
            continue;
          }
          pending.retryCount += 1;
        }
        try {
          this.sendPendingRequest(connection, pending, pending.retryAsResume);
        } catch (error) {
          if (error instanceof BridgeFrameLimitError || error instanceof BridgeContextSessionError) {
            this.finishPending(pending, error);
            continue;
          }
          pending.sent = false;
          pending.connectionGeneration = 0;
          pending.streamQueued = true;
          this.streamQueue.unshift(pending.requestID);
          this.closeBrokenConnection(connection, error);
          break;
        }
      }
    } finally {
      this.drainingStreamQueue = false;
      this.drainPreparationQueue();
    }
  }

  private acquirePreparationSlot(signal?: AbortSignal | null): Promise<() => void> {
    if (signal?.aborted) return Promise.reject(signal.reason ?? new Error("bridge request aborted"));
    if (this.preparationQueue.length + this.streamQueue.length >= MAX_BRIDGE_QUEUED_STREAMS) {
      return Promise.reject(new Error("AiOpenTool bridge request queue is full. Please wait for an active request to finish."));
    }
    return new Promise((resolve, reject) => {
      const pending: PendingPreparation = { resolve, reject, signal };
      pending.abortHandler = () => {
        this.preparationQueue = this.preparationQueue.filter((item) => item !== pending);
        signal?.removeEventListener("abort", pending.abortHandler!);
        reject(signal?.reason ?? new Error("bridge request aborted"));
      };
      signal?.addEventListener("abort", pending.abortHandler, { once: true });
      this.preparationQueue.push(pending);
      this.drainPreparationQueue();
    });
  }

  private drainPreparationQueue(): void {
    const connection = this.connection;
    if (!connection?.ready || connection.closed) return;
    while (this.activeConcurrentStreams(connection) < connection.maxConcurrentStreams) {
      const pending = this.preparationQueue.shift();
      if (!pending) return;
      if (pending.abortHandler) pending.signal?.removeEventListener("abort", pending.abortHandler);
      if (pending.signal?.aborted) {
        pending.reject(pending.signal.reason ?? new Error("bridge request aborted"));
        continue;
      }
      const slot = Symbol();
      this.preparationSlots.add(slot);
      pending.resolve(() => {
        if (this.preparationSlots.delete(slot)) this.drainStreamQueue();
      });
    }
  }

  private sendFrame(
    connection: BridgeConnection,
    requestID: string,
    method: number,
    payload: Uint8Array,
    hello = false,
  ): void {
    if (connection.closed || connection.socket.readyState !== WebSocket.OPEN) {
      throw new Error("AiOpenTool bridge connection is not open.");
    }
    const sequence = connection.clientSequence + 1;
    const frame = sealFrame(
      connection.session,
      hello ? "" : connection.connectionID,
      requestID,
      method,
      sequence,
      Buffer.from(payload),
      "c2s",
      connection.session.keys.wsC2S,
      connection.serverSequence,
    );
    const encoded = Frame.encode(frame).finish();
    const dedicatedTeamFrame = method === 82 && Boolean(connection.teamControls) && payload.byteLength <= TEAM_CONTROL_PAYLOAD_LIMIT;
    if (!hello && !dedicatedTeamFrame && encoded.length > connection.maxFrameBytes) {
      throw new BridgeFrameLimitError(
        `bridge_frame_limit_exceeded: AiOpenTool bridge encoded message is ${encoded.length} bytes and exceeds the ${connection.maxFrameBytes}-byte frame limit.`,
      );
    }
    const pending = this.pending.get(requestID);
    if (method === 20 && pending && this.options.onModelListDiagnostic) {
      pending.modelListTrace = beginModelListTrace(this.options.onModelListDiagnostic,
        "bridge-websocket-model-list", connection.socket.url, { method: "MODEL_LIST" });
    }
    connection.socket.send(encoded);
    connection.clientSequence = sequence;
  }

  private finishPending(pending: PendingRequest, error?: unknown): void {
    if (pending.settled) return;
    if (
      error === undefined &&
      pending.request.singleResponse &&
      pending.request.imageDeliveryRequested &&
      pending.upstreamStatus >= 200 &&
      pending.upstreamStatus < 300 &&
      pending.upstreamStatus !== 202
    ) {
      try {
        if (!pending.imageDeliverySelection) throw new Error("image_delivery_protocol_mismatch");
        const value = JSON.parse(Buffer.concat(pending.chunks).toString("utf8")) as unknown;
        validateImageDeliveryResponse(value, pending.imageDeliverySelection);
      } catch (validationError) {
        error = validationError instanceof Error
          ? validationError
          : new Error("image_delivery_protocol_mismatch");
      }
    }
    pending.settled = true;
    this.pending.delete(pending.requestID);
    if (pending.streamQueued) {
      this.streamQueue = this.streamQueue.filter((requestID) => requestID !== pending.requestID);
      pending.streamQueued = false;
    }
    if (pending.signal && pending.abortHandler) {
      pending.signal.removeEventListener("abort", pending.abortHandler);
    }
    if (pending.request.contextID) this.queueContextClose(pending.request.contextID, pending.request.contextSessionID!);
    if (error !== undefined) {
      if (pending.contextSummaryReceipt) error = new ContextSummaryPreservedError(pending.contextSummaryReceipt);
      pending.rejectStreamHeaders?.(error);
      pending.modelListTrace?.failed();
      if (pending.request.singleResponse) pending.rejectSingle?.(error);
      else pending.streamController?.error(error);
      this.drainStreamQueue();
      return;
    }
    if (pending.request.singleResponse) {
      pending.modelListTrace?.raw(pending.upstreamStatus, Buffer.concat(pending.chunks).toString("utf8"));
      pending.resolveSingle?.(new Response(new Uint8Array(Buffer.concat(pending.chunks)), {
        status: pending.upstreamStatus,
        headers: { "Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store",
          ...contextSummaryReceiptHeaders(pending.contextSummaryReceipt),
          ...clientHistoryReceiptHeaders(pending.clientHistoryReceipt),
          ...(pending.teamModelStepId ? { "X-AiOpenTool-Team-Step-Id": pending.teamModelStepId } : {}) },
      }));
    } else {
      pending.resolveStreamHeaders?.("");
      if (pending.clientHistoryNonce && !pending.clientHistoryReceiptInvalid && pending.clientHistoryReceipt?.operation === 0
        && pending.upstreamStatus === 200) {
        pending.streamController?.enqueue(clientHistoryReceiptComment(pending.clientHistoryNonce, pending.clientHistoryReceipt));
      }
      pending.streamController?.close();
    }
    this.drainStreamQueue();
  }

  private handleSocketClose(connection: BridgeConnection, code: number): void {
    if (connection.closed) return;
    connection.closed = true;
    connection.teamControls?.close(bridgeWebSocketCloseError(code));
    connection.teamReads?.close(bridgeWebSocketCloseError(code));
    this.stopConnectionTimers(connection);
    if (!connection.ready) connection.rejectReady(new Error(`bridge websocket closed ${code}`));
    if (this.connection === connection) this.connection = null;
    const closeError = bridgeWebSocketCloseError(code);
    for (const pending of [...this.controlPending.values()]) {
      if (pending.settled || pending.connectionGeneration !== connection.generation) continue;
      const canRetry = code !== 1009 && pending.retryCount < BRIDGE_REQUEST_RECONNECT_LIMIT;
      if (!canRetry) {
        this.finishControlPending(pending, closeError);
        continue;
      }
      pending.sent = false;
      pending.connectionGeneration = 0;
    }
    const retryStreamRequestIDs: string[] = [];
    for (const pending of [...this.pending.values()]) {
      if (pending.settled || pending.connectionGeneration !== connection.generation) continue;
      const canRetry = !pending.contextSummaryReceipt && code !== 1009 && pending.request.retryMode !== "none" && pending.retryCount < BRIDGE_REQUEST_RECONNECT_LIMIT;
      if (!canRetry) {
        this.finishPending(pending, closeError);
        continue;
      }
      pending.retryAsResume = pending.sent && pending.request.retryMode === "resume";
      pending.sent = false;
      pending.connectionGeneration = 0;
      if (usesConcurrentStreamSlot(pending.request.method)) {
        pending.streamQueued = true;
        retryStreamRequestIDs.push(pending.requestID);
      }
    }
    if (retryStreamRequestIDs.length > 0) {
      const retrySet = new Set(retryStreamRequestIDs);
      this.streamQueue = [
        ...retryStreamRequestIDs,
        ...this.streamQueue.filter((requestID) => !retrySet.has(requestID)),
      ];
    }
    if (!connection.intentionalClose && this.desiredConnected) this.scheduleReconnect();
  }

  private closeBrokenConnection(connection: BridgeConnection, error: unknown): void {
    if (!connection.ready) connection.rejectReady(error);
    try { connection.socket.close(1011, "bridge protocol error"); } catch {}
    this.handleSocketClose(connection, 1011);
  }

  private resendPendingRequests(connection: BridgeConnection): void {
    for (const pending of [...this.controlPending.values()]) {
      if (pending.settled || pending.sent || pending.connectionGeneration !== 0) continue;
      if (pending.signal?.aborted) {
        this.finishControlPending(pending, pending.signal.reason ?? new Error("bridge request aborted"));
        continue;
      }
      if (pending.retryCount >= BRIDGE_REQUEST_RECONNECT_LIMIT) {
        this.finishControlPending(pending, new Error("AiOpenTool bridge reconnect limit reached during context upload."));
        continue;
      }
      pending.retryCount += 1;
      try {
        this.sendControlRequest(connection, pending);
      } catch (error) {
        if (error instanceof BridgeFrameLimitError || error instanceof BridgeContextSessionError) {
          this.finishControlPending(pending, error);
          continue;
        }
        pending.sent = false;
        pending.connectionGeneration = 0;
        this.closeBrokenConnection(connection, error);
        return;
      }
    }
    for (const pending of [...this.pending.values()]) {
      if (pending.settled || pending.sent || pending.connectionGeneration !== 0) continue;
      if (usesConcurrentStreamSlot(pending.request.method)) {
        if (!pending.streamQueued) {
          pending.streamQueued = true;
          this.streamQueue.push(pending.requestID);
        }
        continue;
      }
      if (pending.signal?.aborted) {
        this.finishPending(pending, pending.signal.reason ?? new Error("bridge request aborted"));
        continue;
      }
      if (pending.retryCount >= BRIDGE_REQUEST_RECONNECT_LIMIT) {
        this.finishPending(pending, new Error("AiOpenTool bridge reconnect limit reached."));
        continue;
      }
      pending.retryCount += 1;
      try {
        this.sendPendingRequest(connection, pending, pending.retryAsResume);
      } catch (error) {
        if (error instanceof BridgeFrameLimitError || error instanceof BridgeContextSessionError) {
          this.finishPending(pending, error);
          continue;
        }
        pending.sent = false;
        pending.connectionGeneration = 0;
        this.closeBrokenConnection(connection, error);
        return;
      }
    }
    this.drainStreamQueue();
  }

  private queueContextClose(contextID: string, sessionID: string): void {
    this.contextsToClose.set(contextID, sessionID);
    const connection = this.connection;
    if (connection?.ready && !connection.closed) this.flushContextClosures(connection);
  }

  private flushContextClosures(connection: BridgeConnection): void {
    for (const [contextID, sessionID] of [...this.contextsToClose]) {
      if (sessionID !== connection.session.id) {
        // Old-session contexts expire on the server; a new session cannot own
        // or close them. Never dispatch a closure under a different identity.
        this.contextsToClose.delete(contextID);
        continue;
      }
      try {
        this.sendFrame(
          connection,
          randomUUID(),
          13,
          ContextClose.encode({ conversationId: contextID }).finish(),
        );
        this.contextsToClose.delete(contextID);
      } catch {
        return;
      }
    }
  }

  private startConnectionTimers(connection: BridgeConnection): void {
    const heartbeatInterval = Math.max(1_000, Math.min(30_000, Math.floor(connection.heartbeatSeconds * 500)));
    const heartbeatTimeout = Math.max(15_000, connection.heartbeatSeconds * 1_500);
    connection.heartbeatTimer = setInterval(() => {
      if (connection.closed || this.connection !== connection) return;
      const now = Date.now();
      const expired = [...connection.heartbeatRequests.values()].some((startedAt) => now - startedAt > heartbeatTimeout);
      if (expired) {
        this.closeBrokenConnection(connection, new Error("bridge heartbeat timed out"));
        return;
      }
      const requestID = randomUUID();
      connection.heartbeatRequests.set(requestID, now);
      try {
        this.sendFrame(connection, requestID, 2, Buffer.alloc(0));
      } catch (error) {
        connection.heartbeatRequests.delete(requestID);
        this.closeBrokenConnection(connection, error);
      }
    }, heartbeatInterval);
    const refreshIn = connection.session.expiresAt - Date.now() - 60_000;
    if (refreshIn > 0) {
      this.scheduleSessionRefresh(connection, refreshIn);
    }
  }

  private scheduleSessionRefresh(connection: BridgeConnection, delay: number): void {
    const boundedDelay = Math.max(1_000, Math.min(MAX_NODE_TIMER_DELAY_MS, delay));
    connection.sessionRefreshTimer = setTimeout(() => {
      if (this.connection !== connection || connection.closed) return;
      const remaining = connection.session.expiresAt - Date.now() - 60_000;
      if (remaining > 0) {
        this.scheduleSessionRefresh(connection, remaining);
        return;
      }
      const activeRequest = [...this.pending.values()].some(
        (pending) => !pending.settled && pending.connectionGeneration === connection.generation,
      );
      if (activeRequest || this.controlPending.size > 0 || this.uploadingContexts.size > 0) {
        this.scheduleSessionRefresh(connection, 30_000);
        return;
      }
      this.session = null;
      try { connection.socket.close(4000, "bridge session refresh"); } catch {}
      this.handleSocketClose(connection, 4000);
    }, boundedDelay);
  }

  private stopConnectionTimers(connection: BridgeConnection): void {
    if (connection.heartbeatTimer) clearInterval(connection.heartbeatTimer);
    if (connection.sessionRefreshTimer) clearTimeout(connection.sessionRefreshTimer);
    connection.heartbeatTimer = undefined;
    connection.sessionRefreshTimer = undefined;
    connection.heartbeatRequests.clear();
  }

  private scheduleReconnect(): void {
    if (!this.desiredConnected || this.reconnectTimer || this.connection?.ready || this.connectPromise) return;
    const delay = BRIDGE_RECONNECT_DELAYS_MS[Math.min(this.reconnectAttempt, BRIDGE_RECONNECT_DELAYS_MS.length - 1)];
    this.reconnectAttempt += 1;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (!this.desiredConnected) return;
      void this.ensureConnection().catch(() => this.scheduleReconnect());
    }, delay);
  }

  private clearReconnectTimer(): void {
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;
  }

  private async ensureSession(signal?: AbortSignal | null): Promise<Session> {
    if (this.session && this.session.expiresAt > Date.now() + 60_000) return this.session;
    if (this.options.sessionProvider) {
      const material = await this.options.sessionProvider.createSession(signal);
      if (!material.sessionID || !Number.isSafeInteger(material.expiresAt) || material.expiresAt <= Date.now()) {
        throw new Error("Bridge secret agent returned invalid session material.");
      }
      this.session = { id: material.sessionID, keys: material.keys, expiresAt: material.expiresAt };
      return this.session;
    }
    if (!this.options.accessToken || !this.options.keyFile || !this.options.credentialStorage) {
      throw new Error("AiOpenTool bridge credential provider is unavailable.");
    }
    const privateKey = this.loadOrCreatePrivateKey();
    const publicKey = createPublicKey(privateKey).export({ type:"spki", format:"der" });
    const rawPublic = Buffer.from(publicKey).subarray(-32).toString("base64url");
    const response = await this.transport.fetch(new URL("/bridge/v2/session/bootstrap", this.options.baseURL), { method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify({access_token:this.options.accessToken,device_id:this.options.deviceID,client_version:this.options.clientVersion,platform:this.options.platform,client_public_key:rawPublic}), signal });
    if (!response.ok) throw Object.assign(new Error(`bridge bootstrap returned ${response.status}`), { httpStatus: response.status });
    const data = await response.json() as Record<string, unknown>;
    const sessionID = String(data.session_id ?? "");
    const peer = x25519PublicKey(Buffer.from(String(data.server_public_key ?? ""),"base64url"));
    const shared = diffieHellman({privateKey,publicKey:peer});
    const salt = createHash("sha256").update(sessionID).update(Buffer.from([0])).update(this.options.deviceID).update(Buffer.from([0])).update(Buffer.from(String(data.server_nonce ?? ""),"base64url")).digest();
    this.session = {id:sessionID,keys:deriveKeys(shared,salt),expiresAt:Number(data.expires_at_ms)};
    return this.session;
  }

  private loadOrCreatePrivateKey(): KeyObject {
    if (this.privateKey) return this.privateKey;
    const storage = this.options.credentialStorage!;
    const keyFile = this.options.keyFile!;
    if (!storage.isEncryptionAvailable()) {
      throw new Error("System credential encryption is unavailable; AiOpenTool bridge key cannot be stored safely.");
    }
    if (existsSync(keyFile)) {
      try {
        const encrypted = readFileSync(keyFile);
        this.privateKey = createPrivateKey({key:Buffer.from(storage.decryptString(encrypted),"base64"),format:"der",type:"pkcs8"});
        return this.privateKey;
      } catch {
        // 1.5.5 briefly let the LocalSystem network service rewrite this
        // user-owned file with service-account DPAPI. The desktop process can
        // identify the envelope but cannot unprotect it. A bridge key is not
        // an account credential: the access token authorizes the next
        // bootstrap, so rotate only this key and keep all login state intact.
        try { this.options.onPrivateKeyRecovery?.(); } catch { /* diagnostics must not block recovery */ }
      }
    }
    const pair = generateKeyPairSync("x25519");
    const encoded = Buffer.from(pair.privateKey.export({format:"der",type:"pkcs8"})).toString("base64");
    mkdirSync(dirname(keyFile), { recursive: true });
    writeBridgePrivateKeyAtomic(keyFile, storage.encryptString(encoded));
    this.privateKey = pair.privateKey; return pair.privateKey;
  }

  private async connectionPhase<T>(
    phase: BridgeConnectionDiagnostic["phase"],
    operation: () => Promise<T>,
  ): Promise<T> {
    const startedAt = Date.now();
    this.options.onConnectionDiagnostic?.({ phase, status: "started" });
    try {
      const value = await operation();
      this.options.onConnectionDiagnostic?.({
        phase,
        status: "ok",
        elapsedMs: Date.now() - startedAt,
      });
      return value;
    } catch (error) {
      this.options.onConnectionDiagnostic?.({
        phase,
        status: "failed",
        elapsedMs: Date.now() - startedAt,
        error: "Bridge connection failed.",
        ...bridgeConnectionFailureDetail(error),
      });
      throw error;
    }
  }

  private async createTicket(session: Session, signal?: AbortSignal | null): Promise<string> {
    const requestID = randomUUID();
    const frame = sealFrame(session,"",requestID,4,1,Buffer.alloc(0),"http-c2s",session.keys.httpRequest);
    const response = await this.transport.fetch(new URL("/bridge/v2/call",this.options.baseURL),{method:"POST",headers:{"Content-Type":"application/x-protobuf"},body:Buffer.from(Frame.encode(frame).finish()),signal});
    if (!response.ok) throw Object.assign(new Error(`bridge ticket returned ${response.status}`), { httpStatus: response.status });
    const result = Frame.toObject(Frame.decode(new Uint8Array(await response.arrayBuffer())),{bytes:Buffer,longs:Number}) as Record<string,unknown>;
    const plain = openFrame(session,result,"http-s2c",session.keys.httpResponse);
    const ticket = Ticket.toObject(Ticket.decode(plain),{longs:Number}) as Record<string,unknown>;
    return String(ticket.ticket ?? "");
  }
}

// Diagnostics are control-plane facts, never model upstream status. Preserve
// only fixed error codes and bounded scalar fields, not arbitrary messages,
// URLs, server response bodies, keys or tokens from a cause chain.
const BRIDGE_DIAGNOSTIC_ERROR_CODES = new Set([
  "ABORT_ERR", "ERR_CANCELED", "ETIMEDOUT", "ECONNABORTED", "ECONNREFUSED",
  "ECONNRESET", "EHOSTUNREACH", "ENETUNREACH", "ENOTFOUND", "EAI_AGAIN",
  "EPIPE", "EPROTO", "ERR_TLS_CERT_ALTNAME_INVALID", "CERT_HAS_EXPIRED",
  "DEPTH_ZERO_SELF_SIGNED_CERT", "UNABLE_TO_VERIFY_LEAF_SIGNATURE",
]);

function bridgeConnectionFailureDetail(error: unknown): Pick<BridgeConnectionDiagnostic, "errorCode" | "transportPhase" | "requestDispatched" | "httpStatus"> {
  const detail: ReturnType<typeof bridgeConnectionFailureDetail> = {};
  const seen = new Set<unknown>();
  for (let depth = 0; depth < 4 && error && typeof error === "object" && !seen.has(error); depth++) {
    seen.add(error);
    const value = error as Record<string, unknown>;
    if (detail.errorCode === undefined && typeof value.code === "string" && BRIDGE_DIAGNOSTIC_ERROR_CODES.has(value.code)) detail.errorCode = value.code;
    if (detail.transportPhase === undefined && (value.bridgePhase === "connect" || value.bridgePhase === "response")) detail.transportPhase = value.bridgePhase;
    if (detail.requestDispatched === undefined && typeof value.bridgeRequestDispatched === "boolean") detail.requestDispatched = value.bridgeRequestDispatched;
    if (detail.httpStatus === undefined && Number.isInteger(value.httpStatus) && Number(value.httpStatus) >= 100 && Number(value.httpStatus) <= 599) detail.httpStatus = Number(value.httpStatus);
    error = value.cause;
  }
  return detail;
}

function writeBridgePrivateKeyAtomic(keyFile: string, encrypted: Buffer): void {
  const suffix = `${process.pid}-${randomUUID()}`;
  const temporary = `${keyFile}.${suffix}.tmp`;
  const previous = `${keyFile}.${suffix}.previous`;
  let movedPrevious = false;
  writeFileSync(temporary, encrypted, { mode: 0o600, flag: "wx" });
  try {
    if (existsSync(keyFile)) {
      renameSync(keyFile, previous);
      movedPrevious = true;
    }
    renameSync(temporary, keyFile);
    if (movedPrevious) unlinkSync(previous);
  } catch (error) {
    try { if (existsSync(temporary)) unlinkSync(temporary); } catch { /* best effort */ }
    if (movedPrevious && !existsSync(keyFile)) {
      try { renameSync(previous, keyFile); } catch { /* preserve original error */ }
    }
    throw error;
  }
}

function websocketMessageBytes(value: unknown): Uint8Array {
  if (value instanceof ArrayBuffer) return new Uint8Array(value);
  if (ArrayBuffer.isView(value)) return new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
  throw new Error("bridge websocket returned non-binary data");
}

function positiveSafeInteger(value: number, fallback: number): number {
  return Number.isSafeInteger(value) && value > 0 ? value : fallback;
}

function usesConcurrentStreamSlot(method: number): boolean {
  return method === 21 || method === 22 || method === 24;
}

class BridgeFrameLimitError extends Error {}
class BridgeContextSessionError extends Error {}

function contextSessionChangedError(): Error {
  return new BridgeContextSessionError("bridge_context_session_changed: AiOpenTool bridge context belongs to a different bridge session; the request was not replayed.");
}

function unsignedVarintBytes(value: number): number {
  let bytes = 1;
  while (value >= 128) { value = Math.floor(value / 128); bytes += 1; }
  return bytes;
}

function encodeModelRequest(request: BridgeRequest, resumeFromEvent = 0): Uint8Array {
  return ModelRequest.encode(modelRequestFields(request, resumeFromEvent)).finish();
}

function modelRequestFields(request: BridgeRequest, resumeFromEvent: number) {
  return {
    modelIdentityPromptVersion: request.modelIdentityPromptVersion,
    clientHistoryOperation: request.clientHistoryOperation,
    clientHistoryAccept: request.clientHistoryAccept,
    conversationId: request.contextID ?? "",
    expectedContextRevision: request.contextRevision ?? 0,
    requestBody: request.body,
    idempotencyKey: request.idempotencyKey,
    codexSessionId: request.codexSessionID,
    contextSummaryAccept: request.contextSummaryAccept,
    checkpointImports: request.checkpointImports,
    resumeFromEvent,
    imageDeliveryAccept: request.imageDeliveryRequested ? [...IMAGE_DELIVERY_ACCEPT] : [],
  };
}

function bridgeWebSocketCloseError(code: number): Error {
  if (code === 1009) {
    return new Error("bridge websocket message too large (1009); the same payload will not be retried");
  }
  return new Error(`bridge websocket closed ${code}`);
}

function waitForSignal<T>(promise: Promise<T>, signal?: AbortSignal | null): Promise<T> {
  if (!signal) return promise;
  if (signal.aborted) return Promise.reject(signal.reason ?? new Error("bridge request aborted"));
  return new Promise<T>((resolve, reject) => {
    const abort = () => reject(signal.reason ?? new Error("bridge request aborted"));
    signal.addEventListener("abort", abort, { once: true });
    promise.then(
      (value) => { signal.removeEventListener("abort", abort); resolve(value); },
      (error) => { signal.removeEventListener("abort", abort); reject(error); },
    );
  });
}

function requestBodyBuffer(body: BodyInit | null | undefined): Buffer {
  if (body === undefined || body === null) return Buffer.alloc(0);
  if (typeof body === "string") return Buffer.from(body);
  if (body instanceof ArrayBuffer) return Buffer.from(body);
  if (ArrayBuffer.isView(body)) return Buffer.from(body.buffer, body.byteOffset, body.byteLength);
  throw new Error("AiOpenTool bridge only accepts buffered JSON request bodies.");
}

function deriveKeys(shared:Buffer,salt:Buffer):Keys { const k=(label:string)=>Buffer.from(hkdfSync("sha256",shared,salt,label,32)); return {httpRequest:k("bridge-v2-http-request"),httpResponse:k("bridge-v2-http-response"),wsC2S:k("bridge-v2-ws-c2s"),wsS2C:k("bridge-v2-ws-s2c"),sign:k("bridge-v2-sign")}; }

function x25519PublicKey(raw:Buffer):KeyObject { return createPublicKey({key:Buffer.concat([Buffer.from("302a300506032b656e032100","hex"),raw]),format:"der",type:"spki"}); }

function aad(sessionID:string,connectionID:string,requestID:string,method:number,sequence:number,direction:string):Buffer { const fields=[sessionID,connectionID,requestID]; const parts:Buffer[]=[]; for(const field of fields){const value=Buffer.from(field);const size=Buffer.alloc(4);size.writeUInt32BE(value.length);parts.push(size,value);} const methodBuf=Buffer.alloc(4);methodBuf.writeUInt32BE(method); const seq=Buffer.alloc(8);seq.writeBigUInt64BE(BigInt(sequence)); const dir=Buffer.from(direction);const dirSize=Buffer.alloc(4);dirSize.writeUInt32BE(dir.length);return Buffer.concat([...parts,methodBuf,seq,dirSize,dir]); }

function sealFrame(session:Session,connectionID:string,requestID:string,method:number,sequence:number,plain:Buffer,direction:string,key:Buffer,ack=0):Record<string,unknown>{const nonce=randomBytes(12);const associated=aad(session.id,connectionID,requestID,method,sequence,direction);const ciphertext=sealAiOpenToolBridgePayload(key,nonce,plain,associated);const signature=createHmac("sha256",session.keys.sign).update(associated).update(nonce).update(ciphertext).digest();return {protocolVersion:2,sessionId:session.id,connectionId:connectionID,requestId:requestID,method,sequence,ackSequence:ack,timestampMs:Date.now(),nonce,ciphertext,signature,final:true};}

function openFrame(session:Session,frame:Record<string,unknown>,direction:string,key:Buffer):Buffer {const nonce=Buffer.from(frame.nonce as Uint8Array);const ciphertext=Buffer.from(frame.ciphertext as Uint8Array);const associated=aad(session.id,String(frame.connectionId??frame.connection_id??""),String(frame.requestId??frame.request_id??""),Number(frame.method),Number(frame.sequence),direction);const expected=createHmac("sha256",session.keys.sign).update(associated).update(nonce).update(ciphertext).digest();if(!expected.equals(Buffer.from(frame.signature as Uint8Array)))throw new Error("bridge signature mismatch");return openAiOpenToolBridgePayload(key,nonce,ciphertext,associated);}
