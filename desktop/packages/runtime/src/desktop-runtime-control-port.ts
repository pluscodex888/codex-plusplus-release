import { TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD, validateTeamVisualMobileDecisionDirectoryParams } from "./team/team-visual-mobile-decision-directory";
import { createHmac, randomBytes, timingSafeEqual } from "node:crypto";
import { TEAM_VISUAL_SOURCE_METHODS, isTeamVisualSourceMethod, parseTeamVisualSourceFrame, validateTeamVisualSourceParams } from "./team/team-visual-source-ipc";
import { TEAM_VISUAL_MOBILE_METHODS, isTeamVisualMobileMethod, validateTeamVisualMobileParams } from "./team/team-visual-mobile-ipc";
import { TEAM_VISUAL_MOBILE_DECISION_METHODS, isTeamVisualMobileDecisionMethod, validateTeamVisualMobileDecisionParams } from "./team/team-visual-mobile-decision-ipc";
import { createServer, type Server, type Socket } from "node:net";
import {
  desktopControlErrorShapeV1,
  DesktopRuntimeControlErrorV1,
  isDesktopControlErrorCodeV1,
  type DesktopControlErrorShapeV1,
  type DesktopRuntimeResponseAckV1,
} from "./desktop-runtime-control-api";

const MAX_BOOTSTRAP_FRAME_BYTES = 4_096;
export const DESKTOP_RUNTIME_MAX_FRAME_BYTES_V1 = 1 << 20;
const MAX_PENDING_RUNTIME_FRAMES = 1_024;
const MAX_PENDING_RUNTIME_BYTES = 16 << 20;
const RUNTIME_PIPE_DOMAIN = "mobilecodex/desktop-runtime-ipc-v1";
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const U64 = /^(0|[1-9][0-9]{0,19})$/;
const MAX_U64 = (1n << 64n) - 1n;
export const DESKTOP_MOBILE_CONTROL_STATUS_REPORT_METHOD_V1 =
  "mobile_control.status.report";

export const DESKTOP_RUNTIME_METHODS_V1 = new Set([
  "session.open",
  "session.close",
  "capabilities.get",
  "snapshot.get",
  "project.list",
  "thread.list",
  "thread.read",
  "team.side_history.read",
  "team.side_history.content",
  ...TEAM_VISUAL_SOURCE_METHODS,
  ...TEAM_VISUAL_MOBILE_METHODS,
  ...TEAM_VISUAL_MOBILE_DECISION_METHODS,
  TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD,
  "thread.start",
  "thread.rename",
  "thread.archive",
  "terminal.model.get",
  "terminal.model.set",
  "thread.model.get",
  "thread.model.set",
  "thread.goal.get",
  "thread.goal.set",
  "thread.goal.clear",
  "scheduled_task.list",
  "scheduled_task.create",
  "scheduled_task.update",
  "scheduled_task.delete",
  "turn.start",
  "event_stream.open",
  "turn.steer",
  "turn.interrupt",
  "turn.control_batch",
  "server_request.respond",
  "command.result",
] as const);

export type DesktopRuntimeMethodV1 =
  typeof DESKTOP_RUNTIME_METHODS_V1 extends Set<infer T> ? T : never;

export interface DesktopRuntimePipeCapabilityV1 {
  pipePath: string;
  generation: bigint;
  bootstrapSecret: Uint8Array;
}

export interface DesktopRuntimeRequestV1 {
  id: string;
  method: DesktopRuntimeMethodV1;
  deadlineAtMs: number;
  params: Record<string, unknown>;
}

export interface DesktopRuntimeControlPortOptions {
  dispatch(
    request: DesktopRuntimeRequestV1,
    context: DesktopRuntimeTransportContextV1,
  ): Promise<unknown>;
  onHostConnected?(context: DesktopRuntimeTransportContextV1): void | Promise<void>;
  onHostDisconnected?(context: DesktopRuntimeTransportContextV1): void | Promise<void>;
  onAfterResponseError?(error: unknown): void;
  acceptMobileControlStatusReport?(
    report: DesktopMobileControlStatusReportV1,
    context: DesktopRuntimeTransportContextV1,
  ): boolean | Promise<boolean>;
  now?: () => number;
  pipePath?: string;
  generation?: bigint;
  bootstrapSecret?: Uint8Array;
}

export interface DesktopRuntimeTransportContextV1 {
  connectionEpoch: bigint;
  isCurrent(): boolean;
  responseAck?: DesktopRuntimeResponseAckV1;
}

export interface DesktopMobileControlStatusReportV1 {
  schemaVersion: 1;
  reportSeq: string;
  status: {
    schemaVersion: 1;
    bridgeOnline: boolean;
    controlChannelOnline: boolean;
    acceptsMobileControl: boolean;
    hostReady: boolean;
    runtimeReady: boolean;
    remotelyControllable: boolean;
    lastSeenAtMs: string;
    localControlPolicyRevision: string;
    controlStateSequence: string;
    observationSequence: string;
    observedAtMs: string;
    validUntilMs: string;
    hostGenerationId: string;
  };
}

interface FrameReaderState {
  buffer: Buffer;
  maxBytes: number;
  authenticated: boolean;
  onFrame(frame: Buffer): void;
  requestChain: Promise<void>;
  controlReportChain: Promise<void>;
  visualSourceCloseChain: Promise<void>;
  pendingFrames: number;
  pendingBytes: number;
  requestIds: Set<string>;
  connectionEpoch: bigint | null;
  mobileControlReportSeqHighWater: bigint;
}

interface QueuedWrite {
  frame: Buffer;
  resolve(): void;
  reject(error: Error): void;
}

interface ParsedRuntimeRequestFrame {
  id: string;
  method: DesktopRuntimeMethodV1;
  deadlineAtMs: number;
  params: Record<string, unknown>;
}

interface ParsedMobileControlStatusReportFrame {
  id: string;
  deadlineAtMs: number;
  report: DesktopMobileControlStatusReportV1;
}

type RuntimeRequestFrameAdmission =
  | {
      kind: "request";
      request: ParsedRuntimeRequestFrame;
    }
  | {
      kind: "mobile_control_status_report";
      request: ParsedMobileControlStatusReportFrame;
    }
  | {
      kind: "invalid_request";
      id: string;
    };

class SerializedSocketWriter {
  private readonly queue: QueuedWrite[] = [];
  private queuedBytes = 0;
  private writing = false;
  private closed = false;

  constructor(private readonly socket: Socket) {}

  enqueue(
    value: unknown,
    maxFrameBytes = DESKTOP_RUNTIME_MAX_FRAME_BYTES_V1,
  ): Promise<void> {
    if (this.closed || this.socket.destroyed || this.socket.writableEnded) {
      return Promise.reject(new Error("desktop_runtime_ipc_socket_closed"));
    }
    let body: Buffer;
    try {
      body = Buffer.from(JSON.stringify(value), "utf8");
    } catch {
      return Promise.reject(new Error("desktop_runtime_ipc_json_invalid"));
    }
    if (body.byteLength < 1 || body.byteLength > maxFrameBytes) {
      body.fill(0);
      return Promise.reject(new Error("desktop_runtime_ipc_frame_invalid"));
    }
    const frame = lengthPrefixed(body);
    body.fill(0);
    if (
      this.queue.length + (this.writing ? 1 : 0) >= MAX_PENDING_RUNTIME_FRAMES
      || this.queuedBytes + frame.byteLength > MAX_PENDING_RUNTIME_BYTES
    ) {
      frame.fill(0);
      return Promise.reject(Object.assign(
        new Error("BACKPRESSURE_OVERFLOW"),
        { code: "BACKPRESSURE_OVERFLOW" },
      ));
    }
    return new Promise((resolve, reject) => {
      this.queue.push({ frame, resolve, reject });
      this.queuedBytes += frame.byteLength;
      this.pump();
    });
  }

  close(error = new Error("desktop_runtime_ipc_socket_closed")): void {
    if (this.closed) return;
    this.closed = true;
    for (const item of this.queue.splice(0)) {
      this.queuedBytes -= item.frame.byteLength;
      item.frame.fill(0);
      item.reject(error);
    }
  }

  private pump(): void {
    if (this.writing || this.closed) return;
    if (this.socket.destroyed || this.socket.writableEnded) {
      this.close();
      return;
    }
    const item = this.queue.shift();
    if (!item) return;
    this.writing = true;
    let settled = false;
    const finish = (error?: Error | null): void => {
      if (settled) return;
      settled = true;
      this.writing = false;
      this.queuedBytes -= item.frame.byteLength;
      item.frame.fill(0);
      if (error) item.reject(error);
      else item.resolve();
      if (error) {
        this.close(error);
        this.socket.destroy();
        return;
      }
      this.pump();
    };
    try {
      this.socket.write(item.frame, finish);
    } catch (error) {
      finish(error instanceof Error ? error : new Error("desktop_runtime_ipc_write_failed"));
    }
  }
}

export function desktopRuntimeResponseFitsFrameV1(
  ref: string,
  result: unknown,
): boolean {
  try {
    const body = Buffer.from(JSON.stringify({
      schemaVersion: 1,
      type: "response",
      ref,
      result,
    }), "utf8");
    const fits = body.byteLength >= 1
      && body.byteLength <= DESKTOP_RUNTIME_MAX_FRAME_BYTES_V1;
    body.fill(0);
    return fits;
  } catch {
    return false;
  }
}

function exactKeys(value: Record<string, unknown>, expected: readonly string[]): boolean {
  const actual = Object.keys(value).sort();
  const sortedExpected = [...expected].sort();
  return actual.length === sortedExpected.length &&
    actual.every((key, index) => key === sortedExpected[index]);
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

function parseStrictJson(frame: Buffer): Record<string, unknown> {
  const value = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(frame));
  const record = asRecord(value);
  if (!record) throw new Error("desktop_runtime_ipc_json_invalid");
  return record;
}

function parseRuntimeRequestFrame(frame: Buffer): RuntimeRequestFrameAdmission {
  const value = parseStrictJson(frame);
  const correlatedId = typeof value.id === "string" && UUID.test(value.id)
    ? value.id
    : null;
  if (
    !exactKeys(value, [
      "schemaVersion",
      "type",
      "id",
      "method",
      "deadlineAtMs",
      "params",
    ])
    || value.schemaVersion !== 1
    || value.type !== "request"
    || typeof value.id !== "string"
    || !UUID.test(value.id)
    || typeof value.method !== "string"
    || (
      !DESKTOP_RUNTIME_METHODS_V1.has(value.method as DesktopRuntimeMethodV1)
      && value.method !== DESKTOP_MOBILE_CONTROL_STATUS_REPORT_METHOD_V1
    )
    || typeof value.deadlineAtMs !== "string"
    || !/^[1-9][0-9]{0,15}$/.test(value.deadlineAtMs)
  ) {
    if (correlatedId) {
      return { kind: "invalid_request", id: correlatedId };
    }
    throw Object.assign(new Error("INVALID_INPUT"), { code: "INVALID_INPUT" });
  }
  const params = asRecord(value.params);
  const deadlineAtMs = Number(value.deadlineAtMs);
  if (!params || !Number.isSafeInteger(deadlineAtMs)) {
    return {
      kind: "invalid_request",
      id: value.id as string,
    };
  }
  if (isTeamVisualSourceMethod(value.method)) {
    try { parseTeamVisualSourceFrame(frame.toString("utf8")); validateTeamVisualSourceParams(value.method, params); }
    catch { return { kind: "invalid_request", id: value.id as string }; }
  }
  if (isTeamVisualMobileMethod(value.method)) {
    try { parseTeamVisualSourceFrame(frame.toString("utf8")); validateTeamVisualMobileParams(value.method, params); }
    catch { return { kind: "invalid_request", id: value.id as string }; }
  }
  if (value.method === TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD) {
    try { parseTeamVisualSourceFrame(frame.toString("utf8")); validateTeamVisualMobileDecisionDirectoryParams(params); }
    catch { return { kind: "invalid_request", id: value.id as string }; }
  }
  if (isTeamVisualMobileDecisionMethod(value.method)) {
    try { parseTeamVisualSourceFrame(frame.toString("utf8")); validateTeamVisualMobileDecisionParams(value.method, params); }
    catch { return { kind: "invalid_request", id: value.id as string }; }
  }
  if (value.method === DESKTOP_MOBILE_CONTROL_STATUS_REPORT_METHOD_V1) {
    const report = parseDesktopMobileControlStatusReportV1(params);
    if (!report) {
      return {
        kind: "invalid_request",
        id: value.id as string,
      };
    }
    return {
      kind: "mobile_control_status_report",
      request: {
        id: value.id as string,
        deadlineAtMs,
        report,
      },
    };
  }
  return {
    kind: "request",
    request: {
      id: value.id,
      method: value.method as DesktopRuntimeMethodV1,
      deadlineAtMs,
      params,
    },
  };
}

function parseDesktopMobileControlStatusReportV1(
  params: Record<string, unknown>,
): DesktopMobileControlStatusReportV1 | null {
  if (
    !exactKeys(params, ["schemaVersion", "reportSeq", "status"])
    || params.schemaVersion !== 1
    || !isPositiveU64(params.reportSeq)
  ) {
    return null;
  }
  const status = asRecord(params.status);
  if (
    !status
    || !exactKeys(status, [
      "schemaVersion",
      "bridgeOnline",
      "controlChannelOnline",
      "acceptsMobileControl",
      "hostReady",
      "runtimeReady",
      "remotelyControllable",
      "lastSeenAtMs",
      "localControlPolicyRevision",
      "controlStateSequence",
      "observationSequence",
      "observedAtMs",
      "validUntilMs",
      "hostGenerationId",
    ])
    || status.schemaVersion !== 1
    || typeof status.bridgeOnline !== "boolean"
    || typeof status.controlChannelOnline !== "boolean"
    || typeof status.acceptsMobileControl !== "boolean"
    || typeof status.hostReady !== "boolean"
    || typeof status.runtimeReady !== "boolean"
    || typeof status.remotelyControllable !== "boolean"
    || !isU64(status.lastSeenAtMs)
    || !isPositiveU64(status.localControlPolicyRevision)
    || !isPositiveU64(status.controlStateSequence)
    || !isPositiveU64(status.observationSequence)
    || !isPositiveU64(status.observedAtMs)
    || !isPositiveU64(status.validUntilMs)
    || typeof status.hostGenerationId !== "string"
    || !UUID.test(status.hostGenerationId)
  ) {
    return null;
  }
  const observedAtMs = BigInt(status.observedAtMs);
  const validUntilMs = BigInt(status.validUntilMs);
  const lastSeenAtMs = BigInt(status.lastSeenAtMs);
  if (
    validUntilMs <= observedAtMs
    || lastSeenAtMs > observedAtMs
    || (status.remotelyControllable && lastSeenAtMs === 0n)
    || (
      status.remotelyControllable
      && (
        !status.bridgeOnline
        || !status.controlChannelOnline
        || !status.acceptsMobileControl
        || !status.hostReady
        || !status.runtimeReady
      )
    )
  ) {
    return null;
  }
  return {
    schemaVersion: 1,
    reportSeq: params.reportSeq,
    status: {
      schemaVersion: 1,
      bridgeOnline: status.bridgeOnline,
      controlChannelOnline: status.controlChannelOnline,
      acceptsMobileControl: status.acceptsMobileControl,
      hostReady: status.hostReady,
      runtimeReady: status.runtimeReady,
      remotelyControllable: status.remotelyControllable,
      lastSeenAtMs: status.lastSeenAtMs,
      localControlPolicyRevision: status.localControlPolicyRevision,
      controlStateSequence: status.controlStateSequence,
      observationSequence: status.observationSequence,
      observedAtMs: status.observedAtMs,
      validUntilMs: status.validUntilMs,
      hostGenerationId: status.hostGenerationId,
    },
  };
}

function isPositiveU64(value: unknown): value is string {
  return isU64(value) && value !== "0";
}

function isU64(value: unknown): value is string {
  return typeof value === "string"
    && U64.test(value)
    && BigInt(value) <= MAX_U64;
}

function lengthPrefixed(body: Uint8Array): Buffer {
  const frame = Buffer.allocUnsafe(4 + body.byteLength);
  frame.writeUInt32BE(body.byteLength, 0);
  Buffer.from(body).copy(frame, 4);
  return frame;
}

function pushFrames(state: FrameReaderState, chunk: Buffer): void {
  state.buffer = state.buffer.length === 0
    ? Buffer.from(chunk)
    : Buffer.concat([state.buffer, chunk]);
  for (;;) {
    if (state.buffer.length < 4) return;
    const length = state.buffer.readUInt32BE(0);
    if (length < 1 || length > state.maxBytes) {
      throw new Error("desktop_runtime_ipc_frame_invalid");
    }
    if (state.buffer.length < 4 + length) return;
    const frame = state.buffer.subarray(4, 4 + length);
    state.buffer = state.buffer.subarray(4 + length);
    state.onFrame(frame);
  }
}

function randomGeneration(): bigint {
  const bytes = randomBytes(8);
  const value = bytes.readBigUInt64BE();
  bytes.fill(0);
  return value === 0n ? 1n : value;
}

function pipeProof(
  secret: Uint8Array,
  generation: bigint,
  role: "server" | "client",
  nonce: Uint8Array,
): Buffer {
  return createHmac("sha256", secret)
    .update(RUNTIME_PIPE_DOMAIN)
    .update("\0")
    .update(generation.toString(10))
    .update("\0")
    .update(role)
    .update("\0")
    .update(nonce)
    .digest();
}

function safeError(error: unknown): DesktopControlErrorShapeV1 {
  if (error instanceof DesktopRuntimeControlErrorV1) {
    return error.shape;
  }
  const value = error as Error & { code?: string };
  const code = isDesktopControlErrorCodeV1(value?.code)
    ? value.code
    : "RUNTIME_UNAVAILABLE";
  return desktopControlErrorShapeV1(
    code === "RUNTIME_UNAVAILABLE" ? "INTERNAL_ERROR" : code,
  );
}

export class DesktopRuntimeControlPortV1 {
  private readonly correlationInstance = randomBytes(16).toString("hex");
  private readonly now: () => number;
  private readonly generation: bigint;
  private readonly secret: Buffer;
  private readonly pipePath: string;
  private server: Server | null = null;
  private active: Socket | null = null;
  private activeWriter: SerializedSocketWriter | null = null;
  private readonly sockets = new Set<Socket>();
  private readonly writers = new Map<Socket, SerializedSocketWriter>();
  private connectionEpoch = 0n;
  private capabilityExported = false;
  private bootstrapConsumed = false;
  private destroyed = false;

  constructor(private readonly options: DesktopRuntimeControlPortOptions) {
    this.now = options.now ?? Date.now;
    this.generation = options.generation && options.generation > 0n
      ? options.generation
      : randomGeneration();
    this.secret = options.bootstrapSecret
      ? Buffer.from(options.bootstrapSecret)
      : randomBytes(32);
    if (this.secret.length !== 32) throw new Error("desktop_runtime_ipc_secret_invalid");
    this.pipePath = options.pipePath ??
      `\\\\.\\pipe\\codexpp-desktop-runtime-ipc-v1-${randomBytes(16).toString("hex")}`;
  }

  capability(): DesktopRuntimePipeCapabilityV1 {
    if (this.destroyed) throw new Error("desktop_runtime_ipc_port_destroyed");
    if (this.capabilityExported || this.bootstrapConsumed) {
      throw new Error("desktop_runtime_ipc_capability_consumed");
    }
    this.capabilityExported = true;
    return {
      pipePath: this.pipePath,
      generation: this.generation,
      bootstrapSecret: Buffer.from(this.secret),
    };
  }

  async start(): Promise<void> {
    if (this.destroyed) throw new Error("desktop_runtime_ipc_port_destroyed");
    if (this.server) return;
    const server = createServer(socket => this.accept(socket));
    this.server = server;
    await new Promise<void>((resolve, reject) => {
      const onError = (error: Error) => {
        server.off("listening", onListening);
        this.server = null;
        reject(error);
      };
      const onListening = () => {
        server.off("error", onError);
        resolve();
      };
      server.once("error", onError);
      server.once("listening", onListening);
      server.listen({
        path: this.pipePath,
        readableAll: false,
        writableAll: false,
      });
    });
  }

  async close(): Promise<void> {
    if (this.destroyed) return;
    this.destroyed = true;
    const server = this.server;
    const activeSocket = this.active;
    const activeContext = activeSocket
      ? this.transportContext(activeSocket, this.connectionEpoch)
      : null;
    this.server = null;
    this.active = null;
    this.activeWriter = null;
    for (const socket of this.sockets) {
      this.writers.get(socket)?.close();
      socket.destroy();
    }
    this.sockets.clear();
    this.writers.clear();
    this.secret.fill(0);
    if (activeContext) {
      await Promise.resolve(
        this.options.onHostDisconnected?.(activeContext),
      ).catch(() => undefined);
    }
    if (!server) return;
    await new Promise<void>(resolve => server.close(() => resolve()));
  }

  /**
   * Emits an already-normalized DesktopEventV1 to the one authenticated Host.
   * Returning false means no event was accepted; callers must treat continuity
   * as lost and require a new snapshot instead of silently dropping the event.
   */
  async publishEvent(
    event: unknown,
    expectedConnectionEpoch: bigint,
  ): Promise<boolean> {
    if (!asRecord(event)) throw new Error("desktop_runtime_ipc_event_invalid");
    if (
      expectedConnectionEpoch <= 0n
      || expectedConnectionEpoch !== this.connectionEpoch
    ) {
      return false;
    }
    const socket = this.active;
    const writer = this.activeWriter;
    if (!socket || !writer || socket.destroyed) return false;
    try {
      await writer.enqueue({ schemaVersion: 1, type: "event", event });
      return (
        this.active === socket
        && expectedConnectionEpoch === this.connectionEpoch
        && !socket.destroyed
      );
    } catch {
      socket.destroy();
      return false;
    }
  }

  /**
   * Drops the authenticated Host generation. Its bootstrap capability is
   * already consumed; reconnect requires a wholly new port generation.
   */
  disconnectActive(): void {
    this.active?.destroy();
  }

  private accept(socket: Socket): void {
    if (this.destroyed || this.bootstrapConsumed) {
      socket.destroy();
      return;
    }
    this.sockets.add(socket);
    socket.setNoDelay(true);
    const writer = new SerializedSocketWriter(socket);
    this.writers.set(socket, writer);
    // A failed write callback does not consume the socket's subsequent error
    // event. Keep the listener through close so EPIPE/ECONNRESET stays confined
    // to this Host generation instead of escaping into Electron's main process.
    socket.on("error", error => {
      writer.close(error);
      socket.destroy();
    });
    socket.once("end", () => {
      writer.close();
      socket.destroy();
    });
    const nonce = randomBytes(32);
    const state: FrameReaderState = {
      buffer: Buffer.alloc(0),
      maxBytes: MAX_BOOTSTRAP_FRAME_BYTES,
      authenticated: false,
      onFrame: frame => this.authenticate(socket, state, nonce, frame),
      requestChain: Promise.resolve(),
      controlReportChain: Promise.resolve(),
      visualSourceCloseChain: Promise.resolve(),
      pendingFrames: 0,
      pendingBytes: 0,
      requestIds: new Set(),
      connectionEpoch: null,
      mobileControlReportSeqHighWater: 0n,
    };
    const authTimer = setTimeout(() => {
      if (!state.authenticated) socket.destroy();
    }, 5_000);
    authTimer.unref?.();
    socket.on("data", chunk => {
      try {
        pushFrames(state, Buffer.from(chunk));
      } catch {
        socket.destroy();
      }
    });
    socket.once("close", () => {
      this.sockets.delete(socket);
      this.writers.delete(socket);
      writer.close();
      clearTimeout(authTimer);
      nonce.fill(0);
      state.buffer.fill(0);
      state.buffer = Buffer.alloc(0);
      state.requestIds.clear();
      if (this.active === socket) {
        const context = state.connectionEpoch === null
          ? null
          : this.transportContext(socket, state.connectionEpoch);
        this.active = null;
        this.activeWriter = null;
        if (context) {
          void Promise.resolve(
            this.options.onHostDisconnected?.(context),
          ).catch(() => undefined);
        }
      }
    });
    void writer.enqueue({
      v: 1,
      type: "challenge",
      nonce: nonce.toString("base64url"),
      proof: pipeProof(this.secret, this.generation, "server", nonce).toString("base64url"),
    }, MAX_BOOTSTRAP_FRAME_BYTES).catch(() => socket.destroy());
  }

  private authenticate(
    socket: Socket,
    state: FrameReaderState,
    nonce: Buffer,
    frame: Buffer,
  ): void {
    if (this.destroyed || this.bootstrapConsumed) {
      throw new Error("desktop_runtime_ipc_auth_consumed");
    }
    const proof = parseStrictJson(frame);
    if (!exactKeys(proof, ["v", "type", "generation", "proof"]) ||
      proof.v !== 1 || proof.type !== "proof" ||
      proof.generation !== this.generation.toString(10) ||
      typeof proof.proof !== "string" ||
      !/^[A-Za-z0-9_-]+$/.test(proof.proof)) {
      throw new Error("desktop_runtime_ipc_auth_invalid");
    }
    const actual = Buffer.from(proof.proof, "base64url");
    const expected = pipeProof(this.secret, this.generation, "client", nonce);
    const valid = actual.length === expected.length && timingSafeEqual(actual, expected);
    actual.fill(0);
    expected.fill(0);
    nonce.fill(0);
    if (!valid) throw new Error("desktop_runtime_ipc_auth_invalid");
    this.bootstrapConsumed = true;
    this.secret.fill(0);
    state.authenticated = true;
    const previous = this.active;
    this.connectionEpoch += 1n;
    const context = this.transportContext(
      socket,
      this.connectionEpoch,
    );
    state.connectionEpoch = context.connectionEpoch;
    this.active = socket;
    this.activeWriter = this.writers.get(socket) ?? null;
    if (previous !== socket) previous?.destroy();
    const activation = Promise.resolve(this.options.onHostConnected?.(context));
    state.requestChain = activation;
    state.controlReportChain = activation;
    state.visualSourceCloseChain = activation;
    void activation.catch(() => socket.destroy());
    state.maxBytes = DESKTOP_RUNTIME_MAX_FRAME_BYTES_V1;
    state.onFrame = requestFrame => {
      const bytes = requestFrame.byteLength;
      if (
        state.pendingFrames >= MAX_PENDING_RUNTIME_FRAMES
        || state.pendingBytes + bytes > MAX_PENDING_RUNTIME_BYTES
      ) {
        socket.destroy();
        return;
      }
      let admission: RuntimeRequestFrameAdmission;
      let requestId: string;
      try {
        admission = parseRuntimeRequestFrame(requestFrame);
        requestId = admission.kind === "invalid_request"
          ? admission.id
          : admission.request.id;
        if (state.requestIds.has(requestId)) {
          throw new Error("desktop_runtime_ipc_request_id_reused");
        }
        // Reserve the request ID when the frame is admitted, not when the
        // serialized dispatcher eventually reaches it. Otherwise two
        // pipelined frames can reuse one correlation ID and both dispatch.
        state.requestIds.add(requestId);
      } catch {
        socket.destroy();
        return;
      }
      state.pendingFrames += 1;
      state.pendingBytes += bytes;
      const ownedFrame = Buffer.from(requestFrame);
      // Status observations are the control plane keeping this exact Host
      // generation alive. A normal business mutation (notably turn.start)
      // may legitimately wait on the official desktop for tens of seconds;
      // serializing a five-second status report behind that mutation makes
      // the report expire and tears down the authorization/runtime pipes in
      // the middle of the user's send. Preserve ordering within each lane,
      // but never let a business request block the control-status lane.
      const isVisualSourceClose = admission.kind === "request" && (admission.request.method === "team.visual_source.close" || admission.request.method === "team.visual_mobile.close" || admission.request.method === "team.visual_mobile.decision_close");
      const previous = isVisualSourceClose ? state.visualSourceCloseChain : admission.kind === "mobile_control_status_report"
        ? state.controlReportChain
        : state.requestChain;
      const next = previous
        .then(() => {
          if (admission.kind === "request") {
            return this.handleRequest(socket, admission.request, state);
          }
          if (admission.kind === "mobile_control_status_report") {
            return this.handleMobileControlStatusReport(
              socket,
              admission.request,
              state,
            );
          }
          return this.handleInvalidRequest(socket, admission.id, state);
        })
        .catch(() => { socket.destroy(); })
        .finally(() => {
          state.requestIds.delete(requestId);
          ownedFrame.fill(0);
          state.pendingFrames -= 1;
          state.pendingBytes -= bytes;
        });
      if (isVisualSourceClose) {
        state.visualSourceCloseChain = next;
      } else if (admission.kind === "mobile_control_status_report") {
        state.controlReportChain = next;
      } else {
        state.requestChain = next;
      }
    };
  }

  private async handleInvalidRequest(
    socket: Socket,
    id: string,
    state: FrameReaderState,
  ): Promise<void> {
    const writer = this.writers.get(socket);
    const connectionEpoch = state.connectionEpoch;
    if (
      !writer
      || this.active !== socket
      || connectionEpoch === null
      || connectionEpoch !== this.connectionEpoch
      || socket.destroyed
    ) {
      return;
    }
    await writer.enqueue({
      schemaVersion: 1,
      type: "error",
      ref: id,
      error: desktopControlErrorShapeV1("INVALID_INPUT"),
    });
  }

  private async handleRequest(
    socket: Socket,
    request: ParsedRuntimeRequestFrame,
    state: FrameReaderState,
  ): Promise<void> {
    const id = request.id;
    const writer = this.writers.get(socket);
    const connectionEpoch = state.connectionEpoch;
    if (
      !writer
      || this.active !== socket
      || connectionEpoch === null
      || connectionEpoch !== this.connectionEpoch
    ) {
      return;
    }
    try {
      if (request.deadlineAtMs <= this.now()) {
        throw Object.assign(new Error("SOURCE_TIMEOUT"), { code: "SOURCE_TIMEOUT" });
      }
      const callbacks: Array<() => Promise<void>> = [];
      let collecting = true;
      const result = await this.options.dispatch(
        {
          id,
          method: request.method,
          deadlineAtMs: request.deadlineAtMs,
          params: request.params,
        },
        { ...this.transportContext(socket, connectionEpoch), responseAck: {
          connectionId: "pipe-" + this.correlationInstance + "-" + connectionEpoch,
          register: callback => {
            if (!collecting || typeof callback !== "function") throw new Error("response_ack_registration_closed");
            callbacks.push(callback);
          },
        } },
      );
      collecting = false;
      if (
        this.active !== socket
        || connectionEpoch !== this.connectionEpoch
        || socket.destroyed
      ) {
        return;
      }
      if (!desktopRuntimeResponseFitsFrameV1(id, result)) {
        throw Object.assign(
          new Error("RESPONSE_TOO_LARGE"),
          { code: "RESPONSE_TOO_LARGE" },
        );
      }
      await writer.enqueue({ schemaVersion: 1, type: "response", ref: id, result });
      // Execution cannot delay the ACK or change its result. Failed writes,
      // dispatch errors and oversized responses never enter this branch.
      for (const callback of callbacks) {
        void Promise.resolve().then(callback).catch(error => {
          try { this.options.onAfterResponseError?.(error); } catch { /* The response was already sent. */ }
        });
      }
    } catch (error) {
      if (
        !id
        || this.active !== socket
        || connectionEpoch !== this.connectionEpoch
        || socket.destroyed
      ) {
        socket.destroy();
        return;
      }
      await writer.enqueue({
        schemaVersion: 1,
        type: "error",
        ref: id,
        error: safeError(error),
      }).catch(() => socket.destroy());
    }
  }

  private async handleMobileControlStatusReport(
    socket: Socket,
    request: ParsedMobileControlStatusReportFrame,
    state: FrameReaderState,
  ): Promise<void> {
    const id = request.id;
    const writer = this.writers.get(socket);
    const connectionEpoch = state.connectionEpoch;
    if (
      !writer
      || this.active !== socket
      || connectionEpoch === null
      || connectionEpoch !== this.connectionEpoch
    ) {
      return;
    }
    try {
      if (request.deadlineAtMs <= this.now()) {
        throw Object.assign(
          new Error("SOURCE_TIMEOUT"),
          { code: "SOURCE_TIMEOUT" },
        );
      }
      const reportSequence = BigInt(request.report.reportSeq);
      if (
        reportSequence <= state.mobileControlReportSeqHighWater
        || !this.options.acceptMobileControlStatusReport
      ) {
        throw Object.assign(
          new Error("INVALID_INPUT"),
          { code: "INVALID_INPUT" },
        );
      }
      const accepted = await this.options.acceptMobileControlStatusReport(
        request.report,
        this.transportContext(socket, connectionEpoch),
      );
      if (!accepted) {
        throw Object.assign(
          new Error("INVALID_INPUT"),
          { code: "INVALID_INPUT" },
        );
      }
      if (
        this.active !== socket
        || connectionEpoch !== this.connectionEpoch
        || socket.destroyed
      ) {
        return;
      }
      state.mobileControlReportSeqHighWater = reportSequence;
      await writer.enqueue({
        schemaVersion: 1,
        type: "response",
        ref: id,
        result: {
          schemaVersion: 1,
          accepted: true,
          reportSeq: request.report.reportSeq,
          observationSequence:
            request.report.status.observationSequence,
        },
      });
    } catch (error) {
      if (
        this.active !== socket
        || connectionEpoch !== this.connectionEpoch
        || socket.destroyed
      ) {
        socket.destroy();
        return;
      }
      await writer.enqueue({
        schemaVersion: 1,
        type: "error",
        ref: id,
        error: safeError(error),
      }).catch(() => socket.destroy());
    }
  }

  private transportContext(
    socket: Socket,
    connectionEpoch: bigint,
  ): DesktopRuntimeTransportContextV1 {
    return {
      connectionEpoch,
      isCurrent: () => (
        !this.destroyed
        && this.active === socket
        && this.connectionEpoch === connectionEpoch
        && !socket.destroyed
      ),
    };
  }
}
