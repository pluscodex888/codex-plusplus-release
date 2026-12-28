import { timingSafeEqual } from "node:crypto";
import { createPlatformCredentialStorage, type WindowsDpapiTransform } from "../platform-credential-storage";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";

/** Frozen execution identity, supplied by trusted admission/assignment code, never model output. */
export interface TeamProtectedGrantBinding {
  accountScope: string;
  authGeneration: number;
  workspaceId: string;
  workspaceEpoch: string;
  physicalWorkspaceId: string;
  projectKey: string;
  clientInstanceId: string;
  runId: string;
  taskId: string;
  threadGeneration: string;
  grantId: string;
  runVersion: number;
  workerEpoch: number;
  role: string;
  model: string;
  reasoningEffort: string;
  bundleDigest: string;
  capabilitiesDigest: string;
  allowedTools: readonly string[];
  writePaths: readonly string[];
}

/** Safe to reference from an execution fact or result outbox; contains no credential bytes. */
export interface TeamProtectedGrantReference { readonly ref: string; readonly bindingDigest: string }
export interface TeamProtectedGrantCredential { readonly token: string; readonly expiresAtMs: number }

type ErrorCode = "team_protected_grant_invalid" | "team_protected_grant_scope_mismatch"
  | "team_protected_grant_conflict" | "team_protected_grant_revoked"
  | "team_protected_grant_protection_failed" | "team_protected_grant_corrupt";
export class TeamProtectedGrantError extends Error {
  constructor(readonly code: ErrorCode) { super(code); this.name = "TeamProtectedGrantError"; }
}

const SCHEMA = "team-protected-grant/v1";
const MAGIC = Buffer.from("codexpp-dpapi-v1\0", "ascii");
const MAX_BYTES = 128 * 1024;
const BINDING_KEYS = ["accountScope", "authGeneration", "workspaceId", "workspaceEpoch", "physicalWorkspaceId", "projectKey",
  "clientInstanceId", "runId", "taskId", "threadGeneration", "grantId", "runVersion", "workerEpoch", "role", "model",
  "reasoningEffort", "bundleDigest", "capabilitiesDigest", "allowedTools", "writePaths"] as const;

/**
 * Caller owns the SQLite connection and its workspace lifecycle. Only opaque
 * references, binding hashes and CurrentUser DPAPI ciphertext reach this table.
 * There is deliberately no execution/resume API: decrypting an old grant does
 * not authorize new effects, repeat an unknown model/tool call, or prove that a
 * result was accepted. Current owner, server state and expiry remain mandatory
 * checks at the eventual outbox/authority boundary (including after restart).
 */
export class TeamProtectedGrantStore {
  private readonly storage;
  constructor(private readonly db: TeamSqliteDatabase, options: { dpapiTransform?: WindowsDpapiTransform } = {}) {
    // No Electron legacy decoder or base64 plaintext fallback. The optional
    // transform is a trusted test port; production uses the protected helper.
    this.storage = createPlatformCredentialStorage(null, "win32", options.dpapiTransform);
    db.exec("PRAGMA busy_timeout=1500; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;");
    db.exec(`CREATE TABLE IF NOT EXISTS team_protected_grants (
      ref TEXT PRIMARY KEY, binding_digest TEXT NOT NULL,
      ciphertext BLOB, revoked INTEGER NOT NULL CHECK(revoked IN (0,1)),
      CHECK((revoked=0 AND ciphertext IS NOT NULL) OR (revoked=1 AND ciphertext IS NULL)))`);
  }

  /** Stable per role generation. Renewal may extend expiry, never replace token/authority. */
  protect(binding: TeamProtectedGrantBinding, credential: TeamProtectedGrantCredential): TeamProtectedGrantReference {
    const frozen = freezeBinding(binding), reference = referenceFor(frozen);
    const secret = validateCredential(credential);
    return sqliteTransaction(this.db, () => {
      const row = this.row(reference.ref);
      if (row) {
        this.assertRow(row, reference);
        const previous = this.decrypt(row, frozen, reference);
        if (!sameSecret(previous.token, secret.token)) fail("team_protected_grant_conflict");
        if (secret.expiresAtMs <= previous.expiresAtMs) return reference;
      }
      const ciphertext = this.encrypt(frozen, secret, reference);
      if (row) this.db.prepare("UPDATE team_protected_grants SET ciphertext=? WHERE ref=?").run(ciphertext, reference.ref);
      else this.db.prepare("INSERT INTO team_protected_grants(ref,binding_digest,ciphertext,revoked) VALUES(?,?,?,0)")
        .run(reference.ref, reference.bindingDigest, ciphertext);
      return reference;
    });
  }

  /** Returns credentials, including an expired lease, for server reconciliation only. */
  restore(ref: string, expectedBinding: TeamProtectedGrantBinding): TeamProtectedGrantCredential | undefined {
    const binding = freezeBinding(expectedBinding), reference = referenceFor(binding);
    if (ref !== reference.ref) fail("team_protected_grant_scope_mismatch");
    const row = this.row(ref);
    if (!row) return undefined;
    this.assertRow(row, reference);
    return this.decrypt(row, binding, reference);
  }

  /** Erases ciphertext and leaves an idempotent tombstone; this generation cannot be resurrected. */
  revoke(ref: string, expectedBinding: TeamProtectedGrantBinding): void {
    const reference = referenceFor(freezeBinding(expectedBinding));
    if (ref !== reference.ref) fail("team_protected_grant_scope_mismatch");
    sqliteTransaction(this.db, () => {
      const row = this.row(ref);
      if (row && row.binding_digest !== reference.bindingDigest) fail("team_protected_grant_scope_mismatch");
      if (row) this.db.prepare("UPDATE team_protected_grants SET ciphertext=NULL,revoked=1 WHERE ref=?").run(ref);
      else this.db.prepare("INSERT INTO team_protected_grants(ref,binding_digest,ciphertext,revoked) VALUES(?,?,NULL,1)")
        .run(ref, reference.bindingDigest);
    });
  }

  private row(ref: string) { return this.db.prepare("SELECT ref,binding_digest,ciphertext,revoked FROM team_protected_grants WHERE ref=?").get(ref); }
  private assertRow(row: Record<string, unknown>, reference: TeamProtectedGrantReference): void {
    if (row.ref !== reference.ref || row.binding_digest !== reference.bindingDigest) fail("team_protected_grant_scope_mismatch");
    if (row.revoked === 1) fail("team_protected_grant_revoked");
    if (row.revoked !== 0) fail("team_protected_grant_corrupt");
  }
  private encrypt(binding: TeamProtectedGrantBinding, credential: TeamProtectedGrantCredential, reference: TeamProtectedGrantReference): Buffer {
    try {
      const raw = canonicalJSON({ schema: SCHEMA, ref: reference.ref, binding, credential });
      if (Buffer.byteLength(raw) > MAX_BYTES || !this.storage.isEncryptionAvailable()) throw new Error();
      const encrypted = this.storage.encryptString(raw);
      checkCiphertext(encrypted);
      // Do not commit an unusable credential after a malformed helper response.
      if (this.storage.decryptString(encrypted) !== raw) throw new Error();
      return encrypted;
    } catch { return fail("team_protected_grant_protection_failed"); }
  }
  private decrypt(row: Record<string, unknown>, binding: TeamProtectedGrantBinding, reference: TeamProtectedGrantReference): TeamProtectedGrantCredential {
    try {
      const encrypted = checkCiphertext(row.ciphertext);
      const raw = this.storage.decryptString(encrypted);
      if (Buffer.byteLength(raw) > MAX_BYTES) throw new Error();
      const envelope = closedObject(parseTeamJSON(raw), ["schema", "ref", "binding", "credential"]);
      if (envelope.schema !== SCHEMA || envelope.ref !== reference.ref
        || canonicalJSON(freezeBinding(envelope.binding)) !== canonicalJSON(binding)) throw new Error();
      return validateCredential(envelope.credential);
    } catch { return fail("team_protected_grant_corrupt"); }
  }
}

function referenceFor(binding: TeamProtectedGrantBinding): TeamProtectedGrantReference {
  // The slot excludes mutable authority fields: a second grant/model/bundle for
  // an existing generation must conflict, not silently create another record.
  const slot = [SCHEMA, binding.accountScope, binding.workspaceId, binding.workspaceEpoch,
    binding.clientInstanceId, binding.runId, binding.taskId, binding.threadGeneration];
  return Object.freeze({ ref: "team-grant-v1:" + teamBytesDigest(canonicalJSON(slot)), bindingDigest: teamBytesDigest(canonicalJSON(binding)) });
}
function freezeBinding(value: unknown): TeamProtectedGrantBinding {
  try {
    const input = closedObject(value, BINDING_KEYS);
    for (const key of BINDING_KEYS) {
      const part = input[key];
      if (["authGeneration", "runVersion", "workerEpoch"].includes(key)) {
        if (!Number.isSafeInteger(part) || (part as number) < 0) throw new Error();
      } else if (["accountScope", "physicalWorkspaceId", "bundleDigest", "capabilitiesDigest"].includes(key)) {
        if (typeof part !== "string" || !/^[a-f0-9]{64}$/.test(part)) throw new Error();
      } else if (key === "allowedTools" || key === "writePaths") {
        if (!Array.isArray(part) || part.length > 1024 || new Set(part).size !== part.length) throw new Error();
        for (const item of part) {
          text(item, 4096);
          if (key === "writePaths" && (item.startsWith("/") || /[\\:]/.test(item) || item.split("/").includes(".."))) throw new Error();
        }
      } else text(part, 1024);
    }
    const raw = canonicalJSON(input);
    if (Buffer.byteLength(raw) > MAX_BYTES / 2) throw new Error();
    return JSON.parse(raw) as TeamProtectedGrantBinding;
  } catch { return fail("team_protected_grant_invalid"); }
}
function validateCredential(value: unknown): TeamProtectedGrantCredential {
  try {
    const input = closedObject(value, ["token", "expiresAtMs"]);
    text(input.token, 16 * 1024);
    if (!Number.isSafeInteger(input.expiresAtMs) || (input.expiresAtMs as number) <= 0) throw new Error();
    return Object.freeze({ token: input.token as string, expiresAtMs: input.expiresAtMs as number });
  } catch { return fail("team_protected_grant_invalid"); }
}
function closedObject(value: unknown, keys: readonly string[]): Record<string, unknown> {
  if (!value || typeof value !== "object" || Object.getPrototypeOf(value) !== Object.prototype
    || Object.keys(value).length !== keys.length || keys.some(key => !Object.hasOwn(value, key))) throw new Error();
  return value as Record<string, unknown>;
}
function text(value: unknown, limit: number): asserts value is string {
  if (typeof value !== "string" || !value.trim() || Buffer.byteLength(value) > limit || /[\u0000-\u001f\u007f]/.test(value)) throw new Error();
}
function checkCiphertext(value: unknown): Buffer {
  if (!(value instanceof Uint8Array) || value.byteLength <= MAGIC.length || value.byteLength > MAX_BYTES * 2) throw new Error();
  const bytes = Buffer.from(value);
  if (!bytes.subarray(0, MAGIC.length).equals(MAGIC)) throw new Error();
  return bytes;
}
function sameSecret(left: string, right: string): boolean {
  const a = Buffer.from(left), b = Buffer.from(right);
  return a.length === b.length && timingSafeEqual(a, b);
}
function fail(code: ErrorCode): never { throw new TeamProtectedGrantError(code); }
