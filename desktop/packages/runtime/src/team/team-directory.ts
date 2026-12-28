import { createHash } from "node:crypto";
import { TEAM_READ_MAX_BODY_BYTES, TEAM_READ_PROTOCOL, TeamReadProtocolError, teamReadId, type TeamReadResponse } from "./team-read-protocol";

export interface TeamReadCapabilities {
  readonly protocol: typeof TEAM_READ_PROTOCOL;
  readonly readEnabled: true;
  readonly executionEnabled: boolean;
}
export interface TeamDirectoryRole {
  readonly id: string;
  readonly roleKey: string;
  readonly name: string;
  readonly description: string;
  readonly defaultModel: string;
  readonly defaultReasoningEffort: string;
  readonly baseRole: boolean;
  readonly modelChangeable: boolean;
  readonly sortOrder: number;
}
export interface TeamInstanceRole extends TeamDirectoryRole {
  readonly modelOverride?: string;
  readonly effectiveModel: string;
}
export interface TeamDirectoryInstance {
  readonly id: string;
  readonly templateId: string;
  readonly templateKey: string;
  readonly name: string;
  readonly description: string;
  readonly roles: readonly TeamInstanceRole[];
}
export interface TeamDirectoryTemplate {
  readonly id: string;
  readonly templateKey: string;
  readonly name: string;
  readonly description: string;
  readonly enabled: boolean;
  readonly roles: readonly TeamDirectoryRole[];
}
export interface TeamDirectorySnapshot {
  readonly instances: readonly TeamDirectoryInstance[];
  readonly templates: readonly TeamDirectoryTemplate[];
}

/** Carries upstream HTTP/business errors without converting them into model errors. */
export class TeamReadUpstreamError extends Error {
  readonly code: string | undefined;
  readonly requestId: string | undefined;
  readonly retryable: boolean | undefined;
  constructor(readonly status: number, readonly body: string, payload: unknown) {
    const record = optionalRecord(payload);
    const error = optionalRecord(record?.error);
    super(optionalText(error?.message) ?? optionalText(record?.message) ?? `Team discovery returned HTTP ${status}`);
    this.name = "TeamReadUpstreamError";
    this.code = optionalText(error?.code);
    this.requestId = optionalText(error?.request_id);
    this.retryable = typeof error?.retryable === "boolean" ? error.retryable : undefined;
  }
}

export function parseTeamReadCapabilities(response: TeamReadResponse): TeamReadCapabilities {
  const data = successfulData(response);
  if (data.protocol !== TEAM_READ_PROTOCOL || data.read_enabled !== true || typeof data.execution_enabled !== "boolean") {
    throw new TeamReadProtocolError("unsupported team read capability response");
  }
  return Object.freeze({ protocol: TEAM_READ_PROTOCOL, readEnabled: true, executionEnabled: data.execution_enabled });
}

export function parseTeamDirectory(response: TeamReadResponse): TeamDirectorySnapshot {
  const data = successfulData(response);
  const instances = array(data.instances).map(parseInstance);
  const templates = array(data.templates).map(parseTemplate);
  unique(instances, (row) => row.id);
  unique(templates, (row) => row.id);
  unique(templates, (row) => row.templateKey);
  return Object.freeze({ instances: Object.freeze(instances), templates: Object.freeze(templates) });
}

export function parseTeamInstance(response: TeamReadResponse, expectedTeamId: unknown): TeamDirectoryInstance {
  const expected = teamReadId(expectedTeamId);
  const instance = parseInstance(successfulData(response));
  if (instance.id !== expected) throw new TeamReadProtocolError("team instance response identity mismatch");
  return instance;
}

function parseInstance(value: unknown): TeamDirectoryInstance {
  const data = record(value);
  const roles = array(data.roles).map((value): TeamInstanceRole => {
    const role = record(value);
    return Object.freeze({ ...parseRole(role),
      ...(role.model_override === undefined ? {} : { modelOverride: text(role.model_override, true) }),
      effectiveModel: text(role.effective_model),
    });
  });
  uniqueRoles(roles);
  return Object.freeze({ id: teamReadId(data.id), templateId: teamReadId(data.template_id),
    templateKey: text(data.template_key), name: text(data.name), description: text(data.description, true),
    roles: Object.freeze(roles) });
}

function parseTemplate(value: unknown): TeamDirectoryTemplate {
  const data = record(value);
  const roles = array(data.roles).map(parseRole);
  uniqueRoles(roles);
  return Object.freeze({ id: teamReadId(data.id), templateKey: text(data.template_key),
    name: text(data.name), description: text(data.description, true), enabled: boolean(data.enabled),
    roles: Object.freeze(roles) });
}

function parseRole(value: unknown): TeamDirectoryRole {
  const role = record(value);
  if (!Number.isSafeInteger(role.sort_order)) throw new TeamReadProtocolError("invalid role sort order");
  return Object.freeze({ id: teamReadId(role.id), roleKey: text(role.role_key), name: text(role.name),
    description: text(role.description, true), defaultModel: text(role.default_model),
    defaultReasoningEffort: text(role.default_reasoning_effort, true), baseRole: boolean(role.base_role),
    modelChangeable: boolean(role.model_changeable), sortOrder: role.sort_order as number });
}

function successfulData(response: TeamReadResponse): Record<string, unknown> {
  if (!Number.isInteger(response.status) || response.status < 100 || response.status > 599
    || Buffer.byteLength(response.body, "utf8") > TEAM_READ_MAX_BODY_BYTES) {
    throw new TeamReadProtocolError("invalid team read HTTP response");
  }
  let payload: unknown;
  try { payload = JSON.parse(response.body); } catch {
    if (response.status < 200 || response.status >= 300) throw new TeamReadUpstreamError(response.status, response.body, null);
    throw new TeamReadProtocolError("team read response is not complete JSON");
  }
  if (response.status < 200 || response.status >= 300 || optionalRecord(payload)?.success !== true) {
    throw new TeamReadUpstreamError(response.status, response.body, payload);
  }
  return record(record(payload).data);
}

export interface TeamDirectoryScope {
  readonly serverBaseUrl: string;
  readonly sourceId: string;
  readonly ownerId: string;
  readonly authGeneration: string;
}

export function teamDirectoryScopeKey(scope: TeamDirectoryScope): string {
  const url = new URL(scope.serverBaseUrl);
  if (!["http:", "https:"].includes(url.protocol) || url.username || url.password || url.search || url.hash) {
    throw new TeamReadProtocolError("invalid team directory server scope");
  }
  const source = text(scope.sourceId);
  const owner = text(scope.ownerId);
  const generation = teamReadId(scope.authGeneration);
  return createHash("sha256").update(JSON.stringify([
    url.href.replace(/\/$/, ""), source, owner, generation,
  ])).digest("hex");
}

export interface TeamDirectoryRefreshTicket { readonly scopeKey: string; readonly epoch: number; readonly request: number; }

/** In-memory discovery cache only; no selection, credentials, or execution authority. */
export class TeamDirectoryStore {
  private scopeKey: string | undefined;
  private epoch = 0;
  private request = 0;
  private snapshot: TeamDirectorySnapshot | undefined;

  activate(scope: TeamDirectoryScope): void {
    const key = teamDirectoryScopeKey(scope);
    if (key === this.scopeKey) return;
    this.invalidate();
    this.scopeKey = key;
  }

  /** Call before logout/revocation, even when the next login has the same owner. */
  invalidate(): void { this.epoch++; this.scopeKey = undefined; this.snapshot = undefined; }

  beginRefresh(scope: TeamDirectoryScope): TeamDirectoryRefreshTicket {
    const key = teamDirectoryScopeKey(scope);
    if (key !== this.scopeKey) throw new TeamReadProtocolError("team directory account is not active");
    return Object.freeze({ scopeKey: key, epoch: this.epoch, request: ++this.request });
  }

  commit(ticket: TeamDirectoryRefreshTicket, snapshot: TeamDirectorySnapshot): boolean {
    if (ticket.scopeKey !== this.scopeKey || ticket.epoch !== this.epoch || ticket.request !== this.request) return false;
    this.snapshot = snapshot;
    this.request++;
    return true;
  }

  read(scope: TeamDirectoryScope): TeamDirectorySnapshot | undefined {
    return teamDirectoryScopeKey(scope) === this.scopeKey ? this.snapshot : undefined;
  }
}

function record(value: unknown): Record<string, unknown> {
  const result = optionalRecord(value);
  if (!result) throw new TeamReadProtocolError("expected team directory object");
  return result;
}
function optionalRecord(value: unknown): Record<string, unknown> | undefined {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : undefined;
}
function array(value: unknown): unknown[] {
  if (!Array.isArray(value)) throw new TeamReadProtocolError("expected team directory array");
  return value;
}
function optionalText(value: unknown): string | undefined { return typeof value === "string" && value.length > 0 ? value : undefined; }
function text(value: unknown, allowEmpty = false): string {
  if (typeof value !== "string" || (!allowEmpty && value.trim().length === 0) || /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(value)) {
    throw new TeamReadProtocolError("invalid team directory text");
  }
  return value;
}
function boolean(value: unknown): boolean {
  if (typeof value !== "boolean") throw new TeamReadProtocolError("invalid team directory boolean");
  return value;
}
function unique<T>(rows: readonly T[], key: (row: T) => string): void {
  if (new Set(rows.map(key)).size !== rows.length) throw new TeamReadProtocolError("duplicate team directory identity");
}
function uniqueRoles(roles: readonly TeamDirectoryRole[]): void { unique(roles, (row) => row.id); unique(roles, (row) => row.roleKey); }
