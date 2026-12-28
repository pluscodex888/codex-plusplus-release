import { createHash, randomUUID } from 'node:crypto';
import * as fs from 'node:fs/promises';
import * as path from 'node:path';

const SHA256 = /^[0-9a-f]{64}$/;
const UUID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const U64 = /^(0|[1-9][0-9]{0,19})$/;
const POSITIVE_U64 = /^[1-9][0-9]{0,19}$/;
const MAX_U64 = (1n << 64n) - 1n;

export interface TerminalBootstrapPolicyV1 {
  schemaVersion: 1;
  enabled: boolean;
  revision: string;
  updatedAtMs: string;
  updatedBy: 'user' | 'migration' | 'audit_fail_closed';
  auditState: 'ready' | 'unavailable';
}

export interface TerminalReadinessIdentityV1 {
  generationId: string;
  scopeFingerprint: string;
  resourceFingerprint: string;
  policy: TerminalBootstrapPolicyV1;
  routePipeGeneration: string;
  runtimePipeGeneration: string;
  authPipeGeneration: string;
}

export interface TerminalReadinessV1 {
  generationId: string;
  scopeFingerprint: string;
  resourceFingerprint: string;
  policyRevision: string;
  policyFingerprint: string;
  routePipeGeneration: string;
  runtimePipeGeneration: string;
  authPipeGeneration: string;
  hostReady: boolean;
  runtimeReady: boolean;
}

export class TerminalReadinessFileV1 {
  constructor(
    private readonly filePath: string,
    private readonly identity: TerminalReadinessIdentityV1,
  ) {
    validateReadinessInput(filePath, identity);
  }

  async clear(): Promise<void> {
    try {
      await fs.unlink(this.filePath);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'ENOENT') throw error;
    }
  }

  async publish(): Promise<TerminalReadinessV1> {
    const readiness: TerminalReadinessV1 = {
      generationId: this.identity.generationId,
      scopeFingerprint: this.identity.scopeFingerprint,
      resourceFingerprint: this.identity.resourceFingerprint,
      policyRevision: this.identity.policy.revision,
      policyFingerprint: fingerprintTerminalBootstrapPolicyV1(
        this.identity.policy,
      ),
      routePipeGeneration: this.identity.routePipeGeneration,
      runtimePipeGeneration: this.identity.runtimePipeGeneration,
      authPipeGeneration: this.identity.authPipeGeneration,
      hostReady: true,
      runtimeReady: true,
    };
    const directory = path.dirname(this.filePath);
    await fs.mkdir(directory, { recursive: true });
    const temporaryPath = path.join(
      directory,
      `.${path.basename(this.filePath)}.${randomUUID()}.tmp`,
    );
    let handle: fs.FileHandle | undefined;
    try {
      handle = await fs.open(temporaryPath, 'wx', 0o600);
      await handle.writeFile(`${JSON.stringify(readiness)}\n`, 'utf8');
      await handle.sync();
      await handle.close();
      handle = undefined;
      await fs.rename(temporaryPath, this.filePath);
      return readiness;
    } catch (error) {
      await handle?.close().catch(() => undefined);
      await fs.unlink(temporaryPath).catch(() => undefined);
      throw error;
    }
  }
}

export function fingerprintTerminalBootstrapPolicyV1(
  policy: TerminalBootstrapPolicyV1,
): string {
  validatePolicy(policy);
  return createHash('sha256')
    .update('mobilecodex/host-policy-v1\0')
    .update(JSON.stringify({
      schemaVersion: policy.schemaVersion,
      enabled: policy.enabled,
      revision: policy.revision,
      updatedAtMs: policy.updatedAtMs,
      updatedBy: policy.updatedBy,
      auditState: policy.auditState,
    }))
    .digest('hex');
}

function validateReadinessInput(
  filePath: string,
  identity: TerminalReadinessIdentityV1,
): void {
  if (
    !path.isAbsolute(filePath)
    || !UUID.test(identity.generationId)
    || !SHA256.test(identity.scopeFingerprint)
    || !SHA256.test(identity.resourceFingerprint)
    || !isPositiveU64(identity.routePipeGeneration)
    || !isPositiveU64(identity.runtimePipeGeneration)
    || !isPositiveU64(identity.authPipeGeneration)
  ) {
    throw new Error('Terminal readiness identity is invalid');
  }
  validatePolicy(identity.policy);
}

function validatePolicy(policy: TerminalBootstrapPolicyV1): void {
  if (
    !policy
    || Object.keys(policy).sort().join(',') !==
      'auditState,enabled,revision,schemaVersion,updatedAtMs,updatedBy'
    || policy.schemaVersion !== 1
    || typeof policy.enabled !== 'boolean'
    || !isPositiveU64(policy.revision)
    || !isU64(policy.updatedAtMs)
    || !['user', 'migration', 'audit_fail_closed'].includes(policy.updatedBy)
    || !['ready', 'unavailable'].includes(policy.auditState)
    || (policy.auditState === 'unavailable' && policy.enabled)
  ) {
    throw new Error('Terminal readiness policy is invalid');
  }
}

function isPositiveU64(value: string): boolean {
  return typeof value === 'string'
    && POSITIVE_U64.test(value)
    && BigInt(value) <= MAX_U64;
}

function isU64(value: string): boolean {
  return typeof value === 'string'
    && U64.test(value)
    && BigInt(value) <= MAX_U64;
}
