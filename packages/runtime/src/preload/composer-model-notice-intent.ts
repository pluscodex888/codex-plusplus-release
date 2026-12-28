// Presentation-only bridge for the versioned native model-change divider.
// It is never used to authorize or route a model request.
export const COMPOSER_MODEL_NOTICE_INTENT = "data-codexpp-composer-model-notice-intent";
export const MODEL_NOTICE_READ = "codexpp:model-notice-read-v2";
export const MODEL_NOTICE_REPLY = "codexpp:model-notice-reply-v2";

/** Read-only presentation bridge. Each send reads the exact thread from SQLite. */
export function installPersistedModelNoticeReader(doc: Document, read: (pageKey: string) => Promise<{ managed: boolean; model: string | null; previousModel?: string | null }>): () => void {
  const listener = (event: Event) => {
    let request: { id: string; pageKey: string };
    try {
      request = JSON.parse((event as CustomEvent).detail);
      if (typeof request.id !== "string" || request.id.length > 128
        || !/^local:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(request.pageKey)) return;
    } catch { return; }
    void Promise.resolve().then(() => read(request.pageKey))
      .catch(() => ({ managed: true, model: null, previousModel: null }))
      .then(result => {
        const EventClass = doc.defaultView?.CustomEvent;
        if (EventClass) doc.dispatchEvent(new EventClass(MODEL_NOTICE_REPLY, {
          detail: JSON.stringify({ id: request.id, pageKey: request.pageKey, managed: result.managed,
            model: typeof result.model === "string" && result.model.trim() ? result.model.trim() : null,
            previousModel: typeof result.previousModel === "string" && result.previousModel.trim() ? result.previousModel.trim() : null }),
        }));
      });
  };
  doc.addEventListener(MODEL_NOTICE_READ, listener);
  return () => doc.removeEventListener(MODEL_NOTICE_READ, listener);
}

export function syncComposerModelNoticeIntent(
  doc: Document, pageKey: string | null, model: string | null, enabled: boolean,
): void {
  const root = doc.documentElement;
  if (!root) return;
  if (!enabled || !pageKey?.startsWith("local:") || !model?.trim()) {
    root.removeAttribute(COMPOSER_MODEL_NOTICE_INTENT);
    return;
  }
  const value = JSON.stringify({ pageKey, model: model.trim() });
  if (root.getAttribute(COMPOSER_MODEL_NOTICE_INTENT) !== value)
    root.setAttribute(COMPOSER_MODEL_NOTICE_INTENT, value);
}
