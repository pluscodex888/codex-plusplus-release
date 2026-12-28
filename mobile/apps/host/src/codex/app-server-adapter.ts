import { EventEmitter } from 'events';
import { spawn, type ChildProcess } from 'child_process';
import { StringDecoder } from 'string_decoder';
import os from 'os';
import { HOST_VERSION } from '../version.js';
import { ASSET_MAX_FILE_BYTES } from '../assets/limits.js';
import type {
  AskUserQuestionReq,
  CodexModelCatalog,
  CodexReasoningEffort,
  CodexRuntimeAdapter,
  CodexTurnAttachment,
  ThreadInfo,
  ThreadMessage,
  ToolConfirmReq,
  TurnCompleted,
  TurnDelta,
} from './runtime-adapter.js';

export type {
  AskUserQuestionReq,
  CodexModelCatalog,
  CodexReasoningEffort,
  CodexTurnAttachment,
  ThreadInfo,
  ThreadMessage,
  ToolConfirmReq,
  TurnCompleted,
  TurnDelta,
} from './runtime-adapter.js';

export interface CodexAdapterOptions {
  command?: string;
  args?: string[];
  cwd?: string;
  approvalPolicy?: 'untrusted' | 'on-request' | 'never';
  sandbox?: 'read-only' | 'workspace-write' | 'danger-full-access';
  useMock?: boolean;
  /** Optional provider partition supplied by a multi-provider desktop bridge. */
  providerId?: string;
}

export class CodexAppServerAdapter extends EventEmitter implements CodexRuntimeAdapter {
  private proc: ChildProcess | null = null;
  private opts: CodexAdapterOptions;
  private reqId = 0;
  private pending = new Map<string | number, { resolve: any; reject: any; timeout: any }>();
  private serverRequests = new Map<string | number, { method: string; params: any }>();
  private activeTurns = new Map<string, string>();
  private buffer = '';
  private stdoutDecoder = new StringDecoder('utf8');
  private stderrDecoder = new StringDecoder('utf8');
  private _ready = false;
  private defaultModel: string | null = null;
  private defaultReasoningEffort: CodexReasoningEffort | undefined;
  private useMock: boolean;
  private mockThreads = new Map<string, ThreadInfo>();
  private mockTimers = new Map<string, NodeJS.Timeout>();
  private mockAskId = 0;

  constructor(opts: CodexAdapterOptions = {}) {
    super();
    this.opts = opts;
    this.useMock = opts.useMock ?? false;
  }

  get isReady(): boolean { return this._ready; }

  async start(): Promise<void> {
    if (this.useMock) {
      this._ready = true;
      this.emit('ready');
      return;
    }
    if (this.proc) throw new Error('already started');
    const cmd = this.opts.command || 'codex';
    const args = ['app-server', '--stdio'];
    if (this.opts.args) args.push(...this.opts.args);
    const cwd = this.expandHome(this.opts.cwd);
    this.buffer = '';
    this.stdoutDecoder = new StringDecoder('utf8');
    this.stderrDecoder = new StringDecoder('utf8');
    this.proc = spawn(cmd, args, {
      cwd, stdio: ['pipe', 'pipe', 'pipe'], env: { ...process.env },
    });
    this.proc.stdout?.on('data', (d: Buffer) => this.onStdout(this.stdoutDecoder.write(d)));
    this.proc.stderr?.on('data', (d: Buffer) => {
      console.debug('[codex stderr]', this.stderrDecoder.write(d).trim());
    });
    this.proc.on('error', (e) => this.emit('error', e));
    this.proc.on('exit', (code, signal) => {
      const remaining = this.stdoutDecoder.end();
      if (remaining) this.onStdout(remaining + '\n');
      const stderrRemaining = this.stderrDecoder.end().trim();
      if (stderrRemaining) console.debug('[codex stderr]', stderrRemaining);
      this._ready = false;
      this.emit('exit', code, signal);
      for (const [, p] of this.pending) { clearTimeout(p.timeout); p.reject(new Error('exit: ' + code)); }
      this.pending.clear();
    });
    await this.sendReq('initialize', {
      clientInfo: {
        name: 'codex-mobile-host',
        title: 'Codex Mobile Host',
        version: HOST_VERSION,
      },
      capabilities: {
        experimentalApi: true,
        requestAttestation: false,
      },
    });
    this.sendNotification('initialized');
    this._ready = true;
    this.emit('ready');
  }

  stop(): void {
    if (this.proc) { try { this.proc.kill('SIGTERM'); } catch {} this.proc = null; }
    this._ready = false;
    for (const [, t] of this.mockTimers) clearTimeout(t);
    this.mockTimers.clear();
    this.serverRequests.clear();
    this.activeTurns.clear();
  }

  private expandHome(value?: string): string | undefined {
    if (!value) return value;
    if (value === '~') return os.homedir();
    if (value.startsWith('~/') || value.startsWith('~\\')) {
      return os.homedir() + value.slice(1);
    }
    return value;
  }

  private sendReq(method: string, params: any = {}, timeout = 30000): Promise<any> {
    if (this.useMock) return this.mockReq(method, params);
    const id = ++this.reqId;
    const req = { jsonrpc: '2.0', id, method, params };
    return new Promise((resolve, reject) => {
      const t = setTimeout(() => { this.pending.delete(id); reject(new Error('timeout: ' + method)); }, timeout);
      this.pending.set(id, { resolve, reject, timeout: t });
      try { this.proc?.stdin?.write(JSON.stringify(req) + '\n'); }
      catch (e) { clearTimeout(t); this.pending.delete(id); reject(e); }
    });
  }

  private sendNotification(method: string, params?: any): void {
    if (this.useMock) return;
    const notification = params === undefined ? { method } : { method, params };
    this.proc?.stdin?.write(JSON.stringify(notification) + '\n');
  }

  private sendResp(id: string | number, result: any, isError = false): void {
    if (this.useMock) return;
    const r = isError
      ? { jsonrpc: '2.0', id, error: result }
      : { jsonrpc: '2.0', id, result };
    this.proc?.stdin?.write(JSON.stringify(r) + '\n');
  }

  private onStdout(data: string): void {
    this.buffer += data;
    let idx: number;
    while ((idx = this.buffer.indexOf('\n')) !== -1) {
      const line = this.buffer.slice(0, idx).trim();
      this.buffer = this.buffer.slice(idx + 1);
      if (!line) continue;
      try { this.onMsg(JSON.parse(line)); } catch {}
    }
  }

  private onMsg(msg: any): void {
    if (msg.id !== undefined && (msg.result !== undefined || msg.error !== undefined)) {
      const p = this.pending.get(msg.id);
      if (p) {
        clearTimeout(p.timeout); this.pending.delete(msg.id);
        if (msg.error) p.reject(new Error(msg.error.message || 'failed'));
        else p.resolve(msg.result);
      }
      return;
    }
    const method = msg.method;
    const params = msg.params || {};
    if (!method) return;

    if (msg.id !== undefined) {
      this.onServerRequest(msg.id, method, params);
    } else if (method === 'thread/started') {
      const rawThread = params.thread ?? params;
      this.emit('thread:started', this.toThreadInfo(rawThread));
    } else if (method === 'turn/started') {
      const turnId = String(params.turn?.id || params.turnId || '');
      const threadId = String(params.threadId || '');
      if (turnId && threadId) this.activeTurns.set(threadId, turnId);
      this.emit('turn:started', { threadId, turnId, providerId: this.providerIdFor(params), turn: params.turn });
    } else if (method === 'item/agentMessage/delta') {
      this.emit('turn:delta', {
        turnId: String(params.turnId || ''),
        threadId: String(params.threadId || ''),
        providerId: this.providerIdFor(params),
        delta: String(params.delta || ''),
        role: 'assistant',
        sequence: 0,
        itemId: params.itemId,
      } satisfies TurnDelta & { itemId?: string });
    } else if (method === 'turn/completed') {
      const turn = params.turn || {};
      const threadId = String(params.threadId || '');
      const turnId = String(turn.id || params.turnId || '');
      const finalMessage = this.extractFinalAgentMessage(turn.items);
      this.activeTurns.delete(threadId);
      this.emit('turn:completed', {
        turnId,
        threadId,
        providerId: this.providerIdFor(params),
        finalMessage,
        durationMs: Number(turn.durationMs || 0),
        status: turn.status === 'interrupted'
          ? 'interrupted'
          : turn.status === 'failed' ? 'error' : 'success',
        error: turn.error,
      } satisfies TurnCompleted & { error?: any });
    } else if (method === 'item/started' || method === 'item/completed') {
      this.emit('activity', { method, ...params });
    }
  }

  private onServerRequest(id: string | number, method: string, params: any): void {
    this.serverRequests.set(id, { method, params });
    if (method === 'item/tool/requestUserInput') {
      const questions = Array.isArray(params.questions) ? params.questions : [];
      const first = questions[0] || {};
      this.emit('ask:question', {
        id,
        method,
        threadId: params.threadId,
        turnId: params.turnId,
        itemId: params.itemId,
        question: first.question || 'Codex 需要你的回答',
        questions: questions.map((question: any, index: number) => ({
          id: String(question.id || `question-${index + 1}`),
          header: question.header ? String(question.header) : undefined,
          question: String(question.question || question.header || '请输入回答'),
          multiSelect: Boolean(question.multiSelect),
          options: Array.isArray(question.options)
            ? question.options.map((option: any) => ({
                label: String(option.label || option.description || ''),
                value: String(option.label || option.description || ''),
                description: option.description ? String(option.description) : undefined,
              }))
            : undefined,
        })),
        options: Array.isArray(first.options)
          ? first.options.map((option: any) => ({
              label: String(option.label || option.description || ''),
              value: String(option.label || option.description || ''),
            }))
          : undefined,
      });
      return;
    }

    const isApproval = [
      'item/commandExecution/requestApproval',
      'item/fileChange/requestApproval',
      'item/permissions/requestApproval',
      'execCommandApproval',
      'applyPatchApproval',
    ].includes(method);
    if (isApproval) {
      const command = params.command;
      const description = params.reason
        || (Array.isArray(command) ? command.join(' ') : command)
        || params.cwd
        || 'Codex 请求授权';
      this.emit('tool:confirm', {
        id,
        method,
        threadId: params.threadId || params.conversationId,
        turnId: params.turnId,
        itemId: params.itemId || params.callId,
        tool: method.includes('fileChange') || method === 'applyPatchApproval'
          ? 'file_change'
          : method.includes('permissions') ? 'permissions' : 'command',
        description: String(description),
        dangerous: true,
      });
    }
  }

  private extractFinalAgentMessage(items: any): string | undefined {
    if (!Array.isArray(items)) return undefined;
    for (let i = items.length - 1; i >= 0; i--) {
      if (items[i]?.type === 'agentMessage') return String(items[i].text || '');
    }
    return undefined;
  }

  private providerIdFor(value: any): string | undefined {
    const candidate = value?.providerId ?? value?.modelProvider ?? value?.model_provider ?? value?.thread?.providerId;
    if (typeof candidate === 'string' && candidate.trim()) return candidate.trim();
    const configured = this.opts.providerId?.trim();
    return configured || undefined;
  }

  private timestampMs(value: any): number {
    const n = Number(value || 0);
    if (!Number.isFinite(n) || n <= 0) return Date.now();
    return n < 1_000_000_000_000 ? n * 1000 : n;
  }

  private toThreadInfo(thread: any, archived = false): ThreadInfo {
    const statusType = typeof thread?.status === 'string' ? thread.status : thread?.status?.type;
    let status: ThreadInfo['status'] = 'idle';
    if (statusType === 'active' || statusType === 'running') status = 'running';
    else if (statusType === 'systemError' || statusType === 'error' || statusType === 'failed') status = 'error';
    else if (statusType === 'completed') status = 'completed';
    else if (statusType === 'interrupted') status = 'interrupted';
    return {
      id: String(thread?.id || thread?.threadId || ''),
      ...(typeof thread?.sessionSourceId === 'string' && thread.sessionSourceId.trim()
        ? { sessionSourceId: thread.sessionSourceId.trim() }
        : {}),
      ...(typeof thread?.providerId === 'string' && thread.providerId.trim()
        ? { providerId: thread.providerId.trim() }
        : typeof thread?.modelProvider === 'string' && thread.modelProvider.trim()
          ? { providerId: thread.modelProvider.trim() }
          : typeof thread?.model_provider === 'string' && thread.model_provider.trim()
            ? { providerId: thread.model_provider.trim() }
            : this.opts.providerId?.trim() ? { providerId: this.opts.providerId.trim() } : {}),
      title: thread?.name || thread?.title || thread?.preview || '新任务',
      preview: thread?.preview,
      projectName: typeof thread?.projectName === 'string' && thread.projectName.trim()
        ? thread.projectName.trim()
        : null,
      createdAt: this.timestampMs(thread?.createdAt),
      updatedAt: this.timestampMs(thread?.updatedAt || thread?.recencyAt || thread?.createdAt),
      status,
      archived,
    };
  }

  private messagesFromThread(thread: any): ThreadMessage[] {
    const messages: ThreadMessage[] = [];
    if (!Array.isArray(thread?.turns)) return messages;
    for (const turn of thread.turns) {
      const turnId = String(turn?.id || '');
      const createdAt = this.timestampMs(turn?.startedAt || thread?.createdAt);
      for (const item of Array.isArray(turn?.items) ? turn.items : []) {
        if (item?.type === 'userMessage') {
          const content = (Array.isArray(item.content) ? item.content : [])
            .filter((part: any) => part?.type === 'text')
            .map((part: any) => String(part.text || ''))
            .join('\n');
          if (content) messages.push({
            id: String(item.id), threadId: String(thread.id), turnId,
            role: 'user', content, createdAt,
          });
        } else if (item?.type === 'agentMessage') {
          messages.push({
            id: String(item.id), threadId: String(thread.id), turnId,
            role: 'assistant', content: String(item.text || ''), createdAt,
          });
        }
      }
    }
    return messages;
  }

  // ========== Mock ==========
  private mockReq(method: string, params: any): Promise<any> {
    switch (method) {
      case 'initialize': return Promise.resolve({ ok: true });
      case 'thread/start': {
        const id = 'thread-' + crypto.randomUUID();
        const t: ThreadInfo = {
          id, title: params.task?.slice(0, 30) || 'new task',
          createdAt: Date.now(), updatedAt: Date.now(), status: 'idle',
        };
        this.mockThreads.set(id, t);
        setTimeout(() => this.emit('thread:started', t), 10);
        return Promise.resolve(t);
      }
      case 'turn/start': {
        const turnId = 'turn-' + crypto.randomUUID();
        const th = this.mockThreads.get(params.threadId);
        if (th) { th.status = 'running'; th.updatedAt = Date.now(); }
        const fullResp = 'mock reply to: ' + (params.message || '');
        const chunkDelayMs = String(params.message || '').includes('mock_slow') ? 500 : 30;
        let i = 0, seq = 0;
        const tick = () => {
          if (i >= fullResp.length) {
            this.emit('turn:completed', {
              turnId, threadId: params.threadId,
              finalMessage: fullResp, durationMs: 1000, status: 'success',
            });
            if (th) { th.status = 'completed'; th.updatedAt = Date.now(); }
            this.mockTimers.delete(turnId);
            return;
          }
          const chunk = fullResp.slice(i, i + 5); i += 5;
          this.emit('turn:delta', {
            turnId, threadId: params.threadId,
            delta: chunk, role: 'assistant', sequence: ++seq,
          });
          this.mockTimers.set(turnId, setTimeout(tick, chunkDelayMs));
        };
        setTimeout(tick, 50);
        // Simulate ask:question after some chunks
        setTimeout(() => {
          const askId = ++this.mockAskId;
          this.emit('ask:question', {
            id: askId, threadId: params.threadId, turnId,
            question: 'Mock: Continue?', options: [
  { label: 'Yes', value: 'yes' }, { label: 'No', value: 'no' }
],
          });
        }, 200);
        return Promise.resolve({ turnId });
      }
      case 'turn/interrupt': {
        const turnId = String(params.turnId || '');
        const threadId = String(params.threadId || '');
        const timer = turnId ? this.mockTimers.get(turnId) : undefined;
        if (timer) clearTimeout(timer);
        if (turnId) this.mockTimers.delete(turnId);
        const thread = this.mockThreads.get(threadId);
        if (thread) {
          thread.status = 'interrupted';
          thread.updatedAt = Date.now();
        }
        if (turnId && threadId) {
          this.emit('turn:completed', {
            turnId,
            threadId,
            durationMs: 0,
            status: 'interrupted',
          });
        }
        return Promise.resolve({ ok: true });
      }
      case 'turn/steer': return Promise.resolve({ ok: true });
      case 'thread/list':
        return Promise.resolve(
          Array.from(this.mockThreads.values()).sort((a, b) => b.updatedAt - a.updatedAt)
        );
      case 'thread/get':
        return Promise.resolve(this.mockThreads.get(params.threadId) || null);
      case 'thread/name/set': {
        const thread = this.mockThreads.get(String(params.threadId || ''));
        if (!thread) return Promise.reject(new Error('任务不存在'));
        const title = String(params.name || '').trim();
        if (!title) return Promise.reject(new Error('任务标题不能为空'));
        thread.title = title;
        thread.updatedAt = Date.now();
        return Promise.resolve({ ok: true });
      }
      case 'thread/archive': return Promise.resolve({ ok: true });
      case 'model/list': return Promise.resolve({
        data: [
          { id: 'gpt-6-astra', model: 'gpt-6-astra', isDefault: true },
          { id: 'gpt-5.6-sol', model: 'gpt-5.6-sol', isDefault: false },
        ],
      });
      case 'attachment/prepare': {
        if (params.size > ASSET_MAX_FILE_BYTES) return Promise.reject(new Error('file too large (max 60MB)'));
        return Promise.resolve({ uploadId: 'upl-' + Date.now(), chunkSize: 1024 * 1024, maxSize: ASSET_MAX_FILE_BYTES });
      }
      default: return Promise.reject(new Error('unknown method: ' + method));
    }
  }

  // ========== Public API (slash methods, no leading slash) ==========
  async threadStart(opts: { task?: string; instructions?: string; providerId?: string } = {}): Promise<ThreadInfo> {
    if (this.useMock) return this.sendReq('thread/start', opts);
    const result = await this.sendReq('thread/start', {
      cwd: this.expandHome(this.opts.cwd) || process.cwd(),
      approvalPolicy: this.opts.approvalPolicy || 'on-request',
      approvalsReviewer: 'user',
      sandbox: this.opts.sandbox || 'workspace-write',
      ...(opts.instructions ? { baseInstructions: opts.instructions } : {}),
    });
    const thread = this.toThreadInfo(result.thread);
    if (!thread.providerId && opts.providerId?.trim()) thread.providerId = opts.providerId.trim();
    if (opts.task && thread.id) {
      await this.sendReq('thread/name/set', { threadId: thread.id, name: opts.task });
      thread.title = opts.task;
    }
    return thread;
  }
  async turnStart(
    threadId: string,
    message: string,
    attachments: CodexTurnAttachment[] = [],
    collaborationMode: 'default' | 'plan' = 'default',
    _providerId?: string,
    developerInstructions?: string,
  ): Promise<{ turnId: string }> {
    if (this.useMock) return this.sendReq('turn/start', {
      threadId,
      message,
      attachments,
      collaborationMode,
      ...(developerInstructions ? { developerInstructions } : {}),
    });
    const input: any[] = [];
    if (message.trim()) {
      input.push({ type: 'text', text: message, text_elements: [] });
    }
    for (const attachment of attachments) {
      if (attachment.contentType.toLowerCase().startsWith('image/')) {
        input.push({ type: 'localImage', path: attachment.path });
      } else {
        input.push({ type: 'mention', name: attachment.filename, path: attachment.path });
      }
    }
    if (input.length === 0) throw new Error('消息或附件不能为空');
    const params: any = {
      threadId,
      input,
      approvalPolicy: this.opts.approvalPolicy || 'on-request',
      approvalsReviewer: 'user',
      sandboxPolicy: this.turnSandboxPolicy(),
    };
    const selectedModel = this.defaultModel
      ?? ((collaborationMode === 'plan' || developerInstructions)
        ? await this.resolveDefaultModel()
        : null);
    if (selectedModel) params.model = selectedModel;
    if (collaborationMode === 'plan' || developerInstructions) {
      params.collaborationMode = {
        mode: collaborationMode,
        settings: {
          model: selectedModel,
          reasoning_effort: this.defaultReasoningEffort ?? 'medium',
          developer_instructions: developerInstructions ?? null,
        },
      };
    }
    const result = await this.sendReq('turn/start', params);
    const turnId = String(result.turn?.id || result.turnId || '');
    if (turnId) this.activeTurns.set(threadId, turnId);
    return { turnId };
  }

  private async resolveDefaultModel(): Promise<string> {
    if (this.defaultModel) return this.defaultModel;
    const result = await this.sendReq('model/list', { limit: 100, includeHidden: false });
    const models = Array.isArray(result?.data) ? result.data : [];
    const selected = models.find((model: any) => model?.isDefault) || models[0];
    const model = String(selected?.model || selected?.id || '').trim();
    if (!model) throw new Error('Codex 未返回可用于计划模式的模型');
    this.defaultModel = model;
    return model;
  }

  async modelList(): Promise<CodexModelCatalog> {
    const result = await this.sendReq('model/list', {
      limit: 100,
      includeHidden: false,
    });
    const entries = Array.isArray(result?.data) ? result.data : [];
    const models: string[] = [];
    for (const entry of entries) {
      const model = String(entry?.model || entry?.id || '').trim();
      if (model && !models.includes(model)) models.push(model);
    }
    const preferred = entries.find((entry: any) => entry?.isDefault === true);
    const defaultModel = String(preferred?.model || preferred?.id || models[0] || '').trim() || null;
    return { models, defaultModel };
  }

  async setDefaultModel(model: string, reasoningEffort?: CodexReasoningEffort): Promise<void> {
    const normalized = String(model || '').trim();
    if (!normalized) throw new Error('MODEL_INVALID');
    const catalog = await this.modelList();
    if (!catalog.models.includes(normalized)) throw new Error('MODEL_UNAVAILABLE');
    this.defaultModel = normalized;
    this.defaultReasoningEffort = reasoningEffort;
  }

  private turnSandboxPolicy(): Record<string, unknown> {
    const sandbox = this.opts.sandbox || 'workspace-write';
    if (sandbox === 'danger-full-access') return { type: 'dangerFullAccess' };
    if (sandbox === 'read-only') return { type: 'readOnly', networkAccess: false };
    return { type: 'workspaceWrite', networkAccess: false, writableRoots: [] };
  }
  async turnInterrupt(threadId: string, turnId?: string, _providerId?: string): Promise<{ ok: boolean }> {
    if (this.useMock) return this.sendReq('turn/interrupt', { threadId, turnId });
    const resolvedTurnId = turnId || this.activeTurns.get(threadId);
    if (!resolvedTurnId) throw new Error('没有可停止的运行中任务');
    await this.sendReq('turn/interrupt', { threadId, turnId: resolvedTurnId });
    return { ok: true };
  }
  async turnSteer(threadId: string, direction: string, turnId?: string, _providerId?: string): Promise<{ ok: boolean }> {
    if (this.useMock) return this.sendReq('turn/steer', { threadId, direction, turnId });
    const resolvedTurnId = turnId || this.activeTurns.get(threadId);
    if (!resolvedTurnId) throw new Error('没有可转向的运行中任务');
    await this.sendReq('turn/steer', {
      threadId,
      expectedTurnId: resolvedTurnId,
      input: [{ type: 'text', text: direction, text_elements: [] }],
    });
    return { ok: true };
  }
  async threadList(archived = false): Promise<ThreadInfo[]> {
    if (this.useMock) return this.sendReq('thread/list', {});
    const result = await this.sendReq('thread/list', {
      limit: 100,
      archived,
      sortKey: 'updated_at',
      sortDirection: 'desc',
    });
    return (Array.isArray(result.data) ? result.data : []).map((thread: any) => this.toThreadInfo(thread, archived));
  }
  async threadGet(threadId: string): Promise<ThreadInfo | null> {
    if (this.useMock) return this.sendReq('thread/get', { threadId });
    try {
      const result = await this.sendReq('thread/read', { threadId, includeTurns: true });
      return this.toThreadInfo(result.thread);
    } catch (error: any) {
      if (/not found|does not exist|不存在/i.test(String(error?.message || error))) return null;
      throw error;
    }
  }
  async threadRead(threadId: string, _providerId?: string): Promise<{ thread: ThreadInfo | null; messages: ThreadMessage[] }> {
    if (this.useMock) {
      return { thread: this.mockThreads.get(threadId) || null, messages: [] };
    }
    try {
      const result = await this.sendReq('thread/read', { threadId, includeTurns: true });
      return {
        thread: result?.thread ? this.toThreadInfo(result.thread) : null,
        messages: this.messagesFromThread(result?.thread),
      };
    } catch (error: any) {
      if (/not found|does not exist|不存在/i.test(String(error?.message || error))) {
        return { thread: null, messages: [] };
      }
      throw error;
    }
  }
  async threadRename(threadId: string, title: string, _providerId?: string): Promise<ThreadInfo> {
    const normalizedTitle = String(title || '').trim();
    if (!normalizedTitle) throw new Error('任务标题不能为空');
    if (normalizedTitle.length > 120) throw new Error('任务标题最多 120 个字符');
    await this.sendReq('thread/name/set', { threadId, name: normalizedTitle });
    const thread = await this.threadGet(threadId);
    if (!thread) throw new Error('任务不存在');
    return { ...thread, title: normalizedTitle, updatedAt: Date.now() };
  }
  async threadMessages(threadId: string): Promise<ThreadMessage[]> {
    if (this.useMock) return [];
    const result = await this.sendReq('thread/read', { threadId, includeTurns: true });
    return this.messagesFromThread(result.thread);
  }
  async threadArchive(threadId: string, archived = true, _providerId?: string): Promise<{ ok: boolean }> {
    if (this.useMock) return this.sendReq('thread/archive', { threadId, archived });
    await this.sendReq(archived ? 'thread/archive' : 'thread/unarchive', { threadId });
    return { ok: true };
  }
  respondAskUserQuestion(reqId: string | number, answer: string): void {
    const pending = this.serverRequests.get(reqId);
    if (pending?.method === 'item/tool/requestUserInput') {
      const answers: Record<string, { answers: string[] }> = {};
      const questions = Array.isArray(pending.params.questions) ? pending.params.questions : [];
      let parsed: any = null;
      try { parsed = JSON.parse(answer); } catch {}
      for (const question of questions) {
        const value = parsed && typeof parsed === 'object' && !Array.isArray(parsed)
          ? parsed[question.id]
          : answer;
        const list = Array.isArray(value) ? value.map(String) : [String(value ?? '')];
        answers[String(question.id)] = { answers: list };
      }
      this.sendResp(reqId, { answers });
    } else {
      this.sendResp(reqId, { answer });
    }
    this.serverRequests.delete(reqId);
  }
  respondToolConfirm(reqId: string | number, approved: boolean, reason?: string): void {
    const pending = this.serverRequests.get(reqId);
    switch (pending?.method) {
      case 'item/commandExecution/requestApproval':
        this.sendResp(reqId, { decision: approved ? 'accept' : 'decline' });
        break;
      case 'item/fileChange/requestApproval':
        this.sendResp(reqId, { decision: approved ? 'accept' : 'decline' });
        break;
      case 'item/permissions/requestApproval':
        this.sendResp(reqId, {
          permissions: approved ? (pending.params.permissions || {}) : {},
          scope: 'turn',
        });
        break;
      case 'execCommandApproval':
      case 'applyPatchApproval':
        this.sendResp(reqId, {
          decision: approved ? 'approved' : { denied: { rejection: reason || '用户拒绝' } },
        });
        break;
      default:
        this.sendResp(reqId, { approved, reason });
    }
    this.serverRequests.delete(reqId);
  }
  async attachmentPrepare(filename: string, size: number, mimeType: string): Promise<{
    uploadId: string; chunkSize: number; maxSize: number;
  }> {
    if (size > ASSET_MAX_FILE_BYTES) throw new Error('file too large (max 60MB)');
    return {
      uploadId: 'upl-' + crypto.randomUUID(),
      chunkSize: 1024 * 1024,
      maxSize: ASSET_MAX_FILE_BYTES,
    };
  }
}
