import { TeamContextError, teamIdentifier } from "./team-context-protocol";
import { isAbsolute } from "node:path";
import cliFingerprints from "./team-cli-fingerprints.json";

// The desktop UI fingerprint and its installed CLI can have different versions.
// Select an owned CLI by exact executable identity; retain the older contract.
export const TEAM_CLI_FINGERPRINTS = Object.freeze(cliFingerprints.map(value =>
  Object.freeze({ ...value, stdioArgs: Object.freeze([...value.stdioArgs]) })));
export function teamCLIForDigest(digest: string) {
  return TEAM_CLI_FINGERPRINTS.find(value => value.executableSha256 === digest);
}

export const WINDOWS_TEAM_SCHEMA_FINGERPRINT = Object.freeze({
  fingerprintId: "chatgpt-26.911.7940", cliVersion: "0.155.0-alpha.2.6",
  executableSha256: "be793ab45adbcbd9fa716df04cb6bc68eb9e353c6e6af20886af45c11abc2413",
  turnEffortField: "effort", historyImportMethod: "thread/inject_items",
  resumeHistorySupportedForTeams: false, multiAgentModeDisablesSubagents: false,
});
export interface TeamAgentTurn {
  threadId: string; model: string; effort: string; cwd: string; input: readonly unknown[];
  approvalPolicy: unknown; sandboxPolicy?: unknown; permissions?: string;
}

/** Optional team adapter only; no mutation of the existing mobile/native binding. */
export function buildTeamTurnStart(fingerprintId: string, turn: TeamAgentTurn): Record<string, unknown> {
  if (!TEAM_CLI_FINGERPRINTS.some(value => value.fingerprintId === fingerprintId)) {
    throw new TeamContextError("team_runtime_unverified", "team turn schema has not been verified for this runtime", 409);
  }
  teamIdentifier(turn.threadId);
  if (!turn.model || /^team:/i.test(turn.model) || !Array.isArray(turn.input) || !isAbsolute(turn.cwd)) throw new TeamContextError("team_dispatch_invalid", "physical role model, absolute workspace and input required");
  // This exact schema advertises a non-empty string, not a closed effort enum.
  // The trusted role snapshot supplies the model's currently allowed value.
  if (typeof turn.effort !== "string" || turn.effort.trim().length === 0) throw new TeamContextError("team_dispatch_invalid", "reasoning effort is required");
  if ((turn.sandboxPolicy === undefined) === (turn.permissions === undefined)) throw new TeamContextError("team_dispatch_invalid", "select exactly one verified permission boundary");
  return { threadId: turn.threadId, model: turn.model, effort: turn.effort, cwd: turn.cwd,
    input: structuredClone(turn.input), approvalPolicy: structuredClone(turn.approvalPolicy), approvalsReviewer: "user",
    ...(turn.permissions === undefined ? { sandboxPolicy: structuredClone(turn.sandboxPolicy) } : { permissions: turn.permissions }) };
}

export function buildTeamSteer(threadId: string, expectedTurnId: string, input: readonly unknown[]) {
  return { threadId: teamIdentifier(threadId), expectedTurnId: teamIdentifier(expectedTurnId), input: structuredClone(input) };
}

export function classifyTeamTurnTerminal(status: unknown): "succeeded" | "failed" | "interrupted" | "unknown" {
  return status === "completed" ? "succeeded" : status === "failed" ? "failed" : status === "interrupted" ? "interrupted" : "unknown";
}
