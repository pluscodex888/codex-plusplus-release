import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier, validateTeamContext, validateTeamHandoff, TeamContextError, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import type { TeamCompletedPublicRunSource, TeamContextReceipt } from "./team-context-store";
import type { PublicTeamWorkspace } from "./team-public-workspace";
import { readPublicTeamConstraints } from "./team-public-context";
import { readTeamDeclaredContextFiles } from "./team-context-document-registry";
import { typedTeamClient } from "./team-control-client";
import { decodeTeamControlJSON, type TeamControlTransport } from "./team-control-protocol";
import { readTeamContextHistory } from "./team-context-history-read";

/** Prepare an explicit return snapshot without starting a team run or
 * inventing a team turn in the native thread. The user's pending direct input
 * is deliberately absent: the unchanged native turn/start owns that input. */
export async function submitTeamDirectReturnContext(input: {
  workspace: PublicTeamWorkspace; source: TeamCompletedPublicRunSource;
  transitionId: string; historyRaw: string; transport: TeamControlTransport;
  assertScope(): void; signal?: AbortSignal;
}): Promise<{ rawBody: string; receipt: TeamContextReceipt; historyRaw: string }> {
  const { workspace, transport } = input, store = workspace.store, registration = store.registration;
  const source = structuredClone(input.source), identity = source.identity;
  const check = () => { input.assertScope(); workspace.assertWriteOwnership(); input.signal?.throwIfAborted(); };
  check(); teamIdentifier(input.transitionId);
  if (identity.accountScope !== registration.accountScope || identity.workspaceId !== registration.workspaceId
    || identity.workspaceEpoch !== registration.workspaceEpoch || identity.clientInstanceId !== workspace.clientInstanceId) throw failure("team_return_context_scope_mismatch");
  const durableSource = store.completedPublicRunSource(identity);
  if (!durableSource || canonicalJSON(durableSource) !== canonicalJSON(source)) throw failure("team_return_context_source_changed");
  if (Buffer.byteLength(input.historyRaw) > TEAM_HISTORY_BYTE_BUDGET || !Array.isArray(parseTeamJSON(input.historyRaw))) throw failure("team_history_too_large");
  const sourceEnvelope = validateTeamContext(source.acceptedContext.rawBody, "submit").envelope;
  if (sourceEnvelope.team_id !== identity.teamId || sourceEnvelope.project_id !== source.projectId
    || sourceEnvelope.project_key !== registration.projectKey || sourceEnvelope.session_id !== identity.threadId
    || sourceEnvelope.branch_id !== "native" || sourceEnvelope.client_instance_id !== workspace.clientInstanceId
    || sourceEnvelope.workspace_id !== registration.workspaceId || sourceEnvelope.workspace_epoch !== registration.workspaceEpoch) throw failure("team_return_context_scope_mismatch");
  const key = "return-context:" + teamBytesDigest(input.transitionId);
  let accepted = store.acceptedContext(key);
  const pending = store.pendingContexts().find(row => row.idempotencyKey === key);
  let rawBody = accepted?.rawBody ?? pending?.rawBody;
  if (rawBody) {
    const parsed = validateTeamContext(rawBody, "submit"), fields = parsed.envelope;
    if (parsed.originalHistoryJson !== input.historyRaw || fields.team_id !== identity.teamId
      || fields.project_id !== source.projectId || fields.session_id !== identity.threadId
      || fields.client_turn_id !== input.transitionId || fields.workspace_id !== registration.workspaceId
      || fields.workspace_epoch !== registration.workspaceEpoch || fields.client_instance_id !== workspace.clientInstanceId
      || fields.project_key !== registration.projectKey || fields.branch_id !== "native" || fields.idempotency_key !== key
      || validateTeamHandoff((fields.handoff as Record<string, unknown>).content as string).projectKey !== registration.projectKey) throw failure("team_return_context_changed");
  } else {
    const current = store.currentContextReceipt(workspace.clientInstanceId, identity.teamId, identity.threadId, "native");
    if (!current || current.projectId !== source.projectId) throw failure("team_return_context_base_missing");
    const handoffRaw = workspace.file.read();
    if (handoffRaw === null) throw failure("team_return_handoff_missing");
    const handoff = validateTeamHandoff(handoffRaw);
    if (handoff.projectKey !== registration.projectKey) throw failure("team_return_context_scope_mismatch");
    const { history: _history, ...previous } = sourceEnvelope;
    const constraints = readPublicTeamConstraints(registration.physical);
    const envelope = { ...previous, client_turn_id: input.transitionId, idempotency_key: key,
      base_context_receipt_id: current.receiptId, base_digest: current.digest,
      constraints, objectives: handoff.objectives,
      file_context: readTeamDeclaredContextFiles(registration.physical, handoffRaw, constraints,
        store.currentContextFiles(workspace.clientInstanceId, identity.teamId, identity.threadId, "native")),
      handoff: { epoch: handoff.epoch, revision: handoff.revision, content: handoffRaw, payload_digest: handoff.payloadDigest, file_digest: handoff.fileDigest },
      workspace_manifest: { physical_id: registration.physical.physicalId, platform: process.platform } };
    rawBody = JSON.stringify(envelope).slice(0, -1) + ',"history":{"mode":"full","base_snapshot_id":"","items":' + input.historyRaw + "}}";
    check(); store.queueContext(rawBody, "submit");
  }
  check();
  if (!accepted) {
    // typedTeamClient awaits capability negotiation before dispatch. Check the
    // owner again at that real send boundary, not only before/after the await.
    const guardedTransport: TeamControlTransport = { teamContextCapabilities: () => transport.teamContextCapabilities(),
      teamControl(request, signal) { check(); return transport.teamControl(request, signal); } };
    const response = await typedTeamClient(guardedTransport)("project_context", Buffer.from(rawBody), { projectId: source.projectId }, input.signal);
    check(); const payload = decodeTeamControlJSON(response);
    if (response.status !== 200 || payload.success !== true || !payload.data || typeof payload.data !== "object") throw failure("team_return_context_submit_failed");
    // Store only the receipt contract, never a response's optional mirror data.
    const value = payload.data as Record<string, unknown>, receipt = Object.fromEntries(RECEIPT_KEYS.map(k => [k, value[k]])) as unknown as TeamContextReceipt;
    store.acceptContextReceipt(key, receipt); accepted = store.acceptedContext(key)!;
  }
  check();
  if (accepted.receipt.project_id !== source.projectId || accepted.receipt.workspace_epoch !== registration.workspaceEpoch) throw failure("team_return_context_scope_mismatch");
  const historyRaw = await readTeamContextHistory({ transport, receipt: accepted.receipt,
    expectedHistoryRaw: input.historyRaw, assertScope: check, signal: input.signal });
  check(); return { rawBody, receipt: accepted.receipt, historyRaw };
}
const RECEIPT_KEYS = ["project_id", "context_receipt_id", "snapshot_id", "context_revision", "digest", "workspace_epoch", "history_bytes"] as const;
function failure(code: string): TeamContextError { return new TeamContextError(code, code, 409); }
