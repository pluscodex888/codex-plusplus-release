import { TextDecoder } from "node:util";

export const OWNED_NATIVE_HISTORY_SCHEDULING_LIMIT = 2_147_483_647;
const CATALOG_LIMIT = 4 * 1024 * 1024;

/** Call only after the owned CLI fingerprint has been verified. Preserve the
 * bundled instructions and tool metadata; change only private scheduling
 * limits. Provider capacities and billing are not changed. */
export function teamOwnedNativeCatalog(executable: Uint8Array): string {
  const bytes = Buffer.from(executable.buffer, executable.byteOffset, executable.byteLength);
  const starts = new Set<number>();
  for (const marker of ['{\n  "models": [', '{\r\n  "models": [', '{"models":[']) {
    let at = -1;
    while ((at = bytes.indexOf(marker, at + 1)) !== -1) starts.add(at);
  }
  const candidates: Record<string, any>[] = [];
  for (const start of starts) {
    let depth = 0, quoted = false, escaped = false;
    for (let i = start; i < Math.min(bytes.length, start + CATALOG_LIMIT); i++) {
      const c = bytes[i];
      if (quoted) {
        if (escaped) escaped = false;
        else if (c === 92) escaped = true;
        else if (c === 34) quoted = false;
      } else if (c === 34) quoted = true;
      else if (c === 123 || c === 91) depth++;
      else if (c === 125 || c === 93) {
        if (--depth !== 0) continue;
        try {
          const value = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes.subarray(start, i + 1)));
          if (Array.isArray(value.models) && value.models.length > 0
            && value.models.every((row: unknown) => row && typeof row === "object" && typeof (row as Record<string, unknown>).slug === "string")) candidates.push(value);
        } catch { /* Other binary strings are not a model catalog. */ }
        break;
      }
    }
  }
  if (candidates.length !== 1) throw Error("team_owned_native_catalog_unverified");
  const catalog = candidates[0];
  for (const row of catalog.models) {
    row.context_window = OWNED_NATIVE_HISTORY_SCHEDULING_LIMIT;
    row.max_context_window = OWNED_NATIVE_HISTORY_SCHEDULING_LIMIT;
    row.auto_compact_token_limit = OWNED_NATIVE_HISTORY_SCHEDULING_LIMIT;
  }
  return JSON.stringify(catalog);
}
