import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { decodeDispatchRecord, dispatchInboxScopeDigest, parseDispatchJSON, type TeamDispatchInboxScope } from "./team-dispatch-inbox-store";
import type { TeamContextStore, TeamPublicRunSourceIdentity } from "./team-context-store";
import type { TeamSqliteDatabase } from "./team-workspace-lock";

/** Local proof only: a sealed request can be retried, never an execution claim.
 * The caller must hold a new physical OS lease and recheck this proof inside
 * releaseRecovered. No expiry, remote running state or cancellation is proof. */
export function unstartedTeamGrantProof(input: {
  db: TeamSqliteDatabase; store: TeamContextStore; identity: TeamPublicRunSourceIdentity;
  inputRaw: string; authGeneration: string; readHandoff(): string | null; assertCurrent(): void;
}): { verify(): boolean; scope: Readonly<TeamDispatchInboxScope>; taskId: string; taskRevision: string } {
  const { db, store, identity } = input;
  const fail = (): never => { throw Error("team_unstarted_grant_recovery_required"); };
  const exists = (table: string) => !!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name=?").get(table);
  input.assertCurrent();
  if (!exists("team_grant_requests") || !exists("team_dispatch_inbox_scopes") || !exists("team_dispatch_inbox_records")) return fail();
  const rows = db.prepare("SELECT * FROM team_grant_requests").all();
  // Deliberately narrow: an older finished/claimed/revoked or another run's
  // request is handled by its existing recovery path, never cleared here.
  if (rows.length !== 1) return fail();
  const binding = parseTeamJSON(String(rows[0].binding_json)) as { scope: TeamDispatchInboxScope };
  const scope = binding.scope, r = store.registration;
  if (!scope || scope.authGeneration !== input.authGeneration || scope.accountScope !== identity.accountScope
    || scope.workspaceId !== identity.workspaceId || scope.workspaceEpoch !== identity.workspaceEpoch
    || scope.clientInstanceId !== identity.clientInstanceId || scope.threadId !== identity.threadId || scope.sessionId !== identity.threadId
    || scope.physicalWorkspaceId !== r.physical.physicalId || scope.projectKey !== r.projectKey) return fail();
  const scopeDigest = dispatchInboxScopeDigest(scope);
  const journal = store.grantRequestJournal(scope, input.assertCurrent);
  const verify = () => {
    input.assertCurrent();
    const seed = store.publicRunSourceSeed(identity);
    if (!seed?.startBodyRaw || !seed.initialContext || seed.runId !== scope.runId || seed.projectId !== scope.projectId || seed.inputRaw !== input.inputRaw) return false;
    const grants = db.prepare("SELECT * FROM team_grant_requests").all();
    if (grants.length !== 1 || grants[0].ref !== rows[0].ref || grants[0].binding_json !== rows[0].binding_json
      || grants[0].scope_digest !== scopeDigest || grants[0].auth_generation !== input.authGeneration
      || !["prepared", "observed", "leased"].includes(String(grants[0].state))) return false;
    const partition = db.prepare("SELECT scope_json,frozen FROM team_dispatch_inbox_scopes WHERE scope_digest=?").get(scopeDigest);
    if (!partition || partition.frozen !== 0 || partition.scope_json !== canonicalJSON(scope)) return false;
    const fact = journal.find(String(grants[0].dispatch_id));
    if (!fact || !["prepared", "observed", "leased"].includes(fact.state)) return false;
    journal.token(fact.ref); // Authenticated DPAPI content binds the original token to every frozen selector.
    const row = db.prepare("SELECT raw FROM team_dispatch_inbox_records WHERE scope_digest=? AND dispatch_id=?").get(scopeDigest, fact.binding.dispatchId);
    if (!row) return false;
    const record = decodeDispatchRecord(String(row.raw), scope);
    if (!["pending", "leased"].includes(String((parseDispatchJSON(record.raw) as Record<string, unknown>).State))
      || record.taskId !== fact.binding.taskId || record.taskRevision !== fact.binding.taskRevision
      || record.requestRaw !== fact.binding.requestRaw || record.requestDigest !== fact.binding.requestDigest) return false;
    const envelope = parseDispatchJSON(record.requestRaw) as Record<string, unknown>;
    const accepted = store.acceptedDispatchContext(String(envelope.input_snapshot_id), identity.clientInstanceId, identity.threadId, scope.projectId);
    // Dispatch freezes the snapshot ID, not an input_digest field. The exact
    // accepted receipt is validated above; role-bundle digest is checked again
    // by the execution path before claim.
    if (accepted.envelope.team_id !== identity.teamId || accepted.envelope.capabilities_digest !== fact.binding.capabilitiesDigest) return false;
    // Zero local execution facts across this workspace, not just this task.
    // A claimed request with no role row is already rejected above.
    for (const table of ["team_role_attempts", "team_image_role_attempts", "team_operations", "team_operation_admissions",
      "team_model_transport", "team_model_responses", "team_role_threads", "team_owned_history_items", "team_provider_history",
      "team_visual_operation_starts", "team_protected_grants", "team_native_history_apply_claims", "team_mode_transition_intents", "team_history_import_intents"]) {
      if (exists(table) && db.prepare(`SELECT 1 FROM ${table} LIMIT 1`).get()) return false;
    }
    for (const query of ["SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1",
      "SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1",
      "SELECT 1 FROM team_context_submissions WHERE state!='accepted' LIMIT 1",
      "SELECT 1 FROM team_public_run_sources WHERE client_turn_id!=? AND completed_json IS NULL LIMIT 1"]) {
      if (db.prepare(query).get(...(query.includes("?") ? [identity.clientTurnId] : []))) return false;
    }
    // Preserve the current control HANDOFF; old Start bytes are only replay identity.
    const head = store.currentContextReceipt(identity.clientInstanceId, identity.teamId, identity.threadId, "native");
    if (!head) return false;
    const current = store.acceptedDispatchContext(head.receiptId, identity.clientInstanceId, identity.threadId, scope.projectId);
    const handoff = current.envelope.handoff as Record<string, unknown>;
    if (!handoff || typeof handoff.content !== "string" || handoff.file_digest !== teamBytesDigest(handoff.content)
      || input.readHandoff() !== handoff.content) return false;
    input.assertCurrent(); return true;
  };
  const fact = journal.find(String(rows[0].dispatch_id));
  if (!fact) return fail();
  return { verify, scope: journal.scope, taskId: fact.binding.taskId, taskRevision: fact.binding.taskRevision };
}
