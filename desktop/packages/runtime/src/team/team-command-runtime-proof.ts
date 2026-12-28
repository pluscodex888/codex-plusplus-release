import { createPrivateKey, createPublicKey, sign, verify } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamDigest, teamIdentifier } from "./team-context-protocol";
import { TEAM_COMMAND_RUNTIME_REGISTRATION_BODY_LIMIT, type TeamControlResponse } from "./team-control-protocol";
import { teamReadId } from "./team-read-protocol";

export const TEAM_COMMAND_RUNTIME_PROOF_DOMAIN = "team-command-runtime-host-proof/v1";
export const TEAM_COMMAND_RUNTIME_PROOF_TTL_MS = 300_000;
const clockSkewMS = 60_000;
const spkiPrefix = Buffer.from("302a300506032b6570032100", "hex");
const scopeKeys = ["team_id", "client_instance_id", "workspace_id", "workspace_epoch", "project_key", "session_id", "branch_id"];
const runtimeKeys = ["platform", "candidate_id", "node_version", "node_sha256", "runner_sha256", "worker_sha256", "isolation_evidence_digest"];
const payloadKeys = ["schema", "idempotency_key", "scope", "runtime", "device_id", "observed_at_ms", "proof_expires_at_ms", "device_public_key"];
const nodeVersion = /^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*)?$/;

export interface TeamCommandRuntimeScope {
  readonly team_id: string; readonly client_instance_id: string;
  readonly workspace_id: string; readonly workspace_epoch: string;
  readonly project_key: string; readonly session_id: string; readonly branch_id: string;
}
export interface TeamCommandRuntimeIdentityTuple {
  readonly platform: "windows" | "linux"; readonly candidate_id: string;
  readonly node_version: string; readonly node_sha256: string; readonly runner_sha256: string;
  readonly worker_sha256: string; readonly isolation_evidence_digest: string;
}
export interface TeamCommandRuntimeProofInput {
  readonly idempotency_key: string; readonly scope: TeamCommandRuntimeScope;
  readonly runtime: TeamCommandRuntimeIdentityTuple;
  readonly observed_at_ms: number; readonly proof_expires_at_ms: number;
}
export interface TeamCommandRuntimeHostIdentity {
  readonly deviceId: string; readonly devicePublicKey: string;
  assertCurrent(): void;
  sign(message: Uint8Array, check: () => void): Promise<Uint8Array>;
}
export interface TeamCommandRuntimeProofRequest extends TeamCommandRuntimeProofInput {
  readonly schema: "team-command-runtime-register/v1";
  readonly device_id: string; readonly device_public_key: string; readonly device_signature: string;
}
export interface TeamCommandRuntimeProof {
  readonly request: TeamCommandRuntimeProofRequest;
  /** Retain these exact bytes for idempotent retries; do not renew the proof. */
  readonly rawBody: string; readonly payloadDigest: string;
}
export interface TeamCommandRuntimeRegistration {
  readonly schema: "team-command-runtime-registration/v1"; readonly registration_id: string;
  readonly scope: TeamCommandRuntimeScope; readonly runtime: TeamCommandRuntimeIdentityTuple;
  readonly runner_profile: "node-json-function/v1"; readonly created_at_ms: number;
  readonly valid_until_ms: number; readonly candidate_file_sha256: string;
}
const proofs = new WeakSet<TeamCommandRuntimeProof>();
const registrations = new WeakMap<TeamCommandRuntimeRegistration, TeamCommandRuntimeProof>();
const originalRegistrations = new WeakMap<TeamCommandRuntimeProof, TeamCommandRuntimeRegistration>();
function invalid(): never { throw Error("team_command_runtime_proof_invalid"); }
function exact(value: unknown, keys: readonly string[]): Record<string, unknown> {
  if (!value || typeof value !== "object" || Object.getPrototypeOf(value) !== Object.prototype) invalid();
  const record = value as Record<string, unknown>;
  if (Object.keys(record).length !== keys.length || keys.some(key => !Object.hasOwn(record, key))) invalid();
  return record;
}
function milliseconds(value: unknown): number {
  if (!Number.isSafeInteger(value) || (value as number) <= 0) invalid();
  return value as number;
}
function base64(value: unknown, length: number): Buffer {
  if (typeof value !== "string") invalid();
  const bytes = Buffer.from(value, "base64");
  if (bytes.length !== length || bytes.toString("base64") !== value) invalid();
  return bytes;
}
function scope(value: unknown): void {
  const record = exact(value, scopeKeys);
  if (typeof record.team_id !== "string") invalid();
  teamReadId(record.team_id);
  for (const key of scopeKeys.slice(1)) teamIdentifier(record[key]);
}
function runtime(value: unknown): void {
  const record = exact(value, runtimeKeys);
  if (record.platform !== "windows" && record.platform !== "linux") invalid();
  teamIdentifier(record.candidate_id);
  if (typeof record.node_version !== "string" || record.node_version.length > 128 || !nodeVersion.test(record.node_version)) invalid();
  for (const key of runtimeKeys.slice(3)) teamDigest(record[key]);
}
function payload(value: unknown): Record<string, unknown> {
  const record = exact(value, payloadKeys);
  if (record.schema !== "team-command-runtime-register/v1") invalid();
  teamIdentifier(record.idempotency_key); teamIdentifier(record.device_id);
  scope(record.scope); runtime(record.runtime); base64(record.device_public_key, 32);
  const observed = milliseconds(record.observed_at_ms), expiry = milliseconds(record.proof_expires_at_ms);
  if (expiry <= observed || expiry - observed > TEAM_COMMAND_RUNTIME_PROOF_TTL_MS) invalid();
  return record;
}
function assertFresh(value: Record<string, unknown>, now: number): void {
  milliseconds(now);
  if (Math.abs((value.observed_at_ms as number) - now) > clockSkewMS || (value.proof_expires_at_ms as number) <= now)
    throw Error("team_command_runtime_proof_expired");
}
function publicKey(value: unknown) {
  return createPublicKey({ key: Buffer.concat([spkiPrefix, base64(value, 32)]), format: "der", type: "spki" });
}
function freezeRequest(request: TeamCommandRuntimeProofRequest): TeamCommandRuntimeProofRequest {
  Object.freeze(request.scope); Object.freeze(request.runtime); return Object.freeze(request);
}
function boundedJSON(bytes: string | Uint8Array): unknown {
  const parse = (raw: string) => parseTeamJSON(raw, undefined, token => {
    // Go decodes these DTO fields directly to int64; decimal/exponent spellings
    // must not become integers through JavaScript's numeric rounding.
    if (!/^[1-9][0-9]*$/.test(token) || !Number.isSafeInteger(Number(token))) invalid();
  });
  if (typeof bytes === "string") {
    if (!Buffer.byteLength(bytes) || Buffer.byteLength(bytes) > TEAM_COMMAND_RUNTIME_REGISTRATION_BODY_LIMIT) invalid();
    return parse(bytes);
  }
  if (!bytes.byteLength || bytes.byteLength > TEAM_COMMAND_RUNTIME_REGISTRATION_BODY_LIMIT) invalid();
  return parse(new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes));
}

/** Verify the contract and signature without conferring any execution authority.
 * Historical proofs can be parsed; creation below separately requires freshness. */
export function parseTeamCommandRuntimeProof(rawBody: string): TeamCommandRuntimeProof {
  const request = exact(boundedJSON(rawBody), [...payloadKeys, "device_signature"]);
  const { device_signature, ...unsigned } = request;
  payload(unsigned);
  const payloadDigest = teamBytesDigest(canonicalJSON(unsigned));
  if (!verify(null, Buffer.from(TEAM_COMMAND_RUNTIME_PROOF_DOMAIN + "\n" + payloadDigest), publicKey(unsigned.device_public_key), base64(device_signature, 64))) invalid();
  const proof = Object.freeze({ request: freezeRequest(request as unknown as TeamCommandRuntimeProofRequest), rawBody, payloadDigest });
  proofs.add(proof); return proof;
}

/** Build only the method-82 body. The injected source must be the existing
 * Answer-registered Ed25519 identity and stable device ID, never a generated key. */
export async function prepareTeamCommandRuntimeProof(input: TeamCommandRuntimeProofInput,
  identity: TeamCommandRuntimeHostIdentity, options: { now(): number; check(): void }): Promise<TeamCommandRuntimeProof> {
  exact(input, ["idempotency_key", "scope", "runtime", "observed_at_ms", "proof_expires_at_ms"]);
  const deviceId = identity.deviceId, devicePublicKey = identity.devicePublicKey;
  const unsigned = payload(parseTeamJSON(canonicalJSON({ ...input, schema: "team-command-runtime-register/v1",
    device_id: deviceId, device_public_key: devicePublicKey })));
  const check = () => {
    options.check(); identity.assertCurrent();
    if (identity.deviceId !== deviceId || identity.devicePublicKey !== devicePublicKey) throw Error("team_command_runtime_identity_changed");
    assertFresh(unsigned, options.now());
  };
  check();
  const digest = teamBytesDigest(canonicalJSON(unsigned));
  const signature = await identity.sign(Buffer.from(TEAM_COMMAND_RUNTIME_PROOF_DOMAIN + "\n" + digest), check);
  check();
  return parseTeamCommandRuntimeProof(canonicalJSON({ ...unsigned, device_signature: Buffer.from(signature).toString("base64") }));
}

/** Uses the established Host identity pattern: read existing key only, zero the
 * input bytes, pin public key + stable device ID, restrict signing to this domain. */
export function existingTeamCommandRuntimeIdentity(ports: {
  readExistingKey(): Buffer; readDeviceId(): string | null; assertHost(): void;
}): TeamCommandRuntimeHostIdentity {
  const read = () => {
    ports.assertHost(); const deviceId = teamIdentifier(ports.readDeviceId());
    const bytes = ports.readExistingKey();
    try {
      const key = createPrivateKey(bytes);
      if (key.asymmetricKeyType !== "ed25519") invalid();
      const der = Buffer.from(createPublicKey(key).export({ format: "der", type: "spki" }));
      if (der.length !== 44 || !der.subarray(0, 12).equals(spkiPrefix)) invalid();
      ports.assertHost();
      if (ports.readDeviceId() !== deviceId) throw Error("team_command_runtime_identity_changed");
      return { key, deviceId, devicePublicKey: der.subarray(12).toString("base64") };
    } finally { bytes.fill(0); }
  };
  const { deviceId, devicePublicKey } = read();
  const current = () => {
    const value = read();
    if (value.deviceId !== deviceId || value.devicePublicKey !== devicePublicKey) throw Error("team_command_runtime_identity_changed");
    return value;
  };
  return Object.freeze({ deviceId, devicePublicKey,
    assertCurrent() { current(); }, async sign(message: Uint8Array, check: () => void) {
      const bytes = Buffer.from(message), prefix = TEAM_COMMAND_RUNTIME_PROOF_DOMAIN + "\n";
      if (bytes.length !== Buffer.byteLength(prefix) + 64 || !bytes.subarray(0, prefix.length).equals(Buffer.from(prefix))
        || !/^[a-f0-9]{64}$/.test(bytes.subarray(prefix.length).toString("utf8"))) throw Error("team_command_runtime_signing_domain_invalid");
      check(); const identity = current(); check(); ports.assertHost();
      const signature = sign(null, bytes, identity.key);
      check(); current(); return signature;
    } });
}

/** Strictly binds the receipt to the signed request. An expired original receipt
 * may be retained for idempotency/history. Neither this receipt nor freshness
 * grants command permission: execution still requires server-side Resolve. */
export function acceptTeamCommandRuntimeRegistration(response: TeamControlResponse, proof: TeamCommandRuntimeProof,
  original?: TeamCommandRuntimeRegistration): TeamCommandRuntimeRegistration {
  if (!proofs.has(proof) || response.status !== 200) invalid();
  const envelope = exact(boundedJSON(response.body), ["success", "data"]);
  if (envelope.success !== true) invalid();
  const data = exact(envelope.data, ["schema", "registration_id", "scope", "runtime", "runner_profile", "created_at_ms", "valid_until_ms", "candidate_file_sha256"]);
  if (data.schema !== "team-command-runtime-registration/v1" || data.runner_profile !== "node-json-function/v1"
    || typeof data.registration_id !== "string" || !/^[a-f0-9]{32}$/.test(data.registration_id)) invalid();
  scope(data.scope); runtime(data.runtime); teamDigest(data.candidate_file_sha256);
  if (canonicalJSON(data.scope) !== canonicalJSON(proof.request.scope) || canonicalJSON(data.runtime) !== canonicalJSON(proof.request.runtime)) invalid();
  const created = milliseconds(data.created_at_ms), expiry = milliseconds(data.valid_until_ms);
  if (expiry <= created || expiry > proof.request.proof_expires_at_ms || expiry - created > TEAM_COMMAND_RUNTIME_PROOF_TTL_MS) invalid();
  const frozen = originalRegistrations.get(proof);
  if (frozen && canonicalJSON(frozen) !== canonicalJSON(data)) invalid();
  if (original && (registrations.get(original) !== proof || canonicalJSON(original) !== canonicalJSON(data))) invalid();
  const registration = data as unknown as TeamCommandRuntimeRegistration;
  Object.freeze(registration.scope); Object.freeze(registration.runtime); Object.freeze(registration);
  registrations.set(registration, proof);
  if (!frozen) originalRegistrations.set(proof, registration);
  return registration;
}

/** Local expiry guard only; never substitutes for live principal/candidate checks. */
export function assertTeamCommandRuntimeRegistrationFresh(registration: TeamCommandRuntimeRegistration, now: number): void {
  if (!registrations.has(registration)) invalid();
  milliseconds(now);
  if (registration.created_at_ms > now + clockSkewMS || registration.valid_until_ms <= now)
    throw Error("team_command_runtime_registration_expired");
}

/** Match a live source to the device proof behind this exact branded receipt.
 * Parsing a receipt or knowing its ID cannot create an execution identity. */
export function assertTeamCommandRuntimeRegistrationSource(registration: TeamCommandRuntimeRegistration,
  source: { runtime: TeamCommandRuntimeIdentityTuple; identity: TeamCommandRuntimeHostIdentity; assertCurrent(): void }, now: number): void {
  assertTeamCommandRuntimeRegistrationFresh(registration, now); source.assertCurrent(); source.identity.assertCurrent();
  const proof = registrations.get(registration)!;
  if (canonicalJSON(source.runtime) !== canonicalJSON(proof.request.runtime)
    || source.identity.deviceId !== proof.request.device_id || source.identity.devicePublicKey !== proof.request.device_public_key)
    throw Error("team_command_runtime_registration_source_changed");
}
