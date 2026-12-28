import type { TeamOwnedProcessExit } from "./team-owned-process-lifecycle";

export const TEAM_ROLE_CLEANUP_MS = 9000;
export type TeamRoleCleanupPart = "renewal" | "file_brokers" | "runtime";
export interface TeamRoleCleanupFact {
  schema: "team-role-cleanup/v1";
  state: "complete" | "unknown";
  startedAtMs: number;
  deadlineAtMs: number;
  pending: TeamRoleCleanupPart[];
  failed: TeamRoleCleanupPart[];
  reason: "joined" | "deadline" | "failed" | "exit_unobserved";
  runtimeExit?: TeamOwnedProcessExit;
}

/** One cleanup budget, independent of the renewable execution grant. Starting
 * process stop never waits for a renewal or another broker's acknowledgement. */
export async function stopTeamRoleResources(ports: {
  runtimeInstanceId: string;
  renewal?: Promise<unknown>;
  stopBrokers(): Promise<void>;
  stopRuntime(): Promise<TeamOwnedProcessExit | undefined>;
  joinRuntime?(): Promise<TeamOwnedProcessExit | undefined>;
  closeRuntime(): void;
  onJoined?(): void;
}): Promise<TeamRoleCleanupFact> {
  const startedAtMs = Date.now(), deadlineAtMs = startedAtMs + TEAM_ROLE_CLEANUP_MS;
  const end = performance.now() + TEAM_ROLE_CLEANUP_MS;
  const states = new Map<TeamRoleCleanupPart, "pending" | "fulfilled" | "rejected">();
  let runtimeExit: TeamOwnedProcessExit | undefined, accepting = true;
  const run = (part: TeamRoleCleanupPart, work: () => Promise<unknown>) => {
    states.set(part, "pending");
    let result: Promise<unknown>;
    try { result = work(); } catch (error) { result = Promise.reject(error); }
    return result.then(value => {
      if (!accepting || performance.now() >= end) return;
      states.set(part, "fulfilled");
      if (part === "runtime") runtimeExit = value as TeamOwnedProcessExit | undefined;
    }, () => { if (accepting && performance.now() < end) states.set(part, "rejected"); });
  };
  // Invoke each stop independently, even when another throws synchronously.
  let actualExit: TeamOwnedProcessExit | undefined;
  const actual = [Promise.resolve().then(async () => { actualExit = await ports.stopRuntime(); return actualExit; }),
    Promise.resolve().then(ports.stopBrokers), ports.renewal ?? Promise.resolve()];
  // A timed-out stop remains a failure. Its original child may nevertheless
  // exit later, so release ownership from independent observations of that
  // same child and the already-running callbacks, never by retrying stop.
  const exitForJoin = ports.joinRuntime ? Promise.resolve().then(ports.joinRuntime) : actual[0];
  const joined = Promise.allSettled([exitForJoin, actual[1], actual[2]]).then(results => {
    const child = results[0];
    if (results.every(result => result.status === "fulfilled") && child.status === "fulfilled"
      && validExit(child.value as TeamOwnedProcessExit | undefined, ports.runtimeInstanceId)) ports.onJoined?.();
  });
  void joined.catch(() => {});
  const jobs = [run("runtime", () => actual[0]), run("file_brokers", () => actual[1]), run("renewal", () => actual[2])];
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    await Promise.race([Promise.all(jobs), new Promise<void>(resolve => {
      timer = setTimeout(resolve, Math.max(0, end - performance.now()));
    })]);
  } finally { accepting = false; if (timer) clearTimeout(timer); }
  const pending = [...states].filter(([, state]) => state === "pending").map(([part]) => part);
  const failed = [...states].filter(([, state]) => state === "rejected").map(([part]) => part);
  const timedOut = performance.now() >= end || pending.length > 0;
  if (timedOut || failed.length) {
    // Only the already owned runtime handle is closed. No exit is inferred.
    try { ports.closeRuntime(); } catch { /* Remains unknown. */ }
  }
  const observed = validExit(runtimeExit, ports.runtimeInstanceId);
  const reason = timedOut ? "deadline" : failed.length ? "failed" : !observed ? "exit_unobserved" : "joined";
  return { schema: "team-role-cleanup/v1", state: reason === "joined" ? "complete" : "unknown", startedAtMs, deadlineAtMs,
    pending, failed, reason, ...(observed ? { runtimeExit } : {}) };
}

function validExit(value: TeamOwnedProcessExit | undefined, runtimeInstanceId: string): value is TeamOwnedProcessExit {
  return !!value && typeof runtimeInstanceId === "string" && runtimeInstanceId.length > 0 && value.runtimeInstanceId === runtimeInstanceId
    && Number.isSafeInteger(value.observedAtMs) && value.observedAtMs > 0
    && (value.exitCode === null || Number.isSafeInteger(value.exitCode))
    && (value.signal === null || typeof value.signal === "string" && value.signal.length > 0)
    && (value.exitCode !== null || value.signal !== null);
}
