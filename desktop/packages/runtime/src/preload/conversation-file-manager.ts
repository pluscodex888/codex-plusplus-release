import { ipcRenderer } from "electron";

const OPEN_CHANNEL = "codexpp:open-conversation-file-manager-v1";
const CHANGED_CHANNEL = "codexpp:conversation-files-changed-v1";
const ROOT_ID = "codexpp-conversation-file-manager-v1";
const PAGE_SIZE_OPTIONS = [20, 50, 100] as const;
const DEFAULT_PAGE_SIZE = 20;

let closeActiveFileManager: (() => void) | null = null;
let refreshActiveFileManager: (() => void) | null = null;
let refreshEventTimer: ReturnType<typeof setTimeout> | null = null;

type AssetKind = "image" | "file";
type Direction = "received" | "sent" | "unknown";
type FileCategory = "all" | "image" | "pdf" | "text" | "document" | "other";

interface FileRecordV1 {
  schema: "codexpp-conversation-file-v1";
  sourceId: string;
  sourceLabel: string;
  projectName: string | null;
  threadId: string;
  threadTitle: string | null;
  turnId: string | null;
  assetName: string;
  sha256: string;
  mediaType: string;
  assetKind: AssetKind;
  direction: Direction;
  sizeBytes: number;
  localPath: string;
  createdAt: string;
  updatedAt: string;
}

interface FileListV1 {
  schema: "codexpp-conversation-file-list-v1";
  sourceId: string;
  sourceLabel: string;
  totalCount: number;
  records: FileRecordV1[];
}

interface FileManagerState {
  records: FileRecordV1[];
  totalCount: number;
  pageSize: number;
  refreshGeneration: number;
  loading: boolean;
  sourceLabel: string;
  category: FileCategory;
  project: string;
  thread: string;
  includeSent: boolean;
  query: string;
  page: number;
  selected: Set<string>;
  highlighted: Set<string>;
  initialized: boolean;
  disposed: boolean;
}

export function startConversationFileManager(): void {
  ipcRenderer.on(OPEN_CHANNEL, (_event, payload: unknown) => {
    const standalone = Boolean(payload && typeof payload === "object"
      && (payload as Record<string, unknown>).standalone === true);
    void openConversationFileManager(standalone);
  });
  ipcRenderer.on(CHANGED_CHANNEL, () => {
    if (!refreshActiveFileManager || refreshEventTimer) return;
    refreshEventTimer = setTimeout(() => {
      refreshEventTimer = null;
      refreshActiveFileManager?.();
    }, 120);
  });
  document.addEventListener("keydown", (event) => {
    if (event.altKey && event.shiftKey && event.key.toLowerCase() === "a") {
      event.preventDefault();
      event.stopPropagation();
      void ipcRenderer.invoke("codexpp:open-conversation-file-manager-window-v1");
    }
  }, true);
}

async function openConversationFileManager(standalone = false): Promise<void> {
  closeActiveFileManager?.();
  const state: FileManagerState = {
    records: [],
    totalCount: 0,
    pageSize: DEFAULT_PAGE_SIZE,
    refreshGeneration: 0,
    loading: true,
    sourceLabel: "当前渠道",
    category: "image",
    project: "all",
    thread: "all",
    includeSent: false,
    query: "",
    page: 1,
    selected: new Set<string>(),
    highlighted: new Set<string>(),
    initialized: false,
    disposed: false,
  };
  const overlay = document.createElement("div");
  overlay.id = ROOT_ID;
  overlay.style.cssText = standalone
    ? "position:fixed;inset:0;z-index:2147483605;background:var(--main-surface-primary,#fff);display:flex;align-items:stretch;justify-content:stretch;padding:0"
    : "position:fixed;inset:0;z-index:2147483605;background:rgba(0,0,0,.46);display:flex;align-items:center;justify-content:center;padding:24px";
  const panel = document.createElement("section");
  panel.style.cssText = standalone
    ? "width:100%;height:100%;display:flex;flex-direction:column;overflow:hidden;background:var(--main-surface-primary,#fff);color:var(--text-primary,#111)"
    : "width:min(1120px,96vw);height:min(780px,92vh);display:flex;flex-direction:column;overflow:hidden;border:1px solid var(--border-default,rgba(127,127,127,.25));border-radius:18px;background:var(--main-surface-primary,#fff);color:var(--text-primary,#111);box-shadow:0 24px 70px rgba(0,0,0,.32)";
  overlay.appendChild(panel);
  let closed = false;
  const close = () => {
    if (closed) return;
    closed = true;
    state.disposed = true;
    state.records.length = 0;
    state.selected.clear();
    state.highlighted.clear();
    refreshActiveFileManager = null;
    if (refreshEventTimer) clearTimeout(refreshEventTimer);
    refreshEventTimer = null;
    document.removeEventListener("keydown", onEscape, true);
    document.querySelectorAll("[data-codexpp-file-manager-child]").forEach(node => node.remove());
    panel.replaceChildren();
    overlay.remove();
    if (closeActiveFileManager === close) closeActiveFileManager = null;
    if (standalone) window.close();
  };
  overlay.addEventListener("click", event => { if (event.target === overlay) close(); });
  const onEscape = (event: KeyboardEvent) => {
    if (event.key !== "Escape") return;
    document.removeEventListener("keydown", onEscape, true);
    close();
  };
  document.addEventListener("keydown", onEscape, true);
  document.body.appendChild(overlay);
  closeActiveFileManager = close;
  refreshActiveFileManager = () => void refreshFileManager(panel, state, close);
  renderFileManager(panel, state, close);
  await refreshFileManager(panel, state, close);
}

async function refreshFileManager(panel: HTMLElement, state: FileManagerState, close: () => void): Promise<void> {
  const requestGeneration = ++state.refreshGeneration;
  state.loading = true;
  try {
    const result = await ipcRenderer.invoke("codexpp:list-conversation-files-v1", {
      offset: (state.page - 1) * state.pageSize,
      limit: state.pageSize,
      category: state.category,
      project: state.project,
      thread: state.thread,
      includeSent: state.includeSent,
      query: state.query,
    }) as FileListV1;
    if (state.disposed || requestGeneration !== state.refreshGeneration) return;
    const previousKeys = new Set(state.records.map(identityKey));
    const nextRecords = Array.isArray(result?.records) ? result.records.filter(validRecord) : [];
    const insertedKeys = state.initialized
      ? nextRecords.filter(record => !previousKeys.has(identityKey(record))).map(identityKey)
      : [];
    state.records = nextRecords;
    state.totalCount = Number.isSafeInteger(result?.totalCount) ? Math.max(0, result.totalCount) : nextRecords.length;
    state.initialized = true;
    if (insertedKeys.length) {
      state.page = 1;
      state.highlighted = new Set(insertedKeys);
      for (const key of insertedKeys) state.selected.add(key);
    }
    state.sourceLabel = typeof result?.sourceLabel === "string" ? result.sourceLabel : "当前渠道";
    state.selected = new Set([...state.selected].filter(key => state.records.some(record => identityKey(record) === key)));
    clampPage(state);
    renderFileManager(panel, state, close);
  } catch (error) {
    if (requestGeneration === state.refreshGeneration) {
      renderFileManager(panel, state, close, String(error instanceof Error ? error.message : error));
    }
  } finally {
    if (requestGeneration === state.refreshGeneration) {
      state.loading = false;
      if (!state.disposed) renderFileManager(panel, state, close);
    }
  }
}

function renderFileManager(panel: HTMLElement, state: FileManagerState, close: () => void, error = ""): void {
  if (state.disposed) return;
  panel.replaceChildren();
  const header = element("header", "display:flex;align-items:center;gap:14px;padding:14px 18px;border-bottom:1px solid var(--border-default,rgba(127,127,127,.2));-webkit-app-region:no-drag;pointer-events:auto");
  const titles = element("div", "min-width:0;flex:1");
  const title = element("div", "font-size:20px;font-weight:650", "文件管理（增强版专用）");
  const subtitle = element("div", "margin-top:3px;font-size:12px;color:var(--text-secondary,#666)", "Codex汉化增强版 · 仅显示当前模型渠道的项目和会话");
  titles.append(title, subtitle);
  const refresh = button("刷新", () => void refreshFileManager(panel, state, close));
  const filter = button("筛选", () => showFilterDialog(panel, state, close));
  const closeButton = button("关闭", close);
  header.append(titles, filter, refresh, closeButton);
  panel.appendChild(header);
  const controls = element("div", "display:grid;grid-template-columns:minmax(240px,1fr) auto;gap:10px;align-items:center;padding:14px 22px 10px");
  const search = document.createElement("input");
  search.type = "search";
  search.placeholder = "搜索文件、项目或会话";
  search.value = state.query;
  search.style.cssText = inputStyle();
  search.addEventListener("input", () => {
    state.query = search.value;
    state.page = 1;
    state.selected.clear();
    renderFileManager(panel, state, close);
    window.setTimeout(() => {
      if (!state.disposed && search.value === state.query) void refreshFileManager(panel, state, close);
    }, 180);
  });
  const filterSummary = element("div", "font-size:12px;color:var(--text-secondary,#666);white-space:nowrap", `${state.project === "all" ? "全部项目" : state.project} · ${state.thread === "all" ? "全部会话" : (state.records.find(record => record.threadId === state.thread)?.threadTitle || state.thread)}`);
  controls.append(search, filterSummary);
  panel.appendChild(controls);
  const categories: Array<[FileCategory, string]> = [["all", "全部"], ["image", "图片"], ["pdf", "PDF"], ["text", "文本"], ["document", "文档"], ["other", "其他"]];
  const categoryBar = element("div", "display:flex;gap:7px;flex-wrap:wrap;padding:0 22px 12px");
  for (const [value, label] of categories) categoryBar.appendChild(tabButton(label, state.category === value, () => {
    state.category = value; state.page = 1; state.selected.clear(); renderFileManager(panel, state, close); void refreshFileManager(panel, state, close);
  }));
  panel.appendChild(categoryBar);

  const body = element("div", "min-height:0;flex:1;overflow:auto;padding:0 22px 24px");
  if (error) body.appendChild(notice(error, true));
  const visible = visibleRecords(state);
  const pageCount = Math.max(1, Math.ceil(state.totalCount / state.pageSize));
  state.page = Math.min(Math.max(1, state.page), pageCount);
  const pageRecords = visible;
  const selectedOnPage = pageRecords.filter(record => state.selected.has(identityKey(record))).length;
  const toolbar = element("div", "display:flex;align-items:center;gap:8px;flex-wrap:wrap;margin-bottom:10px");
  const pageSize = selectControl("每页数量", PAGE_SIZE_OPTIONS.map(value => ({ value: String(value), label: String(value) })), String(state.pageSize), value => {
    state.pageSize = Number(value);
    state.page = 1;
    state.selected.clear();
    renderFileManager(panel, state, close);
    void refreshFileManager(panel, state, close);
  });
  pageSize.style.width = "auto";
  const selectPage = button(selectedOnPage === pageRecords.length && pageRecords.length ? "取消全选本页" : "全选本页", () => {
    const shouldSelect = selectedOnPage !== pageRecords.length;
    for (const record of pageRecords) {
      if (shouldSelect) state.selected.add(identityKey(record));
      else state.selected.delete(identityKey(record));
    }
    renderFileManager(panel, state, close);
  });
  selectPage.disabled = pageRecords.length === 0;
  const batchDelete = button(`删除已选 (${state.selected.size})`, () => void deleteSelectedFiles(panel, state, close));
  batchDelete.disabled = state.selected.size === 0;
  const batchCopy = button(`复制已选 (${state.selected.size})`, () => void transferSelectedFiles("copy", panel, state, close));
  batchCopy.disabled = state.selected.size === 0;
  const batchCut = button(`剪切已选 (${state.selected.size})`, () => void transferSelectedFiles("cut", panel, state, close));
  batchCut.disabled = state.selected.size === 0;
  const pageLabel = element("span", "margin-left:auto;font-size:12px;color:var(--text-secondary,#666)", `page ${state.page}/${pageCount} · ${state.totalCount} files`);
  const previous = button("上一页", () => { state.page = Math.max(1, state.page - 1); state.selected.clear(); renderFileManager(panel, state, close); void refreshFileManager(panel, state, close); });
  previous.disabled = state.page <= 1;
  const next = button("下一页", () => { state.page = Math.min(pageCount, state.page + 1); state.selected.clear(); renderFileManager(panel, state, close); void refreshFileManager(panel, state, close); });
  next.disabled = state.page >= pageCount;
  toolbar.append(pageSize, selectPage, batchCopy, batchCut, batchDelete, pageLabel, previous, next);
  body.appendChild(toolbar);
  if (state.loading && !state.initialized) {
    body.appendChild(notice("正在加载文件…"));
  } else if (!visible.length) {
    body.appendChild(notice("当前筛选下暂无文件。进入会话后，图片和文件会按项目与会话自动汇总到这里。"));
  } else {
    body.appendChild(groupBlock(`${categoryLabel(state.category)} · 共 ${visible.length} · 本页 ${pageRecords.length}`, pageRecords, panel, state, close));
  }
  panel.appendChild(body);
}

function showFilterDialog(panel: HTMLElement, state: FileManagerState, close: () => void): void {
  const overlay = element("div", "position:fixed;inset:0;z-index:2147483607;display:flex;align-items:center;justify-content:center;background:rgba(0,0,0,.32);padding:20px");
  overlay.dataset.codexppFileManagerChild = "true";
  const sheet = element("section", "width:min(560px,94vw);padding:18px;border-radius:15px;background:var(--main-surface-primary,#fff);color:var(--text-primary,#111);box-shadow:0 20px 60px rgba(0,0,0,.3)");
  sheet.appendChild(element("div", "font-size:17px;font-weight:650", "筛选文件"));
  sheet.appendChild(element("div", "margin-top:16px;margin-bottom:6px;font-size:12px;color:var(--text-secondary,#666)", "一级分类 · 项目"));
  const projects = unique(state.records.map(projectKey));
  const projectSelect = selectControl("全部项目", projects.map(value => ({ value, label: value })), state.project, value => {
    state.project = value;
    state.thread = "all";
    refreshThreads();
  });
  sheet.appendChild(projectSelect);
  sheet.appendChild(element("div", "margin-top:14px;margin-bottom:6px;font-size:12px;color:var(--text-secondary,#666)", "二级分类 · 会话"));
  const threadSlot = element("div", "");
  sheet.appendChild(threadSlot);
  const refreshThreads = () => {
    const available = unique(state.records
      .filter(record => state.project === "all" || projectKey(record) === state.project)
      .map(record => record.threadId));
    if (state.thread !== "all" && !available.includes(state.thread)) state.thread = "all";
    const select = selectControl("全部会话", available.map(value => ({
      value,
      label: state.records.find(record => record.threadId === value)?.threadTitle || value,
    })), state.thread, value => { state.thread = value; });
    threadSlot.replaceChildren(select);
  };
  refreshThreads();
  const sentLabel = element("label", "display:flex;align-items:center;gap:8px;margin-top:16px;font-size:13px;cursor:pointer");
  const sent = document.createElement("input");
  sent.type = "checkbox";
  sent.checked = state.includeSent;
  sent.addEventListener("change", () => { state.includeSent = sent.checked; });
  sentLabel.append(sent, document.createTextNode("显示我发送的文件"));
  sheet.appendChild(sentLabel);
  const actions = element("div", "display:flex;justify-content:flex-end;gap:8px;margin-top:20px");
  const dismiss = () => overlay.remove();
  actions.append(button("取消", dismiss), button("应用", () => {
    dismiss();
    state.page = 1;
    state.selected.clear();
    renderFileManager(panel, state, close);
    void refreshFileManager(panel, state, close);
  }));
  sheet.appendChild(actions);
  overlay.appendChild(sheet);
  overlay.addEventListener("click", event => { if (event.target === overlay) dismiss(); });
  document.body.appendChild(overlay);
}

function groupBlock(title: string, records: FileRecordV1[], panel: HTMLElement, state: FileManagerState, close: () => void): HTMLElement {
  const group = element("div", "margin-bottom:14px;border:1px solid var(--border-default,rgba(127,127,127,.2));border-radius:13px;overflow:hidden");
  group.appendChild(element("div", "padding:10px 13px;background:rgba(127,127,127,.07);font-size:13px;font-weight:600", `${title} · ${records.length}`));
  const grid = element("div", "display:grid;grid-template-columns:repeat(auto-fill,minmax(235px,1fr));gap:10px;padding:10px");
  for (const record of records) grid.appendChild(fileCard(record, panel, state, close));
  group.appendChild(grid);
  return group;
}

function fileCard(record: FileRecordV1, panel: HTMLElement, state: FileManagerState, close: () => void): HTMLElement {
  const key = identityKey(record);
  const highlighted = state.highlighted.has(key);
  const card = element("article", `position:relative;display:flex;min-width:0;gap:10px;padding:10px;border:${highlighted ? "2px solid rgba(37,99,235,.82)" : "1px solid var(--border-default,rgba(127,127,127,.18))"};border-radius:11px;background:${highlighted ? "rgba(37,99,235,.10)" : "rgba(127,127,127,.035)"};transition:border-color .16s ease,background .16s ease`);
  const select = document.createElement("input");
  select.type = "checkbox";
  select.checked = state.selected.has(identityKey(record));
  select.title = "选择文件";
  select.addEventListener("click", event => event.stopPropagation());
  select.addEventListener("change", () => {
    if (select.checked) state.selected.add(identityKey(record));
    else {
      state.selected.delete(identityKey(record));
      state.highlighted.delete(identityKey(record));
    }
    renderFileManager(panel, state, close);
  });
  const thumb = element("div", "width:54px;height:54px;flex:none;display:flex;align-items:center;justify-content:center;overflow:hidden;border-radius:9px;background:rgba(127,127,127,.1);font-size:24px", fileGlyph(record));
  if (record.assetKind === "image") {
    void ipcRenderer.invoke("codexpp:read-conversation-file-preview-v1", identity(record), "thumbnail").then((dataUrl: unknown) => {
      if (typeof dataUrl !== "string" || state.disposed || !card.isConnected) return;
      const image = document.createElement("img");
      image.src = dataUrl;
      image.alt = record.assetName;
      image.loading = "lazy";
      image.decoding = "async";
      image.style.cssText = "width:100%;height:100%;object-fit:cover";
      thumb.replaceChildren(image);
    }).catch(() => undefined);
  }
  const info = element("div", "min-width:0;flex:1");
  info.append(
    element("div", "overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:13px;font-weight:600", record.assetName),
    element("div", "margin-top:4px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:11px;color:var(--text-secondary,#666)", `${formatBytes(record.sizeBytes)} · ${record.direction === "sent" ? "我发送" : record.direction === "received" ? "收到" : "会话文件"}`),
    element("div", "margin-top:3px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:11px;color:var(--text-secondary,#666)", formatFileTime(record.updatedAt)),
  );
  const menu = button("⋯", () => showActionMenu(record, panel, state, close));
  menu.title = "文件操作";
  menu.style.cssText += ";align-self:flex-start;min-width:32px;padding:4px 7px";
  card.append(select, thumb, info, menu);
  card.addEventListener("dblclick", () => {
    if (record.assetKind === "image") void showImageDetail(record);
    else void performAction("open", record, panel, state, close);
  });
  return card;
}

async function showImageDetail(record: FileRecordV1): Promise<void> {
  const dataUrl = await ipcRenderer.invoke("codexpp:read-conversation-file-preview-v1", identity(record), "original");
  if (typeof dataUrl !== "string" || !dataUrl) return;
  const overlay = element("div", "position:fixed;inset:0;z-index:2147483610;display:flex;align-items:center;justify-content:center;padding:28px;background:rgba(0,0,0,.78)");
  const image = document.createElement("img");
  image.src = dataUrl;
  image.alt = record.assetName;
  image.style.cssText = "max-width:94vw;max-height:90vh;object-fit:contain;border-radius:10px;background:#fff";
  const close = button("关闭", () => overlay.remove());
  close.style.cssText += ";position:absolute;top:18px;right:18px;background:#fff;color:#111";
  overlay.append(image, close);
  overlay.addEventListener("click", event => { if (event.target === overlay) overlay.remove(); });
  document.body.appendChild(overlay);
}

function showActionMenu(record: FileRecordV1, panel: HTMLElement, state: FileManagerState, close: () => void): void {
  document.querySelector("[data-codexpp-file-action-menu]")?.remove();
  const overlay = element("div", "position:fixed;inset:0;z-index:2147483607;display:flex;align-items:center;justify-content:center;background:rgba(0,0,0,.28)");
  overlay.dataset.codexppFileActionMenu = "true";
  overlay.dataset.codexppFileManagerChild = "true";
  const menu = element("div", "width:min(380px,90vw);padding:16px;border-radius:14px;background:var(--main-surface-primary,#fff);box-shadow:0 18px 55px rgba(0,0,0,.32)");
  menu.appendChild(element("div", "margin-bottom:12px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:15px;font-weight:650", record.assetName));
  const actions: Array<[string, "open" | "reveal" | "copy" | "delete"]> = [
    ["打开", "open"], ["打开文件所在目录", "reveal"], ["复制", "copy"], ["删除", "delete"],
  ];
  for (const [label, action] of actions) {
    const actionButton = button(label, () => {
      overlay.remove();
      void performAction(action, record, panel, state, close);
    });
    actionButton.style.cssText += `;width:100%;margin-top:7px;text-align:left;${action === "delete" ? "color:#dc2626" : ""}`;
    menu.appendChild(actionButton);
  }
  overlay.appendChild(menu);
  overlay.addEventListener("click", event => { if (event.target === overlay) overlay.remove(); });
  document.body.appendChild(overlay);
}

async function performAction(action: "open" | "reveal" | "copy" | "delete", record: FileRecordV1, panel: HTMLElement, state: FileManagerState, close: () => void): Promise<void> {
  const channel = `codexpp:${action === "reveal" ? "reveal" : action}-conversation-file-v1`;
  try {
    const result = await ipcRenderer.invoke(channel, identity(record)) as { ok?: boolean; canceled?: boolean } | undefined;
    if (action === "delete" && result?.ok) await refreshFileManager(panel, state, close);
  } catch (error) {
    window.alert(String(error instanceof Error ? error.message : error));
  }
}

async function deleteSelectedFiles(panel: HTMLElement, state: FileManagerState, close: () => void): Promise<void> {
  const selected = state.records.filter(record => state.selected.has(identityKey(record))).slice(0, state.pageSize);
  if (!selected.length) return;
  try {
    const result = await ipcRenderer.invoke("codexpp:delete-conversation-files-v1", selected.map(identity)) as { canceled?: boolean; deleted?: number; failed?: number } | undefined;
    if (result?.canceled) return;
    state.selected.clear();
    await refreshFileManager(panel, state, close);
    if (result?.failed) window.alert(`已删除 ${result.deleted ?? 0} 个，${result.failed} 个删除失败。`);
  } catch (error) {
    window.alert(String(error instanceof Error ? error.message : error));
  }
}

async function transferSelectedFiles(
  mode: "copy" | "cut",
  panel: HTMLElement,
  state: FileManagerState,
  close: () => void,
): Promise<void> {
  const selected = state.records.filter(record => state.selected.has(identityKey(record))).slice(0, state.pageSize);
  if (!selected.length) return;
  try {
    const result = await ipcRenderer.invoke(
      `codexpp:${mode}-conversation-files-v1`,
      selected.map(identity),
    ) as { canceled?: boolean; copied?: number; moved?: number; failed?: number } | undefined;
    if (result?.canceled) return;
    const completed = mode === "copy" ? result?.copied ?? 0 : result?.moved ?? 0;
    if (mode === "cut") {
      state.selected.clear();
      await refreshFileManager(panel, state, close);
    }
    if (result?.failed) {
      window.alert(`${mode === "copy" ? "已复制" : "已剪切"} ${completed} 个，${result.failed} 个失败。`);
    }
  } catch (error) {
    window.alert(String(error instanceof Error ? error.message : error));
  }
}

function visibleRecords(state: FileManagerState): FileRecordV1[] {
  const needle = state.query.trim().toLocaleLowerCase();
  return state.records.filter(record => {
    if (!state.includeSent && record.direction === "sent") return false;
    if (state.project !== "all" && projectKey(record) !== state.project) return false;
    if (state.thread !== "all" && record.threadId !== state.thread) return false;
    if (state.category !== "all" && fileCategory(record) !== state.category) return false;
    return !needle || [record.assetName, record.projectName, record.threadTitle, record.localPath]
      .some(value => String(value ?? "").toLocaleLowerCase().includes(needle));
  });
}

function identity(record: FileRecordV1): object {
  return { sourceId: record.sourceId, threadId: record.threadId, sha256: record.sha256 };
}

function identityKey(record: FileRecordV1): string {
  return `${record.sourceId}\u0000${record.threadId}\u0000${record.sha256}`;
}

function formatFileTime(value: string): string {
  const timestamp = Date.parse(value);
  if (!Number.isFinite(timestamp)) return "时间未知";
  return new Intl.DateTimeFormat("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  }).format(timestamp);
}

function clampPage(state: FileManagerState): void {
  const pageCount = Math.max(1, Math.ceil(state.totalCount / state.pageSize));
  state.page = Math.min(Math.max(1, state.page), pageCount);
}

function projectKey(record: FileRecordV1): string { return record.projectName?.trim() || "未分组项目"; }
function unique(values: string[]): string[] { return [...new Set(values)].sort((a, b) => a.localeCompare(b, "zh-CN")); }

function fileCategory(record: FileRecordV1): FileCategory {
  if (record.assetKind === "image" || record.mediaType.startsWith("image/")) return "image";
  if (record.mediaType === "application/pdf" || record.assetName.toLowerCase().endsWith(".pdf")) return "pdf";
  if (record.mediaType.startsWith("text/") || /\.(txt|md|json|csv|log)$/i.test(record.assetName)) return "text";
  if (/\.(docx?|xlsx?|pptx?)$/i.test(record.assetName)) return "document";
  return "other";
}

function categoryLabel(category: FileCategory): string {
  return ({ all: "全部文件", image: "图片", pdf: "PDF", text: "文本", document: "文档", other: "其他" } as const)[category];
}

function fileGlyph(record: FileRecordV1): string {
  const category = fileCategory(record);
  return category === "image" ? "🖼" : category === "pdf" ? "PDF" : category === "document" ? "W" : category === "text" ? "TXT" : "📄";
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

function validRecord(value: unknown): value is FileRecordV1 {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const record = value as Partial<FileRecordV1>;
  return record.schema === "codexpp-conversation-file-v1"
    && typeof record.sourceId === "string" && typeof record.threadId === "string"
    && typeof record.assetName === "string" && typeof record.sha256 === "string"
    && typeof record.localPath === "string" && typeof record.sizeBytes === "number";
}

function element(tag: string, style: string, text?: string): HTMLElement {
  const node = document.createElement(tag);
  node.style.cssText = style;
  if (text !== undefined) node.textContent = text;
  return node;
}

function button(label: string, onClick: () => void): HTMLButtonElement {
  const node = document.createElement("button");
  node.type = "button";
  node.textContent = label;
  node.style.cssText = "border:1px solid var(--border-default,rgba(127,127,127,.28));border-radius:9px;background:rgba(127,127,127,.06);padding:10px 16px;min-width:56px;min-height:40px;color:inherit;cursor:pointer;font-size:13px;-webkit-app-region:no-drag;pointer-events:auto;user-select:none";
  node.addEventListener("mouseenter", () => {
    node.style.background = "rgba(127,127,127,.16)";
    node.style.borderColor = "rgba(127,127,127,.48)";
  });
  node.addEventListener("mouseleave", () => {
    node.style.background = "rgba(127,127,127,.06)";
    node.style.borderColor = "var(--border-default,rgba(127,127,127,.28))";
  });
  node.addEventListener("click", onClick);
  return node;
}

function tabButton(label: string, active: boolean, onClick: () => void): HTMLButtonElement {
  const node = button(label, onClick);
  if (active) {
    const keepActiveContrast = () => {
      // Do not derive the selected foreground from the host page surface
      // variables. Some official layouts expose both variables as nearly the
      // same gray, leaving the selected category unreadable. This compact
      // control owns an explicit high-contrast palette in both themes.
      node.style.background = "#111827";
      node.style.color = "#ffffff";
      node.style.borderColor = "transparent";
    };
    keepActiveContrast();
    // button() installs neutral hover handlers. Re-apply the selected palette
    // afterwards so a hovered active category never becomes light-on-light.
    node.addEventListener("mouseenter", keepActiveContrast);
    node.addEventListener("mouseleave", keepActiveContrast);
  }
  return node;
}

function inputStyle(): string {
  return "width:100%;min-width:0;border:1px solid var(--border-default,rgba(127,127,127,.28));border-radius:9px;background:rgba(127,127,127,.04);padding:8px 10px;color:inherit;font-size:13px;outline:none";
}

function selectControl(allLabel: string, values: Array<{ value: string; label: string }>, selected: string, onChange: (value: string) => void): HTMLSelectElement {
  const select = document.createElement("select");
  select.style.cssText = inputStyle();
  const all = document.createElement("option");
  all.value = "all";
  all.textContent = allLabel;
  select.appendChild(all);
  for (const item of values) {
    const option = document.createElement("option");
    option.value = item.value;
    option.textContent = item.label;
    select.appendChild(option);
  }
  select.value = selected;
  select.addEventListener("change", () => onChange(select.value));
  return select;
}

function notice(message: string, danger = false): HTMLElement {
  return element("div", `margin-top:12px;padding:18px;border-radius:12px;background:${danger ? "rgba(220,38,38,.1)" : "rgba(127,127,127,.07)"};color:${danger ? "#dc2626" : "var(--text-secondary,#666)"};font-size:13px;line-height:1.6`, message);
}
