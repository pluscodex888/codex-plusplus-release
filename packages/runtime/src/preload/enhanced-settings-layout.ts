import { OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS, type OfficialClientRuntimeFingerprint } from "../official-client-runtime-fingerprints";

// The main process has already selected the exact/nearest compatible version.
// No layout mutation is allowed until its fingerprint has been loaded.
export function enhancedSettingsBinding(fingerprintId: unknown) {
  const rule: OfficialClientRuntimeFingerprint | undefined = OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.find(rule => rule.id === fingerprintId);
  return rule?.enhancedSettingsUi ?? null;
}

export function currentSettingsMount(fingerprintId: unknown, doc: Document = document) {
  const binding = enhancedSettingsBinding(fingerprintId);
  if (!binding) return null;
  if (binding.legacyLayout === "back-to-app-groups") return legacySettingsMount(doc, binding);
  const navigation = doc.querySelector<HTMLElement>(binding.navigationSelector);
  const general = navigation?.querySelector<HTMLElement>(`${binding.itemSelector}[data-settings-panel-slug="general-settings"]`);
  const section = general?.closest<HTMLElement>(binding.sectionSelector);
  const container = section?.parentElement;
  if (!navigation || !section || !container || !navigation.contains(container)) return null;
  return { navigation, container, section, binding };
}

export function currentProfileActionLabel(item: HTMLElement, fingerprintId: unknown): string {
  const binding = enhancedSettingsBinding(fingerprintId);
  const label = binding && !binding.legacyLayout ? item.querySelector(binding.profileLabelSelector)?.textContent : null;
  return (label ?? item.textContent ?? "").replace(/\s+/g, " ").trim();
}

export function currentSettingsContentHost(fingerprintId: unknown, doc: Document = document) {
  const mount = currentSettingsMount(fingerprintId, doc);
  if (!mount) return null;
  if (mount.binding.legacyLayout) return legacySettingsContentHost(mount.navigation);
  const content = doc.querySelector<HTMLElement>(mount.binding.contentSelector);
  // 1007 separates settings navigation and content across more than eight
  // shell wrappers. Use its main focus area, never a parent covering both panes.
  if (!content || mount.navigation.contains(content) || content.contains(mount.navigation)) return null;
  return content;
}

export function isCurrentProfileMenu(menu: HTMLElement, fingerprintId: unknown): boolean {
  const binding = enhancedSettingsBinding(fingerprintId);
  if (!binding || !menu.matches('[role="menu"][data-radix-menu-content]')) return false;
  if (binding.legacyLayout) {
    if (binding.profileAnchor !== "sidebar-bottom-0-profile-menu-v1") return false;
    const triggerId = menu.getAttribute("aria-labelledby");
    const trigger = triggerId ? menu.ownerDocument.getElementById(triggerId) : null;
    if (!(trigger instanceof HTMLElement)) return false;
    let anchoredAtSidebarBottom = false;
    for (let node: HTMLElement | null = trigger; node; node = node.parentElement) {
      if (node.classList.contains("bottom-0")) {
        anchoredAtSidebarBottom = true;
        break;
      }
    }
    if (!anchoredAtSidebarBottom) return false;
    const items = Array.from(menu.querySelectorAll<HTMLElement>('[role="menuitem"]'));
    const hasSettings = items.some(item => /^(?:设置|Settings)(?:\s*Ctrl\+,)?$/i.test(currentProfileActionLabel(item, fingerprintId)));
    const hasProfileHeading = items.some(item => item.getAttribute("aria-disabled") === "true");
    return hasSettings && hasProfileHeading;
  }
  const labels = Array.from(menu.querySelectorAll<HTMLElement>('[role="menuitem"]'))
    .map(item => currentProfileActionLabel(item, fingerprintId));
  // Account portals may have only OpenAI / Show Pet / Settings / Help.
  // Settings navigation and unrelated Help menus must never become wallets.
  if (!labels.some(label => /^(设置|Settings)$/i.test(label))) return false;
  if (labels.some(label => /^(帮助|Help)$/i.test(label))) return true;
  // 911 non-official login omits Help. Bind the sparse portal to the actual
  // account trigger instead of recognizing unrelated menus by Settings alone.
  if (!binding.profileTriggerSelector) return false;
  const triggerId = menu.getAttribute("aria-labelledby");
  const trigger = triggerId ? menu.ownerDocument.getElementById(triggerId) : null;
  return Boolean(trigger?.matches(binding.profileTriggerSelector));
}

const LEGACY_CONTROLS = "button,a,[role='button'],[role='link']";
const LEGACY_EXCLUDED = "[data-codexpp],[role='menu'],[data-composer-overlay-floating-ui='true'],[class*='[container-name:home-main-content]']";
const legacyText = (node: Element) => (node.textContent || node.getAttribute("aria-label") || "").replace(/\s+/g, " ").trim();
function visibleLegacyBox(node: Element) {
  const rect = node.getBoundingClientRect();
  return rect.width > 0 && rect.height > 0 ? rect : null;
}
function legacyControls(root: Element | Document): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(LEGACY_CONTROLS))
    .filter(node => !node.closest(LEGACY_EXCLUDED) && visibleLegacyBox(node));
}

// Reuse the pre-1007 Back to app, native item groups and bounded sibling
// content layout. Start at that control instead of scanning every conversation
// div; modern menu-list exclusion must not reject a legacy settings group.
function legacySettingsMount(doc: Document, binding: NonNullable<ReturnType<typeof enhancedSettingsBinding>>) {
  // 26.901.51231 has native settings slugs but its section wrapper has no
  // group/nav-section class. The title, sibling list and scroll parent are
  // stable even with localized labels or the collapsed sidebar.
  for (const navigation of Array.from(doc.querySelectorAll<HTMLElement>("nav.sidebar-navigation"))) {
    if (navigation.closest(LEGACY_EXCLUDED) || !visibleLegacyBox(navigation)) continue;
    const general = navigation.querySelector<HTMLElement>('[data-settings-panel-slug="general-settings"]');
    if (!general || general.closest(LEGACY_EXCLUDED) || !visibleLegacyBox(general)) continue;
    let section = general.parentElement;
    for (let depth = 0; section && section !== navigation && depth < 5; depth++, section = section.parentElement) {
      const title = Array.from(section.children).find(child => child.classList.contains("group/nav-section-title"));
      const nativeItems = section.querySelectorAll("[data-settings-panel-slug]");
      const container = section.parentElement;
      if (title && nativeItems.length >= 2 && container && navigation.contains(container)) {
        return { navigation, container, section, binding };
      }
    }
  }
  const back = legacyControls(doc).find(node => /^(?:Back to app|返回应用)$/i.test(legacyText(node)));
  if (!back) return null;
  let navigation = back.parentElement;
  for (let depth = 0; navigation && depth < 8; depth++, navigation = navigation.parentElement) {
    const box = visibleLegacyBox(navigation);
    if (!box || box.width < 120 || box.width > 620 || box.height < 80
      || box.left > (doc.defaultView?.innerWidth ?? 0) * 0.65) continue;
    const items = legacyControls(navigation);
    const general = items.find(node => /^(?:General|常规|通用)$/i.test(legacyText(node)));
    if (!general || !items.some(node => /^(?:Appearance|外观)$/i.test(legacyText(node)))
      || !items.some(node => /^(?:Configuration|配置|Personalization|个性化|Keyboard shortcuts|键盘快捷键)$/i.test(legacyText(node)))) continue;
    let section = general.parentElement;
    // The old sidebar is a column of item groups, sometimes wrapped in a
    // Personal section. Choose the native group, never the Back/search header.
    while (section && section !== navigation && legacyControls(section).length < 2) section = section.parentElement;
    if (!section || section === navigation) continue;
    const parent = section.parentElement;
    if (parent && parent !== navigation && !parent.contains(back)
      && Array.from(parent.children).some(child => /^(?:Personal|个人)$/i.test(legacyText(child)))) section = parent;
    const container = section.parentElement;
    if (container && navigation.contains(container) && !section.contains(back)) return { navigation, container, section, binding };
  }
  return null;
}

function legacySettingsContentHost(sidebar: HTMLElement): HTMLElement | null {
  const sidebarRect = sidebar.getBoundingClientRect();
  const candidates: { el: HTMLElement; score: number }[] = [];
  let parent = sidebar.parentElement;
  // Historical findContentArea: bounded ancestors, only a large right-hand
  // sibling; nested scroll wrappers do not change the page identity.
  for (let depth = 0; parent && depth < 8; depth++, parent = parent.parentElement) {
    for (const child of Array.from(parent.children) as HTMLElement[]) {
      if (child === sidebar || child.contains(sidebar) || sidebar.contains(child)) continue;
      const r = visibleLegacyBox(child);
      if (!r || r.width < 300 || r.height < 200 || r.left < sidebarRect.right - 8) continue;
      const signal = /工作模式|权限|默认权限|常规|General|Permissions|Work mode/i.test(child.textContent ?? "") ? 5000 : 0;
      candidates.push({ el: child, score: signal + Math.max(0, r.left - sidebarRect.left) + r.width + r.height - depth * 100 });
    }
  }
  candidates.sort((a, b) => b.score - a.score);
  return candidates[0]?.el ?? null;
}
