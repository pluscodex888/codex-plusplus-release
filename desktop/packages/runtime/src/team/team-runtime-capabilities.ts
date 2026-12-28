import { TEAM_VISUAL_COMPOSITION_RECIPE_REGISTRATION } from "./team-visual-composition-contract";
import { TEAM_VISUAL_COMPOSITION_TOOL } from "./team-native-visual-composition";
import { TEAM_RUNTIME_CAPTURE_TOOL } from "./team-native-runtime-capture";
import { readFileSync, statSync } from "node:fs";
import { isAbsolute } from "node:path";
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT, teamCLIForDigest } from "./codex-team-agent-adapter";
import { getTeamNativeConnectionFence } from "./team-native-connection-fence";
import { TeamOwnedRoleExecutor } from "./team-owned-role-executor";
import { TeamPublicRunSession } from "./team-public-run-session";
import { TeamContextStore, type TeamPublicRunSourceSeed } from "./team-context-store";
import { WindowsNativeTeamHandoffFile } from "./team-native-handoff-file";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, validateTeamContext } from "./team-context-protocol";
import type { PublicTeamBinding } from "./team-public-binding";
import type { PublicTeamWorkspace } from "./team-public-workspace";
import type { AnyPreparedPublicTeamTurn, TeamRequiredCapabilities } from "./public-team-turn-adapter";
import { TEAM_OWNED_VERIFIED_TOOLS } from "./team-owned-tools";
import type { TeamDynamicTool } from "./team-owned-provider";
import { teamFixedWriteCapabilities } from "./team-native-fixed-write";
import { TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION } from "./team-context-document-registry";
import { TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION } from "./team-runtime-capture-documents";
import { TEAM_VISUAL_CANDIDATE_REGISTRATION } from "./team-visual-candidate-draft";

const closed: TeamRequiredCapabilities = Object.freeze({ durableContext: false, rawHistory: false, preToolGate: false,
  roleThreads: false, handoffFileCAS: false, publicEventProjection: false });
const preparedProofs = new WeakMap<AnyPreparedPublicTeamTurn, () => TeamRequiredCapabilities>();
const nativeProofs = new WeakMap<object, { binding: PublicTeamBinding; workspace: PublicTeamWorkspace;
  executable: string; cli(): boolean; file(): boolean; check(): void }>();

/** Opaque, local witnesses captured before freezing a context. They cannot be
 * supplied by request metadata and are reused by the final six-part proof. */
export function prepareTeamRuntimeNativeEvidence(binding: PublicTeamBinding, workspace: PublicTeamWorkspace, executable: string): object {
  const check = () => { if (!binding.assertNativeCapability) throw new Error("team_runtime_native_unverified");
    binding.assertNativeCapability(); workspace.assertWriteOwnership(); };
  check();
  const cli = pinnedCLI(executable), file = workspace.file instanceof WindowsNativeTeamHandoffFile
    ? workspace.file.captureCapabilityProof() : () => false;
  const token = Object.freeze({}); nativeProofs.set(token, { binding, workspace, executable, cli, file, check });
  return token;
}

/** Registry v1 needs the actual fixed writer and native CAS/readback route.
 * The normal public gate still verifies every prepared witness before send. */
export function teamDocumentRegistryCapabilities(evidence: object | undefined, tools: readonly TeamDynamicTool[], worker?: string): Record<string, unknown> {
  const proof = evidence && nativeProofs.get(evidence);
  const writer = TEAM_OWNED_VERIFIED_TOOLS.find(tool => tool.logicalName === "write_file");
  if (!proof || !writer || !tools.includes(writer)) return {};
  const native = teamFixedWriteCapabilities(worker);
  if (!native.available) return {};
  proof.check();
  return proof.cli() && proof.workspace.store instanceof TeamContextStore
    && proof.workspace.file.externalWriterCASVerified === true && proof.file()
    ? { context_document_registry: { schema: "document_registry/v1", write_evidence: "fixed-context-write/v1" },
      visual_comparison_spec_registration: TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION,
      visual_composition_recipe_registration: TEAM_VISUAL_COMPOSITION_RECIPE_REGISTRATION,
      runtime_capture_spec_registration: TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION,
      ...(tools.some(tool => tool.logicalName === "inspect_image") ? { visual_design_candidate_registration: TEAM_VISUAL_CANDIDATE_REGISTRATION } : {}),
      ...(native.visualOperationBegin ? { visual_operation_begin: { schema: "team-visual-operation-begin/v1", tools: ["write_file", ...(tools.includes(TEAM_VISUAL_COMPOSITION_TOOL) ? ["compose_image_assets"] : []), ...(tools.includes(TEAM_RUNTIME_CAPTURE_TOOL) ? ["capture_runtime_page"] : [])] } } : {}) } : {};
}

/** Called only from the trusted native turn observer, never from HTTP fields.
 * The installed fingerprint and the original live transport must remain the
 * same throughout preparation and each control-plane admission. */
export function captureTeamNativeRuntimeProof(input: {
  fingerprint(): { mode: string; id: string } | undefined;
  connection(): object | undefined;
}): () => void {
  const fingerprint = input.fingerprint(), connection = input.connection();
  const raw = connection as { connection?: object; getConnectionState?: () => unknown; readThread?: unknown;
    sendInternalRequest?: unknown; clientRequestQueue?: { dispatch?: unknown } } | undefined;
  const fence = connection && getTeamNativeConnectionFence(connection);
  if (fingerprint?.mode !== "exact" || fingerprint.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
    || !connection || !raw?.connection || typeof raw.getConnectionState !== "function" || typeof raw.readThread !== "function"
    || typeof raw.sendInternalRequest !== "function" || typeof raw.clientRequestQueue?.dispatch !== "function"
    || !fence || !raw.clientRequestQueue) throw new Error("team_runtime_native_unverified");
  const transport = raw.connection, state = raw.getConnectionState, read = raw.readThread,
    internal = raw.sendInternalRequest, queue = raw.clientRequestQueue, dispatch = queue.dispatch;
  const check = () => {
    fence.assertCurrent();
    const current = input.fingerprint();
    if (current?.mode !== "exact" || current.id !== fingerprint.id || input.connection() !== connection
      || raw.connection !== transport || raw.getConnectionState !== state || raw.readThread !== read
      || raw.sendInternalRequest !== internal || raw.clientRequestQueue !== queue || queue.dispatch !== dispatch
      || getTeamNativeConnectionFence(connection) !== fence || state.call(connection) !== "connected") {
      throw new Error("team_runtime_native_changed");
    }
  };
  check(); return check;
}

/** Production factory only. A serialized capabilities object is not a proof.
 * The witnesses are the actual local journal, committed native file, pinned
 * CLI and the executor/session which this prepared turn will consume. */
export function certifyPreparedTeamRuntime(prepared: AnyPreparedPublicTeamTurn, input: {
  binding: PublicTeamBinding; workspace: PublicTeamWorkspace; historyRaw: string;
  ownedExecutable: string; executor: TeamOwnedRoleExecutor; session: TeamPublicRunSession;
  nativeEvidence?: object;
  originalSource?: TeamPublicRunSourceSeed;
}): void {
  const originalSource=input.originalSource;
  const context=prepared.kind==="acceptedRun"?undefined:prepared.context;
  if(prepared.kind==="acceptedRun"&&(!originalSource?.runId||prepared.acceptedRun.runId!==originalSource.runId
    ||canonicalJSON(input.workspace.store.publicRunSourceSeed(originalSource.identity))!==canonicalJSON(originalSource)))throw Error("team_runtime_original_source_unverified");
  const body = context?.body ? Buffer.from(context.body).toString("utf8") : originalSource?.initialContext?.rawBody;
  if (!body) throw new Error("team_runtime_context_unverified");
  const action=context?.action??((parseTeamJSON(body) as Record<string,unknown>).project_id===""?"project_adopt":"project_context");
  const parsed = validateTeamContext(body, action === "project_adopt" ? "adopt" : "submit");
  const id = String(parsed.envelope.idempotency_key);
  const start = prepared.kind==="acceptedRun"?undefined:prepared.startBody, events = prepared.projectEvents, advance = prepared.beforeEvents, driver = prepared.start;
  const sourceRaw=originalSource&&canonicalJSON(originalSource);
  const evidence = input.nativeEvidence ?? prepareTeamRuntimeNativeEvidence(input.binding, input.workspace, input.ownedExecutable);
  const native = nativeProofs.get(evidence);
  if (!native || native.binding !== input.binding || native.workspace !== input.workspace || native.executable !== input.ownedExecutable)
    throw new Error("team_runtime_native_unverified");
  const nativeCLI = native.cli, fileProof = native.file;
  const check = (): TeamRequiredCapabilities => {
    if (!input.binding.assertNativeCapability) return closed;
    input.binding.assertNativeCapability(); input.workspace.assertWriteOwnership();
    if(prepared.kind==="acceptedRun") {
      if(!originalSource||prepared.acceptedRun.runId!==originalSource.runId
        ||canonicalJSON(input.workspace.store.publicRunSourceSeed(originalSource.identity))!==sourceRaw)return closed;
    } else if (prepared.context !== context || !context?.body || Buffer.from(context.body).toString("utf8") !== body || prepared.startBody !== start) return closed;
    if(prepared.projectEvents !== events || prepared.beforeEvents !== advance || prepared.start !== driver)return closed;
    const { store, file } = input.workspace;
    const saved = store.acceptedContext(id) ?? store.pendingContexts().find(value => value.idempotencyKey === id);
    return Object.freeze({
      durableContext: store instanceof TeamContextStore && saved?.rawBody === body,
      rawHistory: parsed.originalHistoryJson === input.historyRaw && (parsed.envelope.history as Record<string, unknown>).mode === "full",
      preToolGate: input.executor instanceof TeamOwnedRoleExecutor && typeof input.executor.execute === "function",
      roleThreads: nativeCLI() && input.executor instanceof TeamOwnedRoleExecutor,
      handoffFileCAS: file.externalWriterCASVerified === true && fileProof(),
      publicEventProjection: input.session instanceof TeamPublicRunSession && typeof events === "function" && typeof advance === "function",
    });
  };
  // Failures during certification remain part of prepare's resource cleanup.
  check(); preparedProofs.set(prepared, check);
}

export function preparedTeamRuntimeCapabilities(prepared: AnyPreparedPublicTeamTurn): TeamRequiredCapabilities {
  try { return preparedProofs.get(prepared)?.() ?? closed; } catch { return closed; }
}

function pinnedCLI(path: string): () => boolean {
  if (!isAbsolute(path)) return () => false;
  const identity = () => { const value = statSync(path, { bigint: true });
    if (!value.isFile()) throw new Error("team_runtime_cli_unverified");
    return [value.dev, value.ino, value.size, value.mtimeNs, value.ctimeNs].join(":"); };
  const before = identity(), matches = teamCLIForDigest(teamBytesDigest(readFileSync(path))) !== undefined;
  if (identity() !== before) throw new Error("team_runtime_cli_changed");
  // Only this attempt reuses its one file hash. Actual role launch retains its
  // independent executable check; an identity change closes this preparation.
  return () => matches && identity() === before;
}
