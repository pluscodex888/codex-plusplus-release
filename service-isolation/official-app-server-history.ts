type Item = Record<string, unknown>;

// Exact adapter aliases used before reserved official namespaces were preserved.
// These are not a prefix rule: arbitrary caller tool names and strings survive.
const legacyReservedNamespaces: Readonly<Record<string, string>> = Object.freeze({
  client_ns_0d5a011050205b392ce2: "collaboration",
});

/** Restore the known historical adapter namespace at protocol identity slots.
 * Do not traverse text, schemas, call arguments or result payloads. All original
 * descriptions, child declarations, call IDs and parameter bytes are retained. */
export function restoreHistoricalToolIdentity(item: Item): Item {
  if (item.type === "function_call" || item.type === "custom_tool_call") {
    const original = typeof item.namespace === "string" ? legacyReservedNamespaces[item.namespace] : undefined;
    return original ? { ...item, namespace: original } : item;
  }
  if ((item.type !== "additional_tools" && item.type !== "tool_search_output") || !Array.isArray(item.tools)) return item;
  const restore = (value: unknown): unknown => {
    if (value === null || typeof value !== "object" || Array.isArray(value)) return value;
    const tool = value as Item;
    if (tool.type !== "namespace" || !Array.isArray(tool.tools)) return value;
    const original = typeof tool.name === "string" ? legacyReservedNamespaces[tool.name] : undefined;
    const children = tool.tools.map(restore);
    const changed = children.some((child, i) => child !== (tool.tools as unknown[])[i]);
    return original || changed ? { ...tool, ...(original ? { name: original } : {}), ...(changed ? { tools: children } : {}) } : value;
  };
  const tools = item.tools.map(restore);
  return tools.some((tool, i) => tool !== (item.tools as unknown[])[i]) ? { ...item, tools } : item;
}

/** Official NamespaceTool.description is a required string; the official
 * functions namespace generator uses an empty string when no description is
 * supplied. Repair only a missing declaration field in the delivery copy.
 * Never walk parameter schemas, call arguments, text or receipt payloads. */
export function restoreHistoricalNamespaceDescriptions(item: Item): Item {
  if (item.type !== "additional_tools" && item.type !== "tool_search_output") return item;
  if (!Array.isArray(item.tools)) return item;
  const restore = (tool: unknown): unknown => {
    if (tool === null || typeof tool !== "object" || Array.isArray(tool)) return tool;
    const declaration = tool as Item;
    if (declaration.type !== "namespace" || !Array.isArray(declaration.tools)) return tool;
    const children = declaration.tools.map(restore);
    const changed = children.some((child, index) => child !== (declaration.tools as unknown[])[index]);
    const missing = !Object.hasOwn(declaration, "description");
    return missing || changed ? { ...declaration,
      ...(missing ? { description: "" } : {}), ...(changed ? { tools: children } : {}) } : tool;
  };
  const tools = item.tools.map(restore);
  return tools.some((tool, index) => tool !== (item.tools as unknown[])[index]) ? { ...item, tools } : item;
}

/** Repair the delivery copy without changing the retained source.
 * The observed collaboration task was provider plaintext mislabeled as
 * encrypted_content by the caller. Keep displayable prose as input_text in
 * agent messages so the child's current task is not lost. This is a schema
 * correction, not decryption. Other unusable output falls back to omission.
 * Preserve readable siblings, item identity and call/receipt pairing. Do not
 * restrict opaque ASCII envelopes to a guessed prefix/key/version, and do not
 * traverse arbitrary tool arguments, schemas, user text or response metadata.
 * This is a representation check, not proof of cryptographic validity.
 */
export function omitMalformedEncryptedOutput(item: Item): Item {
  const object = (value: unknown): value is Item => value !== null && typeof value === "object" && !Array.isArray(value);
  const field = item.type === "agent_message" ? "content"
    : ["function_call_output", "custom_tool_call_output", "mcp_tool_call_output"].includes(String(item.type)) ? "output" : undefined;
  if (!field || !Array.isArray(item[field])) return item;
  const parts = item[field] as unknown[];
  let changed = false;
  const retained = parts.flatMap(part => {
    if (!object(part) || part.type !== "encrypted_content") return [part];
    const text = part.encrypted_content;
    if (typeof text === "string" && /^[\x21-\x7e]+$/.test(text)) return [part];
    changed = true;
    // A valid encoded envelope is opaque ASCII. Preserve explicitly readable
    // collaboration prose, including its whitespace, but never promote binary,
    // control bytes, an empty value or a tool result to a new task instruction.
    if (field === "content" && typeof text === "string" && text.trim()
      && !/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f]/.test(text)) {
      const { encrypted_content: _encoded, ...rest } = part;
      return [{ ...rest, type: "input_text", text }];
    }
    return [];
  });
  return changed ? { ...item, [field]: retained } : item;
}

/** Retain original objects except for explicitly unusable output parts. */
export function officialInputHistory(input: unknown[]): unknown[] {
  return input.map(item => item !== null && typeof item === "object" && !Array.isArray(item)
    ? restoreHistoricalNamespaceDescriptions(restoreHistoricalToolIdentity(omitMalformedEncryptedOutput(item as Item))) : item);
}
