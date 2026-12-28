import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { readFile } from "node:fs/promises";
import { isAbsolute } from "node:path";
import { nativeTransportDiagnostic } from "./native-transport-diagnostic.js";

type JsonObject = Record<string, unknown>;
export type JsonRpcId = string | number;

/** Internal evidence observes the exact frame written to the owned stdio.
 * It is never an HTTP-body observation and never includes auth/account reads. */
export interface OfficialStdioObservation {
  written(frame: string): void;
}
export interface OfficialStdioIdentity {
  cli_sha256: string;
  process_identity_sha256: string;
}

export interface OfficialAppServerBridgeOptions {
  /** The original, fixed official CLI binary. */
  executable: string;
  cwd: string;
  /** Defaults to `app-server --stdio`; only tests should override this. */
  spawnArgs?: readonly string[];
  env?: NodeJS.ProcessEnv;
  host?: string;
  port?: number;
  bearerToken?: string;
  maxBodyBytes?: number;
  requestTimeoutMs?: number;
  /** History injection may wait for official thread preparation/compaction.
   * Internal budget only; never serialized into a native request. */
  historyRequestTimeoutMs?: number;
  /** Identify the calling client to the app server. */
  clientName?: string;
  clientTitle?: string;
  clientVersion?: string;
  /** Bounded local transport metadata, independent of raw protocol recording. */
  onTransportDiagnostic?: (detail: Record<string, unknown>) => void;
}

export interface JsonRpcNotification {
  jsonrpc?: "2.0";
  method: string;
  params?: JsonObject;
}

/** A JSON-RPC request initiated by app-server.  Unlike notifications it has
 * an id and the client must return a JSON-RPC response before the turn can
 * continue (for example `item/tool/call` or an approval request). */
export interface JsonRpcServerRequest {
  jsonrpc?: "2.0";
  id: JsonRpcId;
  method: string;
  params?: JsonObject;
}

interface JsonRpcResponse {
  jsonrpc?: "2.0";
  id?: JsonRpcId | null;
  result?: unknown;
  error?: JsonObject;
}

interface PendingRequest {
  resolve(value: unknown): void;
  reject(error: Error): void;
  timer: NodeJS.Timeout;
}

function object(value: unknown): value is JsonObject {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function errorMessage(value: unknown): string {
  return value instanceof Error ? value.message : String(value);
}

/** The release CLI hides its first WebSocket retry notification. Observe only
 * its exact capacity diagnostic, bound to the native turn and optional thread.
 * This is a local lifecycle signal, never an upstream protocol frame. */
export function nativeCapacityNotificationFromStderr(line: string): JsonRpcNotification | undefined {
  const text = line.replace(/\x1b\[[0-9;]*m/gu, "");
  const message = "Selected model is at capacity. Please try a different model.";
  const uuid = "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}";
  let threadId: string | undefined;
  let turnId: string | undefined;
  if (text.startsWith("{")) {
    let log: unknown;
    try { log = JSON.parse(text); } catch { return undefined; }
    if (!object(log) || log.target !== "codex_core::responses_retry" || !object(log.fields)
      || ![message, `stream disconnected before completion: ${message}`].includes(String(log.fields.sampling_error)) || typeof log.fields.message !== "string"
      || !log.fields.message.startsWith("stream disconnected - retrying sampling request")) return undefined;
    const spans = [log.span, ...(Array.isArray(log.spans) ? log.spans : [])];
    const span = spans.find(span => object(span) && typeof span.thread_id === "string");
    threadId = object(span) && typeof span.thread_id === "string" ? span.thread_id : undefined;
    turnId = typeof log.fields.turn_id === "string" ? log.fields.turn_id : undefined;
    if ((threadId !== undefined && !new RegExp(`^${uuid}$`, "u").test(threadId)) || !new RegExp(`^${uuid}$`, "u").test(turnId ?? "")) return undefined;
  } else {
    if (!text.includes("codex_core::responses_retry")
      || !text.includes("stream disconnected - retrying sampling request")
      || !(text.includes(`sampling_error=${message}`) || text.includes(`sampling_error=stream disconnected before completion: ${message}`))) return undefined;
    threadId = new RegExp(`\\bthread_id=\"?(${uuid})`, "u").exec(text)?.[1];
    turnId = new RegExp(`\\bturn_id=\"?(${uuid})`, "u").exec(text)?.[1];
    if (/\bthread_id=/u.test(text) && !threadId) return undefined;
  }
  if (!turnId) return undefined;
  return { method: "codexpp/transport/error", params: {
    ...(threadId ? { threadId } : {}), turnId, willRetry: true, error: { code: "server_overloaded", message },
  } };
}

/**
 * JSON-RPC line transport for the official `codex.exe app-server --stdio`.
 * It deliberately does not know anything about HTTP or the model payload.
 */
export class OfficialAppServerStdioClient {
  /** Native app-server emits readable reasoning as a first-class item. This
   * internal adapter marker does not alter the JSON-RPC or HTTP wire shape. */
  readonly preserveNativeReasoning = true;
  private child?: ChildProcessWithoutNullStreams;
  private nativePid?: number;
  private buffer = "";
  private nextId = 0;
  private readonly pending = new Map<JsonRpcId, PendingRequest>();
  private started = false;
  private closed = false;
  private executionIdentity?: OfficialStdioIdentity;
  private readonly serverRequestListeners = new Set<(request: JsonRpcServerRequest) => void>();
  private readonly notificationListeners = new Set<(notification: JsonRpcNotification) => void>();
  private readonly closeListeners = new Set<(reason: Error) => void>();
  private recordTransportDiagnostic(detail: Record<string,unknown>): void {
    try { this.options.onTransportDiagnostic?.({...detail,nativePid:this.nativePid,monotonicNs:process.hrtime.bigint().toString()}); } catch {}
  }

  /** Local process state only; does not infer success or permit RPC replay. */
  isClosed(): boolean { return this.closed; }

  /** Local lifecycle only; never sent as an app-server RPC or upstream event. */
  subscribeClose(listener: (reason: Error) => void): () => void {
    this.closeListeners.add(listener);
    return () => this.closeListeners.delete(listener);
  }

  constructor(
    private readonly options: OfficialAppServerBridgeOptions,
    private readonly onNotification: (notification: JsonRpcNotification) => void = () => {},
    onServerRequest: (request: JsonRpcServerRequest) => void = () => {},
  ) { this.serverRequestListeners.add(onServerRequest); }

  subscribeServerRequest(listener: (request: JsonRpcServerRequest) => void): () => void {
    this.serverRequestListeners.add(listener);
    return () => this.serverRequestListeners.delete(listener);
  }

  subscribe(listener: (notification: JsonRpcNotification) => void): () => void {
    this.notificationListeners.add(listener);
    return () => this.notificationListeners.delete(listener);
  }

  nativeIdentity(): OfficialStdioIdentity | undefined {
    return !this.closed && this.started && this.child?.pid && this.executionIdentity
      ? { ...this.executionIdentity } : undefined;
  }

  /** Send the response for an app-server initiated JSON-RPC request. */
  respondServerRequest(id: JsonRpcId, result?: unknown, error?: JsonObject): void {
    if (this.closed || !this.child || !this.child.stdin.writable) throw new Error("official_app_server_unavailable");
    const frame = error !== undefined
      ? JSON.stringify({ jsonrpc: "2.0", id, error }) + "\n"
      : JSON.stringify({ jsonrpc: "2.0", id, result: result ?? null }) + "\n";
    this.child.stdin.write(frame);
  }

  async start(): Promise<void> {
    if (this.started || this.closed) throw new Error("official_app_server_bridge_closed");
    if (!isAbsolute(this.options.executable) || !isAbsolute(this.options.cwd)) throw new Error("official_app_server_path_invalid");
    const childEnv = { ...process.env, ...this.options.env };
    delete childEnv.SERVER_ASSISTANT_TOKEN;
    // A parent IDE/test process may carry its own originator override. Let the
    // initialize.clientInfo identify this client instead.
    for (const key of Object.keys(childEnv)) {
      if (key.toUpperCase() === "CODEX_INTERNAL_ORIGINATOR_OVERRIDE") delete childEnv[key];
    }
    // First-release WebSocket capacity errors may have no JSON-RPC event.
    // Native terminal transport failures are INFO records. Enable this target
    // only when a metadata sink exists; never enable raw HTTP/header tracing.
    childEnv.RUST_LOG = [childEnv.RUST_LOG, "codex_core::responses_retry=warn",
      ...(this.options.onTransportDiagnostic ? ["codex_core::session::turn=info"] : [])].filter(Boolean).join(",");
    const cliSha256 = createHash("sha256").update(await readFile(this.options.executable)).digest("hex");
    const child = this.child = spawn(this.options.executable, [...(this.options.spawnArgs ?? ["app-server", "--stdio"])], {
      cwd: this.options.cwd,
      env: childEnv,
      stdio: "pipe",
      windowsHide: true,
      shell: false,
    });
    this.nativePid = child.pid;
    this.executionIdentity = { cli_sha256: cliSha256,
      process_identity_sha256: createHash("sha256").update(JSON.stringify([child.pid, cliSha256, randomUUID()])).digest("hex") };
    child.stdout.setEncoding("utf8");
    child.stdout.on("data", (chunk: string) => {
      this.buffer += chunk;
      for (;;) {
        const newline = this.buffer.indexOf("\n");
        if (newline < 0) break;
        const rawLine = this.buffer.slice(0, newline + 1);
        const line = rawLine.slice(0, -1).replace(/\r$/u, "");
        this.buffer = this.buffer.slice(newline + 1);
        if (!line.trim()) continue;
        try { this.receive(JSON.parse(line) as JsonRpcResponse | JsonRpcNotification); }
        catch { this.close(new Error("official_app_server_invalid_json")); return; }
      }
    });
    let stderrBuffer = "";
    child.stderr.setEncoding("utf8");
    child.stderr.on("data", (chunk: string) => {
      stderrBuffer += chunk;
      for (;;) {
        const newline = stderrBuffer.indexOf("\n");
        if (newline < 0) break;
        const line = stderrBuffer.slice(0, newline);
        stderrBuffer = stderrBuffer.slice(newline + 1);
        const transportFailure = nativeTransportDiagnostic(line);
        if (transportFailure) {
          this.recordTransportDiagnostic(transportFailure);
        }
        const capacity = nativeCapacityNotificationFromStderr(line);
        if (capacity) this.receive(capacity);
      }
      // Diagnostics are not a body cache. Never retain unbounded stderr.
      if (stderrBuffer.length > 65536) stderrBuffer = "";
    });
    child.once("error", error => {
      const code=(error as NodeJS.ErrnoException).code;
      this.recordTransportDiagnostic({event:"native_process_error",code:typeof code==="string"&&/^[A-Z0-9_]{1,80}$/u.test(code)?code:"process_error"});
      this.close(error);
    });
    child.once("exit", (code, signal) => {
      this.recordTransportDiagnostic({event:"native_process_exit",exitCode:code,signal});
      this.close(Object.assign(new Error("official_app_server_exited"), { statusCode: 502 }));
    });
    const initialized = await this.request("initialize", {
      clientInfo: {
        name: this.options.clientName ?? "server-assistant",
        title: this.options.clientTitle ?? "Server Assistant",
        version: this.options.clientVersion ?? "1.0.0",
      },
      capabilities: { experimentalApi: true },
    });
    if (!object(initialized)) throw new Error("official_app_server_initialize_invalid");
    this.notify("initialized");
    this.started = true;
  }

  request(method: string, params: JsonObject = {}, observation?: OfficialStdioObservation): Promise<unknown> {
    if (this.closed || !this.child || !this.child.stdin.writable) return Promise.reject(new Error("official_app_server_unavailable"));
    // Official app-server method names are path-like but preserve camel-case
    // segments such as `account/rateLimits/read`.
    if (!/^[a-z][A-Za-z0-9_/-]{1,100}$/u.test(method)) return Promise.reject(new Error("official_app_server_method_invalid"));
    const id = ++this.nextId;
    const frame = JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n";
    const timeoutMs = method === "thread/inject_items"
      // History injection may include native compaction and a serialized
      // session handoff. Keep it within the existing 330-second compaction
      // budget; this is an internal wait only and never changes the JSON/RPC
      // request or authorizes a retry.
      ? this.options.historyRequestTimeoutMs ?? this.options.requestTimeoutMs ?? 330_000
      : this.options.requestTimeoutMs ?? 30_000;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error("official_app_server_request_timeout"));
      }, timeoutMs);
      timer.unref();
      this.pending.set(id, { resolve, reject, timer });
      try { this.child!.stdin.write(frame); observation?.written(frame); }
      catch (error) { clearTimeout(timer); this.pending.delete(id); reject(error instanceof Error ? error : new Error(String(error))); }
    });
  }

  notify(method: string, params: JsonObject = {}): void {
    if (this.closed || !this.child || !this.child.stdin.writable) throw new Error("official_app_server_unavailable");
    const frame = JSON.stringify({ jsonrpc: "2.0", method, params }) + "\n";
    this.child.stdin.write(frame);
  }

  close(reason = new Error("official_app_server_closed")): void {
    if (this.closed) return;
    this.closed = true;
    for (const pending of this.pending.values()) { clearTimeout(pending.timer); pending.reject(reason); }
    this.pending.clear();
    this.buffer = "";
    // Process teardown is a local lifecycle failure, not an official frame.
    // Finish already admitted streams even if exit races the turn/started
    // notification. Never replay the lost RPC or infer tool execution state.
    const code = /^official_app_server_[a-z0-9_]+$/u.test(reason.message)
      ? reason.message : "official_app_server_transport_closed";
    const failure = { method: "codexpp/transport/error", params: { error: { code, message: code } } };
    for (const listener of [...this.notificationListeners]) {
      try { listener(failure); } catch { /* One observer cannot strand other streams. */ }
    }
    for (const listener of this.closeListeners) {
      try { listener(reason); } catch { /* A cleanup observer cannot prevent process teardown. */ }
    }
    this.closeListeners.clear();
    this.serverRequestListeners.clear();
    this.notificationListeners.clear();
    this.child?.kill();
    this.child = undefined;
  }

  private receive(frame: JsonRpcResponse | JsonRpcNotification | JsonRpcServerRequest): void {
    // A server request has both an id and a method.  Handle it before the
    // pending-response branch; treating it as an unknown response would drop
    // the request and leave the official turn waiting forever.
    if (object(frame) && (typeof frame.id === "number" || typeof frame.id === "string") && typeof frame.method === "string") {
      const request = frame as unknown as JsonRpcServerRequest;
      for (const listener of this.serverRequestListeners) {
        try { listener({ jsonrpc: "2.0", id: request.id, method: request.method, params: object(request.params) ? request.params : {} }); }
        catch { /* One observer must not break the stdio reader. */ }
      }
      return;
    }
    if (object(frame) && (typeof frame.id === "number" || typeof frame.id === "string")) {
      const pending = this.pending.get(frame.id);
      if (!pending) return;
      this.pending.delete(frame.id); clearTimeout(pending.timer);
      if (object(frame.error)) pending.reject(new Error(typeof frame.error.message === "string" ? frame.error.message : "official_app_server_request_failed"));
      else pending.resolve(frame.result);
      return;
    }
    if (object(frame) && typeof frame.method === "string") {
      const notification = { jsonrpc: "2.0" as const, method: frame.method, params: object(frame.params) ? frame.params : {} };
      this.onNotification(notification);
      for (const listener of this.notificationListeners) {
        try { listener(notification); } catch { /* observers cannot break stdio */ }
      }
    }
  }
}
