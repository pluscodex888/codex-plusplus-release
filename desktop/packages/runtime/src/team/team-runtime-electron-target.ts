import { createHash, randomUUID } from "node:crypto";
import { isDeepStrictEqual } from "node:util";
import type { BrowserWindow, Session, WebContents } from "electron";
import { denyTeamRuntimeDeviceAccess } from "./team-runtime-electron-boundary";

/** Host-only leaf for the internal-electron-capture profile. This is not a
 * model tool, a capability registration, or AppContainer/WFP/Job evidence.
 * The original Worker still owns resource leases, Begin and publication. */
export interface TeamElectronCaptureInput {
  readonly purpose: "internal-electron-capture/v1";
  readonly operationKey: string;
  readonly deadline: number;
  readonly entryPath: string;
  readonly viewport: { readonly width: number; readonly height: number; readonly dpr: number };
  readonly environment: { readonly locale: string; readonly timezone: string; readonly colorScheme: "light" | "dark" };
  readonly resources: readonly { readonly path: string; readonly sha256: string; readonly size: number; readonly mime: string }[];
  readonly signal: AbortSignal;
  readonly onEvent: (event: { method: string; params: unknown; sessionId: string }) => void;
  readonly onFailure: (error: Error) => void;
}
const ORIGIN = "https://team-capture.invalid";
const SHA = /^[a-f0-9]{64}$/;
const route = (s: string) => /^\/[A-Za-z0-9._~/-]{1,511}$/.test(s) && !s.slice(1).split("/").some(p => !p || p === "." || p === "..");
const digest = (b: Buffer) => createHash("sha256").update(b).digest("hex");
const same = isDeepStrictEqual;
function fail(reason: string): never { throw Error("team_runtime_electron_" + reason); }
/** Paint buffers can include native-window padding. Only a verified, unscrolled
 * CSS viewport can select an exact physical-pixel region; never rescale. */
export function teamRuntimeViewportRegion(v: { width: number; height: number; dpr: number }, size: { width: number; height: number }, metrics: any) {
  const width = v.width * v.dpr, height = v.height * v.dpr;
  const layout = metrics?.cssLayoutViewport, visual = metrics?.cssVisualViewport;
  if (![v.width, v.height, v.dpr, size.width, size.height].every(Number.isSafeInteger)
    || v.width < 1 || v.height < 1 || v.dpr < 1 || v.dpr > 3 || size.width > 8192 || size.height > 8192
    || size.width * size.height > 16777216 || size.width < width || size.height < height
    || layout?.clientWidth !== v.width || layout?.clientHeight !== v.height || layout?.pageX !== 0 || layout?.pageY !== 0
    || visual?.clientWidth !== v.width || visual?.clientHeight !== v.height || visual?.pageX !== 0 || visual?.pageY !== 0
    || visual?.offsetX !== 0 || visual?.offsetY !== 0 || visual?.scale !== 1)
    throw Error("team_runtime_electron_viewport_frame_mismatch", { cause: { viewport: v, source: size, layout, visual } });
  return { x: 0, y: 0, width, height };
}
const READ_METHODS = new Set(["Page.enable", "DOM.enable", "CSS.enable", "Runtime.enable", "Inspector.enable", "Network.enable",
  "Page.getFrameTree", "DOMSnapshot.captureSnapshot", "DOM.getDocument", "DOM.pushNodesByBackendIdsToFrontend", "DOM.querySelector", "DOM.querySelectorAll", "DOM.describeNode", "CSS.getPlatformFontsForNode"]);
const CAPTURE_STYLES = new Set(["color", "background-color", "display", "visibility", "font-family", "font-size", "font-weight", "line-height", "opacity", "overflow-x", "overflow-y", "clip", "clip-path", "transform", "position", "z-index", "white-space", "text-overflow"]);

export class TeamRuntimeElectronTarget {
  readonly profile = "internal-electron-capture/v1";
  readonly partition: string;
  private window!: BrowserWindow;
  private session!: Session;
  private contents!: WebContents;
  private targetID = "";
  private contextID = "";
  private sessionID = "";
  private frameID = "";
  private navigated = false;
  private fetchEnabled = false;
  private debuggerDetached = true;
  private closing?: Promise<{ webContentsDestroyed: true; debuggerDetached: true; sessionCleared: true }>;
  private terminal?: Error;
  private waiting = new Set<(error: Error) => void>();
  private timer?: ReturnType<typeof setTimeout>;
  private requests = new Map<string, TeamElectronCaptureInput["resources"][number]>();
  private routes: Map<string, TeamElectronCaptureInput["resources"][number]>;
  private commandCount = 0;
  private supplied = 0;
  private nodes = new Set<number>();
  private backendNodes = new Set<number>();
  private eventCount = 0;
  private captureObservation: unknown;
  private input: TeamElectronCaptureInput;
  private abort = () => this.stop(Error("team_runtime_electron_canceled"));
  private constructor(input: TeamElectronCaptureInput) {
    const v = input.viewport;
    if (input.purpose !== "internal-electron-capture/v1" || !SHA.test(input.operationKey)
      || !Number.isSafeInteger(input.deadline) || input.deadline <= Date.now() || input.deadline > Date.now() + 120000
      || ![v.width, v.height, v.dpr].every(Number.isSafeInteger) || v.width < 1 || v.height < 1 || v.width > 4096 || v.height > 4096
      || v.dpr < 1 || v.dpr > 3 || v.width * v.dpr > 8192 || v.height * v.dpr > 8192 || v.width * v.height * v.dpr * v.dpr > 16777216
      || !/^[A-Za-z0-9_.:-]{1,64}$/.test(input.environment.locale) || !/^[A-Za-z0-9_./:+-]{1,128}$/.test(input.environment.timezone)
      || !["light", "dark"].includes(input.environment.colorScheme) || input.resources.length < 1 || input.resources.length > 128) fail("input");
    this.input = { ...input, viewport: { ...v }, environment: { ...input.environment }, resources: input.resources.map(r => ({ ...r })) };
    this.routes = new Map(); let total = 0;
    for (const r of this.input.resources) {
      if (!route(r.path) || this.routes.has(ORIGIN + r.path) || !SHA.test(r.sha256) || !Number.isSafeInteger(r.size) || r.size < 1 || r.size > 16777216
        || !["text/html", "text/css", "text/javascript", "application/javascript", "application/json", "image/png", "image/jpeg", "image/webp", "font/woff2", "font/woff", "font/ttf", "font/otf"].includes(r.mime)) fail("resource");
      total += r.size; if (total > 134217728) fail("resource_budget"); this.routes.set(ORIGIN + r.path, r);
    }
    if (this.routes.get(ORIGIN + input.entryPath)?.mime !== "text/html") fail("entry");
    this.partition = "team-internal-capture-" + randomUUID();
  }
  static async open(input: TeamElectronCaptureInput): Promise<TeamRuntimeElectronTarget> {
    const owner = new TeamRuntimeElectronTarget(input);
    try { await owner.initialize(); return owner; }
    catch (error) { await owner.close().catch(() => undefined); throw error; }
  }
  identity() {
    this.check(); return Object.freeze({ profile: this.profile, partition: this.partition, webContentsId: this.contents.id,
      targetId: this.targetID, browserContextId: this.contextID, sessionId: this.sessionID, frameId: this.frameID,
      captureBackend: "electron-offscreen-paint" });
  }
  /** Trusted native diagnostic seam only. This is deliberately absent from
   * v1 model/host wire identity and is never authority without Job/image checks. */
  nativeProcessIdentity() {
    this.check(); const pid = this.contents.getOSProcessId();
    if (!Number.isSafeInteger(pid) || pid < 1) fail("renderer_process_missing");
    return Object.freeze({ pid, webContentsId: this.contents.id, targetId: this.targetID });
  }
  nativeCaptureObservation() { return this.captureObservation; }
  private check() { this.input.signal.throwIfAborted(); if (this.terminal) throw this.terminal;
    if (this.closing || Date.now() >= this.input.deadline || this.contents?.isDestroyed()) fail("closed"); }
  private async wait<T>(operation: () => Promise<T>): Promise<T> {
    this.check(); let rejectWait!: (error: Error) => void;
    const stopped = new Promise<never>((_, reject) => { rejectWait = reject; }); this.waiting.add(rejectWait);
    try { const value = await Promise.race([operation(), stopped]); this.check(); return value; }
    finally { this.waiting.delete(rejectWait); }
  }
  private stop(error: Error) {
    if (this.terminal || this.closing) return;
    this.terminal = error; try { this.input.onFailure(error); } finally { void this.close().catch(() => undefined); }
  }
  private async initialize() {
    this.check(); const electron: typeof import("electron") = require("electron");
    this.session = electron.session.fromPartition(this.partition, { cache: false });
    this.session.setPreloads([]);
    for (const p of this.session.getPreloadScripts()) this.session.unregisterPreloadScript(p.id);
    this.session.setPermissionRequestHandler((_w, _p, callback) => callback(false));
    this.session.setPermissionCheckHandler(() => false);
    denyTeamRuntimeDeviceAccess(this.session);
    this.session.on("will-download", event => { event.preventDefault(); this.stop(Error("team_runtime_electron_download")); });
    this.session.webRequest.onBeforeRequest({ urls: ["<all_urls>"] }, (details, callback) => {
      const allowed = details.url === "about:blank" && !this.navigated || this.fetchEnabled && details.method === "GET" && this.routes.has(details.url);
      callback({ cancel: !allowed }); if (!allowed) this.stop(Error("team_runtime_electron_request_unregistered"));
    });
    this.window = new electron.BrowserWindow({ show: false, width: this.input.viewport.width, height: this.input.viewport.height,
      useContentSize: true, focusable: false, skipTaskbar: true, paintWhenInitiallyHidden: true,
      webPreferences: { session: this.session, sandbox: true, contextIsolation: true,
      // CDP controls layout emulation; the OSR compositor has its own DPR.
      offscreen: this.input.viewport.dpr === 1 ? true : { deviceScaleFactor: this.input.viewport.dpr },
      nodeIntegration: false, nodeIntegrationInWorker: false, nodeIntegrationInSubFrames: false, webviewTag: false,
      backgroundThrottling: false, webSecurity: true, allowRunningInsecureContent: false, plugins: false, safeDialogs: true, disableDialogs: true } });
    this.contents = this.window.webContents;
    this.contents.setZoomFactor(1);
    this.contents.setWindowOpenHandler(() => { this.stop(Error("team_runtime_electron_popup")); return { action: "deny" }; });
    this.contents.on("will-attach-webview", event => { event.preventDefault(); this.stop(Error("team_runtime_electron_webview")); });
    const rejectNavigation = (event: Electron.Event) => {
      event.preventDefault(); this.stop(Error("team_runtime_electron_navigation"));
    };
    this.contents.on("will-navigate", rejectNavigation);
    this.contents.on("will-frame-navigate", rejectNavigation);
    this.contents.on("will-redirect", rejectNavigation);
    this.contents.on("render-process-gone", () => this.stop(Error("team_runtime_electron_renderer_gone")));
    this.input.signal.addEventListener("abort", this.abort, { once: true });
    this.timer = setTimeout(() => this.stop(Error("team_runtime_electron_deadline")), Math.max(1, this.input.deadline - Date.now()));
    await this.wait(() => this.contents.loadURL("about:blank"));
    this.contents.debugger.attach("1.3");
    this.debuggerDetached = false;
    this.contents.debugger.on("detach", () => { this.debuggerDetached = true; if (!this.closing) this.stop(Error("team_runtime_electron_debugger_detached")); });
    const info = await this.wait(() => this.contents.debugger.sendCommand("Target.getTargetInfo"));
    if (info.targetInfo?.type !== "page" || info.targetInfo.url !== "about:blank" || !info.targetInfo.targetId || !info.targetInfo.browserContextId) fail("target_identity");
    this.targetID = info.targetInfo.targetId; this.contextID = info.targetInfo.browserContextId;
    const attached = await this.wait(() => this.contents.debugger.sendCommand("Target.attachToTarget", { targetId: this.targetID, flatten: true }));
    if (typeof attached.sessionId !== "string" || !attached.sessionId) fail("session_identity");
    this.sessionID = attached.sessionId;
    this.contents.debugger.on("message", (_event, method, params, sessionId) => {
      if (this.closing) return;
      try {
        if (sessionId !== this.sessionID) fail("event_session");
        if (++this.eventCount > 8192 || Buffer.byteLength(JSON.stringify(params)) > 8 * 1024 * 1024) fail("event_budget");
        if (method === "DOM.documentUpdated") { this.nodes.clear(); this.backendNodes.clear(); }
        if (method === "Fetch.requestPaused") {
          const resource = this.routes.get(params.request?.url);
          if (!resource || params.frameId !== this.frameID || params.request.method !== "GET" || params.request.hasPostData
            || typeof params.requestId !== "string" || this.requests.has(params.requestId) || this.requests.size >= 512) fail("request");
          if (Object.keys(params.request.headers ?? {}).some(key => /^(authorization|proxy-authorization|cookie|range)$/i.test(key))) fail("credentials");
          this.requests.set(params.requestId, resource);
        }
        if (method.startsWith("Target.") || method.startsWith("ServiceWorker.") || method.startsWith("Network.webSocket")
          || method.startsWith("Network.webTransport") || ["Page.frameAttached", "Page.windowOpen", "Fetch.authRequired"].includes(method)) {
          // Keep a bounded protocol cause, without page text or URLs.
          throw Error("team_runtime_electron_unsupported_activity", { cause: { method, sessionId,
            frameId: method === "Page.frameAttached" ? params.frameId : null,
            parentFrameId: method === "Page.frameAttached" ? params.parentFrameId : null,
            targetType: method === "Target.attachedToTarget" ? params.targetInfo?.type : null,
            childTargetId: method === "Target.attachedToTarget" ? params.targetInfo?.targetId : null } });
        }
        this.input.onEvent({ method, params, sessionId });
      } catch (error) { this.stop(error instanceof Error ? error : Error("team_runtime_electron_event")); }
    });
    const tree = await this.wait(() => this.contents.debugger.sendCommand("Page.getFrameTree", {}, this.sessionID));
    if (!tree.frameTree?.frame?.id || tree.frameTree.frame.url !== "about:blank" || tree.frameTree.childFrames?.length) fail("frame_identity");
    this.frameID = tree.frameTree.frame.id;
    await this.wait(() => this.contents.debugger.sendCommand("Target.setAutoAttach",
      { autoAttach: true, waitForDebuggerOnStart: true, flatten: true }, this.sessionID));
  }
  /** Only compiled capture-owner commands. No evaluation, arbitrary target,
   * continueRequest, cookies, file URLs, navigation override or browser flags. */
  async command(method: string, params: Record<string, unknown> = {}): Promise<any> {
    this.check(); if (++this.commandCount > 8192) fail("command_budget");
    if (!params || Object.getPrototypeOf(params) !== Object.prototype || Buffer.byteLength(JSON.stringify(params)) > 24 * 1024 * 1024) fail("command_parameters");
    if (method === "Page.captureScreenshot") {
      if (!same(params, { format: "png", fromSurface: true, captureBeyondViewport: false })) fail("screenshot_parameters");
      // A hidden ordinary view can have no Viz surface. The dedicated offscreen
      // target produces a real fresh frame without showing/activating a window.
      let removePaint = () => {};
      let png: Buffer;
      const observations: unknown[] = []; let events = 0, empty = 0;
      const started = Date.now(), captureDeadline = Math.min(this.input.deadline, started + 4000);
      try { png = await this.wait(() => new Promise<Buffer>((resolve, reject) => {
        const timer = setTimeout(() => reject(Error("team_runtime_electron_paint_deadline", { cause: { events, empty, observations, started, captureDeadline } })), Math.max(1, captureDeadline - Date.now()));
        const paint = (_event: unknown, dirty: Electron.Rectangle, image: Electron.NativeImage) => {
          try {
            events++; const size = image.getSize(), isEmpty = image.isEmpty(), bytes = image.toPNG();
            if (observations.length < 8) observations.push({ size, isEmpty, bytes: bytes.length, dirty, isOffscreen: this.contents.isOffscreen(), isPainting: this.contents.isPainting() });
            if (isEmpty || bytes.length === 0) { empty++; return; }
            resolve(bytes);
          } catch (error) { reject(error); }
        };
        removePaint = () => { clearTimeout(timer); this.contents.off("paint", paint); };
        this.contents.on("paint", paint); this.contents.invalidate();
      })); }
      finally { removePaint(); this.captureObservation = { events, empty, observations, started, captureDeadline, ended: Date.now(), listenerRemoved: true }; }
      // Electron offscreen's documented frame image is the capture source.
      // capturePage itself failed UnknownVizError in the retained real probes.
      const v = this.input.viewport;
      if (png.length < 24 || png.length > 67108864) fail("screenshot_bytes_" + png.length);
      if (png.readUInt32BE(16) !== v.width * v.dpr || png.readUInt32BE(20) !== v.height * v.dpr) {
        const metrics = await this.wait(() => this.contents.debugger.sendCommand("Page.getLayoutMetrics", {}, this.sessionID));
        const source = { width: png.readUInt32BE(16), height: png.readUInt32BE(20) };
        const region = teamRuntimeViewportRegion(v, source, metrics);
        const electron: typeof import("electron") = require("electron");
        const image = electron.nativeImage.createFromBuffer(png, { scaleFactor: 1 });
        if (!same(image.getSize(), source) || image.isEmpty()) fail("viewport_frame_decode");
        png = image.crop(region).toPNG();
        this.captureObservation = { ...(this.captureObservation as object), viewportRegion: { source, region,
          cssLayoutViewport: metrics.cssLayoutViewport, cssVisualViewport: metrics.cssVisualViewport, rescaled: false } };
      }
      if (png.readUInt32BE(16) !== v.width * v.dpr || png.readUInt32BE(20) !== v.height * v.dpr)
        fail("screenshot_dimensions_" + png.readUInt32BE(16) + "x" + png.readUInt32BE(20) + "_expected_" + v.width * v.dpr + "x" + v.height * v.dpr);
      return { data: png.toString("base64") };
    }
    const v = this.input.viewport, e = this.input.environment;
    const fixed: Record<string, unknown> = {
      "Target.setAutoAttach": { autoAttach: true, waitForDebuggerOnStart: true, flatten: true },
      "Page.setInterceptFileChooserDialog": { enabled: true }, "Page.setLifecycleEventsEnabled": { enabled: true },
      "Emulation.setDeviceMetricsOverride": { width: v.width, height: v.height, deviceScaleFactor: v.dpr, mobile: false },
      "Emulation.setLocaleOverride": { locale: e.locale }, "Emulation.setTimezoneOverride": { timezoneId: e.timezone },
      "Emulation.setEmulatedMedia": { media: "screen", features: [{ name: "prefers-color-scheme", value: e.colorScheme }] },
      "Network.setCacheDisabled": { cacheDisabled: true }, "Network.setBypassServiceWorker": { bypass: true },
      "Fetch.enable": { patterns: [{ urlPattern: "*", requestStage: "Request" }], handleAuthRequests: true },
    };
    if (Object.hasOwn(fixed, method)) { if (!same(params, fixed[method])) fail("command_parameters"); }
    else if (method === "Page.navigate") {
      if (!this.fetchEnabled || this.navigated || !same(params, { url: ORIGIN + this.input.entryPath })) fail("navigation_parameters");
      this.navigated = true;
    } else if (method === "Fetch.fulfillRequest") {
      const resource = this.requests.get(String(params.requestId));
      if (!resource || Object.keys(params).sort().join(",") !== "body,requestId,responseCode,responseHeaders" || params.responseCode !== 200
        || typeof params.body !== "string" || params.body.length > Math.ceil(resource.size / 3) * 4
        || !same(params.responseHeaders, [{ name: "Content-Type", value: resource.mime }, { name: "Cache-Control", value: "no-store" }])) fail("fulfillment");
      const body = Buffer.from(params.body, "base64");
      if (body.toString("base64") !== params.body || body.length !== resource.size || digest(body) !== resource.sha256) fail("resource_changed");
      this.supplied += body.length; if (this.supplied > 268435456) fail("response_budget"); this.requests.delete(String(params.requestId));
    } else if (!READ_METHODS.has(method)) fail("command_forbidden");
    else if (method === "DOMSnapshot.captureSnapshot") {
      if (Object.keys(params).sort().join(",") !== "computedStyles,includeDOMRects,includePaintOrder" || params.includeDOMRects !== true || params.includePaintOrder !== true
        || !Array.isArray(params.computedStyles) || params.computedStyles.length > CAPTURE_STYLES.size
        || new Set(params.computedStyles).size !== params.computedStyles.length || params.computedStyles.some(style => !CAPTURE_STYLES.has(style))) fail("read_parameters");
    } else if (method === "DOM.getDocument") {
      if (!same(params, {}) && !same(params, { depth: 0 })) fail("read_parameters");
    } else if (method === "DOM.pushNodesByBackendIdsToFrontend") {
      if (Object.keys(params).join(",") !== "backendNodeIds" || !Array.isArray(params.backendNodeIds)
        || params.backendNodeIds.length < 1 || params.backendNodeIds.length > 20000
        || new Set(params.backendNodeIds).size !== params.backendNodeIds.length
        || params.backendNodeIds.some(id => !Number.isSafeInteger(id) || !this.backendNodes.has(id))) fail("read_parameters");
    } else if (["DOM.querySelector", "DOM.querySelectorAll", "DOM.describeNode", "CSS.getPlatformFontsForNode"].includes(method)) {
      const selector = method === "DOM.querySelector" || method === "DOM.querySelectorAll";
      if (!Number.isSafeInteger(params.nodeId) || !this.nodes.has(params.nodeId as number)
        || Object.keys(params).sort().join(",") !== (selector ? "nodeId,selector" : "nodeId")
        || selector && (typeof params.selector !== "string" || params.selector.length < 1 || params.selector.length > 256 || /[\x00-\x1f]/.test(params.selector))) fail("read_parameters");
    } else if (!same(params, {})) fail("read_parameters");
    const result = await this.wait(() => this.contents.debugger.sendCommand(method, params, this.sessionID));
    if (method === "Fetch.enable") this.fetchEnabled = true;
    if (Buffer.byteLength(JSON.stringify(result)) > 4 * 1024 * 1024) fail("result_budget");
    if (method === "DOMSnapshot.captureSnapshot") {
      const ids = result.documents?.length === 1 ? result.documents[0]?.nodes?.backendNodeId : undefined;
      if (!Array.isArray(ids) || ids.length < 1 || ids.length > 20000 || new Set(ids).size !== ids.length
        || ids.some(id => !Number.isSafeInteger(id) || id < 1)) fail("node_identity");
      this.backendNodes = new Set(ids);
    }
    if (method === "DOM.pushNodesByBackendIdsToFrontend") {
      if (!Array.isArray(result.nodeIds) || result.nodeIds.length !== (params.backendNodeIds as number[]).length
        || new Set(result.nodeIds).size !== result.nodeIds.length
        || result.nodeIds.some((id: unknown) => !Number.isSafeInteger(id) || (id as number) < 1)
        || new Set([...this.nodes, ...result.nodeIds]).size > 20000) fail("node_identity");
      for (const id of result.nodeIds) this.nodes.add(id);
    }
    if (method === "DOM.getDocument") {
      const visit = (node: any) => { if (!node || !Number.isSafeInteger(node.nodeId) || this.nodes.size >= 20000) fail("node_identity");
        this.nodes.add(node.nodeId); for (const child of node.children ?? []) visit(child); };
      visit(result.root);
    }
    if (method === "DOM.querySelector" && result.nodeId) this.nodes.add(result.nodeId);
    if (method === "DOM.querySelectorAll") for (const id of result.nodeIds ?? []) { if (!Number.isSafeInteger(id) || this.nodes.size >= 20000) fail("node_identity"); this.nodes.add(id); }
    return result;
  }
  close(): Promise<{ webContentsDestroyed: true; debuggerDetached: true; sessionCleared: true }> {
    if (this.closing) return this.closing;
    clearTimeout(this.timer); this.input.signal.removeEventListener("abort", this.abort);
    for (const reject of this.waiting) reject(this.terminal ?? Error("team_runtime_electron_closed"));
    this.waiting.clear();
    // Schedule after assigning closing: synchronous detach/destruction must not
    // reenter close through lifecycle listeners.
    this.closing = Promise.resolve().then(async () => {
      if (this.contents && !this.contents.isDestroyed()) {
        // Destroy before detaching: releasing Fetch while a live page remains
        // could allow paused requests to resume. Closing owns this target only.
        this.contents.close({ waitForBeforeUnload: false });
        if (!this.contents.isDestroyed()) await new Promise<void>((resolve, reject) => {
          const timer = setTimeout(() => reject(Error("team_runtime_electron_close_unknown")), 2000);
          this.contents.once("destroyed", () => { clearTimeout(timer); resolve(); });
        });
      }
      if (this.contents && !this.contents.isDestroyed()) fail("close_unknown");
      if (!this.debuggerDetached) fail("detach_unknown");
      if (this.window && !this.window.isDestroyed()) this.window.destroy();
      if (this.window && !this.window.isDestroyed()) fail("window_close_unknown");
      if (this.session) {
        let timer: ReturnType<typeof setTimeout> | undefined;
        try { await Promise.race([(async () => { await this.session.closeAllConnections(); await this.session.clearStorageData(); })(),
          new Promise<never>((_, reject) => { timer = setTimeout(() => reject(Error("team_runtime_electron_session_close_unknown")), 2000); })]); }
        finally { clearTimeout(timer); }
      }
      this.requests.clear(); return { webContentsDestroyed: true as const, debuggerDetached: true as const, sessionCleared: true as const };
    });
    return this.closing;
  }
}
