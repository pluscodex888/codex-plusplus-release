import { randomUUID } from 'node:crypto';
import * as fs from 'node:fs/promises';
import * as path from 'node:path';
import { sanitizeVisualReadinessAuditV1 } from './visual-readiness-audit.js';
import type {
  TerminalControlAuditRecordV1,
  TerminalControlAuditSinkV1,
} from './terminal-request-dispatcher.js';

/**
 * Append-only local audit. Records contain routing IDs, action and outcome only;
 * payloads, keys, tokens, paths and raw runtime results are intentionally absent.
 * Two read actions may carry a fixed, bounded, hashed readiness observation.
 */
export class JsonLinesTerminalControlAuditSink implements TerminalControlAuditSinkV1 {
  private writeTail = Promise.resolve();
  private initialization: Promise<void> | null = null;

  constructor(private readonly filePath: string) {}

  initialize(): Promise<void> {
    if (!this.initialization) {
      this.initialization = (async () => {
        await fs.mkdir(path.dirname(this.filePath), { recursive: true });
        const handle = await fs.open(this.filePath, 'a', 0o600);
        await handle.close();
      })();
    }
    return this.initialization;
  }

  async append(record: TerminalControlAuditRecordV1): Promise<void> {
    const operation = this.writeTail
      .catch(() => undefined)
      .then(async () => {
        await this.initialize();
        const { visualReadiness: candidate, ...existing } = record;
        const visualReadiness = record.event === 'rpc_completed'
          ? sanitizeVisualReadinessAuditV1(candidate, record.action) : undefined;
        const line = JSON.stringify({
          schemaVersion: 1,
          recordId: randomUUID(),
          ...existing,
          ...(visualReadiness ? { visualReadiness } : {}),
        });
        await fs.appendFile(this.filePath, `${line}\n`, {
          encoding: 'utf8',
          mode: 0o600,
        });
      });
    this.writeTail = operation;
    return operation;
  }
}
