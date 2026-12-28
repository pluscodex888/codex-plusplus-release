import {canonicalJSON,parseTeamJSON,teamBytesDigest,validateTeamHandoff} from "./team-context-protocol";
import {validateTeamModelSSE,completedTeamModelResponse} from "./team-owned-provider";
import {TeamRoleResultFormat} from "./team-role-result-format";
import {extractTeamRoleReportJSON} from "./team-role-report-text";
import type {TeamRoleAttempt} from "./team-role-attempt-store";
import {parseRawTeamHistory} from "./team-owned-app-server";

/** Submission completion is independent of native-turn completion. */
export interface TeamSavedResultAcknowledgement {
 schema:"team-saved-result-acknowledgement/v1";requestKey:string;modelStepId:string;
 transportSHA256:string;responseSHA256:string;resultRaw:string;receiptRaw:string;
}
const invalid=():never=>{throw Error("team_saved_result_acknowledgement_unverified")};
const obj=(v:unknown):Record<string,any>=>{if(!v||typeof v!=="object"||Array.isArray(v))return invalid();return v as Record<string,any>};
/** Add only the immutable, receipt-backed response omitted by a failed native
 * turn. Existing public history remains an ordered, byte-identical subsequence. */
export function completeTeamSavedResultHistory(prefixRaw:string,providerRaw:string,responseRaw:string,currentRaw:string):string{
 const prefix=parseRawTeamHistory(prefixRaw),state=obj(parseTeamJSON(providerRaw)),current=parseRawTeamHistory(currentRaw);
 if(state.prefix!==teamBytesDigest(prefixRaw)||!Array.isArray(state.items)||state.items.some((v:unknown)=>typeof v!=="string"))return invalid();
 const input=[...prefix.rawItems,...state.items as string[]],output:string[]=[];
 parseTeamJSON(responseRaw,(path,raw)=>{if(path.length===2&&path[0]==="output")output.push(raw)});
 if(!output.length)return invalid();
 const canon=(raw:string)=>canonicalJSON(parseTeamJSON(raw)),existing=current.rawItems.map(canon),wanted=output.map(canon);
 let common=0;while(common<input.length&&common<existing.length&&canon(input[common])===existing[common])common++;
 if(common<prefix.rawItems.length)return invalid();
 const positions=wanted.map(value=>existing.indexOf(value));
 if(wanted.some(value=>existing.filter(item=>item===value).length>1))return invalid();
 if(positions.every((position,index)=>position>=0&&(index===0||position>positions[index-1])))return currentRaw;
 if(positions.some(position=>position>=0))return invalid();
 const ids=new Map<string,string>();for(const raw of [...input,...output]){const v=obj(parseTeamJSON(raw));if(typeof v.id==="string")ids.set(v.id,canon(raw))}
 for(const raw of current.rawItems){const v=obj(parseTeamJSON(raw));if(typeof v.id==="string"&&ids.has(v.id)&&ids.get(v.id)!==canon(raw))return invalid()}
 const missing=input.slice(common).filter(raw=>!existing.slice(common).includes(canon(raw)));
 return "["+[...current.rawItems.slice(0,common),...missing,...output,...current.rawItems.slice(common)].join(",")+"]";
}
export function inspectTeamSavedResultAcknowledgement(attempt:TeamRoleAttempt,observationRaw:string,receiptRaw:string):TeamSavedResultAcknowledgement{
 const intent=attempt.acceptedReviewReport,grant=attempt.grant,runtime=attempt.runtime,stopped=attempt.stopped,cleanup=attempt.cleanup;
 if(!intent?.activatedAtMs||!intent.sendIntentAtMs||!intent.proposal||!intent.preparation||!grant||!runtime||!stopped||!cleanup
  ||attempt.state!=="unknown"||attempt.terminal||attempt.report||attempt.serverReceiptRaw
  ||intent.localRejection?.phase!=="validate_response"||intent.localRejection.forwardInvoked!==true
  ||cleanup.state!=="complete"||cleanup.reason!=="joined"||cleanup.pending.length||cleanup.failed.length
  ||runtime.runtimeInstanceId!==attempt.runtimeInstanceId||stopped.runtimeInstanceId!==runtime.runtimeInstanceId
  ||stopped.nativeThreadId!==runtime.nativeThreadId||intent.proposal.runtime.runtimeInstanceId!==runtime.runtimeInstanceId
  ||intent.preparation.grant.binding.grantId!==grant.binding.grantId
  ||obj(grant.grantSnapshot.report_correction).correction_kind!=="accepted_review_report")return invalid();
 const {nativeThreadId:_thread,...exit}=stopped;
 if(canonicalJSON(exit)!==canonicalJSON(cleanup.runtimeExit))return invalid();
 const observation=obj(parseTeamJSON(observationRaw));
 if(observation.requestKey!==intent.requestKey||observation.status!==200||observation.complete!==true
  ||typeof observation.stepId!=="string"||!/^[a-f0-9]{32}$/.test(observation.stepId)||typeof observation.body!=="string"
  ||observation.stepId===intent.control.originalModelStepId)return invalid();
 validateTeamModelSSE(observation.body,new Set());
 const terminal=completedTeamModelResponse(observation.body),response=obj(parseTeamJSON(terminal.responseRaw));
 if(response.status!=="completed"||!Array.isArray(response.output)||response.output.some(item=>!["message","reasoning"].includes(item.type)))return invalid();
 const messages=response.output.filter(item=>item.type==="message");if(messages.length!==1||!Array.isArray(messages[0].content))return invalid();
 const resultRaw=extractTeamRoleReportJSON(messages[0].content.filter((part:any)=>part.type==="output_text").map((part:any)=>part.text).join("")),result=obj(parseTeamJSON(resultRaw));
 const bundle=obj(parseTeamJSON(attempt.seed.bundleRaw));
 if(result.task_id!==attempt.seed.taskId||result.role_key!==attempt.seed.role||new TeamRoleResultFormat(bundle.role_result_json_schema).check(result).length)return invalid();
 const receipt=obj(parseTeamJSON(receiptRaw)),data=obj(receipt.data);
 if(receipt.success!==true||typeof data.content!=="string")return invalid();
 const handoff=validateTeamHandoff(data.content),content=obj(parseTeamJSON(data.content));
 if(handoff.fileDigest!==data.file_digest||handoff.payloadDigest!==data.payload_digest||handoff.lastCommitId!==data.commit_id
  ||typeof data.candidate_id!=="string"||!/^[a-f0-9]{32}$/.test(data.candidate_id))return invalid();
 const deliveries=Object.values(obj(content.deliveries)).map(obj).filter(value=>value.result?.task_id===attempt.seed.taskId);
 if(deliveries.length!==1||canonicalJSON(deliveries[0].result)!==canonicalJSON(result))return invalid();
 return{schema:"team-saved-result-acknowledgement/v1",requestKey:intent.requestKey,modelStepId:observation.stepId,
  transportSHA256:teamBytesDigest(observation.body),responseSHA256:teamBytesDigest(terminal.responseRaw),resultRaw,receiptRaw};
}
