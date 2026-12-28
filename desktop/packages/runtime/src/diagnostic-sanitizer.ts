export function sanitizeDiagnosticValue(value: unknown, depth = 0): unknown {
  if (depth > 5) return "[MaxDepth]";
  if (value === null || value === undefined) return value;
  if (typeof value === "string") return redactDiagnosticString(value);
  if (typeof value === "number" || typeof value === "boolean") return value;
  if (Array.isArray(value)) {
    return value.slice(0, 40).map((item) => sanitizeDiagnosticValue(item, depth + 1));
  }
  if (typeof value !== "object") return String(value);

  const out: Record<string, unknown> = {};
  for (const [key, item] of Object.entries(value as Record<string, unknown>)) {
    if (
      /token|secret|password|authorization|api[_-]?key/i.test(key)
      && typeof item !== "boolean"
      && typeof item !== "number"
    ) {
      out[key] = summarizeDiagnosticSecret(item);
      continue;
    }
    out[key] = sanitizeDiagnosticValue(item, depth + 1);
  }
  return out;
}

/** Preserve a complete protocol envelope while still removing credentials. */
export function sanitizeFullDiagnosticValue(value: unknown, seen = new WeakSet<object>()): unknown {
  if (value === null || value === undefined) return value;
  if (typeof value === "string") return redactDiagnosticString(value);
  if (typeof value === "number" || typeof value === "boolean") return value;
  if (typeof value !== "object") return String(value);
  if (seen.has(value)) return "[Circular]";
  seen.add(value);

  if (Array.isArray(value)) {
    return value.map((item) => sanitizeFullDiagnosticValue(item, seen));
  }

  const out: Record<string, unknown> = {};
  for (const [key, item] of Object.entries(value as Record<string, unknown>)) {
    if (
      /token|secret|password|authorization|api[_-]?key/i.test(key)
      && typeof item !== "boolean"
      && typeof item !== "number"
    ) {
      out[key] = summarizeDiagnosticSecret(item);
      continue;
    }
    out[key] = sanitizeFullDiagnosticValue(item, seen);
  }
  return out;
}

export function summarizeDiagnosticSecret(value: unknown): Record<string, unknown> {
  const text = typeof value === "string" ? value : "";
  return {
    present: text.length > 0,
    length: text.length,
    tail: text.length >= 4 ? text.slice(-4) : "",
  };
}

export function redactDiagnosticString(value: string): string {
  return value
    .replace(/(authorization\s*[:=]\s*bearer\s+)[^\s"',}]+/gi, "$1[REDACTED]")
    .replace(/((?:api[_ -]?key|access[_ -]?token|refresh[_ -]?token|device[_ -]?token)\s*[:=]\s*["']?)[^\s"',}]+/gi, "$1[REDACTED]")
    .replace(/\bsk-[A-Za-z0-9._-]{12,}\b/g, "sk-[REDACTED]");
}
