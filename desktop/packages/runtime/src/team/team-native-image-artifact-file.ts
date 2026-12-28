import { spawn, spawnSync } from "node:child_process";
import { lstatSync, mkdirSync } from "node:fs";
import { dirname, extname, isAbsolute, join, relative, resolve } from "node:path";
import { randomUUID } from "node:crypto";
import { TeamOwnedProcessLifecycle } from "./team-owned-process-lifecycle";
import { teamOwnedEnvironment } from "./team-owned-app-server";
import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamImageArtifactFilePort } from "./team-image-role-executor";
import type { TeamImageFileFact } from "./team-image-role-journal";
import type { PhysicalWorkspace } from "./team-workspace-lock";

const primitive = "windows-team-image-txf/v1", maxBytes = 64 * 1024 * 1024;
const extensions: Readonly<Record<string, readonly string[]>> = { "image/png": [".png"], "image/jpeg": [".jpg", ".jpeg"], "image/webp": [".webp"], "image/gif": [".gif"] };

/** Private fixed worker protocol, with no shell, executable or arbitrary
 * command from the model. The native helper pins ancestors, atomically creates
 * the file plus proof and reads all bytes back before emitting a receipt. */
export class WindowsNativeTeamImageArtifactFile implements TeamImageArtifactFilePort {
  constructor(private readonly worker: string, private readonly physical: PhysicalWorkspace, private readonly proofDirectory: string) {
    if (process.platform !== "win32" || !isAbsolute(worker) || !isAbsolute(proofDirectory)) throw new Error("team_image_file_backend_unavailable");
  }
  assertAvailable(writePaths?: readonly string[]): void {
    if (writePaths) {
      this.identity();
      const roots = writePaths.map(path => this.relativePath(path));
      let available = false;
      for (const path of roots) {
        let current = this.physical.canonicalRoot;
        for (const part of path.split("/")) {
          current = join(current, part);
          if (lstatSync(current, { throwIfNoEntry: false })?.isSymbolicLink()) throw new Error("team_image_project_path_invalid");
        }
        const target = join(this.physical.canonicalRoot, path), info = lstatSync(target, { throwIfNoEntry: false });
        if (info?.isDirectory() || !info && Object.values(extensions).some(values => values.includes(extname(path).toLowerCase()))
          && lstatSync(dirname(target), { throwIfNoEntry: false })?.isDirectory()) available = true;
      }
      if (!available) throw new Error("team_image_output_parent_missing");
    }
    const child = spawnSync(this.worker, ["--team-image-artifact"], { input: '{"version":1,"action":"probe"}\n', encoding: "utf8",
      windowsHide: true, shell: false, timeout: 2000, maxBuffer: 8192 });
    let result: Record<string, unknown> | undefined;
    try { result = JSON.parse(child.stdout ?? ""); } catch {}
    if (child.error || child.status !== 0 || result?.version !== 1 || result.primitive !== primitive || result.state !== "available") throw new Error("team_image_file_backend_unavailable");
  }
  plan(input: Parameters<TeamImageArtifactFilePort["commit"]>[0]): TeamImageFileFact {
    if (!/^[a-f0-9]{32}$/.test(input.artifactId) || input.commitId !== "image-" + input.artifactId || !Buffer.isBuffer(input.bytes)
      || input.bytes.length < 1 || input.bytes.length > maxBytes || teamBytesDigest(input.bytes) !== input.sha256 || !extensions[input.mimeType]) throw new Error("team_image_file_input_invalid");
    const roots = input.writePaths.map(value => this.relativePath(value));
    if (!roots.length) throw new Error("team_image_write_denied");
    let path: string | undefined;
    for (const candidate of roots) {
      const full = join(this.physical.canonicalRoot, candidate), info = lstatSync(full, { throwIfNoEntry: false });
      if (info?.isSymbolicLink()) throw new Error("team_image_project_path_invalid");
      if (info?.isDirectory()) { path = candidate + "/image-" + input.artifactId + extensions[input.mimeType][0]; break; }
      if (extensions[input.mimeType].includes(extname(candidate).toLowerCase()) && lstatSync(dirname(full), { throwIfNoEntry: false })?.isDirectory()) { path = candidate; break; }
    }
    if (!path) throw new Error("team_image_output_parent_missing");
    this.identity();
    return { artifactId: input.artifactId, commitId: input.commitId, path, sha256: input.sha256, sizeBytes: input.bytes.length, mimeType: input.mimeType };
  }
  async commit(input: Parameters<TeamImageArtifactFilePort["commit"]>[0], signal: AbortSignal, check: () => void): Promise<TeamImageFileFact> {
    signal.throwIfAborted(); check(); const fact = this.plan(input), rootIdentity = this.identity();
    check(); mkdirSync(this.proofDirectory, { recursive: true });
    return this.call({ version: 1, action: "commit", root: this.physical.canonicalRoot, root_identity: rootIdentity,
      path: fact.path, write_roots: input.writePaths.map(value => join(this.physical.canonicalRoot, this.relativePath(value))), proof_directory: this.proofDirectory,
      artifact_id: input.artifactId, commit_id: input.commitId, sha256: input.sha256, mime_type: input.mimeType,
      size_bytes: input.bytes.length, bytes_base64: input.bytes.toString("base64"), expires_at_ms: Date.now() + 30_000 }, signal, check);
  }
  async verify(fact: TeamImageFileFact, signal: AbortSignal, check: () => void): Promise<void> {
    signal.throwIfAborted(); check();
    const path = this.relativePath(fact.path), full = join(this.physical.canonicalRoot, path);
    const found = await this.call({ version: 1, action: "verify", root: this.physical.canonicalRoot, root_identity: this.identity(),
      path, write_roots: [full], proof_directory: this.proofDirectory, artifact_id: fact.artifactId, commit_id: fact.commitId,
      sha256: fact.sha256, mime_type: fact.mimeType, size_bytes: fact.sizeBytes, expires_at_ms: Date.now() + 30_000 }, signal, check);
    if (canonicalJSON(found) !== canonicalJSON(fact)) throw new Error("team_image_file_changed");
  }
  private identity(): { volume: string; file: string } {
    const s = lstatSync(this.physical.canonicalRoot, { bigint: true });
    if (!s.isDirectory() || s.isSymbolicLink() || s.ino === 0n || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== this.physical.physicalId) throw new Error("team_image_workspace_changed");
    return { volume: String(s.dev), file: String(s.ino) };
  }
  private relativePath(value: string): string {
    if (typeof value !== "string" || !value || isAbsolute(value) || /[\\:\0*?<>|"]/.test(value) || value.split("/").some(p => !p || p === "." || p === ".." || /[. ]$/.test(p) || /^(?:\.aiopentool|\.git)$/i.test(p))) throw new Error("team_image_project_path_invalid");
    const suffix = relative(this.physical.canonicalRoot, resolve(this.physical.canonicalRoot, value));
    if (suffix === ".." || suffix.startsWith("..\\") || isAbsolute(suffix)) throw new Error("team_image_project_path_invalid"); return value;
  }
  private async call(command: Record<string, unknown>, signal: AbortSignal, check: () => void): Promise<TeamImageFileFact> {
    this.identity(); check(); signal.throwIfAborted();
    const child = spawn(this.worker, ["--team-image-artifact"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const lifecycle = new TeamOwnedProcessLifecycle(child, randomUUID());
    let pending = "", total = 0, ready = false, final: Record<string, any> | undefined, failure: unknown;
    let stopped!: () => void; const closed = new Promise<void>(resolve => { stopped = resolve; });
    let rejectStop!: (error: unknown) => void;
    const failed = new Promise<never>((_, reject) => { rejectStop = reject; });
    const fail = (error: unknown) => {
      if (failure !== undefined) return;
      failure = error;
      // A kill request is not an exit receipt. Bound observation and keep the
      // durable image intent unknown if this owned worker cannot be observed.
      lifecycle.terminate(); void lifecycle.stop(0, 2000).then(() => rejectStop(error), rejectStop);
    };
    child.once("close", stopped); child.once("error", fail); child.stdin.on("error", fail);
    child.stderr.on("data", () => fail(new Error("team_image_file_worker_error")));
    child.stdout.setEncoding("utf8");
    child.stdout.on("data", (chunk: string) => {
      total += Buffer.byteLength(chunk); if (total > 65536) { fail(new Error("team_image_file_output_limit")); return; }
      pending += chunk;
      for (;;) {
        const index = pending.indexOf("\n"); if (index < 0) break;
        const line = pending.slice(0, index); pending = pending.slice(index + 1);
        try {
          const frame = JSON.parse(line);
          if (frame?.version !== 1 || frame.primitive !== primitive || frame.commit_id !== command.commit_id || final) throw new Error("team_image_file_protocol_invalid");
          if (frame.phase === "ready") {
            if (ready || command.action !== "commit" || signal.aborted) throw new Error("team_image_file_protocol_invalid");
            check(); this.identity(); ready = true;
            child.stdin.write(JSON.stringify({ version: 1, action: "commit", commit_id: command.commit_id }) + "\n");
          } else final = frame;
        } catch (error) { fail(error); }
      }
    });
    const abort = () => fail(signal.reason ?? new Error("team_image_file_canceled"));
    signal.addEventListener("abort", abort, { once: true }); if (signal.aborted) abort();
    const timeout = setTimeout(() => fail(new Error("team_image_file_timeout")), 30_000);
    child.stdin.write(JSON.stringify(command) + "\n");
    try {
      await Promise.race([closed, failed]);
      const exit = lifecycle.observedExit();
      this.identity(); check(); signal.throwIfAborted();
      if (failure) throw failure;
      if (!exit || exit.exitCode !== 0 || exit.signal !== null || pending.trim() || final?.state !== "committed"
        || final.error_code || command.action === "commit" && !ready) throw new Error("team_image_file_commit_unconfirmed");
      const fact = final.fact as TeamImageFileFact;
      if (!fact || canonicalJSON(fact) !== canonicalJSON({ artifactId: command.artifact_id, commitId: command.commit_id, path: command.path,
        sha256: command.sha256, sizeBytes: command.size_bytes, mimeType: command.mime_type })) throw new Error("team_image_file_receipt_changed");
      return fact;
    } finally { clearTimeout(timeout); signal.removeEventListener("abort", abort); child.stdin.end(); }
  }
}
