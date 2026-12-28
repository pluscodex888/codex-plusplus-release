import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import type { TeamWorkspaceRegistration } from "./team-context-store";

/** A confirmed project selection survives lost replies. Pending selection is
 * never permission to fall back to automatic project adoption. */
export class TeamProjectSelection {
  private readonly scope: string;
  constructor(private readonly db: TeamSqliteDatabase, private readonly registration: TeamWorkspaceRegistration,
    private readonly clientInstanceId: string, private readonly teamId: string) {
    teamIdentifier(clientInstanceId);
    if (!/^[1-9][0-9]{0,18}$/.test(teamId) || BigInt(teamId)>9223372036854775807n) throw Error("team_project_selection_invalid");
    this.scope=teamBytesDigest(canonicalJSON([registration.accountScope, registration.physical.physicalId,
      registration.workspaceId,registration.projectKey,clientInstanceId,teamId]));
  }
  private row(): Record<string,unknown>|undefined {
    if (!this.db.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='team_registered_project_selection'").get()) return undefined;
    return this.db.prepare("SELECT * FROM team_registered_project_selection WHERE scope=?").get(this.scope);
  }
  selectedProjectId(): string|undefined {
    const row=this.row();if(!row)return undefined;
    if(row.state!=="bound")throw Error("team_project_binding_pending");
    if(typeof row.project_id!=="string" || !/^[a-f0-9]{32}$/.test(row.project_id))throw Error("team_project_selection_invalid");
    return row.project_id;
  }
  prepare(projectId: string, confirmed: boolean): string {
    if(!confirmed || !/^[a-f0-9]{32}$/.test(projectId))throw Error("team_project_selection_confirmation_required");
    const request=canonicalJSON({client_instance_id:this.clientInstanceId,workspace_id:this.registration.workspaceId,
      project_key:this.registration.projectKey,confirm_binding:true});
    this.db.exec(`CREATE TABLE IF NOT EXISTS team_registered_project_selection(
      scope TEXT PRIMARY KEY,project_id TEXT NOT NULL,request_raw TEXT NOT NULL,state TEXT NOT NULL,receipt_raw TEXT);`);
    return sqliteTransaction(this.db,()=>{
      // Binding must not move existing or unresolved context to another server
      // project. Reject before the network mutation, not at the next turn.
      if (this.db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_context_submissions'").get()) {
        const conflict=this.db.prepare(`SELECT 1 FROM team_context_submissions
          WHERE json_extract(raw_body,'$.client_instance_id')=? AND json_extract(raw_body,'$.team_id')=?
          AND COALESCE(json_extract(receipt_json,'$.project_id'),json_extract(raw_body,'$.project_id'),'')<>? LIMIT 1`).get(this.clientInstanceId,this.teamId,projectId);
        if(conflict)throw Error("team_project_selection_conflict");
      }
      const row=this.row();
      if(row) {
        if(row.project_id!==projectId || row.request_raw!==request)throw Error("team_project_selection_conflict");
        return String(row.request_raw);
      }
      this.db.prepare("INSERT INTO team_registered_project_selection(scope,project_id,request_raw,state) VALUES(?,?,?,'prepared')").run(this.scope,projectId,request);
      return request;
    });
  }
  accept(projectId: string, requestRaw: string, data: unknown): void {
    const receipt=data as Record<string,unknown>;
    if(!receipt || Array.isArray(receipt) || receipt.project_id!==projectId || receipt.team_id!==this.teamId
      || receipt.project_key!==this.registration.projectKey)throw Error("team_project_binding_receipt_mismatch");
    const raw=canonicalJSON(receipt);
    sqliteTransaction(this.db,()=>{
      const row=this.row();
      if(!row || row.project_id!==projectId || row.request_raw!==requestRaw)throw Error("team_project_selection_conflict");
      if(row.state==="bound" && row.receipt_raw!==raw)throw Error("team_project_binding_receipt_mismatch");
      // Recheck persisted request identity before accepting a remote reply.
      const request=parseTeamJSON(requestRaw) as Record<string,unknown>;
      if(request.client_instance_id!==this.clientInstanceId || request.workspace_id!==this.registration.workspaceId
        || request.project_key!==this.registration.projectKey || request.confirm_binding!==true)throw Error("team_project_selection_conflict");
      this.db.prepare("UPDATE team_registered_project_selection SET state='bound',receipt_raw=? WHERE scope=?").run(raw,this.scope);
    });
  }
}
