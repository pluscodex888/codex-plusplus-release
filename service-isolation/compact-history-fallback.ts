import { createHash } from "node:crypto";
type Json = Record<string, unknown>;
const object = (v: unknown): v is Json => v !== null && typeof v === "object" && !Array.isArray(v);
const localResults = new WeakSet<object>();
export const isLocalHistoryTrim = (value: object): boolean => localResults.has(value);
const callTypes = new Set(["function_call", "custom_tool_call", "tool_search_call"]);
const receiptTypes = new Set(["function_call_output", "custom_tool_call_output", "tool_search_output"]);
const isCall = (item: Json) => callTypes.has(String(item.type)) || String(item.type).endsWith("_call");
const bytes = (v: unknown) => Buffer.byteLength(JSON.stringify(v));
const evidence = (item: Json): Json => ({type:"message",role:"assistant",content:[{type:"output_text",text:
  "[Historical tool evidence only. Do not execute or repeat this tool.]\n"+JSON.stringify(item)}]});

function callReceiptIndices(input: readonly Json[]) {
  const calls = new Map<string, number[]>(), receipts = new Map<string, number[]>();
  for (const [index,item] of input.entries()) {
    if (typeof item.call_id !== "string") continue;
    const map = isCall(item) ? calls : receiptTypes.has(String(item.type)) ? receipts : undefined;
    if (!map) continue;
    const positions = map.get(item.call_id);
    if (positions) positions.push(index);
    else map.set(item.call_id, [index]);
  }
  return {calls, receipts};
}

function* execReceiptPairs(input: readonly Json[], calls: Map<string,number[]>, receipts: Map<string,number[]>) {
  for (const [id, callIndices] of calls) {
    const outputs = receipts.get(id);
    if (callIndices.length !== 1 || !outputs || outputs.length < 2) continue;
    const [call] = callIndices;
    if (input[call].type !== "custom_tool_call" || input[call].name !== "exec"
      || !outputs.every(i => i > call && input[i].type === "custom_tool_call_output")) continue;
    const notices = outputs.filter(i => typeof input[i].output === "string");
    const result = outputs.find(i => Array.isArray(input[i].output));
    if (result === undefined || notices.length !== outputs.length - 1) continue;
    if (notices.length > 1) {
      if (notices.some(i => input[i].name !== "exec")) continue;
      // Separate events can have identical text when their item IDs differ.
      const ids = notices.map(i => JSON.stringify(typeof input[i].id === "string" ? ["id", input[i].id] : ["text", input[i].output]));
      if (new Set(ids).size !== notices.length) continue;
    }
    for (const notice of notices) yield {call, notice, result};
  }
}

/** The callback map owns one result per call. The CLI history retains every original item. */
export function callbackMappingHistory(input: readonly Json[], start: number): readonly Json[] {
  const suffix = start ? input.slice(start) : input;
  if (!input.some(i => i.type === "custom_tool_call_output" && i.name === "exec" && typeof i.output === "string")) return suffix;
  const {calls, receipts} = callReceiptIndices(input);
  const notices = new Set<number>(), precedingCalls = new Map<number,Json>();
  for (const {call, notice, result} of execReceiptPairs(input, calls, receipts)) {
    if (input[notice].name !== "exec") continue;
    notices.add(notice);
    if (call < start && result >= start) precedingCalls.set(result, input[call]);
  }
  if (!notices.size) return suffix;
  const mapping: Json[] = [];
  for (const [index, item] of suffix.entries()) {
    const position = start + index;
    const call = precedingCalls.get(position);
    if (call) mapping.push(call);
    if (!notices.has(position)) mapping.push(item);
  }
  return mapping;
}

/** Derive a readable replacement from this request only. No invented summary,
 * checkpoint, tool result, native proof or model usage. */
export function trimCompactHistory(request: Json, notStarted: boolean): { result: Json; diagnostic: Json } {
  const input = Array.isArray(request.input) ? request.input.filter(object) : [];
  const eligible = input.map((item, index) => ({item, index})).filter(({item}) =>
    item.type !== "compaction" && item.type !== "compaction_trigger" && item.type !== "reasoning");
  const {calls, receipts} = callReceiptIndices(input);
  const groups = new Map<number, number[]>(), unsafe = new Set<number>();
  for (const {item,index} of eligible) {
    if (!isCall(item) && !receiptTypes.has(String(item.type))) continue;
    const c = typeof item.call_id === "string" ? calls.get(item.call_id) ?? [] : [];
    const r = typeof item.call_id === "string" ? receipts.get(item.call_id) ?? [] : [];
    if (c.length !== 1 || r.length !== 1 || c[0] >= r[0]) unsafe.add(index);
    else groups.set(index, [c[0],r[0]]);
  }
  // Stock exec can record a text progress notice and a structured result for
  // one call. Keep both as inert evidence. Under pressure the notice is only
  // eligible together with the result, regardless of their order in history.
  for (const {notice, result} of execReceiptPairs(input, calls, receipts)) groups.set(notice, [result, notice]);
  const candidates = eligible.filter(({item,index}) => !unsafe.has(index) || receiptTypes.has(String(item.type)))
    .map(({item,index}) => ({item:unsafe.has(index)?evidence(item):item,index}));
  const latestUser = candidates.findLast(({item}) => item.role === "user")?.index ?? -1;
  const kept = new Set<number>();
  const add = (index: number) => { for (const member of groups.get(index) ?? [index]) kept.add(member); };
  for (const {item,index} of candidates) if (item.role === "system" || item.role === "developer" || index === latestUser) add(index);
  const sizes = new Map(candidates.map(({item,index}) => [index,bytes(item)+1]));
  let size = [...kept].reduce((n,index) => n+(sizes.get(index) ?? 0),2);
  // Conservative byte cap, never truncate pinned current instructions to make
  // an estimated token count appear to fit.
  const budget = Math.min(256*1024, Math.max(1024,Math.floor(bytes(input)/2)));
  for (const {index} of [...candidates].reverse()) {
    const group = groups.get(index) ?? [index];
    const extra = group.filter(n => !kept.has(n)).reduce((n,i) => n+(sizes.get(i) ?? 0),0);
    if (size+extra <= budget) { add(index);size+=extra; }
  }
  const output = candidates.filter(({index}) => kept.has(index)).map(({item}) => structuredClone(item));
  const digest = createHash("sha256").update(JSON.stringify(output)).digest("hex");
  const result: Json = {id:"local_trim_"+digest.slice(0,32),object:"response.compaction",output,
    ...(notStarted ? {usage:{input_tokens:0,output_tokens:0,total_tokens:0}} : {})};
  localResults.add(result);
  return {result,diagnostic:{inputItems:input.length,outputItems:output.length,inputBytes:bytes(input),outputBytes:bytes(output),
    budgetBytes:budget,pinnedExceedsBudget:size>budget,outputSha256:digest,modelDispatched:!notStarted}};
}

/** Retained tool calls in a streaming response must remain inert history. */
export function localTrimStreamItems(result: Json): Json[] {
  return (Array.isArray(result.output) ? result.output.filter(object) : []).map(item =>
    isCall(item) || receiptTypes.has(String(item.type)) ? evidence(item) : item);
}
