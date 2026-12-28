import type { AiOpenToolBridgeSidecarRoute } from "./aiopentool-bridge-transport";
// The desktop host supplies an authenticated local endpoint.
export interface BridgeLocalEndpoint {
  host: "127.0.0.1"; port: number; localToken: string;
  terminalRoute?: {pipePath: string; generation: string; bootstrapSecret: Buffer};
}
export interface MultiNodeSidecarProcess {
  bridgeLocalEndpoint(): Promise<BridgeLocalEndpoint>;
}
import { createHash, randomUUID } from "node:crypto";
import { beginModelListTrace, type ModelListReporter } from "./model-list-diagnostics";
import { TEAM_PROJECT_METADATA_PROTOCOL, isTeamProjectMetadataAction, TEAM_RESULT_RECOVERY_PROTOCOL, isTeamResultRecoveryAction, TEAM_CONTEXT_PROTOCOL, TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL, TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL, TEAM_TASK_BUDGET_RECOVERY_PROTOCOL, TEAM_CONTROL_BODY_LIMIT, encodeTeamControl, type TeamControlRequest, type TeamControlResponse } from "./team/team-control-protocol";
import { TEAM_READ_MAX_BODY_BYTES, encodeTeamReadRequest, type TeamReadResource, type TeamReadResponse } from "./team/team-read-protocol";
import { readTeamControlOwnerScope, TeamOwnerScopeSession, type TeamOwnerScopeSnapshot } from "./team/team-owner-scope";
import { TEAM_DISPATCH_PROTOCOL, encodeTeamDispatch, type TeamDispatchRequest } from "./team/team-dispatch-protocol";
import { MODEL_IDENTITY_LOCAL_HEADER, readModelIdentityProposal } from "./server-compatibility-capabilities";
import { fetchBridgeLocalBusiness } from "./bridge-local-business-fetch";

const BRIDGE_LOCAL_CHUNK_BYTES = 768 * 1024;

export interface AiOpenToolBridgeSidecarClientOptions {
  teamContextEnabled?: boolean;
  teamResultRecoveryEnabled?: boolean;
  teamDispatchEnabled?: boolean;
  onModelListDiagnostic?: ModelListReporter;
  sidecar: MultiNodeSidecarProcess;
  baseURL: string;
  statePath: string;
  keyFile: string;
  deviceID: string;
  agentInstanceID?: string | (() => string | undefined);
  clientVersion: string;
  platform: "windows" | "macos";
  route: () => AiOpenToolBridgeSidecarRoute;
  onDiagnostic?: (detail: {
    phase: "local-ipc" | "business";
    status: "started" | "ok" | "failed";
    elapsedMs?: number;
    error?: string;
    requestId?: string;
    bridgeRequestId?: string;
    requestPath?: string;
    requestMethod?: string;
    requestBodyBytes?: number;
    responseStatus?: number;
    localBodyLimitBytes?: number;
    localBodyObservedBytes?: number;
    bridgeRequestBodyBytes?: number;
    bridgeEncodedFrameBytes?: number;
    bridgeMaxFrameBytes?: number;
    bridgeMaxContextBytes?: number;
    bridgeContextMode?: "inline" | "chunked" | "rejected";
    bridgeContextChunkCount?: number;
    bridgeChunked?: boolean;
    bridgeChunkCount?: number;
    bridgeChunkBytes?: number;
    bridgeReassembled?: boolean;
  }) => void;
}

export interface AiOpenToolBridgeClientLike {
  teamAccountScope?(signal?: AbortSignal): Promise<TeamOwnerScopeSnapshot>;
  isTeamAccountScopeCurrent?(scope: TeamOwnerScopeSnapshot): boolean;
  teamRead?(resource: TeamReadResource, teamId?: string, signal?: AbortSignal): Promise<TeamReadResponse>;
  teamContextCapabilities?(signal?: AbortSignal): Promise<readonly string[]>;
  teamControl?(request: TeamControlRequest, signal?: AbortSignal): Promise<TeamControlResponse>;
  teamDispatch?(request: TeamDispatchRequest, signal?: AbortSignal): Promise<TeamControlResponse>;
  fetch(path: string, init: RequestInit): Promise<Response>;
  startResident(): Promise<void>;
  startTerminalControlResident?(): Promise<void>;
  connectionEvidenceSnapshot?(): Promise<unknown>;
  connectionLatencySnapshot?(): Promise<unknown>;
  stopResident(): Promise<void>;
  hasActiveRequests(): boolean;
  clear(): void;
}

export async function readStableAiOpenToolBridgeLatencySnapshot(input: {
	client: AiOpenToolBridgeClientLike;
	epoch: number;
	transportFingerprint: string;
	expectedRouteMode: "direct" | "multinode" | null;
	current: () => {
		client: AiOpenToolBridgeClientLike | null;
		epoch: number;
		transportFingerprint: string;
		routeMode: "direct" | "multinode" | null;
	};
}): Promise<unknown | null> {
	const reader = input.client.connectionLatencySnapshot;
	if (!reader) return null;
	const value = await reader.call(input.client);
	const current = input.current();
	if (
		current.client !== input.client
		|| current.epoch !== input.epoch
		|| current.transportFingerprint !== input.transportFingerprint
		|| current.routeMode !== input.expectedRouteMode
	) return null;
	return value;
}

/**
 * Windows bridge-v2 boundary.
 *
 * This object never receives an AiOpenTool access token, refresh token,
 * X25519 private key or derived session key. It sends buffered business input
 * to a loopback-only endpoint owned by the user-context Go sidecar. The Go
 * process reads DPAPI-protected credentials itself and owns the encrypted
 * upstream WebSocket for its complete lifetime.
 */
export class AiOpenToolBridgeSidecarClient implements AiOpenToolBridgeClientLike {
  private readonly teamOwnerScope = new TeamOwnerScopeSession();
  teamAccountScope(signal?: AbortSignal) { return this.teamOwnerScope.refresh(this, "aiopentool-benefit", signal, () => readTeamControlOwnerScope(this, signal)); }
  isTeamAccountScopeCurrent(scope: TeamOwnerScopeSnapshot) { return this.teamOwnerScope.isCurrent(scope); }
  private endpointPromise: Promise<BridgeLocalEndpoint> | null = null;
  private activeRequests = 0;
  private cleared = false;
  private readonly dispatchRequests = new Set<AbortController>();

  constructor(private readonly options: AiOpenToolBridgeSidecarClientOptions) {}

  async teamContextCapabilities(signal?: AbortSignal): Promise<readonly string[]> {
    const response = await this.fetch("/_codexpp/team/capabilities", { method: "GET", signal });
    if (!response.ok) throw new Error("team_protocol_not_negotiated");
    const value = await response.json() as { capabilities?: unknown };
    return [...(Array.isArray(value.capabilities) && value.capabilities.includes(TEAM_PROJECT_METADATA_PROTOCOL) ? [TEAM_PROJECT_METADATA_PROTOCOL] : []), ...(this.options.teamResultRecoveryEnabled && Array.isArray(value.capabilities) && value.capabilities.includes(TEAM_RESULT_RECOVERY_PROTOCOL) ? [TEAM_RESULT_RECOVERY_PROTOCOL] : []), ...(this.options.teamContextEnabled && Array.isArray(value.capabilities) && value.capabilities.includes(TEAM_CONTEXT_PROTOCOL)
      ? [TEAM_CONTEXT_PROTOCOL, ...(this.options.teamDispatchEnabled && value.capabilities.includes(TEAM_DISPATCH_PROTOCOL) ? [TEAM_DISPATCH_PROTOCOL] : []),
        ...(value.capabilities.includes(TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL) ? [TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL] : []),
        ...(value.capabilities.includes(TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL) ? [TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL] : []),
        ...(value.capabilities.includes(TEAM_TASK_BUDGET_RECOVERY_PROTOCOL) ? [TEAM_TASK_BUDGET_RECOVERY_PROTOCOL] : [])] : [])];
  }

  async teamControl(request: TeamControlRequest, signal?: AbortSignal): Promise<TeamControlResponse> {
    if (!this.options.teamContextEnabled && !isTeamProjectMetadataAction(request.action) && !(this.options.teamResultRecoveryEnabled && isTeamResultRecoveryAction(request.action))) throw new Error("team_context_disabled");
    const payload = encodeTeamControl(request);
    const response = await this.fetch("/_codexpp/team/control", { method: "POST", body: Buffer.from(payload), signal });
    return this.collectTeamControlResponse(response);
  }

  async teamDispatch(request: TeamDispatchRequest, signal?: AbortSignal): Promise<TeamControlResponse> {
    if (!this.options.teamContextEnabled || !this.options.teamDispatchEnabled) throw new Error("team_dispatch_disabled");
    if (this.cleared) throw new Error("team_account_or_connection_reset");
    const payload = encodeTeamDispatch(request);
    const lifetime = new AbortController();
    const abort = () => lifetime.abort(signal?.reason);
    if (signal?.aborted) abort(); else signal?.addEventListener("abort", abort, { once: true });
    this.dispatchRequests.add(lifetime);
    try {
      const response = await this.fetch("/_codexpp/team/dispatch", { method: "POST", body: Buffer.from(payload), signal: lifetime.signal });
      const result = await this.collectTeamControlResponse(response);
      // Body bytes can already be buffered when reset aborts the transport.
      if (this.cleared) throw new Error("team_account_or_connection_reset");
      lifetime.signal.throwIfAborted();
      return result;
    } finally {
      signal?.removeEventListener("abort", abort);
      this.dispatchRequests.delete(lifetime);
    }
  }

  private async collectTeamControlResponse(response: Response): Promise<TeamControlResponse> {
    const chunks: Uint8Array[] = []; let size = 0;
    const reader = response.body?.getReader();
    if (reader) try {
      for (;;) { const item = await reader.read(); if (item.done) break; size += item.value.byteLength;
        if (size > TEAM_CONTROL_BODY_LIMIT) { await reader.cancel(); throw new Error("team_control_response_too_large"); }
        chunks.push(item.value);
      }
    } finally { reader.releaseLock(); }
    return { status: response.status, body: Buffer.concat(chunks, size) };
  }

  async teamRead(resource: TeamReadResource, teamId?: string, signal?: AbortSignal): Promise<TeamReadResponse> {
    if (!this.options.teamContextEnabled) throw new Error("team_context_disabled");
    const response = await this.fetch("/_codexpp/team/read", { method: "POST", body: Buffer.from(encodeTeamReadRequest(resource, teamId)), signal });
    const reader = response.body?.getReader(); const chunks: Uint8Array[] = []; let size = 0;
    if (reader) try { for (;;) { const item = await reader.read(); if (item.done) break; size += item.value.byteLength;
      if (size > TEAM_READ_MAX_BODY_BYTES) { await reader.cancel(); throw new Error("team_read_response_too_large"); } chunks.push(item.value);
    } } finally { reader.releaseLock(); }
    return { status: response.status, body: new TextDecoder("utf-8", { fatal: true }).decode(Buffer.concat(chunks, size)) };
  }

  async fetch(path: string, init: RequestInit): Promise<Response> {
    if (this.cleared) throw new Error("AiOpenTool bridge sidecar client was reset.");
    const startedAt = Date.now();
    const bridgePath = normalizedBridgePath(path);
    const requestMethod = String(init.method ?? "GET").toUpperCase();
    const requestBody = localRequestBody(init.body);
    const requestBodyBytes = localRequestBodyBytes(requestBody);
    const headers = new Headers(init.headers);
    // Only runtime-generated request-local proposals enter authenticated IPC.
    // Old sidecars ignore this header and retain the complete legacy body.
    headers.delete(MODEL_IDENTITY_LOCAL_HEADER);
    const identityProposal = readModelIdentityProposal(init);
    if (bridgePath === "/v1/responses" && requestMethod === "POST" && identityProposal) {
      headers.set(MODEL_IDENTITY_LOCAL_HEADER, JSON.stringify(identityProposal));
    }
    const requestId = bridgeDiagnosticRequestId(headers);
    let modelTrace: ReturnType<typeof beginModelListTrace> | undefined;
    this.activeRequests += 1;
    this.options.onDiagnostic?.({
      phase: "business",
      status: "started",
      requestPath: bridgePath,
      requestMethod,
      requestBodyBytes,
      ...(requestId ? { requestId } : {}),
    });
    try {
      const endpoint = await this.endpoint();
      if (this.cleared) throw new Error("AiOpenTool bridge sidecar client was reset.");
      headers.set("X-CodexPP-Bridge-Local-Token", endpoint.localToken);
      headers.set("X-CodexPP-Bridge-Config", this.encodedConfiguration());
      headers.delete("Authorization");
      headers.delete("Proxy-Authorization");
      const requestUrl = `http://${endpoint.host}:${endpoint.port}${bridgePath}`;
      if (/\/models\/?(?:\?|$)/i.test(bridgePath) && this.options.onModelListDiagnostic) {
        modelTrace = beginModelListTrace(this.options.onModelListDiagnostic, "windows-sidecar-http", requestUrl, {
          method: requestMethod, headers, body: requestBody?.toString("utf8"),
        });
      }
      const response = requestBody && requestBody.byteLength > BRIDGE_LOCAL_CHUNK_BYTES
        ? await this.fetchChunked(
          endpoint,
          bridgePath,
          requestMethod,
          headers,
          requestBody,
          requestId ?? randomUUID(),
          init.signal ?? undefined,
        )
        : await fetchBridgeLocalBusiness(requestUrl, {
          method: requestMethod,
          headers,
          body: requestBody as unknown as BodyInit,
          signal: init.signal,
          redirect: "error",
        }, true, requestId);
      await modelTrace?.response(response);
      this.options.onDiagnostic?.({
        phase: "business",
        status: response.ok ? "ok" : "failed",
        elapsedMs: Date.now() - startedAt,
        requestPath: bridgePath,
        requestMethod,
        requestBodyBytes,
        ...(requestId ? { requestId } : {}),
        responseStatus: response.status,
        ...bridgeCapacityDiagnosticHeaders(response.headers),
        ...(!response.ok ? { error: `local bridge returned ${response.status}` } : {}),
      });
      return response;
    } catch (error) {
      modelTrace?.failed();
      this.options.onDiagnostic?.({
        phase: "business",
        status: "failed",
        elapsedMs: Date.now() - startedAt,
        requestPath: bridgePath,
        requestMethod,
        requestBodyBytes,
        ...(requestId ? { requestId } : {}),
        error: error instanceof Error ? error.message : String(error),
      });
      throw error;
    } finally {
      this.activeRequests = Math.max(0, this.activeRequests - 1);
    }
  }

  async startResident(): Promise<void> {
    if (this.cleared) throw new Error("AiOpenTool bridge sidecar client was reset.");
    const endpoint = await this.endpoint();
    const response = await fetch(`http://${endpoint.host}:${endpoint.port}/_codexpp/resident/start`, {
      method: "POST",
      headers: {
        "X-CodexPP-Bridge-Local-Token": endpoint.localToken,
        "X-CodexPP-Bridge-Config": this.encodedConfiguration(),
      },
      redirect: "error",
    });
    if (!response.ok) {
      throw new Error(`AiOpenTool resident bridge returned ${response.status}.`);
    }
  }

  async startTerminalControlResident(): Promise<void> {
    if (this.cleared) throw new Error("AiOpenTool bridge sidecar client was reset.");
    const endpoint = await this.endpoint();
    const response = await fetch(`http://${endpoint.host}:${endpoint.port}/_codexpp/resident/terminal-start`, {
      method: "POST",
      headers: {
        "X-CodexPP-Bridge-Local-Token": endpoint.localToken,
        "X-CodexPP-Bridge-Config": this.encodedConfiguration(),
      },
      redirect: "error",
    });
    if (!response.ok) {
      let code = `http_${response.status}`;
      try {
        const payload = await response.json() as { error?: unknown };
        if (typeof payload.error === "string" && /^[a-z0-9_]{3,96}$/.test(payload.error)) {
          code = payload.error;
        }
      } catch {
        // Keep the status-only fallback; the local response must not leak data.
      }
      throw new Error(`AiOpenTool terminal bridge unavailable: ${code}.`);
    }
  }

  async connectionEvidenceSnapshot(): Promise<unknown> {
    if (this.cleared) throw new Error("AiOpenTool bridge sidecar client was reset.");
    const endpoint = await this.endpoint();
    const response = await fetch(
      `http://${endpoint.host}:${endpoint.port}/_codexpp/evidence/connection`,
      {
        method: "GET",
        headers: {
          "X-CodexPP-Bridge-Local-Token": endpoint.localToken,
          "X-CodexPP-Bridge-Config": this.encodedConfiguration(),
        },
        redirect: "error",
      },
    );
    if (!response.ok) {
      throw new Error(`AiOpenTool connection evidence returned ${response.status}.`);
    }
    return response.json();
  }

  async connectionLatencySnapshot(): Promise<unknown> {
    if (this.cleared) throw new Error("AiOpenTool bridge sidecar client was reset.");
    const endpoint = await this.endpoint();
    const response = await fetch(
      `http://${endpoint.host}:${endpoint.port}/_codexpp/status/latency`,
      {
        method: "GET",
        headers: {
          "X-CodexPP-Bridge-Local-Token": endpoint.localToken,
          "X-CodexPP-Bridge-Config": this.encodedConfiguration(),
        },
        redirect: "error",
      },
    );
    if (!response.ok) {
      throw new Error(`AiOpenTool connection latency returned ${response.status}.`);
    }
    return response.json();
  }

  async stopResident(): Promise<void> {
    // Main logout/reset calls this entry directly, not clear(). Revoke cached
    // and pending owner reads before awaiting resident shutdown, even if reset fails.
    this.teamOwnerScope.invalidate();
    if (this.cleared) return;
    this.cleared = true;
    for (const request of this.dispatchRequests) request.abort(new Error("team_account_or_connection_reset"));
    const endpoint = this.endpointPromise;
    this.endpointPromise = null;
    if (!endpoint) return;
    const value = await endpoint;
    const response = await fetch(`http://${value.host}:${value.port}/_codexpp/reset`, {
      method: "POST",
      headers: { "X-CodexPP-Bridge-Local-Token": value.localToken },
      redirect: "error",
    });
    if (!response.ok) {
      throw new Error(`AiOpenTool resident bridge reset returned ${response.status}.`);
    }
  }

  hasActiveRequests(): boolean {
    return this.activeRequests > 0 || this.dispatchRequests.size > 0;
  }

  clear(): void {
    if (this.cleared) return;
    void this.stopResident().catch(() => undefined);
  }

  private endpoint(): Promise<BridgeLocalEndpoint> {
    if (!this.endpointPromise) {
      const startedAt = Date.now();
      this.options.onDiagnostic?.({ phase: "local-ipc", status: "started" });
      const pending = this.options.sidecar.bridgeLocalEndpoint().then((endpoint) => {
        this.options.onDiagnostic?.({
          phase: "local-ipc",
          status: "ok",
          elapsedMs: Date.now() - startedAt,
        });
        return endpoint;
      }, (error) => {
        this.options.onDiagnostic?.({
          phase: "local-ipc",
          status: "failed",
          elapsedMs: Date.now() - startedAt,
          error: error instanceof Error ? error.message : String(error),
        });
        if (this.endpointPromise === pending) this.endpointPromise = null;
        throw error;
      });
      this.endpointPromise = pending;
    }
    return this.endpointPromise;
  }

  private encodedConfiguration(): string {
    const route = this.options.route();
    const agentInstanceID = typeof this.options.agentInstanceID === "function"
      ? this.options.agentInstanceID()
      : this.options.agentInstanceID;
    const payload = {
      state_path: this.options.statePath,
      key_path: this.options.keyFile,
      base_url: this.options.baseURL,
      device_id: this.options.deviceID,
      ...(agentInstanceID
        ? { agent_instance_id: agentInstanceID }
        : {}),
      client_version: this.options.clientVersion,
      platform: this.options.platform,
      ...(this.options.teamContextEnabled ? { team_context_enabled: true } : {}),
      ...(this.options.teamResultRecoveryEnabled ? { team_result_recovery_enabled: true } : {}),
      ...(this.options.teamContextEnabled && this.options.teamDispatchEnabled ? { team_dispatch_enabled: true } : {}),
      route: route.route,
    };
    return Buffer.from(JSON.stringify(payload)).toString("base64url");
  }

  private async fetchChunked(
    endpoint: BridgeLocalEndpoint,
    bridgePath: string,
    requestMethod: string,
    headers: Headers,
    body: Buffer,
    requestID: string,
    signal: AbortSignal | undefined,
  ): Promise<Response> {
    const chunkCount = Math.ceil(body.byteLength / BRIDGE_LOCAL_CHUNK_BYTES);
    const bodySHA256 = createHash("sha256").update(body).digest("hex");
    for (let index = 0; index < chunkCount; index += 1) {
      if (this.cleared) throw new Error("AiOpenTool bridge sidecar client was reset.");
      signal?.throwIfAborted();
      const start = index * BRIDGE_LOCAL_CHUNK_BYTES;
      const chunk = body.subarray(start, Math.min(body.byteLength, start + BRIDGE_LOCAL_CHUNK_BYTES));
      const chunkHeaders = new Headers(headers);
      chunkHeaders.set("X-CodexPP-Bridge-Chunked", "v1");
      chunkHeaders.set("X-CodexPP-Bridge-Request-ID", requestID);
      chunkHeaders.set("X-CodexPP-Bridge-Chunk-Index", String(index));
      chunkHeaders.set("X-CodexPP-Bridge-Chunk-Count", String(chunkCount));
      chunkHeaders.set("X-CodexPP-Bridge-Total-Bytes", String(body.byteLength));
      chunkHeaders.set("X-CodexPP-Bridge-Body-SHA256", bodySHA256);
      if (!chunkHeaders.has("X-CodexPP-Bridge-Diagnostic-ID")) {
        chunkHeaders.set("X-CodexPP-Bridge-Diagnostic-ID", requestID);
      }
      const response = await fetchBridgeLocalBusiness(`http://${endpoint.host}:${endpoint.port}${bridgePath}`, {
        method: requestMethod,
        headers: chunkHeaders,
        body: chunk as unknown as BodyInit,
        signal,
        redirect: "error",
      }, index === chunkCount - 1, requestID);
      if (index < chunkCount - 1) {
        // Preserve HTTP failures for the ordinary business-error parser. A
        // fragment rejection can carry a specific code and request ID; draining
        // it here used to replace that evidence with only "local bridge 409".
        // Stop this upload without replaying any fragment or model request.
        if (!response.ok) return response;
        if (response.headers.get("X-CodexPP-Bridge-Chunk-Ack") !== String(index)) {
          await response.arrayBuffer().catch(() => undefined);
          throw new Error("bridge_chunk_ack_invalid");
        }
        await response.arrayBuffer();
        continue;
      }
      // An ACK only confirms one local fragment. If earlier fragments were
      // lost or expired, the final upload can also receive an ACK; that is
      // not a model response and must never be reported as business success.
      if (response.ok && response.headers.get("X-CodexPP-Bridge-Chunk-Reassembled") !== "true") {
        await response.arrayBuffer().catch(() => undefined);
        throw new Error("bridge_chunk_reassembly_incomplete");
      }
      return response;
    }
    throw new Error("bridge_chunk_ack_invalid");
  }
}

function normalizedBridgePath(path: string): string {
  if (!path.startsWith("/") || path.startsWith("//") || /[\u0000-\u001f\u007f]/.test(path)) {
    throw new Error("AiOpenTool bridge path is invalid.");
  }
  const parsed = new URL(path, "http://127.0.0.1");
  if (parsed.origin !== "http://127.0.0.1") {
    throw new Error("AiOpenTool bridge path escaped the loopback origin.");
  }
  return `${parsed.pathname}${parsed.search}`;
}

function localRequestBody(body: BodyInit | null | undefined): Buffer | undefined {
  if (body === undefined || body === null) return undefined;
  if (typeof body === "string") return Buffer.from(body, "utf8");
  if (body instanceof ArrayBuffer) return Buffer.from(body);
  if (ArrayBuffer.isView(body)) return Buffer.from(body.buffer, body.byteOffset, body.byteLength);
  throw new Error("AiOpenTool bridge only accepts buffered business request bodies.");
}

function localRequestBodyBytes(body: Buffer | undefined): number {
  if (body === undefined) return 0;
  return body.byteLength;
}

function bridgeCapacityDiagnosticHeaders(headers: Headers): {
  bridgeRequestId?: string;
  localBodyLimitBytes?: number;
  localBodyObservedBytes?: number;
  bridgeRequestBodyBytes?: number;
  bridgeEncodedFrameBytes?: number;
  bridgeMaxFrameBytes?: number;
  bridgeMaxContextBytes?: number;
  bridgeContextMode?: "inline" | "chunked" | "rejected";
  bridgeContextChunkCount?: number;
  bridgeChunked?: boolean;
  bridgeChunkCount?: number;
  bridgeChunkBytes?: number;
  bridgeReassembled?: boolean;
} {
  const contextMode = headers.get("X-CodexPP-Bridge-Context-Mode");
  const chunked = headers.get("X-CodexPP-Bridge-Chunked") === "v1";
  const bridgeRequestId = bridgeDiagnosticRequestId(headers);
  return {
    ...(bridgeRequestId ? { bridgeRequestId } : {}),
    ...diagnosticIntegerHeader(headers, "X-CodexPP-Bridge-Local-Body-Limit-Bytes", "localBodyLimitBytes"),
    ...diagnosticIntegerHeader(headers, "X-CodexPP-Bridge-Local-Body-Observed-Bytes", "localBodyObservedBytes"),
    ...diagnosticIntegerHeader(headers, "X-CodexPP-Bridge-Request-Body-Bytes", "bridgeRequestBodyBytes"),
    ...diagnosticIntegerHeader(headers, "X-CodexPP-Bridge-Encoded-Frame-Bytes", "bridgeEncodedFrameBytes"),
    ...diagnosticIntegerHeader(headers, "X-CodexPP-Bridge-Max-Frame-Bytes", "bridgeMaxFrameBytes"),
    ...diagnosticIntegerHeader(headers, "X-CodexPP-Bridge-Max-Context-Bytes", "bridgeMaxContextBytes"),
    ...(contextMode === "inline" || contextMode === "chunked" || contextMode === "rejected"
      ? { bridgeContextMode: contextMode }
      : {}),
    ...diagnosticIntegerHeader(headers, "X-CodexPP-Bridge-Context-Chunk-Count", "bridgeContextChunkCount"),
    ...(chunked ? { bridgeChunked: true } : {}),
    ...diagnosticIntegerHeader(headers, "X-CodexPP-Bridge-Chunk-Count", "bridgeChunkCount"),
    ...diagnosticIntegerHeader(headers, "X-CodexPP-Bridge-Chunk-Bytes", "bridgeChunkBytes"),
    ...(chunked && headers.get("X-CodexPP-Bridge-Chunk-Reassembled") === "true"
      ? { bridgeReassembled: true }
      : {}),
  };
}

function bridgeDiagnosticRequestId(headers: Headers): string | undefined {
  const value = headers.get("X-CodexPP-Bridge-Diagnostic-ID")?.trim().toLowerCase();
  return value && /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(value)
    ? value
    : undefined;
}

function diagnosticIntegerHeader<Key extends string>(
  headers: Headers,
  headerName: string,
  key: Key,
): Partial<Record<Key, number>> {
  const raw = headers.get(headerName);
  if (!raw || !/^\d{1,16}$/.test(raw)) return {};
  const value = Number(raw);
  if (!Number.isSafeInteger(value) || value < 0) return {};
  return { [key]: value } as Partial<Record<Key, number>>;
}
