import { randomUUID } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join } from "node:path";
import { TeamContextStore, ReadOnlyTeamHandoffFile, type TeamHandoffFilePort, type TeamWorkspaceRegistration, type TeamPublicRunSourceIdentity, type TeamPublicRunSourceSeed } from "./team-context-store";
import { teamContextPaths, TeamWorkspaceLocks, sqliteTransaction, resolvePhysicalWorkspace, type PhysicalWorkspace, type TeamOpenDatabase, type TeamSqliteDatabase } from "./team-workspace-lock";
import { TeamContextError, parseTeamJSON, teamHandoffDigest, teamIdentifier, validateTeamHandoff, validateTeamContext } from "./team-context-protocol";
import { TeamProtectedGrantStore } from "./team-protected-grant";
import { eraseTeamGrantRequestsInTransaction } from "./team-grant-request-journal";
import { TeamRoleAttemptStore, type TeamRoleAttempt } from "./team-role-attempt-store";
import { deliverTeamRoleResult } from "./team-role-result-delivery";
import { typedTeamClient } from "./team-control-client";
import { recoverTeamHandoffAck, TeamHandoffAckResponseError, type TeamHandoffAckCheckpoint, type TeamSystemPauseResumeProof } from "./team-handoff-ack-recovery";
import { decodeTeamControlJSON, TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL, type TeamControlTransport } from "./team-control-protocol";
import { TeamPhysicalControllerLease } from "./team-physical-controller-lease";
import { TeamDirectReturnJournal } from "./team-direct-return-journal";
import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { assertReportedRoleCandidate, type TeamReportedRoleCandidate } from "./team-reported-role-candidate";
import { TeamImageRoleJournal, type TeamImageScope } from "./team-image-role-journal";
import { TeamImageRoleExecutor, type TeamImageArtifactFilePort } from "./team-image-role-executor";
import { reconcileTeamImageSelfRoleAttempt, coordinateTeamImageSelfRecovery, TeamImageSelfRoleRecoveryRequired } from "./team-image-self-role-recovery";
import { reconcileTeamTaskFileRoleAttempt, coordinateTeamTaskFileRecovery, TeamTaskFileRoleRecoveryRequired } from "./team-task-file-role-recovery";
import { readTeamProjectManifest } from "./team-project-documents";
import { recoverTeamOperationFacts } from "./team-operation-fact-recovery";
import { recoverTeamVisualHandoff } from "./team-visual-handoff-recovery";
import { TeamVisualDecisionJournal } from "./team-visual-decision-journal";
import { unstartedTeamGrantProof } from "./team-unstarted-grant-recovery";
import {assertInitialPlanLocal,resumeInitialPlanPause,type TeamInitialPlanResume} from "./team-initial-plan-resume";
import type { PublicTeamBinding } from "./team-public-binding";
import { parseDispatchJSON } from "./team-dispatch-inbox-store";
import { bindRegisteredTeamProject } from "./team-project-selection-client";

/** Admission hint only; it grants no owner/workspace/history authority. Does
 * not initialize a runtime or create a database for ordinary direct threads. */
export function readTeamDirectReturnHint(localAppData: string, threadId: string, openDatabase: TeamOpenDatabase): boolean {
  teamIdentifier(threadId);
  const path = join(localAppData, "AiOpenTool", "team-context", "physical-workspaces.sqlite");
  if (!existsSync(path)) return false;
  const db = openDatabase(path);
  try { return !!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_direct_return_hints'").get()
    && !!db.prepare("SELECT 1 FROM team_direct_return_hints WHERE thread_id=? LIMIT 1").get(threadId); }
  finally { db.close(); }
}

/** Read an existing accepted NA project binding, including after a process/run
 * ends. No constructor/migration, HANDOFF/native read, lease, write or network.
 * The caller supplies an actual read-only DB opener and current owner fence. */
export function readTeamVisualDecisionProject(localAppData: string, accountScope: string, threadId: string,
  openReadOnly: TeamOpenDatabase, assertCurrent: () => void): string | undefined {
  assertCurrent(); teamIdentifier(threadId); if (!/^[a-f0-9]{64}$/.test(accountScope)) throw Error("team_owner_scope_invalid");
  const registryPath = join(dirname(dirname(teamContextPaths(localAppData, accountScope, "registry").workspaceRoot)), "registry.sqlite");
  if (!existsSync(registryPath)) return undefined;
  const registry = openReadOnly(registryPath);
  let row: Record<string, unknown> | undefined, clientInstanceId: string;
  try {
    for (const table of ["team_workspace_registry", "team_workspace_threads", "team_account_identity"])
      if (!registry.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name=?").get(table)) return undefined;
    const rows = registry.prepare(`SELECT r.* FROM team_workspace_registry r JOIN team_workspace_threads t
      ON t.physical_id=r.physical_id WHERE t.thread_id=? LIMIT 2`).all(threadId);
    if (rows.length !== 1) return undefined; row = rows[0];
    const identity = registry.prepare("SELECT client_instance_id FROM team_account_identity WHERE singleton=1").get();
    if (!identity || typeof identity.client_instance_id !== "string") return undefined; clientInstanceId = identity.client_instance_id;
  } finally { registry.close(); }
  assertCurrent();
  const path = teamContextPaths(localAppData, accountScope, String(row.workspace_id)).databasePath;
  if (!existsSync(path)) return undefined;
  const db = openReadOnly(path);
  try {
    for (const table of ["team_workspace", "team_public_run_sources", "team_context_submissions", "team_context_receipts"])
      if (!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name=?").get(table)) return undefined;
    const owner = db.prepare("SELECT * FROM team_workspace WHERE singleton=1").get();
    if (!owner || owner.account_scope !== accountScope || owner.workspace_id !== row.workspace_id || owner.workspace_epoch !== row.workspace_epoch
      || owner.project_key !== row.project_key || owner.physical_id !== row.physical_id || typeof owner.canonical_root !== "string"
      || resolvePhysicalWorkspace(owner.canonical_root).physicalId !== owner.physical_id) return undefined;
    const source = db.prepare(`SELECT s.identity_json,s.thread_id,s.team_id,c.raw_body,c.request_digest,c.original_history,c.receipt_json,c.context_binding
      FROM team_public_run_sources s JOIN team_context_submissions c ON c.idempotency_key=s.initial_context_key AND c.state='accepted'
      WHERE s.thread_id=? ORDER BY s.rowid DESC LIMIT 1`).get(threadId);
    if (!source) return undefined;
    const identity = parseTeamJSON(String(source.identity_json)) as any, receipt = parseTeamJSON(String(source.receipt_json)) as any;
    if (identity.accountScope !== accountScope || identity.workspaceId !== row.workspace_id || identity.workspaceEpoch !== row.workspace_epoch
      || identity.clientInstanceId !== clientInstanceId || identity.threadId !== threadId || identity.teamId !== source.team_id
      || typeof receipt.project_id !== "string" || !/^[a-f0-9]{32}$/.test(receipt.project_id)) return undefined;
    const raw = String(source.raw_body), fields = parseTeamJSON(raw) as any, parsed = validateTeamContext(raw, fields.project_id === "" ? "adopt" : "submit");
    const binding = teamBytesDigest(JSON.stringify([clientInstanceId, identity.teamId, threadId, "native"]));
    const head = db.prepare("SELECT project_id FROM team_context_receipts WHERE context_binding=?").get(binding);
    if (!head || head.project_id !== receipt.project_id || source.context_binding !== binding || source.request_digest !== parsed.digest
      || source.original_history !== parsed.originalHistoryJson || fields.client_instance_id !== clientInstanceId || fields.team_id !== identity.teamId
      || fields.session_id !== threadId || fields.branch_id !== "native" || fields.workspace_id !== row.workspace_id || fields.workspace_epoch !== row.workspace_epoch
      || fields.project_key !== row.project_key || fields.project_id !== "" && fields.project_id !== receipt.project_id || receipt.workspace_epoch !== row.workspace_epoch
      || !Number.isSafeInteger(receipt.context_revision) || receipt.context_revision < 1) return undefined;
    assertCurrent(); return receipt.project_id;
  } finally { db.close(); }
}

export interface InitialTeamHandoffFile extends TeamHandoffFilePort {
  createIfAbsent(commitId: string, candidateRaw: string): "applied" | "conflict" | "unknown";
  ensureProjectDocuments?(projectKey: string): void;
}
export interface PublicTeamWorkspace {
  store: TeamContextStore; file: InitialTeamHandoffFile; clientInstanceId: string;
  assertWriteOwnership(): void; close(reconciled: boolean): void;
  /** Trusted runtime cleanup retains the journal/OS lease; it grants no write authority. */
  retainCleanup?(): { assertCurrent(): void; release(): void };
}
export interface TeamUnstartedRunFence { runId: string; runVersion: string; workerEpoch: string; taskId: string; taskRevision: string }
export interface TeamOriginalHandoffAckObservation {
  runId: string; commitId: string; state: TeamHandoffAckCheckpoint["state"];
  classification: TeamHandoffAckCheckpoint["classification"]; nextAttemptAt: number;
}
export interface TeamOriginalHandoffAckRecovery {
  capabilityEnabled: boolean; authGeneration: string;
  readCapability?(signal:AbortSignal):Promise<boolean>;
  runId?: string; clientTurnId?: string; onlyOriginalAck?: boolean;
  observe?(value: TeamOriginalHandoffAckObservation): void;
}
interface SharedWorkspace {
  physical: PhysicalWorkspace; executionId: string; token: string; store: TeamContextStore; file: InitialTeamHandoffFile;
  leases: Map<string, () => void>; unreconciled: Set<string>;
  controllerLease: TeamPhysicalControllerLease;
  cleanups: Set<symbol>;
}

/** Account-local identities persist across connection epochs; the global index
 * prevents a second account/controller from claiming the same physical folder. */
export class TeamPublicWorkspaceRegistry {
  private readonly db: TeamSqliteDatabase;
  private readonly lockDB: TeamSqliteDatabase;
  private readonly locks: TeamWorkspaceLocks;
  private readonly controllerInstanceId = randomUUID();
  private readonly active = new Map<string, SharedWorkspace>();
  private closing = false;
  private closed = false;
  readonly clientInstanceId: string;
  suppressHandoffRecovery(threadId:string):void {
    teamIdentifier(threadId);
    const rows=this.db.prepare(`SELECT r.* FROM team_workspace_registry r JOIN team_workspace_threads t ON t.physical_id=r.physical_id WHERE t.thread_id=?`).all(threadId);
    for(const row of rows){
      const active=this.active.get(String(row.physical_id));
      if(active){active.store.handoffAckRecoveryJournal(this.clientInstanceId,threadId).stopThread("cancel");continue;}
      const file=teamContextPaths(this.options.localAppData,this.options.accountScope,String(row.workspace_id)).databasePath;
      if(!existsSync(file))continue;
      const db=this.options.openDatabase(file);
      try{
        const owner=db.prepare("SELECT * FROM team_workspace WHERE singleton=1").get();
        if(!owner||owner.account_scope!==this.options.accountScope||owner.workspace_id!==row.workspace_id||owner.workspace_epoch!==row.workspace_epoch)throw Error("team_handoff_stop_scope_changed");
        const physical=resolvePhysicalWorkspace(String(owner.canonical_root));
        if(physical.physicalId!==row.physical_id)throw Error("team_handoff_stop_scope_changed");
        const store=new TeamContextStore(db,{accountScope:this.options.accountScope,workspaceId:String(row.workspace_id),workspaceEpoch:String(row.workspace_epoch),projectKey:String(row.project_key),physical},
          new ReadOnlyTeamHandoffFile(join(physical.canonicalRoot,".aiopentool","HANDOFF.json")));
        store.handoffAckRecoveryJournal(this.clientInstanceId,threadId).stopThread("cancel");
      }finally{db.close();}
    }
  }
  /** Revoke the original generation before main clears/switches credentials.
   * Includes registered workspaces which are not currently open. */
  freezeAuthorization(authGeneration: string): void {
    if (!/^[1-9][0-9]{0,18}$/.test(authGeneration)) throw Error("team_grant_request_generation_invalid");
    const openWorkspaces = new Set<string>(), errors: unknown[] = [];
    for (const active of this.active.values()) {
      try { active.store.freezeAuth(authGeneration, "authorization-changed"); } catch (error) { errors.push(error); }
      openWorkspaces.add(active.store.registration.workspaceId);
    }
    for (const registration of this.db.prepare("SELECT workspace_id,workspace_epoch,physical_id,project_key FROM team_workspace_registry").all()) {
      if (openWorkspaces.has(String(registration.workspace_id))) continue;
      const path = teamContextPaths(this.options.localAppData, this.options.accountScope, String(registration.workspace_id)).databasePath;
      if (!existsSync(path)) continue;
      let db: TeamSqliteDatabase | undefined;
      try {
        db = this.options.openDatabase(path);
        const workspace = db.prepare("SELECT * FROM team_workspace WHERE singleton=1").get();
        if (!workspace || workspace.account_scope !== this.options.accountScope || workspace.workspace_id !== registration.workspace_id
          || workspace.workspace_epoch !== registration.workspace_epoch || workspace.physical_id !== registration.physical_id || workspace.project_key !== registration.project_key) throw Error("team_grant_request_binding_changed");
        db.exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=1500;");
        const opened = db;
        sqliteTransaction(opened, () => {
          opened.prepare("INSERT OR IGNORE INTO team_auth_tombstones VALUES(?,'authorization-changed')").run(authGeneration);
          eraseTeamGrantRequestsInTransaction(opened, authGeneration);
        });
      } catch (error) { errors.push(error); } finally { db?.close(); }
    }
    if (errors.length) throw new AggregateError(errors, "team_grant_request_freeze_incomplete");
  }
  constructor(private readonly options: { localAppData: string; accountScope: string; openDatabase: TeamOpenDatabase;
    captureRecovery?: { worker(): string; proofDirectory: string };
    createHandoffRecoveryFile?(registration: TeamWorkspaceRegistration): Pick<TeamHandoffFilePort, "read" | "inspectCommit">;
    createImageRecoveryFile?(registration: TeamWorkspaceRegistration): TeamImageArtifactFilePort;
    createFile(registration: TeamWorkspaceRegistration, assertOwnership: () => void): InitialTeamHandoffFile }) {
    const paths = teamContextPaths(options.localAppData, options.accountScope, "registry");
    const accountRoot = dirname(dirname(paths.workspaceRoot)); mkdirSync(accountRoot, { recursive: true });
    this.db = options.openDatabase(join(accountRoot, "registry.sqlite"));
    this.db.exec("PRAGMA busy_timeout=1500; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;");
    this.db.exec(`CREATE TABLE IF NOT EXISTS team_account_identity(singleton INTEGER PRIMARY KEY CHECK(singleton=1),client_instance_id TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_workspace_registry(physical_id TEXT PRIMARY KEY,workspace_id TEXT NOT NULL UNIQUE,workspace_epoch TEXT NOT NULL,project_key TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_workspace_threads(physical_id TEXT NOT NULL,thread_id TEXT NOT NULL,PRIMARY KEY(physical_id,thread_id));`);
    this.clientInstanceId = sqliteTransaction(this.db, () => {
      const existing = this.db.prepare("SELECT client_instance_id FROM team_account_identity WHERE singleton=1").get();
      if (existing) return String(existing.client_instance_id);
      const id = randomUUID(); this.db.prepare("INSERT INTO team_account_identity VALUES(1,?)").run(id); return id;
    });
    this.lockDB = options.openDatabase(paths.physicalIndexPath); this.locks = new TeamWorkspaceLocks(this.lockDB, this.controllerInstanceId);
    this.lockDB.exec("CREATE TABLE IF NOT EXISTS team_direct_return_hints(account_scope TEXT NOT NULL,physical_id TEXT NOT NULL,thread_id TEXT NOT NULL,PRIMARY KEY(account_scope,physical_id,thread_id));");
    for (const row of this.db.prepare("SELECT physical_id,thread_id FROM team_workspace_threads").all()) {
      this.lockDB.prepare("INSERT OR IGNORE INTO team_direct_return_hints VALUES(?,?,?)").run(options.accountScope, row.physical_id, row.thread_id);
    }
  }
  /** Mobile decision facts are account/project scoped, independent of a live
   * workspace lease. Existing desktop workspace journals are not migrated. */
  mobileVisualDecisionJournal(projectId: string): TeamVisualDecisionJournal {
    return new TeamVisualDecisionJournal(this.db, this.options.accountScope, projectId);
  }
  hasRecordedThread(physical: PhysicalWorkspace, threadId: string): boolean {
    teamIdentifier(threadId);
    return !!this.originalResumeRegistration(physical, threadId);
  }
  /** Read the durable project selection for a workspace without opening an
   * execution lease, creating HANDOFF, or changing task/session state. */
  registeredProjectForWorkspace(physical: PhysicalWorkspace): { projectId: string; workspaceId: string; workspaceEpoch: string; projectKey: string } | undefined {
    try {
      if (resolvePhysicalWorkspace(physical.canonicalRoot).physicalId !== physical.physicalId) return undefined;
    } catch { return undefined; }
    const row = this.db.prepare("SELECT workspace_id,workspace_epoch,project_key FROM team_workspace_registry WHERE physical_id=?").get(physical.physicalId);
    if (!row) return undefined;
    const databasePath = teamContextPaths(this.options.localAppData, this.options.accountScope, String(row.workspace_id)).databasePath;
    if (!existsSync(databasePath)) return undefined;
    const db = this.options.openDatabase(databasePath);
    try {
      if (!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_registered_project_selection'").get()) return undefined;
      const authority = db.prepare("SELECT account_scope,workspace_id,workspace_epoch,project_key,physical_id FROM team_workspace WHERE singleton=1").get();
      if (!authority || authority.account_scope !== this.options.accountScope || authority.workspace_id !== row.workspace_id
        || authority.workspace_epoch !== row.workspace_epoch || authority.project_key !== row.project_key || authority.physical_id !== physical.physicalId) return undefined;
      const selected = db.prepare("SELECT scope,project_id,request_raw,receipt_raw FROM team_registered_project_selection WHERE state='bound' ORDER BY rowid DESC LIMIT 1").get();
      if (!selected || typeof selected.project_id !== "string" || !/^[a-f0-9]{32}$/.test(selected.project_id)) return undefined;
      // A stored 'bound' flag is not sufficient authority. Check the original
      // account/workspace selection and the matching server receipt together.
      try {
        const request = parseTeamJSON(String(selected.request_raw)) as Record<string, unknown>;
        const receipt = parseTeamJSON(String(selected.receipt_raw)) as Record<string, unknown>;
        if (!request || !receipt || Array.isArray(request) || Array.isArray(receipt)
          || request.client_instance_id !== this.clientInstanceId || request.workspace_id !== row.workspace_id
          || request.project_key !== row.project_key || request.confirm_binding !== true
          || receipt.project_id !== selected.project_id || receipt.project_key !== row.project_key
          || typeof receipt.team_id !== "string" || !/^[1-9][0-9]{0,18}$/.test(receipt.team_id)
          || BigInt(receipt.team_id) > 9223372036854775807n) return undefined;
        const scope = teamBytesDigest(canonicalJSON([this.options.accountScope, physical.physicalId, row.workspace_id,
          row.project_key, this.clientInstanceId, receipt.team_id]));
        if (selected.scope !== scope) return undefined;
      } catch { return undefined; }
      return { projectId: selected.project_id, workspaceId: String(row.workspace_id), workspaceEpoch: String(row.workspace_epoch), projectKey: String(row.project_key) };
    } finally { db.close(); }
  }
  /** Local provenance only. Current execution permission and the authenticated
   * run_get check belong to the caller; this query grants neither. */
  originalRunResumeTarget(physical: PhysicalWorkspace, threadId: string, runId: string | undefined,
    assertCurrent: () => void): TeamPublicRunSourceSeed | undefined {
    if (this.closing) throw Error("team_workspace_registry_closed");
    assertCurrent(); teamIdentifier(threadId); if (runId !== undefined) teamIdentifier(runId);
    const registration = this.originalResumeRegistration(physical, threadId);
    if (!registration) return;
    const path = teamContextPaths(this.options.localAppData, this.options.accountScope, registration.workspaceId).databasePath;
    if (!existsSync(path)) return;
    const db = this.options.openDatabase(path);
    try {
      const source = TeamContextStore.originalRunResumeSource(db, registration, this.clientInstanceId, threadId, runId);
      assertCurrent(); return source;
    } finally { db.close(); }
  }
  private originalResumeRegistration(physical: PhysicalWorkspace, threadId: string): TeamWorkspaceRegistration | undefined {
    if (resolvePhysicalWorkspace(physical.canonicalRoot).physicalId !== physical.physicalId) throw Error("team_original_resume_workspace_changed");
    const row = this.db.prepare(`SELECT r.* FROM team_workspace_registry r JOIN team_workspace_threads t
      ON t.physical_id=r.physical_id WHERE r.physical_id=? AND t.thread_id=?`).get(physical.physicalId, threadId);
    return row ? { accountScope: this.options.accountScope, physical, workspaceId: String(row.workspace_id),
      workspaceEpoch: String(row.workspace_epoch), projectKey: String(row.project_key) } : undefined;
  }
  /** Rebind an existing logical execution in place after its OS owner stopped.
   * No new Run, source, budget, HANDOFF or execution ID is created here. */
  openForOriginalRunResume(physical: PhysicalWorkspace, target: { threadId: string; runId: string; teamId: string; reportCorrectionAttemptId?: string; reportSuccessorReceipt?: Record<string, unknown>;
    initialPlanRecovery?: TeamInitialPlanResume;
    reviewCorrection?: import("./team-review-correction").TeamReviewCorrectionControl;
    reviewCorrectionSuccessor?: import("./team-report-successor").TeamReportSuccessorControl;
    acceptedReviewReport?: import("./team-accepted-review-report").TeamAcceptedReviewReportControl;
    reportedRoleResultRecovery?: { candidate: TeamReportedRoleCandidate; run: Record<string, unknown>; savedResultReceipt?:string };
    roleNotForwardedRecovery?: import("./team-not-forwarded-recovery").TeamNotForwardedRecoveryControl;
    roleCompletedResponseRecovery?: import("./team-completed-response-delivery").TeamCompletedResponseControl;
    reportRejection?: { reportDigest: string; status: 422; bodyRaw: string }; systemPauseResume?:{proof:TeamSystemPauseResumeProof;run:Record<string,unknown>} },
    assertCurrent: () => void): { workspace: PublicTeamWorkspace; source: TeamPublicRunSourceSeed; ackCommitId: string } {
    if (this.closing) throw Error("team_workspace_registry_closed");
    assertCurrent(); [target.threadId, target.runId, target.teamId].forEach(teamIdentifier);
    if (this.active.has(physical.physicalId)) throw Error("team_workspace_session_active");
    const controllerLease = this.acquireControllerLease(physical);
    let store: TeamContextStore | undefined, token: string | undefined, adopted = false;
    try {
      const registration = this.originalResumeRegistration(physical, target.threadId);
      if (!registration) throw Error("team_original_resume_source_missing");
      const path = teamContextPaths(this.options.localAppData, this.options.accountScope, registration.workspaceId).databasePath;
      if (!existsSync(path)) throw Error("team_original_resume_source_missing");
      const db = this.options.openDatabase(path);
      try {
        const source = TeamContextStore.originalRunResumeSource(db, registration, this.clientInstanceId, target.threadId, target.runId);
        if (!source || source.identity.teamId !== target.teamId) throw Error("team_original_resume_source_mismatch");
        const assertOwnership = () => { assertCurrent(); controllerLease.assertHeld();
          if (!adopted || !token) throw Error("team_original_resume_not_attached"); this.locks.assertHeld(physical, token); };
        const file = this.options.createFile(registration, assertOwnership);
        store = new TeamContextStore(db, registration, file);
        const ackCommitId = this.assertOriginalResumeStopped(db, store, source, file, target.reportCorrectionAttemptId, target.reportRejection, target.systemPauseResume, target.roleNotForwardedRecovery, target.roleCompletedResponseRecovery, target.reportedRoleResultRecovery, target.reportSuccessorReceipt, target.reviewCorrection, target.acceptedReviewReport, target.reviewCorrectionSuccessor, target.initialPlanRecovery);
        // The global logical row is updated, never released/recreated. Its
        // original token/execution/owner remain the business execution identity.
        token = sqliteTransaction(this.lockDB, () => {
          assertCurrent(); controllerLease.assertHeld();
          const row = this.lockDB.prepare("SELECT * FROM team_physical_locks WHERE physical_id=?").get(physical.physicalId);
          const proof = this.lockDB.prepare("SELECT * FROM team_physical_controller_proof WHERE physical_id=?").get(physical.physicalId);
          if (!row || !proof || row.owner_hash !== this.options.accountScope || row.execution_hash !== teamBytesDigest(source.identity.clientTurnId)
            || !["held", "needs_reconciliation"].includes(String(row.status)) || proof.protocol !== "physical-controller-lease/v1"
            || proof.token !== row.token || proof.controller_instance !== row.controller_instance
            || proof.lease_instance === controllerLease.controllerInstanceId) throw Error("team_original_resume_lock_unproven");
          this.lockDB.prepare("UPDATE team_physical_locks SET controller_instance=?,status='held' WHERE physical_id=? AND token=? AND controller_instance=?")
            .run(this.controllerInstanceId, physical.physicalId, row.token, row.controller_instance);
          this.lockDB.prepare("UPDATE team_physical_controller_proof SET controller_instance=?,lease_instance=? WHERE physical_id=? AND token=? AND controller_instance=?")
            .run(this.controllerInstanceId, controllerLease.controllerInstanceId, physical.physicalId, row.token, row.controller_instance);
          this.locks.assertHeld(physical, String(row.token));
          return String(row.token);
        });
        adopted = true; assertOwnership();
        if(target.initialPlanRecovery)resumeInitialPlanPause(db,store,source,file,target.initialPlanRecovery);
        if(target.reportedRoleResultRecovery?.savedResultReceipt){
          const id=target.reportedRoleResultRecovery.candidate.attemptId;
          const fact=parseTeamJSON(String(db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(id)!.state_json)) as unknown as TeamRoleAttempt;
          new TeamRoleAttemptStore(db,fact.scope,new TeamProtectedGrantStore(db)).adoptStoppedDeliveredResult(id,target.reportedRoleResultRecovery.savedResultReceipt);
        }
        if(target.systemPauseResume){
          const journal=store.handoffAckRecoveryJournal(this.clientInstanceId,source.identity.threadId);
          if(journal.stopped(source.runId!))journal.resumeSystemPause(target.systemPauseResume.proof,journal.get(ackCommitId)!,target.systemPauseResume.run,file);
        }
        const shared: SharedWorkspace = { physical, executionId: source.identity.clientTurnId, token, store, file, controllerLease,
          leases: new Map(), unreconciled: new Set(), cleanups: new Set() };
        this.active.set(physical.physicalId, shared);
        return { workspace: this.lease(shared, source.identity.clientTurnId, assertCurrent), source, ackCommitId };
      } catch (error) { if (!store) db.close(); throw error; }
    } catch (error) {
      try { store?.close(); if (adopted && token) this.locks.freeze(physical, token); }
      finally { controllerLease.release(); }
      throw error;
    }
  }
  private assertOriginalResumeStopped(db: TeamSqliteDatabase, store: TeamContextStore, source: TeamPublicRunSourceSeed,
    file: InitialTeamHandoffFile, reportCorrectionAttemptId?: string, reportRejection?: { reportDigest: string; status: 422; bodyRaw: string },
    systemPauseResume?:{proof:TeamSystemPauseResumeProof;run:Record<string,unknown>},
    notForwarded?: import("./team-not-forwarded-recovery").TeamNotForwardedRecoveryControl,
    completedResponse?: import("./team-completed-response-delivery").TeamCompletedResponseControl,
    reportedRole?: { candidate: TeamReportedRoleCandidate; run: Record<string, unknown>; savedResultReceipt?:string }, reportSuccessorReceipt?: Record<string, unknown>,
    reviewCorrection?: import("./team-review-correction").TeamReviewCorrectionControl, acceptedReviewReport?: import("./team-accepted-review-report").TeamAcceptedReviewReportControl,
    reviewCorrectionSuccessor?: import("./team-report-successor").TeamReportSuccessorControl, initialPlanRecovery?:TeamInitialPlanResume): string {
    if(initialPlanRecovery&&(reportCorrectionAttemptId||reportRejection||systemPauseResume||notForwarded||completedResponse||reportedRole||reportSuccessorReceipt||reviewCorrection||acceptedReviewReport||reviewCorrectionSuccessor))throw Error("team_initial_plan_resume_unproven");
    if (reviewCorrectionSuccessor && (!reviewCorrection || reviewCorrectionSuccessor.attemptId !== reviewCorrection.attemptId)) throw Error("team_review_correction_control_invalid");
    if (acceptedReviewReport && (reviewCorrection || reportedRole || completedResponse || notForwarded || systemPauseResume || reportCorrectionAttemptId)) throw Error("team_review_correction_control_invalid");
    if (reviewCorrection && (reportedRole || completedResponse || notForwarded || systemPauseResume || reportCorrectionAttemptId)) throw Error("team_review_correction_control_invalid");
    if (reportSuccessorReceipt && (!reportCorrectionAttemptId || reportRejection || systemPauseResume)) throw Error("team_report_successor_control_invalid");
    if (notForwarded && (systemPauseResume || reportCorrectionAttemptId)) throw Error("team_not_forwarded_control_invalid");
    if (completedResponse && (notForwarded || systemPauseResume || reportCorrectionAttemptId)) throw Error("team_completed_response_control_invalid");
    if (reportedRole && (completedResponse || notForwarded || systemPauseResume || reportCorrectionAttemptId
      || reportedRole.candidate.runId !== source.runId || reportedRole.run.project_id !== source.projectId)) throw Error("team_reported_role_candidate_unverified");
    for (const sql of [
      "SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1",
      "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1",
      "SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1",
      "SELECT 1 FROM team_context_submissions WHERE state!='accepted' LIMIT 1",
      "SELECT 1 FROM team_mode_transition_intents WHERE state!='committed' LIMIT 1",
      "SELECT 1 FROM team_history_import_intents WHERE state!='committed' LIMIT 1",
    ]) if (db.prepare(sql).get()) throw Error("team_original_resume_unresolved_facts");
    if(initialPlanRecovery)return assertInitialPlanLocal(db,store,source,file,initialPlanRecovery);
    this.assertImageReports(db, store.registration);
    let correctionFound = false;
    if (db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_role_attempts'").get()) {
      const grants = new TeamProtectedGrantStore(db), r = store.registration;
      for (const row of db.prepare("SELECT state_json FROM team_role_attempts").all()) {
        const fact = parseTeamJSON(String(row.state_json)) as unknown as TeamRoleAttempt, scope = fact.scope;
        if (!scope || scope.accountScope !== r.accountScope || scope.physicalWorkspaceId !== r.physical.physicalId
          || scope.workspaceId !== r.workspaceId || scope.workspaceEpoch !== r.workspaceEpoch
          || scope.projectKey !== r.projectKey || scope.clientInstanceId !== this.clientInstanceId) throw Error("team_original_resume_role_scope_changed");
        const attempts = new TeamRoleAttemptStore(db, scope, grants);
        if (acceptedReviewReport?.attemptId === fact.id) {
          if (fact.seed.runId !== source.runId) throw Error("team_accepted_review_scope_changed");
          verifyTeamAcceptedReviewReportControl(acceptedReviewReport, fact, attempts.inspectStoppedAcceptedReview(fact.id)); correctionFound = true;
        } else if (reviewCorrection?.attemptId === fact.id) {
          if (fact.seed.runId !== source.runId) throw Error("team_review_correction_scope_changed");
          const terminal = reviewCorrectionSuccessor
            ? attempts.assertReportSuccessorReentry(fact.id, reviewCorrectionSuccessor.receipt).reviewCorrection!.previous.terminal
            : attempts.inspectStoppedReviewCandidate(fact.id);
          verifyTeamReviewCorrectionControl(reviewCorrection, fact, terminal);
          correctionFound = true;
        } else if (reportedRole?.candidate.attemptId === fact.id) {
          const saved=reportedRole.savedResultReceipt?attempts.inspectStoppedDeliveredResult(fact.id,reportedRole.savedResultReceipt):undefined;
          if(!saved)attempts.assertStoppedReportAcknowledged(fact.id);
          assertReportedRoleCandidate(reportedRole.candidate, saved??fact, reportedRole.run);
          correctionFound = true;
        } else if (completedResponse?.attemptId === fact.id) {
          if (fact.seed.runId !== source.runId) throw Error("team_completed_response_scope_changed");
          if(completedResponse.deliveredRejection)attempts.assertDeliveredRejectionStopped(fact.id,completedResponse.completedResponse,completedResponse.deliveredRejection,completedResponse.preparedPredecessor);
          else if(completedResponse.activeResume)attempts.assertActiveCompletedResponseStopped(fact.id,completedResponse.completedResponse);else attempts.assertCompletedResponseStopped(fact.id, completedResponse.completedResponse, completedResponse.ordinary, completedResponse.reconciled); correctionFound = true;
        } else if (notForwarded?.attemptId === fact.id) {
          if (fact.seed.runId !== source.runId) throw Error("team_not_forwarded_scope_changed");
          if (notForwarded.resumePreparedGrantId) attempts.assertNotForwardedPreparedStopped(fact.id, notForwarded.receipt, notForwarded.resumePreparedGrantId);
          else attempts.assertNotForwardedStopped(fact.id, notForwarded.receipt);
          correctionFound = true;
        } else if (reportCorrectionAttemptId === fact.id) {
          if (fact.seed.runId !== source.runId) throw Error("team_report_correction_scope_changed");
          // Trusted one-shot control carries the original complete observation;
          // this method runs only under this physical workspace's OS lease.
          if (reportRejection) attempts.recordReportRejected(fact.id, reportRejection.reportDigest, reportRejection.status, reportRejection.bodyRaw);
          if (reportSuccessorReceipt) attempts.assertReportSuccessorReentry(fact.id, reportSuccessorReceipt);
          else attempts.assertReportCorrectionStopped(fact.id); correctionFound = true;
        } else attempts.assertStoppedReportAcknowledged(fact.id);
      }
    }
    if (reportCorrectionAttemptId && !correctionFound) throw Error("team_report_correction_unverified");
    if (notForwarded && !correctionFound) throw Error("team_not_forwarded_unverified");
    if (completedResponse && !correctionFound) throw Error("team_completed_response_unverified");
    if (reportedRole && !correctionFound) throw Error("team_reported_role_candidate_unverified");
    if (reviewCorrection && !correctionFound) throw Error("team_review_correction_unverified");
    if (acceptedReviewReport && !correctionFound) throw Error("team_accepted_review_report_unverified");
    const journal = store.handoffAckRecoveryJournal(this.clientInstanceId, source.identity.threadId);
    if (journal.pending(source.runId!).length || journal.stopped(source.runId!)&&!systemPauseResume&&!notForwarded&&!completedResponse&&!reportSuccessorReceipt) throw Error("team_original_resume_ack_pending_or_stopped");
    if ((notForwarded || completedResponse || reportSuccessorReceipt) && db.prepare("SELECT 1 FROM team_handoff_ack_stops WHERE run_id=? AND thread_id=? AND reason!='pause'").get(source.runId, source.identity.threadId))
      throw Error("team_not_forwarded_pause_unproven");
    const rows = db.prepare("SELECT commit_id FROM team_handoff_ack_recovery WHERE run_id=? AND thread_id=? ORDER BY rowid DESC")
      .all(source.runId, source.identity.threadId);
    const checkpoint = rows.map(row => journal.get(String(row.commit_id))!)
      .find(value => reportedRole
        ? ["plan","role_result"].includes(value.identity.candidateKind) && value.identity.contextReceiptId === reportedRole.candidate.baseReceiptId
        : value.identity.candidateKind === (reportCorrectionAttemptId || notForwarded || completedResponse && !completedResponse.ordinary ? "plan" : "role_result"));
    if (!checkpoint || checkpoint.state !== "acked") throw Error("team_original_resume_ack_missing");
    if (checkpoint.identity.authGeneration ? store.authRevoked(checkpoint.identity.authGeneration)
      : db.prepare("SELECT 1 FROM team_auth_tombstones LIMIT 1").get()) throw Error("team_original_resume_authorization_revoked");
    // Local proof only; the session must repeat prove against fresh run_get
    // under normal execution authorization before coordinator/dispatch work.
    journal.proveAcknowledgedChain(checkpoint, { id: source.runId, session_id: source.identity.threadId, client_instance_id: this.clientInstanceId,
      workspace_id: store.registration.workspaceId, workspace_epoch: store.registration.workspaceEpoch }, file);
    return checkpoint.identity.commitId;
  }
  /** Metadata binding has its own lifecycle. It cannot create HANDOFF, acquire
   * an execution lock, recover old tools or start a run. */
  async bindRegisteredProject(input: { physical: PhysicalWorkspace; teamId: string; projectId: string;
    transport: TeamControlTransport; assertCurrent(): void; signal: AbortSignal }): Promise<string> {
    const { physical } = input;
    const check = () => { input.signal.throwIfAborted(); input.assertCurrent();
      if (this.closing) throw Error("team_workspace_registry_closed"); };
    check();
    if (this.active.has(physical.physicalId)) throw Error("team_workspace_session_active");
    const lease = this.acquireControllerLease(physical);
    let store: TeamContextStore | undefined;
    try {
      const current = () => { check(); lease.assertHeld();
        if (resolvePhysicalWorkspace(physical.canonicalRoot).physicalId !== physical.physicalId) throw Error("team_workspace_identity_changed");
        if (this.locks.occupied(physical)) throw Error("team_workspace_occupied"); };
      current();
      const registration = this.workspaceRegistration(physical, false);
      store = TeamContextStore.open(this.options.localAppData, registration, this.options.openDatabase,
        new ReadOnlyTeamHandoffFile(join(physical.canonicalRoot, ".aiopentool", "HANDOFF.json")));
      return await bindRegisteredTeamProject({ ...input, store, clientInstanceId: this.clientInstanceId,
        confirmed: true, assertCurrent: current });
    } finally { try { store?.close(); } finally { lease.release(); } }
  }
  private workspaceRegistration(physical: PhysicalWorkspace, requireExisting: boolean): TeamWorkspaceRegistration {
    return sqliteTransaction(this.db, () => {
      let row = this.db.prepare("SELECT * FROM team_workspace_registry WHERE physical_id=?").get(physical.physicalId);
      if (!row) {
        if (requireExisting) throw new Error("team_return_workspace_missing");
        const manifest = readTeamProjectManifest(physical);
        let projectKey: string = manifest?.projectKey ?? randomUUID();
        const path = join(physical.canonicalRoot, ".aiopentool", "HANDOFF.json");
        try { if (statSync(path).size > 4 * 1024 * 1024) throw new Error("team_handoff_too_large");
          const handoffKey = validateTeamHandoff(new TextDecoder("utf8", { fatal: true }).decode(readFileSync(path))).projectKey;
          if (typeof handoffKey !== "string") throw new Error("team_public_project_key_mismatch");
          projectKey = handoffKey;
          if (manifest && manifest.projectKey !== projectKey) throw new Error("team_public_project_key_mismatch");
        } catch (error) { if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error; }
        row = { workspace_id: randomUUID(), workspace_epoch: randomUUID(), project_key: projectKey };
        this.db.prepare("INSERT INTO team_workspace_registry VALUES(?,?,?,?)").run(physical.physicalId,row.workspace_id,row.workspace_epoch,row.project_key);
      }
      return { accountScope: this.options.accountScope, workspaceId: String(row.workspace_id), workspaceEpoch: String(row.workspace_epoch), projectKey: String(row.project_key), physical };
    });
  }
  open(physical: PhysicalWorkspace, executionId: string, assertScope: () => void, requireExisting = false, nativeThreadId?: string,
    returnThreadId?: string, recoveryExecutionId = executionId): PublicTeamWorkspace {
    if (this.closing) throw new Error("team_workspace_registry_closed");
    assertScope();
    if (nativeThreadId !== undefined) teamIdentifier(nativeThreadId);
    if (this.active.has(physical.physicalId)) throw new Error("team_workspace_session_active");
    const controllerLease = this.acquireControllerLease(physical);
    let token: string;
    try {
      if (returnThreadId && requireExisting && this.locks.hasRecoveryCandidate(physical, this.options.accountScope, recoveryExecutionId)) {
        this.locks.releaseRecovered(physical, this.options.accountScope, recoveryExecutionId, controllerLease,
          () => this.verifyStoppedDirectReturn(physical, returnThreadId, recoveryExecutionId, assertScope));
      }
      if (returnThreadId && requireExisting && !this.locks.occupied(physical)) {
        this.admitDirectReturnLease(physical, returnThreadId, executionId, assertScope);
      }
      token = this.locks.acquire(physical, this.options.accountScope, executionId, controllerLease);
    }
    catch (error) { controllerLease.release(); throw error; }
    const assertOwnership = () => { assertScope(); controllerLease.assertHeld(); this.locks.assertHeld(physical, token); };
    let store: TeamContextStore | undefined;
    try {
      const registration = this.workspaceRegistration(physical, requireExisting);
      const file = this.options.createFile(registration, assertOwnership);
      if (!requireExisting) file.ensureProjectDocuments?.(registration.projectKey);
      if (requireExisting && !existsSync(teamContextPaths(this.options.localAppData, this.options.accountScope, registration.workspaceId).databasePath)) throw new Error("team_return_journal_missing");
      store = TeamContextStore.open(this.options.localAppData, registration, this.options.openDatabase, file);
      if (file.read() === null) {
        if (requireExisting) throw new Error("team_return_handoff_missing");
        const commitId = randomUUID(), content = { schema_version: 1, project_key: registration.projectKey, state_epoch: randomUUID(), revision: 0, last_commit_id: commitId };
        const raw = JSON.stringify({ ...content, payload_digest: teamHandoffDigest(JSON.stringify(content)) });
        if (file.createIfAbsent(commitId, raw) !== "applied" || file.inspectCommit(commitId) !== "durably_applied") throw new Error("team_handoff_initialization_unverified");
      }
      if (validateTeamHandoff(file.read()!).projectKey !== registration.projectKey) throw new Error("team_public_project_key_mismatch");
      if (nativeThreadId !== undefined) {
        this.db.prepare("INSERT OR IGNORE INTO team_workspace_threads VALUES(?,?)").run(physical.physicalId, nativeThreadId);
        this.lockDB.prepare("INSERT OR IGNORE INTO team_direct_return_hints VALUES(?,?,?)").run(this.options.accountScope, physical.physicalId, nativeThreadId);
      }
      const shared: SharedWorkspace = { physical, executionId, token, store, file, controllerLease, leases: new Map(), unreconciled: new Set(), cleanups: new Set() };
      this.active.set(physical.physicalId, shared);
      return this.lease(shared, executionId, assertScope);
    } catch (error) { try { store?.close(); this.locks.freeze(physical, token); } finally { controllerLease.release(); } throw error; }
  }
  /** Recover only an existing, completed team source for the exact physical
   * workspace/thread. An ordinary direct thread must not initialize HANDOFF,
   * register a workspace or create its journal merely to test for team state.
   * The caller retains this lease across the native transaction and server ACK. */
  openForDirectReturn(physical: PhysicalWorkspace, threadId: string, executionId: string,
    assertScope: () => void): PublicTeamWorkspace | undefined {
    assertScope(); teamIdentifier(threadId); teamIdentifier(executionId);
    // Trust only a prior host team admission. A broken journal in this folder
    // must not capture another direct thread merely because paths coincide.
    if (!this.db.prepare("SELECT 1 FROM team_workspace_threads WHERE physical_id=? AND thread_id=?").get(physical.physicalId, threadId)) return undefined;
    const active = this.active.get(physical.physicalId);
    if (active) {
      if (active.store.hasPublicRunSource(threadId)) throw new Error("team_workspace_session_active");
      return undefined;
    }
    const row = this.db.prepare("SELECT * FROM team_workspace_registry WHERE physical_id=?").get(physical.physicalId);
    if (!row) return undefined;
    const path = teamContextPaths(this.options.localAppData, this.options.accountScope, String(row.workspace_id)).databasePath;
    if (!existsSync(path)) throw new Error("team_return_journal_missing");
    let recoveryExecutionId: string | undefined;
    const db = this.options.openDatabase(path);
    try {
      const owner = db.prepare("SELECT * FROM team_workspace WHERE singleton=1").get();
      if (!owner || owner.account_scope !== this.options.accountScope || owner.physical_id !== physical.physicalId
        || owner.workspace_id !== row.workspace_id || owner.workspace_epoch !== row.workspace_epoch
        || owner.project_key !== row.project_key) throw new Error("team_return_workspace_mismatch");
      assertScope();
      if (!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_public_run_sources'").get()
        || !db.prepare("SELECT 1 FROM team_public_run_sources WHERE thread_id=? AND completed_json IS NOT NULL LIMIT 1").get(threadId)) return undefined;
      const journal = new TeamDirectReturnJournal(db, { accountScope: this.options.accountScope, physical,
        workspaceId: String(row.workspace_id), workspaceEpoch: String(row.workspace_epoch), projectKey: String(row.project_key) }, false);
      const pending = journal.pending(threadId), prior = pending ?? journal.latest(threadId), lease = journal.lease(threadId);
      // A crash may occur after the final ACK/journal commit but before lock
      // release or the original direct send. Only its exact old lock qualifies.
      if (pending) executionId = pending.seed.transitionId;
      if (prior && this.locks.hasRecoveryCandidate(physical, this.options.accountScope, prior.seed.transitionId)) recoveryExecutionId = prior.seed.transitionId;
      else if (lease && this.locks.hasRecoveryCandidate(physical, this.options.accountScope, lease.executionId)) recoveryExecutionId = lease.executionId;
    } finally { db.close(); }
    assertScope();
    const workspace = this.open(physical, executionId, assertScope, true, undefined, threadId, recoveryExecutionId);
    try {
      workspace.assertWriteOwnership();
      const registration = workspace.store.registration;
      const sources = workspace.store.completedPublicRunSources({ accountScope: this.options.accountScope,
        workspaceId: registration.workspaceId, workspaceEpoch: registration.workspaceEpoch,
        clientInstanceId: this.clientInstanceId, threadId });
      workspace.assertWriteOwnership();
      if (!sources.length) throw new Error("team_return_source_changed");
      return workspace;
    } catch (error) { workspace.close(false); throw error; }
  }
  private admitDirectReturnLease(physical: PhysicalWorkspace, threadId: string, executionId: string, assertScope: () => void): void {
    assertScope();
    const row = this.db.prepare("SELECT * FROM team_workspace_registry WHERE physical_id=?").get(physical.physicalId);
    if (!row) throw new Error("team_return_workspace_missing");
    const registration = { accountScope: this.options.accountScope, physical, workspaceId: String(row.workspace_id), workspaceEpoch: String(row.workspace_epoch), projectKey: String(row.project_key) };
    const path = teamContextPaths(this.options.localAppData, this.options.accountScope, registration.workspaceId).databasePath;
    if (!existsSync(path)) throw new Error("team_return_journal_missing");
    const db = this.options.openDatabase(path);
    try {
      const owner = db.prepare("SELECT * FROM team_workspace WHERE singleton=1").get();
      if (!owner || owner.account_scope !== registration.accountScope || owner.physical_id !== physical.physicalId
        || owner.workspace_id !== registration.workspaceId || owner.workspace_epoch !== registration.workspaceEpoch || owner.project_key !== registration.projectKey) throw new Error("team_return_workspace_mismatch");
      new TeamDirectReturnJournal(db, registration).admitLease({ version: 1, executionId, phase: "admitted",
        scope: { accountScope: registration.accountScope, workspaceId: registration.workspaceId, workspaceEpoch: registration.workspaceEpoch,
          clientInstanceId: this.clientInstanceId, threadId } });
      assertScope();
    } finally { db.close(); }
  }
  /** A return transaction has no role executor of its own. Reclaim only its
   * exact original execution with an OS lease, retaining every unfinished
   * native/network claim. Other role/tool/handoff work still blocks recovery. */
  private verifyStoppedDirectReturn(physical: PhysicalWorkspace, threadId: string, executionId: string, assertScope: () => void): boolean {
    assertScope();
    const row = this.db.prepare("SELECT * FROM team_workspace_registry WHERE physical_id=?").get(physical.physicalId);
    if (!row) return false;
    const registration = { accountScope: this.options.accountScope, physical, workspaceId: String(row.workspace_id), workspaceEpoch: String(row.workspace_epoch), projectKey: String(row.project_key) };
    const path = teamContextPaths(this.options.localAppData, this.options.accountScope, registration.workspaceId).databasePath;
    if (!existsSync(path)) return false;
    const db = this.options.openDatabase(path);
    try {
      const owner = db.prepare("SELECT * FROM team_workspace WHERE singleton=1").get();
      if (!owner || owner.account_scope !== registration.accountScope || owner.physical_id !== physical.physicalId
        || owner.workspace_id !== registration.workspaceId || owner.workspace_epoch !== registration.workspaceEpoch || owner.project_key !== registration.projectKey) return false;
      const journal = new TeamDirectReturnJournal(db, registration, false), pending = journal.pending(threadId), checkpoint = pending ?? journal.latest(threadId), lease = journal.lease(threadId);
      const exactCheckpoint = checkpoint?.seed.transitionId === executionId && checkpoint.seed.scope.clientInstanceId === this.clientInstanceId;
      const exactLease = lease?.executionId === executionId && lease.scope.clientInstanceId === this.clientInstanceId;
      if ((!exactCheckpoint && !exactLease) || pending && pending.seed.transitionId !== executionId) return false;
      const checks: Array<[string, unknown[]]> = [
        ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') AND (operation_id!=? OR execution_id!=?) LIMIT 1", [pending ? "mode-boundary:" + teamBytesDigest(executionId) : "", executionId]],
        ["SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1", []],
        ["SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1", []],
        ["SELECT 1 FROM team_context_submissions WHERE state!='accepted' AND idempotency_key!=? LIMIT 1", [pending ? "return-context:" + teamBytesDigest(executionId) : ""]],
        ["SELECT 1 FROM team_mode_transition_intents WHERE state!='committed' AND transition_id!=? LIMIT 1", [pending ? executionId : ""]],
        ["SELECT 1 FROM team_history_import_intents WHERE state!='committed' AND import_id!=? LIMIT 1", [pending ? pending.seed.historyImportId : ""]],
        ["SELECT 1 FROM team_direct_return_checkpoints WHERE state='prepared' AND transition_id!=? LIMIT 1", [executionId]],
      ];
      if (checks.some(([sql, values]) => db.prepare(sql).get(...values))) return false;
      this.assertImageReports(db, registration);
      if (db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_role_attempts'").get()) {
        const grants = new TeamProtectedGrantStore(db);
        for (const row of db.prepare("SELECT state_json FROM team_role_attempts").all()) {
          const fact = parseTeamJSON(String(row.state_json)) as unknown as TeamRoleAttempt, scope = fact.scope;
          if (!scope || scope.accountScope !== registration.accountScope || scope.physicalWorkspaceId !== physical.physicalId
            || scope.workspaceId !== registration.workspaceId || scope.workspaceEpoch !== registration.workspaceEpoch
            || scope.projectKey !== registration.projectKey || scope.clientInstanceId !== this.clientInstanceId) return false;
          new TeamRoleAttemptStore(db, scope, grants).assertStoppedReportAcknowledged(fact.id);
        }
      }
      assertScope(); return true;
    } finally { db.close(); }
  }
  /** A lost grant reply before claim has no role to reconcile. A new OS lease
   * and exact durable source/secret/no-execution proof permit only reopening
   * that original public turn. Claimed/unknown paths stay unchanged. */
  /** Reopen only the original evaluation send with zero local execution facts.
   * The remote run may already exist: the original start identity reconciles it.
   * This never marks a business task completed or authorizes another run. */
  recoverEvaluationStart(binding: PublicTeamBinding, authGeneration: string, assertScope: () => void): boolean {
    assertScope();
    const physical = binding.physical;
    if (this.active.has(physical.physicalId) || !this.locks.hasRecoveryCandidate(physical, this.options.accountScope, binding.clientTurnId)) return false;
    if (binding.ownerScope.accountScope !== this.options.accountScope) throw Error("team_evaluation_recovery_scope_changed");
    const registered = this.db.prepare("SELECT * FROM team_workspace_registry WHERE physical_id=?").get(physical.physicalId);
    if (!registered) return false;
    const path = teamContextPaths(this.options.localAppData, this.options.accountScope, String(registered.workspace_id)).databasePath;
    if (!existsSync(path)) return false;
    const lease = this.acquireControllerLease(physical);
    let db: TeamSqliteDatabase | undefined;
    try {
      const check = () => { assertScope(); lease.assertHeld(); binding.assertNativeCapability?.();
        if (resolvePhysicalWorkspace(physical.canonicalRoot).physicalId !== physical.physicalId) throw Error("team_evaluation_recovery_scope_changed"); };
      check(); db = this.options.openDatabase(path);
      if (!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_evaluation_starts'").get()) return false;
      const registration: TeamWorkspaceRegistration = { accountScope:this.options.accountScope, workspaceId:String(registered.workspace_id),
        workspaceEpoch:String(registered.workspace_epoch),projectKey:String(registered.project_key),physical };
      const file = this.options.createFile(registration,check), store = new TeamContextStore(db,registration,file);
      const identity = {accountScope:this.options.accountScope,workspaceId:registration.workspaceId,workspaceEpoch:registration.workspaceEpoch,
        clientInstanceId:this.clientInstanceId,threadId:binding.threadId,nativeTurnId:binding.nativeTurnId,clientTurnId:binding.clientTurnId,teamId:binding.model.slice(5)};
      if (!store.publicRunSourceSeed(identity)) return false;
      const journal = store.preparePublicEvaluation(identity);
      if (!journal) return false;
      const verify = () => {
        check();
        const source = store.publicRunSourceSeed(identity);
        if (!source || source.inputRaw !== JSON.stringify(binding.input) || store.authRevoked(authGeneration) || !journal.pendingStart()) return false;
        const envelope = source.initialContext && parseTeamJSON(source.initialContext.rawBody) as Record<string,unknown>;
        const handoff = envelope?.handoff as Record<string,unknown> | undefined;
        if (!handoff || file.read() !== handoff.content || handoff.file_digest !== teamBytesDigest(String(handoff.content))) return false;
        for (const table of ["team_role_attempts","team_image_role_attempts","team_operations","team_operation_admissions",
          "team_model_transport","team_model_responses","team_role_threads","team_owned_history_items","team_provider_history",
          "team_visual_operation_starts","team_protected_grants","team_grant_requests","team_dispatch_inbox_records",
          "team_native_history_apply_claims","team_mode_transition_intents","team_history_import_intents"]) {
          if (db!.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name=?").get(table)
            && db!.prepare(`SELECT 1 FROM ${table} LIMIT 1`).get()) return false;
        }
        return !db!.prepare("SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1").get()
          && !db!.prepare("SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1").get()
          && !db!.prepare("SELECT 1 FROM team_context_submissions WHERE state!='accepted' LIMIT 1").get()
          && !db!.prepare("SELECT 1 FROM team_public_run_sources WHERE client_turn_id!=? AND completed_json IS NULL LIMIT 1").get(binding.clientTurnId);
      };
      if (!verify() || !sqliteTransaction(db, () => this.locks.releaseRecovered(physical,this.options.accountScope,binding.clientTurnId,lease,verify)))
        throw Error("team_evaluation_start_reconciliation_required");
      return true;
    } finally { try { db?.close(); } finally { lease.release(); } }
  }
  async recoverUnstartedGrant(binding: PublicTeamBinding, authGeneration: string, transport: TeamControlTransport,
    assertScope: () => void, signal: AbortSignal): Promise<TeamUnstartedRunFence | undefined> {
    assertScope(); signal.throwIfAborted();
    const physical = binding.physical;
    if (this.active.has(physical.physicalId) || !this.locks.hasRecoveryCandidate(physical, this.options.accountScope, binding.clientTurnId)) return undefined;
    if (binding.ownerScope.accountScope !== this.options.accountScope) throw Error("team_unstarted_grant_recovery_required");
    const row = this.db.prepare("SELECT * FROM team_workspace_registry WHERE physical_id=?").get(physical.physicalId);
    if (!row) return undefined;
    const path = teamContextPaths(this.options.localAppData, this.options.accountScope, String(row.workspace_id)).databasePath;
    if (!existsSync(path)) return undefined;
    const lease = this.acquireControllerLease(physical);
    let db: TeamSqliteDatabase | undefined;
    try {
      const check = () => { assertScope(); signal.throwIfAborted(); lease.assertHeld(); binding.assertNativeCapability?.();
        if (resolvePhysicalWorkspace(physical.canonicalRoot).physicalId !== physical.physicalId) throw Error("team_unstarted_grant_recovery_required"); };
      check(); db = this.options.openDatabase(path);
      const registration: TeamWorkspaceRegistration = { accountScope: this.options.accountScope, workspaceId: String(row.workspace_id),
        workspaceEpoch: String(row.workspace_epoch), projectKey: String(row.project_key), physical };
      const file = new ReadOnlyTeamHandoffFile(join(physical.canonicalRoot, ".aiopentool", "HANDOFF.json"));
      const store = new TeamContextStore(db, registration, file);
      const proof = unstartedTeamGrantProof({ db, store, identity: { accountScope: this.options.accountScope,
        workspaceId: registration.workspaceId, workspaceEpoch: registration.workspaceEpoch, clientInstanceId: this.clientInstanceId,
        threadId: binding.threadId, nativeTurnId: binding.nativeTurnId, clientTurnId: binding.clientTurnId, teamId: binding.model.slice(5) },
        inputRaw: JSON.stringify(binding.input), authGeneration, readHandoff: () => file.read(), assertCurrent: check });
      if (!proof.verify()) throw Error("team_unstarted_grant_recovery_required");
      const bounded = AbortSignal.any([signal, AbortSignal.timeout(5000)]);
      let rejectAbort!: () => void;
      const aborted = new Promise<never>((_, reject) => { rejectAbort = () => reject(Error("team_unstarted_grant_recovery_aborted")); bounded.addEventListener("abort", rejectAbort, { once: true }); });
      let response;
      try {
        response = await Promise.race([typedTeamClient({ teamContextCapabilities: async () => { check(); const result = await transport.teamContextCapabilities(); check(); return result; },
          teamControl: (request, requestSignal) => { check(); bounded.throwIfAborted(); return transport.teamControl(request, requestSignal); } })("run_get", undefined, { runId: proof.scope.runId }, bounded), aborted]);
      } finally { bounded.removeEventListener("abort", rejectAbort); }
      check(); bounded.throwIfAborted();
      const payload = parseDispatchJSON(new TextDecoder("utf-8", { fatal: true }).decode(response.body)) as Record<string, unknown>, run = payload.data as Record<string, unknown>, s = proof.scope;
      const task = Array.isArray(run?.tasks) ? (run.tasks as Record<string, unknown>[]).find(task => task.id === proof.taskId) : undefined;
      if (response.status !== 200 || payload.success !== true || !run || run.id !== s.runId || run.state !== "running"
        || run.project_id !== s.projectId || run.client_instance_id !== s.clientInstanceId || run.session_id !== s.sessionId
        || run.workspace_id !== s.workspaceId || run.workspace_epoch !== s.workspaceEpoch || run.version !== s.runVersion || run.worker_epoch !== s.workerEpoch
        || !task || !["ready", "running"].includes(String(task.state))
        || task.version !== String(BigInt(proof.taskRevision) + (task.state === "running" ? 1n : 0n))) throw Error("team_unstarted_grant_remote_changed");
      const released = sqliteTransaction(db, () => this.locks.releaseRecovered(physical, this.options.accountScope, binding.clientTurnId, lease, proof.verify));
      if (!released) throw Error("team_unstarted_grant_recovery_required");
      return { runId: s.runId, runVersion: s.runVersion, workerEpoch: s.workerEpoch, taskId: proof.taskId, taskRevision: proof.taskRevision };
    } finally { try { db?.close(); } finally { lease.release(); } }
  }
  /** Reconcile complete reports without initializing HANDOFF, renewing grants
   * or launching roles. Only the same original execution may release a stale
   * logical lock after obtaining a new OS lease and verifying all stopped facts.
   * Historical authGeneration stays bound; current scope gates every I/O. */
  async recoverCompletedReports(physical: PhysicalWorkspace, threadId: string, transport: TeamControlTransport,
    assertScope: () => void, signal: AbortSignal, originalExecutionId?: string, expectedAuthGeneration?: number,
    originalAck?: TeamOriginalHandoffAckRecovery, savedResultsOnly = false): Promise<number> {
    assertScope(); signal.throwIfAborted(); teamIdentifier(threadId);
    if (this.active.has(physical.physicalId)) {
      if (savedResultsOnly) throw Error("team_workspace_session_active");
      if (originalAck?.onlyOriginalAck) throw Error("team_workspace_session_active");
      return 0;
    }
    const registration = this.db.prepare("SELECT * FROM team_workspace_registry WHERE physical_id=?").get(physical.physicalId);
    if (!registration) return 0;
    const path = teamContextPaths(this.options.localAppData, this.options.accountScope, String(registration.workspace_id)).databasePath;
    if (!existsSync(path)) throw new Error("team_role_recovery_journal_missing");
    const controllerLease = this.acquireControllerLease(physical);
    try {
    const db = this.options.openDatabase(path);
    try {
      const owner = db.prepare("SELECT * FROM team_workspace WHERE singleton=1").get();
      if (!owner || owner.account_scope !== this.options.accountScope || owner.physical_id !== physical.physicalId
        || owner.workspace_id !== registration.workspace_id || owner.workspace_epoch !== registration.workspace_epoch
        || owner.project_key !== registration.project_key) throw new Error("team_role_recovery_scope_mismatch");
      const hasRoles = !!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_role_attempts'").get();
      const hasImages = !!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_image_role_attempts'").get();
      const hasHandoffs = !!db.prepare("SELECT 1 FROM team_outbox WHERE kind='handoff_committed' AND status='pending' LIMIT 1").get()
        || !!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_visual_handoff_recoveries'").get();
      if (!hasRoles && !hasImages && !hasHandoffs) return 0;
      const mayRecoverLock = !!originalExecutionId && this.locks.hasRecoveryCandidate(physical, this.options.accountScope, originalExecutionId);
      const rows = hasRoles ? db.prepare(`SELECT a.attempt_id,a.state_json,
        EXISTS(SELECT 1 FROM team_operations o WHERE o.execution_id=json_extract(a.state_json,'$.seed.runId')
          AND json_extract(o.input_json,'$.grantId')=json_extract(a.state_json,'$.grant.binding.grantId')
          AND ((json_extract(o.input_json,'$.tool')='verify_image_assets' AND json_extract(o.input_json,'$.args.mode')='self')
            OR json_extract(o.input_json,'$.tool')='verify_task_files')) AS has_self_operations
        FROM team_role_attempts a
        JOIN team_public_run_history h ON h.run_id=json_extract(a.state_json,'$.seed.runId')
        WHERE h.thread_id=? AND (json_extract(a.state_json,'$.state')='complete' OR
          (?=1 AND a.rowid=(SELECT MAX(z.rowid) FROM team_role_attempts z JOIN team_public_run_history zh
          ON zh.run_id=json_extract(z.state_json,'$.seed.runId') WHERE zh.thread_id=? AND json_extract(z.state_json,'$.state')='report-acked'))
          OR EXISTS(SELECT 1 FROM team_operations o WHERE o.execution_id=json_extract(a.state_json,'$.seed.runId')
            AND json_extract(o.input_json,'$.grantId')=json_extract(a.state_json,'$.grant.binding.grantId')
            AND ((json_extract(o.input_json,'$.tool')='verify_image_assets' AND json_extract(o.input_json,'$.args.mode')='self')
              OR json_extract(o.input_json,'$.tool')='verify_task_files')))
        ORDER BY a.rowid`).all(threadId, mayRecoverLock ? 1 : 0, threadId) : [];
      const grants = new TeamProtectedGrantStore(db);
      let recovered = 0;
      const exactRegistration: TeamWorkspaceRegistration = { accountScope: this.options.accountScope, workspaceId: String(registration.workspace_id),
        workspaceEpoch: String(registration.workspace_epoch), projectKey: String(registration.project_key), physical };
      let selfStore: TeamContextStore | undefined;
      const factErrors: unknown[] = [];
      if (hasHandoffs && !savedResultsOnly) {
        selfStore = new TeamContextStore(db, exactRegistration, new ReadOnlyTeamHandoffFile(join(physical.canonicalRoot, ".aiopentool", "HANDOFF.json")));
        const journal = selfStore.visualHandoffRecoveryJournal(this.clientInstanceId, threadId);
        const ackJournal=selfStore.handoffAckRecoveryJournal(this.clientInstanceId,threadId);
        const file = this.options.createHandoffRecoveryFile?.(exactRegistration) ?? new ReadOnlyTeamHandoffFile(join(physical.canonicalRoot, ".aiopentool", "HANDOFF.json"));
        for (const runId of journal.recoveryRunIds().filter(id => !originalAck?.runId || id === originalAck.runId)) {
          const pending=ackJournal.pending(runId).slice(0,1);
          const observe=()=>{for(const checkpoint of pending){const saved=ackJournal.get(checkpoint.identity.commitId)!;
            originalAck?.observe?.({runId,commitId:saved.identity.commitId,state:saved.state,classification:saved.classification,nextAttemptAt:saved.nextAttemptAt});}};
          if(originalAck?.onlyOriginalAck&&!pending.length)continue;
          // The existing ledger owns the schedule across restarts. Reopening
          // prepare must not turn an hourly backoff into another immediate GET.
          if(originalAck&&pending.length&&pending.every(value=>value.nextAttemptAt>Date.now())){observe();continue;}
          const bounded = new AbortController(), cancel = () => bounded.abort(signal.reason);
          const check = () => { assertScope(); signal.throwIfAborted(); bounded.signal.throwIfAborted(); controllerLease.assertHeld(); };
          const guarded: TeamControlTransport = {
            teamContextCapabilities: async () => { check(); const v = await transport.teamContextCapabilities(); check(); return v; },
            teamControl: async (r, s) => { check(); const v = await transport.teamControl(r, s); check(); return v; },
          };
          signal.addEventListener("abort", cancel, { once: true });
          const timer = setTimeout(() => bounded.abort(Error("team_handoff_recovery_timeout")), 5000);
          let rejectAbort!: () => void;
          const stopped = new Promise<never>((_, reject) => { rejectAbort = () => reject(bounded.signal.reason); bounded.signal.addEventListener("abort", rejectAbort, { once: true }); });
          try {
            check(); const response = await Promise.race([typedTeamClient(guarded)("run_get", undefined, { runId }, bounded.signal), stopped]);
            check();
            if ([401,403].includes(response.status)) throw new TeamHandoffAckResponseError(response.status,"team_handoff_authorization_rejected");
            const payload = decodeTeamControlJSON(response), run = payload.data as Record<string, unknown>;
            if (response.status !== 200 || payload.success !== true || !run || run.id !== runId || run.session_id !== threadId
              || run.client_instance_id !== this.clientInstanceId) throw Error("team_handoff_recovery_required");
            for(const checkpoint of pending) {
              const capabilityEnabled=originalAck?.readCapability
                ? await Promise.race([originalAck.readCapability(bounded.signal),stopped]) : !!originalAck?.capabilityEnabled;
              const receiptOnly = capabilityEnabled
                && (await Promise.race([guarded.teamContextCapabilities(),stopped])).includes(TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL);
              const maySend = () => {
                check();
                return !!originalAck && receiptOnly && this.originalAckDeliveryAllowed(db,selfStore!,physical,threadId,run,checkpoint,originalAck);
              };
              const confirmed=await recoverTeamHandoffAck({journal:ackJournal,checkpoint,run,file,transport:guarded,signal:bounded.signal,assertCurrent:check,
                ...(originalAck ? { receiptOnly:true,maySend } : {})});
              if (confirmed && originalAck) recovered++;
            }
            if (!originalAck?.onlyOriginalAck) await Promise.race([recoverTeamVisualHandoff({ store: selfStore, file, clientInstanceId: this.clientInstanceId, threadId,
              run, transport: guarded, signal: bounded.signal, assertCurrent: check }), stopped]);
          } catch (error) {
            if(originalAck)for(const checkpoint of pending){
              const saved=ackJournal.get(checkpoint.identity.commitId)!;
              if(saved.state==="acked")continue;
              if(saved.checkCount===checkpoint.checkCount)ackJournal.check(saved.identity.commitId);
              const status=error instanceof TeamHandoffAckResponseError?error.status:undefined;
              const code=error instanceof Error&&/^[A-Za-z0-9_]{1,128}$/.test(error.message)?error.message:"team_handoff_observation_unconfirmed";
              ackJournal.observationFailed(saved.identity.commitId,{...(status===undefined?{}:{status}),code});
              if(status===401||status===403)ackJournal.stop(runId,"authorization");
            }
            if(error instanceof TeamHandoffAckResponseError&&[401,403].includes(error.status))throw error;
            factErrors.push(error);
          }
          finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); bounded.signal.removeEventListener("abort", rejectAbort);observe(); }
        }
      }
      // An explicit original-ACK resume does not deliver unrelated reports,
      // release logical locks, create grants, or enter a role/model executor.
      if (originalAck?.onlyOriginalAck) {
        if (factErrors.length) throw new AggregateError(factErrors,"team_handoff_recovery_incomplete");
        return recovered;
      }
      if (hasRoles) {
        selfStore = new TeamContextStore(db, exactRegistration, new ReadOnlyTeamHandoffFile(join(physical.canonicalRoot, ".aiopentool", "HANDOFF.json")));
        // Separate from role-completion and specialized credential recovery:
        // stopped/unknown roles may report facts without acquiring execution.
        for (const attempt of selfStore.operationFactAttempts(this.clientInstanceId, { threadId }, savedResultsOnly)) {
          const bounded = new AbortController(), cancel = () => bounded.abort(signal.reason);
          const check = () => { assertScope(); signal.throwIfAborted(); bounded.signal.throwIfAborted(); controllerLease.assertHeld(); };
          const transportGuarded: TeamControlTransport = {
            teamContextCapabilities: async () => { check(); const value = await transport.teamContextCapabilities(); check(); return value; },
            teamControl: async (request, s) => { check(); const value = await transport.teamControl(request, s); check(); return value; },
          };
          signal.addEventListener("abort", cancel, { once: true });
          const timer = setTimeout(() => bounded.abort(Error("team_operation_fact_recovery_timeout")), 5000);
          let rejectAbort!: () => void;
          const stopped = new Promise<never>((_, reject) => { rejectAbort = () => reject(bounded.signal.reason); bounded.signal.addEventListener("abort", rejectAbort, { once: true }); });
          try {
            if (signal.aborted) cancel(); check();
            const response = await Promise.race([typedTeamClient(transportGuarded)("run_get", undefined, { runId: attempt.seed.runId }, bounded.signal), stopped]);
            check(); const payload = decodeTeamControlJSON(response), run = payload.data as Record<string, unknown> | undefined;
            if (response.status !== 200 || payload.success !== true || !run || run.session_id !== threadId
              || run.client_instance_id !== this.clientInstanceId) throw Error("team_operation_recovery_run_unconfirmed");
            await Promise.race([recoverTeamOperationFacts({ attempt, run, store: selfStore, authGeneration: expectedAuthGeneration ?? -1,
              transport: transportGuarded, signal: bounded.signal, assertScope: check,
              savedResultsOnly,
              ...(savedResultsOnly ? {} : {captureWorker: this.options.captureRecovery?.worker(), captureProofDirectory: this.options.captureRecovery?.proofDirectory}) }), stopped]);
          } catch (error) { factErrors.push(error); }
          finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); bounded.signal.removeEventListener("abort", rejectAbort); }
        }
      }
      if (savedResultsOnly) {
        if (factErrors.length) throw new AggregateError(factErrors, "team_operation_fact_recovery_incomplete");
        return 0; // Result delivery is not role completion or permission to resume.
      }
      if (hasImages) {
        const scope = this.imageScope(exactRegistration), journal = new TeamImageRoleJournal(db, scope);
        for (const row of db.prepare("SELECT id FROM team_image_role_attempts WHERE json_extract(state_json,'$.seed.threadId')=? ORDER BY rowid").all(threadId)) {
          const image = journal.read(String(row.id));
          if (image.state === "reported") { journal.assertReported(image.id); continue; }
          // Only the original logical execution may reconcile a local artifact.
          // The OS lease gives read/control exclusivity; it is not new write authority.
          if (!mayRecoverLock || !image.grant || !this.options.createImageRecoveryFile) throw new Error("team_image_recovery_required");
          const check = () => { assertScope(); signal.throwIfAborted(); controllerLease.assertHeld(); };
          const response = await typedTeamClient(transport)("run_get", undefined, { runId: image.seed.runId }, signal);
          check(); const envelope = decodeTeamControlJSON(response), run = envelope.data as Record<string, unknown>;
          if (response.status !== 200 || envelope.success !== true || !run) throw new Error("team_image_run_unconfirmed");
          const executor = new TeamImageRoleExecutor({ journal, grants, authGeneration: image.grant.binding.authGeneration,
            threadId, capabilitiesDigest: image.grant.binding.capabilitiesDigest, transport, assertAuthority: check, recoveryReadOnly: true,
            files: this.options.createImageRecoveryFile(exactRegistration), forward: async () => { throw new Error("team_image_recovery_no_generation"); },
            saveHistory: (runId, raw) => { check(); db.prepare("UPDATE team_public_run_history SET history_raw=? WHERE run_id=? AND thread_id=?").run(raw, runId, threadId); } });
          await executor.recover(run, signal); recovered++;
        }
      }
      if (!rows.length && !hasImages) {
        if (factErrors.length) throw new AggregateError(factErrors, "team_operation_fact_recovery_incomplete");
        return 0; // A fact ACK never counts as a completed role or releases its lock.
      }
      const selfRecoveryErrors: unknown[] = [];
      for (const row of rows) {
        assertScope(); signal.throwIfAborted();
        const hasSelfOperations = Number(row.has_self_operations) === 1;
        let attempts: TeamRoleAttemptStore, attempt: TeamRoleAttempt | undefined;
        try {
          const original = parseTeamJSON(String(row.state_json)) as unknown as TeamRoleAttempt;
          const scope = original.scope;
          if (!scope || scope.accountScope !== this.options.accountScope || scope.clientInstanceId !== this.clientInstanceId
            || scope.physicalWorkspaceId !== physical.physicalId || scope.workspaceId !== registration.workspace_id
            || scope.workspaceEpoch !== registration.workspace_epoch || scope.projectKey !== registration.project_key) throw new Error("team_role_recovery_scope_mismatch");
          attempts = new TeamRoleAttemptStore(db, scope, grants); attempt = attempts.read(String(row.attempt_id));
          if (!attempt) continue;
          if (!hasSelfOperations && !["complete", "report-acked"].includes(attempt.state)) continue;
          if (hasSelfOperations && (expectedAuthGeneration === undefined || attempt.scope.authGeneration !== expectedAuthGeneration
            || attempt.grant!.binding.authGeneration !== expectedAuthGeneration)) throw new Error("team_image_self_recovery_scope_mismatch");
          if (attempt.state === "report-acked") attempts.assertStoppedReportAcknowledged(attempt.id);
        } catch (error) {
          if (!hasSelfOperations) throw error;
          selfRecoveryErrors.push(error); continue;
        }
        const bounded = new AbortController(), abort = () => bounded.abort(signal.reason);
        signal.addEventListener("abort", abort, { once: true });
        let timer: ReturnType<typeof setTimeout> | undefined;
        try {
          const canceled = new Promise<never>((_, reject) => {
            bounded.signal.addEventListener("abort", () => reject(bounded.signal.reason), { once: true });
            timer = setTimeout(() => bounded.abort(new Error("team_role_recovery_timeout")), 5000);
          });
          if (signal.aborted) abort();
          const response = await Promise.race([typedTeamClient(transport)("run_get", undefined, { runId: attempt.seed.runId }, bounded.signal), canceled]);
          assertScope(); signal.throwIfAborted(); bounded.signal.throwIfAborted();
          const payload = decodeTeamControlJSON(response), run = payload.data as Record<string, unknown> | undefined;
          if (response.status !== 200 || payload.success !== true || !run || run.id !== attempt.seed.runId || run.session_id !== threadId
            || run.client_instance_id !== this.clientInstanceId || run.workspace_id !== registration.workspace_id
            || run.workspace_epoch !== registration.workspace_epoch || !Number.isSafeInteger(run.version)
            || Number(run.version) < attempt.seed.runVersion || !Number.isSafeInteger(run.worker_epoch)
            || Number(run.worker_epoch) < attempt.seed.workerEpoch || !Array.isArray(run.tasks)
            || !run.tasks.some(task => task?.id === attempt.seed.taskId && task.role_key === attempt.seed.role)) throw new Error("team_role_recovery_run_unconfirmed");
          assertScope();
          if (hasSelfOperations) {
            selfStore ??= new TeamContextStore(db, exactRegistration, new ReadOnlyTeamHandoffFile(join(physical.canonicalRoot, ".aiopentool", "HANDOFF.json")));
            const check = () => { assertScope(); signal.throwIfAborted(); controllerLease.assertHeld(); };
            const recoveryErrors: unknown[] = [];
            for (const [reconcile, coordinate, Required] of [
              [reconcileTeamImageSelfRoleAttempt, coordinateTeamImageSelfRecovery, TeamImageSelfRoleRecoveryRequired],
              [reconcileTeamTaskFileRoleAttempt, coordinateTeamTaskFileRecovery, TeamTaskFileRoleRecoveryRequired],
            ] as const) {
              try {
                const recovery = await reconcile({ attempt, run, store: selfStore, grants,
                  authGeneration: expectedAuthGeneration ?? -1, transport, signal, assertScope: check });
                if (recovery?.roleResumeRequired) {
                  await coordinate({ runId: attempt.seed.runId, clientInstanceId: this.clientInstanceId, transport, signal, assertScope: check });
                  recoveryErrors.push(new Required(recovery));
                }
              } catch (error) { recoveryErrors.push(error); }
            }
            if (recoveryErrors.length) throw new AggregateError(recoveryErrors, "team_verification_role_recovery_required");
          }
          if (!attempt.terminal) throw new Error("team_role_recovery_terminal_missing");
          // Preserve the complete history before an ACK removes this attempt
          // from the pending query. No network wait is held in a transaction.
          db.prepare("UPDATE team_public_run_history SET history_raw=? WHERE run_id=? AND thread_id=?")
            .run(attempt.terminal!.historyRaw, attempt.seed.runId, threadId);
          if (attempt.state === "complete") {
            await deliverTeamRoleResult({ attempt, attempts, grants, run, transport, signal, assertScope }); recovered++;
          }
        } catch (error) {
          if (!hasSelfOperations) throw error;
          selfRecoveryErrors.push(error);
        } finally { if (timer) clearTimeout(timer); signal.removeEventListener("abort", abort); }
      }
      if (selfRecoveryErrors.length) throw new AggregateError([...selfRecoveryErrors, ...factErrors], "team_image_self_role_recovery_required");
      if (factErrors.length) throw new AggregateError(factErrors, "team_operation_fact_recovery_incomplete");
      assertScope(); signal.throwIfAborted(); controllerLease.assertHeld();
      if (mayRecoverLock) this.locks.releaseRecovered(physical, this.options.accountScope, originalExecutionId!, controllerLease, () => {
        for (const query of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1",
          "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1",
          "SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1",
          "SELECT 1 FROM team_context_submissions WHERE state!='accepted' LIMIT 1"]) if (db.prepare(query).get()) return false;
        const imageCount = this.assertImageReports(db, exactRegistration);
        const facts = hasRoles ? db.prepare("SELECT state_json FROM team_role_attempts").all() : [];
        return (facts.length > 0 || imageCount > 0) && facts.every(row => {
          const fact = parseTeamJSON(String(row.state_json)) as unknown as TeamRoleAttempt;
          if (!fact.scope || fact.scope.accountScope !== this.options.accountScope || fact.scope.physicalWorkspaceId !== physical.physicalId
            || fact.scope.workspaceId !== registration.workspace_id || fact.scope.workspaceEpoch !== registration.workspace_epoch
            || fact.scope.projectKey !== registration.project_key || fact.scope.clientInstanceId !== this.clientInstanceId) return false;
          new TeamRoleAttemptStore(db, fact.scope, grants).assertStoppedReportAcknowledged(fact.id);
          return true;
        });
      });
      return recovered;
    } finally { db.close(); }
    } finally { controllerLease.release(); }
  }
  private originalAckDeliveryAllowed(db:TeamSqliteDatabase,store:TeamContextStore,physical:PhysicalWorkspace,threadId:string,
    run:Record<string,unknown>,checkpoint:TeamHandoffAckCheckpoint,recovery:TeamOriginalHandoffAckRecovery):boolean {
    const i=checkpoint.identity,r=store.registration;
    if(i.candidateKind!=="role_result"||checkpoint.state!=="pending"||store.authRevoked(recovery.authGeneration))return false;
    const rows=db.prepare("SELECT identity_json FROM team_public_run_sources WHERE run_id=? AND thread_id=?").all(i.runId,threadId);
    if(rows.length!==1)throw Error("team_handoff_recovery_source_changed");
    const identity=parseTeamJSON(String(rows[0].identity_json)) as unknown as TeamPublicRunSourceIdentity;
    const source=store.publicRunSourceSeed(identity);
    if(!source?.startBodyRaw||source.runId!==i.runId||source.projectId!==run.project_id||identity.clientInstanceId!==this.clientInstanceId
      ||identity.threadId!==threadId||identity.accountScope!==this.options.accountScope||identity.workspaceId!==r.workspaceId
      ||identity.workspaceEpoch!==r.workspaceEpoch||recovery.clientTurnId!==undefined&&identity.clientTurnId!==recovery.clientTurnId)
      throw Error("team_handoff_recovery_source_changed");
    // The newly acquired OS lease must reconcile this exact original logical
    // owner. It neither takes over another execution nor releases its lock.
    if(!this.locks.hasRecoveryCandidate(physical,this.options.accountScope,identity.clientTurnId))return false;
    const generation=i.authGeneration;
    // Legacy ACKs without a recorded login epoch remain read-only if any
    // revocation was persisted; a fresh login must not erase that ambiguity.
    if(generation===undefined ? !!db.prepare("SELECT 1 FROM team_auth_tombstones LIMIT 1").get() : store.authRevoked(generation))return false;
    return true;
  }
  private imageScope(registration: TeamWorkspaceRegistration): TeamImageScope {
    return { accountScope: registration.accountScope, workspaceId: registration.workspaceId, workspaceEpoch: registration.workspaceEpoch,
      physicalWorkspaceId: registration.physical.physicalId, projectKey: registration.projectKey, clientInstanceId: this.clientInstanceId };
  }
  private assertImageReports(db: TeamSqliteDatabase, registration: TeamWorkspaceRegistration): number {
    if (!db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_image_role_attempts'").get()) return 0;
    const journal = new TeamImageRoleJournal(db, this.imageScope(registration)), rows = db.prepare("SELECT id FROM team_image_role_attempts").all();
    for (const row of rows) journal.assertReported(String(row.id)); return rows.length;
  }
  private acquireControllerLease(physical: PhysicalWorkspace): TeamPhysicalControllerLease {
    try { return TeamPhysicalControllerLease.acquire({ ...this.options, physicalId: physical.physicalId }); }
    catch (error) {
      const cause = (error as Error & { cause?: { errcode?: number } }).cause;
      // Preserve the existing public occupied-workspace contract for real
      // SQLite BUSY/LOCKED. I/O and protection errors keep their own failure.
      if (cause?.errcode === 5 || cause?.errcode === 6) throw new TeamContextError("team_workspace_occupied", "workspace requires its current owner's reconciliation", 409);
      throw error;
    }
  }
  share(physical: PhysicalWorkspace, parentExecutionId: string, executionId: string, assertScope: () => void): PublicTeamWorkspace {
    if (this.closing) throw new Error("team_workspace_registry_closed");
    assertScope();teamIdentifier(parentExecutionId);teamIdentifier(executionId);
    const shared = this.active.get(physical.physicalId);
    if (!shared || shared.executionId !== parentExecutionId || !shared.leases.has(parentExecutionId)
      || shared.physical.canonicalRoot !== physical.canonicalRoot) throw new Error("team_side_workspace_parent_unavailable");
    shared.leases.get(parentExecutionId)!();
    return this.lease(shared, executionId, assertScope);
  }
  private lease(shared: SharedWorkspace, executionId: string, assertScope: () => void): PublicTeamWorkspace {
    if (shared.leases.has(executionId)) throw new Error("team_workspace_session_active");
    let closed = false;
    const assertOwnership = () => { if (closed || this.closing) throw new Error("team_workspace_session_closed"); assertScope(); shared.controllerLease.assertHeld(); this.locks.assertHeld(shared.physical, shared.token); };
    shared.leases.set(executionId, assertOwnership);
    return { store: shared.store, file: shared.file, clientInstanceId: this.clientInstanceId, assertWriteOwnership: assertOwnership,
      retainCleanup: () => {
        assertOwnership(); const key = Symbol("role-cleanup"); shared.cleanups.add(key);
        return {
          assertCurrent: () => { if (!shared.cleanups.has(key)) throw Error("team_cleanup_owner_released");
            // This captured owner may record only original cleanup facts after
            // logout. It cannot revive the closed execution lease or dispatch.
            shared.controllerLease.assertHeld(); this.locks.assertHeld(shared.physical, shared.token); },
          release: () => { if (!shared.cleanups.delete(key)) return; this.finishShared(shared); },
        };
      },
      close: reconciled => {
        if (closed) return;
        closed = true; shared.leases.delete(executionId);
        if(reconciled)shared.unreconciled.delete(executionId);else shared.unreconciled.add(executionId);
        this.finishShared(shared);
      } };
  }
  private finishShared(shared: SharedWorkspace): void {
    if (shared.cleanups.size || !this.closing && shared.leases.size || !this.active.has(shared.physical.physicalId)) return;
    try { if (this.closing || shared.unreconciled.size) this.locks.freeze(shared.physical, shared.token); else this.locks.release(shared.physical, shared.token, true); }
    finally {
      this.active.delete(shared.physical.physicalId);
      try { shared.store.close(); } finally { shared.controllerLease.release(); }
      this.finishRegistry();
    }
  }
  private finishRegistry(): void {
    if (this.closing && !this.closed && !this.active.size) { this.closed = true; this.db.close(); this.lockDB.close(); }
  }
  close(): void {
    this.closing = true;
    for (const shared of this.active.values()) this.finishShared(shared);
    this.finishRegistry();
  }
}
import { verifyTeamReviewCorrectionControl } from "./team-review-correction";
import { verifyTeamAcceptedReviewReportControl } from "./team-accepted-review-report";
