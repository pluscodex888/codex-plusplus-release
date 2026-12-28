import { createHash } from "node:crypto";
import { createReadStream } from "node:fs";
import {
  mkdir,
  open,
  readFile,
  rename,
  rm,
  stat,
  writeFile,
} from "node:fs/promises";
import { isIP } from "node:net";
import { basename, dirname, join, resolve, sep } from "node:path";
import { lookup } from "node:dns/promises";
import { request as httpsRequest } from "node:https";
import { Readable } from "node:stream";

export const IMAGE_DELIVERY_CAPABILITY = "image-delivery-v1";
export const IMAGE_DELIVERY_ACCEPT = Object.freeze([
  "inline_b64",
  "direct_url",
  "cdn_asset_v1",
] as const);

export type ImageDeliveryMode = "inline_b64" | "direct_url" | "cdn_asset";
export type ImageDeliveryProtocol = "openai-images-v1" | "asset-id-v1";
export type PartialImageDeliveryMode = "inline_b64" | "none";

export interface ImageDeliverySelection {
  finalMode: ImageDeliveryMode;
  partialMode: PartialImageDeliveryMode;
  protocol: ImageDeliveryProtocol;
  domainRevision: number;
}

export interface ImageDeliveryDescriptor {
  mode: ImageDeliveryMode;
  protocol: ImageDeliveryProtocol;
  imageId?: string;
  ticket?: string;
  expiresAt?: number;
  domainRevision?: number;
  mimeType?: string;
  sizeBytes?: number;
  sha256?: string;
}

export interface ValidatedImageDeliveryResponse {
  selection: ImageDeliverySelection;
  items: Array<{
    source: Record<string, unknown>;
    descriptor: ImageDeliveryDescriptor;
  }>;
}

export interface ImageDeliveryProfile {
  enabled: true;
  protocol: "asset-id-v1";
  supportedDeliveryModes: ImageDeliveryMode[];
  publicBaseUrl: string;
  domainRevision: number;
  assetTtlSeconds: number;
  maxParallelRanges: number;
  profileExpiresAtMs: number;
}

export class ImageDeliveryError extends Error {
  constructor(public readonly code: string) {
    super(code);
    this.name = "ImageDeliveryError";
  }
}

function fail(code: string): never {
  throw new ImageDeliveryError(code);
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

function requiredString(value: unknown): string {
  return typeof value === "string" && value.trim() === value && value.length > 0
    ? value
    : fail("image_delivery_protocol_mismatch");
}

function safeInteger(value: unknown): number {
  const numeric = Number(value);
  return Number.isSafeInteger(numeric) && numeric >= 0
    ? numeric
    : fail("image_delivery_protocol_mismatch");
}

export function normalizeImageDeliverySelection(value: unknown): ImageDeliverySelection | null {
  const record = asRecord(value);
  if (!record) return null;
  const finalMode = String(record.finalMode ?? record.final_mode ?? "") as ImageDeliveryMode;
  const partialMode = String(record.partialMode ?? record.partial_mode ?? "") as PartialImageDeliveryMode;
  const protocol = String(record.protocol ?? "") as ImageDeliveryProtocol;
  const domainRevision = safeInteger(record.domainRevision ?? record.domain_revision ?? 0);
  if (!(["inline_b64", "direct_url", "cdn_asset"] as string[]).includes(finalMode)) {
    fail("image_delivery_protocol_mismatch");
  }
  if (partialMode !== "inline_b64" && partialMode !== "none") {
    fail("image_delivery_protocol_mismatch");
  }
  if (
    (finalMode === "cdn_asset" && (protocol !== "asset-id-v1" || domainRevision <= 0)) ||
    (finalMode !== "cdn_asset" && (protocol !== "openai-images-v1" || domainRevision !== 0))
  ) {
    fail("image_delivery_protocol_mismatch");
  }
  return { finalMode, partialMode, protocol, domainRevision };
}

export function sameImageDeliverySelection(
  left: ImageDeliverySelection,
  right: ImageDeliverySelection,
): boolean {
  return left.finalMode === right.finalMode &&
    left.partialMode === right.partialMode &&
    left.protocol === right.protocol &&
    left.domainRevision === right.domainRevision;
}

function normalizeDescriptor(value: unknown): ImageDeliveryDescriptor {
  const record = asRecord(value);
  if (!record) fail("image_delivery_protocol_mismatch");
  const mode = String(record.mode ?? "") as ImageDeliveryMode;
  const protocol = String(record.protocol ?? "") as ImageDeliveryProtocol;
  if (!(["inline_b64", "direct_url", "cdn_asset"] as string[]).includes(mode)) {
    fail("image_delivery_protocol_mismatch");
  }
  if (
    (mode === "cdn_asset" && protocol !== "asset-id-v1") ||
    (mode !== "cdn_asset" && protocol !== "openai-images-v1")
  ) {
    fail("image_delivery_protocol_mismatch");
  }
  if (mode !== "cdn_asset") return { mode, protocol };
  const imageId = requiredString(record.image_id ?? record.imageId);
  const ticket = requiredString(record.ticket);
  const expiresAt = safeInteger(record.expires_at ?? record.expiresAt);
  const domainRevision = safeInteger(record.domain_revision ?? record.domainRevision);
  const mimeType = requiredString(record.mime_type ?? record.mimeType).toLowerCase();
  const sizeBytes = safeInteger(record.size_bytes ?? record.sizeBytes);
  const sha256 = requiredString(record.sha256).toLowerCase();
  if (
    !/^img_[0-9]{10}_[a-f0-9]{32}$/.test(imageId) ||
    ticket.length > 4096 ||
    expiresAt <= 0 ||
    domainRevision <= 0 ||
    sizeBytes <= 0 ||
    !/^[a-f0-9]{64}$/.test(sha256) ||
    !ALLOWED_IMAGE_MIME_TYPES.has(mimeType)
  ) {
    fail("image_delivery_protocol_mismatch");
  }
  return { mode, protocol, imageId, ticket, expiresAt, domainRevision, mimeType, sizeBytes, sha256 };
}

export function validateImageDeliveryResponse(
  value: unknown,
  expectedSelection?: ImageDeliverySelection | null,
): ValidatedImageDeliveryResponse {
  const response = asRecord(value);
  const selection = normalizeImageDeliverySelection(response?.image_delivery);
  if (!response || !selection || (expectedSelection && !sameImageDeliverySelection(selection, expectedSelection))) {
    fail("image_delivery_protocol_mismatch");
  }
  const data = Array.isArray(response.data) ? response.data : null;
  if (!data || data.length === 0) fail("image_delivery_protocol_mismatch");
  const items = data.map((value) => {
    const source = asRecord(value);
    if (!source) fail("image_delivery_protocol_mismatch");
    const descriptor = normalizeDescriptor(source.delivery);
    if (descriptor.mode !== selection.finalMode || descriptor.protocol !== selection.protocol) {
      fail("image_delivery_protocol_mismatch");
    }
    const b64 = typeof source.b64_json === "string" && source.b64_json.length > 0;
    const url = typeof source.url === "string" && source.url.length > 0;
    if (
      (descriptor.mode === "inline_b64" && (!b64 || url)) ||
      (descriptor.mode === "direct_url" && (!url || b64)) ||
      (descriptor.mode === "cdn_asset" && (b64 || descriptor.domainRevision !== selection.domainRevision))
    ) {
      fail("image_delivery_protocol_mismatch");
    }
    return { source, descriptor };
  });
  return { selection, items };
}

export function validateImageDeliveryProfile(value: unknown, now = Date.now()): ImageDeliveryProfile {
  const record = asRecord(value);
  if (!record || record.enabled !== true || record.protocol !== "asset-id-v1") {
    fail("image_delivery_profile_invalid");
  }
  const modes = Array.isArray(record.supported_delivery_modes)
    ? record.supported_delivery_modes.map(String)
    : [];
  if (
    modes.length === 0 ||
    new Set(modes).size !== modes.length ||
    modes.some((mode) => !(["inline_b64", "direct_url", "cdn_asset"] as string[]).includes(mode))
  ) {
    fail("image_delivery_profile_invalid");
  }
  const publicBaseUrl = validateProfileBaseUrl(record.public_base_url);
  const domainRevision = safePositiveProfileInteger(record.domain_revision);
  const assetTtlSeconds = safePositiveProfileInteger(record.asset_ttl_seconds);
  const maxParallelRanges = Math.min(8, safePositiveProfileInteger(record.max_parallel_ranges));
  const profileExpiresAtMs = safePositiveProfileInteger(record.profile_expires_at_ms);
  if (profileExpiresAtMs <= now) fail("image_delivery_profile_expired");
  return {
    enabled: true,
    protocol: "asset-id-v1",
    supportedDeliveryModes: modes as ImageDeliveryMode[],
    publicBaseUrl,
    domainRevision,
    assetTtlSeconds,
    maxParallelRanges,
    profileExpiresAtMs,
  };
}

function safePositiveProfileInteger(value: unknown): number {
  const numeric = Number(value);
  return Number.isSafeInteger(numeric) && numeric > 0
    ? numeric
    : fail("image_delivery_profile_invalid");
}

function validateProfileBaseUrl(value: unknown): string {
  let url: URL;
  try {
    url = new URL(requiredString(value));
  } catch {
    return fail("image_delivery_profile_invalid");
  }
  if (
    url.protocol !== "https:" ||
    url.username ||
    url.password ||
    url.search ||
    url.hash ||
    url.pathname !== "/" ||
    url.port ||
    isIP(url.hostname) !== 0 ||
    url.hostname.toLowerCase() === "localhost"
  ) {
    fail("image_delivery_profile_invalid");
  }
  return url.origin;
}

export function buildCdnImageUrl(
  profile: ImageDeliveryProfile,
  descriptor: ImageDeliveryDescriptor,
  nowSeconds = Math.floor(Date.now() / 1000),
): URL {
  if (
    descriptor.mode !== "cdn_asset" ||
    descriptor.protocol !== "asset-id-v1" ||
    !descriptor.imageId ||
    !descriptor.ticket ||
    !descriptor.expiresAt ||
    descriptor.expiresAt <= nowSeconds ||
    descriptor.domainRevision !== profile.domainRevision ||
    !/^img_[0-9]{10}_[a-f0-9]{32}$/.test(descriptor.imageId)
  ) {
    fail(descriptor.domainRevision !== profile.domainRevision
      ? "image_delivery_domain_revision_mismatch"
      : "image_delivery_protocol_mismatch");
  }
  const url = new URL(`/v1/images/${encodeURIComponent(descriptor.imageId)}`, `${profile.publicBaseUrl}/`);
  url.searchParams.set("ticket", descriptor.ticket);
  url.searchParams.set("expires", String(descriptor.expiresAt));
  return url;
}

export function decodeInlineImageBase64(
  value: unknown,
  maxBytes = DEFAULT_MAX_IMAGE_BYTES,
): Buffer {
  if (typeof value !== "string") fail("image_delivery_protocol_mismatch");
  const normalized = value
    .replace(/^data:image\/[a-z0-9.+-]+;base64,/i, "")
    .replace(/\s+/g, "");
  if (
    normalized.length === 0 ||
    normalized.length % 4 !== 0 ||
    !/^[A-Za-z0-9+/]+={0,2}$/.test(normalized)
  ) {
    fail("image_delivery_base64_invalid");
  }
  const bytes = Buffer.from(normalized, "base64");
  if (bytes.length === 0 || bytes.length > maxBytes) fail("image_delivery_size_mismatch");
  if (bytes.toString("base64") !== normalized) fail("image_delivery_base64_invalid");
  assertImageBytes(bytes);
  return bytes;
}

const ALLOWED_IMAGE_MIME_TYPES = new Set([
  "image/png",
  "image/jpeg",
  "image/webp",
  "image/gif",
]);
const DEFAULT_MAX_IMAGE_BYTES = 64 << 20;
const DEFAULT_RANGE_BYTES = 4 << 20;
const DEFAULT_PARALLEL_THRESHOLD = 8 << 20;
const REDIRECT_STATUSES = new Set([301, 302, 303, 307, 308]);

export interface ImageDownloadOptions {
  fetchImpl?: typeof fetch;
  now?: () => number;
  timeoutMs?: number;
  maxBytes?: number;
  resolveHost?: (hostname: string) => Promise<string[]>;
  /** Optional trusted caller cancellation; legacy downloads keep their policy. */
  signal?: AbortSignal;
}

async function directHttpsFetch(input: URL | string, init: RequestInit = {}): Promise<Response> {
  const url = input instanceof URL ? input : new URL(input);
  const headers = new Headers(init.headers);
  const requestHeaders: Record<string, string> = {};
  headers.forEach((value, name) => {
    requestHeaders[name] = value;
  });
  return await new Promise<Response>((resolveResponse, rejectResponse) => {
    const request = httpsRequest(url, {
      method: init.method ?? "GET",
      headers: requestHeaders,
      agent: false,
    });
    const signal = init.signal;
    const abort = () => request.destroy(signal?.reason instanceof Error
      ? signal.reason
      : new Error("image_delivery_download_aborted"));
    if (signal?.aborted) {
      abort();
      rejectResponse(signal.reason ?? new Error("image_delivery_download_aborted"));
      return;
    }
    signal?.addEventListener("abort", abort, { once: true });
    request.once("response", (incoming) => {
      const responseHeaders = new Headers();
      for (const [name, value] of Object.entries(incoming.headers)) {
        if (Array.isArray(value)) {
          for (const item of value) responseHeaders.append(name, item);
        } else if (value !== undefined) {
          responseHeaders.set(name, String(value));
        }
      }
      incoming.once("close", () => signal?.removeEventListener("abort", abort));
      resolveResponse(new Response(Readable.toWeb(incoming) as ReadableStream<Uint8Array>, {
        status: incoming.statusCode ?? 500,
        statusText: incoming.statusMessage,
        headers: responseHeaders,
      }));
    });
    request.once("error", (error) => {
      signal?.removeEventListener("abort", abort);
      rejectResponse(error);
    });
    request.end();
  });
}

export async function downloadDirectImage(
  rawUrl: string,
  options: ImageDownloadOptions = {},
): Promise<Buffer> {
  const fetchImpl = options.fetchImpl ?? directHttpsFetch as typeof fetch;
  const maxBytes = options.maxBytes ?? DEFAULT_MAX_IMAGE_BYTES;
  const timeoutMs = options.timeoutMs ?? 120_000;
  const signal = options.signal ? AbortSignal.any([options.signal, AbortSignal.timeout(timeoutMs)]) : undefined;
  signal?.throwIfAborted();
  let current = parseHttpsUrl(rawUrl, "image_delivery_direct_url_invalid");
  for (let redirects = 0; redirects <= 3; redirects += 1) {
    await waitForImageSignal(assertPublicDownloadHost(current, options.resolveHost), signal);
    signal?.throwIfAborted();
    const response = await waitForImageSignal(fetchImpl(current, {
      method: "GET",
      redirect: "manual",
      signal: signal ?? AbortSignal.timeout(timeoutMs),
    }), signal);
    if (REDIRECT_STATUSES.has(response.status)) {
      if (redirects === 3) fail("image_delivery_redirect_limit");
      const location = response.headers.get("location");
      await response.body?.cancel().catch(() => undefined);
      if (!location) fail("image_delivery_direct_url_invalid");
      current = parseHttpsUrl(new URL(location, current).toString(), "image_delivery_direct_url_invalid");
      continue;
    }
    if (!response.ok) fail(`image_delivery_download_http_${response.status}`);
    const bytes = await waitForImageSignal(readLimitedResponse(response, maxBytes), signal);
    signal?.throwIfAborted();
    assertImageBytes(bytes, response.headers.get("content-type"), undefined);
    return bytes;
  }
  return fail("image_delivery_redirect_limit");
}

async function waitForImageSignal<T>(work: Promise<T>, signal?: AbortSignal): Promise<T> {
  if (!signal) return work;
  let abort!: () => void;
  try {
    const canceled = new Promise<never>((_, reject) => { abort = () => reject(signal.reason); signal.addEventListener("abort", abort, { once: true }); if (signal.aborted) abort(); });
    return await Promise.race([work, canceled]);
  } finally { signal.removeEventListener("abort", abort); }
}

function parseHttpsUrl(value: string, errorCode: string): URL {
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return fail(errorCode);
  }
  if (url.protocol !== "https:" || url.username || url.password || isIP(url.hostname) !== 0) fail(errorCode);
  return url;
}

async function defaultResolveHost(hostname: string): Promise<string[]> {
  return (await lookup(hostname, { all: true, verbatim: true })).map((entry) => entry.address);
}

async function assertPublicDownloadHost(
  url: URL,
  resolver: ImageDownloadOptions["resolveHost"] = defaultResolveHost,
): Promise<void> {
  const hostname = url.hostname.toLowerCase();
  if (hostname === "localhost" || hostname.endsWith(".localhost")) fail("image_delivery_download_target_forbidden");
  let addresses: string[];
  try {
    addresses = await resolver!(hostname);
  } catch {
    return fail("image_delivery_download_dns_failed");
  }
  if (addresses.length === 0 || addresses.some((address) => !isPublicAddress(address))) {
    fail("image_delivery_download_target_forbidden");
  }
}

function isPublicAddress(address: string): boolean {
  if (address.includes(":")) {
    const normalized = address.toLowerCase();
    return normalized !== "::1" &&
      !normalized.startsWith("fc") &&
      !normalized.startsWith("fd") &&
      !normalized.startsWith("fe8") &&
      !normalized.startsWith("fe9") &&
      !normalized.startsWith("fea") &&
      !normalized.startsWith("feb") &&
      normalized !== "::";
  }
  const parts = address.split(".").map(Number);
  if (parts.length !== 4 || parts.some((part) => !Number.isInteger(part) || part < 0 || part > 255)) return false;
  const [a, b] = parts;
  return a !== 0 && a !== 10 && a !== 127 &&
    !(a === 169 && b === 254) &&
    !(a === 172 && b >= 16 && b <= 31) &&
    !(a === 192 && b === 168) &&
    !(a >= 224);
}

async function readLimitedResponse(response: Response, maxBytes: number): Promise<Buffer> {
  const declared = Number(response.headers.get("content-length") ?? 0);
  if (Number.isFinite(declared) && declared > maxBytes) fail("image_delivery_size_mismatch");
  if (!response.body) fail("image_delivery_download_empty");
  const reader = response.body.getReader();
  const chunks: Buffer[] = [];
  let total = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    const chunk = Buffer.from(value);
    total += chunk.length;
    if (total > maxBytes) {
      await reader.cancel().catch(() => undefined);
      fail("image_delivery_size_mismatch");
    }
    chunks.push(chunk);
  }
  return Buffer.concat(chunks, total);
}

interface CdnProbe {
  size: number;
  etag: string;
  mimeType: string;
  expiresAt: number;
  rangeSupported: boolean;
}

interface ResumeState {
  image_id: string;
  expires_at: number;
  etag: string;
  expected_size: number;
  sha256: string;
  completed_ranges: string[];
  temporary_file_path: string;
}

export interface CdnImageDownloadOptions extends ImageDownloadOptions {
  stateRoot: string;
  rangeBytes?: number;
  parallelThreshold?: number;
  rangeRebuildAttempt?: number;
}

export async function downloadCdnImage(
  descriptor: ImageDeliveryDescriptor,
  profile: ImageDeliveryProfile,
  options: CdnImageDownloadOptions,
): Promise<Buffer> {
  const now = options.now ?? Date.now;
  const maxBytes = options.maxBytes ?? DEFAULT_MAX_IMAGE_BYTES;
  const fetchImpl = options.fetchImpl ?? directHttpsFetch as typeof fetch;
  const url = buildCdnImageUrl(profile, descriptor, Math.floor(now() / 1000));
  await assertPublicDownloadHost(url, options.resolveHost);
  const expectedSize = descriptor.sizeBytes ?? fail("image_delivery_protocol_mismatch");
  if (expectedSize > maxBytes) fail("image_delivery_size_mismatch");
  await mkdir(options.stateRoot, { recursive: true });
  const stateKey = createHash("sha256").update(descriptor.imageId!).digest("hex");
  const statePath = join(options.stateRoot, `${stateKey}.json`);
  const temporaryPath = join(options.stateRoot, `${stateKey}.partial`);
  const finalPath = join(options.stateRoot, `${stateKey}.image`);
  let probe: CdnProbe;
  try {
    probe = await probeCdn(url, fetchImpl, options.timeoutMs ?? 120_000);
  } catch (error) {
    if (
      error instanceof ImageDeliveryError &&
      error.code === "image_delivery_asset_expired"
    ) {
      await rm(temporaryPath, { force: true });
      await rm(statePath, { force: true });
    }
    throw error;
  }
  validateProbe(probe, descriptor, maxBytes);
  if (await verifiedExistingFinal(finalPath, descriptor)) return readFile(finalPath);
  let state = await loadResumeState(statePath, options.stateRoot);
  if (!resumeStateMatches(state, descriptor, probe, temporaryPath)) {
    await rm(temporaryPath, { force: true });
    await rm(statePath, { force: true });
    state = null;
  }
  const completed = new Set(state?.completed_ranges ?? []);
  const ranges = buildRanges(
    probe.size,
    options.rangeBytes ?? DEFAULT_RANGE_BYTES,
    probe.rangeSupported && probe.size >= (options.parallelThreshold ?? DEFAULT_PARALLEL_THRESHOLD),
  );
  const handle = await openPartialDownloadFile(temporaryPath);
  let rangeFailure: unknown = null;
  try {
    await handle.truncate(probe.size);
    const parallel = ranges.length > 1 ? Math.min(8, profile.maxParallelRanges) : 1;
    for (let offset = 0; offset < ranges.length; offset += parallel) {
      if (Math.floor(now() / 1000) >= descriptor.expiresAt!) fail("image_delivery_asset_expired");
      const batch = ranges.slice(offset, offset + parallel).filter((range) => !completed.has(rangeKey(range)));
      await Promise.all(batch.map(async (range) => {
        const bytes = await fetchCdnRange(url, range, probe, fetchImpl, options.timeoutMs ?? 120_000, descriptor.expiresAt!, now);
        await handle.write(bytes, 0, bytes.length, range.start);
        completed.add(rangeKey(range));
      }));
      await writeJsonAtomic(statePath, {
        image_id: descriptor.imageId!,
        expires_at: descriptor.expiresAt!,
        etag: probe.etag,
        expected_size: probe.size,
        sha256: descriptor.sha256!,
        completed_ranges: [...completed].sort(),
        temporary_file_path: temporaryPath,
      } satisfies ResumeState);
    }
  } catch (error) {
    rangeFailure = error;
  } finally {
    await handle.close();
  }
  if (rangeFailure) {
    if (
      rangeFailure instanceof ImageDeliveryError &&
      rangeFailure.code === "image_delivery_range_invalid" &&
      (options.rangeRebuildAttempt ?? 0) < 1
    ) {
      await rm(temporaryPath, { force: true });
      await rm(statePath, { force: true });
      return downloadCdnImage(descriptor, profile, {
        ...options,
        rangeRebuildAttempt: (options.rangeRebuildAttempt ?? 0) + 1,
      });
    }
    if (
      rangeFailure instanceof ImageDeliveryError &&
      rangeFailure.code === "image_delivery_asset_expired"
    ) {
      await rm(temporaryPath, { force: true });
      await rm(statePath, { force: true });
    }
    throw rangeFailure;
  }
  if (completed.size !== ranges.length || (await stat(temporaryPath)).size !== probe.size) {
    fail("image_delivery_size_mismatch");
  }
  const digest = await sha256File(temporaryPath);
  if (digest !== descriptor.sha256) {
    await rm(temporaryPath, { force: true });
    await rm(statePath, { force: true });
    fail("image_delivery_sha256_mismatch");
  }
  const bytes = await readFile(temporaryPath);
  assertImageBytes(bytes, descriptor.mimeType, descriptor.sha256);
  await rm(finalPath, { force: true });
  await rename(temporaryPath, finalPath);
  await rm(statePath, { force: true });
  return bytes;
}

async function openPartialDownloadFile(path: string) {
  try {
    return await open(path, "r+");
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
    return await open(path, "w+");
  }
}

async function probeCdn(url: URL, fetchImpl: typeof fetch, timeoutMs: number): Promise<CdnProbe> {
  let response = await fetchImpl(url, { method: "HEAD", redirect: "manual", signal: AbortSignal.timeout(timeoutMs) });
  let ranged = false;
  const validHead = response.ok &&
    !!response.headers.get("content-length") &&
    !!response.headers.get("etag") &&
    !!response.headers.get("content-type") &&
    !!response.headers.get("x-image-expires-at") &&
    response.headers.get("accept-ranges")?.toLowerCase() === "bytes";
  if (!validHead) {
    await response.body?.cancel().catch(() => undefined);
    response = await fetchImpl(url, {
      method: "GET",
      headers: { Range: "bytes=0-0" },
      redirect: "manual",
      signal: AbortSignal.timeout(timeoutMs),
    });
    ranged = true;
  }
  if (response.status === 401 || response.status === 403) fail("image_delivery_download_unauthorized");
  if (response.status === 410) fail("image_delivery_asset_expired");
  if (!response.ok) fail(`image_delivery_download_http_${response.status}`);
  const contentRange = response.headers.get("content-range") ?? "";
  const totalFromRange = /\/([0-9]+)$/.exec(contentRange)?.[1];
  const size = Number(totalFromRange ?? response.headers.get("content-length") ?? 0);
  const expiresAt = Number(response.headers.get("x-image-expires-at") ?? 0);
  const result = {
    size,
    etag: response.headers.get("etag") ?? "",
    mimeType: (response.headers.get("content-type") ?? "").split(";", 1)[0].trim().toLowerCase(),
    expiresAt,
    rangeSupported: response.headers.get("accept-ranges")?.toLowerCase() === "bytes" || ranged && response.status === 206,
  };
  await response.body?.cancel().catch(() => undefined);
  return result;
}

function validateProbe(probe: CdnProbe, descriptor: ImageDeliveryDescriptor, maxBytes: number): void {
  if (
    !Number.isSafeInteger(probe.size) ||
    probe.size <= 0 ||
    probe.size > maxBytes ||
    probe.size !== descriptor.sizeBytes ||
    probe.expiresAt !== descriptor.expiresAt ||
    !probe.etag ||
    !ALLOWED_IMAGE_MIME_TYPES.has(probe.mimeType) ||
    probe.mimeType !== descriptor.mimeType
  ) {
    fail("image_delivery_probe_mismatch");
  }
}

function buildRanges(size: number, rangeBytes: number, split: boolean): Array<{ start: number; end: number }> {
  if (!split) return [{ start: 0, end: size - 1 }];
  const normalized = Math.max(1 << 20, Math.min(16 << 20, Math.floor(rangeBytes)));
  const ranges: Array<{ start: number; end: number }> = [];
  for (let start = 0; start < size; start += normalized) {
    ranges.push({ start, end: Math.min(size - 1, start + normalized - 1) });
  }
  return ranges;
}

function rangeKey(range: { start: number; end: number }): string {
  return `${range.start}-${range.end}`;
}

async function fetchCdnRange(
  url: URL,
  range: { start: number; end: number },
  probe: CdnProbe,
  fetchImpl: typeof fetch,
  timeoutMs: number,
  expiresAt: number,
  now: () => number,
): Promise<Buffer> {
  for (let attempt = 1; attempt <= 3; attempt += 1) {
    if (Math.floor(now() / 1000) >= expiresAt) fail("image_delivery_asset_expired");
    try {
      const response = await fetchImpl(url, {
        method: "GET",
        headers: {
          Range: `bytes=${range.start}-${range.end}`,
          "If-Range": probe.etag,
        },
        redirect: "manual",
        signal: AbortSignal.timeout(timeoutMs),
      });
      if (response.status === 401 || response.status === 403) fail("image_delivery_download_unauthorized");
      if (response.status === 410) fail("image_delivery_asset_expired");
      if (response.status === 416) fail("image_delivery_range_invalid");
      const wholeObject = range.start === 0 && range.end === probe.size - 1;
      if (response.status !== 206 && !(wholeObject && response.status === 200)) {
        if (response.status >= 500 && attempt < 3) continue;
        fail("image_delivery_range_response_invalid");
      }
      if (response.status === 206) {
        const match = /^bytes ([0-9]+)-([0-9]+)\/([0-9]+)$/i.exec(response.headers.get("content-range") ?? "");
        if (!match || Number(match[1]) !== range.start || Number(match[2]) !== range.end || Number(match[3]) !== probe.size) {
          fail("image_delivery_range_response_invalid");
        }
      }
      const expected = range.end - range.start + 1;
      const bytes = await readLimitedResponse(response, expected);
      if (bytes.length !== expected) fail("image_delivery_size_mismatch");
      return bytes;
    } catch (error) {
      if (error instanceof ImageDeliveryError || attempt >= 3) throw error;
      await new Promise((resolveDelay) => setTimeout(resolveDelay, 200 * (2 ** (attempt - 1))));
    }
  }
  return fail("image_delivery_download_failed");
}

async function loadResumeState(path: string, root: string): Promise<ResumeState | null> {
  try {
    const value = JSON.parse(await readFile(path, "utf8")) as ResumeState;
    const resolvedRoot = `${resolve(root)}${sep}`;
    if (
      !value ||
      typeof value !== "object" ||
      !Array.isArray(value.completed_ranges) ||
      !resolve(value.temporary_file_path).startsWith(resolvedRoot) ||
      basename(value.temporary_file_path).endsWith(".partial") === false
    ) return null;
    return value;
  } catch {
    return null;
  }
}

function resumeStateMatches(
  state: ResumeState | null,
  descriptor: ImageDeliveryDescriptor,
  probe: CdnProbe,
  temporaryPath: string,
): boolean {
  return !!state &&
    state.image_id === descriptor.imageId &&
    state.expires_at === descriptor.expiresAt &&
    state.etag === probe.etag &&
    state.expected_size === probe.size &&
    state.sha256 === descriptor.sha256 &&
    resolve(state.temporary_file_path) === resolve(temporaryPath);
}

async function writeJsonAtomic(path: string, value: ResumeState): Promise<void> {
  const temporary = `${path}.${process.pid}.tmp`;
  await mkdir(dirname(path), { recursive: true });
  await writeFile(temporary, `${JSON.stringify(value)}\n`, { encoding: "utf8", flag: "w" });
  await rm(path, { force: true });
  await rename(temporary, path);
}

async function sha256File(path: string): Promise<string> {
  const hash = createHash("sha256");
  await new Promise<void>((resolveHash, rejectHash) => {
    const stream = createReadStream(path);
    stream.on("data", (chunk) => hash.update(chunk));
    stream.once("error", rejectHash);
    stream.once("end", resolveHash);
  });
  return hash.digest("hex");
}

async function verifiedExistingFinal(path: string, descriptor: ImageDeliveryDescriptor): Promise<boolean> {
  try {
    const info = await stat(path);
    if (info.size !== descriptor.sizeBytes) return false;
    if (await sha256File(path) !== descriptor.sha256) return false;
    assertImageBytes(await readFile(path), descriptor.mimeType, descriptor.sha256);
    return true;
  } catch {
    return false;
  }
}

export function assertImageBytes(
  bytes: Buffer,
  expectedMimeType?: string | null,
  expectedSha256?: string,
): void {
  const mime = imageMimeFromMagic(bytes);
  if (!mime || (expectedMimeType && mime !== expectedMimeType.toLowerCase())) {
    fail("image_delivery_mime_mismatch");
  }
  if (expectedSha256 && createHash("sha256").update(bytes).digest("hex") !== expectedSha256) {
    fail("image_delivery_sha256_mismatch");
  }
}

export function imageMimeFromMagic(bytes: Buffer): string | null {
  if (bytes.length >= 8 && bytes.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]))) return "image/png";
  if (bytes.length >= 3 && bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) return "image/jpeg";
  if (bytes.length >= 12 && bytes.subarray(0, 4).toString("ascii") === "RIFF" && bytes.subarray(8, 12).toString("ascii") === "WEBP") return "image/webp";
  if (bytes.length >= 6 && /^GIF8[79]a$/.test(bytes.subarray(0, 6).toString("ascii"))) return "image/gif";
  return null;
}
