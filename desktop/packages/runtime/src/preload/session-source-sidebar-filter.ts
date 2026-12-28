import { ipcRenderer } from "electron";
import { planCodexProjectExpansionDrain } from "../codex-session-visibility";

const SESSION_SOURCE_SNAPSHOT_CHANNEL = "codexpp:get-session-sidebar-visibility";
const SESSION_SOURCE_CHANGED_CHANNEL = "codexpp:session-sidebar-visibility-changed";
const HIDDEN_MARKER = "data-codexpp-session-source-hidden";
const PREVIOUS_DISPLAY_MARKER = "data-codexpp-session-source-previous-display";
const PREVIOUS_DISPLAY_PRIORITY_MARKER = "data-codexpp-session-source-previous-display-priority";
const PREVIOUS_ARIA_HIDDEN_MARKER = "data-codexpp-session-source-previous-aria-hidden";
const PROJECT_LIST_ID_ATTRIBUTE = "data-app-action-sidebar-project-list-id";
const PROJECT_EXPANSION_MAX_STEPS = 64;
const PROJECT_EXPANSION_SETTLE_MS = 180;
const PROJECT_EXPANSION_MAX_UNCHANGED_POLLS = 50;
const UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/iu;
const THREAD_ID_ATTRIBUTES = [
  "data-thread-id",
  "data-thread_id",
  "data-conversation-id",
  "data-conversation_id",
  "data-app-action-sidebar-thread-id",
] as const;
const THREAD_LINK_SELECTOR = [
  "a[href]",
  "button",
  '[role="link"]',
  '[role="button"]',
  "[data-thread-id]",
  "[data-conversation-id]",
  "[data-app-action-sidebar-thread-id]",
].join(",");

type SidebarVisibilitySnapshot = {
  schemaVersion?: unknown;
  activeSource?: unknown;
  hiddenThreadIds?: unknown;
};

let started = false;
let observer: MutationObserver | null = null;
let scanTimer: number | null = null;
let hiddenThreadIds = new Set<string>();
let snapshotRequest = 0;
let automaticProjectExpansionClick = false;
const projectExpansionTimers = new Map<string, number>();

/**
 * Remove only exact, source-partitioned thread identities from the official
 * cached sidebar.  The source snapshot is supplied asynchronously by main;
 * this path never opens SQLite and never matches a title or project name.
 */
export function startCodexSessionSidebarVisibilityFilter(): void {
  if (started) return;
  started = true;
  const refreshSnapshot = (): void => {
    const request = ++snapshotRequest;
    void ipcRenderer.invoke(SESSION_SOURCE_SNAPSHOT_CHANNEL)
      .then((value: unknown) => {
        if (request !== snapshotRequest) return;
        const snapshot = value && typeof value === "object"
          ? value as SidebarVisibilitySnapshot
          : null;
        const ids = Array.isArray(snapshot?.hiddenThreadIds)
          ? snapshot.hiddenThreadIds
              .filter((id): id is string => typeof id === "string")
              .map(normalizeThreadId)
              .filter((id): id is string => Boolean(id))
          : [];
        hiddenThreadIds = new Set(ids);
        scanAndHideSidebarThreads(document);
      })
      .catch(() => {
        // Source isolation is best-effort at the renderer boundary.  Main still
        // filters app-server responses and blocks inactive route restoration.
      });
  };
  refreshSnapshot();
  ipcRenderer.on(SESSION_SOURCE_CHANGED_CHANNEL, refreshSnapshot);
  observer = new MutationObserver((records) => {
    records = records.filter((record) => record.attributeName !== "style" || (
      record.target instanceof Element && record.target.hasAttribute(HIDDEN_MARKER)
    ));
    // Chat messages and streaming tool output mutate the document constantly.
    // The source filter only owns the sidebar, so do not rescan the entire
    // renderer for mutations outside a navigation/project/thread subtree.
    records = records.filter(isSidebarVisibilityMutation);
    if (!records.some((record) => (
      record.addedNodes.length > 0 ||
      record.type === "attributes" ||
      record.type === "characterData"
    ))) return;
    scanAndHideMutationRecords(records);
    scheduleScan(120);
  });
  observer.observe(document.documentElement, {
    childList: true,
    subtree: true,
    attributes: true,
    attributeFilter: ["href", ...THREAD_ID_ATTRIBUTES, "style"],
    characterData: true,
  });
  document.addEventListener("click", blockInactiveSidebarThread, true);
  document.addEventListener("auxclick", blockInactiveSidebarThread, true);
  document.addEventListener("keydown", blockInactiveSidebarThread, true);
  document.addEventListener("click", handleProjectExpansionClick, true);
}

function isSidebarVisibilityMutation(record: MutationRecord): boolean {
  const target = record.target instanceof Element ? record.target : record.target.parentElement;
  if (target && (
    target.matches(THREAD_LINK_SELECTOR) ||
    target.closest(THREAD_LINK_SELECTOR) ||
    target.matches(`[${PROJECT_LIST_ID_ATTRIBUTE}]`) ||
    target.closest(`[${PROJECT_LIST_ID_ATTRIBUTE}]`) ||
    target.closest("nav,aside,[role='navigation']")
  )) return true;
  for (const node of Array.from(record.addedNodes)) {
    if (!(node instanceof Element)) continue;
    if (
      node.matches(THREAD_LINK_SELECTOR) ||
      node.querySelector(THREAD_LINK_SELECTOR) ||
      node.matches(`[${PROJECT_LIST_ID_ATTRIBUTE}]`) ||
      node.querySelector(`[${PROJECT_LIST_ID_ATTRIBUTE}]`) ||
      node.closest("nav,aside,[role='navigation']")
    ) return true;
  }
  return false;
}

function normalizeThreadId(value: string): string | null {
  const trimmed = value.trim().replace(/^local:/iu, "");
  return UUID_PATTERN.test(trimmed) ? trimmed.toLowerCase() : null;
}

function scheduleScan(delayMs: number): void {
  if (scanTimer !== null) return;
  scanTimer = window.setTimeout(() => {
    scanTimer = null;
    scanAndHideSidebarThreads(document);
  }, delayMs);
}

function scanAndHideMutationRecords(records: MutationRecord[]): void {
  const roots = new Set<Element>();
  for (const record of records) {
    if (record.target instanceof Element) roots.add(record.target);
    else if (record.target.parentElement) roots.add(record.target.parentElement);
    for (const node of Array.from(record.addedNodes)) {
      if (node instanceof Element) roots.add(node);
      else if (node.parentElement) roots.add(node.parentElement);
    }
  }
  for (const root of roots) scanAndHideSidebarThreads(root);
}

function scanAndHideSidebarThreads(root: ParentNode): void {
  const candidates = new Set<Element>();
  if (root instanceof Element) {
    if (root.matches(THREAD_LINK_SELECTOR)) candidates.add(root);
    const containingThread = root.closest(THREAD_LINK_SELECTOR);
    if (containingThread) candidates.add(containingThread);
  }
  for (const candidate of Array.from(root.querySelectorAll(THREAD_LINK_SELECTOR))) {
    candidates.add(candidate);
  }
  for (const candidate of candidates) {
    const threadId = threadIdFromElement(candidate);
    if (!threadId) continue;
    const row = sidebarRowElement(candidate);
    if (hiddenThreadIds.has(threadId)) {
      hideSidebarRow(row, threadId);
    } else if (row.hasAttribute(HIDDEN_MARKER)) {
      restoreSidebarRow(row);
    }
  }
}

function blockInactiveSidebarThread(event: MouseEvent | KeyboardEvent): void {
  if (!(event.target instanceof Element)) return;
  if (event.type === "keydown" && !["Enter", " "].includes((event as KeyboardEvent).key)) return;
  const candidate = event.target.closest(THREAD_LINK_SELECTOR);
  const row = candidate ? sidebarRowElement(candidate) : null;
  const threadId = row ? threadIdFromElement(row) ?? (candidate && threadIdFromElement(candidate)) : null;
  if (!threadId || !hiddenThreadIds.has(threadId)) return;
  hideSidebarRow(row!, threadId);
  event.preventDefault();
  event.stopImmediatePropagation();
}

function handleProjectExpansionClick(event: MouseEvent): void {
  if (automaticProjectExpansionClick || !(event.target instanceof Element)) return;
  const button = event.target.closest<HTMLButtonElement>("button");
  const projectList = button ? projectListForExpansionButton(button) : null;
  if (!button || !projectList) return;
  const projectListId = projectList.getAttribute(PROJECT_LIST_ID_ATTRIBUTE)?.trim();
  if (!projectListId) return;
  const rowCount = projectList.querySelectorAll("[data-app-action-sidebar-thread-row]").length;
  scheduleProjectExpansionDrain(projectListId, rowCount, 0, 0);
}

function projectListForExpansionButton(button: HTMLButtonElement): HTMLElement | null {
  if (button.closest("[data-app-action-sidebar-thread-row]")) return null;
  // 6511 retains the same button after the final page, but changes its action
  // to Show less. Never interpret that collapse action as another page.
  const label = (button.getAttribute("aria-label") || button.textContent || "").trim();
  if (!/^(?:Show more|Load more|显示更多|展开显示|加载更多)$/iu.test(label)) return null;
  const projectList = button.closest<HTMLElement>(`[${PROJECT_LIST_ID_ATTRIBUTE}]`);
  if (!projectList) return null;
  const listItem = button.closest<HTMLElement>('[role="listitem"]');
  return listItem?.parentElement?.getAttribute("role") === "list" ? projectList : null;
}

function scheduleProjectExpansionDrain(
  projectListId: string,
  previousRowCount: number,
  step: number,
  unchangedPolls: number,
): void {
  const previousTimer = projectExpansionTimers.get(projectListId);
  if (previousTimer !== undefined) window.clearTimeout(previousTimer);
  const timer = window.setTimeout(() => {
    projectExpansionTimers.delete(projectListId);
    continueProjectExpansionDrain(projectListId, previousRowCount, step, unchangedPolls);
  }, PROJECT_EXPANSION_SETTLE_MS);
  projectExpansionTimers.set(projectListId, timer);
}

function continueProjectExpansionDrain(
  projectListId: string,
  previousRowCount: number,
  step: number,
  unchangedPolls: number,
): void {
  const projectList = Array.from(
    document.querySelectorAll<HTMLElement>(`[${PROJECT_LIST_ID_ATTRIBUTE}]`),
  ).find((element) => element.getAttribute(PROJECT_LIST_ID_ATTRIBUTE)?.trim() === projectListId);
  if (!projectList) return;
  scanAndHideSidebarThreads(projectList);
  const rowCount = projectList.querySelectorAll("[data-app-action-sidebar-thread-row]").length;
  const button = Array.from(projectList.querySelectorAll<HTMLButtonElement>("button"))
    .find((candidate) => projectListForExpansionButton(candidate) === projectList);
  const action = planCodexProjectExpansionDrain({
    previousRowCount,
    currentRowCount: rowCount,
    step,
    maxSteps: PROJECT_EXPANSION_MAX_STEPS,
    unchangedPolls,
    maxUnchangedPolls: PROJECT_EXPANSION_MAX_UNCHANGED_POLLS,
    continuationButtonPresent: Boolean(button),
    continuationButtonDisabled: Boolean(button?.disabled || button?.getAttribute("aria-disabled") === "true"),
  });
  if (action === "stop") return;
  if (action === "wait") {
    scheduleProjectExpansionDrain(projectListId, previousRowCount, step, unchangedPolls + 1);
    return;
  }
  if (!button) return;
  automaticProjectExpansionClick = true;
  try {
    button.click();
  } finally {
    automaticProjectExpansionClick = false;
  }
  scheduleProjectExpansionDrain(projectListId, rowCount, step + 1, 0);
}

function threadIdFromElement(element: Element): string | null {
  for (const attribute of THREAD_ID_ATTRIBUTES) {
    const value = element.getAttribute(attribute);
    const id = value ? normalizeThreadId(value) : null;
    if (id) return id;
  }
  const href = element.getAttribute("href");
  if (!href) return null;
  const match = href.match(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/iu);
  return match ? normalizeThreadId(match[0]) : null;
}

function sidebarRowElement(element: Element): HTMLElement {
  const modernRow = element.closest("[data-app-action-sidebar-thread-row]");
  if (modernRow) return modernRow as HTMLElement;
  const interactive = element.closest('a,button,[role="link"],[role="button"]');
  const explicitRow = element.closest(
    "[data-thread-id],[data-conversation-id],[data-app-action-sidebar-thread-id],[data-app-action-sidebar-thread-row],li",
  );
  return (explicitRow ?? interactive ?? element) as HTMLElement;
}

function hideSidebarRow(row: HTMLElement, threadId: string): void {
  if (!row.hasAttribute(HIDDEN_MARKER)) {
    row.setAttribute(PREVIOUS_ARIA_HIDDEN_MARKER, row.getAttribute("aria-hidden") ?? "absent");
    row.setAttribute("aria-hidden", "true");
    row.setAttribute(PREVIOUS_DISPLAY_MARKER, row.style.getPropertyValue("display"));
    row.setAttribute(PREVIOUS_DISPLAY_PRIORITY_MARKER, row.style.getPropertyPriority("display"));
  }
  if (row.style.getPropertyValue("display") !== "none" || row.style.getPropertyPriority("display") !== "important") {
    row.style.setProperty("display", "none", "important");
  }
  // The marker stores the exact UUID; dataset and setAttribute address the
  // same attribute, so it must never also be treated as a boolean flag.
  if (row.getAttribute(HIDDEN_MARKER) !== threadId) row.setAttribute(HIDDEN_MARKER, threadId);
}

function restoreSidebarRow(row: HTMLElement): void {
  const previousDisplay = row.getAttribute(PREVIOUS_DISPLAY_MARKER) ?? "";
  const previousPriority = row.getAttribute(PREVIOUS_DISPLAY_PRIORITY_MARKER) ?? "";
  const previousAriaHidden = row.getAttribute(PREVIOUS_ARIA_HIDDEN_MARKER);
  row.style.removeProperty("display");
  if (previousDisplay) row.style.setProperty("display", previousDisplay, previousPriority);
  if (previousAriaHidden !== null && previousAriaHidden !== "absent") row.setAttribute("aria-hidden", previousAriaHidden);
  else row.removeAttribute("aria-hidden");
  row.removeAttribute(HIDDEN_MARKER);
  row.removeAttribute(PREVIOUS_DISPLAY_MARKER);
  row.removeAttribute(PREVIOUS_DISPLAY_PRIORITY_MARKER);
  row.removeAttribute(PREVIOUS_ARIA_HIDDEN_MARKER);
}
