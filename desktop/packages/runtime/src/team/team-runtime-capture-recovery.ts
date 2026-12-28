import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { TeamNativeRuntimeCapture } from "./team-native-runtime-capture";
import { captureBinding, captureArgs, captureInvalid } from "./team-runtime-capture-contract";
import type { TeamOperationFactRecovery } from "./team-operation-fact-recovery";

/** Reuse the original operation and Begin journals. Observe native publication
 * proofs without changing either the original result/outbox or role state. */
export function recoverTeamRuntimeCapturePublications(p: TeamOperationFactRecovery, worker?: string, proofDirectory?: string): void {
  const a = p.attempt, grant = a.grant?.binding; if (!grant?.allowedTools.includes("capture_runtime_page")) return;
  const check = () => { p.assertScope(); p.signal.throwIfAborted(); };
  check(); const bundle = parseTeamJSON(a.seed.bundleRaw) as any, { bundle_digest: digest, ...content } = bundle;
  if (digest !== grant.bundleDigest || teamBytesDigest(canonicalJSON(content)) !== digest || !Array.isArray(bundle.inputs)) captureInvalid();
  const journal = p.store.visualOperationStartJournal();
  for (const row of journal.forGrant(a.seed.runId, grant.grantId)) {
    check(); const original = p.store.operationResultInput(row.context.operationKey), op = original.operation;
    if (op.tool !== "capture_runtime_page") continue;
    const start = row.authorization ?? (row.observation?.state === "started" ? row.observation : undefined);
    if (!start) continue; // A missing Begin response never authorizes any local work.
    if (!worker || !proofDirectory) throw Error("team_runtime_capture_recovery_unavailable");
    const native = new TeamNativeRuntimeCapture(worker, p.store.registration.physical, proofDirectory);
    const args = captureArgs(op.args), inputs = bundle.inputs.filter((i: any) => i.key === "runtime_page_capture_binding_" + args.binding_digest);
    if (inputs.length !== 1 || inputs[0].state !== "loaded" || inputs[0].digest !== args.binding_digest || inputs[0].version !== args.binding_digest
      || teamBytesDigest(inputs[0].body) !== args.binding_digest || op.executionBackend !== "windows-team-runtime-page-capture/v1"
      || original.remoteId !== row.context.operationId || op.grantId !== grant.grantId || op.executionId !== grant.runId || op.workspaceEpoch !== grant.workspaceEpoch) captureInvalid();
    const b = captureBinding(inputs[0].body), candidates = bundle.inputs.filter((i: any) => i.key === "runtime_candidate_binding_" + b.candidate_binding_sha256);
    if (candidates.length !== 1 || candidates[0].digest !== b.candidate_binding_sha256 || candidates[0].state !== "loaded") captureInvalid();
    captureBinding(inputs[0].body, candidates[0].body);
    const publication = native.reconcile({ body: inputs[0].body, digest: args.binding_digest, binding: b, candidateBody: candidates[0].body }, row.context.operationKey,
      { operation_id: original.remoteId, grant_id: grant.grantId, visual_binding_digest: row.context.bindingDigest, start_id: start.start_id }, op.canonicalPaths, check);
    check(); journal.observeCapturePublication(row.context.operationKey, args.binding_digest, publication);
  }
}
