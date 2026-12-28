import { createHash } from "node:crypto";
import { teamModelMetadata } from "./team-model-metadata";

const MAX_MODELS = 1024;
const MAX_SNAPSHOT_BYTES = 1024 * 1024;
const digestPattern = /^[a-f0-9]{64}$/;
const isTeam = (id: string) => id.trim().toLowerCase().startsWith("team:");
const hash = (value: unknown) => createHash("sha256").update(JSON.stringify(value)).digest("hex");
const record = (value: unknown): Record<string, unknown> | undefined =>
  value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : undefined;
const text = (value: unknown, bytes: number): value is string =>
  typeof value === "string" && value.trim().length > 0 && !/[\u0000-\u001f\u007f]/.test(value) && Buffer.byteLength(value) <= bytes;

export interface TeamModelCatalogIdentity {
  source: "aiopentool-benefit";
  ownerDigest: string;
  authGeneration: number;
  configDigest: string;
}
export interface TeamModelCatalogRow {
  id: string;
  label?: string;
  kind?: "team";
  team?: Readonly<Record<string, unknown>>;
  catalogStale?: true;
}
export interface TeamModelCatalogSnapshot {
  schemaVersion: 1;
  displayOnly: true;
  identity: TeamModelCatalogIdentity;
  models: TeamModelCatalogRow[];
  digest: string;
}

/** Uses the existing authenticated Answer owner and durable login generation.
 * Configuration may contain local encrypted credentials; only its digest is saved.
 * This is a display cache, not the verified relay owner scope used for execution.
 */
export function teamModelCatalogIdentity(input: {
  siteBaseURL?: string; userID?: string; authGeneration?: number; configuration: readonly unknown[];
}): TeamModelCatalogIdentity | undefined {
  if (!text(input.siteBaseURL, 2048) || !text(input.userID, 256) || !Number.isSafeInteger(input.authGeneration) || input.authGeneration! < 1) return undefined;
  return { source: "aiopentool-benefit", ownerDigest: hash([input.siteBaseURL, input.userID]),
    authGeneration: input.authGeneration!, configDigest: hash(input.configuration) };
}

function validIdentity(value: unknown): value is TeamModelCatalogIdentity {
  const item = record(value);
  return Boolean(item && item.source === "aiopentool-benefit" && typeof item.ownerDigest === "string" && digestPattern.test(item.ownerDigest)
    && Number.isSafeInteger(item.authGeneration) && Number(item.authGeneration) > 0 && typeof item.configDigest === "string" && digestPattern.test(item.configDigest));
}

function validatedMetadata(value: unknown): Readonly<Record<string, unknown>> | undefined {
  const metadata = teamModelMetadata(value);
  if (!metadata) return undefined;
  for (const key of ["template_revision", "execution_config_revision", "catalog_revision"]) {
    if (key in metadata && (!Number.isSafeInteger(metadata[key]) || Number(metadata[key]) < 1)) return undefined;
  }
  for (const key of ["catalog_digest", "snapshot_digest"]) {
    if (key in metadata && (typeof metadata[key] !== "string" || !digestPattern.test(metadata[key] as string))) return undefined;
  }
  if ("template_key" in metadata && !text(metadata.template_key, 256)) return undefined;
  if ("snapshot_id" in metadata && !(Number.isSafeInteger(metadata.snapshot_id) && Number(metadata.snapshot_id) > 0)
    && !(typeof metadata.snapshot_id === "string" && /^[1-9][0-9]{0,18}$/.test(metadata.snapshot_id)
      && BigInt(metadata.snapshot_id) <= 9223372036854775807n)) return undefined;
  return metadata;
}

function catalogRow(value: unknown): TeamModelCatalogRow | undefined {
  const item = record(value);
  if (!item || !text(item.id, 256) || item.id !== item.id.trim()) return undefined;
  if (item.label !== undefined && !text(item.label, 1024)) return undefined;
  const row: TeamModelCatalogRow = { id: item.id, ...(item.label === undefined ? {} : { label: item.label as string }) };
  if (isTeam(item.id)) {
    const team = validatedMetadata(item.team);
    if (!team) return undefined;
    row.kind = "team"; row.team = team;
  }
  return row;
}

function snapshotDigest(identity: TeamModelCatalogIdentity, models: readonly TeamModelCatalogRow[]): string {
  return hash(["team-model-catalog/v1", identity.source, identity.ownerDigest, identity.authGeneration, identity.configDigest, models]);
}

export function createTeamModelCatalogSnapshot(models: readonly unknown[], identity: TeamModelCatalogIdentity | undefined): TeamModelCatalogSnapshot | undefined {
  if (!validIdentity(identity) || models.length > MAX_MODELS) return undefined;
  const rows: TeamModelCatalogRow[] = [], seen = new Set<string>();
  for (const model of models) {
    const row = catalogRow(model);
    // Invalid optional team rows cannot erase the ordinary server catalog.
    if (!row || seen.has(row.id)) continue;
    seen.add(row.id); rows.push(row);
  }
  if (!rows.some(row => row.kind === "team")) return undefined;
  const snapshot: TeamModelCatalogSnapshot = { schemaVersion: 1, displayOnly: true, identity: { ...identity }, models: rows, digest: snapshotDigest(identity, rows) };
  return Buffer.byteLength(JSON.stringify(snapshot)) <= MAX_SNAPSHOT_BYTES ? snapshot : undefined;
}

export function readTeamModelCatalogSnapshot(value: unknown, identity: TeamModelCatalogIdentity | undefined): TeamModelCatalogSnapshot | undefined {
  const item = record(value);
  if (!item || !validIdentity(identity) || !validIdentity(item.identity) || item.schemaVersion !== 1 || item.displayOnly !== true
    || item.identity.source !== identity.source || item.identity.ownerDigest !== identity.ownerDigest
    || item.identity.authGeneration !== identity.authGeneration || item.identity.configDigest !== identity.configDigest
    || !Array.isArray(item.models) || item.models.length > MAX_MODELS) return undefined;
  const rows: TeamModelCatalogRow[] = [], seen = new Set<string>();
  for (const model of item.models) {
    const row = catalogRow(model);
    if (!row || seen.has(row.id)) return undefined;
    seen.add(row.id); rows.push(row);
  }
  if (snapshotDigest(identity, rows) !== item.digest) return undefined;
  const snapshot: TeamModelCatalogSnapshot = { schemaVersion: 1, displayOnly: true, identity: { ...identity }, models: rows, digest: item.digest as string };
  return Buffer.byteLength(JSON.stringify(snapshot)) <= MAX_SNAPSHOT_BYTES ? snapshot : undefined;
}

/** Legacy IDs retain ordering. Teams require an owner-matched snapshot and are
 * always marked stale after loading; metadata never grants execution authority.
 */
export function restoreTeamModelCatalog(legacyModels: readonly TeamModelCatalogRow[], value: unknown, identity: TeamModelCatalogIdentity | undefined): TeamModelCatalogRow[] {
  const snapshot = readTeamModelCatalogSnapshot(value, identity);
  const rows = new Map(snapshot?.models.map(row => [row.id, row]));
  return legacyModels.flatMap(model => {
    const saved = rows.get(model.id);
    if (isTeam(model.id)) return saved?.kind === "team" ? [{ ...saved, catalogStale: true as const }] : [];
    return [{ ...model, ...(saved?.label ? { label: saved.label } : {}) }];
  });
}
