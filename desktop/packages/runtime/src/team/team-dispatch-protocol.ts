import { parse } from "protobufjs";
import type { TeamControlResponse } from "./team-control-protocol";

export const TEAM_DISPATCH_PROTOCOL = "team-dispatch/v1";
export const TEAM_DISPATCH_METHOD = 84;
export const TEAM_DISPATCH_CANCEL_METHOD = 85;
export const TEAM_DISPATCH_PAYLOAD_LIMIT = 1024;
/** Decimal strings preserve every int64 bit across JS, protobuf and journals. */
export interface TeamDispatchRequest {
  action: "watch" | "status" | "ack";
  runId: string;
  dispatchId?: string;
  taskId?: string;
  sessionId: string;
  workspaceEpoch: string;
  runVersion: string;
  workerEpoch: string;
  taskRevision?: string;
  afterEventId?: string;
  limit?: number;
  ackId?: string;
  observedEventId?: string;
}
export interface TeamDispatchTransport {
  teamContextCapabilities(): Promise<readonly string[]>;
  teamDispatch(request: TeamDispatchRequest, signal?: AbortSignal): Promise<TeamControlResponse>;
}
const uuid = /^[a-f0-9]{32}$/;
const identity = /^[A-Za-z0-9_.:-]{1,128}$/;
const matches = (rule: RegExp, value: unknown): boolean => typeof value === "string" && rule.test(value);
const requestType = parse(`syntax="proto3";
message TeamDispatchControlRequest {
  uint32 protocol_version=1; string action=2; string run_id=3; string dispatch_id=4;
  string task_id=5; string session_id=6; string workspace_epoch=7; int64 run_version=8;
  int64 worker_epoch=9; int64 task_revision=10; int64 after_event_id=11; uint32 limit=12;
  string ack_id=13; int64 observed_event_id=14;
}`).root.lookupType("TeamDispatchControlRequest");

function int64(value: unknown, positive = false): boolean {
  return typeof value === "string" && /^(0|[1-9][0-9]{0,18})$/.test(value)
    && BigInt(value) <= 9223372036854775807n && (!positive || value !== "0");
}
export function encodeTeamDispatch(request: TeamDispatchRequest): Uint8Array {
  if (!matches(uuid, request.runId) || !matches(identity, request.sessionId) || !matches(identity, request.workspaceEpoch)
    || !int64(request.runVersion) || !int64(request.workerEpoch)) throw new Error("team_dispatch_identity_invalid");
  if (request.action === "watch") {
    if (request.dispatchId || request.taskId || request.ackId || (request.taskRevision ?? "0") !== "0"
      || (request.observedEventId ?? "0") !== "0" || !int64(request.afterEventId ?? "0")
      || !Number.isInteger(request.limit ?? 0) || (request.limit ?? 0) < 0 || (request.limit ?? 0) > 100) throw new Error("team_dispatch_selectors_invalid");
  } else if (request.action === "status" || request.action === "ack") {
    if (!matches(uuid, request.dispatchId) || !matches(uuid, request.taskId) || !int64(request.taskRevision, true)
      || (request.afterEventId ?? "0") !== "0" || (request.limit ?? 0) !== 0) throw new Error("team_dispatch_selectors_invalid");
    if (request.action === "status" ? Boolean(request.ackId) || (request.observedEventId ?? "0") !== "0"
      : !matches(identity, request.ackId) || !int64(request.observedEventId, true)) throw new Error("team_dispatch_ack_invalid");
  } else throw new Error("team_dispatch_action_invalid");
  const payload = requestType.encode(requestType.fromObject({ ...request, protocolVersion: 1 })).finish();
  if (payload.byteLength > TEAM_DISPATCH_PAYLOAD_LIMIT) throw new Error("team_dispatch_payload_too_large");
  return payload;
}
