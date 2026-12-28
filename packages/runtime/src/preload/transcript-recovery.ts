/** Local renderer recovery only: never calls thread/resume, turn/start or a model endpoint. */
export function createTranscriptRecoveryController(deps: {
  read(): string;
  subscribe(listener: () => void): () => void;
  mount(): (() => void) | void;
  report(event: string, detail: Record<string, unknown>): void;
  now?: () => number;
  schedule?: (callback: () => void, delay: number) => unknown;
  cancel?: (handle: unknown) => void;
}) {
  const now = deps.now ?? Date.now;
  const schedule = deps.schedule ?? ((f, ms) => setTimeout(f, ms));
  const cancel = deps.cancel ?? (h => clearTimeout(h as ReturnType<typeof setTimeout>));
  let stopped = false, mounting = false, timer: unknown = null;
  let disposeMount: (() => void) | undefined;
  let attempts: number[] = [], last = "", exhausted = false;
  function report(event: string, detail: Record<string, unknown> = {}) {
    try { deps.report(event, detail); } catch { /* Diagnostics cannot stop display recovery. */ }
  }
  function check() {
    if (stopped || mounting) return;
    const state = deps.read();
    if (state !== last) { last = state; report("state", { state }); }
    if (state !== "error") return;
    if (timer !== null || exhausted) return;
    attempts = attempts.filter(t => now() - t < 60_000);
    if (attempts.length >= 3) { exhausted = true; report("exhausted", { attempts: attempts.length }); return; }
    timer = schedule(() => { timer = null; if (deps.read() === "error") recover(); }, 250 * 2 ** attempts.length);
  }
  function recover() {
    if (stopped || mounting) return;
    attempts.push(now()); mounting = true;
    report("recovering", { attempt: attempts.length });
    try {
      disposeMount?.(); disposeMount = undefined;
      // Remount only the native transcript atom. Its reset provides a complete,
      // authoritative local snapshot and its original listener handles future deltas.
      disposeMount = deps.mount() || undefined;
    } catch (error) {
      report("mount-failed", { name: error instanceof Error ? error.name : "Error" });
    } finally { mounting = false; }
    check();
  }
  const unsubscribe = deps.subscribe(check);
  check();
  return {
    retry() {
      if (stopped) return;
      if (timer !== null) { cancel(timer); timer = null; }
      exhausted = false; attempts = []; recover();
    },
    stop() {
      if (stopped) return;
      stopped = true;
      if (timer !== null) cancel(timer);
      unsubscribe(); disposeMount?.(); disposeMount = undefined;
    },
  };
}

/** Serialized into the page's main world; all dependencies are passed explicitly. */
export async function installTranscriptRecoveryPage(createController: typeof createTranscriptRecoveryController, loadModule?: () => Promise<any>) {
  const global = window as any;
  const identity = "codexpp.transcript-recovery.v1";
  if (global[identity]) return { status: "already-installed" };
  // Reviewed 26.911.61220 renderer contract. Unknown versions keep native behavior.
  if (!Array.from(document.scripts).some(s => s.src.endsWith("/assets/index-3a69263d0918.js"))) return { status: "unsupported-document" };
  const moduleUrl = "app://-/assets/app-initial-9aa16c63159e.js";
  const native = await (loadModule ? loadModule() : import(moduleUrl));
  let active: any, timer: ReturnType<typeof setTimeout> | undefined, stopped = false;
  let absentSince = 0;
  const events: Record<string, unknown>[] = [];
  function report(event: string, detail: Record<string, unknown>) {
    const data = { event, ...detail, at: new Date().toISOString() };
    events.push(data); if (events.length > 40) events.shift();
    console.warn("[codexpp transcript-recovery]", JSON.stringify(data));
  }
  function current() {
    // Rolldown exports this selector before its lazy initializer runs. On a
    // cold launch the home page has no transcript yet; wait for route mounting.
    if (typeof native.ctt?.resolve !== "function") return null;
    const el = document.querySelector(".thread-scroll-container") as any;
    let fiber = el?.[Object.keys(el).find(k => k.startsWith("__reactFiber")) ?? ""];
    while (fiber && fiber.type?.name !== "AM") fiber = fiber.return;
    const id = fiber?.memoizedProps?.conversationId, host = fiber?.memoizedProps?.hostId;
    if (typeof id !== "string" || host !== "local") return null;
    const nodes = [fiber.child]; let visited = 0;
    while (nodes.length && visited++ < 2000) {
      const node = nodes.pop(); if (!node) continue;
      if (node.type?.name === "bM") {
        const scope = node.memoizedState?.memoizedState?.current;
        if (scope?.node && scope?.chain) {
          const binding = native.ctt.resolve(scope.node, scope.chain, { hostId: host, threadId: id });
          if (binding?.atom?.onMount && binding?.store?.set && binding?.subscribe) return { id, binding, el };
        }
        return null;
      }
      if (node.sibling) nodes.push(node.sibling);
      if (node.child) nodes.push(node.child);
    }
    return null;
  }
  function removeNotice() { document.getElementById("codexpp-transcript-recovery-notice")?.remove(); }
  function notice(exhausted: boolean) {
    let panel = document.getElementById("codexpp-transcript-recovery-notice");
    if (!panel) {
      panel = document.createElement("div"); panel.id = "codexpp-transcript-recovery-notice";
      panel.className = "mx-auto my-3 rounded-xl border border-token-border p-3 text-sm text-token-text-secondary";
      panel.setAttribute("role", "status");
      active?.el?.prepend(panel);
    }
    panel.replaceChildren(document.createTextNode(exhausted ? "会话显示暂时中断。" : "正在恢复会话消息…"));
    if (exhausted) {
      const button = document.createElement("button"); button.type = "button";
      button.className = "ml-2 underline"; button.textContent = "重新加载消息";
      button.onclick = () => active?.controller.retry(); panel.append(button);
    }
  }
  function scan() {
    if (stopped) return;
    const next: any = current();
    if (!next) {
      absentSince ||= Date.now();
      if (active && Date.now() - absentSince < 1000) { timer = setTimeout(scan, 1000); return; }
      active?.controller.stop(); active = undefined; removeNotice(); return;
    }
    absentSince = 0;
    if (active?.id === next.id && active?.binding.atom === next.binding.atom) return;
    active?.controller.stop(); removeNotice();
    active = next;
    const binding = next.binding;
    next.controller = createController({
      read: () => binding.get(), subscribe: (fn: () => void) => binding.subscribe(fn),
      mount: () => binding.atom.onMount((value: unknown) => binding.store.set(binding.atom, value)),
      report: (event, detail) => {
        report(event, { threadId: next.id, ...detail });
        if (detail.state === "ready" || detail.state === "cached") removeNotice();
        if (event === "recovering" || detail.state === "error") notice(false);
        if (event === "exhausted") notice(true);
      },
    });
  }
  function onError(event: ErrorEvent) {
    if (!active || active.binding.get() !== "error") return;
    // No message bodies, arguments or arbitrary error text in diagnostics.
    const message = String(event.error?.message ?? "");
    const known = ["Transcript text update has no item", "Transcript text update is out of order", "Timeline update has no snapshot", "Timeline update has an invalid position", "Realtime text update has no transcript item"];
    report("exception", { threadId: active.id, name: event.error?.name ?? "Error",
      reason: known.find(x => message === x) ?? "unclassified-renderer-exception",
      frames: String(event.error?.stack ?? "").split("\n").slice(1, 7).filter(x => x.includes("app://-/assets/")).map(x => x.trim()) });
  }
  const observer = new MutationObserver(() => { if (timer) clearTimeout(timer); timer = setTimeout(scan, 200); });
  observer.observe(document.getElementById("root") ?? document.body, { childList: true, subtree: true });
  function stop() { stopped = true; if (timer) clearTimeout(timer); observer.disconnect(); active?.controller.stop(); removeNotice(); window.removeEventListener("error", onError); window.removeEventListener("pagehide", stop); delete global[identity]; }
  global[identity] = { stop, events, retry: () => active?.controller.retry() };
  window.addEventListener("error", onError); window.addEventListener("pagehide", stop, { once: true });
  const temporary = global[Symbol.for("codexpp.transcript.live-recovery.20261117")];
  if (temporary) temporary.dispose();
  scan();
  // Transfer the one-time recovery subscription to the managed lifecycle.
  if (temporary) active?.controller.retry();
  return { status: "installed" };
}

export function transcriptRecoveryScript(): string {
  return `(${installTranscriptRecoveryPage.toString()})(${createTranscriptRecoveryController.toString()})`;
}
