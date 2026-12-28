import { TEAM_FLOW_OBSERVATIONS_SCHEMA, type TeamFlowObservationsPage, type TeamFlowObservationsRequest } from "../team/team-flow-observation-contract";
import type { TeamSideHistoryPage } from "../team/team-side-history-contract";

export const TEAM_FLOW_OBSERVATION_POLL_MS = 30_000;

/** Each selection/source epoch owns its diagnostics. Reads convey no authority. */
export class TeamFlowObservationController {
  private epoch = 0;
  private request = 0;
  private threadId = "";
  private page: TeamFlowObservationsPage | null = null;
  private busy = false;
  private knownTeam = false;
  private pendingRefresh = false;
  private stopped = false;
  private lastReadAt = -Infinity;
  constructor(private readonly read: (request: TeamFlowObservationsRequest) => Promise<TeamFlowObservationsPage | null>,
    private readonly present: (page: TeamFlowObservationsPage | null) => void,
    private readonly now: () => number = () => performance.now()) {}
  select(threadId: string): void {
    if (this.stopped || this.threadId === threadId) return;
    this.reset(); this.threadId = threadId;
    if (threadId) void this.refresh();
  }
  reset(): void {
    if (this.stopped) return;
    this.epoch++; this.request++; this.threadId = ""; this.page = null; this.busy = false; this.knownTeam = false; this.pendingRefresh = false;
    this.lastReadAt = -Infinity; this.present(null);
  }
  async refresh(): Promise<void> {
    if (this.stopped || !this.threadId || this.busy) return;
    const thread = this.threadId, epoch = this.epoch, request = ++this.request;
    this.busy = true; this.lastReadAt = this.now();
    try {
      const page = await this.read({ threadId: thread });
      if (this.stopped || epoch !== this.epoch || request !== this.request) return;
      if (!page || page.threadId !== thread || page.schema !== TEAM_FLOW_OBSERVATIONS_SCHEMA
        || page.authorization !== "none" || page.source !== "existing_runtime" || !Array.isArray(page.runs)) {
        this.page = null; this.present(null); return;
      }
      this.knownTeam = page.runs.length > 0;
      this.page = page; this.present(page);
    } catch {
      if (!this.stopped && epoch === this.epoch && request === this.request) { this.page = null; this.present(null); }
    } finally {
      if (epoch === this.epoch && request === this.request) {
        this.busy = false;
        if (this.pendingRefresh && !this.stopped) { this.pendingRefresh = false; void this.refresh(); }
      }
    }
  }
  available(threadId: string): void {
    if (this.stopped || !threadId || this.threadId !== threadId) return;
    if (this.busy) this.pendingRefresh = true;
    else void this.refresh();
  }
  async poll(nowMs: number, visible: boolean): Promise<void> {
    // A first null/ordinary view never starts polling. A previously observed
    // team may be re-read after a transient failure, without retaining its
    // private display data or carrying that eligibility into another epoch.
    if (this.stopped || !visible || this.busy || !this.knownTeam
      || !Number.isFinite(nowMs) || nowMs - this.lastReadAt < TEAM_FLOW_OBSERVATION_POLL_MS) return;
    await this.refresh();
  }
  dispose(): void { if (this.stopped) return; this.reset(); this.stopped = true; }
}

export function teamSidePanelVisibility(threadId: string, history: TeamSideHistoryPage | null,
  flow: TeamFlowObservationsPage | null): { history: boolean; flow: boolean } {
  return {
    history: !!threadId && history?.threadId === threadId && history.items.length > 0,
    flow: !!threadId && flow?.threadId === threadId && flow.runs.some(run => run.items.length > 0 || !!run.lastError),
  };
}

/** A separate container prevents history refreshes from erasing diagnostics. */
export function renderTeamFlowObservations(doc: Document, target: HTMLElement, page: TeamFlowObservationsPage | null): void {
  target.replaceChildren();
  if (!page) return;
  for (const run of page.runs) {
    for (const item of run.items) {
      const row = doc.createElement("div"); row.style.cssText = "padding:6px 0;white-space:pre-wrap;";
      row.textContent = item.state === "unknown" ? "团队核查结果未知" : "团队核查待对账";
      const hint = doc.createElement("small");
      hint.textContent = item.state === "unknown" ? "等待核对原模型结果" : "等待核对原领取记录";
      if (item.claimDeadlineAtMs !== null) {
        const deadline = new Date(item.claimDeadlineAtMs);
        if (Number.isFinite(deadline.getTime())) hint.textContent += " · 原核查期限：" + deadline.toLocaleString();
      }
      row.append(doc.createElement("br"), hint); target.appendChild(row);
    }
    if (!run.items.length && run.lastError) {
      const row = doc.createElement("div"); row.textContent = "团队核查待对账"; target.appendChild(row);
    }
  }
  if (page.truncated) { const hint = doc.createElement("small"); hint.textContent = "仅显示部分核查记录"; target.appendChild(hint); }
}
