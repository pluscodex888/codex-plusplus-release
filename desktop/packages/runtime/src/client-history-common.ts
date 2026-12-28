import { createHash } from "node:crypto";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { CONTEXT_COMPACTION_DEADLINE_MS } from "./context-compaction-deadline";

export const CLIENT_HISTORY_COMMON_CAPABILITY = "client-history-common/v1";
export const CLIENT_HISTORY_COMMON_HEADER = "X-AiOpenTool-Client-Common";
export const CLIENT_HISTORY_COMMON_ACCEPT = "X-AiOpenTool-Client-Common-Accept";
export const CLIENT_HISTORY_STREAM_NONCE = "X-AiOpenTool-Client-History-Nonce";
export const CLIENT_HISTORY_MAX_RESPONSE_BYTES = 17 << 20;
type Row = Record<string, unknown>;
const row = (v: unknown): v is Row => !!v && typeof v === "object" && !Array.isArray(v);
const sha = (v: string) => createHash("sha256").update(v, "utf8").digest("hex");
const digest = (v: unknown): v is string => typeof v === "string" && /^[a-f0-9]{64}$/.test(v);
export interface ClientHistoryReceipt {
  version: 1; cycle: string; commonStatus: string; nativeStatus: string; commit: string;
  baseSha256: string; packetSha256: string; operation: 0 | 1;
}
export function clientHistoryReceipt(value: unknown): ClientHistoryReceipt | undefined {
  if (!row(value) || value.version !== 1 || !digest(value.cycle)
    || !["pending", "ready", "failed", "unknown", "disabled"].includes(String(value.commonStatus))
    || !["pending", "ready", "failed", "unknown", "disabled", "not_requested"].includes(String(value.nativeStatus))
    || value.commit !== "uncommitted" || !digest(value.packetSha256)
    || (value.operation !== 0 && value.operation !== 1)
    || (value.operation === 1 ? !digest(value.baseSha256) : value.baseSha256 !== "")) return undefined;
  return value as unknown as ClientHistoryReceipt;
}
export function clientHistoryReceiptHeaders(value?: ClientHistoryReceipt): Record<string, string> {
  return value ? { "X-AiOpenTool-History-Protocol": CLIENT_HISTORY_COMMON_CAPABILITY,
    "X-AiOpenTool-History-Cycle": value.cycle, "X-AiOpenTool-History-Common": value.commonStatus,
    "X-AiOpenTool-History-Native": value.nativeStatus, "X-AiOpenTool-History-Commit": value.commit,
    "X-AiOpenTool-History-Base-SHA256": value.baseSha256, "X-AiOpenTool-History-Packet-SHA256": value.packetSha256,
    ...(value.operation === 1 ? { [CLIENT_HISTORY_COMMON_HEADER]: "v1" } : {}) } : {};
}
export function readClientHistoryReceipt(headers: Headers): ClientHistoryReceipt | undefined {
  if (headers.get("X-AiOpenTool-History-Protocol") !== CLIENT_HISTORY_COMMON_CAPABILITY) return undefined;
  return clientHistoryReceipt({ version: 1, cycle: headers.get("X-AiOpenTool-History-Cycle"),
    commonStatus: headers.get("X-AiOpenTool-History-Common"), nativeStatus: headers.get("X-AiOpenTool-History-Native"),
    commit: headers.get("X-AiOpenTool-History-Commit"), baseSha256: headers.get("X-AiOpenTool-History-Base-SHA256") ?? "",
    packetSha256: headers.get("X-AiOpenTool-History-Packet-SHA256"), operation: headers.get(CLIENT_HISTORY_COMMON_HEADER) === "v1" ? 1 : 0 });
}
export function clientHistoryPacketDigest(value: unknown): string | undefined {
  return row(value) && value.type === "compaction" && typeof value.encrypted_content === "string"
    && value.encrypted_content.startsWith("aiot-compact-v5:") ? sha(value.encrypted_content) : undefined;
}
function packetFromResponse(body: unknown, expected: string): Row | undefined {
  if (!row(body) || body.error || !(body.object === "response.compaction" || body.object === "response" && body.status === "completed")
    || !Array.isArray(body.output)) return undefined;
  const packets = body.output.filter(item => !!clientHistoryPacketDigest(item));
  return packets.length === 1 && clientHistoryPacketDigest(packets[0]) === expected ? packets[0] as Row : undefined;
}
export function completedClientHistoryReceipt(body: unknown, headers: Headers): ClientHistoryReceipt | undefined {
  const receipt = readClientHistoryReceipt(headers);
  return receipt && receipt.operation === 0 && packetFromResponse(body, receipt.packetSha256) ? receipt : undefined;
}

/** The nonce is generated inside the authenticated local bridge, never sent to
 * the model. Only a validated typed transport receipt may create this comment.
 * Body fields with the same names are not receipt authority. */
export function clientHistoryReceiptComment(nonce: string, receipt?: ClientHistoryReceipt): Uint8Array {
  return Buffer.from(receipt && /^[a-f0-9]{32}$/.test(nonce)
    ? `\n\n: aiot-client-history-v1 ${nonce} ${JSON.stringify(receipt)}\n\n` : "", "utf8");
}

/** Observe without buffering or delaying business delivery. The normal SSE
 * pipeline drains transport bytes after the terminal; this wrapper sees those
 * bytes too and commits only after clean EOF, before HTTP finish schedules work.
 * Oversized/malformed bookkeeping disables observation, never the main stream. */
export function observeClientHistoryStream(response: Response, accept: (body: unknown, headers: Headers) => void,
  completed?: (body: unknown) => void): Response {
  const nonce = response.headers.get(CLIENT_HISTORY_STREAM_NONCE);
  const trustedReceipt = !!nonce && /^[a-f0-9]{32}$/.test(nonce);
  if (!response.ok || !response.body || (!trustedReceipt && !completed)
    || !/text\/event-stream/i.test(response.headers.get("content-type") ?? "")) return response;
  const decoder = new TextDecoder("utf-8", { fatal: true });
  let buffer = "", invalid = false, terminal: Row | undefined, receipt: ClientHistoryReceipt | undefined;
  const frame = (raw: string) => {
    const lines = raw.split(/\r?\n/);
    for (const line of lines) {
      const prefix = `: aiot-client-history-v1 ${nonce} `;
      if (trustedReceipt && line.startsWith(prefix)) {
        const parsed = clientHistoryReceipt(JSON.parse(line.slice(prefix.length)));
        if (!parsed || parsed.operation !== 0 || receipt) invalid = true;
        else receipt = parsed;
      }
    }
    const data = lines.filter(line => line.startsWith("data:")).map(line => line.slice(5).trimStart()).join("\n");
    if (!data || data.trim() === "[DONE]") return;
    const payload: unknown = JSON.parse(data);
    if (!row(payload)) return;
    const type = String(payload.type ?? lines.find(line => line.startsWith("event:"))?.slice(6).trim() ?? "");
    if (type === "error" || type === "response.failed" || type === "response.incomplete" || payload.error) { invalid = true; return; }
    if (type !== "response.completed" && type !== "response.done") return;
    if (terminal || !row(payload.response) || payload.response.object !== "response"
      || payload.response.status !== "completed" || payload.response.error) { invalid = true; return; }
    terminal = payload.response;
  };
  const body = response.body.pipeThrough(new TransformStream<Uint8Array, Uint8Array>({
    transform(chunk, controller) {
      controller.enqueue(chunk);
      if (invalid) return;
      try {
        buffer += decoder.decode(chunk, { stream: true });
        let boundary = /\r?\n\r?\n/.exec(buffer);
        while (boundary) {
          const raw = buffer.slice(0, boundary.index);
          buffer = buffer.slice(boundary.index + boundary[0].length);
          if (Buffer.byteLength(raw, "utf8") > CLIENT_HISTORY_MAX_RESPONSE_BYTES) { invalid = true; break; }
          frame(raw);
          boundary = /\r?\n\r?\n/.exec(buffer);
        }
        if (Buffer.byteLength(buffer, "utf8") > CLIENT_HISTORY_MAX_RESPONSE_BYTES) invalid = true;
      } catch { invalid = true; }
      if (invalid) { buffer = ""; terminal = undefined; receipt = undefined; }
    },
    flush() {
      try {
        buffer += decoder.decode();
        if (!invalid && !buffer.trim() && terminal) {
          if (receipt && packetFromResponse(terminal, receipt.packetSha256)) {
            accept(terminal, new Headers(clientHistoryReceiptHeaders(receipt)));
          }
          completed?.(terminal);
        }
      } catch { /* Optional metadata never changes the delivered model result. */ }
    },
  }));
  return new Response(body, { status: response.status, statusText: response.statusText, headers: response.headers });
}
async function boundedJSON(response: Response, limit: number): Promise<unknown> {
  const reader = response.body?.getReader(); if (!reader) throw new Error("client_history_empty_response");
  const parts: Uint8Array[] = []; let size = 0;
  try { for (;;) { const item = await reader.read(); if (item.done) break; size += item.value.length;
    if (size > limit) throw new Error("client_history_response_too_large"); parts.push(item.value); }
    return JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(Buffer.concat(parts, size)));
  } finally { await reader.cancel().catch(() => undefined); }
}
export interface ClientHistoryScope { site: string; owner: string; thread: string }
export interface ClientHistoryTicket { scope: string; head: string; inputSha256: string }
interface Job { id: string; scope: string; cycle: string; base: string; packet: string; model: string; lane: "common" | "native" | "inspection"; state: string; updated: string | null; updated_sha: string | null }
const nativeTarget = (model?: string): model is string => !!model && /(?:^|[/:])gpt(?:[-_.:/]|$)/i.test(model);
const queuedState = (job: Pick<Job, "lane">) => job.lane === "inspection" ? "inspection_queued" : job.lane === "native" ? "native_queued" : "queued";

/** Independent client-owned opaque packet journal. Never opens official rollout,
 * conversation indexes or server history. SQLite transactions arbitrate multiple
 * local runtimes; FULL durability precedes every potentially billable dispatch. */
export class ClientHistoryCommonJournal {
  private readonly db: DatabaseSync;
  constructor(root: string) {
    mkdirSync(root, { recursive: true });
    this.db = new DatabaseSync(join(root, "client-history-common-v1.sqlite"));
    this.db.exec("PRAGMA busy_timeout=25; PRAGMA synchronous=FULL; CREATE TABLE IF NOT EXISTS common_head(scope TEXT PRIMARY KEY, head TEXT NOT NULL); CREATE TABLE IF NOT EXISTS common_job(id TEXT PRIMARY KEY,scope TEXT NOT NULL,cycle TEXT NOT NULL,base TEXT NOT NULL,packet TEXT NOT NULL,model TEXT NOT NULL,state TEXT NOT NULL,updated TEXT,updated_sha TEXT,input_sha TEXT NOT NULL);");
    // Extend the existing journal. Old skipped rows have no authenticated lane
    // status and must never become permission for a new native purchase.
    this.db.exec("BEGIN IMMEDIATE");
    try {
      const columns = this.db.prepare("PRAGMA table_info(common_job)").all();
      if (!columns.some(column => column.name === "lane")) {
        this.db.exec("ALTER TABLE common_job ADD COLUMN lane TEXT NOT NULL DEFAULT 'common'");
      }
      this.db.exec("COMMIT");
    } catch (error) { this.db.exec("ROLLBACK"); this.db.close(); throw error; }
  }
  close(): void { this.db.close(); }
  private scope(scope: ClientHistoryScope): string {
    if (!scope.site || !scope.owner || !scope.thread) throw new Error("client_history_scope_missing");
    return sha(JSON.stringify([scope.site, scope.owner, scope.thread]));
  }
  begin(scope: ClientHistoryScope, input: unknown): ClientHistoryTicket {
    const key = this.scope(scope), head = this.db.prepare("SELECT head FROM common_head WHERE scope=?").get(key) as { head: string } | undefined;
    return { scope: key, head: head?.head ?? "", inputSha256: sha(JSON.stringify(input ?? null)) };
  }
  accept(scope: ClientHistoryScope, ticket: ClientHistoryTicket, model: string, body: unknown, receipt: ClientHistoryReceipt, inspect = false): boolean {
    const packet = packetFromResponse(body, receipt.packetSha256), base = clientHistoryPacketDigest(packet), key = this.scope(scope);
    if (ticket.scope !== key || !digest(ticket.inputSha256) || !model || !packet || base !== receipt.packetSha256 || receipt.operation !== 0
      || receipt.commit !== "uncommitted") return false;
    const id = sha(JSON.stringify([key, receipt.cycle, base]));
    this.db.exec("BEGIN IMMEDIATE");
    try {
      const current = this.db.prepare("SELECT head FROM common_head WHERE scope=?").get(key) as { head: string } | undefined;
      if ((current?.head ?? "") !== ticket.head) { this.db.exec("ROLLBACK"); return false; }
      const nativeMissing = receipt.commonStatus === "ready" && receipt.nativeStatus === "not_requested";
      // An ordinary negotiated terminal, not a compact worker response, may
      // authorize one opaque inspection. Only the server can open its intent.
      const inspection = inspect && nativeTarget(model) && receipt.commonStatus === "ready" && receipt.nativeStatus === "ready"
        && row(body) && body.object === "response" && Array.isArray(body.output) && body.output.at(-1) === packet;
      this.db.prepare("INSERT OR IGNORE INTO common_job(id,scope,cycle,base,packet,model,state,input_sha,lane) VALUES(?,?,?,?,?,?,?,?,?)")
        .run(id, key, receipt.cycle, base!, JSON.stringify(packet), model,
          inspection ? "inspection_queued" : nativeMissing ? "native_queued" : receipt.nativeStatus === "ready" && receipt.commonStatus === "pending" ? "queued" : "skipped",
          ticket.inputSha256, inspection ? "inspection" : nativeMissing ? "native" : "common");
      this.db.prepare("INSERT INTO common_head(scope,head) VALUES(?,?) ON CONFLICT(scope) DO UPDATE SET head=excluded.head").run(key, id);
      this.db.exec("COMMIT"); return true;
    } catch (error) { this.db.exec("ROLLBACK"); throw error; }
  }
  current(scope: ClientHistoryScope): Job | undefined {
    return this.db.prepare("SELECT j.* FROM common_job j JOIN common_head h ON h.head=j.id AND h.scope=j.scope WHERE h.scope=?")
      .get(this.scope(scope)) as unknown as Job | undefined;
  }
  overlay(scope: ClientHistoryScope, input: unknown): unknown {
    if (!Array.isArray(input)) return input;
    const job = this.current(scope); if (!job || !["ready", "inspected"].includes(job.state) || !job.updated || !job.updated_sha) return input;
    const indexes = input.flatMap((item, index) => clientHistoryPacketDigest(item) === job.base ? [index] : []);
    if (indexes.length !== 1) return input;
    const packet: unknown = JSON.parse(job.updated); if (clientHistoryPacketDigest(packet) !== job.updated_sha) return input;
    const out = input.slice();
    if (job.lane === "inspection") {
      // Preserve nil -> intent -> resolved authentication. Replacing the
      // intent breaks the existing carry chain when older packets precede it.
      if (job.updated_sha === job.base || input.some(item => clientHistoryPacketDigest(item) === job.updated_sha)) return input;
      out.splice(indexes[0] + 1, 0, packet);
    } else out[indexes[0]] = packet;
    return out;
  }
  dispatch(job: Job, model = job.model): boolean {
    if (job.lane !== "common" && !nativeTarget(model)) return false;
    return Number(this.db.prepare("UPDATE common_job SET state='dispatched',model=? WHERE id=? AND lane=? AND state=? AND EXISTS(SELECT 1 FROM common_head WHERE scope=? AND head=?)")
      .run(model, job.id, job.lane, queuedState(job), job.scope, job.id).changes) === 1;
  }
  unknown(job: Job): void { this.db.prepare("UPDATE common_job SET state='unknown' WHERE id=? AND state='dispatched'").run(job.id); }
  complete(job: Job, body: unknown, receipt: ClientHistoryReceipt): boolean {
    const packet = packetFromResponse(body, receipt.packetSha256), hash = clientHistoryPacketDigest(packet);
    const binding = job.lane !== "common"
      ? receipt.operation === 0 && receipt.baseSha256 === "" && receipt.commonStatus === "ready"
      : receipt.operation === 1 && receipt.baseSha256 === job.base;
    if (!packet || !binding || receipt.cycle !== job.cycle || hash !== receipt.packetSha256
      || receipt.nativeStatus !== "ready" || receipt.commit !== "uncommitted") return false;
    // Primary native=ready says nothing about the encrypted rebind sub-state.
    // "inspected" means only that this exact request returned a valid packet.
    const state = job.lane === "inspection" ? "inspected" : receipt.commonStatus === "ready" ? "ready" : receipt.commonStatus === "failed" ? "failed" : "unknown";
    return Number(this.db.prepare("UPDATE common_job SET state=?,updated=?,updated_sha=? WHERE id=? AND state='dispatched' AND EXISTS(SELECT 1 FROM common_head WHERE scope=? AND head=?)")
      .run(state, JSON.stringify(packet), hash!, job.id, job.scope, job.id).changes) === 1;
  }
}
export interface ClientHistoryCommonOptions {
  journal: ClientHistoryCommonJournal; scope: ClientHistoryScope;
  fetcher: (path: string, init: RequestInit) => Promise<Response>; isCurrent: () => boolean;
  report?: (state: string) => void; timeoutMs?: number; targetModel?: string;
  targetAccepted?: boolean; canStartNative?: () => boolean;
  rebindAllowed?: boolean; rebindNegotiated?: boolean;
}
export function clientHistoryCommonSupported(caps: unknown): boolean {
  const feature = row(caps) && row(caps.client_history_common) ? caps.client_history_common : undefined;
  return row(caps) && caps.version === "aiot.context-migration.v1" && !!feature
    && feature.version === 1 && feature.operation === "common_v1" && feature.enabled !== false;
}
export function clientHistoryNativeSupported(caps: unknown): boolean {
  const feature = row(caps) && row(caps.client_history_native) ? caps.client_history_native : undefined;
  return row(caps) && caps.version === "aiot.context-migration.v1" && !!feature
    && feature.version === 1 && feature.operation === "compact" && feature.enabled === true
    && feature.packet_version === 5 && feature.receipt_version === 1
    && feature.independent_request === true && feature.automatic === false;
}
export function clientHistoryRebindSupported(caps: unknown): boolean {
  const feature = row(caps) && row(caps.client_history_rebind) ? caps.client_history_rebind : undefined;
  return row(caps) && caps.version === "aiot.context-migration.v1" && !!feature
    && feature.version === 1 && feature.operation === "compact" && feature.enabled === true
    && feature.packet_version === 5 && feature.carry_version === 2 && feature.receipt_version === 1
    && feature.independent_request === true && feature.automatic === false
    && feature.request_metadata_key === "aiot_history_rebind" && feature.request_metadata_value === "v1";
}
// Advisory capability cache only; the dispatch re-reads current capabilities.
// Never delay a business request to learn this optional feature. A cold/expired
// entry omits negotiation this turn; failed reads cannot enable paid work.
const rebindCapabilities = new Map<string, { checkedAt: number; supported: boolean }>();
function cachedRebindSupported(options: ClientHistoryCommonOptions): boolean {
  if (!options.rebindAllowed || !nativeTarget(options.targetModel) || !options.isCurrent()) return false;
  const key = JSON.stringify([options.scope.site, options.scope.owner, options.scope.thread]);
  const now = Date.now(), current = rebindCapabilities.get(key);
  if (current && now - current.checkedAt < 60_000) return current.supported;
  if (rebindCapabilities.size >= 64) rebindCapabilities.delete(rebindCapabilities.keys().next().value!);
  const entry = { checkedAt: now, supported: false };
  rebindCapabilities.set(key, entry);
  setImmediate(() => { void (async () => {
    try {
      if (!options.isCurrent()) return;
      const response = await options.fetcher("/v1/context-summary/capabilities", { method: "GET",
        headers: { "Session_id": options.scope.thread, "Content-Type": "application/json" }, signal: AbortSignal.timeout(4000) });
      const value = await boundedJSON(response, 64 << 10);
      if (response.ok && options.isCurrent() && rebindCapabilities.get(key) === entry) entry.supported = clientHistoryRebindSupported(value);
    } catch { /* Capability absence leaves the main request unmodified. */ }
  })(); });
  return false;
}
const active = new Set<string>();
/** Background only. No caller signal, no retry wrapper and no paid replay after
 * unknown/dispatched. A restart may continue queued work or carry a ready packet. */
export async function runClientHistoryCommon(options: ClientHistoryCommonOptions): Promise<void> {
  const { journal, scope, fetcher, isCurrent } = options; let job: Job | undefined; let acquired = false;
  try {
    if (!isCurrent()) return;
    job = journal.current(scope);
    if (!job || job.state !== queuedState(job) || active.has(job.id)) return;
    // The stored model may be GLM, which produced this common-only packet.
    // Native work uses the submitted GPT logical target of this delivered
    // request. The server resolves and authenticates its physical account anew.
    const model = job.lane !== "common" ? options.targetModel : job.model;
    const nativeAllowed = () => options.targetAccepted === true && nativeTarget(model) && options.canStartNative?.() !== false;
    if (!model || job.lane !== "common" && !nativeAllowed()
      || job.lane === "inspection" && options.rebindNegotiated !== true) return;
    active.add(job.id); acquired = true;
    const signal = AbortSignal.timeout(options.timeoutMs ?? (job.lane !== "common" ? CONTEXT_COMPACTION_DEADLINE_MS : 120_000));
    const headers = { "Session_id": scope.thread, "Content-Type": "application/json" };
    const capability = await fetcher("/v1/context-summary/capabilities", { method: "GET", headers, signal });
    const caps = await boundedJSON(capability, 64 << 10);
    const supported = job.lane === "inspection" ? clientHistoryRebindSupported(caps) : job.lane === "native" ? clientHistoryNativeSupported(caps) : clientHistoryCommonSupported(caps);
    if (!capability.ok || !supported || !isCurrent() || job.lane !== "common" && !nativeAllowed()) {
      options.report?.("unsupported"); return;
    }
    // Committed before fetch. Even a crash between this write and send leaves
    // an unknown attempt, never permission to repeat a possibly paid request.
    if (!journal.dispatch(job, model)) return;
    const response = await fetcher("/v1/responses/compact", { method: "POST",
      headers: job.lane !== "common" ? headers : { ...headers, [CLIENT_HISTORY_COMMON_HEADER]: "v1" },
      body: JSON.stringify({ model, input: [JSON.parse(job.packet)], stream: false,
        ...(job.lane === "inspection" ? { client_metadata: { aiot_history_rebind: "v1" } } : {}) }), signal });
    const receipt = readClientHistoryReceipt(response.headers), body = await boundedJSON(response, CLIENT_HISTORY_MAX_RESPONSE_BYTES);
    if (!response.ok || !receipt || !isCurrent() || !journal.complete(job, body, receipt)) journal.unknown(job);
    options.report?.(journal.current(scope)?.state ?? "superseded");
  } catch { if (job) { try { journal.unknown(job); } catch {} } options.report?.("unknown");
  } finally { if (job && acquired) active.delete(job.id); }
}

/** One business request: capture its CAS ticket before dispatch, then observe
 * only the completed native result. Scheduling is explicitly after delivery. */
export function prepareClientHistoryCommonRequest(options: ClientHistoryCommonOptions, input: unknown) {
  const { journal, scope } = options;
  const projected = journal.overlay(scope, input);
  const ticket = journal.begin(scope, projected);
  const rebindSupported = cachedRebindSupported(options);
  let rebindNegotiated = false;
  let acceptedJob: string | undefined;
  let completed = false, foreignTarget = false;
  const observeTargetModel = (model: unknown) => {
    if (typeof model === "string" && model.trim() && !nativeTarget(model.trim())) foreignTarget = true;
  };
  const observeCompletion = (body: unknown) => {
    if (!row(body) || body.error || !(body.object === "response.compaction"
      || body.object === "response" && body.status === "completed")) return;
    observeTargetModel(body.model);
    completed = true;
  };
  return {
    input: projected,
    metadata(value: unknown): unknown {
      // Caller-supplied metadata is not local capability evidence. Preserve all
      // unrelated members; emit our single marker only for this negotiation.
      rebindNegotiated = false;
      if (value !== undefined && !row(value)) return value;
      const metadata = { ...(row(value) ? value : {}) };
      delete metadata.aiot_history_rebind;
      if (rebindSupported) { metadata.aiot_history_rebind = "v1"; rebindNegotiated = true; }
      return value === undefined && !Object.keys(metadata).length ? undefined : metadata;
    },
    observeCompletion,
    observeTargetModel,
    accept(body: unknown, headers: Headers, model: string): boolean {
      try {
        observeCompletion(body);
        const receipt = readClientHistoryReceipt(headers);
        const accepted = !!receipt && options.isCurrent() && journal.accept(scope, ticket, model, body, receipt,
          rebindNegotiated && completed && !foreignTarget && nativeTarget(options.targetModel));
        if (accepted) acceptedJob = journal.current(scope)?.id;
        return accepted;
      } catch { options.report?.("local_save_failed"); return false; }
    },
    afterDelivery(): void {
      // Never await the common lane or inherit the completed caller's signal.
      setImmediate(() => {
        try {
          const job = journal.current(scope);
          // A queued older cycle may resume only while this request actually
          // carries it. Missing metadata on a newer native result is not
          // authority to spend on an unrelated obsolete cycle.
          const carriesBase = Array.isArray(projected)
            && projected.filter(item => clientHistoryPacketDigest(item) === job?.base).length === 1;
          if (job && (job.id === acceptedJob || carriesBase)) {
            void runClientHistoryCommon({ ...options, rebindNegotiated, targetAccepted: completed && !foreignTarget });
          }
        } catch { options.report?.("local_journal_unavailable"); }
      });
    },
  };
}
