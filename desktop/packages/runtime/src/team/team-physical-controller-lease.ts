import { randomUUID } from "node:crypto";
import { mkdirSync } from "node:fs";
import { isAbsolute, join } from "node:path";
import type { TeamOpenDatabase, TeamSqliteDatabase } from "./team-workspace-lock";

export interface TeamPhysicalControllerLeaseOptions {
  localAppData: string;
  physicalId: string;
  accountScope: string;
  openDatabase: TeamOpenDatabase;
}

/** A Host lifetime lease, shared across accounts for one physical workspace.
 * The private SQLite connection owns an exclusive rollback-journal transaction;
 * OS process exit releases it. Acquisition proves neither old tools have exited
 * nor that any logical workspace lock or unknown operation may be recovered.
 * Account/controller identities remain in memory, outside this lock database. */
export class TeamPhysicalControllerLease {
  readonly controllerInstanceId = randomUUID();
  private released = false;

  private constructor(
    readonly physicalId: string,
    readonly accountScope: string,
    private ownership: TeamSqliteDatabase | undefined,
  ) {}

  static acquire(options: TeamPhysicalControllerLeaseOptions): TeamPhysicalControllerLease {
    if (!isAbsolute(options.localAppData) || !/^[a-f0-9]{64}$/.test(options.physicalId)
      || !/^[a-f0-9]{64}$/.test(options.accountScope)) throw new Error("team_physical_controller_lease_invalid");
    const directory = join(options.localAppData, "AiOpenTool", "team-context", "physical-controller-leases");
    let ownership: TeamSqliteDatabase | undefined;
    try {
      mkdirSync(directory, { recursive: true });
      // No account component: two accounts must contend for the same file.
      ownership = options.openDatabase(join(directory, options.physicalId + ".sqlite"));
      ownership.exec("PRAGMA busy_timeout=0; PRAGMA journal_mode=DELETE; BEGIN EXCLUSIVE;");
      if (ownership.prepare("PRAGMA journal_mode").get()?.journal_mode !== "delete") throw new Error("team_physical_controller_lease_mode_invalid");
      return new TeamPhysicalControllerLease(options.physicalId, options.accountScope, ownership);
    } catch (cause) {
      try { ownership?.close(); }
      catch (closeError) { cause = new AggregateError([cause, closeError], "physical controller lease cleanup failed"); }
      throw new Error("team_physical_controller_lease_unavailable", { cause });
    }
  }

  assertHeld(): void {
    if (this.released || !this.ownership) throw new Error("team_physical_controller_lease_lost");
    try {
      // A closed private connection is not a live OS lease, even before release.
      if (this.ownership.prepare("SELECT 1 AS held").get()?.held !== 1) throw new Error("lease connection unavailable");
    } catch (cause) {
      this.released = true;
      throw new Error("team_physical_controller_lease_lost", { cause });
    }
  }

  release(): void {
    if (!this.ownership) return;
    this.released = true;
    // Closing rolls back only this connection's transaction. Never unlink the
    // shared database, an account journal, or any other controller's files.
    this.ownership.close();
    this.ownership = undefined;
  }
}
