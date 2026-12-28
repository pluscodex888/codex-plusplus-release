import { Agent, fetch as undiciFetch } from "undici";

// This is loopback IPC, not an upstream model deadline. The caller signal and
// sidecar own cancellation. Undici's implicit 300s headers/body timers must not
// discard a still-running business request (including a silent SSE interval).
const businessDispatcher = new Agent({
  headersTimeout: 0,
  bodyTimeout: 0,
  connectTimeout: 10_000,
});

export class BridgeLocalRequestOutcomeUnknownError extends Error {
  readonly name = "BridgeLocalRequestOutcomeUnknownError";
  readonly code = "bridge_local_request_outcome_unknown";
  // Conservative execution boundary, not a claim that a tool completed.
  readonly bridgeRequestDispatched = true;

  constructor(cause: unknown, readonly requestId?: string) {
    super("本地业务请求连接中断，执行结果尚未确认；已阻止自动重发。", { cause });
  }
}

export async function fetchBridgeLocalBusiness(
  url: string,
  init: RequestInit,
  mayDispatchBusiness: boolean,
  requestId?: string,
): Promise<Response> {
  init.signal?.throwIfAborted();
  try {
    return await undiciFetch(url, {
      ...init,
      dispatcher: businessDispatcher,
      redirect: "error",
    } as Parameters<typeof undiciFetch>[1]) as unknown as Response;
  } catch (error) {
    if (init.signal?.aborted) throw init.signal.reason ?? error;
    const code = (error as { cause?: { code?: string } })?.cause?.code;
    // Only connection establishment failures prove that no bytes were sent.
    // A reset/socket/header timeout after the final fragment is ambiguous.
    if (!mayDispatchBusiness || /^(GET|HEAD)$/i.test(init.method ?? "GET")
      || code === "ECONNREFUSED" || code === "UND_ERR_CONNECT_TIMEOUT") throw error;
    throw new BridgeLocalRequestOutcomeUnknownError(error, requestId);
  }
}
