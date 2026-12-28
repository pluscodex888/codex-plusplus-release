import { spawn, spawnSync } from "node:child_process";
import { lstatSync, mkdirSync } from "node:fs";
import { isAbsolute, join, resolve } from "node:path";
import { randomUUID } from "node:crypto";
import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { teamOwnedEnvironment } from "./team-owned-app-server";
import { TeamOwnedProcessLifecycle } from "./team-owned-process-lifecycle";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import type { TeamDynamicTool } from "./team-owned-provider";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";

export const TEAM_IMAGE_TOOL_PRIMITIVE = "windows-team-image-operation/v1";
const digest = /^[a-f0-9]{64}$/, maxPreview = 384 * 1024;
// Only prepareTeamImageOperation errors can be a proven no-write failure.
// File access/commit/transport failures are never normalized into this set.
const preReadyFailures = new Set(["team_image_bytes_limit", "team_image_format_unsupported", "team_image_pixel_limit", "team_image_decode_failed",
  "team_image_animation_unsupported", "team_image_source_changed", "team_image_crop_invalid", "team_image_resize_invalid", "team_image_encode_failed", "team_image_preview_limit"]);
const rectSchema = { type: "object", properties: { x: { type: "integer", minimum: 0 }, y: { type: "integer", minimum: 0 }, width: { type: "integer", minimum: 1 }, height: { type: "integer", minimum: 1 } }, required: ["x", "y", "width", "height"], additionalProperties: false };
export const TEAM_IMAGE_TOOLS: readonly TeamDynamicTool[] = [
  { type: "function", name: "team_inspect_image", logicalName: "inspect_image", description: "Decode a local PNG/JPEG and show an explicitly scaled preview. Reports actual dimensions, SHA256 and transparency; color space remains unknown. Does not assess design quality.", inputSchema: { type: "object", properties: { path: { type: "string" }, expected_sha256: { type: "string", pattern: "^[a-f0-9]{64}$" } }, required: ["path"], additionalProperties: false } },
  { type: "function", name: "team_crop_image", logicalName: "crop_image", description: "Crop a verified local PNG/JPEG to a new PNG within granted paths. Pixel coordinates refer to stored pixels, no EXIF rotation. Never overwrites. Shows the resulting image with actual file evidence.", inputSchema: { type: "object", properties: { path: { type: "string" }, source_sha256: { type: "string", pattern: "^[a-f0-9]{64}$" }, output_path: { type: "string" }, rect: rectSchema }, required: ["path", "source_sha256", "output_path", "rect"], additionalProperties: false } },
];
export const TEAM_IMAGE_RESIZE_TOOL: TeamDynamicTool = { type: "function", name: "team_resize_image", logicalName: "resize_image",
  description: "Export a verified local PNG/JPEG at explicit pixel dimensions to a new PNG within granted paths. Never overwrites. Choose nearest for pixel art or bilinear for premultiplied-alpha interpolation. Does not add source detail; dimensions and aspect ratio must follow the asset specification.",
  inputSchema: { type: "object", properties: { path: { type: "string" }, source_sha256: { type: "string", pattern: "^[a-f0-9]{64}$" }, output_path: { type: "string" },
    resize: { type: "object", properties: { width: { type: "integer", minimum: 1, maximum: 16384 }, height: { type: "integer", minimum: 1, maximum: 16384 }, filter: { enum: ["nearest", "bilinear"] } }, required: ["width", "height", "filter"], additionalProperties: false } },
    required: ["path", "source_sha256", "output_path", "resize"], additionalProperties: false } };

export function teamImageToolsFromProbe(probe: unknown): readonly TeamDynamicTool[] {
  const v = probe as any;
  if (!v || v.version !== 1 || v.primitive !== TEAM_IMAGE_TOOL_PRIMITIVE || v.state !== "available") return [];
  // Historical v1 probes had no operation list. Never infer resize support from
  // that legacy capability or from a different tool's presence.
  return [...TEAM_IMAGE_TOOLS, ...(Array.isArray(v.operations) && v.operations.includes("resize_image") ? [TEAM_IMAGE_RESIZE_TOOL] : [])];
}
export function availableTeamImageTools(worker?: string): readonly TeamDynamicTool[] {
  if (process.platform !== "win32" || !worker || !isAbsolute(worker)) return [];
  try {
    const r = spawnSync(worker, ["--team-image-operation"], { input: '{"version":1,"action":"probe"}\n', encoding: "utf8", windowsHide: true, shell: false, timeout: 2000, maxBuffer: 8192 });
    return !r.error && r.status === 0 ? teamImageToolsFromProbe(JSON.parse(r.stdout)) : [];
  } catch { return []; }
}

export function teamImageToolsAvailable(worker?: string): boolean {
  return availableTeamImageTools(worker).length > 0;
}
export function teamImageToolPath(value: unknown): string {
  if (typeof value !== "string" || !value || Buffer.byteLength(value) > 4096 || isAbsolute(value) || /[\\:\0*?<>|"\uD800-\uDFFF]/u.test(value)
    || value.split("/").some(p => !p || p === "." || p === ".." || /[. ]$/.test(p) || /^(?:\.aiopentool|\.git)$/i.test(p) || /^\.team-new-/i.test(p) || /^(?:CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])(?:\.|$)/i.test(p))) throw new Error("team_image_project_path_invalid");
  return value;
}
export function parseTeamImageToolArgs(tool: string, args: unknown): Record<string, any> {
  if (!args || typeof args !== "object" || Array.isArray(args)) throw new Error("team_image_arguments_invalid");
  const a = args as Record<string, any>, allowed = tool === "inspect_image" ? ["path", "expected_sha256"] : tool === "crop_image" ? ["path", "source_sha256", "output_path", "rect"] : tool === "resize_image" ? ["path", "source_sha256", "output_path", "resize"] : [];
  if (!allowed.length || Object.keys(a).some(k => !allowed.includes(k))) throw new Error("team_image_arguments_invalid");
  teamImageToolPath(a.path);
  if (tool === "inspect_image") { if (a.expected_sha256 !== undefined && (typeof a.expected_sha256 !== "string" || !digest.test(a.expected_sha256))) throw new Error("team_image_arguments_invalid"); }
  else {
    if (typeof a.source_sha256 !== "string" || !digest.test(a.source_sha256) || teamImageToolPath(a.output_path).toLowerCase() === a.path.toLowerCase() || !a.output_path.endsWith(".png")) throw new Error("team_image_arguments_invalid");
    if (tool === "resize_image") {
      if (!validResize(a.resize)) throw new Error("team_image_arguments_invalid");
    } else {
      const r = a.rect;
      if (!r || typeof r !== "object" || Array.isArray(r) || Object.keys(r).sort().join(",") !== "height,width,x,y" || Object.values(r).some(n => !Number.isSafeInteger(n) || Number(n) < 0 || Number(n) > 16384) || r.width < 1 || r.height < 1) throw new Error("team_image_arguments_invalid");
    }
  }
  return a;
}

export class TeamNativeImageTools {
  private live = new Set<TeamOwnedProcessLifecycle>();
  constructor(private readonly worker: string, private readonly physical: PhysicalWorkspace, private readonly proofDirectory: string) {
    if (!isAbsolute(worker) || !isAbsolute(proofDirectory)) throw new Error("team_image_backend_unavailable");
  }
  private identity(): { volume: string; file: string } {
    const s = lstatSync(this.physical.canonicalRoot, { bigint: true });
    if (!s.isDirectory() || s.isSymbolicLink() || s.ino === 0n || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== this.physical.physicalId) throw new Error("team_image_workspace_changed");
    return { volume: String(s.dev), file: String(s.ino) };
  }
  async execute(tool: string, args: unknown, key: string, roots: readonly string[], signal: AbortSignal, check: () => void,
    checkBudget: (result: OwnedTeamToolResult) => void, grantExpiresAtMs = Date.now() + 30000): Promise<OwnedTeamToolResult> {
    const a = parseTeamImageToolArgs(tool, args); if (!digest.test(key)) throw new Error("team_image_operation_key_invalid");
    check(); signal.throwIfAborted(); const identity = this.identity();
    if (!Number.isSafeInteger(grantExpiresAtMs) || grantExpiresAtMs <= Date.now()) throw new Error("team_image_authority_expired");
    const proof = join(this.proofDirectory, key);
    if (tool !== "inspect_image") mkdirSync(proof, { recursive: true });
    const command = { version: 1, action: tool, operation_key: key, root: this.physical.canonicalRoot, root_identity: identity,
      write_roots: roots, proof_directory: proof, expires_at_ms: Math.min(grantExpiresAtMs, Date.now() + 30000), arguments: a };
    const child = spawn(this.worker, ["--team-image-operation"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const lifecycle = new TeamOwnedProcessLifecycle(child, randomUUID()); this.live.add(lifecycle);
    let pending = "", total = 0, ready: OwnedTeamToolResult | undefined, final: OwnedTeamToolResult | undefined, knownFailure: OwnedTeamToolResult | undefined, failure: unknown;
    let resolveClose!: () => void; const closed = new Promise<void>(r => { resolveClose = r; });
    let rejectFailure!: (e: unknown) => void; const failed = new Promise<never>((_, r) => { rejectFailure = r; });
    const fail = (e: unknown) => { if (failure !== undefined) return; failure = e; lifecycle.terminate(); void lifecycle.stop(0, 2000).then(() => rejectFailure(e), rejectFailure); };
    child.once("close", resolveClose); child.once("error", fail); child.stdin.on("error", fail); child.stderr.on("data", () => fail(new Error("team_image_worker_failed")));
    child.stdout.setEncoding("utf8"); child.stdout.on("data", (chunk: string) => {
      total += Buffer.byteLength(chunk); if (total > 2 * 1024 * 1024) { fail(new Error("team_image_worker_output_limit")); return; } pending += chunk;
      for (;;) { const i = pending.indexOf("\n"); if (i < 0) break; const line = pending.slice(0, i); pending = pending.slice(i + 1);
        try {
          const frame = JSON.parse(line);
          if (final || knownFailure || frame.version !== 1 || frame.primitive !== TEAM_IMAGE_TOOL_PRIMITIVE || frame.operation_key !== key) throw new Error("team_image_worker_protocol_invalid");
          if (frame.state === "failed") {
            if (ready || Object.keys(frame).sort().join(",") !== "error_code,operation_key,primitive,state,version" || !preReadyFailures.has(frame.error_code)) throw new Error("team_image_result_unknown");
            // A frame alone proves nothing: await clean actual process exit,
            // reject any later bytes, then recheck owner/root/cancellation.
            knownFailure = { success: false, contentItems: [{ type: "inputText", text: JSON.stringify({ error_code: frame.error_code, state: "failed", may_have_written: false }) }] };
            continue;
          }
          if (frame.state === "unknown") throw new Error(typeof frame.error_code === "string" && /^team_image_[a-z_]+$/.test(frame.error_code) ? frame.error_code : "team_image_worker_failed");
          const result = imageReply(frame, tool, a); check(); signal.throwIfAborted(); this.identity(); checkBudget(result);
          if (frame.phase === "ready") {
            if (tool === "inspect_image" || ready || frame.state !== undefined) throw new Error("team_image_worker_protocol_invalid");
            ready = result; child.stdin.write(JSON.stringify({ version: 1, action: "commit", operation_key: key }) + "\n");
          } else {
            if (frame.state !== "completed" || tool !== "inspect_image" && (!ready || canonicalJSON(result) !== canonicalJSON(ready))) throw new Error("team_image_worker_protocol_invalid"); final = result;
          }
        } catch (e) { fail(e); }
      }
    });
    const cancel = () => fail(signal.reason ?? new Error("team_image_canceled")); signal.addEventListener("abort", cancel, { once: true }); if (signal.aborted) cancel();
    const timer = setTimeout(() => fail(new Error("team_image_timeout")), 30000); child.stdin.write(JSON.stringify(command) + "\n");
    try {
      await Promise.race([closed, failed]); const exit = lifecycle.observedExit(); check(); signal.throwIfAborted(); this.identity();
      if (failure) throw failure; if (!exit || exit.exitCode !== 0 || exit.signal !== null || pending.length || !final && !knownFailure) throw new Error("team_image_result_unknown"); return (final ?? knownFailure)!;
    } finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); child.stdin.end(); this.live.delete(lifecycle); }
  }
  async stop(): Promise<void> { await Promise.all([...this.live].map(p => p.stop())); }
}

function imageReply(frame: any, tool: string, args: Record<string, any>): OwnedTeamToolResult {
  const f = frame.fact, p = f?.preview;
  if (!f || f.schema !== "team-image-operation/v1" || f.operation !== tool || !validDecoded(f.source) || f.source.path !== args.path
    || args.expected_sha256 && f.source.sha256 !== args.expected_sha256 || args.source_sha256 && f.source.sha256 !== args.source_sha256) throw new Error("team_image_fact_invalid");
  if (tool !== "inspect_image") {
    const out = f.output;
    if (!validDecoded(out) || out.path !== args.output_path || out.mime_type !== "image/png" || out.source_sha256 !== f.source.sha256) throw new Error("team_image_fact_invalid");
    if (tool === "crop_image" ? out.resize !== undefined || canonicalJSON(out.rect) !== canonicalJSON(args.rect) || out.width !== args.rect.width || out.height !== args.rect.height
      : out.rect !== undefined || !validResize(out.resize) || canonicalJSON(out.resize) !== canonicalJSON(args.resize) || out.width !== args.resize.width || out.height !== args.resize.height) throw new Error("team_image_fact_invalid");
  } else if (f.output !== undefined) throw new Error("team_image_fact_invalid");
  const source = f.output ?? f.source, max = Math.max(source.width, source.height), w = max > 256 ? Math.max(1, Math.floor(source.width * 256 / max)) : source.width, h = max > 256 ? Math.max(1, Math.floor(source.height * 256 / max)) : source.height;
  if (!p || p.source_sha256 !== source.sha256 || p.transform !== "nearest-neighbor-fit-256/v1" || p.mime_type !== "image/png" || p.width !== w || p.height !== h || typeof frame.preview_base64 !== "string") throw new Error("team_image_preview_invalid");
  const raw = Buffer.from(frame.preview_base64, "base64");
  if (raw.length < 24 || raw.length > maxPreview || raw.toString("base64") !== frame.preview_base64 || raw.length !== p.size_bytes || teamBytesDigest(raw) !== p.sha256
    || raw.subarray(0, 8).toString("hex") !== "89504e470d0a1a0a" || raw.readUInt32BE(16) !== w || raw.readUInt32BE(20) !== h) throw new Error("team_image_preview_invalid");
  return { success: true, contentItems: [{ type: "inputText", text: JSON.stringify(f) }, { type: "inputImage", imageUrl: "data:image/png;base64," + frame.preview_base64 }], operationFacts: f,
    ...(f.output ? { artifacts: [{ path: f.output.path, digest: f.output.sha256, state: "completed" as const }] } : {}) };
}
function validDecoded(f: any): boolean { return Boolean(f && typeof f.path === "string" && digest.test(f.sha256) && ["image/png", "image/jpeg"].includes(f.mime_type)
  && Number.isSafeInteger(f.size_bytes) && f.size_bytes > 0 && f.size_bytes <= 64 * 1024 * 1024 && Number.isSafeInteger(f.width) && Number.isSafeInteger(f.height)
  && f.width > 0 && f.height > 0 && f.width <= 16384 && f.height <= 16384 && f.width * f.height <= 16 * 1024 * 1024
  && Number.isInteger(f.alpha_min) && Number.isInteger(f.alpha_max) && f.alpha_min >= 0 && f.alpha_max <= 255 && f.alpha_min <= f.alpha_max
  && f.has_transparency === (f.alpha_min < 255) && f.color_space === "unknown"); }

function validResize(r: any): boolean {
  return Boolean(r && typeof r === "object" && !Array.isArray(r) && Object.keys(r).sort().join(",") === "filter,height,width"
    && Number.isSafeInteger(r.width) && Number.isSafeInteger(r.height) && r.width > 0 && r.height > 0 && r.width <= 16384 && r.height <= 16384
    && r.width * r.height <= 16 * 1024 * 1024 && ["nearest", "bilinear"].includes(r.filter));
}
