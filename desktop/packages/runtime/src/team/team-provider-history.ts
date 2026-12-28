import { canonicalJSON, parseTeamJSON, teamBytesDigest, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import { parseRawTeamHistory } from "./team-owned-app-server";
import { teamToolReplyWithReceipt, type TeamToolResultReceipt } from "./team-tool-result-receipt";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import { teamReportCorrectionEnvironment, validateTeamRetainedReportInput, type TeamRetainedReportInput } from "./team-report-preparation-input";
export { teamReportCorrectionEnvironment } from "./team-report-preparation-input";

interface HistoryState { binding: string; prefix: string; items: string[]; shadows: Array<string | null>; pending: string | null; terminal: boolean; pendingStepId?:string; nativeThread?:string; imageReplies?: Record<string, string> }
export interface TeamProviderHistoryJournal { readProviderHistory(id: string): string | undefined; saveProviderHistory(id: string, expected: string | undefined, next: string): void;
  acknowledgedToolReply?(operationKey: string): { result: OwnedTeamToolResult; receipt: TeamToolResultReceipt } }
export interface TeamBudgetHistoryPreview { bindingId: string; rejectedKey: string; recoveryKey: string; expectedRaw: string; nextRaw: string; inputRaw: string }
export interface TeamCompletedHistoryResponse { modelStepId: string; responseRaw: string }
export interface TeamResponseDeliveryPreview { bindingId: string; requestKey: string; modelStepId: string; expectedRaw: string; nextRaw: string; inputRaw: string }


/** Native owns only new-turn scheduling. This journal owns exact upstream bytes
 * and the frozen public prefix, which never passes through native injection. */
export class TeamProviderHistory {
  readonly id: string;
  private state: HistoryState;
  private encoded?: string;
  constructor(private readonly binding: Record<string, unknown>, private readonly prefixRaw: string, private readonly journal: TeamProviderHistoryJournal) {
    parseRawTeamHistory(prefixRaw); this.id = teamBytesDigest(canonicalJSON(binding));
    this.encoded = journal.readProviderHistory(this.id);
    this.state = this.encoded ? JSON.parse(this.encoded) : { binding: this.id, prefix: teamBytesDigest(prefixRaw), items: [], shadows: [], pending: null, terminal: false };
    if(this.state.binding!==this.id||this.state.prefix!==teamBytesDigest(prefixRaw))throw new Error("team_provider_history_binding_changed");
  }
  prepare(nativeRaw: readonly string[], key: string): string {
    if (this.state.pending || this.state.terminal) throw new Error("team_model_request_requires_reconciliation");
    const next = this.project(nativeRaw, key), body = this.assemble(next); this.persist(next); return body;
  }
  /** Preparing a cold request cannot clear the original no-step refusal. */
  previewBudgetRecovery(nativeRaw: readonly string[], rejectedKey: string, recoveryKey: string): TeamBudgetHistoryPreview {
    if (!this.encoded || this.state.pending !== rejectedKey || this.state.pendingStepId || this.state.terminal
      || !recoveryKey || recoveryKey === rejectedKey) throw Error("team_model_request_requires_reconciliation");
    const next = this.project(nativeRaw, recoveryKey);
    return { bindingId: this.id, rejectedKey, recoveryKey, expectedRaw: this.encoded, nextRaw: JSON.stringify(next), inputRaw: this.assemble(next) };
  }
  /** Only the dedicated reconciled report-successor consumer may commit this
   * preview. Keep the old activated request and every original history byte. */
  previewReportSuccessor(nativeRaw: readonly string[], originalKey: string, originalStepId: string, recoveryKey: string): TeamBudgetHistoryPreview {
    if(!this.encoded||this.state.pending!==originalKey||this.state.terminal
      ||this.state.pendingStepId!==undefined&&this.state.pendingStepId!==originalStepId
      ||!recoveryKey||recoveryKey===originalKey||!/^[a-f0-9]{32}$/.test(originalStepId))throw Error("team_report_successor_history_unverified");
    const next=this.project(nativeRaw,recoveryKey);
    if(next.items.length>this.state.items.length+1)throw Error("team_report_successor_history_unverified");
    return{bindingId:this.id,rejectedKey:originalKey,recoveryKey,expectedRaw:this.encoded,nextRaw:JSON.stringify(next),inputRaw:this.assemble(next)};
  }
  /** Pure preview. Only a verified refund receipt and subsequent server
   * activation can commit this transition; no failed response/history is erased. */
  previewVerifiedFailure(nativeRaw: readonly string[], originalKey: string, originalStepId: string, recoveryKey: string): TeamBudgetHistoryPreview {
    if (this.state.pendingStepId !== originalStepId) throw Error("team_verified_failure_history_unverified");
    return this.previewReportSuccessor(nativeRaw, originalKey, originalStepId, recoveryKey);
  }
  /** Preview local native housekeeping while keeping the exact already
   * admitted upstream request. This preview is never adopted as sent history. */
  previewUnreservedSuccessor(nativeRaw: readonly string[], requestKey: string): TeamBudgetHistoryPreview {
    if (!this.encoded || this.state.pending !== requestKey || this.state.pendingStepId || this.state.terminal)
      throw Error("team_report_successor_history_unverified");
    const next = this.project(nativeRaw, requestKey);
    return {bindingId:this.id,rejectedKey:requestKey,recoveryKey:requestKey,expectedRaw:this.encoded,
      nextRaw:JSON.stringify(next),inputRaw:this.assemble(this.state)};
  }
  /** A new bounded transport lease will separately admit this projection.
   * Preview only: the attempt journal must activate it before it is adopted. */
  previewUnreservedRecovery(nativeRaw: readonly string[], requestKey: string): TeamBudgetHistoryPreview {
    if (!this.encoded || this.state.pending !== requestKey || this.state.pendingStepId || this.state.terminal)
      throw Error("team_model_request_requires_reconciliation");
    const next = this.project(nativeRaw, requestKey);
    return {bindingId:this.id,rejectedKey:requestKey,recoveryKey:requestKey,expectedRaw:this.encoded,
      nextRaw:JSON.stringify(next),inputRaw:this.assemble(next)};
  }
  /** A completed transport has not been handed to native. Keep the original
   * pending request and step; this preview grants no second model send. */
  previewResponseDelivery(nativeRaw: readonly string[], requestKey: string, modelStepId: string): TeamResponseDeliveryPreview {
    return this.responseDeliveryPreview(nativeRaw, requestKey, modelStepId, false);
  }
  /** The caller must bind this preview to a verified original-step reconciliation and active delivery lease. */
  previewReconciledResponseDelivery(nativeRaw: readonly string[], requestKey: string, modelStepId: string): TeamResponseDeliveryPreview {
    return this.responseDeliveryPreview(nativeRaw, requestKey, modelStepId, true);
  }
  private responseDeliveryPreview(nativeRaw: readonly string[], requestKey: string, modelStepId: string, reconciled: boolean): TeamResponseDeliveryPreview {
    if (!this.encoded || this.state.pending !== requestKey || (this.state.pendingStepId !== modelStepId && !(reconciled && this.state.pendingStepId === undefined)) || this.state.terminal
      || !/^[a-f0-9]{32}$/.test(modelStepId))
      throw Error("team_completed_response_history_unverified");
    const next = this.project(nativeRaw, requestKey); next.pendingStepId = modelStepId;
    return { bindingId: this.id, requestKey, modelStepId, expectedRaw: this.encoded, nextRaw: JSON.stringify(next), inputRaw: this.assemble(next) };
  }
  /** Delivered response and its native rejection remain in the same history.
   * Preview only; the new lease and attempt CAS must authorize the next send. */
  previewDeliveredRejection(nativeRaw:readonly string[],modelStepId:string,requestKey:string):TeamBudgetHistoryPreview{
    if(!this.encoded||this.state.pending!==null||this.state.pendingStepId!==modelStepId||this.state.terminal||!requestKey)
      throw Error("team_delivered_rejection_history_unverified");
    const next=this.project(nativeRaw,requestKey);
    return{bindingId:this.id,rejectedKey:modelStepId,recoveryKey:requestKey,expectedRaw:this.encoded,nextRaw:JSON.stringify(next),inputRaw:this.assemble(next)};
  }
  adoptResponseDelivery(preview: TeamResponseDeliveryPreview): void {
    if (preview.bindingId !== this.id || this.encoded !== preview.expectedRaw || this.journal.readProviderHistory(this.id) !== preview.nextRaw)
      throw Error("team_completed_response_history_unverified");
    this.state = JSON.parse(preview.nextRaw); this.encoded = preview.nextRaw;
  }
  /** One explicit report-only turn. Old tool calls/outputs remain exact;
   * only this turn's prompt and the verified CLI's empty skills update append. */
  previewReportCorrection(nativeRaw: readonly string[], key: string, prompt: string, completed?: TeamCompletedHistoryResponse,
    clock?: { atMs: number; observedAtMs?: number; timeZone?: string }, retained?: TeamRetainedReportInput): TeamBudgetHistoryPreview {
    if (!this.encoded || !this.state.terminal || this.state.pending || !this.state.pendingStepId)
      throw Error("team_report_correction_history_unverified");
    const next = this.project(this.reportCorrectionProjection(nativeRaw, completed), key);
    let addedRaw = next.items.slice(this.state.items.length);
    if (retained) {
      const frozen = validateTeamRetainedReportInput(retained, prompt);
      if (frozen.length > addedRaw.length || frozen.some((raw, i) => raw !== addedRaw[i])) throw Error("team_report_preparation_input_changed");
      addedRaw = addedRaw.slice(frozen.length);
    }
    const added = addedRaw.map(raw => parseTeamJSON(raw) as Record<string, unknown>);
    const skills = "<skills_instructions>\n## Orchestrator skills update\nNo orchestrator skills are currently available.\n</skills_instructions>";
    const environmentsAllowed = new Set<string>();
    if (clock) {
      const observed = clock.observedAtMs ?? clock.atMs;
      if (!Number.isSafeInteger(observed) || observed < clock.atMs || observed - clock.atMs > 600_000)
        throw Error("team_report_correction_clock_invalid");
      environmentsAllowed.add(teamReportCorrectionEnvironment(clock.atMs, clock.timeZone));
      environmentsAllowed.add(teamReportCorrectionEnvironment(observed, clock.timeZone));
    }
    const text = (item: Record<string, unknown>, expected: string | undefined) => expected !== undefined
      && canonicalJSON(item.content) === canonicalJSON([{ type: "input_text", text: expected }]);
    const corrections = added.filter(item => item.role === "user" && text(item, prompt));
    const environments = added.filter(item => item.role === "user" && [...environmentsAllowed].some(environment => text(item, environment)));
    const skillsUpdates = added.filter(item => item.role === "developer" && text(item, skills));
    if (added.length < (retained ? 0 : 1) || added.length > (retained ? 2 : 3) || corrections.length !== (retained ? 0 : 1) || environments.length > 1 || skillsUpdates.length > 1
      || corrections.length + environments.length + skillsUpdates.length !== added.length
      || !retained && added.at(-1) !== corrections[0]
      || new Set(added.map(item => item.id)).size !== added.length
      || added.some(item => item.type !== "message" || typeof item.id !== "string" || !/^msg_[a-f0-9-]{36}$/.test(item.id)
        || Object.keys(item).sort().join(",") !== "content,id,role,type")) throw Error("team_report_correction_prompt_changed");
    next.terminal = false;
    return { bindingId: this.id, rejectedKey: this.state.pendingStepId, recoveryKey: key, expectedRaw: this.encoded,
      nextRaw: JSON.stringify(next), inputRaw: this.assemble(next) };
  }
  /** The native serializer places reasoning before the assistant message when
   * resuming a completed response. Match only that exact two-item response,
   * proved by its committed step and raw output suffix. This changes the
   * comparison view only: upstream history retains every original raw byte. */
  private reportCorrectionProjection(nativeRaw: readonly string[], completed?: TeamCompletedHistoryResponse): readonly string[] {
    if (!completed) return nativeRaw;
    const outputs: string[] = [];
    const response = parseTeamJSON(completed.responseRaw, (path, raw) => {
      if (path.length === 2 && path[0] === "output") outputs.push(raw);
    }) as Record<string, unknown>;
    if (completed.modelStepId !== this.state.pendingStepId || response.status !== "completed"
      || outputs.length > this.state.items.length
      || outputs.some((raw, index) => raw !== this.state.items[this.state.items.length - outputs.length + index]))
      throw Error("team_report_correction_history_unverified");
    if (outputs.length !== 2 || nativeRaw.length < this.state.items.length) return nativeRaw;
    const at = this.state.items.length - 2;
    if (this.state.shadows[at] !== null || this.state.shadows[at + 1] !== null) return nativeRaw;
    const [message, reasoning] = outputs.map(raw => parseTeamJSON(raw) as Record<string, unknown>);
    const [nativeReasoning, nativeMessage] = nativeRaw.slice(at, at + 2).map(raw => parseTeamJSON(raw) as Record<string, unknown>);
    if (message.type !== "message" || message.role !== "assistant" || reasoning.type !== "reasoning"
      || typeof message.id !== "string" || !message.id || typeof reasoning.id !== "string" || !reasoning.id || message.id === reasoning.id
      || nativeMessage.id !== message.id || nativeReasoning.id !== reasoning.id
      || !compatibleNativeProjection(message, nativeMessage) || !compatibleNativeProjection(reasoning, nativeReasoning)
      || !Object.hasOwn(message, "content") || !Object.hasOwn(reasoning, "content") || !Object.hasOwn(reasoning, "summary")
      || !Object.hasOwn(nativeMessage, "content") || !Object.hasOwn(nativeReasoning, "content") || !Object.hasOwn(nativeReasoning, "summary")
      || !sameCompletedMessageContent(message.content, nativeMessage.content)
      || canonicalJSON(reasoning.content) !== canonicalJSON(nativeReasoning.content)
      || canonicalJSON(reasoning.summary) !== canonicalJSON(nativeReasoning.summary)) return nativeRaw;
    const projected = [...nativeRaw]; [projected[at], projected[at + 1]] = [projected[at + 1], projected[at]]; return projected;
  }
  /** The attempt store has already committed both facts in one SQLite CAS. */
  adoptBudgetRecovery(preview: TeamBudgetHistoryPreview): void {
    if (preview.bindingId !== this.id || this.encoded !== preview.expectedRaw || this.journal.readProviderHistory(this.id) !== preview.nextRaw)
      throw Error("team_model_request_requires_reconciliation");
    this.state = JSON.parse(preview.nextRaw); this.encoded = preview.nextRaw;
  }
  private project(nativeRaw: readonly string[], key: string): HistoryState {
    if(nativeRaw.length<this.state.items.length)throw new Error("team_native_history_prefix_shortened");
    const next=structuredClone(this.state);
    for(let index=0;index<next.items.length;index++){
      const shadow=teamBytesDigest(nativeRaw[index]);
      if(next.shadows[index]!==null){if(next.shadows[index]!==shadow)throw new Error("team_native_history_prefix_changed");}
      else {const original=parseTeamJSON(next.items[index]), native=parseTeamJSON(nativeRaw[index]);
        if(!compatibleNativeProjection(original,native))throw new Error("team_native_history_projection_changed");next.shadows[index]=shadow;
      }
    }
    for(const raw of nativeRaw.slice(next.items.length)){parseTeamJSON(raw);next.items.push(raw);next.shadows.push(teamBytesDigest(raw));}
    // Native may deliver several dynamic tool replies before its next HTTP
    // request. Only actual observed outputs absorb their durable reservations.
    if (next.imageReplies) for (const raw of next.items) {
      const item = parseTeamJSON(raw) as Record<string, unknown>;
      if (item.type === "function_call_output" && typeof item.call_id === "string" && Object.hasOwn(next.imageReplies, item.call_id)) {
        const frozen = parseTeamJSON(next.imageReplies[item.call_id]) as Record<string, unknown>;
        if (!sameImageReplyContent(frozen.output, item.output) && !this.matchesAcknowledgedImageReply(frozen.output, item.output)) throw new Error("team_image_reply_changed");
        delete next.imageReplies[item.call_id];
      }
    }
    next.pending=key;delete next.pendingStepId; this.assertReservedBudget(next); return next;
  }
  /** The dispatcher appends a server receipt after reserving the image. Only
   * reconstruct that suffix from the acknowledged local journal; native text
   * alone supplies no authority. This also recovers a stopped native turn. */
  private matchesAcknowledgedImageReply(frozen: unknown, actual: unknown): boolean {
    if (!Array.isArray(frozen) || !Array.isArray(actual) || actual.length !== frozen.length + 1
      || !sameImageReplyContent(frozen, actual.slice(0, -1)) || !this.journal.acknowledgedToolReply) return false;
    const last = actual.at(-1);
    if (last?.type !== "input_text" || typeof last.text !== "string" || Buffer.byteLength(last.text) > 8192) return false;
    try {
      const note = parseTeamJSON(last.text) as any;
      if (note?.schema !== "team-tool-evidence/v1" || typeof note.receipt?.operation_key !== "string") return false;
      const saved = this.journal.acknowledgedToolReply(note.receipt.operation_key);
      if (saved.receipt.run_id !== this.binding.run_id || saved.receipt.task_id !== this.binding.task_id
        || canonicalJSON(saved.receipt) !== canonicalJSON(note.receipt)
        || !sameImageReplyContent(frozen, imageReplyProjection(saved.result.contentItems))) return false;
      return sameImageReplyContent(imageReplyProjection(teamToolReplyWithReceipt(saved.result, saved.receipt).contentItems), actual);
    } catch { return false; }
  }
  complete(key: string, outputRaw: readonly string[]): void {
    if(this.state.pending!==key)throw new Error("team_model_history_step_changed");
    const next=structuredClone(this.state);
    for(const raw of outputRaw){parseTeamJSON(raw);next.items.push(raw);next.shadows.push(null);}
    next.pending=null;this.assemble(next);this.persist(next);
  }
  observeStep(stepId:string):void{
    if(!this.state.pending||!/^[a-f0-9]{32}$/.test(stepId)||(this.state.pendingStepId&&this.state.pendingStepId!==stepId))throw new Error("team_model_history_step_changed");
    this.persist({...this.state,pendingStepId:stepId});
  }
  bindNativeThread(threadId:string):void{
    if(!threadId||(this.state.nativeThread&&this.state.nativeThread!==threadId))throw new Error("team_native_history_thread_changed");
    this.persist({...this.state,nativeThread:threadId});
  }
  /** Before an image write/response, durably reserve its complete native output.
   * No prefix is removed. Native bookkeeping overhead is reserved separately;
   * prepare() still checks the exact eventual serialized request. */
  assertImageReplyBudget(callId: string, contentItems: readonly unknown[]): void {
    if (this.state.pending || this.state.terminal) throw new Error("team_model_request_requires_reconciliation");
    const items = imageReplyProjection(contentItems);
    const extra = JSON.stringify({ type: "function_call_output", call_id: callId, output: items });
    if (!callId || this.state.imageReplies && Object.hasOwn(this.state.imageReplies, callId) && this.state.imageReplies[callId] !== extra) throw new Error("team_image_reply_changed");
    const next = { ...this.state, imageReplies: { ...this.state.imageReplies, [callId]: extra } };
    this.assertReservedBudget(next); this.persist(next);
  }
  private assertReservedBudget(state: HistoryState): void {
    const reserved = Object.values(state.imageReplies ?? {}).reduce((n, raw) => n + Buffer.byteLength(raw) + 8192, 0);
    if (Buffer.byteLength(this.assemble(state)) + reserved > TEAM_HISTORY_BYTE_BUDGET) throw new Error("team_history_too_large");
  }
  markNativeTerminal(): string {
    if(this.state.pending)throw new Error("team_model_request_requires_reconciliation");
    const calls=new Set<string>(), outputs=new Set<string>();
    for(const raw of this.state.items){const item=parseTeamJSON(raw) as Record<string,unknown>;
      if(item.type==="function_call"){if(typeof item.call_id!=="string"||calls.has(item.call_id))throw new Error("team_history_call_conflict");calls.add(item.call_id);}
      if(item.type==="function_call_output"){if(typeof item.call_id!=="string"||!calls.has(item.call_id)||outputs.has(item.call_id))throw new Error("team_history_call_conflict");outputs.add(item.call_id);}
    }
    if(calls.size!==outputs.size)throw new Error("team_history_tool_result_missing");
    const next={...this.state,terminal:true};const raw=this.assemble(next);this.persist(next);return raw;
  }
  beginNextNativeTurn():void{
    if(!this.state.terminal||this.state.pending)throw new Error("team_native_terminal_required");
    this.persist({...this.state,terminal:false});
  }
  private assemble(state:HistoryState):string{
    const prefix=this.prefixRaw.trim(),inside=prefix.slice(1,-1);
    const raw="["+inside+(inside.trim()&&state.items.length?",":"")+state.items.join(",")+"]";
    if(Buffer.byteLength(raw)>TEAM_HISTORY_BYTE_BUDGET)throw new Error("team_history_too_large");return raw;
  }
  private persist(next:HistoryState):void{const encoded=JSON.stringify(next);this.journal.saveProviderHistory(this.id,this.encoded,encoded);this.encoded=encoded;this.state=next;}
}

function imageReplyProjection(contentItems: readonly unknown[]): Record<string, unknown>[] {
  return contentItems.map(value => {
    const item = value as Record<string, unknown>;
    if (item.type === "inputText" && typeof item.text === "string") return { type: "input_text", text: item.text };
    if (item.type === "inputImage" && typeof item.imageUrl === "string" && item.imageUrl.startsWith("data:image/png;base64,")) return { type: "input_image", image_url: item.imageUrl, detail: "original" };
    throw new Error("team_image_reply_invalid");
  });
}

function sameCompletedMessageContent(original: unknown, native: unknown): boolean {
  if (!Array.isArray(original) || !Array.isArray(native) || original.length !== native.length) return false;
  return original.every((part, index) => {
    const projected = native[index];
    // The verified native message serializer omits only an empty annotations
    // list. Nonempty annotations and every text/content field remain exact.
    if (part && projected && typeof part === "object" && typeof projected === "object"
      && part.type === "output_text" && Array.isArray(part.annotations) && part.annotations.length === 0
      && !Object.hasOwn(projected, "annotations")) {
      const { annotations: _empty, ...rest } = part; return canonicalJSON(rest) === canonicalJSON(projected);
    }
    return canonicalJSON(part) === canonicalJSON(projected);
  });
}

function sameImageReplyContent(expected: unknown, actual: unknown): boolean {
  if (!Array.isArray(expected) || !Array.isArray(actual) || expected.length !== actual.length) return false;
  // Native may add IDs/metadata and choose a supported image detail. It must
  // never discard, reorder or replace the frozen facts or actual image URL.
  return expected.every((item, index) => {
    const value = actual[index];
    return value && typeof value === "object" && !Array.isArray(value) && value.type === item.type
      && (item.type === "input_text" ? value.text === item.text
        : item.type === "input_image" && value.image_url === item.image_url);
  });
}

function compatibleNativeProjection(original:unknown,native:unknown):boolean{
  let projected=native;
  if(original&&typeof original==="object"&&!Array.isArray(original)&&native&&typeof native==="object"&&!Array.isArray(native)){
    const a=original as Record<string,unknown>,b=native as Record<string,unknown>;
    // The verified native Responses serializer materializes this absent
    // optional field as null. Accept only that empty top-level reasoning
    // projection; assemble() still sends the untouched upstream raw item.
    if(a.type==="reasoning"&&b.type==="reasoning"&&!Object.hasOwn(a,"encrypted_content")
      &&Object.hasOwn(b,"encrypted_content")&&b.encrypted_content===null){
      const {encrypted_content:_empty,...rest}=b;projected=rest;
    }
    // The HTTP serializer represents that omitted empty array as null even
    // though rollout JSON omits it. Only this proven empty projection varies.
    if(a.type==="reasoning"&&b.type==="reasoning"&&Array.isArray(a.content)&&a.content.length===0&&b.content===null)
      projected={...(projected as Record<string,unknown>),content:[]};
  }
  if(!deletionOnly(original,projected))return false;
  if(original&&typeof original==="object"&&!Array.isArray(original)&&native&&typeof native==="object"&&!Array.isArray(native)){
    const a=original as Record<string,unknown>,b=native as Record<string,unknown>;
    for(const key of ["type","call_id","name","arguments","role","content"])if(key in a&&!(key in b)){
      // Native omits an empty reasoning content array. Preserve the original
      // upstream bytes in assemble(); never permit omission of actual content.
      if(key==="content"&&a.type==="reasoning"&&b.type==="reasoning"&&Array.isArray(a.content)&&a.content.length===0)continue;
      return false;
    }
  }
  return true;
}
function deletionOnly(original:unknown,native:unknown):boolean{
  if(Array.isArray(original))return Array.isArray(native)&&original.length===native.length&&native.every((value,index)=>deletionOnly(original[index],value));
  if(original&&typeof original==="object")return Boolean(native&&typeof native==="object"&&!Array.isArray(native)&&Object.entries(native).every(([key,value])=>Object.hasOwn(original,key)&&deletionOnly((original as Record<string,unknown>)[key],value)));
  return Object.is(original,native);
}
