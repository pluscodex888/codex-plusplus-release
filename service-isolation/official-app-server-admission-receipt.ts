import { createHash, createHmac } from "node:crypto";

export const ADMISSION_NONCE_HEADER = "x-aiopentool-assistant-admission-nonce";
const SCHEMA = "aiot.server-assistant.prestart.v1";
const initializationBoundary = Symbol("local-native-initialization-failure");
type MarkedError = Error & { code: string; statusCode: number; generation_outcome: "not_started"; [initializationBoundary]: true };

/** Called only by ensureNativeReady's failed transport.start/initialize path.
 * It must never wrap thread/start, turn/start, a tool reply, or an active turn.
 * The private marker cannot be supplied by a JSON client or a provider event. */
export function markUnstartedInitialization(error: unknown): Error {
  const value = error instanceof Error ? error : new Error(String(error));
  const fields = value as Error & { code?: unknown; statusCode?: unknown; generation_outcome?: unknown };
  if (value.name === "AbortError" || fields.code === "ABORT_ERR" || fields.generation_outcome === "canceled") return value;
  const code = /^[A-Za-z0-9_.:-]{1,128}$/u.test(value.message) ? value.message
    : typeof fields.code === "string" && /^[A-Za-z0-9_.:-]{1,128}$/u.test(fields.code) ? fields.code : "official_app_server_initialization_failed";
  const status = typeof fields.statusCode === "number" && Number.isInteger(fields.statusCode)
    && fields.statusCode >= 400 && fields.statusCode <= 599 ? fields.statusCode : 503;
  const result = Object.assign(new Error(value.message, { cause: value }), { code, statusCode: status, generation_outcome: "not_started" as const });
  Object.defineProperty(result, initializationBoundary, { value: true });
  return result;
}

/** Bind a local pre-generation fact to this exact authenticated HTTP attempt.
 * Unknown/late errors, canceled callers, missing keys and old callers keep the
 * original conservative admission behavior. A body claim alone is not proof. */
export function initializationRejection(error: unknown, raw: Buffer, nonce: unknown,
  secret: string | undefined, path: string, signal?: AbortSignal): { status: number; body: Record<string, unknown> } | undefined {
  if (!(error instanceof Error) || (error as Partial<MarkedError>)[initializationBoundary] !== true || signal?.aborted
    || typeof nonce !== "string" || !/^[0-9a-f]{32}$/u.test(nonce) || !secret || Buffer.byteLength(secret) < 32
    || !["/codexpp/server-assistant/sessions/sync", "/v1/responses"].includes(path)) return;
  const failure = error as MarkedError;
  const receipt = { schema: SCHEMA, nonce, request_sha256: createHash("sha256").update(raw).digest("hex"),
    method: "POST", path, phase: "initialization", generation_outcome: "not_started", status: failure.statusCode, code: failure.code };
  const message = [receipt.schema, receipt.nonce, receipt.request_sha256, receipt.method, receipt.path,
    receipt.phase, receipt.generation_outcome, String(receipt.status), receipt.code].join("\n");
  const signature = createHmac("sha256", secret).update(message).digest("hex");
  const messageForCaller = failure.message.split(secret).join("[REDACTED]")
    .replace(/([a-z][a-z0-9+.-]*:\/\/)[^/\s@]+@/giu, "$1[REDACTED]@");
  return { status: receipt.status, body: { error: { code: failure.code, message: messageForCaller, type: "server_assistant_error",
    server_assistant: { family: "server_assistant_failure", code: failure.code, stage: "initialization",
      generation_outcome: "not_started", admission_receipt: { ...receipt, signature } } } } };
}
