/** Per-request ownership of platform protocol adapters. This module does not
 * rewrite history, execute tools, change a selected model, or fetch metadata.
 * Authentication and transport negotiation belong to the existing bridge.
 */
import { createHash } from "node:crypto";
export const SERVER_COMPATIBILITY_PROTOCOL = "aiot.server-compatibility.v1";
export const SERVER_COMPATIBILITY_CONTEXT_PROTOCOL = "aiot.context-migration.v1";

export type CompatibilityDirection = "request" | "response";
type AdapterContract = { readonly version: 1; readonly directions: readonly CompatibilityDirection[] };
const contract = (...directions: CompatibilityDirection[]): AdapterContract =>
  Object.freeze({ version: 1, directions: Object.freeze(directions) });

/** The fourteen inventory categories, not fourteen advertised implementations.
 * A server advertisement alone never enables an unintegrated local call site.
 * Local permissions, execution/cancellation, model selection, authentication,
 * browser login and file presentation are outside these protocol contracts.
 */
export const SERVER_COMPATIBILITY_ADAPTERS = Object.freeze({
  context_compaction: contract("request", "response"),
  exec_history_envelope: contract("request"),
  collaboration_history: contract("request"),
  deepseek_history: contract("request"),
  native_web_history: contract("request", "response"),
  model_tool_guidance: contract("request"),
  wait_integer: contract("request", "response"),
  native_desktop_alias: contract("request", "response"),
  exec_response_protocol: contract("response"),
  local_web_protocol: contract("request", "response"),
  image_protocol: contract("request", "response"),
  reasoning_parameters: contract("request"),
  terminal_failure_protocol: contract("response"),
  responses_codec: contract("request", "response"),
});
export type ServerCompatibilityAdapter = keyof typeof SERVER_COMPATIBILITY_ADAPTERS;

/** Supplied by the authenticated platform transport, never from response JSON.
 * authenticationGeneration must change on credential/owner replacement. The
 * request ID makes a snapshot local to one logical Responses/compact request;
 * it is not a persistent server capability cache or a supplier/model lock.
 */
export interface ServerCompatibilityBinding {
  readonly route: "aiopentool" | "direct";
  readonly authenticated: boolean;
  readonly transportNegotiated: boolean;
  readonly endpoint: string;
  readonly account: string;
  readonly source: string;
  readonly session: string;
  readonly authenticationGeneration: string;
  readonly requestId: string;
}

type Reason = "server_owned" | "client_not_integrated" | "platform_unavailable" | "scope_changed"
  | "unsupported_protocol" | "invalid_advertisement" | "not_advertised" | "unsupported_version"
  | "incomplete_directions" | "duplicate_advertisement";
export interface CompatibilityDecision {
  readonly owner: "client" | "server";
  readonly reason: Reason;
}
type Row = Record<string, unknown>;
const row = (value: unknown): value is Row => !!value && typeof value === "object" && !Array.isArray(value);
const own = (value: object, key: PropertyKey): boolean => Object.prototype.hasOwnProperty.call(value, key);
const ids = Object.keys(SERVER_COMPATIBILITY_ADAPTERS) as ServerCompatibilityAdapter[];
const bindingKeys = ["route", "authenticated", "transportNegotiated", "endpoint", "account", "source", "session",
  "authenticationGeneration", "requestId"] as const;
const identityKeys = ["endpoint", "account", "source", "session", "authenticationGeneration", "requestId"] as const;

function platform(binding: ServerCompatibilityBinding): boolean {
  return binding.route === "aiopentool" && binding.authenticated === true && binding.transportNegotiated === true
    && identityKeys.every(key => typeof binding[key] === "string" && binding[key].length > 0);
}
function sameBinding(left: ServerCompatibilityBinding, right: ServerCompatibilityBinding): boolean {
  return bindingKeys.every(key => left[key] === right[key]);
}
const decision = (reason: Reason): CompatibilityDecision => Object.freeze({ owner: reason === "server_owned" ? "server" : "client", reason });

/** Immutable, intentionally not serializable as a reusable authority token.
 * The captured values are copies, so mutation of metadata or caller state
 * cannot promote an unsupported adapter after this request was negotiated.
 */
export interface ServerCompatibilitySnapshot {
  decide(adapter: ServerCompatibilityAdapter, current: ServerCompatibilityBinding,
    integratedAdapters: readonly ServerCompatibilityAdapter[]): CompatibilityDecision;
}

/** Consume only a successful capabilities response from the existing trusted
 * bridge. Unknown versions, missing directions and malformed/duplicate known
 * entries retain the local path. Import support and the legacy aggregate
 * client_model_adapters_retired flag are deliberately not retirement signals.
 */
export function captureServerCompatibility(
  capabilities: unknown,
  authenticatedBinding: ServerCompatibilityBinding,
): ServerCompatibilitySnapshot {
  const binding = Object.freeze({ ...authenticatedBinding });
  const states = new Map<ServerCompatibilityAdapter, Reason>(ids.map(id => [id, "not_advertised"]));
  let unavailable: Reason | undefined;
  if (!platform(binding)) unavailable = "platform_unavailable";
  else if (!row(capabilities) || capabilities.version !== SERVER_COMPATIBILITY_CONTEXT_PROTOCOL
    || !row(capabilities.server_compatibility) || capabilities.server_compatibility.version !== SERVER_COMPATIBILITY_PROTOCOL)
    unavailable = "unsupported_protocol";
  else {
    const entries = capabilities.server_compatibility.adapters;
    // Bounded metadata. Future unknown adapters are ignored, not enabled.
    if (!Array.isArray(entries) || entries.length > 64) unavailable = "invalid_advertisement";
    else {
      const seen = new Set<ServerCompatibilityAdapter>();
      for (const entry of entries) {
        if (!row(entry) || typeof entry.id !== "string" || !own(SERVER_COMPATIBILITY_ADAPTERS, entry.id)) continue;
        const id = entry.id as ServerCompatibilityAdapter;
        if (seen.has(id)) { states.set(id, "duplicate_advertisement"); continue; }
        seen.add(id);
        if (entry.version !== SERVER_COMPATIBILITY_ADAPTERS[id].version) { states.set(id, "unsupported_version"); continue; }
        const directions = entry.directions;
        if (!Array.isArray(directions) || directions.length > 2
          || directions.some(value => value !== "request" && value !== "response")
          || new Set(directions).size !== directions.length) {
          states.set(id, "invalid_advertisement"); continue;
        }
        states.set(id, SERVER_COMPATIBILITY_ADAPTERS[id].directions.every(direction => directions.includes(direction))
          ? "server_owned" : "incomplete_directions");
      }
    }
  }
  return Object.freeze({ decide(adapter: ServerCompatibilityAdapter, current: ServerCompatibilityBinding,
    integratedAdapters: readonly ServerCompatibilityAdapter[]): CompatibilityDecision {
    if (!sameBinding(binding, current)) return decision("scope_changed");
    if (unavailable) return decision(unavailable);
    if (!integratedAdapters.includes(adapter)) return decision("client_not_integrated");
    return decision(states.get(adapter) ?? "not_advertised");
  } });
}

export const MODEL_IDENTITY_TRANSPORT = "aiot.model-identity-prompt-transport.v1";
export const MODEL_IDENTITY_LOCAL_HEADER = "X-CodexPP-Model-Identity-Proposal";
const modelIdentityProposal = Symbol("request-local-model-identity-proposal");
export interface ModelIdentityProposal { version: 1; before: string; after: string; start: number; end: number }
type IdentityInit = RequestInit & { [modelIdentityProposal]?: Readonly<ModelIdentityProposal> };
const digest = (value: Buffer): string => createHash("sha256").update(value).digest("hex");

/** A subfeature of model_tool_guidance, never permission to retire its other hints. */
export function captureModelIdentityCompatibility(value: unknown, scope: ServerCompatibilityBinding) {
  const saved = Object.freeze({ ...scope });
  let reason: Reason = "not_advertised";
  if (!platform(saved)) reason = "platform_unavailable";
  else if (!row(value) || value.version !== SERVER_COMPATIBILITY_CONTEXT_PROTOCOL
    || !row(value.server_compatibility) || value.server_compatibility.version !== SERVER_COMPATIBILITY_PROTOCOL) reason = "unsupported_protocol";
  else {
    const entries = value.server_compatibility.features;
    if (!Array.isArray(entries) || entries.length > 64) reason = "invalid_advertisement";
    else {
      const matches = entries.filter(entry => row(entry) && entry.id === "model_identity_prompt");
      if (matches.length > 1) reason = "duplicate_advertisement";
      else if (matches.length === 1) {
        const entry = matches[0] as Row;
        reason = entry.version !== 1 ? "unsupported_version"
          : Array.isArray(entry.directions) && entry.directions.length === 1 && entry.directions[0] === "request"
            ? "server_owned" : "incomplete_directions";
      }
    }
  }
  return Object.freeze({ decide(current: ServerCompatibilityBinding) {
    return decision(sameBinding(saved, current) ? reason : "scope_changed");
  } });
}

/** Keep the legacy body intact until the authenticated transport has negotiated.
 * The symbol is local runtime data: native fetch ignores it; no history field or
 * caller-supplied header grants permission. Only a contiguous instructions edit
 * generated from this request's two prompt variants is representable.
 */
export function withModelIdentityProposal(init: RequestInit, withoutIdentity: string | undefined): RequestInit {
  if (typeof init.body !== "string" || withoutIdentity === undefined) return init;
  try {
    const parsed = JSON.parse(init.body);
    if (!row(parsed) || typeof parsed.instructions !== "string") return init;
    const oldToken = JSON.stringify(parsed.instructions), newToken = JSON.stringify(withoutIdentity);
    if (oldToken === newToken) return init;
    const oldBytes = Buffer.from(oldToken), newBytes = Buffer.from(newToken);
    let prefix = 0;
    while (prefix < newBytes.length && oldBytes[prefix] === newBytes[prefix]) prefix++;
    const removed = oldBytes.length - newBytes.length;
    if (removed <= 0 || !oldBytes.subarray(prefix + removed).equals(newBytes.subarray(prefix))) return init;
    const field = `"instructions":${oldToken}`, fieldAt = init.body.indexOf(field);
    if (fieldAt < 0 || init.body.indexOf(field, fieldAt + 1) !== -1) return init;
    const tokenAt = fieldAt + '"instructions":'.length;
    const before = Buffer.from(init.body);
    const start = Buffer.byteLength(init.body.slice(0, tokenAt)) + prefix;
    const end = start + removed;
    const after = Buffer.concat([before.subarray(0, start), before.subarray(end)]);
    const proposal = Object.freeze({ version: 1 as const, before: digest(before), after: digest(after), start, end });
    return { ...init, [modelIdentityProposal]: proposal } as IdentityInit;
  } catch { return init; }
}
export function readModelIdentityProposal(init: RequestInit): Readonly<ModelIdentityProposal> | undefined {
  return (init as IdentityInit)[modelIdentityProposal];
}
export function projectModelIdentityBody(body: Buffer, proposal: Readonly<ModelIdentityProposal>): Buffer | undefined {
  if (proposal.version !== 1 || digest(body) !== proposal.before || !Number.isSafeInteger(proposal.start)
    || !Number.isSafeInteger(proposal.end) || proposal.start < 0 || proposal.end <= proposal.start || proposal.end > body.length) return;
  const projected = Buffer.concat([body.subarray(0, proposal.start), body.subarray(proposal.end)]);
  if (digest(projected) !== proposal.after) return;
  try {
    const before = JSON.parse(body.toString("utf8")), after = JSON.parse(projected.toString("utf8"));
    if (!row(before) || !row(after) || typeof before.instructions !== "string" || typeof after.instructions !== "string") return;
    if (Array.isArray(before.input) && before.input.some(item => row(item) && item.type === "compaction_trigger")) return;
    delete before.instructions; delete after.instructions;
    if (JSON.stringify(before) !== JSON.stringify(after)) return;
    return projected;
  } catch { return; }
}
