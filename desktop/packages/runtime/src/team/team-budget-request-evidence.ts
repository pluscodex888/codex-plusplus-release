import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { createPlatformCredentialStorage, type WindowsDpapiTransform } from "../platform-credential-storage";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamSqliteDatabase } from "./team-workspace-lock";

export interface TeamBudgetRequestEvidence {
  schema: "team-budget-request-evidence/v1"; ref: string; wireBytes: number; wireSha256: string;
  payloadProjectionVersion: "team-role-client-payload/v1"; payloadBytes: number; payloadSha256: string;
  clientCanonicalVersion: "team-role-client-request/v1"; clientCanonicalDigest: string;
}
interface PreparedBudgetRequest {
  bindingRaw: string; factRaw: string; fact: TeamBudgetRequestEvidence;
  sealed?: { protectedKey: Buffer; iv: Buffer; tag: Buffer; ciphertext: Buffer };
}
const magic = Buffer.from("codexpp-dpapi-v1\0", "ascii"), limit = 8 * 1024 * 1024;
function fail(): never { throw Error("team_budget_request_evidence_invalid"); }

/** Remove only the transport capability. Preserve every other field's raw
 * JSON value (including numeric spelling, strings, arrays and call IDs).
 * Outer whitespace/key spelling is not wire identity; wire SHA is separate. */
export function teamBudgetRequestPayload(raw: string): string {
  const fields: Array<[string, string]> = [], metadata: Array<[string, string]> = [];
  const body = parseTeamJSON(raw, (path, value) => {
    if (path.length === 1) fields.push([path[0], value]);
    if (path.length === 2 && path[0] === "metadata" && path[1] !== "aiopentool_team") metadata.push([path[1], value]);
  });
  if (!body || typeof body !== "object" || Array.isArray(body)) fail();
  const field = ([key, value]: [string, string]) => JSON.stringify(key) + ":" + value;
  return "{" + fields.flatMap(([key, value]) => key !== "metadata" ? [field([key, value])]
    : metadata.length ? [field([key, "{" + metadata.map(field).join(",") + "}"]) ] : []).join(",") + "}";
}

/** Same client-request projection as NewAPI, before its frozen instructions,
 * store=false and budget frame. canonicalJSON uses ECMAScript serialization
 * and UTF-16 property ordering; this is the RFC8785/JCS input projection. */
export function teamBudgetRequestCanonicalDigest(raw: string): string {
  const body = parseTeamJSON(raw) as Record<string, unknown>;
  if (!body || typeof body !== "object" || Array.isArray(body)) fail();
  const metadata = body.metadata;
  if (metadata && typeof metadata === "object" && !Array.isArray(metadata)) {
    delete (metadata as Record<string, unknown>).aiopentool_team;
    if (!Object.keys(metadata).length) delete body.metadata;
  }
  return teamBytesDigest(canonicalJSON(body));
}

/** Private runtime evidence only. wireSha256 identifies exact sent UTF-8 bytes
 * and CANNOT be recomputed from the saved payload. The old grant capability is
 * removed before encryption and is never preserved by this evidence table.
 * clientCanonicalDigest identifies the separate sanitized server client projection.
 * Canonicalization never replaces or edits the preserved original request.
 * Private model content is protected with a local AES key wrapped by the
 * existing CurrentUser DPAPI port; only ciphertext and digests reach SQLite. */
export class TeamBudgetRequestEvidenceStore {
  private readonly storage;
  constructor(private readonly db: TeamSqliteDatabase, options: { dpapiTransform?: WindowsDpapiTransform } = {}) {
    this.storage = createPlatformCredentialStorage(null, "win32", options.dpapiTransform);
    db.exec(`CREATE TABLE IF NOT EXISTS team_budget_request_evidence (
      ref TEXT PRIMARY KEY,binding_json TEXT NOT NULL,fact_json TEXT NOT NULL,
      protected_key BLOB NOT NULL,iv BLOB NOT NULL,tag BLOB NOT NULL,ciphertext BLOB NOT NULL)`);
  }
  /** DPAPI is synchronous (up to ten seconds); the caller must prepare before
   * opening its SQLite write transaction. A duplicate fact does no DPAPI work. */
  prepare(binding: Record<string, unknown>, bodyRaw: string): PreparedBudgetRequest {
    const bindingRaw = canonicalJSON(binding), ref = teamBytesDigest(bindingRaw);
    if (!bodyRaw || Buffer.byteLength(bodyRaw) > limit || bindingRaw.length > 16384) fail();
    const payloadRaw = teamBudgetRequestPayload(bodyRaw);
    const fact: TeamBudgetRequestEvidence = { schema: "team-budget-request-evidence/v1", ref,
      wireBytes: Buffer.byteLength(bodyRaw), wireSha256: teamBytesDigest(bodyRaw),
      payloadProjectionVersion: "team-role-client-payload/v1", payloadBytes: Buffer.byteLength(payloadRaw), payloadSha256: teamBytesDigest(payloadRaw),
      clientCanonicalVersion: "team-role-client-request/v1",
      clientCanonicalDigest: teamBudgetRequestCanonicalDigest(bodyRaw) };
    const factRaw = canonicalJSON(fact);
    const old = this.db.prepare("SELECT binding_json,fact_json FROM team_budget_request_evidence WHERE ref=?").get(ref);
    if (old) {
      if (old.binding_json !== bindingRaw || old.fact_json !== factRaw) fail();
      return { bindingRaw, factRaw, fact };
    }
    try {
      const key = randomBytes(32), iv = randomBytes(12);
      const protectedKey = this.storage.encryptString(key.toString("base64"));
      if (!protectedKey.subarray(0, magic.length).equals(magic) || protectedKey.length > 65536) fail();
      const cipher = createCipheriv("aes-256-gcm", key, iv); cipher.setAAD(Buffer.from(bindingRaw + "\n" + factRaw));
      const ciphertext = Buffer.concat([cipher.update(payloadRaw, "utf8"), cipher.final()]);
      return { bindingRaw, factRaw, fact, sealed: { protectedKey, iv, tag: cipher.getAuthTag(), ciphertext } };
    } catch { return fail(); }
  }
  /** Only compare/insert here, inside the caller's existing fact transaction. */
  commit(prepared: PreparedBudgetRequest): TeamBudgetRequestEvidence {
    const { bindingRaw, factRaw, fact, sealed } = prepared;
    if (fact.ref !== teamBytesDigest(bindingRaw) || factRaw !== canonicalJSON(fact)) fail();
    const old = this.db.prepare("SELECT binding_json,fact_json FROM team_budget_request_evidence WHERE ref=?").get(fact.ref);
    if (old) { if (old.binding_json !== bindingRaw || old.fact_json !== factRaw) fail(); return fact; }
    if (!sealed) fail();
    this.db.prepare("INSERT INTO team_budget_request_evidence VALUES(?,?,?,?,?,?,?)")
      .run(fact.ref, bindingRaw, factRaw, sealed.protectedKey, sealed.iv, sealed.tag, sealed.ciphertext);
    return fact;
  }
  read(binding: Record<string, unknown>, expected: TeamBudgetRequestEvidence): string | undefined {
    try {
      const bindingRaw = canonicalJSON(binding), ref = teamBytesDigest(bindingRaw);
      if (expected.ref !== ref) fail();
      const row = this.db.prepare("SELECT * FROM team_budget_request_evidence WHERE ref=?").get(ref);
      if (!row) return undefined;
      const factRaw = canonicalJSON(expected);
      if (row.binding_json !== bindingRaw || row.fact_json !== factRaw || expected.schema !== "team-budget-request-evidence/v1"
        || expected.clientCanonicalVersion !== "team-role-client-request/v1" || expected.payloadProjectionVersion !== "team-role-client-payload/v1"
        || !Number.isSafeInteger(expected.payloadBytes) || expected.payloadBytes < 1 || expected.payloadBytes > limit
        || !Number.isSafeInteger(expected.wireBytes) || expected.wireBytes < 1 || expected.wireBytes > limit) fail();
      const protectedKey = Buffer.from(row.protected_key as Uint8Array), iv = Buffer.from(row.iv as Uint8Array), tag = Buffer.from(row.tag as Uint8Array);
      if (!protectedKey.subarray(0, magic.length).equals(magic) || protectedKey.length > 65536 || iv.length !== 12 || tag.length !== 16) fail();
      const key = Buffer.from(this.storage.decryptString(protectedKey), "base64"); if (key.length !== 32) fail();
      const ciphertext = Buffer.from(row.ciphertext as Uint8Array); if (ciphertext.length !== expected.payloadBytes) fail();
      const decipher = createDecipheriv("aes-256-gcm", key, iv); decipher.setAAD(Buffer.from(bindingRaw + "\n" + factRaw)); decipher.setAuthTag(tag);
      const bytes = Buffer.concat([decipher.update(ciphertext), decipher.final()]);
      const body = new TextDecoder("utf8", { fatal: true }).decode(bytes);
      if (teamBytesDigest(body) !== expected.payloadSha256 || teamBudgetRequestCanonicalDigest(body) !== expected.clientCanonicalDigest
        || teamBudgetRequestPayload(body) !== body) fail();
      return body;
    } catch { return fail(); }
  }
}
