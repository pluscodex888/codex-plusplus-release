import { createHash } from "node:crypto";
import { parseTeamReadCapabilities } from "./team-directory";
import { teamReadId, type TeamReadResponse } from "./team-read-protocol";
import type { TeamReadTransport } from "./team-read-client";
import { decodeTeamControlJSON, TEAM_RESULT_RECOVERY_PROTOCOL, type TeamControlResponse } from "./team-control-protocol";
import { TEAM_PROJECT_METADATA_PROTOCOL, type TeamControlTransport } from "./team-control-protocol";

export interface VerifiedTeamOwnerScope { readonly authority:string; readonly answerUserId:string; readonly relayUserId:string }
export interface TeamOwnerScopeSnapshot {readonly owner:VerifiedTeamOwnerScope;readonly accountScope:string;readonly generation:number}
export function parseTeamProjectOwnerScope(response: TeamControlResponse): VerifiedTeamOwnerScope {
  const envelope = decodeTeamControlJSON(response), data = envelope.data as Record<string, unknown> | undefined;
  if (response.status !== 200 || envelope.success !== true || !data || data.protocol !== TEAM_PROJECT_METADATA_PROTOCOL
    || data.project_metadata_enabled !== true) throw Error("team_project_metadata_unavailable");
  return parseOwnerEnvelope(envelope);
}
export async function readTeamControlOwnerScope(transport: TeamControlTransport & TeamReadTransport, signal?: AbortSignal): Promise<VerifiedTeamOwnerScope> {
  const capabilities = await transport.teamContextCapabilities(signal); signal?.throwIfAborted();
  if (capabilities.includes(TEAM_RESULT_RECOVERY_PROTOCOL)) return parseTeamRecoveryOwnerScope(await transport.teamControl({ action: "recovery_capabilities" }, signal));
  if (capabilities.includes(TEAM_PROJECT_METADATA_PROTOCOL)) return parseTeamProjectOwnerScope(await transport.teamControl({ action: "project_capabilities" }, signal));
  return parseVerifiedTeamOwnerScope(await transport.teamRead("capabilities", undefined, signal));
}
export function parseVerifiedTeamOwnerScope(response:TeamReadResponse):VerifiedTeamOwnerScope {
  parseTeamReadCapabilities(response);
  return parseOwnerEnvelope(JSON.parse(response.body));
}

export function parseTeamRecoveryOwnerScope(response:TeamControlResponse):VerifiedTeamOwnerScope {
  const envelope = decodeTeamControlJSON(response);
  const data = envelope.data as Record<string, unknown> | undefined;
  if (response.status !== 200 || envelope.success !== true || !data || data.protocol !== TEAM_RESULT_RECOVERY_PROTOCOL || data.result_recovery_enabled !== true) throw new Error("team_result_recovery_unavailable");
  return parseOwnerEnvelope(envelope);
}

function parseOwnerEnvelope(envelope:{data?:{owner_scope?:Record<string,unknown>}}):VerifiedTeamOwnerScope {
  const scope=envelope.data?.owner_scope;
  if(!scope||typeof scope.authority!=="string"||typeof scope.answer_user_id!=="string"||scope.answer_user_id.length===0||Buffer.byteLength(scope.answer_user_id)>256||/[\u0000-\u001f\u007f]/.test(scope.answer_user_id)||typeof scope.relay_user_id!=="string")throw new Error("team_owner_scope_invalid");
  const url=new URL(scope.authority);
  if(!["http:","https:"].includes(url.protocol)||url.username||url.password||url.search||url.hash||url.href.replace(/\/$/,"")!==scope.authority)throw new Error("team_owner_scope_invalid");
  return Object.freeze({authority:scope.authority,answerUserId:scope.answer_user_id,relayUserId:teamReadId(scope.relay_user_id)});
}

/** Stable across relogin/key rotation. The connection epoch is deliberately separate. */
export function teamOwnerAccountScope(scope:VerifiedTeamOwnerScope,source="aiopentool-benefit"):string {
  if(!source||/[\u0000-\u001f\u007f]/.test(source))throw new Error("team_owner_scope_invalid");
  return createHash("sha256").update(JSON.stringify(["team-owner-scope/v1",scope.authority,scope.answerUserId,scope.relayUserId,source])).digest("hex");
}

/** Cancel only this joined reader; the original caller still owns the lookup. */
function waitForOwnerScope(pending: Promise<Readonly<TeamOwnerScopeSnapshot>>, signal?: AbortSignal): Promise<Readonly<TeamOwnerScopeSnapshot>> {
  if (!signal) return pending;
  return new Promise((resolve, reject) => {
    const abort = () => { signal.removeEventListener("abort", abort); reject(signal.reason); };
    signal.addEventListener("abort", abort, { once: true });
    if (signal.aborted) abort();
    void pending.then(value => {
      signal.removeEventListener("abort", abort);
      if (signal.aborted) reject(signal.reason); else resolve(value);
    }, error => {
      signal.removeEventListener("abort", abort); reject(error);
    });
  });
}

export class TeamOwnerScopeSession {
  private generation=0;
  private current?:Readonly<TeamOwnerScopeSnapshot>;
  private pending?:Promise<Readonly<TeamOwnerScopeSnapshot>>;
  private source?:string;
  invalidate():void{this.generation++;this.current=undefined;this.pending=undefined;}
  snapshot(){return this.current;}
  isCurrent(value:TeamOwnerScopeSnapshot):boolean{return this.current===value;}
  async refresh(transport:TeamReadTransport,source="aiopentool-benefit",signal?:AbortSignal,readOwner?:()=>Promise<VerifiedTeamOwnerScope>):Promise<Readonly<TeamOwnerScopeSnapshot>>{
    if(signal?.aborted)throw signal.reason;
    if(this.source!==undefined&&this.source!==source)this.invalidate();
    this.source=source;
    if(this.current)return this.current;
    if(this.pending)return waitForOwnerScope(this.pending,signal);
    const generation=this.generation;
    const pending=(async()=>{
      const owner=readOwner ? await readOwner() : parseVerifiedTeamOwnerScope(await transport.teamRead("capabilities",undefined,signal));
      if(generation!==this.generation||signal?.aborted)throw new Error("team_owner_scope_stale");
      this.current=Object.freeze({owner,accountScope:teamOwnerAccountScope(owner,source),generation});return this.current;
    })();
    this.pending=pending;
    try{return await pending;}finally{if(this.pending===pending)this.pending=undefined;}
  }
}
