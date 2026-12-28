import { closeSync, fstatSync, lstatSync, openSync, readSync, realpathSync, statSync } from "node:fs";
import { isAbsolute, join, relative } from "node:path";
import { resolvePhysicalWorkspace, type PhysicalWorkspace } from "./team-workspace-lock";
import { TEAM_CONTEXT_BYTE_BUDGET, TeamContextError, teamBytesDigest, validateTeamObjectiveContext } from "./team-context-protocol";

export type TeamCapturedContextFile = Record<string, string>;

function current(workspace: PhysicalWorkspace): void {
  const actual = resolvePhysicalWorkspace(workspace.canonicalRoot);
  if (actual.canonicalRoot !== workspace.canonicalRoot || actual.physicalId !== workspace.physicalId)
    throw new TeamContextError("team_workspace_identity_changed", "bound project directory changed", 409);
}
function safePath(path: string): void {
  if (!path || path.length > 1024 || /[\\:\u0000]/.test(path) || path.startsWith("/")
    || path.split("/").some(piece => !piece || piece === "." || piece === ".."))
    throw new TeamContextError("team_file_context_path_invalid", "invalid declared project document path");
}

/** Only a trusted registered workspace plus an explicitly declared relative
 * document selects a file. No model argument, directory scan or name inference. */
export function readTeamContextFile(workspace: PhysicalWorkspace, path: string, byteBudget = TEAM_CONTEXT_BYTE_BUDGET): TeamCapturedContextFile {
  safePath(path); current(workspace);
  const file = join(workspace.canonicalRoot, ...path.split("/"));
  let fd: number | undefined;
  try {
    const resolved = realpathSync.native(file), suffix = relative(workspace.canonicalRoot, resolved);
    if (isAbsolute(suffix) || suffix === ".." || suffix.startsWith("..\\") || suffix.startsWith("../"))
      throw new TeamContextError("team_file_context_outside_workspace", "declared document is outside the project", 409);
    const before = statSync(resolved, { bigint: true });
    if (!before.isFile()) throw changed();
    if (before.size > BigInt(byteBudget)) throw new TeamContextError("team_context_too_large", "project document exceeds its byte budget", 413);
    fd = openSync(resolved, "r");
    const opened = fstatSync(fd, { bigint: true });
    if (before.dev !== opened.dev || before.ino !== opened.ino || !opened.isFile()) throw changed();
    const bytes = Buffer.alloc(byteBudget + 1); let total = 0;
    for (;;) { const n = readSync(fd, bytes, total, bytes.length - total, total); if (!n) break; total += n; if (total > byteBudget) throw new TeamContextError("team_context_too_large", "project document exceeds its byte budget", 413); }
    const after = fstatSync(fd, { bigint: true }), named = statSync(file, { bigint: true });
    if (realpathSync.native(file) !== resolved || named.dev !== opened.dev || named.ino !== opened.ino
      || after.dev !== opened.dev || after.ino !== opened.ino || after.size !== BigInt(total)
      || before.size !== after.size || before.mtimeNs !== after.mtimeNs || before.ctimeNs !== after.ctimeNs) throw changed();
    current(workspace);
    const body = new TextDecoder("utf8", { fatal: true, ignoreBOM: true }).decode(bytes.subarray(0, total));
    return { path, scope: "project", state: "loaded", body, digest: teamBytesDigest(body) };
  } catch (error) {
    current(workspace);
    // Absence before opening is data. A disappearing/replaced opened file is a
    // conflict, never a fabricated missing file or an authorized retry.
    if ((error as NodeJS.ErrnoException).code === "ENOENT" && fd === undefined)
      return { path, scope: "project", state: "not_loaded", body: "", digest: "" };
    throw error;
  } finally { if (fd !== undefined) closeSync(fd); }
}

/** Optional means confirmed absence before a read, never a failed read. Parent
 * identities are checked on both sides so a dangling link or replaced path is
 * not mistaken for a project that has no optional instruction file. */
export function readOptionalTeamContextFile(workspace: PhysicalWorkspace, path: string, byteBudget = TEAM_CONTEXT_BYTE_BUDGET): TeamCapturedContextFile | undefined {
  safePath(path); current(workspace);
  const parents: Array<{ path: string; resolved: string; dev: bigint; ino: bigint }> = [];
  const check = () => {
    current(workspace);
    for (const parent of parents) {
      const stat = statSync(parent.path, { bigint: true });
      if (!stat.isDirectory() || realpathSync.native(parent.path) !== parent.resolved || stat.dev !== parent.dev || stat.ino !== parent.ino) throw changed();
    }
  };
  const pieces = path.split("/");
  for (let i = 0; i < pieces.length; i++) {
    const name = join(workspace.canonicalRoot, ...pieces.slice(0, i + 1));
    try { lstatSync(name); }
    catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
      check();
      // A second observation must still be absent after checking its parents.
      try { lstatSync(name); } catch (again) {
        if ((again as NodeJS.ErrnoException).code === "ENOENT") { check(); return undefined; }
        throw again;
      }
      throw changed();
    }
    const resolved = realpathSync.native(name), suffix = relative(workspace.canonicalRoot, resolved);
    if (isAbsolute(suffix) || suffix === ".." || suffix.startsWith("..\\") || suffix.startsWith("../"))
      throw new TeamContextError("team_file_context_outside_workspace", "declared document is outside the project", 409);
    if (i < pieces.length - 1) {
      const stat = statSync(name, { bigint: true }); if (!stat.isDirectory()) throw changed();
      parents.push({ path: name, resolved, dev: stat.dev, ino: stat.ino });
    }
  }
  const file = readTeamContextFile(workspace, path, byteBudget); check();
  if (file.state !== "loaded") throw changed();
  return file;
}

export function readTeamObjectiveFiles(workspace: PhysicalWorkspace, objectives: unknown,
  constraints: readonly TeamCapturedContextFile[], previous: readonly TeamCapturedContextFile[] = []): TeamCapturedContextFile[] {
  validateTeamObjectiveContext(objectives); current(workspace);
  const goal = objectives as Record<string, unknown> | undefined | null;
  const refs = new Set<string>(["document_refs", "business_design_refs", "technical_design_refs"].flatMap(key => (goal?.[key] ?? []) as string[]));
  const fixed = new Set(constraints.map(file => file.path)), files: TeamCapturedContextFile[] = [], seen = new Set<string>();
  let bytes = 2;
  const append = (file: TeamCapturedContextFile) => {
    bytes += Buffer.byteLength(JSON.stringify(file)) + (files.length ? 1 : 0);
    if (bytes > TEAM_CONTEXT_BYTE_BUDGET) throw new TeamContextError("team_context_too_large", "project documents exceed the context byte budget", 413);
    files.push(file);
  };
  for (const file of previous) {
    if (seen.has(file.path)) throw new TeamContextError("team_context_invalid", "duplicate project document");
    seen.add(file.path);
    if (!refs.has(file.path) && !fixed.has(file.path)) append({ ...file });
  }
  for (const path of refs) { safePath(path); if (!fixed.has(path)) append(readTeamContextFile(workspace, path)); }
  current(workspace); return files;
}
function changed(): TeamContextError { return new TeamContextError("team_file_context_changed", "project document changed while being read", 409); }
