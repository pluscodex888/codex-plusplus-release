import { TeamEvaluationStartJournal, type TeamEvaluationInput } from "./team-evaluation-start";
import { mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { TeamContextError, canonicalJSON, parseTeamJSON, TEAM_HISTORY_BYTE_BUDGET, teamBytesDigest, teamDigest, teamIdentifier, teamJSONDigest, validateTeamContext, validateTeamHandoff } from "./team-context-protocol";
import { sqliteTransaction, teamContextPaths, type PhysicalWorkspace, type TeamOpenDatabase, type TeamSqliteDatabase } from "./team-workspace-lock";
import { committedTeamSideHistory, freezeTeamTurnHistory, validateCommittedTeamSideHistory, type FrozenTeamTurnHistory } from "./team-side-context-history";
import { TeamVisualHandoffRecoveryJournal } from "./team-visual-handoff-recovery";
import { TeamHandoffAckRecoveryJournal, handoffRecoveryDelay } from "./team-handoff-ack-recovery";
import { TeamOriginalResumeCoordinationJournal } from "./team-original-resume-coordination";
import { TeamProtectedGrantStore } from "./team-protected-grant";
import { TeamRoleAttemptStore, teamRoleOperationGrants, type TeamRoleAttempt } from "./team-role-attempt-store";
import { TeamDispatchInboxStore, type TeamDispatchInboxScope } from "./team-dispatch-inbox-store";
import { TeamGrantRequestJournal, eraseTeamGrantRequestsInTransaction } from "./team-grant-request-journal";
import type { WindowsDpapiTransform } from "../platform-credential-storage";
import { TeamDirectReturnJournal } from "./team-direct-return-journal";
import { TeamImageRoleJournal } from "./team-image-role-journal";
import { teamOwnedToolResultPayload, type OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import { imageSelfConflict, parseTeamImageSelfAdmission, parseTeamImageSelfAdmissionObservation, parseTeamImageSelfArgs, parseTeamImageSelfBinding, parseTeamImageSelfReceipt,
  sameTeamImageSelfReceipt, validateTeamImageSelfContext, type TeamImageSelfAdmissionContext, type TeamImageSelfFrozenAdmission,
  type TeamImageSelfReceipt, type TeamImageSelfResultState, type TeamImageSelfAdmissionObservation } from "./team-image-self-journal";
import type { TeamToolOperation } from "./team-pre-tool-gate";
import { TeamTaskFileJournal } from "./team-task-file-journal";
import { TeamVisualDecisionJournal } from "./team-visual-decision-journal";
import { TeamVisualOperationStartJournal } from "./team-visual-operation-start";
import { TeamVisualCandidateJournal, type VisualRegistrationScope } from "./team-visual-candidate-journal";
import { TeamVisualCandidateLocalSources } from "./team-visual-candidate-local-sources";
import { readTeamToolResultReceipt, type TeamToolResultReceipt } from "./team-tool-result-receipt";
import { TeamCommandRuntimeRegistrationJournal, type TeamCommandRuntimeTurnBinding } from "./team-command-runtime-registration";
import { TeamCommandTestJournal } from "./team-command-test-journal";
import { TeamFlowJournal } from "./team-flow-journal";
import { TeamProjectSelection } from "./team-project-selection";

export type HandoffCommitState = "prepared" | "committed" | "conflict" | "unknown";
export interface TeamHandoffFilePort {
  /** Must cover external replacement/rename as well as writes to the same inode. */
  readonly externalWriterCASVerified: boolean;
  read(): string | null;
  compareAndReplace(input: { commitId: string; expectedRaw: string; candidateRaw: string }): "applied" | "conflict" | "unknown";
  /** Durable platform evidence, independent of the SQLite completion transaction. */
  inspectCommit(commitId: string): "durably_applied" | "not_started" | "unknown";
}

function sourceError(kind: string): TeamContextError { const code = "team_public_source_" + kind; return new TeamContextError(code, code, 409); }
function sourceObject(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw sourceError("invalid");
  return value as Record<string, unknown>;
}
function validateSourceHistory(raw: string): void {
  if (typeof raw !== "string" || Buffer.byteLength(raw) > TEAM_HISTORY_BYTE_BUDGET || !Array.isArray(parseTeamJSON(raw))) throw sourceError("history_invalid");
}

/** Safe production default until the Windows conditional replacement primitive is verified. */
export class ReadOnlyTeamHandoffFile implements TeamHandoffFilePort {
  readonly externalWriterCASVerified = false;
  constructor(private readonly path: string) {}
  read(): string | null {
    try { return new TextDecoder("utf-8", { fatal: true }).decode(readFileSync(this.path)); }
    catch (error) { if ((error as NodeJS.ErrnoException).code === "ENOENT") return null; throw error; }
  }
  compareAndReplace(): never { throw new TeamContextError("team_file_cas_unavailable", "external writer CAS is not verified", 409); }
  inspectCommit(): "unknown" { return "unknown"; }
}

export interface TeamWorkspaceRegistration {
  readonly accountScope: string;
  readonly workspaceId: string;
  readonly workspaceEpoch: string;
  readonly projectKey: string;
  readonly physical: PhysicalWorkspace;
}
export interface TeamContextReceipt {
  project_id: string; context_receipt_id: string; snapshot_id: string; context_revision: number;
  digest: string; workspace_epoch: string; history_bytes: number;
}
export interface HandoffIntent {
  commitId: string; baseRaw: string; candidateRaw: string; baseFileDigest: string;
  candidateFileDigest: string; state: HandoffCommitState; observedDigest: string | null;
}

export type TeamMode = "direct" | "team";
export type DurableIntentState = "prepared" | "frozen" | "committed" | "conflict" | "unknown";
export interface ModeTransitionIntent {
  transitionId: string; ownerScope: string; sessionId: string; threadId: string; teamId: string;
  workspaceEpoch: string; fromMode: TeamMode; toMode: TeamMode; baselineDigest: string;
  historyDigest: string; state: DurableIntentState; observedDigest: string | null; remoteIntentId: string | null;
}
export interface HistoryImportIntent {
  importId: string; ownerScope: string; sessionId: string; sourceThreadId: string; targetThreadId: string;
  workspaceEpoch: string; sourceHistoryDigest: string; targetBaselineDigest: string;
  state: DurableIntentState; observedDigest: string | null; remoteImportId: string | null;
  snapshotRequestDigest: string | null; serverCacheConfirmed: boolean;
}

export interface TeamPublicRunSourceScope {
  accountScope: string; workspaceId: string; workspaceEpoch: string;
  clientInstanceId: string; threadId: string;
}
export interface TeamPublicRunSourceIdentity extends TeamPublicRunSourceScope {
  nativeTurnId: string; clientTurnId: string; teamId: string;
}
export interface TeamPublicRunSourceSeed {
  identity: TeamPublicRunSourceIdentity;
  nativeBaselineRaw: string; initialHistoryRaw: string; inputRaw: string;
  runId?: string; projectId?: string;
  startBodyRaw?: string;
  initialContext?: { rawBody: string; receipt: TeamContextReceipt };
}
/** A new native consumer does not replace the original business turn. */
export interface TeamPublicRunConsumer {
  sourceIdentity: TeamPublicRunSourceIdentity; runId: string;
  requestId: string; nativeTurnId: string; clientTurnId: string; inputRaw: string;
}
export interface TeamOriginalAckCoordination {
  state: "unknown" | "confirmed"; attemptCount: number; firstAttemptAt: number; nextCheckAt: number;
  protocolConflict: boolean;
  lastFailure?: { status?: number; code: string; at: number; attemptCount: number };
}
/** Provenance, not an import receipt. Role history and public native output
 * are different representations and must never be concatenated implicitly. */
export interface TeamCompletedPublicRunSource extends TeamPublicRunSourceSeed {
  runId: string; projectId: string;
  initialContext: { rawBody: string; receipt: TeamContextReceipt };
  acceptedContext: { rawBody: string; receipt: TeamContextReceipt };
  roleHistoryRaw: string;
  /** Exact terminal assistant output items constructed for the public SSE.
   * This is NOT proof of delivery or durable insertion into native history. */
  nativeProjectionRaw: string;
  completedRunRaw: string; resultHandoffRaw: string;
}

export class TeamContextStore {
  registeredProjectSelection(clientInstanceId: string, teamId: string): TeamProjectSelection {
    return new TeamProjectSelection(this.db,this.registration,clientInstanceId,teamId);
  }
  flowJournal(scope: TeamDispatchInboxScope, assertCurrent: () => void): TeamFlowJournal {
    const r = this.registration;
    if (scope.accountScope !== r.accountScope || scope.workspaceId !== r.workspaceId || scope.workspaceEpoch !== r.workspaceEpoch
      || scope.projectKey !== r.projectKey || scope.physicalWorkspaceId !== r.physical.physicalId) throw Error("team_flow_scope_changed");
    return new TeamFlowJournal(this.db, scope, () => {
      assertCurrent(); if (this.authRevoked(scope.authGeneration)) throw Error("team_flow_authorization_revoked");
    }, this.credentialOptions);
  }
  commandRuntimeRegistration(binding: TeamCommandRuntimeTurnBinding): TeamCommandRuntimeRegistrationJournal {
    const r = this.registration, s = binding.scope;
    if (binding.accountScope !== r.accountScope || binding.physicalId !== r.physical.physicalId || s.workspace_id !== r.workspaceId
      || s.workspace_epoch !== r.workspaceEpoch || s.project_key !== r.projectKey) throw Error("team_command_runtime_registration_conflict");
    return new TeamCommandRuntimeRegistrationJournal(this.db, binding);
  }
  hasPublicTurnContext(clientInstanceId: string, teamId: string, sessionId: string, branchId: string, clientTurnId: string): boolean {
    return this.publicTurnToolsCapabilities(clientInstanceId, teamId, sessionId, branchId, clientTurnId) !== undefined;
  }
  /** Preserve the original turn's optional tool surface across product updates.
   * The lookup is scoped to this workspace database and exact turn/branch. */
  publicTurnToolsCapabilities(clientInstanceId: string, teamId: string, sessionId: string, branchId: string, clientTurnId: string): Record<string, unknown> | undefined {
    [clientInstanceId, teamId, sessionId, branchId, clientTurnId].forEach(teamIdentifier);
    const row = this.db.prepare(`SELECT raw_body FROM team_context_submissions WHERE
      json_extract(raw_body,'$.client_instance_id')=? AND json_extract(raw_body,'$.team_id')=? AND
      json_extract(raw_body,'$.session_id')=? AND json_extract(raw_body,'$.branch_id')=? AND
      json_extract(raw_body,'$.client_turn_id')=? ORDER BY rowid LIMIT 1`).get(clientInstanceId, teamId, sessionId, branchId, clientTurnId);
    if (!row) return;
    const envelope = parseTeamJSON(String(row.raw_body)) as Record<string, unknown>;
    const capabilities = envelope.tools_capabilities as Record<string, unknown>;
    if (teamBytesDigest(canonicalJSON(capabilities)) !== envelope.capabilities_digest) throw Error("team_context_capabilities_conflict");
    return capabilities;
  }
  visualCandidateRegistration(authGeneration: string, clientInstanceId: string, sessionId: string): { journal: TeamVisualCandidateJournal; localSources: TeamVisualCandidateLocalSources } {
    const r = this.registration, scope: VisualRegistrationScope = { accountScope: r.accountScope, authGeneration,
      physicalWorkspaceId: r.physical.physicalId, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch,
      projectKey: r.projectKey, clientInstanceId, sessionId };
    return { journal: new TeamVisualCandidateJournal(this.db, scope), localSources: new TeamVisualCandidateLocalSources(this.db, scope, bundle => {
      const accepted = this.acceptedDispatchContext(bundle.input_snapshot_id, clientInstanceId, sessionId, bundle.project_id);
      if (accepted.receipt.digest !== bundle.input_digest) throw Error("team_visual_candidate_sources_pending");
    }) };
  }
  visualDecisionJournal(projectId: string): TeamVisualDecisionJournal { return new TeamVisualDecisionJournal(this.db, this.registration.accountScope, projectId); }
  visualOperationStartJournal(): TeamVisualOperationStartJournal { return new TeamVisualOperationStartJournal(this.db, this.registration); }
  commandTestJournal(): TeamCommandTestJournal { return new TeamCommandTestJournal(this.db, this.registration); }
  private readonly roleJournals = new Map<string, { grants: TeamProtectedGrantStore; attempts: TeamRoleAttemptStore }>();
  directReturns(): TeamDirectReturnJournal { return new TeamDirectReturnJournal(this.db, this.registration); }
  imageRoleJournal(clientInstanceId: string): TeamImageRoleJournal {
    const r = this.registration;
    return new TeamImageRoleJournal(this.db, { accountScope: r.accountScope, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch,
      physicalWorkspaceId: r.physical.physicalId, projectKey: r.projectKey, clientInstanceId });
  }
  static open(localAppData: string, registration: TeamWorkspaceRegistration, openDatabase: TeamOpenDatabase,
    handoffFile?: TeamHandoffFilePort): TeamContextStore {
    const paths = teamContextPaths(localAppData, registration.accountScope, registration.workspaceId);
    mkdirSync(paths.workspaceRoot, { recursive: true });
    return new TeamContextStore(openDatabase(paths.databasePath), registration,
      handoffFile ?? new ReadOnlyTeamHandoffFile(join(registration.physical.canonicalRoot, ".aiopentool", "HANDOFF.json")));
  }

  handoffAckRecoveryJournal(clientInstanceId: string, threadId: string): TeamHandoffAckRecoveryJournal {
    return new TeamHandoffAckRecoveryJournal(this.db, this, clientInstanceId, threadId);
  }
  constructor(private readonly db: TeamSqliteDatabase, readonly registration: TeamWorkspaceRegistration,
    private readonly handoffFile: TeamHandoffFilePort,
    private readonly credentialOptions: { dpapiTransform?: WindowsDpapiTransform } = {}, existingReadOnly = false) {
    if (!/^[a-f0-9]{64}$/.test(registration.accountScope)) throw new TeamContextError("team_context_invalid", "account scope digest required");
    teamIdentifier(registration.workspaceId); teamIdentifier(registration.workspaceEpoch); teamIdentifier(registration.projectKey);
    if (existingReadOnly) {
      const row = db.prepare("SELECT * FROM team_workspace WHERE singleton=1").get();
      if (!row || row.account_scope !== registration.accountScope || row.workspace_id !== registration.workspaceId
        || row.workspace_epoch !== registration.workspaceEpoch || row.project_key !== registration.projectKey
        || row.physical_id !== registration.physical.physicalId) throw sourceError("identity_conflict");
      return;
    }
    db.exec("PRAGMA busy_timeout=1500; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA foreign_keys=ON;");
    db.exec(`CREATE TABLE IF NOT EXISTS team_workspace (
      singleton INTEGER PRIMARY KEY CHECK(singleton=1), account_scope TEXT NOT NULL, workspace_id TEXT NOT NULL,
      workspace_epoch TEXT NOT NULL, project_key TEXT NOT NULL, physical_id TEXT NOT NULL, canonical_root TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_handoff_intents (
      commit_id TEXT PRIMARY KEY, base_raw TEXT NOT NULL, candidate_raw TEXT NOT NULL, base_digest TEXT NOT NULL,
      candidate_digest TEXT NOT NULL, state TEXT NOT NULL, observed_digest TEXT);
      CREATE TABLE IF NOT EXISTS team_outbox (
      event_id TEXT PRIMARY KEY, kind TEXT NOT NULL, payload TEXT NOT NULL, status TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_context_submissions (
      idempotency_key TEXT PRIMARY KEY, request_digest TEXT NOT NULL, raw_body TEXT NOT NULL,
      original_history TEXT NOT NULL, context_binding TEXT NOT NULL, base_receipt TEXT NOT NULL,
      base_digest TEXT NOT NULL, state TEXT NOT NULL, receipt_json TEXT);
      CREATE TABLE IF NOT EXISTS team_context_receipts (
      context_binding TEXT PRIMARY KEY, project_id TEXT NOT NULL, receipt_id TEXT NOT NULL,
      digest TEXT NOT NULL, revision INTEGER NOT NULL);
      CREATE TABLE IF NOT EXISTS team_handoff_context_corrections (
      original_key TEXT PRIMARY KEY, corrected_key TEXT NOT NULL UNIQUE, audit_json TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_operations (
      operation_id TEXT PRIMARY KEY, input_digest TEXT NOT NULL, execution_id TEXT NOT NULL,
      input_json TEXT NOT NULL, state TEXT NOT NULL, result_json TEXT);
      CREATE TABLE IF NOT EXISTS team_role_threads (
      thread_id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL, history_raw TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_owned_history_items (
      thread_id TEXT NOT NULL, turn_id TEXT NOT NULL, item_index INTEGER NOT NULL, raw_item TEXT NOT NULL,
      PRIMARY KEY(thread_id,turn_id,item_index));
      CREATE TABLE IF NOT EXISTS team_operation_admissions (
      operation_key TEXT PRIMARY KEY, remote_id TEXT NOT NULL UNIQUE);
      CREATE TABLE IF NOT EXISTS team_auth_tombstones (auth_generation TEXT PRIMARY KEY, reason TEXT NOT NULL);`);
    db.exec(`CREATE TABLE IF NOT EXISTS team_model_responses(model_step_id TEXT PRIMARY KEY,run_id TEXT NOT NULL,task_id TEXT NOT NULL,response_raw TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_public_run_history(run_id TEXT PRIMARY KEY,thread_id TEXT NOT NULL,history_raw TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_public_side_turns(client_turn_id TEXT PRIMARY KEY,request_digest TEXT NOT NULL,source_context_raw TEXT NOT NULL,history_raw TEXT NOT NULL,input_raw TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_public_turn_context_history(client_turn_id TEXT PRIMARY KEY,thread_id TEXT NOT NULL,before_client_turn_id TEXT NOT NULL,history_json TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_provider_history(binding_id TEXT PRIMARY KEY,state_json TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_model_transport(binding_id TEXT NOT NULL,request_key TEXT NOT NULL,observation_json TEXT NOT NULL,PRIMARY KEY(binding_id,request_key));
      CREATE TABLE IF NOT EXISTS team_mode_transition_intents(
        transition_id TEXT PRIMARY KEY, owner_scope TEXT NOT NULL, session_id TEXT NOT NULL, thread_id TEXT NOT NULL,
        team_id TEXT NOT NULL, workspace_epoch TEXT NOT NULL, from_mode TEXT NOT NULL, to_mode TEXT NOT NULL,
        baseline_digest TEXT NOT NULL, history_digest TEXT NOT NULL, state TEXT NOT NULL, observed_digest TEXT,
        remote_intent_id TEXT);
      CREATE TABLE IF NOT EXISTS team_history_import_intents(
        import_id TEXT PRIMARY KEY, owner_scope TEXT NOT NULL, session_id TEXT NOT NULL, source_thread_id TEXT NOT NULL,
        target_thread_id TEXT NOT NULL, workspace_epoch TEXT NOT NULL, source_history_digest TEXT NOT NULL,
        target_baseline_digest TEXT NOT NULL, state TEXT NOT NULL, observed_digest TEXT, remote_import_id TEXT,
        snapshot_request_digest TEXT, server_cache_confirmed INTEGER NOT NULL DEFAULT 0);`);
    db.exec(`CREATE TABLE IF NOT EXISTS team_native_history_apply_claims(
      import_id TEXT PRIMARY KEY REFERENCES team_history_import_intents(import_id), request_digest TEXT NOT NULL);`);
    db.exec(`CREATE TABLE IF NOT EXISTS team_public_run_sources(
      client_turn_id TEXT PRIMARY KEY,thread_id TEXT NOT NULL,team_id TEXT NOT NULL,identity_json TEXT NOT NULL,
      native_baseline_raw TEXT NOT NULL,initial_history_raw TEXT NOT NULL,input_raw TEXT NOT NULL,
      run_id TEXT,initial_context_key TEXT,completed_json TEXT);
      CREATE INDEX IF NOT EXISTS team_public_run_sources_thread ON team_public_run_sources(thread_id,team_id);`);
    db.exec(`CREATE TABLE IF NOT EXISTS team_public_run_starts(
      client_turn_id TEXT PRIMARY KEY REFERENCES team_public_run_sources(client_turn_id),
      context_key TEXT NOT NULL,body_raw TEXT NOT NULL,body_digest TEXT NOT NULL);`);
    db.exec(`CREATE TABLE IF NOT EXISTS team_public_run_consumers(
      client_turn_id TEXT PRIMARY KEY,request_id TEXT NOT NULL UNIQUE,native_turn_id TEXT NOT NULL,
      source_client_turn_id TEXT NOT NULL REFERENCES team_public_run_sources(client_turn_id),
      run_id TEXT NOT NULL,mapping_json TEXT NOT NULL,mapping_digest TEXT NOT NULL);`);
    db.exec(`CREATE TABLE IF NOT EXISTS team_original_ack_coordination(
      commit_id TEXT PRIMARY KEY,source_client_turn_id TEXT NOT NULL,run_id TEXT NOT NULL,
      identity_json TEXT NOT NULL,body_raw TEXT NOT NULL,binding_digest TEXT NOT NULL,
      state TEXT NOT NULL CHECK(state IN ('unknown','confirmed')),
      attempt_count INTEGER NOT NULL,first_attempt_at INTEGER NOT NULL,next_check_at INTEGER NOT NULL);`);
    db.exec(`CREATE TABLE IF NOT EXISTS team_original_ack_coordination_failures(
      sequence INTEGER PRIMARY KEY AUTOINCREMENT,commit_id TEXT NOT NULL,at_ms INTEGER NOT NULL,
      attempt_count INTEGER NOT NULL,status INTEGER,code TEXT NOT NULL);`);
    // Existing review and ordinary admissions keep NULL extension fields. The
    // original operation/outbox journals remain the only execution state machine.
    sqliteTransaction(db, () => {
      const admissionColumns = db.prepare("PRAGMA table_info(team_operation_admissions)").all();
      for (const column of ["self_binding_json", "self_binding_sha256", "self_receipt_json", "operation_receipt_json"]) {
        if (!admissionColumns.some(existing => existing.name === column)) db.exec(`ALTER TABLE team_operation_admissions ADD COLUMN ${column} TEXT`);
      }
      if (!db.prepare("PRAGMA table_info(team_operations)").all().some(column => column.name === "self_started")) db.exec("ALTER TABLE team_operations ADD COLUMN self_started INTEGER");
    });
    if (!db.prepare("PRAGMA table_info(team_mode_transition_intents)").all().some(column => column.name === "remote_intent_id")) {
      db.exec("ALTER TABLE team_mode_transition_intents ADD COLUMN remote_intent_id TEXT");
    }
    if (!db.prepare("PRAGMA table_info(team_history_import_intents)").all().some(column => column.name === "remote_import_id")) {
      db.exec("ALTER TABLE team_history_import_intents ADD COLUMN remote_import_id TEXT");
    }
    sqliteTransaction(db, () => {
      if (!db.prepare("PRAGMA table_info(team_history_import_intents)").all().some(column => column.name === "snapshot_request_digest")) db.exec("ALTER TABLE team_history_import_intents ADD COLUMN snapshot_request_digest TEXT");
      if (!db.prepare("PRAGMA table_info(team_history_import_intents)").all().some(column => column.name === "server_cache_confirmed")) db.exec("ALTER TABLE team_history_import_intents ADD COLUMN server_cache_confirmed INTEGER NOT NULL DEFAULT 0");
      // Earlier uploads confused a server cache ACK with native application.
      // Preserve the identity, but require fresh evidence for native completion.
      db.exec("UPDATE team_history_import_intents SET state='unknown',observed_digest=NULL,server_cache_confirmed=1 WHERE remote_import_id IS NOT NULL AND state='committed' AND server_cache_confirmed=0");
    });
    sqliteTransaction(db, () => {
      if (!db.prepare("PRAGMA table_info(team_public_side_turns)").all().some(column => column.name === "input_raw")) {
        db.exec("ALTER TABLE team_public_side_turns ADD COLUMN input_raw TEXT NOT NULL DEFAULT ''");
      }
      const row = db.prepare("SELECT * FROM team_workspace WHERE singleton=1").get();
      if (row) {
        if (row.account_scope !== registration.accountScope || row.workspace_id !== registration.workspaceId
          || row.workspace_epoch !== registration.workspaceEpoch || row.project_key !== registration.projectKey
          || row.physical_id !== registration.physical.physicalId) {
          throw new TeamContextError("team_workspace_identity_conflict", "workspace journal belongs to another identity", 409);
        }
        // An explicit reopened alias of the same physical directory is safe.
        db.prepare("UPDATE team_workspace SET canonical_root=? WHERE singleton=1").run(registration.physical.canonicalRoot);
      } else db.prepare("INSERT INTO team_workspace VALUES(1,?,?,?,?,?,?)").run(registration.accountScope,
        registration.workspaceId, registration.workspaceEpoch, registration.projectKey,
        registration.physical.physicalId, registration.physical.canonicalRoot);
    });
  }

  close(): void { this.db.close(); }
  /** Explicit factory only: the authenticated caller supplies the accepted run
   * and project binding. Creating a receipt journal never starts a consumer. */
  dispatchInbox(scope: TeamDispatchInboxScope, assertCurrent: () => void): TeamDispatchInboxStore {
    const r = this.registration, authGeneration = scope.authGeneration;
    if (scope.accountScope !== r.accountScope || scope.workspaceId !== r.workspaceId || scope.workspaceEpoch !== r.workspaceEpoch
      || scope.projectKey !== r.projectKey || scope.physicalWorkspaceId !== r.physical.physicalId) throw new Error("team_dispatch_inbox_scope_changed");
    return new TeamDispatchInboxStore(this.db, scope, () => {
      assertCurrent();
      if (this.authRevoked(authGeneration)) throw new Error("team_dispatch_inbox_frozen");
    });
  }
  grantRequestJournal(scope: TeamDispatchInboxScope, assertCurrent: () => void): TeamGrantRequestJournal {
    const r = this.registration, generation = scope.authGeneration;
    if (scope.accountScope !== r.accountScope || scope.workspaceId !== r.workspaceId || scope.workspaceEpoch !== r.workspaceEpoch
      || scope.projectKey !== r.projectKey || scope.physicalWorkspaceId !== r.physical.physicalId) throw Error("team_grant_request_binding_changed");
    return new TeamGrantRequestJournal(this.db, scope, () => {
      assertCurrent(); if (this.authRevoked(generation)) throw Error("team_grant_request_revoked");
    }, this.credentialOptions);
  }
  visualHandoffRecoveryJournal(clientInstanceId: string, threadId: string): TeamVisualHandoffRecoveryJournal {
    teamIdentifier(clientInstanceId); teamIdentifier(threadId);
    return new TeamVisualHandoffRecoveryJournal(this.db, this, clientInstanceId, threadId);
  }
  /** Shares this workspace's durable transaction boundary without exposing its database. */
  roleExecutionJournal(authGeneration: number, clientInstanceId: string): { grants: TeamProtectedGrantStore; attempts: TeamRoleAttemptStore } {
    const key = canonicalJSON([authGeneration, clientInstanceId]);
    const existing = this.roleJournals.get(key);
    if (existing) return existing;
    const grants = new TeamProtectedGrantStore(this.db), r = this.registration;
    const attempts = new TeamRoleAttemptStore(this.db, { accountScope: r.accountScope, authGeneration,
      workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch, physicalWorkspaceId: r.physical.physicalId,
      projectKey: r.projectKey, clientInstanceId }, grants, this.credentialOptions);
    const journal = { grants, attempts }; this.roleJournals.set(key, journal); return journal;
  }
  /** Facts can survive a connection generation. Read the original frozen scope;
   * never rewrite it or use these rows to restore execution credentials. */
  operationFactAttempts(clientInstanceId: string, selector: { runId: string } | { threadId: string }, savedResultsOnly = false): TeamRoleAttempt[] {
    if (!this.db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_role_attempts'").get()) return [];
    const hasStarts = !savedResultsOnly && !!this.db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_visual_operation_starts'").get();
    const where = "runId" in selector ? "json_extract(a.state_json,'$.seed.runId')=?" :
      "EXISTS(SELECT 1 FROM team_public_run_history h WHERE h.run_id=json_extract(a.state_json,'$.seed.runId') AND h.thread_id=?)";
    const rows = this.db.prepare(`SELECT a.attempt_id,a.state_json FROM team_role_attempts a WHERE ${where} AND (
      EXISTS(SELECT 1 FROM team_operations o JOIN team_outbox q ON q.event_id=o.operation_id
        WHERE q.kind='tool_result' AND q.status='pending' AND o.execution_id=json_extract(a.state_json,'$.seed.runId')
        AND json_extract(o.input_json,'$.tool')!='verify_task_files'
        AND NOT(json_extract(o.input_json,'$.tool')='verify_image_assets' AND COALESCE(json_extract(o.input_json,'$.args.mode'),'')='self'))
      ${hasStarts ? `OR EXISTS(SELECT 1 FROM team_visual_operation_starts s WHERE s.run_id=json_extract(a.state_json,'$.seed.runId')
        AND (
          json_extract(s.raw,'$.observation.state') IS NOT 'started'
          OR (json_extract(s.raw,'$.publication') IS NULL AND EXISTS(SELECT 1 FROM team_operations c
            WHERE c.operation_id=s.operation_key AND json_extract(c.input_json,'$.tool')='capture_runtime_page'))))` : ""}) ORDER BY a.rowid`)
      .all("runId" in selector ? selector.runId : selector.threadId);
    const r = this.registration;
    return rows.filter(row => {
      const a = parseTeamJSON(String(row.state_json)) as unknown as TeamRoleAttempt;
      return teamRoleOperationGrants(a).some(grant => {
        const id = grant.binding.grantId;
        const pending = this.operationResultOutboxForGrant(a.seed.runId, id).some(v => {
          const input = parseTeamJSON(v.inputRaw) as Record<string, any>;
          return input.tool !== "verify_task_files" && !(input.tool === "verify_image_assets" && input.args?.mode === "self");
        });
        return pending || hasStarts && this.visualOperationStartJournal().forGrant(a.seed.runId, id).some(v =>
          v.observation?.state !== "started" || !v.publication && this.db.prepare("SELECT 1 FROM team_operations WHERE operation_id=? AND json_extract(input_json,'$.tool')='capture_runtime_page'").get(v.context.operationKey));
      });
    }).map(row => {
      const original = parseTeamJSON(String(row.state_json)) as unknown as TeamRoleAttempt, s = original.scope;
      if (!s || s.accountScope !== r.accountScope || s.clientInstanceId !== clientInstanceId || s.workspaceId !== r.workspaceId
        || s.workspaceEpoch !== r.workspaceEpoch || s.physicalWorkspaceId !== r.physical.physicalId || s.projectKey !== r.projectKey
        || !Number.isSafeInteger(s.authGeneration) || s.authGeneration < 0) throw Error("team_operation_recovery_scope_changed");
      const attempt = this.roleExecutionJournal(s.authGeneration, clientInstanceId).attempts.read(String(row.attempt_id));
      if (!attempt) throw Error("team_operation_recovery_attempt_missing");
      return attempt;
    });
  }
  readProviderHistory(id:string):string|undefined {const row=this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(id);return row?String(row.state_json):undefined;}
  saveProviderHistory(id:string,expected:string|undefined,next:string):void{
    sqliteTransaction(this.db,()=>{if(this.readProviderHistory(id)!==expected)throw new Error("team_provider_history_conflict");
      this.db.prepare("INSERT INTO team_provider_history VALUES(?,?) ON CONFLICT(binding_id) DO UPDATE SET state_json=excluded.state_json").run(id,next);});
  }
  recordModelTransport(bindingId:string,requestKey:string,observation:unknown):void{
    const raw=JSON.stringify(observation);sqliteTransaction(this.db,()=>{
      const old=this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(bindingId,requestKey);
      if(old){if(old.observation_json!==raw)throw new Error("team_model_transport_fact_changed");return;}
      this.db.prepare("INSERT INTO team_model_transport VALUES(?,?,?)").run(bindingId,requestKey,raw);
    });
  }
  /** A renewed lease continues the same business request but produces a new
   * transport fact. Keep the predecessor's failure immutable and distinguish
   * the new observation by authority, never by a new business request ID. */
  recordModelTransportForLease(bindingId:string,requestKey:string,grantId:string,observation:unknown):void{
    teamIdentifier(grantId);
    if(!requestKey||requestKey.length>128||!observation||typeof observation!=="object"||Array.isArray(observation)
      ||(observation as Record<string,unknown>).requestKey!==requestKey)throw Error("team_model_transport_scope_changed");
    this.recordModelTransport(bindingId,"lease:"+grantId+":"+requestKey,
      {...observation,schema:"team-model-transport-lease/v1",grantId});
  }

  recordModelResponse(runId: string, taskId: string, stepId: string, responseRaw: string): void {
    [runId, taskId, stepId].forEach(teamIdentifier);
    sqliteTransaction(this.db, () => {
      const old = this.db.prepare("SELECT * FROM team_model_responses WHERE model_step_id=?").get(stepId);
      if (old) { if (old.run_id !== runId || old.task_id !== taskId || old.response_raw !== responseRaw) throw new Error("team_model_response_changed"); return; }
      this.db.prepare("INSERT INTO team_model_responses VALUES(?,?,?,?)").run(stepId, runId, taskId, responseRaw);
    });
  }
  modelResponses(runId: string): string[] { return this.db.prepare("SELECT response_raw FROM team_model_responses WHERE run_id=? ORDER BY rowid").all(runId).map(row => String(row.response_raw)); }
  savePublicRunHistory(runId: string, threadId: string, historyRaw: string): void {
    [runId, threadId].forEach(teamIdentifier);
    const old = this.db.prepare("SELECT thread_id FROM team_public_run_history WHERE run_id=?").get(runId);
    if (old && old.thread_id !== threadId) throw new Error("team_public_run_thread_changed");
    this.db.prepare("INSERT INTO team_public_run_history VALUES(?,?,?) ON CONFLICT(run_id) DO UPDATE SET history_raw=excluded.history_raw").run(runId, threadId, historyRaw);
  }
  publicRunHistory(runId: string, threadId: string): string | undefined {
    const row = this.db.prepare("SELECT thread_id,history_raw FROM team_public_run_history WHERE run_id=?").get(runId);
    if (row && row.thread_id !== threadId) throw new Error("team_public_run_thread_changed");
    return row ? String(row.history_raw) : undefined;
  }

  /** Freeze before run_start. An unfinished seed is never a return-to-direct
   * source. Reopen reuses its original native baseline instead of rereading a
   * rollout which may now include the public response or a later turn. */
  preparePublicRunSource(identity: TeamPublicRunSourceIdentity, create: () => { nativeBaselineRaw: string; initialHistoryRaw: string; inputRaw: string }): TeamPublicRunSourceSeed {
    this.validatePublicSourceScope(identity);
    [identity.nativeTurnId, identity.clientTurnId, identity.teamId].forEach(teamIdentifier);
    return sqliteTransaction(this.db, () => {
      const old = this.publicRunSourceSeed(identity);
      if (old) return old;
      const value = create();
      [value.nativeBaselineRaw, value.initialHistoryRaw, value.inputRaw].forEach(validateSourceHistory);
      this.db.prepare("INSERT INTO team_public_run_sources VALUES(?,?,?,?,?,?,?,NULL,NULL,NULL)")
        .run(identity.clientTurnId, identity.threadId, identity.teamId, canonicalJSON(identity), value.nativeBaselineRaw, value.initialHistoryRaw, value.inputRaw);
      return this.publicRunSourceSeed(identity)!;
    });
  }
  publicRunSourceSeed(identity: TeamPublicRunSourceIdentity): TeamPublicRunSourceSeed | undefined {
    this.validatePublicSourceScope(identity);
    const row = this.db.prepare("SELECT * FROM team_public_run_sources WHERE client_turn_id=?").get(teamIdentifier(identity.clientTurnId));
    if (!row) return undefined;
    if (row.identity_json !== canonicalJSON(identity) || row.thread_id !== identity.threadId || row.team_id !== identity.teamId) throw sourceError("identity_conflict");
    const result: TeamPublicRunSourceSeed = { identity: structuredClone(identity), nativeBaselineRaw: String(row.native_baseline_raw), initialHistoryRaw: String(row.initial_history_raw), inputRaw: String(row.input_raw) };
    [result.nativeBaselineRaw, result.initialHistoryRaw, result.inputRaw].forEach(validateSourceHistory);
    const start = this.db.prepare("SELECT * FROM team_public_run_starts WHERE client_turn_id=?").get(identity.clientTurnId);
    if (row.run_id != null) result.runId = String(row.run_id);
    if (row.initial_context_key != null || start) {
      if (start && row.initial_context_key != null && start.context_key !== row.initial_context_key) throw sourceError("start_conflict");
      const accepted = this.acceptedContext(String(row.initial_context_key ?? start!.context_key));
      if (!accepted) throw sourceError("context_missing");
      this.validatePublicSourceContext(identity, accepted, result.initialHistoryRaw);
      result.initialContext = accepted; result.projectId = accepted.receipt.project_id;
      if (start) {
        result.startBodyRaw = String(start.body_raw);
        if (start.body_digest !== teamBytesDigest(result.startBodyRaw)) throw sourceError("start_corrupt");
        this.validatePublicRunStart(result, result.startBodyRaw);
      }
    }
    return result;
  }
  /** Reads only existing rows; no migration, HANDOFF write or lease acquisition. */
  static originalRunResumeSource(db: TeamSqliteDatabase, registration: TeamWorkspaceRegistration,
    clientInstanceId: string, threadId: string, runId?: string): TeamPublicRunSourceSeed | undefined {
    [clientInstanceId, threadId].forEach(teamIdentifier); if (runId !== undefined) teamIdentifier(runId);
    const reader = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(
      join(registration.physical.canonicalRoot, ".aiopentool", "HANDOFF.json")), {}, true);
    const rows = db.prepare(`SELECT identity_json FROM team_public_run_sources WHERE thread_id=?
      AND run_id IS NOT NULL AND completed_json IS NULL AND (? IS NULL OR run_id=?) LIMIT 2`)
      .all(threadId, runId ?? null, runId ?? null);
    if (rows.length > 1) throw Error("team_original_resume_source_ambiguous");
    if (!rows.length) return;
    const identity = parseTeamJSON(String(rows[0].identity_json)) as unknown as TeamPublicRunSourceIdentity;
    if (identity.clientInstanceId !== clientInstanceId || identity.threadId !== threadId) throw sourceError("identity_conflict");
    const source = reader.publicRunSourceSeed(identity)!;
    if (!source.runId || !source.startBodyRaw || !source.initialContext || !source.projectId) throw Error("team_original_resume_source_incomplete");
    return source;
  }
  preparePublicRunConsumer(identity: TeamPublicRunSourceIdentity,
    input: Pick<TeamPublicRunConsumer, "requestId" | "nativeTurnId" | "clientTurnId" | "inputRaw">): TeamPublicRunConsumer {
    [input.requestId, input.nativeTurnId, input.clientTurnId].forEach(teamIdentifier); validateSourceHistory(input.inputRaw);
    if (input.clientTurnId === identity.clientTurnId || input.nativeTurnId === identity.nativeTurnId) throw Error("team_public_run_consumer_identity_conflict");
    return sqliteTransaction(this.db, () => {
      const source = this.publicRunSourceSeed(identity);
      if (!source?.runId || !source.startBodyRaw || !source.initialContext) throw Error("team_original_resume_source_incomplete");
      if (this.db.prepare("SELECT 1 FROM team_public_run_sources WHERE client_turn_id=? OR (thread_id=? AND json_extract(identity_json,'$.nativeTurnId')=?)")
        .get(input.clientTurnId, identity.threadId, input.nativeTurnId)) throw Error("team_public_run_consumer_identity_conflict");
      const value: TeamPublicRunConsumer = { sourceIdentity: structuredClone(identity), runId: source.runId, ...input };
      const raw = canonicalJSON(value), digest = teamBytesDigest(raw);
      const old = this.db.prepare("SELECT * FROM team_public_run_consumers WHERE client_turn_id=? OR request_id=?").get(input.clientTurnId, input.requestId);
      if (old) {
        if (old.mapping_json !== raw || old.mapping_digest !== digest || old.client_turn_id !== input.clientTurnId
          || old.request_id !== input.requestId || old.native_turn_id !== input.nativeTurnId || old.source_client_turn_id !== identity.clientTurnId
          || old.run_id !== source.runId) throw Error("team_public_run_consumer_identity_conflict");
        return value;
      }
      this.db.prepare("INSERT INTO team_public_run_consumers VALUES(?,?,?,?,?,?,?)")
        .run(input.clientTurnId, input.requestId, input.nativeTurnId, identity.clientTurnId, source.runId, raw, digest);
      return value;
    });
  }
  originalResumeCoordination(identity: TeamPublicRunSourceIdentity, commitId: string) {
    const binding = this.originalAckCoordinationBinding(identity, commitId);
    return { journal: new TeamOriginalResumeCoordinationJournal(this.db),
      bindingRaw: canonicalJSON({ identity, commitId, ...binding }) };
  }
  private originalAckCoordinationBinding(identity: TeamPublicRunSourceIdentity, commitId: string) {
    teamIdentifier(commitId);
    const source = this.publicRunSourceSeed(identity), journal = this.handoffAckRecoveryJournal(identity.clientInstanceId, identity.threadId);
    const checkpoint = journal.get(commitId);
    if (!source?.runId || !source.startBodyRaw || !checkpoint || checkpoint.identity.runId !== source.runId
      || checkpoint.identity.candidateKind !== "role_result" || checkpoint.state !== "acked" || journal.stopped(source.runId))
      throw Error("team_original_ack_coordination_unproven");
    const identityRaw = canonicalJSON(identity), bodyRaw = JSON.stringify({ client_instance_id: identity.clientInstanceId });
    return { runId: source.runId, identityRaw, bodyRaw,
      digest: teamBytesDigest(canonicalJSON({ identity, runId: source.runId, commitId, bodyRaw })) };
  }
  originalAckCoordination(identity: TeamPublicRunSourceIdentity, commitId: string): TeamOriginalAckCoordination | undefined {
    const binding = this.originalAckCoordinationBinding(identity, commitId);
    const row = this.db.prepare("SELECT * FROM team_original_ack_coordination WHERE commit_id=?").get(commitId);
    if (!row) return;
    if (row.source_client_turn_id !== identity.clientTurnId || row.run_id !== binding.runId || row.identity_json !== binding.identityRaw
      || row.body_raw !== binding.bodyRaw || row.binding_digest !== binding.digest || !["unknown", "confirmed"].includes(String(row.state))
      || !Number.isSafeInteger(row.attempt_count) || Number(row.attempt_count) < 1 || !Number.isSafeInteger(row.first_attempt_at)
      || Number(row.first_attempt_at) < 0 || !Number.isSafeInteger(row.next_check_at) || Number(row.next_check_at) < Number(row.first_attempt_at))
      throw Error("team_original_ack_coordination_conflict");
    const failure = this.db.prepare("SELECT * FROM team_original_ack_coordination_failures WHERE commit_id=? ORDER BY sequence DESC LIMIT 1").get(commitId);
    const protocolConflict = !!this.db.prepare(`SELECT 1 FROM team_original_ack_coordination_failures WHERE commit_id=?
      AND status>=400 AND status<500 AND status NOT IN (408,429) LIMIT 1`).get(commitId);
    return { state: row.state as "unknown" | "confirmed", attemptCount: Number(row.attempt_count),
      firstAttemptAt: Number(row.first_attempt_at), nextCheckAt: Number(row.next_check_at), protocolConflict,
      ...(failure ? { lastFailure: { ...(failure.status == null ? {} : { status: Number(failure.status) }),
        code: String(failure.code), at: Number(failure.at_ms), attemptCount: Number(failure.attempt_count) } } : {}) };
  }
  /** Persist unknown BEFORE the original idempotent run_reconcile. Consumer
   * and process changes preserve the same body, first attempt and next due. */
  claimOriginalAckCoordination(identity: TeamPublicRunSourceIdentity, commitId: string, now = Date.now()): boolean {
    if (!Number.isSafeInteger(now) || now < 0) throw Error("team_original_ack_coordination_time_invalid");
    // Construct/validate the ACK journal before entering the transaction.
    const binding = this.originalAckCoordinationBinding(identity, commitId);
    return sqliteTransaction(this.db, () => {
      const old = this.originalAckCoordination(identity, commitId);
      if (old?.state === "confirmed" || old && old.nextCheckAt > now) return false;
      if (old?.protocolConflict) {
        const nextCheckAt = now + 3600000;
        if (!Number.isSafeInteger(nextCheckAt)) throw Error("team_original_ack_coordination_time_invalid");
        this.db.prepare("UPDATE team_original_ack_coordination SET next_check_at=? WHERE commit_id=? AND state='unknown'").run(nextCheckAt, commitId);
        return false;
      }
      const count = (old?.attemptCount ?? 0) + 1, nextCheckAt = now + handoffRecoveryDelay(count);
      if (!Number.isSafeInteger(count) || !Number.isSafeInteger(nextCheckAt)) throw Error("team_original_ack_coordination_time_invalid");
      if (old) this.db.prepare("UPDATE team_original_ack_coordination SET attempt_count=?,next_check_at=? WHERE commit_id=? AND state='unknown'")
        .run(count, nextCheckAt, commitId);
      else this.db.prepare("INSERT INTO team_original_ack_coordination VALUES(?,?,?,?,?,?,'unknown',?,?,?)")
        .run(commitId, identity.clientTurnId, binding.runId, binding.identityRaw, binding.bodyRaw, binding.digest, count, now, nextCheckAt);
      return true;
    });
  }
  confirmOriginalAckCoordination(identity: TeamPublicRunSourceIdentity, commitId: string): void {
    this.originalAckCoordinationBinding(identity, commitId);
    sqliteTransaction(this.db, () => {
      if (this.originalAckCoordination(identity, commitId) === undefined) throw Error("team_original_ack_coordination_unclaimed");
      this.db.prepare("UPDATE team_original_ack_coordination SET state='confirmed' WHERE commit_id=?").run(commitId);
    });
  }
  failOriginalAckCoordination(identity: TeamPublicRunSourceIdentity, commitId: string,
    failure: { status?: number; code?: string }, now = Date.now()): void {
    if (!Number.isSafeInteger(now) || now < 0) throw Error("team_original_ack_coordination_time_invalid");
    this.originalAckCoordinationBinding(identity, commitId);
    const status = Number.isSafeInteger(failure.status) && failure.status! >= 100 && failure.status! <= 599 ? failure.status! : null;
    const code = typeof failure.code === "string" && /^[A-Za-z][A-Za-z0-9_]{0,127}$/.test(failure.code) ? failure.code : "transport_unconfirmed";
    sqliteTransaction(this.db, () => {
      const current = this.originalAckCoordination(identity, commitId);
      if (!current) throw Error("team_original_ack_coordination_unclaimed");
      if (current.state === "confirmed") return;
      this.db.prepare("INSERT INTO team_original_ack_coordination_failures(commit_id,at_ms,attempt_count,status,code) VALUES(?,?,?,?,?)")
        .run(commitId, now, current.attemptCount, status, code);
    });
  }
  /** Freeze before the first send. Budget/default changes never rewrite an
   * already sent identity. Older runs without original bytes require recovery. */
  preparePublicEvaluation(identity: TeamPublicRunSourceIdentity, input?: TeamEvaluationInput): TeamEvaluationStartJournal | undefined {
    const journal = new TeamEvaluationStartJournal(this.db, () => {
      const source = this.publicRunSourceSeed(identity);
      if (!source) throw sourceError("missing");
      return source;
    });
    return journal.prepare(input) ? journal : undefined;
  }
  preparePublicRunStart(identity: TeamPublicRunSourceIdentity, contextKey: string, create: () => string): string {
    return sqliteTransaction(this.db, () => {
      const seed = this.publicRunSourceSeed(identity);
      if (!seed) throw sourceError("missing");
      if (seed.startBodyRaw !== undefined) {
        if (String(sourceObject(parseTeamJSON(seed.initialContext!.rawBody)).idempotency_key) !== contextKey) throw sourceError("start_conflict");
        return seed.startBodyRaw;
      }
      if (seed.runId) throw sourceError("start_recovery_required");
      const accepted = this.acceptedContext(contextKey);
      if (!accepted) throw sourceError("context_missing");
      this.validatePublicSourceContext(identity, accepted, seed.initialHistoryRaw);
      const raw = create(); this.validatePublicRunStart({ ...seed, initialContext: accepted }, raw);
      this.db.prepare("INSERT INTO team_public_run_starts VALUES(?,?,?,?)").run(identity.clientTurnId, contextKey, raw, teamBytesDigest(raw));
      return raw;
    });
  }
  private validatePublicRunStart(seed: TeamPublicRunSourceSeed, raw: string): void {
    if (Buffer.byteLength(raw) > TEAM_HISTORY_BYTE_BUDGET) throw sourceError("start_invalid");
    const body = sourceObject(parseTeamJSON(raw)), identity = seed.identity;
    if (body.model !== "team:" + identity.teamId || body.client_turn_id !== identity.clientTurnId || body.idempotency_key !== identity.clientTurnId
      || body.context_receipt_id !== seed.initialContext?.receipt.context_receipt_id || canonicalJSON(body.input) !== canonicalJSON(parseTeamJSON(seed.inputRaw))
      || !Number.isInteger(body.max_model_steps) || Number(body.max_model_steps) < 1 || Number(body.max_model_steps) > 100
      || !Number.isInteger(body.max_cost_quota) || Number(body.max_cost_quota) < 1 || Number(body.max_cost_quota) > 2147483647
      || body.budget_policy_version !== undefined && typeof body.budget_policy_version !== "string"
      || Object.keys(body).some(key => !["model","context_receipt_id","client_turn_id","idempotency_key","input","max_model_steps","max_cost_quota","budget_policy_version"].includes(key))) throw sourceError("start_invalid");
  }
  bindPublicRunSource(identity: TeamPublicRunSourceIdentity, runId: string, acceptedContextKey: string): TeamPublicRunSourceSeed {
    teamIdentifier(runId); teamIdentifier(acceptedContextKey);
    return sqliteTransaction(this.db, () => {
      const seed = this.publicRunSourceSeed(identity);
      if (!seed) throw sourceError("missing");
      const accepted = this.acceptedContext(acceptedContextKey);
      if (!accepted) throw sourceError("context_missing");
      this.validatePublicSourceContext(identity, accepted);
      if (seed.runId !== undefined) {
        if (seed.runId !== runId || seed.projectId !== accepted.receipt.project_id) throw sourceError("identity_conflict");
        // A retry may have just accepted a newer context. Preserve the exact
        // first accepted context; it describes a different history snapshot.
        return seed;
      }
      this.validatePublicSourceContext(identity, accepted, seed.initialHistoryRaw);
      this.db.prepare("UPDATE team_public_run_sources SET run_id=?,initial_context_key=? WHERE client_turn_id=?")
        .run(runId, acceptedContextKey, identity.clientTurnId);
      return this.publicRunSourceSeed(identity)!;
    });
  }
  commitPublicRunSource(identity: TeamPublicRunSourceIdentity, input: {
    completedRunRaw: string; roleHistoryRaw: string; nativeProjectionRaw: string; resultHandoffRaw: string;
  }): TeamCompletedPublicRunSource {
    return sqliteTransaction(this.db, () => {
      const seed = this.publicRunSourceSeed(identity);
      if (!seed?.runId || !seed.projectId || !seed.initialContext) throw sourceError("missing");
      const existing = this.completedPublicRunSource(identity);
      if (existing) {
        if (["completedRunRaw", "roleHistoryRaw", "nativeProjectionRaw", "resultHandoffRaw"].some(key => existing[key as keyof typeof input] !== input[key as keyof typeof input])) throw sourceError("changed");
        return existing;
      }
      const run = sourceObject(parseTeamJSON(input.completedRunRaw));
      const receiptId = teamIdentifier(run.input_snapshot_id);
      const rows = this.db.prepare("SELECT raw_body,receipt_json FROM team_context_submissions WHERE state='accepted' AND json_extract(receipt_json,'$.context_receipt_id')=?").all(receiptId);
      if (rows.length !== 1) throw sourceError("context_missing");
      const accepted = { rawBody: String(rows[0].raw_body), receipt: parseTeamJSON(String(rows[0].receipt_json)) as unknown as TeamContextReceipt };
      const completed: TeamCompletedPublicRunSource = { ...seed, runId: seed.runId, projectId: seed.projectId, initialContext: seed.initialContext,
        acceptedContext: accepted, completedRunRaw: input.completedRunRaw, roleHistoryRaw: input.roleHistoryRaw,
        nativeProjectionRaw: input.nativeProjectionRaw, resultHandoffRaw: input.resultHandoffRaw };
      this.validatePublicRunSourceCompletion(completed);
      if (this.publicRunHistory(seed.runId, identity.threadId) !== input.roleHistoryRaw) throw sourceError("history_unconfirmed");
      const commitId = validateTeamHandoff(input.resultHandoffRaw).lastCommitId;
      if (this.handoffFile.read() !== input.resultHandoffRaw || !commitId || this.handoffFile.inspectCommit(commitId) !== "durably_applied") throw sourceError("result_unconfirmed");
      const raw = JSON.stringify(completed), old = this.db.prepare("SELECT completed_json FROM team_public_run_sources WHERE client_turn_id=?").get(identity.clientTurnId);
      if (old?.completed_json != null && old.completed_json !== raw) throw sourceError("changed");
      if (old?.completed_json == null) this.db.prepare("UPDATE team_public_run_sources SET completed_json=? WHERE client_turn_id=?").run(raw, identity.clientTurnId);
      return completed;
    });
  }
  /** Exact lookup, never "latest run" or another user's same-named thread. */
  completedPublicRunSource(identity: TeamPublicRunSourceIdentity): TeamCompletedPublicRunSource | undefined {
    const seed = this.publicRunSourceSeed(identity);
    if (!seed) return undefined;
    const row = this.db.prepare("SELECT completed_json FROM team_public_run_sources WHERE client_turn_id=?").get(identity.clientTurnId);
    if (row?.completed_json == null) return undefined;
    const result = parseTeamJSON(String(row.completed_json)) as unknown as TeamCompletedPublicRunSource;
    if (canonicalJSON(result.identity) !== canonicalJSON(identity) || result.runId !== seed.runId || result.projectId !== seed.projectId
      || result.nativeBaselineRaw !== seed.nativeBaselineRaw || result.initialHistoryRaw !== seed.initialHistoryRaw || result.inputRaw !== seed.inputRaw
      || canonicalJSON(result.initialContext) !== canonicalJSON(seed.initialContext)) throw sourceError("corrupt");
    this.validatePublicRunSourceCompletion(result);
    return result;
  }
  completedPublicRunSources(scope: TeamPublicRunSourceScope): TeamCompletedPublicRunSource[] {
    this.validatePublicSourceScope(scope);
    return this.db.prepare("SELECT identity_json FROM team_public_run_sources WHERE thread_id=? AND completed_json IS NOT NULL ORDER BY rowid").all(scope.threadId)
      .map(row => parseTeamJSON(String(row.identity_json)) as unknown as TeamPublicRunSourceIdentity)
      .filter(identity => identity.clientInstanceId === scope.clientInstanceId)
      .map(identity => { if (identity.accountScope !== scope.accountScope || identity.workspaceId !== scope.workspaceId || identity.workspaceEpoch !== scope.workspaceEpoch) throw sourceError("corrupt"); return this.completedPublicRunSource(identity)!; });
  }
  hasPublicRunSource(threadId: string): boolean {
    return Boolean(this.db.prepare("SELECT 1 FROM team_public_run_sources WHERE thread_id=? LIMIT 1").get(teamIdentifier(threadId)));
  }
  private validatePublicSourceScope(scope: TeamPublicRunSourceScope): void {
    const r = this.registration;
    if (scope.accountScope !== r.accountScope || scope.workspaceId !== r.workspaceId || scope.workspaceEpoch !== r.workspaceEpoch) throw sourceError("identity_conflict");
    [scope.clientInstanceId, scope.threadId].forEach(teamIdentifier);
  }
  private validatePublicSourceContext(identity: TeamPublicRunSourceIdentity, accepted: { rawBody: string; receipt: TeamContextReceipt }, historyRaw?: string): void {
    this.validatePublicSourceScope(identity);
    const envelope = sourceObject(parseTeamJSON(accepted.rawBody));
    const parsed = validateTeamContext(accepted.rawBody, envelope.project_id === "" ? "adopt" : "submit");
    const receipt = accepted.receipt;
    [receipt.project_id, receipt.context_receipt_id, receipt.snapshot_id].forEach(teamIdentifier); teamDigest(receipt.digest);
    if (envelope.client_instance_id !== identity.clientInstanceId || envelope.workspace_id !== identity.workspaceId || envelope.workspace_epoch !== identity.workspaceEpoch
      || envelope.session_id !== identity.threadId || envelope.client_turn_id !== identity.clientTurnId || envelope.team_id !== identity.teamId || envelope.branch_id !== "native"
      || envelope.project_key !== this.registration.projectKey || envelope.project_id !== "" && envelope.project_id !== receipt.project_id
      || receipt.workspace_epoch !== identity.workspaceEpoch || receipt.snapshot_id !== receipt.context_receipt_id
      || !Number.isSafeInteger(receipt.context_revision) || receipt.context_revision < 1
      || !Number.isSafeInteger(receipt.history_bytes) || receipt.history_bytes < 0 || receipt.history_bytes > TEAM_HISTORY_BYTE_BUDGET
      || historyRaw !== undefined && parsed.originalHistoryJson !== historyRaw) throw sourceError("context_mismatch");
    const original = this.acceptedContext(String(envelope.idempotency_key));
    if (!original || original.rawBody !== accepted.rawBody || canonicalJSON(original.receipt) !== canonicalJSON(receipt)) throw sourceError("context_mismatch");
    // The authenticated receipt describes Go's stored envelope (adoption fills
    // project_id/default objectives; RawMessage escaping can change bytes).
    // Bind our original request/history to their own durable queue proofs;
    // never substitute the server snapshot digest/size for those local proofs.
    const queued = this.db.prepare("SELECT request_digest,original_history,context_binding FROM team_context_submissions WHERE idempotency_key=? AND state='accepted'").get(String(envelope.idempotency_key));
    const binding = teamBytesDigest(JSON.stringify([identity.clientInstanceId, identity.teamId, identity.threadId, "native"]));
    if (!queued || queued.request_digest !== parsed.digest || queued.original_history !== parsed.originalHistoryJson
      || queued.context_binding !== binding) throw sourceError("context_mismatch");
  }
  /** Validate only frozen evidence on reopen. The current HANDOFF can belong
   * to a later successful run; reading an old source never reuses that file. */
  private validatePublicRunSourceCompletion(source: TeamCompletedPublicRunSource): void {
    const { identity } = source, run = sourceObject(parseTeamJSON(source.completedRunRaw));
    validateSourceHistory(source.roleHistoryRaw); validateSourceHistory(source.nativeProjectionRaw);
    if (run.id !== source.runId || run.project_id !== source.projectId || run.session_id !== identity.threadId || run.state !== "completed"
      || !Number.isSafeInteger(run.version) || Number(run.version) < 1 || !Array.isArray(run.tasks) || !Array.isArray(run.handoffs) || run.handoffs.length
      || run.parent_run_id || run.workstream_id || run.workstream_kind) throw sourceError("run_unconfirmed");
    // Older projections omit these; identity is still tied to the accepted
    // authenticated context. Supplied values must never contradict it.
    for (const [key, expected] of Object.entries({ client_instance_id: identity.clientInstanceId, workspace_id: identity.workspaceId, workspace_epoch: identity.workspaceEpoch, team_id: identity.teamId })) {
      if (run[key] != null && String(run[key]) !== expected) throw sourceError("identity_conflict");
    }
    const accepted = source.acceptedContext;
    this.validatePublicSourceContext(identity, accepted, source.roleHistoryRaw);
    if (run.input_snapshot_id !== accepted.receipt.context_receipt_id || accepted.receipt.project_id !== source.projectId) throw sourceError("context_mismatch");
    const envelope = sourceObject(parseTeamJSON(accepted.rawBody)), handoffEnvelope = sourceObject(envelope.handoff);
    const handoff = sourceObject(parseTeamJSON(source.resultHandoffRaw)), outcome = sourceObject(handoff.project_outcome);
    const parsedHandoff = validateTeamHandoff(source.resultHandoffRaw);
    if (handoffEnvelope.content !== source.resultHandoffRaw || handoffEnvelope.file_digest !== parsedHandoff.fileDigest
      || outcome.state !== "accepted" || outcome.run_id !== source.runId || !parsedHandoff.lastCommitId) throw sourceError("result_unconfirmed");
    const projection = parseTeamJSON(source.nativeProjectionRaw) as unknown[];
    if (projection.length !== 1) throw sourceError("projection_invalid");
    const expected = { id: "msg_team_" + identity.clientTurnId, type: "message", role: "assistant", status: "completed",
      content: [{ type: "output_text", text: JSON.stringify(outcome), annotations: [] }] };
    if (canonicalJSON(projection[0]) !== canonicalJSON(expected)) throw sourceError("projection_invalid");
  }

  beginModeTransition(input: Omit<ModeTransitionIntent, "ownerScope" | "workspaceEpoch" | "state" | "observedDigest" | "remoteIntentId">): ModeTransitionIntent {
    const transitionId = teamIdentifier(input.transitionId), sessionId = teamIdentifier(input.sessionId), threadId = teamIdentifier(input.threadId), teamId = teamIdentifier(input.teamId);
    if (input.fromMode === input.toMode || !["direct", "team"].includes(input.fromMode) || !["direct", "team"].includes(input.toMode)) throw new TeamContextError("team_mode_transition_invalid", "mode transition must change between direct and team", 409);
    teamDigest(input.baselineDigest); teamDigest(input.historyDigest);
    return sqliteTransaction(this.db, () => {
      const existing = this.modeTransition(transitionId);
      if (existing) {
        const same = existing.ownerScope === this.registration.accountScope && existing.sessionId === sessionId && existing.threadId === threadId
          && existing.teamId === teamId && existing.workspaceEpoch === this.registration.workspaceEpoch && existing.fromMode === input.fromMode
          && existing.toMode === input.toMode && existing.baselineDigest === input.baselineDigest && existing.historyDigest === input.historyDigest;
        if (!same) throw new TeamContextError("team_idempotency_conflict", "mode transition identity was reused", 409);
        return existing;
      }
      this.db.prepare("INSERT INTO team_mode_transition_intents VALUES(?,?,?,?,?,?,?,?,?,?,?,NULL,NULL)").run(transitionId, this.registration.accountScope, sessionId, threadId, teamId, this.registration.workspaceEpoch, input.fromMode, input.toMode, input.baselineDigest, input.historyDigest, "prepared");
      return this.modeTransition(transitionId)!;
    });
  }
  modeTransition(transitionId: string): ModeTransitionIntent | undefined {
    const row = this.db.prepare("SELECT * FROM team_mode_transition_intents WHERE transition_id=?").get(teamIdentifier(transitionId));
    if (!row) return undefined;
    if (row.owner_scope !== this.registration.accountScope || row.workspace_epoch !== this.registration.workspaceEpoch) throw new TeamContextError("team_identity_conflict", "mode transition belongs to another workspace", 409);
    return { transitionId: String(row.transition_id), ownerScope: String(row.owner_scope), sessionId: String(row.session_id), threadId: String(row.thread_id), teamId: String(row.team_id), workspaceEpoch: String(row.workspace_epoch), fromMode: row.from_mode as TeamMode, toMode: row.to_mode as TeamMode, baselineDigest: String(row.baseline_digest), historyDigest: String(row.history_digest), state: row.state as DurableIntentState, observedDigest: row.observed_digest == null ? null : String(row.observed_digest), remoteIntentId: row.remote_intent_id == null ? null : String(row.remote_intent_id) };
  }
  /** Persist the server bridge identity before any acknowledgement can be sent. */
  attachModeTransitionRemote(transitionId: string, remoteIntentId: string): ModeTransitionIntent {
    teamIdentifier(transitionId); teamIdentifier(remoteIntentId);
    return sqliteTransaction(this.db, () => {
      const current = this.modeTransition(transitionId);
      if (!current) throw new TeamContextError("team_intent_not_found", "mode transition was not found", 404);
      if (current.remoteIntentId !== null && current.remoteIntentId !== remoteIntentId) throw new TeamContextError("team_idempotency_conflict", "remote mode transition identity changed", 409);
      if (current.remoteIntentId === null) this.db.prepare("UPDATE team_mode_transition_intents SET remote_intent_id=? WHERE transition_id=?").run(remoteIntentId, current.transitionId);
      return this.modeTransition(current.transitionId)!;
    });
  }
  recordModeTransition(transitionId: string, state: DurableIntentState, observedDigest?: string | null): ModeTransitionIntent {
    if (!["prepared", "frozen", "committed", "conflict", "unknown"].includes(state)) throw new TeamContextError("team_mode_transition_invalid", "invalid mode transition state", 409);
    if (observedDigest != null) teamDigest(observedDigest);
    return sqliteTransaction(this.db, () => {
      const current = this.modeTransition(transitionId); if (!current) throw new TeamContextError("team_intent_not_found", "mode transition was not found", 404);
      const nextObserved = observedDigest === undefined ? current.observedDigest : observedDigest;
      if ((current.state === "committed" || current.state === "conflict") && (state !== current.state || current.observedDigest !== nextObserved)) throw new TeamContextError("team_transition_terminal", "terminal mode transition cannot be rewritten", 409);
      if (current.state === "unknown" && state === "prepared") throw new TeamContextError("team_transition_unknown", "unknown transition cannot be replayed", 409);
      this.db.prepare("UPDATE team_mode_transition_intents SET state=?,observed_digest=? WHERE transition_id=?").run(state, nextObserved, current.transitionId);
      return this.modeTransition(current.transitionId)!;
    });
  }
  reconcileModeTransition(transitionId: string, observation: { applied: boolean; observedDigest?: string | null }): ModeTransitionIntent {
    return this.recordModeTransition(transitionId, observation.applied ? "committed" : "unknown", observation.observedDigest ?? null);
  }

  beginHistoryImport(input: Omit<HistoryImportIntent, "ownerScope" | "workspaceEpoch" | "state" | "observedDigest" | "remoteImportId" | "snapshotRequestDigest" | "serverCacheConfirmed"> & { requestDigest?: string }): HistoryImportIntent {
    const importId = teamIdentifier(input.importId), sessionId = teamIdentifier(input.sessionId), sourceThreadId = teamIdentifier(input.sourceThreadId), targetThreadId = teamIdentifier(input.targetThreadId);
    teamDigest(input.sourceHistoryDigest); teamDigest(input.targetBaselineDigest);
    if (input.requestDigest !== undefined) teamDigest(input.requestDigest);
    return sqliteTransaction(this.db, () => {
      const existing = this.historyImport(importId);
      if (existing) {
        const same = existing.ownerScope === this.registration.accountScope && existing.sessionId === sessionId && existing.sourceThreadId === sourceThreadId && existing.targetThreadId === targetThreadId && existing.workspaceEpoch === this.registration.workspaceEpoch && existing.sourceHistoryDigest === input.sourceHistoryDigest && existing.targetBaselineDigest === input.targetBaselineDigest;
        if (!same) throw new TeamContextError("team_idempotency_conflict", "history import identity was reused", 409);
        if (input.requestDigest !== undefined && existing.snapshotRequestDigest !== null && existing.snapshotRequestDigest !== input.requestDigest) throw new TeamContextError("team_idempotency_conflict", "snapshot request identity was reused", 409);
        if (input.requestDigest !== undefined && existing.snapshotRequestDigest === null) this.db.prepare("UPDATE team_history_import_intents SET snapshot_request_digest=? WHERE import_id=?").run(input.requestDigest, importId);
        return this.historyImport(importId)!;
      }
      this.db.prepare("INSERT INTO team_history_import_intents(import_id,owner_scope,session_id,source_thread_id,target_thread_id,workspace_epoch,source_history_digest,target_baseline_digest,state,snapshot_request_digest) VALUES(?,?,?,?,?,?,?,?,?,?)").run(importId, this.registration.accountScope, sessionId, sourceThreadId, targetThreadId, this.registration.workspaceEpoch, input.sourceHistoryDigest, input.targetBaselineDigest, "prepared", input.requestDigest ?? null);
      return this.historyImport(importId)!;
    });
  }
  historyImport(importId: string): HistoryImportIntent | undefined {
    const row = this.db.prepare("SELECT * FROM team_history_import_intents WHERE import_id=?").get(teamIdentifier(importId));
    if (!row) return undefined;
    if (row.owner_scope !== this.registration.accountScope || row.workspace_epoch !== this.registration.workspaceEpoch) throw new TeamContextError("team_identity_conflict", "history import belongs to another workspace", 409);
    return { importId: String(row.import_id), ownerScope: String(row.owner_scope), sessionId: String(row.session_id), sourceThreadId: String(row.source_thread_id), targetThreadId: String(row.target_thread_id), workspaceEpoch: String(row.workspace_epoch), sourceHistoryDigest: String(row.source_history_digest), targetBaselineDigest: String(row.target_baseline_digest), state: row.state as DurableIntentState, observedDigest: row.observed_digest == null ? null : String(row.observed_digest), remoteImportId: row.remote_import_id == null ? null : String(row.remote_import_id), snapshotRequestDigest: row.snapshot_request_digest == null ? null : String(row.snapshot_request_digest), serverCacheConfirmed: row.server_cache_confirmed === 1 };
  }
  /** Claim at most one upload before network I/O. Unknown/frozen legacy attempts
   * must be inspected; a crash cannot make them eligible for another upload. */
  claimHistorySnapshotUpload(importId: string, requestDigest: string): { claimed: boolean; local: HistoryImportIntent } {
    teamDigest(requestDigest);
    return sqliteTransaction(this.db, () => {
      const current = this.historyImport(importId);
      if (!current) throw new TeamContextError("team_intent_not_found", "history import was not found", 404);
      if (current.snapshotRequestDigest !== null && current.snapshotRequestDigest !== requestDigest) throw new TeamContextError("team_idempotency_conflict", "snapshot request identity was reused", 409);
      const claimed = current.state === "prepared";
      const state = current.state === "prepared" || current.state === "frozen" ? "unknown" : current.state;
      this.db.prepare("UPDATE team_history_import_intents SET snapshot_request_digest=?,state=? WHERE import_id=?").run(requestDigest, state, current.importId);
      return { claimed, local: this.historyImport(importId)! };
    });
  }
  /** Server cache evidence never proves that a native thread imported items. */
  confirmHistorySnapshotCache(importId: string, requestDigest: string, remoteImportId: string): HistoryImportIntent {
    teamDigest(requestDigest);
    teamIdentifier(remoteImportId);
    return sqliteTransaction(this.db, () => {
      const current = this.historyImport(importId);
      if (!current || current.snapshotRequestDigest !== requestDigest) throw new TeamContextError("team_history_receipt_mismatch", "cache receipt does not match the attempted upload", 409);
      if (remoteImportId !== importId || current.remoteImportId !== null && current.remoteImportId !== remoteImportId) throw new TeamContextError("team_history_receipt_mismatch", "remote history import identity changed", 409);
      this.db.prepare("UPDATE team_history_import_intents SET remote_import_id=?,server_cache_confirmed=1 WHERE import_id=?").run(remoteImportId, importId);
      return this.historyImport(importId)!;
    });
  }
  /** Persist the acknowledged import identity without marking native completion. */
  attachHistoryImportRemote(importId: string, remoteImportId: string): HistoryImportIntent {
    teamIdentifier(importId); teamIdentifier(remoteImportId);
    return sqliteTransaction(this.db, () => {
      const current = this.historyImport(importId);
      if (!current) throw new TeamContextError("team_intent_not_found", "history import was not found", 404);
      if (remoteImportId !== current.importId || current.remoteImportId !== null && current.remoteImportId !== remoteImportId) throw new TeamContextError("team_idempotency_conflict", "remote history import identity changed", 409);
      if (current.remoteImportId === null) this.db.prepare("UPDATE team_history_import_intents SET remote_import_id=?,server_cache_confirmed=1 WHERE import_id=?").run(remoteImportId, current.importId);
      return this.historyImport(current.importId)!;
    });
  }
  recordHistoryImport(importId: string, state: DurableIntentState, observedDigest?: string | null): HistoryImportIntent {
    if (!["prepared", "frozen", "committed", "conflict", "unknown"].includes(state)) throw new TeamContextError("team_history_import_invalid", "invalid history import state", 409);
    if (observedDigest != null) teamDigest(observedDigest);
    return sqliteTransaction(this.db, () => {
      const current = this.historyImport(importId); if (!current) throw new TeamContextError("team_intent_not_found", "history import was not found", 404);
      const nextObserved = observedDigest === undefined ? current.observedDigest : observedDigest;
      if ((current.state === "committed" || current.state === "conflict") && (state !== current.state || current.observedDigest !== nextObserved)) throw new TeamContextError("team_import_terminal", "terminal history import cannot be rewritten", 409);
      if (current.state === "unknown" && state === "prepared") throw new TeamContextError("team_import_unknown", "unknown history import cannot be replayed", 409);
      this.db.prepare("UPDATE team_history_import_intents SET state=?,observed_digest=? WHERE import_id=?").run(state, nextObserved, current.importId);
      return this.historyImport(current.importId)!;
    });
  }
  reconcileHistoryImport(importId: string, observation: { applied: boolean; observedDigest?: string | null }): HistoryImportIntent {
    return this.recordHistoryImport(importId, observation.applied ? "committed" : "unknown", observation.observedDigest ?? null);
  }

  /** Native completion is a separate, explicit local observation; a server
   * cache receipt alone cannot move an import to this state. */
  recordNativeHistoryApplied(importId: string, observedDigest: string): HistoryImportIntent {
    teamDigest(observedDigest);
    const current = this.historyImport(importId);
    if (!current || !current.serverCacheConfirmed) throw new TeamContextError("team_history_native_unconfirmed", "native history completion lacks a cached server snapshot", 409);
    return this.recordHistoryImport(importId, "committed", observedDigest);
  }

  /** Claim before calling the non-idempotent native inject RPC. A lost ACK or
   * process exit leaves this durable row: subsequent attempts only read back. */
  claimNativeHistoryApply(importId: string, requestDigest: string): boolean {
    teamIdentifier(importId); teamDigest(requestDigest);
    return sqliteTransaction(this.db, () => {
      const current = this.historyImport(importId);
      if (!current?.serverCacheConfirmed || current.state === "conflict") throw new TeamContextError("team_history_native_unconfirmed", "native apply requires a verified cache receipt", 409);
      const existing = this.db.prepare("SELECT request_digest FROM team_native_history_apply_claims WHERE import_id=?").get(importId);
      if (existing && existing.request_digest !== requestDigest) throw new TeamContextError("team_idempotency_conflict", "native history apply identity changed", 409);
      if (existing || current.state === "committed") return false;
      this.db.prepare("INSERT INTO team_native_history_apply_claims VALUES(?,?)").run(importId, requestDigest);
      return true;
    });
  }

  /** Frozen at the first context submission, not at side intake. The factory is
   * never called again for a replay, including after SQLite reopen. */
  freezePublicTurnHistory(clientTurnId: string, threadId: string, beforeClientTurnId: string | undefined,
    create: () => FrozenTeamTurnHistory): FrozenTeamTurnHistory {
    [clientTurnId, threadId].forEach(teamIdentifier);
    if (beforeClientTurnId !== undefined && beforeClientTurnId !== clientTurnId) throw new Error("team_side_history_identity_invalid");
    return sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT * FROM team_public_turn_context_history WHERE client_turn_id=?").get(clientTurnId);
      if (row && (row.thread_id !== threadId || row.before_client_turn_id !== (beforeClientTurnId ?? ""))) throw new Error("team_side_history_identity_invalid");
      // A submission predating this table has already frozen its model input.
      // Migrate those exact history bytes rather than sampling new side data.
      const legacy = row ? undefined : this.db.prepare("SELECT original_history FROM team_context_submissions WHERE json_extract(raw_body,'$.client_turn_id')=? AND json_extract(raw_body,'$.session_id')=? ORDER BY rowid LIMIT 1").get(clientTurnId, threadId);
      const value = row ? parseTeamJSON(String(row.history_json)) as unknown as FrozenTeamTurnHistory
        : legacy ? { ...freezeTeamTurnHistory(String(legacy.original_history), committedTeamSideHistory(this.registration.accountScope, threadId, 0, [], beforeClientTurnId)), legacyContext: true as const }
        : create();
      validateCommittedTeamSideHistory(value.side, this.registration.accountScope, threadId, beforeClientTurnId);
      teamDigest(value.sourceDigest);
      if (typeof value.historyRaw !== "string" || value.historyDigest !== teamBytesDigest(value.historyRaw)
        || Buffer.byteLength(value.historyRaw) > TEAM_HISTORY_BYTE_BUDGET || !Array.isArray(parseTeamJSON(value.historyRaw))) throw new Error("team_side_history_corrupt");
      if (freezeTeamTurnHistory(value.historyRaw, value.side).historyRaw !== value.historyRaw) throw new Error("team_side_history_corrupt");
      if (!row) this.db.prepare("INSERT INTO team_public_turn_context_history VALUES(?,?,?,?)")
        .run(clientTurnId, threadId, beforeClientTurnId ?? "", JSON.stringify(value));
      return value;
    });
  }

  rememberPublicSideTurn(clientTurnId: string, inputRaw: string, sourceContextRaw: string, historyRaw: string): { inputRaw: string; sourceContextRaw: string; historyRaw: string } {
    teamIdentifier(clientTurnId);
    if (Buffer.byteLength(inputRaw) > TEAM_HISTORY_BYTE_BUDGET || !Array.isArray(parseTeamJSON(inputRaw)) || canonicalJSON(parseTeamJSON(inputRaw)) !== inputRaw) throw new Error("team_side_turn_invalid");
    const requestDigest = teamBytesDigest(inputRaw);
    return sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT * FROM team_public_side_turns WHERE client_turn_id=?").get(clientTurnId);
      if (row) {
        if (row.request_digest !== requestDigest || row.input_raw !== "" && row.input_raw !== inputRaw) throw new TeamContextError("team_idempotency_conflict", "side message identity has different input", 409);
        // Older journals kept only the digest. Only its matching trusted retry
        // may fill the missing body; the original source snapshot is retained.
        if (row.input_raw === "") this.db.prepare("UPDATE team_public_side_turns SET input_raw=? WHERE client_turn_id=?").run(inputRaw, clientTurnId);
        return { inputRaw, sourceContextRaw: String(row.source_context_raw), historyRaw: String(row.history_raw) };
      }
      this.db.prepare("INSERT INTO team_public_side_turns(client_turn_id,request_digest,source_context_raw,history_raw,input_raw) VALUES(?,?,?,?,?)").run(clientTurnId, requestDigest, sourceContextRaw, historyRaw, inputRaw);
      return { inputRaw, sourceContextRaw, historyRaw };
    });
  }
  publicSideTurn(clientTurnId: string): { inputRaw: string; sourceContextRaw: string; historyRaw: string } | undefined {
    const row = this.db.prepare("SELECT * FROM team_public_side_turns WHERE client_turn_id=?").get(teamIdentifier(clientTurnId));
    if (!row || row.input_raw === "") return undefined;
    if (teamBytesDigest(String(row.input_raw)) !== row.request_digest) throw new Error("team_side_message_corrupt");
    return { inputRaw: String(row.input_raw), sourceContextRaw: String(row.source_context_raw), historyRaw: String(row.history_raw) };
  }

  registerOwnedThread(threadId: string, rolloutPath: string, historyRaw: string): void {
    teamIdentifier(threadId);
    this.db.prepare("INSERT INTO team_role_threads VALUES(?,?,?)").run(threadId, rolloutPath, historyRaw);
  }
  ownedThread(threadId: string): { path: string; historyRaw: string } | undefined {
    const row = this.db.prepare("SELECT rollout_path,history_raw FROM team_role_threads WHERE thread_id=?").get(teamIdentifier(threadId));
    return row ? { path: String(row.rollout_path), historyRaw: String(row.history_raw) } : undefined;
  }
  appendOwnedHistory(threadId: string, rawItem: string): void {
    sqliteTransaction(this.db, () => {
      const thread = this.ownedThread(threadId);
      if (!thread) throw new TeamContextError("team_thread_not_owned", "thread is absent from this account workspace journal", 409);
      const current = thread.historyRaw.trimEnd();
      const next = current.slice(0, -1) + (current.trim() === "[]" ? "" : ",") + rawItem + "]";
      this.db.prepare("UPDATE team_role_threads SET history_raw=? WHERE thread_id=?").run(next, threadId);
    });
  }
  appendOwnedTurnHistory(threadId: string, turnId: string, rawItems: readonly string[]): void {
    teamIdentifier(turnId);
    sqliteTransaction(this.db, () => {
      const existing = this.db.prepare("SELECT item_index,raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index").all(threadId, turnId);
      if (existing.length > rawItems.length || existing.some((row, index) => row.item_index !== index || row.raw_item !== rawItems[index])) {
        throw new TeamContextError("team_history_conflict", "owned rollout prefix changed", 409);
      }
      for (let index = existing.length; index < rawItems.length; index++) {
        const thread = this.ownedThread(threadId);
        if (!thread) throw new TeamContextError("team_thread_not_owned", "thread is not in this account journal", 409);
        const current = thread.historyRaw.trimEnd();
        const next = current.slice(0, -1) + (current.trim() === "[]" ? "" : ",") + rawItems[index] + "]";
        this.db.prepare("UPDATE team_role_threads SET history_raw=? WHERE thread_id=?").run(next, threadId);
        this.db.prepare("INSERT INTO team_owned_history_items VALUES(?,?,?,?)").run(threadId, turnId, index, rawItems[index]);
      }
    });
  }
  ownedTurnHistory(threadId: string, turnId: string): string {
    teamIdentifier(threadId); teamIdentifier(turnId);
    if (!this.ownedThread(threadId)) throw Error("team_thread_not_owned");
    return "[" + this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index")
      .all(threadId, turnId).map(row => String(row.raw_item)).join(",") + "]";
  }

  prepareHandoff(commitId: string, baseRaw: string, candidateRaw: string): HandoffIntent {
    teamIdentifier(commitId);
    const base = validateTeamHandoff(baseRaw), candidate = validateTeamHandoff(candidateRaw);
    if (candidate.epoch !== base.epoch || candidate.revision !== base.revision + 1 || candidate.lastCommitId !== commitId
      || base.projectKey !== this.registration.projectKey || candidate.projectKey !== this.registration.projectKey
      || candidate.parentDigest !== base.payloadDigest) {
      throw new TeamContextError("team_handoff_invalid", "candidate must bind its commit, epoch and next revision");
    }
    return sqliteTransaction(this.db, () => {
      const existing = this.handoffIntent(commitId);
      if (existing) {
        if (existing.baseRaw !== baseRaw || existing.candidateRaw !== candidateRaw) throw new TeamContextError("team_idempotency_conflict", "handoff commit was reused with different bytes", 409);
        return existing;
      }
      this.db.prepare("INSERT INTO team_handoff_intents VALUES(?,?,?,?,?,'prepared',NULL)")
        .run(commitId, baseRaw, candidateRaw, base.fileDigest, candidate.fileDigest);
      return this.handoffIntent(commitId)!;
    });
  }

  handoffIntent(commitId: string): HandoffIntent | undefined {
    const row = this.db.prepare("SELECT * FROM team_handoff_intents WHERE commit_id=?").get(commitId);
    return row ? { commitId: String(row.commit_id), baseRaw: String(row.base_raw), candidateRaw: String(row.candidate_raw),
      baseFileDigest: String(row.base_digest), candidateFileDigest: String(row.candidate_digest),
      state: row.state as HandoffCommitState, observedDigest: row.observed_digest === null ? null : String(row.observed_digest) } : undefined;
  }

  applyHandoff(commitId: string, assertWriteOwnership: () => void): HandoffCommitState {
    const intent = this.requireIntent(commitId);
    if (intent.state !== "prepared") return intent.state;
    if (!this.handoffFile.externalWriterCASVerified) throw new TeamContextError("team_file_cas_unavailable", "external writer CAS is not verified", 409);
    assertWriteOwnership();
    const current = this.handoffFile.read();
    if (current === null || teamBytesDigest(current) !== intent.baseFileDigest) return this.recordHandoffState(intent, "conflict", current);
    // A synchronous read/hash can exhaust the caller's remaining deadline.
    assertWriteOwnership();
    // A durable intent already exists before entering the platform-owned CAS.
    const result = this.handoffFile.compareAndReplace({ commitId, expectedRaw: intent.baseRaw, candidateRaw: intent.candidateRaw });
    if (result !== "applied") return this.recordHandoffState(intent, result, this.handoffFile.read());
    return this.recoverHandoff(commitId);
  }

  recoverHandoff(commitId: string): HandoffCommitState {
    const intent = this.requireIntent(commitId);
    if (intent.state === "committed" || intent.state === "conflict") return intent.state;
    const current = this.handoffFile.read();
    const evidence = this.handoffFile.inspectCommit(commitId);
    if (evidence === "durably_applied" && current === intent.candidateRaw
      && validateTeamHandoff(current).lastCommitId === commitId) return this.recordHandoffState(intent, "committed", current);
    if (evidence === "not_started" && current === intent.baseRaw && intent.state === "prepared") return "prepared";
    // Never restore a backup or reapply a pending candidate after a crash.
    return this.recordHandoffState(intent, "unknown", current);
  }

  private recordHandoffState(intent: HandoffIntent, state: HandoffCommitState, current: string | null): HandoffCommitState {
    return sqliteTransaction(this.db, () => {
      const latest = this.requireIntent(intent.commitId);
      if (latest.state === "committed") return "committed";
      this.db.prepare("UPDATE team_handoff_intents SET state=?,observed_digest=? WHERE commit_id=?")
        .run(state, current === null ? null : teamBytesDigest(current), intent.commitId);
      if (state === "committed") {
        const identity = validateTeamHandoff(intent.candidateRaw);
        this.db.prepare("INSERT OR IGNORE INTO team_outbox VALUES(?,'handoff_committed',?,'pending')").run(intent.commitId,
          JSON.stringify({ commit_id: intent.commitId, workspace_id: this.registration.workspaceId,
            workspace_epoch: this.registration.workspaceEpoch, committed_state_epoch: identity.epoch,
            committed_revision: identity.revision, committed_payload_digest: identity.payloadDigest, committed_file_digest: identity.fileDigest }));
      }
      return state;
    });
  }
  private requireIntent(commitId: string): HandoffIntent {
    const intent = this.handoffIntent(teamIdentifier(commitId));
    if (!intent) throw new TeamContextError("team_handoff_not_found", "handoff intent was not found", 404);
    return intent;
  }

  pendingOutbox(): Array<{ eventId: string; kind: string; payload: string }> {
    return this.db.prepare("SELECT event_id,kind,payload FROM team_outbox WHERE status='pending' ORDER BY rowid").all()
      .map((row) => ({ eventId: String(row.event_id), kind: String(row.kind), payload: String(row.payload) }));
  }
  operationResultOutboxForGrant(runId: string, grantId: string): Array<{ eventId: string; payload: string; remoteId: string;
    inputRaw: string; inputDigest: string; localState: string; resultRaw: string }> {
    teamIdentifier(runId); teamIdentifier(grantId);
    return this.db.prepare(`SELECT q.event_id,q.payload,a.remote_id,o.input_json,o.input_digest,o.state,o.result_json
      FROM team_outbox q JOIN team_operations o ON o.operation_id=q.event_id
      LEFT JOIN team_operation_admissions a ON a.operation_key=o.operation_id
      WHERE q.kind='tool_result' AND q.status='pending' AND o.execution_id=? AND json_extract(o.input_json,'$.grantId')=?
      ORDER BY q.rowid`).all(runId, grantId).map(row => ({ eventId: String(row.event_id), payload: String(row.payload),
        remoteId: String(row.remote_id ?? ""), inputRaw: String(row.input_json), inputDigest: String(row.input_digest),
        localState: String(row.state), resultRaw: String(row.result_json ?? "") }));
  }
  operationResultInput(eventId: string): { operation: TeamToolOperation; remoteId: string } {
    const row = this.db.prepare(`SELECT o.input_json,o.input_digest,a.remote_id FROM team_operations o
      JOIN team_operation_admissions a ON a.operation_key=o.operation_id WHERE o.operation_id=?`).get(eventId);
    if (!row || typeof row.input_json !== "string" || teamBytesDigest(row.input_json) !== row.input_digest
      || typeof row.remote_id !== "string" || !/^[a-f0-9]{32}$/.test(row.remote_id)) throw Error("team_operation_result_changed");
    const operation = parseTeamJSON(row.input_json) as unknown as TeamToolOperation;
    if (operation.operationId !== eventId || operation.ownerScope !== this.registration.accountScope
      || operation.workspaceEpoch !== this.registration.workspaceEpoch) throw Error("team_operation_result_changed");
    return { operation, remoteId: row.remote_id };
  }
  acknowledgeOperationResult(eventId: string, payload: string, receipt?: TeamToolResultReceipt): void {
    sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT kind,payload FROM team_outbox WHERE event_id=?").get(teamIdentifier(eventId));
      if (!row || row.kind !== "tool_result" || row.payload !== payload) throw new Error("team_operation_result_changed");
      const saved = this.db.prepare("SELECT operation_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(eventId);
      if (!saved || saved.operation_receipt_json !== null && saved.operation_receipt_json !== canonicalJSON(receipt ?? null)) throw Error("team_operation_receipt_invalid");
      if (receipt) this.db.prepare("UPDATE team_operation_admissions SET operation_receipt_json=? WHERE operation_key=?").run(canonicalJSON(receipt), eventId);
      this.acknowledgeOutbox(eventId);
    });
  }
  acknowledgeOutbox(eventId: string): void {
    this.db.prepare("UPDATE team_outbox SET status='acked' WHERE event_id=?").run(teamIdentifier(eventId));
  }

  /** Read a completed result only after its exact payload was acknowledged.
   * This does not execute a tool, renew a grant or manufacture a receipt. */
  acknowledgedToolReply(operationKey: string): { result: OwnedTeamToolResult; receipt: TeamToolResultReceipt } {
    const { operation, remoteId } = this.operationResultInput(operationKey);
    const row = this.db.prepare(`SELECT o.state,o.result_json,q.kind,q.status,q.payload,a.operation_receipt_json
      FROM team_operations o JOIN team_outbox q ON q.event_id=o.operation_id
      JOIN team_operation_admissions a ON a.operation_key=o.operation_id WHERE o.operation_id=?`).get(operationKey);
    if (!row || row.state !== "completed" || row.kind !== "tool_result" || row.status !== "acked"
      || typeof row.result_json !== "string" || typeof row.payload !== "string" || typeof row.operation_receipt_json !== "string") throw Error("team_operation_receipt_invalid");
    const saved = parseTeamJSON(row.operation_receipt_json) as any, result = parseTeamJSON(row.result_json) as unknown as OwnedTeamToolResult;
    const payload = parseTeamJSON(row.payload) as any;
    if (canonicalJSON(payload.result) !== canonicalJSON(teamOwnedToolResultPayload(result))) throw Error("team_operation_result_changed");
    const receipt = readTeamToolResultReceipt(JSON.stringify({ success: true, operation_receipt: saved }), {
      operation_id: remoteId, operation_key: operationKey, run_id: operation.executionId, task_id: saved.task_id,
      grant_id: operation.grantId, client_instance_id: payload.client_instance_id, tool_name: operation.tool,
    }, row.payload);
    if (!receipt) throw Error("team_operation_receipt_invalid");
    return { result, receipt };
  }

  recordOperationAdmission(operationKey: string, remoteId: string): void {
    teamIdentifier(operationKey); teamIdentifier(remoteId);
    sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT remote_id FROM team_operation_admissions WHERE operation_key=?").get(operationKey);
      if (row && row.remote_id !== remoteId) throw new TeamContextError("team_operation_conflict", "remote operation identity changed", 409);
      this.db.prepare("INSERT OR IGNORE INTO team_operation_admissions(operation_key,remote_id) VALUES(?,?)").run(operationKey, remoteId);
    });
  }

  /** Persist the authenticated response before a future self handler may open
   * files. This only stores evidence; it does not authorize or start execution. */
  recordImageSelfAdmission(context: TeamImageSelfAdmissionContext, responseRaw: string): TeamImageSelfFrozenAdmission {
    const admission = parseTeamImageSelfAdmission(responseRaw, context);
    this.persistImageSelfAdmission(context, admission);
    return admission;
  }
  recordImageSelfAdmissionObservation(context: TeamImageSelfAdmissionContext, responseRaw: string): TeamImageSelfAdmissionObservation {
    const observation = parseTeamImageSelfAdmissionObservation(responseRaw, context);
    this.persistImageSelfAdmission(context, observation);
    return observation;
  }
  private persistImageSelfAdmission(context: TeamImageSelfAdmissionContext, admission: TeamImageSelfFrozenAdmission): void {
    sqliteTransaction(this.db, () => {
      const operation = this.assertImageSelfOperation(context);
      const existing = this.imageSelfAdmission(context);
      if (existing) {
        if (existing.operationId !== admission.operationId || existing.bindingJSON !== admission.bindingJSON || existing.bindingSHA256 !== admission.bindingSHA256) imageSelfConflict();
        return existing;
      }
      // A recovered binding is evidence only. It does not clear self_started or
      // restore a terminal/uncertain operation to an executable state.
      if (!["prepared", "completed", "failed", "unknown"].includes(operation.state as string)) imageSelfConflict();
      const prior = this.db.prepare("SELECT remote_id,self_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(context.operationKey);
      if (prior && (prior.remote_id !== admission.operationId || prior.self_receipt_json !== null)) imageSelfConflict();
      this.db.prepare("INSERT OR IGNORE INTO team_operation_admissions(operation_key,remote_id) VALUES(?,?)").run(context.operationKey, admission.operationId);
      this.db.prepare("UPDATE team_operation_admissions SET self_binding_json=?,self_binding_sha256=? WHERE operation_key=?")
        .run(admission.bindingJSON, admission.bindingSHA256, context.operationKey);
    });
  }

  imageSelfOperation(context: TeamImageSelfAdmissionContext): { state: string; started: boolean | null; operation: TeamToolOperation; resultRaw: string | null } | undefined {
    validateTeamImageSelfContext(context);
    const found = this.db.prepare("SELECT 1 FROM team_operations WHERE operation_id=?").get(context.operationKey); if (!found) return undefined;
    const row = this.assertImageSelfOperation(context);
    if (row.self_started !== null && row.self_started !== 0 && row.self_started !== 1) imageSelfConflict();
    return { state: row.state as string, started: row.self_started === null ? null : row.self_started === 1,
      operation: parseTeamJSON(row.input_json as string) as unknown as TeamToolOperation, resultRaw: row.result_json as string | null };
  }

  imageSelfRequest(operationKey: string): { args: unknown } | undefined {
    const row = this.db.prepare("SELECT input_json,input_digest FROM team_operations WHERE operation_id=?").get(operationKey);
    if (!row) return undefined;
    if (typeof row.input_json !== "string" || teamBytesDigest(row.input_json) !== row.input_digest) imageSelfConflict();
    const operation = parseTeamJSON(row.input_json) as unknown as TeamToolOperation;
    if (operation.tool !== "verify_image_assets" || (operation.args as any)?.mode !== "self") return undefined;
    if (operation.operationId !== operationKey || operation.ownerScope !== this.registration.accountScope || operation.workspaceEpoch !== this.registration.workspaceEpoch) imageSelfConflict();
    return { args: parseTeamImageSelfArgs(operation.args) };
  }

  imageSelfOperationKeysForGrant(runId: string, grantId: string): string[] {
    return this.db.prepare(`SELECT operation_id FROM team_operations WHERE execution_id=?
      AND json_extract(input_json,'$.grantId')=? AND json_extract(input_json,'$.tool')='verify_image_assets'
      AND json_extract(input_json,'$.args.mode')='self' ORDER BY rowid`).all(runId, grantId).map(row => String(row.operation_id));
  }

  imageSelfResult(context: TeamImageSelfAdmissionContext): { payload: string; reply?: OwnedTeamToolResult } | undefined {
    const operation = this.assertImageSelfOperation(context); if (operation.state === "prepared") return undefined;
    const admission = this.imageSelfAdmission(context); if (!admission) imageSelfConflict();
    const projected = this.projectImageSelfResult(operation);
    return { payload: canonicalJSON({ run_id: context.runId, operation_id: admission!.operationId, client_instance_id: context.clientInstanceId,
      state: projected.state, result: projected.result }), ...(projected.reply ? { reply: projected.reply } : {}) };
  }

  private projectImageSelfResult(operation: Record<string, unknown>): { state: string; result: unknown; reply?: OwnedTeamToolResult } {
    if (!["completed", "failed", "unknown"].includes(operation.state as string) || typeof operation.result_json !== "string") imageSelfConflict();
    const saved = parseTeamJSON(operation.result_json as string) as Record<string, unknown>;
    if (!saved || typeof saved !== "object" || Array.isArray(saved)) imageSelfConflict();
    if (operation.state !== "completed") return { state: operation.state as string, result: saved };
    if (typeof saved.success !== "boolean" || !Array.isArray(saved.contentItems)) imageSelfConflict();
    const reply = saved as unknown as OwnedTeamToolResult;
    return { state: reply.success ? "completed" : "failed", result: teamOwnedToolResultPayload(reply), reply };
  }

  /** Read original bytes after reopen or ACK loss. No network retry, tool call,
   * state rewind, expired-grant renewal or file access is performed here. */
  imageSelfAdmission(context: TeamImageSelfAdmissionContext): TeamImageSelfFrozenAdmission | undefined {
    this.assertImageSelfOperation(context);
    const row = this.db.prepare("SELECT * FROM team_operation_admissions WHERE operation_key=?").get(context.operationKey);
    if (!row || row.self_binding_json === null && row.self_binding_sha256 === null && row.self_receipt_json === null) return undefined;
    if (typeof row.self_binding_json !== "string" || typeof row.self_binding_sha256 !== "string" || typeof row.remote_id !== "string") imageSelfConflict();
    const binding = parseTeamImageSelfBinding(row.self_binding_json as string, row.self_binding_sha256 as string, context, row.remote_id as string);
    return { operationId: row.remote_id as string, operationKey: context.operationKey, bindingJSON: row.self_binding_json as string,
      bindingSHA256: row.self_binding_sha256 as string, binding };
  }

  /** The receipt authenticates the exact already queued result. A failed ACK
   * check leaves both the immutable local facts and the pending outbox intact. */
  acknowledgeImageSelfReceipt(context: TeamImageSelfAdmissionContext, responseRaw: string): TeamImageSelfReceipt {
    return sqliteTransaction(this.db, () => {
      const admission = this.imageSelfAdmission(context);
      if (!admission) imageSelfConflict();
      const outbox = this.db.prepare("SELECT kind,payload FROM team_outbox WHERE event_id=?").get(context.operationKey);
      if (outbox?.kind !== "tool_result" || typeof outbox.payload !== "string") imageSelfConflict();
      const result = parseTeamJSON(outbox!.payload as string) as Record<string, unknown>;
      if (!result || typeof result !== "object" || Array.isArray(result) || result.run_id !== context.runId
        || result.operation_id !== admission!.operationId || result.client_instance_id !== context.clientInstanceId || !result.result
        || typeof result.result !== "object" || Array.isArray(result.result)) imageSelfConflict();
      const digest = teamJSONDigest(JSON.stringify(result.result));
      const projected = this.projectImageSelfResult(this.assertImageSelfOperation(context));
      if (result.state !== projected.state || digest !== teamJSONDigest(JSON.stringify(projected.result))) imageSelfConflict();
      const parsed = parseTeamImageSelfReceipt(responseRaw, admission!, digest, result.state as TeamImageSelfResultState);
      const row = this.db.prepare("SELECT self_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(context.operationKey);
      if (row?.self_receipt_json !== null && (typeof row?.self_receipt_json !== "string" || !sameTeamImageSelfReceipt(row.self_receipt_json, parsed.raw))) imageSelfConflict();
      if (row!.self_receipt_json === null) this.db.prepare("UPDATE team_operation_admissions SET self_receipt_json=? WHERE operation_key=?").run(parsed.raw, context.operationKey);
      this.db.prepare("UPDATE team_outbox SET status='acked' WHERE event_id=?").run(context.operationKey);
      return parsed.receipt;
    });
  }

  imageSelfAcknowledgedReceipt(context: TeamImageSelfAdmissionContext): TeamImageSelfReceipt {
    const admission = this.imageSelfAdmission(context), expected = this.imageSelfResult(context);
    const row = this.db.prepare(`SELECT a.self_receipt_json,q.kind,q.payload,q.status FROM team_operation_admissions a
      JOIN team_outbox q ON q.event_id=a.operation_key WHERE a.operation_key=?`).get(context.operationKey);
    if (!admission || !expected || row?.status !== "acked" || row.kind !== "tool_result" || row.payload !== expected.payload
      || typeof row.self_receipt_json !== "string") imageSelfConflict();
    const result = parseTeamJSON(expected!.payload) as any;
    return parseTeamImageSelfReceipt('{"success":true,"self_receipt":' + row!.self_receipt_json + '}', admission!,
      teamJSONDigest(JSON.stringify(result.result)), result.state).receipt;
  }

  private assertImageSelfOperation(context: TeamImageSelfAdmissionContext): Record<string, unknown> {
    validateTeamImageSelfContext(context);
    if (context.workspaceId !== this.registration.workspaceId || context.workspaceEpoch !== this.registration.workspaceEpoch) imageSelfConflict();
    const row = this.db.prepare("SELECT * FROM team_operations WHERE operation_id=?").get(context.operationKey);
    if (!row || typeof row.input_json !== "string" || row.input_digest !== teamBytesDigest(row.input_json) || row.execution_id !== context.runId) imageSelfConflict();
    const operation = parseTeamJSON(row!.input_json as string) as Record<string, unknown>;
    if (!operation || operation.operationId !== context.operationKey || operation.ownerScope !== this.registration.accountScope
      || operation.authGeneration !== context.authGeneration || operation.executionId !== context.runId || operation.workspaceEpoch !== context.workspaceEpoch
      || operation.grantId !== context.grantId || operation.grantRevision !== String(context.workerEpoch) || operation.assignmentRevision !== String(context.planVersion)
      || operation.tool !== "verify_image_assets" || operation.effect !== "read") imageSelfConflict();
    const args = parseTeamImageSelfArgs(operation.args);
    if (args.spec_path !== context.specPath || args.spec_sha256 !== context.specSHA256 || args.policy_digest !== context.policyDigest) imageSelfConflict();
    return row!;
  }
  queueToolResult(eventId: string, rawPayload: string): void {
    teamIdentifier(eventId);
    sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT payload FROM team_outbox WHERE event_id=?").get(eventId);
      if (row && row.payload !== rawPayload) throw new TeamContextError("team_operation_conflict", "tool result outbox identity changed", 409);
      this.db.prepare("INSERT OR IGNORE INTO team_outbox VALUES(?,'tool_result',?,'pending')").run(eventId, rawPayload);
    });
  }

  queueContext(rawBody: string, mode: "submit" | "adopt" = "submit"): string {
    const parsed = validateTeamContext(rawBody, mode), envelope = parsed.envelope;
    if (envelope.workspace_id !== this.registration.workspaceId || envelope.workspace_epoch !== this.registration.workspaceEpoch
      || envelope.project_key !== this.registration.projectKey) throw new TeamContextError("team_workspace_identity_conflict", "context does not belong to this workspace", 409);
    const binding = teamBytesDigest(JSON.stringify([envelope.client_instance_id, envelope.team_id, envelope.session_id, envelope.branch_id]));
    const id = String(envelope.idempotency_key);
    sqliteTransaction(this.db, () => {
      const existing = this.db.prepare("SELECT request_digest FROM team_context_submissions WHERE idempotency_key=?").get(id);
      if (existing) {
        if (existing.request_digest !== parsed.digest) throw new TeamContextError("team_idempotency_conflict", "context key was reused with different content", 409);
        return;
      }
      const receipt = this.db.prepare("SELECT receipt_id,digest,project_id FROM team_context_receipts WHERE context_binding=?").get(binding);
      if ((receipt?.receipt_id ?? "") !== envelope.base_context_receipt_id || (receipt?.digest ?? "") !== envelope.base_digest) {
        throw new TeamContextError("team_context_conflict", "local context receipt changed", 409);
      }
      if (receipt && receipt.project_id !== envelope.project_id) throw new TeamContextError("team_context_conflict", "context project association changed", 409);
      this.db.prepare("INSERT INTO team_context_submissions VALUES(?,?,?,?,?,?,?,'pending',NULL)")
        .run(id, parsed.digest, rawBody, parsed.originalHistoryJson, binding, envelope.base_context_receipt_id, envelope.base_digest);
    });
    return id;
  }

  pendingContexts(): Array<{ idempotencyKey: string; rawBody: string }> {
    return this.db.prepare("SELECT idempotency_key,raw_body FROM team_context_submissions WHERE state='pending' ORDER BY rowid").all()
      .map((row) => ({ idempotencyKey: String(row.idempotency_key), rawBody: String(row.raw_body) }));
  }
  acceptedContext(idempotencyKey: string): { rawBody: string; receipt: TeamContextReceipt } | undefined {
    const correction=this.db.prepare("SELECT corrected_key FROM team_handoff_context_corrections WHERE original_key=?").get(idempotencyKey);
    if(correction)idempotencyKey=String(correction.corrected_key);
    const row=this.db.prepare("SELECT raw_body,receipt_json FROM team_context_submissions WHERE idempotency_key=? AND state='accepted'").get(idempotencyKey);
    return row?{rawBody:String(row.raw_body),receipt:JSON.parse(String(row.receipt_json)) as TeamContextReceipt}:undefined;
  }
  /** Bounded maintenance adoption of a server-issued capability correction.
   * Old accepted envelopes and failed ACK events remain immutable. No execution
   * state, handoff file, report, or model history is changed. */
  acceptHandoffCapabilityCorrection(commitId:string,rawBody:string,receipt:TeamContextReceipt):void {
    sqliteTransaction(this.db,()=>{
      const key="handoff:"+teamIdentifier(commitId),parsed=validateTeamContext(rawBody,"submit"),e=parsed.envelope;
      const old=this.db.prepare("SELECT * FROM team_context_submissions WHERE idempotency_key=? AND state='accepted'").get(key);
      const row=this.db.prepare("SELECT * FROM team_handoff_ack_recovery WHERE commit_id=?").get(commitId);
      if(!old||!row)throw Error("team_handoff_context_repair_unproven");
      const checkpoint=parseTeamJSON(String(row.state_json)) as any,previous=parseTeamJSON(String(old.raw_body)) as any,priorReceipt=JSON.parse(String(old.receipt_json));
      const base=this.acceptedDispatchContext(String(e.base_context_receipt_id),String(e.client_instance_id),String(e.session_id),String(e.project_id)).envelope;
      const expected={...previous,idempotency_key:"handoff-capability-repair:"+commitId,tools_capabilities:base.tools_capabilities,capabilities_digest:base.capabilities_digest};
      const alias=this.db.prepare("SELECT corrected_key FROM team_handoff_context_corrections WHERE original_key=?").get(key);
      if(alias){const saved=this.acceptedContext(key);if(saved?.rawBody===rawBody&&canonicalJSON(saved.receipt)===canonicalJSON(receipt))return;throw Error("team_handoff_context_repair_changed");}
      if(canonicalJSON(expected)!==canonicalJSON(e)||canonicalJSON(previous.tools_capabilities)===canonicalJSON(base.tools_capabilities)
        ||checkpoint.state!=="pending"||checkpoint.classification!=="protocol_conflict"||checkpoint.identity.contextReceiptId!==priorReceipt.context_receipt_id
        ||checkpoint.identity.baseReceiptId!==e.base_context_receipt_id||checkpoint.identity.candidateRaw!==(e.handoff as any).content
        ||receipt.project_id!==priorReceipt.project_id||receipt.workspace_epoch!==priorReceipt.workspace_epoch
        ||receipt.snapshot_id!==receipt.context_receipt_id||receipt.context_revision!==priorReceipt.context_revision+1
        ||!Number.isSafeInteger(receipt.history_bytes)||receipt.history_bytes<0)throw Error("team_handoff_context_repair_unproven");
      teamIdentifier(receipt.context_receipt_id);teamDigest(receipt.digest);
      const current=this.db.prepare("SELECT * FROM team_context_receipts WHERE context_binding=?").get(old.context_binding);
      if(!current||current.receipt_id!==priorReceipt.context_receipt_id||current.digest!==priorReceipt.digest)throw Error("team_handoff_context_repair_stale");
      this.db.prepare("INSERT INTO team_context_submissions VALUES(?,?,?,?,?,?,?,'accepted',?)").run(String(e.idempotency_key),parsed.digest,rawBody,parsed.originalHistoryJson,old.context_binding,String(e.base_context_receipt_id),String(e.base_digest),JSON.stringify(receipt));
      this.db.prepare("INSERT INTO team_handoff_context_corrections VALUES(?,?,?)").run(key,String(e.idempotency_key),canonicalJSON({schema:"handoff-capability-correction/v1",oldSubmission:{...old},oldCheckpoint:{...row},receipt}));
      this.db.prepare("UPDATE team_context_receipts SET receipt_id=?,digest=?,revision=? WHERE context_binding=? AND receipt_id=?").run(receipt.context_receipt_id,receipt.digest,receipt.context_revision,old.context_binding,priorReceipt.context_receipt_id);
      checkpoint.identity.contextReceiptId=receipt.context_receipt_id;checkpoint.bodyRaw=JSON.stringify({commit_id:commitId,context_receipt_id:receipt.context_receipt_id});
      checkpoint.digest=teamBytesDigest(canonicalJSON({scope:checkpoint.scope,identity:checkpoint.identity,bodyRaw:checkpoint.bodyRaw}));
      checkpoint.classification="pending";checkpoint.nextAttemptAt=0;
      this.db.prepare("UPDATE team_handoff_ack_recovery SET state_json=? WHERE commit_id=?").run(canonicalJSON(checkpoint),commitId);
      this.db.prepare("INSERT INTO team_handoff_ack_recovery_events(commit_id,at_ms,kind,detail_json) VALUES(?,?,?,?)").run(commitId,Date.now(),"capability-context-corrected",canonicalJSON({oldCheckpoint:JSON.parse(String(row.state_json)),newReceipt:receipt}));
    });
  }
  acceptedDispatchContext(snapshotId: string, clientInstanceId: string, sessionId: string, projectId: string): { envelope: Record<string, unknown>; receipt: TeamContextReceipt } {
    const rows = this.db.prepare("SELECT raw_body,receipt_json FROM team_context_submissions WHERE state='accepted' AND json_extract(receipt_json,'$.snapshot_id')=?").all(snapshotId);
    if (rows.length !== 1) throw new Error("team_execution_context_missing");
    const fields = parseTeamJSON(String(rows[0].raw_body)) as Record<string, unknown>;
    if (typeof fields.team_id !== "string") throw new Error("team_execution_context_missing");
    this.acceptedSnapshotConstraints(snapshotId, clientInstanceId, fields.team_id, sessionId, projectId);
    return { envelope: fields, receipt: parseTeamJSON(String(rows[0].receipt_json)) as unknown as TeamContextReceipt };
  }
  /** An execution guard must use its actual accepted snapshot, never whichever
   * context happens to be newest or an empty fallback after local loss. */
  acceptedSnapshotConstraints(snapshotId: string, clientInstanceId: string, teamId: string, sessionId: string, projectId: string): Array<Record<string, string>> {
    [snapshotId, clientInstanceId, teamId, sessionId, projectId].forEach(teamIdentifier);
    const rows = this.db.prepare(`SELECT raw_body,request_digest,original_history,receipt_json,context_binding FROM team_context_submissions
      WHERE state='accepted' AND json_extract(receipt_json,'$.snapshot_id')=?`).all(snapshotId);
    if (rows.length !== 1) throw new TeamContextError("team_context_conflict", "accepted execution snapshot is unavailable", 409);
    const row = rows[0], raw = String(row.raw_body), fields = parseTeamJSON(raw) as Record<string, unknown>;
    const parsed = validateTeamContext(raw, fields.project_id === "" ? "adopt" : "submit");
    const receipt = parseTeamJSON(String(row.receipt_json)) as Record<string, unknown>;
    // The request digest covers the original submitted envelope. The receipt
    // digest covers the server-normalized envelope (including its project ID).
    // They are independent identities and need not have the same bytes.
    if (typeof receipt.digest !== "string") throw new TeamContextError("team_context_conflict", "accepted receipt digest is invalid", 409);
    teamDigest(receipt.digest);
    const head = typeof fields.branch_id === "string" ? this.currentContextReceipt(clientInstanceId, teamId, sessionId, fields.branch_id) : undefined;
    if (parsed.digest !== row.request_digest || parsed.originalHistoryJson !== row.original_history
      || row.context_binding !== teamBytesDigest(JSON.stringify([clientInstanceId, teamId, sessionId, fields.branch_id]))
      || fields.client_instance_id !== clientInstanceId || fields.team_id !== teamId || fields.session_id !== sessionId
      || fields.workspace_id !== this.registration.workspaceId || fields.workspace_epoch !== this.registration.workspaceEpoch
      || fields.project_key !== this.registration.projectKey || fields.project_id !== "" && fields.project_id !== projectId
      || receipt.project_id !== projectId || receipt.context_receipt_id !== snapshotId || receipt.snapshot_id !== snapshotId
      || receipt.workspace_epoch !== this.registration.workspaceEpoch || !Number.isSafeInteger(receipt.context_revision) || Number(receipt.context_revision) < 1
      || !Number.isSafeInteger(receipt.history_bytes) || Number(receipt.history_bytes) < 0 || Number(receipt.history_bytes) > TEAM_HISTORY_BYTE_BUDGET
      || head?.receiptId === snapshotId && (receipt.digest !== head.digest || receipt.project_id !== head.projectId || receipt.context_revision !== head.revision))
      throw new TeamContextError("team_context_conflict", "accepted execution snapshot identity changed", 409);
    return structuredClone(fields.constraints) as Array<Record<string, string>>;
  }
  /** Read the original accepted branch only after the existing full snapshot
   * receipt/context validation. Never derive a workspace binding from model input. */
  acceptedSnapshotBranch(snapshotId: string, clientInstanceId: string, teamId: string, sessionId: string, projectId: string): string {
    this.acceptedSnapshotConstraints(snapshotId, clientInstanceId, teamId, sessionId, projectId);
    const row = this.db.prepare("SELECT raw_body FROM team_context_submissions WHERE state='accepted' AND json_extract(receipt_json,'$.snapshot_id')=?").get(snapshotId);
    if (!row) throw new Error("team_execution_context_missing");
    return teamIdentifier((parseTeamJSON(String(row.raw_body)) as Record<string, unknown>).branch_id);
  }
  /** Fixed collectors consume the exact locally accepted envelope and receipt,
   * including Constraints and FileContext. This does not create a new context. */
  acceptedRuntimeCandidateContext(snapshotId: string, clientInstanceId: string, teamId: string, sessionId: string, projectId: string): import("./team-native-runtime-candidate").RuntimeCandidateContext {
    return sqliteTransaction(this.db, () => {
      this.acceptedSnapshotConstraints(snapshotId, clientInstanceId, teamId, sessionId, projectId);
      const rows = this.db.prepare("SELECT raw_body,receipt_json FROM team_context_submissions WHERE state='accepted' AND json_extract(receipt_json,'$.snapshot_id')=?").all(snapshotId);
      if (rows.length !== 1) throw Error("team_execution_context_missing");
      return { envelope: parseTeamJSON(String(rows[0].raw_body)) as Record<string, any>, receipt: parseTeamJSON(String(rows[0].receipt_json)) as unknown as TeamContextReceipt };
    });
  }
  currentContextReceipt(clientInstanceId: string, teamId: string, sessionId: string, branchId: string): {
    projectId: string; receiptId: string; digest: string; revision: number;
  } | undefined {
    const binding = teamBytesDigest(JSON.stringify([clientInstanceId, teamId, sessionId, branchId]));
    const row = this.db.prepare("SELECT project_id,receipt_id,digest,revision FROM team_context_receipts WHERE context_binding=?").get(binding);
    return row ? { projectId: String(row.project_id), receiptId: String(row.receipt_id), digest: String(row.digest), revision: Number(row.revision) } : undefined;
  }
  /** Only the exact accepted head supplies attachments for a fresh snapshot.
   * Never scan another thread or treat a missing/corrupt mirror as empty. */
  currentContextFiles(clientInstanceId: string, teamId: string, sessionId: string, branchId: string): Array<Record<string, string>> {
    const binding = teamBytesDigest(JSON.stringify([clientInstanceId, teamId, sessionId, branchId]));
    const head = this.currentContextReceipt(clientInstanceId, teamId, sessionId, branchId);
    if (!head) return [];
    const rows = this.db.prepare(`SELECT raw_body,request_digest,original_history,receipt_json FROM team_context_submissions
      WHERE context_binding=? AND state='accepted' AND json_extract(receipt_json,'$.context_receipt_id')=?`).all(binding, head.receiptId);
    if (rows.length !== 1) throw new TeamContextError("team_context_conflict", "accepted context mirror is unavailable", 409);
    const row = rows[0], raw = String(row.raw_body), fields = parseTeamJSON(raw) as Record<string, unknown>;
    const parsed = validateTeamContext(raw, fields.project_id === "" ? "adopt" : "submit");
    const receipt = parseTeamJSON(String(row.receipt_json)) as Record<string, unknown>;
    if (parsed.digest !== row.request_digest || parsed.originalHistoryJson !== row.original_history
      || fields.client_instance_id !== clientInstanceId || fields.team_id !== teamId || fields.session_id !== sessionId || fields.branch_id !== branchId
      || fields.workspace_id !== this.registration.workspaceId || fields.workspace_epoch !== this.registration.workspaceEpoch || fields.project_key !== this.registration.projectKey
      || fields.project_id !== "" && fields.project_id !== head.projectId || receipt.project_id !== head.projectId || receipt.digest !== head.digest
      || receipt.context_revision !== head.revision || receipt.workspace_epoch !== this.registration.workspaceEpoch || receipt.snapshot_id !== head.receiptId)
      throw new TeamContextError("team_context_conflict", "accepted context mirror identity changed", 409);
    return structuredClone(fields.file_context) as Array<Record<string, string>>;
  }

  acceptContextReceipt(idempotencyKey: string, receipt: TeamContextReceipt): void {
    for (const id of [receipt.project_id, receipt.context_receipt_id, receipt.snapshot_id]) teamIdentifier(id);
    teamDigest(receipt.digest);
    if (receipt.workspace_epoch !== this.registration.workspaceEpoch || !Number.isSafeInteger(receipt.context_revision)
      || receipt.context_revision < 1 || !Number.isSafeInteger(receipt.history_bytes) || receipt.history_bytes < 0 || receipt.history_bytes > 2 * 1024 * 1024) {
      throw new TeamContextError("team_context_invalid", "invalid context receipt");
    }
    sqliteTransaction(this.db, () => {
      const submission = this.db.prepare("SELECT * FROM team_context_submissions WHERE idempotency_key=?").get(idempotencyKey);
      if (!submission) throw new TeamContextError("team_context_not_found", "context submission not found", 404);
      const submitted = JSON.parse(String(submission.raw_body)) as Record<string, unknown>;
      if ((submitted.project_id !== "" && submitted.project_id !== receipt.project_id) || receipt.snapshot_id !== receipt.context_receipt_id) {
        throw new TeamContextError("team_context_conflict", "receipt does not match the submitted project or snapshot", 409);
      }
      const encoded = JSON.stringify(receipt);
      if (submission.state === "accepted") {
        if (submission.receipt_json !== encoded) throw new TeamContextError("team_context_conflict", "receipt changed for accepted submission", 409);
        return;
      }
      const current = this.db.prepare("SELECT * FROM team_context_receipts WHERE context_binding=?").get(submission.context_binding);
      if ((current?.receipt_id ?? "") !== submission.base_receipt || (current?.digest ?? "") !== submission.base_digest
        || receipt.context_revision !== Number(current?.revision ?? 0) + 1) throw new TeamContextError("team_context_conflict", "receipt baseline changed", 409);
      this.db.prepare(`INSERT INTO team_context_receipts VALUES(?,?,?,?,?) ON CONFLICT(context_binding)
        DO UPDATE SET project_id=excluded.project_id,receipt_id=excluded.receipt_id,digest=excluded.digest,revision=excluded.revision`)
        .run(submission.context_binding, receipt.project_id, receipt.context_receipt_id, receipt.digest, receipt.context_revision);
      this.db.prepare("UPDATE team_context_submissions SET state='accepted',receipt_json=? WHERE idempotency_key=?").run(encoded, idempotencyKey);
    });
  }

  freezeAuth(authGeneration: string, reason: string): void {
    sqliteTransaction(this.db, () => {
      this.db.prepare("INSERT OR IGNORE INTO team_auth_tombstones VALUES(?,?)").run(teamIdentifier(authGeneration), reason);
      this.db.prepare("INSERT OR IGNORE INTO team_outbox VALUES(?,'auth_revoked',?,'pending')")
        .run("revoke:" + authGeneration, JSON.stringify({ auth_generation: authGeneration, workspace_id: this.registration.workspaceId }));
      eraseTeamGrantRequestsInTransaction(this.db, authGeneration);
    });
  }
  authRevoked(authGeneration: string): boolean { return Boolean(this.db.prepare("SELECT 1 FROM team_auth_tombstones WHERE auth_generation=?").get(authGeneration)); }

  taskFileJournal(): TeamTaskFileJournal { return new TeamTaskFileJournal(this.db, this.registration, this); }
  taskFileOperationKeysForGrant(runId: string, grantId: string): string[] {
    return this.db.prepare("SELECT operation_id FROM team_operations WHERE execution_id=? AND json_extract(input_json,'$.grantId')=? AND json_extract(input_json,'$.tool')='verify_task_files' ORDER BY rowid")
      .all(runId, grantId).map(row => String(row.operation_id));
  }

  prepareOperation(operationId: string, executionId: string, input: string): "new" | "existing" {
    teamIdentifier(operationId); teamIdentifier(executionId);
    const digest = teamBytesDigest(input);
    return sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT input_digest,execution_id FROM team_operations WHERE operation_id=?").get(operationId);
      if (row) {
        if (row.input_digest !== digest || row.execution_id !== executionId) throw new TeamContextError("team_idempotency_conflict", "operation identity was reused", 409);
        return "existing";
      }
      this.db.prepare("INSERT INTO team_operations(operation_id,input_digest,execution_id,input_json,state,result_json) VALUES(?,?,?,?,'prepared',NULL)").run(operationId, digest, executionId, input);
      return "new";
    });
  }
  prepareImageSelfOperation(operationId: string, executionId: string, input: string): "new" | "existing" {
    const operation = parseTeamJSON(input) as unknown as TeamToolOperation;
    if (operation.operationId !== operationId || operation.executionId !== executionId || operation.ownerScope !== this.registration.accountScope
      || operation.workspaceEpoch !== this.registration.workspaceEpoch || operation.tool !== "verify_image_assets" || operation.effect !== "read") imageSelfConflict();
    parseTeamImageSelfArgs(operation.args);
    return sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT input_digest,execution_id,self_started FROM team_operations WHERE operation_id=?").get(operationId);
      if (row) {
        if (row.input_digest !== teamBytesDigest(input) || row.execution_id !== executionId || row.self_started === null) imageSelfConflict();
        return "existing";
      }
      this.db.prepare("INSERT INTO team_operations(operation_id,input_digest,execution_id,input_json,state,result_json,self_started) VALUES(?,?,?,?,'prepared',NULL,0)")
        .run(operationId, teamBytesDigest(input), executionId, input);
      return "new";
    });
  }
  claimImageSelfOperation(operationId: string, input: string, bindingDigest: string): void {
    sqliteTransaction(this.db, () => {
      const operation = parseTeamJSON(input) as unknown as TeamToolOperation;
      const row = this.db.prepare("SELECT input_digest,input_json,state,self_started FROM team_operations WHERE operation_id=?").get(operationId);
      const admission = this.db.prepare("SELECT self_binding_json,self_binding_sha256 FROM team_operation_admissions WHERE operation_key=?").get(operationId);
      if (!row || row.input_digest !== teamBytesDigest(input) || row.input_json !== input || row.state !== "prepared" || row.self_started !== 0
        || operation.operationId !== operationId || operation.ownerScope !== this.registration.accountScope || operation.workspaceEpoch !== this.registration.workspaceEpoch
        || this.authRevoked(operation.authGeneration) || typeof admission?.self_binding_json !== "string"
        || admission.self_binding_sha256 !== bindingDigest || teamBytesDigest(admission.self_binding_json) !== bindingDigest) {
        throw new TeamContextError("team_image_self_reconcile_required", "self operation is not proven never started", 409);
      }
      const args = parseTeamImageSelfArgs(operation.args), binding = parseTeamJSON(admission.self_binding_json as string) as Record<string, unknown>;
      if (binding.operation_key !== operationId || binding.run_id !== operation.executionId || binding.grant_id !== operation.grantId
        || binding.workspace_id !== this.registration.workspaceId || binding.workspace_epoch !== operation.workspaceEpoch
        || String(binding.plan_version) !== operation.assignmentRevision || String(binding.worker_epoch) !== operation.grantRevision
        || binding.policy_digest !== args.policy_digest || binding.spec_sha256 !== args.spec_sha256) imageSelfConflict();
      this.db.prepare("UPDATE team_operations SET self_started=1 WHERE operation_id=? AND state='prepared' AND self_started=0").run(operationId);
    });
  }
  finishOperation(operationId: string, state: "completed" | "failed" | "unknown", result: string): void {
    sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT state,result_json FROM team_operations WHERE operation_id=?").get(operationId);
      if (!row) throw new TeamContextError("team_operation_not_found", "operation not found", 404);
      if (row.state !== "prepared") {
        if (row.state !== state || row.result_json !== result) throw new TeamContextError("team_operation_conflict", "operation result changed", 409);
        return;
      }
      this.db.prepare("UPDATE team_operations SET state=?,result_json=? WHERE operation_id=? AND state='prepared'").run(state, result, operationId);
    });
  }
}
