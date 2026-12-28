import { spawnSync } from "node:child_process";
import { readFileSync, mkdirSync, lstatSync, realpathSync } from "node:fs";
import { isAbsolute, join, dirname } from "node:path";
import { TeamContextError, teamIdentifier, teamBytesDigest, validateTeamHandoff } from "./team-context-protocol";
import { resolvePhysicalWorkspace, teamContextPaths, type PhysicalWorkspace } from "./team-workspace-lock";
import type { TeamHandoffFilePort } from "./team-context-store";
import { readOptionalTeamContextFile } from "./team-context-files";
import { readTeamProjectManifest, teamInitialProjectManifest, TEAM_INITIAL_CONSTRAINTS } from "./team-project-documents";

/** Calls the installed, trusted worker directly; no shell or network dispatch.
 * TxF keeps external writers and inode-replacing editors out through commit.
 * Unsupported Windows volumes fail closed without a weaker replacement path.
 */
export class WindowsNativeTeamHandoffFile implements TeamHandoffFilePort {
  readonly externalWriterCASVerified = true;
  readonly path: string;
  readonly proofDirectory: string;
  constructor(private readonly workerExecutable: string, localAppData: string,
    accountScope: string, workspaceId: string, private readonly physical: PhysicalWorkspace,
    private readonly assertWriteOwnership: () => void) {
    if (process.platform !== "win32" || !isAbsolute(workerExecutable)) {
      throw new TeamContextError("team_file_cas_unavailable", "Windows native HANDOFF worker required", 409);
    }
    const paths = teamContextPaths(localAppData, accountScope, workspaceId);
    this.path = join(physical.canonicalRoot, ".aiopentool", "HANDOFF.json");
    this.proofDirectory = join(paths.workspaceRoot, "handoff-proofs");
  }
  read(): string | null {
    try { return new TextDecoder("utf-8", { fatal: true }).decode(readFileSync(this.path)); }
    catch (error) { if ((error as NodeJS.ErrnoException).code === "ENOENT") return null; throw error; }
  }
  compareAndReplace(input: { commitId: string; expectedRaw: string; candidateRaw: string }): "applied" | "conflict" | "unknown" {
    this.assertWriteOwnership();
    const state = this.call("compare_and_replace", input.commitId, {
      expected_base64: Buffer.from(input.expectedRaw, "utf8").toString("base64"),
      candidate_base64: Buffer.from(input.candidateRaw, "utf8").toString("base64"),
    });
    return state === "applied" || state === "conflict" ? state : "unknown";
  }
  createIfAbsent(commitId: string, candidateRaw: string): "applied" | "conflict" | "unknown" {
    this.assertWriteOwnership();
    mkdirSync(dirname(this.path), { recursive: true });
    const state = this.call("compare_and_replace", commitId, { expected_absent: true,
      candidate_base64: Buffer.from(candidateRaw, "utf8").toString("base64") });
    return state === "applied" || state === "conflict" ? state : "unknown";
  }
  inspectCommit(commitId: string): "durably_applied" | "not_started" | "unknown" {
    const state = this.call("inspect", commitId);
    return state === "durably_applied" || state === "not_started" ? state : "unknown";
  }
  /** Prove this machine can CAS an adopted document without changing its
   * bytes or claiming its historical last_commit_id was committed here. */
  captureCapabilityProof(): () => boolean {
    const raw = this.read();
    if (raw === null) throw new Error("team_handoff_capability_unverified");
    validateTeamHandoff(raw);
    const parent = dirname(this.path), identity = (path: string, directory: boolean) => {
      const stat = lstatSync(path, { bigint: true });
      if (stat.isSymbolicLink() || (directory ? !stat.isDirectory() : !stat.isFile()) || realpathSync.native(path) !== path) {
        throw new Error("team_handoff_capability_identity_changed");
      }
      return stat.dev + ":" + stat.ino;
    };
    const parentIdentity = identity(parent, true), fileIdentity = identity(this.path, false);
    const check = () => {
      this.assertWriteOwnership();
      const root = resolvePhysicalWorkspace(this.physical.canonicalRoot);
      if (root.physicalId !== this.physical.physicalId || root.canonicalRoot !== this.physical.canonicalRoot
        || identity(parent, true) !== parentIdentity || identity(this.path, false) !== fileIdentity || this.read() !== raw) {
        throw new Error("team_handoff_capability_identity_changed");
      }
    };
    check();
    const commitId = "capability-" + teamBytesDigest(raw);
    if (this.inspectCommit(commitId) !== "durably_applied") {
      check();
      if (this.compareAndReplace({ commitId, expectedRaw: raw, candidateRaw: raw }) !== "applied") {
        throw new Error("team_handoff_capability_unverified");
      }
    }
    check();
    const verify = () => { check(); const proven = this.inspectCommit(commitId) === "durably_applied"; check(); return proven; };
    if (!verify()) throw new Error("team_handoff_capability_unverified");
    return verify;
  }
  /** Trusted explicit team admission only. These paths never enter model tools
   * and existing user bytes are preserved, including an empty constraint file. */
  ensureProjectDocuments(projectKey: string): void {
    this.assertWriteOwnership();
    const existing = readTeamProjectManifest(this.physical);
    if (existing && existing.projectKey !== projectKey) throw new Error("team_public_project_key_mismatch");
    const parent = dirname(this.path), checkRoot = () => {
      this.assertWriteOwnership();
      const actual = resolvePhysicalWorkspace(this.physical.canonicalRoot);
      if (actual.canonicalRoot !== this.physical.canonicalRoot || actual.physicalId !== this.physical.physicalId) throw new Error("team_workspace_identity_changed");
    };
    checkRoot();
    try { mkdirSync(parent); } catch (error) { if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error; }
    const before = lstatSync(parent, { bigint: true });
    if (!before.isDirectory() || before.isSymbolicLink() || realpathSync.native(parent) !== parent) throw new Error("team_project_directory_changed");
    const check = () => {
      checkRoot(); const after = lstatSync(parent, { bigint: true });
      if (!after.isDirectory() || after.isSymbolicLink() || realpathSync.native(parent) !== parent || after.dev !== before.dev || after.ino !== before.ino) throw new Error("team_project_directory_changed");
    };
    const ensure = (name: "project.json" | "CONSTRAINTS.md", content: string) => {
      check();
      if (readOptionalTeamContextFile(this.physical, ".aiopentool/" + name, 1024 * 1024)) { check(); return; }
      const path = join(parent, name), commitId = "initialize-" + name.replaceAll(".", "-");
      check();
      const state = this.call("compare_and_replace", commitId, { expected_absent: true, candidate_base64: Buffer.from(content).toString("base64") }, path);
      check();
      if (state !== "conflict" && this.call("inspect", commitId, {}, path) !== "durably_applied") throw new Error("team_project_initialization_unverified");
      const saved = readOptionalTeamContextFile(this.physical, ".aiopentool/" + name, 1024 * 1024);
      if (!saved || state !== "conflict" && saved.body !== content) throw new Error("team_project_initialization_unverified");
      check();
    };
    ensure("project.json", teamInitialProjectManifest(projectKey));
    const manifest = readTeamProjectManifest(this.physical);
    if (manifest?.projectKey !== projectKey) throw new Error("team_public_project_key_mismatch");
    ensure("CONSTRAINTS.md", TEAM_INITIAL_CONSTRAINTS); check();
  }
  private call(action: string, commitId: string, body: Record<string, string | boolean> = {}, path = this.path): string {
    teamIdentifier(commitId);
    const input = JSON.stringify({ version: 1, action, path, proof_directory: this.proofDirectory,
      commit_id: commitId, ...body });
    const child = spawnSync(this.workerExecutable, ["--team-handoff-file"], { input, encoding: "utf8",
      windowsHide: true, timeout: 20_000, maxBuffer: 8192, shell: false });
    if (child.error || child.status !== 0) return "unknown";
    try {
      const result = JSON.parse(child.stdout);
      if (result.version !== 1 || result.primitive !== "windows-txf/v1") return "unknown";
      if (result.error_code) return "unknown";
      return typeof result.state === "string" ? result.state : "unknown";
    } catch { return "unknown"; }
  }
}
