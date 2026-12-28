import { ipcRenderer } from "electron";
import { readComposerPresentationKey } from "./composer-interaction-hook";
import { TeamSideHistoryController } from "./team-side-history-controller";
import { TeamSavedResultController } from "./team-saved-result-controller";
import { TEAM_SAVED_RESULTS_BINDING, TEAM_SAVED_RESULTS_RECOVER, type TeamSavedResultStatus } from "../team/team-saved-result-contract";
import { TeamFlowObservationController, TEAM_FLOW_OBSERVATION_POLL_MS, renderTeamFlowObservations, teamSidePanelVisibility } from "./team-flow-observation-controller";
import { TEAM_FLOW_CONTEXT_AVAILABLE, TEAM_FLOW_OBSERVATIONS_READ, type TeamFlowObservationsPage } from "../team/team-flow-observation-contract";
import { TEAM_SIDE_HISTORY_BINDING, TEAM_SIDE_HISTORY_CHANGED, TEAM_SIDE_HISTORY_FINGERPRINT, TEAM_SIDE_HISTORY_READ,
  type TeamSideHistoryBinding, type TeamSideHistoryPage, type TeamSideHistoryState } from "../team/team-side-history-contract";

let dispose: (() => void) | undefined;
let starting = false;
let lifecycle = 0;
const statuses: Record<TeamSideHistoryState, string> = { queued: "助理已接下，正在排队", dispatching: "助理正在处理",
  accepted: "助理正在处理", completed: "助理", failed: "本条请求处理失败", needs_recovery: "本条请求等待核对，未重复执行" };

export function sideHistoryInputText(input: unknown[]): string {
  return input.map(value => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return "[附加内容]";
    const item = value as Record<string, unknown>;
    if (typeof item.text === "string") return item.text;
    if (item.type === "image" || item.type === "localImage" || item.type === "input_image") return "[图片]";
    return "[附加内容]";
  }).join("\n");
}

export function renderTeamSideHistory(doc: Document, target: HTMLElement, page: TeamSideHistoryPage,
  loadOlder: () => void): void {
  target.replaceChildren();
  if (page.olderThan !== null) {
    const older = doc.createElement("button"); older.type = "button"; older.textContent = "查看更早的补充请求";
    older.addEventListener("click", loadOlder); target.appendChild(older);
  }
  for (const item of page.items) {
    const row = doc.createElement("article"); row.dataset.teamSideMessage = item.id;
    row.style.cssText = "padding:10px 4px;border-bottom:1px solid #8884;overflow-wrap:anywhere;";
    const request = doc.createElement("div"); request.textContent = sideHistoryInputText(item.input);
    request.style.cssText = "white-space:pre-wrap;opacity:.75;margin-bottom:8px;";
    const state = doc.createElement("small"); state.textContent = statuses[item.state];
    row.append(request, state);
    if (item.state === "completed" && typeof item.reply === "string") {
      const reply = doc.createElement("div"); reply.textContent = item.reply; reply.style.cssText = "white-space:pre-wrap;margin-top:6px;";
      row.appendChild(reply);
    }
    target.appendChild(row);
  }
}

/** Isolated optional presentation. It never edits React's native message tree,
 * injects native history, changes selection, or emits task/turn events. */
export async function startTeamSideHistory(): Promise<void> {
  if (dispose || starting) return;
  starting = true; const startEpoch = lifecycle;
  let binding: TeamSideHistoryBinding | null;
  let historyEnabled=false;
  try { binding = await ipcRenderer.invoke(TEAM_SIDE_HISTORY_BINDING);historyEnabled=!!binding;
    if(!binding)binding=await ipcRenderer.invoke(TEAM_SAVED_RESULTS_BINDING); }
  catch { binding = null; }
  finally { if (startEpoch === lifecycle) starting = false; }
  if (startEpoch !== lifecycle || binding?.fingerprintId !== TEAM_SIDE_HISTORY_FINGERPRINT) return;
  const composer = binding.composer;
  const root = document.createElement("details"); root.dataset.codexppTeamSideHistory = "v1"; root.open = true; root.hidden = true;
  root.setAttribute("aria-label", "助理补充回复");
  root.style.cssText = "position:fixed;z-index:30;box-sizing:border-box;background:var(--color-background-primary,#202020);color:var(--color-text-primary,#eee);border:1px solid #8885;border-radius:12px;padding:10px 14px;box-shadow:0 4px 18px #0002;";
  const label = document.createElement("summary"); label.textContent = "助理补充回复"; label.style.cursor = "pointer";
  const content = document.createElement("div"); content.style.cssText = "max-height:32vh;overflow:auto;font-size:14px;line-height:1.55;";
  const flow = document.createElement("section"); flow.hidden = true; flow.setAttribute("aria-label", "团队核查状态");
  const flowContent = document.createElement("div"); flowContent.style.cssText = "max-height:20vh;overflow:auto;font-size:13px;line-height:1.5;";
  const refreshFlow = document.createElement("button"); refreshFlow.type = "button"; refreshFlow.textContent = "刷新核查状态";
  flow.append(refreshFlow, flowContent); root.append(label, content, flow);
  const recovery=document.createElement("section"),recoveryText=document.createElement("span"),retryRecovery=document.createElement("button");
  recovery.setAttribute("aria-label","已有结果核对");recovery.hidden=true;retryRecovery.type="button";
  retryRecovery.textContent="重新核对已有结果";recovery.append(recoveryText,retryRecovery);root.append(recovery);
  let currentPage: TeamSideHistoryPage | null = null, stopped = false, scheduled = false;
  let currentRecovery:TeamSavedResultStatus|null=null;
  let currentFlow: TeamFlowObservationsPage | null = null, selectedThread = "";
  const layout = () => {
    const editor = document.querySelector<HTMLElement>(composer.editorSelector);
    const key = readComposerPresentationKey(document, composer);
    const visible = teamSidePanelVisibility(key.startsWith("local:") ? key.slice(6) : "", currentPage, currentFlow);
    const showRecovery=!!currentRecovery&&key==="local:"+currentRecovery.threadId;
    recovery.hidden=!showRecovery;
    content.hidden = !visible.history; flow.hidden = !visible.flow;
    label.textContent = visible.history ? "助理补充回复" : showRecovery ? "已有结果核对" : "团队核查状态";
    root.setAttribute("aria-label", label.textContent);
    if ((!visible.history && !visible.flow && !showRecovery) || !editor) { root.hidden = true; return; }
    const rect = editor.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) { root.hidden = true; return; }
    if (!root.isConnected) document.body.appendChild(root);
    root.style.left = `${Math.max(8, rect.left)}px`;
    root.style.width = `${Math.max(0, Math.min(rect.width, window.innerWidth - rect.left - 8))}px`;
    root.style.bottom = `${Math.max(8, window.innerHeight - rect.top + 12)}px`;
    root.hidden = false;
  };
  const controller = new TeamSideHistoryController(request => historyEnabled?ipcRenderer.invoke(TEAM_SIDE_HISTORY_READ, request):Promise.resolve(null), page => {
    currentPage = page;
    if (page) renderTeamSideHistory(document, content, page, () => void controller.older().catch(() => {}));
    else content.replaceChildren();
    layout();
  });
  const flowController = new TeamFlowObservationController(request => historyEnabled?ipcRenderer.invoke(TEAM_FLOW_OBSERVATIONS_READ, request):Promise.resolve(null), page => {
    currentFlow = page; renderTeamFlowObservations(document, flowContent, page); layout();
  });
  refreshFlow.addEventListener("click", () => { if (!stopped) void flowController.refresh(); });
  const recoveryController=new TeamSavedResultController(request=>ipcRenderer.invoke(TEAM_SAVED_RESULTS_RECOVER,request),status=>{
    currentRecovery=status;recoveryText.textContent=status?.state==="checked"?"已有工具结果已核对；未重新执行任务。":
      status?.reason==="busy"?"任务仍在运行，待空闲后核对已有结果。":status?.reason==="timeout"?"核对已有结果超时；未重新执行任务。":"已有工具结果暂未核对成功；未重新执行任务。";
    retryRecovery.hidden=status?.state!=="needs_recovery";layout();
  });
  retryRecovery.addEventListener("click",()=>{if(!stopped)void recoveryController.retry();});
  const sync = () => {
    scheduled = false; if (stopped) return;
    const key = readComposerPresentationKey(document, composer);
    const thread = key.startsWith("local:") ? key.slice(6) : "";
    selectedThread = thread;
    controller.select(thread); flowController.select(thread); recoveryController.select(thread); layout();
  };
  const schedule = () => { if (!scheduled) { scheduled = true; queueMicrotask(sync); } };
  const observer = new MutationObserver(records => {
    // Ignore our own rendering, otherwise a history refresh loops forever.
    if (records.some(record => !root.contains(record.target) && record.target !== root)) schedule();
  });
  observer.observe(document.documentElement, { subtree: true, childList: true, attributes: true,
    attributeFilter: [composer.threadIdAttribute, composer.selectedAttribute] });
  const changed = (_event: unknown, change: { threadId?: string }) => {
    if (change?.threadId && readComposerPresentationKey(document, composer) === "local:" + change.threadId) {
      void controller.refresh(); flowController.available(change.threadId);
    }
  };
  const contextAvailable = (_event: unknown, change: { threadId?: string }) => {
    if (change?.threadId && readComposerPresentationKey(document, composer) === "local:" + change.threadId) flowController.available(change.threadId);
  };
  const pollFlow = () => {
    if (stopped || document.visibilityState === "hidden" || !selectedThread
      || readComposerPresentationKey(document, composer) !== "local:" + selectedThread) return;
    const editor = document.querySelector<HTMLElement>(composer.editorSelector), rect = editor?.getBoundingClientRect();
    if (editor?.isConnected && rect && rect.width > 0 && rect.height > 0) void flowController.poll(performance.now(), true);
  };
  const sourceChanged = () => { selectedThread = ""; controller.reset(); flowController.reset(); recoveryController.reset(); schedule(); };
  const resume = () => { if (document.visibilityState !== "hidden") { sync(); void controller.refresh(); void flowController.refresh(); } };
  const flowTimer = setInterval(pollFlow, TEAM_FLOW_OBSERVATION_POLL_MS);
  ipcRenderer.on(TEAM_SIDE_HISTORY_CHANGED, changed);
  ipcRenderer.on(TEAM_FLOW_CONTEXT_AVAILABLE, contextAvailable);
  ipcRenderer.on("codexpp:session-sidebar-visibility-changed", sourceChanged);
  window.addEventListener("resize", layout); window.addEventListener("focus", resume);
  document.addEventListener("visibilitychange", resume); window.addEventListener("unload", stopTeamSideHistory, { once: true });
  dispose = () => {
    stopped = true; clearInterval(flowTimer); observer.disconnect(); controller.reset(); flowController.dispose(); recoveryController.reset(); root.remove();
    ipcRenderer.removeListener(TEAM_SIDE_HISTORY_CHANGED, changed);
    ipcRenderer.removeListener(TEAM_FLOW_CONTEXT_AVAILABLE, contextAvailable);
    ipcRenderer.removeListener("codexpp:session-sidebar-visibility-changed", sourceChanged);
    window.removeEventListener("resize", layout); window.removeEventListener("focus", resume);
    document.removeEventListener("visibilitychange", resume); window.removeEventListener("unload", stopTeamSideHistory);
  };
  sync();
}
export function stopTeamSideHistory(): void { lifecycle++; starting = false; dispose?.(); dispose = undefined; }
