import type { TeamProjectEntryRequest, TeamProjectEntryResult } from "../team/team-project-entry-contract";

export class TeamProjectEntryController {
  private epoch = 0;
  private request: TeamProjectEntryRequest | null = null;
  private pending = false;
  constructor(private readonly invoke: (request: TeamProjectEntryRequest) => Promise<TeamProjectEntryResult | null>,
    private readonly render: (busy: boolean, message: string) => void) {}
  select(request: TeamProjectEntryRequest | null): void {
    if (JSON.stringify(this.request) === JSON.stringify(request)) return;
    this.epoch++; this.request = request; this.pending = false; this.render(false, "");
  }
  reset(): void { this.epoch++; this.request = null; this.pending = false; this.render(false, ""); }
  async open(): Promise<void> {
    if (!this.request || this.pending) return;
    const epoch = this.epoch, request = this.request; this.pending = true; this.render(true, "正在读取项目…");
    try {
      const result = await this.invoke(request);
      if (this.epoch !== epoch) return;
      const workspaceMode = "mode" in request && request.mode === "selected-project";
      this.render(false, result?.state === "bound" ? `已绑定：${result.name}`
        : result?.state === "unavailable" ? result.message : result?.state === "canceled" ? ""
          : workspaceMode ? "当前项目工作区暂未连接团队服务，请确认账号和连接后重试。"
          : "当前会话不可用，请重新打开。");
    } catch { if (this.epoch === epoch) this.render(false, "项目选择暂不可用，请重试。"); }
    finally { if (this.epoch === epoch) this.pending = false; }
  }
}
