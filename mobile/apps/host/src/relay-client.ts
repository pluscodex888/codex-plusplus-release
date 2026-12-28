import { EnvelopeSchema, WIRE_VERSION } from '@codex-mobile/protocol';

import {
  SessionCipher,
  SeqReplayGuard,
} from '@codex-mobile/crypto';
import HttpsProxyAgentPackage from 'https-proxy-agent';
import { ProxyAgent } from 'undici';

const HttpsProxyAgentCtor = HttpsProxyAgentPackage as unknown as new (proxy: string) => unknown;

function proxyFor(target: URL): string | undefined {
  const noProxy = process.env.NO_PROXY || process.env.no_proxy || '';
  const hostname = target.hostname.toLowerCase();
  const port = target.port || (target.protocol === 'https:' ? '443' : '80');
  const bypassed = noProxy.split(',').some((raw) => {
    let entry = raw.trim().toLowerCase();
    if (!entry) return false;
    if (entry === '*') return true;
    entry = entry.replace(/^https?:\/\//, '').replace(/\/$/, '');
    const [entryHost, entryPort] = entry.split(':');
    if (entryPort && entryPort !== port) return false;
    const suffix = entryHost.startsWith('.') ? entryHost : `.${entryHost}`;
    return hostname === entryHost.replace(/^\./, '') || hostname.endsWith(suffix);
  });
  if (bypassed) return undefined;

  const secure = target.protocol === 'https:' || target.protocol === 'wss:';
  const value = secure
    ? (process.env.HTTPS_PROXY || process.env.https_proxy
      || process.env.ALL_PROXY || process.env.all_proxy)
    : (process.env.HTTP_PROXY || process.env.http_proxy
      || process.env.ALL_PROXY || process.env.all_proxy);
  return value?.trim() || undefined;
}

function safeRelayError(error: unknown): string {
  const raw = error instanceof Error ? error.message : String(error || 'Relay 连接失败');
  return raw
    .replace(/([?&](?:token|hostToken)=)[^&\s]+/gi, '$1***')
    .replace(/wss?:\/\/[^\s]+/gi, '[relay]')
    .replace(/https?:\/\/[^\s]+/gi, '[relay]')
    .slice(0, 240);
}

export interface HostRelayOptions {
  relayUrl: string;
  hostId: string;
  hostToken: string;
  sessionKey?: CryptoKey;
  reconnectDelayMs?: number;
  heartbeatIntervalMs?: number;
  heartbeatTimeoutMs?: number;
  helloTimeoutMs?: number;
  socketErrorCloseGraceMs?: number;
  maxReconnectDelayMs?: number;
  requireE2EE?: boolean;
  /** 测试或显式部署时覆盖系统代理；空字符串表示强制直连。 */
  proxyUrl?: string;
}

export type RelayTransport = 'direct' | 'proxy';

export interface RelayConnectionDiagnostics {
  connected: boolean;
  sessionReady: boolean;
  proxyConfigured: boolean;
  activeTransport: RelayTransport;
  nextTransport: RelayTransport;
  reconnectAttempts: number;
  nextReconnectAt?: number;
  lastConnectedAt?: number;
  lastDisconnectedAt?: number;
  lastError?: string;
  proxyFallbackCount: number;
}

export interface MobileEnvelope {
  v: 1;
  type: 'request' | 'event' | 'response' | 'error';
  id: string;
  ref?: string;
  action?: string;
  event?: string;
  payload: string;
  seq: number;
  ts: number;
  idempotencyKey?: string;
}

export interface PairingInitResult {
  protocolVersion: 1;
  pairingId: string;
  code: string;
  hostId: string;
  relayUrl: string;
  hostPublicKey: string;
  expiresAt: number;
  expiresIn: number;
}

export interface PairingStatusResult {
  pairingId: string;
  claimed: boolean;
  expired: boolean;
  expiresAt: number;
  deviceId?: string;
  devicePublicKey?: string;
}

export type RelayEvent =
  | { type: 'open' }
  | { type: 'close'; code: number; reason: string }
  | { type: 'error'; error: Error }
  | { type: 'envelope'; envelope: MobileEnvelope }
  | { type: 'paired'; deviceId: string }
  | { type: 'reconnect'; attempt: number }
  | { type: 'message'; data: any };

export class HostRelayClient {
  private wsUrl: string;
  private httpUrl: string;
  private hostId: string;
  private hostToken: string;
  private ws: any = null;
  private connected = false;
  private helloReceived = false;
  private epoch = 0;
  private seqCounter = 0;
  private sessionCipher: SessionCipher | null = null;
  private seqGuard = new SeqReplayGuard();
  private listeners = new Set<(ev: RelayEvent) => void>();
  private pending = new Map<string, {
    resolve: (value: MobileEnvelope) => void;
    reject: (reason: Error) => void;
    timeout: ReturnType<typeof setTimeout>;
  }>();
  private reconnectAttempts = 0;
  private shouldReconnect = true;
  private reconnectTimer: any = null;
  private heartbeatTimer: any = null;
  private heartbeatWatchdogTimer: any = null;
  private helloWatchdogTimer: any = null;
  private socketErrorWatchdogTimer: any = null;
  private reconnectDelayMs: number;
  private maxReconnectDelayMs: number;
  private heartbeatIntervalMs: number;
  private heartbeatTimeoutMs: number;
  private helloTimeoutMs: number;
  private socketErrorCloseGraceMs: number;
  private lastPingAt = 0;
  private requireE2EE: boolean;
  private fetchDispatcher: ProxyAgent | undefined;
  private wsAgent: unknown;
  private proxyUrl: string | undefined;
  private activeTransport: RelayTransport = 'direct';
  private nextTransport: RelayTransport = 'direct';
  private socketTransports = new WeakMap<object, RelayTransport>();
  private nextReconnectAt = 0;
  private lastConnectedAt = 0;
  private lastDisconnectedAt = 0;
  private lastError = '';
  private proxyFallbackCount = 0;

  constructor(opts: HostRelayOptions) {
    const base = opts.relayUrl.replace(/\/$/, '');
    this.wsUrl = base.replace(/^http/, 'ws') + '/ws/host';
    this.httpUrl = base.replace(/^ws/, 'http');
    this.hostId = opts.hostId;
    this.hostToken = opts.hostToken;
    this.reconnectDelayMs = opts.reconnectDelayMs ?? 5000;
    this.maxReconnectDelayMs = opts.maxReconnectDelayMs ?? 30000;
    this.heartbeatIntervalMs = opts.heartbeatIntervalMs ?? 30000;
    this.heartbeatTimeoutMs = opts.heartbeatTimeoutMs ?? 15000;
    this.helloTimeoutMs = opts.helloTimeoutMs ?? 15000;
    this.socketErrorCloseGraceMs = opts.socketErrorCloseGraceMs ?? 500;
    const proxyUrl = opts.proxyUrl === '' ? undefined : (opts.proxyUrl || proxyFor(new URL(this.httpUrl)));
    this.proxyUrl = proxyUrl;
    this.nextTransport = proxyUrl ? 'proxy' : 'direct';
    if (proxyUrl) {
      try {
        this.fetchDispatcher = new ProxyAgent(proxyUrl);
        this.wsAgent = new HttpsProxyAgentCtor(proxyUrl);
        console.log('[relay] using system proxy configuration');
      } catch (error) {
        this.proxyUrl = undefined;
        this.nextTransport = 'direct';
        this.lastError = `代理配置无效，已改用直连：${safeRelayError(error)}`;
        console.warn('[relay] invalid proxy configuration, using direct connection');
      }
    }
    if (opts.sessionKey) {
      this.sessionCipher = new SessionCipher(opts.sessionKey);
    }
    this.requireE2EE = opts.requireE2EE !== false; // 默认 true
  }

  on(fn: (ev: RelayEvent) => void): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  private emit(ev: RelayEvent) {
    for (const fn of this.listeners) {
      try { fn(ev); } catch {}
    }
  }

  setSessionCipher(cipher: SessionCipher): void {
    this.sessionCipher = cipher;
  }

  isSessionReady(): boolean {
    return this.sessionCipher !== null;
  }

  isConnected(): boolean {
    return this.connected && this.helloReceived;
  }

  getEpoch(): number {
    return this.epoch;
  }

  getHostId(): string {
    return this.hostId;
  }

  getCurrentSeq(): number {
    return this.seqCounter;
  }

  getDiagnostics(): RelayConnectionDiagnostics {
    return {
      connected: this.isConnected(),
      sessionReady: this.isSessionReady(),
      proxyConfigured: Boolean(this.proxyUrl),
      activeTransport: this.activeTransport,
      nextTransport: this.nextTransport,
      reconnectAttempts: this.reconnectAttempts,
      nextReconnectAt: this.nextReconnectAt || undefined,
      lastConnectedAt: this.lastConnectedAt || undefined,
      lastDisconnectedAt: this.lastDisconnectedAt || undefined,
      lastError: this.lastError || undefined,
      proxyFallbackCount: this.proxyFallbackCount,
    };
  }

  async initPairing(hostPublicKey: string): Promise<PairingInitResult> {
    const response = await this.relayFetch(`${this.httpUrl}/pair/init`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        protocolVersion: 1,
        hostId: this.hostId,
        hostToken: this.hostToken,
        hostPublicKey,
      }),
    });
    const body = await response.json() as any;
    if (!response.ok) throw new Error(body?.error || `配对初始化失败 (${response.status})`);
    return body as PairingInitResult;
  }

  async getPairingStatus(pairingId: string): Promise<PairingStatusResult> {
    const url = new URL(`${this.httpUrl}/pair/status`);
    url.searchParams.set('pairingId', pairingId);
    url.searchParams.set('hostId', this.hostId);
    url.searchParams.set('token', this.hostToken);
    const response = await this.relayFetch(url);
    const body = await response.json() as any;
    if (!response.ok) throw new Error(body?.error || `查询配对状态失败 (${response.status})`);
    return body as PairingStatusResult;
  }

  private async relayFetch(input: string | URL, init: RequestInit = {}): Promise<Response> {
    if (!this.fetchDispatcher) return fetch(input, init);
    try {
      return await fetch(input, {
        ...init,
        dispatcher: this.fetchDispatcher,
      } as RequestInit & { dispatcher?: ProxyAgent });
    } catch (error) {
      this.proxyFallbackCount++;
      this.lastError = `代理请求失败，已改用直连：${safeRelayError(error)}`;
      console.warn('[relay] proxy request failed, retrying directly');
      return fetch(input, init);
    }
  }

  async connect(): Promise<void> {
    if (this.ws && (this.ws.readyState === 0 || this.ws.readyState === 1)) return;
    this.shouldReconnect = true;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.nextReconnectAt = 0;
    try {
      await this.doConnect();
    } catch (error) {
      const relayError = error instanceof Error ? error : new Error(String(error));
      this.recordDisconnect(this.activeTransport, false, relayError.message);
      this.emit({ type: 'error', error: relayError });
      this.scheduleReconnect();
    }
  }

  private async doConnect(): Promise<void> {
    if (this.ws && (this.ws.readyState === 0 || this.ws.readyState === 1)) return;
    const url = new URL(this.wsUrl);
    url.searchParams.set('hostId', this.hostId);
    url.searchParams.set('token', this.hostToken);

    // Use the ws package even on Node versions that expose a global WebSocket,
    // because the browser-compatible constructor cannot accept a proxy agent.
    const wsMod = await import('ws');
    const WS: any = wsMod.default;
    if (this.ws && (this.ws.readyState === 0 || this.ws.readyState === 1)) return;
    const transport: RelayTransport = this.proxyUrl && this.nextTransport === 'proxy' ? 'proxy' : 'direct';
    this.activeTransport = transport;
    const socket = new WS(
      url.toString(),
      transport === 'proxy' && this.wsAgent ? { agent: this.wsAgent } : undefined,
    );
    this.ws = socket;
    this.socketTransports.set(socket, transport);
    socket.onopen = () => {
      if (this.ws === socket) this.onOpen(socket);
    };
    socket.onclose = (e: any) => {
      if (this.ws === socket) this.onClose(socket, e.code, e.reason?.toString?.() || String(e.reason || ''));
    };
    socket.onerror = () => {
      if (this.ws === socket) this.onSocketError(socket, new Error('Relay WebSocket 错误'));
    };
    socket.onmessage = (e: any) => {
      if (this.ws === socket) void this.onMsg(socket, e.data?.toString?.() || String(e.data));
    };
  }

  disconnect(code = 1000, reason = 'normal'): void {
    this.shouldReconnect = false;
    const socket = this.ws;
    const wasActive = Boolean(socket || this.connected || this.helloReceived);
    this.ws = null;
    this.stopHeartbeat();
    this.stopHelloWatchdog();
    this.stopSocketErrorWatchdog();
    if (this.reconnectTimer) { clearTimeout(this.reconnectTimer); this.reconnectTimer = null; }
    this.nextReconnectAt = 0;
    if (socket) try { socket.close(code, reason); } catch {}
    this.rejectPending('Relay连接已断开');
    this.connected = false;
    this.helloReceived = false;
    if (wasActive) this.lastDisconnectedAt = Date.now();
    if (wasActive) this.emit({ type: 'close', code, reason });
  }

  async reconnectNow(): Promise<void> {
    if (this.isConnected()) return;
    this.shouldReconnect = true;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.nextReconnectAt = 0;
    const socket = this.ws;
    const wasActive = Boolean(socket || this.connected || this.helloReceived);
    this.ws = null;
    this.connected = false;
    this.helloReceived = false;
    this.stopHeartbeat();
    this.stopHelloWatchdog();
    this.stopSocketErrorWatchdog();
    this.rejectPending('Relay 正在手动重连');
    if (socket) try { socket.close(4004, 'manual reconnect'); } catch {}
    if (wasActive) {
      this.lastDisconnectedAt = Date.now();
      this.emit({ type: 'close', code: 4004, reason: 'manual reconnect' });
    }
    await this.connect();
  }

  private onOpen(socket: any): void {
    this.connected = true;
    this.helloReceived = false;
    this.startHelloWatchdog(socket);
    this.sendHello(socket);
  }

  private onClose(socket: any, code: number, reason: string): void {
    if (this.ws !== socket) return;
    const hadHello = this.helloReceived;
    const transport = this.transportFor(socket);
    this.ws = null;
    this.connected = false;
    this.helloReceived = false;
    this.stopHeartbeat();
    this.stopHelloWatchdog();
    this.stopSocketErrorWatchdog();
    this.rejectPending(`Relay连接已断开: ${reason || `代码 ${code}`}`);
    this.recordDisconnect(transport, hadHello, reason || `关闭代码 ${code}`);
    this.emit({ type: 'close', code, reason });
    if (this.shouldReconnect) this.scheduleReconnect();
  }

  private onSocketError(socket: any, error: Error): void {
    if (this.ws !== socket || this.socketErrorWatchdogTimer) return;
    // ws/OS 通常会在 error 后补发包含真实 code/reason 的 close。
    // 短暂等待 close；若未到达，再主动回收并重连。
    this.lastError = safeRelayError(error);
    this.emit({ type: 'error', error });
    this.socketErrorWatchdogTimer = setTimeout(() => {
      this.socketErrorWatchdogTimer = null;
      if (this.ws === socket) this.failSocket(socket, error, 4002, false);
    }, this.socketErrorCloseGraceMs);
  }

  private failSocket(socket: any, error: Error, code: number, emitError = true): void {
    if (this.ws !== socket) return;
    const hadHello = this.helloReceived;
    const transport = this.transportFor(socket);
    this.ws = null;
    this.connected = false;
    this.helloReceived = false;
    this.stopHeartbeat();
    this.stopHelloWatchdog();
    this.stopSocketErrorWatchdog();
    this.rejectPending(error.message);
    this.recordDisconnect(transport, hadHello, error.message);
    if (emitError) this.emit({ type: 'error', error });
    this.emit({ type: 'close', code, reason: error.message });
    try { socket.close(code, error.message); } catch {}
    if (this.shouldReconnect) this.scheduleReconnect();
  }

  private transportFor(socket: any): RelayTransport {
    return socket && typeof socket === 'object'
      ? (this.socketTransports.get(socket) || this.activeTransport)
      : this.activeTransport;
  }

  private recordDisconnect(transport: RelayTransport, hadHello: boolean, reason: string): void {
    this.lastDisconnectedAt = Date.now();
    this.lastError = safeRelayError(reason);
    if (!this.proxyUrl) {
      this.nextTransport = 'direct';
      return;
    }
    if (hadHello) {
      // 已经稳定握手过的链路优先原路重试；只有该尝试失败后才切换。
      this.nextTransport = transport;
      return;
    }
    this.nextTransport = transport === 'proxy' ? 'direct' : 'proxy';
    if (transport === 'proxy') this.proxyFallbackCount++;
  }

  private rejectPending(reason: string): void {
    for (const pending of this.pending.values()) {
      clearTimeout(pending.timeout);
      pending.reject(new Error(reason));
    }
    this.pending.clear();
  }

  private scheduleReconnect(): void {
    if (!this.shouldReconnect || this.reconnectTimer) return;
    this.reconnectAttempts++;
    const delay = Math.min(
      this.reconnectDelayMs * Math.pow(2, this.reconnectAttempts - 1),
      this.maxReconnectDelayMs,
    );
    this.nextReconnectAt = Date.now() + delay;
    this.emit({ type: 'reconnect', attempt: this.reconnectAttempts });
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      this.nextReconnectAt = 0;
      void this.doConnect().catch((error) => {
        const relayError = error instanceof Error ? error : new Error(String(error));
        this.recordDisconnect(this.activeTransport, false, relayError.message);
        this.emit({ type: 'error', error: relayError });
        this.scheduleReconnect();
      });
    }, delay);
  }

  private sendHello(socket: any): void {
    if (!this.sendRaw({
      v: WIRE_VERSION,
      type: 'hello',
      role: 'host',
      id: this.hostId,
      epoch: this.epoch,
      maxSeq: this.seqCounter,
      ts: Date.now(),
    }, socket)) {
      this.failSocket(socket, new Error('发送 Relay 握手失败'), 4003);
    }
  }

  private startHelloWatchdog(socket: any): void {
    this.stopHelloWatchdog();
    this.helloWatchdogTimer = setTimeout(() => {
      this.helloWatchdogTimer = null;
      if (this.ws === socket && !this.helloReceived) {
        this.failSocket(socket, new Error('等待 Relay 握手超时，正在重连'), 4001);
      }
    }, this.helloTimeoutMs);
  }

  private stopHelloWatchdog(): void {
    if (this.helloWatchdogTimer) {
      clearTimeout(this.helloWatchdogTimer);
      this.helloWatchdogTimer = null;
    }
  }

  private stopSocketErrorWatchdog(): void {
    if (this.socketErrorWatchdogTimer) {
      clearTimeout(this.socketErrorWatchdogTimer);
      this.socketErrorWatchdogTimer = null;
    }
  }

  private startHeartbeat(socket: any): void {
    this.stopHeartbeat();
    this.sendHeartbeat(socket);
    this.heartbeatTimer = setInterval(() => this.sendHeartbeat(socket), this.heartbeatIntervalMs);
  }

  private sendHeartbeat(socket: any): void {
    if (this.ws !== socket || !this.connected || !this.helloReceived || socket.readyState !== 1) return;
    if (this.heartbeatWatchdogTimer) return;
    this.lastPingAt = Date.now();
    if (!this.sendRaw({
      v: WIRE_VERSION, type: 'heartbeat', heartbeatType: 'ping', ts: this.lastPingAt,
    }, socket)) {
      this.failSocket(socket, new Error('发送 Relay 心跳失败，正在重连'), 4003);
      return;
    }
    this.heartbeatWatchdogTimer = setTimeout(() => {
      this.heartbeatWatchdogTimer = null;
      if (this.ws === socket) {
        this.failSocket(socket, new Error('Relay 心跳超时，正在重连'), 4000);
      }
    }, this.heartbeatTimeoutMs);
  }

  private stopHeartbeat(): void {
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
    if (this.heartbeatWatchdogTimer) {
      clearTimeout(this.heartbeatWatchdogTimer);
      this.heartbeatWatchdogTimer = null;
    }
    this.lastPingAt = 0;
  }

  private sendRaw(obj: any, socket: any = this.ws): boolean {
    if (this.ws !== socket || !socket || !this.connected || socket.readyState !== 1) return false;
    try {
      socket.send(JSON.stringify(obj));
      return true;
    } catch {
      return false;
    }
  }

  private async onMsg(socket: any, raw: string): Promise<void> {
    if (this.ws !== socket) return;
    let frame: any;
    try { frame = JSON.parse(raw); } catch { return; }
    if (frame.v !== WIRE_VERSION) return;

    switch (frame.type) {
      case 'hello': {
        const wasConnected = this.helloReceived;
        // 先恢复 Host 历史出站序列高水位，再对上层报告连接可用。
        // 进程重启后的首条响应因此不会被当成旧序列。
        this.seqCounter = Math.max(this.seqCounter, Number(frame.maxSeq) || 0);
        this.helloReceived = true;
        this.activeTransport = this.transportFor(socket);
        this.nextTransport = this.activeTransport;
        this.reconnectAttempts = 0;
        this.nextReconnectAt = 0;
        this.lastConnectedAt = Date.now();
        this.lastError = '';
        this.epoch = frame.epoch ?? 0;
        this.stopHelloWatchdog();
        this.startHeartbeat(socket);
        if (!wasConnected) {
          this.emit({ type: 'open' });
        }
        break;
      }
      case 'heartbeat':
        if (frame.heartbeatType === 'ping') {
          this.sendRaw({ v: WIRE_VERSION, type: 'heartbeat', heartbeatType: 'pong', ts: Date.now() }, socket);
        } else if (frame.heartbeatType === 'pong') {
          if (this.heartbeatWatchdogTimer) {
            clearTimeout(this.heartbeatWatchdogTimer);
            this.heartbeatWatchdogTimer = null;
          }
        }
        break;
      case 'ack':
        // Relay 使用 ACK 清理另一端尚未确认的密文队列；客户端无需额外处理。
        break;
      case 'message':
        this.handleMessage(frame);
        break;
    }
  }

  private async handleMessage(frame: any): Promise<void> {
    // 强制 E2EE：没有会话密钥时丢弃业务消息
    if (this.requireE2EE && !this.sessionCipher) {
      console.warn('[protocol] ignored encrypted message without session cipher', {
        direction: 'mobile->host',
        seq: frame?.seq,
        payloadLength: typeof frame?.payload === 'string' ? frame.payload.length : 0,
      });
      return;
    }
    this.emit({ type: 'message', data: frame });
    // 尝试解析 envelope
    try {
      let plain: string;
      if (this.sessionCipher) {
        plain = await this.sessionCipher.decrypt(frame.payload, frame.seq, 'host');
        const chk = this.seqGuard.check(frame.seq);
        if (chk === 'replay') {
          this.sendAck(frame.seq);
          return;
        }
        this.seqGuard.mark(frame.seq);
      } else {
        // 仅当 requireE2EE=false 时才走明文分支（测试用）
        plain = frame.payload;
      }
      const env = this.parseEnvelope(JSON.parse(plain));
      if ((env.type === 'response' || env.type === 'error') && env.ref) {
        const pending = this.pending.get(env.ref);
        if (pending) {
          clearTimeout(pending.timeout);
          this.pending.delete(env.ref);
          if (env.type === 'error') pending.reject(new Error(env.payload));
          else pending.resolve(env);
        }
      }
      this.emit({ type: 'envelope', envelope: env });
      this.sendAck(frame.seq);
    } catch (error) {
      console.warn('[protocol] inbound message rejected', {
        direction: 'mobile->host',
        seq: frame?.seq,
        payloadLength: typeof frame?.payload === 'string' ? frame.payload.length : 0,
        error: error instanceof Error ? error.message : String(error),
      });
    }
  }

  private sendAck(seq: number): void {
    if (!this.connected || !this.helloReceived) return;
    this.sendRaw({
      v: WIRE_VERSION,
      type: 'ack',
      ackSeq: seq,
      ts: Date.now(),
    });
  }

  private parseEnvelope(value: any): MobileEnvelope {
    const parsed = EnvelopeSchema.safeParse(value);
    if (!parsed.success) throw new Error('无效的 Mobile Protocol v1 信封');
    return parsed.data as MobileEnvelope;
  }

  private newId(): string {
    return globalThis.crypto?.randomUUID?.() ??
      `msg-${Date.now()}-${Math.random().toString(36).slice(2)}`;
  }

  private async sendEnvelope(env: MobileEnvelope): Promise<void> {
    if (!this.isConnected()) throw new Error('Relay未连接');
    if (this.requireE2EE && !this.sessionCipher) {
      throw new Error('会话密钥未建立，无法发送消息');
    }
    const plain = JSON.stringify(env);
    const body = this.sessionCipher
      ? await this.sessionCipher.encrypt(plain, env.seq, 'mobile')
      : plain;
    this.sendRaw({
      v: WIRE_VERSION,
      type: 'message',
      seq: env.seq,
      payload: body,
      ts: env.ts,
    });
  }

  async sendEvent(event: string, payload: any): Promise<void> {
    const seq = ++this.seqCounter;
    await this.sendEnvelope({
      v: 1,
      type: 'event',
      id: this.newId(),
      event,
      payload: typeof payload === 'string' ? payload : JSON.stringify(payload),
      seq,
      ts: Date.now(),
    });
  }

  async sendResponse(ref: string, payload: any, error?: Error | string): Promise<void> {
    const seq = ++this.seqCounter;
    await this.sendEnvelope({
      v: 1,
      type: error ? 'error' : 'response',
      id: this.newId(),
      ref,
      payload: error
        ? (typeof error === 'string' ? error : error.message)
        : (typeof payload === 'string' ? payload : JSON.stringify(payload)),
      seq,
      ts: Date.now(),
    });
  }

  async sendRequest(action: string, params: any = {}, timeout = 30000): Promise<MobileEnvelope> {
    const id = this.newId();
    const seq = ++this.seqCounter;
    const env: MobileEnvelope = {
      v: 1,
      type: 'request',
      id,
      action,
      payload: typeof params === 'string' ? params : JSON.stringify(params),
      seq,
      ts: Date.now(),
    };
    return new Promise<MobileEnvelope>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error('请求超时'));
      }, timeout);
      this.pending.set(id, { resolve, reject, timeout: timer });
      this.sendEnvelope(env).catch((error) => {
        clearTimeout(timer);
        this.pending.delete(id);
        reject(error instanceof Error ? error : new Error(String(error)));
      });
    });
  }
}
