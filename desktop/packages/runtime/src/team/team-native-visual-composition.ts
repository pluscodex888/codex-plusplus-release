import { spawn, spawnSync } from "node:child_process";
import { lstatSync, mkdirSync } from "node:fs";
import { isAbsolute, join } from "node:path";
import { randomUUID } from "node:crypto";
import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { verifyTeamRoleBundle, type TeamModelGrant, type TeamDynamicTool } from "./team-owned-provider";
import { teamOwnedEnvironment } from "./team-owned-app-server";
import { TeamOwnedProcessLifecycle } from "./team-owned-process-lifecycle";
import { TeamToolExecutionUnknown } from "./team-pre-tool-gate";
import { teamVisualExecution } from "./team-visual-operation-start";
import { teamFixedWriteCapabilities } from "./team-native-fixed-write";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import { COMPOSITION_PRIMITIVE as primitive, compositionArgs, compositionBinding, compositionInvalid, compositionJSON, compositionResult, compositionShape,
  TEAM_VISUAL_COMPOSITION_CAPABILITY, type TeamCompositionExecution } from "./team-visual-composition-contract";

export const TEAM_VISUAL_COMPOSITION_TOOL: TeamDynamicTool = { type: "function", name: "team_compose_image_assets", logicalName: "compose_image_assets",
  description: "Compose server-frozen PNG layers into one new PNG using the approved recipe. Select only the binding_digest in this role bundle. The original visual approval and operation Begin are required. Returns native composition facts; it does not establish visual acceptance.",
  inputSchema: { type: "object", properties: { binding_digest: { type: "string", pattern: "^[a-f0-9]{64}$" } }, required: ["binding_digest"], additionalProperties: false } };
export function teamVisualCompositionAvailable(worker?: string): boolean {
  if (process.platform !== "win32" || !worker || !isAbsolute(worker) || !teamFixedWriteCapabilities(worker).visualOperationBegin) return false;
  try {
    const r = spawnSync(worker, ["--team-compose-image-assets"], { input: '{"version":1,"action":"probe"}\n', encoding: "utf8", windowsHide: true, shell: false, timeout: 2000, maxBuffer: 8192 });
    return !r.error && r.status === 0 && !r.signal && !r.stderr && canonicalJSON(compositionJSON(r.stdout, 8192))
      === canonicalJSON({ version: 1, primitive, state: "available", capability: TEAM_VISUAL_COMPOSITION_CAPABILITY });
  } catch { return false; }
}
export function teamVisualCompositionCapabilities(tools: readonly TeamDynamicTool[]): Record<string, unknown> {
  return tools.includes(TEAM_VISUAL_COMPOSITION_TOOL) ? { visual_asset_composition: TEAM_VISUAL_COMPOSITION_CAPABILITY } : {};
}
export interface SelectedVisualComposition { readonly body: string; readonly digest: string; readonly binding: Record<string, any> }
export class TeamVisualCompositionPolicy {
  private readonly body: string;
  private readonly digest: string;
  constructor(bundle: Record<string, unknown>, grant: TeamModelGrant, expectedScope: Record<string, unknown>) {
    verifyTeamRoleBundle(bundle, grant); compositionShape(expectedScope, "scope");
    if (!teamVisualExecution(grant.visual_execution) || !Array.isArray(bundle.allowed_tools) || !bundle.allowed_tools.includes("compose_image_assets") || bundle.allowed_tools.includes("compare_image_pixels")
      || expectedScope.run_id !== grant.run_id || expectedScope.task_id !== grant.task_id || expectedScope.client_instance_id !== grant.client_instance_id
      || expectedScope.project_id !== bundle.project_id || expectedScope.input_snapshot_id !== bundle.input_snapshot_id || expectedScope.workspace_epoch !== bundle.workspace_epoch
      || expectedScope.role_key !== (bundle.role_snapshot as any)?.role_key || !Array.isArray(bundle.inputs) || !Array.isArray(bundle.review_targets)) compositionInvalid();
    const keys = new Set<string>(); let selected: string | undefined;
    for (const input of bundle.inputs as any[]) {
      if (typeof input?.key !== "string" || keys.has(input.key)) compositionInvalid(); keys.add(input.key);
      if (!input.key.startsWith("visual_composition_binding_")) continue;
      const b = compositionBinding(input.body), digest = teamBytesDigest(input.body);
      if (selected || input.key !== "visual_composition_binding_" + digest || input.state !== "loaded" || input.version !== digest || input.digest !== digest
        || input.source !== b.recipe_origin.input_ref || canonicalJSON(b.scope) !== canonicalJSON(expectedScope)) compositionInvalid();
      for (const l of b.layers) {
        const o = l.source.origin;
        if (o.access === "assigned_review") {
          const targets = (bundle.review_targets as any[]).filter(t => t.task_id === o.task_id);
          if (targets.length !== 1 || targets[0].role_key !== o.role_key || targets[0].submission_id !== o.submission_id || targets[0].result_digest !== o.result_digest
            || targets[0].source_bundle_digest !== undefined && targets[0].source_bundle_digest !== o.source_bundle_digest) compositionInvalid();
        }
      }
      selected = input.body;
    }
    if (!selected) compositionInvalid(); this.body = selected; this.digest = teamBytesDigest(selected);
  }
  select(args: unknown): SelectedVisualComposition {
    if (compositionArgs(args).binding_digest !== this.digest) compositionInvalid();
    return { body: this.body, digest: this.digest, binding: compositionBinding(this.body) };
  }
}
export class TeamNativeVisualComposition {
  private readonly live = new Set<TeamOwnedProcessLifecycle>();
  constructor(private readonly worker: string, private readonly physical: PhysicalWorkspace, private readonly proofDirectory: string) {
    if (!isAbsolute(worker) || !isAbsolute(proofDirectory)) compositionInvalid();
  }
  private identity() {
    const s = lstatSync(this.physical.canonicalRoot, { bigint: true });
    if (!s.isDirectory() || s.isSymbolicLink() || !s.ino || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== this.physical.physicalId) throw Error("team_image_workspace_changed");
    return { volume: String(s.dev), file: String(s.ino) };
  }
  async execute(selected: SelectedVisualComposition, args: unknown, key: string, execution: TeamCompositionExecution, roots: readonly string[], signal: AbortSignal,
    check: () => void, budget: (result: OwnedTeamToolResult) => void, expires: number): Promise<OwnedTeamToolResult> {
    const binding = compositionBinding(selected.body); compositionShape(execution, "execution");
    if (selected.digest !== teamBytesDigest(selected.body) || compositionArgs(args).binding_digest !== selected.digest || !/^[a-f0-9]{64}$/.test(key)
      || !Number.isSafeInteger(expires) || expires <= Date.now()) compositionInvalid();
    const deadline = Math.min(expires, Date.now() + 30000);
    const assert = () => { check(); signal.throwIfAborted(); this.identity(); if (Date.now() >= deadline) throw Error("team_visual_composition_expired"); };
    assert(); const proof = join(this.proofDirectory, key); mkdirSync(proof, { recursive: true });
    const command = { version: 1, action: "compose_image_assets", operation_key: key, root: this.physical.canonicalRoot, root_identity: this.identity(),
      write_roots: roots, proof_directory: proof, expires_at_ms: deadline, scope: binding.scope, binding_body: selected.body, binding_digest: selected.digest,
      arguments: compositionArgs(args), execution: structuredClone(execution) };
    assert(); const child = spawn(this.worker, ["--team-compose-image-assets"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const life = new TeamOwnedProcessLifecycle(child, randomUUID()); this.live.add(life);
    let bytes = 0, buffer = "", ready: unknown, final: OwnedTeamToolResult | undefined, failure: unknown, closed!: () => void;
    const done = new Promise<void>(r => { closed = r; });
    const fail = (e: unknown) => { if (failure !== undefined) return; failure = e; life.terminate(); };
    child.once("close", closed); child.once("error", fail); child.stdin.on("error", fail);
    child.stderr.on("data", () => fail(Error("team_visual_composition_worker_failed")));
    const decoder = new TextDecoder("utf8", { fatal: true });
    child.stdout.on("data", (chunk: Buffer) => {
      try {
        if (failure !== undefined) return;
        bytes += chunk.length; if (bytes > 270 * 1024) throw Error("team_visual_composition_output_limit"); buffer += decoder.decode(chunk, { stream: true });
        for (;;) {
          const at = buffer.indexOf("\n"); if (at < 0) break;
          const frame = compositionJSON(buffer.slice(0, at), 135 * 1024); buffer = buffer.slice(at + 1);
          const fields = Object.keys(frame).sort().join(",");
          if (final || frame.version !== 1 || frame.primitive !== primitive || frame.operation_key !== key
            || (frame.phase === "ready" ? fields !== "operation_key,phase,primitive,result,version" : fields !== "operation_key,primitive,result,state,version" || frame.state !== "completed")) compositionInvalid();
          const r = compositionResult(frame.result, binding, selected.digest, execution);
          const result: OwnedTeamToolResult = { success: r.success, operationFacts: r.facts, artifacts: r.artifacts, contentItems: [{ type: "inputText", text: JSON.stringify(r) }] };
          if (frame.phase === "ready") {
            if (ready || !r.success) compositionInvalid(); assert(); budget(result); ready = r;
            child.stdin.write(JSON.stringify({ version: 1, action: "commit", operation_key: key }) + "\n");
          } else {
            if (r.success ? !ready || canonicalJSON(ready) !== canonicalJSON(r) : !!ready) compositionInvalid();
            final = result; assert();
          }
        }
      } catch (e) { fail(e); }
    });
    const cancel = () => fail(signal.reason ?? Error("team_visual_composition_canceled")); signal.addEventListener("abort", cancel, { once: true });
    const timer = setTimeout(() => fail(Error("team_visual_composition_timeout")), Math.max(1, deadline - Date.now()));
    if (signal.aborted) cancel(); child.stdin.write(JSON.stringify(command) + "\n");
    try {
      await done; const exit = life.observedExit();
      try { buffer += decoder.decode(); if (failure !== undefined) throw failure;
        if (!final || buffer.trim() || !exit || exit.exitCode !== 0 || exit.signal !== null) throw Error("team_visual_composition_result_unknown"); assert();
      } catch (e) { if (final) throw new TeamToolExecutionUnknown(final); throw e; }
      return final!;
    } finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); child.stdin.destroy(); this.live.delete(life); }
  }
  async stop(): Promise<void> { await Promise.all([...this.live].map(p => p.stop())); }
}
