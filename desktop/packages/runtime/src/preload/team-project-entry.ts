import { ipcRenderer } from "electron";
import { TeamProjectEntryController } from "./team-project-entry-controller";
import { TEAM_PROJECT_ENTRY_BINDING, TEAM_PROJECT_ENTRY_OPEN, TEAM_PROJECT_RESIDENT_SETTING, TEAM_PROJECT_RESIDENT_STATUS, type TeamProjectEntryRequest, type TeamProjectResidentStatus } from "../team/team-project-entry-contract";
import { evaluateTeamProjectAssistantPolicy } from "../team/team-project-assistant-policy";
import { TeamProjectResidentController } from "./team-project-resident";
import { TEAM_SIDE_HISTORY_FINGERPRINT, type TeamSideHistoryBinding } from "../team/team-side-history-contract";

let dispose: (() => void) | undefined, starting = false, lifecycle = 0;
let sourceListener: (() => void) | undefined;
/** Click-only metadata UI: no background requests, model calls or task dispatch. */
export async function startTeamProjectEntry(): Promise<void> {
  if (dispose || starting) return;
  if (!sourceListener) {
    sourceListener = () => { stopTeamProjectEntry(); void startTeamProjectEntry(); };
    ipcRenderer.on("codexpp:session-sidebar-visibility-changed", sourceListener);
  }
  starting = true; const epoch = lifecycle;
  let binding: TeamSideHistoryBinding | null = null;
  try { binding = await ipcRenderer.invoke(TEAM_PROJECT_ENTRY_BINDING); }
  catch { /* Unsupported source has no entry. */ }
  finally { if (epoch === lifecycle) starting = false; }
  if (epoch !== lifecycle || binding?.fingerprintId !== TEAM_SIDE_HISTORY_FINGERPRINT) return;
  let composer = binding.composer, workspace = binding.workspace;
  const root = document.createElement("aside");
  root.dataset.codexppTeamProjectEntry = "v2";
  root.dataset.codexppTeamProjectEntryBinding = "workspace-folder";
  root.setAttribute("aria-label", "Team project workspace");
  root.hidden = true;
  // Match the existing right-side channel control.  The project entry is a
  // persistent workspace control, so it must keep a stable high-contrast
  // palette even when the host app exposes a near-black background token.
  root.style.cssText = "position:fixed;right:0;top:90px;transform:translateX(100%);transition:transform 180ms ease;z-index:2147483002;width:min(330px,calc(100vw - 66px));box-sizing:border-box;font:12px/1.6 system-ui,-apple-system,\"Segoe UI\",sans-serif;color:#172033;isolation:isolate;pointer-events:none;";
  root.dataset.expanded = "false";
  const handle = document.createElement("button"), panel = document.createElement("section");
  handle.type = "button"; handle.textContent = "团队项目"; handle.title = "展开团队项目菜单";
  handle.setAttribute("aria-label", "展开团队项目菜单"); handle.setAttribute("aria-expanded", "false");
  handle.style.cssText = "position:absolute;left:-54px;top:0;width:54px;min-height:92px;padding:14px 8px;writing-mode:vertical-rl;letter-spacing:3px;border:1px solid #172033;border-right:0;border-radius:9px 0 0 9px;background:#172033;color:#fff;box-shadow:-4px 3px 12px #0002;cursor:pointer;font:12px/1.45 system-ui,-apple-system,\"Segoe UI\",sans-serif;font-weight:600;text-shadow:0 1px 1px #0008;pointer-events:auto;";
  panel.style.cssText = "display:flex;flex-direction:column;align-items:stretch;gap:8px;width:100%;box-sizing:border-box;padding:12px;border:1px solid #d6dce5;border-radius:12px;background:#fff;color:#172033;box-shadow:0 12px 40px #0002;opacity:1;pointer-events:none;";
  root.append(handle, panel);
  const button = document.createElement("button"), status = document.createElement("span");
  const residentLabel = document.createElement("label"), residentToggle = document.createElement("input");
  button.type = "button"; button.textContent = "团队项目"; button.title = "选择当前工作区所属的团队项目";
  button.style.cssText = "border:1px solid #55729e;border-radius:8px;padding:6px 10px;background:#334b70;color:#fff;cursor:pointer;white-space:nowrap;font:inherit;font-weight:600;text-shadow:0 1px 1px #0008;pointer-events:auto;";
  status.setAttribute("role", "status"); status.style.cssText = "overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:#334155;min-width:0;";
  residentToggle.type = "checkbox"; residentToggle.checked = true; residentToggle.disabled = true;
  residentToggle.title = "是否让当前项目保持常驻推进";
  residentLabel.style.cssText = "display:flex;align-items:center;gap:4px;white-space:nowrap;cursor:pointer;color:#172033;";
  residentLabel.append(residentToggle, document.createTextNode("常驻推进"));
  panel.append(button, residentLabel, status);
  const setExpanded = (expanded: boolean) => {
    root.dataset.expanded = String(expanded); handle.setAttribute("aria-expanded", String(expanded));
    handle.title = expanded ? "收起团队项目菜单" : "展开团队项目菜单";
    handle.setAttribute("aria-label", handle.title);
    root.style.transform = expanded ? "translateX(0)" : "translateX(100%)";
    panel.style.pointerEvents = expanded ? "auto" : "none";
  };
  handle.addEventListener("click", () => setExpanded(root.dataset.expanded !== "true"));
  let layoutFrame = 0;
  const layout = () => {
    if (layoutFrame) return;
    layoutFrame = window.requestAnimationFrame(() => {
      layoutFrame = 0;
      root.style.top = window.innerHeight <= 500 ? "45px" : "90px";
    });
  };
  let stopped = false, scheduled = false, assistant: TeamSideHistoryBinding["assistant"];
  const applyPolicy = () => {
    const policy = evaluateTeamProjectAssistantPolicy(assistant ?? {
      projectId: null, workspaceFolder: null, lastBusinessProgressAtMs: null,
      requestsLastHour: 0, nowMs: Date.now(),
    });
    root.dataset.codexppTeamProjectResident = String(policy.resident);
    root.dataset.codexppTeamProjectInspect = String(policy.inspectAllowed);
    root.dataset.codexppTeamProjectModelScheduling = String(policy.modelSchedulingAllowed);
    root.dataset.codexppTeamProjectPolicyReason = policy.reason;
  };
  const resident = new TeamProjectResidentController(
    request => ipcRenderer.invoke(TEAM_PROJECT_RESIDENT_STATUS, request),
    (value: TeamProjectResidentStatus | null) => {
      assistant = value?.projectId && value.workspaceId ? {
        projectId: value.projectId, workspaceFolder: value.workspaceFolder || null, enabled: value.enabled !== false,
        lastBusinessProgressAtMs: value.lastBusinessProgressAt ?? null,
        requestsLastHour: value.requestsLastHour ?? 0, nowMs: Date.now(),
      } : undefined;
      residentToggle.checked = value?.enabled !== false;
      residentToggle.disabled = !(value?.projectId && value.workspaceId) || value?.state === "unavailable";
      residentToggle.title = value?.enabled === false ? "常驻推进已暂停，点击恢复" : "常驻推进已开启，点击暂停";
      applyPolicy();
    });
  const controller = new TeamProjectEntryController(request => ipcRenderer.invoke(TEAM_PROJECT_ENTRY_OPEN, request), (busy, message) => {
    button.disabled = busy; status.textContent = message; status.title = message;
  });
  let syncSerial = 0;
  const sync = async () => {
    scheduled = false; if (stopped) return;
    const serial = ++syncSerial;
    let next: TeamSideHistoryBinding | null = null;
    try { next = await ipcRenderer.invoke(TEAM_PROJECT_ENTRY_BINDING); } catch { /* Source can disappear during navigation. */ }
    if (stopped || serial !== syncSerial) return;
    if (!next || next.fingerprintId !== TEAM_SIDE_HISTORY_FINGERPRINT) {
      workspace = undefined;
      controller.select(null); resident.setRequest(null); root.hidden = true; root.style.display = "none";
      return;
    }
    composer = next.composer; workspace = next.workspace;
    // The entry belongs to the selected project folder. A session-only fallback
    // would leave a stale team button visible after switching to another folder.
    const request: TeamProjectEntryRequest | null = workspace ? { mode: "selected-project" } : null;
    controller.select(request);
    resident.setRequest(request); applyPolicy();
    if (!request || document.visibilityState === "hidden") { root.hidden = true; root.style.display = "none"; return; }
    if (!root.isConnected) document.body.appendChild(root);
    root.hidden = false; root.style.display = "block"; layout();
  };
  const schedule = () => { if (!scheduled) { scheduled = true; queueMicrotask(() => { void sync(); }); } };
  const navigation = (event: Event) => {
    if (event.target instanceof Node && root.contains(event.target)) return;
    schedule();
  };
  const observer = new MutationObserver(records => { if (records.some(record => record.target !== root && !root.contains(record.target))) schedule(); });
  observer.observe(document.documentElement, { subtree: true, childList: true, attributes: true,
    attributeFilter: [composer.threadIdAttribute, composer.selectedAttribute, "data-expanded", "aria-current",
      "data-app-action-sidebar-project-list-id", "data-app-action-sidebar-project-id", "data-app-action-sidebar-project-selected"] });
  document.addEventListener("click", navigation, true);
  window.addEventListener("popstate", schedule); window.addEventListener("hashchange", schedule);
  button.addEventListener("click", () => { if (!stopped) void sync().then(() => controller.open()); });
  residentToggle.addEventListener("change", () => {
    if (stopped) return;
    const request: TeamProjectEntryRequest | null = workspace ? { mode: "selected-project" } : null;
    if (!request) { residentToggle.checked = !residentToggle.checked; return; }
    const enabled = residentToggle.checked; residentToggle.disabled = true;
    void ipcRenderer.invoke(TEAM_PROJECT_RESIDENT_SETTING, { ...request, enabled }).then((value: TeamProjectResidentStatus | null) => {
      if (!value || value.state === "unavailable" || value.enabled === undefined) throw new Error("resident_setting_unavailable");
      residentToggle.checked = value.enabled; residentToggle.title = value.enabled ? "常驻推进已开启，点击暂停" : "常驻推进已暂停，点击恢复";
      status.textContent = value.enabled ? "常驻推进已开启" : "常驻推进已暂停";
      assistant = assistant ? { ...assistant, enabled: value.enabled, nowMs: Date.now() } : assistant;
      applyPolicy();
    }).catch(() => {
      residentToggle.checked = !enabled;
      status.textContent = "常驻推进设置失败";
    }).finally(() => { residentToggle.disabled = !assistant?.projectId; });
  });
  window.addEventListener("resize", sync); window.addEventListener("focus", sync);
  document.addEventListener("visibilitychange", sync);
  window.addEventListener("unload", stopTeamProjectEntry, { once: true });
  dispose = () => {
    stopped = true; observer.disconnect(); controller.reset(); resident.dispose(); if (layoutFrame) window.cancelAnimationFrame(layoutFrame); root.remove();
    window.removeEventListener("resize", sync); window.removeEventListener("focus", sync);
    document.removeEventListener("visibilitychange", sync); document.removeEventListener("click", navigation, true);
    window.removeEventListener("popstate", schedule); window.removeEventListener("hashchange", schedule);
    window.removeEventListener("unload", stopTeamProjectEntry);
  };
  sync();
}
export function stopTeamProjectEntry(): void {
  lifecycle++; starting = false; dispose?.(); dispose = undefined;
  if (sourceListener) ipcRenderer.removeListener("codexpp:session-sidebar-visibility-changed", sourceListener);
  sourceListener = undefined;
}
