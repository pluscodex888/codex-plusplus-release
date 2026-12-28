import { createHash } from "node:crypto";
import { sanitizeDiagnosticValue } from "./diagnostic-sanitizer";
import { modelCapacityMobilePresentationFromOfficialMessage } from "./model-capacity-diagnostic";

const MAX_MOBILE_NOTIFICATION_BYTES = 400 * 1024;
const MAX_VISIBLE_TEXT_BYTES = 64 * 1024;
const MAX_GENERATED_IMAGE_BYTES = 20 * 1024 * 1024;

type JsonPrimitive = string | number | boolean | null;
type JsonValue = JsonPrimitive | readonly JsonValue[] | { readonly [key: string]: JsonValue };

interface NotificationSourceV1 {
  kind: "notification";
  method: string;
  params: JsonValue;
}

/**
 * Single authority for every desktop-runtime notification that can cross the
 * PC -> Host -> gateway -> mobile event route. Official notifications may
 * embed generated-image base64; those bytes belong to the authenticated asset
 * channel and must never be copied into a realtime/replay envelope.
 */
export function sanitizeDesktopRuntimeEventSourceForMobileV1<T>(
  source: T,
): T {
  const record = asRecord(source);
  if (record?.kind !== "notification" || typeof record.method !== "string") {
    // Future providers and non-notification event kinds still cross the same
    // appendEvent boundary. Recursively remove image-generation result bytes
    // so adding a new projection cannot silently create a second policy.
    return scrubGeneratedImageBytes(clone(source) as unknown as JsonValue) as unknown as T;
  }
  const notification = record as unknown as NotificationSourceV1;
  const params = notification.method === "turn/completed"
    ? compactTurn(notification.params, "agentMessage")
    : notification.method === "turn/started"
      ? compactTurn(notification.params, "userMessage")
      : notification.method === "item/completed"
        ? compactCompletedItem(notification.params)
        : notification.method === "error"
          ? compactError(notification.params)
          : scrubGeneratedImageBytes(notification.params);
  const sanitized: NotificationSourceV1 = {
    kind: "notification",
    method: notification.method,
    params,
  };
  if (Buffer.byteLength(JSON.stringify(sanitized), "utf8") <= MAX_MOBILE_NOTIFICATION_BYTES) {
    return sanitized as unknown as T;
  }
  return {
    kind: "notification",
    method: notification.method,
    params: compactCorrelationOnly(params),
  } as unknown as T;
}

function compactTurn(value: JsonValue, messageType: "userMessage" | "agentMessage"): JsonValue {
  const params = asRecord(value) ?? {};
  const turn = asRecord(params.turn) ?? {};
  const capacityPresentation = messageType === "agentMessage"
    ? modelCapacityMobilePresentationFromOfficialMessage({
      type: "mcp-notification",
      method: "turn/completed",
      params,
    })
    : null;
  const failurePresentation = messageType === "agentMessage" && !capacityPresentation
    ? providerFailureMobilePresentation(params, turn)
    : null;
  const rawItems = Array.isArray(turn.items) ? turn.items : [];
  const messages = rawItems
    .map(asRecord)
    .filter((item): item is Record<string, JsonValue> => (
      normalizeType(item?.type) === normalizeType(messageType)
    ))
    .map(compactMessageItem);
  const selectedMessages = messageType === "agentMessage"
    ? messages.slice(-1)
    : messages;
  const generatedImages = rawItems
    .map(asRecord)
    .map(generatedImageIdentity)
    .filter((identity): identity is Record<string, JsonValue> => Boolean(identity));
  return definedObject({
    threadId: params.threadId,
    turnId: params.turnId,
    turn: definedObject({
      id: turn.id,
      threadId: turn.threadId,
      status: turn.status,
      createdAt: turn.createdAt,
      startedAt: turn.startedAt,
      completedAt: turn.completedAt,
      error: capacityPresentation
        ? definedObject({
          code: capacityPresentation.code,
          message: capacityPresentation.message,
          codexErrorInfo: capacityPresentation.codexErrorInfo,
        })
        : failurePresentation ?? undefined,
      items: selectedMessages,
    }),
    generatedImages,
  });
}

/**
 * Preserve a provider's stable business error for mobile. The previous
 * projection only carried capacity errors, so a Zhipu `insufficient_quota`
 * response became an empty failed turn and the mobile UI replaced it with a
 * generic "model call failed" notice. Only the bounded code/message pair is
 * projected; raw response bodies, headers and request details stay on PC.
 */
export function providerFailureMobilePresentation(
  params: Record<string, JsonValue>,
  turn: Record<string, JsonValue>,
): Record<string, JsonValue> | null {
  const candidates: unknown[] = [
    turn.error,
    params.error,
    params.response_body,
    params.responseBody,
    params.raw_response,
    params.rawResponse,
    params.upstream_response,
    params.upstreamResponse,
    typeof params.message === "string" ? { message: params.message } : null,
  ];
  const visited = new Set<object>();
  let visits = 0;
  while (candidates.length > 0 && visits < 64) {
    const candidate = candidates.shift();
    const record = asRecord(candidate);
    if (!record) {
      if (typeof candidate === "string") {
        const parsed = parseJsonRecord(candidate);
        if (parsed) candidates.push(parsed);
        else if (candidate.trim()) candidates.push({ message: candidate });
      }
      continue;
    }
    if (visited.has(record)) continue;
    visited.add(record);
    visits += 1;
    const code = errorCode(record.code ?? record.errorCode ?? record.error_code ?? record.type);
    const message = safeErrorMessage(record.message ?? record.msg ?? record.detail);
    const info = asRecord(record.codexErrorInfo);
    const infoStatus = info && Object.values(info).map(asRecord).find(entry => entry?.httpStatusCode !== undefined)?.httpStatusCode;
    const status = record.httpStatus ?? record.http_status ?? record.statusCode ?? record.status_code ?? infoStatus;
    const httpStatus = typeof status === "number" && Number.isInteger(status) && status >= 100 && status <= 599 ? status : undefined;
    const requestId = errorCode(record.requestId ?? record.request_id ?? record.requestID);
    const codexErrorInfo = errorCode(record.codexErrorInfo);
    if (code || message || httpStatus || codexErrorInfo) {
      return definedObject({
        code,
        message,
        httpStatus,
        requestId,
        codexErrorInfo,
      });
    }
    for (const key of ["error", "failure", "cause", "details", "data", "response"] as const) {
      if (record[key] !== undefined) candidates.push(record[key]);
    }
  }
  return null;
}

function compactError(value: JsonValue): JsonValue {
  const params = asRecord(value) ?? {};
  return definedObject({
    threadId: params.threadId,
    turnId: params.turnId,
    willRetry: params.willRetry,
    error: providerFailureMobilePresentation(params, {}) ?? undefined,
  });
}

/** Reopening a thread must use its current final turn, never a previous failed turn. */
export function latestOfficialTurnFailureForMobile(value: unknown): Record<string, JsonValue> | undefined {
  const thread = asRecord(value);
  const turns = thread && Array.isArray(thread.turns) ? thread.turns : [];
  const turn = asRecord(turns.at(-1));
  if (!thread || typeof thread.id !== "string" || !turn || typeof turn.id !== "string"
    || !["failed", "error", "systemerror"].includes(String(turn.status).toLowerCase())) return undefined;
  const error = providerFailureMobilePresentation({}, turn);
  return error ? { threadId: thread.id, turnId: turn.id, ...error } : undefined;
}

function errorCode(value: JsonValue | undefined): string | undefined {
  if (typeof value !== "string") return undefined;
  const normalized = value.trim();
  if (!normalized || normalized.length > 128 || !/^[A-Za-z0-9._:-]+$/.test(normalized) || /^(?:sk[-_]|zp-)/i.test(normalized)) return undefined;
  return normalized;
}

function safeErrorMessage(value: JsonValue | undefined): string | undefined {
  if (typeof value !== "string" || !value.trim()) return undefined;
  const sanitized = sanitizeDiagnosticValue(value);
  const text = typeof sanitized === "string" ? sanitized : String(sanitized);
  return boundedText(text
    .replace(/(?:["']?(?:api[_-]?key|access[_-]?token|refresh[_-]?token|token|password|secret|authorization|cookie)["']?\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,;}]+)/gi, "[REDACTED-CREDENTIAL]")
    .replace(/(authorization\s*[:=]\s*bearer\s+)[^\s"',}]+/gi, "$1[REDACTED]")
    .replace(/\b(?:Bearer|Basic)\s+[^\s,"'}]+/gi, "[REDACTED-CREDENTIAL]")
    .replace(/https?:\/\/[^\s"'<>]+/gi, "[REDACTED-URL]")
    .replace(/[A-Za-z]:\\[^\r\n]+|\/(?:workspace|home|tmp|var|data|storage|Users)\/[^\s"']+/g, "[REDACTED-PATH]")
    .replace(/\b(?:sk-|gsk_|AIza)[A-Za-z0-9._-]{12,}\b/gi, "[REDACTED-CREDENTIAL]")
    .replace(/[\u0000-\u001f\u007f]/g, " ")
    .replace(/\s+/g, " ")
    .trim());
}

function parseJsonRecord(value: string): Record<string, JsonValue> | null {
  try {
    const parsed: unknown = JSON.parse(value);
    return asRecord(parsed);
  } catch {
    return null;
  }
}

function compactCompletedItem(value: JsonValue): JsonValue {
  const params = asRecord(value) ?? {};
  const item = asRecord(params.item);
  return definedObject({
    threadId: params.threadId,
    turnId: params.turnId,
    itemId: params.itemId,
    item: item && (
      normalizeType(item.type) === "agentmessage"
      || normalizeType(item.type) === "usermessage"
    )
      ? compactMessageItem(item)
      : item
        ? definedObject({
          id: item.id,
          type: item.type,
          status: item.status,
          createdAt: item.createdAt,
          completedAt: item.completedAt,
          generatedImage: generatedImageIdentity(item),
        })
        : undefined,
  });
}

function compactMessageItem(item: Record<string, JsonValue>): JsonValue {
  return definedObject({
    id: item.id,
    type: item.type,
    text: boundedText(item.text),
    content: compactMessageContent(item.content),
    createdAt: item.createdAt,
  });
}

function compactMessageContent(value: JsonValue | undefined): JsonValue | undefined {
  if (typeof value === "string") return boundedText(value);
  if (!Array.isArray(value)) return undefined;
  return value.flatMap(partValue => {
    const part = asRecord(partValue);
    if (!part || !["text", "inputText", "outputText"].includes(String(part.type))) return [];
    return [definedObject({ type: part.type, text: boundedText(part.text) })];
  });
}

function generatedImageIdentity(
  item: Record<string, JsonValue> | null,
): Record<string, JsonValue> | null {
  if (!item || normalizeType(item.type) !== "imagegenerationcall" || typeof item.result !== "string") {
    return null;
  }
  const raw = item.result
    .replace(/^data:image\/(?:png|jpe?g|gif|webp);base64,/i, "")
    .replace(/\s+/g, "");
  if (!raw || raw.length % 4 === 1 || !/^[A-Za-z0-9+/]+={0,2}$/.test(raw)) return null;
  const bytes = Buffer.from(raw + "=".repeat((4 - raw.length % 4) % 4), "base64");
  if (bytes.length < 1 || bytes.length > MAX_GENERATED_IMAGE_BYTES) return null;
  return definedObject({
    itemId: item.id,
    sha256: createHash("sha256").update(bytes).digest("hex"),
    sizeBytes: bytes.length,
  });
}

function scrubGeneratedImageBytes(value: JsonValue): JsonValue {
  if (Array.isArray(value)) return value.map(scrubGeneratedImageBytes);
  const record = asRecord(value);
  if (!record) return typeof value === "string" ? (boundedText(value) ?? "") : value;
  const imageIdentity = generatedImageIdentity(record);
  if (normalizeType(record.type) === "imagegenerationcall") {
    return definedObject({
      ...record,
      result: undefined,
      generatedImage: imageIdentity,
    });
  }
  return Object.fromEntries(
    Object.entries(record).map(([key, child]) => [key, scrubGeneratedImageBytes(child)]),
  );
}

function compactCorrelationOnly(value: JsonValue): JsonValue {
  const params = asRecord(value) ?? {};
  const turn = asRecord(params.turn);
  return definedObject({
    threadId: params.threadId ?? turn?.threadId,
    turnId: params.turnId ?? turn?.id,
    itemId: params.itemId,
    payloadOmitted: true,
  });
}

function boundedText(value: JsonValue | undefined): string | undefined {
  if (typeof value !== "string") return undefined;
  if (Buffer.byteLength(value, "utf8") <= MAX_VISIBLE_TEXT_BYTES) return value;
  let end = value.length;
  while (end > 0 && Buffer.byteLength(value.slice(0, end), "utf8") > MAX_VISIBLE_TEXT_BYTES) {
    end = Math.max(0, end - 1024);
  }
  return value.slice(0, end);
}

function normalizeType(value: JsonValue | undefined): string {
  return typeof value === "string" ? value.replace(/[^a-z]/gi, "").toLowerCase() : "";
}

function definedObject(
  value: Record<string, JsonValue | undefined>,
): Record<string, JsonValue> {
  return Object.fromEntries(
    Object.entries(value).filter((entry): entry is [string, JsonValue] => entry[1] !== undefined),
  );
}

function asRecord(value: unknown): Record<string, JsonValue> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, JsonValue>
    : null;
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}
