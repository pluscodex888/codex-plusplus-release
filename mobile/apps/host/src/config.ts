import * as fs from 'fs';
import * as path from 'path';
import * as os from 'os';

export interface HostConfig {
  relayUrl: string;
  hostId: string;
  hostToken: string;
  dataDir: string;
  healthPort: number;
  codexCommand?: string;
  codexArgs?: string[];
  codexCwd?: string;
  codexApprovalPolicy?: 'untrusted' | 'on-request' | 'never';
  codexSandbox?: 'read-only' | 'workspace-write' | 'danger-full-access';
  pushEnabled?: boolean;
  expoPushEndpoint?: string;
  useMockAdapter?: boolean;
}

function expandHome(value?: string): string | undefined {
  if (!value) return value;
  if (value === '~') return os.homedir();
  if (value.startsWith('~/') || value.startsWith('~\\')) {
    return path.join(os.homedir(), value.slice(2));
  }
  return value;
}

function normalizeConfig(config: HostConfig): HostConfig {
  return {
    ...config,
    dataDir: expandHome(config.dataDir) || path.join(os.homedir(), '.codex-mobile-host'),
    codexCwd: expandHome(config.codexCwd),
  };
}

export function loadConfig(configPath?: string): HostConfig {
  const defaults: HostConfig = {
    relayUrl: process.env.RELAY_URL || '',
    hostId: process.env.HOST_ID || ('host-' + os.hostname().toLowerCase().replace(/[^a-z0-9]/g, '-')),
    hostToken: process.env.HOST_TOKEN || '',
    dataDir: process.env.HOST_DATA_DIR || path.join(os.homedir(), '.codex-mobile-host'),
    healthPort: parseInt(process.env.HEALTH_PORT || '8788', 10),
    codexApprovalPolicy: (process.env.CODEX_APPROVAL_POLICY as HostConfig['codexApprovalPolicy']) || 'on-request',
    codexSandbox: (process.env.CODEX_SANDBOX as HostConfig['codexSandbox']) || 'workspace-write',
    pushEnabled: process.env.PUSH_ENABLED !== '0',
    expoPushEndpoint: process.env.EXPO_PUSH_ENDPOINT || 'https://exp.host/--/api/v2/push/send',
    useMockAdapter: process.env.USE_MOCK_ADAPTER === '1',
  };

  if (configPath && fs.existsSync(configPath)) {
    try {
      const text = fs.readFileSync(configPath, 'utf-8').replace(/^\uFEFF/, '');
      const parsed = JSON.parse(text);
      return normalizeConfig({ ...defaults, ...parsed });
    } catch (e) {
      console.warn('config parse failed:', e);
    }
  }

  return normalizeConfig(defaults);
}
