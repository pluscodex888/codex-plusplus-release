import { randomUUID } from "node:crypto";
import { realpathSync, statSync } from "node:fs";
import { isAbsolute, join } from "node:path";
import { TeamContextError, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import type { TeamPhysicalControllerLease } from "./team-physical-controller-lease";

export interface TeamSqliteStatement {
  get(...values: unknown[]): Record<string, unknown> | undefined;
  all(...values: unknown[]): Record<string, unknown>[];
  run(...values: unknown[]): unknown;
}
export interface TeamSqliteDatabase { exec(sql: string): void; prepare(sql: string): TeamSqliteStatement; close(): void; }
export type TeamOpenDatabase = (path: string) => TeamSqliteDatabase;

export function teamContextPaths(localAppData: string, accountScope: string, workspaceId: string) {
  if (!isAbsolute(localAppData) || !/^[a-f0-9]{64}$/.test(accountScope)) throw new TeamContextError("team_context_invalid", "explicit local application data and account digest required");
  if (!/^[A-Za-z0-9_-]{1,128}$/.test(workspaceId)) throw new TeamContextError("team_context_invalid", "unsafe workspace path identity");
  const root = join(localAppData, "AiOpenTool", "team-context");
  const workspaceRoot = join(root, accountScope, "workspaces", workspaceId);
  return { root, workspaceRoot, databasePath: join(workspaceRoot, "sync.sqlite"), physicalIndexPath: join(root, "physical-workspaces.sqlite") };
}

export interface PhysicalWorkspace { readonly canonicalRoot: string; readonly physicalId: string; }
export function resolvePhysicalWorkspace(root: string): PhysicalWorkspace {
  if (!isAbsolute(root)) throw new TeamContextError("team_workspace_invalid", "workspace must be explicit and absolute");
  const canonicalRoot = realpathSync.native(root);
  const stat = statSync(canonicalRoot, { bigint: true });
  if (!stat.isDirectory() || stat.ino === 0n) throw new TeamContextError("team_workspace_identity_unavailable", "stable directory file identity is required");
  return { canonicalRoot, physicalId: teamBytesDigest(JSON.stringify([String(stat.dev), String(stat.ino)])) };
}

/** Shared across accounts; stores opaque owner/execution hashes, never project content. */
export class TeamWorkspaceLocks {
  constructor(private readonly db: TeamSqliteDatabase, private readonly controllerInstanceId: string = randomUUID()) {
    teamIdentifier(controllerInstanceId);
    db.exec("PRAGMA busy_timeout=1500; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;");
    db.exec(`CREATE TABLE IF NOT EXISTS team_physical_locks (
      physical_id TEXT PRIMARY KEY, owner_hash TEXT NOT NULL, execution_hash TEXT NOT NULL,
      token TEXT NOT NULL, controller_instance TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN ('held','needs_reconciliation')))`);
    db.exec(`CREATE TABLE IF NOT EXISTS team_physical_controller_proof (
      physical_id TEXT PRIMARY KEY, token TEXT NOT NULL, controller_instance TEXT NOT NULL,
      lease_instance TEXT NOT NULL, protocol TEXT NOT NULL CHECK(protocol='physical-controller-lease/v1'))`);
  }
  acquire(workspace: PhysicalWorkspace, accountScope: string, executionId: string, lease?: TeamPhysicalControllerLease): string {
    if (!/^[a-f0-9]{64}$/.test(accountScope)) throw new TeamContextError("team_context_invalid", "account scope digest required");
    if (lease) this.assertLease(workspace, accountScope, lease);
    const executionHash = teamBytesDigest(teamIdentifier(executionId));
    return sqliteTransaction(this.db, () => {
      const current = this.db.prepare("SELECT * FROM team_physical_locks WHERE physical_id=?").get(workspace.physicalId);
      if (current) {
        if (current.owner_hash === accountScope && current.execution_hash === executionHash
          && current.controller_instance === this.controllerInstanceId && current.status === "held") return String(current.token);
        throw new TeamContextError("team_workspace_occupied", "workspace requires its current owner's reconciliation", 409);
      }
      const token = randomUUID();
      this.db.prepare("INSERT INTO team_physical_locks VALUES(?,?,?,?,?,?)").run(workspace.physicalId, accountScope, executionHash, token, this.controllerInstanceId, "held");
      if (lease) this.db.prepare("INSERT INTO team_physical_controller_proof VALUES(?,?,?,?,'physical-controller-lease/v1')")
        .run(workspace.physicalId, token, this.controllerInstanceId, lease.controllerInstanceId);
      return token;
    });
  }
  /** Same original execution only. A new OS lease proves the previous holder
   * released its handle; independently verified stopped facts must prove that
   * no owned operation can still write. Legacy rows have no such provenance. */
  hasRecoveryCandidate(workspace: PhysicalWorkspace, accountScope: string, executionId: string): boolean {
    const row = this.db.prepare(`SELECT l.owner_hash,l.execution_hash FROM team_physical_locks l
      JOIN team_physical_controller_proof p ON p.physical_id=l.physical_id AND p.token=l.token AND p.controller_instance=l.controller_instance
      WHERE l.physical_id=? AND p.protocol='physical-controller-lease/v1'`).get(workspace.physicalId);
    return !!row && row.owner_hash === accountScope && row.execution_hash === teamBytesDigest(teamIdentifier(executionId));
  }
  releaseRecovered(workspace: PhysicalWorkspace, accountScope: string, executionId: string,
    lease: TeamPhysicalControllerLease, verifyStopped: () => boolean): boolean {
    this.assertLease(workspace, accountScope, lease);
    return sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT * FROM team_physical_locks WHERE physical_id=?").get(workspace.physicalId);
      if (!row) return false;
      const proof = this.db.prepare("SELECT * FROM team_physical_controller_proof WHERE physical_id=?").get(workspace.physicalId);
      if (!proof || proof.protocol !== "physical-controller-lease/v1" || proof.token !== row.token
        || proof.controller_instance !== row.controller_instance || proof.lease_instance === lease.controllerInstanceId
        || row.owner_hash !== accountScope || row.execution_hash !== teamBytesDigest(teamIdentifier(executionId))) return false;
      if (!verifyStopped()) return false;
      this.assertLease(workspace, accountScope, lease);
      this.db.prepare("DELETE FROM team_physical_locks WHERE physical_id=? AND token=? AND controller_instance=?")
        .run(workspace.physicalId, row.token, row.controller_instance);
      this.db.prepare("DELETE FROM team_physical_controller_proof WHERE physical_id=? AND token=?")
        .run(workspace.physicalId, row.token);
      return true;
    });
  }
  private assertLease(workspace: PhysicalWorkspace, accountScope: string, lease: TeamPhysicalControllerLease): void {
    lease.assertHeld();
    if (lease.physicalId !== workspace.physicalId || lease.accountScope !== accountScope) throw new TeamContextError("team_workspace_lock_lost", "physical controller lease identity changed", 409);
  }
  occupied(workspace: PhysicalWorkspace): boolean { return Boolean(this.db.prepare("SELECT 1 FROM team_physical_locks WHERE physical_id=?").get(workspace.physicalId)); }
  assertHeld(workspace: PhysicalWorkspace, token: string): void {
    const row = this.db.prepare("SELECT token,status,controller_instance FROM team_physical_locks WHERE physical_id=?").get(workspace.physicalId);
    if (!row || row.token !== token || row.status !== "held" || row.controller_instance !== this.controllerInstanceId) throw new TeamContextError("team_workspace_lock_lost", "workspace write ownership is unavailable", 409);
  }
  freeze(workspace: PhysicalWorkspace, token: string): void {
    sqliteTransaction(this.db, () => {
      this.assertHeld(workspace, token);
      this.db.prepare("UPDATE team_physical_locks SET status='needs_reconciliation' WHERE physical_id=? AND token=?").run(workspace.physicalId, token);
    });
  }
  release(workspace: PhysicalWorkspace, token: string, operationsReconciled: boolean): void {
    if (operationsReconciled !== true) throw new TeamContextError("team_workspace_unreconciled", "cannot release unresolved side effects", 409);
    sqliteTransaction(this.db, () => {
      const current = this.db.prepare("SELECT token FROM team_physical_locks WHERE physical_id=?").get(workspace.physicalId);
      if (!current || current.token !== token) throw new TeamContextError("team_workspace_lock_lost", "workspace ownership changed", 409);
      this.db.prepare("DELETE FROM team_physical_locks WHERE physical_id=? AND token=?").run(workspace.physicalId, token);
      this.db.prepare("DELETE FROM team_physical_controller_proof WHERE physical_id=? AND token=?").run(workspace.physicalId, token);
    });
  }
}

export function sqliteTransaction<T>(db: TeamSqliteDatabase, operation: () => T): T {
  db.exec("BEGIN IMMEDIATE");
  try { const result = operation(); db.exec("COMMIT"); return result; }
  catch (error) { db.exec("ROLLBACK"); throw error; }
}
