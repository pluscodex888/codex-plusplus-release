import { BrowserWindow, Menu, session, type Session } from "electron";
import { randomUUID } from "node:crypto";
import { isDeepStrictEqual } from "node:util";
import { TeamPreparedVisualGallery } from "./team-visual-design-gallery";
import { teamBytesDigest } from "./team-context-protocol";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import type { TeamVisualNativeDecision } from "./team-visual-decision-client";

export interface TeamVisualDisplayRecord {
  schema: "team-visual-gallery-display/v1"; capability: "display_only"; approval: "not_approved";
  displayId: string; galleryHandle: string; candidateId: string; rawSHA256: string; digest: string;
  scope: Readonly<Record<string, unknown>>; owner: { accountScope: string; generation: number };
  parentWindowId: number; parentWebContentsId: number; windowId: number; webContentsId: number;
  status: "loading" | "display_ready" | "suspended" | "revoked" | "closed"; currentImageId: string;
  images: ReadonlyArray<{ imageId: string; sha256: string; mimeType: string; width: number; height: number }>;
  displayGeneration: number;
  presentedImages: ReadonlyArray<{ imageId: string; sha256: string; width: number; height: number;
    displayEventId: string; generation: number; presentedAt: string }>;
  nativeSelections: ReadonlyArray<{ kind: "select_image"; imageId: string; at: string }>;
  selectionCount: number; selectionsTruncated: boolean; firstFailure?: string;
}
export interface TeamVisualDisplayPorts {
  assertHost(): void;
  /** Private diagnostics only; never interpolated into the document. */
  failure?(code: string, detail: unknown): void;
  /** Main-process native callbacks only. Never exposed via renderer IPC. */
  decision?(event: TeamVisualNativeDecision, check: () => void): Promise<void>;
  /** Read-only Host challenge availability. Missing or failed checks deny new decisions. */
  decisionAvailable?(): boolean;
  recoverDecision?(): Promise<void>;
}
const escape = (value: string) => value.replace(/[&<>"']/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]!));
const ownedSessions = new WeakSet<Session>();
/** Main-process hooks use object identity, never a URL or caller-chosen label. */
export function isTeamVisualDesignSession(value: Session): boolean { return ownedSessions.has(value); }
function isolatedSession(displayId: string): Session {
  const value = session.fromPartition("team-visual-" + displayId);
  ownedSessions.add(value);
  // session-created fires synchronously before fromPartition returns, so the
  // application may already have registered its usual preload. Remove it from
  // this fresh, private session before any BrowserWindow/document is created.
  const scripts = value as Session & {
    getPreloadScripts?: () => Array<{ id: string }>;
    unregisterPreloadScript?: (id: string) => void;
  };
  if (scripts.getPreloadScripts) {
    for (const entry of scripts.getPreloadScripts()) {
      if (!scripts.unregisterPreloadScript) throw Error("team_visual_display_preload_isolation_unavailable");
      scripts.unregisterPreloadScript(entry.id);
    }
  }
  value.setPreloads([]);
  if (value.getPreloads().length || scripts.getPreloadScripts?.().length) throw Error("team_visual_display_preload_isolation_failed");
  return value;
}

/** Owned, isolated native viewer. No approval transport, renderer IPC, path
 * input, preload or permission capability exists on this window. */
export class TeamVisualDesignWindow {
  #resolveClosed!: () => void;
  readonly closed = new Promise<void>(resolve => { this.#resolveClosed = resolve; });
  readonly #gallery: TeamPreparedVisualGallery;
  readonly #parent: BrowserWindow;
  readonly #window: BrowserWindow;
  readonly #session: Session;
  #protocolRegistered = false;
  readonly #ports: TeamVisualDisplayPorts;
  readonly #observers = new Set<(record: TeamVisualDisplayRecord) => void>();
  readonly #record: TeamVisualDisplayRecord;
  #timer?: ReturnType<typeof setInterval>;
  #started = false;
  #selectionPending = false;
  #resumePromise?: Promise<void>;
  #visibilityRevision = 0;
  #decisionReady = false;
  #decisionPending = false;
  #menuDecisionAvailable = false;
  #terminal = false;
  readonly #originals = new Map<string, { bytes: Buffer; mimeType: string }>();
  readonly #origin = "https://team-visual.invalid";
  #parentClosed: () => void;
  private constructor(gallery: TeamPreparedVisualGallery, owner: TeamOwnerScopeSnapshot, parent: BrowserWindow, ports: TeamVisualDisplayPorts) {
    this.#gallery = gallery; this.#parent = parent; this.#ports = ports;
    ports.assertHost(); gallery.assertCurrent(gallery.handle);
    if (parent.isDestroyed() || parent.webContents.isDestroyed() || gallery.sources.scope.user_id !== Number(owner.owner.relayUserId)
      || gallery.sources.scope.answer_user_id !== owner.owner.answerUserId) throw Error("team_visual_display_owner_invalid");
    const displayId = randomUUID();
    const isolated = isolatedSession(displayId);
    this.#window = new BrowserWindow({ parent, show: false, width: 1000, height: 760, title: ports.decision ? "团队设计图集" : "团队设计图集 · 仅查看",
      backgroundColor: "#181a20", webPreferences: { session: isolated, nodeIntegration: false,
        contextIsolation: true, sandbox: true, webSecurity: true, devTools: false, spellcheck: false, backgroundThrottling: false } });
    const win = this.#window, contents = win.webContents;
    this.#session = contents.session;
    this.#record = { schema: "team-visual-gallery-display/v1", capability: "display_only", approval: "not_approved", displayId,
      galleryHandle: gallery.handle, candidateId: gallery.candidate.candidate_id, rawSHA256: gallery.candidate.raw_sha256,
      digest: gallery.candidate.digest, scope: gallery.sources.scope, owner: { accountScope: owner.accountScope, generation: owner.generation },
      parentWindowId: parent.id, parentWebContentsId: parent.webContents.id, windowId: win.id, webContentsId: contents.id,
      status: "loading", currentImageId: gallery.sources.images[0].image_id,
      images: gallery.sources.images.map(v => ({ imageId: v.image_id, sha256: v.sha256, mimeType: v.mime_type, width: v.expected_width_px, height: v.expected_height_px })),
      displayGeneration: 1, presentedImages: [], nativeSelections: [], selectionCount: 0, selectionsTruncated: false };
    contents.session.setPermissionCheckHandler(() => false);
    contents.session.setPermissionRequestHandler((_wc, _permission, callback) => callback(false));
    contents.setWindowOpenHandler(() => { this.revoke("navigation_blocked"); return { action: "deny" }; });
    contents.on("will-navigate", event => { event.preventDefault(); this.revoke("navigation_blocked"); });
    contents.on("will-redirect", event => { event.preventDefault(); this.revoke("navigation_blocked"); });
    contents.on("will-attach-webview", event => { event.preventDefault(); this.revoke("navigation_blocked"); });
    contents.on("render-process-gone", (_event, details) => this.revoke("renderer_gone", details));
    contents.on("did-fail-load", (_event, code) => this.revoke("load_failed", code));
    contents.on("unresponsive", () => this.revoke("renderer_unresponsive"));
    win.on("hide", () => this.suspend());
    win.on("minimize", () => this.suspend());
    win.on("blur", () => this.suspend());
    const resume = () => { void this.resume(); };
    win.on("show", resume);
    win.on("restore", resume);
    win.on("focus", resume);
    win.on("closed", () => { if (!this.#terminal) this.finish("closed"); });
    this.#parentClosed = () => this.revoke("parent_closed"); parent.once("closed", this.#parentClosed);
    this.updateMenu();
    this.#timer = setInterval(() => { try {
      this.check(false);
      if (this.#started && !this.visible()) this.suspend();
      else if (this.#record.status === "suspended") void this.resume();
      if (this.#menuDecisionAvailable !== this.decisionAvailable()) this.updateMenu();
    } catch (error) { this.revoke("authority_changed", error); } }, 250);
  }
  static async open(input: { gallery: TeamPreparedVisualGallery; owner: TeamOwnerScopeSnapshot; parent: BrowserWindow; ports: TeamVisualDisplayPorts }): Promise<TeamVisualDesignWindow> {
    const viewer = new TeamVisualDesignWindow(input.gallery, input.owner, input.parent, input.ports);
    let timeout: ReturnType<typeof setTimeout> | undefined;
    try { await Promise.race([viewer.load(), new Promise<never>((_, reject) => {
      timeout = setTimeout(() => reject(Error("team_visual_display_load_timeout")), 15000);
    })]); return viewer; }
    catch (error) { viewer.revoke("load_failed", error); throw error; }
    finally { if (timeout) clearTimeout(timeout); }
  }
  /** Returns only an observation. Not a durable receipt or permission token. */
  snapshot(): TeamVisualDisplayRecord {
    if (!this.#terminal) { try { this.check(false); if (this.#started && !this.visible()) this.suspend(); } catch (error) { this.revoke("authority_changed", error); } }
    return structuredClone(this.#record);
  }
  /** Host-only subscription. No renderer/model can supply an observation. */
  observe(listener: (record: TeamVisualDisplayRecord) => void): () => void {
    this.#observers.add(listener);
    try { listener(this.snapshot()); } catch (error) { this.#observers.delete(listener); throw error; }
    return () => this.#observers.delete(listener);
  }
  assertObservationCurrent(record: TeamVisualDisplayRecord): void {
    this.check(true);
    const current = this.snapshot();
    // Native menu diagnostics are not display facts. A re-presented image,
    // however, has a new event ID and invalidates an in-flight signature.
    const facts = (value: TeamVisualDisplayRecord) => {
      const { nativeSelections, selectionCount, selectionsTruncated, ...rest } = value;
      return rest;
    };
    if (current.status !== "display_ready" || !isDeepStrictEqual(facts(current), facts(record)))
      throw Error("team_visual_display_observation_stale");
  }
  private notifyObservation(): void {
    for (const listener of this.#observers) {
      try { listener(structuredClone(this.#record)); }
      catch (error) { try { this.#ports.failure?.("team_visual_display_observer_failed", error); } catch {} }
    }
  }
  close(): void { this.finish("closed"); }
  /** Receipt readiness only; does not create a click or a server decision. */
  setDecisionReady(value: boolean): void { this.#decisionReady = value; if (!this.#terminal) this.updateMenu(); }
  private decisionAvailable(): boolean {
    if (!this.#ports.decision) return false;
    try { return this.#ports.decisionAvailable?.() === true; } catch { return false; }
  }
  private updateMenu(): void {
    const available = this.decisionAvailable(); this.#menuDecisionAvailable = available;
    this.#window.setMenu(Menu.buildFromTemplate([{ label: "图集(&G)", submenu: this.#record.images.map((image, index) => ({
      label: `${index + 1}. ${image.imageId} (${image.width} × ${image.height})`, click: () => { void this.selectFromNativeMenu(image.imageId); },
    })) }, ...(this.#ports.decision || this.#ports.recoverDecision ? [{ label: "设计决定", submenu: [
      ...(this.#ports.decision ? [
      { label: "批准当前设计方案的全部状态", enabled: available && this.#decisionReady && !this.#decisionPending, click: () => { void this.decideFromNativeMenu("approve"); } },
      { label: "拒绝当前设计方案的全部状态", enabled: available && !this.#decisionPending, click: () => { void this.decideFromNativeMenu("reject"); } },
      ...(!available ? [{ label: "重新打开图集后才能提交新决定", enabled: false }] : []),
      ] : []), ...(this.#ports.recoverDecision ? [
      { label: "查回最近决定结果", enabled: !this.#decisionPending && !!this.#ports.recoverDecision, click: () => { void this.recoverFromNativeMenu(); } },
      ] : []),
    ] }] : []), { label: "关闭", click: () => this.close() }]));
  }
  private async decideFromNativeMenu(decision: "approve" | "reject"): Promise<void> {
    if (this.#decisionPending || !this.#ports.decision || (decision === "approve" && !this.#decisionReady)) return;
    if (!this.decisionAvailable()) { if (!this.#terminal) this.updateMenu(); return; }
    try {
      this.check(true); const observation = this.snapshot(); this.assertObservationCurrent(observation);
      const event: TeamVisualNativeDecision = Object.freeze({ decision, eventId: randomUUID(), occurredAtMs: Date.now(), observation,
        inputText: decision === "approve" ? "批准当前设计方案的全部状态" : "拒绝当前设计方案的全部状态" });
      this.#decisionPending = true; this.updateMenu();
      await this.#ports.decision(event, () => { this.check(true); this.assertObservationCurrent(observation); });
      this.#decisionReady = false;
    } catch (error) { this.#ports.failure?.("team_visual_decision_failed", error); }
    finally { this.#decisionPending = false; if (!this.#terminal) this.updateMenu(); }
  }
  private async recoverFromNativeMenu(): Promise<void> {
    if (this.#decisionPending || !this.#ports.recoverDecision) return;
    try { this.check(true); this.#decisionPending = true; this.updateMenu(); await this.#ports.recoverDecision(); }
    catch (error) { this.#ports.failure?.("team_visual_decision_lookup_failed", error); }
    finally { this.#decisionPending = false; if (!this.#terminal) this.updateMenu(); }
  }
  private visible(): boolean { return !this.#window.isDestroyed() && this.#window.isVisible() && !this.#window.isMinimized() && this.#window.isFocused(); }
  private suspend(): void {
    if (!this.#started || this.#terminal || this.#record.status === "suspended") return;
    this.#visibilityRevision++; this.#record.status = "suspended";
    this.#record.displayGeneration++; this.#record.presentedImages = [];
    this.notifyObservation();
  }
  private resume(): Promise<void> {
    if (this.#resumePromise) return this.#resumePromise;
    if (!this.#started || this.#terminal || this.#record.status !== "suspended" || !this.visible()) return Promise.resolve();
    const pending = this.resumeVisible(); this.#resumePromise = pending;
    void pending.finally(() => { if (this.#resumePromise === pending) this.#resumePromise = undefined; });
    return pending;
  }
  private async resumeVisible(): Promise<void> {
    const revision = this.#visibilityRevision;
    try {
      this.check(true);
      for (let i = 0; i < this.#record.images.length; i++) {
        const original = this.#originals.get(this.#origin + "/image/" + i);
        if (!original || teamBytesDigest(original.bytes) !== this.#record.images[i].sha256) throw Error("team_visual_display_bytes_changed");
      }
      await this.decode(); this.check(false);
      if (revision === this.#visibilityRevision && this.visible()) {
        this.#record.status = "display_ready";
        await this.observeVisibleImage();
      }
    } catch (error) { this.revoke("resume_failed", error); }
  }
  private check(visible: boolean): void {
    if (this.#terminal) throw Error(this.#record.firstFailure ?? "team_visual_display_closed");
    this.#ports.assertHost(); this.#gallery.assertCurrent(this.#gallery.handle);
    if (this.#parent.isDestroyed() || this.#parent.webContents.isDestroyed() || this.#window.isDestroyed()
      || this.#window.webContents.isDestroyed()) throw Error("team_visual_display_window_gone");
    if (visible && (!this.#window.isVisible() || this.#window.isMinimized() || !this.#window.isFocused())) throw Error("team_visual_display_not_visible");
  }
  private async load(): Promise<void> {
    this.check(false);
    const articles: string[] = [];
    for (const image of this.#record.images) {
      const original = this.#gallery.readImage(this.#gallery.handle, image.imageId);
      try {
        if (teamBytesDigest(original.bytes) !== image.sha256) throw Error("team_visual_display_bytes_changed");
        const resource = this.#origin + "/image/" + articles.length;
        this.#originals.set(resource, original);
        articles.push(`<article data-image-id="${escape(image.imageId)}"${articles.length ? " hidden" : ""}><h2>${escape(image.imageId)} · ${image.width} × ${image.height}</h2><p>SHA-256 ${image.sha256}</p><img alt="${escape(image.imageId)}" width="${image.width}" height="${image.height}" src="${resource}"></article>`);
      } catch (error) { original.bytes.fill(0); throw error; }
    }
    const title = this.#ports.decision ? "团队设计图集" : "团队设计图集 · 仅查看";
    const guidance = this.#ports.decision ? "查看全部原图后，可通过“设计决定”菜单批准或拒绝当前方案；发送结果不明确时可查回原决定。"
      : this.#ports.recoverDecision ? "可通过“设计决定”菜单查回已有决定。当前只可查看，不能提交新决定。" : "此窗口不批准设计，不启动开发。";
    const html = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; script-src 'none'; connect-src 'none'; base-uri 'none'; form-action 'none'"><title>${title}</title><style>body{margin:0;height:100vh;display:flex;flex-direction:column;background:#181a20;color:#f0f2f5;font:14px system-ui}header{padding:18px 24px;flex:none;background:#20242c;z-index:1}h1{font-size:20px;margin:0 0 8px}main{padding:20px;flex:1;min-height:0;overflow:auto}article[hidden]{display:none}h2{font-size:18px}p{font-family:monospace;overflow-wrap:anywhere}img{display:block;max-width:none;max-height:none;image-orientation:from-image;background:repeating-conic-gradient(#ddd 0% 25%,#fff 0% 50%) 50%/16px 16px}</style></head><body><header><h1>${title}</h1><div>原图按 1 个图像像素 / CSS 像素展示，可滚动。使用“图集”菜单切图。${guidance}</div><p>候选 ${this.#record.candidateId} · ${this.#record.digest}</p></header><main>${articles.join("")}</main></body></html>`;
    // This ephemeral session intercepts every HTTPS request. These are private
    // in-memory resources, not remote URLs; no DNS/network/file fetch occurs.
    this.#session.protocol.handle("https", request => {
      try {
        this.check(false);
        if (request.method !== "GET") throw Error("method");
        if (request.url === this.#origin + "/favicon.ico") return new Response(null, { status: 204 });
        const body = request.url === this.#origin + "/" ? { bytes: Buffer.from(html), mimeType: "text/html; charset=utf-8" } : this.#originals.get(request.url);
        if (!body) throw Error("resource");
        return new Response(Uint8Array.from(body.bytes), { headers: { "Content-Type": body.mimeType, "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff" } });
      } catch (error) { this.revoke("resource_blocked", error); return new Response(null, { status: 403 }); }
    });
    this.#protocolRegistered = true;
    await this.#window.loadURL(this.#origin + "/");
    this.check(false);
    await this.decode(); this.check(false);
    this.#window.webContents.setZoomFactor(1);
    await new Promise<void>((resolve, reject) => {
      const timer = setTimeout(() => { this.#window.removeListener("focus", focused); reject(Error("team_visual_display_focus_timeout")); }, 3000);
      const focused = () => { clearTimeout(timer); resolve(); };
      this.#window.once("focus", focused); this.#window.show(); this.#window.focus();
      if (this.#window.isFocused()) { this.#window.removeListener("focus", focused); focused(); }
    });
    this.#started = true;
    this.check(false); this.#record.status = "display_ready";
    if (!this.visible()) this.suspend();
    else await this.observeVisibleImage();
  }
  private async decode(): Promise<void> {
    const decoded = await this.#window.webContents.executeJavaScript(`Promise.all(Array.from(document.images,async i=>{await i.decode();return {src:i.src,width:i.naturalWidth,height:i.naturalHeight,complete:i.complete}}))`);
    this.check(false);
    if (!Array.isArray(decoded) || decoded.length !== this.#record.images.length || decoded.some((value, i) => value.complete !== true
      || value.src !== this.#origin + "/image/" + i || value.width !== this.#record.images[i].width
      || value.height !== this.#record.images[i].height)) throw Error("team_visual_display_decode_mismatch");
  }
  /** A decoded hidden/preloaded image is not a displayed image. Only the
   * selected, visible original after a presentation frame gets an observation.
   * This remains display-only evidence, never a user decision or receipt. */
  private async observeVisibleImage(): Promise<boolean> {
    this.check(false);
    if (!this.visible()) { this.suspend(); return false; }
    const revision = this.#visibilityRevision, imageId = this.#record.currentImageId;
    const expected = this.#record.images.find(image => image.imageId === imageId)!;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let observed: any;
    try {
      observed = await Promise.race([this.#window.webContents.executeJavaScript(`new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>{
        const a=Array.from(document.querySelectorAll('article')).find(a=>!a.hidden), i=a?.querySelector('img');
        if(!i){resolve(null);return}const r=i.getBoundingClientRect(),s=getComputedStyle(i),m=document.querySelector('main').getBoundingClientRect();
        resolve({id:a.dataset.imageId,src:i.src,complete:i.complete,width:i.naturalWidth,height:i.naturalHeight,
          renderedWidth:r.width,renderedHeight:r.height,visible:s.display!=='none'&&s.visibility==='visible'&&Number(s.opacity)>0&&m.height>0&&m.width>0&&r.bottom>Math.max(0,m.top)&&r.right>Math.max(0,m.left)&&r.top<Math.min(innerHeight,m.bottom)&&r.left<Math.min(innerWidth,m.right)});
      })))`), new Promise<never>((_, reject) => { timer = setTimeout(() => reject(Error("team_visual_display_frame_timeout")), 3000); })]);
    } catch (error) {
      this.check(false);
      if (revision !== this.#visibilityRevision || !this.visible()) {
        if (!this.visible()) this.suspend();
        return false;
      }
      throw error;
    } finally { if (timer) clearTimeout(timer); }
    this.check(false);
    if (revision !== this.#visibilityRevision || imageId !== this.#record.currentImageId || !this.visible()) {
      if (!this.visible()) this.suspend();
      return false;
    }
    if (!observed || observed.id !== imageId || observed.src !== this.#origin + "/image/" + this.#record.images.indexOf(expected)
      || observed.complete !== true || observed.width !== expected.width || observed.height !== expected.height
      || observed.renderedWidth !== expected.width || observed.renderedHeight !== expected.height || this.#window.webContents.getZoomFactor() !== 1) {
      throw Error("team_visual_display_presentation_mismatch");
    }
    if (observed.visible !== true) return false;
    this.#record.presentedImages = [...this.#record.presentedImages.filter(image => image.imageId !== imageId), {
      imageId, sha256: expected.sha256, width: expected.width, height: expected.height,
      displayEventId: randomUUID(), generation: this.#record.displayGeneration, presentedAt: new Date().toISOString(),
    }];
    this.notifyObservation();
    return true;
  }
  private async selectFromNativeMenu(imageId: string): Promise<void> {
    if (this.#selectionPending || this.#terminal) return;
    this.#selectionPending = true;
    try {
      this.check(false); await this.resume();
      if (this.#record.status !== "display_ready" || !this.visible()) return;
      this.check(true); if (!this.#record.images.some(v => v.imageId === imageId)) throw Error("team_visual_display_image_invalid");
      const result = await this.#window.webContents.executeJavaScript(`(()=>{const id=${JSON.stringify(imageId)};let found=false;for(const a of document.querySelectorAll('article')){a.hidden=a.dataset.imageId!==id;if(!a.hidden){found=true;a.scrollIntoView()}}return found})()`);
      this.check(false); if (result !== true) throw Error("team_visual_display_image_missing");
      this.#record.currentImageId = imageId;
      if (!await this.observeVisibleImage()) return;
      this.#record.selectionCount++;
      this.#record.nativeSelections = [...this.#record.nativeSelections.slice(-127), { kind: "select_image", imageId, at: new Date().toISOString() }];
      this.#record.selectionsTruncated = this.#record.selectionCount > 128;
    } catch (error) { this.revoke("selection_failed", error); }
    finally { this.#selectionPending = false; }
  }
  private revoke(reason: string, detail?: unknown): void {
    if (this.#terminal) return;
    this.#record.firstFailure = "team_visual_display_" + reason;
    try { this.#ports.failure?.(this.#record.firstFailure, detail); } catch { /* Diagnostics cannot leave an invalid viewer alive. */ }
    this.finish("revoked");
  }
  private finish(status: "closed" | "revoked"): void {
    if (this.#terminal) return;
    this.#terminal = true; this.#record.status = status;
    this.notifyObservation(); this.#observers.clear();
    if (this.#timer) clearInterval(this.#timer);
    this.#parent.removeListener("closed", this.#parentClosed);
    for (const original of this.#originals.values()) original.bytes.fill(0); this.#originals.clear();
    try {
      if (this.#protocolRegistered) { this.#protocolRegistered = false; this.#session.protocol.unhandle("https"); }
    } catch (error) { try { this.#ports.failure?.("team_visual_display_cleanup_failed", error); } catch {} }
    finally { try { this.#gallery.dispose(); } finally { try { if (!this.#window.isDestroyed()) this.#window.destroy(); } finally { this.#resolveClosed(); } } }
  }
}
