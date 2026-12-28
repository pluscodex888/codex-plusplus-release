import { createHash } from "node:crypto";
import { OfficialCallerToolRegistration } from "./official-caller-tool-registration.js";

type Json = Record<string, unknown>;
const object = (v: unknown): v is Json => v !== null && typeof v === "object" && !Array.isArray(v);

/** Reversible boundary for Responses custom tools. The official process still
 * constructs/sends every upstream request. Never execute a client tool here. */
export class OfficialToolCompatibility {
  readonly aliases = new Map<string, { name: string; namespace?: string }>();
  readonly namespaces = new Map<string, string>();
  /** Aliases emitted by older builds are accepted only when reading a
   * restored upstream item; new catalogs never emit these names. */
  private readonly legacyNamespaces = new Map<string, string>([
    [
      `client_ns_${createHash("sha256").update("functions").digest("hex").slice(0, 20)}`,
      "functions",
    ],
    [
      `client_ns_${createHash("sha256").update("collaboration").digest("hex").slice(0, 20)}`,
      "collaboration",
    ],
  ]);
  readonly tools: Json[];
  readonly callerRegistration?: OfficialCallerToolRegistration;
  readonly rawCustomTools: Json[] = [];
  readonly webSearchMode: "disabled" | "cached" | "live";
  get webSearch(): boolean { return this.webSearchMode !== "disabled"; }
  readonly imageGeneration: boolean;
  readonly preserveRawCustom: boolean;
  private readonly customItems = new Set<string>();
  constructor(tools: unknown[], options: { preserveRawCustom?: boolean; registerCallerCallbacks?: boolean } = {}) {
    this.preserveRawCustom = options.preserveRawCustom === true;
    let webSearchMode: "disabled" | "cached" | "live" = "disabled";
    this.imageGeneration = tools.some(t => object(t) && t.type === "image_generation");
    const converted = tools.flatMap((t, i) => {
      if (!object(t)) throw new Error(`official_app_server_tool_invalid_${i}`);
      if (t.type === "image_generation") {
        if (Object.keys(t).some(key => key !== "type")) throw new Error("official_app_server_image_generation_options_unsupported");
        return [];
      }
      if (t.type === "web_search" || t.type === "web_search_preview") {
        // Preview ignores a cache-only restriction. Reject it instead of
        // fetching live pages when the caller explicitly disallowed that.
        if (Object.keys(t).some(k => !["type", "external_web_access", "search_content_types"].includes(k))
          || t.external_web_access !== undefined && typeof t.external_web_access !== "boolean"
          || t.type === "web_search_preview" && t.external_web_access === false
          || t.search_content_types !== undefined && !(Array.isArray(t.search_content_types) && t.search_content_types.length === 2
            && t.search_content_types.includes("text") && t.search_content_types.includes("image"))) throw new Error("official_app_server_web_search_options_unsupported");
        const mode = t.external_web_access === false ? "cached" : "live";
        if (webSearchMode !== "disabled" && webSearchMode !== mode) throw new Error("official_app_server_web_search_options_unsupported");
        webSearchMode = mode;
        return [];
      }
      if (t.type === "namespace" && typeof t.name === "string" && ["functions", "collaboration"].includes(t.name)) {
        if (this.preserveRawCustom && t.name === "collaboration") this.rawCustomTools.push(t);
        return [t];
      }
      if (t.type === "namespace" && typeof t.name === "string" && /^mcp__/u.test(t.name)) {
        // MCP namespaces are adapter-owned and retain their compatibility
        // aliases.  The official functions and collaboration namespaces are
        // preserved verbatim; emitting client_ns_* for either is an outbound
        // fingerprint superset and trips the native declaration guard.
        if (this.preserveRawCustom && Array.isArray(t.tools) && t.tools.some(tool => object(tool) && tool.type === "custom")) {
          this.rawCustomTools.push(t);
          return [t];
        }
        const alias = "client_ns_" + createHash("sha256").update(t.name).digest("hex").slice(0, 20);
        this.namespaces.set(alias, t.name);
        return [{ ...t, name: alias, description: `Caller namespace ${t.name}. ${String(t.description ?? "")}` }];
      }
      if (t.type !== "custom") return [t];
      if (typeof t.name !== "string" || !t.name) throw new Error("official_app_server_custom_tool_name_invalid");
      if (this.preserveRawCustom) {
        this.rawCustomTools.push(t);
        return [t];
      }
      const alias = "client_custom_" + createHash("sha256").update(t.name).digest("hex").slice(0, 20);
      if (tools.some(x => object(x) && x.name === alias) || this.aliases.has(alias)) throw new Error("official_app_server_custom_tool_name_collision");
      this.aliases.set(alias, { name: t.name });
      const format = object(t.format) && t.format.type === "grammar"
        ? `\nThe input must obey this ${String(t.format.syntax ?? "")} grammar exactly:\n${String(t.format.definition ?? "")}` : "";
      return [{ type: "function", name: alias,
        description: `Client tool ${t.name}. Pass its exact raw input as the input string. This tool runs on the caller's computer.\n${typeof t.description === "string" ? t.description : ""}${format}`,
        parameters: { type: "object", properties: { input: { type: "string" } }, required: ["input"], additionalProperties: false } }];
    });
    this.webSearchMode = webSearchMode;
    if (options.registerCallerCallbacks && !this.preserveRawCustom && OfficialCallerToolRegistration.supports(tools)) {
      this.callerRegistration = new OfficialCallerToolRegistration(converted, this.namespaces);
    }
    this.tools = this.callerRegistration?.tools ?? converted;
  }
  get enabled(): boolean { return this.requiresCompatibilityConfig || this.rawCustomTools.length > 0; }
  get requiresCompatibilityConfig(): boolean { return !!this.callerRegistration || this.aliases.size > 0 || this.namespaces.size > 0 || this.webSearch || this.imageGeneration; }
  get hasLegacyMapping(): boolean { return this.aliases.size > 0 || this.namespaces.size > 0; }
  instructions(): string {
    if (this.callerRegistration?.explicitNamespace) {
      return "Use the calling application's declared namespace for its wait and request_user_input tools.";
    }
    if (this.callerRegistration && !this.aliases.size) {
      return "Invoke caller_tools.wait and caller_tools.request_user_input for the calling application's pending tasks and questions.";
    }
    return "Caller tool boundary: custom tools listed below run on the caller's computer. Invoke their provided client_custom_ function with the exact raw script in the input string. Do not execute that inner script or its tools.exec_command calls in this server's Code Mode. For client exec scripts, await tool promises at top level; an unawaited async IIFE can finish without executing its work. Preserve all original client tool arguments and return its actual result.";
  }
  nativeHistory(items: unknown[]): unknown[] {
    const wrappedCalls = new Map<string, boolean>();
    return items.map(item => {
      if (!object(item)) return item;
      const id = typeof item.call_id === "string" ? item.call_id : undefined;
      const mapped = this.nativeItem(item, id ? wrappedCalls.get(id) : undefined);
      if (id && item.type === "custom_tool_call") wrappedCalls.set(id, mapped.type === "function_call");
      return this.callerRegistration?.toNative(mapped) ?? mapped;
    });
  }
  nativeItem(item: Json, wrappedCall?: boolean): Json {
    if (this.preserveRawCustom && (item.type === "custom_tool_call" || item.type === "custom_tool_call_output")) return item;
    const owner = item.namespace ?? undefined;
    const namespace = [...this.namespaces].find(([, v]) => v === item.namespace)?.[0];
    if (namespace) item = { ...item, namespace };
    const alias = [...this.aliases].find(([, v]) => v.name === item.name && v.namespace === owner)?.[0];
    if (item.type === "custom_tool_call" && alias) {
      const { input, ...rest } = item;
      if (typeof input !== "string") throw new Error("official_app_server_custom_tool_input_invalid");
      // The custom item's ID names a different item type. The function's
      // optional item ID can be omitted; call_id still pairs the receipt.
      if (typeof rest.id === "string" && !rest.id.startsWith("fc_")) delete rest.id;
      return { ...rest, type: "function_call", name: alias, arguments: JSON.stringify({ input }) };
    }
    // A receipt may omit the tool's name and namespace. In a complete history
    // its call ID determines whether the corresponding call was wrapped.
    if (item.type === "custom_tool_call_output" && (wrappedCall ?? (owner === undefined || alias !== undefined))) {
      const receipt = { ...item };
      if (typeof receipt.id === "string" && !receipt.id.startsWith("fco_")) delete receipt.id;
      return { ...receipt, type: "function_call_output", ...(alias ? { name: alias } : {}) };
    }
    return item;
  }
  private callerAlias(item: Json) {
    if (item.type !== "function_call" || typeof item.name !== "string") return undefined;
    const alias = this.aliases.get(item.name);
    return alias && alias.namespace === (item.namespace ?? undefined) ? alias : undefined;
  }
  clientItem(item: Json): Json {
    const callerItem = this.callerRegistration?.toCaller(item);
    if (this.callerRegistration && callerItem === item) return item;
    if (callerItem) item = callerItem;
    return this.restoreClientItem(item);
  }
  private restoreClientItem(item: Json): Json {
    const namespace =
      typeof item.namespace === "string"
        ? this.namespaces.get(item.namespace) ?? this.legacyNamespaces.get(item.namespace)
        : undefined;
    if (namespace) item = { ...item, namespace };
    const original = this.callerAlias(item);
    if (!original) return item;
    const parsed: unknown = typeof item.arguments === "string" ? JSON.parse(item.arguments) : item.arguments;
    if (!object(parsed) || typeof parsed.input !== "string" || Object.keys(parsed).some(k => k !== "input")) throw new Error("official_app_server_custom_tool_arguments_invalid");
    const { arguments: ignored, ...rest } = item;
    return { ...rest, type: "custom_tool_call", name: original.name, input: parsed.input };
  }
  clientEvents(events: Json[]): Json[] {
    return events.flatMap(event => {
      const raw = object(event.item) ? event.item : undefined;
      const item = raw && (this.callerRegistration?.toCaller(raw) ?? raw);
      const alias = item && (!this.callerRegistration || item !== raw) && this.callerAlias(item);
      if (item && alias) {
        if (typeof item.id === "string") this.customItems.add(item.id);
        if (event.type === "response.output_item.added") {
          const { arguments: ignored, ...rest } = item;
          return [{ ...event, item: { ...rest, type: "custom_tool_call", name: alias.name, input: "" } }];
        }
        return [{ ...event, item: this.restoreClientItem(item) }];
      }
      if (raw?.type === "function_call") return [{ ...event, item: this.clientItem(raw) }];
      if (typeof event.item_id === "string" && this.customItems.has(event.item_id)) {
        if (event.type === "response.function_call_arguments.delta") return [];
        if (event.type === "response.function_call_arguments.done") {
          const input = this.restoreClientItem({ type: "function_call", name: [...this.aliases.keys()][0], arguments: event.arguments }).input;
          const { arguments: ignored, ...rest } = event;
          return [{ ...rest, type: "response.custom_tool_call_input.delta", delta: input },
            { ...rest, type: "response.custom_tool_call_input.done", input }];
        }
      }
      if (object(event.response) && Array.isArray(event.response.output)) {
        return [{ ...event, response: { ...event.response, output: event.response.output.map(x => object(x) ? this.clientItem(x) : x) } }];
      }
      return [event];
    });
  }
  config(): Json {
    return { web_search: this.webSearchMode, features: {
      image_generation: this.imageGeneration,
      shell_tool: false, code_mode: this.callerRegistration
        ? { enabled: true, direct_only_tool_namespaces: this.callerRegistration.directNamespaces(this.webSearch) } : false,
      code_mode_host: false, code_mode_only: false, multi_agent: false,
      plugins: this.webSearch || this.imageGeneration,
      apps: false,
      sleep_tool: false, goals: false,
    } };
  }
}
