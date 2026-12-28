import { createHash } from "node:crypto";

export interface CompactErrorMetadata {
  messageSha256: string;
  statusCodes: number[];
  codes: string[];
  parameters: string[];
  tags: string[];
}

/** Extract machine diagnostics only. Never persist the message or JSON body. */
export function compactErrorMetadata(error: Record<string, unknown>): CompactErrorMetadata | undefined {
  if (typeof error.message !== "string") return undefined;
  const text = error.message.slice(0, 64 * 1024);
  const collect = (pattern: RegExp) => [...new Set([...text.matchAll(pattern)].map(match => match[1]))].slice(0, 12);
  const statuses = collect(/\b(?:HTTP(?:\/\d(?:\.\d)?)?|status(?:\s+code)?)\s*[:=]?\s*([45]\d{2})\b/gi).map(Number);
  const codes = collect(/["']code["']\s*:\s*["']([a-z][a-z0-9_]{1,79})["']/g);
  const parameters = collect(/["']param["']\s*:\s*["']((?:input|tools|instructions|model)(?:\[\d+\]|\.[a-z_]+|\.\d+)*)["']/g);
  const tags = ["invalid_request_error", "array_above_max_length", "encrypted_content", "invalid_encrypted_content",
    "invalid_image", "invalid_type", "invalid_value", "unsupported_parameter", "context_length_exceeded",
    "tool_mapping_receipt_missing", "tool_mapping_session_missing", "failed to parse", "deserializ",
    "connection reset", "timed out", "unauthorized", "rate limit", "capacity", "not found", "compact"]
    .filter(tag => text.toLowerCase().includes(tag)).map(tag => tag.replace(/ /g, "_"));
  return { messageSha256: createHash("sha256").update(error.message).digest("hex"), statusCodes: statuses, codes, parameters, tags };
}
