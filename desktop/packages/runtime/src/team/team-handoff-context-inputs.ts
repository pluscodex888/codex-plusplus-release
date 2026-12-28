import {canonicalJSON, parseTeamJSON} from "./team-context-protocol";

/** Receipt-only delivery keeps the accepted execution contract. Current client
 * capability discovery is relevant to a new assignment, not this old result. */
export function teamHandoffContextInputs(base:Record<string,any>, baseHandoffRaw:string, historyRaw:string, currentGoal:string){
  const history=parseTeamJSON(historyRaw);
  let retained=0;
  if(Array.isArray(history)&&Array.isArray(base.history?.items))for(const item of history){
    if(retained<base.history.items.length&&canonicalJSON(item)===canonicalJSON(base.history.items[retained]))retained++;
  }
  if(base.handoff?.content!==baseHandoffRaw || !Array.isArray(history) || !Array.isArray(base.history?.items)
    || history.length<base.history.items.length
    || retained!==base.history.items.length
    || currentGoal!==base.current_goal || !Array.isArray(base.constraints)
    || !base.tools_capabilities || typeof base.tools_capabilities!=="object" || Array.isArray(base.tools_capabilities))
    throw Error("team_handoff_context_baseline_changed");
  return {constraints:structuredClone(base.constraints),toolsCapabilities:structuredClone(base.tools_capabilities)};
}
