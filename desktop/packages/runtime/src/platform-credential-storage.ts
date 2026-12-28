import { spawnSync } from "node:child_process";
import { win32 } from "node:path";
import type { BridgeCredentialStorage } from "./aiopentool-bridge-client";
import {
  runProtectedWindowsCodexEnvLauncherRuntimeV1,
  validateWindowsCodexEnvLauncherProbeV1,
} from "./windows-codex-env-launcher-attestation";

type SafeStorageLike = {
  isEncryptionAvailable?: () => boolean;
  encryptString?: (value: string) => Buffer;
  decryptString?: (value: Buffer) => string;
};

const WINDOWS_DPAPI_MAGIC = Buffer.from("codexpp-dpapi-v1\0", "ascii");
const WINDOWS_DPAPI_TIMEOUT_MS = 10_000;
const WINDOWS_CANONICAL_CREDENTIAL_HELPER = "codexpp-codex-env-launcher.exe";
const WINDOWS_SERVICE_RESOURCE_RELATIVE_PATH = ["AiOpenTool", "CodexPlusPlus", "service-host"] as const;
const WINDOWS_COMMON_APPDATA_REGISTRY = String.raw`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\Shell Folders`;

export type WindowsDpapiTransform = (mode: "protect" | "unprotect", input: Buffer) => Buffer;

export function createPlatformCredentialStorage(
  safeStorage: SafeStorageLike | null | undefined,
  platform: NodeJS.Platform = process.platform,
  dpapiTransform: WindowsDpapiTransform = windowsDpapi,
): BridgeCredentialStorage {
  if (platform === "win32") {
    return createWindowsCredentialStorage(safeStorage, dpapiTransform);
  }
  return createElectronCredentialStorage(safeStorage);
}

function createWindowsCredentialStorage(
  safeStorage: SafeStorageLike | null | undefined,
  dpapiTransform: WindowsDpapiTransform,
): BridgeCredentialStorage {
  return {
    isEncryptionAvailable: () => true,
    encryptString: (value) =>
      Buffer.concat([WINDOWS_DPAPI_MAGIC, dpapiTransform("protect", Buffer.from(value, "utf8"))]),
    decryptString: (value) => {
      if (value.subarray(0, WINDOWS_DPAPI_MAGIC.length).equals(WINDOWS_DPAPI_MAGIC)) {
        return dpapiTransform("unprotect", value.subarray(WINDOWS_DPAPI_MAGIC.length)).toString("utf8");
      }
      if (electronSafeStorageAvailable(safeStorage)) {
        return safeStorage!.decryptString!(value);
      }
      return dpapiTransform("unprotect", value).toString("utf8");
    },
  };
}

function createElectronCredentialStorage(
  safeStorage: SafeStorageLike | null | undefined,
): BridgeCredentialStorage {
  return {
    isEncryptionAvailable: () => electronSafeStorageAvailable(safeStorage),
    encryptString: (value) => {
      if (!electronSafeStorageAvailable(safeStorage)) {
        throw new Error("System credential encryption is unavailable.");
      }
      return safeStorage!.encryptString!(value);
    },
    decryptString: (value) => {
      if (!electronSafeStorageAvailable(safeStorage)) {
        throw new Error("System credential encryption is unavailable.");
      }
      return safeStorage!.decryptString!(value);
    },
  };
}

function electronSafeStorageAvailable(
  safeStorage: SafeStorageLike | null | undefined,
): boolean {
  if (
    typeof safeStorage?.encryptString !== "function" ||
    typeof safeStorage?.decryptString !== "function"
  ) {
    return false;
  }
  if (typeof safeStorage.isEncryptionAvailable !== "function") return true;
  try {
    return safeStorage.isEncryptionAvailable();
  } catch {
    return false;
  }
}

function windowsDpapi(mode: "protect" | "unprotect", input: Buffer): Buffer {
  // Only the protected canonical service resource is eligible to receive
  // credential bytes. Package/resource hashes are packaging gates, not a
  // runtime availability gate: compatible incremental updates must not lock
  // users out merely because the installed resource set differs by version.
  // Credential bytes still never reach PowerShell/.NET or a user-writable
  // fallback executable.
  for (const helper of windowsCredentialHelperCandidates()) {
    try {
      const result = runProtectedWindowsCodexEnvLauncherRuntimeV1({
        serviceRoot: win32.dirname(helper),
        args: ["dpapi", mode],
        stdin: input.toString("base64"),
        timeoutMs: WINDOWS_DPAPI_TIMEOUT_MS,
        maxBuffer: 1024 * 1024,
      });
      if (!result.error && result.status === 0 && result.stdout.trim()) {
        return Buffer.from(result.stdout.trim(), "base64");
      }
    } catch {}
  }
  throw new Error(`Windows credential ${mode} operation failed: protected native helper unavailable.`);
}

export function validateWindowsCredentialHelperProbeV1(
  text: string,
): boolean {
  return validateWindowsCodexEnvLauncherProbeV1(text);
}

export function windowsCredentialHelperCandidates(input: {
  commonApplicationData?: string | null;
  resourcesPath?: string | null;
} = {}): string[] {
  const commonApplicationData = input.commonApplicationData === undefined
    ? readWindowsCommonApplicationData()
    : input.commonApplicationData;
  const candidates: string[] = [];
  const serviceRoot = windowsServiceResourceRoot(commonApplicationData);
  if (serviceRoot) candidates.push(win32.join(serviceRoot, WINDOWS_CANONICAL_CREDENTIAL_HELPER));
  return [...new Set(candidates.map((candidate) => candidate.trim()).filter(Boolean))];
}

function readWindowsCommonApplicationData(): string | null {
  // This lookup only resolves the protected service-resource location. Secret
  // bytes are never passed to reg.exe; DPAPI data only travels over stdio to
  // the verified native helper.
  const result = spawnSync(
    "reg.exe",
    ["query", WINDOWS_COMMON_APPDATA_REGISTRY, "/v", "Common AppData"],
    {
      encoding: "utf8",
      windowsHide: true,
      timeout: 3_000,
      maxBuffer: 64 * 1024,
    },
  );
  if (result.error || result.status !== 0) return null;
  const match = result.stdout.match(/^\s*Common AppData\s+REG_\w+\s+(.+?)\s*$/im);
  const value = match?.[1]?.trim() ?? "";
  return value && !value.includes("%") && win32.isAbsolute(value) ? win32.resolve(value) : null;
}

function windowsServiceResourceRoot(commonApplicationData: string | null): string | null {
  if (!commonApplicationData || !win32.isAbsolute(commonApplicationData)) return null;
  const commonRoot = win32.resolve(commonApplicationData);
  const resourceRoot = win32.resolve(commonRoot, ...WINDOWS_SERVICE_RESOURCE_RELATIVE_PATH);
  const relative = win32.relative(commonRoot, resourceRoot);
  if (!relative || relative === ".." || relative.startsWith(`..${win32.sep}`) || win32.isAbsolute(relative)) {
    return null;
  }
  return resourceRoot;
}
