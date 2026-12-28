import type { TeamSavedResultStatus } from "../team/team-saved-result-contract";

/** One delivery per visible visit; notifications/polling never retrigger delivery. */
export class TeamSavedResultController {
  private thread="";private epoch=0;private busy=false;
  constructor(private readonly recover:(request:{threadId:string})=>Promise<TeamSavedResultStatus|null>,
    private readonly render:(status:TeamSavedResultStatus|null)=>void){}
  select(thread:string):void {if(thread===this.thread)return;this.reset();this.thread=thread;if(thread)void this.retry();}
  reset():void {this.epoch++;this.thread="";this.busy=false;this.render(null);}
  async retry():Promise<void> {
    if(!this.thread||this.busy)return;
    const threadId=this.thread,epoch=this.epoch;this.busy=true;
    try {const result=await this.recover({threadId});
      if(epoch===this.epoch)this.render(result?.threadId===threadId&&["checked","needs_recovery"].includes(result.state)?result:null);
    }catch{if(epoch===this.epoch)this.render({threadId,state:"needs_recovery"});}
    finally{if(epoch===this.epoch)this.busy=false;}
  }
}
