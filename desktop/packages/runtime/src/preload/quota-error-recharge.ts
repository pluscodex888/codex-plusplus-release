const ROOT = "data-codexpp-quota-error-recharge";
const ERROR = /^stream disconnected before completion:\s*(?:insufficient_user_quota|insufficient_quota)\s*[.!。]?$/i;

export function isQuotaStreamError(text: string): boolean {
  return ERROR.test(text.trim());
}

/** Official stream failures are aside cards, not assistant message bubbles.
 * Keep their failure semantics and provide a functional wallet action; this
 * action must not be suppressed by the community recommendation cooldown. */
export function refreshQuotaErrorRecharge(doc: Document, openBalance: () => Promise<unknown>): number {
  const scope = doc.querySelector('[data-thread-find-target="conversation"]') ?? doc.querySelector("main");
  if (!scope) return 0;
  const current = new Set<HTMLElement>();
  for (const span of Array.from(scope.querySelectorAll<HTMLElement>("aside span.wrap-anywhere"))) {
    if (span.closest(`pre, code, textarea, [contenteditable='true'], [${ROOT}], [data-message-author-role='user'], [data-user-message-bubble]`)) continue;
    if (!isQuotaStreamError(span.textContent ?? "")) continue;
    const card = span.closest<HTMLElement>("aside");
    if (!card || !scope.contains(card)) continue;
    current.add(card);
    if (card.querySelector(`[${ROOT}]`)) continue;
    const action = doc.createElement("div");
    action.setAttribute(ROOT, "true");
    action.style.cssText = "display:flex;align-items:center;flex-wrap:wrap;gap:10px;margin-top:10px";
    const label = doc.createElement("span");
    label.textContent = "积分不足，请查看余额并充值后继续。";
    const button = doc.createElement("button");
    button.type = "button";
    button.textContent = "查看余额并充值";
    button.style.cssText = "border:1px solid currentColor;border-radius:8px;padding:5px 12px;cursor:pointer;font:inherit;background:transparent;color:inherit";
    button.addEventListener("click", async event => {
      event.preventDefault(); event.stopPropagation();
      if (button.disabled) return;
      button.disabled = true;
      try {
        const result = await openBalance();
        if (result === false || (result && typeof result === "object" && "success" in result && result.success === false)) throw new Error("wallet_open_failed");
        label.textContent = "积分不足，请查看余额并充值后继续。";
      } catch {
        label.textContent = "余额页面未能打开，请稍后重试。";
      } finally { button.disabled = false; }
    });
    action.append(label, button);
    // Insert under the error text, not in the aside's icon/close-button row.
    span.parentElement?.appendChild(action);
  }
  for (const action of Array.from(doc.querySelectorAll<HTMLElement>(`[${ROOT}]`))) {
    const owner = action.closest<HTMLElement>("aside");
    if (!owner || !current.has(owner)) action.remove();
  }
  return current.size;
}

export function installQuotaErrorRecharge(doc: Document, openBalance: () => Promise<unknown>): () => void {
  const view = doc.defaultView;
  if (!view || !doc.body) return () => {};
  let queued = false, stopped = false;
  const refresh = () => { queued = false; if (!stopped) refreshQuotaErrorRecharge(doc, openBalance); };
  const observer = new MutationObserver(records => {
    if (records.every(record => (record.target instanceof Element ? record.target : record.target.parentElement)?.closest(`[${ROOT}]`))) return;
    if (queued || stopped) return;
    queued = true; view.requestAnimationFrame(refresh);
  });
  observer.observe(doc.body, { childList: true, subtree: true, characterData: true });
  refresh();
  return () => { stopped = true; observer.disconnect(); };
}
