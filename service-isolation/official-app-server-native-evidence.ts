import { createHash } from "node:crypto";
import { LiteCallbackCatalogError, prepareLiteIngress } from "./current-lite-tool-catalog.js";
import type { JsonRpcNotification, OfficialStdioIdentity } from "./official-app-server-http-bridge.js";
import type { OfficialAppServerResponsesTransport } from "./official-app-server-responses-adapter.js";
import { assistantNativeRequiredFailure, completeAssistantNativeStdio, nativeStdioDomain, selectAssistantNative,
  type AssistantNativeMaterial, type AssistantNativeStdioSelection } from "./official-app-server-native-protocol.js";

type Json = Record<string, unknown>;
const object = (v: unknown): v is Json => v !== null && typeof v === "object" && !Array.isArray(v);
const digest = (value: unknown): string => createHash("sha256").update(JSON.stringify(value)).digest("hex");
const RPC_METHODS = new Set(["thread/start", "thread/inject_items", "thread/read", "thread/compact/start", "turn/start"]);

export interface OfficialNativeRequestControl {
  material: AssistantNativeMaterial;
  secret: string;
  onProof?: (proof: string) => void;
}

async function boundedAccountRead(transport: OfficialAppServerResponsesTransport): Promise<unknown> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    return await Promise.race([transport.request("account/read", { refreshToken: false }),
      new Promise<never>((_, reject) => { timer = setTimeout(() => reject(new Error("native_account_read_timeout")), 3_000); timer.unref(); })]);
  } finally { if (timer) clearTimeout(timer); }
}

/** Evidence is about this owned stdio transaction, never the Rust HTTP body.
 * No history or account data is retained after its digest is taken. */
export class NativeStdioCapture {
  private readonly transcript = createHash("sha256");
  private writes = 0;
  private acknowledgements = 0;
  private invalid = false;
  private terminal = false;
  private threadId?: string;
  private turnId?: string;
  private inputSha?: string;
  private readonly responses = new Set<string>();
  private finished = false;

  constructor(private readonly transport: OfficialAppServerResponsesTransport,
    readonly selection: AssistantNativeStdioSelection,
    private readonly control: OfficialNativeRequestControl,
    private readonly identity: OfficialStdioIdentity) {}

  get controlSha256(): string { return this.selection.admission.controlSha256; }

  invalidate(): void { this.invalid = true; }

  setThread(threadId: string): void {
    if (this.threadId && this.threadId !== threadId) this.invalid = true;
    this.threadId = threadId;
  }

  setTurn(turnId: string): void {
    if (this.turnId && this.turnId !== turnId) this.invalid = true;
    this.turnId = turnId;
  }

  setInput(historyItems: readonly Json[], turnInput: unknown): void {
    if (this.inputSha) this.invalid = true;
    this.inputSha = digest({ history_items: historyItems, turn_input: turnInput });
  }

  async request(method: string, params: Json): Promise<unknown> {
    if (!RPC_METHODS.has(method)) { this.invalid = true; return this.transport.request(method, params); }
    if (this.threadId && params.threadId !== this.threadId) this.invalid = true;
    if (JSON.stringify(this.transport.nativeIdentity?.()) !== JSON.stringify(this.identity)) this.invalid = true;
    const expectedParams = JSON.stringify(this.transport.nativeStdioRequestParams?.(method, params) ?? params);
    let written = false;
    const result = await this.transport.request(method, params, { written: frame => {
      // The observer is invoked with the exact line after stdin.write. An ACK
      // below is required as well; an attempted write alone grants no proof.
      if (written) { this.invalid = true; return; }
      written = true;
      try {
        const parsed: unknown = JSON.parse(frame);
        if (!object(parsed) || parsed.method !== method || JSON.stringify(parsed.params) !== expectedParams
          || !frame.endsWith("\n")) { this.invalid = true; return; }
        this.transcript.update(frame); this.writes++;
      } catch { this.invalid = true; }
    } });
    if (!written) this.invalid = true;
    else this.acknowledgements++;
    return result;
  }

  observe(notification: JsonRpcNotification): void {
    const p = object(notification.params) ? notification.params : {};
    if (p.threadId !== this.threadId || !this.turnId) return;
    if (notification.method === "rawResponse/completed") {
      if (p.turnId !== this.turnId || typeof p.responseId !== "string" || !p.responseId || p.responseId.length > 256) return;
      if (this.responses.size >= 64 && !this.responses.has(p.responseId)) this.invalid = true;
      else this.responses.add(p.responseId);
    } else if (notification.method === "turn/completed" && object(p.turn) && p.turn.id === this.turnId) {
      this.terminal = p.turn.status === "completed" && !p.turn.error;
      if (!this.terminal) this.invalid = true;
    }
  }

  async identityMatches(): Promise<boolean> {
    try {
      if (JSON.stringify(this.transport.nativeIdentity?.()) !== JSON.stringify(this.identity)) return false;
      const current = await boundedAccountRead(this.transport);
      return nativeStdioDomain(this.control.material, current, this.selection.model, this.control.secret) === this.selection.domain
        && JSON.stringify(this.transport.nativeIdentity?.()) === JSON.stringify(this.identity);
    } catch { return false; }
  }

  async complete(outputSha256: string, ids?: { runId: string; turnId: string }): Promise<string | undefined> {
    if (this.finished) return;
    this.finished = true;
    if (this.invalid || !this.terminal || !this.threadId || !this.turnId || !this.inputSha
      || !this.writes || this.writes !== this.acknowledgements || !this.responses.size
      || JSON.stringify(this.transport.nativeIdentity?.()) !== JSON.stringify(this.identity)) return;
    try {
      if (!await this.identityMatches()) return;
      return completeAssistantNativeStdio(this.selection, {
        ...this.identity, rpc_transcript_sha256: this.transcript.digest("hex"), rpc_input_sha256: this.inputSha,
        thread_id: this.threadId, turn_id: this.turnId, response_ids: [...this.responses],
      }, outputSha256, this.control.secret, ids);
    } catch { return; } // An optional proof failure never changes a paid result.
  }
}

export async function prepareNativeExecution(transport: OfficialAppServerResponsesTransport, request: Json,
  control: OfficialNativeRequestControl): Promise<{ request: Json; capture?: NativeStdioCapture }> {
  const identity = transport.nativeIdentity?.();
  let domain: string | undefined;
  if (identity) {
    try { domain = nativeStdioDomain(control.material, await boundedAccountRead(transport), String(request.model ?? ""), control.secret); }
    catch { /* Ordinary common continues when optional identity is unavailable. */ }
  }
  const selected = selectAssistantNative(control.material, domain, request);
  if (transport.nativeRawToolCatalog && selected.selection && selected.request !== request) {
    // A signed alternate history must be usable intact. If its catalog would
    // need conversion, continue with the admitted common request without a
    // native evidence claim about the discarded candidate.
    let usable = false;
    try {
      usable = prepareLiteIngress(selected.request) === selected.request;
    } catch (error) {
      if (!(error instanceof LiteCallbackCatalogError)) throw error;
    }
    if (!usable) {
      if (control.material.claims.require_domain) throw assistantNativeRequiredFailure();
      return { request };
    }
  }
  return selected.selection && identity
    ? { request: selected.request, capture: new NativeStdioCapture(transport, selected.selection, control, identity) }
    : { request: selected.request };
}
