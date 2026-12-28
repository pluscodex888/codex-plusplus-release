import { sanitizeDiagnosticValue } from "./diagnostic-sanitizer";

const MAX_CAPTURE_BYTES = 64 * 1024;
const CAPACITY_CODES = new Set(["server_is_overloaded", "slow_down"]);

export const MODEL_CAPACITY_DISPLAY_MESSAGE =
  "Selected model is at capacity. Please try a different model.";

export interface ModelCapacityMobilePresentationV1 {
  code?: "server_is_overloaded" | "slow_down";
  message: typeof MODEL_CAPACITY_DISPLAY_MESSAGE;
  codexErrorInfo: "serverOverloaded";
}

type CapacityCode = "server_is_overloaded" | "slow_down";

interface Candidate {
  value: unknown;
  responseRoot: unknown | null;
  depth: number;
  path: string;
}

interface Match {
  code: CapacityCode | null;
  classification: "upstream-code" | "codex-derived-only";
  record: Record<string, unknown>;
  responseRoot: unknown | null;
  path: string;
}

/**
 * Extracts only model-capacity failure evidence from an official app-server
 * notification. It never traverses turn items, messages, prompts or request
 * bodies. Captured server error/response fields are redacted and byte-bounded
 * before they reach diagnostics.jsonl.
 */
export function modelCapacityDiagnosticFromOfficialMessage(
  message: unknown,
): Record<string, unknown> | null {
  const envelope = asRecord(message);
  if (envelope?.type !== "mcp-notification" || envelope.method !== "turn/completed") {
    return null;
  }
  const params = asRecord(envelope.params);
  if (!params) return null;
  const turn = asRecord(params.turn);
  const match = findCapacityMatch(params, turn);
  if (!match) return null;
  const response = recordFromValue(match.responseRoot);
  const errorType = text(
    match.record.type ?? match.record.errorType ?? match.record.error_type,
  );
  const upstreamMessage = text(match.record.message);
  return {
    captureVersion: "official-model-capacity-diagnostic/v1",
    sourceMethod: "turn/completed",
    threadId: text(params.threadId ?? params.thread_id ?? turn?.threadId ?? turn?.thread_id),
    turnId: text(params.turnId ?? params.turn_id ?? turn?.id ?? turn?.turnId ?? turn?.turn_id),
    classification: match.classification,
    matchedPath: match.path,
    upstreamErrorCode: match.code,
    upstreamErrorType: errorType,
    upstreamErrorMessage: upstreamMessage,
    httpStatus: httpStatus(match.record, response, turn, params),
    requestId: requestId(match.record, response, turn, params),
    retryAfter: retryAfter(match.record, response, turn, params),
    upstreamReplyPresent: match.responseRoot !== null,
    receivedErrorParameters: boundedDiagnosticText(match.record),
    receivedResponseBody: boundedDiagnosticText(match.responseRoot),
    finalDisplayMessage: MODEL_CAPACITY_DISPLAY_MESSAGE,
  };
}

/**
 * Safe PC -> mobile projection. The upstream response body, raw parameters
 * and backend message intentionally remain exclusive to the PC diagnostic.
 */
export function modelCapacityMobilePresentationFromOfficialMessage(
  message: unknown,
): ModelCapacityMobilePresentationV1 | null {
  const envelope = asRecord(message);
  if (envelope?.type !== "mcp-notification" || envelope.method !== "turn/completed") {
    return null;
  }
  const params = asRecord(envelope.params);
  if (!params) return null;
  const match = findCapacityMatch(params, asRecord(params.turn));
  if (!match) return null;
  return {
    ...(match.code ? { code: match.code } : {}),
    message: MODEL_CAPACITY_DISPLAY_MESSAGE,
    codexErrorInfo: "serverOverloaded",
  };
}

function findCapacityMatch(
  params: Record<string, unknown>,
  turn: Record<string, unknown> | null,
): Match | null {
  const queue: Candidate[] = [];
  for (const [ownerName, owner] of [["params", params], ["turn", turn]] as const) {
    if (!owner) continue;
    for (const key of RESPONSE_KEYS) {
      if (owner[key] !== undefined) {
        queue.push({
          value: owner[key],
          responseRoot: owner[key],
          depth: 0,
          path: `${ownerName}.${key}`,
        });
      }
    }
  }
  if (turn?.error !== undefined) {
    queue.push({ value: turn.error, responseRoot: null, depth: 0, path: "turn.error" });
  }
  if (params.error !== undefined) {
    queue.push({ value: params.error, responseRoot: null, depth: 0, path: "params.error" });
  }

  let visited = 0;
  let fallback: Match | null = null;
  while (queue.length > 0 && visited < 128) {
    const current = queue.shift()!;
    visited += 1;
    const record = recordFromValue(current.value);
    if (!record) continue;
    const code = capacityCode(record.code ?? record.errorCode ?? record.error_code);
    if (code) {
      return {
        code,
        classification: "upstream-code",
        record,
        responseRoot: current.responseRoot,
        path: current.path,
      };
    }
    const codexInfo = normalizeCodexInfo(
      text(record.codexErrorInfo ?? record.codex_error_info),
    );
    const message = text(record.message);
    if (!fallback && (
      codexInfo === "serveroverloaded"
      || isFinalCapacityMessage(message)
    )) {
      fallback = {
        code: null,
        classification: "codex-derived-only",
        record,
        responseRoot: current.responseRoot,
        path: current.path,
      };
    }
    if (current.depth >= 6) continue;
    for (const key of TRAVERSAL_KEYS) {
      if (record[key] === undefined) continue;
      queue.push({
        value: record[key],
        responseRoot: current.responseRoot,
        depth: current.depth + 1,
        path: `${current.path}.${key}`,
      });
    }
  }
  return fallback;
}

const RESPONSE_KEYS = [
  "responseBody",
  "response_body",
  "rawResponse",
  "raw_response",
  "upstreamResponse",
  "upstream_response",
  "response",
  "responsePreview",
  "response_preview",
  "body",
] as const;

const TRAVERSAL_KEYS = [
  "error",
  "failure",
  "cause",
  "details",
  "additionalDetails",
  "additional_details",
  "data",
  ...RESPONSE_KEYS,
] as const;

function recordFromValue(value: unknown): Record<string, unknown> | null {
  const record = asRecord(value);
  if (record) return record;
  if (typeof value !== "string" || Buffer.byteLength(value, "utf8") > MAX_CAPTURE_BYTES) {
    return null;
  }
  try {
    return asRecord(JSON.parse(value));
  } catch {
    return null;
  }
}

function capacityCode(value: unknown): CapacityCode | null {
  if (typeof value !== "string") return null;
  const normalized = value.trim().toLowerCase().replace(/[-\s]+/g, "_");
  return CAPACITY_CODES.has(normalized) ? normalized as CapacityCode : null;
}

function isFinalCapacityMessage(value: string | null): boolean {
  if (!value) return false;
  return value.trim().replace(/\s+/g, " ").replace(/\.$/, "")
    === MODEL_CAPACITY_DISPLAY_MESSAGE.slice(0, -1);
}

function normalizeCodexInfo(value: string | null): string {
  return value?.replace(/[^a-z]/gi, "").toLowerCase() ?? "";
}

function httpStatus(...records: Array<Record<string, unknown> | null>): number | string | null {
  for (const record of records) {
    if (!record) continue;
    for (const key of ["httpStatus", "http_status", "statusCode", "status_code"] as const) {
      const value = record[key];
      if (typeof value === "number" && Number.isFinite(value)) return value;
      if (typeof value === "string" && /^\d{3}$/.test(value.trim())) return value.trim();
    }
  }
  return null;
}

function requestId(...records: Array<Record<string, unknown> | null>): string | null {
  for (const record of records) {
    if (!record) continue;
    for (const key of [
      "requestId",
      "request_id",
      "xRequestId",
      "x_request_id",
      "x-oai-request-id",
    ] as const) {
      const value = text(record[key]);
      if (value) return boundedUtf8(value, 1024);
    }
    const headers = asRecord(record.headers);
    if (headers) {
      const value = text(
        headers["x-oai-request-id"]
        ?? headers["x-request-id"]
        ?? headers["X-Oai-Request-Id"],
      );
      if (value) return boundedUtf8(value, 1024);
    }
  }
  return null;
}

function retryAfter(...records: Array<Record<string, unknown> | null>): string | number | null {
  for (const record of records) {
    if (!record) continue;
    const direct = record.retryAfter ?? record.retry_after;
    if (typeof direct === "number" && Number.isFinite(direct)) return direct;
    if (typeof direct === "string" && direct.trim()) return boundedUtf8(direct.trim(), 1024);
    const headers = asRecord(record.headers);
    const header = text(headers?.["retry-after"] ?? headers?.["Retry-After"]);
    if (header) return boundedUtf8(header, 1024);
  }
  return null;
}

function boundedDiagnosticText(value: unknown): string | null {
  if (value === null || value === undefined) return null;
  let textValue: string;
  try {
    const sanitized = sanitizeDiagnosticValue(value);
    textValue = typeof sanitized === "string" ? sanitized : JSON.stringify(sanitized);
  } catch {
    textValue = "[unserializable upstream response]";
  }
  return boundedUtf8(textValue, MAX_CAPTURE_BYTES);
}

function boundedUtf8(value: string, maxBytes: number): string {
  if (Buffer.byteLength(value, "utf8") <= maxBytes) return value;
  let end = value.length;
  while (end > 0 && Buffer.byteLength(value.slice(0, end), "utf8") > maxBytes - 32) {
    end = Math.max(0, end - 512);
  }
  return `${value.slice(0, end)}...[truncated]`;
}

function text(value: unknown): string | null {
  return typeof value === "string" && value.trim() ? value.trim() : null;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}
