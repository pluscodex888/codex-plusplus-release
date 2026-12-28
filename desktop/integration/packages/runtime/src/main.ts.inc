// Integration excerpts from packages/runtime/src/main.ts
// Keep each declaration or statement in its original host scope. Not a standalone module.

// L16 ImportDeclaration
import { TeamVisualMobileDecisionDirectoryIPC } from "./team/team-visual-mobile-decision-directory";

// L19 ImportDeclaration
import { type PublicTeamTurnAdapter, isPublicTeamModel } from "./team/public-team-turn-adapter";

// L20 ImportDeclaration
import { createPublicTeamHostAdapter } from "./team/team-public-host";

// L21 ImportDeclaration
import { isolatedTeamCatalogEntry, teamModelMetadata } from "./team/team-model-metadata";

// L22 ImportDeclaration
import { createTeamModelCatalogSnapshot, readTeamModelCatalogSnapshot, restoreTeamModelCatalog, teamModelCatalogIdentity, type TeamModelCatalogSnapshot } from "./team/team-model-catalog-snapshot";

// L23 ImportDeclaration
import { TeamPublicBindingRegistry, type PublicTeamNativeIntent, type PublicTeamOriginalRunResumeControl } from "./team/team-public-binding";

// L24 ImportDeclaration
import { TeamPublicRuntime } from "./team/team-public-runtime";

// L25 ImportDeclaration
import { recoverVisibleTeamResults } from "./team/team-saved-result-entry";

// L26 ImportDeclaration
import { selectVisibleTeamProject } from "./team/team-project-entry";

// L27 ImportDeclaration
import { listRegisteredTeamProjects } from "./team/team-project-selection-client";

// L28 ImportDeclaration
import { TEAM_PROJECT_ENTRY_BINDING, TEAM_PROJECT_ENTRY_OPEN, TEAM_PROJECT_RESIDENT_SETTING, TEAM_PROJECT_RESIDENT_STATUS, type TeamProjectEntryResult, type TeamProjectResidentStatus } from "./team/team-project-entry-contract";

// L29 ImportDeclaration
import { evaluateTeamProjectAssistantPolicy } from "./team/team-project-assistant-policy";

// L30 ImportDeclaration
import { TEAM_SAVED_RESULTS_BINDING, TEAM_SAVED_RESULTS_RECOVER, type TeamSavedResultStatus } from "./team/team-saved-result-contract";

// L31 ImportDeclaration
import { provideWindowsTeamCommandRuntime } from "./team/team-command-runtime-provider";

// L32 ImportDeclaration
import { existingTeamCommandRuntimeIdentity } from "./team/team-command-runtime-proof";

// L33 ImportDeclaration
import { TeamActiveSourceGuard } from "./team/team-active-source";

// L34 ImportDeclaration
import { CURRENT_TEAM_RELEASE_GATES } from "./team/team-release-policy";

// L35 FirstStatement
let teamActiveSourceGuard: TeamActiveSourceGuard | undefined;

// L36 ImportDeclaration
import { TeamVisualDesignWindow, isTeamVisualDesignSession } from "./team/team-visual-design-window";

// L37 ImportDeclaration
import { TeamVisualDisplayClient } from "./team/team-visual-display-client";

// L38 ImportDeclaration
import { visualRegistrationIssueText } from "./team/team-visual-candidate-journal";

// L39 ImportDeclaration
import { existingTeamVisualDisplayIdentity } from "./team/team-visual-display-identity";

// L40 ImportDeclaration
import { existingTeamVisualDecisionIdentity } from "./team/team-visual-decision-identity";

// L41 ImportDeclaration
import { TeamVisualDecisionClient, TeamVisualDecisionRecoveryClient, type TeamVisualDecisionResult } from "./team/team-visual-decision-client";

// L42 ImportDeclaration
import type { TeamVisualDecisionJournal } from "./team/team-visual-decision-journal";

// L43 ImportDeclaration
import { observeTeamVisualDisplay } from "./team/team-visual-display-reporting";

// L44 ImportDeclaration
import type { TeamVisualDisplaySession } from "./team/team-visual-design-browser";

// L45 ImportDeclaration
import { TeamVisualSourceIPC } from "./team/team-visual-source-ipc";

// L46 ImportDeclaration
import { TeamVisualMobileIPC } from "./team/team-visual-mobile-ipc";

// L47 ImportDeclaration
import { TeamVisualMobileDecisionIPC } from "./team/team-visual-mobile-decision-ipc";

// L48 ImportDeclaration
import type { TeamControlTransport } from "./team/team-control-protocol";

// L49 ImportDeclaration
import type { TeamPreparedVisualGallery } from "./team/team-visual-design-gallery";

// L50 ImportDeclaration
import { WindowsNativeTeamImageArtifactFile } from "./team/team-native-image-artifact-file";

// L51 ImportDeclaration
import { TeamNativeSideCoordinator } from "./team/team-native-side-coordinator";

// L52 ImportDeclaration
import { TeamNativeSideIngress, handleTeamNativeDesktopSteer } from "./team/team-native-side-ingress";

// L53 ImportDeclaration
import { openTeamNativeSideJournal } from "./team/team-native-side-journal";

// L54 ImportDeclaration
import { typedTeamClient } from "./team/team-control-client";

// L55 ImportDeclaration
import { decodeTeamControlJSON } from "./team/team-control-protocol";

// L56 ImportDeclaration
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "./team/codex-team-agent-adapter";

// L57 ImportDeclaration
import { readTeamNativeSideHistory } from "./team/team-native-side-history";

// L58 ImportDeclaration
import { TeamMobileSideHistory } from "./team/team-mobile-side-history";

// L59 ImportDeclaration
import { installTeamNativeConnectionFence, getTeamNativeConnectionFence } from "./team/team-native-connection-fence";

// L60 ImportDeclaration
import { captureTeamNativeRuntimeProof } from "./team/team-runtime-capabilities";

// L61 ImportDeclaration
import { createTeamNativeHistoryHostPort } from "./team/team-native-history-host-port";

// L62 ImportDeclaration
import { readTeamDirectReturnHint, readTeamVisualDecisionProject } from "./team/team-public-workspace";

// L63 ImportDeclaration
import { resolvePhysicalWorkspace, teamContextPaths } from "./team/team-workspace-lock";

// L64 ImportDeclaration
import { TEAM_SIDE_HISTORY_BINDING, TEAM_SIDE_HISTORY_READ, TEAM_SIDE_HISTORY_CHANGED, type TeamSideHistoryRequest } from "./team/team-side-history-contract";

// L65 ImportDeclaration
import { TEAM_FLOW_CONTEXT_AVAILABLE, TEAM_FLOW_OBSERVATIONS_READ } from "./team/team-flow-observation-contract";

// L66 ImportDeclaration
import { parseTeamFlowObservationsRequest, readTeamFlowObservations } from "./team/team-flow-observation-read";

// L67 ImportDeclaration
import type { TeamSqliteDatabase } from "./team/team-workspace-lock";

// L68 ImportDeclaration
import { once as onceTeamResponseEvent } from "node:events";

// L1843 InterfaceDeclaration
interface TeamOriginalExecutionResumeRequest {
  registry: TeamPublicBindingRegistry; control: PublicTeamOriginalRunResumeControl;
  contents: WebContents; intent: PublicTeamNativeIntent; captured: boolean; assertCurrent(): void;
}

// L1847 FirstStatement
const teamOriginalExecutionResumeRequests = new WeakMap<object, TeamOriginalExecutionResumeRequest>();

// L2355 PropertySignature
catalogSnapshot?: TeamModelCatalogSnapshot;

// L2860 PropertySignature
kind?: "team";

// L2861 PropertySignature
team?: Readonly<Record<string, unknown>>;

// L9963 IfStatement
if (previousSource !== target) {
    teamActiveSourceGuard?.invalidate();
    userRoutingRuntime?.reset();
    // A source transition starts a new navigation epoch.  Allow one guarded
    // redirect for an inactive thread in the new source, but do not let a
    // stale renderer request from the previous epoch keep reloading the home
    // route forever.
    inactiveOfficialThreadRouteRedirected.clear();
  }

// L11210 ExpressionStatement
app.on("web-contents-created", (_event, contents) => {
    if (isTeamVisualDesignSession(contents.session)) return;
    wrapOfficialModelListWebContentsSend(contents as unknown as Record<string, unknown>);
    contents.once("destroyed", () => {
      officialThreadReadContextByWebContents.delete(contents.id);
      invalidateTeamVisualMenu(contents.id);
      officialVisibleThreadIDByWebContents.delete(contents.id);
      inactiveOfficialThreadRouteRedirects.delete(contents.id);
      inactiveOfficialThreadRouteRedirected.delete(contents.id);
      officialVisibleThreadNotificationIDByWebContents.delete(contents.id);

    });
  });

// L11258 ExpressionStatement
installCurrentTeamNativeConnectionFence(connection);

// L11378 FunctionDeclaration
function installCurrentTeamNativeConnectionFence(connection: object): void {
  if (!CURRENT_TEAM_RELEASE_GATES.context) return;
  try {
    const selection = currentOfficialClientRuntimeFingerprintSelection();
    const contract = selection?.mode === "exact" ? selection.rule.teamNativeMutation : undefined;
    if (!contract || contract.fingerprintId !== selection?.rule.id) return;
    installTeamNativeConnectionFence(connection, { enabled: true, contract });
  } catch (error) {
    // A missing hook closes native import capability. Existing direct queries
    // and the model bridge must not fail because an opt-in team hook is absent.
    diagnostic("team.native-mutation-fence", "failed", { error: caughtErrorMessage(error) });
  }
}

// L11489 FunctionDeclaration
function installTeamNativeFenceForWindow(contents: WebContents): void {
  if (!CURRENT_TEAM_RELEASE_GATES.context) return;
  try {
    const services = asRecord(getCodexWindowServices());
    if (typeof services?.getContextForWebContents !== "function") return;
    const context = asRecord(services.getContextForWebContents.call(services, contents));
    const registry = asRecord(context?.appServerConnectionRegistry);
    if (typeof registry?.getMaybeConnection !== "function") return;
    const connection = registry.getMaybeConnection.call(registry, "local");
    if (connection && (typeof connection === "object" || typeof connection === "function")) {
      installCurrentTeamNativeConnectionFence(connection);
    }
  } catch (error) {
    diagnostic("team.native-mutation-fence", "failed", { error: caughtErrorMessage(error) });
  }
}

// L11506 FunctionDeclaration
function teamNativeConnectionForWindow(contents?: WebContents): object | undefined {
  const services = asRecord(getCodexWindowServices());
  // Mobile resolves precisely the same primary-window registry as
  // WindowServicesDesktopRuntimeSourceResolverV1. Never use a focused fallback.
  const window = contents ? undefined : typeof services?.getPrimaryWindow === "function"
    ? asRecord(services.getPrimaryWindow.call(services)) : undefined;
  const sender = contents ?? window?.webContents;
  if (!sender || typeof services?.getContextForWebContents !== "function") return undefined;
  const context = asRecord(services.getContextForWebContents.call(services, sender));
  const registry = asRecord(context?.appServerConnectionRegistry);
  const connection = typeof registry?.getMaybeConnection === "function" ? registry.getMaybeConnection.call(registry, "local") : undefined;
  return connection && (typeof connection === "object" || typeof connection === "function") ? connection : undefined;
}

// L11537 PropertyAssignment
currentConnection: () => teamNativeConnectionForWindow()

// L11547 FunctionDeclaration
async function withCurrentTeamDirectReturn<T>(input: {
  threadId: string; targetModel?: string; connection?: object; contents?: WebContents;
  desktopRequestId?: string | number;
  onPrepare?(): void;
}, dispatch: (beforeSend?: () => void) => Promise<T>): Promise<T> {
  if (!TEAM_CONTEXT_TRANSPORT_ENABLED || isPublicTeamModel(input.targetModel)) return dispatch();
  if (!currentTeamActiveSourceGuard().isActive()) return dispatch();
  const localAppData = process.env.LOCALAPPDATA;
  if (!localAppData || !isAbsolute(localAppData)) return dispatch();
  const openReadonly = (path: string) => {
    const sqlite = optionalRequire("node:sqlite") as { DatabaseSync?: new (path: string, options?: { readOnly?: boolean }) => TeamSqliteDatabase };
    if (!sqlite.DatabaseSync) throw new Error("team_sqlite_unavailable");
    return new sqlite.DatabaseSync(path, { readOnly: true });
  };
  if (!readTeamDirectReturnHint(localAppData, input.threadId, openReadonly)) return dispatch();
  input.onPrepare?.();
  const selection = currentOfficialClientRuntimeFingerprintSelection();
  if (selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId) throw new Error("team_runtime_unverified");
  if (!input.targetModel || input.targetModel !== input.targetModel.trim()) throw new Error("team_return_target_invalid");
  if (input.contents && input.desktopRequestId === undefined) throw new Error("team_return_request_invalid");
  const currentConnection = () => teamNativeConnectionForWindow(input.contents);
  const connection = input.connection ?? currentConnection(), raw = asRecord(connection);
  if (!connection || currentConnection() !== connection || !raw || typeof raw.readThread !== "function" || typeof raw.getConnectionState !== "function") throw new Error("team_native_connection_unavailable");
  const readThread = raw.readThread, getConnectionState = raw.getConnectionState;
  const fence = getTeamNativeConnectionFence(connection);
  if (!fence) throw new Error("team_history_native_fence_unavailable");
  const transport = raw.connection, client = currentTeamBridgeClient();
  const aborted = new AbortController(), signal = AbortSignal.any([aborted.signal, AbortSignal.timeout(60_000)]);
  const onDestroyed = () => aborted.abort(new Error("team_return_client_closed"));
  input.contents?.once("destroyed", onDestroyed);
  try {
    return await fence.withExclusiveThread(input.threadId, async () => {
      if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable");
      const scope = await client.teamAccountScope(signal);
      const assertCurrent = () => {
        signal.throwIfAborted();
        const currentFingerprint = currentOfficialClientRuntimeFingerprintSelection();
        if (currentTeamBridgeClient() !== client || !client.isTeamAccountScopeCurrent?.(scope)
          || currentConnection() !== connection || raw.connection !== transport || raw.readThread !== readThread || raw.getConnectionState !== getConnectionState || getConnectionState.call(connection) !== "connected"
          || currentFingerprint?.mode !== "exact" || currentFingerprint.rule.id !== selection.rule.id) throw new Error("team_return_source_changed");
      };
      assertCurrent();
      const thread = asRecord(await readThread.call(connection, input.threadId, { includeTurns: true }));
      assertCurrent();
      if (thread?.id !== input.threadId || thread.sessionId !== input.threadId || typeof thread.cwd !== "string" || !isAbsolute(thread.cwd)) throw new Error("team_history_native_identity_mismatch");
      const physical = resolvePhysicalWorkspace(thread.cwd);
      return currentPublicTeamRuntime().withPreparedDirectReturn({ ownerScope: scope, physical,
        threadId: input.threadId, targetModel: input.targetModel!, signal,
        createNativePort: workspace => {
          const port = createTeamNativeHistoryHostPort({ enabled: true,
            fingerprint: { mode: selection.mode, id: selection.rule.id }, connection, currentConnection,
            ownerScope: scope, assertOwnerScope: assertCurrent, registration: workspace.store.registration,
            assertWriteOwnership: () => workspace.assertWriteOwnership(), sessionId: input.threadId, threadId: input.threadId,
            nativeHome: DESKTOP_CODEX_HOME, resolveRollout: id => readCodexSessionRolloutPathForRuntime(DESKTOP_CODEX_HOME, id) });
          if (!port) throw new Error("team_history_native_port_unavailable");
          return port;
        },
      }, async () => {
        assertCurrent();
        if (input.desktopRequestId !== undefined && input.contents) return fence.waitForDesktopDispatch({
          requestId: input.desktopRequestId, threadId: input.threadId, webContentsId: input.contents.id, assertCurrent, signal,
        }, dispatch);
        return dispatch(assertCurrent);
      });
    });
  } finally { input.contents?.removeListener("destroyed", onDestroyed); }
}

// L11624 IfStatement
if (originalResume) {
      teamOriginalExecutionResumeRequests.delete(args[0]);
      if (event.sender !== originalResume.contents) throw new Error("team_original_resume_source_changed");
      originalResume.assertCurrent();
    }

// L11630 ExpressionStatement
installTeamNativeFenceForWindow(event.sender);

// L11673 IfStatement
if (modelBinding.blocked) {
        if (originalResume) throw new Error("team_original_resume_source_changed");
        return undefined;
      }

// L11678 IfStatement
if (TEAM_NATIVE_SIDE_ENABLED && await maybeHandleTeamDesktopSteer(event, args[0])) return undefined;

// L11697 IfStatement
if (originalResume) {
        if (!originalResume.captured) throw new Error("team_original_resume_control_not_captured");
        originalResume.assertCurrent();
      }

// L11704 IfStatement
if (isLocalOfficialAppServerRequestEnvelope(args[0]) && request?.method === "turn/start" && typeof params?.threadId === "string") {
      let prepared = false;
      try {
        return await withCurrentTeamDirectReturn({ threadId: params.threadId,
          targetModel: typeof params.model === "string" ? params.model : undefined, contents: event.sender,
          desktopRequestId: typeof request.id === "string" || typeof request.id === "number" ? request.id : undefined,
          onPrepare: () => { prepared = true; },
        }, () => Promise.resolve(listener(event, ...args)));
      } catch (error) {
        if (!prepared) throw error;
        diagnostic("team.direct-return", "failed", { code: "team_direct_return_failed" });
        if (!(error instanceof Error && (error as Error & { nativeResponseReported?: boolean }).nativeResponseReported)) {
          try { event.sender.send(DESKTOP_MESSAGE_FOR_VIEW_CHANNEL, { type: OFFICIAL_APP_SERVER_RESPONSE_TYPE, hostId: "local",
            message: { id: request.id, error: { code: -32603, message: "team_direct_return_failed" } } }); } catch { /* Closed renderer; never replay. */ }
        }
        return undefined;
      }
    }

// L12519 PropertyAssignment
onLocalConnectionResolved: installCurrentTeamNativeConnectionFence

// L12520 PropertyAssignment
withPreparedDirectReturn: <T>(input: { connection: object; threadId: string; targetModel?: string }, dispatch: (beforeSend?: () => void) => Promise<T>) =>
      withCurrentTeamDirectReturn(input, dispatch)

// L12522 PropertyAssignment
teamSideIngress: TEAM_NATIVE_SIDE_ENABLED && TEAM_CONTEXT_TRANSPORT_ENABLED
      && selection?.mode === "exact" && selection.rule.id === WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
      ? teamNativeSideHost?.ingress : undefined

// L12525 PropertyAssignment
teamSideHistory: TEAM_NATIVE_SIDE_ENABLED && TEAM_CONTEXT_TRANSPORT_ENABLED
      && selection?.mode === "exact" && selection.rule.id === WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
      ? teamNativeSideHost?.mobileHistory : undefined

// L12528 PropertyAssignment
teamVisualSource: TEAM_VISUAL_SOURCE_IPC_ENABLED && TEAM_CONTEXT_TRANSPORT_ENABLED
      && selection?.mode === "exact" && selection.rule.id === WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
      ? currentTeamVisualSourceIPC() : undefined

// L12533 PropertyAssignment
teamVisualMetadataReview: TEAM_VISUAL_MOBILE_DISPLAY_IPC_ENABLED && TEAM_VISUAL_SOURCE_IPC_ENABLED && TEAM_CONTEXT_TRANSPORT_ENABLED
      && selection?.mode === "exact" && selection.rule.id === WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId

// L12535 PropertyAssignment
teamVisualMobile: TEAM_VISUAL_MOBILE_DISPLAY_IPC_ENABLED && TEAM_VISUAL_SOURCE_IPC_ENABLED && TEAM_CONTEXT_TRANSPORT_ENABLED
      && selection?.mode === "exact" && selection.rule.id === WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
      ? currentTeamVisualMobileIPC() : undefined

// L12538 PropertyAssignment
teamVisualReviewAvailable: currentTeamVisualMobileReviewAvailable

// L12539 PropertyAssignment
teamVisualDecisionProject: currentTeamVisualMobileDecisionProject

// L12540 PropertyAssignment
teamVisualMobileDecisionDirectory: TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_IPC_ENABLED && TEAM_CONTEXT_TRANSPORT_ENABLED
      && selection?.mode === "exact" && selection.rule.id === WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
      ? currentTeamVisualMobileDecisionDirectoryIPC() : undefined

// L12543 PropertyAssignment
teamVisualMobileDecision: TEAM_VISUAL_MOBILE_DECISION_IPC_ENABLED && TEAM_CONTEXT_TRANSPORT_ENABLED
      && selection?.mode === "exact" && selection.rule.id === WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
      ? currentTeamVisualMobileDecisionIPC() : undefined

// L14574 IfStatement
if (TEAM_CONTEXT_TRANSPORT_ENABLED && method === "turn/interrupt" && requestThreadID && isLocalOfficialAppServerRequestEnvelope(message)) {
    void (async () => {
      if (!publicTeamRuntime) return;
      const client = currentTeamBridgeClient();
      if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable");
      const scope = await client.teamAccountScope();
      await publicTeamRuntime.cancelNativeThread(scope, requestThreadID);
    })().catch(() => diagnostic("team.native-cancel", "failed", { code: "team_cancel_pending" }));
  }

// L14583 IfStatement
if (TEAM_CONTEXT_TRANSPORT_ENABLED && isTurnStartRequest && isLocalOfficialAppServerRequestEnvelope(message) && isPublicTeamModel(params?.model)) {
    try {
      if (originalResume && originalResume.registry !== currentPublicTeamBindings()) throw new Error("team_original_resume_source_changed");
      currentTeamActiveSourceGuard().assertActive();
      const contents = Number.isSafeInteger(webContentsID) ? webContents.fromId(Number(webContentsID)) : undefined;
      if (TEAM_EXECUTION_ENABLED && webContentsID !== undefined && !contents) throw new Error("team_native_window_unavailable");
      const nativeProof = TEAM_EXECUTION_ENABLED ? captureTeamNativeRuntimeProof({
        fingerprint: () => { const selected = currentOfficialClientRuntimeFingerprintSelection(); return selected ? { mode: selected.mode, id: selected.rule.id } : undefined; },
        connection: () => contents?.isDestroyed() ? undefined : teamNativeConnectionForWindow(contents),
      }) : undefined;
      currentPublicTeamBindings().capture({ requestId: id, threadId: requestThreadID!, model: String(params!.model),
        input: Array.isArray(params?.input) ? params.input : [], ...(typeof params?.cwd === "string" ? { cwd: params.cwd } : {}) }, nativeProof, originalResume?.control);
      if (originalResume) originalResume.captured = true;
    }
    catch (error) {
      publicTeamBindings?.discard(requestThreadID!, originalResume ? id : undefined);
      diagnostic("team.native-intent", "failed", { code: "team_native_intent_invalid" });
      if (originalResume) throw error;
    }
  }

// L14630 IfStatement
if (
    isConversationVisibilityRequest
    && requestedThreadID
    && !inactiveBackgroundRead
    && Number.isSafeInteger(webContentsID)
    && Number(webContentsID) > 0
  ) {
    const targetWebContents = webContents.fromId(Number(webContentsID));
    if (inactiveConversationRoute && targetWebContents && !targetWebContents.isDestroyed()) {
      scheduleInactiveOfficialThreadRouteRedirect(
        targetWebContents,
        requestedThreadID,
        requestedThreadSource!,
        activeModelSourceFromState(),
        method,
      );
    }
    // Preserve read-only route restoration in older renderers (803). Reads
    // excluded above must not erase the selected thread or its redirect guard.
    // An explicit inactive thread/resume still enforces source isolation.
    const numericWebContentsID = Number(webContentsID);
    if (inactiveConversationRoute || officialVisibleThreadIDByWebContents.get(numericWebContentsID) !== requestedThreadID) invalidateTeamVisualMenu(numericWebContentsID);
    if (!inactiveConversationRoute) {
      officialVisibleThreadIDByWebContents.set(numericWebContentsID, requestedThreadID);
      inactiveOfficialThreadRouteRedirected.delete(numericWebContentsID);
    } else {
      officialVisibleThreadIDByWebContents.delete(numericWebContentsID);
      officialVisibleThreadNotificationIDByWebContents.delete(numericWebContentsID);
    }
    const notificationChanged =
      officialVisibleThreadNotificationIDByWebContents.get(numericWebContentsID) !== requestedThreadID;
    if (!inactiveConversationRoute && notificationChanged) {
      officialVisibleThreadNotificationIDByWebContents.set(
        numericWebContentsID,
        requestedThreadID,
      );
    }
    if (!inactiveConversationRoute && notificationChanged && targetWebContents && !targetWebContents.isDestroyed()) {
      // The selected DOM row can arrive before main records the official
      // thread/read or thread/resume. Complete that visit from this verified
      // boundary once, instead of leaving a rejected renderer hint stranded.
      currentUserRoutingRuntime().context(requestedThreadID, BrowserWindow.fromWebContents(targetWebContents));
      targetWebContents.send(QUOTA_PACKET_RECOVERY_CONTEXT_CHANNEL);
      targetWebContents.send(GENERATED_IMAGE_VISIBLE_THREAD_CHANNEL, {
        schema: "codexpp-generated-image-visible-thread-v1",
        threadId: requestedThreadID,
      });
    }
    const packet = currentQuotaRewardState().activatedPacket;
    diagnostic("quota-reward.visible-thread", "ok", {
      method,
      phase: "request",
      targetPresent: Boolean(targetWebContents),
      notificationChanged,
      threadMatchesPacket: Boolean(
        packet && requestedThreadID === packet.localAnchor.threadId,
      ),
    });
  }

// L14958 IfStatement
if (TEAM_CONTEXT_TRANSPORT_ENABLED && !hasError && pending.method === "turn/start" && pending.requestedThreadID) {
    const started = asRecord(asRecord(response?.result)?.turn);
    if (typeof started?.id === "string") currentPublicTeamBindings().acceptStarted(pending.requestedThreadID, id, started.id);
  }

// L15040 IfStatement
if (hasError) {
    invalidateTeamVisualMenu(targetWebContents.id);
    officialVisibleThreadIDByWebContents.delete(targetWebContents.id);
    targetWebContents.send(QUOTA_PACKET_RECOVERY_CONTEXT_CHANNEL);
    diagnostic("quota-reward.visible-thread", "failed", {
      method: "thread/resume",
      phase: "response",
    });
    return;
  }

// L16030 FirstStatement
const changed = writeTextFileAtomicallyIfChanged(
    CODEXPP_MODEL_CATALOG_FILE,
    // Team entries are selector metadata, not native CLI ModelInfo records.
    // Keep them in the UI catalog; the CLI deserializes every disk entry.
    `${JSON.stringify({ ...result.catalog, models: result.catalog.models.filter(entry => !String(entry.slug ?? entry.id ?? "").startsWith("team:")) }, null, 2)}\n`,
  );

// L18284 FirstStatement
const TEAM_CONTEXT_TRANSPORT_ENABLED = CURRENT_TEAM_RELEASE_GATES.context;

// L18285 FirstStatement
const TEAM_DISPATCH_TRANSPORT_ENABLED = CURRENT_TEAM_RELEASE_GATES.dispatch;

// L18286 FirstStatement
let publicTeamBindings: TeamPublicBindingRegistry | undefined;

// L18287 FirstStatement
let publicTeamRuntime: TeamPublicRuntime | undefined;

// L18290 FirstStatement
const TEAM_NATIVE_SIDE_ENABLED = CURRENT_TEAM_RELEASE_GATES.nativeSide;

// L18291 FirstStatement
const TEAM_EXECUTION_ENABLED = CURRENT_TEAM_RELEASE_GATES.execution;

// L18294 FirstStatement
const TEAM_VISUAL_DISPLAY_ENABLED = process.env.CODEXPP_TEAM_VISUAL_DISPLAY_ENABLED === "true";

// L18295 FirstStatement
const TEAM_VISUAL_DECISIONS_ENABLED = process.env.CODEXPP_TEAM_VISUAL_DECISIONS_ENABLED === "true";

// L18297 FirstStatement
const TEAM_VISUAL_SOURCE_IPC_ENABLED = process.env.CODEXPP_TEAM_VISUAL_SOURCE_IPC_ENABLED === "true";

// L18298 FirstStatement
const TEAM_VISUAL_MOBILE_DISPLAY_IPC_ENABLED = process.env.CODEXPP_TEAM_VISUAL_MOBILE_DISPLAY_IPC_ENABLED === "true";

// L18299 FirstStatement
const TEAM_VISUAL_MOBILE_DECISION_IPC_ENABLED = process.env.CODEXPP_TEAM_VISUAL_MOBILE_DECISION_IPC_ENABLED === "true";

// L18300 FirstStatement
const TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_IPC_ENABLED = process.env.CODEXPP_TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_IPC_ENABLED === "true";

// L18301 FirstStatement
let teamVisualSourceIPC: TeamVisualSourceIPC | undefined;

// L18302 FirstStatement
let teamVisualMobileIPC: TeamVisualMobileIPC | undefined;

// L18303 FirstStatement
let teamVisualMobileDecisionIPC: TeamVisualMobileDecisionIPC | undefined;

// L18304 FirstStatement
let teamVisualMobileDecisionDirectoryIPC: TeamVisualMobileDecisionDirectoryIPC | undefined;

// L18305 FunctionDeclaration
async function currentTeamVisualMobileDecisionProject(threadId: string): Promise<string | undefined> {
  if (!(TEAM_VISUAL_MOBILE_DECISION_IPC_ENABLED || TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_IPC_ENABLED) || !TEAM_CONTEXT_TRANSPORT_ENABLED) return undefined;
  const localAppData = process.env.LOCALAPPDATA;
  if (!localAppData || !isAbsolute(localAppData)) return undefined;
  const client = currentTeamBridgeClient();
  const currentHost = () => {
    const selection = currentOfficialClientRuntimeFingerprintSelection();
    if (currentTeamBridgeClient() !== client || selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
      || getActiveAgentProvider() !== "relay" || !isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))) throw Error("team_visual_mobile_owner_changed");
  };
  try {
    currentHost();
    const sqlite = optionalRequire("node:sqlite") as { DatabaseSync?: new (path: string, options: { readOnly: true }) => TeamSqliteDatabase };
    if (!sqlite.DatabaseSync) return undefined;
    const openReadOnly = (path: string) => new sqlite.DatabaseSync!(path, { readOnly: true });
    // Ordinary threads never trigger an owner refresh, registry initialization,
    // directory query or worker merely because the mobile UI reads a thread.
    if (!readTeamDirectReturnHint(localAppData, threadId, openReadOnly) || !client.teamAccountScope) return undefined;
    const owner = await client.teamAccountScope(); currentHost();
    const check = () => { currentHost(); if (!client.isTeamAccountScopeCurrent?.(owner)) throw Error("team_owner_scope_stale"); };
    return readTeamVisualDecisionProject(localAppData, owner.accountScope, threadId, openReadOnly, check);
  } catch { return undefined; } // An optional hint never grants or changes facts.
}

// L18328 FunctionDeclaration
function currentTeamVisualMobileDecisionDirectoryIPC(): TeamVisualMobileDecisionDirectoryIPC {
  return teamVisualMobileDecisionDirectoryIPC ??= new TeamVisualMobileDecisionDirectoryIPC({ context: async (_projectId, guard) => {
    const client = currentTeamBridgeClient(), signal = new AbortController().signal;
    const assertHost = () => {
      guard.assertCurrent(); guard.assertCallCurrent();
      const selection = currentOfficialClientRuntimeFingerprintSelection();
      if (!TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_IPC_ENABLED || !TEAM_CONTEXT_TRANSPORT_ENABLED || currentTeamBridgeClient() !== client
        || selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
        || getActiveAgentProvider() !== "relay" || !isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))) throw Error("team_visual_mobile_owner_changed");
    };
    assertHost(); if (!client.teamAccountScope || !client.teamContextCapabilities || !client.teamControl) throw Error("team_transport_unavailable");
    const owner = await client.teamAccountScope(signal); assertHost();
    const assertCurrent = () => { assertHost(); if (!client.isTeamAccountScopeCurrent?.(owner)) throw Error("team_owner_scope_stale"); };
    assertCurrent();
    // Read directly from the authenticated transport. No workspace initialization,
    // SQLite decision journal, live run, gallery or signing key is needed.
    return { signal, assertCurrent, transport: {
      teamContextCapabilities: () => client.teamContextCapabilities!(),
      teamControl: (request, requestSignal) => client.teamControl!(request, requestSignal),
    } };
  } });
}

// L18350 FunctionDeclaration
function currentTeamVisualMobileDecisionIPC(): TeamVisualMobileDecisionIPC {
  return teamVisualMobileDecisionIPC ??= new TeamVisualMobileDecisionIPC({
    reviews: { captureDecision: (params, guard, approve) => currentTeamVisualMobileIPC().captureDecision(params, guard, approve) },
    context: async (projectId, guard) => {
      const client = currentTeamBridgeClient(), signal = new AbortController().signal;
      const assertHost = () => {
        guard.assertCurrent(); guard.assertCallCurrent();
        const selection = currentOfficialClientRuntimeFingerprintSelection();
        if (!TEAM_VISUAL_MOBILE_DECISION_IPC_ENABLED || !TEAM_CONTEXT_TRANSPORT_ENABLED || currentTeamBridgeClient() !== client
          || selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
          || getActiveAgentProvider() !== "relay" || !isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))) throw Error("team_visual_mobile_owner_changed");
      };
      assertHost(); if (!client.teamAccountScope) throw Error("team_owner_scope_unavailable");
      const owner = await client.teamAccountScope(signal); assertHost();
      const runtime = currentPublicTeamRuntime(), context = runtime.mobileVisualDecisionContext(owner, projectId, signal);
      const assertCurrent = () => { assertHost(); context.assertCurrent(); if (publicTeamRuntime !== runtime || !client.isTeamAccountScopeCurrent?.(owner)) throw Error("team_visual_mobile_owner_changed"); };
      assertCurrent(); return { ...context, assertCurrent };
    },
    identity: context => existingTeamVisualDecisionIdentity({ assertHost: () => context.assertCurrent(), readExistingKey: () => {
      validateMobileControlIdentityPrivateKeyFile(); return readFileSync(MOBILE_CONTROL_IDENTITY_PRIVATE_KEY_FILE);
    } }),
  });
}

// L18373 FunctionDeclaration
function currentTeamVisualMobileReviewAvailable(threadId: string): boolean {
  if (!TEAM_VISUAL_MOBILE_DISPLAY_IPC_ENABLED || !TEAM_VISUAL_SOURCE_IPC_ENABLED || !TEAM_CONTEXT_TRANSPORT_ENABLED
    || !currentTeamActiveSourceGuard().isActive()
    || !publicTeamRuntime?.visualReviewAvailable(threadId)) return false;
  const selection = currentOfficialClientRuntimeFingerprintSelection();
  if (selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
    || getActiveAgentProvider() !== "relay" || !isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))) return false;
  try {
    existingTeamVisualDisplayIdentity({ assertHost: () => {}, readExistingKey: () => {
      validateMobileControlIdentityPrivateKeyFile(); return readFileSync(MOBILE_CONTROL_IDENTITY_PRIVATE_KEY_FILE);
    } });
    return true;
  } catch { return false; }
}

// L18387 FunctionDeclaration
function currentTeamVisualMobileIPC(): TeamVisualMobileIPC {
  return teamVisualMobileIPC ??= new TeamVisualMobileIPC({ source: currentTeamVisualSourceIPC(), identity: capture => {
    const client = currentTeamBridgeClient();
    const assertHost = () => {
      capture.assertCurrent();
      if (!currentTeamVisualMobileReviewAvailable(capture.display.threadId) || currentTeamBridgeClient() !== client
        || !client.isTeamAccountScopeCurrent?.(capture.owner)) throw new Error("team_visual_mobile_owner_changed");
    };
    assertHost();
    return existingTeamVisualDisplayIdentity({ assertHost, readExistingKey: () => {
      validateMobileControlIdentityPrivateKeyFile(); return readFileSync(MOBILE_CONTROL_IDENTITY_PRIVATE_KEY_FILE);
    } });
  } });
}

// L18401 FunctionDeclaration
function currentTeamVisualSourceIPC(): TeamVisualSourceIPC {
  return teamVisualSourceIPC ??= new TeamVisualSourceIPC({ browser: async (threadId, signal) => {
    const runtime = publicTeamRuntime, client = currentTeamBridgeClient();
    const assertCurrent = () => {
      signal.throwIfAborted();
      const selection = currentOfficialClientRuntimeFingerprintSelection();
      if (!TEAM_VISUAL_SOURCE_IPC_ENABLED || !TEAM_CONTEXT_TRANSPORT_ENABLED || !runtime || publicTeamRuntime !== runtime
        || !runtime.hasPrimaryThread(threadId) || currentTeamBridgeClient() !== client
        || selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
        || getActiveAgentProvider() !== "relay" || !isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))) {
        throw new Error("team_visual_current_host_unavailable");
      }
    };
    assertCurrent();
    if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable");
    const owner = await client.teamAccountScope(signal); assertCurrent();
    return runtime!.visualDesignBrowser(owner, threadId, signal);
  } });
}

// L18420 FirstStatement
const teamVisualMenuRequests = new Map<number, AbortController>();

// L18421 FunctionDeclaration
function invalidateTeamVisualMenu(contentsId: number): void {
  teamVisualMenuRequests.get(contentsId)?.abort(new Error("team_visual_navigation_changed"));
}

// L18424 FunctionDeclaration
export async function openTeamVisualDesignGalleryForHost(gallery: TeamPreparedVisualGallery,
  owner: Parameters<TeamPublicRuntime["primaryIdentity"]>[0], parentWebContentsId: number,
  display: { session: TeamVisualDisplaySession; transport: TeamControlTransport; signal: AbortSignal; assertCurrent(): void;
    decisions?(): { clientTurnId: string; journal: TeamVisualDecisionJournal } }): Promise<TeamVisualDesignWindow> {
  if (!TEAM_VISUAL_DISPLAY_ENABLED) throw new Error("team_visual_display_disabled");
  const parentContents = webContents.fromId(parentWebContentsId), parent = parentContents && BrowserWindow.fromWebContents(parentContents);
  const client = currentTeamBridgeClient(), threadId = display.session.threadId;
  const assertHost = () => {
    display.signal.throwIfAborted();
    display.assertCurrent();
    const selection = currentOfficialClientRuntimeFingerprintSelection();
    if (selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId) throw new Error("team_runtime_unverified");
    if (currentTeamBridgeClient() !== client || !client.isTeamAccountScopeCurrent?.(owner)
      || getActiveAgentProvider() !== "relay" || !isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))) throw new Error("team_owner_scope_stale");
    if (!parent || !parentContents || parent.isDestroyed() || parentContents.isDestroyed() || parent.webContents !== parentContents
      || typeof threadId !== "string" || officialVisibleThreadIDByWebContents.get(parentContents.id) !== threadId) throw new Error("team_visual_parent_changed");
    gallery.assertCurrent(gallery.handle);
  };
  assertHost();
  let viewer: TeamVisualDesignWindow | undefined, reporter: TeamVisualDisplayClient | undefined;
  let decisions: TeamVisualDecisionClient | undefined;
  let recovery: TeamVisualDecisionRecoveryClient | undefined;
  // Request the nonce before any original image is presented. An unavailable
  // existing device identity/reporting service must not break read-only viewing.
  try {
    const identity = existingTeamVisualDisplayIdentity({ assertHost, readExistingKey: () => {
      validateMobileControlIdentityPrivateKeyFile();
      return readFileSync(MOBILE_CONTROL_IDENTITY_PRIVATE_KEY_FILE);
    } });
    reporter = new TeamVisualDisplayClient({ gallery, display: display.session, owner, transport: display.transport,
      signal: display.signal, assertCurrent: assertHost, ...identity,
      assertObservationCurrent: record => {
        assertHost(); if (!viewer) throw new Error("team_visual_display_not_open");
        viewer.assertObservationCurrent(record);
      } });
    await reporter.begin(gallery.handle);
  } catch (error) {
    reporter?.dispose(); reporter = undefined;
    log("warn", "team_visual_display_reporting_unavailable", { error: caughtErrorMessage(error) });
    diagnostic("team.visual-display-receipt", "failed", { code: "reporting_unavailable" });
  }
  if (TEAM_VISUAL_DECISIONS_ENABLED && display.decisions) {
    try {
      const context = display.decisions();
      recovery = new TeamVisualDecisionRecoveryClient({ journal: context.journal, transport: display.transport, signal: display.signal, assertCurrent: assertHost });
      if (reporter) {
        const identity = existingTeamVisualDecisionIdentity({ assertHost, readExistingKey: () => {
          validateMobileControlIdentityPrivateKeyFile(); return readFileSync(MOBILE_CONTROL_IDENTITY_PRIVATE_KEY_FILE);
        } });
        decisions = new TeamVisualDecisionClient({ gallery, display: reporter, ...context, transport: display.transport,
          signal: display.signal, assertCurrent: assertHost, ...identity });
      }
    } catch (error) {
      log("warn", "team_visual_decision_unavailable", { error: caughtErrorMessage(error) });
    }
  }
  try {
    assertHost();
    const showDecision = async (r: TeamVisualDecisionResult) => {
      assertHost();
      const active = r.effective_states.filter(s => s.state === "approved" && s.decision_id === r.decision_id).length;
      await dialog.showMessageBox(parent!, { type: "info", title: "团队设计决定",
        message: r.decision === "approve" ? `批准已记录；当前仍有效 ${active}/${r.state_ids.length} 个状态。` : "拒绝已记录。",
        detail: `记录版本 ${r.recorded_version}，当前版本 ${r.current_scope_version}。该结果不代表工具已经开始执行。`, buttons: ["知道了"] });
    };
    viewer = await TeamVisualDesignWindow.open({ gallery, owner, parent: parent!, ports: { assertHost,
      ...(decisions ? { decision: async (event, check) => { await showDecision(await decisions!.decide(event, check)); },
        decisionAvailable: () => reporter?.decisionAvailable() === true } : {}),
      ...(recovery ? { recoverDecision: async () => {
          const pending = recovery!.pending(gallery.candidate.candidate_id).find(value => value.state !== "prepared");
          if (!pending) { await dialog.showMessageBox(parent!, { type: "info", title: "团队设计决定", message: "当前方案没有已发送的决定记录。", buttons: ["知道了"] }); return; }
          await showDecision(await recovery!.lookup(pending.idempotencyKey));
        } } : {}),
      failure: (code, detail) => {
        log("warn", code, detail); diagnostic("team.visual-display", "failed", { code });
        if (code.startsWith("team_visual_decision_")) {
          try { assertHost(); void dialog.showMessageBox(parent!, { type: "warning", title: "团队设计决定",
            message: "决定尚未确认，请通过“查回最近决定结果”核对。不会自动重复提交。", detail: caughtErrorMessage(detail), buttons: ["知道了"] }); } catch {}
        }
      } } });
    if (reporter) observeTeamVisualDisplay(viewer, reporter, result => {
      if ("receipt" in result) { viewer?.setDecisionReady(true); diagnostic("team.visual-display-receipt", "ok", {
        displayReceiptId: result.receipt.display_receipt_id, approval: "not_approved",
      }); }
      else {
        log("warn", "team_visual_display_receipt_failed", { error: caughtErrorMessage(result.error) });
        diagnostic("team.visual-display-receipt", "failed", { code: "receipt_failed" });
      }
    });
    return viewer;
  } catch (error) { reporter?.dispose(); viewer?.close(); throw error; }
}

// L18516 FunctionDeclaration
async function openCurrentTeamVisualDesigns(): Promise<void> {
  if (!TEAM_VISUAL_DISPLAY_ENABLED || !TEAM_CONTEXT_TRANSPORT_ENABLED || !publicTeamRuntime) return;
  const parent = BrowserWindow.getFocusedWindow();
  if (!parent || parent.isDestroyed() || teamVisualMenuRequests.has(parent.webContents.id)) return;
  const contents = parent.webContents, threadId = officialVisibleThreadIDByWebContents.get(contents.id);
  if (!threadId) return;
  const abort = new AbortController(), client = currentTeamBridgeClient();
  teamVisualMenuRequests.set(contents.id, abort);
  const onClosed = () => abort.abort(new Error("team_visual_parent_closed"));
  parent.once("closed", onClosed);
  let guardTimer: ReturnType<typeof setInterval> | undefined;
  const cleanup = () => { if (guardTimer) clearInterval(guardTimer); parent.removeListener("closed", onClosed); if (teamVisualMenuRequests.get(contents.id) === abort) teamVisualMenuRequests.delete(contents.id); abort.abort(); };
  let handedToViewer = false;
  let registrationDetail: (() => string) | undefined;
  const assertParent = () => {
    abort.signal.throwIfAborted();
    const selection = currentOfficialClientRuntimeFingerprintSelection();
    if (selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
      || getActiveAgentProvider() !== "relay" || !isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))) throw new Error("team_visual_current_host_unavailable");
    if (parent.isDestroyed() || contents.isDestroyed() || parent.webContents !== contents
      || currentTeamBridgeClient() !== client || officialVisibleThreadIDByWebContents.get(contents.id) !== threadId) throw new Error("team_visual_parent_changed");
  };
  try {
    assertParent();
    if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable");
    const owner = await client.teamAccountScope(); assertParent();
    registrationDetail = () => {
      assertParent();
      return [...new Set(publicTeamRuntime!.visualCandidateIssues(owner, threadId).map(visualRegistrationIssueText))].slice(0, 8).join("\n");
    };
    const browser = publicTeamRuntime.visualDesignBrowser(owner, threadId, abort.signal);
    guardTimer = setInterval(() => { try { assertParent(); browser.assertCurrent(); } catch (error) { abort.abort(error); } }, 250);
    let cursor = "";
    for (;;) {
      const page = await browser.readPage(cursor); assertParent();
      if (!page.candidates.length) {
        const detail = registrationDetail();
        await dialog.showMessageBox(parent, { type: "info", title: "团队设计方案", message: "当前项目暂无可查看的设计方案。", detail, buttons: ["知道了"] }); return;
      }
      const choice = await new Promise<string | undefined>(resolve => {
        let selected: string | undefined;
        const items: MenuItemConstructorOptions[] = page.candidates.map(row => ({
          label: `${row.baselineId} · 第 ${row.revision} 版`, click: () => { selected = row.candidateId; },
        }));
        if (page.nextCandidateId) items.push({ type: "separator" }, { label: "下一页", click: () => { selected = "next"; } });
        const menu = Menu.buildFromTemplate(items);
        const canceled = () => { menu.closePopup(parent); resolve(undefined); };
        abort.signal.addEventListener("abort", canceled, { once: true });
        menu.popup({ window: parent, callback: () => { abort.signal.removeEventListener("abort", canceled); resolve(selected); } });
      });
      assertParent(); browser.assertCurrent();
      if (!choice) return;
      if (choice === "next") { cursor = page.nextCandidateId; continue; }
      const gallery = await browser.prepare(choice);
      try {
        assertParent();
        const viewer = await openTeamVisualDesignGalleryForHost(gallery, owner, contents.id, {
          session: browser.display, signal: abort.signal,
          decisions: () => browser.decisionContext(),
          transport: {
            teamContextCapabilities: () => { assertParent(); browser.assertCurrent(); return client.teamContextCapabilities!(); },
            teamControl: (request, signal) => { assertParent(); browser.assertCurrent(); return client.teamControl!(request, signal); },
          },
          assertCurrent: () => { assertParent(); browser.assertCurrent(); },
        });
        handedToViewer = true; void viewer.closed.then(cleanup); return;
      } catch (error) { gallery.dispose(); throw error; }
    }
  } catch (error) {
    log("warn", "team_visual_menu_failed", { code: "team_visual_menu_unavailable" });
    if (!abort.signal.aborted && !parent.isDestroyed() && officialVisibleThreadIDByWebContents.get(contents.id) === threadId) {
      let detail = "";
      try { detail = registrationDetail?.() ?? ""; } catch { /* A changed owner or workspace must not expose old diagnostics. */ }
      await dialog.showMessageBox(parent, { type: "error", title: "团队设计方案", message: "暂时无法读取当前团队的设计方案。", detail, buttons: ["知道了"] });
    }
  } finally { if (!handedToViewer) cleanup(); }
}

// L18593 FirstStatement
const teamOriginalExecutionResumeMenus = new Map<number, AbortController>();

// L18594 FunctionDeclaration
function teamOriginalResumeUntilStopped<T>(pending: Promise<T>, signal: AbortSignal): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const stopped = () => reject(new Error("team_original_resume_stopped"));
    if (signal.aborted) { void pending.catch(() => {}); stopped(); return; }
    signal.addEventListener("abort", stopped, { once: true });
    pending.then(value => { signal.removeEventListener("abort", stopped); resolve(value); }, error => { signal.removeEventListener("abort", stopped); reject(error); });
  });
}

// L18602 FunctionDeclaration
async function resumeCurrentOriginalTeamTask(): Promise<void> {
  if (!TEAM_CONTEXT_TRANSPORT_ENABLED || !TEAM_EXECUTION_ENABLED) return;
  const parent = BrowserWindow.getFocusedWindow();
  if (!parent || parent.isDestroyed() || teamOriginalExecutionResumeMenus.has(parent.webContents.id)) return;
  const contents = parent.webContents, threadId = officialVisibleThreadIDByWebContents.get(contents.id);
  if (!threadId) return;
  const aborted = new AbortController(), signal = AbortSignal.any([aborted.signal, AbortSignal.timeout(60_000)]);
  teamOriginalExecutionResumeMenus.set(contents.id, aborted);
  const closed = () => aborted.abort(new Error("team_original_resume_window_closed"));
  contents.once("destroyed", closed);
  let requestId: string | undefined, registry: TeamPublicBindingRegistry | undefined;
  let control: PublicTeamOriginalRunResumeControl | undefined, envelope: object | undefined;
  try {
    const client = currentTeamBridgeClient(), connection = teamNativeConnectionForWindow(contents), raw = asRecord(connection);
    const selection = currentOfficialClientRuntimeFingerprintSelection();
    if (selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId
      || !connection || !raw || typeof raw.readThread !== "function" || typeof raw.getConnectionState !== "function") throw new Error("team_original_resume_native_unavailable");
    installTeamNativeFenceForWindow(contents);
    const fence = getTeamNativeConnectionFence(connection);
    if (!fence) throw new Error("team_history_native_fence_unavailable");
    registry = currentPublicTeamBindings();
    const bindings = registry, previousRequestId = bindings.capturedRequestId(threadId);
    const transport = raw.connection, readThread = raw.readThread, getConnectionState = raw.getConnectionState;
    let captured = false;
    const assertCurrent = () => {
      signal.throwIfAborted(); fence.assertCurrent(); currentTeamActiveSourceGuard().assertActive();
      const fingerprint = currentOfficialClientRuntimeFingerprintSelection();
      if (parent.isDestroyed() || contents.isDestroyed() || parent.webContents !== contents
        || officialVisibleThreadIDByWebContents.get(contents.id) !== threadId
        || getActiveAgentProvider() !== "relay" || !isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))
        || currentTeamBridgeClient() !== client || teamNativeConnectionForWindow(contents) !== connection
        || raw.connection !== transport || raw.readThread !== readThread || raw.getConnectionState !== getConnectionState
        || getConnectionState.call(connection) !== "connected" || fingerprint?.mode !== "exact" || fingerprint.rule.id !== selection.rule.id
        || bindings.capturedRequestId(threadId) !== (captured ? requestId : previousRequestId)) throw new Error("team_original_resume_source_changed");
    };
    await teamOriginalResumeUntilStopped(fence.withExclusiveThread(threadId, async () => {
      assertCurrent();
      if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable");
      const ownerScope = await teamOriginalResumeUntilStopped(client.teamAccountScope(signal), signal);
      const assertOwner = () => { assertCurrent(); if (!client.isTeamAccountScopeCurrent?.(ownerScope)) throw new Error("team_owner_scope_stale"); };
      assertOwner();
      const thread = asRecord(await teamOriginalResumeUntilStopped(Promise.resolve(readThread.call(connection, threadId, { includeTurns: true })), signal));
      assertOwner();
      if (thread?.id !== threadId || thread.sessionId !== threadId || typeof thread.cwd !== "string" || !isAbsolute(thread.cwd)) throw new Error("team_history_native_identity_mismatch");
      const status = asRecord(thread.status);
      if (!status || status.type !== "idle" || Object.keys(status).some(key => key !== "type")
        || !Array.isArray(thread.turns) || thread.turns.some(value => {
          const turn = asRecord(value); return !turn || typeof turn.id !== "string" || !turn.id
            || typeof turn.status !== "string" || !["completed", "interrupted", "failed"].includes(turn.status);
        })) throw new Error("team_history_native_not_idle");
      const physical = resolvePhysicalWorkspace(thread.cwd);
      const target = currentPublicTeamRuntime().originalExecutionResumeTarget({ ownerScope, physical, threadId });
      assertOwner();
      if (!target || !/^[a-f0-9]{32}$/.test(target.runId) || !target.teamId || target.model !== `team:${target.teamId}`) throw new Error("team_original_resume_target_unavailable");
      const handlers = (ipcMain as unknown as { _invokeHandlers?: Map<string, Parameters<typeof ipcMain.handle>[1]> })._invokeHandlers;
      const handler = handlers?.get(DESKTOP_MESSAGE_FROM_VIEW_CHANNEL);
      if (!handler || !officialAppServerWrappedInvokeListeners.has(handler as unknown as object)) throw new Error("team_original_resume_dispatch_unavailable");
      // This dedicated native turn is independent of the composer. No user
      // draft or ordinary continuation text is consumed as a control action.
      requestId = randomUUID();
      const intent: PublicTeamNativeIntent = { requestId, threadId, model: target.model, cwd: thread.cwd,
        input: [{ type: "text", text: "恢复原任务", text_elements: [] }] };
      control = bindings.originalRunResumeControl(intent, target.runId, ownerScope);
      envelope = { type: OFFICIAL_APP_SERVER_REQUEST_TYPE, hostId: "local",
        request: { id: requestId, method: "turn/start", params: { threadId, model: intent.model, cwd: intent.cwd, input: intent.input } } };
      const admission: TeamOriginalExecutionResumeRequest = { registry: bindings, control, contents, intent,
        get captured() { return captured; }, set captured(value) { captured = value; }, assertCurrent: assertOwner };
      teamOriginalExecutionResumeRequests.set(envelope, admission);
      await teamOriginalResumeUntilStopped(fence.waitForDesktopDispatch({ requestId, threadId, webContentsId: contents.id, assertCurrent: assertOwner, signal },
        () => Promise.resolve(handler({ sender: contents, senderFrame: contents.mainFrame } as Electron.IpcMainInvokeEvent, envelope))), signal);
    }), signal);
  } catch (error) {
    if (requestId) registry?.discard(threadId, requestId);
    const message = error instanceof Error ? error.message : "";
    const code = /^team_[a-z0-9_]{1,96}$/.test(message) ? message : "team_original_resume_unavailable";
    diagnostic("team.original-execution-resume", "failed", { code });
    if (!signal.aborted && !parent.isDestroyed() && !contents.isDestroyed() && officialVisibleThreadIDByWebContents.get(contents.id) === threadId)
      await dialog.showMessageBox(parent, { type: "warning", title: "恢复原任务", message: "暂时无法恢复当前线程的原任务。请确认原任务仍可继续且当前账号与工作区未改变。", buttons: ["知道了"] });
  } finally {
    if (control) registry?.discardOriginalRunResumeControl(control);
    if (envelope) teamOriginalExecutionResumeRequests.delete(envelope);
    contents.removeListener("destroyed", closed);
    if (teamOriginalExecutionResumeMenus.get(contents.id) === aborted) teamOriginalExecutionResumeMenus.delete(contents.id);
    aborted.abort();
  }
}

// L18688 FirstStatement
const teamNativeConnectionIds = new WeakMap<object, string>();

// L18689 FirstStatement
let teamNativeSideHost: { journal: ReturnType<typeof openTeamNativeSideJournal>; coordinator: TeamNativeSideCoordinator; ingress: TeamNativeSideIngress; mobileHistory: TeamMobileSideHistory } | undefined;

// L18690 FunctionDeclaration
function teamNativeThreadKnown(threadId: string, expectedNativeTurnId?: string): boolean {
  return !!publicTeamRuntime?.hasPrimaryThread(threadId)
    || !!expectedNativeTurnId && !!teamNativeSideHost?.coordinator.hasNativeTurn(threadId, expectedNativeTurnId);
}

// L18694 FunctionDeclaration
function currentTeamNativeSideHost() {
  if (teamNativeSideHost) return teamNativeSideHost;
  const localAppData = process.env.LOCALAPPDATA;
  if (!localAppData || !isAbsolute(localAppData)) throw new Error("team_local_app_data_unavailable");
  const journal = openTeamNativeSideJournal(localAppData, path => {
    const sqlite = optionalRequire("node:sqlite") as { DatabaseSync?: new (path: string) => TeamSqliteDatabase };
    if (!sqlite.DatabaseSync) throw new Error("team_sqlite_unavailable"); return new sqlite.DatabaseSync(path);
  });
  try {
    const assertScope = (scope: Parameters<TeamPublicRuntime["primaryIdentity"]>[0]) => {
      if (!currentTeamBridgeClient().isTeamAccountScopeCurrent?.(scope)) throw new Error("team_owner_scope_stale");
    };
    const control = async (scope: Parameters<typeof assertScope>[0], action: "run_get" | "run_lookup", runId?: string, raw?: string) => {
      assertScope(scope);
      const client = currentTeamBridgeClient();
      if (!client.teamControl || !client.teamContextCapabilities) throw new Error("team_transport_unavailable");
      const response = await typedTeamClient({ teamContextCapabilities: () => client.teamContextCapabilities!(), teamControl: (request, signal) => client.teamControl!(request, signal) })
        (action, raw === undefined ? undefined : Buffer.from(raw, "utf8"), runId ? { runId } : {});
      assertScope(scope); return response;
    };
    const coordinator = new TeamNativeSideCoordinator({ database: journal.database, assertScope,
      capture: input => currentPublicTeamRuntime().captureSideTurn(input),
      execute: input => publicTeamTurnAdapter.handleSideTurn(input),
      lookupRun: (scope, raw) => control(scope, "run_lookup", undefined, raw),
      readRun: async (scope, runId) => {
        const response = await control(scope, "run_get", runId), value = decodeTeamControlJSON(response);
        const data = asRecord(value.data);
        if (response.status !== 200 || value.success !== true || !data) throw new Error("team_side_snapshot_unavailable");
        return data;
      },
      notify: change => {
        // Invalidation only. Each renderer must read through the authenticated
        // owner + exact visible-thread boundary before receiving any content.
        for (const window of BrowserWindow.getAllWindows()) {
          if (!window.isDestroyed() && officialVisibleThreadIDByWebContents.get(window.webContents.id) === change.threadId) {
            window.webContents.send(TEAM_SIDE_HISTORY_CHANGED, { threadId: change.threadId });
          }
        }
      },
    });
    const ingress = new TeamNativeSideIngress({ handlesThread: teamNativeThreadKnown, assertScope,
      ownerScope: async () => { const client = currentTeamBridgeClient();
        if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable"); return client.teamAccountScope(); },
      primaryIdentity: (scope, thread) => publicTeamRuntime?.primaryIdentity(scope, thread),
      readThread: (scope, thread) => coordinator.readThread(scope, thread),
      admit: input => coordinator.admit(input), execute: (scope, id) => coordinator.execute(scope, id),
    });
    const assertHistoryScope = (scope: Parameters<typeof assertScope>[0]) => {
      assertScope(scope);
      if (getActiveAgentProvider() !== "relay" || !isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))) throw new Error("team_owner_scope_stale");
    };
    const mobileHistory = new TeamMobileSideHistory({
      ownerScope: async () => { const client = currentTeamBridgeClient();
        if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable");
        const scope = await client.teamAccountScope(); assertHistoryScope(scope); return scope; },
      assertScope: assertHistoryScope,
      readPage: (scope, thread, before) => coordinator.readPage(scope, thread, before),
      readMessage: (scope, id) => coordinator.readMessage(scope, id),
    });
    // Keep the exclusive owner connection alive for the process lifetime. Do
    // not release/reclassify this shared journal on window close or logout.
    return teamNativeSideHost = { journal, coordinator, ingress, mobileHistory };
  } catch (error) { journal.close(); throw error; }
}

// L18758 FunctionDeclaration
async function maybeHandleTeamDesktopSteer(event: { sender: WebContents }, envelope: unknown): Promise<boolean> {
  if (!TEAM_NATIVE_SIDE_ENABLED || !TEAM_CONTEXT_TRANSPORT_ENABLED) return false;
  const root = asRecord(envelope), request = asRecord(root?.request), params = asRecord(request?.params);
  if (root?.type !== OFFICIAL_APP_SERVER_REQUEST_TYPE || root.hostId !== "local" || request?.method !== "turn/steer"
    || typeof params?.threadId !== "string" || !teamNativeThreadKnown(params.threadId, typeof params.expectedTurnId === "string" ? params.expectedTurnId : undefined)) return false;
  const report = () => diagnostic("team.native-side-intake", "failed", { code: "team_side_intake_unavailable" });
  try {
    const selection = currentOfficialClientRuntimeFingerprintSelection();
    if (selection?.mode !== "exact" || selection.rule.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId) throw new Error("team_runtime_unverified");
    const services = asRecord(getCodexWindowServices());
    const context = typeof services?.getContextForWebContents === "function" ? asRecord(services.getContextForWebContents.call(services, event.sender)) : undefined;
    const registry = asRecord(context?.appServerConnectionRegistry);
    const connection = typeof registry?.getMaybeConnection === "function" ? registry.getMaybeConnection.call(registry, "local") : undefined;
    if (!connection || typeof connection !== "object" && typeof connection !== "function") throw new Error("team_native_connection_unavailable");
    let connectionId = teamNativeConnectionIds.get(connection);
    if (!connectionId) { connectionId = randomUUID(); teamNativeConnectionIds.set(connection, connectionId); }
    return await handleTeamNativeDesktopSteer(currentTeamNativeSideHost().ingress, envelope,
      { connectionId, webContentsId: event.sender.id, fingerprintId: selection.rule.id },
      message => event.sender.send(DESKTOP_MESSAGE_FOR_VIEW_CHANNEL, message), report);
  } catch {
    report();
    try { event.sender.send(DESKTOP_MESSAGE_FOR_VIEW_CHANNEL, { type: OFFICIAL_APP_SERVER_RESPONSE_TYPE, hostId: "local",
      message: { id: request.id, error: { code: -32603, message: "team_side_intake_unavailable" } } }); } catch { /* Closed renderer; never reissue natively. */ }
    return true;
  }
}

// L18784 FunctionDeclaration
function currentPublicTeamBindings(): TeamPublicBindingRegistry {
  return publicTeamBindings ??= new TeamPublicBindingRegistry({ nativeHome: DESKTOP_CODEX_HOME,
    resolveRollout: threadId => readCodexSessionRolloutPathForRuntime(DESKTOP_CODEX_HOME, threadId),
    currentBridge: () => { const client = currentTeamBridgeClient(); return { identity: client,
      scope: () => { if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable"); return client.teamAccountScope(); },
      assertScope: scope => { if (currentTeamBridgeClient() !== client || !client.isTeamAccountScopeCurrent?.(scope)) throw new Error("team_owner_scope_stale"); },
    }; },
  });
}

// L18846 FirstStatement
let publicTeamTurnAdapter = createPublicTeamHostAdapter({ gates: CURRENT_TEAM_RELEASE_GATES,
  runtime: currentPublicTeamRuntime, bridge: currentTeamBridgeClient });

// L18848 FunctionDeclaration
export function setPublicTeamTurnAdapter(adapter: PublicTeamTurnAdapter): void { publicTeamTurnAdapter = adapter; }

// L18852 IfStatement
if (TEAM_CONTEXT_TRANSPORT_ENABLED && TEAM_NATIVE_SIDE_ENABLED) {
  try { currentTeamNativeSideHost(); }
  catch { diagnostic("team.native-side-journal", "failed", { code: "team_side_journal_unavailable" }); }
}

// L18861 FunctionDeclaration
async function handleCodexModelBridgeRequest(req: IncomingMessage, res: ServerResponse): Promise<void> {
  const url = new URL(req.url ?? "/", CODEXPP_MODEL_BRIDGE_URL);
  const isResponsesCompactRequest = /\/responses\/compact$/i.test(url.pathname);
  if (req.method === "POST" && url.pathname === "/v1/alpha/search") {
    await handleStandaloneWebSearch(req, res, standaloneWebSearch);
    return;
  }
  if (isCodexPlusPlusHttpApiPath(url.pathname)) {
    await handleCodexPlusPlusHttpApiRequest(req, res, url);
    return;
  }
  if (req.method === "GET" && /\/models$/i.test(url.pathname)) {
    const trace = beginModelListTrace(diagnostic, "local-catalog-output", url.href, { method: req.method });
    const config = activeBridgeProviderConfigForRequest("models");
    const models = bridgeModelCatalogEntries(config);
    const payload = {
      object: "list",
      data: models,
      models,
    };
    sendJson(res, 200, payload);
    trace.raw(200, JSON.stringify(payload));
    return;
  }
  if (req.method === "POST" && /\/images\/generations$/i.test(url.pathname)) {
    const request = asRecord(JSON.parse(await readRequestBody(req)));
    if (!request) throw new Error("Codex image generation request is not a JSON object.");
    const traceId = randomUUID();
    diagnostic("bridge.image-generation.request", "started", {
      traceId,
      source: "images-api",
      path: url.pathname,
      ...imageGenerationPromptDiagnostic(stringValue(request.prompt)),
    });
    try {
      await proxyCodexImageGenerationRequest(request, req.headers, res, traceId);
      diagnostic("bridge.image-generation.request", "ok", { traceId, source: "images-api", statusCode: res.statusCode });
    } catch (error) {
      diagnostic("bridge.image-generation.request", "failed", { traceId, source: "images-api", error: caughtErrorDetail(error) });
      throw error;
    }
    return;
  }
  if (req.method !== "POST" || (!/\/responses$/i.test(url.pathname) && !isResponsesCompactRequest)) {
    sendJson(res, 404, { error: { message: "codex汉化增强版 模型桥仅支持 /v1/models 和 /v1/responses。" } });
    return;
  }
  const rawPublicRequestBody = await readRequestBody(req);
  const request = asRecord(JSON.parse(rawPublicRequestBody));
  if (!request) throw new Error("Codex Responses 请求不是 JSON 对象。");
  if (isPublicTeamModel(request.model)) {
    if (!currentTeamActiveSourceGuard().isActive()) {
      sendJson(res, 409, { error: { code: "team_aiopentool_required", message: "团队模式需要先切换到 AIOpenTool 模型接入。" } });
      return;
    }
    const abort = new AbortController();
    const disconnect = () => { if (!res.writableEnded) abort.abort(new Error("team_public_observer_disconnected")); };
    req.once("aborted", disconnect); res.once("close", disconnect);
    try {
      const response = await publicTeamTurnAdapter.handle({ request, rawBody: rawPublicRequestBody, signal: abort.signal, compact: isResponsesCompactRequest, headers: req.headers });
      if (!response) throw new Error("team_public_adapter_missing_response");
      const teamHeaders: Record<string, string> = {};
      response.headers.forEach((value, key) => { teamHeaders[key] = value; });
      res.writeHead(response.status, teamHeaders);
      if (response.body) {
        const reader = response.body.getReader();
        try { for (;;) { const item = await reader.read(); if (item.done) break; if (!res.write(Buffer.from(item.value))) await onceTeamResponseEvent(res, "drain", { signal: abort.signal }); } }
        finally { reader.releaseLock(); }
      }
      res.end();
    } finally { req.removeListener("aborted", disconnect); res.removeListener("close", disconnect); }
    return;
  }
  const requestId = randomUUID();
  const activeProvider = getActiveAgentProvider();
  const clientWireCapture = captureProviderWireBytes({
    requestId,
    source: "client",
    direction: "request",
    protocol: "responses",
    provider: activeProvider,
    model: stringValue(request.model) ?? "",
    body: JSON.stringify(request),
  });
  const cacheIdentity = currentCacheHitScope();
  const clientUsageCapture = activeProvider !== "codex-native"
    ? new ClientUsageCapture(
        clientUsageStore,
        requestId,
        stringValue(request.model) ?? "",
        { source: cacheIdentity.source, onCacheUsage: sample => publishCacheHit(cacheIdentity.scope, sample) },
      )
    : undefined;
  log("info", "Codex model bridge request received", {
    requestId,
    activeProvider,
    model: typeof request.model === "string" ? request.model : undefined,
    requestedReasoningEffort: chatCompletionReasoningEffortFromResponsesRequest(request),
    stream: !isResponsesCompactRequest && request.stream !== false,
    compact: isResponsesCompactRequest,
  });
  diagnostic("bridge.request.received", "started", {
    requestId,
    activeProvider,
    model: typeof request.model === "string" ? request.model : undefined,
    requestedReasoningEffort: chatCompletionReasoningEffortFromResponsesRequest(request),
    stream: !isResponsesCompactRequest && request.stream !== false,
    compact: isResponsesCompactRequest,
    path: url.pathname,
    method: req.method,
    ...(clientWireCapture ? { wireCapture: clientWireCapture } : {}),
  });
  try {
    const clientAbort = bindBridgeClientCancellation(req, res, detail => {
      diagnostic("bridge.client.disconnected", "failed", {requestId, activeProvider, ...detail});
    });
    await proxyCodexResponseRequest(
      request,
      req.headers,
      res,
      requestId,
      clientAbort.signal,
      isResponsesCompactRequest,
      clientUsageCapture,
    );
    clientUsageCapture?.finish(true);
    log("info", "Codex model bridge request completed", { requestId, activeProvider });
    diagnostic("bridge.request.completed", "ok", {
      requestId,
      activeProvider,
      stream: !isResponsesCompactRequest && request.stream !== false,
      compact: isResponsesCompactRequest,
      statusCode: res.statusCode,
    });
  } catch (e) {
    clientUsageCapture?.finish(false);
    if (e instanceof BridgeProtocolCompatibilityError) {
      diagnosticFull("bridge.protocol.compatibility", "failed", {
        requestId,
        activeProvider,
        code: e.code,
        provider: e.provider,
        reason: e.reason,
        detail: e.detail,
        error: e.message,
      });
    }
    log("warn", "Codex model bridge request failed", {
      requestId,
      activeProvider,
      message: caughtErrorDetail(e),
    });
    diagnostic("bridge.request.failed", "failed", {
      requestId,
      activeProvider,
      error: caughtErrorDetail(e),
    });
    sendCodexModelBridgeFailure(res, e, !isResponsesCompactRequest && request.stream !== false);
  }
}

// L19022 FunctionDeclaration
function sendCodexModelBridgeFailure(res: ServerResponse, error: unknown, stream: boolean): void {
  const message = caughtErrorDetail(error);
  diagnostic("bridge.response.failed", "failed", {
    stream,
    headersSent: res.headersSent,
    message,
  });
  if (error instanceof ContextCompactionTimeoutError && !res.headersSent) {
    res.setHeader("X-AiOpenTool-Compaction-Recovery", "preserve-history");
    sendJson(res, error.statusCode, { error: { message: error.message, type: "codexpp_bridge_error", code: error.code } });
    return;
  }
  if (error instanceof CompactionSummaryProviderError && !res.headersSent) {
    res.setHeader("X-AiOpenTool-Compaction-Recovery", error.recovery);
    sendJson(res, error.status, { error: error.details() });
    return;
  }
  if (error instanceof CompactionRecoveryError && !res.headersSent) {
    res.setHeader("X-AiOpenTool-Compaction-Recovery", error.recovery);
    if (error instanceof ContextSummaryPreservedError) {
      for (const [name, value] of Object.entries(contextSummaryReceiptHeaders(error.summary))) res.setHeader(name, value);
    }
    sendJson(res, 503, { error: { message, type: "codexpp_bridge_error", code: error.code, recovery_id: error.recoveryId,
      ...(error instanceof ContextSummaryPreservedError ? { summary_job: error.summary.jobId, summary_state: error.summary.state, status_path: error.statusPath } : {}) } });
    return;
  }
  if (res.headersSent) {
    writeSse(res, "response.failed", {
      type: "response.failed",
      response: bridgeFailureResponseEnvelope(message),
    });
    res.end();
    return;
  }
  if (!stream) {
    sendJson(res, 500, { error: { message, type: "codexpp_bridge_error" } });
    return;
  }
  // A pre-stream transport/provider failure is still a failed turn. Returning
  // synthetic assistant text here made PC/mobile task state report success.
  res.writeHead(200, {
    "Content-Type": "text/event-stream; charset=utf-8",
    "Cache-Control": "no-cache, no-transform",
    "Connection": "keep-alive",
  });
  writeSse(res, "response.failed", {
    type: "response.failed",
    response: bridgeFailureResponseEnvelope(message),
  });
  res.end();
}

// L20255 IfStatement
if (isPublicTeamModel(modelId)) return isolatedTeamCatalogEntry(modelId, modelRecord.label, modelRecord.team, modelRecord.catalogStale);

// L26782 PropertyAssignment
kind: "team" as const

// L26782 PropertyAssignment
team: teamModelMetadata(record.team)

// L28155 IfStatement
if (isTeamVisualDesignSession(s)) return;

// L28613 IfStatement
if (TEAM_VISUAL_DISPLAY_ENABLED && TEAM_CONTEXT_TRANSPORT_ENABLED && !submenu.items.some(item => item.id === "team-visual-designs")) {
    submenu.insert(0, Menu.buildFromTemplate([{ id: "team-visual-designs", label: "团队设计方案…", click: () => { void openCurrentTeamVisualDesigns().catch(error => log("warn", "team_visual_menu_failed", { error: String(error) })); } }]).items[0]);
  }

// L28616 IfStatement
if (TEAM_CONTEXT_TRANSPORT_ENABLED && TEAM_EXECUTION_ENABLED && !submenu.items.some(item => item.id === "team-original-execution-resume")) {
    submenu.insert(0, Menu.buildFromTemplate([{ id: "team-original-execution-resume", label: "恢复原任务…", click: () => { void resumeCurrentOriginalTeamTask().catch(() => diagnostic("team.original-execution-resume", "failed", { code: "team_original_resume_unavailable" })); } }]).items[0]);
  }

// L32781 FirstStatement
const models = restoreTeamModelCatalog(restoreModelPriceMultipliers(normalizeAiOpenToolBenefitRelayModels(saved?.availableModels), saved?.modelPriceMultipliers), saved?.catalogSnapshot,
    saved?.catalogSnapshot ? aiOpenToolRelayCatalogIdentity(state) : undefined);

// L32788 IfStatement
if (!saved?.catalogSnapshot || readTeamModelCatalogSnapshot(saved.catalogSnapshot, aiOpenToolRelayCatalogIdentity(state))) return false;

// L32790 ExpressionStatement
saved.availableModels = saved.availableModels?.filter(id => !isPublicTeamModel(id));

// L32792 IfStatement
if (relay?.relaySource === AI_OPEN_TOOL_BENEFIT_RELAY_SOURCE) {
    relay.availableModels = relay.availableModels?.filter(model => !isPublicTeamModel(model.id));
  }

// L33115 ExpressionStatement
state.codexPlusPlus.aiOpenToolBenefitRelay.catalogSnapshot = createTeamModelCatalogSnapshot(
    availableModels, aiOpenToolRelayCatalogIdentity(state),
  );

// L33161 ExpressionStatement
state.codexPlusPlus.aiOpenToolBenefitRelay.catalogSnapshot = createTeamModelCatalogSnapshot(
    normalizedModels, aiOpenToolRelayCatalogIdentity(state),
  );

// L33545 ExpressionStatement
fingerprint = `${fingerprint}:team-dispatch=${TEAM_DISPATCH_TRANSPORT_ENABLED}`;

// L34189 FunctionDeclaration
function currentTeamActiveSourceGuard(): TeamActiveSourceGuard {
  return teamActiveSourceGuard ??= new TeamActiveSourceGuard(() => ({
    source: activeModelSourceFromState(), provider: getActiveAgentProvider(),
    benefitRelay: isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay")),
  }));
}

// L34196 FunctionDeclaration
function currentTeamBridgeClient(): AiOpenToolBridgeClientLike {
  const guard = currentTeamActiveSourceGuard();
  guard.assertActive();
  return guard.wrap(currentAiOpenToolBridgeClient());
}

// L34205 FunctionDeclaration
function currentTeamMetadataBridgeClient(): AiOpenToolBridgeClientLike {
  if (!isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"))) {
    throw new Error("team_aiopentool_required");
  }
  return currentAiOpenToolBridgeClient();
}

// L34237 IfStatement
if (windowsIsolated) {
			aiOpenToolBridgeClient = new AiOpenToolBridgeSidecarClient({
				teamContextEnabled: TEAM_CONTEXT_TRANSPORT_ENABLED,
				teamResultRecoveryEnabled: true,
				teamDispatchEnabled: TEAM_DISPATCH_TRANSPORT_ENABLED,
				onModelListDiagnostic: diagnostic,
				sidecar: ensureBridgeBusinessSidecar(),
				baseURL,
				statePath: BRIDGE_STATE_FILE,
				keyFile: BRIDGE_KEY_FILE,
				deviceID,
				agentInstanceID: () =>
					resolveAiOpenToolBridgeAgentInstanceId(),
				clientVersion: CODEX_PLUSPLUS_VERSION,
				platform: "windows",
				route: () => {
					const route = aiOpenToolBridgeTransport.sidecarRoute;
					if (route) return route;
					if (aiOpenToolBridgeTransport.mode === "direct-alidns-doh") return { route: "direct" };
					throw new Error("AiOpenTool bridge sidecar route metadata is unavailable.");
				},
				onDiagnostic: (detail) => diagnostic(
					"aiopentool.bridge.connection",
					detail.status === "failed" ? "failed" : "ok",
					{ ...detail },
				),
			});
		} else {
			const credentialStorage = currentPlatformCredentialStorage();
			aiOpenToolBridgeClient = new AiOpenToolBridgeClient({
				teamContextEnabled: TEAM_CONTEXT_TRANSPORT_ENABLED,
				teamResultRecoveryEnabled: true,
				teamDispatchEnabled: TEAM_DISPATCH_TRANSPORT_ENABLED,
				onModelListDiagnostic: diagnostic,
				baseURL,
				accessToken: accessToken!,
				deviceID,
				clientVersion: CODEX_PLUSPLUS_VERSION,
				platform: process.platform === "darwin" ? "macos" : "windows",
				keyFile: join(DESKTOP_CODEX_HOME, "aiopentool-bridge-x25519.key"),
				credentialStorage,
				transport: aiOpenToolBridgeTransport,
				transportOwnership: "external",
				onPayloadDiagnostic: (detail) => diagnostic("aiopentool.bridge.payload", "ok", { ...detail }),
				onConnectionDiagnostic: (detail) => diagnostic(
					"aiopentool.bridge.connection",
					detail.status === "failed" ? "failed" : "ok",
					{ ...detail },
				),
				onPrivateKeyRecovery: () => diagnostic("aiopentool.bridge.private-key", "ok", {
					reason: "platform-storage-owner-mismatch-or-invalid-key",
					action: "recovered",
					owner: "user-runtime",
				}),
			});
		}

// L41127 IfStatement
if (currentGeneration > 0 && currentGeneration !== authGeneration) {
    try { publicTeamRuntime?.freezeAuthorization(String(currentGeneration)); }
    catch { diagnostic("team.authorization-freeze", "failed", { code: "team_journal_freeze_failed" }); }
  }

// L41277 FirstStatement
const teamGeneration = normalizedAiOpenToolAuthGeneration(state.codexPlusPlus.aiOpenToolAuth?.authGeneration, 0);

// L41278 IfStatement
if (teamGeneration > 0) {
    // Abort team execution before clearing credentials. A local journal error
    // must not prevent ordinary logout; its durable auth tombstone still
    // invalidates every subsequent team I/O via authGeneration above.
    try { publicTeamRuntime?.freezeAuthorization(String(teamGeneration)); }
    catch { diagnostic("team.authorization-freeze", "failed", { code: "team_journal_freeze_failed" }); }
  }

// L44482 ExpressionStatement
app.on("browser-window-created", (_e, win) => {
  desktopMainStartupPlan.runAutomatic("optional-window-and-tweak-initializers", () => {
    if (isTeamVisualDesignSession(win.webContents.session)) return;
    try {
      applyWindowsAppIcon(win);
      const bounds = safeWindowBounds(win);
      log("info", "browser-window-created", { id: win.id, bounds });
      guardDesktopMainWindowUntilFirstPaint(win, bounds);
      if (
        isNativeApplicationMenuLocalizationEnabled() &&
        applicationMenuLocalizationWindowScheduleCount < APPLICATION_MENU_LOCALIZATION_MAX_WINDOW_SCHEDULES
      ) {
        applicationMenuLocalizationWindowScheduleCount += 1;
        scheduleApplicationMenuLocalization(
          `browser-window-created-${applicationMenuLocalizationWindowScheduleCount}`,
          APPLICATION_MENU_LOCALIZATION_WINDOW_DELAYS_MS,
        );
      }
      attachTrayRestoreWindowListeners(win);
      if (!isCompactBounds(bounds)) {
        attachAgentClipboardBindingFocusListener(win);
        scheduleBalanceSidebarRuntimeEvidenceCollection(win.webContents);
      }
      // Compact renderer windows are auxiliary surfaces (login/tool/bridge
      // helpers).  They must never flash at (0,0) while the main Codex window is
      // already available.  The old suppression gate was only armed for tray
      // restore, so startup could briefly expose the child window.
      if (isCompactBounds(bounds) && getMainRestorableCodexWindow(win)) {
        try {
          win.hide();
          win.setSkipTaskbar(true);
        } catch {}
        scheduleSuppressCompactFloatingWindow(win, "compact-window-created");
      }
    } catch (e) {
      log("warn", "browser-window-created handler failed:", e);
    }
  });
});

// L44524 ExpressionStatement
app.on("web-contents-created", (_e, wc) => {
  if (isTeamVisualDesignSession(wc.session)) return;
  try {
    const wp = (wc as unknown as { getLastWebPreferences?: () => Record<string, unknown> })
      .getLastWebPreferences?.();
    log("info", "web-contents-created", {
      id: wc.id,
      type: wc.getType(),
      sessionIsDefault: wc.session === session.defaultSession,
      sandbox: wp?.sandbox,
      contextIsolation: wp?.contextIsolation,
    });
    wc.on("preload-error", (_ev, p, err) => {
      log("error", `wc ${wc.id} preload-error path=${p}`, String(err?.stack ?? err));
    });
    wc.on("console-message", (_event, level, message, line, sourceId) => {
      if (level < 2 || message.includes("[codex-plusplus preload]")) return;
      const statsigTelemetry = isStatsigTelemetryMessage(message, sourceId);
      diagnostic("renderer.console-message", statsigTelemetry ? "skipped" : level >= 3 ? "failed" : "partial", {
        webContentsId: wc.id,
        level,
        businessImpact: statsigTelemetry ? "none" : "unknown",
        message: redactDiagnosticString(message).slice(0, 4_000),
        line,
        sourceId: redactDiagnosticString(sourceId).slice(0, 1_000),
        url: wc.getURL(),
      });
    });
    wc.on("render-process-gone", (_event, details) => {
      diagnostic("renderer.process-gone", "failed", {
        webContentsId: wc.id,
        reason: details.reason,
        exitCode: details.exitCode,
        url: wc.getURL(),
      });
    });
    wc.on("unresponsive", () => {
      diagnostic("renderer.unresponsive", "failed", {
        webContentsId: wc.id,
        url: wc.getURL(),
      });
    });
  } catch (e) {
    log("error", "web-contents-created handler failed:", String((e as Error)?.stack ?? e));
  }
});

// L52780 FunctionDeclaration
function teamSideHistoryBindingFor(event: Electron.IpcMainInvokeEvent) {
  if (!TEAM_CONTEXT_TRANSPORT_ENABLED || !TEAM_NATIVE_SIDE_ENABLED || !teamNativeSideHost) return null;
  return teamSavedResultBindingFor(event);
}

// L52784 ExpressionStatement
ipcMain.handle(TEAM_SIDE_HISTORY_BINDING, event => teamSideHistoryBindingFor(event));

// L52785 ExpressionStatement
ipcMain.handle(TEAM_SAVED_RESULTS_BINDING, event => teamSavedResultBindingFor(event));

// L52815 IfStatement
if (selectedProject ? !teamProjectEntrySourceFor(event) : !teamSavedResultBindingFor(event, false)) return null;

// L52825 FirstStatement
const client = currentTeamMetadataBridgeClient();

// L52826 IfStatement
if (!client.teamAccountScope || !client.teamContextCapabilities || !client.teamControl) return { state: "unavailable", reason: "team_transport_unavailable" };

// L52829 FirstStatement
const selection = currentPublicTeamRuntime().readRegisteredProjectForWorkspace({ ownerScope, physical });

// L52831 PropertyAssignment
teamContextCapabilities: () => client.teamContextCapabilities!()

// L52831 PropertyAssignment
teamControl: (r: Parameters<NonNullable<typeof client.teamControl>>[0], s?: AbortSignal) => client.teamControl!(r, s)

// L52832 FirstStatement
const page = await listRegisteredTeamProjects(transport, () => {}, { limit: 100 });

// L52839 FirstStatement
const policy = evaluateTeamProjectAssistantPolicy({ projectId: selection.projectId, workspaceFolder, enabled, lastBusinessProgressAtMs: last, requestsLastHour, nowMs: Date.now() });

// L52843 ExpressionStatement
diagnostic("team.project-resident", "failed", { code: error instanceof Error ? error.message : "status_failed" });

// L52854 IfStatement
if (selectedProject ? !teamProjectEntrySourceFor(event) : !teamSavedResultBindingFor(event, false)) return null;

// L52863 FirstStatement
const client = currentTeamMetadataBridgeClient();

// L52864 IfStatement
if (!client.teamAccountScope || !client.teamContextCapabilities || !client.teamControl) return { state: "unavailable", reason: "team_transport_unavailable" };

// L52867 FirstStatement
const selection = currentPublicTeamRuntime().readRegisteredProjectForWorkspace({ ownerScope, physical });

// L52869 PropertyAssignment
teamContextCapabilities: () => client.teamContextCapabilities!()

// L52869 PropertyAssignment
teamControl: (r: Parameters<NonNullable<typeof client.teamControl>>[0], s?: AbortSignal) => client.teamControl!(r, s)

// L52870 FirstStatement
const response = await typedTeamClient(transport)("project_resident_setting", Buffer.from(JSON.stringify({ enabled })), { projectId: selection.projectId });

// L52871 FirstStatement
const data = decodeTeamControlJSON(response), dataRecord = asRecord(data.data);

// L52877 ExpressionStatement
diagnostic("team.project-resident-setting", "failed", { code: error instanceof Error ? error.message : "setting_failed" });

// L52881 FirstStatement
const teamProjectEntryFlights = new Set<number>();

// L52884 IfStatement
if (selectedProject ? !teamProjectEntrySourceFor(event) : !teamSavedResultBindingFor(event, true)) return null;

// L52892 IfStatement
if (teamProjectEntryFlights.has(contents.id)) return { state: "unavailable", message: "项目选择已打开。" };

// L52893 ExpressionStatement
teamProjectEntryFlights.add(contents.id);

// L52898 FirstStatement
const client = currentTeamMetadataBridgeClient(), source = composerModelSelectionScope();

// L52902 FirstStatement
const check = () => {
      signal.throwIfAborted();
      if (contents.isDestroyed() || parent.isDestroyed() || (selectedProject ? !teamProjectEntrySourceFor(event) : !teamSavedResultBindingFor(event, true))
        || composerModelSelectionScope() !== source || currentTeamMetadataBridgeClient() !== client
        || teamNativeConnectionForWindow(contents) !== connection || raw?.readThread !== readThread || raw?.connection !== connectionTransport
        || (!selectedProject && officialVisibleThreadIDByWebContents.get(contents.id) !== threadId) || !ownerCurrent()) throw Error("team_project_view_changed");
    };

// L52910 IfStatement
if (!connection || typeof readThread !== "function" || !client.teamContextCapabilities || !client.teamControl) throw Error("team_project_native_unavailable");

// L52912 PropertyAssignment
teamContextCapabilities: () => client.teamContextCapabilities!()

// L52913 PropertyAssignment
teamControl: (request: Parameters<NonNullable<typeof client.teamControl>>[0], s?: AbortSignal) => client.teamControl!(request, s)

// L52916 PropertyAssignment
ownerScope: async s => {
        if (!client.teamAccountScope) throw Error("team_owner_scope_unavailable");
        const owner = await client.teamAccountScope(s); ownerCurrent = () => !!client.isTeamAccountScopeCurrent?.(owner); return owner;
      }

// L52920 PropertyAssignment
assertScope: owner => { if (!client.isTeamAccountScopeCurrent?.(owner)) throw Error("team_owner_scope_stale"); }

// L52922 PropertyAssignment
readWorkspace: async () => {
        const selected = await readOfficialSelectedProjectRoute(join(DESKTOP_CODEX_HOME, ".codex-global-state.json"));
        if (!selected || !isAbsolute(selected.cwd)) throw Error("team_project_workspace_unavailable");
        return { cwd: selected.cwd };
      }

// L52927 PropertyAssignment
page: (_owner, cursor, s) => listRegisteredTeamProjects(transport, check, { cursor, limit: 20 }, s)

// L52928 PropertyAssignment
choose: (page, s) => new Promise(resolve => {
        let selected: string | undefined;
        const items: MenuItemConstructorOptions[] = page.items.map(project => ({
          label: `${project.name} · ${project.teamName}${project.available ? "" : "（尚未启用团队或绑定 Git）"}`,
          enabled: project.available, click: () => { selected = project.projectId; },
        }));
        if (page.nextCursor) items.push({ type: "separator" }, { label: "下一页", click: () => { selected = "next"; } });
        const menu = Menu.buildFromTemplate(items);
        const canceled = () => { menu.closePopup(parent); resolve(undefined); };
        s.addEventListener("abort", canceled, { once: true });
        menu.popup({ window: parent, callback: () => { s.removeEventListener("abort", canceled); resolve(selected); } });
      })

// L52940 PropertyAssignment
confirm: async (project, cwd) => {
        check();
        const result = await dialog.showMessageBox(parent, { type: "question", title: "绑定团队项目",
          message: `将当前工作区绑定到“${project.name}”？`, detail: `团队：${project.teamName}\n工作区：${cwd}\n绑定后，后续团队任务归入此项目。绑定本身不会启动任务。`,
          buttons: ["绑定项目", "取消"], defaultId: 1, cancelId: 1, noLink: true });
        check(); return result.response === 0;
      }

// L52947 PropertyAssignment
bind: async input => {
        check(); if (!isAbsolute(input.cwd)) throw Error("team_project_workspace_invalid");
        await currentPublicTeamRuntime().bindRegisteredProject({ ...input, physical: resolvePhysicalWorkspace(input.cwd),
          teamId: input.project.teamId, projectId: input.project.projectId });
      }

// L52955 ExpressionStatement
diagnostic("team.project-selection", "failed", { code });

// L52968 ExpressionStatement
teamProjectEntryFlights.delete(contents.id);

// L52971 FirstStatement
const teamSavedResultDeliveries = new Map<number, {threadId:string;current():boolean;abort:AbortController;pending:Promise<TeamSavedResultStatus|null>}>();

// L52973 IfStatement
if(!teamSavedResultBindingFor(event))return null;

// L52981 FirstStatement
const contents=event.sender,client=currentTeamBridgeClient(),source=composerModelSelectionScope();

// L52985 FirstStatement
const checkView=()=>{
    if(contents.isDestroyed()||!teamSavedResultBindingFor(event)||composerModelSelectionScope()!==source
      ||currentTeamBridgeClient()!==client||teamNativeConnectionForWindow(contents)!==connection
      ||raw?.readThread!==readThread||raw?.connection!==transport
      ||officialVisibleThreadIDByWebContents.get(contents.id)!==threadId
      ||!ownerCurrent()||getActiveAgentProvider()!=="relay"||!isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay")))throw Error("team_saved_result_view_changed");
  };

// L52995 FirstStatement
const pending=(async():Promise<TeamSavedResultStatus|null>=>{
    try{
      check();if(!connection||typeof readThread!=="function")throw Error("team_saved_result_native_unavailable");
      // Saved result delivery never mutates native history or dispatches a turn.
      // Its workspace lease and operation identity are owned by the recovery component.
      return await teamOriginalResumeUntilStopped(recoverVisibleTeamResults({
        assertCurrent:check,
        ownerScope:async s=>{if(!client.teamAccountScope)throw Error("team_owner_scope_unavailable");const owner=await client.teamAccountScope(s);
          ownerCurrent=()=>!!client.isTeamAccountScopeCurrent?.(owner);return owner;},
        assertScope:s=>{if(!client.isTeamAccountScopeCurrent?.(s))throw Error("team_owner_scope_stale");},
        readThread:async id=>readThread.call(connection,id,{includeTurns:false}),
        recover:input=>{check();if(!isAbsolute(input.cwd))throw Error("team_saved_result_workspace_invalid");
          return currentPublicTeamRuntime().recoverSavedToolResults({...input,physical:resolvePhysicalWorkspace(input.cwd)});},
      },value,signal),signal);
    }catch(error){
      try{checkView();}catch{return null;}
      const code=error instanceof Error&&/^team_[a-z0-9_]{1,96}$/.test(error.message)?error.message:"team_saved_result_unconfirmed";
      diagnostic("team.saved-result-recovery","failed",{code});
      return {threadId,state:"needs_recovery",reason:signal.aborted?"timeout":
        ["team_primary_turn_active","team_workspace_session_active"].includes(code)?"busy":"unavailable"};
    }finally{contents.removeListener("destroyed",closed);}
  })();

// L53017 ExpressionStatement
teamSavedResultDeliveries.set(contents.id,flight);

// L53018 IfStatement
if(teamSavedResultDeliveries.get(contents.id)===flight)teamSavedResultDeliveries.delete(contents.id);

// L53020 ExpressionStatement
ipcMain.handle(TEAM_FLOW_OBSERVATIONS_READ, async (event, value: unknown) => {
  if (!teamSideHistoryBindingFor(event)) return null;
  const runtime = publicTeamRuntime; // Querying status must never create a workspace/runtime.
  if (!runtime) return null;
  try {
    const frozen = parseTeamFlowObservationsRequest(value), sourceIdentity = composerModelSelectionScope();
    const client = currentTeamBridgeClient();
    const isCurrent = () => !event.sender.isDestroyed() && !!teamSideHistoryBindingFor(event)
      && composerModelSelectionScope() === sourceIdentity && publicTeamRuntime === runtime && currentTeamBridgeClient() === client
      && officialVisibleThreadIDByWebContents.get(event.sender.id) === frozen.threadId
      && getActiveAgentProvider() === "relay" && isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"));
    return await readTeamFlowObservations({
      ownerScope: signal => { if (!client.teamAccountScope) throw Error("team_owner_scope_unavailable"); return client.teamAccountScope(signal); },
      assertScope: scope => { if (!client.isTeamAccountScopeCurrent?.(scope)) throw Error("team_owner_scope_stale"); },
      readExisting: (scope, thread) => runtime.flowObservations(scope, thread),
    }, frozen, isCurrent);
  } catch { return null; } // No private response/error bodies reach the renderer.
});

// L53038 ExpressionStatement
ipcMain.handle(TEAM_SIDE_HISTORY_READ, async (event, value: unknown) => {
  if (!teamSideHistoryBindingFor(event)) return null;
  const request = asRecord(value);
  if (!request || Object.keys(request).some(key => key !== "threadId" && key !== "before") || typeof request.threadId !== "string") return null;
  const frozen: TeamSideHistoryRequest = { threadId: request.threadId, ...(request.before !== undefined ? { before: request.before as number } : {}) };
  const sourceIdentity = composerModelSelectionScope();
  const isCurrent = () => {
    if (event.sender.isDestroyed() || !teamSideHistoryBindingFor(event) || composerModelSelectionScope() !== sourceIdentity
      || officialVisibleThreadIDByWebContents.get(event.sender.id) !== frozen.threadId) return false;
    return getActiveAgentProvider() === "relay" && isAiOpenToolBenefitRelayConfig(getAgentProviderConfigForBridge("relay"));
  };
  const client = currentTeamBridgeClient();
  try {
    return await readTeamNativeSideHistory({
      ownerScope: async () => { if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable"); return client.teamAccountScope(); },
      assertScope: scope => { if (!client.isTeamAccountScopeCurrent?.(scope)) throw new Error("team_owner_scope_stale"); },
      readPage: (scope, thread, before) => teamNativeSideHost!.coordinator.readPage(scope, thread, before),
    }, frozen, isCurrent);
  } catch { return null; } // No private body/owner data in renderer errors.
});
