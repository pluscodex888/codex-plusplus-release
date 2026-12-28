import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { Agent, ProxyAgent, type Dispatcher } from 'undici';

const execFileAsync = promisify(execFile);
const INTERNET_SETTINGS = 'HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Internet Settings';
const CONNECT_CODES = new Set([
  'UND_ERR_CONNECT_TIMEOUT', 'ECONNREFUSED', 'ENETUNREACH', 'EHOSTUNREACH',
  'ENOTFOUND', 'EAI_AGAIN',
]);

export interface ProxySettings {
  enabled: boolean;
  server: string;
  bypass: string;
}

export function parseWindowsProxySettings(output: string): ProxySettings {
  const value = (name: string): string => output.split(/\r?\n/)
    .map(line => line.match(/^\s*(\S+)\s+REG_\S+\s+(.*?)\s*$/))
    .find(parts => parts?.[1] === name)?.[2] ?? '';
  return { enabled: Number(value('ProxyEnable')) === 1,
    server: value('ProxyServer'), bypass: value('ProxyOverride') };
}

function bypasses(url: URL, list: string): boolean {
  const host = url.hostname.toLowerCase().replace(/^\[|\]$/g, '');
  if (host === 'localhost' || host === '::1' || /^127\./.test(host)) return true;
  return list.split(/[;,]/).some(raw => {
    let entry = raw.trim().toLowerCase();
    if (!entry) return false;
    if (entry === '<local>') return !host.includes('.') && !host.includes(':');
    if (entry === '*') return true;
    const port = entry.match(/:(\d+)$/);
    if (port) {
      if (port[1] !== (url.port || (url.protocol === 'https:' ? '443' : '80'))) return false;
      entry = entry.slice(0, -port[0].length);
    }
    if (entry.startsWith('.')) return host === entry.slice(1) || host.endsWith(entry);
    const pattern = entry.split('*').map(part => part.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('.*');
    return new RegExp(`^${pattern}$`).test(host);
  });
}

export function selectProxy(url: URL, settings: ProxySettings | undefined,
  env: NodeJS.ProcessEnv): string | undefined {
  if (bypasses(url, env.NO_PROXY ?? env.no_proxy ?? '')) return undefined;
  const environment = url.protocol === 'https:'
    ? env.HTTPS_PROXY || env.https_proxy || env.ALL_PROXY || env.all_proxy
    : env.HTTP_PROXY || env.http_proxy || env.ALL_PROXY || env.all_proxy;
  let proxy = environment?.trim();
  if (!proxy && settings?.enabled && !bypasses(url, settings.bypass)) {
    const server = settings.server.trim();
    proxy = server.includes('=') ? server.split(';').map(part => part.trim())
      .find(part => part.startsWith(`${url.protocol.slice(0, -1)}=`))?.split('=').slice(1).join('=')
      : server;
  }
  if (!proxy) return undefined;
  const parsed = new URL(proxy.includes('://') ? proxy : `http://${proxy}`);
  if (!['http:', 'https:'].includes(parsed.protocol)) return undefined;
  return parsed.href;
}

export function isPreconnectFailure(error: unknown): boolean {
  return preconnectFailureCode(error) !== undefined;
}

// Only return fixed transport codes, never messages, URLs or credentials.
export function preconnectFailureCode(error: unknown): string | undefined {
  let current = error;
  for (let depth = 0; current && typeof current === 'object' && depth < 5; depth++) {
    const item = current as { code?: string; syscall?: string; cause?: unknown };
    if (CONNECT_CODES.has(item.code ?? '')) return item.code;
    if (item.code === 'ETIMEDOUT' && item.syscall === 'connect') return 'ETIMEDOUT';
    current = item.cause;
  }
  return undefined;
}

async function readWindowsSettings(): Promise<ProxySettings | undefined> {
  if (process.platform !== 'win32') return undefined;
  // Read the desktop user's settings; never edit registry or launch a visible shell.
  try {
    const { stdout } = await execFileAsync('reg.exe', ['query', INTERNET_SETTINGS], {
      windowsHide: true, timeout: 2000, maxBuffer: 64 * 1024,
    });
    return parseWindowsProxySettings(stdout);
  } catch { return undefined; }
}

export function createAnswerNetworkFetch(options: {
  fetcher?: typeof fetch;
  readSettings?: () => Promise<ProxySettings | undefined>;
  env?: NodeJS.ProcessEnv;
  directDispatcher?: Dispatcher;
  createProxyDispatcher?: (url: string) => Dispatcher;
} = {}): typeof fetch {
  const fetcher = options.fetcher ?? fetch;
  // Leave time within the lifecycle's ten-second deadline for one proxy attempt.
  const direct = options.directDispatcher ?? new Agent({ connect: { timeout: 3000 } });
  let cachedProxy: { url: string; dispatcher: Dispatcher } | undefined;
  return async (input, init) => {
    const request = init as (RequestInit & { dispatcher?: Dispatcher }) | undefined;
    try { return await fetcher(input, { ...request, dispatcher: direct } as RequestInit); }
    catch (error) {
      if (init?.signal?.aborted || !isPreconnectFailure(error)) throw error;
      // Lifecycle sends only immutable JSON strings or no body, never streams.
      if (init?.body != null && typeof init.body !== 'string') throw error;
      const url = new URL(typeof input === 'string' || input instanceof URL ? input : input.url);
      const settings = await (options.readSettings ?? readWindowsSettings)();
      if (init?.signal?.aborted) throw error;
      const proxy = selectProxy(url, settings, options.env ?? process.env);
      if (!proxy) throw error;
      if (cachedProxy?.url !== proxy) {
        void cachedProxy?.dispatcher.close().catch(() => {});
        cachedProxy = { url: proxy, dispatcher: (options.createProxyDispatcher ?? (value => new ProxyAgent(value)))(proxy) };
      }
      return fetcher(input, { ...request, dispatcher: cachedProxy.dispatcher } as RequestInit);
    }
  };
}

export const answerNetworkFetch = createAnswerNetworkFetch();
