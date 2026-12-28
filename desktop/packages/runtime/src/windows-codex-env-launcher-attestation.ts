import { createHash } from "node:crypto";
import { spawnSync, type SpawnSyncReturns } from "node:child_process";
import {
  closeSync,
  fstatSync,
  lstatSync,
  openSync,
  readFileSync,
  realpathSync,
  type Stats,
} from "node:fs";
import { win32 } from "node:path";
import {
  WINDOWS_SERVICE_RESOURCE_RELEASE_TRUST_V1,
} from "./windows-service-resource-release-trust.generated";

const SHA256 = /^[0-9a-f]{64}$/;
const FORMAL_SEMVER =
  /^(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)$/;
const DECIMAL_U64 = /^(?:0|[1-9][0-9]{0,19})$/;
const RESOURCE_RELEASE_FILE = "resource-release.json";
const RESOURCE_RELEASE_KIND =
  "codex-plusplus-service-embedded-resource-release";
const RESOURCE_SET_KIND =
  "codex-plusplus-windows-service-resource-set";
const ENV_LAUNCHER_NAME = "codexpp-codex-env-launcher.exe";
const ENV_LAUNCHER_PROBE = "--codexpp-env-launcher-probe";
const ENV_LAUNCHER_CAPABILITIES = [
  "bootIdentity",
  "credentialDPAPI",
  "desktopEnvironment",
  "processIdentity",
  "quotaServiceDPAPI",
  "updateContextDPAPI",
] as const;
const REQUIRED_RESOURCE_PATHS = Object.freeze({
  node: Object.freeze({
    fileName: "runtime/node/node.exe",
    resourcePath: "embedded/node.exe.gz",
  }),
  "native-launcher": Object.freeze({
    fileName: "codexpp-native-launcher.exe",
    resourcePath: "embedded/codexpp-native-launcher.exe.gz",
  }),
  "env-launcher": Object.freeze({
    fileName: "codexpp-codex-env-launcher.exe",
    resourcePath: "embedded/codexpp-codex-env-launcher.exe.gz",
  }),
  "multinode-proxy": Object.freeze({
    fileName: "codexpp-multinode-proxy.exe",
    resourcePath: "embedded/codexpp-multinode-proxy.exe.gz",
  }),
  "mobilecodex-host-launcher": Object.freeze({
    fileName:
      "mobilecodex-host/codexpp-mobilecodex-host-launcher.exe",
    resourcePath:
      "embedded/codexpp-mobilecodex-host-launcher.exe.gz",
  }),
  "mobilecodex-host": Object.freeze({
    fileName: "mobilecodex-host/host.cjs",
    resourcePath: "embedded/mobilecodex-host.cjs.gz",
  }),
  "mobilecodex-host-manifest": Object.freeze({
    fileName: "mobilecodex-host/mobilecodex-host.manifest.json",
    resourcePath: "embedded/mobilecodex-host.manifest.json.gz",
  }),
  "mobilecodex-host-sbom": Object.freeze({
    fileName: "mobilecodex-host/SBOM.json",
    resourcePath: "embedded/mobilecodex-host.sbom.json.gz",
  }),
});
const REQUIRED_RESOURCE_NAMES =
  Object.keys(REQUIRED_RESOURCE_PATHS).sort();
const fullyAttestedResourceRoots = new Set<string>();

export interface AttestedWindowsCodexEnvLauncherV1 {
  executablePath: string;
  manifestSha256: string;
  executableSha256: string;
  version: string;
}

export interface TrustedWindowsServiceResourceSetV1 {
  releaseVersion: string;
  resourceSetSha256: string;
}

export const BUILT_IN_WINDOWS_SERVICE_RESOURCE_SET_TRUST_V1 =
  Object.freeze({
    releaseVersion:
      WINDOWS_SERVICE_RESOURCE_RELEASE_TRUST_V1.releaseVersion,
    resourceSetSha256:
      WINDOWS_SERVICE_RESOURCE_RELEASE_TRUST_V1.resourceSetSha256,
  });

export type WindowsCodexProcessIdentityV1 =
  | Readonly<{ state: "alive"; creationTicks: string }>
  | Readonly<{ state: "dead" | "unknown" }>;

/**
 * Binds the helper to the physical canonical service-resource tree and to the
 * exact SHA declared by resource-release.json before trusting its probe.
 */
export function attestWindowsCodexEnvLauncherV1(input: Readonly<{
  serviceRoot: string;
  expectedVersion?: string;
  /**
   * Temporary cross-version trust is allowed only when the caller obtained
   * these exact values from the authenticated update handoff request after
   * its request/fence/attempt/Worker ownership checks. Ordinary runtime calls
   * must omit it and use the build-time anchor below.
   */
  trustedResourceSets?: readonly TrustedWindowsServiceResourceSetV1[];
  /** @deprecated Use trustedResourceSets for explicit OR semantics. */
  trustedResourceSet?: TrustedWindowsServiceResourceSetV1;
}>): AttestedWindowsCodexEnvLauncherV1 {
  if (process.platform !== "win32") {
    throw new Error("Windows environment helper attestation is unavailable");
  }
  const serviceRoot = checkedWindowsAbsolutePath(
    input.serviceRoot,
    "service root",
  );
  assertPhysicalDirectoryChain(serviceRoot);
  const manifestPath = win32.join(
    serviceRoot,
    RESOURCE_RELEASE_FILE,
  );
  const manifestFile = readBoundRegularFile(manifestPath, 1 << 20);
  const manifest = parseObject(manifestFile.bytes);
  const trust = selectResourceSetTrust(
    input.trustedResourceSets,
    input.trustedResourceSet,
    manifest,
  );
  if (
    sameResourceSetTrust(
      trust,
      BUILT_IN_WINDOWS_SERVICE_RESOURCE_SET_TRUST_V1,
    ) &&
    !matchesBuiltInResourceReleaseManifest(
      manifestFile,
      manifest,
    )
  ) {
    throw new Error(
      "Windows environment helper manifest trust anchor is invalid",
    );
  }
  if (
    ![
      "kind,releaseVersion,resourceSetSchemaVersion,resourceSetSha256,resources,schemaVersion",
      "kind,releaseVersion,resourceSetSchemaVersion,resourceSetSha256,resources,schemaVersion,sourceBuildId",
    ].includes(Object.keys(manifest).sort().join(",")) ||
    (
      manifest.sourceBuildId !== undefined &&
      (
        typeof manifest.sourceBuildId !== "string" ||
        !SHA256.test(manifest.sourceBuildId)
      )
    ) ||
    manifest.schemaVersion !== 1 ||
    manifest.kind !== RESOURCE_RELEASE_KIND ||
    typeof manifest.releaseVersion !== "string" ||
    !FORMAL_SEMVER.test(manifest.releaseVersion) ||
    manifest.releaseVersion !== trust.releaseVersion ||
    manifest.resourceSetSchemaVersion !== 1 ||
    typeof manifest.resourceSetSha256 !== "string" ||
    !SHA256.test(manifest.resourceSetSha256) ||
    manifest.resourceSetSha256 !== trust.resourceSetSha256 ||
    !Array.isArray(manifest.resources) ||
    manifest.resources.length !== REQUIRED_RESOURCE_NAMES.length ||
    (
      input.expectedVersion !== undefined &&
      manifest.releaseVersion !== input.expectedVersion
    )
  ) {
    throw new Error("Windows environment helper manifest is invalid");
  }
  const cacheKey = [
    serviceRoot.toLowerCase(),
    trust.releaseVersion,
    trust.resourceSetSha256,
  ].join("\0");
  const explicitTrust =
    input.trustedResourceSets !== undefined ||
    input.trustedResourceSet !== undefined;
  const mayUseFullTreeCache = !explicitTrust;
  if (
    !mayUseFullTreeCache ||
    !fullyAttestedResourceRoots.has(cacheKey)
  ) {
    attestFullWindowsServiceResourceSetV1(
      serviceRoot,
      manifest,
      trust,
    );
  }
  assertProtectedWindowsServiceResourceAclV1(serviceRoot);
  const matches = manifest.resources.filter((raw) => {
    const resource = asObject(raw);
    return resource?.name === "env-launcher";
  });
  if (matches.length !== 1) {
    throw new Error("Windows environment helper manifest entry is invalid");
  }
  const resource = asObject(matches[0]);
  if (
    !resource ||
    Object.keys(resource).sort().join(",") !==
      "componentVersion,fileName,name,releaseVersion,resourcePath,sha256" ||
    resource.fileName !== ENV_LAUNCHER_NAME ||
    resource.resourcePath !==
      REQUIRED_RESOURCE_PATHS["env-launcher"].resourcePath ||
    resource.releaseVersion !== manifest.releaseVersion ||
    typeof resource.componentVersion !== "string" ||
    !FORMAL_SEMVER.test(resource.componentVersion) ||
    typeof resource.resourcePath !== "string" ||
    !isCanonicalRelativePath(resource.resourcePath) ||
    typeof resource.sha256 !== "string" ||
    !SHA256.test(resource.sha256)
  ) {
    throw new Error("Windows environment helper manifest entry is invalid");
  }
  const executablePath = win32.join(serviceRoot, ENV_LAUNCHER_NAME);
  assertPhysicalAncestors(serviceRoot, executablePath);
  const executable = readBoundRegularFile(executablePath, 64 << 20);
  if (executable.sha256 !== resource.sha256) {
    throw new Error("Windows environment helper SHA256 is invalid");
  }
  const probe = spawnSync(
    executablePath,
    [ENV_LAUNCHER_PROBE],
    {
      encoding: "utf8",
      windowsHide: true,
      timeout: 10_000,
      maxBuffer: 16 * 1024,
      stdio: ["ignore", "pipe", "ignore"],
    },
  );
  if (
    probe.error ||
    probe.status !== 0 ||
    !validateWindowsCodexEnvLauncherProbeV1(
      String(probe.stdout ?? ""),
      resource.componentVersion,
    )
  ) {
    throw new Error("Windows environment helper probe is invalid");
  }
  const afterProbe = readBoundRegularFile(executablePath, 64 << 20);
  if (afterProbe.sha256 !== executable.sha256) {
    throw new Error("Windows environment helper changed during attestation");
  }
  if (mayUseFullTreeCache) {
    fullyAttestedResourceRoots.add(cacheKey);
  }
  return Object.freeze({
    executablePath,
    manifestSha256: manifestFile.sha256,
    executableSha256: executable.sha256,
    version: resource.componentVersion,
  });
}

export function runAttestedWindowsCodexEnvLauncherV1(input: Readonly<{
  serviceRoot: string;
  expectedVersion?: string;
  trustedResourceSets?: readonly TrustedWindowsServiceResourceSetV1[];
  trustedResourceSet?: TrustedWindowsServiceResourceSetV1;
  args: readonly string[];
  stdin?: string;
  timeoutMs?: number;
  maxBuffer?: number;
}>): SpawnSyncReturns<string> {
  const before = attestWindowsCodexEnvLauncherV1(input);
  const result = spawnSync(
    before.executablePath,
    [...input.args],
    {
      input: input.stdin,
      encoding: "utf8",
      windowsHide: true,
      timeout: input.timeoutMs ?? 10_000,
      maxBuffer: input.maxBuffer ?? 16 * 1024,
      stdio: ["pipe", "pipe", "pipe"],
    },
  );
  const after = attestWindowsCodexEnvLauncherV1(input);
  if (
    after.executablePath.toLowerCase() !==
      before.executablePath.toLowerCase() ||
    after.manifestSha256 !== before.manifestSha256 ||
    after.executableSha256 !== before.executableSha256 ||
    after.version !== before.version
  ) {
    throw new Error("Windows environment helper attestation changed");
  }
  return result;
}

/**
 * Runtime-only launcher path. Release/package hashes are build-time gates and
 * must not prevent an already installed client from using its protected
 * credential helper after a compatible incremental runtime update. Keep the
 * runtime boundary on the machine-protected service directory, its ACL, the
 * canonical regular non-reparse executable and the helper's semantic probe.
 */
export function runProtectedWindowsCodexEnvLauncherRuntimeV1(input: Readonly<{
  serviceRoot: string;
  args: readonly string[];
  stdin?: string;
  timeoutMs?: number;
  maxBuffer?: number;
}>): SpawnSyncReturns<string> {
  if (process.platform !== "win32") {
    throw new Error("Windows environment helper is unavailable");
  }
  const serviceRoot = checkedWindowsAbsolutePath(
    input.serviceRoot,
    "service root",
  );
  assertPhysicalDirectoryChain(serviceRoot);
  assertProtectedWindowsServiceResourceAclV1(serviceRoot);
  const executablePath = win32.join(serviceRoot, ENV_LAUNCHER_NAME);
  assertPhysicalAncestors(serviceRoot, executablePath);
  const before = lstatSync(executablePath);
  assertRegularFile(before, 64 << 20);
  if (
    realpathSync.native(executablePath).toLowerCase() !==
      win32.resolve(executablePath).toLowerCase()
  ) {
    throw new Error("Windows environment helper path is not canonical");
  }
  const probe = spawnSync(executablePath, [ENV_LAUNCHER_PROBE], {
    encoding: "utf8",
    windowsHide: true,
    timeout: 10_000,
    maxBuffer: 16 * 1024,
    stdio: ["ignore", "pipe", "ignore"],
  });
  if (
    probe.error ||
    probe.status !== 0 ||
    !validateWindowsCodexEnvLauncherProbeV1(String(probe.stdout ?? ""))
  ) {
    throw new Error("Windows environment helper probe is invalid");
  }
  const result = spawnSync(executablePath, [...input.args], {
    input: input.stdin,
    encoding: "utf8",
    windowsHide: true,
    timeout: input.timeoutMs ?? 10_000,
    maxBuffer: input.maxBuffer ?? 16 * 1024,
    stdio: ["pipe", "pipe", "pipe"],
  });
  const after = lstatSync(executablePath);
  assertRegularFile(after, 64 << 20);
  if (
    !sameFile(before, after) ||
    before.size !== after.size ||
    before.mtimeMs !== after.mtimeMs ||
    realpathSync.native(executablePath).toLowerCase() !==
      win32.resolve(executablePath).toLowerCase()
  ) {
    throw new Error("Windows environment helper changed during execution");
  }
  return result;
}

export function readAttestedWindowsCodexProcessIdentityV1(input: Readonly<{
  serviceRoot: string;
  expectedVersion?: string;
  trustedResourceSets?: readonly TrustedWindowsServiceResourceSetV1[];
  trustedResourceSet?: TrustedWindowsServiceResourceSetV1;
  pid: number;
}>): WindowsCodexProcessIdentityV1 {
  if (!Number.isSafeInteger(input.pid) || input.pid <= 0) {
    throw new Error("Windows process identity PID is invalid");
  }
  try {
    const result = runAttestedWindowsCodexEnvLauncherV1({
      ...input,
      args: ["process-identity", String(input.pid)],
    });
    if (!result.error && result.status === 3) {
      return Object.freeze({ state: "dead" });
    }
    if (result.error || result.status !== 0) {
      return Object.freeze({ state: "unknown" });
    }
    const payload = JSON.parse(String(result.stdout ?? "").trim()) as
      Record<string, unknown>;
    if (
      Object.keys(payload).sort().join(",") !==
        "creationTicks,kind,pid,schemaVersion" ||
      payload.schemaVersion !== 1 ||
      payload.kind !== "windows-process-identity" ||
      payload.pid !== input.pid ||
      typeof payload.creationTicks !== "string" ||
      !DECIMAL_U64.test(payload.creationTicks) ||
      BigInt(payload.creationTicks) >
        18_446_744_073_709_551_615n
    ) {
      return Object.freeze({ state: "unknown" });
    }
    return Object.freeze({
      state: "alive",
      creationTicks: payload.creationTicks,
    });
  } catch {
    return Object.freeze({ state: "unknown" });
  }
}

/**
 * Handoff-only PID/creation-time probe. The authenticated mutation fence and
 * signed lease already bind the update owner; this probe therefore relies on
 * the protected, non-reparse service path and semantic release version, not
 * Build IDs or resource/per-file hashes that may legitimately change during
 * replacement.
 */
export function readWindowsCodexProcessIdentityForUpdateHandoffV1(
  input: Readonly<{
    serviceRoot: string;
    allowedReleaseVersions: readonly string[];
    pid: number;
  }>,
): WindowsCodexProcessIdentityV1 {
  if (!Number.isSafeInteger(input.pid) || input.pid <= 0) {
    throw new Error("Windows process identity PID is invalid");
  }
  try {
    if (process.platform !== "win32") {
      return Object.freeze({ state: "unknown" });
    }
    const allowedReleaseVersions = [...new Set(
      input.allowedReleaseVersions,
    )];
    if (
      allowedReleaseVersions.length < 1
      || allowedReleaseVersions.length > 4
      || allowedReleaseVersions.some(
        version => !FORMAL_SEMVER.test(version),
      )
    ) {
      return Object.freeze({ state: "unknown" });
    }
    const serviceRoot = checkedWindowsAbsolutePath(
      input.serviceRoot,
      "service root",
    );
    assertPhysicalDirectoryChain(serviceRoot);
    assertProtectedWindowsServiceResourceAclV1(serviceRoot);
    const manifestPath = win32.join(
      serviceRoot,
      RESOURCE_RELEASE_FILE,
    );
    const manifest = parseObject(
      readBoundRegularFileBytes(manifestPath, 1 << 20),
    );
    if (
      manifest.schemaVersion !== 1
      || manifest.kind !== RESOURCE_RELEASE_KIND
      || typeof manifest.releaseVersion !== "string"
      || !allowedReleaseVersions.includes(manifest.releaseVersion)
    ) {
      return Object.freeze({ state: "unknown" });
    }
    const executablePath = win32.join(
      serviceRoot,
      ENV_LAUNCHER_NAME,
    );
    assertPhysicalAncestors(serviceRoot, executablePath);
    const before = lstatSync(executablePath);
    assertRegularFile(before, 64 << 20);
    if (
      realpathSync.native(executablePath).toLowerCase()
      !== win32.resolve(executablePath).toLowerCase()
    ) {
      return Object.freeze({ state: "unknown" });
    }
    const result = spawnSync(
      executablePath,
      ["process-identity", String(input.pid)],
      {
        encoding: "utf8",
        windowsHide: true,
        timeout: 10_000,
        maxBuffer: 16 * 1024,
        stdio: ["ignore", "pipe", "ignore"],
      },
    );
    const after = lstatSync(executablePath);
    assertRegularFile(after, 64 << 20);
    if (
      !sameFile(before, after)
      || before.size !== after.size
      || before.mtimeMs !== after.mtimeMs
    ) {
      return Object.freeze({ state: "unknown" });
    }
    if (!result.error && result.status === 3) {
      return Object.freeze({ state: "dead" });
    }
    if (result.error || result.status !== 0) {
      return Object.freeze({ state: "unknown" });
    }
    const payload = JSON.parse(String(result.stdout ?? "").trim()) as
      Record<string, unknown>;
    if (
      Object.keys(payload).sort().join(",") !==
        "creationTicks,kind,pid,schemaVersion"
      || payload.schemaVersion !== 1
      || payload.kind !== "windows-process-identity"
      || payload.pid !== input.pid
      || typeof payload.creationTicks !== "string"
      || !DECIMAL_U64.test(payload.creationTicks)
      || BigInt(payload.creationTicks) >
        18_446_744_073_709_551_615n
    ) {
      return Object.freeze({ state: "unknown" });
    }
    return Object.freeze({
      state: "alive",
      creationTicks: payload.creationTicks,
    });
  } catch {
    return Object.freeze({ state: "unknown" });
  }
}

export function validateWindowsCodexEnvLauncherProbeV1(
  text: string,
  expectedVersion?: string,
): boolean {
  try {
    const payload = JSON.parse(String(text).trim()) as
      Record<string, unknown>;
    if (
      Object.keys(payload).sort().join(",") !==
        "capabilities,name,schemaVersion,version" ||
      payload.schemaVersion !== 1 ||
      payload.name !== "codexpp-env-launcher" ||
      typeof payload.version !== "string" ||
      !FORMAL_SEMVER.test(payload.version) ||
      (
        expectedVersion !== undefined &&
        payload.version !== expectedVersion
      ) ||
      !payload.capabilities ||
      typeof payload.capabilities !== "object" ||
      Array.isArray(payload.capabilities)
    ) {
      return false;
    }
    const capabilities = payload.capabilities as
      Record<string, unknown>;
    return (
      Object.keys(capabilities).sort().join("\0") ===
        [...ENV_LAUNCHER_CAPABILITIES].sort().join("\0") &&
      Object.values(capabilities).every((value) => value === true)
    );
  } catch {
    return false;
  }
}

function checkedWindowsAbsolutePath(
  value: string,
  label: string,
): string {
  if (
    typeof value !== "string" ||
    value.length < 3 ||
    value.length > 4_096 ||
    value.includes("\0") ||
    !/^[A-Za-z]:[\\/]/.test(value) ||
    !win32.isAbsolute(value)
  ) {
    throw new Error(`Windows environment helper ${label} is invalid`);
  }
  return win32.resolve(value);
}

function attestFullWindowsServiceResourceSetV1(
  serviceRoot: string,
  manifest: Record<string, unknown>,
  trust: TrustedWindowsServiceResourceSetV1,
): void {
  const resources = manifest.resources as unknown[];
  if (
    typeof manifest.releaseVersion !== "string" ||
    !FORMAL_SEMVER.test(manifest.releaseVersion)
  ) {
    throw new Error("Windows service resource-set version is invalid");
  }
  const releaseVersion = manifest.releaseVersion;
  const names = new Set<string>();
  const fileNames = new Set<string>();
  const components = resources.map((raw) => {
    const resource = asObject(raw);
    if (
      !resource ||
      Object.keys(resource).sort().join(",") !==
        "componentVersion,fileName,name,releaseVersion,resourcePath,sha256" ||
      typeof resource.name !== "string" ||
      !Object.hasOwn(REQUIRED_RESOURCE_PATHS, resource.name) ||
      names.has(resource.name) ||
      resource.releaseVersion !== releaseVersion ||
      typeof resource.componentVersion !== "string" ||
      !isCanonicalVersion(resource.componentVersion) ||
      typeof resource.fileName !== "string" ||
      typeof resource.resourcePath !== "string" ||
      typeof resource.sha256 !== "string" ||
      !SHA256.test(resource.sha256)
    ) {
      throw new Error("Windows service resource-set entry is invalid");
    }
    const expected = REQUIRED_RESOURCE_PATHS[
      resource.name as keyof typeof REQUIRED_RESOURCE_PATHS
    ];
    if (
      resource.fileName !== expected.fileName ||
      resource.resourcePath !== expected.resourcePath ||
      fileNames.has(resource.fileName.toLowerCase())
    ) {
      throw new Error("Windows service resource-set path is invalid");
    }
    names.add(resource.name);
    fileNames.add(resource.fileName.toLowerCase());
    const filePath = win32.resolve(
      serviceRoot,
      ...resource.fileName.split("/"),
    );
    assertPhysicalAncestors(serviceRoot, filePath);
    const actual = readBoundRegularFile(filePath, 512 << 20);
    if (actual.sha256 !== resource.sha256) {
      throw new Error("Windows service resource-set SHA256 is invalid");
    }
    return {
      name: resource.name,
      version: resource.componentVersion,
      releaseVersion,
      fileName: resource.fileName,
      resourcePath: resource.resourcePath,
      sha256: resource.sha256,
    };
  });
  if (
    [...names].sort().join("\0") !==
      REQUIRED_RESOURCE_NAMES.join("\0")
  ) {
    throw new Error("Windows service resource-set names are invalid");
  }
  components.sort(compareCanonicalComponents);
  const computed = createHash("sha256")
    .update(JSON.stringify({
      schemaVersion: 1,
      kind: RESOURCE_SET_KIND,
      releaseVersion,
      components,
    }), "utf8")
    .digest("hex");
  if (
    computed !== manifest.resourceSetSha256 ||
    computed !== trust.resourceSetSha256
  ) {
    throw new Error("Windows service resource-set digest is invalid");
  }
}

function checkedResourceSetTrust(
  raw: TrustedWindowsServiceResourceSetV1,
): TrustedWindowsServiceResourceSetV1 {
  if (
    !raw ||
    typeof raw !== "object" ||
    Object.keys(raw).sort().join(",") !==
      "releaseVersion,resourceSetSha256" ||
    typeof raw.releaseVersion !== "string" ||
    !FORMAL_SEMVER.test(raw.releaseVersion) ||
    typeof raw.resourceSetSha256 !== "string" ||
    !SHA256.test(raw.resourceSetSha256)
  ) {
    throw new Error("Windows service resource-set trust is invalid");
  }
  return Object.freeze({
    releaseVersion: raw.releaseVersion,
    resourceSetSha256: raw.resourceSetSha256,
  });
}

function selectResourceSetTrust(
  configured: readonly TrustedWindowsServiceResourceSetV1[] | undefined,
  legacyConfigured: TrustedWindowsServiceResourceSetV1 | undefined,
  manifest: Record<string, unknown>,
): TrustedWindowsServiceResourceSetV1 {
  if (configured !== undefined && legacyConfigured !== undefined) {
    throw new Error("Windows service resource-set trust is ambiguous");
  }
  const raw = configured ??
    (legacyConfigured
      ? [legacyConfigured]
      : [BUILT_IN_WINDOWS_SERVICE_RESOURCE_SET_TRUST_V1]);
  if (!Array.isArray(raw) || raw.length < 1 || raw.length > 4) {
    throw new Error("Windows service resource-set trust list is invalid");
  }
  const trusts: TrustedWindowsServiceResourceSetV1[] = [];
  const seen = new Set<string>();
  for (const item of raw) {
    const trust = checkedResourceSetTrust(item);
    const key = `${trust.releaseVersion}\0${trust.resourceSetSha256}`;
    if (seen.has(key)) continue;
    seen.add(key);
    trusts.push(trust);
  }
  const matches = trusts.filter(
    (trust) =>
      manifest.releaseVersion === trust.releaseVersion &&
      manifest.resourceSetSha256 === trust.resourceSetSha256,
  );
  if (matches.length !== 1) {
    throw new Error(
      "Windows environment helper does not match an allowed resource-set trust",
    );
  }
  return matches[0]!;
}

function sameResourceSetTrust(
  left: TrustedWindowsServiceResourceSetV1,
  right: TrustedWindowsServiceResourceSetV1,
): boolean {
  return (
    left.releaseVersion === right.releaseVersion &&
    left.resourceSetSha256 === right.resourceSetSha256
  );
}

function assertProtectedWindowsServiceResourceAclV1(
  serviceRoot: string,
): void {
  const codexPlusPlusRoot = win32.dirname(serviceRoot);
  const aiOpenToolRoot = win32.dirname(codexPlusPlusRoot);
  if (
    win32.basename(serviceRoot).toLowerCase() !== "service-host" ||
    win32.basename(codexPlusPlusRoot).toLowerCase() !==
      "codexplusplus" ||
    win32.basename(aiOpenToolRoot).toLowerCase() !== "aiopentool"
  ) {
    throw new Error("Windows service resource root identity is invalid");
  }
  const resourceFiles = [
    win32.join(serviceRoot, RESOURCE_RELEASE_FILE),
    ...Object.values(REQUIRED_RESOURCE_PATHS).map((resource) =>
      win32.join(serviceRoot, ...resource.fileName.split("/"))),
  ];
  const targetMap = new Map<string, string>();
  for (const target of [
    aiOpenToolRoot,
    codexPlusPlusRoot,
    serviceRoot,
  ]) {
    targetMap.set(target.toLowerCase(), target);
  }
  for (const filePath of resourceFiles) {
    let ancestor = win32.dirname(filePath);
    while (
      ancestor.length >= serviceRoot.length &&
      ancestor.toLowerCase().startsWith(serviceRoot.toLowerCase())
    ) {
      targetMap.set(ancestor.toLowerCase(), ancestor);
      if (ancestor.toLowerCase() === serviceRoot.toLowerCase()) break;
      ancestor = win32.dirname(ancestor);
    }
    targetMap.set(filePath.toLowerCase(), filePath);
  }
  const targets = [...targetMap.values()].sort((left, right) =>
    left.toLowerCase().localeCompare(right.toLowerCase()));
  const launcher = win32.join(serviceRoot, "codexpp-native-launcher.exe");
  const result = spawnSync(launcher, ["protected-paths-attest", "--", ...targets], {
    encoding: "utf8",
    windowsHide: true,
    timeout: 15_000,
    stdio: ["ignore", "pipe", "pipe"],
  });
  if (result.error || result.status !== 0) {
    const detail = String(result.stderr ?? "").trim().slice(0, 240);
    throw new Error(
      `Windows service resource ACL is invalid${detail ? `: ${detail}` : ""}`,
    );
  }
  const payload = JSON.parse(String(result.stdout ?? "")) as Record<string, unknown>;
  if (payload.schemaVersion !== 1 || payload.kind !== "codexpp-native-protected-paths-attest" || !Array.isArray(payload.verifiedPaths) || payload.verifiedPaths.length !== targets.length) {
    throw new Error("Windows service resource ACL is invalid");
  }
}

function compareCanonicalComponents(
  left: Record<string, string>,
  right: Record<string, string>,
): number {
  for (const key of [
    "name",
    "fileName",
    "version",
    "releaseVersion",
    "resourcePath",
    "sha256",
  ] as const) {
    if (left[key] < right[key]) return -1;
    if (left[key] > right[key]) return 1;
  }
  return 0;
}

function assertPhysicalDirectoryChain(directoryPath: string): void {
  const parsed = win32.parse(directoryPath);
  let current = parsed.root;
  assertPhysicalDirectory(current);
  for (const segment of directoryPath
    .slice(parsed.root.length)
    .split(/[\\/]+/)
    .filter(Boolean)) {
    current = win32.join(current, segment);
    assertPhysicalDirectory(current);
  }
}

function assertPhysicalDirectory(directoryPath: string): void {
  const state = lstatSync(directoryPath);
  if (!state.isDirectory() || state.isSymbolicLink()) {
    throw new Error("Windows environment helper directory is a reparse path");
  }
  if (
    realpathSync.native(directoryPath).toLowerCase() !==
      win32.resolve(directoryPath).toLowerCase()
  ) {
    throw new Error("Windows environment helper directory is a reparse path");
  }
}

function assertPhysicalAncestors(
  serviceRoot: string,
  filePath: string,
): void {
  const relative = win32.relative(serviceRoot, filePath);
  if (
    !relative ||
    relative === ".." ||
    relative.startsWith(`..${win32.sep}`) ||
    win32.isAbsolute(relative)
  ) {
    throw new Error("Windows environment helper escaped service root");
  }
  let current = serviceRoot;
  const segments = relative.split(/[\\/]+/).filter(Boolean);
  for (const segment of segments.slice(0, -1)) {
    current = win32.join(current, segment);
    assertPhysicalDirectory(current);
  }
}

function readBoundRegularFile(
  filePath: string,
  maxBytes: number,
): { bytes: Buffer; sha256: string } {
  const bytes = readBoundRegularFileBytes(filePath, maxBytes);
  return {
    bytes,
    sha256: createHash("sha256").update(bytes).digest("hex"),
  };
}

function readBoundRegularFileBytes(
  filePath: string,
  maxBytes: number,
): Buffer {
  const pathBefore = lstatSync(filePath);
  assertRegularFile(pathBefore, maxBytes);
  const realBefore = realpathSync.native(filePath);
  if (
    realBefore.toLowerCase() !==
      win32.resolve(filePath).toLowerCase()
  ) {
    throw new Error("Windows environment helper file is a reparse path");
  }
  let fd = -1;
  try {
    fd = openSync(filePath, "r");
    const openBefore = fstatSync(fd);
    assertRegularFile(openBefore, maxBytes);
    if (!sameFile(pathBefore, openBefore)) {
      throw new Error("Windows environment helper file changed before open");
    }
    const bytes = readFileSync(fd);
    const openAfter = fstatSync(fd);
    const pathAfter = lstatSync(filePath);
    assertRegularFile(openAfter, maxBytes);
    assertRegularFile(pathAfter, maxBytes);
    if (
      !sameFile(openBefore, openAfter) ||
      !sameFile(openAfter, pathAfter) ||
      openBefore.size !== openAfter.size ||
      openBefore.mtimeMs !== openAfter.mtimeMs ||
      bytes.length !== openAfter.size
    ) {
      throw new Error("Windows environment helper file changed while reading");
    }
    return bytes;
  } finally {
    if (fd >= 0) closeSync(fd);
  }
}

function assertRegularFile(
  state: Stats,
  maxBytes: number,
): void {
  if (
    !state.isFile() ||
    state.isSymbolicLink() ||
    state.nlink !== 1 ||
    !Number.isSafeInteger(state.size) ||
    state.size < 1 ||
    state.size > maxBytes
  ) {
    throw new Error("Windows environment helper file identity is invalid");
  }
}

function sameFile(
  left: Stats,
  right: Stats,
): boolean {
  return left.dev === right.dev && left.ino === right.ino;
}

function parseObject(bytes: Buffer): Record<string, unknown> {
  const value = JSON.parse(
    bytes.toString("utf8").replace(/^\uFEFF/, ""),
  ) as unknown;
  const object = asObject(value);
  if (!object) {
    throw new Error("Windows environment helper manifest is invalid");
  }
  return object;
}

/**
 * The protected runtime copy is encoded by Go after adding the package Build
 * ID, so its key order differs from the build-time JavaScript encoding. Rebuild
 * the closed, Build-ID-free manifest in its build-time order and require that
 * canonical identity to match the embedded trust anchor exactly.
 */
function matchesBuiltInResourceReleaseManifest(
  manifestFile: Readonly<{ bytes: Buffer; sha256: string }>,
  manifest: Readonly<Record<string, unknown>>,
): boolean {
  if (
    manifestFile.sha256 ===
    WINDOWS_SERVICE_RESOURCE_RELEASE_TRUST_V1.manifestSha256
  ) {
    return true;
  }
  const sourceBuildId = manifest.sourceBuildId;
  if (typeof sourceBuildId !== "string" || !SHA256.test(sourceBuildId)) {
    return false;
  }
  const normalized = Buffer.from(`${JSON.stringify({
    schemaVersion: manifest.schemaVersion,
    kind: manifest.kind,
    releaseVersion: manifest.releaseVersion,
    resources: manifest.resources,
    resourceSetSchemaVersion: manifest.resourceSetSchemaVersion,
    resourceSetSha256: manifest.resourceSetSha256,
  }, null, 2)}\n`, "utf8");
  return createHash("sha256").update(normalized).digest("hex") ===
    WINDOWS_SERVICE_RESOURCE_RELEASE_TRUST_V1.manifestSha256;
}

function asObject(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

function isCanonicalRelativePath(value: string): boolean {
  return (
    value.length > 0 &&
    value.length <= 1_024 &&
    !value.includes("\\") &&
    !value.includes("\0") &&
    !value.startsWith("/") &&
    !value.endsWith("/") &&
    value.split("/").every(
      (segment) =>
        segment.length > 0 &&
        segment !== "." &&
        segment !== "..",
    )
  );
}

function isCanonicalVersion(value: string): boolean {
  return (
    value.length > 0 &&
    value.length <= 128 &&
    value === value.trim() &&
    !/[\u0000-\u001f\u007f]/.test(value)
  );
}
