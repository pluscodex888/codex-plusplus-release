import { readOptionalTeamContextFile, type TeamCapturedContextFile } from "./team-context-files";
import { TeamContextError } from "./team-context-protocol";
import type { PhysicalWorkspace } from "./team-workspace-lock";

export const TEAM_REGRESSION_LEDGER_PATH = "团队AI测试.md";
export const TEAM_REGRESSION_LEDGER_BYTE_BUDGET = 1024 * 1024;

function isLedger(file: TeamCapturedContextFile): boolean {
  return file.path.toLowerCase() === TEAM_REGRESSION_LEDGER_PATH.toLowerCase();
}

/** A fresh submission observes the current project file. Prior accepted bytes
 * remain immutable in their own snapshot, but are never copied forward here. */
export function withoutPreviousTeamRegressionLedger(files: readonly TeamCapturedContextFile[]): TeamCapturedContextFile[] {
  return files.filter(file => !isLedger(file));
}

export interface TeamRegressionLedgerCapture {
  files: TeamCapturedContextFile[];
  optional: boolean;
}

/** Only the public team-context entry calls this collector. An explicitly
 * declared document has already been read under its existing contract; it is
 * neither read again nor made optional. The default file is evidence, never a
 * constraint, capability, write grant or a replacement for the task ledger. */
export function readTeamRegressionLedgerContext(workspace: PhysicalWorkspace,
  files: readonly TeamCapturedContextFile[]): TeamRegressionLedgerCapture {
  if (files.some(isLedger)) return { files: [...files], optional: false };
  let ledger: TeamCapturedContextFile | undefined;
  try {
    ledger = readOptionalTeamContextFile(workspace, TEAM_REGRESSION_LEDGER_PATH, TEAM_REGRESSION_LEDGER_BYTE_BUDGET);
  } catch (error) {
    // The shared reader checks physical identity before propagating errors.
    // Only optional content limits/encoding may degrade; permission failures,
    // path escapes, replacement races and unknown I/O failures still propagate.
    if (!(error instanceof TeamContextError && error.code === "team_context_too_large"
      || error instanceof TypeError && (error as NodeJS.ErrnoException).code === "ERR_ENCODING_INVALID_ENCODED_DATA")) throw error;
    ledger = unavailableLedger();
  }
  return { files: ledger ? [...files, ledger] : [...files], optional: true };
}

/** Used only if adding automatic evidence exceeds the original whole-envelope
 * budget. Never drop another document, truncate bytes or relax that budget. */
export function unloadOptionalTeamRegressionLedger(capture: TeamRegressionLedgerCapture): TeamCapturedContextFile[] | undefined {
  if (!capture.optional || !capture.files.some(file => isLedger(file) && file.state === "loaded")) return undefined;
  return capture.files.map(file => isLedger(file) ? unavailableLedger() : file);
}

/** Even an unavailable marker has a byte cost. If the original envelope has
 * no room for it, omit only this automatic row; the server observes missing
 * evidence rather than a new global gate. Required captured files stay intact. */
export function omitOptionalTeamRegressionLedger(capture: TeamRegressionLedgerCapture): TeamCapturedContextFile[] | undefined {
  if (!capture.optional || !capture.files.some(isLedger)) return undefined;
  return capture.files.filter(file => !isLedger(file));
}

function unavailableLedger(): TeamCapturedContextFile {
  return { path: TEAM_REGRESSION_LEDGER_PATH, scope: "project", state: "not_loaded", body: "", digest: "" };
}
