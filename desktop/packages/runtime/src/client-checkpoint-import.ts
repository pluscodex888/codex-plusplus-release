import { createDecipheriv, createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { gunzipSync } from "node:zlib";

type Row = Record<string, unknown>;
export interface ClientCheckpointIdentity { account: string; source: string; thread: string }
export const CHECKPOINT_IMPORT_PROTOCOL = "aiot.client-checkpoint-import.v1";
export const CHECKPOINT_IMPORT_TRANSPORT_CAPABILITY = "aiot.checkpoint-import-transport.v1";
export const CHECKPOINT_CAPABILITIES_PATH = "/v1/context-summary/capabilities";
export const CHECKPOINT_IMPORT_PATH = "/v1/context-summary/checkpoint-import";
export const CHECKPOINT_IMPORTS_HEADER = "X-AiOpenTool-Checkpoint-Imports";
const PREFIX = "codexpp_compact_v1.";
const COMPRESSED_PREFIX = "codexpp_compact_v2.";
const MAX_BYTES = 64 * 1024 * 1024;
export const CHECKPOINT_IMPORT_MAX_REQUEST_BYTES = 2 * 1024 * 1024;
const row = (value: unknown): value is Row => !!value && typeof value === "object" && !Array.isArray(value);
const canonical = (value: unknown): string => JSON.stringify(value, (_key, item) => row(item)
  ? Object.fromEntries(Object.keys(item).sort().map(key => [key, item[key]])) : item);
const sha = (value: string): string => createHash("sha256").update(value).digest("hex");
const identifier = (value: unknown, max = 256): value is string => typeof value === "string" && value.length > 0
  && value.length <= max && !/[\u0000-\u001f\u007f]/.test(value);
const fail = (code: string): never => { throw new Error(code); };

export function requireCheckpointImportTransport(method: number, imports: string | undefined, negotiated: boolean): void {
  if (([26, 27, 28].includes(method) || imports !== undefined) && !negotiated) fail("checkpoint_import_transport_unsupported");
}

export interface ClientCheckpointMaterial {
  payload_kind: "legacy_summary" | "replacement_v2";
  checkpoint: Row;
  history: Row[];
  covered: string[];
}
export interface ClientCheckpointImportPayload {
  version: typeof CHECKPOINT_IMPORT_PROTOCOL;
  source_id: string;
  branch: "main";
  expected_epoch: number;
  expected_source_revision: number;
  new_lifecycle_from_epoch?: number;
  payload_kind: ClientCheckpointMaterial["payload_kind"];
  checkpoint: Row;
  history: Row[];
  covered_prefix: Row[];
}

/** Opens only our authenticated outer envelope. Provider ciphertext stays opaque.
 * No key creation, model call, history mutation, or tool execution takes place. */
export function decodeClientCheckpoint(key: Uint8Array, identity: ClientCheckpointIdentity, checkpoint: unknown): ClientCheckpointMaterial {
  if (key.byteLength !== 32 || ![identity.account, identity.source, identity.thread].every(value => identifier(value))) fail("checkpoint_import_identity_or_key_invalid");
  if (!row(checkpoint) || checkpoint.type !== "compaction" || typeof checkpoint.encrypted_content !== "string") fail("checkpoint_import_not_local");
  const item = checkpoint as Row;
  const encrypted = item.encrypted_content as string;
  const compressed = encrypted.startsWith(COMPRESSED_PREFIX);
  if (!compressed && !encrypted.startsWith(PREFIX)) fail("checkpoint_import_not_local");
  const encoded = encrypted.slice(compressed ? COMPRESSED_PREFIX.length : PREFIX.length);
  if (encoded.length > Math.ceil(MAX_BYTES / 3) * 4 || !/^[A-Za-z0-9+/]+={0,2}$/.test(encoded)) fail("checkpoint_import_envelope_invalid");
  const bytes = Buffer.from(encoded, "base64");
  if (bytes.length < 29 || bytes.length > MAX_BYTES || bytes.toString("base64") !== encoded) fail("checkpoint_import_envelope_invalid");
  const scope = sha(JSON.stringify([identity.account, identity.source, identity.thread]));
  let value: unknown;
  try {
    const decipher = createDecipheriv("aes-256-gcm", key, bytes.subarray(0, 12));
    decipher.setAAD(Buffer.from(scope)); decipher.setAuthTag(bytes.subarray(12, 28));
    const payload = Buffer.concat([decipher.update(bytes.subarray(28)), decipher.final()]);
    if (compressed && payload.length < 651) fail("checkpoint_import_envelope_invalid");
    const plain = compressed ? gunzipSync(payload.subarray(650), { maxOutputLength: MAX_BYTES }) : payload;
    value = JSON.parse(plain.toString("utf8"));
  } catch { fail("checkpoint_import_unreadable"); }
  if (!row(value) || value.version !== 1 || value.scope !== scope || typeof value.summary !== "string" || !value.summary.trim()) fail("checkpoint_import_payload_invalid");
  const decoded = value as Row;
  const fields = ["retained", "tail", "covered"].map(name => Object.hasOwn(decoded, name));
  if (fields.some(Boolean) && !fields.every(Boolean)) fail("checkpoint_import_payload_invalid");
  const v2 = fields.every(Boolean);
  if (v2 && (!Array.isArray(decoded.retained) || !decoded.retained.every(row)
    || !Array.isArray(decoded.tail) || !decoded.tail.every(row) || !Array.isArray(decoded.covered)
    || !decoded.covered.every(id => typeof id === "string" && /^[a-f0-9]{64}$/.test(id)))) fail("checkpoint_import_payload_invalid");
  const summary: Row = { type: "message", role: "user", content: [{ type: "input_text",
    text: `[Historical context handoff. Completed actions must not be repeated.]\n${decoded.summary}` }] };
  // v1/v2 prefixes are compression formats, not history layouts. Legacy
  // retained/tail are already outside the checkpoint in the current input.
  return { payload_kind: v2 ? "replacement_v2" : "legacy_summary", checkpoint: structuredClone(item),
    history: structuredClone(v2 ? [...decoded.retained as Row[], summary, ...decoded.tail as Row[]] : [summary]),
    covered: v2 ? [...decoded.covered as string[]] : [] };
}

/** A missing old key remains missing; migration must never create a new key. */
export function readClientCheckpoint(root: string, identity: ClientCheckpointIdentity, checkpoint: unknown): ClientCheckpointMaterial {
  let key: Buffer;
  try { key = readFileSync(join(root, "checkpoint.key")); }
  catch { return fail("checkpoint_import_key_unavailable"); }
  try { return decodeClientCheckpoint(key, identity, checkpoint); }
  finally { key.fill(0); }
}

export function prepareClientCheckpointImport(options: {
  material: ClientCheckpointMaterial; input: unknown[]; checkpointIndex: number; sourceId: string;
  expectedEpoch: number; expectedSourceRevision: number;
  newLifecycleFromEpoch?: number;
}): { payload: ClientCheckpointImportPayload; coveredIndices: number[] } {
  const { material, input, checkpointIndex } = options;
  if (options.newLifecycleFromEpoch !== undefined && (!Number.isSafeInteger(options.newLifecycleFromEpoch)
    || options.newLifecycleFromEpoch < 1 || options.expectedEpoch !== options.newLifecycleFromEpoch + 1
    || options.expectedSourceRevision !== 0)) fail("checkpoint_import_lifecycle_invalid");
  if (!identifier(options.sourceId) || !Number.isSafeInteger(options.expectedEpoch) || options.expectedEpoch < 0
    || !Number.isSafeInteger(options.expectedSourceRevision) || options.expectedSourceRevision < 0
    || !Number.isInteger(checkpointIndex) || checkpointIndex < 0 || checkpointIndex >= input.length
    || canonical(input[checkpointIndex]) !== canonical(material.checkpoint)) fail("checkpoint_import_request_invalid");
  const counts = new Map<string, number>();
  for (const id of material.covered) counts.set(id, (counts.get(id) ?? 0) + 1);
  const coveredIndices: number[] = [];
  const coveredPrefix: Row[] = [];
  // Only authenticated coverage and whole-item matches before this exact
  // checkpoint can suppress native reinjection. No tools or trailing items.
  for (let index = 0; index < checkpointIndex; index++) {
    const item = input[index];
    if (!row(item) || !["user", "developer"].includes(String(item.role))) continue;
    const id = sha(canonical(item)), count = counts.get(id) ?? 0;
    if (count > 0) { coveredIndices.push(index); coveredPrefix.push(structuredClone(item)); counts.set(id, count - 1); }
  }
  const payload: ClientCheckpointImportPayload = { version: CHECKPOINT_IMPORT_PROTOCOL, source_id: options.sourceId,
    branch: "main", expected_epoch: options.expectedEpoch, expected_source_revision: options.expectedSourceRevision,
    ...(options.newLifecycleFromEpoch === undefined ? {} : { new_lifecycle_from_epoch: options.newLifecycleFromEpoch }),
    payload_kind: material.payload_kind, checkpoint: structuredClone(material.checkpoint), history: structuredClone(material.history),
    covered_prefix: coveredPrefix };
  if (Buffer.byteLength(JSON.stringify(payload)) > CHECKPOINT_IMPORT_MAX_REQUEST_BYTES) fail("checkpoint_import_request_too_large");
  return { payload, coveredIndices };
}

export function checkpointImportSession(headers: Headers): string | undefined {
  const primary = headers.get("Session_id"), alternate = headers.get("X-CodexPP-Session-Id");
  if (primary !== null && alternate !== null && primary !== alternate) fail("checkpoint_import_session_conflict");
  const session = primary ?? alternate;
  if (session === null) return undefined;
  if (!identifier(session, 128) || /[/\\?#]/.test(session)) fail("checkpoint_import_session_invalid");
  return session;
}

export function checkpointImportIDs(value: string | null): string | undefined {
  if (value === null) return undefined;
  const ids = value.split(",");
  if (!ids.length || ids.length > 16 || new Set(ids).size !== ids.length
    || ids.some(id => !/^[a-f0-9]{64}$/.test(id))) fail("checkpoint_import_ids_invalid");
  return ids.join(",");
}

/** Fixed business routes only; no arbitrary forwarding and no POST retry. */
export function checkpointImportBridgeRequest(path: string, method: string, body: Buffer, sessionId?: string):
  { method: number; body: Buffer; chunkable: boolean } | undefined {
  if (!path.startsWith(CHECKPOINT_CAPABILITIES_PATH) && !path.startsWith(CHECKPOINT_IMPORT_PATH)) return undefined;
  const invalid = () => fail("checkpoint_import_route_invalid");
  if (!sessionId || !identifier(sessionId) || /[#\\]/.test(path)) return invalid();
  const parsed = new URL(path, "http://loopback.invalid");
  if (parsed.origin !== "http://loopback.invalid" || !path.startsWith("/")) return invalid();
  if (path === CHECKPOINT_CAPABILITIES_PATH && method === "GET" && body.length === 0)
    return { method: 26, body: Buffer.from("{}"), chunkable: false };
  if (path === CHECKPOINT_IMPORT_PATH && method === "POST" && body.length > 0 && body.length <= CHECKPOINT_IMPORT_MAX_REQUEST_BYTES)
    return { method: 27, body, chunkable: true };
  if (parsed.pathname === CHECKPOINT_IMPORT_PATH && method === "GET" && body.length === 0) {
    const entries = [...parsed.searchParams];
    if (entries.length !== 1 || entries[0][0] !== "receipt_id" || !/^[a-f0-9]{64}$/.test(entries[0][1])) return invalid();
    return { method: 28, body: Buffer.from(JSON.stringify({ receipt_id: entries[0][1] })), chunkable: false };
  }
  return invalid();
}
