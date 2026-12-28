import { ipcRenderer } from "electron";
import { OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS, type OfficialClientRuntimeFingerprint } from "../official-client-runtime-fingerprints";
import { enhancedSettingsBinding, currentProfileActionLabel } from "./enhanced-settings-layout";

const HIDDEN_ATTRIBUTE = "data-codexpp-non-official-navigation-hidden";
const HIDDEN_STYLE_ID = "codexpp-non-official-navigation-filter-style";
const HOME_HIDDEN_ATTRIBUTE = "data-codexpp-home-navigation-hidden";
const ACTIONABLE_SELECTOR = 'button,a,[role="button"],[role="link"],li';
const REFRESH_INTERVAL_MS = 2_000;
const NON_OFFICIAL_PROVIDER_PATTERN = /^(?:relay|deepseek|zhipu|qwen|gemini|grok|glm|aiopentool)(?:$|-)/i;
// Keep non-ASCII labels escaped so the preload source remains encoding-safe on Windows.
const HIDDEN_LABEL_PATTERN = /^(?:your\s+dot|\u4f60\u7684\s*dot|\u7a7a\u95f4|spaces?|\u7ad9\u70b9|sites?|show\s+pet|\u663e\u793a\u5ba0\u7269|\u94b1\u5305|wallet)$/i;
const HIDDEN_NAVIGATION_TEST_ID_PATTERN = /(?:^|[-_])(spaces?|sites?|show[-_ ]?pet)(?:$|[-_])/i;

export function isNonOfficialNavigationProvider(value: unknown): boolean {
  return typeof value === "string" && value.trim() !== "codex-native" && NON_OFFICIAL_PROVIDER_PATTERN.test(value.trim());
}

export function isHiddenNonOfficialNavigationLabel(value: string): boolean {
  const normalized = value.replace(/\s+/g, " ").trim();
  return HIDDEN_LABEL_PATTERN.test(normalized) || HIDDEN_NAVIGATION_TEST_ID_PATTERN.test(normalized);
}

let started = false;
let observer: MutationObserver | null = null;
let refreshTimer: number | null = null;
let provider: string | null = null;
let providerInitialized = false;
let runtimeFingerprintId: string | null = null;

export function homeNavigationBinding(fingerprintId: unknown) {
  const rule: OfficialClientRuntimeFingerprint | undefined = OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.find(rule => rule.id === fingerprintId);
  return rule?.homeNavigationUi ?? null;
}

/** Hide official-only navigation while a non-official provider owns the session. */
export function startNonOfficialNavigationFilter(): void {
  if (started) return;
  started = true;
  installStyle();
  void ipcRenderer.invoke("codexpp:official-client-fingerprint-id")
    .then((identity: unknown) => {
      runtimeFingerprintId = typeof identity === "string" ? identity : null;
      applyNavigationVisibility();
    }).catch(() => {});
  observer = new MutationObserver((records) => {
    if (!records.some(isNavigationMutation)) return;
    scheduleRefresh();
  });
  observer.observe(document.documentElement, { childList: true, subtree: true, attributes: true, attributeFilter: ["aria-label", "title", "data-tooltip-content", "data-testid"] });
  window.setInterval(() => void refreshProviderAndNavigation(), REFRESH_INTERVAL_MS);
  void refreshProviderAndNavigation();
}

async function refreshProviderAndNavigation(): Promise<void> {
  let nextProvider: string | null = null;
  try {
    const value = await ipcRenderer.invoke("codexpp:get-active-agent-provider");
    nextProvider = typeof value === "string" ? value.trim() : null;
  } catch {
    // Fail open if the provider state cannot be read; official navigation must
    // never disappear because the bridge is temporarily unavailable.
    nextProvider = null;
  }
  const changed = !providerInitialized || provider !== nextProvider;
  provider = nextProvider;
  providerInitialized = true;
  if (!changed) return;
  applyNavigationVisibility();
}

function isNavigationMutation(record: MutationRecord): boolean {
  const target = record.target instanceof Element ? record.target : record.target.parentElement;
  if (target && target.closest("nav,aside,[role='navigation'],[role='menu'],header")) return true;
  for (const node of Array.from(record.addedNodes)) {
    if (!(node instanceof Element)) continue;
    if (node.closest("nav,aside,[role='navigation'],[role='menu'],header")) return true;
  }
  return false;
}

function scheduleRefresh(): void {
  if (refreshTimer !== null) return;
  refreshTimer = window.setTimeout(() => {
    refreshTimer = null;
    applyNavigationVisibility();
  }, 80);
}

function applyNavigationVisibility(): void {
  const binding = homeNavigationBinding(runtimeFingerprintId);
  if (binding) {
    for (const candidate of Array.from(document.querySelectorAll(binding.itemSelector))) {
      if (!(candidate instanceof HTMLElement) || candidate.closest('[role="menu"]')) continue;
      const label = accessibleLabel(candidate).toLowerCase();
      if (binding.hiddenLabels.some(value => value.toLowerCase() === label) && isLeftNavigationOrAccountMenu(candidate)) {
        candidate.setAttribute(HOME_HIDDEN_ATTRIBUTE, "true");
      } else {
        candidate.removeAttribute(HOME_HIDDEN_ATTRIBUTE);
      }
    }
  }
  const hide = isNonOfficialNavigationProvider(provider);
  const profileBinding = enhancedSettingsBinding(runtimeFingerprintId);
  const selector = profileBinding?.profileTriggerSelector ? `${ACTIONABLE_SELECTOR},[role="menuitem"]` : ACTIONABLE_SELECTOR;
  for (const candidate of Array.from(document.querySelectorAll(selector))) {
    if (!(candidate instanceof HTMLElement)) continue;
    const label = profileBinding?.profileTriggerSelector && candidate.matches('[role="menuitem"]')
      ? currentProfileActionLabel(candidate, runtimeFingerprintId) : accessibleLabel(candidate);
    if (!isHiddenNonOfficialNavigationLabel(label)) continue;
    if (!isLeftNavigationOrAccountMenu(candidate)) continue;
    const row = rowFor(candidate);
    if (!row) continue;
    if (hide) row.setAttribute(HIDDEN_ATTRIBUTE, "true");
    else row.removeAttribute(HIDDEN_ATTRIBUTE);
  }
}

function rowFor(element: HTMLElement): HTMLElement | null {
  if (element.matches("li")) return element;
  const row = element.closest<HTMLElement>('li,[role="menuitem"],[data-testid*="menu" i],button,a');
  return row ?? element;
}

function isLeftNavigationOrAccountMenu(element: HTMLElement): boolean {
  const rect = element.getBoundingClientRect();
  if (rect.left < 0 || rect.left > Math.min(440, window.innerWidth * 0.55)) return false;
  if (rect.top < 0 || rect.top > window.innerHeight) return false;
  return Boolean(element.closest("nav,aside,[role='navigation'],[role='menu'],header")) || rect.left < 360;
}

function accessibleLabel(element: HTMLElement): string {
  const raw = [
    element.getAttribute("aria-label"),
    element.getAttribute("title"),
    element.getAttribute("data-tooltip-content"),
    element.getAttribute("data-testid"),
    element.textContent,
  ].find((value) => typeof value === "string" && value.trim());
  return String(raw ?? "").replace(/\s+/g, " ").trim();
}

function installStyle(): void {
  if (document.getElementById(HIDDEN_STYLE_ID)) return;
  const style = document.createElement("style");
  style.id = HIDDEN_STYLE_ID;
  style.textContent = `[${HIDDEN_ATTRIBUTE}="true"],[${HOME_HIDDEN_ATTRIBUTE}="true"]{display:none!important;}`;
  (document.head ?? document.documentElement).appendChild(style);
}
