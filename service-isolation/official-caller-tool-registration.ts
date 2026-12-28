type Json = Record<string, unknown>;
const object = (value: unknown): value is Json => !!value && typeof value === "object" && !Array.isArray(value);

const top = "caller_tools";
const collab = "caller_collaboration";
const desktop = "mcp__codex_app";

function callbackNamespace(tools: unknown[]): string | undefined {
  const [group] = tools;
  if (tools.length !== 1 || !object(group) || group.type !== "namespace" || typeof group.name !== "string"
      || !group.name || ["functions", "collaboration", "clock", "web"].includes(group.name) || group.name.startsWith("mcp__")
      || !Array.isArray(group.tools) || group.tools.length !== 2) return;
  const members = group.tools;
  if (["wait", "request_user_input"].every(name => members.some(t => object(t) && t.type === "function" && t.name === name))) return group.name;
}

/** These names are registered only through the standard CLI dynamicTools API.
 * Creating a registration does not give the server an execution handler. */
export class OfficialCallerToolRegistration {
  readonly tools: Json[] = [];
  private readonly members = new Map<string, Set<string>>();
  readonly explicitNamespace?: string;

  static supports(tools: unknown): boolean {
    if (!Array.isArray(tools) || !tools.every(object)) return false;
    // Search is configured on the native thread and has no client-side owner.
    const clientTools = tools.filter(tool => tool.type !== "web_search" && tool.type !== "web_search_preview");
    if (callbackNamespace(clientTools)) return true;
    const has = (type: string, name: string) => tools.some(t => t.type === type && t.name === name);
    if (!has("function", "wait") || !has("function", "request_user_input")) return false;
    if (clientTools.length === 2) return true;
    return has("custom", "exec") && tools.every(t => t.type === "function" || t.type === "custom" || t.type === "web_search"
        || (t.type === "namespace" && (t.name === "collaboration" || t.name === desktop) && Array.isArray(t.tools)
          && t.tools.every(member => object(member) && member.type === "function")));
  }

  constructor(converted: Json[], private readonly clientNamespaces: ReadonlyMap<string, string> = new Map()) {
    function error(): never { throw new Error("official_app_server_caller_tool_collision"); }
    this.explicitNamespace = callbackNamespace(converted);
    let callerGroup: Json[] | undefined;
    for (const spec of converted) {
      if (spec.type === "namespace") {
        if (typeof spec.name !== "string" || !Array.isArray(spec.tools)) error();
        const name = spec.name as string;
        // Only a namespace already isolated by the compatibility adapter can own desktop callbacks.
        if (name !== "collaboration" && name !== this.explicitNamespace && this.clientNamespaces.get(name) !== desktop) error();
        const owner = name === "collaboration" ? collab : name;
        if (this.members.has(owner)) error();
        this.tools.push({ ...spec, name: owner });
        this.members.set(owner, new Set());
        for (const member of spec.tools as Json[]) this.addMember(owner, member);
      } else {
        if (!callerGroup) {
          callerGroup = [];
          this.tools.push({ type: "namespace", name: top, description: "Tools handled by the calling application.", tools: callerGroup });
          this.members.set(top, new Set());
        }
        this.addMember(top, spec);
        callerGroup.push(spec);
      }
    }
  }

  private addMember(namespace: string, spec: Json): void {
    const members = this.members.get(namespace)!;
    if (spec.type !== "function" || typeof spec.name !== "string" || !spec.name || members.has(spec.name)) {
      throw new Error("official_app_server_caller_tool_collision");
    }
    members.add(spec.name);
  }

  owns(namespace: unknown, name: unknown): boolean {
    return typeof namespace === "string" && typeof name === "string" && this.members.get(namespace)?.has(name) === true;
  }

  directNamespaces(search: boolean): string[] {
    return [...(search ? ["web"] : []), ...this.members.keys()];
  }

  toNative(item: Json): Json {
    if (this.explicitNamespace) return item;
    if (item.type !== "function_call" && item.type !== "function_call_output") return item;
    const scope = item.namespace == null ? top : item.namespace === "collaboration" ? collab : undefined;
    return scope && this.owns(scope, item.name) ? { ...item, namespace: scope } : item;
  }

  toCaller(item: Json): Json {
    if (this.explicitNamespace) return item;
    if (item.type !== "function_call" || !this.owns(item.namespace, item.name)) return item;
    const { namespace, ...rest } = item;
    return namespace === top ? rest : { ...rest, namespace: this.clientNamespaces.get(namespace as string) ?? "collaboration" };
  }
}
