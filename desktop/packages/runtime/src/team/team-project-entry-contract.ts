export const TEAM_PROJECT_ENTRY_BINDING = "codexpp:team-project-entry-binding";
export const TEAM_PROJECT_ENTRY_OPEN = "codexpp:team-project-entry-open";
export const TEAM_PROJECT_RESIDENT_STATUS = "codexpp:team-project-resident-status";
export const TEAM_PROJECT_RESIDENT_SETTING = "codexpp:team-project-resident-setting";
export type TeamProjectEntryRequest = { threadId: string } | { mode: "selected-project" };
export type TeamProjectResidentRequest = TeamProjectEntryRequest;
export type TeamProjectEntryResult = { state: "bound"; name: string } | { state: "canceled" } | { state: "unavailable"; message: string };
export type TeamProjectResidentStatus = {
  state: "resident" | "inactive" | "unbound" | "unavailable";
  projectId?: string;
  workspaceId?: string;
  workspaceFolder?: string;
  enabled?: boolean;
  lastBusinessProgressAt?: number | null;
  requestsLastHour?: number;
  patrolEnabled?: boolean;
  modelDispatchEnabled?: boolean;
  reason?: string;
};
