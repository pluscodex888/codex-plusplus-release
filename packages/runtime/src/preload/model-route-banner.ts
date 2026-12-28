import { ipcRenderer } from "electron";
import { MODEL_ROUTE_STATE, modelRouteNoticeText, parseModelRouteNotice, type ModelRouteNotice } from "../model-route-notice";

// Uses the existing version-selected composer/thread binding supplied by the
// channel panel. No official bundle patch, model selector mutation or task IPC.
export class ModelRouteBanner {
  private notices = new Map<string, ModelRouteNotice>();
  private root: HTMLDivElement;
  private thread = "";
  private timer: ReturnType<typeof setInterval>;
  private receive = (_event: unknown, payload: { threadId?: string; notice?: unknown }) => {
    const notice = parseModelRouteNotice(payload?.notice);
    if (!notice || !payload.threadId) return;
    this.notices.delete(payload.threadId); this.notices.set(payload.threadId, notice);
    if (this.notices.size > 128) this.notices.delete(this.notices.keys().next().value!);
    this.render();
  };
  constructor(private doc: Document) {
    this.root = doc.createElement("div");
    this.root.setAttribute("role", "status"); this.root.setAttribute("aria-live", "polite");
    this.root.dataset.codexppModelRoute = "v1";
    this.root.style.cssText = "position:fixed;top:54px;right:24px;z-index:1000;max-width:min(680px,calc(100vw - 48px));padding:12px 16px;border:1px solid #64748b;border-radius:10px;background:Canvas;color:CanvasText;font-size:13px;line-height:1.6;box-shadow:0 2px 12px #0002;";
    this.root.hidden = true;
    ipcRenderer.on(MODEL_ROUTE_STATE, this.receive);
    void ipcRenderer.invoke(`${MODEL_ROUTE_STATE}:get`).then((rows: unknown) => { if (Array.isArray(rows)) for (const row of rows) this.receive(null, row); }).catch(() => undefined);
    this.timer = setInterval(() => this.render(), 1000);
  }
  present(thread: string): void { this.thread = thread; this.render(); }
  reset(): void { this.notices.clear(); this.thread = ""; this.render(); }
  private render(): void {
    const notice = this.notices.get(this.thread);
    const text = notice ? modelRouteNoticeText(notice) : "";
    if (this.root.textContent !== text) this.root.textContent = text;
    this.root.hidden = !text;
    if (!this.root.isConnected && this.doc.body) this.doc.body.appendChild(this.root);
  }
  dispose(): void { clearInterval(this.timer); ipcRenderer.removeListener(MODEL_ROUTE_STATE, this.receive); this.root.remove(); }
}
