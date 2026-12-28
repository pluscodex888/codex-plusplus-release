/** Event-only composer hook. Page identity is presentation-only, never a server session ID. */
import type {ComposerInteractionDomBinding} from "../official-client-runtime-fingerprints";
export interface ComposerInteraction {
  reason: "pointer" | "enter";
  pageKey: string;
  visit: number;
}

export class ComposerVisitGate {
  private current = "";
  private visit = 0;
  private presentedVisit = -1;
  private lastByPage = new Map<string, number>();
  constructor(private readonly cooldownMs = 5_000) {}

  observe(pageKey: string): void {
    if (pageKey === this.current) return;
    this.current = pageKey;
    this.visit++;
  }

  accept(pageKey: string, now: number): number | null {
    this.observe(pageKey);
    if (!pageKey || this.presentedVisit === this.visit) return null;
    const last = this.lastByPage.get(pageKey);
    if (last !== undefined && now - last < this.cooldownMs) return null;
    this.presentedVisit = this.visit;
    this.lastByPage.delete(pageKey);
    this.lastByPage.set(pageKey, now);
    if (this.lastByPage.size > 128) this.lastByPage.delete(this.lastByPage.keys().next().value!);
    return this.visit;
  }
}

export const COMPOSER_INTERACTION_SELECTOR = [
  "[data-codex-composer] textarea",
  "[data-codex-composer] [contenteditable='true']",
  ".ProseMirror[contenteditable='true']",
].join(",");

export function readComposerPresentationKey(doc: Document, binding?: ComposerInteractionDomBinding): string {
  // Codex uses an in-memory router: app://-/index.html does not change when
  // switching threads. Use the exact selected row, never its title or position.
  const idAttribute=binding?.threadIdAttribute??"data-app-action-sidebar-thread-id";
  const selected = doc.querySelectorAll(`[${binding?.selectedAttribute??"data-app-action-sidebar-thread-selected"}="true"][${idAttribute}]`);
  if (selected.length > 0) {
    // A pinned/recent/sidebar copy of the same thread is still one identity.
    // Reject conflicting or malformed identities, not repeated DOM rows.
    const ids = new Set<string>();
    for (const row of Array.from(selected)) {
      // A native row keeps its stable client-new-thread key after first send.
      // The reviewed renderer adapter exposes that row's resolved conversation,
      // not a title, last request, global selection, or guessed alias mapping.
      const resolved = binding?.resolvedThreadIdAttribute
        ? row.getAttribute(binding.resolvedThreadIdAttribute) : null;
      const id = resolved !== null && resolved !== undefined
        ? `local:${resolved}` : row.getAttribute(idAttribute) ?? "";
      if (!/^local:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(id)) return "";
      ids.add(id);
    }
    return ids.size === 1 ? ids.values().next().value! : "";
  }
  // A draft is only a local presentation scope. It cannot be registered or
  // admitted; the existing turn/start boundary owns the eventual real ID.
  return `draft:${doc.location.href}`;
}

const installed = new WeakMap<Document, () => void>();

export function installComposerInteractionHook(
  doc: Document,
  onInteraction: (interaction: ComposerInteraction) => void,
  readPageKey: () => string = () => readComposerPresentationKey(doc),
  editorSelector = COMPOSER_INTERACTION_SELECTOR,
  onInputClick?: () => void,
): () => void {
  const existing = installed.get(doc);
  if (existing) return existing;
  const gate = new ComposerVisitGate();
  const notify = (event: Event): void => {
    // Navigation observation never opens a panel. It only records that a user
    // left the current page, including a visit to a non-composer page.
    const pageKey = readPageKey();
    gate.observe(pageKey);
    if (!event.isTrusted) return;
    const target = event.target;
    if (!(target instanceof doc.defaultView!.Element)) return;
    const editor = target.closest(editorSelector);
    if (!editor || editor.closest("[data-codexpp-composer-probe], [role='dialog']")) return;
    if (event.type === "pointerdown") {
      const pointer = event as PointerEvent;
      if (pointer.button !== 0 || pointer.isPrimary === false) return;
      onInputClick?.();
    } else {
      const key = event as KeyboardEvent;
      if (key.key !== "Enter" || key.repeat || key.isComposing || key.shiftKey || key.ctrlKey || key.altKey || key.metaKey) return;
    }
    const visit = gate.accept(pageKey, doc.defaultView!.performance.now());
    if (visit === null) return;
    // This hook observes an intent; it does not submit, cancel, or replay it.
    onInteraction({ reason: event.type === "pointerdown" ? "pointer" : "enter", pageKey, visit });
  };
  doc.addEventListener("pointerdown", notify, true);
  doc.addEventListener("keydown", notify, true);
  const dispose = () => {
    doc.removeEventListener("pointerdown", notify, true);
    doc.removeEventListener("keydown", notify, true);
    installed.delete(doc);
  };
  installed.set(doc, dispose);
  return dispose;
}
