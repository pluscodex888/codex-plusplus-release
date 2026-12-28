import { closeSync, fstatSync, lstatSync, openSync, readFileSync, readSync, type BigIntStats } from "node:fs";
import { createHash } from "node:crypto";
import { isAbsolute, join, resolve } from "node:path";
import { parseTeamJSON, teamBytesDigest, teamDigest, teamIdentifier } from "./team-context-protocol";
import { assertTeamCommandRuntimeRegistrationSource, type TeamCommandRuntimeHostIdentity, type TeamCommandRuntimeIdentityTuple,
  type TeamCommandRuntimeRegistration } from "./team-command-runtime-proof";
import type { TeamCommandRuntimeApprovedSource } from "./team-command-runtime-registration";

export const TEAM_COMMAND_RUNTIME_AUTHORITY_FILE = "team-command-runtime-authority.json";
export const TEAM_COMMAND_RUNTIME_INHIBIT_FILE = "team-command-runtime-inhibit.json";
export const TEAM_COMMAND_RUNTIME_MAINTENANCE_PROTOCOL = "inhibit-owner-cas/v1";
const measuredSources = new WeakMap<TeamCommandRuntimeApprovedSource, { nodeExecutable: string; workerExecutable: string }>();
const executionTargets = new WeakSet<TeamCommandRuntimeExecutionTarget>();
export interface TeamCommandRuntimeExecutionTarget {
  readonly nodeExecutable: string; readonly workerExecutable: string;
  readonly registration: TeamCommandRuntimeRegistration;
  assertCurrent(): void;
}
/** Fixed measured paths plus the original proof-bound registration. This does
 * not admit an operation or authorize launch; those remain server decisions. */
export function teamCommandRuntimeExecutionTarget(source: TeamCommandRuntimeApprovedSource, registration: TeamCommandRuntimeRegistration,
  now: () => number = Date.now): TeamCommandRuntimeExecutionTarget {
  const paths = measuredSources.get(source); if (!paths) invalid();
  const check = () => assertTeamCommandRuntimeRegistrationSource(registration, source, now());
  check();
  const target = Object.freeze({ ...paths, registration, assertCurrent: check });
  executionTargets.add(target); return target;
}
export function assertTeamCommandRuntimeExecutionTarget(target: TeamCommandRuntimeExecutionTarget): void {
  if (!executionTargets.has(target)) invalid(); target.assertCurrent();
}
const runtimeKeys = ["platform", "candidate_id", "node_version", "node_sha256", "runner_sha256", "worker_sha256", "isolation_evidence_digest"];
function invalid(): never { throw Error("team_command_runtime_source_unavailable"); }
function assertCommandMaintenanceAbsent(root: string): void {
  try { lstatSync(join(root, TEAM_COMMAND_RUNTIME_INHIBIT_FILE)); }
  catch (error) {
    // An unreadable/unknown path is not absence. Any existing object, including
    // a malformed file or a dangling link, inhibits only this optional tool.
    if ((error as NodeJS.ErrnoException).code === "ENOENT") return;
  }
  invalid();
}
function exact(value: unknown, keys: readonly string[]): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  const record = value as Record<string, unknown>;
  if (Object.keys(record).length !== keys.length || keys.some(k => !Object.hasOwn(record, k))) invalid();
  return record;
}
function metadataStamp(s: BigIntStats): string {
  if (!s.isFile() || s.isSymbolicLink()) invalid();
  return [s.dev, s.ino, s.size, s.mtimeNs, s.ctimeNs, s.birthtimeNs].join(":");
}
function stamp(path: string): string { return metadataStamp(lstatSync(path, { bigint: true })); }
function measure(path: string, limit: number, check: () => void, capture = false): { digest: string; identity: string; bytes?: Buffer } {
  check(); const before = stamp(path), fd = openSync(path, "r");
  try {
    const stat = fstatSync(fd, { bigint: true });
    if (metadataStamp(stat) !== before || stat.size < 1n || stat.size > BigInt(limit)) invalid();
    const hash = createHash("sha256"), chunk = Buffer.allocUnsafe(64 * 1024), parts: Buffer[] = [];
    let length = 0;
    for (;;) {
      const count = readSync(fd, chunk, 0, Math.min(chunk.length, limit + 1 - length), null);
      if (!count) break;
      length += count; if (length > limit) invalid();
      hash.update(chunk.subarray(0, count));
      if (capture) parts.push(Buffer.from(chunk.subarray(0, count)));
      if (length % (4 * 1024 * 1024) === 0) check();
    }
    if (BigInt(length) !== stat.size || metadataStamp(fstatSync(fd, { bigint: true })) !== before || stamp(path) !== before) invalid();
    check(); return { ...(capture ? { bytes: Buffer.concat(parts, length) } : {}), identity: before, digest: hash.digest("hex") };
  } finally { closeSync(fd); }
}

/** A released local declaration is eligibility to request registration, never
 * server approval. New API still matches its independently configured tuple.
 * Missing/pending/unmatched resources disable only the new command surface. */
export async function provideWindowsTeamCommandRuntime(input: {
  serviceRoot: string | null; workerExecutable: string; signal: AbortSignal;
  assertCurrent(): void; identity(): TeamCommandRuntimeHostIdentity;
  now?: () => number;
}): Promise<TeamCommandRuntimeApprovedSource | undefined> {
  const now = input.now ?? Date.now;
  const check = () => { input.signal.throwIfAborted(); input.assertCurrent(); };
  check();
  if (process.platform !== "win32" || !input.serviceRoot || !isAbsolute(input.serviceRoot)) return;
  try {
    const root = resolve(input.serviceRoot), authorityPath = join(root, TEAM_COMMAND_RUNTIME_AUTHORITY_FILE);
    const check = () => { input.signal.throwIfAborted(); input.assertCurrent(); assertCommandMaintenanceAbsent(root); };
    const authorityFile = measure(authorityPath, 32 * 1024, check, true);
    const authority = exact(parseTeamJSON(authorityFile.bytes!.toString("utf8")),
      ["schema", "status", "runtime", "runner_profile", "resource_set_sha256", "valid_until_ms", "maintenance_protocol"]);
    if (authority.schema !== "team-command-runtime-authority/v1" || authority.status !== "released"
      || authority.maintenance_protocol !== TEAM_COMMAND_RUNTIME_MAINTENANCE_PROTOCOL
      || authority.runner_profile !== "node-json-function/v1" || !Number.isSafeInteger(authority.valid_until_ms)
      || (authority.valid_until_ms as number) <= now()) invalid();
    teamDigest(authority.resource_set_sha256);
    const tuple = exact(authority.runtime, runtimeKeys);
    if (tuple.platform !== "windows" || typeof tuple.node_version !== "string"
      || !/^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/.test(tuple.node_version)) invalid();
    teamIdentifier(tuple.candidate_id);
    for (const key of runtimeKeys.slice(3)) teamDigest(tuple[key]);
    const runtime = Object.freeze({ ...tuple }) as unknown as TeamCommandRuntimeIdentityTuple;
    const manifestPath = join(root, "resource-release.json"), manifestFile = measure(manifestPath, 128 * 1024, check, true);
    const manifest = parseTeamJSON(manifestFile.bytes!.toString("utf8")) as Record<string, unknown>;
    if (manifest.schemaVersion !== 1 || manifest.kind !== "codex-plusplus-service-embedded-resource-release"
      || manifest.resourceSetSchemaVersion !== 1 || manifest.resourceSetSha256 !== authority.resource_set_sha256
      || !Array.isArray(manifest.resources)) invalid();
    const resource = (name: string, fileName: string, digest: string) => {
      const matches = (manifest.resources as Record<string, unknown>[]).filter(v => v?.name === name);
      if (matches.length !== 1 || matches[0].fileName !== fileName || matches[0].sha256 !== digest) invalid();
      return matches[0];
    };
    const nodeResource = resource("node", "runtime/node/node.exe", runtime.node_sha256);
    resource("multinode-proxy", "codexpp-multinode-proxy.exe", runtime.worker_sha256);
    if (nodeResource.componentVersion !== runtime.node_version) invalid();
    // These are the sole resource-release paths. No environment or PATH probe.
    const nodePath = join(root, "runtime", "node", "node.exe"), workerPath = join(root, "codexpp-multinode-proxy.exe");
    if (resolve(input.workerExecutable).toLowerCase() !== workerPath.toLowerCase()) invalid();
    const node = measure(nodePath, 256 * 1024 * 1024, check), worker = measure(workerPath, 256 * 1024 * 1024, check);
    if (node.digest !== runtime.node_sha256 || worker.digest !== runtime.worker_sha256) invalid();
    // Runner is embedded in the measured worker. Its exact digest and product
    // isolation evidence belong to the released tuple, not an adjacent .cjs.
    const files = [[authorityPath, authorityFile], [manifestPath, manifestFile], [nodePath, node], [workerPath, worker]] as const;
    const sourceCurrent = () => {
      check();
      if ((authority.valid_until_ms as number) <= now()) invalid();
      for (const [path, measured] of files) if (stamp(path) !== measured.identity) invalid();
      // Small declaration bytes are checked too, without scanning resource trees.
      if (teamBytesDigest(readFileSync(authorityPath)) !== authorityFile.digest
        || teamBytesDigest(readFileSync(manifestPath)) !== manifestFile.digest) invalid();
      check();
    };
    sourceCurrent(); const identity = input.identity(); sourceCurrent(); identity.assertCurrent();
    const source = Object.freeze({ runtime, identity, assertCurrent() { sourceCurrent(); identity.assertCurrent(); sourceCurrent(); } });
    measuredSources.set(source, { nodeExecutable: nodePath, workerExecutable: workerPath });
    return source;
  } catch {
    // Revocation/abort are never disguised as a disabled optional capability.
    check(); return;
  }
}
