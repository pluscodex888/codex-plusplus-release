// Integration excerpts from apps/mobile/lib/terminal-control/context.tsx
// Keep each declaration or statement in its original host scope. Not a standalone module.

// L44 ImportDeclaration
import {
  createTeamVisualReviewTransport,
  createTeamVisualDecisionTransport,
  createTeamVisualDecisionDirectoryTransport,
  TeamVisualRouteChangedError,
  TeamVisualObservationChangedError,
  isTeamVisualReviewAction,
  isTeamVisualDecisionAction,
  isTeamVisualDecisionDirectoryAction,
  type TeamVisualRequestGuard,
  type TeamVisualReviewTransport,
} from './team-visual-route';

// L56 ImportDeclaration
import { createTeamVisualReviewSession, type TeamVisualReviewSession } from './team-visual-review-session';

// L57 ImportDeclaration
import { createTeamVisualDecisionClient, type TeamVisualDecisionClient } from './team-visual-decision-client';

// L58 ImportDeclaration
import { createTeamVisualDecisionDirectoryClient, type TeamVisualDecisionDirectoryClient } from './team-visual-decision-directory-client';

// L59 ImportDeclaration
import { TeamVisualDecisionRecoveryJournal } from './team-visual-decision-recovery-journal';

// L60 ImportDeclaration
import type { TeamVisualReviewScope } from '@codex-mobile/protocol';

// L412 PropertySignature
captureTeamVisualTransport: () => TeamVisualReviewTransport;

// L413 PropertySignature
captureTeamVisualReview: (scope: TeamVisualReviewScope, isCurrentWorkspace: () => boolean) => TeamVisualReviewSession;

// L414 PropertySignature
captureTeamVisualDecisions: (scope: TeamVisualReviewScope, projectId: string, isCurrentWorkspace: () => boolean) => TeamVisualDecisionClient;

// L415 PropertySignature
captureTeamVisualDecisionDirectory: (scope: TeamVisualReviewScope, projectId: string, isCurrentWorkspace: () => boolean) => TeamVisualDecisionDirectoryClient;

// L506 FirstStatement
const visualDecisionRecovery = useMemo(() => new TeamVisualDecisionRecoveryJournal(AsyncStorage), []);

// L2369 IfStatement
if (inbound.type !== 'error' && (isTeamVisualReviewAction(pending.action) || isTeamVisualDecisionAction(pending.action) || isTeamVisualDecisionDirectoryAction(pending.action))) {
            // Dedicated client validates bounded raw JSON before duplicate keys
            // can be collapsed. Do not log wrapped asset keys or result bodies.
            pending.resolve(inbound.payload);
            return;
          }

// L2464 FirstStatement
const sendTerminalRequestInternal = useCallback(async (
    action: string,
    payload: unknown,
    idempotencyKey?: string,
    options?: { confirmedRetryAfterUnknown?: boolean; visualGuard?: TeamVisualRequestGuard },
  ): Promise<unknown> => {
    if (isTeamVisualDecisionAction(action) || isTeamVisualDecisionDirectoryAction(action)) {
      throw new Error('设计决定必须使用专用决定入口，以原操作查询结果');
    }
    if (action.startsWith('team.visual_review.') && !options?.visualGuard) {
      throw new Error('设计稿审阅必须使用原连接的专用入口');
    }
    options?.visualGuard?.assertCurrent();
    if (!session || !selectedDeviceId) {
      throw new Error('终端账号或设备尚未就绪');
    }
    const accountToken = accountSessionFenceRef.current.capture(session.userId);
    if (!accountToken) throw new Error('账号已切换，请重试');
    const connectionToken = terminalConnectionFenceRef.current.capture(selectedDeviceId);
    if (!connectionToken) throw new Error('终端连接已切换，请重试');
    const isCurrentRequestTarget = () => (
      accountSessionFenceRef.current.isCurrent(accountToken)
      && terminalConnectionFenceRef.current.isCurrent(connectionToken)
    );
    const sendForCurrentSession = () => {
      if (!isCurrentRequestTarget()) {
        throw new Error('终端连接已切换，旧请求已取消');
      }
      return sendRouteRequest(action, payload, idempotencyKey, false, options?.visualGuard);
    };
    if (!isTerminalWriteAction(action)) {
      const result = await sendForCurrentSession();
      if (!isCurrentRequestTarget()) {
        throw new Error('终端连接已切换，旧请求已取消');
      }
      if (action === 'thread.read' && payload && typeof payload === 'object' && 'threadId' in payload) {
        recordModelFailure(modelFailureEventFromThreadRead(result, String(payload.threadId)));
      }
      return result;
    }
    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
      throw new Error('远控写指令参数无效');
    }
    const prepared = options?.confirmedRetryAfterUnknown
      ? await commandJournal.prepareConfirmedRetryAfterUnknown(
        session.userId,
        selectedDeviceId,
        action,
        payload as Record<string, unknown>,
      )
      : await commandJournal.prepare(
        session.userId,
        selectedDeviceId,
        action,
        payload as Record<string, unknown>,
      );
    try {
      options?.visualGuard?.assertCurrent();
      if (!isCurrentRequestTarget()) {
        throw new TerminalControlRequestError(
          'terminal_connection_superseded',
          'none',
          'not_dispatched',
        );
      }
      const result = await sendRouteRequest(
        action,
        prepared.payload,
        prepared.idempotencyKey,
        false,
        options?.visualGuard,
      );
      await commandJournal.markConfirmed(prepared.commandId);
      return result;
    } catch (error) {
      if (
        (error instanceof TerminalControlRequestError || error instanceof TeamVisualRouteChangedError || error instanceof TeamVisualObservationChangedError)
        && error.retry === 'none'
        && error.dispatchOutcome === 'not_dispatched'
      ) {
        await commandJournal.markConfirmed(prepared.commandId);
      } else {
        await commandJournal.markUnknown(prepared.commandId);
      }
      throw error;
    }
  }, [
    commandJournal,
    recordModelFailure,
    selectedDeviceId,
    sendRouteRequest,
    session,
  ]);

// L2567 FirstStatement
const captureTeamVisualTransport = useCallback((): TeamVisualReviewTransport => {
    const account = session && accountSessionFenceRef.current.capture(session.userId);
    const terminal = selectedDeviceId && terminalConnectionFenceRef.current.capture(selectedDeviceId);
    return createTeamVisualReviewTransport({
      isCurrentOwner: () => Boolean(account && terminal
        && accountSessionFenceRef.current.isCurrent(account)
        && terminalConnectionFenceRef.current.isCurrent(terminal)),
      readState: () => ({
        route: routeRef.current,
        socket: socketRef.current,
        generation: routeGenerationRef.current,
        ready: Boolean(routeRef.current?.isReady && socketRef.current?.isConnected()
          && routeSynchronizedRef.current),
      }),
      send: (action, payload, visualGuard) => sendTerminalRequestInternal(
        action, payload, undefined, { visualGuard },
      ),
    });
  }, [session, selectedDeviceId, sendTerminalRequestInternal]);

// L2587 FirstStatement
const captureTeamVisualReview = useCallback((
    scope: TeamVisualReviewScope, isCurrentWorkspace: () => boolean,
  ): TeamVisualReviewSession => {
    const account = session && accountSessionFenceRef.current.capture(session.userId);
    const terminal = selectedDeviceId && terminalConnectionFenceRef.current.capture(selectedDeviceId);
    const deviceId = selectedDeviceId;
    const ownerRevision = terminalsRef.current.find(device => device.deviceId === deviceId)?.ownershipRevision;
    const capturedRoute = routeRef.current;
    if (!session || !account || !terminal || !deviceId || !ownerRevision || !capturedRoute?.isReady) {
      throw new TeamVisualRouteChangedError('not_dispatched');
    }
    const token = session.accessToken;
    const baseUrl = answer.getBaseUrl();
    const transport = createTeamVisualReviewTransport({
      isCurrentOwner: () => Boolean(accountSessionFenceRef.current.isCurrent(account)
        && terminalConnectionFenceRef.current.isCurrent(terminal)
        && terminalsRef.current.find(device => device.deviceId === deviceId)?.ownershipRevision === ownerRevision
        && isCurrentWorkspace()),
      readState: () => ({ route: routeRef.current, socket: socketRef.current, generation: routeGenerationRef.current,
        ready: Boolean(routeRef.current?.isReady && socketRef.current?.isConnected() && routeSynchronizedRef.current) }),
      send: (action, payload, visualGuard) => sendTerminalRequestInternal(action, payload, undefined, { visualGuard }),
    });
    const guarded = async <T,>(operation: () => Promise<T>, assertOriginalCurrent: () => void): Promise<T> => {
      transport.assertCurrent(); assertOriginalCurrent();
      try { return await operation(); } finally { transport.assertCurrent(); assertOriginalCurrent(); }
    };
    return createTeamVisualReviewSession({ transport, scope, deviceId, ownerRevision, now: Date.now, eventId: Crypto.randomUUID,
      assets: {
        downloadTicket: (assetId, purpose, assertOriginalCurrent) => guarded(() => {
          const broker = new MobileAssetBrokerClient(baseUrl, undefined, undefined, () => { transport.assertCurrent(); assertOriginalCurrent(); });
          return broker.downloadTicket(token, assetId, purpose);
        }, assertOriginalCurrent),
        unprotectSecret: (context, ciphertext, direction, assertOriginalCurrent) => guarded(() => capturedRoute.unprotectAssetSecret(context, ciphertext, direction), assertOriginalCurrent),
      },
    });
  }, [answer, session, selectedDeviceId, sendTerminalRequestInternal]);

// L2624 FirstStatement
const captureTeamVisualDecisions = useCallback((
    scope: TeamVisualReviewScope, projectId: string, isCurrentWorkspace: () => boolean,
  ): TeamVisualDecisionClient => {
    const account = session && accountSessionFenceRef.current.capture(session.userId);
    const terminal = selectedDeviceId && terminalConnectionFenceRef.current.capture(selectedDeviceId);
    const deviceId = selectedDeviceId;
    const ownerRevision = terminalsRef.current.find(device => device.deviceId === deviceId)?.ownershipRevision;
    if (!session || !account || !terminal || !deviceId || !ownerRevision || !routeRef.current?.isReady) {
      throw new TeamVisualRouteChangedError('not_dispatched');
    }
    const accountId = session.userId;
    const transport = createTeamVisualDecisionTransport({
      isCurrentOwner: () => Boolean(accountSessionFenceRef.current.isCurrent(account)
        && terminalConnectionFenceRef.current.isCurrent(terminal)
        && terminalsRef.current.find(device => device.deviceId === deviceId)?.ownershipRevision === ownerRevision
        && isCurrentWorkspace()),
      readState: () => ({ route: routeRef.current, socket: socketRef.current, generation: routeGenerationRef.current,
        ready: Boolean(routeRef.current?.isReady && socketRef.current?.isConnected() && routeSynchronizedRef.current) }),
      // The dedicated client already owns journal preparation and commits its
      // parsed result durably. Never enter the generic writer a second time.
      send: (action, payload, guard, idempotencyKey) => sendRouteRequest(action, payload, idempotencyKey, false, guard),
    });
    return createTeamVisualDecisionClient({ scope, projectId, accountId, transport, recovery: visualDecisionRecovery, now: Date.now,
      commands: {
        prepare: async (action, payload) => {
          transport.assertCurrent();
          // Return the durable identity even if the route changes while
          // hashing; the coordinator records it before its next route check.
          return commandJournal.prepare(accountId, deviceId, action, payload);
        },
        markConfirmed: commandId => commandJournal.markConfirmed(commandId),
        markUnknown: commandId => commandJournal.markUnknown(commandId),
      },
    });
  }, [session, selectedDeviceId, sendRouteRequest, commandJournal, visualDecisionRecovery]);

// L2660 FirstStatement
const captureTeamVisualDecisionDirectory = useCallback((
    scope: TeamVisualReviewScope, projectId: string, isCurrentWorkspace: () => boolean,
  ): TeamVisualDecisionDirectoryClient => {
    const account = session && accountSessionFenceRef.current.capture(session.userId);
    const terminal = selectedDeviceId && terminalConnectionFenceRef.current.capture(selectedDeviceId);
    const deviceId = selectedDeviceId;
    const ownerRevision = terminalsRef.current.find(device => device.deviceId === deviceId)?.ownershipRevision;
    if (!session || !account || !terminal || !deviceId || !ownerRevision || !routeRef.current?.isReady) {
      throw new TeamVisualRouteChangedError('not_dispatched');
    }
    const transport = createTeamVisualDecisionDirectoryTransport({
      isCurrentOwner: () => Boolean(accountSessionFenceRef.current.isCurrent(account)
        && terminalConnectionFenceRef.current.isCurrent(terminal)
        && terminalsRef.current.find(device => device.deviceId === deviceId)?.ownershipRevision === ownerRevision
        && isCurrentWorkspace()),
      readState: () => ({ route: routeRef.current, socket: socketRef.current, generation: routeGenerationRef.current,
        ready: Boolean(routeRef.current?.isReady && socketRef.current?.isConnected() && routeSynchronizedRef.current) }),
      send: (action, payload, guard) => sendRouteRequest(action, payload, undefined, false, guard),
    });
    return createTeamVisualDecisionDirectoryClient({ scope, projectId, transport });
  }, [session, selectedDeviceId, sendRouteRequest]);

// L3190 FirstStatement
const value: TerminalControlContextValue = {
    isInitializing,
    isAuthenticated: Boolean(session),
    account,
    accountSessionGeneration,
    terminals,
    selectedDeviceId,
    terminalSwitchCooldownUntilMs,
    connectionStatus,
    connectionError,
    cloudLease,
    cloudLeaseError,
    cloudTestAccess,
    refreshCloudLease,
    requestCloudLease,
    login,
    logout,
    refreshTerminals,
    getMobileLoginRecords,
    getAccountControlRecords,
    getAgentShareInfo,
    classifyMobileProjectIntent,
    listCommunityPosts,
    listCommunityPostsByCategory,
    listCommunityPostsByTags,
    listCommunityTags,
    listCommunityCategories,
    searchCommunityPosts,
    getCommunityPost,
    getCommunityRecommendations,
    uploadMobileTheme,
    listMobileThemes,
    getMobileThemeDetail,
    listMobileThemeComments,
    toggleMobileThemeLike,
    addMobileThemeComment,
    downloadMobileThemePackage,
    notificationStatus,
    refreshNotificationStatus,
    listCommunityNotifications,
    markCommunityNotificationRead,
    markAllCommunityNotificationsRead,
    clearCommunityNotificationStatus,
    getCurrentCommunityProfile,
    updateCurrentCommunityProfile,
    listCommunityProfileContent,
    getCommunityProfileOverview,
    listCommunityProfileActivity,
    listCommunityBadges,
    getCommunityWalletSummary,
    getRelayWallet,
    getRelayWalletPaidOrders,
    getRelayWalletTopUpInfo,
    previewRelayWalletAmount,
    createRelayWalletCheckout,
    getCommunityQuestionBounty,
    addCommunityQuestionBounty,
    listCommunityQuestionVideos,
    listCommunityAnswerVideos,
    unlockCommunityVideo,
    createCommunityVideoPlaybackTicket,
    reportCommunityVideoPlayback,
    createCommunityQuestion,
    createCommunityAnswer,
    toggleCommunityUpvote,
    renameTerminal,
    deleteTerminal,
    connectTerminal,
    disconnectTerminal,
    isAssetBridgeEnabled,
    initiateAssetUpload,
    completeAssetUpload,
    createAssetDownloadTicket,
    revokeAsset,
    createAssetShare,
    completeAssetShare,
    protectAssetSecret,
    unprotectAssetSecret,
    subscribeDesktopRuntimeEvents,
    captureTeamVisualTransport,
    captureTeamVisualReview,
    captureTeamVisualDecisions,
    captureTeamVisualDecisionDirectory,
    sendTerminalRequest,
  };
