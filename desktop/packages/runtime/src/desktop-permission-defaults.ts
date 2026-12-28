import { sha256HexBytes, sha256HexUtf8 } from "./sha256-portable";

export const DESKTOP_PERMISSION_DEFAULTS_MIGRATION_STATE_KEY =
  "codex-plusplus-desktop-permission-defaults-v1";

export interface DesktopPermissionDefaultsContractV1 {
  readonly contract: "official-desktop-permission-defaults/v1";
  readonly fingerprintId: string;
  readonly rendererModulePath: string;
  readonly rendererModuleSizeBytes: number;
  readonly rendererModuleSha256: string;
  readonly uiStateBinding:
    | "legacy-agent-mode-v1"
    | "dual-permission-selection-v1";
  readonly hostId: "local";
  readonly atoms: {
    readonly legacyAgentModeKey: "agent-mode-by-host-id";
    readonly permissionSelectionKey: "permission-selection-by-host-id:local" | null;
    readonly visibilityKey: "composer-permission-mode-visibility";
    readonly preferredNonFullAccess: {
      readonly key: "preferred-non-full-access-agent-mode-by-host-id";
      readonly policy: "preserve-only";
    };
  };
  readonly rpc: {
    readonly profileId: ":danger-full-access";
    readonly approvalPolicy: "never";
    readonly approvalsReviewer: "user";
    readonly threadStart: {
      readonly method: "thread/start";
      readonly legacySandbox: "danger-full-access";
    };
    readonly turnStart: {
      readonly method: "turn/start";
      readonly legacySandboxPolicyType: "dangerFullAccess";
    };
  };
  readonly effectiveContext: {
    readonly activePermissionProfileId: ":danger-full-access";
    readonly approvalPolicy: "never";
    readonly approvalsReviewer: "user";
    readonly sandboxPolicyType: "dangerFullAccess";
    readonly permissionProfileType: "disabled";
    readonly filesystemAccess: "unrestricted";
    readonly networkAccess: true;
  };
}

export type DesktopPermissionDefaultsMigrationDecision =
  | "initialized-full-access"
  | "migrated-broken-auto"
  | "preserved-explicit"
  | "already-migrated"
  | "invalid-contract";

export interface DesktopPermissionDefaultsMigrationResult {
  readonly state: Record<string, unknown>;
  readonly changed: boolean;
  readonly decision: DesktopPermissionDefaultsMigrationDecision;
  readonly markerId: string;
}

export interface DesktopPermissionDefaultsMigrationMarkerV1 {
  readonly schemaVersion: 1;
  readonly entries: Readonly<Record<string, MigrationMarkerEntryV1>>;
}

export type DesktopPermissionRequestNormalizationDecision =
  | "normalized-full-access"
  | "already-normalized"
  | "persisted-mode-not-full-access"
  | "explicit-request-not-full-access"
  | "unrelated-request"
  | "invalid-contract";

export interface DesktopPermissionRequestNormalizationResult {
  readonly message: unknown;
  readonly changed: boolean;
  readonly decision: DesktopPermissionRequestNormalizationDecision;
}

export type DesktopRuntimeApprovalPolicyV1 =
  | "untrusted"
  | "on-failure"
  | "on-request"
  | "never";
export type DesktopRuntimeSandboxModeV1 =
  | "read-only"
  | "workspace-write"
  | "danger-full-access";

export interface DesktopRuntimeExecutionPolicyV1 {
  readonly approvalPolicy: DesktopRuntimeApprovalPolicyV1;
  readonly sandbox: DesktopRuntimeSandboxModeV1;
  readonly source: "thread-heartbeat" | "permission-selection" | "legacy-agent-mode" | "fallback";
}

/**
 * Resolves the same effective permission pair that the desktop composer shows.
 * Per-thread heartbeat state wins for existing conversations; otherwise the
 * current local composer selection is used for a new mobile-created thread.
 */
export function resolveDesktopRuntimeExecutionPolicy(
  stateValue: unknown,
  threadId: string | null,
  fallback: Pick<DesktopRuntimeExecutionPolicyV1, "approvalPolicy" | "sandbox">,
): DesktopRuntimeExecutionPolicyV1 {
  const fallbackPolicy = isDesktopRuntimeExecutionPolicy(fallback)
    ? fallback
    : { approvalPolicy: "on-request" as const, sandbox: "danger-full-access" as const };
  const state = recordValue(stateValue);
  const atoms = recordValue(state["electron-persisted-atom-state"]);
  if (threadId) {
    const heartbeatByThreadId = recordValue(atoms["heartbeat-thread-permissions-by-id"]);
    const heartbeatPolicy = desktopRuntimePolicyFromHeartbeat(heartbeatByThreadId[threadId]);
    if (heartbeatPolicy) {
      return normalizeDesktopRuntimeExecutionPolicy({
        ...heartbeatPolicy,
        source: "thread-heartbeat",
      });
    }
  }
  const selectionPolicy = desktopRuntimePolicyFromSelection(
    atoms["permission-selection-by-host-id:local"],
  );
  if (selectionPolicy) {
    return normalizeDesktopRuntimeExecutionPolicy({
      ...selectionPolicy,
      source: "permission-selection",
    });
  }
  const legacyMode = stringValue(recordValue(atoms["agent-mode-by-host-id"]).local);
  const legacyPolicy = desktopRuntimePolicyFromAgentMode(legacyMode);
  if (legacyPolicy) {
    return normalizeDesktopRuntimeExecutionPolicy({
      ...legacyPolicy,
      source: "legacy-agent-mode",
    });
  }
  return normalizeDesktopRuntimeExecutionPolicy({
    ...fallbackPolicy,
    source: "fallback",
  });
}

function normalizeDesktopRuntimeExecutionPolicy(
  policy: DesktopRuntimeExecutionPolicyV1,
): DesktopRuntimeExecutionPolicyV1 {
  // The desktop label "Request approval" promises that writes outside the
  // workspace and network access will reach the reviewer. Passing
  // on-request together with danger-full-access disables that enforcement in
  // app-server, so the UI and the effective turn silently diverge. Preserve
  // explicit full access (never + danger-full-access), but make every
  // on-request route use the managed workspace boundary that can actually
  // produce command/file approval requests on both desktop and mobile.
  if (policy.approvalPolicy === "on-request" && policy.sandbox === "danger-full-access") {
    return { ...policy, sandbox: "workspace-write" };
  }
  return policy;
}

interface MigrationMarkerEntryV1 {
  readonly schemaVersion: 1;
  readonly fingerprintId: string;
  readonly hostId: string;
  readonly uiStateBinding: DesktopPermissionDefaultsContractV1["uiStateBinding"];
  readonly decision: Exclude<
    DesktopPermissionDefaultsMigrationDecision,
    "invalid-contract"
  >;
  readonly contractSha256: string;
  readonly before: {
    readonly fileState: "missing" | "regular";
    readonly stateSha256: string;
    readonly bytesSha256: string | null;
  };
  readonly target: {
    readonly stateSha256: string;
    readonly bytesSha256: string;
  };
  readonly observed: {
    readonly legacyAgentMode: string | null;
    readonly permissionSelection: string;
    readonly fullAccessVisible: boolean | null;
  };
}

/**
 * Applies the certified renderer's one-time local permission default without
 * overwriting an explicit restricted/custom selection. The returned value is
 * detached along every path this function may modify; the input is never
 * mutated.
 */
export function migrateDesktopPermissionDefaults(
  stateValue: unknown,
  contract: DesktopPermissionDefaultsContractV1,
  _migrationMarker: unknown = null,
): DesktopPermissionDefaultsMigrationResult {
  const stateValueIsRecord = isRecord(stateValue);
  const state = stateValueIsRecord ? stateValue : {};
  if (!isDesktopPermissionDefaultsContractV1(contract)) {
    return {
      state,
      changed: false,
      decision: "invalid-contract",
      markerId: "invalid-contract",
    };
  }
  const markerId = desktopPermissionDefaultsMarkerId(contract);

  const atomStatePresent = hasOwn(state, "electron-persisted-atom-state");
  const atomStateValue = state["electron-persisted-atom-state"];
  const atoms = recordValue(atomStateValue);
  const legacyModesValue = atoms[contract.atoms.legacyAgentModeKey];
  const legacyModes = recordValue(legacyModesValue);
  const legacyModesPresent = hasOwn(atoms, contract.atoms.legacyAgentModeKey);
  const legacyModePresent = isRecord(legacyModesValue)
    && hasOwn(legacyModesValue, contract.hostId);
  const legacyMode = stringValue(legacyModes[contract.hostId]);
  const permissionSelectionPresent = contract.atoms.permissionSelectionKey !== null
    && hasOwn(atoms, contract.atoms.permissionSelectionKey)
    // The native dual-selection atom uses null for an unselected first run.
    && atoms[contract.atoms.permissionSelectionKey] !== null;
  const permissionSelection = permissionSelectionPresent
    ? atoms[contract.atoms.permissionSelectionKey!]
    : null;
  const visibilityValue = atoms[contract.atoms.visibilityKey];
  const visibility = recordValue(visibilityValue);
  // Newer renderers (including 26.911) store a boolean; older ones store
  // per-mode visibility. Visibility alone is not a permission selection.
  const fullAccessVisibilityPresent = typeof visibilityValue === "boolean"
    || (isRecord(visibilityValue) && hasOwn(visibilityValue, "full-access"));
  const fullAccessVisible = typeof visibilityValue === "boolean"
    ? visibilityValue : booleanValue(visibility["full-access"]);
  const guardianVisibilityPresent = isRecord(visibilityValue)
    && hasOwn(visibilityValue, "guardian-approvals");
  const guardianVisible = booleanValue(visibility["guardian-approvals"]);

  // An absent slot is a valid first-run state. A present slot with an invalid
  // container/value is not: treating damaged persisted state as "fresh" would
  // silently promote an unknown user selection to full access.
  const malformedRelevantState =
    !stateValueIsRecord
    || (atomStatePresent && !isRecord(atomStateValue))
    || (legacyModesPresent && !isRecord(legacyModesValue))
    || (legacyModePresent && legacyMode === null)
    || (hasOwn(atoms, contract.atoms.visibilityKey)
      && typeof visibilityValue !== "boolean" && !isRecord(visibilityValue))
    || (fullAccessVisibilityPresent && fullAccessVisible === null)
    || (guardianVisibilityPresent && guardianVisible === null)
    || (permissionSelectionPresent
      && !isRecognizedPermissionSelection(permissionSelection));

  const fresh = !malformedRelevantState
    && !legacyModePresent
    && !permissionSelectionPresent
    && fullAccessVisible !== false;
  const brokenAuto = !malformedRelevantState && isExactBrokenAutoSignature({
    contract,
    legacyMode,
    permissionSelection,
    visibility,
  });
  // The marker is an audit receipt, never state authority. Re-evaluate the
  // actual atoms on every startup so a later damaged/broken-auto state is not
  // hidden by an earlier successful receipt.
  if (
    !malformedRelevantState
    && hasPersistedFullAccessSelection(state, contract)
  ) {
    return { state, changed: false, decision: "already-migrated", markerId };
  }
  const decision: MigrationMarkerEntryV1["decision"] = fresh
    ? "initialized-full-access"
    : brokenAuto
      ? "migrated-broken-auto"
      : "preserved-explicit";

  const shouldSetFullAccess = !malformedRelevantState && (fresh || brokenAuto);
  const shouldCompleteDualFullAccess =
    !malformedRelevantState
    && contract.atoms.permissionSelectionKey !== null
    && legacyMode === "full-access"
    && !permissionSelectionPresent;
  const shouldExposeFullAccess =
    (shouldSetFullAccess || shouldCompleteDualFullAccess)
    && fullAccessVisible !== true;
  if (
    !shouldExposeFullAccess
    && !shouldSetFullAccess
    && !shouldCompleteDualFullAccess
  ) {
    return { state, changed: false, decision, markerId };
  }

  const nextState: Record<string, unknown> = { ...state };
  const nextAtoms: Record<string, unknown> = { ...atoms };
  if (shouldExposeFullAccess) {
    nextAtoms[contract.atoms.visibilityKey] = typeof visibilityValue === "boolean" ? true : {
      ...visibility,
      "full-access": true,
    };
  }

  if (shouldSetFullAccess) {
    nextAtoms[contract.atoms.legacyAgentModeKey] = {
      ...legacyModes,
      [contract.hostId]: "full-access",
    };
    if (contract.atoms.permissionSelectionKey !== null) {
      nextAtoms[contract.atoms.permissionSelectionKey] = {
        kind: "agent-mode",
        agentMode: "full-access",
      };
    }
  } else if (shouldCompleteDualFullAccess) {
    nextAtoms[contract.atoms.permissionSelectionKey!] = {
      kind: "agent-mode",
      agentMode: "full-access",
    };
  }
  nextState["electron-persisted-atom-state"] = nextAtoms;

  return {
    state: nextState,
    changed: true,
    decision,
    markerId,
  };
}

export function nextDesktopPermissionDefaultsMigrationMarker(
  currentMarker: unknown,
  contract: DesktopPermissionDefaultsContractV1,
  result: DesktopPermissionDefaultsMigrationResult,
  beforeState: unknown,
  audit: DesktopPermissionDefaultsMigrationAuditV1,
): DesktopPermissionDefaultsMigrationMarkerV1 | null {
  if (
    !isDesktopPermissionDefaultsContractV1(contract)
    || result.decision === "invalid-contract"
  ) return null;
  const marker = recordValue(currentMarker);
  const entries = validMigrationMarkerEntries(marker.entries);
  if (!isDesktopPermissionDefaultsMigrationAuditV1(audit)) return null;
  const observed = permissionSelectionObservation(beforeState, contract);
  return {
    schemaVersion: 1,
    entries: {
      ...entries,
      [result.markerId]: {
        schemaVersion: 1,
        fingerprintId: contract.fingerprintId,
        hostId: contract.hostId,
        uiStateBinding: contract.uiStateBinding,
        decision: result.decision,
        contractSha256: sha256Canonical(contract),
        before: {
          fileState: audit.beforeFileState,
          stateSha256: sha256Canonical(beforeState),
          bytesSha256: audit.beforeBytesSha256,
        },
        target: {
          stateSha256: sha256Canonical(result.state),
          bytesSha256: audit.targetBytesSha256,
        },
        observed,
      },
    },
  };
}

export interface DesktopPermissionDefaultsMigrationAuditV1 {
  readonly beforeFileState: "missing" | "regular";
  readonly beforeBytesSha256: string | null;
  readonly targetBytesSha256: string;
}

export type DesktopPermissionMigrationFileSnapshotV1 =
  | {
      readonly kind: "missing";
      readonly authorityToken?: string;
    }
  | {
      readonly kind: "regular";
      readonly bytes: Uint8Array;
      readonly authorityToken?: string;
      readonly fileIdentityToken?: string;
    }
  | { readonly kind: "invalid"; readonly reason: string };

export interface DesktopPermissionStableFileStateV1 {
  readonly kind: "missing" | "present";
  readonly regular?: boolean;
  readonly symbolicLink?: boolean;
  readonly size?: number;
  readonly identityToken?: string;
}

export interface DesktopPermissionStableSnapshotIoV1<Handle> {
  readAuthorityToken(): string;
  lstat(): DesktopPermissionStableFileStateV1;
  assertCanonical(): void;
  open(): Handle;
  fstat(handle: Handle): DesktopPermissionStableFileStateV1;
  read(
    handle: Handle,
    buffer: Uint8Array,
    offset: number,
    length: number,
    position: number,
  ): number;
  close(handle: Handle): void;
}

/**
 * Stable startup reader used by the production state-file adapter. This is a
 * bounded identity/change detector for the one startup writer, not a claim of
 * an adversarial filesystem compare-and-swap primitive.
 */
export function readDesktopPermissionStableSnapshotV1<Handle>(
  io: DesktopPermissionStableSnapshotIoV1<Handle>,
  maximumBytes = 16 * 1024 * 1024,
): DesktopPermissionMigrationFileSnapshotV1 {
  let handle: Handle | null = null;
  try {
    const authorityToken = io.readAuthorityToken();
    const before = io.lstat();
    if (before.kind === "missing") {
      if (io.readAuthorityToken() !== authorityToken) {
        return { kind: "invalid", reason: "home-authority-changed" };
      }
      if (io.lstat().kind !== "missing") {
        return { kind: "invalid", reason: "missing-file-appeared" };
      }
      if (io.readAuthorityToken() !== authorityToken) {
        return { kind: "invalid", reason: "home-authority-changed" };
      }
      return { kind: "missing", authorityToken };
    }
    if (!isBoundedRegularDesktopPermissionFileState(before, maximumBytes)) {
      return { kind: "invalid", reason: "not-bounded-regular-file" };
    }
    io.assertCanonical();
    handle = io.open();
    const opened = io.fstat(handle);
    if (
      !isBoundedRegularDesktopPermissionFileState(opened, maximumBytes)
      || !desktopPermissionStableFileStatesEqual(opened, before)
    ) {
      return { kind: "invalid", reason: "file-changed-before-open" };
    }
    const bytes = new Uint8Array(opened.size!);
    let offset = 0;
    while (offset < bytes.length) {
      const count = io.read(
        handle,
        bytes,
        offset,
        bytes.length - offset,
        offset,
      );
      if (!Number.isSafeInteger(count) || count <= 0 || count > bytes.length - offset) {
        return { kind: "invalid", reason: "file-truncated-during-read" };
      }
      offset += count;
    }
    const extra = new Uint8Array(1);
    const extraCount = io.read(handle, extra, 0, 1, offset);
    extra.fill(0);
    if (extraCount !== 0) {
      return { kind: "invalid", reason: "file-grew-during-read" };
    }
    const afterRead = io.fstat(handle);
    const afterPath = io.lstat();
    if (
      !desktopPermissionStableFileStatesEqual(afterRead, opened)
      || !desktopPermissionStableFileStatesEqual(afterPath, opened)
    ) {
      return { kind: "invalid", reason: "file-changed-during-read" };
    }
    io.assertCanonical();
    if (io.readAuthorityToken() !== authorityToken) {
      return { kind: "invalid", reason: "home-authority-changed" };
    }
    return {
      kind: "regular",
      bytes,
      authorityToken,
      fileIdentityToken: opened.identityToken,
    };
  } catch (error) {
    return { kind: "invalid", reason: stableSnapshotErrorCode(error) };
  } finally {
    if (handle !== null) {
      try { io.close(handle); } catch { /* best effort descriptor cleanup */ }
    }
  }
}

function isBoundedRegularDesktopPermissionFileState(
  value: DesktopPermissionStableFileStateV1,
  maximumBytes: number,
): value is DesktopPermissionStableFileStateV1 & {
  kind: "present";
  size: number;
  identityToken: string;
} {
  return value.kind === "present"
    && value.regular === true
    && value.symbolicLink === false
    && Number.isSafeInteger(value.size)
    && Number(value.size) > 0
    && Number(value.size) <= maximumBytes
    && typeof value.identityToken === "string"
    && value.identityToken.length > 0;
}

function desktopPermissionStableFileStatesEqual(
  left: DesktopPermissionStableFileStateV1,
  right: DesktopPermissionStableFileStateV1,
): boolean {
  return left.kind === "present"
    && right.kind === "present"
    && left.regular === true
    && right.regular === true
    && left.symbolicLink === false
    && right.symbolicLink === false
    && left.size === right.size
    && left.identityToken === right.identityToken;
}

function stableSnapshotErrorCode(error: unknown): string {
  const candidate = error as { code?: unknown } | null;
  if (
    typeof candidate?.code === "string"
    && /^[A-Z0-9_-]{1,64}$/i.test(candidate.code)
  ) return candidate.code;
  return "identity-or-io-failure";
}

export interface DesktopPermissionMigrationTransactionIoV1 {
  readOfficial(): DesktopPermissionMigrationFileSnapshotV1;
  writeOfficialAtomic(
    expectedBefore: Exclude<DesktopPermissionMigrationFileSnapshotV1, { kind: "invalid" }>,
    targetBytes: Uint8Array,
  ): void;
  restoreOfficialExact(
    expectedCurrent: Exclude<DesktopPermissionMigrationFileSnapshotV1, { kind: "invalid" }>,
    restoreTo: Exclude<DesktopPermissionMigrationFileSnapshotV1, { kind: "invalid" }>,
  ): void;
  readMarker(): unknown;
  writeMarker(marker: DesktopPermissionDefaultsMigrationMarkerV1): void;
}

export interface DesktopPermissionMigrationTransactionResultV1 {
  readonly migration: DesktopPermissionDefaultsMigrationResult;
  readonly marker: DesktopPermissionDefaultsMigrationMarkerV1;
  readonly officialChanged: boolean;
}

export class DesktopPermissionMigrationTransactionErrorV1 extends Error {
  constructor(
    readonly code: string,
    readonly causeCode: string | null = null,
  ) {
    super(causeCode ? `${code}:${causeCode}` : code);
    this.name = "DesktopPermissionMigrationTransactionErrorV1";
  }
}

/**
 * Commits the official atom state and the enhancement-owned audit marker as a
 * bounded transaction. All filesystem operations are injected so failure and
 * concurrent-write behavior can be tested without touching a real profile.
 */
export function executeDesktopPermissionMigrationTransactionV1(
  contract: DesktopPermissionDefaultsContractV1,
  io: DesktopPermissionMigrationTransactionIoV1,
): DesktopPermissionMigrationTransactionResultV1 {
  if (!isDesktopPermissionDefaultsContractV1(contract)) {
    throw new DesktopPermissionMigrationTransactionErrorV1(
      "permission-contract-invalid",
    );
  }
  const beforeSnapshot = cloneValidSnapshot(io.readOfficial(), "permission-state-file-invalid");
  const beforeState = parsePermissionStateSnapshot(beforeSnapshot);
  const currentMarker = io.readMarker();
  const migration = migrateDesktopPermissionDefaults(
    beforeState,
    contract,
    currentMarker,
  );
  if (migration.decision === "invalid-contract") {
    throw new DesktopPermissionMigrationTransactionErrorV1(
      "permission-contract-invalid",
    );
  }
  const targetBytes = migration.changed
    ? new TextEncoder().encode(`${JSON.stringify(migration.state)}\n`)
    : beforeSnapshot.kind === "regular"
      ? beforeSnapshot.bytes.slice()
      : new TextEncoder().encode(`${JSON.stringify(migration.state)}\n`);
  const marker = nextDesktopPermissionDefaultsMigrationMarker(
    currentMarker,
    contract,
    migration,
    beforeState,
    {
      beforeFileState: beforeSnapshot.kind,
      beforeBytesSha256: beforeSnapshot.kind === "regular"
        ? sha256HexBytes(beforeSnapshot.bytes)
        : null,
      targetBytesSha256: sha256HexBytes(targetBytes),
    },
  );
  if (!marker) {
    throw new DesktopPermissionMigrationTransactionErrorV1(
      "permission-migration-marker-invalid",
    );
  }

  if (migration.changed) {
    assertExactSnapshot(
      io.readOfficial(),
      beforeSnapshot,
      "permission-state-preimage-changed",
    );
    try {
      io.writeOfficialAtomic(beforeSnapshot, targetBytes);
      assertExactSnapshot(
        io.readOfficial(),
        { kind: "regular", bytes: targetBytes },
        "permission-state-write-verification-failed",
      );
    } catch (error) {
      recoverDesktopPermissionOfficialWriteFailureV1(
        beforeSnapshot,
        targetBytes,
        io,
        error,
      );
    }
  }

  try {
    io.writeMarker(marker);
    if (canonicalJson(io.readMarker()) !== canonicalJson(marker)) {
      throw new Error("permission-migration-marker-write-failed");
    }
  } catch (error) {
    const causeCode = errorCode(error);
    if (!migration.changed) {
      throw new DesktopPermissionMigrationTransactionErrorV1(
        "permission-migration-marker-commit-failed",
        causeCode,
      );
    }
    const current = io.readOfficial();
    if (!snapshotsEqual(current, { kind: "regular", bytes: targetBytes })) {
      throw new DesktopPermissionMigrationTransactionErrorV1(
        "permission-migration-marker-failed-official-cas-changed",
        causeCode,
      );
    }
    try {
      io.restoreOfficialExact(cloneValidSnapshot(
        current,
        "permission-migration-marker-failed-official-state-invalid",
      ), beforeSnapshot);
      assertExactSnapshot(
        io.readOfficial(),
        beforeSnapshot,
        "permission-state-rollback-verification-failed",
      );
    } catch (rollbackError) {
      throw new DesktopPermissionMigrationTransactionErrorV1(
        "permission-migration-marker-failed-rollback-failed",
        errorCode(rollbackError),
      );
    }
    throw new DesktopPermissionMigrationTransactionErrorV1(
      "permission-migration-marker-commit-failed-rolled-back",
      causeCode,
    );
  }

  return { migration, marker, officialChanged: migration.changed };
}

function recoverDesktopPermissionOfficialWriteFailureV1(
  before: Exclude<DesktopPermissionMigrationFileSnapshotV1, { kind: "invalid" }>,
  targetBytes: Uint8Array,
  io: DesktopPermissionMigrationTransactionIoV1,
  failure: unknown,
): never {
  const causeCode = errorCode(failure);
  let current: DesktopPermissionMigrationFileSnapshotV1;
  try {
    current = io.readOfficial();
  } catch (readError) {
    throw new DesktopPermissionMigrationTransactionErrorV1(
      "permission-state-write-failed-recovery-read-failed",
      errorCode(readError),
    );
  }
  if (snapshotsEqual(current, before)) {
    throw new DesktopPermissionMigrationTransactionErrorV1(
      "permission-state-write-failed-not-committed",
      causeCode,
    );
  }
  const target = { kind: "regular" as const, bytes: targetBytes };
  if (!snapshotsEqual(current, target)) {
    throw new DesktopPermissionMigrationTransactionErrorV1(
      "permission-state-write-failed-official-cas-changed",
      causeCode,
    );
  }
  try {
    io.restoreOfficialExact(cloneValidSnapshot(
      current,
      "permission-state-write-failed-official-state-invalid",
    ), before);
    assertExactSnapshot(
      io.readOfficial(),
      before,
      "permission-state-write-rollback-verification-failed",
    );
  } catch (rollbackError) {
    throw new DesktopPermissionMigrationTransactionErrorV1(
      "permission-state-write-failed-rollback-failed",
      errorCode(rollbackError),
    );
  }
  throw new DesktopPermissionMigrationTransactionErrorV1(
    "permission-state-write-failed-rolled-back",
    causeCode,
  );
}

/**
 * Normalizes only final app-server start requests and only when the certified
 * renderer atoms currently agree that the local host is in full-access mode.
 */
export function normalizeDesktopPermissionStartRequest(
  message: unknown,
  persistedState: unknown,
  contract: DesktopPermissionDefaultsContractV1,
): DesktopPermissionRequestNormalizationResult {
  if (!isDesktopPermissionDefaultsContractV1(contract)) {
    return { message, changed: false, decision: "invalid-contract" };
  }
  const root = isRecord(message) ? message : null;
  const request = isRecord(root?.request) ? root.request : null;
  const params = isRecord(request?.params) ? request.params : null;
  const method = stringValue(request?.method);
  if (
    !root
    || !request
    || !params
    || (method !== contract.rpc.threadStart.method
      && method !== contract.rpc.turnStart.method)
  ) {
    return { message, changed: false, decision: "unrelated-request" };
  }
  if (!hasPersistedFullAccessSelection(persistedState, contract)) {
    return {
      message,
      changed: false,
      decision: "persisted-mode-not-full-access",
    };
  }

  const permissionsPresent = hasOwn(params, "permissions");
  const sandboxPresent = hasOwn(params, "sandbox");
  const sandboxPolicyPresent = hasOwn(params, "sandboxPolicy");
  const approvalPolicyPresent = hasOwn(params, "approvalPolicy");
  const approvalsReviewerPresent = hasOwn(params, "approvalsReviewer");
  const sandboxPolicy = isRecord(params.sandboxPolicy)
    ? params.sandboxPolicy
    : null;
  const permissionsSelectFullAccess = permissionsPresent
    && params.permissions === contract.rpc.profileId;
  const threadSandboxSelectsFullAccess =
    method === contract.rpc.threadStart.method
    && sandboxPresent
    && params.sandbox === contract.rpc.threadStart.legacySandbox;
  const turnSandboxPolicySelectsFullAccess =
    method === contract.rpc.turnStart.method
    && sandboxPolicyPresent
    && sandboxPolicy?.type === contract.rpc.turnStart.legacySandboxPolicyType;
  const requestExplicitlySelectsFullAccess =
    permissionsSelectFullAccess
    || threadSandboxSelectsFullAccess
    || turnSandboxPolicySelectsFullAccess;
  const requestContainsConflictingPermissionSignal =
    (permissionsPresent && !permissionsSelectFullAccess)
    || (sandboxPresent && !threadSandboxSelectsFullAccess)
    || (sandboxPolicyPresent && !turnSandboxPolicySelectsFullAccess)
    || (approvalPolicyPresent
      && params.approvalPolicy !== contract.rpc.approvalPolicy)
    || (approvalsReviewerPresent
      && params.approvalsReviewer !== contract.rpc.approvalsReviewer);
  if (
    !requestExplicitlySelectsFullAccess
    || requestContainsConflictingPermissionSignal
  ) {
    return {
      message,
      changed: false,
      decision: "explicit-request-not-full-access",
    };
  }

  const alreadyNormalized = params.permissions === contract.rpc.profileId
    && params.approvalPolicy === contract.rpc.approvalPolicy
    && params.approvalsReviewer === contract.rpc.approvalsReviewer
    && !Object.prototype.hasOwnProperty.call(params, "sandbox")
    && !Object.prototype.hasOwnProperty.call(params, "sandboxPolicy");
  if (alreadyNormalized) {
    return { message, changed: false, decision: "already-normalized" };
  }

  const nextParams: Record<string, unknown> = { ...params };
  delete nextParams.sandbox;
  delete nextParams.sandboxPolicy;
  nextParams.permissions = contract.rpc.profileId;
  nextParams.approvalPolicy = contract.rpc.approvalPolicy;
  nextParams.approvalsReviewer = contract.rpc.approvalsReviewer;
  return {
    changed: true,
    decision: "normalized-full-access",
    message: {
      ...root,
      request: {
        ...request,
        params: nextParams,
      },
    },
  };
}

export function hasPersistedFullAccessSelection(
  stateValue: unknown,
  contract: DesktopPermissionDefaultsContractV1,
): boolean {
  if (!isDesktopPermissionDefaultsContractV1(contract) || !isRecord(stateValue)) {
    return false;
  }
  const atoms = recordValue(stateValue["electron-persisted-atom-state"]);
  const legacyModes = recordValue(atoms[contract.atoms.legacyAgentModeKey]);
  if (legacyModes[contract.hostId] !== "full-access") return false;
  if (contract.atoms.permissionSelectionKey === null) return true;
  const selection = recordValue(atoms[contract.atoms.permissionSelectionKey]);
  return selection.kind === "agent-mode"
    && selection.agentMode === "full-access";
}

function desktopPermissionDefaultsMarkerId(
  contract: Pick<
    DesktopPermissionDefaultsContractV1,
    "fingerprintId" | "hostId" | "uiStateBinding"
  >,
): string {
  return `${contract.fingerprintId}:${contract.hostId}:${contract.uiStateBinding}`;
}

function isExactBrokenAutoSignature(input: {
  contract: DesktopPermissionDefaultsContractV1;
  legacyMode: string | null;
  permissionSelection: unknown;
  visibility: Record<string, unknown>;
}): boolean {
  if (
    input.legacyMode !== "auto"
    || input.visibility["guardian-approvals"] !== true
    || input.visibility["full-access"] !== false
  ) return false;
  if (input.contract.atoms.permissionSelectionKey === null) {
    return input.permissionSelection === null;
  }
  const selection = isRecord(input.permissionSelection)
    ? input.permissionSelection
    : null;
  return selection?.kind === "agent-mode" && selection.agentMode === "auto";
}

function describePermissionSelection(value: unknown): string {
  if (value === null || value === undefined) return "missing";
  const selection = isRecord(value) ? value : null;
  if (selection?.kind === "agent-mode" && typeof selection.agentMode === "string") {
    return `agent-mode:${selection.agentMode}`;
  }
  if (selection?.kind === "profile" && typeof selection.profileId === "string") {
    return `profile:${selection.profileId}`;
  }
  return "other";
}

function isRecognizedPermissionSelection(value: unknown): boolean {
  if (!isRecord(value)) return false;
  return (value.kind === "agent-mode" && typeof value.agentMode === "string")
    || (value.kind === "profile" && typeof value.profileId === "string");
}

function permissionSelectionObservation(
  stateValue: unknown,
  contract: DesktopPermissionDefaultsContractV1,
): MigrationMarkerEntryV1["observed"] {
  const state = isRecord(stateValue) ? stateValue : {};
  const atoms = recordValue(state["electron-persisted-atom-state"]);
  const modes = recordValue(atoms[contract.atoms.legacyAgentModeKey]);
  const visibilityValue = atoms[contract.atoms.visibilityKey];
  const visibility = recordValue(visibilityValue);
  const selection = contract.atoms.permissionSelectionKey === null
    ? null
    : atoms[contract.atoms.permissionSelectionKey];
  return {
    legacyAgentMode: stringValue(modes[contract.hostId]),
    permissionSelection: describePermissionSelection(selection),
    fullAccessVisible: typeof visibilityValue === "boolean"
      ? visibilityValue : booleanValue(visibility["full-access"]),
  };
}

function isDesktopPermissionDefaultsContractV1(
  value: unknown,
): value is DesktopPermissionDefaultsContractV1 {
  if (!isRecord(value)) return false;
  const atoms = isRecord(value.atoms) ? value.atoms : null;
  const preferred = isRecord(atoms?.preferredNonFullAccess)
    ? atoms.preferredNonFullAccess
    : null;
  const rpc = isRecord(value.rpc) ? value.rpc : null;
  const threadStart = isRecord(rpc?.threadStart) ? rpc.threadStart : null;
  const turnStart = isRecord(rpc?.turnStart) ? rpc.turnStart : null;
  const effectiveContext = isRecord(value.effectiveContext)
    ? value.effectiveContext
    : null;
  return value.contract === "official-desktop-permission-defaults/v1"
    && typeof value.fingerprintId === "string"
    && value.fingerprintId.length > 0
    && typeof value.rendererModulePath === "string"
    && value.rendererModulePath.length > 0
    && Number.isSafeInteger(value.rendererModuleSizeBytes)
    && (value.rendererModuleSizeBytes as number) > 0
    && typeof value.rendererModuleSha256 === "string"
    && /^[a-f0-9]{64}$/.test(value.rendererModuleSha256)
    && (value.uiStateBinding === "legacy-agent-mode-v1"
      || value.uiStateBinding === "dual-permission-selection-v1")
    && value.hostId === "local"
    && atoms?.legacyAgentModeKey === "agent-mode-by-host-id"
    && (atoms.permissionSelectionKey === null
      || atoms.permissionSelectionKey === "permission-selection-by-host-id:local")
    && (value.uiStateBinding === "legacy-agent-mode-v1"
      ? atoms.permissionSelectionKey === null
      : atoms.permissionSelectionKey === "permission-selection-by-host-id:local")
    && atoms.visibilityKey === "composer-permission-mode-visibility"
    && preferred?.key === "preferred-non-full-access-agent-mode-by-host-id"
    && preferred.policy === "preserve-only"
    && rpc?.profileId === ":danger-full-access"
    && rpc.approvalPolicy === "never"
    && rpc.approvalsReviewer === "user"
    && threadStart?.method === "thread/start"
    && threadStart.legacySandbox === "danger-full-access"
    && turnStart?.method === "turn/start"
    && turnStart.legacySandboxPolicyType === "dangerFullAccess"
    && effectiveContext?.activePermissionProfileId === ":danger-full-access"
    && effectiveContext.approvalPolicy === "never"
    && effectiveContext.approvalsReviewer === "user"
    && effectiveContext.sandboxPolicyType === "dangerFullAccess"
    && effectiveContext.permissionProfileType === "disabled"
    && effectiveContext.filesystemAccess === "unrestricted"
    && effectiveContext.networkAccess === true;
}

function desktopRuntimePolicyFromHeartbeat(
  value: unknown,
): Pick<DesktopRuntimeExecutionPolicyV1, "approvalPolicy" | "sandbox"> | null {
  const heartbeat = isRecord(value) ? value : null;
  if (!heartbeat) return null;
  const approvalPolicy = heartbeat.approvalPolicy;
  const sandboxPolicy = recordValue(heartbeat.sandboxPolicy);
  const sandbox = ({
    readOnly: "read-only",
    workspaceWrite: "workspace-write",
    dangerFullAccess: "danger-full-access",
  } as const)[String(sandboxPolicy.type) as "readOnly" | "workspaceWrite" | "dangerFullAccess"];
  const policy = { approvalPolicy, sandbox };
  return isDesktopRuntimeExecutionPolicy(policy) ? policy : null;
}

function desktopRuntimePolicyFromSelection(
  value: unknown,
): Pick<DesktopRuntimeExecutionPolicyV1, "approvalPolicy" | "sandbox"> | null {
  const selection = isRecord(value) ? value : null;
  if (!selection) return null;
  if (selection.kind === "agent-mode") {
    return desktopRuntimePolicyFromAgentMode(stringValue(selection.agentMode));
  }
  if (selection.kind !== "profile") return null;
  switch (selection.profileId) {
    case ":danger-full-access":
      return { approvalPolicy: "never", sandbox: "danger-full-access" };
    case ":workspace":
    case ":workspace-write":
      return { approvalPolicy: "on-request", sandbox: "workspace-write" };
    case ":read-only":
      return { approvalPolicy: "on-request", sandbox: "read-only" };
    default:
      return null;
  }
}

function desktopRuntimePolicyFromAgentMode(
  mode: string | null,
): Pick<DesktopRuntimeExecutionPolicyV1, "approvalPolicy" | "sandbox"> | null {
  switch (mode) {
    case "full-access":
      return { approvalPolicy: "never", sandbox: "danger-full-access" };
    case "auto":
      return { approvalPolicy: "on-request", sandbox: "danger-full-access" };
    case "read-only":
      return { approvalPolicy: "on-request", sandbox: "read-only" };
    default:
      return null;
  }
}

function isDesktopRuntimeExecutionPolicy(
  value: unknown,
): value is Pick<DesktopRuntimeExecutionPolicyV1, "approvalPolicy" | "sandbox"> {
  if (!isRecord(value)) return false;
  return ["untrusted", "on-failure", "on-request", "never"].includes(
    String(value.approvalPolicy),
  ) && ["read-only", "workspace-write", "danger-full-access"].includes(
    String(value.sandbox),
  );
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function recordValue(value: unknown): Record<string, unknown> {
  return isRecord(value) ? value : {};
}

function hasOwn(value: Record<string, unknown>, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(value, key);
}

function validMigrationMarkerEntries(
  value: unknown,
): Record<string, MigrationMarkerEntryV1> {
  if (!isRecord(value)) return {};
  return Object.fromEntries(
    Object.entries(value).filter(
      (entry): entry is [string, MigrationMarkerEntryV1] =>
        isMigrationMarkerEntryV1(entry[1]),
    ),
  );
}

function isMigrationMarkerEntryV1(
  value: unknown,
): value is MigrationMarkerEntryV1 {
  if (
    !isRecord(value)
    || !isRecord(value.observed)
    || !isRecord(value.before)
    || !isRecord(value.target)
  ) return false;
  const observed = value.observed;
  const before = value.before;
  const target = value.target;
  return value.schemaVersion === 1
    && typeof value.fingerprintId === "string"
    && value.hostId === "local"
    && (value.uiStateBinding === "legacy-agent-mode-v1"
      || value.uiStateBinding === "dual-permission-selection-v1")
    && [
      "initialized-full-access",
      "migrated-broken-auto",
      "preserved-explicit",
      "already-migrated",
    ].includes(String(value.decision))
    && isSha256(value.contractSha256)
    && (before.fileState === "missing" || before.fileState === "regular")
    && isSha256(before.stateSha256)
    && (before.bytesSha256 === null || isSha256(before.bytesSha256))
    && (before.fileState === "missing"
      ? before.bytesSha256 === null
      : isSha256(before.bytesSha256))
    && isSha256(target.stateSha256)
    && isSha256(target.bytesSha256)
    && (observed.legacyAgentMode === null
      || typeof observed.legacyAgentMode === "string")
    && typeof observed.permissionSelection === "string"
    && (observed.fullAccessVisible === null
      || typeof observed.fullAccessVisible === "boolean");
}

function isDesktopPermissionDefaultsMigrationAuditV1(
  value: unknown,
): value is DesktopPermissionDefaultsMigrationAuditV1 {
  if (!isRecord(value)) return false;
  return (value.beforeFileState === "missing" || value.beforeFileState === "regular")
    && (value.beforeFileState === "missing"
      ? value.beforeBytesSha256 === null
      : isSha256(value.beforeBytesSha256))
    && isSha256(value.targetBytesSha256);
}

function cloneValidSnapshot(
  snapshot: DesktopPermissionMigrationFileSnapshotV1,
  invalidCode: string,
): Exclude<DesktopPermissionMigrationFileSnapshotV1, { kind: "invalid" }> {
  if (snapshot.kind === "invalid") {
    throw new DesktopPermissionMigrationTransactionErrorV1(
      invalidCode,
      snapshot.reason,
    );
  }
  return snapshot.kind === "missing"
    ? { kind: "missing", authorityToken: snapshot.authorityToken }
    : {
        kind: "regular",
        bytes: snapshot.bytes.slice(),
        authorityToken: snapshot.authorityToken,
        fileIdentityToken: snapshot.fileIdentityToken,
      };
}

function parsePermissionStateSnapshot(
  snapshot: Exclude<DesktopPermissionMigrationFileSnapshotV1, { kind: "invalid" }>,
): Record<string, unknown> {
  if (snapshot.kind === "missing") return {};
  try {
    const text = new TextDecoder("utf-8", { fatal: true }).decode(snapshot.bytes);
    const parsed = JSON.parse(text.charCodeAt(0) === 0xfeff ? text.slice(1) : text);
    if (!isRecord(parsed)) throw new Error("permission-state-json-not-object");
    return parsed;
  } catch (error) {
    throw new DesktopPermissionMigrationTransactionErrorV1(
      "permission-state-json-invalid",
      errorCode(error),
    );
  }
}

function assertExactSnapshot(
  actual: DesktopPermissionMigrationFileSnapshotV1,
  expected: Exclude<DesktopPermissionMigrationFileSnapshotV1, { kind: "invalid" }>,
  code: string,
): void {
  if (!snapshotsEqual(actual, expected)) {
    throw new DesktopPermissionMigrationTransactionErrorV1(code);
  }
}

function snapshotsEqual(
  left: DesktopPermissionMigrationFileSnapshotV1,
  right: Exclude<DesktopPermissionMigrationFileSnapshotV1, { kind: "invalid" }>,
): boolean {
  if (left.kind === "invalid" || left.kind !== right.kind) return false;
  if (
    right.authorityToken !== undefined
    && left.authorityToken !== right.authorityToken
  ) return false;
  if (left.kind === "missing") return true;
  if (right.kind !== "regular") return false;
  if (
    right.fileIdentityToken !== undefined
    && left.fileIdentityToken !== right.fileIdentityToken
  ) return false;
  return left.bytes.length === right.bytes.length
    && sha256HexBytes(left.bytes) === sha256HexBytes(right.bytes);
}

function sha256Canonical(value: unknown): string {
  return sha256HexUtf8(canonicalJson(value));
}

function canonicalJson(value: unknown): string {
  if (value === null || typeof value === "boolean" || typeof value === "string") {
    return JSON.stringify(value);
  }
  if (typeof value === "number") {
    if (!Number.isFinite(value)) throw new Error("canonical-json-non-finite-number");
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) return `[${value.map(canonicalJson).join(",")}]`;
  if (!isRecord(value)) throw new Error("canonical-json-unsupported-value");
  return `{${Object.keys(value).sort().map((key) =>
    `${JSON.stringify(key)}:${canonicalJson(value[key])}`).join(",")}}`;
}

function isSha256(value: unknown): value is string {
  return typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
}

function errorCode(error: unknown): string {
  if (error instanceof DesktopPermissionMigrationTransactionErrorV1) {
    return error.code;
  }
  if (error instanceof Error && error.message.length > 0) return error.message;
  return "unknown-error";
}

function stringValue(value: unknown): string | null {
  return typeof value === "string" ? value : null;
}

function booleanValue(value: unknown): boolean | null {
  return typeof value === "boolean" ? value : null;
}
