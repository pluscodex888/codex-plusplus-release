import { spawn, spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { isAbsolute } from "node:path";
import { TeamOwnedProcessLifecycle, type TeamOwnedProcessExit } from "./team-owned-process-lifecycle";
import { TeamToolExecutionUnknown } from "./team-pre-tool-gate";
import { teamOwnedEnvironment } from "./team-owned-app-server";

export const TEAM_DIRECTORY_BROKER = "team-directory-broker/v1";
export interface TeamDirectoryBrokerRequest {
  version: 1; operation_key: string; expires_at_ms: number;
  command: { version: 1; action: "create_directory"; root: string; path: string; write_roots: readonly string[];
    root_identity: { volume: string; file: string } };
}

export function teamDirectoryBrokerAvailable(executable: string): boolean {
  if (process.platform !== "win32" || !isAbsolute(executable)) return false;
  try {
    const child = spawnSync(executable, ["--team-create-directory"], { input: '{"version":1,"action":"probe"}', encoding: "utf8",
      windowsHide: true, shell: false, timeout: 2000, maxBuffer: 8192 });
    const fact = child.status === 0 && !child.error ? JSON.parse(child.stdout) : undefined;
    return fact?.version === 1 && fact.state === "available" && fact.primitive === "windows-handle-relative-directory/v1" && fact.broker === TEAM_DIRECTORY_BROKER;
  } catch { return false; }
}

/** A fixed file broker, not an unsandboxed command port. The verified helper
 * itself enforces handle-relative, no-reparse, exclusive exact-path creation. */
export class TeamNativeDirectoryBroker {
  private active = new Set<TeamOwnedProcessLifecycle>();
  private closed = false;
  constructor(private readonly executable: string) {
    if (process.platform !== "win32" || !isAbsolute(executable)) throw new Error("team_directory_backend_unavailable");
  }
  async execute(request: TeamDirectoryBrokerRequest, signal: AbortSignal, assertAuthority: () => void,
    timeoutMs = 30_000): Promise<Record<string, unknown>> {
    if (this.closed || signal.aborted) throw new Error("team_directory_broker_stopped");
    if (!/^[a-f0-9]{64}$/.test(request.operation_key) || !Number.isSafeInteger(request.expires_at_ms)
      || request.expires_at_ms <= Date.now() || !Number.isInteger(timeoutMs) || timeoutMs < 1 || timeoutMs > 30_000) throw new Error("team_directory_broker_input_invalid");
    const body = JSON.stringify(request) + "\n";
    if (Buffer.byteLength(body) > 65536) throw new Error("team_directory_broker_input_invalid");
    assertAuthority();
    const startedAtMs = Date.now(), instance = randomUUID();
    const child = spawn(this.executable, ["--team-directory-broker"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const lifecycle = new TeamOwnedProcessLifecycle(child, instance); this.active.add(lifecycle);
    let stdout = "", stderr = "", buffered = "", finalRaw: string | undefined, commitSent = false, failure: string | undefined;
    let outputTruncated = false, closed = false, receipt: TeamOwnedProcessExit | undefined;
    let closeResolve!: () => void;
    const close = new Promise<void>(resolve => { closeResolve = resolve; });
    const fail = (code: string) => { failure ??= code; lifecycle.terminate(); };
    child.once("close", () => { closed = true; closeResolve(); });
    child.once("error", () => { failure ??= "team_directory_broker_process_error"; });
    child.stdin.on("error", () => fail("team_directory_broker_pipe_error"));
    child.stdout.setEncoding("utf8"); child.stderr.setEncoding("utf8");
    child.stderr.on("data", (chunk: string) => {
      if (Buffer.byteLength(stderr) + Buffer.byteLength(chunk) > 65536) { outputTruncated = true; fail("team_directory_broker_output_limit"); } else stderr += chunk;
    });
    child.stdout.on("data", (chunk: string) => {
      if (Buffer.byteLength(stdout) + Buffer.byteLength(chunk) > 65536) { outputTruncated = true; fail("team_directory_broker_output_limit"); return; }
      stdout += chunk; buffered += chunk;
      for (;;) {
        const index = buffered.indexOf("\n"); if (index < 0) break;
        const raw = buffered.slice(0, index); buffered = buffered.slice(index + 1);
        try {
          const frame = JSON.parse(raw);
          if (frame?.version !== 1 || frame.operation_key !== request.operation_key || finalRaw !== undefined) throw new Error();
          if (frame.phase === "ready") {
            if (commitSent || frame.primitive !== TEAM_DIRECTORY_BROKER || failure || signal.aborted || this.closed) throw new Error();
            assertAuthority();
            if (request.expires_at_ms <= Date.now()) throw new Error();
            commitSent = true;
            child.stdin.write(JSON.stringify({ version: 1, action: "commit", operation_key: request.operation_key }) + "\n");
          } else {
            if (frame.primitive !== "windows-handle-relative-directory/v1" || frame.broker !== TEAM_DIRECTORY_BROKER
              || (!commitSent && (frame.state !== "failed" || frame.creation?.created !== false))) throw new Error();
            finalRaw = raw;
          }
        } catch { fail("team_directory_broker_authority_or_protocol_changed"); }
      }
    });
    const abort = () => fail("team_directory_broker_canceled");
    signal.addEventListener("abort", abort, { once: true });
    if (signal.aborted) abort();
    const timeout = setTimeout(() => fail("team_directory_broker_timeout"), timeoutMs);
    child.stdin.write(body);
    let outerTimer: ReturnType<typeof setTimeout> | undefined;
    try {
      await Promise.race([close, new Promise<void>(resolve => { outerTimer = setTimeout(resolve, timeoutMs + 2000); })]);
      if (!closed) failure ??= "team_directory_broker_exit_unobserved";
      receipt = lifecycle.observedExit();
      if (!receipt) {
        try { receipt = await lifecycle.stop(0, 2000); } catch { failure ??= "team_directory_broker_exit_unobserved"; }
      }
      try { assertAuthority(); } catch { failure ??= "team_directory_broker_authority_changed"; }
      const response = { exitCode: receipt?.exitCode ?? null, signal: receipt?.signal ?? null, stdout: finalRaw ?? stdout, stderr,
        rawStdout: stdout, startedAtMs, endedAtMs: Date.now(), broker: TEAM_DIRECTORY_BROKER, brokerInstanceId: instance,
        operationKey: request.operation_key, commitSent, processExit: receipt, ...(outputTruncated ? { outputTruncated: true } : {}), ...(failure ? { failureCode: failure } : {}) };
      if (failure || !closed || !receipt || receipt.exitCode !== 0 || receipt.signal !== null || !finalRaw || buffered.trim()) {
        throw new TeamToolExecutionUnknown({ success: false, contentItems: [{ type: "inputText", text: JSON.stringify(response) }],
          ...(receipt?.exitCode !== null && receipt?.exitCode !== undefined ? { exit_code: receipt.exitCode } : {}) });
      }
      return response;
    } finally {
      clearTimeout(timeout); if (outerTimer) clearTimeout(outerTimer); signal.removeEventListener("abort", abort);
      if (lifecycle.observedExit()) this.active.delete(lifecycle);
    }
  }
  async stop(): Promise<void> {
    this.closed = true;
    for (const lifecycle of this.active) lifecycle.terminate();
    const results = await Promise.allSettled([...this.active].map(lifecycle => lifecycle.stop(0, 2000)));
    if (results.some(result => result.status === "rejected")) throw new Error("team_directory_broker_exit_unobserved");
    this.active.clear();
  }
}
