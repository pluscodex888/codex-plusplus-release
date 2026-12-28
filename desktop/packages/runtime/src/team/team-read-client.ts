import { randomUUID } from "node:crypto";
import { encodeTeamReadRequest, encodeTeamReadCancel, TeamReadResponseCollector, type TeamReadResource, type TeamReadResponse, type TeamReadFrame } from "./team-read-protocol";

export interface TeamReadTransport { teamRead(resource: TeamReadResource, teamId?: string, signal?: AbortSignal): Promise<TeamReadResponse> }
/** Connection-owned discovery requests. Method 81 never means stop Run. */
export class TeamReadMultiplexer {
  private closed = false;
  private pending = new Map<string,{collector:TeamReadResponseCollector;finish:(error?:unknown,value?:TeamReadResponse)=>void}>();
  constructor(private readonly send:(id:string,method:number,payload:Uint8Array)=>void){}
  get active():boolean {return this.pending.size>0;}
  request(resource:TeamReadResource,teamId?:string,signal?:AbortSignal):Promise<TeamReadResponse>{
    const payload=encodeTeamReadRequest(resource,teamId);
    if(this.closed)return Promise.reject(new Error("team_connection_closed"));
    if(signal?.aborted)return Promise.reject(signal.reason);
    if(this.pending.size>=4)return Promise.reject(new Error("team_read_busy"));
    return new Promise((resolve,reject)=>{
      const id=randomUUID(),collector=new TeamReadResponseCollector(id);let settled=false;
      const abort=()=>{try{this.send(randomUUID(),81,encodeTeamReadCancel(id));}catch{};finish(signal?.reason??new Error("team_read_timeout"));};
      const timer=setTimeout(abort,15_000);
      const finish=(error?:unknown,value?:TeamReadResponse)=>{if(settled)return;settled=true;clearTimeout(timer);signal?.removeEventListener("abort",abort);collector.abort();this.pending.delete(id);if(error)reject(error);else resolve(value!);};
      this.pending.set(id,{collector,finish});signal?.addEventListener("abort",abort,{once:true});
      try{this.send(id,80,payload);}catch(error){finish(error);}
    });
  }
  accept(frame:TeamReadFrame):void{const pending=this.pending.get(frame.requestId);if(!pending)return;try{const value=pending.collector.accept(frame);if(value)pending.finish(undefined,value);}catch(error){pending.finish(error);}}
  close(error:unknown=new Error("team_connection_closed")):void{this.closed=true;for(const pending of [...this.pending.values()])pending.finish(error);}
}
