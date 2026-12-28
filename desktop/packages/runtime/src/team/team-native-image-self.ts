import { spawn, spawnSync } from "node:child_process";
import { lstatSync } from "node:fs";
import { isAbsolute } from "node:path";
import { randomUUID } from "node:crypto";
import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { parseImageVerificationJSON, validateImageMeasurements } from "./team-native-image-verification";
import { parseTeamImageSelfPolicy, type SelectedImageSelfPolicy } from "./team-image-self-policy";
import { imageSelfConflict, parseTeamImageSelfArgs, parseTeamImageSelfBinding,
  type TeamImageSelfAdmissionContext, type TeamImageSelfFrozenAdmission } from "./team-image-self-journal";
import { teamOwnedEnvironment } from "./team-owned-app-server";
import { TeamOwnedProcessLifecycle } from "./team-owned-process-lifecycle";
import type { TeamContextStore } from "./team-context-store";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";

const primitive = "windows-team-image-self-verification/v1";
function exact(v: any, keys: string): void {
  if (!v || typeof v !== "object" || Array.isArray(v) || Object.keys(v).sort().join(",") !== keys.split(",").sort().join(",")) imageSelfConflict();
}
/** This probe is not a capability announcement; publication is a later slice. */
export function teamImageSelfVerificationAvailable(worker?: string): boolean {
  if (process.platform !== "win32" || !worker || !isAbsolute(worker)) return false;
  try {
    const r = spawnSync(worker, ["--team-verify-image-self"], { input: '{"version":1,"action":"probe"}\n', encoding: "utf8", windowsHide: true, shell: false, timeout: 2000, maxBuffer: 8192 });
    const v = parseImageVerificationJSON(r.stdout); exact(v, "version,primitive,state");
    return !r.error && r.status === 0 && !r.signal && !r.stderr && v.version === 1 && v.primitive === primitive && v.state === "available";
  } catch { return false; }
}

export function parseTeamImageSelfWorkerFrame(raw: string, selected: SelectedImageSelfPolicy, admission: TeamImageSelfFrozenAdmission): OwnedTeamToolResult {
  if (typeof raw !== "string" || Buffer.byteLength(raw) > 272 * 1024) imageSelfConflict();
  const frame = parseImageVerificationJSON(raw); exact(frame, "version,primitive,operation_key,state,result");
  if (frame.version !== 1 || frame.primitive !== primitive || frame.operation_key !== admission.operationKey || frame.state !== "completed") imageSelfConflict();
  const result = frame.result; exact(result, "success,facts");
  if (result.success !== true || Buffer.byteLength(JSON.stringify(result)) > 256 * 1024) imageSelfConflict();
  const f = result.facts, p = selected.policy;
  exact(f, "schema,operation_id,binding_digest,policy_digest,spec_path,spec_sha256,coverage_ids,files,checks,status");
  if (f.schema !== "team-image-self-verification/v1" || f.operation_id !== admission.operationId || f.binding_digest !== admission.bindingSHA256
    || f.policy_digest !== selected.digest || f.spec_path !== p.spec.path || f.spec_sha256 !== p.spec.sha256
    || canonicalJSON(f.coverage_ids) !== canonicalJSON(p.coverage_ids)) imageSelfConflict();
  validateImageMeasurements(f, selected.spec, admission.binding.artifacts);
  return { success: true, contentItems: [{ type: "inputText", text: JSON.stringify(result) }], operationFacts: f };
}

/** Requires the durable journal's original admission. Neither a supplied JSON
 * object nor the model arguments can substitute a new dynamic binding. */
export class TeamNativeImageSelfVerification {
  private readonly live = new Set<TeamOwnedProcessLifecycle>();
  constructor(private readonly worker: string, private readonly physical: PhysicalWorkspace,
    private readonly journal: Pick<TeamContextStore, "imageSelfAdmission">) { if (!isAbsolute(worker)) imageSelfConflict(); }
  private identity() {
    const s = lstatSync(this.physical.canonicalRoot, { bigint: true });
    if (!s.isDirectory() || s.isSymbolicLink() || s.ino === 0n || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== this.physical.physicalId) throw Error("team_image_workspace_changed");
    return { volume: String(s.dev), file: String(s.ino) };
  }
  async execute(selected: SelectedImageSelfPolicy, args: unknown, context: TeamImageSelfAdmissionContext,
    signal: AbortSignal, check: () => void, expires: number): Promise<OwnedTeamToolResult> {
    check(); signal.throwIfAborted();
    if (!Number.isSafeInteger(expires) || expires <= Date.now()) imageSelfConflict();
    const a = parseTeamImageSelfArgs(args), frozen = parseTeamImageSelfPolicy(selected.body, selected.digest), p = frozen.policy;
    if (context.policyDigest !== frozen.digest || context.specPath !== p.spec.path || context.specSHA256 !== p.spec.sha256
      || a.policy_digest !== frozen.digest || a.spec_path !== p.spec.path || a.spec_sha256 !== p.spec.sha256
      || context.runId !== p.run_id || context.taskId !== p.task_id || context.planVersion !== p.plan_version
      || context.workspaceEpoch !== p.workspace_epoch || context.inputSnapshotId !== p.input_snapshot_id
      || canonicalJSON(context.assets) !== canonicalJSON(frozen.spec.asset_list.map((v: any) => ({ assetId: v.asset_id, path: v.path })))) imageSelfConflict();
    const saved = this.journal.imageSelfAdmission(context); if (!saved) imageSelfConflict();
    const binding = parseTeamImageSelfBinding(saved!.bindingJSON, saved!.bindingSHA256, context, saved!.operationId);
    const admission = { ...saved!, binding };
    const command = { version: 1, action: "verify_image_assets", operation_key: context.operationKey, operation_id: admission.operationId,
      root: this.physical.canonicalRoot, root_identity: this.identity(), expires_at_ms: Math.min(expires, Date.now() + 30000),
      scope: { project_id: context.projectId, run_id: context.runId, task_id: context.taskId, grant_id: context.grantId,
        client_instance_id: context.clientInstanceId, workspace_id: context.workspaceId, workspace_epoch: context.workspaceEpoch,
        plan_version: context.planVersion, worker_epoch: context.workerEpoch, input_snapshot_id: context.inputSnapshotId, bundle_digest: context.bundleDigest },
      policy_body: frozen.body, policy_digest: frozen.digest, binding_body: admission.bindingJSON, binding_digest: admission.bindingSHA256, arguments: a };
    check(); signal.throwIfAborted();
    const child = spawn(this.worker, ["--team-verify-image-self"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const life = new TeamOwnedProcessLifecycle(child, randomUUID()); this.live.add(life);
    const chunks: Buffer[] = []; let bytes = 0, failure: unknown;
    let closed!: () => void, reject!: (e: unknown) => void;
    const done = new Promise<void>(r => { closed = r; }), failed = new Promise<never>((_, r) => { reject = r; });
    const fail = (e: unknown) => { if (failure) return; failure = e; life.terminate(); void life.stop(0, 2000).then(() => reject(e), reject); };
    child.once("close", closed); child.once("error", fail); child.stdin.on("error", fail);
    child.stderr.on("data", () => fail(Error("team_image_self_worker_failed")));
    child.stdout.on("data", (chunk: Buffer) => { bytes += chunk.length; if (bytes > 272 * 1024) fail(Error("team_image_self_output_limit")); else chunks.push(chunk); });
    const cancel = () => fail(signal.reason ?? Error("team_image_self_canceled"));
    signal.addEventListener("abort", cancel, { once: true }); if (signal.aborted) cancel();
    const timer = setTimeout(() => fail(Error("team_image_self_timeout")), Math.max(1, command.expires_at_ms - Date.now()));
    child.stdin.end(JSON.stringify(command) + "\n");
    try {
      await Promise.race([done, failed]); if (failure) throw failure;
      const exit = life.observedExit(); check(); signal.throwIfAborted(); this.identity();
      if (!exit || exit.exitCode !== 0 || exit.signal !== null || Date.now() >= command.expires_at_ms) throw Error("team_image_self_result_unknown");
      return parseTeamImageSelfWorkerFrame(new TextDecoder("utf8", { fatal: true }).decode(Buffer.concat(chunks)), frozen, admission);
    } finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); child.stdin.destroy(); this.live.delete(life); }
  }
  async stop(): Promise<void> { await Promise.all([...this.live].map(v => v.stop())); }
}
