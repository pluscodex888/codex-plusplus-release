import { parseTeamJSON, TeamContextError, teamIdentifier } from "./team-context-protocol";
import { readOptionalTeamContextFile } from "./team-context-files";
import type { PhysicalWorkspace } from "./team-workspace-lock";

export const TEAM_INITIAL_CONSTRAINTS = "# Project constraints\n\nExisting project instructions remain applicable.\n";
export function teamInitialProjectManifest(projectKey: string): string {
  teamIdentifier(projectKey);
  return JSON.stringify({ schema_version: 1, project_key: projectKey,
    constraints_path: ".aiopentool/CONSTRAINTS.md", handoff_path: ".aiopentool/HANDOFF.json" });
}
export function readTeamProjectManifest(workspace: PhysicalWorkspace): { projectKey: string; raw: string } | undefined {
  const file = readOptionalTeamContextFile(workspace, ".aiopentool/project.json", 1024 * 1024);
  if (!file) return undefined;
  const value = parseTeamJSON(file.body) as Record<string, unknown>;
  if (!value || Array.isArray(value) || value.schema_version !== 1 || typeof value.project_key !== "string"
    || value.constraints_path !== ".aiopentool/CONSTRAINTS.md" || value.handoff_path !== ".aiopentool/HANDOFF.json")
    throw new TeamContextError("team_project_manifest_invalid", "existing project manifest is invalid", 409);
  teamIdentifier(value.project_key); return { projectKey: value.project_key, raw: file.body };
}
