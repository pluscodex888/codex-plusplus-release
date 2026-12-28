import type { ChildProcessWithoutNullStreams } from "node:child_process";

export interface TeamOwnedProcessExit {
  readonly runtimeInstanceId: string;
  readonly exitCode: number | null;
  readonly signal: string | null;
  readonly observedAtMs: number;
}

/** Keeps the actual child handle until an exit event. kill()/killed only mean a
 * signal was requested; neither can manufacture an exit receipt. */
export class TeamOwnedProcessLifecycle {
  private receipt?: TeamOwnedProcessExit;
  private spawnFailed = false;
  private readonly exited: Promise<TeamOwnedProcessExit | undefined>;
  private stopping?: Promise<TeamOwnedProcessExit>;
  constructor(private readonly child: ChildProcessWithoutNullStreams, readonly runtimeInstanceId: string) {
    this.exited = new Promise(resolve => {
      child.once("exit", (exitCode, signal) => {
        this.receipt = Object.freeze({ runtimeInstanceId, exitCode, signal, observedAtMs: Date.now() });
        resolve(this.receipt);
      });
      child.once("error", () => {
        // Failed kill/write errors on an already spawned process do not prove
        // exit. Only absence of a PID identifies a failed spawn here.
        if (child.pid === undefined) { this.spawnFailed = true; resolve(undefined); }
      });
    });
  }
  observedExit(): TeamOwnedProcessExit | undefined { return this.receipt; }
  /** Observe the original child only. This does not retry stop or rewrite its
   * cached failure; a late exit can still prove resources are no longer live. */
  async join(): Promise<TeamOwnedProcessExit> {
    const receipt = await this.exited;
    if (!receipt) throw new Error("team_app_server_spawn_failed");
    if (receipt.exitCode === null && receipt.signal === null) throw new Error("team_app_server_exit_unobserved");
    return receipt;
  }
  terminate(): void {
    if (!this.receipt && !this.spawnFailed) this.child.kill("SIGKILL");
  }
  stop(graceMs = 3000, killWaitMs = 2000): Promise<TeamOwnedProcessExit> {
    if (!Number.isInteger(graceMs) || graceMs < 0 || graceMs > 3000
      || !Number.isInteger(killWaitMs) || killWaitMs < 1 || killWaitMs > 2000) throw new Error("team_process_stop_budget_invalid");
    if (!this.stopping) this.stopping = this.stopOnce(graceMs, killWaitMs);
    return this.stopping;
  }
  private async wait(ms: number): Promise<TeamOwnedProcessExit | undefined> {
    if (this.receipt || this.spawnFailed) return this.receipt;
    let timer: ReturnType<typeof setTimeout> | undefined;
    try { return await Promise.race([this.exited, new Promise<undefined>(resolve => { timer = setTimeout(() => resolve(undefined), ms); })]); }
    finally { if (timer) clearTimeout(timer); }
  }
  private async stopOnce(graceMs: number, killWaitMs: number): Promise<TeamOwnedProcessExit> {
    if (this.receipt) return this.receipt;
    if (this.spawnFailed) throw new Error("team_app_server_spawn_failed");
    this.child.stdin.end();
    let receipt = await this.wait(graceMs);
    if (!receipt && !this.spawnFailed) { this.terminate(); receipt = await this.wait(killWaitMs); }
    if (!receipt) throw new Error(this.spawnFailed ? "team_app_server_spawn_failed" : "team_app_server_exit_unobserved");
    if (receipt.exitCode === null && receipt.signal === null) throw new Error("team_app_server_exit_unobserved");
    return receipt;
  }
}
