import { canonicalJSON, TeamContextError } from "./team-context-protocol";
import { readPublicTeamConstraints } from "./team-public-context";
import type { TeamContextStore } from "./team-context-store";

/** Only the two fixed constraint files participate. No workspace scan, file
 * write or model call is permitted; historical result reconciliation omits it. */
export function teamExecutionContextGuard(p: { store: TeamContextStore; bundle: Record<string, unknown>;
  clientInstanceId: string; teamId: string; sessionId: string; assertScope(): void }): () => void {
  p.assertScope();
  if (typeof p.bundle.input_snapshot_id !== "string" || typeof p.bundle.project_id !== "string") throw new Error("team_execution_context_missing");
  const constraints = p.store.acceptedSnapshotConstraints(p.bundle.input_snapshot_id, p.clientInstanceId, p.teamId, p.sessionId, p.bundle.project_id);
  const fixed = constraints.filter(file => file.path === "AGENTS.md" || file.path === ".aiopentool/CONSTRAINTS.md");
  if (!fixed.some(file => file.path === ".aiopentool/CONSTRAINTS.md") || fixed.some(file => file.state !== "loaded")) throw new Error("team_execution_constraints_unavailable");
  const digest = (files: Array<Record<string, string>>) => canonicalJSON(files.map(file => ({ path: file.path, scope: file.scope, state: file.state, digest: file.digest })).sort((a, b) => a.path.localeCompare(b.path)));
  const expected = digest(fixed);
  return () => {
    p.assertScope();
    const actual = readPublicTeamConstraints(p.store.registration.physical);
    if (actual.some(file => file.state !== "loaded") || digest(actual) !== expected)
      throw new TeamContextError("team_execution_constraints_changed", "project constraints changed; a new context and grant are required", 409);
    p.assertScope();
  };
}
