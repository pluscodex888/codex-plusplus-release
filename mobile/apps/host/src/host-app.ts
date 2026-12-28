import crypto from 'crypto';
import { spawn } from 'node:child_process';
import * as path from 'path';
import * as os from 'os';
import QRCode from 'qrcode';
import { HostRelayClient } from './relay-client.js';
import { CodexAppServerAdapter } from './codex/app-server-adapter.js';
import type { CodexAdapterOptions } from './codex/app-server-adapter.js';
import type { CodexRuntimeAdapter } from './codex/runtime-adapter.js';
import { HostStateStore } from './state-store.js';
import { EventCache } from './event-cache.js';
import { HealthServer } from './health-server.js';
import { ProtocolRouter } from './protocol-router.js';
import { AttachmentStore } from './attachment-store.js';
import { loadConfig, type HostConfig } from './config.js';
import {
  SessionCipher,
  bytesToBase64Url,
  base64UrlToBytes,
  deriveSessionKey,
  exportEcdhPrivateKey,
  generateKeyPair,
  importEcdhPrivateKey,
  importPublicKeyRaw,
} from '@codex-mobile/crypto';
import { getEventSchema, getRequestSchema, getResponseSchema } from '@codex-mobile/protocol';
import { HOST_VERSION } from './version.js';
import { PushService } from './push-service.js';
import {
  TerminalIpcHostApp,
  type TerminalIpcHostStartupPhaseV1,
  type TerminalRuntimeEventTraceV1,
  type TerminalRouteEnvelopeCodecV1,
} from './terminal-ipc/terminal-ipc-host-app.js';
import { TerminalRoutePipeTransport } from './terminal-ipc/terminal-route-transport.js';
import { DesktopRuntimeIpcAdapter } from './terminal-ipc/desktop-runtime-ipc-adapter.js';
import {
  TerminalRouteRegistry,
  type TerminalLocalControlPolicyV1,
} from './terminal-ipc/terminal-route-registry.js';
import {
  TerminalRequestDispatcher,
  type TerminalControlAuditSinkV1,
  type TrustedRuntimeExecutionV1,
} from './terminal-ipc/terminal-request-dispatcher.js';
import { DesktopRuntimeEventStoreV1 } from './terminal-ipc/desktop-runtime-event-store.js';
import type { AnswerTerminalControlLifecycle } from './terminal-ipc/answer-terminal-control-lifecycle.js';
import type { HostAssetAgentV1 } from './assets/asset-agent.js';
import type { TeamVisualReviewServicePortV1 } from './terminal-ipc/team-visual-review-dispatch.js';
import type { TeamVisualDecisionServicePortV1 } from './terminal-ipc/team-visual-decision-dispatch.js';

export interface HostAppOptions {
  configPath?: string;
  useMockAdapter?: boolean;
  healthPort?: number;
  resetPairing?: boolean;
  dataDir?: string;
  /**
   * 汉化增强版或其他 Codex 运行时的注入点。
   * 未提供时继续使用本项目自带的 codex app-server stdio 适配器。
   */
  adapterFactory?: (options: CodexAdapterOptions) => CodexRuntimeAdapter;
  /** Authenticated VM project metadata adapter. It never clones source. */
  projectCatalog?: HostProjectCatalog;
}

export interface HostProjectCatalog {
  list(): Promise<{ projects: Array<{ projectId: string; projectName: string; repositoryUrl: string; revision: number; lastUpdatedAt: number }>; syncedAt: number; revision: number }>;
  delete(request: { projectId: string; expectedRevision: number }): Promise<{ projectId: string; operationId: string; accepted: true }>;
}

export interface TerminalIpcHostCreateOptions {
  mode: 'terminal_ipc';
  transport: TerminalRoutePipeTransport;
  runtimeAdapter: DesktopRuntimeIpcAdapter;
  routeCodec: TerminalRouteEnvelopeCodecV1;
  terminalId: string;
  hostClientInstanceId: string;
  localPolicy: TerminalLocalControlPolicyV1;
  audit: TerminalControlAuditSinkV1;
  dataDir: string;
  execution: TrustedRuntimeExecutionV1;
  controlLifecycle?: AnswerTerminalControlLifecycle;
  assetAgent?: HostAssetAgentV1;
  teamVisualReview?: TeamVisualReviewServicePortV1;
  teamVisualDecision?: TeamVisualDecisionServicePortV1;
  now?: () => number;
  onReady?: () => Promise<void>;
  onStopped?: () => Promise<void>;
  reportStartupFailure?: (
    error: unknown,
    phase: TerminalIpcHostStartupPhaseV1,
  ) => void;
  reportRuntimeEventTrace?: (record: TerminalRuntimeEventTraceV1) => void;
  projectCatalog?: HostProjectCatalog;
}

export class HostApp {
  static create(options?: HostAppOptions): HostApp;
  static create(options: TerminalIpcHostCreateOptions): TerminalIpcHostApp;
  static create(
    options: HostAppOptions | TerminalIpcHostCreateOptions = {},
  ): HostApp | TerminalIpcHostApp {
    if ('mode' in options && options.mode === 'terminal_ipc') {
      const routeRegistry = new TerminalRouteRegistry(
        options.terminalId,
        options.localPolicy,
        options.now,
      );
      const eventStore = new DesktopRuntimeEventStoreV1({ now: options.now });
      const dispatcher = new TerminalRequestDispatcher({
        routeRegistry,
        runtime: options.runtimeAdapter,
        audit: options.audit,
        dataDir: options.dataDir,
        execution: options.execution,
        eventStore,
        assetAgent: options.assetAgent,
        teamVisualReview: options.teamVisualReview,
        teamVisualDecision: options.teamVisualDecision,
        hostClientInstanceId: options.hostClientInstanceId,
        now: options.now,
        projectCatalog: options.projectCatalog,
      });
      return new TerminalIpcHostApp({
        transport: options.transport,
        runtimeAdapter: options.runtimeAdapter,
        routeRegistry,
        dispatcher,
        eventStore,
        routeCodec: options.routeCodec,
        controlLifecycle: options.controlLifecycle,
        onReady: options.onReady,
        onStopped: options.onStopped,
        reportStartupFailure: options.reportStartupFailure,
        reportRuntimeEventTrace: options.reportRuntimeEventTrace,
      });
    }
    return new HostApp(options);
  }

  private config: HostConfig;
  private relay: HostRelayClient | null = null;
  private adapter: CodexRuntimeAdapter | null = null;
  private adapterFactory?: (options: CodexAdapterOptions) => CodexRuntimeAdapter;
  private projectCatalog?: HostProjectCatalog;
  private stateStore: HostStateStore | null = null;
  private eventCache = new EventCache(1000);
  private router: ProtocolRouter;
  private health: HealthServer | null = null;
  private useMock: boolean;
  private healthPort: number;
  private startedAt = 0;
  private stopping = false;
  private messages = new Map<string, any[]>();
  private streamingMessages = new Map<string, any>();
  private approvals = new Map<string, any>();
  private activities = new Map<string, any[]>();
  /** Last authoritative provider for each thread, used when live app-server events omit it. */
  private threadProviders = new Map<string, string>();
  private attachmentStore: AttachmentStore | null = null;
  private attachmentCleanupTimer: NodeJS.Timeout | null = null;
  private resetPairingOnStart: boolean;
  private dataDir: string;
  private pushService: PushService | null = null;

  private providerScope(providerId: unknown): string {
    return typeof providerId === 'string' && providerId.trim() ? providerId.trim() : 'unknown';
  }

  private threadKey(threadId: unknown, providerId?: unknown): string {
    return `${this.providerScope(providerId)}\u0000${String(threadId || '')}`;
  }

  private turnKey(turnId: unknown, providerId?: unknown): string {
    return `${this.providerScope(providerId)}\u0000${String(turnId || '')}`;
  }

  constructor(opts: HostAppOptions = {}) {
    this.config = loadConfig(opts.configPath);
    this.useMock = opts.useMockAdapter ?? this.config.useMockAdapter ?? false;
    this.healthPort = opts.healthPort ?? this.config.healthPort ?? 0;
    this.resetPairingOnStart = opts.resetPairing ?? false;
    this.adapterFactory = opts.adapterFactory;
    this.projectCatalog = opts.projectCatalog;
    // 普通单元测试没有配置文件时继续使用隔离临时目录；显式配置的 Mock Host
    // 必须尊重 dataDir，才能重启后保留配对状态并用于真实的断线恢复测试。
    this.dataDir = opts.dataDir
      || (this.useMock && !opts.configPath
        ? path.join(os.tmpdir(), 'codex-host-' + crypto.randomUUID())
        : this.config.dataDir);
    this.router = new ProtocolRouter({
      journalPath: path.join(this.dataDir, 'idempotency.json'),
    });
  }

  async start(): Promise<void> {
    this.stopping = false;
    this.startedAt = Date.now();
    const dataDir = this.dataDir;
    const stateFile = path.join(dataDir, 'state.json');
    this.stateStore = new HostStateStore(stateFile);
    await this.stateStore.load();
    await this.router.loadIdempotency();
    this.pushService = new PushService({
      enabled: this.config.pushEnabled,
      expoEndpoint: this.config.expoPushEndpoint,
    });
    if (this.resetPairingOnStart) {
      this.stateStore.resetPairing();
      await this.stateStore.flush();
      console.log('[pairing] 已清除旧手机配对，将生成新的配对码');
    }
    this.attachmentStore = new AttachmentStore(path.join(dataDir, 'attachments'));
    await this.attachmentStore.init();
    this.attachmentCleanupTimer = setInterval(() => {
      void this.attachmentStore?.cleanupExpired().catch((error) => {
        console.warn('[attachment] cleanup failed:', error instanceof Error ? error.message : error);
      });
    }, 15 * 60 * 1000);
    this.attachmentCleanupTimer.unref?.();

    const adapterOptions: CodexAdapterOptions = {
      command: this.config.codexCommand,
      args: this.config.codexArgs,
      cwd: this.config.codexCwd,
      approvalPolicy: this.config.codexApprovalPolicy,
      sandbox: this.config.codexSandbox,
      useMock: this.useMock,
    };
    this.adapter = this.adapterFactory
      ? this.adapterFactory(adapterOptions)
      : new CodexAppServerAdapter(adapterOptions);
    this.adapter.on('ready', () => console.log('[adapter] ready'));
    this.adapter.on('error', (e: any) => console.error('[adapter] error:', e));
    this.adapter.on('exit', (code: any) => console.warn('[adapter] exit:', code));
    this.adapter.on('thread:started', (t: any) => this.cacheEvt('thread.created', this.toMobileThread(t)));
    this.adapter.on('turn:delta', (d: any) => this.onTurnDelta(d));
    this.adapter.on('turn:completed', (c: any) => this.onTurnCompleted(c));
    this.adapter.on('ask:question', (q: any) => this.onAskQuestion(q));
    this.adapter.on('tool:confirm', (t: any) => this.onToolConfirm(t));
    this.adapter.on('activity', (activity: any) => this.onActivity(activity));
    await this.adapter.start();
    const savedModel = this.stateStore.getModelPreference();
    if (savedModel.model && this.adapter.setDefaultModel) {
      // Keep the durable terminal preference across Host restarts. A removed
      // model is intentionally not replaced with GPT here; the next request
      // must expose the upstream error instead of silently changing models.
      await this.adapter.setDefaultModel(savedModel.model, savedModel.reasoningEffort).catch(() => undefined);
    }

    // 必须先注册动作，再允许手机请求进入。
    this.setupRoutes();

    this.health = new HealthServer(this.healthPort, () => ({
      relayConnected: this.relay?.isConnected() ?? false,
      codexReady: this.adapter?.isReady ?? false,
      relay: this.relay?.getDiagnostics(),
    }), {
      reconnectRelay: async () => {
        if (!this.relay) throw new Error('Relay 尚未初始化');
        await this.relay.reconnectNow();
      },
    });
    await this.health.start();

    const relayUrl = this.config.relayUrl || this.stateStore.getState().relayUrl;
    if (relayUrl) {
      void this.startRelay(relayUrl).catch((error) => {
        console.error('[relay] startup failed:', error);
      });
    }
  }

  private async startRelay(relayUrl: string): Promise<void> {
    if (!this.stateStore) return;
    const state = this.stateStore.getState();
    const hostToken = this.config.hostToken || state.hostToken || crypto.randomUUID();
    this.stateStore.setRelayCredentials(hostToken, relayUrl);

    let hostPrivateKey: CryptoKey;
    let hostPublicKey: string;
    if (state.hostPrivateKey && state.hostPublicKey) {
      try {
        hostPrivateKey = await importEcdhPrivateKey(base64UrlToBytes(state.hostPrivateKey));
        hostPublicKey = state.hostPublicKey;
      } catch {
        const generated = await this.generateAndSaveHostKeyPair();
        hostPrivateKey = generated.privateKey;
        hostPublicKey = generated.publicKey;
        this.stateStore.setPaired(false);
      }
    } else {
      const generated = await this.generateAndSaveHostKeyPair();
      hostPrivateKey = generated.privateKey;
      hostPublicKey = generated.publicKey;
    }
    await this.stateStore.flush();

    this.relay = new HostRelayClient({
      relayUrl,
      hostId: this.config.hostId,
      hostToken,
    });
    this.relay.on((ev: any) => this.onRelayEvent(ev));

    const current = this.stateStore.getState();
    if (current.paired && current.devicePublicKey) {
      const sessionKey = await this.deriveRelaySession(hostPrivateKey, current.devicePublicKey);
      this.relay.setSessionCipher(new SessionCipher(sessionKey));
      await this.relay.connect();
      return;
    }

    const pairing = await this.relay.initPairing(hostPublicKey);
    this.stateStore.setPairingSession(pairing.pairingId, pairing.code, pairing.expiresAt);
    await this.stateStore.flush();

    const qrPayload = JSON.stringify({
      protocolVersion: 1,
      pairingId: pairing.pairingId,
      hostId: pairing.hostId,
      relayUrl: pairing.relayUrl,
      hostPublicKey: pairing.hostPublicKey,
    });
    let qrPath = '';
    try {
      qrPath = path.join(process.cwd(), 'pairing-qr.png');
      await QRCode.toFile(qrPath, qrPayload, {
        type: 'png',
        width: 520,
        margin: 3,
        errorCorrectionLevel: 'M',
      });
      if (process.platform === 'win32' && process.env.CODEX_MOBILE_NO_OPEN_QR !== '1') {
        const viewer = spawn(
          'rundll32.exe',
          ['url.dll,FileProtocolHandler', qrPath],
          { detached: true, stdio: 'ignore', windowsHide: true },
        );
        viewer.unref();
      }
    } catch (error) {
      qrPath = '';
      console.warn('[pairing] 二维码图片生成失败，可使用下方二维码内容手动配对:', error);
    }
    console.log('\n========== Codex Mobile 配对 ==========');
    if (qrPath) console.log(`二维码图片: ${qrPath}（已自动打开）`);
    console.log(`六位配对码: ${pairing.code}`);
    console.log(`二维码内容: ${qrPayload}`);
    console.log(`有效期至: ${new Date(pairing.expiresAt).toLocaleString()}`);
    console.log('=======================================\n');

    while (!this.stopping && Date.now() < pairing.expiresAt) {
      await new Promise(resolve => setTimeout(resolve, 1500));
      const status = await this.relay.getPairingStatus(pairing.pairingId);
      if (status.expired) break;
      if (!status.claimed) continue;
      if (!status.deviceId || !status.devicePublicKey) {
        throw new Error('Relay返回的配对状态缺少手机公钥');
      }
      const sessionKey = await this.deriveRelaySession(hostPrivateKey, status.devicePublicKey);
      this.relay.setSessionCipher(new SessionCipher(sessionKey));
      this.stateStore.setPairedDevice(status.deviceId, status.devicePublicKey);
      await this.stateStore.flush();
      console.log(`[pairing] 手机 ${status.deviceId} 配对成功`);
      await this.relay.connect();
      return;
    }
    if (!this.stopping) console.warn('[pairing] 配对码已过期，请重启 Host 生成新配对码');
  }

  private async generateAndSaveHostKeyPair(): Promise<{ privateKey: CryptoKey; publicKey: string }> {
    if (!this.stateStore) throw new Error('状态存储未初始化');
    const pair = await generateKeyPair();
    const privateKey = bytesToBase64Url(await exportEcdhPrivateKey(pair.privateKey));
    const publicKey = bytesToBase64Url(pair.publicKeyRaw);
    this.stateStore.setHostKeyPair(privateKey, publicKey);
    return { privateKey: pair.privateKey, publicKey };
  }

  private async deriveRelaySession(privateKey: CryptoKey, devicePublicKey: string): Promise<CryptoKey> {
    const publicKey = await importPublicKeyRaw(base64UrlToBytes(devicePublicKey));
    return deriveSessionKey(
      privateKey,
      publicKey,
      new TextEncoder().encode('codex-mobile-session-v1'),
      'session-v1',
    );
  }

  private onRelayEvent(ev: any): void {
    if (ev.type === 'open') console.log('[relay] connected');
    else if (ev.type === 'close') console.log('[relay] disconnected');
    else if (ev.type === 'error') console.error('[relay] error:', ev.error);
    else if (ev.type === 'envelope' && ev.envelope?.type === 'request') {
      void this.handleRelayRequest(ev.envelope);
    }
  }

  private async handleRelayRequest(envelope: any): Promise<void> {
    if (!this.relay || !envelope.action) return;
    try {
      const rawParams = envelope.payload ? JSON.parse(envelope.payload) : {};
      const requestSchema = getRequestSchema(envelope.action);
      if (!requestSchema) throw new Error(`不支持的 Mobile Protocol v1 动作：${envelope.action}`);
      const params = requestSchema.parse(rawParams);
      const result = await this.router.route(envelope.action, params, {
        requestId: envelope.id,
        idempotencyKey: envelope.idempotencyKey,
      });
      const responseSchema = getResponseSchema(envelope.action);
      await this.relay.sendResponse(envelope.id, responseSchema ? responseSchema.parse(result) : result);
    } catch (error) {
      try {
        await this.relay.sendResponse(
          envelope.id,
          null,
          error instanceof Error ? error : new Error(String(error)),
        );
      } catch (sendError) {
        console.error('[relay] response failed:', sendError);
      }
    }
  }

  private cacheEvt(event: string, data: any): void {
    const schema = getEventSchema(event);
    const parsed = schema?.safeParse(data);
    if (parsed && !parsed.success) {
      console.warn(`[protocol] ignored invalid ${event} event`);
      return;
    }
    const payload = parsed?.success ? parsed.data : data;
    this.eventCache.addEvent(event, payload);
    if (this.relay?.isConnected() && this.relay.isSessionReady()) {
      void this.relay.sendEvent(event, payload).catch((error) => {
        console.error('[relay] event send failed:', error);
      });
    }
    if (this.pushService?.supports(event) && this.stateStore) {
      const registrations = this.stateStore.getState().pushRegistrations;
      const threadId = typeof payload?.threadId === 'string' ? payload.threadId : undefined;
      void this.pushService.send(event, registrations, { threadId }).catch((error) => {
        console.warn('[push] delivery failed:', error instanceof Error ? error.message : String(error));
      });
    }
  }

  private messageList(threadId: string, providerId?: unknown): any[] {
    const key = this.threadKey(threadId, providerId);
    let list = this.messages.get(key);
    if (!list) { list = []; this.messages.set(key, list); }
    return list;
  }

  private activityList(threadId: string, providerId?: unknown): any[] {
    const key = this.threadKey(threadId, providerId);
    let list = this.activities.get(key);
    if (!list) { list = []; this.activities.set(key, list); }
    return list;
  }

  private mergeMessages(history: any[], live: any[]): any[] {
    const merged = new Map<string, any>();
    const semanticKeys = new Map<string, string>();
    const keyFor = (message: any) => {
      const turnId = String(message?.turnId || '');
      const role = String(message?.role || '');
      const content = String(message?.content || '').trim();
      return turnId && role && content ? `${turnId}\u0000${role}\u0000${content}` : '';
    };
    for (const message of [...history, ...live]) {
      const semanticKey = keyFor(message);
      const existingId = semanticKey ? semanticKeys.get(semanticKey) : undefined;
      if (existingId) {
        const existing = merged.get(existingId);
        merged.set(existingId, {
          ...existing,
          ...message,
          id: existing.id,
          createdAt: Math.min(existing.createdAt, message.createdAt),
          attachments: message.attachments ?? existing.attachments,
        });
        continue;
      }
      merged.set(message.id, message);
      if (semanticKey) semanticKeys.set(semanticKey, message.id);
    }
    return Array.from(merged.values()).sort((x, y) => x.createdAt - y.createdAt);
  }

  private recordActivity(threadId: string, value: any): void {
    const list = this.activityList(threadId, value?.providerId);
    const index = list.findIndex(item => item.id === value.id);
    if (index >= 0) list[index] = { ...list[index], ...value };
    else list.push(value);
    if (list.length > 200) list.splice(0, list.length - 200);
  }

  private toMobileThread(thread: any): any {
    const threadId = thread.threadId ?? thread.id;
    const providerId = typeof thread.providerId === 'string' && thread.providerId.trim()
      ? thread.providerId.trim()
      : typeof thread.modelProvider === 'string' && thread.modelProvider.trim()
        ? thread.modelProvider.trim()
        : typeof thread.model_provider === 'string' && thread.model_provider.trim()
          ? thread.model_provider.trim()
          : undefined;
    if (threadId && providerId) this.threadProviders.set(String(threadId), providerId);
    const rawStatus = typeof thread.status === 'string' ? thread.status : thread.status?.type;
    const status = rawStatus === 'error' || rawStatus === 'systemError'
      ? 'failed'
      : rawStatus === 'active' || rawStatus === 'running'
        ? 'running'
        : rawStatus === 'completed'
          ? 'completed'
          : 'idle';
    return {
      threadId,
      ...(providerId ? { providerId } : {}),
      ...(typeof thread.sessionSourceId === 'string' && thread.sessionSourceId.trim()
        ? { sessionSourceId: thread.sessionSourceId.trim() }
        : {}),
      title: thread.title || thread.name || thread.preview || '新任务',
      ...(typeof thread.projectName === 'string' && thread.projectName.trim()
        ? { projectName: thread.projectName.trim() }
        : {}),
      ...(typeof thread.preview === 'string' ? { preview: thread.preview } : {}),
      createdAt: thread.createdAt ?? Date.now(),
      updatedAt: thread.updatedAt ?? Date.now(),
      archived: Boolean(thread.archived),
      status,
      lastTurnId: thread.lastTurnId,
      lastMessage: thread.lastMessage || thread.preview,
    };
  }

  private onTurnDelta(delta: any): void {
    const turnId = String(delta.turnId || '');
    const threadId = String(delta.threadId || '');
    const providerId = this.providerScope(delta.providerId || this.threadProviders.get(threadId));
    if (!turnId || !threadId) return;
    let message = this.streamingMessages.get(this.turnKey(turnId, providerId));
    if (!message) {
      message = {
        id: `assistant-${turnId}`,
        role: 'assistant',
        content: '',
        threadId,
        turnId,
        providerId,
        createdAt: Date.now(),
        isStreaming: true,
      };
      this.streamingMessages.set(this.turnKey(turnId, providerId), message);
      this.messageList(threadId, providerId).push(message);
    }
    message.content += String(delta.delta ?? delta.text ?? '');
    this.cacheEvt('message.delta', { ...delta, delta: String(delta.delta ?? delta.text ?? '') });
  }

  private onTurnCompleted(completed: any): void {
    const turnId = String(completed.turnId || '');
    const threadId = String(completed.threadId || '');
    const providerId = this.providerScope(completed.providerId || this.threadProviders.get(threadId));
    let message = this.streamingMessages.get(this.turnKey(turnId, providerId));
    if (!message && completed.finalMessage && threadId && turnId) {
      message = {
        id: `assistant-${turnId}`,
        role: 'assistant',
        content: String(completed.finalMessage),
        threadId,
        turnId,
        providerId,
        createdAt: Date.now(),
        isStreaming: false,
      };
      this.messageList(threadId, providerId).push(message);
    }
    if (message) {
      if (completed.finalMessage) message.content = String(completed.finalMessage);
      message.isStreaming = false;
      this.streamingMessages.delete(this.turnKey(turnId, providerId));
      this.cacheEvt('message.completed', { ...message });
    }
    const event = completed.status === 'error'
      ? 'turn.failed'
      : completed.status === 'interrupted'
        ? 'turn.interrupted'
        : 'turn.completed';
    this.cacheEvt(event, completed);
  }

  private onAskQuestion(question: any): void {
    const approvalId = `ask-${question.id}`;
    this.approvals.set(approvalId, {
      approvalId,
      requestId: question.id,
      kind: 'ask',
      threadId: question.threadId,
      turnId: question.turnId,
      toolName: 'AskUserQuestion',
      title: question.question || 'Codex 需要你的回答',
      description: question.question,
      options: question.options,
      questions: question.questions,
      createdAt: Date.now(),
      status: 'pending',
    });
    this.cacheEvt('user_input.requested', this.approvals.get(approvalId));
  }

  private onToolConfirm(tool: any): void {
    const approvalId = `tool-${tool.id}`;
    this.approvals.set(approvalId, {
      approvalId,
      requestId: tool.id,
      kind: 'approval',
      threadId: tool.threadId,
      turnId: tool.turnId,
      toolName: tool.tool || 'Codex 工具',
      title: tool.description || '需要授权',
      description: tool.description,
      createdAt: Date.now(),
      status: 'pending',
    });
    this.cacheEvt('approval.requested', this.approvals.get(approvalId));
  }

  private onActivity(activity: any): void {
    const item = activity?.item;
    if (!item?.type) return;
    const payload = {
      id: String(item.id || `activity-${crypto.randomUUID()}`),
      threadId: activity.threadId,
      providerId: this.providerScope(activity.providerId),
      turnId: activity.turnId,
      itemId: item.id,
      status: item.status,
      completed: activity.method === 'item/completed',
      createdAt: Date.now(),
    };
    if (item.type === 'commandExecution') {
      const durationMs = typeof item.durationMs === 'number' && Number.isFinite(item.durationMs)
        ? Math.max(0, item.durationMs)
        : undefined;
      const value = {
        ...payload,
        type: 'command',
        command: item.command,
        ...(typeof item.cwd === 'string' ? { cwd: item.cwd } : {}),
        exitCode: item.exitCode,
        ...(durationMs !== undefined ? { durationMs } : {}),
      };
      this.recordActivity(String(activity.threadId), value);
      this.cacheEvt('activity.command', value);
    } else if (item.type === 'fileChange') {
      const value = { ...payload, type: 'file_change', changes: item.changes };
      this.recordActivity(String(activity.threadId), value);
      this.cacheEvt('activity.file_change', value);
    } else if (item.type === 'plan') {
      const value = { ...payload, type: 'plan', text: item.text };
      this.recordActivity(String(activity.threadId), value);
      this.cacheEvt('activity.plan', value);
    } else if (item.type === 'mcpToolCall' || item.type === 'dynamicToolCall') {
      const value = {
        ...payload,
        type: 'tool',
        tool: item.tool,
        server: item.server,
        success: item.success,
      };
      this.recordActivity(String(activity.threadId), value);
      this.cacheEvt('activity.tool', value);
    }
  }

  private setupRoutes(): void {
    const a = () => this.adapter!;
    const register = (names: string[], handler: (p: any) => Promise<any>) => {
      for (const name of names) this.router.register(name, handler);
    };
    register(['host.get_status', 'host/get_status'], async () => {
      const registrations = this.stateStore?.getState().pushRegistrations ?? [];
      const expoRegistrations = registrations.filter(item => item.platform === 'expo').length;
      const nativeRegistrations = registrations.length - expoRegistrations;
      const pushEnabled = this.config.pushEnabled !== false;
      const delivery = !pushEnabled
        ? 'disabled'
        : expoRegistrations > 0
          ? 'expo'
          : nativeRegistrations > 0
            ? 'registration-only'
            : 'unregistered';
      return {
        status: a()?.isReady ? 'online' : 'offline', version: HOST_VERSION,
        uptimeMs: Date.now() - this.startedAt,
        activeTasks: this.streamingMessages.size,
        capabilities: {
          terminalModelSelectionV1: typeof a()?.modelList === 'function',
        },
        totalMessages: Array.from(this.messages.values()).reduce((n, list) => n + list.length, 0),
        push: {
          enabled: pushEnabled,
          registeredDevices: registrations.length,
          expoRegistrations,
          nativeRegistrations,
          delivery,
        },
      };
    });
    register(['terminal.model.get', 'terminal/model/get'], async () => {
      const adapter = a();
      if (typeof adapter.modelList !== 'function' || !this.stateStore) {
        throw new Error('CAPABILITY_UNAVAILABLE');
      }
      const catalog = await adapter.modelList();
      const preference = this.stateStore.getModelPreference();
      const selectedModel = preference.model ?? catalog.defaultModel ?? catalog.models[0];
      if (!selectedModel) throw new Error('MODEL_CATALOG_EMPTY');
      return {
        threadId: '',
        currentModel: catalog.defaultModel,
        selectedModel,
        models: catalog.models,
        revision: String(preference.revision),
        running: this.streamingMessages.size > 0,
        ...(preference.reasoningEffort ? { reasoningEffort: preference.reasoningEffort } : {}),
      };
    });
    register(['terminal.model.set', 'terminal/model/set'], async (p: any) => {
      const adapter = a();
      if (typeof adapter.modelList !== 'function' || !this.stateStore) {
        throw new Error('CAPABILITY_UNAVAILABLE');
      }
      const model = typeof p?.model === 'string' ? p.model.trim() : '';
      const expectedRevision = Number(p?.expectedRevision);
      if (!model || !Number.isSafeInteger(expectedRevision) || expectedRevision < 1) {
        throw new Error('MODEL_INVALID');
      }
      const catalog = await adapter.modelList();
      if (!catalog.models.includes(model)) throw new Error('MODEL_UNAVAILABLE');
      const effort = p?.reasoningEffort as 'low' | 'medium' | 'high' | 'xhigh' | undefined;
      this.stateStore.setModelPreference(model, expectedRevision, effort);
      await adapter.setDefaultModel?.(model, effort);
      await this.stateStore.flush();
      const next = this.stateStore.getModelPreference();
      return {
        threadId: '',
        currentModel: catalog.defaultModel,
        selectedModel: next.model ?? model,
        models: catalog.models,
        revision: String(next.revision),
        running: this.streamingMessages.size > 0,
        ...(next.reasoningEffort ? { reasoningEffort: next.reasoningEffort } : {}),
      };
    });
    register(['project.list', 'project/list'], async () => {
      if (!this.projectCatalog) return { projects: [], syncedAt: Date.now(), revision: 0 };
      return this.projectCatalog.list();
    });
    register(['project.delete', 'project/delete'], async (p: any) => {
      if (!this.projectCatalog) throw new Error('PROJECT_CATALOG_UNAVAILABLE');
      if (typeof p?.projectId !== 'string' || !Number.isInteger(p?.expectedRevision) || p.expectedRevision <= 0) {
        throw new Error('PROJECT_DELETE_INVALID');
      }
      return this.projectCatalog.delete({ projectId: p.projectId, expectedRevision: p.expectedRevision });
    });
    register(['thread.start', 'thread/start'], async (p: any) => {
      const thread = await a().threadStart({ task: p.title || p.task, instructions: p.instructions });
      return this.toMobileThread(thread);
    });
    register(['thread.list', 'thread/list'], async (p: any) => {
      const archived = Boolean(p?.archived);
      const allThreads = (await a().threadList(archived)).map(t => this.toMobileThread(t));
      const offset = Number.isInteger(p?.offset) ? Math.max(0, Number(p.offset)) : 0;
      const limit = Number.isInteger(p?.limit)
        ? Math.min(200, Math.max(1, Number(p.limit)))
        : allThreads.length;
      return {
        threads: allThreads.slice(offset, offset + limit),
        total: allThreads.length,
      };
    });
    register(['thread.read', 'thread/get'], async (p: any) => {
      const snapshot = await a().threadRead(p.threadId, p.providerId);
      if (!snapshot.thread) throw new Error('任务不存在');
      const thread = snapshot.thread;
      const mobileThread = this.toMobileThread(thread);
      const providerId = mobileThread.providerId || p.providerId || this.threadProviders.get(String(p.threadId));
      const history = snapshot.messages;
      const live = this.messageList(p.threadId, providerId);
      return {
        thread: mobileThread,
        messages: this.mergeMessages(history, live),
        activities: this.activityList(p.threadId, providerId).slice(-200),
      };
    });
    register(['thread.rename', 'thread/name/set'], async (p: any) => {
      const thread = await a().threadRename(p.threadId, p.title || p.name, p.providerId);
      const result = this.toMobileThread(thread);
      this.cacheEvt('thread.updated', result);
      return result;
    });
    register(['thread.archive', 'thread/archive'], async (p: any) => {
      const archived = p.archived !== false;
      await a().threadArchive(p.threadId, archived, p.providerId);
      const result = { threadId: p.threadId, ...(p.providerId ? { providerId: p.providerId } : {}), archived, archivedAt: Date.now() };
      this.cacheEvt('thread.archived', result);
      return result;
    });
    register(['turn.start', 'turn/start'], async (p: any) => {
      const providerId = p.providerId || this.threadProviders.get(String(p.threadId));
      const attachmentRefs = Array.isArray(p.attachments) ? p.attachments : [];
      const attachments = await Promise.all(attachmentRefs.map(async (item: any) => {
        if (!this.attachmentStore) throw new Error('附件服务尚未初始化');
        const stored = await this.attachmentStore.resolve(String(item?.uploadId || item?.id || ''));
        return {
          uploadId: stored.uploadId,
          filename: stored.filename,
          contentType: stored.contentType,
          size: stored.size,
          sha256: stored.sha256,
          path: stored.path,
        };
      }));
      const message = String(p.message || '');
      if (!message.trim() && attachments.length === 0) throw new Error('消息或附件不能为空');
      const result = await a().turnStart(
        p.threadId,
        message,
        attachments,
        p.collaborationMode === 'plan' ? 'plan' : 'default',
        providerId,
        typeof p.developerInstructions === 'string' ? p.developerInstructions : undefined,
      );
      // 只有 app-server 明确接受后才加入 Host 本地历史。若请求在校验或
      // app-server 侧明确失败，提前写入会让移动端把假消息误判为已提交。
      this.messageList(p.threadId, providerId).push({
        id: `user-${crypto.randomUUID()}`,
        role: 'user',
        content: message || attachments.map(item => `附件：${item.filename}`).join('\n'),
        attachments: attachments.map(({ path: _path, ...item }) => item),
        threadId: p.threadId,
        ...(providerId ? { providerId } : {}),
        turnId: result.turnId,
        createdAt: Date.now(),
      });
      return { ...result, threadId: p.threadId, status: 'running', startedAt: Date.now() };
    });
    register(['turn.interrupt', 'turn/interrupt'], async (p: any) => {
      const providerId = p.providerId || this.threadProviders.get(String(p.threadId));
      await a().turnInterrupt(p.threadId, p.turnId, providerId);
      return { turnId: p.turnId, ...(providerId ? { providerId } : {}), interrupted: true, interruptedAt: Date.now() };
    });
    register(['turn.steer', 'turn/steer'], async (p: any) => {
      const direction = String(p.message || p.direction || p.instruction || '');
      const providerId = p.providerId || this.threadProviders.get(String(p.threadId));
      await a().turnSteer(p.threadId, direction, p.turnId, providerId);
      this.messageList(p.threadId, providerId).push({
        id: `steer-${crypto.randomUUID()}`,
        role: 'user',
        content: direction,
        threadId: p.threadId,
        ...(providerId ? { providerId } : {}),
        turnId: p.turnId,
        createdAt: Date.now(),
      });
      return { turnId: p.turnId, accepted: true };
    });
    register(['attachment.prepare', 'attachment/prepare'], async (p: any) => {
      if (!this.attachmentStore) throw new Error('附件服务尚未初始化');
      return this.attachmentStore.prepare({
        filename: p.filename,
        contentType: p.contentType || p.mimeType,
        size: p.size,
        sha256: p.sha256,
      });
    });
    register(['attachment.chunk', 'attachment/chunk'], async (p: any) => {
      if (!this.attachmentStore) throw new Error('附件服务尚未初始化');
      return this.attachmentStore.writeChunk(p.uploadId, p.index, p.dataBase64);
    });
    register(['attachment.commit', 'attachment/commit'], async (p: any) => {
      if (!this.attachmentStore) throw new Error('附件服务尚未初始化');
      const stored = await this.attachmentStore.commit(p.uploadId, p.chunkCount, p.sha256);
      const result = {
        uploadId: stored.uploadId,
        filename: stored.filename,
        contentType: stored.contentType,
        size: stored.size,
        sha256: stored.sha256,
        ready: true as const,
      };
      this.cacheEvt('attachment.ready', result);
      return result;
    });
    register(['attachment.abort', 'attachment/abort'], async (p: any) => {
      if (!this.attachmentStore) throw new Error('附件服务尚未初始化');
      return this.attachmentStore.abort(p.uploadId);
    });
    register(['approval.list'], async () => ({ approvals: Array.from(this.approvals.values()) }));
    register(['approval.respond', 'tool/respond'], async (p: any) => {
      const item = this.approvals.get(p.approvalId);
      if (!item) throw new Error('审批请求不存在');
      const approved = p.decision ? p.decision === 'approve' : Boolean(p.approved);
      if (item.kind === 'ask') a().respondAskUserQuestion(item.requestId, p.value || p.response || '');
      else a().respondToolConfirm(item.requestId, approved, p.value || p.reason);
      item.status = approved ? 'approved' : 'rejected';
      this.cacheEvt(item.kind === 'ask' ? 'user_input.resolved' : 'approval.resolved', item);
      return { approvalId: p.approvalId, accepted: true };
    });
    register(['ask.respond', 'ask/respond', 'user_input.respond'], async (p: any) => {
      const askId = String(p.askId || p.inputId || '');
      const item = this.approvals.get(askId) || this.approvals.get(`ask-${askId}`);
      const requestId = item?.requestId ?? p.requestId ?? askId;
      a().respondAskUserQuestion(requestId, p.response || p.answer);
      if (item) item.status = 'approved';
      return p.inputId
        ? { inputId: askId, accepted: true }
        : { askId, accepted: true };
    });
    register(['state.resync', 'state/resync'], async () => {
      const [active, archived] = await Promise.all([
        a().threadList(false),
        a().threadList(true),
      ]);
      const threads = [...active, ...archived].map(thread => this.toMobileThread(thread));
      const activeTurns = Array.from(this.streamingMessages.values()).map(message => ({
        threadId: message.threadId,
        turnId: message.turnId,
      }));
      return {
        snapshot: {
          threads,
          approvals: Array.from(this.approvals.values()),
          activeTurns,
          recentEvents: this.eventCache.getRecent(100),
        },
        appliedAt: Date.now(),
      };
    });
    register(['push.register'], async (p: any) => {
      if (!this.stateStore) throw new Error('状态存储尚未初始化');
      this.stateStore.registerPushToken({
        token: p.token,
        platform: p.platform,
        deviceId: p.deviceId,
      });
      await this.stateStore.flush();
      return { registered: true as const };
    });
    register(['push.unregister'], async (p: any) => {
      if (!this.stateStore) throw new Error('状态存储尚未初始化');
      const removed = this.stateStore.unregisterPushTokens(p.deviceId);
      await this.stateStore.flush();
      return { unregistered: true as const, removed };
    });
  }

  async stop(): Promise<void> {
    this.stopping = true;
    if (this.attachmentCleanupTimer) {
      clearInterval(this.attachmentCleanupTimer);
      this.attachmentCleanupTimer = null;
    }
    if (this.health) { await this.health.stop(); this.health = null; }
    this.adapter?.stop(); this.adapter = null;
    this.relay?.disconnect(); this.relay = null;
    await this.stateStore?.flush();
    this.attachmentStore = null;
    this.pushService = null;
  }

  getAdapter(): CodexRuntimeAdapter | null { return this.adapter; }
  getRelay(): HostRelayClient | null { return this.relay; }
  getStateStore(): HostStateStore | null { return this.stateStore; }
  getEventCache(): EventCache { return this.eventCache; }
  getRouter(): ProtocolRouter { return this.router; }
  getHealthPort(): number { return this.health?.getPort() ?? 0; }
}
