// Validates signed admission metadata and local request material.
import { createHash, createHmac, timingSafeEqual } from "node:crypto";

type JsonObject = Record<string, unknown>;
const MAX_EXTERNAL_CONVERSATION_BYTES = 128 * 1024 * 1024;
const STDIO_PROOF = "aiopentool/server-assistant-native/proof/v3\0";
const STDIO_DOMAIN = "aiopentool/server-assistant-native-stdio/domain/v1\0";

export const ASSISTANT_NATIVE_CONTROL_HEADER = "x-aiopentool-assistant-native-control";
export const ASSISTANT_NATIVE_PROOF_HEADER = "X-AiOpenTool-Assistant-Native-Proof";
// Candidate protocol budget is independent of the larger ordinary media limit.
export const MAX_ASSISTANT_NATIVE_V2_BYTES = 16 * 1024 * 1024;
const CONTROL = "aiopentool/server-assistant-native/control/v1\0";
const CONTROL_V2 = "aiopentool/server-assistant-native/control/v2\0";
const SHA = /^[a-f0-9]{64}$/;
const record = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === "object" && !Array.isArray(v);
const text = (v: unknown, max = 256): v is string => typeof v === "string" && v.length > 0 && v.length <= max && v.trim() === v && !/[\u0000-\u001f\u007f]/.test(v);
const hash = (bytes: Uint8Array | string): string => createHash("sha256").update(bytes).digest("hex");
const equal = (a: string, b: string): boolean => a.length === b.length && timingSafeEqual(Buffer.from(a), Buffer.from(b));
export interface AssistantNativeClaims {
  version: 1; kind: "reply" | "compact"; request_id: string; ingress_sha256: string; offer_sha256: string;
  identity_nonce: string; scope: { owner_id: string; session_sha256: string; branch: string; epoch: number; cycle_id: string; source_sha256: string };
  pool: { request_digest: string; plan_revision: string; stage_index: number; nonce: string };
  model: string; body_sha256: string; common_input_sha256: string; native_input_sha256?: string;
  expected_domain?: string; require_domain?: string; issued_at: number; expires_at: number;
}
export type AssistantNativeCandidateId = "original" | "rebind";
export interface AssistantNativeCandidate { id: AssistantNativeCandidateId; domain: string; input_sha256: string }
export interface AssistantNativeClaimsV2 extends Omit<AssistantNativeClaims, "version" | "native_input_sha256" | "expected_domain"> {
  version: 2; native_candidates: AssistantNativeCandidate[];
}
/** Produced only by the authenticated HTTP ingress, never from JSON fields. */
export interface AssistantNativeAdmission { claims: AssistantNativeClaims | AssistantNativeClaimsV2; controlSha256: string }
export interface AssistantNativeMaterial extends AssistantNativeAdmission {
  nativeInput?: Uint8Array;
  nativeCandidates?: { id: AssistantNativeCandidateId; input: Uint8Array }[];
  /** Trusted worker projection only; never accepted from the HTTP wrapper. */
  commonProjection?: { verified: false } | { verified: true; sourceSha256: string; inputSha256: string };
}
// Go escapes these characters in compact typed JSON; the hop MAC always covers
// the original bytes. This comparison also rejects duplicate keys, not just an
// unknown-field projection after JSON.parse has discarded the duplicate.
const goJSON = (v: unknown): string => JSON.stringify(v).replace(/[<>&\u2028\u2029]/g, c => "\\u" + c.charCodeAt(0).toString(16).padStart(4, "0"));
const keys = (v: Record<string, unknown>, allowed: string[]): boolean => Object.keys(v).every(k => allowed.includes(k));
function unpack(token: unknown, secret: string | undefined, namespace: string, strict = false): Record<string, unknown> | undefined {
  if (!text(secret, 65536) || Buffer.byteLength(secret) < 32 || !text(token, 16384)) return;
  const parts = token.split(".");
  if (parts.length !== 2 || !/^[A-Za-z0-9_-]+$/.test(parts[0]) || !SHA.test(parts[1])) return;
  const raw = Buffer.from(parts[0], "base64url");
  if (raw.toString("base64url") !== parts[0] || raw.length > 12288) return;
  const mac = createHmac("sha256", secret).update(namespace).update(raw).digest("hex");
  if (!equal(mac, parts[1])) return;
  try {
    const json = new TextDecoder("utf-8", { fatal: true }).decode(raw), value: unknown = JSON.parse(json);
    if (!record(value) || strict && json !== JSON.stringify(value) && json !== goJSON(value)) return;
    return value;
  }
  catch { return; }
}
function lifetime(value: Record<string, unknown>, now: number): boolean {
  return Number.isSafeInteger(value.issued_at) && Number.isSafeInteger(value.expires_at)
    && Number(value.issued_at) <= now + 10 && Number(value.issued_at) >= now - 120
    && Number(value.expires_at) > now && Number(value.expires_at) > Number(value.issued_at)
    && Number(value.expires_at) - Number(value.issued_at) <= 120;
}
export function readAssistantNativeAdmission(bytes: Uint8Array, header: unknown, secret: string | undefined,
  kind: "reply" | "compact", now = Math.floor(Date.now() / 1000)): AssistantNativeAdmission | undefined {
  const legacy = unpack(header, secret, CONTROL);
  const v2 = legacy?.version === 1 ? undefined : unpack(header, secret, CONTROL_V2, true);
  const value = legacy?.version === 1 ? legacy : v2?.version === 2 ? v2 : undefined;
  if (!value || value.version !== 1 && value.version !== 2 || value.kind !== kind || !lifetime(value, now)
    || !text(value.request_id, 128) || !text(value.identity_nonce, 256) || !text(value.model)
    || ![value.ingress_sha256, value.offer_sha256, value.body_sha256, value.common_input_sha256].every(v => typeof v === "string" && SHA.test(v))
    || value.body_sha256 !== hash(bytes) || bytes.byteLength > MAX_EXTERNAL_CONVERSATION_BYTES) return;
  const scope = value.scope, pool = value.pool;
  if (!record(scope) || !text(scope.owner_id, 128) || !text(scope.branch, 128) || !text(scope.cycle_id, 128)
    || !Number.isSafeInteger(scope.epoch) || Number(scope.epoch) < 0 || ![scope.session_sha256, scope.source_sha256].every(v => typeof v === "string" && SHA.test(v))
    || !record(pool) || pool.request_digest !== value.ingress_sha256 || !text(pool.plan_revision, 128) || !text(pool.nonce, 256)
    || !Number.isSafeInteger(pool.stage_index) || Number(pool.stage_index) < 0) return;
  for (const key of ["native_input_sha256", "expected_domain", "require_domain"])
    if (value[key] !== undefined && (typeof value[key] !== "string" || !SHA.test(value[key] as string))) return;
  if (value.version === 1) {
    if (!!value.native_input_sha256 !== !!value.expected_domain || kind === "compact" && value.native_input_sha256 !== undefined) return;
  } else {
    if (bytes.byteLength + Buffer.byteLength(header as string) > MAX_ASSISTANT_NATIVE_V2_BYTES
      || Number(scope.epoch) <= 0 || Number(pool.stage_index) > 16
      || !keys(value, ["version", "kind", "request_id", "ingress_sha256", "offer_sha256", "identity_nonce", "scope", "pool", "model", "body_sha256", "common_input_sha256", "native_candidates", "require_domain", "issued_at", "expires_at"])
      || !keys(scope, ["owner_id", "session_sha256", "branch", "epoch", "cycle_id", "source_sha256"])
      || !keys(pool, ["request_digest", "plan_revision", "stage_index", "nonce"])
      || !Array.isArray(value.native_candidates) || value.native_candidates.length > 2
      || kind === "compact" && value.native_candidates.length !== 0) return;
    const seen = new Set<string>(); let previous = -1;
    for (const item of value.native_candidates) {
      if (!record(item) || !keys(item, ["id", "domain", "input_sha256"])) return;
      const index = item.id === "original" ? 0 : item.id === "rebind" ? 1 : -1;
      if (index < 0 || index <= previous || ![item.domain, item.input_sha256].every(v => typeof v === "string" && SHA.test(v)) || seen.has(item.domain as string)) return;
      previous = index; seen.add(item.domain as string);
    }
  }
  return { claims: value as unknown as AssistantNativeAdmission["claims"], controlSha256: hash(header as string) };
}
function decodeInput(encoded: unknown, expected: string, limit = MAX_EXTERNAL_CONVERSATION_BYTES): Uint8Array | undefined {
  if (typeof encoded !== "string" || encoded.length > Math.ceil(limit * 4 / 3) || !/^[A-Za-z0-9_-]+$/.test(encoded)) return;
  const raw = Buffer.from(encoded, "base64url");
  if (raw.length > limit || raw.toString("base64url") !== encoded || hash(raw) !== expected) return;
  try { if (!Array.isArray(JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(raw)))) return; } catch { return; }
  return new Uint8Array(raw);
}
/** The wrapper was MAC-bound as raw bytes before worker parsing. Alternative
 * bytes have their own digest and transfer exclusively; no history goes to disk. */
export function assistantNativeMaterial(admission: AssistantNativeAdmission | undefined, encoded: unknown, model: unknown, candidates?: unknown): AssistantNativeMaterial | undefined {
  if (!admission || model !== admission.claims.model) return;
  if (admission.claims.version === 2) {
    const commonOnly = { ...admission, nativeCandidates: [] };
    if (encoded !== undefined) return commonOnly;
    const claims = admission.claims.native_candidates;
    // Standalone compact has no wrapper field, and is always capture-only.
    if (admission.claims.kind === "compact" && candidates === undefined) return { ...admission, nativeCandidates: [] };
    if (!Array.isArray(candidates) || candidates.length !== claims.length) return commonOnly;
    const nativeCandidates: NonNullable<AssistantNativeMaterial["nativeCandidates"]> = [];
    let total = 0;
    for (let i = 0; i < claims.length; i++) {
      const item = candidates[i];
      if (!record(item) || !keys(item, ["id", "input"]) || item.id !== claims[i].id) return commonOnly;
      const input = decodeInput(item.input, claims[i].input_sha256, MAX_ASSISTANT_NATIVE_V2_BYTES);
      if (!input || (total += input.byteLength) > MAX_ASSISTANT_NATIVE_V2_BYTES) return commonOnly;
      nativeCandidates.push({ id: claims[i].id, input });
    }
    return { ...admission, nativeCandidates };
  }
  if (candidates !== undefined) return;
  const expected = admission.claims.native_input_sha256;
  if (!expected) return encoded === undefined ? { ...admission } : undefined;
  const nativeInput = decodeInput(encoded, expected);
  return nativeInput ? { ...admission, nativeInput } : undefined;
}
export function assistantNativeRequiredFailure(): Error {
  return Object.assign(new Error("client_native_required_domain_unavailable"), { code: "client_native_required_domain_unavailable", statusCode: 400, nativeSendNotStarted: true });
}
function readableCommon(input: unknown): boolean {
  if (!Array.isArray(input) || input.length === 0) return false;
  const pending: unknown[] = [input];
  while (pending.length) {
    const value = pending.pop();
    if (Array.isArray(value)) { for (const item of value) pending.push(item); }
    else if (record(value)) {
      if (["encrypted_content", "encrypted_reasoning", "thought_signature", "thoughtSignature", "reasoning_signature"].some(k => Object.hasOwn(value, k))
        || value.type === "compaction" || value.type === "item_reference") return false;
      for (const item of Object.values(value)) pending.push(item);
    }
  }
  return true;
}

export interface AssistantNativeStdioSelection {
  admission: AssistantNativeAdmission;
  domain: string;
  model: string;
  selected: "common" | "native";
  selectedCandidateId?: AssistantNativeCandidateId;
  selectedSourceInputSha256: string;
}

/** These are observations of the pinned official process's stdio transaction,
 * never hashes of an unobserved provider HTTP request. The caller binds actual
 * writes/ACKs, final typed input and same-thread/turn completed response IDs. */
export interface AssistantNativeStdioExecution {
  cli_sha256: string;
  process_identity_sha256: string;
  rpc_transcript_sha256: string;
  rpc_input_sha256: string;
  thread_id: string;
  turn_id: string;
  response_ids: string[];
}

export interface AssistantNativeStdioProof {
  version: 3;
  transport: "official_app_server_stdio";
  kind: "reply" | "compact";
  request_id: string;
  control_sha256: string;
  body_sha256: string;
  selected_source_input_sha256: string;
  domain: string;
  model: string;
  selected: "common" | "native";
  selected_candidate_id: AssistantNativeCandidateId | "";
  output_sha256: string;
  run_id?: string;
  turn_id?: string;
  issued_at: number;
  expires_at: number;
  execution: AssistantNativeStdioExecution;
}

/** accountReadResult is from this same running CLI's account/read RPC with
 * experimentalApi enabled, not an ingress field, email or auth.json guess.
 * The adapter must check it again at completion and discard authority on
 * identity/process changes. Token refresh within the same account is stable. */
export function nativeStdioDomain(material: AssistantNativeAdmission | undefined, accountReadResult: unknown,
  model: string, secret: string | undefined): string | undefined {
  if (!material || !text(secret, 65536) || Buffer.byteLength(secret) < 32 || model !== material.claims.model
    || !record(accountReadResult) || !record(accountReadResult.account) || accountReadResult.account.type !== "chatgpt"
    || !record(accountReadResult.workspaceRouting)) return;
  const routing = accountReadResult.workspaceRouting;
  if (!text(routing.chatgptAccountId) || !text(routing.backendOrigin)
    || !["NO_CONSTRAINT", "us", "us_cr"].includes(routing.accountRoutingOverride as string)) return;
  let origin: string;
  try {
    const url = new URL(routing.backendOrigin);
    if (url.protocol !== "https:" || url.origin !== "https://chatgpt.com" || url.username || url.password
      || url.search || url.hash || url.pathname !== "/") return;
    origin = url.origin;
  } catch { return; }
  const s = material.claims.scope;
  const identity = [origin, routing.chatgptAccountId, routing.accountRoutingOverride, model,
    s.owner_id, s.session_sha256, s.branch, s.epoch];
  return createHmac("sha256", secret).update(STDIO_DOMAIN).update(JSON.stringify(identity)).digest("hex");
}

/** Reuse the authenticated common/candidate selection rules. Only input may
 * change: model, tools and other options always remain from commonRequest.
 * Typed app-server conversion happens later and is bound separately in v3. */
export function selectAssistantNative(material: AssistantNativeMaterial | undefined, domain: string | undefined,
  commonRequest: JsonObject): { request: JsonObject; selection?: AssistantNativeStdioSelection } {
  const unchanged = { request: commonRequest };
  if (!material) return unchanged;
  const required = material.claims.require_domain;
  const miss = () => { if (required) throw assistantNativeRequiredFailure(); return unchanged; };
  if (!lifetime(material.claims as unknown as JsonObject, Math.floor(Date.now() / 1000))
    || commonRequest.model !== material.claims.model || !domain || !SHA.test(domain)
    || required && !equal(required, domain)) return miss();
  // Both source spellings are already supported by the old Go/JS MAC path.
  // Optional invalid/opaque common data must never acquire native authority.
  try {
    if (!readableCommon(commonRequest.input) || ![hash(JSON.stringify(commonRequest.input)), hash(goJSON(commonRequest.input))]
      .includes(material.claims.common_input_sha256)) return miss();
  } catch { return miss(); }
  let request = commonRequest;
  let selected: "common" | "native" = "common";
  let selectedCandidateId: AssistantNativeCandidateId | undefined;
  let source = material.claims.common_input_sha256;
  if (material.claims.version === 2) {
    for (const candidate of material.claims.native_candidates) {
      const bytes = material.nativeCandidates?.find(item => item.id === candidate.id)?.input;
      if (!bytes || hash(bytes) !== candidate.input_sha256 || !equal(candidate.domain, domain)) continue;
      try {
        const input: unknown = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
        if (Array.isArray(input)) {
          request = { ...commonRequest, input }; selected = "native";
          selectedCandidateId = candidate.id; source = candidate.input_sha256;
        }
      } catch { /* An unusable optional candidate preserves common history. */ }
    }
  } else if (material.nativeInput && material.claims.expected_domain && equal(material.claims.expected_domain, domain)
    && hash(material.nativeInput) === material.claims.native_input_sha256) {
    try {
      const input: unknown = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(material.nativeInput));
      if (Array.isArray(input)) {
        request = { ...commonRequest, input }; selected = "native";
        selectedCandidateId = "original"; source = material.claims.native_input_sha256!;
      }
    } catch { /* Optional legacy native miss preserves common history. */ }
  }
  const limit = material.claims.version === 2 ? MAX_ASSISTANT_NATIVE_V2_BYTES : MAX_EXTERNAL_CONVERSATION_BYTES;
  if (Buffer.byteLength(JSON.stringify(request)) > limit) {
    request = commonRequest; selected = "common"; selectedCandidateId = undefined; source = material.claims.common_input_sha256;
  }
  if (Buffer.byteLength(JSON.stringify(request)) > limit) return miss();
  return { request, selection: { admission: material, domain, model: material.claims.model, selected,
    ...(selectedCandidateId ? { selectedCandidateId } : {}), selectedSourceInputSha256: source } };
}

function validExecution(value: AssistantNativeStdioExecution): boolean {
  const wireText = (v: unknown): v is string => text(v) && Buffer.byteLength(v) <= 256;
  return record(value) && keys(value, ["cli_sha256", "process_identity_sha256", "rpc_transcript_sha256", "rpc_input_sha256", "thread_id", "turn_id", "response_ids"])
    && [value.cli_sha256, value.process_identity_sha256, value.rpc_transcript_sha256, value.rpc_input_sha256]
      .every(v => typeof v === "string" && SHA.test(v))
    && wireText(value.thread_id) && wireText(value.turn_id) && Array.isArray(value.response_ids)
    && value.response_ids.length > 0 && value.response_ids.length <= 64 && value.response_ids.every(v => wireText(v))
    && new Set(value.response_ids).size === value.response_ids.length;
}

/** Sign only after the existing request has completed and its delivery bytes
 * are known. A long request gets a fresh proof; expiry does not re-send it. */
export function completeAssistantNativeStdio(selection: AssistantNativeStdioSelection | undefined,
  execution: AssistantNativeStdioExecution, outputSha256: string, secret: string | undefined,
  ids?: { runId: string; turnId: string }, now = Math.floor(Date.now() / 1000)): string | undefined {
  if (!selection || !text(secret, 65536) || Buffer.byteLength(secret) < 32 || !SHA.test(outputSha256)
    || !validExecution(execution) || !SHA.test(selection.domain) || !Number.isSafeInteger(now)) return;
  const c = selection.admission.claims;
  if (selection.model !== c.model || now < c.issued_at || !Number.isSafeInteger(now + 120)
    || c.require_domain && c.require_domain !== selection.domain
    || c.kind === "reply" && (!ids || !text(ids.runId) || !text(ids.turnId))
    || c.kind === "compact" && (ids !== undefined || execution.response_ids.length !== 1)) return;
  let expected = c.common_input_sha256;
  if (selection.selected === "native") {
    if (c.version === 2) {
      const candidate = c.native_candidates.find(item => item.id === selection.selectedCandidateId && item.domain === selection.domain);
      if (!candidate) return;
      expected = candidate.input_sha256;
    } else {
      if (selection.selectedCandidateId !== "original" || selection.domain !== c.expected_domain || !c.native_input_sha256) return;
      expected = c.native_input_sha256;
    }
  } else if (selection.selected !== "common" || selection.selectedCandidateId !== undefined) return;
  if (selection.selectedSourceInputSha256 !== expected || !SHA.test(expected)) return;
  const proof: AssistantNativeStdioProof = { version: 3, transport: "official_app_server_stdio", kind: c.kind,
    request_id: c.request_id, control_sha256: selection.admission.controlSha256, body_sha256: c.body_sha256,
    selected_source_input_sha256: expected, domain: selection.domain, model: selection.model, selected: selection.selected,
    selected_candidate_id: selection.selectedCandidateId ?? "", output_sha256: outputSha256,
    ...(ids ? { run_id: ids.runId, turn_id: ids.turnId } : {}), issued_at: now, expires_at: now + 120,
    execution: { ...execution, response_ids: [...execution.response_ids] } };
  const raw = Buffer.from(JSON.stringify(proof));
  const token = raw.toString("base64url") + "." + createHmac("sha256", secret).update(STDIO_PROOF).update(raw).digest("hex");
  // The unchanged private hop accepts at most 16 KiB. An oversized optional
  // proof does not turn the already completed business request into a failure.
  return token.length <= 16384 ? token : undefined;
}
