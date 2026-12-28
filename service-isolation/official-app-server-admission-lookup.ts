import { createHash, createHmac, timingSafeEqual } from "node:crypto";
import { promises as fs } from "node:fs";
import { homedir } from "node:os";
import { isAbsolute, join } from "node:path";
import type { IncomingMessage, ServerResponse } from "node:http";

export const ADMISSION_LOOKUP_PATH = "/codexpp/server-assistant/admission/lookup";
const POST_PATH = "/codexpp/server-assistant/sessions/sync";
const NONCE_HEADER = "x-aiopentool-assistant-admission-nonce";
const BODY_HEADER = "x-aiopentool-assistant-admission-body-sha256";
const LOOKUP_HEADER = "x-aiopentool-assistant-admission-lookup";
const ACCEPTED = "aiot.server-assistant.accepted.v1";
const PENDING = "aiot.server-assistant.pending.v1";
const STORE = "aiot.server-assistant.admission-store.v1";
const MAX_BYTES = 512 * 1024;
const LIFETIME = 10 * 60 * 1000;
const MAX_ENTRIES = 256;
const object = (value: unknown): value is Record<string, unknown> => value !== null && typeof value === "object" && !Array.isArray(value);
const nonceValue = (value: unknown): value is string => typeof value === "string" && /^[0-9a-f]{32}$/u.test(value);
const digestValue = (value: unknown): value is string => typeof value === "string" && /^[0-9a-f]{64}$/u.test(value);
const turnValue = (value: unknown): value is string => typeof value === "string" && /^[A-Za-z0-9_-]{1,256}$/u.test(value);
const sha = (value: Buffer | string): string => createHash("sha256").update(value).digest("hex");
const mac = (secret: string, ...values: string[]): string => createHmac("sha256", secret).update(values.join("\n")).digest("hex");
const equalMAC = (actual: unknown, expected: string): boolean => digestValue(actual)
  && timingSafeEqual(Buffer.from(actual, "hex"), Buffer.from(expected, "hex"));

/** Called only by the standalone assistant entry, never by a client payload. */
export function admissionDirectoryFromEnvironment(): string {
  const home = process.env.CODEXPP_CODEX_HOME?.trim() || process.env.CODEX_HOME?.trim() || join(homedir(), ".codex");
  return join(home, "server-assistant-admission-receipts");
}

export type AdmissionTicket = Readonly<{ nonce: string; requestSHA: string }>;
type Receipt = { turnId: string; status: "accepted" | "completed_before_response"; nativeControlSHA256?: string; admission_receipt: Record<string, string> };
type Entry = {
  ticket: AdmissionTicket;
  createdAt: number;
  expiresAt: number;
  state: "pending" | "accepted" | "unknown";
  receipt?: Receipt;
  waiters: Set<() => void>;
};
type Options = {
  secret?: string;
  directory?: string;
  retainsTurn: (turnId: string) => boolean;
  now?: () => number;
  onDiagnostic?: (code: string) => void;
};

/** Bounded metadata for reading a real acceptance, never dispatching a turn.
 * No prompt, tool argument/result, credentials or model invocation is stored.
 * A missing/expired/unknown record never proves that a dispatch did not start. */
export class AssistantAdmissionReceipts {
  private readonly entries = new Map<string, Entry>();
  private readonly ready: Promise<void>;
  private readonly secret?: string;
  private readonly file?: string;
  private readonly now: () => number;
  private dirty = false;
  private saving?: Promise<boolean>;
  private saveTimer?: ReturnType<typeof setTimeout>;
  private writeSequence = 0;
  private readonly diagnostics = new Map<string, number>();

  constructor(private readonly options: Options) {
    this.secret = options.secret && Buffer.byteLength(options.secret) >= 32 ? options.secret : undefined;
    this.file = options.directory && isAbsolute(options.directory) ? join(options.directory, "receipts.json") : undefined;
    this.now = options.now ?? Date.now;
    this.ready = this.secret && this.file ? this.load() : Promise.resolve();
  }

  private diagnostic(code: string): void {
    const last = this.diagnostics.get(code);
    if (last !== undefined && this.now() - last < 60_000) return;
    this.diagnostics.set(code, this.now());
    try { this.options.onDiagnostic?.(code); } catch { /* Diagnostics cannot fail the original request. */ }
  }

  private prune(): void {
    for (const [nonce, entry] of this.entries) if (entry.expiresAt <= this.now()) {
      this.entries.delete(nonce);
      for (const wake of entry.waiters) wake();
      entry.waiters.clear();
    }
  }

  begin(nonce: unknown, raw: Buffer): { ticket?: AdmissionTicket; duplicate?: boolean } {
    if (!this.secret || !nonceValue(nonce)) return {};
    this.prune();
    if (this.entries.has(nonce)) return { duplicate: true };
    // Metadata capacity must not become a new model request admission gate.
    if (this.entries.size >= MAX_ENTRIES) { this.diagnostic("admission_receipt_capacity"); return {}; }
    const ticket = Object.freeze({ nonce, requestSHA: sha(raw) });
    const now = this.now();
    this.entries.set(nonce, { ticket, createdAt: now, expiresAt: now + LIFETIME, state: "pending", waiters: new Set() });
    this.scheduleSave();
    return { ticket };
  }

  accepted(ticket: AdmissionTicket | undefined, result: unknown): void {
    if (!ticket || !this.secret) return;
    const entry = this.entries.get(ticket.nonce);
    if (!entry || entry.ticket !== ticket || entry.state !== "pending" || entry.expiresAt <= this.now()) return;
    if (!object(result) || !turnValue(result.turnId) || (result.status !== "accepted" && result.status !== "completed_before_response")
      || (result.nativeControlSHA256 !== undefined && !digestValue(result.nativeControlSHA256))) {
      this.unknown(ticket);
      return;
    }
    const nativeSHA = typeof result.nativeControlSHA256 === "string" ? result.nativeControlSHA256 : "";
    const proof = { schema: ACCEPTED, nonce: ticket.nonce, request_sha256: ticket.requestSHA, method: "POST", path: POST_PATH,
      turn_id: result.turnId, status: result.status, native_control_sha256: nativeSHA,
      signature: mac(this.secret, ACCEPTED, ticket.nonce, ticket.requestSHA, "POST", POST_PATH, result.turnId, result.status, nativeSHA) };
    entry.receipt = { turnId: result.turnId, status: result.status, ...(nativeSHA ? { nativeControlSHA256: nativeSHA } : {}), admission_receipt: proof };
    entry.state = "accepted";
    for (const wake of entry.waiters) wake();
    entry.waiters.clear();
    this.scheduleSave();
  }

  unknown(ticket: AdmissionTicket | undefined): void {
    if (!ticket) return;
    const entry = this.entries.get(ticket.nonce);
    // A response write failure after acceptance cannot revoke the real receipt.
    if (!entry || entry.ticket !== ticket || entry.state !== "pending") return;
    entry.state = "unknown";
    for (const wake of entry.waiters) wake();
    entry.waiters.clear();
    this.scheduleSave();
  }

  private send(res: ServerResponse, status: number, body: unknown): void {
    if (res.destroyed || res.writableEnded) return;
    const raw = JSON.stringify(body);
    res.writeHead(status, { "content-type": "application/json; charset=utf-8", "cache-control": "no-store", "content-length": Buffer.byteLength(raw) });
    res.end(raw);
  }

  private async wait(entry: Entry, req: IncomingMessage, res: ServerResponse): Promise<void> {
    if (entry.state !== "pending" || entry.waiters.size >= 16 || req.aborted || res.destroyed) return;
    await new Promise<void>(resolve => {
      const done = () => {
        clearTimeout(timer); entry.waiters.delete(done); req.removeListener("aborted", done); res.removeListener("close", done); resolve();
      };
      const timer = setTimeout(done, 3000);
      entry.waiters.add(done); req.once("aborted", done); res.once("close", done);
      if (entry.state !== "pending") done();
    });
  }

  async handleLookup(req: IncomingMessage, res: ServerResponse): Promise<boolean> {
    const url = new URL(req.url ?? "/", "http://127.0.0.1");
    if (url.pathname !== ADMISSION_LOOKUP_PATH) return false;
    if (req.method !== "GET" || url.search) { this.send(res, 405, { error: { code: "admission_lookup_get_required" } }); return true; }
    const nonce = req.headers[NONCE_HEADER], digest = req.headers[BODY_HEADER];
    if (!this.secret || !nonceValue(nonce) || !digestValue(digest)
      || !equalMAC(req.headers[LOOKUP_HEADER], mac(this.secret, "aiot.server-assistant.lookup.v1", nonce, digest, "POST", POST_PATH))) {
      this.send(res, 403, { error: { code: "admission_lookup_unauthorized" } }); return true;
    }
    // Loading a failed/corrupt cache must not block an original model request.
    await Promise.race([this.ready, new Promise<void>(resolve => { const timer = setTimeout(resolve, 100); timer.unref(); })]);
    this.prune();
    const entry = this.entries.get(nonce);
    if (!entry || entry.ticket.requestSHA !== digest) { this.send(res, 404, { error: { code: "admission_receipt_unavailable" } }); return true; }
    await this.wait(entry, req, res);
    if (res.destroyed) return true;
    if (this.entries.get(nonce) === entry && entry.expiresAt > this.now() && entry.state === "accepted" && entry.receipt && this.options.retainsTurn(entry.receipt.turnId)) {
      this.send(res, 200, entry.receipt);
    } else if (entry.state === "pending" && entry.expiresAt > this.now()) {
      this.send(res, 202, { status: "pending", admission_receipt: { schema: PENDING, nonce, request_sha256: digest, method: "POST", path: POST_PATH, state: "pending",
        signature: mac(this.secret, PENDING, nonce, digest, "POST", POST_PATH, "pending") } });
    } else {
      this.send(res, 404, { error: { code: "admission_receipt_unavailable" } });
    }
    return true;
  }

  private validStoredReceipt(value: unknown, ticket: AdmissionTicket): value is Receipt {
    if (!this.secret || !object(value) || !turnValue(value.turnId) || (value.status !== "accepted" && value.status !== "completed_before_response") || !object(value.admission_receipt)) return false;
    const r = value.admission_receipt;
    const nativeSHA = value.nativeControlSHA256 === undefined ? "" : value.nativeControlSHA256;
    if (nativeSHA !== "" && !digestValue(nativeSHA)) return false;
    return r.schema === ACCEPTED && r.nonce === ticket.nonce && r.request_sha256 === ticket.requestSHA && r.method === "POST" && r.path === POST_PATH
      && r.turn_id === value.turnId && r.status === value.status && r.native_control_sha256 === nativeSHA
      && equalMAC(r.signature, mac(this.secret, ACCEPTED, ticket.nonce, ticket.requestSHA, "POST", POST_PATH, value.turnId, value.status, nativeSHA as string));
  }

  private async load(): Promise<void> {
    try {
      const stat = await fs.lstat(this.file!);
      if (!stat.isFile() || stat.isSymbolicLink() || stat.size > MAX_BYTES) throw new Error("admission_receipt_store_bound");
      const raw = await fs.readFile(this.file!);
      if (raw.length > MAX_BYTES) throw new Error("admission_receipt_store_bound");
      const value: unknown = JSON.parse(raw.toString("utf8"));
      if (!object(value) || value.schema !== STORE || !Array.isArray(value.entries) || value.entries.length > MAX_ENTRIES) throw new Error("admission_receipt_store_schema");
      for (const item of value.entries) {
        if (!object(item) || !nonceValue(item.nonce) || !digestValue(item.requestSHA) || !Number.isSafeInteger(item.createdAt) || !Number.isSafeInteger(item.expiresAt)
          || (item.createdAt as number) > this.now() + 1000 || (item.expiresAt as number) <= this.now()
          || (item.expiresAt as number) > (item.createdAt as number) + LIFETIME || this.entries.has(item.nonce) || this.entries.size >= MAX_ENTRIES) continue;
        const ticket = Object.freeze({ nonce: item.nonce, requestSHA: item.requestSHA });
        const accepted = item.state === "accepted" && this.validStoredReceipt(item.receipt, ticket);
        this.entries.set(item.nonce, { ticket, createdAt: item.createdAt as number, expiresAt: item.expiresAt as number,
          state: accepted ? "accepted" : "unknown", ...(accepted ? { receipt: item.receipt as Receipt } : {}), waiters: new Set() });
      }
    } catch (error) {
      if (!object(error) || error.code !== "ENOENT") this.diagnostic("admission_receipt_store_unavailable");
    }
  }

  private scheduleSave(): void {
    if (!this.file || !this.secret) return;
    this.dirty = true;
    if (this.saving || this.saveTimer) return;
    this.saveTimer = setTimeout(() => { this.saveTimer = undefined; void this.save(); }, 50);
    this.saveTimer.unref();
  }

  /** Explicitly await metadata durability in tests/maintenance, never a model prerequisite. */
  async flush(): Promise<boolean> {
    if (this.saveTimer) { clearTimeout(this.saveTimer); this.saveTimer = undefined; }
    if (this.saving && !(await this.saving)) return false;
    if (this.saveTimer) { clearTimeout(this.saveTimer); this.saveTimer = undefined; }
    return this.dirty ? this.save() : !!this.file;
  }

  private save(): Promise<boolean> {
    if (this.saving) return this.saving;
    if (!this.file || !this.dirty) return Promise.resolve(false);
    const task = this.writeSnapshot();
    this.saving = task;
    void task.then(() => { this.saving = undefined; if (this.dirty) this.scheduleSave(); });
    return task;
  }

  private async writeSnapshot(): Promise<boolean> {
    const file = this.file;
    if (!file) return false;
    let temporary: string | undefined;
    try {
      await this.ready;
      this.prune();
      this.dirty = false;
      const entries = [...this.entries.values()].map(entry => ({ nonce: entry.ticket.nonce, requestSHA: entry.ticket.requestSHA,
        createdAt: entry.createdAt, expiresAt: entry.expiresAt, state: entry.state, ...(entry.receipt ? { receipt: entry.receipt } : {}) }));
      const raw = Buffer.from(JSON.stringify({ schema: STORE, entries }));
      if (raw.length > MAX_BYTES) throw new Error("admission_receipt_store_bound");
      const directory = file.slice(0, Math.max(file.lastIndexOf("/"), file.lastIndexOf("\\")));
      await fs.mkdir(directory, { recursive: true });
      temporary = file + "." + process.pid + "." + (++this.writeSequence) + ".tmp";
      await fs.writeFile(temporary, raw, { flag: "wx", mode: 0o600 });
      await fs.rename(temporary, file); temporary = undefined;
      return true;
    } catch {
      this.dirty = false;
      this.diagnostic("admission_receipt_store_write_failed");
      return false;
    } finally {
      if (temporary) await fs.unlink(temporary).catch(() => undefined);
    }
  }
}
