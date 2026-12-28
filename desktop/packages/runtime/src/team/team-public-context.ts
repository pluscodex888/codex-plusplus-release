import { randomUUID } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier, validateTeamContext, validateTeamHandoff, TEAM_HISTORY_BYTE_BUDGET, TeamContextError } from "./team-context-protocol";
import { readTeamContextFile, readOptionalTeamContextFile } from "./team-context-files";
import { readTeamDeclaredContextFiles } from "./team-context-document-registry";
import { readTeamRegressionLedgerContext, unloadOptionalTeamRegressionLedger, omitOptionalTeamRegressionLedger, withoutPreviousTeamRegressionLedger } from "./team-regression-ledger-context";
import type { PublicTeamBinding } from "./team-public-binding";
import type { TeamContextStore } from "./team-context-store";
import type { TeamControlRequest } from "./team-control-protocol";
import { readEffectiveTeamRolloutHistory } from "./team-effective-rollout-history";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import {teamHandoffContextInputs} from "./team-handoff-context-inputs";

export interface PublicTeamSideContext {
  parentRunId: string; projectId: string; branchId: string;
  sourceContextRaw: string; historyRaw: string;
}

/** A side branch reuses the accepted context bytes, without reading the main
 * HANDOFF or adopting another project. Retries replay its first submission. */
export function preparePublicTeamSideContext(input: {
  binding: PublicTeamBinding; store: TeamContextStore; clientInstanceId: string;
  side: PublicTeamSideContext;
  toolsCapabilities?: Record<string, unknown>;
}): TeamControlRequest {
  const { binding, store, side } = input, registration = store.registration;
  [side.parentRunId, side.projectId, side.branchId].forEach(teamIdentifier);
  const source = parseTeamJSON(side.sourceContextRaw) as Record<string, unknown>;
  validateTeamContext(side.sourceContextRaw, source.project_id === "" ? "adopt" : "submit");
  const teamId = /^team:([1-9][0-9]*)$/.exec(binding.model)?.[1];
  if (!teamId || side.branchId === "native" || registration.accountScope !== binding.ownerScope.accountScope
    || registration.physical.physicalId !== binding.physical.physicalId || source.client_instance_id !== input.clientInstanceId
    || source.workspace_id !== registration.workspaceId || source.workspace_epoch !== registration.workspaceEpoch
    || source.project_key !== registration.projectKey || source.team_id !== teamId || source.session_id !== binding.threadId
    || source.branch_id !== "native" || source.project_id !== "" && source.project_id !== side.projectId) throw new Error("team_side_context_scope_mismatch");
  if (!Array.isArray(parseTeamJSON(side.historyRaw)) || Buffer.byteLength(side.historyRaw) > TEAM_HISTORY_BYTE_BUDGET) throw new Error("team_history_too_large");
  const { history: _history, ...fields } = source;
  const envelope = { ...fields, project_id: side.projectId, branch_id: side.branchId, client_turn_id: binding.clientTurnId,
    ...(input.toolsCapabilities ? { tools_capabilities: input.toolsCapabilities,
      capabilities_digest: teamBytesDigest(canonicalJSON(input.toolsCapabilities)) } : {}),
    idempotency_key: "side-context:" + binding.clientTurnId, base_context_receipt_id: "", base_digest: "" };
  const rawBody = JSON.stringify(envelope).slice(0, -1) + ',"history":{"mode":"full","base_snapshot_id":"","items":' + side.historyRaw + "}}";
  store.queueContext(rawBody, "submit");
  return { action: "project_context", projectId: side.projectId, body: Buffer.from(rawBody) };
}

/** Exports the persisted public thread before the exact current native turn.
 * Original response payload slices are retained; current input is sent by
 * run_start independently. No summary/window fallback is permitted.
 */
export function readPublicTeamHistory(binding: PublicTeamBinding): string {
  return readEffectiveTeamRolloutHistory({ path: binding.rolloutPath, threadId: binding.threadId,
    beforeNativeTurnId: binding.nativeTurnId, errorScope: "public" });
}

export function preparePublicTeamContext(input: {
  binding: PublicTeamBinding; store: TeamContextStore; clientInstanceId: string;
  toolsCapabilities: Record<string, unknown>; handoffRaw: string;
  historyRaw?: string; idempotencyKey?: string; baseHandoffRaw?: string;
}): TeamControlRequest {
  const { binding, store } = input, registration = store.registration;
  if (registration.accountScope !== binding.ownerScope.accountScope || registration.physical.physicalId !== binding.physical.physicalId) throw new Error("team_public_workspace_scope_mismatch");
  const teamId = /^team:([1-9][0-9]*)$/.exec(binding.model)?.[1]; if (!teamId) throw new Error("team_public_model_invalid");
  const branchId = "native", historyRaw = input.historyRaw ?? readPublicTeamHistory(binding);
  if (!Array.isArray(parseTeamJSON(historyRaw)) || Buffer.byteLength(historyRaw) > TEAM_HISTORY_BYTE_BUDGET) throw new Error("team_history_too_large");
  const base = store.currentContextReceipt(input.clientInstanceId, teamId, binding.threadId, branchId);
  const selectedProject = store.registeredProjectSelection(input.clientInstanceId,teamId).selectedProjectId();
  if(selectedProject && base && selectedProject!==base.projectId)throw Error("team_project_selection_conflict");
  const targetProject = base?.projectId ?? selectedProject;
  const contextMode = targetProject ? "submit" : "adopt";
  const handoff = validateTeamHandoff(input.handoffRaw);
  const currentGoal = binding.input.map(item => item && typeof item === "object" && "text" in item ? String(item.text) : "").filter(Boolean).join("\n");
  if (handoff.projectKey !== registration.projectKey) throw new Error("team_public_project_key_mismatch");
  const frozen = input.idempotencyKey && (store.acceptedContext(input.idempotencyKey)
    ?? store.pendingContexts().find(item => item.idempotencyKey === input.idempotencyKey));
  if (frozen) {
    const fields = parseTeamJSON(frozen.rawBody) as Record<string, unknown>, mode = fields.project_id === "" ? "adopt" : "submit";
    if(selectedProject && fields.project_id!==selectedProject)throw Error("team_project_selection_conflict");
    const saved = validateTeamContext(frozen.rawBody, mode);
    if (fields.client_instance_id !== input.clientInstanceId || fields.workspace_id !== registration.workspaceId || fields.workspace_epoch !== registration.workspaceEpoch
      || fields.project_key !== registration.projectKey || fields.team_id !== teamId || fields.session_id !== binding.threadId || fields.branch_id !== branchId
      || fields.client_turn_id !== binding.clientTurnId || (fields.handoff as Record<string, unknown>).content !== input.handoffRaw
      || saved.originalHistoryJson !== historyRaw || fields.current_goal !== currentGoal
      || !input.baseHandoffRaw && fields.capabilities_digest !== teamBytesDigest(canonicalJSON(input.toolsCapabilities)))
      throw new TeamContextError("team_idempotency_conflict", "context key was reused with different content", 409);
    store.queueContext(frozen.rawBody, mode);
    return { action: mode === "adopt" ? "project_adopt" : "project_context", ...(mode === "submit" ? { projectId: String(fields.project_id) } : {}), body: Buffer.from(frozen.rawBody) };
  }
  const acceptedInputs = input.baseHandoffRaw && base ? teamHandoffContextInputs(
    store.acceptedRuntimeCandidateContext(base.receiptId,input.clientInstanceId,teamId,binding.threadId,base.projectId).envelope,
    input.baseHandoffRaw,historyRaw,currentGoal) : undefined;
  if(input.baseHandoffRaw && !acceptedInputs)throw Error("team_handoff_context_baseline_missing");
  const constraints = acceptedInputs?.constraints ?? readPublicTeamConstraints(binding.physical);
  const toolsCapabilities = acceptedInputs?.toolsCapabilities ?? input.toolsCapabilities;
  const declaredFiles = readTeamDeclaredContextFiles(binding.physical, input.handoffRaw, constraints,
    withoutPreviousTeamRegressionLedger(store.currentContextFiles(input.clientInstanceId, teamId, binding.threadId, branchId)), input.baseHandoffRaw);
  const ledgerCapture = readTeamRegressionLedgerContext(binding.physical, declaredFiles);
  const envelope = { protocol_version: 1, client_instance_id: input.clientInstanceId, workspace_id: registration.workspaceId,
    workspace_epoch: registration.workspaceEpoch, project_id: targetProject ?? "", project_key: registration.projectKey,
    team_id: teamId, session_id: binding.threadId, branch_id: branchId, client_turn_id: binding.clientTurnId,
    idempotency_key: input.idempotencyKey ?? randomUUID(), base_context_receipt_id: base?.receiptId ?? "", base_digest: base?.digest ?? "",
    constraints, handoff: { epoch: handoff.epoch, revision: handoff.revision, content: input.handoffRaw, payload_digest: handoff.payloadDigest, file_digest: handoff.fileDigest },
    workspace_manifest: { physical_id: binding.physical.physicalId, platform: process.platform }, file_context: ledgerCapture.files,
    tools_capabilities: toolsCapabilities, capabilities_digest: teamBytesDigest(canonicalJSON(toolsCapabilities)),
    ...(handoff.objectives === undefined ? {} : { objectives: handoff.objectives }),
    current_goal: currentGoal };
  const serialize = () => JSON.stringify(envelope).slice(0, -1) + ',"history":{"mode":"full","base_snapshot_id":"","items":' + historyRaw + "}}";
  let rawBody = serialize();
  try { validateTeamContext(rawBody, contextMode); }
  catch (error) {
    if (!(error instanceof TeamContextError && error.code === "team_context_too_large")) throw error;
    let failure: unknown = error;
    for (const reduced of [unloadOptionalTeamRegressionLedger(ledgerCapture), omitOptionalTeamRegressionLedger(ledgerCapture)]) {
      if (!reduced) continue;
      envelope.file_context = reduced;
      rawBody = serialize();
      try { validateTeamContext(rawBody, contextMode); failure = undefined; break; }
      catch (next) {
        if (!(next instanceof TeamContextError && next.code === "team_context_too_large")) throw next;
        failure = next;
      }
    }
    if (failure) throw failure;
  }
  store.queueContext(rawBody, contextMode);
  return { action: targetProject ? "project_context" : "project_adopt", ...(targetProject ? { projectId: targetProject } : {}), body: Buffer.from(rawBody) };
}

/** One trusted file boundary for both team admission and a return snapshot. */
export function readPublicTeamConstraints(workspace: PhysicalWorkspace): Array<Record<string, string>> {
  const agents = readOptionalTeamContextFile(workspace, "AGENTS.md", 1024 * 1024);
  return [...(agents ? [agents] : []), readTeamContextFile(workspace, ".aiopentool/CONSTRAINTS.md", 1024 * 1024)];
}
