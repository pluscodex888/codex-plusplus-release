import { formatSubagentActivityLabel, subagentBindingForLabel, subagentThreadForLabel, type SubagentModelLabel } from "../subagent-model-label";
import { fiberForNode } from "./react-hook";

/** Presentation only: retain native click handlers and routing identities. */
export function startSubagentModelLabels(doc: Document, read: (ids: string[]) => Promise<SubagentModelLabel[]>): {
  invalidate(): void; stop(): void;
} {
  const edited = new Map<HTMLElement, { original: string; rendered: string; title: string | null; id: string }>();
  let timer: ReturnType<typeof setTimeout> | undefined, generation = 0, stopped = false;
  const labelText = (node: HTMLElement): Node | undefined => {
    const text = Array.from(node.childNodes).filter(n => n.nodeType === 3 && n.nodeValue?.trim());
    return text.length === 1 && Array.from(node.childNodes).every(n => n === text[0] || !n.textContent?.trim()) ? text[0] : undefined;
  };
  const restore = (node: HTMLElement) => {
    const state = edited.get(node);
    if (!state) return;
    if (node.textContent === state.rendered) { const text = labelText(node); if (text) text.nodeValue = state.original; }
    if (node.getAttribute("data-codexpp-subagent-model") === state.id) {
      node.removeAttribute("data-codexpp-subagent-model");
      if (state.title === null) node.removeAttribute("title"); else node.title = state.title;
    }
    edited.delete(node);
  };
  const refresh = async () => {
    timer = undefined;
    if (stopped) return;
    const current = ++generation;
    const targets: Array<{ node: HTMLElement; original: string; id: string; name: string }> = [];
    for (const node of edited.keys()) if (!node.isConnected) edited.delete(node);
    // One direct text node; icons and native click handlers remain untouched.
    for (const node of Array.from(doc.querySelectorAll<HTMLElement>("button,span.font-medium,[data-testid='subagent-activity-row'] span.truncate,.text-secondary.select-none")).slice(0, 512)) {
      if (!labelText(node) || node.closest("pre,code,textarea,[contenteditable='true']")) continue;
      const old = edited.get(node), content = node.textContent ?? "";
      if (old && content !== old.rendered) restore(node);
      const original = old && content === old.rendered ? old.original : content;
      if (!original.trim() || original.length > 180) continue;
      const binding = subagentBindingForLabel(original, fiberForNode(node));
      if (!binding) { restore(node); continue; }
      targets.push({ node, original, id: binding.threadId, name: binding.name });
      if (targets.length === 64) break;
    }
    if (!targets.length) return;
    let rows: SubagentModelLabel[];
    try { rows = await read([...new Set(targets.map(t => t.id))]); } catch { rows = []; }
    if (stopped || current !== generation) return;
    const values = new Map(rows.map(row => [row.threadId, row]));
    for (const {node, original, id, name} of targets) {
      const text = labelText(node);
      if (!node.isConnected || !text) continue;
      const old = edited.get(node);
      if (node.textContent !== (old?.rendered ?? original)) continue;
      if (subagentThreadForLabel(original, fiberForNode(node)) !== id) continue;
      const value = values.get(id);
      if (!value) { restore(node); continue; }
      const rendered = formatSubagentActivityLabel(original, value, name);
      if (node.textContent === rendered) continue;
      edited.set(node, {original, rendered, title: old ? old.title : node.getAttribute("title"), id});
      text.nodeValue = rendered;
      node.setAttribute("data-codexpp-subagent-model", id);
      node.title = `任务标识：${value.taskName}\n模型：${value.model}${value.effort ? `\n推理程度：${value.effort}` : ""}`;
    }
  };
  const invalidate = () => {
    generation++;
    if (!stopped && timer === undefined) timer = setTimeout(() => { void refresh(); }, 500);
  };
  const observer = new MutationObserver(records => {
    if (records.some(r => {
      const node = r.target.nodeType === 1 ? r.target as HTMLElement : r.target.parentElement;
      const state = node ? edited.get(node) : undefined;
      return !state || node!.textContent !== state.rendered;
    })) invalidate();
  });
  observer.observe(doc.documentElement, {subtree: true, childList: true, characterData: true});
  doc.defaultView?.addEventListener("popstate", invalidate);
  invalidate();
  return {invalidate, stop() {
    stopped = true; generation++; observer.disconnect(); if (timer !== undefined) clearTimeout(timer);
    doc.defaultView?.removeEventListener("popstate", invalidate);
    for (const node of edited.keys()) restore(node);
  }};
}
