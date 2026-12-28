/** Pace only active user turns. Tool receipts, compact and native automatic
 * continuation never enter this queue. The response lifetime is independent. */
type Json = Record<string, unknown>;
const object = (v: unknown): v is Json => v !== null && typeof v === "object" && !Array.isArray(v);
export function isActiveUserRequest(request: Json): boolean {
  const m = object(request.client_metadata) ? request.client_metadata : {};
  const thread = m.thread_id, parent = m["x-codex-parent-thread-id"];
  if (m["x-openai-subagent"] === "collab_spawn"
    && typeof thread === "string" && thread.trim() && thread.length <= 1024
    && typeof parent === "string" && parent.trim() && parent.length <= 1024
    && thread !== parent && m.session_id === parent) return false;
  if (object(request.tool_output)) return false;
  if (typeof request.input === "string") return request.input.length > 0;
  if (!Array.isArray(request.input)) return false;
  for (let i = request.input.length - 1; i >= 0; i--) {
    const item = request.input[i];
    if (!object(item)) return false;
    const message = item.type === undefined || item.type === "message";
    if (message && (item.role === "developer" || item.role === "system")) continue;
    return message && item.role === "user" || ["input_text", "input_image", "input_file"].includes(String(item.type));
  }
  return false;
}

type Job = { send(): Promise<unknown>; resolve(value: unknown): void; reject(error: unknown): void; signal?: AbortSignal; abort(): void };
export class AssistantUserRequestPacer {
  private readonly queue: Job[] = [];
  private lastStart: number | undefined;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private sequence = 0;
  constructor(
    readonly minIntervalMs = 10_000,
    private readonly observe?: (detail: Json) => void,
    private readonly now = () => performance.now(),
  ) {
    if (!Number.isFinite(minIntervalMs) || minIntervalMs < 0) throw Error("invalid_user_request_interval");
  }
  run<T>(send: () => Promise<T>, signal?: AbortSignal): Promise<T> {
    if (signal?.aborted) return Promise.reject(signal.reason);
    return new Promise<T>((resolve, reject) => {
      const job: Job = { send, resolve: value => resolve(value as T), reject, signal, abort: () => {
        const index = this.queue.indexOf(job);
        if (index < 0) return;
        this.queue.splice(index, 1); signal?.removeEventListener("abort", job.abort);
        reject(signal?.reason); this.record({ event: "active_user_request_canceled_before_dispatch", pending: this.queue.length });
        this.pump();
      }};
      this.queue.push(job); signal?.addEventListener("abort", job.abort, { once: true });
      this.pump();
    });
  }
  private record(detail: Json): void {
    try { this.observe?.({ ...detail, sequence: ++this.sequence, at: new Date().toISOString(), minimumIntervalMs: this.minIntervalMs }); } catch {}
  }
  private pump(): void {
    if (this.timer) { clearTimeout(this.timer); this.timer = undefined; }
    if (!this.queue.length) return;
    const now = this.now(), remaining = this.lastStart === undefined ? 0 : this.minIntervalMs - (now - this.lastStart);
    if (remaining > 0) { this.timer = setTimeout(() => { this.timer = undefined; this.pump(); }, Math.ceil(remaining)); return; }
    const job = this.queue.shift()!;
    job.signal?.removeEventListener("abort", job.abort);
    if (job.signal?.aborted) { job.reject(job.signal.reason); this.pump(); return; }
    const gap = this.lastStart === undefined ? null : now - this.lastStart;
    this.lastStart = now;
    // Invoke dispatch synchronously at the granted boundary, but never hold the
    // next admission behind a model response or a tool execution.
    try { Promise.resolve(job.send()).then(job.resolve, job.reject); } catch (error) { job.reject(error); }
    this.record({ event: "active_user_request_dispatched", monotonicMs: now, gapMs: gap, pending: this.queue.length });
    this.pump();
  }
}
