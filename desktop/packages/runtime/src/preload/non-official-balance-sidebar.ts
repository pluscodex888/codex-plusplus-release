import { ipcRenderer } from "electron";
import { formatAiOpenToolPoints } from "../aiopentool-wallet-points";
import { isCurrentProfileMenu, enhancedSettingsBinding } from "./enhanced-settings-layout";
import {
  accountPopoverMaximumWidth,
  selectNonOfficialBalanceSidebarLayout,
  type NonOfficialBalanceSidebarLayout,
} from "./non-official-balance-sidebar-layout";

const ROOT_ATTR = "data-codexpp-non-official-balance-sidebar";
const MENU_HOST_ATTR = "data-codexpp-non-official-balance-menu-host";
const STYLE_ID = "codexpp-non-official-balance-sidebar-style";
const QUOTA_UPDATED_CHANNEL = "codexpp:aiopentool-benefit-relay-quota-updated";
const MOBILE_DOWNLOADS_CHANNEL = "codexpp:get-mobile-download-resources-v1";
const OPEN_MOBILE_DOWNLOAD_CHANNEL = "codexpp:open-mobile-download-url-v1";
const DOWNLOAD_MOBILE_INSTALLER_CHANNEL = "codexpp:download-mobile-installer-v1";
const MOBILE_DOWNLOAD_PROGRESS_CHANNEL = "codexpp:mobile-download-progress-v1";
const OPEN_MOBILE_DOWNLOAD_DIRECTORY_CHANNEL = "codexpp:open-mobile-download-directory-v1";
const SETTINGS_ACTION_PATTERN = /(?:设置|Settings)/i;
const ACCOUNT_MENU_COMPANION_PATTERN = /(?:退出登录|退出|Log\s*out|Sign\s*out|显示宠物)/i;

let started = false;
let observer: MutationObserver | null = null;
let refreshTimer: number | null = null;
let statusCheckedAt = 0;
let statusInFlight = false;
let fingerprintId = "";
let enabled = false;
let layout: NonOfficialBalanceSidebarLayout | null = null;
let latestQuota: Record<string, unknown> | null = null;
let mobileDownloadDialogCleanup: (() => void) | null = null;

export function startNonOfficialBalanceSidebarInjector(): void {
  if (started) return;
  started = true;
  ensureStyle();
  ipcRenderer.on(QUOTA_UPDATED_CHANNEL, onQuotaUpdated);
  void loadIdentityAndAuthorization();
  // Account popovers are transient, but scanning every actionable element on
  // each React commit competes with the renderer during scroll and streaming.
  // A short coalescing window is imperceptible when opening the menu and keeps
  // unrelated DOM churn off the hot path.
  observer = new MutationObserver(() => scheduleRefresh(240));
  observer.observe(document.documentElement, { childList: true, subtree: true });
  window.addEventListener("resize", scheduleResizeRefresh);
}

function scheduleResizeRefresh(): void {
  scheduleRefresh(50);
}

async function loadIdentityAndAuthorization(): Promise<void> {
  try {
    const identity = await ipcRenderer.invoke("codexpp:official-client-fingerprint-id");
    fingerprintId = typeof identity === "string" ? identity : "";
    layout = selectNonOfficialBalanceSidebarLayout(fingerprintId);
    // The AiOpenTool wallet belongs to the signed-in enhanced client account,
    // not to the currently selected Codex login route. Keep one stable account
    // menu component while switching between official and non-official login.
    // Quota retrieval determines the displayed value; it must not change the
    // click action into a Settings-page navigation.
    enabled = layout !== null;
    if (enabled) await refreshQuota(true);
    else latestQuota = null;
    scheduleRefresh(0);
  } catch {
    enabled = false;
    latestQuota = null;
    scheduleRefresh(0);
  }
}

function onQuotaUpdated(_event: unknown, value: unknown): void {
  const status = record(value);
  if (!status || status.loggedIn !== true) return;
  latestQuota = status;
  statusCheckedAt = Date.now();
  scheduleRefresh(0);
}

function scheduleRefresh(delayMs: number): void {
  if (refreshTimer !== null) return;
  refreshTimer = window.setTimeout(() => {
    refreshTimer = null;
    renderBalanceSidebar();
  }, delayMs);
}

async function refreshQuota(force = false): Promise<void> {
  if (!enabled || statusInFlight) return;
  if (!force && Date.now() - statusCheckedAt < 30_000) return;
  statusInFlight = true;
  try {
    const status = record(await ipcRenderer.invoke(
      "codexpp:get-aiopentool-benefit-relay-quota",
      { force },
    ));
    if (status?.loggedIn === true) latestQuota = status;
    statusCheckedAt = Date.now();
  } catch {
    // A transient quota/backend failure must not permanently disable the
    // authorized balance UI during its first render. Keep the component
    // mounted with an explicit unavailable state; later refreshes can replace
    // it with the authoritative wallet snapshot.
    latestQuota ??= { ok: false, loggedIn: true, wallet: null };
    statusCheckedAt = Date.now();
  } finally {
    statusInFlight = false;
  }
}

function renderBalanceSidebar(): void {
  // Only render inside the opened account popover. A permanent fallback in the
  // main sidebar duplicates the official-style account entry and stays visible
  // even when the account menu is closed.
  const slot = findAccountPopupMenuSlot();
  const existing = document.querySelector<HTMLElement>(`[${ROOT_ATTR}]`);
  if (!slot) {
    existing?.remove();
    return;
  }
  mountBalanceSidebar(slot, existing);
}

function mountBalanceSidebar(
  slot: BalanceSidebarSlot,
  existing: HTMLElement | null,
): void {
  if (
    existing
    && existing.parentElement === slot.parent
    && existing.nextElementSibling === slot.before
    && existing.dataset.codexppBalanceEnabled === String(enabled)
  ) {
    markAccountMenuHost(slot.menu);
    prepareBalanceSidebar(existing, slot.kind, slot.reference);
    if (enabled) {
      updateBalanceText(existing, latestQuota);
      void refreshQuota(false);
    }
    return;
  }
  existing?.remove();
  const root = createBalanceSidebar(latestQuota, enabled);
  root.dataset.codexppOfficialFingerprintId = fingerprintId;
  slot.parent.insertBefore(root, slot.before);
  markAccountMenuHost(slot.menu);
  prepareBalanceSidebar(root, slot.kind, slot.reference);
  if (enabled) void refreshQuota(false);
}

function markAccountMenuHost(menu: HTMLElement | null): void {
  document.querySelectorAll<HTMLElement>(`[${MENU_HOST_ATTR}]`).forEach((element) => {
    if (element !== menu) element.removeAttribute(MENU_HOST_ATTR);
  });
  menu?.setAttribute(MENU_HOST_ATTR, "v1");
}

function prepareBalanceSidebar(
  root: HTMLElement,
  placement: BalanceSidebarPlacement,
  reference: HTMLElement,
): void {
  root.dataset.codexppBalanceSidebarLayout = layout ?? "unknown";
  root.dataset.codexppBalanceSidebarPlacement = placement;
  root.style.removeProperty("position");
  root.style.removeProperty("left");
  root.style.removeProperty("bottom");
  root.style.removeProperty("z-index");
  const referenceStyle = window.getComputedStyle(reference);
  root.style.fontSize = referenceStyle.fontSize;
  root.style.lineHeight = referenceStyle.lineHeight;
}

function createBalanceSidebar(
  status: Record<string, unknown> | null,
  includeBalance: boolean,
): HTMLElement {
  const root = document.createElement("section");
  root.setAttribute(ROOT_ATTR, "v1");
  root.dataset.codexppBalanceEnabled = String(includeBalance);
  root.setAttribute("data-codexpp-recommendation-kind", "balance-details");
  if (includeBalance) {
    const toggle = document.createElement("button");
    toggle.type = "button";
    toggle.className = "codexpp-non-official-balance-toggle";
    toggle.setAttribute("aria-expanded", "false");
    toggle.innerHTML = `
      <span class="codexpp-non-official-balance-label">
        <svg aria-hidden="true" viewBox="0 0 24 24" fill="none">
          <path d="M12 3.75a8.25 8.25 0 1 0 0 16.5 8.25 8.25 0 0 0 0-16.5Z" />
          <path d="M8.75 12h6.5M12 8.75V12l2.25 1.5" />
        </svg>
        <span>剩余用量</span>
      </span>
      <span aria-hidden="true">›</span>
    `;
    stopMenuPropagation(toggle);
    const detail = document.createElement("div");
    detail.className = "codexpp-non-official-balance-detail";
    detail.hidden = true;
    const amount = document.createElement("div");
    amount.setAttribute("data-codexpp-non-official-balance-amount", "true");
    const learnMore = document.createElement("button");
    learnMore.type = "button";
    learnMore.className = "codexpp-non-official-balance-learn-more";
    learnMore.textContent = "充值";
    learnMore.addEventListener("click", (event) => {
      event.preventDefault();
      event.stopPropagation();
      learnMore.disabled = true;
      void ipcRenderer.invoke("codexpp:open-aiopentool-benefit-relay-details")
        .finally(() => { learnMore.disabled = false; });
    });
    toggle.addEventListener("click", (event) => {
      event.preventDefault();
      event.stopPropagation();
      const expanded = toggle.getAttribute("aria-expanded") !== "true";
      toggle.setAttribute("aria-expanded", expanded ? "true" : "false");
      detail.hidden = !expanded;
      if (expanded) void refreshQuota(true).then(() => {
        if (root.isConnected) updateBalanceText(root, latestQuota);
      });
    });
    detail.append(amount, learnMore);
    root.append(toggle, detail);
    updateBalanceText(root, status);
  }
  const mobileDownloads = document.createElement("button");
  mobileDownloads.type = "button";
  mobileDownloads.className = "codexpp-non-official-balance-toggle";
  mobileDownloads.setAttribute("data-codexpp-mobile-downloads-entry", "v1");
  mobileDownloads.innerHTML = `
    <span class="codexpp-non-official-balance-label">
      <svg aria-hidden="true" viewBox="0 0 24 24" fill="none">
        <rect x="7.25" y="3.25" width="9.5" height="17.5" rx="2" />
        <path d="M10 17.5h4" />
      </svg>
      <span>移动端下载</span>
    </span>
    <span aria-hidden="true">›</span>
  `;
  stopMenuPropagation(mobileDownloads);
  mobileDownloads.addEventListener("click", (event) => {
    event.preventDefault();
    event.stopPropagation();
    openMobileDownloadsDialog();
  });
  root.append(mobileDownloads);
  return root;
}

function stopMenuPropagation(element: HTMLElement): void {
  for (const eventName of ["pointerdown", "mousedown"] as const) {
    element.addEventListener(eventName, event => event.stopPropagation());
  }
}

function openMobileDownloadsDialog(): void {
  mobileDownloadDialogCleanup?.();
  mobileDownloadDialogCleanup = null;
  const overlay = document.createElement("div");
  overlay.setAttribute("data-codexpp-mobile-downloads-dialog", "v1");
  overlay.innerHTML = `
    <section class="codexpp-mobile-downloads-panel" role="dialog" aria-modal="true" aria-label="移动端下载">
      <header><div><strong>移动端下载</strong><span>下载地址和版本由问答站实时提供</span></div><button type="button" data-close aria-label="关闭">×</button></header>
      <main data-content><div class="codexpp-mobile-downloads-loading">正在获取最新下载信息…</div></main>
    </section>`;
  const onProgress = (_event: unknown, value: unknown) => renderMobileDownloadProgress(overlay, value);
  const close = () => {
    ipcRenderer.removeListener(MOBILE_DOWNLOAD_PROGRESS_CHANNEL, onProgress);
    overlay.remove();
    if (mobileDownloadDialogCleanup === close) mobileDownloadDialogCleanup = null;
  };
  mobileDownloadDialogCleanup = close;
  overlay.addEventListener("click", event => { if (event.target === overlay) close(); });
  overlay.querySelector<HTMLElement>("[data-close]")?.addEventListener("click", close);
  document.body.appendChild(overlay);
  ipcRenderer.on(MOBILE_DOWNLOAD_PROGRESS_CHANNEL, onProgress);
  void ipcRenderer.invoke(MOBILE_DOWNLOADS_CHANNEL, { force: false })
    .then((raw) => renderMobileDownloadsDialog(overlay, raw))
    .catch((error) => renderMobileDownloadsError(overlay, error));
}

function renderMobileDownloadsDialog(overlay: HTMLElement, raw: unknown): void {
  const content = overlay.querySelector<HTMLElement>("[data-content]");
  if (!content) return;
  const response = record(raw);
  const items = Array.isArray(response?.items) ? response.items.map(record).filter(Boolean) : [];
  const android = items.find(item => item?.platform === "android") ?? null;
  const ios = items.find(item => item?.platform === "ios") ?? null;
  content.replaceChildren();
  content.append(createMobileDownloadCard("Android", android, false, overlay));
  content.append(createMobileDownloadCard("iOS / TestFlight", ios, true));
  if (response?.ok !== true && response?.error) {
    const warning = document.createElement("p");
    warning.className = "codexpp-mobile-downloads-warning";
    warning.textContent = `最新信息获取失败：${String(response.error)}`;
    content.append(warning);
  }
}

function createMobileDownloadCard(
  title: string,
  item: Record<string, any> | null,
  testFlight: boolean,
  overlay?: HTMLElement,
): HTMLElement {
  const card = document.createElement("article");
  card.className = "codexpp-mobile-download-card";
  if (typeof item?.url === "string") card.dataset.mobileDownloadUrl = item.url;
  const heading = document.createElement("div");
  const name = document.createElement("strong");
  name.textContent = title;
  const version = document.createElement("span");
  version.textContent = `版本 ${item?.version ? String(item.version) : "暂不可用"}`;
  heading.append(name, version);
  const action = document.createElement("button");
  action.type = "button";
  action.disabled = typeof item?.url !== "string";
  action.textContent = testFlight ? "查看 TestFlight 安装引导" : "下载 Android 安装包";
  card.append(heading, action);
  if (testFlight) {
    const guide = document.createElement("div");
    guide.className = "codexpp-testflight-guide";
    guide.hidden = true;
    guide.innerHTML = `
      <p class="codexpp-testflight-guide-intro">首次安装请按下面四步操作：</p>
      <div class="codexpp-testflight-guide-steps">
        <div class="codexpp-testflight-guide-step">
          <span class="codexpp-testflight-guide-illustration" aria-hidden="true">
            <svg viewBox="0 0 72 72"><rect x="17" y="8" width="38" height="56" rx="8"/><path d="M25 25h22M25 34h22M25 43h14"/><circle cx="36" cy="56" r="2"/></svg>
          </span>
          <span><b>1. 安装 TestFlight</b><small>在 iPhone 或 iPad 的 App Store 搜索并安装 TestFlight。</small></span>
        </div>
        <div class="codexpp-testflight-guide-step">
          <span class="codexpp-testflight-guide-illustration" aria-hidden="true">
            <svg viewBox="0 0 72 72"><path d="M17 36h33M41 27l9 9-9 9"/><rect x="9" y="15" width="54" height="42" rx="9"/></svg>
          </span>
          <span><b>2. 打开邀请</b><small>点击下方“打开 TestFlight 邀请”，浏览器会跳转到 Apple 官方页面。</small></span>
        </div>
        <div class="codexpp-testflight-guide-step">
          <span class="codexpp-testflight-guide-illustration" aria-hidden="true">
            <svg viewBox="0 0 72 72"><circle cx="36" cy="36" r="26"/><path d="m24 36 8 8 17-18"/></svg>
          </span>
          <span><b>3. 接受测试</b><small>在邀请页点击“开始测试”，随后在 TestFlight 中点击“接受”。</small></span>
        </div>
        <div class="codexpp-testflight-guide-step">
          <span class="codexpp-testflight-guide-illustration" aria-hidden="true">
            <svg viewBox="0 0 72 72"><path d="M36 10v35M23 32l13 13 13-13"/><path d="M15 51v8h42v-8"/></svg>
          </span>
          <span><b>4. 安装并更新</b><small>点击“安装”。后续新版本也会在 TestFlight 中显示更新。</small></span>
        </div>
      </div>`;
    const openInvite = document.createElement("button");
    openInvite.type = "button";
    openInvite.textContent = "打开 TestFlight 邀请";
    openInvite.disabled = typeof item?.url !== "string";
    openInvite.addEventListener("click", () => openMobileDownloadURL(item?.url));
    guide.append(openInvite);
    action.addEventListener("click", () => {
      guide.hidden = !guide.hidden;
      action.textContent = guide.hidden ? "查看 TestFlight 安装引导" : "收起安装引导";
    });
    card.append(guide);
  } else {
    const progress = document.createElement("div");
    progress.className = "codexpp-mobile-download-progress";
    progress.setAttribute("data-mobile-download-progress", "true");
    progress.innerHTML = `<div class="codexpp-mobile-download-progress-track"><span></span></div><small data-progress-label>未开始下载</small>`;
    card.append(progress);
    action.addEventListener("click", () => {
      if (overlay) void startMobileAndroidDownload(overlay, card, item, action);
    });
  }
  return card;
}

async function startMobileAndroidDownload(
  overlay: HTMLElement,
  card: HTMLElement,
  item: Record<string, any> | null,
  action: HTMLButtonElement,
): Promise<void> {
  const url = item?.url;
  if (typeof url !== "string" || !url) return;
  action.disabled = true;
  action.textContent = "下载中…";
  try {
    const result = await ipcRenderer.invoke(DOWNLOAD_MOBILE_INSTALLER_CHANNEL, {
      url,
      version: typeof item?.version === "string" ? item.version : undefined,
    });
    renderMobileDownloadProgress(overlay, { status: "completed", url });
    card.setAttribute("data-mobile-download-status", "completed");
    action.textContent = "下载完成";
    const directoryButton = document.createElement("button");
    directoryButton.type = "button";
    directoryButton.className = "codexpp-mobile-download-open-directory";
    directoryButton.textContent = "打开下载目录";
    directoryButton.addEventListener("click", () => {
      void ipcRenderer.invoke(OPEN_MOBILE_DOWNLOAD_DIRECTORY_CHANNEL, {
        path: record(result)?.path,
      });
    });
    card.append(directoryButton);
  } catch (error) {
    action.disabled = false;
    action.textContent = "重试下载 Android 安装包";
    const progressLabel = card.querySelector<HTMLElement>("[data-progress-label]");
    if (progressLabel) progressLabel.textContent = `下载失败：${String(error)}`;
  }
}

function renderMobileDownloadProgress(overlay: HTMLElement, value: unknown): void {
  const progress = record(value);
  if (!progress || !overlay.isConnected) return;
  const status = typeof progress.status === "string" ? progress.status : "";
  const url = typeof progress.url === "string" ? progress.url : "";
  overlay.querySelectorAll<HTMLElement>(".codexpp-mobile-download-card").forEach((card) => {
    const label = card.querySelector<HTMLElement>("[data-progress-label]");
    const bar = card.querySelector<HTMLElement>(".codexpp-mobile-download-progress-track span");
    if (!label || !bar || (url && card.dataset.mobileDownloadUrl !== url)) return;
    const percent = Number(progress.percent);
    if (Number.isFinite(percent)) bar.style.width = `${Math.max(0, Math.min(100, percent))}%`;
    if (status === "downloading") label.textContent = Number.isFinite(percent) ? `正在下载 ${Math.floor(percent)}%` : "正在下载…";
    else if (status === "completed") label.textContent = "下载完成";
    else if (status === "failed") label.textContent = `下载失败：${String(progress.error ?? "unknown")}`;
  });
}

function openMobileDownloadURL(value: unknown): void {
  if (typeof value !== "string") return;
  void ipcRenderer.invoke(OPEN_MOBILE_DOWNLOAD_CHANNEL, { url: value });
}

function renderMobileDownloadsError(overlay: HTMLElement, error: unknown): void {
  const content = overlay.querySelector<HTMLElement>("[data-content]");
  if (content) content.textContent = `获取下载信息失败：${String(error)}`;
}

function updateBalanceText(
  root: HTMLElement,
  status: Record<string, unknown> | null,
): void {
  const amount = root.querySelector<HTMLElement>(
    "[data-codexpp-non-official-balance-amount]",
  );
  if (!amount) return;
  const wallet = record(status?.wallet);
  if (status?.ok !== true || !wallet) {
    amount.textContent = "暂不可用";
    return;
  }
  const points = formatAiOpenToolPoints(wallet.pointsBalance);
  amount.textContent = points === null ? "暂不可用" : `${points}积分`;
}

type BalanceSidebarPlacement = "account-popover";

type BalanceSidebarSlot = {
  kind: BalanceSidebarPlacement;
  menu: HTMLElement | null;
  parent: HTMLElement;
  before: HTMLElement;
  reference: HTMLElement;
};

function findAccountPopupMenuSlot(): BalanceSidebarSlot | null {
  const candidates = Array.from(document.querySelectorAll<HTMLElement>(
    'button,a,[role="button"],[role="link"],[role="menuitem"]',
  )).filter((element) => {
    const rect = element.getBoundingClientRect();
    if (
      rect.width < 24
      || rect.height < 20
      || rect.left < -2
      || rect.left >= Math.min(480, window.innerWidth * 0.48)
      // The 26.1007 account popover opens upward from the bottom-left. Its
      // Settings row therefore sits above the viewport midpoint even though
      // it is still inside the transient account menu. The surrounding menu
      // contract below is the discriminator; a midpoint gate drops the slot.
      || rect.top < 0
      || rect.bottom > window.innerHeight + 2
    ) return false;
    const style = window.getComputedStyle(element);
    return style.display !== "none"
      && style.visibility !== "hidden"
      && style.opacity !== "0";
  });
  const settings = candidates
    .map(element => ({
      element,
      label: `${element.textContent ?? ""} ${element.getAttribute("aria-label") ?? ""}`,
      rect: element.getBoundingClientRect(),
    }))
    .filter(candidate => SETTINGS_ACTION_PATTERN.test(candidate.label))
    .sort((left, right) => right.rect.bottom - left.rect.bottom);
  for (const candidate of settings) {
    const menu = findAccountPopupMenu(candidate.element);
    if (!menu) continue;
    let before: HTMLElement = candidate.element;
    let parent = before.parentElement;
    while (parent && parent !== menu && parent.children.length === 1) {
      before = parent;
      parent = before.parentElement;
    }
    if (!parent || !menu.contains(parent) || !parent.contains(before)) continue;
    return {
      kind: "account-popover",
      menu,
      parent,
      before,
      reference: candidate.element,
    };
  }
  return null;
}

function findAccountPopupMenu(anchor: HTMLElement): HTMLElement | null {
  if (enhancedSettingsBinding(fingerprintId)) {
    const menu = anchor.closest<HTMLElement>('[role="menu"][data-radix-menu-content]');
    if (menu && isCurrentProfileMenu(menu, fingerprintId) && isVisibleMenuAction(anchor)) return menu;
  }
  let current = anchor.parentElement;
  for (let depth = 0; current && depth < 8; depth += 1, current = current.parentElement) {
    const rect = current.getBoundingClientRect();
    const style = window.getComputedStyle(current);
    if (
      rect.width < 180
      || rect.width > accountPopoverMaximumWidth(window.innerWidth)
      || rect.height < 90
      || rect.height > Math.min(680, window.innerHeight * 0.86)
      || rect.left < -2
      || rect.left >= Math.min(500, window.innerWidth * 0.55)
      || rect.bottom > window.innerHeight + 2
      || style.display === "none"
      || style.visibility === "hidden"
      || style.opacity === "0"
    ) continue;
    const visibleActions = Array.from(current.querySelectorAll<HTMLElement>(
      'button,a,[role="button"],[role="link"],[role="menuitem"]',
    )).filter(isVisibleMenuAction);
    const visibleLabels = visibleActions.map(element =>
      `${element.textContent ?? ""} ${element.getAttribute("aria-label") ?? ""}`
    ).join("\n");
    const semanticMenu = current.matches(
      '[role="menu"],[role="dialog"],[data-state="open"],[data-radix-menu-content],[data-radix-popper-content-wrapper]',
    ) || style.position === "fixed" || style.position === "absolute";
    const detachedFromBottomBar = rect.bottom <= window.innerHeight - 20;
    if (
      visibleActions.length >= 2
      && visibleActions.some(element => element === anchor || element.contains(anchor))
      && SETTINGS_ACTION_PATTERN.test(visibleLabels)
      && ACCOUNT_MENU_COMPANION_PATTERN.test(visibleLabels)
      && (semanticMenu || detachedFromBottomBar)
    ) return current;
  }
  return null;
}

function isVisibleMenuAction(element: HTMLElement): boolean {
  const rect = element.getBoundingClientRect();
  if (rect.width < 24 || rect.height < 20) return false;
  const style = window.getComputedStyle(element);
  return style.display !== "none"
    && style.visibility !== "hidden"
    && style.opacity !== "0";
}

function record(value: unknown): Record<string, any> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, any>
    : null;
}

function ensureStyle(): void {
  if (document.getElementById(STYLE_ID)) return;
  const style = document.createElement("style");
  style.id = STYLE_ID;
  style.textContent = `
    [${ROOT_ATTR}] {
      box-sizing: border-box;
      display: grid;
      width: 100%;
      margin: 4px 0;
      color: inherit;
      font: inherit;
    }
    [${ROOT_ATTR}] button { font: inherit; }
    [${ROOT_ATTR}] .codexpp-non-official-balance-toggle {
      display: flex;
      align-items: center;
      justify-content: space-between;
      width: 100%;
      padding: 8px 10px;
      color: inherit;
      background: transparent;
      border: 0;
      border-radius: 8px;
      cursor: pointer;
      text-align: left;
    }
    [${ROOT_ATTR}] .codexpp-non-official-balance-toggle:hover {
      background: rgba(127,127,127,.09);
    }
    [${ROOT_ATTR}] .codexpp-non-official-balance-label {
      display: inline-flex;
      align-items: center;
      gap: 9px;
      min-width: 0;
    }
    [${ROOT_ATTR}] .codexpp-non-official-balance-label svg {
      width: 18px;
      height: 18px;
      flex: 0 0 18px;
      stroke: currentColor;
      stroke-width: 1.8;
      stroke-linecap: round;
      stroke-linejoin: round;
    }
    [${ROOT_ATTR}] .codexpp-non-official-balance-detail {
      display: grid;
      gap: 5px;
      padding: 2px 10px 8px;
      font-size: 12px;
      color: color-mix(in srgb, currentColor 72%, transparent);
      justify-items: end;
      text-align: right;
    }
    [${ROOT_ATTR}] .codexpp-non-official-balance-detail[hidden] { display: none; }
    [${ROOT_ATTR}] .codexpp-non-official-balance-learn-more {
      justify-self: end;
      padding: 0;
      color: #2563eb;
      background: transparent;
      border: 0;
      cursor: pointer;
    }
    [data-codexpp-mobile-downloads-dialog] {
      position: fixed;
      inset: 0;
      z-index: 2147483646;
      display: grid;
      place-items: center;
      padding: 24px;
      background: rgba(15,23,42,.48);
      font-family: system-ui,"Microsoft YaHei",sans-serif;
    }
    .codexpp-mobile-downloads-panel {
      width: min(620px, calc(100vw - 48px));
      max-height: min(760px, calc(100vh - 48px));
      overflow: auto;
      color: #172033;
      background: #fff;
      border-radius: 18px;
      box-shadow: 0 24px 70px rgba(15,23,42,.25);
    }
    .codexpp-mobile-downloads-panel header {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: 16px;
      padding: 22px 24px 16px;
      border-bottom: 1px solid #e4e7ec;
    }
    .codexpp-mobile-downloads-panel header div { display: grid; gap: 4px; }
    .codexpp-mobile-downloads-panel header strong { font-size: 22px; }
    .codexpp-mobile-downloads-panel header span { color: #667085; font-size: 13px; }
    .codexpp-mobile-downloads-panel header button {
      width: 34px;
      height: 34px;
      border: 0;
      border-radius: 50%;
      cursor: pointer;
      font-size: 24px;
    }
    .codexpp-mobile-downloads-panel main { display: grid; gap: 14px; padding: 20px 24px 24px; }
    .codexpp-mobile-download-card {
      display: grid;
      gap: 12px;
      padding: 16px;
      border: 1px solid #d8dee9;
      border-radius: 14px;
    }
    .codexpp-mobile-download-card > div:first-child { display: flex; justify-content: space-between; gap: 12px; }
    .codexpp-mobile-download-card > div:first-child span { color: #667085; }
    .codexpp-mobile-download-card button {
      padding: 10px 14px;
      color: #fff;
      background: #2563eb;
      border: 0;
      border-radius: 9px;
      cursor: pointer;
    }
    .codexpp-mobile-download-card button:disabled { opacity: .5; cursor: not-allowed; }
    .codexpp-mobile-download-progress { display: grid; gap: 6px; color: #667085; font-size: 12px; }
    .codexpp-mobile-download-progress-track { height: 8px; overflow: hidden; background: #e4e7ec; border-radius: 999px; }
    .codexpp-mobile-download-progress-track span { display: block; width: 0; height: 100%; background: #2563eb; border-radius: inherit; transition: width .16s ease; }
    .codexpp-mobile-download-open-directory { background: #475467 !important; }
    .codexpp-testflight-guide { display: grid; gap: 12px; color: #475467; }
    .codexpp-testflight-guide[hidden] { display: none; }
    .codexpp-testflight-guide-intro { margin: 0; font-weight: 600; color: #344054; }
    .codexpp-testflight-guide-steps { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 10px; }
    .codexpp-testflight-guide-step { display: flex; align-items: center; gap: 10px; padding: 10px; background: #f8fafc; border: 1px solid #e4e7ec; border-radius: 10px; }
    .codexpp-testflight-guide-step > span:last-child { display: grid; gap: 3px; min-width: 0; }
    .codexpp-testflight-guide-step b { color: #344054; font-size: 13px; }
    .codexpp-testflight-guide-step small { color: #667085; line-height: 1.45; }
    .codexpp-testflight-guide-illustration { flex: 0 0 48px; width: 48px; height: 48px; display: grid; place-items: center; color: #2563eb; background: #eff6ff; border-radius: 10px; }
    .codexpp-testflight-guide-illustration svg { width: 40px; height: 40px; fill: none; stroke: currentColor; stroke-width: 3; stroke-linecap: round; stroke-linejoin: round; }
    @media (max-width: 620px) { .codexpp-testflight-guide-steps { grid-template-columns: 1fr; } }
    .codexpp-mobile-downloads-warning { margin: 0; color: #b42318; font-size: 13px; }
    .codexpp-mobile-downloads-loading { padding: 28px 0; text-align: center; color: #667085; }
  `;
  (document.head ?? document.documentElement).appendChild(style);
}
