import { createHash, randomUUID } from "node:crypto";
import { mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { CompactionRecoveryError } from "./non-gpt-compaction";

export const CONTEXT_SUMMARY_PROTOCOL = "aiot.context-summary.v2";
export const CONTEXT_SUMMARY_ACCEPT = "X-AiOpenTool-Context-Summary-Accept";
export const CONTEXT_SUMMARY_HEADER = "X-AiOpenTool-Context-Summary";
export const CONTEXT_SUMMARY_JOB = "X-AiOpenTool-Summary-Job";
export const CONTEXT_SUMMARY_STATE = "X-AiOpenTool-Summary-State";
export const CONTEXT_SUMMARY_STATUS_PATH = "/v1/context-summary/status";

export interface ContextSummaryReceipt {
  protocol: typeof CONTEXT_SUMMARY_PROTOCOL;
  jobId?: string;
  state: string;
}
const identifier = (value: string | null, max: number): string | undefined =>
  value && value.length <= max && /^[a-zA-Z0-9_-]+$/.test(value) ? value : undefined;

// Acceptance is only a client capability. Only the authenticated server's
// response can admit this request to the v2 contract.
export function contextSummaryReceipt(headers: Pick<Headers, "get">): ContextSummaryReceipt | undefined {
  if (headers.get(CONTEXT_SUMMARY_HEADER) !== CONTEXT_SUMMARY_PROTOCOL) return undefined;
  return { protocol: CONTEXT_SUMMARY_PROTOCOL, jobId: identifier(headers.get(CONTEXT_SUMMARY_JOB), 64),
    state: identifier(headers.get(CONTEXT_SUMMARY_STATE), 64) ?? "unknown" };
}

export function contextSummaryReceiptHeaders(receipt?: ContextSummaryReceipt): Record<string, string> {
  return receipt ? { [CONTEXT_SUMMARY_HEADER]: receipt.protocol, [CONTEXT_SUMMARY_STATE]: receipt.state,
    ...(receipt.jobId ? { [CONTEXT_SUMMARY_JOB]: receipt.jobId } : {}) } : {};
}

export class ContextSummaryPreservedError extends CompactionRecoveryError {
  constructor(readonly summary: ContextSummaryReceipt, readonly statusPath?: string) {
    super(`v2-${summary.state}`, summary.jobId ?? "summary-job-unknown");
  }
}

export function contextSummaryCompleted(response: Response, value: unknown): boolean {
  if (!response.ok || response.status === 202 || !value || typeof value !== "object") return false;
  const body = value as Record<string, unknown>;
  if (body.error || body.object !== "response.compaction" && !(body.object === "response" && body.status === "completed")) return false;
  if (!Array.isArray(body.output) || body.output.length !== 1) return false;
  const item = body.output[0];
  return item?.type === "compaction" && typeof item.encrypted_content === "string" && !!item.encrypted_content.trim();
}

/**
 * An opaque provider checkpoint must change when it is applied to the same
 * history.  Comparing its transport length is invalid (the provider owns the
 * ciphertext and may pad or compress it), but accepting the exact same packet
 * would make the client submit the same compaction forever.  Compare digests
 * so a large opaque packet is never copied into this diagnostic path.
 */
export function contextSummaryPacketRepeatsInput(input: unknown, value: unknown): boolean {
  const digest = (packet: string): string => createHash("sha256").update(packet).digest("hex");
  const prior = new Set<string>();
  for (const item of Array.isArray(input) ? input : []) {
    if (!item || typeof item !== "object" || Array.isArray(item)) continue;
    const row = item as Record<string, unknown>;
    const packet = typeof row.type === "string" && row.type === "compaction" && typeof row.encrypted_content === "string"
      ? row.encrypted_content.trim() : "";
    if (packet) prior.add(digest(packet));
  }
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const body = value as Record<string, unknown>;
  if (!Array.isArray(body.output)) return false;
  return body.output.some(item => {
    if (!item || typeof item !== "object" || Array.isArray(item)) return false;
    const row = item as Record<string, unknown>;
    const packet = typeof row.type === "string" && row.type === "compaction" && typeof row.encrypted_content === "string"
      ? row.encrypted_content.trim() : "";
    return !!packet && prior.has(digest(packet));
  });
}

// Persist only the opaque job receipt, never prompts, credentials or model
// output. A missing/unknown job does not erase the previous receipt for the
// exact same input. Observing a receipt never polls or resubmits a generation.
export class ContextSummaryClientPolicy {
  private readonly file: string;
  private observedReceipt?: ContextSummaryReceipt;
  constructor(private readonly options: { root: string; account: string; source: string; sessionId: string; input: unknown; onPersistenceError?: () => void }) {
    const scope = createHash("sha256").update(JSON.stringify([options.account, options.source, options.sessionId, options.input])).digest("hex");
    this.file = join(options.root, `${scope}-summary-job.json`);
  }
  current(): ContextSummaryReceipt | undefined {
    if (this.observedReceipt) return { ...this.observedReceipt };
    try {
      const value = JSON.parse(readFileSync(this.file, "utf8"));
      if (!value || value.protocol !== CONTEXT_SUMMARY_PROTOCOL || typeof value.state !== "string") return undefined;
      return contextSummaryReceipt(new Headers(contextSummaryReceiptHeaders(value)));
    } catch { return undefined; }
  }
  observe(response: Response): ContextSummaryReceipt | undefined {
    const receipt = contextSummaryReceipt(response.headers);
    if (!receipt) {
      // A server previously admitted these exact owner/session/input bytes.
      // A missing header after restart or route change is not revocation.
      const existing = this.current();
      return existing ? { ...existing, state: "unknown" } : undefined;
    }
    receipt.jobId ??= this.current()?.jobId;
    this.observedReceipt = { ...receipt };
    const temporary = `${this.file}.${randomUUID()}.tmp`;
    try {
      mkdirSync(this.options.root, { recursive: true });
      writeFileSync(temporary, JSON.stringify(receipt), { mode: 0o600 });
      renameSync(temporary, this.file);
    } catch {
      // A receipt is auxiliary: keep this request's admission in memory and
      // let requireCompletion inspect the actual response. Disk/diagnostic
      // failure must not discard a valid server checkpoint or retry generation.
      // This in-memory copy is not a durable receipt across process restarts.
      try { this.options.onPersistenceError?.(); } catch { /* best-effort diagnostic */ }
    }
    return receipt;
  }
  statusPath(receipt = this.current()): string {
    return contextSummaryStatusPath({ session_id: this.options.sessionId, ...(receipt?.jobId ? { job_id: receipt.jobId } : {}) });
  }
  requireCompletion(response: Response, body: unknown, receipt: ContextSummaryReceipt | undefined): void {
    if (receipt && (!contextSummaryReceipt(response.headers) || !contextSummaryCompleted(response, body))) throw new ContextSummaryPreservedError(receipt, this.statusPath(receipt));
  }
}

export function contextSummaryStatusPath(query: { session_id: string; branch?: string; job_id?: string }): string {
  const params = new URLSearchParams();
  for (const key of ["session_id", "branch", "job_id"] as const) {
    const value = query[key];
    if (value === undefined) continue;
    if (!value || value.length > (key === "job_id" ? 64 : 256) || /[\u0000-\u001f\u007f]/.test(value)) throw new Error("context_summary_query_invalid");
    params.set(key, value);
  }
  if (!params.has("session_id")) throw new Error("context_summary_query_invalid");
  return `${CONTEXT_SUMMARY_STATUS_PATH}?${params}`;
}

// Exact allowlist shared by the encrypted bridge mapping and the on-demand
// query helper. No arbitrary URL, request body, or generation method is allowed.
export function contextSummaryStatusQuery(path: string): Record<string, string> {
  if (!path.startsWith(CONTEXT_SUMMARY_STATUS_PATH + "?")) throw new Error("context_summary_query_invalid");
  const url = new URL(path, "http://loopback.invalid");
  if (url.pathname !== CONTEXT_SUMMARY_STATUS_PATH || url.hash) throw new Error("context_summary_query_invalid");
  const query: Record<string, string> = {};
  for (const [key, value] of url.searchParams) {
    if (!["session_id", "branch", "job_id"].includes(key) || Object.hasOwn(query, key)) throw new Error("context_summary_query_invalid");
    query[key] = value;
  }
  contextSummaryStatusPath(query as { session_id: string });
  return query;
}

export async function queryContextSummaryStatus(fetcher: (path: string, init: RequestInit) => Promise<Response>, path: string, signal?: AbortSignal): Promise<unknown> {
  contextSummaryStatusQuery(path);
  const timeout = AbortSignal.timeout(10_000);
  const response = await fetcher(path, { method: "GET", signal: signal ? AbortSignal.any([signal, timeout]) : timeout });
  const reader = response.body?.getReader();
  const parts: Uint8Array[] = [];
  let bytes = 0;
  if (reader) try {
    for (;;) {
      const item = await reader.read();
      if (item.done) break;
      bytes += item.value.byteLength;
      if (bytes > 64 << 10) { await reader.cancel(); throw new Error("context_summary_status_too_large"); }
      parts.push(item.value);
    }
  } finally { reader.releaseLock(); }
  const raw = Buffer.concat(parts).toString("utf8");
  if (!response.ok) throw new Error(`context_summary_status_unavailable:${response.status}`);
  return JSON.parse(raw);
}
