/**
 * Host 生产运行时实际依赖的 Codex 适配器契约。
 *
 * 汉化增强版团队接入自有桌面端、RPC 或服务器时，应实现本接口，
 * 再通过 HostAppOptions.adapterFactory 注入。Mobile Protocol、Relay 和
 * 手机页面无需感知底层 Codex 接口差异。
 */

export interface ThreadInfo {
  id: string;
  /** Provider partition; official, domestic providers and relay are distinct. */
  providerId?: string;
  /** Exact logical model source used by the desktop runtime. */
  sessionSourceId?: string;
  title?: string;
  preview?: string;
  /** Official local-project label used for PC/mobile grouping parity. */
  projectName?: string | null;
  createdAt: number;
  updatedAt: number;
  status: 'idle' | 'running' | 'completed' | 'interrupted' | 'error';
  taskId?: string;
  archived?: boolean;
}

export interface ThreadMessage {
  id: string;
  threadId: string;
  turnId?: string;
  role: 'user' | 'assistant';
  content: string;
  createdAt: number;
  isStreaming?: boolean;
}

export interface TurnDelta {
  turnId: string;
  threadId: string;
  /** Provider partition carried with live events so same IDs never cross streams. */
  providerId?: string;
  delta: string;
  role: 'user' | 'assistant' | 'tool' | 'system';
  sequence: number;
}

export interface TurnCompleted {
  turnId: string;
  threadId: string;
  providerId?: string;
  finalMessage?: string;
  durationMs: number;
  status: 'success' | 'error' | 'interrupted';
}

export interface CodexTurnAttachment {
  uploadId: string;
  filename: string;
  contentType: string;
  size: number;
  sha256: string;
  /** Host 本地临时文件绝对路径；不得经 Relay 发送给手机。 */
  path: string;
}

export type CodexReasoningEffort = 'low' | 'medium' | 'high' | 'xhigh';

export interface CodexModelCatalog {
  models: string[];
  defaultModel: string | null;
}

export interface AskUserQuestionReq {
  id: string | number;
  threadId: string;
  turnId: string;
  question: string;
  options?: Array<{ label: string; value: string }>;
  multiSelect?: boolean;
}

export interface ToolConfirmReq {
  id: string | number;
  threadId: string;
  turnId: string;
  tool: string;
  description: string;
  dangerous?: boolean;
}

export interface CodexRuntimeEventMap {
  ready: [];
  error: [error: unknown];
  exit: [code: number | null, signal?: NodeJS.Signals | null];
  'thread:started': [thread: ThreadInfo];
  'turn:delta': [delta: TurnDelta];
  'turn:completed': [completed: TurnCompleted];
  'ask:question': [request: AskUserQuestionReq];
  'tool:confirm': [request: ToolConfirmReq];
  activity: [activity: unknown];
}

export interface CodexRuntimeAdapter {
  readonly isReady: boolean;

  start(): Promise<void>;
  stop(): void;

  threadStart(options?: { task?: string; instructions?: string; providerId?: string }): Promise<ThreadInfo>;
  threadList(archived?: boolean): Promise<ThreadInfo[]>;
  threadRead(threadId: string, providerId?: string): Promise<{ thread: ThreadInfo | null; messages: ThreadMessage[] }>;
  threadRename(threadId: string, title: string, providerId?: string): Promise<ThreadInfo>;
  threadArchive(threadId: string, archived?: boolean, providerId?: string): Promise<{ ok: boolean }>;

  /** Optional model catalogue/default used by the mobile terminal picker. */
  modelList?(): Promise<CodexModelCatalog>;
  setDefaultModel?(model: string, reasoningEffort?: CodexReasoningEffort): Promise<void>;

  turnStart(
    threadId: string,
    message: string,
    attachments?: CodexTurnAttachment[],
    collaborationMode?: 'default' | 'plan',
    providerId?: string,
    developerInstructions?: string,
  ): Promise<{ turnId: string }>;
  turnInterrupt(threadId: string, turnId?: string, providerId?: string): Promise<{ ok: boolean }>;
  turnSteer(threadId: string, direction: string, turnId?: string, providerId?: string): Promise<{ ok: boolean }>;

  respondAskUserQuestion(requestId: string | number, answer: string): void;
  respondToolConfirm(requestId: string | number, approved: boolean, reason?: string): void;

  on<E extends keyof CodexRuntimeEventMap>(
    event: E,
    listener: (...args: CodexRuntimeEventMap[E]) => void,
  ): this;
  off<E extends keyof CodexRuntimeEventMap>(
    event: E,
    listener: (...args: CodexRuntimeEventMap[E]) => void,
  ): this;
}

