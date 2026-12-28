import { spawn, spawnSync } from "node:child_process";
import { lstatSync, mkdirSync } from "node:fs";
import { isAbsolute, join } from "node:path";
import { randomUUID } from "node:crypto";
import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamModelGrant, TeamDynamicTool } from "./team-owned-provider";
import { TeamRuntimeCandidatePolicy, type RuntimeCandidateContext } from "./team-native-runtime-candidate";
import { teamOwnedEnvironment } from "./team-owned-app-server";
import { TeamOwnedProcessLifecycle } from "./team-owned-process-lifecycle";
import { TeamToolExecutionUnknown } from "./team-pre-tool-gate";
import { teamVisualExecution } from "./team-visual-operation-start";
import { compositionShape, type TeamCompositionExecution } from "./team-visual-composition-contract";
import { candidateJSON } from "./team-runtime-candidate-contract";
import { RUNTIME_CAPTURE_PRIMITIVE as primitive, TEAM_RUNTIME_CAPTURE_CAPABILITY, captureArgs, captureBinding, captureInvalid, captureResult } from "./team-runtime-capture-contract";
import { parseTeamRuntimeCaptureSpec } from "./team-runtime-capture-documents";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import { selectTeamRuntimeCaptureWorker } from "./team-runtime-capture-installation";
import { TeamRuntimeCaptureDiagnostic } from "./team-runtime-capture-diagnostic";

export const TEAM_RUNTIME_CAPTURE_TOOL: TeamDynamicTool = { type: "function", name: "team_capture_runtime_page", logicalName: "capture_runtime_page",
  description: "Capture the frozen candidate page in the registered isolated browser after the original operation Begin. Select only binding_digest from this bundle. Publishes PNG and evidence; capture completion does not establish visual or functional acceptance.",
  inputSchema: { type: "object", properties: { binding_digest: { type: "string", pattern: "^[a-f0-9]{64}$" } }, required: ["binding_digest"], additionalProperties: false } };
// The user removed the independent team browser component from PC releases.
// Ordinary conversation Computer Use remains on its existing trusted route.
// Do not advertise an unavailable worker, including on upgrade installations
// where a previous browser/component directory may still exist.
export function teamRuntimeCaptureAvailable(_worker?: string): boolean { return false; }
export function teamRuntimeCaptureCapabilities(tools: readonly TeamDynamicTool[]): Record<string, unknown> {
  return tools.includes(TEAM_RUNTIME_CAPTURE_TOOL) ? { runtime_page_capture: TEAM_RUNTIME_CAPTURE_CAPABILITY } : {};
}
export interface SelectedRuntimeCapture { readonly body: string; readonly digest: string; readonly binding: Record<string, any>; readonly candidateBody: string }
export class TeamRuntimeCapturePolicy {
  private readonly selected: SelectedRuntimeCapture;
  constructor(bundle: Record<string, any>, grant: TeamModelGrant, scope: Record<string, unknown>, context: RuntimeCandidateContext) {
    if (!teamVisualExecution(grant.visual_execution)) captureInvalid();
    const begin = context.envelope.tools_capabilities?.visual_operation_begin;
    if (!begin || begin.schema !== "team-visual-operation-begin/v1" || !Array.isArray(begin.tools) || !begin.tools.includes("capture_runtime_page")) captureInvalid();
    const candidate = new TeamRuntimeCandidatePolicy(bundle, grant, scope, context, "capture_runtime_page");
    const inputs = bundle.inputs.filter((i: any) => typeof i.key === "string" && i.key.startsWith("runtime_page_capture_binding_"));
    if (inputs.length !== 1) captureInvalid();
    const input = inputs[0], b = captureBinding(input.body), digest = teamBytesDigest(input.body);
    const selected = candidate.select({ binding_digest: b.candidate_binding_sha256 });
    captureBinding(input.body, selected.body);
    if (input.key !== "runtime_page_capture_binding_" + digest || input.state !== "loaded" || input.digest !== digest || input.version !== digest
      || input.source !== selected.binding.spec_origin.input_ref) captureInvalid();
    this.selected = { body: input.body, digest, binding: b, candidateBody: selected.body };
  }
  select(args: unknown): SelectedRuntimeCapture {
    if (captureArgs(args).binding_digest !== this.selected.digest) captureInvalid();
    return { ...this.selected, binding: captureBinding(this.selected.body, this.selected.candidateBody) };
  }
}

/** The same owned Worker/ready/commit protocol as composition. Capability is
 * unavailable until an installed enforcing environment exists; no discovery,
 * host-browser fallback, arbitrary command or model-supplied executable. */
export class TeamNativeRuntimeCapture {
  private readonly live = new Set<TeamOwnedProcessLifecycle>();
  private readonly worker: string;
  constructor(private readonly sharedWorker: string, private readonly physical: PhysicalWorkspace, private readonly proofDirectory: string) {
    if (!isAbsolute(sharedWorker) || !isAbsolute(proofDirectory)) captureInvalid();
    this.worker=selectTeamRuntimeCaptureWorker(sharedWorker);
  }
  private assertWorkerSelection() {
    if(selectTeamRuntimeCaptureWorker(this.sharedWorker)!==this.worker) throw Error('team_runtime_capture_component_changed');
  }
  private identity() {
    const s = lstatSync(this.physical.canonicalRoot, { bigint: true });
    if (!s.isDirectory() || s.isSymbolicLink() || !s.ino || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== this.physical.physicalId) throw Error("team_image_workspace_changed");
    return { volume: String(s.dev), file: String(s.ino) };
  }
  /** Reads the original two TxF proofs only. No grant token, browser, Begin,
   * write permit or commit frame is available on this route. */
  reconcile(selected: SelectedRuntimeCapture, key: string, execution: TeamCompositionExecution, roots: readonly string[], check: () => void): unknown {
    this.assertWorkerSelection();
    check(); const b = captureBinding(selected.body, selected.candidateBody); compositionShape(execution, "execution");
    if (!/^[a-f0-9]{64}$/.test(key) || selected.digest !== teamBytesDigest(selected.body)) captureInvalid();
    const command = { version: 1, action: "reconcile", operation_key: key, root: this.physical.canonicalRoot, root_identity: this.identity(),
      write_roots: roots, proof_directory: join(this.proofDirectory, key), expires_at_ms: Date.now() + 5000, scope: b.scope,
      binding_body: selected.body, binding_digest: selected.digest, candidate_binding_body: selected.candidateBody,
      arguments: { binding_digest: selected.digest }, execution };
    const r = spawnSync(this.worker, ["--team-capture-runtime-page"], { input: JSON.stringify(command) + "\n", encoding: "utf8", windowsHide: true,
      shell: false, timeout: 5000, maxBuffer: 32768, env: teamOwnedEnvironment(process.env) });
    check(); this.identity();
    if (r.error || r.status !== 0 || r.signal || r.stderr) throw Error("team_runtime_page_capture_recovery_unknown");
    const frame = candidateJSON(r.stdout, 32768), p = frame.publication;
    if (Object.keys(frame).sort().join(",") !== "operation_key,primitive,publication,state,version" || frame.version !== 1 || frame.primitive !== primitive
      || frame.operation_key !== key || frame.state !== "observed" || !p || Object.keys(p).sort().join(",") !== "binding_digest,execution,files,operation_key,schema,state"
      || p.schema !== "team-runtime-page-capture-publication/v1" || p.operation_key !== key || p.binding_digest !== selected.digest
      || canonicalJSON(p.execution) !== canonicalJSON(execution) || !Array.isArray(p.files)) captureInvalid();
    const output = parseTeamRuntimeCaptureSpec(b.spec.body).document.output;
    if (p.state === "no_plan") { if (p.files.length) captureInvalid(); return p; }
    if (!["partial", "verified"].includes(p.state) || p.files.length !== 2) captureInvalid();
    p.files.forEach((file: any, index: number) => {
      const path = index ? output.evidence_path : output.png_path, mime = index ? "application/json" : "image/png";
      if (!file || Object.keys(file).sort().join(",") !== "expected_sha256,expected_size_bytes,fact,path,state" || file.path !== path
        || !/^[a-f0-9]{64}$/.test(file.expected_sha256) || !Number.isSafeInteger(file.expected_size_bytes) || file.expected_size_bytes < 1
        || file.expected_size_bytes > (index ? 131072 : 67108864) || !["verified", "unconfirmed"].includes(file.state)) captureInvalid();
      if (file.state === "verified") { const artifactId = teamBytesDigest(key + "/" + path).slice(0, 32);
        if (canonicalJSON(file.fact) !== canonicalJSON({ artifactId, commitId: "image-" + artifactId, path, sha256: file.expected_sha256,
          sizeBytes: file.expected_size_bytes, mimeType: mime })) captureInvalid(); }
    });
    if ((p.state === "verified") !== p.files.every((f: any) => f.state === "verified")) captureInvalid();
    return p;
  }
  async execute(selected: SelectedRuntimeCapture, args: unknown, key: string, execution: TeamCompositionExecution, roots: readonly string[], signal: AbortSignal,
    check: () => void, budget: (result: OwnedTeamToolResult) => void, expires: number): Promise<OwnedTeamToolResult> {
    this.assertWorkerSelection();
    const b = captureBinding(selected.body, selected.candidateBody); compositionShape(execution, "execution");
    if (selected.digest !== teamBytesDigest(selected.body) || captureArgs(args).binding_digest !== selected.digest || !/^[a-f0-9]{64}$/.test(key)
      || !Number.isSafeInteger(expires) || expires <= Date.now()) captureInvalid();
    const deadline = Math.min(expires, Date.now() + 120000), assert = () => { check(); signal.throwIfAborted(); this.identity(); if (Date.now() >= deadline) throw Error("team_runtime_page_capture_expired"); };
    assert(); const proof = join(this.proofDirectory, key); mkdirSync(proof, { recursive: true });
    const command = { version: 1, action: "capture_runtime_page", operation_key: key, root: this.physical.canonicalRoot, root_identity: this.identity(),
      write_roots: roots, proof_directory: proof, expires_at_ms: deadline, scope: b.scope, binding_body: selected.body, binding_digest: selected.digest,
      candidate_binding_body: selected.candidateBody, arguments: captureArgs(args), execution: structuredClone(execution) };
    assert(); const child = spawn(this.worker, ["--team-capture-runtime-page"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const life = new TeamOwnedProcessLifecycle(child, randomUUID()); this.live.add(life);
    let bytes = 0, buffer = "", ready: any, final: OwnedTeamToolResult | undefined, failure: unknown, closed!: () => void, rejectStop!: (e: unknown) => void;
    const done = new Promise<void>(r => { closed = r; }), stopped = new Promise<never>((_, reject) => { rejectStop = reject; });
    const fail = (e: unknown) => { if (failure !== undefined) return; failure = e; life.terminate(); void life.stop(0, 2000).then(() => rejectStop(e), rejectStop); };
    const diagnostic = new TeamRuntimeCaptureDiagnostic();
    child.once("close", closed); child.once("error", fail); child.stdin.on("error", fail);
    child.stderr.on("data", (chunk: Buffer) => { const error = diagnostic.push(chunk); if (error) fail(error); });
    child.stderr.once("end", () => { const error = diagnostic.finish(); if (error) fail(error); });
    const decoder = new TextDecoder("utf8", { fatal: true });
    child.stdout.on("data", (chunk: Buffer) => {
      try {
        if (failure !== undefined) return;
        bytes += chunk.length; if (bytes > 270 * 1024) captureInvalid(); buffer += decoder.decode(chunk, { stream: true });
        for (;;) {
          const at = buffer.indexOf("\n"); if (at < 0) break;
          const frame = candidateJSON(buffer.slice(0, at), 135 * 1024); buffer = buffer.slice(at + 1);
          if (final || frame.version !== 1 || frame.primitive !== primitive || frame.operation_key !== key
            || Object.keys(frame).sort().join(",") !== (frame.phase === "ready" ? "operation_key,phase,primitive,result,version" : "operation_key,primitive,result,state,version")
            || frame.phase !== "ready" && frame.state !== "completed") captureInvalid();
          const r = captureResult(frame.result, b, selected.digest, execution);
          const result: OwnedTeamToolResult = { success: r.success, operationFacts: r.facts, artifacts: r.artifacts, contentItems: [{ type: "inputText", text: JSON.stringify(r) }] };
          if (frame.phase === "ready") {
            if (ready || !r.success) captureInvalid(); assert(); budget(result); ready = r;
            child.stdin.write(JSON.stringify({ version: 1, action: "commit", operation_key: key }) + "\n");
          } else {
            if (r.success ? !ready || canonicalJSON(ready) !== canonicalJSON(r) : !!ready) captureInvalid();
            final = result; assert();
          }
        }
      } catch (e) { fail(e); }
    });
    const cancel = () => fail(signal.reason ?? Error("team_runtime_page_capture_canceled")); signal.addEventListener("abort", cancel, { once: true });
    const timer = setTimeout(() => fail(Error("team_runtime_page_capture_timeout")), Math.max(1, deadline - Date.now()));
    if (signal.aborted) cancel(); child.stdin.write(JSON.stringify(command) + "\n");
    try {
      try { await Promise.race([done, stopped]); const exit = life.observedExit(); buffer += decoder.decode();
        if (failure !== undefined) throw failure;
        if (!final || buffer.trim() || !exit || exit.exitCode !== 0 || exit.signal !== null) throw Error("team_runtime_page_capture_result_unknown"); assert();
      } catch (e) { if (final) throw new TeamToolExecutionUnknown(final); throw e; }
      return final!;
    } finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); child.stdin.destroy(); this.live.delete(life); }
  }
  async stop(): Promise<void> { await Promise.all([...this.live].map(p => p.stop())); }
}
