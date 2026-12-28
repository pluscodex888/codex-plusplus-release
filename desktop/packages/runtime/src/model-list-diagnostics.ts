import { randomUUID } from "node:crypto";

export type ModelListReporter = (stage: string, status: "started" | "ok" | "failed", detail: Record<string, unknown>) => void;
const LIMIT = 65536;
const SECRET = /authorization|cookie|token|secret|password|credential|api[-_]?key|signature|ticket|^t$|^key$/i;

export function modelListUrl(value: string): string {
  try {
    const url = new URL(value);
    url.username = "";
    url.password = "";
    url.hash = "";
    for (const key of new Set(url.searchParams.keys())) {
      if (SECRET.test(key)) url.searchParams.set(key, "[REDACTED]");
    }
    return url.href;
  } catch { return "[invalid URL]"; }
}

function scrub(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(scrub);
  if (value && typeof value === "object") return Object.fromEntries(
    Object.entries(value).map(([key, item]) => [key, SECRET.test(key) ? "[REDACTED]" : scrub(item)]),
  );
  return typeof value === "string" ? value.replace(/Bearer\s+[^\s"<>]+/gi, "Bearer [REDACTED]") : value;
}

function bodyEvidence(raw: string) {
  let safe: string;
  try {
    const parsed = JSON.parse(raw);
    const cleaned = scrub(parsed);
    safe = JSON.stringify(parsed) === JSON.stringify(cleaned) ? raw : JSON.stringify(cleaned);
  } catch { safe = raw ? "[non-JSON body omitted]" : ""; }
  return { body: safe.slice(0, LIMIT), bytes: Buffer.byteLength(raw), truncated: safe.length > LIMIT };
}

export function beginModelListTrace(report: ModelListReporter, layer: string, url: string, init: RequestInit) {
  const requestId = randomUUID();
  const started = Date.now();
  const base = { requestId, layer, requestUrl: modelListUrl(url), method: init.method ?? "GET" };
  const emit = (stage: string, status: "started" | "ok" | "failed", detail: Record<string, unknown>) => {
    try { report(`aiopentool.model-list.${stage}`, status, { ...base, ...detail }); } catch { /* Diagnostics must not break requests. */ }
  };
  const headers: Record<string, string> = {};
  new Headers(init.headers).forEach((value, key) => {
    headers[key] = /^(accept|content-type|content-length)$/i.test(key) ? value : "[REDACTED]";
  });
  emit("request", "started", { headers, input: init.body == null ? null : typeof init.body === "string" ? bodyEvidence(init.body) : "[non-text body omitted]" });
  return {
    raw(status: number, raw: string, responseUrl = "", upstreamUrl = "") {
      emit("response", status >= 200 && status < 300 ? "ok" : "failed", {
        status, elapsedMs: Date.now() - started,
        responseUrl: responseUrl ? modelListUrl(responseUrl) : null,
        upstreamUrl: upstreamUrl ? modelListUrl(upstreamUrl) : null,
        output: bodyEvidence(raw),
      });
    },
    async response(response: Response) {
      try {
        // Only model catalogs are buffered here, never chat/SSE streams.
        this.raw(response.status, await response.clone().text(), response.url,
          response.headers.get("X-CodexPP-Bridge-Model-Network-URL") ?? "");
      } catch { emit("response", "failed", { status: response.status, diagnosticError: "body-read-failed" }); }
    },
    failed() { emit("error", "failed", { elapsedMs: Date.now() - started, error: "request-failed-before-response" }); },
  };
}
