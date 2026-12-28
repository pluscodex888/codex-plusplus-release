import { ipcRenderer } from "electron";
import { currentSettingsMount } from "./enhanced-settings-layout";
import {
  selectModelAccessSidebarPlacement,
  type ModelAccessSidebarLayout,
} from "./model-access-sidebar-layout";

const MODEL_ACCESS_LABEL = "\u6a21\u578b\u63a5\u5165";
const MODEL_ACCESS_REQUEST_CHANNEL = "codexpp:open-agent-providers-settings-request";
const MODEL_ACCESS_ENTRY_SELECTOR = "[data-codexpp-model-access-sidebar-entry]";
const MODEL_ACCESS_ICON_SELECTOR = "[data-codexpp-model-access-sidebar-icon]";
const MODEL_ACCESS_ICON_STYLE_ID = "codexpp-model-access-sidebar-icon-style";
const SELF_MANAGED_MUTATION_SELECTOR = [
  MODEL_ACCESS_ENTRY_SELECTOR,
  "[data-codexpp-aiopentool-relay-latency]",
].join(",");
const ACTIONABLE_SELECTOR = 'button,a,[role="button"],[role="link"]';
const SECTION_LABEL_PATTERN = /^(?:\u9879\u76ee|Projects|\u5de5\u4f5c|\u5de5\u4f5c\u533a|Work|Workspaces|\u9879\u76ee|\u5de5\u4f5c|\u5de5\u4f5c\u533a)$/i;
const KNOWN_ACTION_PATTERN = /^(?:\u81ea\u52a8\u5316|Automations?|Automation|\u4efb\u52a1|Tasks?|\u5e94\u7528|Apps?|\u63d2\u4ef6|Plugins?|\u641c\u7d22|Search|\u65b0\u5bf9\u8bdd|\u65b0\u804a\u5929|New chat|\u5de5\u4f5c|Work|\u81ea\u52a8\u5316|\u4efb\u52a1|\u5e94\u7528|\u63d2\u4ef6|\u641c\u7d22|\u65b0\u5bf9\u8bdd|\u65b0\u804a\u5929)$/i;
const CHATGPT_26721_MARKER_PATTERN = /^(?:\u5feb\u901f\u5bf9\u8bdd|Quick chat|\u62c9\u53d6\u8bf7\u6c42|Pull requests|\u65b0\u5efa\u4efb\u52a1|New task|\u5df2\u5b89\u6392|Scheduled)$/i;
const NEW_CHAT_ANCHOR_PATTERN = /^(?:\u65b0\u5bf9\u8bdd|\u65b0\u804a\u5929|New chat|\u65b0\u5bf9\u8bdd|\u65b0\u804a\u5929)$/i;

let started = false;
let runtimeFingerprintId: string | null = null;
let clientIdentity:
  | "chatgpt-26.721"
  | "chatgpt-26.901.1978"
  | "chatgpt-26.901.5280"
  | "chatgpt-26.901.6511"
  | "chatgpt-26.1007.9446"
  | null = null;
let observer: MutationObserver | null = null;
let refreshTimer: number | null = null;
let lastMissFingerprint = "";
const STARTUP_RECONCILIATION_ELAPSED_MS = [1_000, 5_000, 10_000, 15_000, 30_000, 60_000] as const;

export function startModelAccessSidebarInjector(): void {
  if (started) return;
  started = true;
  void ipcRenderer.invoke("codexpp:official-client-fingerprint-id")
    .then((identity: unknown) => {
      runtimeFingerprintId = typeof identity === "string" ? identity : null;
      scheduleRefresh(0);
    }).catch(() => {});
  void ipcRenderer.invoke("codexpp:model-access-sidebar-client-identity")
    .then((identity: unknown) => {
      clientIdentity = identity === "chatgpt-26.721"
        || identity === "chatgpt-26.901.1978"
        || identity === "chatgpt-26.901.5280"
        || identity === "chatgpt-26.901.6511"
        || identity === "chatgpt-26.1007.9446"
        ? identity
        : null;
      scheduleRefresh(0);
    })
    .catch(() => {
      clientIdentity = null;
    });
  scheduleRefresh(0);
  observer = new MutationObserver((records) => {
    if (!records.some(isExternalModelAccessMutation)) return;
    if (!records.some(isSidebarMutation)) return;
    scheduleRefresh(250);
  });
  observer.observe(document.documentElement, { childList: true, subtree: true });
  window.addEventListener("popstate", () => scheduleRefresh(0));
  window.addEventListener("hashchange", () => scheduleRefresh(0));
  for (const elapsedMs of STARTUP_RECONCILIATION_ELAPSED_MS) {
    window.setTimeout(() => scheduleRefresh(0), elapsedMs);
  }
}

function isExternalModelAccessMutation(record: MutationRecord): boolean {
  const target = record.target instanceof Element
    ? record.target
    : record.target.parentElement;
  return !target?.closest(SELF_MANAGED_MUTATION_SELECTOR);
}

function isSidebarMutation(record: MutationRecord): boolean {
  const target = record.target instanceof Element
    ? record.target
    : record.target.parentElement;
  if (target?.closest("nav,aside,[role='navigation'],[data-app-action-sidebar-project-list-id]")) return true;
  for (const node of Array.from(record.addedNodes)) {
    if (!(node instanceof Element)) continue;
    if (node.closest("nav,aside,[role='navigation'],[data-app-action-sidebar-project-list-id]")) return true;
  }
  return false;
}

function scheduleRefresh(delayMs: number): void {
  if (refreshTimer !== null) return;
  refreshTimer = window.setTimeout(() => {
    refreshTimer = null;
    refreshModelAccessSidebarEntry();
  }, delayMs);
}

function refreshModelAccessSidebarEntry(): void {
  const existing = document.querySelector(MODEL_ACCESS_ENTRY_SELECTOR);
  // Exact settings adapters own their own model-access row. Never clone
  // their Plugins button as if it were the home sidebar anchor.
  if (currentSettingsMount(runtimeFingerprintId)) {
    existing?.remove();
    return;
  }
  // Reconcile stale entries created by an older shell once 26.1007 identity
  // is known; older identities keep the existing fast path unchanged.
  if (hasStableModelAccessEntry(existing) && clientIdentity !== "chatgpt-26.1007.9446") return;

  const legacyBoundary = strictAutomationProjectsBoundary();
  if (legacyBoundary) {
    if (
      existing instanceof HTMLElement &&
      existing.previousElementSibling === legacyBoundary.automation &&
      existing.parentElement === legacyBoundary.automation.parentElement
    ) {
      return;
    }
    existing?.remove();
    if (
      insertModelAccessAfter(
        legacyBoundary.automation,
        legacyBoundary.automationLabel,
        "legacy-codex",
        legacyBoundary.projectLabel,
      )
    ) {
      return;
    }
  }

  const actionables = Array.from(document.querySelectorAll(ACTIONABLE_SELECTOR))
    .filter((element): element is HTMLElement => element instanceof HTMLElement)
    .filter(isVisibleSidebarElement)
    .map((element) => ({ element, label: compactText(element.textContent) }))
    .filter((entry) => KNOWN_ACTION_PATTERN.test(entry.label));
  const sections = visibleSectionLabels();
  const plan = selectModelAccessSidebarPlacement({
    executableName: process.execPath,
    clientIdentity,
    actionableLabels: actionables.map((entry) => entry.label),
    sectionLabels: sections.map((entry) => entry.label),
    visibleLabels: sidebarVisibleMarkerLabels(),
  });
  if (!plan) {
    // React can briefly remove all official anchors while switching between
    // Chat and Work. Keep the last valid entry until the replacement sidebar
    // is observable instead of creating a user-visible gap.
    if (existing instanceof HTMLElement && isVisibleSidebarElement(existing)) return;
    logMiss("layout-not-recognized", actionables, sections);
    return;
  }

  const section = plan.sectionLabel
    ? sections.find((entry) => sameLabel(entry.label, plan.sectionLabel!)) ?? null
    : null;
  const plannedAnchor = actionables.find((entry) => sameLabel(entry.label, plan.anchorLabel)) ?? null;
  const anchor = NEW_CHAT_ANCHOR_PATTERN.test(plan.anchorLabel)
    ? plannedAnchor
    : actionableImmediatelyBeforeSection(actionables, section?.element ?? null) ?? plannedAnchor;
  if (!anchor) {
    if (existing instanceof HTMLElement && isVisibleSidebarElement(existing)) return;
    logMiss("anchor-not-recognized", actionables, sections);
    return;
  }
  if (
    existing instanceof HTMLElement &&
    existing.parentElement === anchor.element.parentElement &&
    existing.previousElementSibling === anchor.element &&
    existing.dataset.codexppModelAccessLayout === plan.layout &&
    isVisibleSidebarElement(existing)
  ) {
    return;
  }
  existing?.remove();
  if (!insertModelAccessAfter(anchor.element, anchor.label, plan.layout, section?.label ?? null)) {
    logMiss("entry-clone-failed", actionables, sections);
  }
}

function hasStableModelAccessEntry(existing: Element | null): existing is HTMLElement {
  if (!(existing instanceof HTMLElement) || !existing.isConnected) return false;
  const previous = existing.previousElementSibling;
  if (!(previous instanceof HTMLElement) || existing.parentElement !== previous.parentElement) return false;
  if (!isVisibleSidebarElement(existing) || !isVisibleSidebarElement(previous)) return false;
  return KNOWN_ACTION_PATTERN.test(compactText(previous.textContent));
}

function strictAutomationProjectsBoundary(): {
  automation: HTMLElement;
  automationLabel: string;
  projectLabel: string;
} | null {
  const navigationItems = Array.from(document.querySelectorAll(ACTIONABLE_SELECTOR));
  const automation = navigationItems.find((element) => {
    if (!(element instanceof HTMLElement) || !isLooselyVisibleSidebarElement(element)) return false;
    const text = compactText(element.textContent);
    if (!/^(?:\u81ea\u52a8\u5316|Automations?)$/i.test(text)) return false;
    const rect = element.getBoundingClientRect();
    return (
      rect.left >= 0 &&
      rect.right <= Math.min(420, window.innerWidth * 0.45) &&
      rect.top >= 40 &&
      rect.top <= 360 &&
      rect.width >= 100
    );
  });
  if (!(automation instanceof HTMLElement)) return null;
  const automationRect = automation.getBoundingClientRect();
  const project = Array.from(document.querySelectorAll("span,div,p,h2,h3")).find((element) => {
    if (!(element instanceof HTMLElement) || !isLooselyVisibleSidebarElement(element)) return false;
    const text = compactText(element.textContent);
    if (!/^(?:\u9879\u76ee|Projects)$/i.test(text)) return false;
    if (Array.from(element.children).some((child) => compactText(child.textContent) === text)) {
      return false;
    }
    const rect = element.getBoundingClientRect();
    return (
      Boolean(automation.compareDocumentPosition(element) & Node.DOCUMENT_POSITION_FOLLOWING) &&
      rect.left >= 0 &&
      rect.right <= Math.min(420, window.innerWidth * 0.45) &&
      rect.top > automationRect.bottom &&
      rect.top - automationRect.bottom < 160
    );
  });
  if (!(project instanceof HTMLElement)) return null;
  return {
    automation,
    automationLabel: compactText(automation.textContent),
    projectLabel: compactText(project.textContent),
  };
}

function insertModelAccessAfter(
  anchor: HTMLElement,
  anchorLabel: string,
  layout: ModelAccessSidebarLayout,
  sectionLabel: string | null,
): boolean {
  const entry = cloneSidebarAction(anchor, anchorLabel, layout);
  if (!entry || !anchor.parentElement) return false;
  anchor.insertAdjacentElement("afterend", entry);
  window.requestAnimationFrame(() => verifyModelAccessSidebarIcon(entry));
  lastMissFingerprint = "";
  preloadLog("model access main sidebar entry injected", {
    layout,
    anchor: anchorLabel,
    section: sectionLabel,
    executable: process.execPath.split(/[\\/]/).pop() ?? "",
  });
  return true;
}

function visibleSectionLabels(): Array<{ element: HTMLElement; label: string }> {
  const result: Array<{ element: HTMLElement; label: string }> = [];
  const candidates = document.querySelectorAll("div,span,p,h1,h2,h3,h4");
  for (const candidate of Array.from(candidates).slice(0, 4_000)) {
    if (!(candidate instanceof HTMLElement) || !isVisibleSidebarElement(candidate)) continue;
    const label = compactText(candidate.textContent);
    if (!SECTION_LABEL_PATTERN.test(label)) continue;
    const duplicateChild = Array.from(candidate.children).some(
      (child) => compactText(child.textContent) === label,
    );
    if (!duplicateChild) result.push({ element: candidate, label });
  }
  return result;
}

function sidebarVisibleMarkerLabels(): string[] {
  const labels: string[] = [];
  const candidates = document.querySelectorAll("button,a,[role='button'],[role='link'],div,span");
  for (const candidate of Array.from(candidates).slice(0, 4_000)) {
    if (!(candidate instanceof HTMLElement) || !isVisibleSidebarElement(candidate)) continue;
    const label = compactText(candidate.textContent);
    if (
      SECTION_LABEL_PATTERN.test(label) ||
      /^(?:Work|\u5de5\u4f5c|\u5de5\u4f5c\u533a|Workspaces)$/i.test(label) ||
      CHATGPT_26721_MARKER_PATTERN.test(label)
    ) {
      labels.push(label);
    }
  }
  return labels;
}

function actionableImmediatelyBeforeSection(
  actionables: Array<{ element: HTMLElement; label: string }>,
  section: HTMLElement | null,
): { element: HTMLElement; label: string } | null {
  if (!section) return null;
  const sectionRect = section.getBoundingClientRect();
  const candidates = actionables
    .filter(({ element }) => {
      const rect = element.getBoundingClientRect();
      return (
        rect.bottom <= sectionRect.top + 6 &&
        sectionRect.top - rect.bottom <= 360 &&
        Math.abs(rect.left - sectionRect.left) <= 96
      );
    })
    .sort(
      (left, right) =>
        right.element.getBoundingClientRect().top - left.element.getBoundingClientRect().top,
    );
  return candidates[0] ?? null;
}

function cloneSidebarAction(
  prototype: HTMLElement,
  prototypeLabel: string,
  layout: ModelAccessSidebarLayout,
): HTMLElement | null {
  const clone = prototype.cloneNode(true);
  if (!(clone instanceof HTMLElement)) return null;
  for (const element of [clone, ...Array.from(clone.querySelectorAll<HTMLElement>("*"))]) {
    element.removeAttribute("id");
    element.removeAttribute("aria-current");
    element.removeAttribute("aria-pressed");
    if (/^(?:active|selected|open)$/i.test(element.getAttribute("data-state") ?? "")) {
      element.removeAttribute("data-state");
    }
  }
  clone.dataset.codexppModelAccessSidebarEntry = "true";
  clone.dataset.codexppModelAccessLayout = layout;
  clone.setAttribute("aria-label", MODEL_ACCESS_LABEL);
  clone.setAttribute("title", MODEL_ACCESS_LABEL);
  clone.removeAttribute("href");
  if (clone instanceof HTMLButtonElement) clone.type = "button";
  else {
    clone.setAttribute("role", "button");
    clone.tabIndex = 0;
  }

  const labelElement = deepestElementWithText(clone, prototypeLabel);
  if (!labelElement) return null;
  replaceSidebarIcon(clone, labelElement);
  labelElement.textContent = MODEL_ACCESS_LABEL;

  const open = (event: Event) => {
    event.preventDefault();
    event.stopPropagation();
    if ("stopImmediatePropagation" in event) event.stopImmediatePropagation();
    // Navigate first. The main process notifies the settings injector after
    // opening Settings; synchronous activation here scans the conversation.
    ipcRenderer.send(MODEL_ACCESS_REQUEST_CHANNEL, {
      source: "main-sidebar",
      layout,
    });
  };
  clone.addEventListener("click", open, true);
  clone.addEventListener(
    "keydown",
    (event) => {
      if (event.key === "Enter" || event.key === " ") open(event);
    },
    true,
  );
  return clone;
}

function deepestElementWithText(root: HTMLElement, text: string): HTMLElement | null {
  const matches = [root, ...Array.from(root.querySelectorAll<HTMLElement>("*"))].filter(
    (element) => compactText(element.textContent) === text,
  );
  return matches.find(
    (element) =>
      !Array.from(element.children).some((child) => compactText(child.textContent) === text),
  ) ?? null;
}

function createAgentProviderSidebarIcon(): SVGElement | null {
  const holder = document.createElement("span");
  holder.innerHTML =
    '<svg data-codexpp-model-access-sidebar-icon="true" width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg" class="icon-sm inline-block align-middle" aria-hidden="true"><path d="M10 3.25a6.75 6.75 0 1 0 0 13.5 6.75 6.75 0 0 0 0-13.5Z" stroke="currentColor" stroke-width="1.45"/><path d="M6.6 10h6.8M10 6.6v6.8" stroke="currentColor" stroke-width="1.45" stroke-linecap="round"/><path d="M4.6 7.75h10.8M4.6 12.25h10.8" stroke="currentColor" stroke-width="1.1" stroke-linecap="round" opacity="0.65"/></svg>';
  const replacement = holder.firstElementChild;
  return replacement instanceof SVGElement ? replacement : null;
}

function replaceSidebarIcon(root: HTMLElement, labelElement: HTMLElement): void {
  ensureModelAccessSidebarIconStyle();
  const replacement = createAgentProviderSidebarIcon();
  if (!replacement) return;

  // The old Codex shell can draw the Automation clock through a mask or a
  // ::before/::after pseudo-element on the label path instead of an SVG. Mark
  // only that inherited path so the dedicated entry stylesheet can neutralize
  // the clock without changing any official sidebar item.
  let inheritedGlyphHost: HTMLElement | null = labelElement;
  while (inheritedGlyphHost) {
    inheritedGlyphHost.dataset.codexppModelAccessInheritedGlyphHost = "true";
    if (inheritedGlyphHost === root) break;
    inheritedGlyphHost = inheritedGlyphHost.parentElement;
  }

  // Current layouts use SVG icons. Replace before changing label text because
  // some older Codex buttons wrap the icon and label in the same text-bearing
  // branch, and mutating that branch first can erase the SVG lookup target.
  const currentSvg = root.querySelector<SVGElement>(`svg:not(${MODEL_ACCESS_ICON_SELECTOR})`);
  if (currentSvg) {
    currentSvg.replaceWith(replacement);
    for (const inheritedSvg of Array.from(
      root.querySelectorAll<SVGElement>(`svg:not(${MODEL_ACCESS_ICON_SELECTOR})`),
    )) {
      inheritedSvg.remove();
    }
    markRemainingInheritedIconHosts(root, labelElement);
    return;
  }

  // Older shells render the clock glyph through a textless span/div (often a
  // CSS mask or pseudo-element) immediately before the label branch. Replacing
  // that complete sibling, rather than adding a second SVG, guarantees the
  // cloned Automation clock cannot remain visible.
  let branch: HTMLElement = labelElement;
  while (branch !== root && branch.parentElement) {
    const parent = branch.parentElement;
    const siblings = Array.from(parent.children);
    const branchIndex = siblings.indexOf(branch);
    for (let index = branchIndex - 1; index >= 0; index -= 1) {
      const candidate = siblings[index];
      if (
        candidate instanceof HTMLElement &&
        !candidate.contains(labelElement) &&
        compactText(candidate.textContent) === ""
      ) {
        candidate.replaceWith(replacement);
        markRemainingInheritedIconHosts(root, labelElement);
        return;
      }
    }
    branch = parent;
  }

  // A new official layout may omit an icon placeholder. Inserting beside the
  // exact text leaf preserves the action clone while still displaying the
  // settings-page icon; unknown overall layouts already fail closed earlier.
  labelElement.insertAdjacentElement("beforebegin", replacement);
  markRemainingInheritedIconHosts(root, labelElement);
}

function markRemainingInheritedIconHosts(root: HTMLElement, labelElement: HTMLElement): void {
  for (const element of [root, ...Array.from(root.querySelectorAll<HTMLElement>("*"))]) {
    if (
      element.matches(MODEL_ACCESS_ICON_SELECTOR) ||
      element.closest(MODEL_ACCESS_ICON_SELECTOR) ||
      element.contains(labelElement) ||
      compactText(element.textContent) !== ""
    ) {
      continue;
    }
    element.dataset.codexppModelAccessInheritedGlyphHost = "true";
  }
}

function ensureModelAccessSidebarIconStyle(): void {
  if (document.getElementById(MODEL_ACCESS_ICON_STYLE_ID)) return;
  const style = document.createElement("style");
  style.id = MODEL_ACCESS_ICON_STYLE_ID;
  style.textContent = `
${MODEL_ACCESS_ENTRY_SELECTOR}[data-codexpp-model-access-inherited-glyph-host]::before,
${MODEL_ACCESS_ENTRY_SELECTOR}[data-codexpp-model-access-inherited-glyph-host]::after,
${MODEL_ACCESS_ENTRY_SELECTOR} [data-codexpp-model-access-inherited-glyph-host]::before,
${MODEL_ACCESS_ENTRY_SELECTOR} [data-codexpp-model-access-inherited-glyph-host]::after {
  content: none !important;
  display: none !important;
  background-image: none !important;
  -webkit-mask-image: none !important;
  mask-image: none !important;
}
${MODEL_ACCESS_ENTRY_SELECTOR} [data-codexpp-model-access-inherited-glyph-host] {
  background-image: none !important;
  -webkit-mask-image: none !important;
  mask-image: none !important;
}
${MODEL_ACCESS_ENTRY_SELECTOR} ${MODEL_ACCESS_ICON_SELECTOR} {
  display: inline-block !important;
  width: 20px !important;
  min-width: 20px !important;
  height: 20px !important;
  flex: 0 0 20px !important;
  overflow: visible !important;
  color: currentColor !important;
  background: none !important;
  -webkit-mask-image: none !important;
  mask-image: none !important;
}
`;
  (document.head ?? document.documentElement).appendChild(style);
}

function verifyModelAccessSidebarIcon(entry: HTMLElement): void {
  const icons = Array.from(entry.querySelectorAll<SVGElement>(MODEL_ACCESS_ICON_SELECTOR));
  const icon = icons[0] ?? null;
  const paths = icon
    ? Array.from(icon.querySelectorAll("path")).map((path) => path.getAttribute("d") ?? "")
    : [];
  const expectedPaths = [
    "M10 3.25a6.75 6.75 0 1 0 0 13.5 6.75 6.75 0 0 0 0-13.5Z",
    "M6.6 10h6.8M10 6.6v6.8",
    "M4.6 7.75h10.8M4.6 12.25h10.8",
  ];
  const iconRect = icon?.getBoundingClientRect() ?? null;
  const inheritedSvgCount = entry.querySelectorAll<SVGElement>(
    `svg:not(${MODEL_ACCESS_ICON_SELECTOR})`,
  ).length;
  let inheritedGlyphCount = 0;
  const inheritedGlyphHosts = [
    entry,
    ...Array.from(
      entry.querySelectorAll<HTMLElement>("[data-codexpp-model-access-inherited-glyph-host]"),
    ),
  ].filter((host) => host.hasAttribute("data-codexpp-model-access-inherited-glyph-host"));
  for (const host of inheritedGlyphHosts) {
    const ownStyle = window.getComputedStyle(host);
    const ownMask =
      ownStyle.getPropertyValue("-webkit-mask-image") ||
      ownStyle.getPropertyValue("mask-image");
    if ((ownStyle.backgroundImage && ownStyle.backgroundImage !== "none") || (ownMask && ownMask !== "none")) {
      inheritedGlyphCount += 1;
    }
    for (const pseudo of ["::before", "::after"]) {
      const pseudoStyle = window.getComputedStyle(host, pseudo);
      const pseudoContent = pseudoStyle.content;
      const pseudoMask =
        pseudoStyle.getPropertyValue("-webkit-mask-image") ||
        pseudoStyle.getPropertyValue("mask-image");
      if (
        pseudoStyle.display !== "none" &&
        (
          (pseudoContent && !/^(?:none|normal|""|'')$/i.test(pseudoContent)) ||
          (pseudoStyle.backgroundImage && pseudoStyle.backgroundImage !== "none") ||
          (pseudoMask && pseudoMask !== "none")
        )
      ) {
        inheritedGlyphCount += 1;
      }
    }
  }
  const ok =
    icons.length === 1 &&
    inheritedSvgCount === 0 &&
    inheritedGlyphCount === 0 &&
    paths.length === expectedPaths.length &&
    paths.every((path, index) => path === expectedPaths[index]) &&
    Boolean(iconRect && iconRect.width >= 16 && iconRect.height >= 16);
  entry.dataset.codexppModelAccessIconStatus = ok ? "ok" : "failed";
  preloadLog("model access main sidebar icon verified", {
    status: ok ? "ok" : "failed",
    dedicatedIconCount: icons.length,
    inheritedSvgCount,
    inheritedGlyphCount,
    pathMatch: paths.length === expectedPaths.length &&
      paths.every((path, index) => path === expectedPaths[index]),
    rendered: Boolean(iconRect && iconRect.width >= 16 && iconRect.height >= 16),
  });
}

function isVisibleSidebarElement(element: HTMLElement): boolean {
  const rect = element.getBoundingClientRect();
  if (rect.width <= 0 || rect.height <= 0) return false;
  if (rect.left < -2 || rect.left >= Math.min(480, window.innerWidth * 0.48)) return false;
  if (rect.top < 24 || rect.top >= window.innerHeight) return false;
  const style = window.getComputedStyle(element);
  return style.display !== "none" && style.visibility !== "hidden" && style.opacity !== "0";
}

function isLooselyVisibleSidebarElement(element: HTMLElement): boolean {
  const rect = element.getBoundingClientRect();
  if (rect.width <= 0 || rect.height <= 0) return false;
  const style = window.getComputedStyle(element);
  return style.display !== "none" && style.visibility !== "hidden";
}

function compactText(value: string | null): string {
  return String(value ?? "").replace(/\s+/g, " ").trim();
}

function sameLabel(left: string, right: string): boolean {
  return compactText(left).toLowerCase() === compactText(right).toLowerCase();
}

function preloadLog(message: string, detail: unknown): void {
  try {
    ipcRenderer.send(
      "codexpp:preload-log",
      "info",
      `[model-access-sidebar] ${message} ${JSON.stringify(detail)}`.slice(0, 1_200),
    );
  } catch {}
}

function logMiss(
  reason: string,
  actionables: Array<{ element: HTMLElement; label: string }>,
  sections: Array<{ element: HTMLElement; label: string }>,
): void {
  const detail = {
    reason,
    executable: process.execPath.split(/[\\/]/).pop() ?? "",
    actionables: actionables.map((entry) => entry.label).slice(0, 20),
    sections: sections.map((entry) => entry.label).slice(0, 12),
  };
  const fingerprint = JSON.stringify(detail);
  if (fingerprint === lastMissFingerprint) return;
  lastMissFingerprint = fingerprint;
  preloadLog("model access main sidebar entry skipped", detail);
}
