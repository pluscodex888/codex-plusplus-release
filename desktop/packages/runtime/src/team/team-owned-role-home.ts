import { createHash } from "node:crypto";
import { isAbsolute, join } from "node:path";
import { TeamContextError } from "./team-context-protocol";

// This verified Windows CLI initializes SQLite successfully at this home length.
// A longer profile is rejected before a new grant instead of failing silently
// inside the native process. This limit is not a limit on project path length.
export const WINDOWS_TEAM_ROLE_HOME_MAX_CHARS = 224;
const ROLE_DIRECTORY_CHARS = 52;

export function assertTeamOwnedRoleHomeCapacity(accountHome: string, platform = process.platform): void {
  if (!isAbsolute(accountHome)) throw new Error("team_owned_path_invalid");
  if (platform === "win32" && join(accountHome, "roles", "x".repeat(ROLE_DIRECTORY_CHARS)).length > WINDOWS_TEAM_ROLE_HOME_MAX_CHARS) {
    throw new TeamContextError("team_owned_home_path_too_long", "The Windows team runtime needs a shorter local data directory for its SQLite home", 409);
  }
}

export function teamOwnedRoleHome(accountHome: string, runId: string, taskId: string, threadGeneration: string): string {
  assertTeamOwnedRoleHomeCapacity(accountHome);
  // Canonical lowercase base32 preserves all 256 bits and is unambiguous on a
  // case-insensitive filesystem. No truncated digest or account-root alias.
  const bytes = createHash("sha256").update(JSON.stringify([runId, taskId, threadGeneration])).digest();
  const bits = [...bytes].map(value => value.toString(2).padStart(8, "0")).join("");
  const alphabet = "abcdefghijklmnopqrstuvwxyz234567";
  let name = "";
  for (let offset = 0; offset < bits.length; offset += 5) name += alphabet[Number.parseInt(bits.slice(offset, offset + 5).padEnd(5, "0"), 2)];
  return join(accountHome, "roles", name);
}
