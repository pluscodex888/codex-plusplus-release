import { spawn, spawnSync } from "node:child_process";
import { lstatSync } from "node:fs";
import { isAbsolute } from "node:path";
import { randomUUID } from "node:crypto";
import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { verifyTeamRoleBundle, type TeamModelGrant, type TeamDynamicTool } from "./team-owned-provider";
import { teamOwnedEnvironment } from "./team-owned-app-server";
import { TeamOwnedProcessLifecycle } from "./team-owned-process-lifecycle";
import { TeamToolExecutionUnknown } from "./team-pre-tool-gate";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import { pixelArgs, pixelBinding, pixelInvalid, pixelJSON, pixelResult, pixelShape, TEAM_VISUAL_PIXEL_CAPABILITY } from "./team-visual-pixels-contract";

const primitive = "windows-team-visual-pixels/v1";
export const TEAM_VISUAL_PIXEL_TOOL: TeamDynamicTool = { type: "function", name: "team_compare_image_pixels", logicalName: "compare_image_pixels",
  description: "Compare every RGBA pixel of two server-frozen PNG files. Select only a binding_digest supplied by the role bundle. Returns exact equality/difference or blocked/inconclusive facts; no resizing, file writes, network, screenshot or composition provenance. Only the server can map independent facts to a declared narrow acceptance rule.",
  inputSchema: { type: "object", properties: { binding_digest: { type: "string", pattern: "^[a-f0-9]{64}$" } }, required: ["binding_digest"], additionalProperties: false } };
export function teamVisualPixelsAvailable(worker?: string): boolean {
  if (process.platform !== "win32" || !worker || !isAbsolute(worker)) return false;
  try {
    const r = spawnSync(worker, ["--team-compare-image-pixels"], { input: '{"version":1,"action":"probe"}\n', encoding: "utf8", windowsHide: true, shell: false, timeout: 2000, maxBuffer: 8192 });
    const v = pixelJSON(r.stdout, 8192);
    return !r.error && r.status === 0 && !r.signal && !r.stderr && canonicalJSON(v) === canonicalJSON({ version: 1, primitive, state: "available", capability: TEAM_VISUAL_PIXEL_CAPABILITY });
  } catch { return false; }
}
export function teamVisualPixelCapabilities(tools: readonly TeamDynamicTool[]): Record<string, unknown> {
  // Only the exact trusted tool object from the successful fixed Worker probe.
  return tools.includes(TEAM_VISUAL_PIXEL_TOOL) ? { visual_pixel_comparison: TEAM_VISUAL_PIXEL_CAPABILITY } : {};
}
export interface SelectedVisualPixels { readonly body: string; readonly digest: string; readonly binding: Record<string, any> }
/** NA teamScopeKey uses Go JSON, including integer IDs and HTML escaping. */
export function teamVisualPixelScopeKeys(owner: { relayUserId: string; answerUserId: string }, teamId: string,
  client: string, workspace: string, project: string, session: string, branch: string): { owner_key: string; binding_id: string } {
  const number = (v: string): string => { if (/^[1-9][0-9]{0,18}$/.exec(v)?.[0] !== v || BigInt(v) > 9223372036854775807n) pixelInvalid(); return v; };
  const quote = (v: string) => JSON.stringify(v).replace(/[<>&\u2028\u2029]/g, c => "\\u" + c.charCodeAt(0).toString(16).padStart(4, "0"));
  const owner_key = teamBytesDigest("[" + number(owner.relayUserId) + "," + quote(owner.answerUserId) + "]");
  return { owner_key, binding_id: teamBytesDigest("[" + [quote(owner_key), number(teamId), ...[client, workspace, project, session, branch].map(quote)].join(",") + "]") };
}
export class TeamVisualPixelPolicy {
  private readonly bindings = new Map<string, string>();
  constructor(bundle: Record<string, unknown>, grant: TeamModelGrant, expectedScope: Record<string, unknown>) {
    verifyTeamRoleBundle(bundle, grant); pixelShape(expectedScope, "scope");
    if (expectedScope.run_id !== grant.run_id || expectedScope.task_id !== grant.task_id || expectedScope.client_instance_id !== grant.client_instance_id
      || expectedScope.project_id !== bundle.project_id || expectedScope.input_snapshot_id !== bundle.input_snapshot_id || expectedScope.workspace_epoch !== bundle.workspace_epoch
      || expectedScope.role_key !== (bundle.role_snapshot as any)?.role_key || !Array.isArray(bundle.inputs) || !Array.isArray(bundle.review_targets)) pixelInvalid();
    const keys = new Set<string>();
    for (const input of bundle.inputs as any[]) {
      if (typeof input?.key !== "string" || keys.has(input.key)) pixelInvalid(); keys.add(input.key);
      if (!input.key.startsWith("visual_pixel_binding_")) continue;
      const b = pixelBinding(input.body), digest = teamBytesDigest(input.body);
      if (input.key !== "visual_pixel_binding_" + digest || input.state !== "loaded" || input.version !== digest || input.digest !== digest
        || input.source !== b.spec_origin.input_ref || canonicalJSON(b.scope) !== canonicalJSON(expectedScope)) pixelInvalid();
      if (b.review_target) {
        const t = b.review_target, matches = (bundle.review_targets as any[]).filter(x => x.task_id === t.task_id && x.role_key === t.role_key && x.submission_id === t.submission_id && x.result_digest === t.result_digest);
        if (matches.length !== 1 || b.acceptance_rules.some((r: any) => !matches[0].acceptance_ids?.includes(r.acceptance_id))) pixelInvalid();
      }
      if (this.bindings.has(digest)) pixelInvalid(); this.bindings.set(digest, input.body);
    }
    if (!this.bindings.size || this.bindings.size > 8) pixelInvalid();
  }
  select(args: unknown): SelectedVisualPixels {
    const digest = pixelArgs(args).binding_digest, body = this.bindings.get(digest); if (!body) pixelInvalid();
    return { body, digest, binding: pixelBinding(body) };
  }
}

export class TeamNativeVisualPixels {
  private readonly live = new Set<TeamOwnedProcessLifecycle>();
  constructor(private readonly worker: string, private readonly physical: PhysicalWorkspace) { if (!isAbsolute(worker)) pixelInvalid(); }
  private identity() {
    const s = lstatSync(this.physical.canonicalRoot, { bigint: true });
    if (!s.isDirectory() || s.isSymbolicLink() || !s.ino || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== this.physical.physicalId) throw Error("team_image_workspace_changed");
    return { volume: String(s.dev), file: String(s.ino) };
  }
  async execute(selected: SelectedVisualPixels, args: unknown, key: string, signal: AbortSignal, check: () => void, expires: number): Promise<OwnedTeamToolResult> {
    check(); signal.throwIfAborted(); const binding = pixelBinding(selected.body);
    if (selected.digest !== teamBytesDigest(selected.body) || pixelArgs(args).binding_digest !== selected.digest || key.length !== 64 || !/^[a-f0-9]{64}$/.test(key)
      || !Number.isSafeInteger(expires) || expires <= Date.now()) pixelInvalid();
    const command = { version: 1, action: "compare_image_pixels", operation_key: key, root: this.physical.canonicalRoot, root_identity: this.identity(),
      expires_at_ms: Math.min(expires, Date.now() + 30000), scope: binding.scope, binding_body: selected.body, binding_digest: selected.digest, arguments: pixelArgs(args) };
    check(); signal.throwIfAborted();
    const child = spawn(this.worker, ["--team-compare-image-pixels"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const life = new TeamOwnedProcessLifecycle(child, randomUUID()); this.live.add(life);
    let bytes = 0, buffer = "", final: OwnedTeamToolResult | undefined, failure: unknown, closed!: () => void;
    const done = new Promise<void>(r => { closed = r; });
    const fail = (e: unknown) => { if (failure) return; failure = e; life.terminate(); };
    child.once("close", closed); child.once("error", fail); child.stdin.on("error", fail);
    child.stderr.on("data", () => fail(Error("team_visual_pixel_worker_failed")));
    const decoder = new TextDecoder("utf8", { fatal: true });
    child.stdout.on("data", (chunk: Buffer) => {
      try {
        bytes += chunk.length; if (bytes > 270 * 1024) throw Error("team_visual_pixel_output_limit"); buffer += decoder.decode(chunk, { stream: true });
        const at = buffer.indexOf("\n"); if (at < 0) return;
        if (final) pixelInvalid();
        const frame = pixelJSON(buffer.slice(0, at), 270 * 1024); buffer = buffer.slice(at + 1);
        if (Object.keys(frame).sort().join(",") !== "operation_key,primitive,result,state,version" || frame.version !== 1 || frame.primitive !== primitive
          || frame.operation_key !== key || !["completed", "unknown"].includes(frame.state)) pixelInvalid();
        const r = pixelResult(frame.result, binding, selected.digest);
        final = { success: true, operationFacts: r.facts, contentItems: [{ type: "inputText", text: JSON.stringify(r) }] };
        if (buffer.trim()) pixelInvalid();
        if (frame.state === "unknown") fail(Error("team_visual_pixel_result_unknown"));
      } catch (e) { fail(e); }
    });
    const cancel = () => fail(signal.reason ?? Error("team_visual_pixel_canceled")); signal.addEventListener("abort", cancel, { once: true });
    const timer = setTimeout(() => fail(Error("team_visual_pixel_timeout")), Math.max(1, command.expires_at_ms - Date.now()));
    if (signal.aborted) cancel(); child.stdin.end(JSON.stringify(command) + "\n");
    try {
      await done; const exit = life.observedExit();
      try {
        buffer += decoder.decode(); if (failure) throw failure;
        if (!final || buffer.trim() || !exit || exit.exitCode !== 0 || exit.signal !== null) throw Error("team_visual_pixel_result_unknown");
        check(); signal.throwIfAborted(); this.identity(); if (Date.now() >= command.expires_at_ms) throw Error("team_visual_pixel_timeout");
      } catch (e) { if (final) throw new TeamToolExecutionUnknown(final); throw e; }
      return final!;
    } finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); child.stdin.destroy(); this.live.delete(life); }
  }
  async stop(): Promise<void> { await Promise.all([...this.live].map(p => p.stop())); }
}
