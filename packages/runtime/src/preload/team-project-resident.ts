import type { TeamProjectResidentRequest, TeamProjectResidentStatus } from "../team/team-project-entry-contract";

export type TeamProjectResidentObserve = (request: TeamProjectResidentRequest) => Promise<TeamProjectResidentStatus | null>;

/**
 * Keeps a project-scoped, read-only presence check alive while a project has
 * recent work. It never starts a model turn. Low activity disables patrol and
 * model dispatch while retaining only the lightweight status connection.
 */
export class TeamProjectResidentController {
  private request: TeamProjectResidentRequest | null = null;
  private stopped = false;
  private pending = false;
  private timer: ReturnType<typeof setTimeout> | undefined;
  constructor(
    private readonly observe: TeamProjectResidentObserve,
    private readonly render: (status: TeamProjectResidentStatus | null) => void,
    private readonly intervalMs = 30 * 60 * 1000,
  ) {}
  setRequest(request: TeamProjectResidentRequest | null): void {
    if (JSON.stringify(this.request) === JSON.stringify(request)) return;
    this.request = request;
    this.clearTimer();
    if (request) void this.refresh();
    else this.render(null);
  }
  /** Compatibility helper for callers that still observe a local session. */
  setThread(threadId: string): void { this.setRequest(threadId ? { threadId } : null); }
  reset(): void { this.request = null; this.clearTimer(); this.render(null); }
  dispose(): void { this.stopped = true; this.reset(); }
  private clearTimer(): void { if (this.timer) clearTimeout(this.timer); this.timer = undefined; }
  private schedule(): void {
    this.clearTimer();
    if (!this.stopped && this.request) this.timer = setTimeout(() => { this.timer = undefined; void this.refresh(); }, this.intervalMs);
  }
  private async refresh(): Promise<void> {
    if (this.stopped || !this.request || this.pending) return;
    const request = this.request; this.pending = true;
    try {
      const status = await this.observe(request);
      if (JSON.stringify(this.request) !== JSON.stringify(request) || this.stopped) return;
      this.render(status);
      if (status?.state === "resident") this.schedule();
    } catch {
      if (JSON.stringify(this.request) === JSON.stringify(request) && !this.stopped) this.render({ state: "unavailable", reason: "resident_status_unavailable" });
    } finally { this.pending = false; }
  }
}
