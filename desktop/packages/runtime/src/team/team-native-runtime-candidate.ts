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
import { RUNTIME_CANDIDATE_PRIMITIVE as primitive, candidateAdmission, candidateArgs, candidateBinding, candidateInvalid,
  candidateJSON, candidateResult, candidateShape, TEAM_RUNTIME_CANDIDATE_CAPABILITY, type TeamRuntimeCandidateAdmission } from "./team-runtime-candidate-contract";
import { TEAM_RUNTIME_CAPTURE_CAPABILITY } from "./team-runtime-capture-contract";

export const TEAM_RUNTIME_CANDIDATE_TOOL: TeamDynamicTool = { type: "function", name: "team_collect_runtime_candidate", logicalName: "collect_runtime_candidate",
  description: "Read every server-frozen static candidate resource and verify its complete bytes and stable identity. Select only the binding_digest from this role bundle. Returns collection facts; never builds, runs a browser, writes files or grants visual acceptance.",
  inputSchema: { type: "object", properties: { binding_digest: { type: "string", pattern: "^[a-f0-9]{64}$" } }, required: ["binding_digest"], additionalProperties: false } };
export function teamRuntimeCandidateAvailable(worker?: string): boolean {
  if (process.platform !== "win32" || !worker || !isAbsolute(worker)) return false;
  try {
    const r = spawnSync(worker, ["--team-collect-runtime-candidate"], { input: '{"version":1,"action":"probe"}\n', encoding: "utf8", windowsHide: true, shell: false, timeout: 2000, maxBuffer: 8192 });
    return !r.error && r.status === 0 && !r.signal && !r.stderr && canonicalJSON(candidateJSON(r.stdout, 8192))
      === canonicalJSON({ version: 1, primitive, state: "available", capability: TEAM_RUNTIME_CANDIDATE_CAPABILITY });
  } catch { return false; }
}
export function teamRuntimeCandidateCapabilities(tools: readonly TeamDynamicTool[]): Record<string, unknown> {
  return tools.includes(TEAM_RUNTIME_CANDIDATE_TOOL) ? { runtime_candidate_collection: TEAM_RUNTIME_CANDIDATE_CAPABILITY } : {};
}
export interface RuntimeCandidateContext {
  readonly envelope: Record<string, any>;
  readonly receipt: { context_receipt_id: string; digest: string };
}
export interface SelectedRuntimeCandidate { readonly body: string; readonly digest: string; readonly binding: Record<string, any> }
export class TeamRuntimeCandidatePolicy {
  private readonly body: string;
  private readonly digest: string;
  constructor(bundle: Record<string, any>, grant: TeamModelGrant, scope: Record<string, unknown>, context: RuntimeCandidateContext,
    consumer: "collect_runtime_candidate" | "capture_runtime_page" = "collect_runtime_candidate") {
    verifyTeamRoleBundle(bundle, grant); candidateShape(scope, "scope");
    const count = (a: unknown, v: string) => Array.isArray(a) ? a.filter(x => x === v).length : 0;
    if (scope.run_id !== grant.run_id || scope.task_id !== grant.task_id || scope.client_instance_id !== grant.client_instance_id
      || scope.project_id !== bundle.project_id || scope.input_snapshot_id !== bundle.input_snapshot_id || scope.workspace_epoch !== bundle.workspace_epoch
      || scope.role_key !== bundle.role_snapshot?.role_key || count(bundle.allowed_tools, consumer) !== 1
      || count(context.envelope.tools_capabilities?.tools, consumer) !== 1
      || canonicalJSON(context.envelope.tools_capabilities[consumer === "capture_runtime_page" ? "runtime_page_capture" : "runtime_candidate_collection"])
        !== canonicalJSON(consumer === "capture_runtime_page" ? TEAM_RUNTIME_CAPTURE_CAPABILITY : TEAM_RUNTIME_CANDIDATE_CAPABILITY)
      || !Array.isArray(bundle.inputs) || !Array.isArray(bundle.review_targets)) candidateInvalid();
    const inputs = new Map<string, any>(); let selected: string | undefined;
    for (const input of bundle.inputs) {
      if (typeof input?.key !== "string" || inputs.has(input.key)) candidateInvalid(); inputs.set(input.key, input);
      if (!input.key.startsWith("runtime_candidate_binding_")) continue;
      const b = candidateBinding(input.body), digest = teamBytesDigest(input.body);
      if (selected || input.key !== "runtime_candidate_binding_" + digest || input.state !== "loaded" || input.version !== digest || input.digest !== digest
        || input.source !== b.spec_origin.input_ref || canonicalJSON(b.scope) !== canonicalJSON(scope)) candidateInvalid();
      selected = input.body;
    }
    if (!selected) candidateInvalid(); const b = candidateBinding(selected);
    // Both original accepted collections are authoritative; aliases and repeats
    // across the two groups cannot select a different file with the same name.
    if (!Array.isArray(context.envelope.constraints) || !Array.isArray(context.envelope.file_context)) candidateInvalid();
    for (const [d, o] of [[b.spec, b.spec_origin], [b.manifest, b.manifest_origin]]) {
      const input = inputs.get(o.input_key);
      if (!input || input.source !== o.input_ref || input.state !== "loaded" || input.body !== d.body || input.digest !== d.sha256
        || o.context_receipt_id !== context.receipt.context_receipt_id || o.context_digest !== context.receipt.digest) candidateInvalid();
      const folded = new RegExp("^" + d.path.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "$", "iu");
      const files = [...context.envelope.constraints, ...context.envelope.file_context].filter(f => typeof f?.path === "string" && folded.test(f.path));
      if (files.length !== 1 || files[0].path !== d.path || files[0].state !== "loaded" || files[0].body !== d.body || files[0].digest !== d.sha256) candidateInvalid();
    }
    const source = b.source, input = inputs.get(source.input_key);
    if (!input || input.source !== source.input_ref || input.state !== "loaded") candidateInvalid();
    if (source.access === "assigned_review") {
      const targets = bundle.review_targets.filter((t: any) => t.task_id === source.task_id);
      if (targets.length !== 1 || targets[0].role_key !== source.role_key || targets[0].submission_id !== source.submission_id
        || targets[0].result_digest !== source.result_digest || teamBytesDigest(canonicalJSON(targets[0].result)) !== source.result_digest) candidateInvalid();
    }
    this.body = selected; this.digest = teamBytesDigest(selected);
  }
  select(args: unknown): SelectedRuntimeCandidate {
    if (candidateArgs(args).binding_digest !== this.digest) candidateInvalid();
    return { body: this.body, digest: this.digest, binding: candidateBinding(this.body) };
  }
}

export class TeamNativeRuntimeCandidate {
  private readonly live = new Set<TeamOwnedProcessLifecycle>();
  constructor(private readonly worker: string, private readonly physical: PhysicalWorkspace) { if (!isAbsolute(worker)) candidateInvalid(); }
  private identity() {
    const s = lstatSync(this.physical.canonicalRoot, { bigint: true });
    if (!s.isDirectory() || s.isSymbolicLink() || !s.ino || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== this.physical.physicalId) throw Error("team_image_workspace_changed");
    return { volume: String(s.dev), file: String(s.ino) };
  }
  async execute(selected: SelectedRuntimeCandidate, args: unknown, key: string, admission: TeamRuntimeCandidateAdmission,
    signal: AbortSignal, check: () => void, expires: number): Promise<OwnedTeamToolResult> {
    check(); signal.throwIfAborted(); const b = candidateBinding(selected.body), admitted = candidateAdmission(admission);
    if (selected.digest !== teamBytesDigest(selected.body) || candidateArgs(args).binding_digest !== selected.digest || !/^[a-f0-9]{64}$/.test(key)
      || !Number.isSafeInteger(expires) || expires <= Date.now()) candidateInvalid();
    const command = { version: 1, action: "collect_runtime_candidate", operation_key: key, root: this.physical.canonicalRoot, root_identity: this.identity(),
      expires_at_ms: Math.min(expires, Date.now() + 30000), scope: b.scope, binding_body: selected.body, binding_digest: selected.digest,
      arguments: candidateArgs(args), admission: admitted };
    check(); signal.throwIfAborted();
    const child = spawn(this.worker, ["--team-collect-runtime-candidate"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const life = new TeamOwnedProcessLifecycle(child, randomUUID()); this.live.add(life);
    let bytes = 0, buffer = "", final: OwnedTeamToolResult | undefined, failure: unknown, closed!: () => void;
    const done = new Promise<void>(r => { closed = r; });
    const fail = (e: unknown) => { if (failure !== undefined) return; failure = e; life.terminate(); };
    child.once("close", closed); child.once("error", fail); child.stdin.on("error", fail);
    child.stderr.on("data", () => fail(Error("team_runtime_candidate_worker_failed")));
    const decoder = new TextDecoder("utf8", { fatal: true });
    child.stdout.on("data", (chunk: Buffer) => {
      try {
        bytes += chunk.length; if (bytes > 270 * 1024) throw Error("team_runtime_candidate_output_limit"); buffer += decoder.decode(chunk, { stream: true });
        const at = buffer.indexOf("\n"); if (at < 0) return;
        if (final) candidateInvalid(); const frame = candidateJSON(buffer.slice(0, at), 270 * 1024); buffer = buffer.slice(at + 1);
        if (Object.keys(frame).sort().join(",") !== "operation_key,primitive,result,state,version" || frame.version !== 1 || frame.primitive !== primitive
          || frame.operation_key !== key || !["completed", "unknown"].includes(frame.state)) candidateInvalid();
        const r = candidateResult(frame.result, b, selected.digest, admitted);
        final = { success: r.success, operationFacts: r.facts, artifacts: [], contentItems: [{ type: "inputText", text: JSON.stringify(r) }] };
        if (buffer.trim()) candidateInvalid(); if (frame.state === "unknown") fail(Error("team_runtime_candidate_result_unknown"));
      } catch (e) { fail(e); }
    });
    const cancel = () => fail(signal.reason ?? Error("team_runtime_candidate_canceled")); signal.addEventListener("abort", cancel, { once: true });
    const timer = setTimeout(() => fail(Error("team_runtime_candidate_timeout")), Math.max(1, command.expires_at_ms - Date.now()));
    if (signal.aborted) cancel(); child.stdin.end(JSON.stringify(command) + "\n");
    try {
      await done; const exit = life.observedExit();
      try {
        buffer += decoder.decode(); if (failure !== undefined) throw failure;
        if (!final || buffer.trim() || !exit || exit.exitCode !== 0 || exit.signal !== null) throw Error("team_runtime_candidate_result_unknown");
        check(); signal.throwIfAborted(); this.identity(); if (Date.now() >= command.expires_at_ms) throw Error("team_runtime_candidate_timeout");
      } catch (e) { if (final) throw new TeamToolExecutionUnknown(final); throw e; }
      return final!;
    } finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); child.stdin.destroy(); this.live.delete(life); }
  }
  async stop(): Promise<void> { await Promise.all([...this.live].map(p => p.stop())); }
}
