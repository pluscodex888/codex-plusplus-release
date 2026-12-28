import * as http from 'http';
import { HOST_VERSION } from './version.js';
import type { RelayConnectionDiagnostics } from './relay-client.js';

export interface HealthInfo {
  status: 'ok' | 'degraded' | 'down';
  uptimeMs: number;
  relayConnected: boolean;
  codexReady: boolean;
  version: string;
  relay?: RelayConnectionDiagnostics;
}

export interface HealthStatusSnapshot {
  relayConnected: boolean;
  codexReady: boolean;
  relay?: RelayConnectionDiagnostics;
}

export interface HealthActions {
  reconnectRelay?: () => Promise<void>;
}

export class HealthServer {
  private server: http.Server | null = null;
  private port: number;
  private startedAt = Date.now();
  private getStatus: () => HealthStatusSnapshot;
  private actions: HealthActions;

  constructor(port: number, getStatus: () => HealthStatusSnapshot, actions: HealthActions = {}) {
    this.port = port;
    this.getStatus = getStatus;
    this.actions = actions;
  }

  getPort(): number {
    if (!this.server) return 0;
    const addr = this.server.address();
    if (!addr || typeof addr === 'string') return 0;
    return addr.port;
  }

  async start(): Promise<void> {
    if (this.server) return;
    this.server = http.createServer((req, res) => {
      if (req.url === '/health' || req.url === '/healthz') {
        const s = this.getStatus();
        const info: HealthInfo = {
          status: s.relayConnected && s.codexReady ? 'ok' : 'degraded',
          uptimeMs: Date.now() - this.startedAt,
          relayConnected: s.relayConnected, codexReady: s.codexReady, version: HOST_VERSION,
          relay: s.relay,
        };
        res.writeHead(200, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
        res.end(JSON.stringify(info));
      } else if (req.url === '/reconnect' && req.method === 'POST') {
        if (!this.actions.reconnectRelay) {
          res.writeHead(503, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
          res.end(JSON.stringify({ accepted: false, error: 'Relay 尚未初始化' }));
          return;
        }
        void this.actions.reconnectRelay().then(() => {
          res.writeHead(202, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
          res.end(JSON.stringify({ accepted: true }));
        }).catch(() => {
          res.writeHead(503, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
          res.end(JSON.stringify({ accepted: false, error: 'Relay 重连启动失败' }));
        });
      } else { res.writeHead(404); res.end(); }
    });
    await new Promise<void>((resolve, reject) => {
      const server = this.server!;
      const onError = (error: Error) => {
        server.off('listening', onListening);
        this.server = null;
        reject(error);
      };
      const onListening = () => {
        server.off('error', onError);
        resolve();
      };
      server.once('error', onError);
      server.once('listening', onListening);
      server.listen(this.port, '127.0.0.1');
    });
  }

  async stop(): Promise<void> {
    if (!this.server) return;
    await new Promise<void>((resolve) => {
      this.server!.close(() => resolve());
    });
    this.server = null;
  }
}
