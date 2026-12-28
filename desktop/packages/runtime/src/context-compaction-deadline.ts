// This budget includes client upload, relay preparation and the provider reply.
// Keep explicit caller cancellation authoritative; no retry is started here.
// Customer evidence: 19.8–23.5 MB uploads plus confirmed native completions
// took 183–251 seconds end to end. The old 180-second cutoff lost all six.
// Allow one bounded operation, including relay's 330-second compact deadline.
export const CONTEXT_COMPACTION_DEADLINE_MS = 600_000;

export class ContextCompactionTimeoutError extends Error {
  readonly code = "context_compaction_timeout";
  readonly statusCode = 504;
  constructor(cause: unknown) {
    super("上下文压缩等待超时；原始历史保留，服务端执行结果尚未确认，未自动重发。", { cause });
    this.name = "TimeoutError";
  }
}

export function createContextCompactionSignal(caller?: AbortSignal): AbortSignal {
  const deadline = AbortSignal.timeout(CONTEXT_COMPACTION_DEADLINE_MS);
  return caller ? AbortSignal.any([caller, deadline]) : deadline;
}

export function contextCompactionAbortReason(signal: AbortSignal, caller?: AbortSignal): unknown {
  if (caller?.aborted) return caller.reason;
  const reason = signal.reason;
  if (reason instanceof Error && reason.name === "TimeoutError") {
    return new ContextCompactionTimeoutError(reason);
  }
  return reason;
}
