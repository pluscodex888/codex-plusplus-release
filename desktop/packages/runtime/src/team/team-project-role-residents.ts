import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamDispatchInboxScope } from "./team-dispatch-inbox-store";

export type TeamResidentRole = "assistant" | "technical_expert";
type Lane = { tail: Promise<void>; jobs: Map<string, Promise<void>>; running?: string; lastSettled?: string };
type ProjectActors = { assistant: Lane; technical_expert: Lane };

/** Lives in the desktop main process, owned by TeamPublicRuntime rather than a
 * renderer or selected chat. Durable delivery and context remain in the server
 * ledger and encrypted flow journal. This mailbox never creates a grant. */
export class TeamProjectRoleResidents {
  private readonly projects = new Map<string, ProjectActors>();
  private key(scope: TeamDispatchInboxScope): string {
    return teamBytesDigest(canonicalJSON([scope.accountScope, scope.projectId, scope.physicalWorkspaceId, scope.workspaceId]));
  }
  private actors(scope: TeamDispatchInboxScope): ProjectActors {
    const key = this.key(scope); let actors = this.projects.get(key);
    if (!actors) {
      const lane = (): Lane => ({ tail: Promise.resolve(), jobs: new Map() });
      actors = { assistant: lane(), technical_expert: lane() }; this.projects.set(key, actors);
    }
    return actors;
  }
  /** Message address is project + role + original run/check, never a DOM node.
   * One role serializes work across sessions; the other role remains runnable. */
  deliver(scope: TeamDispatchInboxScope, role: TeamResidentRole, checkId: string,
    signal: AbortSignal, assertCurrent: () => void, consume: () => Promise<void>): Promise<void> {
    assertCurrent(); signal.throwIfAborted();
    if (role !== "assistant" && role !== "technical_expert") throw Error("team_resident_role_invalid");
    const lane = this.actors(scope)[role];
    const key = canonicalJSON([scope.runId, checkId, scope.authGeneration, scope.workspaceEpoch]);
    const prior = lane.jobs.get(key); if (prior) return prior;
    if (lane.jobs.size >= 32) throw Error("team_resident_mailbox_full");
    const task = lane.tail.then(async () => {
      signal.throwIfAborted(); assertCurrent(); lane.running = key;
      try { await consume(); }
      finally { lane.running = undefined; lane.lastSettled = key; }
    });
    lane.jobs.set(key, task);
    // A failed message cannot poison the actor's next message. A queued message
    // rechecks its original authority before touching credentials or execution.
    lane.tail = task.catch(() => {}).then(() => { if (lane.jobs.get(key) === task) lane.jobs.delete(key); });
    return task;
  }
  observations(scope: TeamDispatchInboxScope): ReadonlyArray<{ role: TeamResidentRole; state: "running" | "waiting"; pending: number }> {
    const actors = this.actors(scope);
    return (["assistant", "technical_expert"] as const).map(role => ({ role,
      state: actors[role].running ? "running" : "waiting", pending: actors[role].jobs.size }));
  }
}
