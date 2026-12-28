const stages = new Set(["input", "start", "resources", "launch", "capture", "shutdown", "resource_verify", "result", "publish", "reconcile", "reply"]);
const fallback = "team_runtime_page_capture_worker_failed";

/** One bounded ASCII diagnostic line; raw stderr never enters task context. */
export class TeamRuntimeCaptureDiagnostic {
  private bytes = Buffer.alloc(0);
  push(chunk: Buffer): Error | undefined {
    if (this.bytes.length + chunk.length > 128) return Error(fallback);
    this.bytes = Buffer.concat([this.bytes, chunk]);
    return this.bytes.includes(10) ? this.finish() : undefined;
  }
  finish(): Error | undefined {
    if (!this.bytes.length) return undefined;
    const line = this.bytes.toString("ascii");
    const match = /^team_runtime_page_capture_failed_([a-z_]+)\r?\n?$/.exec(line);
    const ascii = this.bytes.every(byte => byte < 128);
    return Error(ascii && match && stages.has(match[1]) ? `team_runtime_page_capture_failed_${match[1]}` : fallback);
  }
}
