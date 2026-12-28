import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { teamIdentifier } from "./team-context-protocol";
import type { TeamSavedResultStatus } from "./team-saved-result-contract";
export interface TeamSavedResultEntryPorts {
  assertCurrent():void;
  ownerScope(signal:AbortSignal):Promise<TeamOwnerScopeSnapshot>;
  assertScope(scope:TeamOwnerScopeSnapshot):void;
  readThread(threadId:string,signal:AbortSignal):Promise<{id:string;sessionId:string;cwd:string;status:{type:string}}>;
  recover(input:{ownerScope:TeamOwnerScopeSnapshot;threadId:string;cwd:string;nativeIdle:boolean;signal:AbortSignal;assertCurrent():void}):Promise<boolean>;
}
/** Native host owns identities. No renderer-supplied path, run or grant is accepted. */
export async function recoverVisibleTeamResults(p:TeamSavedResultEntryPorts,value:unknown,signal:AbortSignal):Promise<TeamSavedResultStatus|null> {
  if(!value||typeof value!=="object"||Array.isArray(value)||Object.keys(value).join()!=="threadId")throw Error("team_saved_result_request_invalid");
  const threadId=(value as {threadId:string}).threadId;teamIdentifier(threadId);
  const checkView=()=>{signal.throwIfAborted();p.assertCurrent();};checkView();
  const ownerScope=await p.ownerScope(signal);
  const check=()=>{checkView();p.assertScope(ownerScope);};check();
  const thread=await p.readThread(threadId,signal);check();
  if(thread?.id!==threadId||thread.sessionId!==threadId||typeof thread.cwd!=="string")throw Error("team_saved_result_thread_unavailable");
  const found=await p.recover({ownerScope,threadId,cwd:thread.cwd,nativeIdle:thread.status?.type==="idle",signal,assertCurrent:check});check();
  return found?{threadId,state:"checked"}:null;
}
