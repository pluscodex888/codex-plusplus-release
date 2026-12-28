import type { TeamSideHistoryPage, TeamSideHistoryRequest } from "../team/team-side-history-contract";

/** Source/account changes call reset, including a same-thread account switch.
 * Every async page is bound to that exact presentation epoch. */
export class TeamSideHistoryController {
  private epoch = 0;
  private threadId = "";
  private page: TeamSideHistoryPage | null = null;
  private headRequest = 0;
  private loadingOlder = false;
  constructor(private readonly read: (request: TeamSideHistoryRequest) => Promise<TeamSideHistoryPage | null>,
    private readonly present: (page: TeamSideHistoryPage | null) => void) {}
  select(threadId: string) {
    if (this.threadId === threadId) return;
    this.reset(); this.threadId = threadId;
    if (threadId) void this.refresh();
  }
  reset() { this.epoch++; this.headRequest++; this.threadId = ""; this.page = null; this.loadingOlder = false; this.present(null); }
  async refresh() {
    const thread = this.threadId, epoch = this.epoch, request = ++this.headRequest;
    if (!thread) return;
    try {
      const page = await this.read({ threadId: thread });
      if (epoch !== this.epoch || request !== this.headRequest) return;
      if (!page || page.threadId !== thread) { this.page = null; this.present(null); return; }
      // Re-read the loaded range. With N queued requests an older pending
      // item can finish outside the newest page; preserving its cached status
      // would leave the visible answer permanently stale.
      const firstLoaded = this.page?.items[0]?.sequence;
      let merged = page;
      while (firstLoaded !== undefined && merged.olderThan !== null && merged.items[0].sequence > firstLoaded) {
        const older = await this.read({ threadId: thread, before: merged.olderThan });
        if (epoch !== this.epoch || request !== this.headRequest) return;
        if (!older || older.threadId !== thread || !older.items.length || older.items.at(-1)!.sequence >= merged.olderThan) throw new Error("team_side_history_page_invalid");
        merged = { ...merged, items: [...older.items, ...merged.items], olderThan: older.olderThan };
      }
      this.page = merged;
      this.present(this.page);
    } catch { if (epoch === this.epoch && request === this.headRequest) { this.page = null; this.present(null); } }
  }
  async older() {
    const current = this.page, epoch = this.epoch, headRequest = this.headRequest;
    if (this.loadingOlder || !current?.olderThan) return;
    this.loadingOlder = true;
    try {
      const page = await this.read({ threadId: current.threadId, before: current.olderThan });
      if (epoch !== this.epoch || headRequest !== this.headRequest || !page || page.threadId !== this.threadId || this.page?.olderThan !== current.olderThan) return;
      const existing = new Set(this.page.items.map(item => item.id));
      this.page = { ...this.page, items: [...page.items.filter(item => !existing.has(item.id)), ...this.page.items], olderThan: page.olderThan };
      this.present(this.page);
    } finally { if (epoch === this.epoch) this.loadingOlder = false; }
  }
}
