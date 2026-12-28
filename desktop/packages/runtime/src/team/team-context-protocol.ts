import { createHash } from "node:crypto";
import { teamReadId } from "./team-read-protocol";

export const TEAM_HISTORY_BYTE_BUDGET = 2 * 1024 * 1024;
export const TEAM_CONTEXT_BYTE_BUDGET = 4 * 1024 * 1024;
export class TeamContextError extends Error {
  constructor(readonly code: string, message: string, readonly status = 400) { super(message); this.name = "TeamContextError"; }
}
export function teamBytesDigest(bytes: string | Uint8Array): string { return createHash("sha256").update(bytes).digest("hex"); }
export function teamIdentifier(value: unknown): string {
  if (typeof value !== "string" || !/^[A-Za-z0-9_.:-]{1,128}$/.test(value)) throw new TeamContextError("team_context_invalid", "invalid team identifier");
  return value;
}
export function teamDigest(value: unknown): string {
  if (typeof value !== "string" || !/^[a-f0-9]{64}$/.test(value)) throw new TeamContextError("team_context_invalid", "invalid SHA-256 digest");
  return value;
}

/** RFC 8785 digest only: callers retain the original UTF-8 bytes for transport/history. */
export function teamJSONDigest(raw: string): string { return teamBytesDigest(canonicalJSON(parseTeamJSON(raw))); }
export function teamHandoffDigest(raw: string): string {
  const content = object(parseTeamJSON(raw));
  const payload = { ...content }; delete payload.payload_digest;
  return teamBytesDigest(canonicalJSON(payload));
}
export function validateTeamHandoff(raw: string): { epoch: string; revision: number; payloadDigest: string; fileDigest: string; lastCommitId: string | undefined; projectKey: string | undefined; parentDigest: string | undefined; objectives?: Record<string, unknown> } {
  const content = object(parseTeamJSON(raw));
  const epoch = teamIdentifier(content.state_epoch);
  if (!Number.isSafeInteger(content.revision) || (content.revision as number) < 0) invalid();
  const payloadDigest = teamHandoffDigest(raw);
  if (payloadDigest !== content.payload_digest) invalid();
  validateTeamDecompositionBaseline(content);
  validateTeamObjectiveContext(content.objectives);
  return { epoch, revision: content.revision as number, payloadDigest, fileDigest: teamBytesDigest(raw),
    ...(content.objectives == null ? {} : { objectives: content.objectives as Record<string, unknown> }),
    lastCommitId: content.last_commit_id === undefined ? undefined : teamIdentifier(content.last_commit_id),
    projectKey: content.project_key === undefined ? undefined : teamIdentifier(content.project_key),
    parentDigest: content.parent_digest === undefined || content.parent_digest === "" ? undefined : teamDigest(content.parent_digest) };
}

/** Match dto.TeamObjectiveContext and its Go omitempty digest. The source
 * object is never normalized for transport; empty legacy objectives stay legal. */
export function validateTeamObjectiveContext(value: unknown): void {
  if (value === undefined || value === null) return;
  const objectives = object(value);
  const keys = ["schema_version", "revision", "long_term", "mid_term", "short_term", "document_refs", "business_design_refs", "technical_design_refs", "digest"];
  exactKeys(objectives, keys);
  const unsigned: Record<string, unknown> = {};
  for (const key of ["schema_version", "revision"]) {
    const n = objectives[key] ?? 0;
    if (!Number.isSafeInteger(n)) invalid();
    if (n !== 0) unsigned[key] = n;
  }
  for (const key of ["long_term", "mid_term", "short_term", "digest"]) {
    const text = string(objectives[key] ?? "");
    if (text !== "" && key !== "digest") unsigned[key] = text;
  }
  for (const key of ["document_refs", "business_design_refs", "technical_design_refs"]) {
    const refs = objectives[key] ?? [];
    if (!Array.isArray(refs)) invalid();
    for (const ref of refs) if (typeof ref !== "string" || !ref.length || ref.length > 128 || /[^A-Za-z0-9_.:-]/.test(ref)) invalid();
    if (refs.length) unsigned[key] = refs;
  }
  const digest = objectives.digest ?? "";
  if (!Object.keys(unsigned).length && digest === "") return;
  if (unsigned.schema_version !== 1 || typeof unsigned.revision !== "number" || unsigned.revision < 1
    || !unsigned.long_term || !unsigned.mid_term || !unsigned.short_term) invalid();
  teamDigest(digest);
  if (teamBytesDigest(canonicalJSON(unsigned)) !== digest) invalid();
}

// A client may preserve a candidate blueprint locally, but it cannot treat a
// malformed or identity-less candidate as a confirmed project baseline. New
// API remains authoritative for the task graph; this check only protects the
// stable identity carried through HANDOFF/CAS and context receipts.
function validateTeamDecompositionBaseline(content: Record<string, unknown>): void {
  const value = content.decomposition_baseline;
  if (value === undefined || value === null) return;
  const baseline = object(value);
  const state = baseline.state ?? baseline.status;
  teamIdentifier(state);
  if (!Number.isSafeInteger(baseline.revision) || (baseline.revision as number) < 1) invalid();
  teamIdentifier(baseline.blueprint_id);
  teamDigest(baseline.digest);
  if (baseline.scope_digest !== undefined && baseline.scope_digest !== "") teamIdentifier(baseline.scope_digest);
}

export function canonicalJSON(value: unknown): string {
  if (value === null || typeof value === "boolean") return JSON.stringify(value);
  if (typeof value === "number") {
    if (!Number.isFinite(value)) throw new TeamContextError("team_context_invalid", "non-finite JSON number");
    return JSON.stringify(value);
  }
  if (typeof value === "string") { validUnicode(value); return JSON.stringify(value); }
  if (Array.isArray(value)) return "[" + value.map(canonicalJSON).join(",") + "]";
  if (value && typeof value === "object" && Object.getPrototypeOf(value) === Object.prototype) {
    return "{" + Object.keys(value).sort().map((key) => {
      validUnicode(key);
      return JSON.stringify(key) + ":" + canonicalJSON((value as Record<string, unknown>)[key]);
    }).join(",") + "}";
  }
  throw new TeamContextError("team_context_invalid", "value is not JSON");
}

/** Reject duplicate keys and lone surrogates before JSON.parse could erase evidence. */
export function parseTeamJSON(raw: string, onValue?: (path: readonly string[], raw: string) => void,
  onNumber?: (raw: string) => void): unknown {
  let at = 0;
  const fail = (): never => { throw new TeamContextError("team_context_invalid", `invalid JSON at byte offset ${Buffer.byteLength(raw.slice(0, at))}`); };
  const ws = () => { while (at < raw.length && /[ \t\r\n]/.test(raw[at])) at++; };
  const string = (): string => {
    const start = at++;
    while (at < raw.length) {
      const char = raw[at++];
      if (char === "\\") { at++; continue; }
      if (char === '"') {
        try { const text: string = JSON.parse(raw.slice(start, at)); validUnicode(text); return text; } catch { return fail(); }
      }
    }
    return fail();
  };
  const value = (path: readonly string[], depth: number): unknown => {
    if (depth > 128) return fail();
    ws(); const start = at; let result: unknown;
    if (raw[at] === '"') result = string();
    else if (raw[at] === "{") {
      at++; ws(); const object: Record<string, unknown> = {}; const seen = new Set<string>();
      if (raw[at] !== "}") for (;;) {
        ws(); if (raw[at] !== '"') return fail(); const key = string();
        if (seen.has(key)) throw new TeamContextError("team_context_invalid", "duplicate JSON object key");
        seen.add(key); ws(); if (raw[at++] !== ":") return fail();
        Object.defineProperty(object, key, { value: value([...path, key], depth + 1), enumerable: true, writable: true, configurable: true });
        ws(); if (raw[at] !== ",") break; at++;
      }
      if (raw[at++] !== "}") return fail(); result = object;
    } else if (raw[at] === "[") {
      at++; ws(); const array: unknown[] = [];
      if (raw[at] !== "]") for (;;) { array.push(value([...path, String(array.length)], depth + 1)); ws(); if (raw[at] !== ",") break; at++; }
      if (raw[at++] !== "]") return fail(); result = array;
    } else {
      const token = /^(?:true|false|null|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)/.exec(raw.slice(at));
      if (!token) return fail(); at += token[0].length;
      if (/^[0-9-]/.test(token[0])) onNumber?.(token[0]);
      result = JSON.parse(token[0]);
      if (typeof result === "number" && !Number.isFinite(result)) return fail();
    }
    onValue?.(path, raw.slice(start, at)); return result;
  };
  const result = value([], 0); ws(); if (at !== raw.length) return fail(); return result;
}

function validUnicode(value: string): void {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = value.charCodeAt(++i);
      if (!(next >= 0xdc00 && next <= 0xdfff)) throw new TeamContextError("team_context_invalid", "unpaired Unicode surrogate");
    } else if (code >= 0xdc00 && code <= 0xdfff) throw new TeamContextError("team_context_invalid", "unpaired Unicode surrogate");
  }
}

export interface ValidatedTeamContext {
  readonly rawBody: string;
  readonly digest: string;
  readonly originalHistoryJson: string;
  readonly envelope: Record<string, unknown>;
}

/** Validate the current dto/team_protocol.go envelope, without rewriting its body. */
export function validateTeamContext(rawBody: string, mode: "submit" | "adopt" = "submit"): ValidatedTeamContext {
  if (Buffer.byteLength(rawBody) > TEAM_CONTEXT_BYTE_BUDGET) throw new TeamContextError("team_context_too_large", "context exceeds 4 MiB", 413);
  let originalHistoryJson = "";
  const envelope = object(parseTeamJSON(rawBody, (path, raw) => { if (path.join(".") === "history.items") originalHistoryJson = raw; }));
  const allowed = new Set(["protocol_version", "client_instance_id", "workspace_id", "workspace_epoch", "project_id", "project_key", "team_id", "session_id", "branch_id", "client_turn_id", "idempotency_key", "base_context_receipt_id", "base_digest", "history", "constraints", "handoff", "workspace_manifest", "file_context", "tools_capabilities", "capabilities_digest", "current_goal", "source_project_ref", "objectives"]);
  if (Object.keys(envelope).some((key) => !allowed.has(key)) || envelope.protocol_version !== 1) invalid();
  for (const key of ["client_instance_id", "workspace_id", "workspace_epoch", "project_key", "session_id", "branch_id", "client_turn_id", "idempotency_key"]) teamIdentifier(envelope[key]);
  if (mode === "adopt") { if (envelope.project_id !== "") invalid(); } else teamIdentifier(envelope.project_id);
  if (typeof envelope.team_id !== "string") invalid();
  teamReadId(envelope.team_id);
  const receipt = string(envelope.base_context_receipt_id), baseDigest = string(envelope.base_digest);
  if (Boolean(receipt) !== Boolean(baseDigest)) invalid();
  if (receipt) { teamIdentifier(receipt); teamDigest(baseDigest); }
  const history = object(envelope.history);
  exactKeys(history, ["mode", "base_snapshot_id", "items"]);
  if (!["full", "delta", "none"].includes(string(history.mode)) || !Array.isArray(history.items)) invalid();
  const base = string(history.base_snapshot_id);
  if (mode === "adopt" && (receipt !== "" || history.mode !== "full")) invalid();
  if (history.mode === "full" && base !== "" || history.mode === "none" && history.items.length !== 0) invalid();
  if (history.mode !== "full" && (!receipt || base !== receipt)) throw new TeamContextError("team_context_need_full", "a complete context snapshot is required", 409);
  if (Buffer.byteLength(originalHistoryJson) > TEAM_HISTORY_BYTE_BUDGET) throw new TeamContextError("team_history_too_large", "history exceeds 2 MiB", 413);
  for (const key of ["constraints", "file_context"]) {
    const files = envelope[key]; if (!Array.isArray(files)) invalid(); const seen = new Set<string>();
    for (const value of files) {
      const file = object(value); exactKeys(file, ["path", "scope", "state", "body", "digest"]);
      if (file.scope !== undefined) string(file.scope);
      const path = string(file.path);
      if (!path || path.length > 1024 || path.startsWith("/") || path.split("/").some((piece) => !piece || piece === "." || piece === "..") || /[\\:\u0000]/.test(path) || seen.has(path)) invalid();
      seen.add(path); const body = string(file.body), digest = string(file.digest);
      if (file.state === "not_loaded") { if (body !== "" || digest !== "") invalid(); }
      else if (file.state !== "loaded" || teamBytesDigest(body) !== digest) invalid();
    }
  }
  const handoff = object(envelope.handoff); exactKeys(handoff, ["epoch", "revision", "content", "payload_digest", "file_digest"]);
  teamIdentifier(handoff.epoch);
  if (!Number.isSafeInteger(handoff.revision) || (handoff.revision as number) < 0) invalid();
  const content = string(handoff.content);
  const identity = validateTeamHandoff(content);
  if (identity.fileDigest !== handoff.file_digest || identity.payloadDigest !== handoff.payload_digest
    || identity.epoch !== handoff.epoch || identity.revision !== handoff.revision) invalid();
  object(envelope.workspace_manifest); object(envelope.tools_capabilities);
  if (teamBytesDigest(canonicalJSON(envelope.tools_capabilities)) !== envelope.capabilities_digest) invalid();
  string(envelope.current_goal);
  validateTeamObjectiveContext(envelope.objectives);
  if (envelope.source_project_ref !== undefined) string(envelope.source_project_ref);
  return { rawBody, digest: teamBytesDigest(canonicalJSON(envelope)), originalHistoryJson, envelope };
}

function object(value: unknown): Record<string, unknown> { if (!value || typeof value !== "object" || Array.isArray(value)) return invalid(); return value as Record<string, unknown>; }
function string(value: unknown): string { if (typeof value !== "string") return invalid(); return value; }
function exactKeys(value: Record<string, unknown>, allowed: string[]): void { if (Object.keys(value).some((key) => !allowed.includes(key))) invalid(); }
function invalid(): never { throw new TeamContextError("team_context_invalid", "invalid team context envelope"); }
