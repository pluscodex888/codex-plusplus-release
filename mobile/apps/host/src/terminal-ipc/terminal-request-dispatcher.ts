import { randomUUID } from 'node:crypto';
import { VisualReadinessAuditCollectorV1, type VisualReadinessAuditV1 } from './visual-readiness-audit.js';
import * as fs from 'node:fs/promises';
import * as path from 'node:path';
import {
  MAX_INNER_ENVELOPE_BYTES,
  MobileNetworkEnvelopeSchemaV1,
  MobileRequestEnvelopeSchemaV1,
  type MobileRequestEnvelopeV1,
  type MobileResponseEnvelopeV1,
  TERMINAL_NETWORK_READ_ACTIONS_V1,
  TERMINAL_NETWORK_WRITE_OPERATIONS_V1,
  getTerminalNetworkRequestSchemaV1,
  isTerminalNetworkActionV1,
  isTerminalNetworkWriteActionV1,
  TEAM_VISUAL_REVIEW_ACTIONS,
  TeamVisualReviewResponseSchemas,
  TeamVisualReviewAvailabilitySchema,
  parseTeamVisualReviewJSON,
  type TeamVisualReviewAction,
  TEAM_VISUAL_DECISION_ACTIONS,
  TEAM_VISUAL_DECISION_DIRECTORY_ACTION,
  TeamVisualDecisionDirectoryResponseSchema,
  TeamVisualDecisionResponseSchemas,
  TeamVisualDecisionAvailabilitySchema,
  parseTeamVisualDecisionJSON,
} from '@codex-mobile/protocol';
import {
  ProtocolRouter,
  type ProtocolRouterUnknownRecoveryV1,
} from '../protocol-router.js';
import type { DesktopRuntimeIpcAdapter, DesktopRuntimeIpcMethodV1 } from './desktop-runtime-ipc-adapter.js';
import {
  TerminalRouteError,
  TerminalRouteRegistry,
  type TerminalNetworkRouteContextV1,
  type TerminalNetworkRouteRegistrationV1,
} from './terminal-route-registry.js';
import {
  DEFAULT_RESYNC_MAX_PAYLOAD_BYTES,
  DesktopRuntimeEventStoreV1,
} from './desktop-runtime-event-store.js';
import type { HostAssetAgentV1 } from '../assets/asset-agent.js';
import type { TeamVisualReviewServicePortV1 } from './team-visual-review-dispatch.js';
import type { TeamVisualDecisionServicePortV1, TeamVisualDecisionDispatchAction } from './team-visual-decision-dispatch.js';
import { evaluateHostAssetBridgeEligibilityV1 } from '../assets/asset-eligibility.js';
import { MANAGED_HOST_CAPABILITIES_V1 } from '../managed-host-probe.js';
import {
  PersistentTurnQueueV1,
  type PersistentTurnQueueItemV1,
} from './persistent-turn-queue.js';
import {
  ThreadReadPagerError,
  ThreadReadPagerV1,
  type NetworkPageResponseV1,
  type ThreadReadIncrementalAnchorV1,
} from './thread-read-pager.js';

export interface HostTransportResponderV1 {
  respond(response: MobileResponseEnvelopeV1): Promise<void>;
}

export interface TerminalDispatchFenceV1 {
  signal: AbortSignal;
  isCurrent(): boolean;
}

export interface TerminalControlAuditRecordV1 {
  event:
    | 'rpc_received'
    | 'rpc_payload_validated'
    | 'rpc_attachments_materialized'
    | 'rpc_completed'
    | 'rpc_rejected'
    | 'rpc_unknown';
  atMs: number;
  terminalId: string;
  routeSessionId: string;
  routeConnectionId: string;
  rpcId: string;
  action: string;
  code?: string;
  dispatchOutcome?: string;
  inputValidation?: TerminalInputValidationDiagnosticV1;
  attachmentFlow?: TerminalAttachmentFlowDiagnosticV1;
  visualReadiness?: VisualReadinessAuditV1;
}

export interface TerminalAttachmentFlowDiagnosticV1 {
  stage: 'remote_validated' | 'local_materialized';
  commandId: string;
  threadId: string;
  messageUtf8Bytes: number;
  attachmentCount: number;
  attachments: Array<{
    assetId: string;
    extension: string;
    mediaType: string;
    sizeBytes: string;
    plaintextSha256: string;
  }>;
}

export interface TerminalInputValidationDiagnosticV1 {
  phase: 'json' | 'schema' | 'idempotency';
  rootType: 'array' | 'null' | 'object' | 'scalar';
  fields?: string[];
  fieldTypes?: Record<string, 'array' | 'boolean' | 'null' | 'number' | 'object' | 'string' | 'undefined'>;
  issues?: Array<{ code: string; path: string }>;
}

export interface TerminalControlAuditSinkV1 {
  initialize?(): Promise<void>;
  append(record: TerminalControlAuditRecordV1): Promise<void>;
}

export interface TrustedRuntimeExecutionV1 {
  cwd: string;
  approvalPolicy: 'untrusted' | 'on-failure' | 'on-request' | 'never';
  sandbox: 'read-only' | 'workspace-write' | 'danger-full-access';
}

export interface TerminalRequestDispatcherOptions {
  routeRegistry: TerminalRouteRegistry;
  runtime: DesktopRuntimeIpcAdapter;
  audit: TerminalControlAuditSinkV1;
  dataDir: string;
  execution: TrustedRuntimeExecutionV1;
  eventStore: DesktopRuntimeEventStoreV1;
  assetAgent?: HostAssetAgentV1;
  teamVisualReview?: TeamVisualReviewServicePortV1;
  teamVisualDecision?: TeamVisualDecisionServicePortV1;
  hostClientInstanceId?: string;
  now?: () => number;
  sleep?: (delayMs: number, signal?: AbortSignal) => Promise<void>;
  projectCatalog?: {
    list(): Promise<{ projects: Array<{ projectId: string; projectName: string; repositoryUrl: string; revision: number; lastUpdatedAt: number }>; syncedAt: number; revision: number }>;
    delete(request: { projectId: string; expectedRevision: number }): Promise<{ projectId: string; operationId: string; accepted: true }>;
  };
}

// Completion can precede the official rollout/image file becoming durable.
// Keep retries off the realtime answer path and always perform a fresh
// snapshot.get + thread.read. These are inter-attempt delays and therefore
// yield attempts at elapsed 0, 1, 5, 10, 15, 30 and 60 seconds.
const COMPLETED_TURN_ASSET_RETRY_DELAYS_MS = [0, 1_000, 4_000, 5_000, 5_000, 15_000, 30_000] as const;

const ACTION_TIMEOUT_MS: Record<string, number> = {
  'team.visual_review.prepare_decision': 30_000,
  'team.visual_review.decide': 30_000,
  'team.visual_review.decision_get': 15_000,
  'team.visual_review.decision_lookup': 15_000,
  'team.visual_review.decision_directory': 15_000,
  'team.visual_review.prepare_revoke': 30_000,
  'team.visual_review.revoke': 30_000,
  'team.visual_review.list': 30_000,
  'team.visual_review.open': 120_000,
  'team.visual_review.image_access': 120_000,
  'team.visual_review.displayed': 30_000,
  'team.visual_review.close': 5_000,
  'host.get_status': 5_000,
  // This table also registers the public router. A runtime handler alone is
  // unreachable without its action here (including empty PC projects).
  'project.list': 5_000,
  'thread.list': 5_000,
  // A completed desktop result can trigger an authenticated OSS asset upload
  // before the response is returned. Completion is still determined by the
  // runtime/asset promises; this wider deadline is only a stuck-call fence.
  'thread.read': 120_000,
  'team.side_history.read': 5_000,
  'team.side_history.content': 5_000,
  'turn.list_active': 5_000,
  'state.resync': 5_000,
  'thread.start': 30_000,
  // A persisted thread may need an official thread/resume handshake before
  // turn/start. Completion is driven by the runtime response; this is only a
  // generous stuck-call fence, not a readiness timer.
  'turn.start': 120_000,
  'thread.rename': 10_000,
  'thread.model.get': 30_000,
  'thread.model.set': 30_000,
  'terminal.model.get': 30_000,
  'terminal.model.set': 30_000,
  'thread.archive': 10_000,
  'thread.goal.get': 5_000,
  'thread.goal.set': 10_000,
  'thread.goal.clear': 10_000,
  'scheduled_task.list': 5_000,
  'scheduled_task.create': 10_000,
  'scheduled_task.update': 10_000,
  'scheduled_task.delete': 10_000,
  'turn.steer': 10_000,
  'turn.queue.list': 5_000,
  'turn.queue.add': 10_000,
  'turn.queue.cancel': 10_000,
  'turn.interrupt': 10_000,
  'turn.control_batch': 60_000,
  'server_request.respond': 10_000,
};

const UUID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

const LEGACY_THREAD_LIST_REQUEST_V1 = Symbol('legacy-thread-list-request-v1');

type LegacyThreadListRequestV1 = {
  archived: boolean;
  limit: number;
  [LEGACY_THREAD_LIST_REQUEST_V1]: true;
};

function parseLegacyThreadListRequestV1(value: unknown): LegacyThreadListRequestV1 | null {
  if (!isRecord(value)) return null;
  const keys = Object.keys(value).sort();
  if (
    keys.length !== 3
    || keys[0] !== 'archived'
    || keys[1] !== 'limit'
    || keys[2] !== 'offset'
    || typeof value.archived !== 'boolean'
    || typeof value.limit !== 'number'
    || !Number.isInteger(value.limit) || value.limit < 1 || value.limit > 100
    || value.offset !== 0
  ) return null;
  return {
    archived: value.archived,
    limit: value.limit,
    [LEGACY_THREAD_LIST_REQUEST_V1]: true,
  };
}

function assertThreadListPageBound(result: unknown, limit: number): void {
  if (!isRecord(result) || !Array.isArray(result.data) || result.data.length > limit) {
    // Never crop a page: doing so would lose rows behind the upstream cursor.
    throw new TerminalRouteError('INVALID_INPUT');
  }
}

function turnStartAttachmentFlowDiagnostic(
  action: string,
  params: unknown,
  stage: TerminalAttachmentFlowDiagnosticV1['stage'],
): TerminalAttachmentFlowDiagnosticV1 | undefined {
  if (action !== 'turn.start' || !isRecord(params)) return undefined;
  const remoteAssets = Array.isArray(params.remoteAssets) ? params.remoteAssets : [];
  const attachments = remoteAssets.flatMap(value => {
    if (!isRecord(value)) return [];
    return [{
      assetId: typeof value.assetId === 'string' ? value.assetId : '',
      extension: typeof value.filename === 'string'
        ? path.extname(value.filename).toLowerCase()
        : '',
      mediaType: typeof value.mediaType === 'string' ? value.mediaType : '',
      sizeBytes: typeof value.sizeBytes === 'string' ? value.sizeBytes : '',
      plaintextSha256: typeof value.plaintextSha256 === 'string'
        ? value.plaintextSha256
        : '',
    }];
  });
  const message = typeof params.message === 'string' ? params.message : '';
  return {
    stage,
    commandId: typeof params.commandId === 'string' ? params.commandId : '',
    threadId: typeof params.threadId === 'string' ? params.threadId : '',
    messageUtf8Bytes: Buffer.byteLength(message, 'utf8'),
    attachmentCount: attachments.length,
    attachments,
  };
}

const RUNTIME_METHOD: Partial<Record<string, DesktopRuntimeIpcMethodV1>> = {
  'thread.list': 'thread.list',
  'thread.read': 'thread.read',
  'team.side_history.read': 'team.side_history.read',
  'team.side_history.content': 'team.side_history.content',
  'thread.start': 'thread.start',
  'thread.rename': 'thread.rename',
  'thread.model.get': 'thread.model.get',
  'thread.model.set': 'thread.model.set',
  'terminal.model.get': 'terminal.model.get',
  'terminal.model.set': 'terminal.model.set',
  'thread.archive': 'thread.archive',
  'thread.goal.get': 'thread.goal.get',
  'thread.goal.set': 'thread.goal.set',
  'thread.goal.clear': 'thread.goal.clear',
  'scheduled_task.list': 'scheduled_task.list',
  'scheduled_task.create': 'scheduled_task.create',
  'scheduled_task.update': 'scheduled_task.update',
  'scheduled_task.delete': 'scheduled_task.delete',
  'turn.start': 'turn.start',
  'turn.steer': 'turn.steer',
  'turn.interrupt': 'turn.interrupt',
  'turn.control_batch': 'turn.control_batch',
  'server_request.respond': 'server_request.respond',
};

function safeError(error: unknown): {
  code: string;
  message: string;
  retry: 'none' | 'same_command_id';
  dispatchOutcome: 'not_dispatched' | 'unknown';
} {
  const value = error as Error & { code?: string; dispatchOutcome?: 'not_dispatched' | 'unknown' };
  const code = typeof value?.code === 'string' ? value.code : 'INTERNAL_UNAVAILABLE';
  const outcome = value?.dispatchOutcome === 'unknown' ? 'unknown' : 'not_dispatched';
  return {
    code,
    message: code,
    retry: outcome === 'unknown' ? 'same_command_id' : 'none',
    dispatchOutcome: outcome,
  };
}

function inputType(value: unknown): 'array' | 'boolean' | 'null' | 'number' | 'object' | 'string' | 'undefined' {
  if (value === null) return 'null';
  if (Array.isArray(value)) return 'array';
  const type = typeof value;
  if (type === 'boolean' || type === 'number' || type === 'string' || type === 'undefined') return type;
  return 'object';
}

function inputValidationDiagnostic(
  phase: TerminalInputValidationDiagnosticV1['phase'],
  value: unknown,
  issues?: ReadonlyArray<{ code: string; path: ReadonlyArray<PropertyKey> }>,
): TerminalInputValidationDiagnosticV1 {
  const rootType = value === null ? 'null' : Array.isArray(value) ? 'array' : typeof value === 'object' ? 'object' : 'scalar';
  const record = rootType === 'object' ? value as Record<string, unknown> : null;
  const fields = record ? Object.keys(record).sort().slice(0, 32) : undefined;
  return {
    phase,
    rootType,
    ...(fields ? {
      fields,
      fieldTypes: Object.fromEntries(fields.map(field => [field, inputType(record?.[field])])),
    } : {}),
    ...(issues?.length ? {
      issues: issues.slice(0, 16).map(issue => ({
        code: issue.code,
        path: issue.path.map(segment => String(segment)).join('.').slice(0, 256),
      })),
    } : {}),
  };
}

function abortableDelay(delayMs: number, signal?: AbortSignal): Promise<void> {
  if (delayMs <= 0 || signal?.aborted) return Promise.resolve();
  return new Promise(resolve => {
    const finish = (): void => {
      clearTimeout(timer);
      signal?.removeEventListener('abort', finish);
      resolve();
    };
    const timer = setTimeout(finish, delayMs);
    signal?.addEventListener('abort', finish, { once: true });
  });
}

export class TerminalRequestDispatcher {
  private readonly router: ProtocolRouter;
  private readonly now: () => number;
  private readonly turnQueue: PersistentTurnQueueV1;
  private readonly threadReadPager: ThreadReadPagerV1;
  private queueProcessRunning = false;
  private queueProcessRequested = false;
  private hostReadyForQueueDispatch = false;
  private visualRuntimeReady = false;
  private visualMetadataRuntimeReady = false;
  private visualMetadataRuntimeEpoch = 0;
  private visualDecisionRuntimeReady = false;
  private visualDecisionDirectoryRuntimeReady = false;
  private queueDispatchEpoch = 0;
  private readonly activeAssetPublications = new Set<string>();
  private readonly pendingAssetMaterializationSignals = new Set<string>();
  private readonly assetPublicationWakeups = new Map<string, () => void>();
  private terminalModelPreference: {
    model: string;
    reasoningEffort?: 'low' | 'medium' | 'high' | 'xhigh';
    revision: number;
  } | null = null;

  constructor(private readonly options: TerminalRequestDispatcherOptions) {
    if (
      options.hostClientInstanceId !== undefined
      && !UUID.test(options.hostClientInstanceId)
    ) {
      throw new Error('Terminal Host client instance ID is invalid');
    }
    this.now = options.now ?? Date.now;
    this.turnQueue = new PersistentTurnQueueV1(options.dataDir, this.now);
    this.threadReadPager = new ThreadReadPagerV1({ now: this.now });
    this.router = new ProtocolRouter({
      journalPath: path.join(options.dataDir, 'terminal-idempotency.json'),
      idempotencyTtlMs: 24 * 60 * 60 * 1000,
      maxIdempotencyEntries: 4096,
      ...(options.hostClientInstanceId ? {
        recoverUnknown: (
          action: string,
          params: unknown,
        ) => this.recoverUnknownWrite(action, params),
      } : {}),
    });
    for (const action of Object.keys(ACTION_TIMEOUT_MS)) {
      // These requests must never replay from the general 24-hour journal.
      if (isVisualReviewAction(action) || isVisualDecisionAction(action)) continue;
      this.router.register(action, (params, context) => {
        const fence = context?.generationFence as
          TerminalDispatchFenceV1 | undefined;
        assertDispatchFence(fence);
        return this.invokeRuntime(
          action,
          params,
          typeof context?.timeoutMs === 'number'
            ? Math.min(context.timeoutMs, ACTION_TIMEOUT_MS[action])
            : ACTION_TIMEOUT_MS[action],
          fence,
          context?.terminalRouteContext as TerminalNetworkRouteContextV1 | undefined,
          context?.visualReadinessObserver as VisualReadinessAuditCollectorV1 | undefined,
        );
      });
    }
  }

  async start(): Promise<void> {
    this.hostReadyForQueueDispatch = false;
    await this.options.audit.initialize?.();
    await this.router.loadIdempotency();
    await this.loadTerminalModelPreference();
    await this.options.assetAgent?.start();
    await this.turnQueue.load();
  }

  private async loadTerminalModelPreference(): Promise<void> {
    const filePath = path.join(this.options.dataDir, 'terminal-model-preference.json');
    try {
      const parsed = JSON.parse(await fs.readFile(filePath, 'utf8')) as Record<string, unknown>;
      if (typeof parsed.model !== 'string' || parsed.model.trim() === '') return;
      const revision = Number(parsed.revision);
      if (!Number.isSafeInteger(revision) || revision < 1) return;
      const effort = parsed.reasoningEffort;
      this.terminalModelPreference = {
        model: parsed.model.trim(),
        revision,
        ...(effort === 'low' || effort === 'medium' || effort === 'high' || effort === 'xhigh'
          ? { reasoningEffort: effort } : {}),
      };
    } catch {
      // First run and a corrupt optional preference are both recoverable. The
      // live runtime catalogue remains authoritative until the user chooses.
    }
  }

  private async saveTerminalModelPreference(): Promise<void> {
    if (!this.terminalModelPreference) return;
    const filePath = path.join(this.options.dataDir, 'terminal-model-preference.json');
    const tempPath = `${filePath}.${randomUUID()}.tmp`;
    await fs.mkdir(this.options.dataDir, { recursive: true });
    await fs.writeFile(tempPath, JSON.stringify(this.terminalModelPreference, null, 2), 'utf8');
    await fs.rename(tempPath, filePath);
  }

  onHostReady(): void {
    if (!this.hostReadyForQueueDispatch) this.queueDispatchEpoch += 1;
    this.hostReadyForQueueDispatch = true;
    this.kickTurnQueue();
  }

  onHostNotReady(): void {
    this.visualRuntimeReady = false;
    this.visualMetadataRuntimeEpoch++;
    this.visualMetadataRuntimeReady = false;
    this.visualDecisionRuntimeReady = false;
    this.visualDecisionDirectoryRuntimeReady = false;
    this.options.teamVisualReview?.close();
    this.options.teamVisualDecision?.close();
    if (this.hostReadyForQueueDispatch) this.queueDispatchEpoch += 1;
    this.hostReadyForQueueDispatch = false;
    this.queueProcessRequested = false;
  }

  onRuntimeEvent(): void {
    if (!this.hostReadyForQueueDispatch) return;
    this.kickTurnQueue();
  }

  notifyGeneratedAssetMaterialized(event: unknown): boolean {
    const materialized = generatedAssetMaterializedIdentity(event);
    if (!materialized) return false;
    let active = false;
    const prefix = `${materialized.threadId}\0`;
    for (const key of this.activeAssetPublications) {
      if (!key.startsWith(prefix)) continue;
      active = true;
      this.pendingAssetMaterializationSignals.add(key);
      this.assetPublicationWakeups.get(key)?.();
    }
    return active;
  }

  /**
   * A completed turn is pushed before this method runs. Generated-image bytes
   * are deliberately absent from that realtime event, so the Host resolves
   * the authoritative thread with a bounded durability window, publishes its authenticated assets, and
   * pushes only the resulting cards. The mobile client never has to poll just
   * to discover an image that accompanied an already-pushed answer.
   */
  async publishCompletedTurnAssets(
    event: unknown,
    registration: TerminalNetworkRouteRegistrationV1,
    signal?: AbortSignal,
  ): Promise<{ threadId: string; turnId: string | null; assets: unknown[] } | null> {
    if (!this.options.assetAgent || signal?.aborted) return null;
    const trigger = assetPublicationTriggerIdentity(event);
    if (!trigger) return null;
    const publicationKey = `${trigger.threadId}\0${registration.routeSessionId}\0${registration.routeConnectionId}`;
    if (this.activeAssetPublications.has(publicationKey)) return null;
    this.activeAssetPublications.add(publicationKey);
    // Use the same eligibility authority as every thread.read publication.
    // Ineligible providers must not even read/materialize attachment candidates,
    // much less upload them to OSS. This leaves the PC renderer untouched.
    try {
      const capabilities = await this.options.runtime.call('capabilities.get', {}, 5_000);
      if (!evaluateHostAssetBridgeEligibilityV1(capabilities).enabled || signal?.aborted) return null;
      const context: TerminalNetworkRouteContextV1 = {
        ...registration,
        e2eSequence: '1',
        rpcId: randomUUID(),
        deadlineAtMs: String(this.now() + 120_000),
      };
      const delays = trigger.kind === 'materialized'
        ? [0] as const
        : COMPLETED_TURN_ASSET_RETRY_DELAYS_MS;
      for (const delayMs of delays) {
        if (delayMs > 0) {
          await this.waitForAssetRetryOrMaterialization(publicationKey, delayMs, signal);
        }
        if (signal?.aborted) return null;
        const snapshot = await this.options.runtime.call('snapshot.get', {
          expectedRuntimeInstanceId: null,
          expectedAppServerInstanceId: null,
        }, 5_000);
        if (signal?.aborted) return null;
        const instances = runtimeInstancesFromSnapshot(snapshot);
        if (!instances) return null;
        const result = await this.options.runtime.call('thread.read', {
          expectedRuntimeInstanceId: instances.runtimeInstanceId,
          expectedAppServerInstanceId: instances.appServerInstanceId,
          threadId: trigger.threadId,
        }, 120_000);
        if (signal?.aborted) return null;
        const assets = await this.options.assetAgent.publishDesktopAssetsFromThreadResult({
          result,
          threadId: trigger.threadId,
          context,
          runtimeCapabilities: capabilities,
          signal,
        });
        if (assets.length > 0) {
          return { threadId: trigger.threadId, turnId: trigger.turnId, assets };
        }
      }
      return null;
    } finally {
      this.activeAssetPublications.delete(publicationKey);
      this.pendingAssetMaterializationSignals.delete(publicationKey);
      this.assetPublicationWakeups.delete(publicationKey);
    }
  }

  private async waitForAssetRetryOrMaterialization(
    publicationKey: string,
    delayMs: number,
    signal?: AbortSignal,
  ): Promise<void> {
    if (this.pendingAssetMaterializationSignals.delete(publicationKey)) return;
    let settled = false;
    let wake: (() => void) | null = null;
    const materialized = new Promise<void>(resolve => {
      wake = () => {
        if (settled) return;
        settled = true;
        this.pendingAssetMaterializationSignals.delete(publicationKey);
        resolve();
      };
      this.assetPublicationWakeups.set(publicationKey, wake);
    });
    try {
      await Promise.race([
        (this.options.sleep ?? abortableDelay)(delayMs, signal),
        materialized,
      ]);
    } finally {
      settled = true;
      if (this.assetPublicationWakeups.get(publicationKey) === wake) {
        this.assetPublicationWakeups.delete(publicationKey);
      }
    }
  }

  async dispatchTerminalRequest(
    rawRequest: unknown,
    responder: HostTransportResponderV1,
    context: TerminalNetworkRouteContextV1,
    generationFence?: TerminalDispatchFenceV1,
  ): Promise<void> {
    let request: MobileRequestEnvelopeV1 | undefined;
    let action = 'unknown';
    let responseDeliveryStarted = false;
    let inputValidation: TerminalInputValidationDiagnosticV1 | undefined;
    let visualGuard: (() => void) | undefined;
    let visualReadinessObserver: VisualReadinessAuditCollectorV1 | undefined;
    try {
      assertDispatchFence(generationFence);
      request = MobileRequestEnvelopeSchemaV1.parse(rawRequest);
      action = request.action;
      this.options.routeRegistry.validateAndAdvance(context, request);
      if ((action === 'host.get_status' || action === 'thread.read') && generationFence) {
        // Observation is optional and cannot change the normal request outcome.
        // Keep the original RouteState identity without allocating a lifetime.
        try {
          const routeCurrent = this.options.routeRegistry.captureAuditFence(context);
          visualReadinessObserver = new VisualReadinessAuditCollectorV1(action, context,
            () => routeCurrent() && isDispatchFenceCurrent(generationFence), this.now);
        } catch { /* no diagnostic is safer than changing an ordinary read */ }
      }
      const visualRoute = isVisualReviewAction(action) || isVisualDecisionAction(action)
        ? this.options.routeRegistry.captureCurrentRoute(context) : undefined;
      visualGuard = visualRoute ? () => {
        visualRoute.assertCurrent();
        assertDispatchFence(generationFence);
      } : undefined;
      assertDispatchFence(generationFence);
      if (!isTerminalNetworkActionV1(action)) {
        throw new TerminalRouteError('ACTION_NOT_ALLOWED');
      }
      if (context.authorizationProfile === 'read_only'
        && !TERMINAL_NETWORK_READ_ACTIONS_V1.has(action)) {
        throw new TerminalRouteError('CONTROL_FORBIDDEN');
      }
      await this.appendAudit('rpc_received', context, action);
      assertDispatchFence(generationFence);

      let rawPayload: unknown;
      try {
        rawPayload = isVisualDecisionAction(action) ? parseTeamVisualDecisionJSON(request.payload)
          : isVisualReviewAction(action) ? parseTeamVisualReviewJSON(request.payload) : JSON.parse(request.payload);
      } catch {
        inputValidation = inputValidationDiagnostic('json', request.payload);
        throw new TerminalRouteError('INVALID_INPUT');
      }
      const schema = getTerminalNetworkRequestSchemaV1(action);
      const parsed = schema.safeParse(rawPayload);
      const legacyThreadList = !parsed.success && action === 'thread.list'
        ? parseLegacyThreadListRequestV1(rawPayload)
        : null;
      if (!parsed.success && !legacyThreadList) {
        inputValidation = inputValidationDiagnostic('schema', rawPayload, parsed.error.issues);
        throw new TerminalRouteError('INVALID_INPUT');
      }
      const params = legacyThreadList ?? (parsed.success ? parsed.data : undefined);
      if (!params) throw new TerminalRouteError('INVALID_INPUT');
      const attachmentFlow = turnStartAttachmentFlowDiagnostic(
        action,
        params,
        'remote_validated',
      );
      if (attachmentFlow) {
        await this.appendAudit(
          'rpc_payload_validated',
          context,
          action,
          undefined,
          undefined,
          undefined,
          attachmentFlow,
        );
      }
      let idempotencyKey: string | undefined;
      if (isTerminalNetworkWriteActionV1(action)) {
        const commandId = (params as { commandId: string }).commandId;
        idempotencyKey = `${TERMINAL_NETWORK_WRITE_OPERATIONS_V1[action]}:${commandId}`;
        if (request.idempotencyKey !== idempotencyKey) {
          inputValidation = inputValidationDiagnostic('idempotency', rawPayload);
          throw new TerminalRouteError('INVALID_INPUT');
        }
      } else if (request.idempotencyKey !== undefined) {
        inputValidation = inputValidationDiagnostic('idempotency', rawPayload);
        throw new TerminalRouteError('INVALID_INPUT');
      }

      const remaining = Number(BigInt(context.deadlineAtMs) - BigInt(this.now()));
      if (remaining <= 0) throw new TerminalRouteError('SOURCE_TIMEOUT');
      const effectiveTimeout = Math.min(remaining, ACTION_TIMEOUT_MS[action]);
      assertDispatchFence(generationFence);
      const result = isVisualDecisionAction(action) && visualRoute
        ? await this.invokeVisualDecision(action, params, context, visualRoute, effectiveTimeout, generationFence)
        : isVisualReviewAction(action) && visualRoute
        ? await this.invokeVisualReview(action, params, context, visualRoute, effectiveTimeout, generationFence)
        : await this.withDeadline(
        this.router.route(action, params, {
          requestId: request.id,
          idempotencyKey,
          timeoutMs: effectiveTimeout,
          generationFence,
          terminalRouteContext: context,
          visualReadinessObserver,
        }),
        effectiveTimeout,
        Boolean(idempotencyKey),
        generationFence?.signal,
      );
      assertDispatchFence(generationFence);
      visualGuard?.();
      await this.appendAudit('rpc_completed', context, action, undefined, undefined, undefined, undefined,
        visualReadinessObserver?.finish());
      assertDispatchFence(generationFence);
      visualGuard?.();
      const response = this.response(request.id, context, 'response', result);
      responseDeliveryStarted = true;
      await responder.respond(response);
    } catch (error) {
      // Once the success response enters the responder, an encode/write error
      // is a transport outcome. The responder owns route revocation; attempting
      // a second error response would consume another sequence on a dead route.
      if (responseDeliveryStarted) throw error;
      if (!isDispatchFenceCurrent(generationFence)) {
        throw new TerminalRouteError(
          'HOST_GENERATION_REVOKED',
          isTerminalNetworkActionV1(action)
            && isTerminalNetworkWriteActionV1(action)
            ? 'unknown'
            : 'not_dispatched',
        );
      }
      const shape = safeError(error);
      if (isVisualDecisionAction(action) && shape.dispatchOutcome === 'unknown') {
        // Reconciliation is a distinct read action; even the same command
        // must not be advertised as a repeat of the decision write.
        shape.retry = 'none';
      }
      // appendAudit closes every route before surfacing this error, so no
      // authenticated response channel remains. Preserve the useful fail-closed
      // diagnostic instead of masking it with ROUTE_NOT_ACTIVE.
      if (shape.code === 'REMOTE_CONTROL_AUDIT_UNAVAILABLE') throw error;
      await this.appendAudit(
        shape.dispatchOutcome === 'unknown' ? 'rpc_unknown' : 'rpc_rejected',
        context,
        action,
        shape.code,
        shape.dispatchOutcome,
        inputValidation,
      ).catch(() => undefined);
      if (!request) throw error;
      // The error audit can yield too. Never consume a sequence or report an
      // old RPC on a same-ID route established while that audit was pending.
      visualGuard?.();
      await responder.respond(this.response(request.id, context, 'error', shape));
    }
  }

  getRouter(): ProtocolRouter {
    return this.router;
  }

  private async invokeVisualDecision(
    action: TeamVisualDecisionDispatchAction,
    params: Record<string, unknown>,
    context: TerminalNetworkRouteContextV1,
    route: ReturnType<TerminalRouteRegistry['captureCurrentRoute']>,
    timeoutMs: number,
    fence?: TerminalDispatchFenceV1,
  ): Promise<unknown> {
    const service = this.options.teamVisualDecision;
    if (!service) throw new TerminalRouteError('CAPABILITY_UNAVAILABLE');
    const write = action === 'team.visual_review.decide' || action === 'team.visual_review.revoke';
    const controller = new AbortController();
    const abort = () => controller.abort();
    const signals = [route.signal, ...(fence ? [fence.signal] : [])];
    for (const signal of signals) {
      signal.addEventListener('abort', abort, { once: true });
      if (signal.aborted) abort();
    }
    const deadline = this.now() + timeoutMs;
    const assertLifetime = () => { route.assertCurrent(); assertDispatchFence(fence); };
    const assertCurrent = () => {
      assertLifetime();
      if (controller.signal.aborted || this.now() >= deadline) throw new TerminalRouteError('SOURCE_TIMEOUT');
    };
    const timer = setTimeout(abort, timeoutMs); timer.unref?.();
    try {
      assertCurrent();
      const result = await this.withDeadline(service.dispatch({ action,
        params: Object.freeze(params), context: Object.freeze({ ...context }), route,
        signal: controller.signal, assertCurrent, assertLifetime,
        assertHostCurrent: () => assertDispatchFence(fence),
      }), timeoutMs, write, controller.signal);
      assertCurrent();
      return action === TEAM_VISUAL_DECISION_DIRECTORY_ACTION
        ? TeamVisualDecisionDirectoryResponseSchema.parse(result) : TeamVisualDecisionResponseSchemas[action].parse(result);
    } catch (error) {
      assertLifetime();
      if (controller.signal.aborted) {
        throw new TerminalRouteError(write ? 'IDEMPOTENCY_RESULT_UNKNOWN' : 'SOURCE_TIMEOUT', write ? 'unknown' : 'not_dispatched');
      }
      throw error;
    } finally {
      clearTimeout(timer);
      for (const signal of signals) signal.removeEventListener('abort', abort);
    }
  }

  private async invokeVisualReview(
    action: TeamVisualReviewAction,
    params: Record<string, unknown>,
    context: TerminalNetworkRouteContextV1,
    route: ReturnType<TerminalRouteRegistry['captureCurrentRoute']>,
    timeoutMs: number,
    fence?: TerminalDispatchFenceV1,
  ): Promise<unknown> {
    const service = this.options.teamVisualReview;
    if (!service) throw new TerminalRouteError('CAPABILITY_UNAVAILABLE');
    const metadataReviewReady = this.visualMetadataRuntimeReady;
    const metadataRuntimeEpoch = this.visualMetadataRuntimeEpoch;
    const controller = new AbortController();
    const abort = () => controller.abort();
    const signals = [route.signal, ...(fence ? [fence.signal] : [])];
    for (const signal of signals) {
      signal.addEventListener('abort', abort, { once: true });
      if (signal.aborted) abort();
    }
    const deadline = this.now() + timeoutMs;
    const assertLifetime = () => {
      route.assertCurrent(); assertDispatchFence(fence);
      if (metadataReviewReady && (!this.visualMetadataRuntimeReady || metadataRuntimeEpoch !== this.visualMetadataRuntimeEpoch)) {
        throw new TerminalRouteError('CAPABILITY_UNAVAILABLE');
      }
    };
    const assertCurrent = () => {
      assertLifetime();
      if (controller.signal.aborted || this.now() >= deadline) throw new TerminalRouteError('SOURCE_TIMEOUT');
    };
    const timer = setTimeout(abort, timeoutMs); timer.unref?.();
    try {
      assertCurrent();
      const result = await this.withDeadline(service.dispatch({ action,
        params: Object.freeze(params), context: Object.freeze({ ...context }),
        route, signal: controller.signal, metadataReviewReady, assertCurrent, assertLifetime,
        assertHostCurrent: () => assertDispatchFence(fence),
      }), timeoutMs, action === 'team.visual_review.open' || action === 'team.visual_review.displayed', controller.signal);
      assertCurrent();
      return TeamVisualReviewResponseSchemas[action].parse(result);
    } catch (error) {
      // withDeadline's old signal label belongs to the general Host fence.
      // For this dedicated branch distinguish route loss from this RPC's TTL.
      assertLifetime();
      if (controller.signal.aborted) {
        const write = action === 'team.visual_review.open' || action === 'team.visual_review.displayed';
        throw new TerminalRouteError(write ? 'IDEMPOTENCY_RESULT_UNKNOWN' : 'SOURCE_TIMEOUT', write ? 'unknown' : 'not_dispatched');
      }
      throw error;
    } finally {
      abort(); clearTimeout(timer);
      for (const signal of signals) signal.removeEventListener('abort', abort);
    }
  }

  private async recoverUnknownWrite(
    action: string,
    params: unknown,
  ): Promise<ProtocolRouterUnknownRecoveryV1> {
    if (
      (action === 'turn.queue.add' || action === 'turn.queue.cancel')
      && isRecord(params)
      && typeof params.commandId === 'string'
    ) {
      const receipt = this.turnQueue.findReceipt(params.commandId, action);
      if (receipt) {
        return {
          status: 'succeeded',
          response: action === 'turn.queue.add'
            ? {
                commandId: receipt.commandId,
                item: {
                  queueId: receipt.queueId,
                  threadId: receipt.threadId,
                  status: 'accepted',
                },
              }
            : {
                commandId: receipt.commandId,
                queueId: receipt.queueId,
                cancelled: receipt.cancelled,
              },
        };
      }
    }
    const hostClientInstanceId = this.options.hostClientInstanceId;
    if (
      !hostClientInstanceId
      || !isTerminalNetworkActionV1(action)
      || !isTerminalNetworkWriteActionV1(action)
      || !isRecord(params)
      || typeof params.commandId !== 'string'
      || !UUID.test(params.commandId)
    ) {
      return { status: 'unknown' };
    }
    const receipt = await this.options.runtime.queryCommandResult({
      clientInstanceId: hostClientInstanceId,
      commandId: params.commandId,
    });
    return parseRecoveredCommandResult(
      receipt,
      params.commandId,
      action,
    );
  }

  private async invokeRuntime(
    action: string,
    params: any,
    timeoutMs: number,
    generationFence?: TerminalDispatchFenceV1,
    terminalRouteContext?: TerminalNetworkRouteContextV1,
    visualReadinessObserver?: VisualReadinessAuditCollectorV1,
  ): Promise<unknown> {
    assertDispatchFence(generationFence);
    if (action === 'host.get_status') {
      const [capabilities, snapshot] = await Promise.all([
        this.options.runtime.call('capabilities.get', {}, timeoutMs),
        this.options.runtime.call('snapshot.get', {
          expectedRuntimeInstanceId: null,
          expectedAppServerInstanceId: null,
        }, timeoutMs),
      ]);
      assertDispatchFence(generationFence);
      const runtimeCapabilities = isRecord(capabilities)
        ? {
          ...capabilities,
          terminalModelSelectionV1: capabilities.modelList === true,
        }
        : capabilities;
      if (isRecord(runtimeCapabilities)) {
        // Public capabilities are composed from installed consumers and the
        // current private runtime contract, never copied from upstream claims.
        delete runtimeCapabilities.teamVisualDecisionsV1;
        delete runtimeCapabilities.teamVisualDecisionDirectoryV1;
        delete runtimeCapabilities.teamVisualReviewV1;
        this.visualRuntimeReady = Boolean(this.options.teamVisualReview && runtimeCapabilities.teamVisualSourceIpcV1 === true
          && runtimeCapabilities.teamVisualMobileDisplayIpcV1 === true);
        const metadataReady = this.visualRuntimeReady && runtimeCapabilities.teamVisualMetadataReviewIpcV1 === true;
        if (this.visualMetadataRuntimeReady && !metadataReady) this.visualMetadataRuntimeEpoch++;
        this.visualMetadataRuntimeReady = metadataReady;
        delete runtimeCapabilities.teamVisualMetadataReviewIpcV1;
        if (this.visualRuntimeReady) runtimeCapabilities.teamVisualReviewV1 = true;
        this.visualDecisionRuntimeReady = Boolean(this.visualRuntimeReady && this.options.teamVisualDecision
          && runtimeCapabilities.teamVisualMobileDecisionIpcV1 === true);
        if (this.visualDecisionRuntimeReady) runtimeCapabilities.teamVisualDecisionsV1 = true;
        this.visualDecisionDirectoryRuntimeReady = Boolean(this.options.teamVisualDecision && runtimeCapabilities.teamVisualMobileDecisionDirectoryIpcV1 === true);
        if (this.visualDecisionDirectoryRuntimeReady) {
          runtimeCapabilities.teamVisualDecisionDirectoryV1 = true;
        }
      } else {
        this.visualRuntimeReady = false;
        if (this.visualMetadataRuntimeReady) this.visualMetadataRuntimeEpoch++;
        this.visualMetadataRuntimeReady = false;
        this.visualDecisionRuntimeReady = false;
        this.visualDecisionDirectoryRuntimeReady = false;
      }
      visualReadinessObserver?.status(capabilities, snapshot, runtimeCapabilities);
      return {
        capabilities: runtimeCapabilities,
        hostCapabilities: MANAGED_HOST_CAPABILITIES_V1,
        snapshot,
      };
    }
    if (action === 'turn.list_active') {
      return this.options.runtime.call('snapshot.get', params, timeoutMs);
    }
    if (action === 'state.resync') {
      const resyncPayloadLimit = Math.min(
        params.maxPlaintextBytes ?? 524_288,
        DEFAULT_RESYNC_MAX_PAYLOAD_BYTES,
      );
      let result = this.options.eventStore.resync(
        params.afterDesktopEventCursor,
        resyncPayloadLimit,
      );
      if (result.mode === 'snapshot') {
        assertDispatchFence(generationFence);
        const snapshot = await this.options.runtime.call('snapshot.get', {
          expectedRuntimeInstanceId: null,
          expectedAppServerInstanceId: null,
        }, timeoutMs);
        assertDispatchFence(generationFence);
        this.options.eventStore.setSnapshot(snapshot);
        result = this.options.eventStore.resync(
          params.afterDesktopEventCursor,
          resyncPayloadLimit,
        );
      }
      return result;
    }
    if (action === 'project.list') {
      const capabilities = await this.options.runtime.call('capabilities.get', {}, timeoutMs);
      assertDispatchFence(generationFence);
      if (isRecord(capabilities) && capabilities.projectThreadCreationV1 === true) {
        return this.options.runtime.call('project.list', params, timeoutMs);
      }
      if (!this.options.projectCatalog) return { projects: [], syncedAt: Date.now(), revision: 0 };
      return this.options.projectCatalog.list();
    }
    if (action === 'project.delete') {
      if (!this.options.projectCatalog) throw new TerminalRouteError('PROJECT_CATALOG_UNAVAILABLE');
      const expectedRevision = typeof params?.expectedRevision === 'string'
        ? Number(params.expectedRevision)
        : params?.expectedRevision;
      if (typeof params?.projectId !== 'string' || !Number.isInteger(expectedRevision) || expectedRevision <= 0) {
        throw new TerminalRouteError('INVALID_INPUT');
      }
      return this.options.projectCatalog.delete({ projectId: params.projectId, expectedRevision });
    }
    if (
      action === 'thread.list'
      && params?.[LEGACY_THREAD_LIST_REQUEST_V1] === true
    ) {
      const snapshot = await this.options.runtime.call('snapshot.get', {
        expectedRuntimeInstanceId: null,
        expectedAppServerInstanceId: null,
      }, Math.min(timeoutMs, 5_000));
      assertDispatchFence(generationFence);
      if (
        !isRecord(snapshot)
        || typeof snapshot.runtimeInstanceId !== 'string'
        || !UUID.test(snapshot.runtimeInstanceId)
        || typeof snapshot.appServerInstanceId !== 'string'
        || !UUID.test(snapshot.appServerInstanceId)
      ) throw new TerminalRouteError('RUNTIME_NOT_READY');
      const result = await this.options.runtime.call('thread.list', {
        expectedRuntimeInstanceId: snapshot.runtimeInstanceId,
        expectedAppServerInstanceId: snapshot.appServerInstanceId,
        archived: params.archived,
        cursor: null,
        limit: params.limit,
      }, timeoutMs);
      assertThreadListPageBound(result, params.limit);
      return result;
    }
    if (action === 'thread.read' && params.continuationToken) {
      if (params.incrementalAnchor) throw new TerminalRouteError('INVALID_INPUT');
      if (!terminalRouteContext) throw new TerminalRouteError('ROUTE_NOT_ACTIVE');
      const prepared = this.threadReadPager.prepareContinuation({
        continuationToken: params.continuationToken,
        threadId: params.threadId,
        context: terminalRouteContext,
        currentStreamCursor: this.options.eventStore.currentCursor(),
        expectedRuntimeInstanceId: params.expectedRuntimeInstanceId,
        expectedAppServerInstanceId: params.expectedAppServerInstanceId,
      });
      if (!this.options.eventStore.validateReplayBarrier(prepared.barrier)) {
        throw new ThreadReadPagerError('THREAD_READ_CONTINUATION_STALE');
      }
      assertDispatchFence(generationFence);
      if (prepared.cachedResponse) return this.publicVisualThreadPageHint(prepared.cachedResponse);
      const continuationResult = await this.options.runtime.call('thread.read', {
        expectedRuntimeInstanceId: params.expectedRuntimeInstanceId,
        expectedAppServerInstanceId: params.expectedAppServerInstanceId,
        threadId: params.threadId,
      }, timeoutMs);
      assertDispatchFence(generationFence);
      visualReadinessObserver?.thread(params, continuationResult);
      if (!this.options.eventStore.validateReplayBarrier(prepared.barrier)) {
        throw new ThreadReadPagerError('THREAD_READ_CONTINUATION_STALE');
      }
      return this.publicVisualThreadPageHint(this.threadReadPager.continue({
        prepared,
        result: continuationResult,
        maxPlaintextBytes: params.maxPlaintextBytes ?? 524_288,
      }));
    }
    if (action === 'turn.queue.list') {
      await this.assertCurrentDesktopInstances(params, timeoutMs, generationFence);
      this.kickTurnQueue();
      return { data: this.turnQueue.list(params.threadId).map(publicQueueItem) };
    }
    if (action === 'turn.queue.add') {
      await this.assertCurrentDesktopInstances(params, timeoutMs, generationFence);
      const item = await this.turnQueue.add({
        enqueueCommandId: params.commandId,
        threadId: params.threadId,
        message: params.message,
        developerInstructions: params.developerInstructions,
        mobileProjectRoute: params.mobileProjectRoute,
        collaborationMode: params.collaborationMode,
      });
      this.kickTurnQueue();
      return { commandId: params.commandId, item: publicQueueItem(item) };
    }
    if (action === 'turn.queue.cancel') {
      await this.assertCurrentDesktopInstances(params, timeoutMs, generationFence);
      const cancelled = await this.turnQueue.cancel(params.commandId, params.queueId);
      return { commandId: params.commandId, queueId: params.queueId, cancelled };
    }

    if (action === 'terminal.model.get') {
      const capabilities = await this.options.runtime.call('capabilities.get', {}, timeoutMs);
      assertDispatchFence(generationFence);
      if (isRecord(capabilities) && capabilities.newConversationModelSelectionV1 === true) {
        return this.options.runtime.call('terminal.model.get', params, timeoutMs);
      }
      const base = await this.options.runtime.call('terminal.model.get', params, timeoutMs);
      if (!isRecord(base)) throw new TerminalRouteError('INVALID_INPUT');
      if (!this.terminalModelPreference) return base;
      return {
        ...base,
        selectedModel: this.terminalModelPreference.model,
        revision: String(this.terminalModelPreference.revision),
        ...(this.terminalModelPreference.reasoningEffort
          ? { reasoningEffort: this.terminalModelPreference.reasoningEffort }
          : {}),
      };
    }
    if (action === 'terminal.model.set') {
      const capabilities = await this.options.runtime.call('capabilities.get', {}, timeoutMs);
      assertDispatchFence(generationFence);
      if (isRecord(capabilities) && capabilities.newConversationModelSelectionV1 === true) {
        return this.options.runtime.call('terminal.model.set', params, timeoutMs);
      }
      const base = await this.options.runtime.call('terminal.model.get', {
        expectedRuntimeInstanceId: params.expectedRuntimeInstanceId,
        expectedAppServerInstanceId: params.expectedAppServerInstanceId,
      }, timeoutMs);
      if (!isRecord(base) || !Array.isArray(base.models)) throw new TerminalRouteError('INVALID_INPUT');
      const model = typeof params?.model === 'string' ? params.model.trim() : '';
      const expectedRevision = Number(params?.expectedRevision);
      const currentRevision = this.terminalModelPreference?.revision
        ?? Number(base.revision);
      if (!model || !base.models.includes(model)
        || !Number.isSafeInteger(expectedRevision)
        || expectedRevision < 1
        || expectedRevision !== currentRevision) {
        throw new TerminalRouteError('INVALID_INPUT');
      }
      const effort = params?.reasoningEffort;
      if (effort !== undefined && !['low', 'medium', 'high', 'xhigh'].includes(effort)) {
        throw new TerminalRouteError('INVALID_INPUT');
      }
      this.terminalModelPreference = {
        model,
        revision: expectedRevision + 1,
        ...(effort ? { reasoningEffort: effort } : {}),
      };
      await this.saveTerminalModelPreference();
      return {
        ...base,
        selectedModel: model,
        revision: String(this.terminalModelPreference.revision),
        ...(effort ? { reasoningEffort: effort } : {}),
      };
    }

    const method = RUNTIME_METHOD[action];
    if (!method) throw new TerminalRouteError('ACTION_NOT_ALLOWED');
    let runtimeParams = params;
    if (action === 'thread.start') {
      runtimeParams = {
        ...params,
        execution: {
          cwd: this.options.execution.cwd,
          approvalPolicy: this.options.execution.approvalPolicy,
          sandbox: this.options.execution.sandbox,
        },
      };
    } else if (action === 'turn.start') {
      const capabilities = this.terminalModelPreference
        ? await this.options.runtime.call('capabilities.get', {}, timeoutMs)
        : null;
      assertDispatchFence(generationFence);
      const scopedModels = isRecord(capabilities) && capabilities.newConversationModelSelectionV1 === true;
      const { remoteAssets = [], mobileProjectRoute: _mobileProjectRoute, projectId: _projectId, ...runtimeTurnParams } = params;
      let attachments: unknown[] = [];
      if (remoteAssets.length > 0) {
        if (!this.options.assetAgent || !terminalRouteContext) {
          throw new TerminalRouteError('ASSET_BRIDGE_DISABLED');
        }
        const capabilities = await this.options.runtime.call(
          'capabilities.get',
          {},
          Math.min(timeoutMs, 5_000),
        );
        assertDispatchFence(generationFence);
        attachments = await this.options.assetAgent.materializeAll({
          assets: remoteAssets,
          threadId: params.threadId,
          context: terminalRouteContext,
          runtimeCapabilities: capabilities,
          signal: generationFence?.signal,
        });
        const materializedFlow = turnStartAttachmentFlowDiagnostic(
          action,
          params,
          'local_materialized',
        );
        if (materializedFlow) {
          await this.appendAudit(
            'rpc_attachments_materialized',
            terminalRouteContext,
            action,
            undefined,
            undefined,
            undefined,
            materializedFlow,
          );
        }
      }
      runtimeParams = {
        ...runtimeTurnParams,
        attachments,
        approvalPolicy: this.options.execution.approvalPolicy,
        sandbox: this.options.execution.sandbox,
        ...(!scopedModels && this.terminalModelPreference
          ? {
            model: this.terminalModelPreference.model,
            ...(this.terminalModelPreference.reasoningEffort
              ? { reasoningEffort: this.terminalModelPreference.reasoningEffort }
              : {}),
          }
          : {}),
      };
    } else if (action === 'thread.read') {
      const {
        continuationToken: _token,
        maxPlaintextBytes: _max,
        incrementalAnchor: _incrementalAnchor,
        ...typed
      } = params;
      runtimeParams = typed;
    }
    const threadReadBarrier = action === 'thread.read' && params.incrementalAnchor
      ? this.options.eventStore.currentCursor()
      : null;
    if (
      action === 'thread.read'
      && params.incrementalAnchor
      && (
        !threadReadBarrier
        || !this.options.eventStore.validateReplayBarrier(threadReadBarrier)
      )
    ) throw new ThreadReadPagerError('THREAD_READ_PAGINATION_UNAVAILABLE');
    assertDispatchFence(generationFence);
    const result = await this.options.runtime.call(method, runtimeParams, timeoutMs);
    if (action === 'thread.read') visualReadinessObserver?.thread(params, result);
    if (action === 'thread.list') assertThreadListPageBound(result, params.limit);
    const beforeOnlyRead = action === 'thread.read'
      && params.incrementalAnchor?.mode === 'before';
    if (
      action === 'thread.read'
      && !beforeOnlyRead
      && this.options.assetAgent
      && terminalRouteContext
    ) {
      const capabilities = await this.options.runtime.call(
        'capabilities.get',
        {},
        Math.min(timeoutMs, 5_000),
      );
      const assets = await this.options.assetAgent.publishDesktopAssetsFromThreadResult({
        result,
        threadId: params.threadId,
        context: terminalRouteContext,
        runtimeCapabilities: capabilities,
        signal: generationFence?.signal,
      });
      if (result && typeof result === 'object' && !Array.isArray(result)) {
        const sanitizedResult = {
          ...sanitizeThreadReadResult(result, false) as Record<string, unknown>,
          assets,
        };
        return this.pageThreadReadResult(
          sanitizedResult,
          params,
          terminalRouteContext,
          threadReadBarrier,
        );
      }
      return this.pageThreadReadResult(result, params, terminalRouteContext, threadReadBarrier);
    }
    if (action === 'thread.read') {
      return this.pageThreadReadResult(
        sanitizeThreadReadResult(result, beforeOnlyRead),
        params,
        terminalRouteContext,
        threadReadBarrier,
      );
    }
    return result;
  }

  private pageThreadReadResult(
    result: unknown,
    params: {
      threadId: string;
      expectedRuntimeInstanceId: string;
      expectedAppServerInstanceId: string;
      continuationToken?: string | null;
      maxPlaintextBytes?: number;
      incrementalAnchor?: {
        mode: 'latest' | 'before' | 'after';
        messageId?: string;
        createdAt?: string | null;
      } | null;
    },
    context?: TerminalNetworkRouteContextV1,
    snapshotBarrierCursor?: { streamId: string; seq: string } | null,
  ): unknown {
    result = this.publicVisualThreadHint(result);
    const paged = params.incrementalAnchor !== undefined;
    if (!paged) return result;
    if (!context) throw new TerminalRouteError('ROUTE_NOT_ACTIVE');
    if (!params.incrementalAnchor) throw new TerminalRouteError('INVALID_INPUT');
    if (
      !snapshotBarrierCursor
      || !this.options.eventStore.validateReplayBarrier(snapshotBarrierCursor)
    ) throw new ThreadReadPagerError('THREAD_READ_PAGINATION_UNAVAILABLE');
    return this.threadReadPager.start({
      result,
      threadId: params.threadId,
      incrementalAnchor: params.incrementalAnchor as ThreadReadIncrementalAnchorV1,
      maxPlaintextBytes: params.maxPlaintextBytes ?? 524_288,
      context,
      snapshotBarrierCursor,
      expectedRuntimeInstanceId: params.expectedRuntimeInstanceId,
      expectedAppServerInstanceId: params.expectedAppServerInstanceId,
    });
  }

  private publicVisualThreadPageHint(page: NetworkPageResponseV1<Record<string, unknown>>): NetworkPageResponseV1<Record<string, unknown>> {
    // The pager retains the original thread snapshot, including hints. Apply
    // current capability filtering to its fixed value wrapper on every read,
    // including cached continuations, without changing pagination metadata.
    const value = this.publicVisualThreadHint(page.value) as Record<string, unknown>;
    return value === page.value ? page : { ...page, value };
  }

  private publicVisualThreadHint(value: unknown): unknown {
    if (!isRecord(value) || !isRecord(value.thread)) return value;
    const removeReview = Object.hasOwn(value.thread, 'teamVisualReview')
      && !(this.visualRuntimeReady && TeamVisualReviewAvailabilitySchema.safeParse(value.thread.teamVisualReview).success);
    const removeDecisions = Object.hasOwn(value.thread, 'teamVisualDecisions')
      && !((this.visualDecisionRuntimeReady || this.visualDecisionDirectoryRuntimeReady)
        && TeamVisualDecisionAvailabilitySchema.safeParse(value.thread.teamVisualDecisions).success);
    if (!removeReview && !removeDecisions) return value;
    const thread = { ...value.thread };
    if (removeReview) delete thread.teamVisualReview;
    if (removeDecisions) delete thread.teamVisualDecisions;
    return { ...value, thread };
  }

  private async assertCurrentDesktopInstances(
    params: { expectedRuntimeInstanceId: string; expectedAppServerInstanceId: string },
    timeoutMs: number,
    generationFence?: TerminalDispatchFenceV1,
  ): Promise<void> {
    await this.options.runtime.call('snapshot.get', {
      expectedRuntimeInstanceId: params.expectedRuntimeInstanceId,
      expectedAppServerInstanceId: params.expectedAppServerInstanceId,
    }, Math.min(timeoutMs, 5_000));
    assertDispatchFence(generationFence);
  }

  private kickTurnQueue(): void {
    if (!this.hostReadyForQueueDispatch) return;
    this.queueProcessRequested = true;
    if (this.queueProcessRunning) return;
    this.queueProcessRunning = true;
    const dispatchEpoch = this.queueDispatchEpoch;
    void (async () => {
      try {
        while (
          this.queueProcessRequested
          && this.isQueueDispatchEpochCurrent(dispatchEpoch)
        ) {
          this.queueProcessRequested = false;
          await this.processTurnQueue(dispatchEpoch);
        }
      } finally {
        this.queueProcessRunning = false;
        if (this.queueProcessRequested) this.kickTurnQueue();
      }
    })().catch(() => undefined);
  }

  private isQueueDispatchEpochCurrent(dispatchEpoch: number): boolean {
    return this.hostReadyForQueueDispatch
      && this.queueDispatchEpoch === dispatchEpoch;
  }

  private async restoreRevokedQueueItem(queueId: string): Promise<void> {
    await this.turnQueue.markPending(queueId, 'HOST_GENERATION_REVOKED');
    this.kickTurnQueue();
  }

  private async processTurnQueue(dispatchEpoch: number): Promise<void> {
    for (const candidate of this.turnQueue.pendingHeads()) {
      if (!this.isQueueDispatchEpochCurrent(dispatchEpoch)) return;
      let snapshot: unknown;
      try {
        snapshot = await this.options.runtime.call('snapshot.get', {
          expectedRuntimeInstanceId: null,
          expectedAppServerInstanceId: null,
        }, 5_000);
      } catch {
        return;
      }
      if (!this.isQueueDispatchEpochCurrent(dispatchEpoch)) return;
      if (snapshotHasActiveThread(snapshot, candidate.threadId)) continue;
      const instances = runtimeInstancesFromSnapshot(snapshot);
      if (!instances) return;
      const item = await this.turnQueue.markDispatching(candidate.queueId);
      if (!item) continue;
      if (!this.isQueueDispatchEpochCurrent(dispatchEpoch)) {
        await this.restoreRevokedQueueItem(item.queueId);
        return;
      }
      try {
        await this.options.runtime.call('thread.read', {
          expectedRuntimeInstanceId: instances.runtimeInstanceId,
          expectedAppServerInstanceId: instances.appServerInstanceId,
          threadId: item.threadId,
        }, 10_000);
        if (!this.isQueueDispatchEpochCurrent(dispatchEpoch)) {
          await this.restoreRevokedQueueItem(item.queueId);
          return;
        }
        await this.options.runtime.call('turn.start', {
          expectedRuntimeInstanceId: instances.runtimeInstanceId,
          expectedAppServerInstanceId: instances.appServerInstanceId,
          commandId: item.runtimeCommandId,
          threadId: item.threadId,
          message: item.message,
          developerInstructions: item.developerInstructions,
          attachments: [],
          collaborationMode: item.collaborationMode,
          approvalPolicy: this.options.execution.approvalPolicy,
          sandbox: this.options.execution.sandbox,
        }, 120_000);
        await this.turnQueue.complete(item.queueId);
      } catch (error) {
        const code = typeof (error as { code?: unknown })?.code === 'string'
          ? (error as { code: string }).code
          : 'QUEUE_DISPATCH_UNAVAILABLE';
        if (code === 'THREAD_NOT_FOUND' || code === 'TASK_NOT_FOUND') {
          await this.turnQueue.markFailed(item.queueId, code);
        } else {
          await this.turnQueue.markPending(item.queueId, code);
        }
      }
    }
  }

  private response(
    ref: string,
    context: TerminalNetworkRouteContextV1,
    type: 'response' | 'error',
    value: unknown,
  ): MobileResponseEnvelopeV1 {
    const payload = JSON.stringify(value);
    if (Buffer.byteLength(payload, 'utf8') > MAX_INNER_ENVELOPE_BYTES) {
      throw new TerminalRouteError('RESPONSE_TOO_LARGE');
    }
    const envelope: MobileResponseEnvelopeV1 = {
      v: 1,
      type,
      id: randomUUID(),
      ref,
      payload,
      seq: Number.MAX_SAFE_INTEGER,
      ts: this.now(),
    };
    if (Buffer.byteLength(JSON.stringify(envelope), 'utf8') > MAX_INNER_ENVELOPE_BYTES) {
      throw new TerminalRouteError('RESPONSE_TOO_LARGE');
    }
    MobileNetworkEnvelopeSchemaV1.parse(envelope);
    envelope.seq = this.options.routeRegistry.nextDesktopEnvelopeSequence(
      context.routeSessionId,
      context.routeConnectionId,
    );
    return envelope;
  }

  private async appendAudit(
    event: TerminalControlAuditRecordV1['event'],
    context: TerminalNetworkRouteContextV1,
    action: string,
    code?: string,
    dispatchOutcome?: string,
    inputValidation?: TerminalInputValidationDiagnosticV1,
    attachmentFlow?: TerminalAttachmentFlowDiagnosticV1,
    visualReadiness?: VisualReadinessAuditV1,
  ): Promise<void> {
    try {
      await this.options.audit.append({
        event,
        atMs: this.now(),
        terminalId: context.terminalId,
        routeSessionId: context.routeSessionId,
        routeConnectionId: context.routeConnectionId,
        rpcId: context.rpcId,
        action,
        ...(code ? { code } : {}),
        ...(dispatchOutcome ? { dispatchOutcome } : {}),
        ...(inputValidation ? { inputValidation } : {}),
        ...(attachmentFlow ? { attachmentFlow } : {}),
        ...(visualReadiness ? { visualReadiness } : {}),
      });
    } catch {
      this.options.routeRegistry.close({
        scope: 'all',
        routeSessionId: null,
        routeConnectionId: null,
        reasonCode: 'audit_unavailable',
      });
      throw new TerminalRouteError('REMOTE_CONTROL_AUDIT_UNAVAILABLE');
    }
  }

  private async withDeadline<T>(
    promise: Promise<T>,
    timeoutMs: number,
    isWrite: boolean,
    signal?: AbortSignal,
  ): Promise<T> {
    let timer: NodeJS.Timeout | undefined;
    let onAbort: (() => void) | undefined;
    try {
      return await Promise.race([
        promise,
        new Promise<T>((_resolve, reject) => {
          timer = setTimeout(() => {
            reject(new TerminalRouteError(
              isWrite ? 'IDEMPOTENCY_RESULT_UNKNOWN' : 'SOURCE_TIMEOUT',
              isWrite ? 'unknown' : 'not_dispatched',
            ));
          }, timeoutMs);
          timer.unref?.();
        }),
        ...(signal ? [new Promise<T>((_resolve, reject) => {
          onAbort = () => reject(new TerminalRouteError(
            'HOST_GENERATION_REVOKED',
            isWrite ? 'unknown' : 'not_dispatched',
          ));
          if (signal.aborted) {
            onAbort();
            return;
          }
          signal.addEventListener('abort', onAbort, { once: true });
        })] : []),
      ]);
    } finally {
      if (timer) clearTimeout(timer);
      if (signal && onAbort) {
        signal.removeEventListener('abort', onAbort);
      }
    }
  }
}

function isVisualReviewAction(action: string): action is TeamVisualReviewAction {
  return (TEAM_VISUAL_REVIEW_ACTIONS as readonly string[]).includes(action);
}
function isVisualDecisionAction(action: string): action is TeamVisualDecisionDispatchAction {
  return action === TEAM_VISUAL_DECISION_DIRECTORY_ACTION || (TEAM_VISUAL_DECISION_ACTIONS as readonly string[]).includes(action);
}

function isDispatchFenceCurrent(
  fence?: TerminalDispatchFenceV1,
): boolean {
  return !fence || (!fence.signal.aborted && fence.isCurrent());
}

function assertDispatchFence(
  fence?: TerminalDispatchFenceV1,
): void {
  if (!isDispatchFenceCurrent(fence)) {
    throw new TerminalRouteError('HOST_GENERATION_REVOKED');
  }
}

function parseRecoveredCommandResult(
  value: unknown,
  commandId: string,
  expectedOperation: string,
): ProtocolRouterUnknownRecoveryV1 {
  if (
    !isRecord(value)
    || Object.keys(value).sort().join(',') !== [
      'commandId',
      'status',
      'operation',
      'startedAt',
      'completedAt',
      'expiresAt',
      'result',
      'error',
    ].sort().join(',')
    || value.commandId !== commandId
    || !['not_found', 'in_flight', 'succeeded', 'failed']
      .includes(String(value.status))
  ) {
    return { status: 'unknown' };
  }
  if (value.status === 'not_found') {
    return value.operation === null
      && value.startedAt === null
      && value.completedAt === null
      && value.expiresAt === null
      && value.result === null
      && value.error === null
      ? { status: 'unknown' }
      : { status: 'unknown' };
  }
  if (
    value.operation !== expectedOperation
    || !isIso8601(value.startedAt)
  ) {
    return { status: 'unknown' };
  }
  if (value.status === 'in_flight') {
    return value.completedAt === null
      && value.expiresAt === null
      && value.result === null
      && value.error === null
      ? { status: 'unknown' }
      : { status: 'unknown' };
  }
  if (
    !isIso8601(value.completedAt)
    || !isIso8601(value.expiresAt)
  ) {
    return { status: 'unknown' };
  }
  if (
    value.status === 'succeeded'
    && value.result !== null
    && value.error === null
  ) {
    return { status: 'succeeded', response: value.result };
  }
  if (
    value.status === 'failed'
    && value.result === null
    && isRecord(value.error)
  ) {
    return { status: 'failed' };
  }
  return { status: 'unknown' };
}

function isIso8601(value: unknown): value is string {
  return typeof value === 'string'
    && /^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3}Z$/
      .test(value)
    && Number.isFinite(Date.parse(value));
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function sanitizeThreadReadResult(value: unknown, dropAssets: boolean): unknown {
  if (!isRecord(value)) return value;
  const { assetCandidates: _privateCandidates, ...withoutCandidates } = value;
  if (!dropAssets) return withoutCandidates;
  const { assets: _previousAssets, ...messagesOnly } = withoutCandidates;
  return messagesOnly;
}

function publicQueueItem(item: PersistentTurnQueueItemV1) {
  return {
    queueId: item.queueId,
    threadId: item.threadId,
    message: item.message,
    collaborationMode: item.collaborationMode,
    ...(item.mobileProjectRoute ? { mobileProjectRoute: item.mobileProjectRoute } : {}),
    status: item.status,
    createdAtMs: item.createdAtMs,
    updatedAtMs: item.updatedAtMs,
    lastErrorCode: item.lastErrorCode,
  };
}

function runtimeInstancesFromSnapshot(value: unknown): {
  runtimeInstanceId: string;
  appServerInstanceId: string;
} | null {
  const queue: unknown[] = [value];
  const visited = new Set<object>();
  while (queue.length) {
    const current = queue.shift();
    if (!isRecord(current) || visited.has(current)) continue;
    visited.add(current);
    if (
      typeof current.runtimeInstanceId === 'string'
      && typeof current.appServerInstanceId === 'string'
    ) {
      return {
        runtimeInstanceId: current.runtimeInstanceId,
        appServerInstanceId: current.appServerInstanceId,
      };
    }
    queue.push(...Object.values(current));
  }
  return null;
}

function snapshotHasActiveThread(value: unknown, threadId: string): boolean {
  const queue: unknown[] = [value];
  const visited = new Set<object>();
  while (queue.length) {
    const current = queue.shift();
    if (!isRecord(current) || visited.has(current)) continue;
    visited.add(current);
    if (Array.isArray(current.activeTasks)) {
      for (const rawTask of current.activeTasks) {
        if (!isRecord(rawTask)) continue;
        const key = isRecord(rawTask.key) ? rawTask.key : null;
        if (rawTask.threadId === threadId || key?.threadId === threadId) return true;
      }
    }
    queue.push(...Object.values(current));
  }
  return false;
}

function completedTurnIdentity(value: unknown): {
  threadId: string;
  turnId: string | null;
} | null {
  if (!isRecord(value)) return null;
  const source = isRecord(value.source) ? value.source : null;
  if (source?.kind !== 'notification' || source.method !== 'turn/completed') return null;
  const params = isRecord(source.params) ? source.params : null;
  const turn = isRecord(params?.turn) ? params.turn : null;
  const correlation = isRecord(value.correlation) ? value.correlation : null;
  const threadId = [correlation?.threadId, params?.threadId, turn?.threadId]
    .find(candidate => typeof candidate === 'string' && candidate.trim()) as string | undefined;
  if (!threadId) return null;
  const turnId = [correlation?.turnId, params?.turnId, turn?.id]
    .find(candidate => typeof candidate === 'string' && candidate.trim()) as string | undefined;
  return { threadId, turnId: turnId ?? null };
}

function generatedAssetMaterializedIdentity(value: unknown): {
  threadId: string;
  turnId: string | null;
} | null {
  if (!isRecord(value)) return null;
  const source = isRecord(value.source) ? value.source : null;
  const change = source?.kind === 'bridge_state' && isRecord(source.change)
    ? source.change
    : null;
  if (
    change?.type !== 'generated_asset_materialized'
    || typeof change.threadId !== 'string'
    || !change.threadId.trim()
    || typeof change.assetSha256 !== 'string'
    || !/^[0-9a-f]{64}$/.test(change.assetSha256)
    || (change.turnId !== null && typeof change.turnId !== 'string')
  ) return null;
  const correlation = isRecord(value.correlation) ? value.correlation : null;
  if (
    correlation?.threadId !== change.threadId
    || correlation?.turnId !== change.turnId
  ) return null;
  return { threadId: change.threadId, turnId: change.turnId };
}

function assetPublicationTriggerIdentity(value: unknown): {
  kind: 'completed' | 'materialized';
  threadId: string;
  turnId: string | null;
} | null {
  const materialized = generatedAssetMaterializedIdentity(value);
  if (materialized) return { kind: 'materialized', ...materialized };
  const completed = completedTurnIdentity(value);
  return completed ? { kind: 'completed', ...completed } : null;
}
