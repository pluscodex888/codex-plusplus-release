import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import type { NativeSideAdmission, NativeSideCorrelation, NativeSideReceipt } from "./team-native-side-coordinator";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";

export interface TeamNativeSideIngressPorts {
  /** Local identity hint only; never authorizes a request or fetches credentials. */
  handlesThread(threadId: string, expectedNativeTurnId?: string): boolean;
  ownerScope(): Promise<TeamOwnerScopeSnapshot>;
  assertScope(scope: TeamOwnerScopeSnapshot): void;
  primaryIdentity(scope: TeamOwnerScopeSnapshot, threadId: string): { parentRunId: string; nativeTurnId: string } | undefined;
  readThread(scope: TeamOwnerScopeSnapshot, threadId: string): readonly NativeSideReceipt[];
  admit(input: NativeSideAdmission): NativeSideReceipt;
  execute(scope: TeamOwnerScopeSnapshot, clientTurnId: string): Promise<unknown>;
}

export interface TeamNativeSideSteer {
  params: Record<string, unknown>;
  origin: "desktop" | "mobile";
  correlation: NativeSideCorrelation;
  fingerprintId: string;
}

/** Shared by desktop RPC and authenticated mobile control after their normal
 * target/permission checks. Returning null is the sole native passthrough.
 * An error after recognizing a team thread must never fall back to native. */
export class TeamNativeSideIngress {
  constructor(private readonly ports: TeamNativeSideIngressPorts) {}

  async acceptSteer(input: TeamNativeSideSteer): Promise<{
    result: { turnId: string }; receipt: NativeSideReceipt; afterAck(): Promise<void>;
  } | null> {
    const threadId = input.params.threadId;
    if (typeof threadId !== "string" || !this.ports.handlesThread(threadId,
      typeof input.params.expectedTurnId === "string" ? input.params.expectedTurnId : undefined)) return null;
    // Copy before asynchronous owner lookup; renderer code cannot mutate the
    // accepted user message while the host is establishing its current owner.
    const params = parseTeamJSON(canonicalJSON(input.params)) as Record<string, unknown>;
    const correlation = structuredClone(input.correlation);
    const { origin, fingerprintId } = input;
    teamIdentifier(threadId);
    const expectedNativeTurnId = teamIdentifier(params.expectedTurnId);
    if (!Array.isArray(params.input)) throw new Error("team_side_input_invalid");
    for (const key of Object.keys(params)) {
      if (!["threadId", "expectedTurnId", "input", "clientUserMessageId", "additionalContext", "responsesapiClientMetadata"].includes(key)) {
        throw new Error("team_side_native_contract_unverified");
      }
    }
    // Non-null native extensions require a separately verified contract. Do
    // not silently drop data or turn metadata into trusted project directives.
    if (params.additionalContext != null || params.responsesapiClientMetadata != null) throw new Error("team_side_native_context_unverified");
    const scope = await this.ports.ownerScope(); this.ports.assertScope(scope);
    const messageId = params.clientUserMessageId == null
      ? "native-" + teamBytesDigest(canonicalJSON([scope.accountScope, scope.generation, correlation.connectionId,
          correlation.hostId, correlation.webContentsId ?? null, correlation.requestId, correlation.commandId ?? null]))
      : teamIdentifier(params.clientUserMessageId);
    // A lost ACK can be retried after the main turn ends. Resolve its existing
    // receipt before asking for a live parent; never forward that retry to Codex.
    const prior = this.ports.readThread(scope, threadId).filter(row => row.messageId === messageId && row.nativeTurnId === expectedNativeTurnId);
    if (prior.length > 1) throw new Error("team_side_receipt_ambiguous");
    const parent = prior[0] ? { parentRunId: prior[0].parentRunId, nativeTurnId: prior[0].nativeTurnId }
      : this.ports.primaryIdentity(scope, threadId);
    if (!parent || parent.nativeTurnId !== expectedNativeTurnId) throw new Error("team_side_parent_unavailable");
    const receipt = this.ports.admit({ ownerScope: scope, threadId, expectedNativeTurnId, parentRunId: parent.parentRunId,
      messageId, input: params.input, origin, correlation, fingerprintId });
    this.ports.assertScope(scope);
    let acknowledged = false;
    return { result: { turnId: expectedNativeTurnId }, receipt,
      afterAck: async () => {
        if (acknowledged) return;
        acknowledged = true;
        this.ports.assertScope(scope);
        await this.ports.execute(scope, receipt.clientTurnId);
      } };
  }
}

/** Preserve the actual native RPC id/type and ACK schema. Once admitted, a
 * failed delivery leaves a recoverable queued receipt; no native fallback. */
export async function handleTeamNativeDesktopSteer(
  ingress: TeamNativeSideIngress, envelope: unknown,
  identity: { connectionId: string; webContentsId: number; fingerprintId: string },
  send: (message: unknown) => void, executionError: (error: unknown) => void,
): Promise<boolean> {
  const root = record(envelope), request = record(root?.request), params = record(request?.params);
  if (root?.type !== "mcp-request" || root.hostId !== "local" || request?.method !== "turn/steer" || !params
    || typeof request.id !== "string" && typeof request.id !== "number") return false;
  const id = request.id;
  let accepted: Awaited<ReturnType<TeamNativeSideIngress["acceptSteer"]>>;
  try {
    accepted = await ingress.acceptSteer({ params, origin: "desktop", fingerprintId: identity.fingerprintId,
      correlation: { requestId: id, connectionId: identity.connectionId, hostId: "local", webContentsId: identity.webContentsId } });
  } catch (error) {
    const code = error instanceof Error && /^team_[a-z_]+$/.test(error.message) ? error.message : "team_side_intake_unavailable";
    try { send({ type: "mcp-response", hostId: "local", message: { id, error: { code: -32603, message: code } } }); }
    catch (deliveryError) { executionError(deliveryError); }
    return true;
  }
  if (!accepted) return false;
  try { send({ type: "mcp-response", hostId: "local", message: { id, result: accepted.result } }); }
  catch (error) { executionError(error); return true; }
  void accepted.afterAck().catch(executionError);
  return true;
}

function record(value: unknown): Record<string, unknown> | undefined {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : undefined;
}
