// Metadata is consumed by the sandboxed preload; keep its protocol tag free
// of the Node-only control/validation implementation.
export const TEAM_CONTEXT_PROTOCOL = "team-context/v1";

/** Optional display-only rows. Never retain model, tool or execution fields. */
function roleDisplayMetadata(value: unknown): readonly Readonly<Record<string, string>>[] | undefined {
  if (!Array.isArray(value) || value.length > 64) return undefined;
  const rows: Readonly<Record<string, string>>[] = [], seen = new Set<string>();
  const text = (item: unknown, allowEmpty = false): item is string => typeof item === "string"
    && item.length <= 1024 && (allowEmpty || item.trim().length > 0) && !/[\u0000-\u001f\u007f]/.test(item);
  for (const entry of value) {
    if (!entry || typeof entry !== "object" || Array.isArray(entry)) return undefined;
    const role = entry as Record<string, unknown>;
    if (!text(role.role_key) || !text(role.default_name) || !text(role.display_name)
      || (role.role_name_override !== undefined && !text(role.role_name_override, true)) || seen.has(role.role_key)) return undefined;
    seen.add(role.role_key);
    rows.push(Object.freeze({ role_key: role.role_key, default_name: role.default_name, display_name: role.display_name,
      ...(role.role_name_override === undefined ? {} : { role_name_override: role.role_name_override as string }) }));
  }
  return Object.freeze(rows);
}

/** Preserve server metadata without inheriting physical model tool/runtime fields. */
export function teamModelMetadata(value: unknown): Readonly<Record<string, unknown>> | undefined {
  if (!value || typeof value !== "object" || Array.isArray(value)) return undefined;
  const metadata = value as Record<string, unknown>;
  if (metadata.protocol !== TEAM_CONTEXT_PROTOCOL || typeof metadata.execution_enabled !== "boolean") return undefined;
  const keys = ["protocol", "template_key", "template_revision", "execution_config_revision", "catalog_revision", "catalog_digest", "snapshot_id", "snapshot_digest", "execution_enabled"];
  const roles = roleDisplayMetadata(metadata.roles);
  return Object.freeze({ ...Object.fromEntries(keys.filter(key => key in metadata).map(key => [key, metadata[key]])),
    ...(roles === undefined ? {} : { roles }) });
}

export function isolatedTeamCatalogEntry(id: string, label?: string, metadata?: Readonly<Record<string, unknown>>, catalogStale?: boolean): Record<string, unknown> {
  return { id, slug: id, name: label ?? id, display_name: label ?? id, object: "model", owned_by: "team", kind: "team", visibility: "list", supported_in_api: false, supported_endpoint_types: [],
    ...(catalogStale === true ? { catalog_stale: true } : {}),
    ...(metadata ? { team: metadata } : {}) };
}
