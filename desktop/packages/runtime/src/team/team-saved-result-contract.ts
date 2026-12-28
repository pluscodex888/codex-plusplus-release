export const TEAM_SAVED_RESULTS_RECOVER = "codexpp:team-saved-results-recover-v1";
export const TEAM_SAVED_RESULTS_BINDING = "codexpp:team-saved-results-binding-v1";
export interface TeamSavedResultStatus { threadId:string; state:"checked"|"needs_recovery"; reason?:"busy"|"timeout"|"unavailable" }
