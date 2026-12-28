import { createHash } from "node:crypto";
import { open, realpath } from "node:fs/promises";
import { isAbsolute, relative, resolve, sep } from "node:path";
import type { OfficialAppServerResponsesTransport } from "./official-app-server-responses-adapter.js";
import type { NativeStdioCapture } from "./official-app-server-native-evidence.js";
import { assistantNativeRequiredFailure } from "./official-app-server-native-protocol.js";
import { officialInputHistory } from "./official-app-server-history.js";
import { compactErrorMetadata, type CompactErrorMetadata } from "./native-compaction-error-metadata.js";
import { withoutAutomaticRetries, ASSISTANT_NO_RETRY_PROVIDER } from "./assistant-no-retry-policy.js";
import { currentLiteInstructions } from './current-lite-instructions.js';
import { leadingLiteToolCatalog } from './current-lite-tool-catalog.js';

type Json = Record<string, unknown>;
const MAX_BYTES = 128 * 1024 * 1024;
const MAX_ROLLOUT = 512 * 1024 * 1024;
const OFFICIAL_BASE = "https://chatgpt.com/backend-api/codex";
const object = (value: unknown): value is Json => value !== null && typeof value === "object" && !Array.isArray(value);
const failure = (code: string, statusCode = 502) => Object.assign(new Error(code), { code, statusCode });
const id = (value: unknown): value is string => typeof value === "string" && /^[a-zA-Z0-9_-]{1,256}$/.test(value);

/** Preserve an actual structured provider rejection. A generic 502 would make
 * the caller retry a deterministic 400 without changing the invalid history. */
export function officialCompactFailure(nativeError: Json): Error {
  const message = typeof nativeError.message === "string" ? nativeError.message : "";
  if (message.length <= 64 * 1024) {
    const first = message.indexOf("{"), last = message.lastIndexOf("}");
    if (first >= 0 && last > first) try {
      const response: unknown = JSON.parse(message.slice(first, last + 1));
      if (object(response) && object(response.error) && Number.isInteger(response.status)
        && Number(response.status) >= 400 && Number(response.status) <= 599
        && typeof response.error.code === "string" && /^[a-z][a-z0-9_]{1,79}$/.test(response.error.code)
        && typeof response.error.message === "string") {
        return Object.assign(new Error(response.error.message), { code: response.error.code,
          statusCode: Number(response.status), officialError: response.error });
      }
    } catch { /* Unstructured native errors retain their existing fallback. */ }
  }
  return failure("official_compact_native_failed");
}

export interface OfficialCompactOptions {
  disableAutomaticRetries?: boolean;
  useCliHeaders?: boolean;
  responsesTransport?: "websocket" | "http";
  nativeHome: string;
  cwd: string;
  /** Checks the launcher-owned official identity, never request metadata. */
  assertCurrent(): void;
  timeoutMs?: number;
  /** Native execution has the same five-minute budget as manual compaction;
   * preparation must not consume that budget. */
  executionTimeoutMs?: number;
  /** Hold the session owner until cancellation reaches a native terminal. */
  cancellationTimeoutMs?: number;
  onCleanupDeferred?(threadId: string, reason: string): void;
  /** Local counts/digests only; a logging failure must not block continuity. */
  onHistoryFallback?(detail: Json): void;
  /** Native enum/code only: never log history, opaque packets or credentials. */
  onNativeFailure?(detail: { threadId: string; turnId: string; category: string; diagnostics?: CompactErrorMetadata[] }): void;
}

function input(request: Json): { model: string; items: Json[]; instructions?: string; tools: Json[] } {
  if (typeof request.model !== "string" || !request.model.trim() || request.model !== request.model.trim()
    || request.model.length > 256 || !Array.isArray(request.input) || request.input.length === 0
    || request.stream === true || request.previous_response_id != null || request.background === true
    || request.instructions !== undefined && typeof request.instructions !== "string") throw failure("official_compact_input_invalid", 400);
  const items: Json[] = [];
  for (const [index, item] of request.input.entries()) {
    if (!object(item) || item.type !== undefined && typeof item.type !== "string") throw failure("official_compact_item_invalid", 400);
    if (item.type === undefined && !["user", "assistant", "developer", "system"].includes(String(item.role))) throw failure("official_compact_item_invalid", 400);
    if (item.type === "compaction_trigger") {
      if (index !== request.input.length - 1) throw failure("official_compact_trigger_invalid", 400);
      continue; // The native compact operation supplies its own control item.
    }
    // Official Responses accepts message shorthand; native ResponseItem does
    // not. Add only its discriminator, keeping all content/metadata intact.
    const typed = item.type === undefined ? { ...item, type: "message" } : item;
    const projected = officialInputHistory([typed])[0] as Json;
    items.push(...(projected.type === "message" && typeof projected.content === "string"
      ? [{ ...projected, content: [{ type: projected.role === "assistant" ? "output_text" : "input_text", text: projected.content }] }]
      : [projected]));
  }
  if (!items.length || Buffer.byteLength(JSON.stringify(items)) > MAX_BYTES) throw failure("official_compact_input_too_large", 413);
  const tools = request.tools === undefined ? [] : request.tools;
  if (!Array.isArray(tools) || tools.some(item => !object(item) || typeof item.type !== "string")) {
    throw failure("official_compact_tools_invalid", 400);
  }
  return { model: request.model, items, tools: structuredClone(tools),
    ...(request.instructions === undefined ? {} : { instructions: request.instructions as string }) };
}

interface Snapshot { path: string; dev: number; ino: number; size: number; digest: string }
async function inspectHistory<T>(read: () => Promise<T> | T): Promise<T> {
  try { return await read(); }
  catch (error) {
    const wrapped = error instanceof Error ? error : failure("official_compact_rollout_invalid");
    throw Object.assign(wrapped, {historyInspectionFailed:true});
  }
}

/** Read only the fresh thread's native file, under its launcher-owned home.
 * Prefix hashes prevent accepting a replaced/truncated/reused rollout. */
async function rollout(home: string, reported: unknown, previous?: Snapshot): Promise<{ snapshot: Snapshot; bytes: Buffer }> {
  if (typeof reported !== "string" || !isAbsolute(reported)) throw failure("official_compact_rollout_path_invalid");
  const root = await realpath(home), path = await realpath(reported);
  const rel = relative(root, path);
  if (!rel || rel === ".." || rel.startsWith(`..${sep}`) || isAbsolute(rel)) throw failure("official_compact_rollout_path_invalid");
  if (previous && resolve(path).toLowerCase() !== resolve(previous.path).toLowerCase()) throw failure("official_compact_rollout_changed");
  const file = await open(path, "r");
  try {
    const before = await file.stat();
    if (!before.isFile() || before.size > MAX_ROLLOUT || previous && (before.dev !== previous.dev || before.ino !== previous.ino || before.size < previous.size)) throw failure("official_compact_rollout_changed");
    const prefixSize = previous?.size ?? before.size;
    const hash = createHash("sha256"), chunk = Buffer.alloc(64 * 1024);
    for (let at = 0; at < prefixSize;) {
      const { bytesRead } = await file.read(chunk, 0, Math.min(chunk.length, prefixSize - at), at);
      if (!bytesRead) throw failure("official_compact_rollout_changed");
      hash.update(chunk.subarray(0, bytesRead)); at += bytesRead;
    }
    const digest = hash.digest("hex");
    if (previous && digest !== previous.digest) throw failure("official_compact_rollout_changed");
    const offset = previous?.size ?? 0, bytes = Buffer.alloc(before.size - offset);
    for (let at = 0; at < bytes.length;) {
      const { bytesRead } = await file.read(bytes, at, bytes.length - at, offset + at);
      if (!bytesRead) throw failure("official_compact_rollout_changed");
      at += bytesRead;
    }
    const after = await file.stat();
    if (after.size !== before.size || after.mtimeMs !== before.mtimeMs || after.ino !== before.ino
      || bytes.length && bytes.at(-1) !== 10) throw failure("official_compact_rollout_unsettled");
    return { snapshot: { path, size: before.size, dev: before.dev, ino: before.ino, digest }, bytes };
  } finally { await file.close(); }
}

function rows(bytes: Buffer): Json[] {
  return bytes.toString("utf8").split("\n").filter(line => line.trim()).map(line => {
    const parsed: unknown = JSON.parse(line);
    if (!object(parsed)) throw failure("official_compact_rollout_invalid");
    return parsed;
  });
}

function usage(value: unknown): Json {
  if (!object(value)) throw failure("official_compact_usage_unconfirmed");
  const result = {
    input_tokens: value.input_tokens ?? value.inputTokens,
    output_tokens: value.output_tokens ?? value.outputTokens,
    total_tokens: value.total_tokens ?? value.totalTokens,
    input_tokens_details: { cached_tokens: value.cached_input_tokens ?? value.cachedInputTokens ?? 0 },
    output_tokens_details: { reasoning_tokens: value.reasoning_output_tokens ?? value.reasoningOutputTokens ?? 0 },
  };
  if (![result.input_tokens, result.output_tokens, result.total_tokens, result.input_tokens_details.cached_tokens,
    result.output_tokens_details.reasoning_tokens].every(n => Number.isSafeInteger(n) && Number(n) >= 0)
    || Number(result.total_tokens) !== Number(result.input_tokens) + Number(result.output_tokens)) throw failure("official_compact_usage_unconfirmed");
  return result;
}

export function nativeCompactResult(bytes: Buffer, threadId: string, turnId: string, completed: Json): Json {
  const responseId = completed.responseId;
  if (!id(responseId) || completed.threadId !== threadId || completed.turnId !== turnId) throw failure("official_compact_response_mismatch");
  const matches = rows(bytes).filter(row => row.type === "compacted" && object(row.payload) && row.payload.compaction_response_id === responseId);
  if (matches.length !== 1) throw failure("official_compact_checkpoint_unconfirmed");
  const payload = matches[0].payload as Json, record = payload.latest_token_usage_record;
  if (!object(record) || record.thread_id !== threadId || record.session_id !== threadId || record.turn_id !== turnId
    || record.root_turn_id !== turnId || record.response_id !== responseId || !object(payload.resume_metadata)
    || payload.resume_metadata.last_started_turn_id !== turnId) throw failure("official_compact_checkpoint_mismatch");
  const actualUsage = usage(record.usage);
  if (JSON.stringify(actualUsage) !== JSON.stringify(usage(completed.usage))) throw failure("official_compact_usage_mismatch");
  const output = payload.replacement_history;
  if (!Array.isArray(output) || !output.every(object)) throw failure("official_compact_checkpoint_invalid");
  const checkpoints = output.filter(item => item.type === "compaction");
  if (checkpoints.length !== 1 || typeof checkpoints[0].encrypted_content !== "string" || !checkpoints[0].encrypted_content) throw failure("official_compact_checkpoint_invalid");
  const result = { id: responseId, object: "response.compaction", output, usage: actualUsage };
  if (Buffer.byteLength(JSON.stringify(result)) > MAX_BYTES) throw failure("official_compact_output_too_large", 413);
  return result;
}

/** Reuses the existing official stdio transport. No HTTP sender, OAuth header,
 * raw gateway, ordinary turn/start, retries, or fallback are available here. */
export async function compactOfficialHistory(transport: OfficialAppServerResponsesTransport, request: Json,
  options: OfficialCompactOptions, externalSignal?: AbortSignal, nativeCapture?: NativeStdioCapture): Promise<Json> {
  const prepared = input(request);
  const currentInstructions = transport.nativeRawToolCatalog === true && transport.ensureCurrentInstructions ? currentLiteInstructions(request) : undefined;
  const leadingTools = transport.nativeRawToolCatalog === true ? leadingLiteToolCatalog(request) : undefined;
  if (leadingTools) prepared.tools = structuredClone(leadingTools.tools) as Json[];
  if (currentInstructions || leadingTools?.consume) prepared.items = prepared.items.filter((_, index) =>
    !(index === 0 && leadingTools?.consume) && !currentInstructions?.indexes.includes(index));
  options.assertCurrent();
  const abort = new AbortController();
  let timeout: ReturnType<typeof setTimeout>;
  const armTimeout = (ms: number) => {
    clearTimeout(timeout);
    timeout = setTimeout(() => abort.abort(failure("official_compact_timeout", 504)), ms);
    timeout.unref();
  };
  armTimeout(options.timeoutMs ?? 120_000);
  const signal = externalSignal ? AbortSignal.any([abort.signal, externalSignal]) : abort.signal;
  const guard = () => {
    signal.throwIfAborted();
    if (transport.isClosed?.()) throw failure("official_app_server_transport_closed");
    options.assertCurrent();
  };
  const ownerTimer = setInterval(() => { try { guard(); } catch (error) { abort.abort(error); } }, 250);
  ownerTimer.unref();
  const bounded = async <T>(pending: Promise<T>): Promise<T> => {
    guard();
    let fail!: () => void;
    try {
      return await Promise.race([pending, new Promise<never>((_, reject) => {
        fail = () => reject(signal.reason); signal.addEventListener("abort", fail, { once: true });
        if (signal.aborted) fail();
      })]);
    } finally { signal.removeEventListener("abort", fail); }
  };
  const rpc = async (method: string, params: Json) => {
    guard(); const value = await bounded(nativeCapture ? nativeCapture.request(method, params) : transport.request(method, params)); guard(); return value;
  };
  let threadId: string | undefined, turnId: string | undefined, dispatched = false, terminal = false, ownedFresh = false;
  let resolveTerminal!: () => void;
  const terminalObserved = new Promise<void>(resolve => { resolveTerminal = resolve; });
  let unsubscribe = () => {}, unsubRequest = () => {}, releaseReadOwner = () => {};
  try {
    const threadParams = {
      model: prepared.model, modelProvider: "openai", cwd: options.cwd,
      approvalPolicy: "never", sandbox: "read-only", environments: [], historyMode: "legacy",
      experimentalRawEvents: true, ephemeral: false,
      ...(prepared.instructions === undefined ? {} : { baseInstructions: prepared.instructions }),
      ...(currentInstructions?.config ?? {}),
      ...(transport.nativeRawToolCatalog === true ? { dynamicTools: [{ type: "rawCatalog", tools: prepared.tools }] } : {}),
      // Fresh thread overrides any inherited raw loopback base. Rust still
      // owns authentication, native retry/HTTP/TLS and the existing proxy env.
      config: { openai_base_url: OFFICIAL_BASE },
    };
    const started = await rpc("thread/start", options.disableAutomaticRetries ? withoutAutomaticRetries(threadParams, options.responsesTransport, options.useCliHeaders) : threadParams);
    const thread = object(started) && object(started.thread) ? started.thread : undefined;
    if (!thread || !id(thread.id)) throw failure("official_compact_thread_invalid");
    threadId = thread.id;
    releaseReadOwner = transport.retainThreadForRead?.(threadId) ?? (() => {});
    const expectedProvider = options.disableAutomaticRetries ? ASSISTANT_NO_RETRY_PROVIDER : "openai";
    if (!object(started) || started.model !== prepared.model || thread.model !== prepared.model || thread.modelProvider !== expectedProvider) throw failure("official_compact_model_mismatch");
    if (!object(thread.status) || thread.status.type !== "idle" || !Array.isArray(thread.turns) || thread.turns.length) throw failure("official_compact_thread_not_fresh");
    nativeCapture?.setThread(threadId);
    nativeCapture?.setInput(prepared.items, []);
    // Restore the caller's complete tool pairs before native history injection,
    // exactly as a normal continuation does. The map is local to the DLL.
    if (transport.restoreRequestMappings) {
      await bounded(transport.restoreRequestMappings(threadId, prepared.items, prepared.tools));
      guard();
    }
    // Reuse native typed history injection; no projection into chat text.
    for (let index = 0; index < prepared.items.length;) {
      const batch: Json[] = []; let bytes = 2;
      do { const item = prepared.items[index++]; batch.push(item); bytes += Buffer.byteLength(JSON.stringify(item)) + 1; }
      while (index < prepared.items.length && bytes < 1024 * 1024);
      await rpc("thread/inject_items", { threadId, items: batch });
    }
    const beforeRead = await rpc("thread/read", { threadId, includeTurns: false });
    const beforeThread = object(beforeRead) && object(beforeRead.thread) ? beforeRead.thread : undefined;
    if (!beforeThread || beforeThread.id !== threadId) throw failure("official_compact_thread_mismatch");
    const before = await bounded(inspectHistory(async () => {
      const value = await rollout(options.nativeHome, beforeThread.path);
      const metadata = rows(value.bytes).find(row => row.type === "session_meta")?.payload;
      if (!object(metadata) || (metadata.id ?? metadata.session_id) !== threadId || metadata.model_provider !== expectedProvider) throw failure("official_compact_rollout_identity_mismatch");
      return value;
    }));
    ownedFresh = true;
    let response: Json | undefined;
    const nativeErrors: CompactErrorMetadata[] = [];
    let lastNativeFailure: Json | undefined;
    // Match the same explicit native capacity signals as ordinary generation.
    // This changes only local cancellation/error delivery, never provider JSON.
    const isCapacity = (error: Json) => error.codexErrorInfo === "serverOverloaded"
      || error.code === "server_overloaded"
      || error.message === "Selected model is at capacity. Please try a different model."
      || error.additionalDetails === "Selected model is at capacity. Please try a different model."
      || error.additionalDetails === "stream disconnected before completion: Selected model is at capacity. Please try a different model.";
    const nativeFailure = (error: Json) => isCapacity(error)
      ? Object.assign(new Error(typeof error.message === "string" ? error.message : "server_overloaded"), {
        code: typeof error.code === "string" ? error.code : "server_overloaded", statusCode: 429, officialError: error,
      }) : officialCompactFailure(error);
    let finish!: () => void, reject!: (error: unknown) => void;
    const done = new Promise<void>((resolve, fail) => { finish = resolve; reject = fail; });
    // Attach before sending; fast native notifications can precede RPC ack.
    unsubscribe = transport.subscribe(notification => {
      const p = object(notification.params) ? notification.params : {}, turn = object(p.turn) ? p.turn : {};
      // The stderr bridge may have an exact turn ID but no thread ID. Do not
      // accept an unbound signal or a capacity event from another request.
      const boundTransportError = notification.method === "codexpp/transport/error"
        && p.threadId === undefined && turnId !== undefined && p.turnId === turnId;
      if (p.threadId !== threadId && !boundTransportError) return;
      // Cancellation is already active here. Observe its terminal before guard
      // rejects, otherwise finally could release the session while it runs.
      if (notification.method === "turn/completed" && turnId && turn.id === turnId) {
        terminal = true;
        resolveTerminal();
      }
      try {
        guard();
        if (notification.method === "turn/started") {
          if (!id(turn.id) || turnId && turnId !== turn.id) throw failure("official_compact_turn_mismatch");
          turnId = turn.id;
          nativeCapture?.setTurn(turnId);
        } else if ((notification.method === "error" || notification.method === "codexpp/transport/error")
          && (!p.turnId || p.turnId === turnId || !turnId && id(p.turnId))) {
          if (object(p.error)) lastNativeFailure = p.error;
          const metadata = compactErrorMetadata(object(p.error) ? p.error : {});
          if (metadata && nativeErrors.length < 4) nativeErrors.push(metadata);
          if (object(p.error) && (isCapacity(p.error) || options.disableAutomaticRetries && p.willRetry === true)) {
            if (!turnId && id(p.turnId)) turnId = p.turnId;
            options.onNativeFailure?.({ threadId: threadId!, turnId: turnId ?? "", category: isCapacity(p.error) ? "serverOverloaded" : "automaticRetryDisabled",
              ...(nativeErrors.length ? { diagnostics: nativeErrors } : {}) });
            const error = nativeFailure(p.error);
            // Abort the pending RPC too: the first capacity event can arrive
            // before compact/start is acknowledged. finally interrupts once
            // and holds the existing FIFO until terminal/drain timeout.
            abort.abort(error);
            reject(error);
          }
        } else if (notification.method === "rawResponse/completed") {
          if (!turnId || p.turnId !== turnId || response) throw failure("official_compact_response_mismatch");
          response = p;
          nativeCapture?.observe(notification);
        } else if (notification.method === "turn/completed") {
          if (!turnId || turn.id !== turnId) throw failure("official_compact_turn_mismatch");
          terminal = true;
          nativeCapture?.observe(notification);
          if (turn.status !== "completed" || turn.error) {
            const error = object(turn.error) ? turn.error : {};
            const info = error.codexErrorInfo;
            const category = typeof info === "string" ? info : object(info) ? Object.keys(info).join(",")
              : typeof error.code === "string" ? error.code : String(turn.status);
            const terminalMetadata = compactErrorMetadata(error);
            if (terminalMetadata && !nativeErrors.some(item => item.messageSha256 === terminalMetadata.messageSha256)) nativeErrors.push(terminalMetadata);
            options.onNativeFailure?.({ threadId: threadId!, turnId, category: category.replace(/[^a-zA-Z0-9_,.-]/g, "_").slice(0, 160),
              ...(nativeErrors.length ? { diagnostics: nativeErrors } : {}) });
            const reportedFailure = nativeFailure(error);
            throw "officialError" in reportedFailure || !lastNativeFailure ? reportedFailure : nativeFailure(lastNativeFailure);
          }
          finish();
        }
      } catch (error) { reject(error); }
    });
    unsubRequest = transport.subscribeServerRequest?.(request => {
      if (object(request.params) && request.params.threadId === threadId) reject(failure("official_compact_unexpected_server_request"));
    }) ?? (() => {});
    // Observe rejection immediately even if the acknowledgement is delayed.
    void done.catch(() => {});
    if (nativeCapture && !await nativeCapture.identityMatches()) {
      nativeCapture.invalidate();
      if (nativeCapture.selection.admission.claims.require_domain) throw assistantNativeRequiredFailure();
      if (nativeCapture.selection.selected === "native") throw failure("official_compact_native_selection_changed_before_dispatch");
    }
    guard();
    armTimeout(options.executionTimeoutMs ?? 300_000);
    dispatched = true;
    await rpc("thread/compact/start", { threadId });
    await bounded(done); guard();
    if (!turnId || !response) throw failure("official_compact_response_unconfirmed");
    const afterRead = await rpc("thread/read", { threadId, includeTurns: true });
    const afterThread = object(afterRead) && object(afterRead.thread) ? afterRead.thread : undefined;
    if (!afterThread || afterThread.id !== threadId || !object(afterThread.status) || afterThread.status.type !== "idle") throw failure("official_compact_thread_unsettled");
    const after = await bounded(inspectHistory(() => rollout(options.nativeHome, afterThread.path, before.snapshot)));
    const result = await inspectHistory(() => nativeCompactResult(after.bytes, threadId!, turnId!, response!)); guard();
    return result;
  } catch (error) {
    const wrapped = error instanceof Error ? error : failure("official_compact_failed");
    throw Object.assign(wrapped, { generation_outcome: dispatched ? "unknown" : "not_started" });
  } finally {
    clearTimeout(timeout!); clearInterval(ownerTimer);
    if (threadId) {
      try {
        options.assertCurrent();
        if (!ownedFresh) options.onCleanupDeferred?.(threadId, "native_compact_thread_identity_unconfirmed");
        else if (dispatched && !terminal) {
          // Do not detach the terminal observer or release FIFO after merely
          // writing interrupt. Its RPC acknowledgement is not turn completion.
          if (turnId && !transport.isClosed?.()) {
            let drainTimer: ReturnType<typeof setTimeout> | undefined;
            try {
              void transport.request("turn/interrupt", { threadId, turnId }).catch(() => {});
              await Promise.race([terminalObserved, new Promise<void>(resolve => {
                drainTimer = setTimeout(resolve, options.cancellationTimeoutMs ?? 2_000);
              })]);
            } finally { clearTimeout(drainTimer); }
          }
          if (!terminal) options.onCleanupDeferred?.(threadId, "native_compact_outcome_unknown");
        }
        if (ownedFresh && terminal) {
          // Only the fresh thread created above is eligible. Native owns its
          // database/rollout deletion; never recursively remove a home/path.
          let cleanupTimer: ReturnType<typeof setTimeout> | undefined;
          try {
            await Promise.race([transport.request("thread/delete", { threadId }), new Promise<never>((_, reject) => {
              cleanupTimer = setTimeout(() => reject(failure("official_compact_cleanup_timeout")), 2_000);
            })]);
          } finally { if (cleanupTimer) clearTimeout(cleanupTimer); }
        }
      } catch { options.onCleanupDeferred?.(threadId, "native_compact_cleanup_deferred"); }
    }
    releaseReadOwner();
    unsubscribe(); unsubRequest();
  }
}
