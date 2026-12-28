import * as fs from 'fs';
import * as path from 'path';

export interface HostStateThread {
  threadId: string;
  providerId?: string;
  title: string;
  createdAt: number;
  updatedAt: number;
  archived: boolean;
  archivedAt?: number;
}

export interface HostActiveTurn {
  threadId: string;
  turnId: string;
  providerId?: string;
}

export interface HostPushRegistration {
  token: string;
  platform: 'apns' | 'fcm' | 'expo';
  deviceId?: string;
  registeredAt: number;
  updatedAt: number;
}

export interface HostState {
  paired: boolean;
  deviceId?: string;
  deviceName?: string;
  devicePublicKey?: string;
  relayUrl?: string;
  hostToken?: string;
  hostPrivateKey?: string;
  hostPublicKey?: string;
  pairingId?: string;
  lastSeq: number;
  lastAckSeq: number;
  connectionEpoch: number;
  pairingCode?: string;
  pairingExpiresAt?: number;
  threads: HostStateThread[];
  pushRegistrations: HostPushRegistration[];
  activeTurn?: HostActiveTurn;
  /** Default model for newly dispatched turns. Thread-specific choices win. */
  defaultModel?: string;
  defaultReasoningEffort?: 'low' | 'medium' | 'high' | 'xhigh';
  /** Monotonic CAS revision for the terminal default model preference. */
  modelRevision: number;
  createdAt: number;
  updatedAt: number;
}

export class HostStateStore {
  private filePath: string;
  private state: HostState;
  private dirty = false;

  constructor(filePath: string) {
    this.filePath = filePath;
    this.state = this.defaultState();
  }

  private defaultState(): HostState {
    const now = Date.now();
    return {
      paired: false,
      lastSeq: 0,
      lastAckSeq: 0,
      connectionEpoch: 0,
      threads: [],
      pushRegistrations: [],
      modelRevision: 1,
      createdAt: now,
      updatedAt: now,
    };
  }

  async load(): Promise<void> {
    try {
      const dir = path.dirname(this.filePath);
      if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true });
      if (fs.existsSync(this.filePath)) {
        const raw = fs.readFileSync(this.filePath, 'utf-8');
        const parsed = JSON.parse(raw);
        this.state = { ...this.defaultState(), ...parsed };
        // Ensure threads array is always present
        if (!Array.isArray(this.state.threads)) this.state.threads = [];
        if (!Array.isArray(this.state.pushRegistrations)) this.state.pushRegistrations = [];
        if (!Number.isSafeInteger(this.state.modelRevision) || this.state.modelRevision < 1) {
          this.state.modelRevision = 1;
        }
        this.dirty = false;
      } else {
        // Create initial file
        this.dirty = true;
        await this.flush();
      }
    } catch (e) {
      console.warn('load state failed:', e);
      this.state = this.defaultState();
    }
  }

  getState(): HostState {
    return JSON.parse(JSON.stringify(this.state));
  }

  private markDirty(): void {
    this.dirty = true;
    this.state.updatedAt = Date.now();
  }

  async flush(): Promise<void> {
    if (!this.dirty) return;
    try {
      const dir = path.dirname(this.filePath);
      if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true });
      fs.writeFileSync(this.filePath, JSON.stringify(this.state, null, 2), 'utf-8');
      this.dirty = false;
    } catch (e) {
      console.error('flush state failed:', e);
      throw e;
    }
  }

  setPaired(paired: boolean, deviceId?: string, deviceName?: string): void {
    this.state.paired = paired;
    if (deviceId) this.state.deviceId = deviceId;
    if (deviceName) this.state.deviceName = deviceName;
    this.markDirty();
  }

  setRelayCredentials(hostToken: string, relayUrl: string): void {
    this.state.hostToken = hostToken;
    this.state.relayUrl = relayUrl;
    this.markDirty();
  }

  setHostKeyPair(privateKey: string, publicKey: string): void {
    this.state.hostPrivateKey = privateKey;
    this.state.hostPublicKey = publicKey;
    this.markDirty();
  }

  setPairedDevice(deviceId: string, devicePublicKey: string): void {
    this.state.paired = true;
    this.state.deviceId = deviceId;
    this.state.devicePublicKey = devicePublicKey;
    delete this.state.pairingId;
    delete this.state.pairingCode;
    delete this.state.pairingExpiresAt;
    this.markDirty();
  }

  setPairingSession(pairingId: string, code: string, expiresAt: number): void {
    this.state.pairingId = pairingId;
    this.state.pairingCode = code;
    this.state.pairingExpiresAt = expiresAt;
    this.markDirty();
  }

  setPairingCode(code: string, expiresAt: number): void {
    this.state.pairingCode = code;
    this.state.pairingExpiresAt = expiresAt;
    this.markDirty();
  }

  clearPairingCode(): void {
    delete this.state.pairingCode;
    delete this.state.pairingExpiresAt;
    this.markDirty();
  }

  resetPairing(): void {
    this.state.paired = false;
    delete this.state.deviceId;
    delete this.state.deviceName;
    delete this.state.devicePublicKey;
    delete this.state.pairingId;
    delete this.state.pairingCode;
    delete this.state.pairingExpiresAt;
    delete this.state.hostPrivateKey;
    delete this.state.hostPublicKey;
    this.state.pushRegistrations = [];
    this.state.lastSeq = 0;
    this.state.lastAckSeq = 0;
    this.state.connectionEpoch = 0;
    this.markDirty();
  }

  getLastSeq(): number {
    return this.state.lastSeq;
  }

  setLastSeq(seq: number): void {
    if (seq > this.state.lastSeq) {
      this.state.lastSeq = seq;
      this.markDirty();
    }
  }

  setLastAckSeq(seq: number): void {
    if (seq > this.state.lastAckSeq) {
      this.state.lastAckSeq = seq;
      this.markDirty();
    }
  }

  setConnectionEpoch(epoch: number): void {
    this.state.connectionEpoch = epoch;
    this.markDirty();
  }

  setRelayUrl(url: string): void {
    this.state.relayUrl = url;
    this.markDirty();
  }

  getModelPreference(): {
    model: string | null;
    reasoningEffort?: 'low' | 'medium' | 'high' | 'xhigh';
    revision: number;
  } {
    return {
      model: typeof this.state.defaultModel === 'string' && this.state.defaultModel.trim()
        ? this.state.defaultModel.trim()
        : null,
      ...(this.state.defaultReasoningEffort
        ? { reasoningEffort: this.state.defaultReasoningEffort }
        : {}),
      revision: this.state.modelRevision,
    };
  }

  setModelPreference(
    model: string,
    expectedRevision: number,
    reasoningEffort?: 'low' | 'medium' | 'high' | 'xhigh',
  ): void {
    if (!Number.isSafeInteger(expectedRevision) || expectedRevision !== this.state.modelRevision) {
      throw new Error('MODEL_REVISION_CONFLICT');
    }
    const normalized = model.trim();
    if (!normalized) throw new Error('MODEL_INVALID');
    this.state.defaultModel = normalized;
    if (reasoningEffort) this.state.defaultReasoningEffort = reasoningEffort;
    else delete this.state.defaultReasoningEffort;
    this.state.modelRevision += 1;
    this.markDirty();
  }

  registerPushToken(input: { token: string; platform: HostPushRegistration['platform']; deviceId?: string }): void {
    const now = Date.now();
    const token = input.token.trim();
    const index = this.state.pushRegistrations.findIndex((item) => (
      item.token === token
      || Boolean(input.deviceId && item.deviceId === input.deviceId && item.platform === input.platform)
    ));
    const previous = index >= 0 ? this.state.pushRegistrations[index] : undefined;
    const registration: HostPushRegistration = {
      token,
      platform: input.platform,
      deviceId: input.deviceId,
      registeredAt: previous?.registeredAt ?? now,
      updatedAt: now,
    };
    if (index >= 0) this.state.pushRegistrations[index] = registration;
    else this.state.pushRegistrations.push(registration);
    this.markDirty();
  }

  unregisterPushTokens(deviceId: string): number {
    const before = this.state.pushRegistrations.length;
    this.state.pushRegistrations = this.state.pushRegistrations.filter((item) => item.deviceId !== deviceId);
    const removed = before - this.state.pushRegistrations.length;
    if (removed > 0) this.markDirty();
    return removed;
  }

  upsertThread(thread: HostStateThread): void {
    const provider = thread.providerId?.trim() || 'unknown';
    const idx = this.state.threads.findIndex(t =>
      t.threadId === thread.threadId && (t.providerId?.trim() || 'unknown') === provider,
    );
    if (idx >= 0) {
      this.state.threads[idx] = { ...this.state.threads[idx], ...thread };
    } else {
      this.state.threads.unshift(thread);
    }
    this.markDirty();
  }

  archiveThread(threadId: string, archivedAt: number, providerId?: string): void {
    const provider = providerId?.trim() || 'unknown';
    const t = this.state.threads.find(t =>
      t.threadId === threadId && (t.providerId?.trim() || 'unknown') === provider,
    );
    if (t) {
      t.archived = true;
      t.archivedAt = archivedAt;
      t.updatedAt = archivedAt;
      this.markDirty();
    }
  }

  setActiveTurn(threadId: string, turnId: string, providerId?: string): void {
    this.state.activeTurn = { threadId, turnId, ...(providerId?.trim() ? { providerId: providerId.trim() } : {}) };
    this.markDirty();
  }

  clearActiveTurn(): void {
    delete this.state.activeTurn;
    this.markDirty();
  }

  reset(): void {
    this.state = this.defaultState();
    this.markDirty();
  }

  getFilePath(): string {
    return this.filePath;
  }
}
