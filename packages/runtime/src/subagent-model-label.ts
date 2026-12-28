export const SUBAGENT_MODEL_LABEL_CHANNEL = "codexpp:subagent-model-labels";
const THREAD_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
export interface SubagentModelLabel {
  threadId: string;
  taskName: string;
  model: string;
  effort: string | null;
}
const record = (v: unknown): Record<string, any> | undefined =>
  v !== null && typeof v === "object" && !Array.isArray(v) ? v as Record<string, any> : undefined;
const text = (v: unknown): string | undefined => typeof v === "string" && v.trim() ? v.trim() : undefined;

/** Read-only presentation. Never edits a native thread, tool argument, or agent path. */
export function readSubagentModelLabels(input: unknown, deps: {
  scope(): string;
  nativeThread(id: string): unknown;
  preference(scope: string, id: string): { model?: string; reasoningEffort?: string };
}): SubagentModelLabel[] {
  if (!Array.isArray(input) || input.length > 64 || input.some(id => typeof id !== "string" || !THREAD_ID.test(id))) return [];
  const scope = deps.scope(), result: SubagentModelLabel[] = [];
  for (const threadId of new Set<string>(input)) {
    const row = record(deps.nativeThread(threadId));
    if (!row || row.id !== threadId) continue;
    let source = row.source;
    if (typeof source === "string") { try { source = JSON.parse(source); } catch { continue; } }
    const spawn = record(record(record(source)?.subagent)?.thread_spawn);
    if (!spawn || !THREAD_ID.test(String(spawn.parent_thread_id ?? ""))) continue;
    const agentPath = text(row.agent_path) ?? text(spawn.agent_path);
    if (!agentPath?.startsWith("/root/")) continue;
    const taskName = agentPath.split("/").at(-1)!;
    if (!taskName || taskName.length > 160) continue;
    const preference = deps.preference(scope, threadId);
    const model = text(preference.model) ?? text(row.model);
    if (!model || model.length > 200) continue;
    const effort = text(preference.reasoningEffort) ?? text(row.reasoning_effort) ?? null;
    result.push({ threadId, taskName, model, effort });
  }
  return scope === deps.scope() ? result : [];
}

/** Only the legacy model-named child prefix is replaced; task identity stays intact. */
export function formatSubagentModelLabel(value: SubagentModelLabel): string {
  const task = value.taskName.replace(/^(?:deepseek|gpt|glm)[_ -]+(?=child(?:[_ -]|$))/i, "")
    .replace(/[_-]+/g, " ");
  const effort = ({ minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "极高", max: "最高" } as Record<string, string>)[value.effort ?? ""] ?? value.effort;
  return [value.model, task, effort].filter(Boolean).join(" · ");
}

function normalizedName(value: string): string {
  return value.replace(/^@/, "").split("/").at(-1)!.replace(/[_-]+/g, " ").trim().toLowerCase();
}

/** Exact native activity props, never a guessed parent/current-composer model. */
export function subagentBindingForLabel(label: string, fiber: unknown): {threadId: string; name: string} | undefined {
  const matches = new Map<string, string>(), seen = new Set<unknown>();
  const add = (id: unknown, name: unknown, embedded = false) => {
    if (typeof id === "string" && THREAD_ID.test(id) && typeof name === "string"
      && (normalizedName(name) === normalizedName(label) || embedded && normalizedName(name).length > 0
        && label.toLowerCase().includes(name.toLowerCase()))) matches.set(id, name);
  };
  for (let depth = 0; depth < 24 && fiber && !seen.has(fiber); depth++) {
    seen.add(fiber);
    const node = record(fiber), props = record(node?.memoizedProps);
    if (!node) break;
    if (props) {
      for (const value of [props, record(props.row), record(props.agent)]) {
        if (value) add(value.conversationId, value.displayName);
      }
      if (Array.isArray(props.rows)) for (const row of props.rows.slice(0, 64)) add(row?.conversationId, row?.displayName);
      const item = record(props.item);
      if (item?.type === "subagent-activity") add(item.agentThreadId, item.displayName, true);
      if (Array.isArray(props.items)) for (const item of props.items.slice(0, 64)) {
        if (item?.type !== "multi-agent-action" || !Array.isArray(item.receiverThreads)) continue;
        for (const receiver of item.receiverThreads.slice(0, 64)) {
          const thread = record(receiver?.thread);
          if (!thread) continue;
          let source = thread.source;
          if (typeof source === "string") { try { source = JSON.parse(source); } catch { source = undefined; } }
          const spawn = record(record(record(source)?.subagent)?.thread_spawn);
          for (const name of [thread.agentPath, thread.agent_path, spawn?.agent_path, thread.name, thread.agentNickname]) add(receiver.threadId, name);
        }
      }
    }
    fiber = node.return;
  }
  const match = matches.size === 1 ? matches.entries().next().value : undefined;
  return match ? {threadId: match[0], name: match[1]} : undefined;
}

export function subagentThreadForLabel(label: string, fiber: unknown): string | undefined {
  return subagentBindingForLabel(label, fiber)?.threadId;
}

export function formatSubagentActivityLabel(original: string, value: SubagentModelLabel, displayName: string): string {
  const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const pattern = normalizedName(displayName).split(/\s+/).map(escape).join("[ _-]+");
  return original.replace(new RegExp(pattern, "i"), () => formatSubagentModelLabel(value));
}
