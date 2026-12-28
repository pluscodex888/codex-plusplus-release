import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { teamIdentifier } from "./team-context-protocol";
import type { TeamProjectEntryRequest, TeamProjectEntryResult } from "./team-project-entry-contract";

export interface TeamProjectChoice { projectId: string; teamId: string; name: string; teamName: string; available: boolean }
export interface TeamProjectPage { items: TeamProjectChoice[]; nextCursor: string }

export function parseTeamProjectPage(value: Record<string, unknown>): TeamProjectPage {
  if (!Array.isArray(value.items) || value.items.length > 20
    || value.next_cursor != null && (typeof value.next_cursor !== "string" || value.next_cursor.length > 2048)) throw Error("team_project_page_invalid");
  const ids = new Set<string>();
  const items = value.items.map((item): TeamProjectChoice => {
    if (!item || typeof item !== "object" || Array.isArray(item)) throw Error("team_project_page_invalid");
    const r = item as Record<string, unknown>;
    if (typeof r.project_id !== "string" || !/^[a-f0-9]{32}$/.test(r.project_id) || ids.has(r.project_id)
      || !Number.isSafeInteger(r.team_id) || Number(r.team_id) < 1
      || typeof r.project_name !== "string" || !r.project_name.trim() || r.project_name.length > 256
      || typeof r.team_name !== "string" || r.team_name.length > 256
      || /[\u0000-\u001f\u007f]/.test(r.project_name + r.team_name)
      || typeof r.board_available !== "boolean" || typeof r.team_enabled !== "boolean") throw Error("team_project_page_invalid");
    ids.add(r.project_id);
    return { projectId: r.project_id, teamId: String(r.team_id), name: r.project_name, teamName: r.team_name,
      available: r.board_available && r.team_enabled };
  });
  return { items, nextCursor: (value.next_cursor as string | null) ?? "" };
}

export interface TeamProjectEntryPorts {
  assertCurrent(): void;
  ownerScope(signal: AbortSignal): Promise<TeamOwnerScopeSnapshot>;
  assertScope(scope: TeamOwnerScopeSnapshot): void;
  readThread(threadId: string, signal: AbortSignal): Promise<{ id: string; sessionId: string; cwd: string; status: { type: string } }>;
  readWorkspace?(signal: AbortSignal): Promise<{ cwd: string }>;
  page(scope: TeamOwnerScopeSnapshot, cursor: string, signal: AbortSignal): Promise<Record<string, unknown>>;
  choose(page: TeamProjectPage, signal: AbortSignal): Promise<string | undefined>;
  confirm(project: TeamProjectChoice, cwd: string, signal: AbortSignal): Promise<boolean>;
  bind(input: { ownerScope: TeamOwnerScopeSnapshot; threadId?: string; cwd: string; project: TeamProjectChoice;
    signal: AbortSignal; assertCurrent(): void }): Promise<void>;
}

/** Only an explicit user action reaches this entry. Paths and account identity
 * come from trusted native ports, never from renderer arguments. */
export async function selectVisibleTeamProject(p: TeamProjectEntryPorts, value: unknown, signal: AbortSignal): Promise<TeamProjectEntryResult> {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw Error("team_project_request_invalid");
  const request = value as Record<string, unknown>;
  const workspaceMode = request.mode === "selected-project" && Object.keys(request).length === 1;
  const threadId = typeof request.threadId === "string" && Object.keys(request).length === 1 ? request.threadId : "";
  if (!workspaceMode && !threadId) throw Error("team_project_request_invalid");
  if (threadId) teamIdentifier(threadId);
  const view = () => { signal.throwIfAborted(); p.assertCurrent(); }; view();
  const ownerScope = await p.ownerScope(signal);
  const check = () => { view(); p.assertScope(ownerScope); }; check();
  const read = async () => {
    check(); const thread = await p.readThread(threadId, signal); check();
    if (thread?.id !== threadId || thread.sessionId !== threadId || typeof thread.cwd !== "string" || !thread.cwd) throw Error("team_project_thread_unavailable");
    if (thread.status?.type !== "idle") throw Error("team_project_thread_busy");
    return thread.cwd;
  };
  const cwd = workspaceMode
    ? (p.readWorkspace ? (await p.readWorkspace(signal)).cwd : (() => { throw Error("team_project_workspace_unavailable"); })())
    : await read();
  if (typeof cwd !== "string" || !cwd) throw Error("team_project_workspace_unavailable");
  const cursors = new Set<string>(); let cursor = "";
  for (let pages = 0; pages < 100; pages++) {
    if (cursors.has(cursor)) throw Error("team_project_page_repeated"); cursors.add(cursor);
    const page = parseTeamProjectPage(await p.page(ownerScope, cursor, signal)); check();
    if (!page.items.length && !page.nextCursor) return { state: "unavailable", message: "当前账号没有已登记的团队项目，请先在网页 AI 团队中创建项目并绑定 Git 仓库。" };
    const choice = await p.choose(page, signal); check();
    if (!choice) return { state: "canceled" };
    if (choice === "next" && page.nextCursor) { cursor = page.nextCursor; continue; }
    const project = page.items.find(item => item.projectId === choice && item.available);
    if (!project) throw Error("team_project_choice_invalid");
    const confirmed = await p.confirm(project, cwd, signal); check();
    if (!confirmed) return { state: "canceled" };
    if (!workspaceMode && await read() !== cwd) throw Error("team_project_workspace_changed");
    await p.bind({ ownerScope, ...(threadId ? { threadId } : {}), cwd, project, signal, assertCurrent: check }); check();
    return { state: "bound", name: project.name };
  }
  throw Error("team_project_page_limit");
}
