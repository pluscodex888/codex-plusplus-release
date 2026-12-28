import { parse } from "protobufjs";

/** Discovery only. These methods never authorize model, tool, or TeamRun execution. */
export const TEAM_READ_PROTOCOL = "team-read/v1";
export const TEAM_READ_METHOD = 80;
export const TEAM_READ_CANCEL_METHOD = 81;
export const TEAM_READ_MAX_BODY_BYTES = 1 << 20;
export const TEAM_READ_MAX_REQUEST_BYTES = 1024;
export type TeamReadResource = "capabilities" | "instances" | "instance";
export type TeamReadMethod = typeof TEAM_READ_METHOD | typeof TEAM_READ_CANCEL_METHOD;

// Field numbers mirror answergata/proto/bridge/v2/bridge.proto. Keep this isolated
// until both native and TS transports negotiate and consume the same extension.
const wire = parse(`syntax = "proto3";
message TeamReadRequest { uint32 protocol_version=1; string resource=2; uint64 team_id=3; }
message CancelRequest { string target_request_id=1; }`).root;
const readRequest = wire.lookupType("TeamReadRequest");
const cancelRequest = wire.lookupType("CancelRequest");

export class TeamReadProtocolError extends Error {
  readonly code = "team_read_invalid";
  constructor(message: string) { super(message); this.name = "TeamReadProtocolError"; }
}

export function teamReadId(value: unknown): string {
  const id = typeof value === "number" && Number.isSafeInteger(value)
    ? String(value) : typeof value === "string" ? value : "";
  if (!/^[1-9][0-9]{0,18}$/.test(id) || BigInt(id) > 9223372036854775807n) {
    throw new TeamReadProtocolError("team ID must be an exact positive int64");
  }
  return id;
}

export function assertTeamReadNegotiated(enabled: boolean, capabilities: readonly string[]): void {
  if (!enabled) throw new TeamReadProtocolError("team read discovery is disabled");
  if (!capabilities.includes(TEAM_READ_PROTOCOL)) {
    throw new TeamReadProtocolError("team read protocol was not negotiated");
  }
}

export function encodeTeamReadRequest(resource: TeamReadResource, teamId?: unknown): Uint8Array {
  if (!["capabilities", "instances", "instance"].includes(resource)) {
    throw new TeamReadProtocolError("unknown team read resource");
  }
  const id = resource === "instance" ? teamReadId(teamId) : "0";
  if (resource !== "instance" && teamId !== undefined && teamId !== 0 && teamId !== "0") {
    throw new TeamReadProtocolError("list and capability requests cannot select a team");
  }
  return readRequest.encode(readRequest.fromObject({ protocolVersion: 1, resource, teamId: id })).finish();
}

export function encodeTeamReadCancel(targetRequestId: string): Uint8Array {
  assertRequestId(targetRequestId);
  return cancelRequest.encode({ targetRequestId }).finish();
}

export interface TeamReadFrame {
  readonly requestId: string;
  readonly method: number;
  readonly eventType: string;
  readonly upstreamStatus: number;
  readonly data: Uint8Array;
  readonly final: boolean;
}

export interface TeamReadResponse {
  readonly status: number;
  readonly body: string;
}

/** One collector per pending request; the existing transport owns frame sequencing. */
export class TeamReadResponseCollector {
  private chunks: Buffer[] = [];
  private bytes = 0;
  private status: number | undefined;
  private closed = false;

  constructor(readonly requestId: string, readonly method: TeamReadMethod = TEAM_READ_METHOD) {
    assertRequestId(requestId);
    if (method !== TEAM_READ_METHOD && method !== TEAM_READ_CANCEL_METHOD) {
      throw new TeamReadProtocolError("invalid team read method");
    }
  }

  accept(frame: TeamReadFrame): TeamReadResponse | null {
    // An unrelated response must not settle or poison this pending request.
    if (frame.requestId !== this.requestId || frame.method !== this.method) return null;
    if (this.closed) throw new TeamReadProtocolError("team read response already ended");
    if (frame.eventType !== "json" || !(frame.data instanceof Uint8Array) || typeof frame.final !== "boolean" || !Number.isInteger(frame.upstreamStatus)
      || frame.upstreamStatus < 100 || frame.upstreamStatus > 599
      || (this.status !== undefined && this.status !== frame.upstreamStatus)) {
      this.abort();
      throw new TeamReadProtocolError("invalid or inconsistent team read response metadata");
    }
    this.status = frame.upstreamStatus;
    this.bytes += frame.data.byteLength;
    if (this.bytes > TEAM_READ_MAX_BODY_BYTES) {
      this.abort();
      throw new TeamReadProtocolError("team read response exceeds 1 MiB");
    }
    if (frame.data.byteLength > 0) this.chunks.push(Buffer.from(frame.data));
    if (!frame.final) return null;
    const data = Buffer.concat(this.chunks, this.bytes);
    this.abort();
    try {
      return Object.freeze({ status: frame.upstreamStatus, body: new TextDecoder("utf-8", { fatal: true }).decode(data) });
    } catch {
      throw new TeamReadProtocolError("team read response is not valid UTF-8");
    }
  }

  /** Disconnect/timeout/cancel discards the partial result; it is never an empty list. */
  abort(): void { this.closed = true; this.chunks = []; this.bytes = 0; }
}

function assertRequestId(value: string): void {
  if (typeof value !== "string" || Buffer.byteLength(value, "utf8") < 8
    || Buffer.byteLength(value, "utf8") > 128 || /[\u0000-\u001f\u007f]/.test(value)) {
    throw new TeamReadProtocolError("invalid team read request ID");
  }
}
