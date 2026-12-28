// Integration excerpts from apps/host/src/host-app.ts
// Keep each declaration or statement in its original host scope. Not a standalone module.

// L49 ImportDeclaration
import type { TeamVisualReviewServicePortV1 } from './terminal-ipc/team-visual-review-dispatch.js';

// L50 ImportDeclaration
import type { TeamVisualDecisionServicePortV1 } from './terminal-ipc/team-visual-decision-dispatch.js';

// L85 PropertySignature
teamVisualReview?: TeamVisualReviewServicePortV1;

// L86 PropertySignature
teamVisualDecision?: TeamVisualDecisionServicePortV1;

// L101 MethodDeclaration
static create(
    options: HostAppOptions | TerminalIpcHostCreateOptions = {},
  ): HostApp | TerminalIpcHostApp {
    if ('mode' in options && options.mode === 'terminal_ipc') {
      const routeRegistry = new TerminalRouteRegistry(
        options.terminalId,
        options.localPolicy,
        options.now,
      );
      const eventStore = new DesktopRuntimeEventStoreV1({ now: options.now });
      const dispatcher = new TerminalRequestDispatcher({
        routeRegistry,
        runtime: options.runtimeAdapter,
        audit: options.audit,
        dataDir: options.dataDir,
        execution: options.execution,
        eventStore,
        assetAgent: options.assetAgent,
        teamVisualReview: options.teamVisualReview,
        teamVisualDecision: options.teamVisualDecision,
        hostClientInstanceId: options.hostClientInstanceId,
        now: options.now,
        projectCatalog: options.projectCatalog,
      });
      return new TerminalIpcHostApp({
        transport: options.transport,
        runtimeAdapter: options.runtimeAdapter,
        routeRegistry,
        dispatcher,
        eventStore,
        routeCodec: options.routeCodec,
        controlLifecycle: options.controlLifecycle,
        onReady: options.onReady,
        onStopped: options.onStopped,
        reportStartupFailure: options.reportStartupFailure,
        reportRuntimeEventTrace: options.reportRuntimeEventTrace,
      });
    }
    return new HostApp(options);
  }
