import { ProxyAgent } from 'undici';
import type { HostPushRegistration } from './state-store.js';

export type PushEvent =
  | 'turn.completed'
  | 'turn.failed'
  | 'approval.requested'
  | 'user_input.requested';

const PUSH_CONTENT: Record<PushEvent, { title: string; body: string }> = {
  'turn.completed': { title: 'Codex 任务已完成', body: '打开 App 查看结果' },
  'turn.failed': { title: 'Codex 任务执行失败', body: '打开 App 查看状态' },
  'approval.requested': { title: 'Codex 需要你的确认', body: '打开 App 处理授权请求' },
  'user_input.requested': { title: 'Codex 等待你的回答', body: '打开 App 回答项目问题' },
};

export interface PushServiceOptions {
  enabled?: boolean;
  expoEndpoint?: string;
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
}

function proxyFor(target: URL): string | undefined {
  const noProxy = process.env.NO_PROXY || process.env.no_proxy || '';
  const hostname = target.hostname.toLowerCase();
  const bypassed = noProxy.split(',').some((raw) => {
    const entry = raw.trim().toLowerCase().replace(/^https?:\/\//, '').replace(/\/$/, '');
    if (!entry) return false;
    if (entry === '*') return true;
    const host = entry.split(':')[0].replace(/^\./, '');
    return hostname === host || hostname.endsWith(`.${host}`);
  });
  if (bypassed) return undefined;
  return (
    process.env.HTTPS_PROXY || process.env.https_proxy
    || process.env.ALL_PROXY || process.env.all_proxy
  )?.trim() || undefined;
}

export class PushService {
  private enabled: boolean;
  private endpoint: string;
  private timeoutMs: number;
  private fetchImpl: typeof fetch;
  private dispatcher: ProxyAgent | undefined;

  constructor(options: PushServiceOptions = {}) {
    this.enabled = options.enabled !== false;
    this.endpoint = options.expoEndpoint || 'https://exp.host/--/api/v2/push/send';
    this.timeoutMs = options.timeoutMs ?? 10000;
    this.fetchImpl = options.fetchImpl || fetch;
    if (!options.fetchImpl) {
      const proxy = proxyFor(new URL(this.endpoint));
      if (proxy) this.dispatcher = new ProxyAgent(proxy);
    }
  }

  supports(event: string): event is PushEvent {
    return event in PUSH_CONTENT;
  }

  async send(
    event: string,
    registrations: HostPushRegistration[],
    metadata?: { threadId?: string },
  ): Promise<{ attempted: number; accepted: number }> {
    if (!this.enabled || !this.supports(event)) return { attempted: 0, accepted: 0 };
    const tokens = Array.from(new Set(
      registrations
        .filter((item) => item.platform === 'expo' && item.token.trim())
        .map((item) => item.token.trim()),
    ));
    if (tokens.length === 0) return { attempted: 0, accepted: 0 };

    const content = PUSH_CONTENT[event];
    const threadId = metadata?.threadId?.trim();
    const safeThreadId = threadId && threadId.length <= 128 ? threadId : undefined;
    const data = {
      event,
      ...(safeThreadId ? { threadId: safeThreadId } : {}),
    };
    const messages = tokens.map((token) => ({
      to: token,
      title: content.title,
      body: content.body,
      sound: 'default',
      priority: 'high',
      channelId: 'codex-tasks',
      data,
    }));
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), this.timeoutMs);
    timeout.unref?.();
    try {
      const response = await this.fetchImpl(this.endpoint, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Accept: 'application/json',
          'Accept-Encoding': 'gzip, deflate',
        },
        body: JSON.stringify(messages),
        signal: controller.signal,
        ...(this.dispatcher ? { dispatcher: this.dispatcher } : {}),
      } as RequestInit & { dispatcher?: ProxyAgent });
      if (!response.ok) throw new Error(`Expo Push HTTP ${response.status}`);
      const result = await response.json() as { data?: Array<{ status?: string }> };
      const accepted = Array.isArray(result.data)
        ? result.data.filter((item) => item?.status === 'ok').length
        : 0;
      return { attempted: messages.length, accepted };
    } finally {
      clearTimeout(timeout);
    }
  }
}
