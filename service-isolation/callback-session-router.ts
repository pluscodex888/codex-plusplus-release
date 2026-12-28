import type { OfficialNativeRequestControl } from "./official-app-server-native-evidence.js";
import { OfficialCallerToolRegistration } from "./official-caller-tool-registration.js";
import { currentLiteToolCatalog, hasUnscopedCallbackPair } from "./current-lite-tool-catalog.js";
import { OfficialAppServerResponsesAdapter, officialRequestSessionId, prepareOfficialLiteIngress } from "./official-app-server-responses-adapter.js";

type Json = Record<string, unknown>;
type Adapter = OfficialAppServerResponsesAdapter;

function routingTools(request: Json): unknown {
  return Array.isArray(request.input) && request.input.length > 1
    ? currentLiteToolCatalog(request) : request.tools;
}

/** Select a process before dispatch. An in-flight call or previous response
 * always stays with its original process, including concurrent HTTP receipts. */
export class CallbackSessionRouter {
  private readonly callbackSessions = new Set<string>();

  clearSessionOwners(): void { this.callbackSessions.clear(); }

  private readonly starting = new Map<string, { owner: Adapter; count: number }>();

  constructor(private readonly primary: Adapter, private readonly callbacks: Adapter,
    private readonly defaultSession?: string) {}

  private active(session: string): Adapter | undefined {
    return this.starting.get(session)?.owner ??
      (this.callbacks.sessionBusy(session) ? this.callbacks : this.primary.sessionBusy(session) ? this.primary : undefined);
  }

  private choose(request: Json, tools: unknown = routingTools(request)): Adapter {
    const session = this.defaultSession ?? officialRequestSessionId(request);
    const previous = request.previous_response_id ?? request.previousResponseId;
    const active = session ? this.active(session) : undefined;
    if (previous != null) {
      const callbackOwner = this.callbacks.hasResponseId(previous);
      const primaryOwner = this.primary.hasResponseId(previous);
      if (callbackOwner && primaryOwner) throw Object.assign(new Error("response_owner_ambiguous"), {statusCode:409});
      const owner = callbackOwner ? this.callbacks : this.primary;
      if (active && active !== owner) throw Object.assign(new Error("response_owner_session_conflict"), {statusCode:409});
      return owner;
    }
    if (active) return active;
    if ((request.tool_choice == null || request.tool_choice === "auto")
        && hasUnscopedCallbackPair(tools) && OfficialCallerToolRegistration.supports(tools)) {
      return this.callbacks;
    }
    return this.primary;
  }

  private async dispatch<T>(request: Json, native: OfficialNativeRequestControl | undefined,
    operation: (adapter: Adapter, delivery: Json, control?: OfficialNativeRequestControl) => Promise<T>): Promise<T> {
    const tools = routingTools(request);
    const owner = this.choose(request, tools);
    const delivery = owner === this.callbacks && !Object.hasOwn(request, "tools")
      && hasUnscopedCallbackPair(tools) ? prepareOfficialLiteIngress(request) : request;
    const session = this.defaultSession ?? officialRequestSessionId(request);
    // Only the primary channel implements the signed alternate-history contract.
    // The standard channel uses the common body and never certifies an alternate.
    const control = owner === this.primary ? native : undefined;
    if (!session) return operation(owner, delivery, control);
    const claim = this.starting.get(session) ?? {owner, count:0};
    claim.count++;
    this.starting.set(session, claim);
    try {
      const result = await operation(owner, delivery, control);
      if (owner === this.callbacks) this.callbackSessions.add(session);
      else this.callbackSessions.delete(session);
      return result;
    }
    finally { if (--claim.count === 0) this.starting.delete(session); }
  }

  start(request: Json, native?: OfficialNativeRequestControl, signal?: AbortSignal) {
    return this.dispatch(request, native, (owner, delivery, control) => owner.start(delivery, control, signal));
  }
  compactHistory(request: Json, signal?: AbortSignal, native?: OfficialNativeRequestControl) {
    return this.dispatch(request, native, (owner, delivery, control) => owner.compactHistory(delivery, signal, control));
  }
  activeToolOutputTurn(request: Json) { return this.choose(request).activeToolOutputTurn(request); }
  readAccountInfo(...args: Parameters<Adapter["readAccountInfo"]>) { return this.primary.readAccountInfo(...args); }
  private controlOwner(session: string) {
    return this.active(session) ?? (this.callbackSessions.has(session) && this.callbacks.hasSession(session)
      ? this.callbacks : this.primary);
  }
  compactSession(session: string) { return this.controlOwner(session).compactSession(session); }
  respondServerRequestForSession(...args: Parameters<Adapter["respondServerRequestForSession"]>) {
    return this.controlOwner(args[0]).respondServerRequestForSession(...args);
  }
}
