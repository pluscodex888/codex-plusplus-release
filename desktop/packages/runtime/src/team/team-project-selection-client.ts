import { TeamContextError } from "./team-context-protocol";
import { typedTeamClient } from "./team-control-client";
import { decodeTeamControlJSON, type TeamControlResponse, type TeamControlTransport } from "./team-control-protocol";
import type { TeamContextStore } from "./team-context-store";

function projectResponse(response: TeamControlResponse): Record<string,unknown> {
  const envelope=decodeTeamControlJSON(response);
  if(response.status!==200 || envelope.success!==true) {
    const error=envelope.error as Record<string,unknown>|undefined;
    const code=error?.code??envelope.code, message=error?.message??envelope.message;
    throw new TeamContextError(typeof code==="string"?code:"team_project_request_failed",
      typeof message==="string"?message:"Project request failed",response.status);
  }
  if(!envelope.data || typeof envelope.data!=="object" || Array.isArray(envelope.data))throw Error("team_project_response_invalid");
  return envelope.data as Record<string,unknown>;
}

export async function listRegisteredTeamProjects(transport:TeamControlTransport,assertCurrent:()=>void,
  page:{cursor?:string;limit?:number}={},signal?:AbortSignal):Promise<Record<string,unknown>> {
  const limit=page.limit??20,cursor=page.cursor??"";
  if(!Number.isInteger(limit)||limit<1||limit>100||typeof cursor!=="string"||Buffer.byteLength(cursor)>2048)throw Error("team_project_page_invalid");
  assertCurrent();signal?.throwIfAborted();
  const response=await typedTeamClient(transport)("project_list",Buffer.from(JSON.stringify({cursor,limit})),{},signal);
  assertCurrent();signal?.throwIfAborted();return projectResponse(response);
}

export async function bindRegisteredTeamProject(input:{store:TeamContextStore;clientInstanceId:string;teamId:string;
  projectId:string;confirmed:boolean;transport:TeamControlTransport;assertCurrent():void;signal?:AbortSignal}):Promise<string> {
  input.assertCurrent();input.signal?.throwIfAborted();
  const selection=input.store.registeredProjectSelection(input.clientInstanceId,input.teamId);
  const request=selection.prepare(input.projectId,input.confirmed);
  const response=await typedTeamClient(input.transport)("project_workspace_bind",Buffer.from(request),{projectId:input.projectId},input.signal);
  input.assertCurrent();input.signal?.throwIfAborted();
  selection.accept(input.projectId,request,projectResponse(response));
  return selection.selectedProjectId()!;
}
