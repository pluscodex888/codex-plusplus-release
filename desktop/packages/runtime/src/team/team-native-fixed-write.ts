import { spawn, spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { lstatSync, mkdirSync } from "node:fs";
import { isAbsolute, join } from "node:path";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { teamOwnedEnvironment } from "./team-owned-app-server";
import { TeamOwnedProcessLifecycle } from "./team-owned-process-lifecycle";
import { teamImageToolPath } from "./team-native-image-tools";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import { TeamToolExecutionUnknown } from "./team-pre-tool-gate";

export const TEAM_FIXED_WRITE_PRIMITIVE = "windows-team-fixed-write/v1";
export function teamFixedWriteAvailable(worker?: string): boolean {
  return teamFixedWriteCapabilities(worker).available;
}
export function teamFixedWriteCapabilities(worker?: string): { available: boolean; visualOperationBegin: boolean } {
  const unavailable = { available: false, visualOperationBegin: false };
  if (process.platform !== "win32" || !worker || !isAbsolute(worker)) return unavailable;
  try {
    const r = spawnSync(worker, ["--team-fixed-write"], { input: '{"version":1,"action":"probe"}\n', encoding: "utf8",
      windowsHide: true, shell: false, timeout: 2000, maxBuffer: 8192 });
    const v = parseTeamJSON(r.stdout) as Record<string, unknown>;
    const available = !r.error && r.status === 0 && v.version === 1 && v.primitive === TEAM_FIXED_WRITE_PRIMITIVE && v.state === "available";
    return { available, visualOperationBegin: available && v.visual_operation_begin === true };
  } catch { return unavailable; }
}

/** The Worker pins all ancestors and enforces the original exact write roots.
 * No parent-directory grant, shell or protected protocol-file write is added. */
export class TeamNativeFixedWrite {
  private live = new Set<TeamOwnedProcessLifecycle>();
  constructor(private readonly worker: string, private readonly physical: PhysicalWorkspace, private readonly proofDirectory: string) {
    if (!isAbsolute(worker) || !isAbsolute(proofDirectory)) throw new Error("team_fixed_write_unavailable");
  }
  private identity(): { volume: string; file: string } {
    const s = lstatSync(this.physical.canonicalRoot, { bigint: true });
    if (!s.isDirectory() || s.isSymbolicLink() || s.ino === 0n || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== this.physical.physicalId)
      throw new Error("team_fixed_write_root_changed");
    return { volume: String(s.dev), file: String(s.ino) };
  }
  async execute(args: Record<string, unknown>, key: string, roots: readonly string[], signal: AbortSignal,
    check: () => void, expiresAtMs: number): Promise<OwnedTeamToolResult> {
    const path = teamImageToolPath(args.path), content = args.content;
    if (Object.keys(args).sort().join(",") !== "content,path" || typeof content !== "string" || /[\uD800-\uDFFF]/u.test(content)
      || Buffer.byteLength(content) > 1024 * 1024 || !/^[a-f0-9]{64}$/.test(key)) throw new Error("team_fixed_write_invalid");
    const assert = () => { check(); signal.throwIfAborted(); this.identity();
      if (!Number.isSafeInteger(expiresAtMs) || expiresAtMs <= Date.now()) throw new Error("team_fixed_write_expired"); };
    assert(); const identity = this.identity(), proof = join(this.proofDirectory, key); mkdirSync(proof, { recursive: true });
    const command = { version: 1, action: "write_file", operation_key: key, root: this.physical.canonicalRoot, root_identity: identity,
      write_roots: roots, proof_directory: proof, expires_at_ms: Math.min(expiresAtMs, Date.now() + 30000), arguments: { path, content } };
    const expected = teamBytesDigest(content);
    const child = spawn(this.worker, ["--team-fixed-write"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const lifecycle = new TeamOwnedProcessLifecycle(child, randomUUID()); this.live.add(lifecycle);
    let pending = "", total = 0, ready: OwnedTeamToolResult | undefined, final: OwnedTeamToolResult | undefined, failure: unknown;
    let resolveClose!: () => void; const closed = new Promise<void>(r => { resolveClose = r; });
    let rejectFailure!: (e: unknown) => void; const failed = new Promise<never>((_, r) => { rejectFailure = r; });
    const fail = (e: unknown) => { if (failure !== undefined) return; failure = final ? new TeamToolExecutionUnknown(final) : e; lifecycle.terminate();
      void lifecycle.stop(0, 2000).then(() => rejectFailure(failure), () => rejectFailure(failure)); };
    child.once("close", resolveClose); child.once("error", fail); child.stdin.on("error", fail);
    child.stderr.on("data", () => fail(new Error("team_fixed_write_worker_failed")));
    child.stdout.setEncoding("utf8"); child.stdout.on("data", (chunk: string) => {
      if (failure !== undefined) return;
      total += Buffer.byteLength(chunk); if (total > 32768) { fail(new Error("team_fixed_write_output_limit")); return; } pending += chunk;
      for (;;) {
        const i = pending.indexOf("\n"); if (i < 0) break; const line = pending.slice(0, i); pending = pending.slice(i + 1);
        try {
          const frame = parseTeamJSON(line) as Record<string, any>;
          if (final || frame.version !== 1 || frame.primitive !== TEAM_FIXED_WRITE_PRIMITIVE || frame.operation_key !== key)
            throw new Error("team_fixed_write_protocol_invalid");
          const fields = Object.keys(frame).sort().join(",");
          if (frame.phase === "ready" ? fields !== "operation_key,phase,primitive,result,version" : fields !== "operation_key,primitive,result,state,version" || frame.state !== "completed")
            throw new Error("team_fixed_write_result_unknown");
          const result = frame.result as OwnedTeamToolResult;
          if (!result || Object.keys(result).sort().join(",") !== "artifacts,contentItems,exit_code,success" || result.success !== true || result.exit_code !== 0
            || !Array.isArray(result.artifacts) || result.artifacts.length !== 1 || canonicalJSON(result.artifacts[0]) !== canonicalJSON({ path, digest: expected, state: "completed" })
            || !Array.isArray(result.contentItems) || result.contentItems.length !== 1) throw new Error("team_fixed_write_fact_invalid");
          const item = result.contentItems[0] as Record<string, unknown>;
          if (!item || Object.keys(item).sort().join(",") !== "text,type" || item.type !== "inputText" || typeof item.text !== "string" || Buffer.byteLength(item.text) > 8192)
            throw new Error("team_fixed_write_fact_invalid");
          if (canonicalJSON(parseTeamJSON(item.text)) !== canonicalJSON({ path, sha256: expected, bytes: Buffer.byteLength(content) }))
            throw new Error("team_fixed_write_fact_invalid");
          if (frame.phase === "ready") {
            assert();
            if (ready) throw new Error("team_fixed_write_protocol_invalid"); ready = result;
            child.stdin.write(JSON.stringify({ version: 1, action: "commit", operation_key: key }) + "\n");
          } else {
            if (!ready || canonicalJSON(result) !== canonicalJSON(ready)) throw new Error("team_fixed_write_fact_changed"); final = result;
            try { assert(); } catch { throw new TeamToolExecutionUnknown(final); }
          }
        } catch (e) { fail(e); return; }
      }
    });
    const cancel = () => fail(final ? new TeamToolExecutionUnknown(final) : signal.reason ?? new Error("team_fixed_write_canceled")); signal.addEventListener("abort", cancel, { once: true }); if (signal.aborted) cancel();
    const timer = setTimeout(() => fail(new Error("team_fixed_write_timeout")), 30000); child.stdin.write(JSON.stringify(command) + "\n");
    try { await Promise.race([closed, failed]); const exit = lifecycle.observedExit();
      try { assert(); } catch (error) { throw final ? new TeamToolExecutionUnknown(final) : error; }
      if (failure) throw failure; if (!exit || exit.exitCode !== 0 || exit.signal !== null || pending.length || !final)
        throw final ? new TeamToolExecutionUnknown(final) : new Error("team_fixed_write_result_unknown"); return final;
    } finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); child.stdin.end(); this.live.delete(lifecycle); }
  }
  async stop(): Promise<void> { await Promise.all([...this.live].map(p => p.stop())); }
}
