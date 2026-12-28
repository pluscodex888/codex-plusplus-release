import { TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD } from "./team/team-visual-mobile-decision-directory";
import {
  isDesktopControlErrorCodeV1,
  type BatchControlParamsV1,
  type CloseDesktopSessionParamsV1,
  type CommandResultQueryParamsV1,
  type DesktopControlErrorCodeV1,
  type DesktopEventStreamV1,
  type DesktopRuntimeControlApiV1,
  type DesktopRuntimeLocalCallContextV1,
  type DesktopRuntimeResponseAckV1,
  type DesktopRuntimeControlSessionV1,
  type GetSnapshotParamsV1,
  type InterruptParamsV1,
  type OpenDesktopSessionParamsV1,
  type OpenEventStreamParamsV1,
  type ServerRequestRespondParamsV1,
  type SteerParamsV1,
  type ThreadArchiveParamsV1,
  type ThreadListParamsV1,
  type ThreadReadParamsV1,
  type TeamSideHistoryReadParamsV1,
  type TeamSideHistoryContentParamsV1,
  type ThreadRenameParamsV1,
  type ThreadStartParamsV1,
  type ExpectedDesktopInstanceV1,
  type ThreadGoalClearParamsV1,
  type ThreadGoalGetParamsV1,
  type ThreadGoalSetParamsV1,
  type ScheduledTaskListParamsV1,
  type ScheduledTaskCreateParamsV1,
  type ScheduledTaskUpdateParamsV1,
  type ScheduledTaskDeleteParamsV1,
  type TurnStartParamsV1,
  type TerminalModelGetParamsV1,
  type TerminalModelSetParamsV1,
  type ThreadModelGetParamsV1,
  type ThreadModelSetParamsV1,
} from "./desktop-runtime-control-api";
import {
  desktopRuntimeResponseFitsFrameV1,
  type DesktopRuntimeRequestV1,
} from "./desktop-runtime-control-port";
import { isTeamVisualSourceMethod } from "./team/team-visual-source-ipc";
import { isTeamVisualMobileMethod } from "./team/team-visual-mobile-ipc";
import { isTeamVisualMobileDecisionMethod } from "./team/team-visual-mobile-decision-ipc";

export interface DesktopRuntimeControlIpcDispatcherOptionsV1 {
  api: DesktopRuntimeControlApiV1;
  decorateCapabilities?(capabilities: unknown): unknown;
  publishEvent(event: unknown, transportEpoch: bigint): Promise<boolean>;
  onEventStreamFailure?(error: Error): void;
  onEventStreamState?(stage: "opened" | "pump_started" | "event_published" | "failed" | "closed", detail: Record<string, unknown>): void;
  schedule?(callback: () => void): void;
  now?(): number;
}

/**
 * The only wire-to-facade mapping. It contains no generic app-server method
 * forwarding: every accepted wire method lands on one typed facade method.
 */
export class DesktopRuntimeControlIpcDispatcherV1 {
  private session: DesktopRuntimeControlSessionV1 | null = null;
  private stream: DesktopEventStreamV1 | null = null;
  private pumpGeneration = 0;
  private disposed = false;
  private activeTransportEpoch: bigint | null = null;
  private operation: Promise<void> = Promise.resolve();
  private readonly schedule: (callback: () => void) => void;
  private readonly now: () => number;

  constructor(private readonly options: DesktopRuntimeControlIpcDispatcherOptionsV1) {
    this.schedule = options.schedule ?? (callback => setImmediate(callback));
    this.now = options.now ?? Date.now;
  }

  dispatch(
    request: DesktopRuntimeRequestV1,
    transportEpoch: bigint,
    responseAck?: DesktopRuntimeResponseAckV1,
  ): Promise<unknown> {
    if (this.disposed) return Promise.reject(codedError("BRIDGE_DISPOSED"));
    const execute = async () => {
      this.assertTransport(transportEpoch);
      this.assertDeadline(request.deadlineAtMs);
      const result = await this.dispatchNow(request, transportEpoch, responseAck);
      this.assertTransport(transportEpoch);
      return result;
    };
    // Same-session source cancellation must reach a busy gallery preparation.
    // No other business method bypasses the existing ordered dispatcher.
    return request.method === "team.visual_source.close" || request.method === "team.visual_mobile.close" || request.method === "team.visual_mobile.decision_close" ? execute() : this.enqueue(execute);
  }

  private async dispatchNow(
    request: DesktopRuntimeRequestV1,
    transportEpoch: bigint,
    responseAck?: DesktopRuntimeResponseAckV1,
  ): Promise<unknown> {
    const context: DesktopRuntimeLocalCallContextV1 = {
      deadlineAtMs: request.deadlineAtMs,
      transportEpoch,
      isTransportCurrent: () =>
        !this.disposed
        && this.activeTransportEpoch === transportEpoch,
      ...(responseAck ? { responseAck: { ...responseAck, requestId: request.id } } : {}),
    };
    if (isTeamVisualSourceMethod(request.method)) {
      const session = this.requireSession();
      if (!session.visualSource) throw codedError("CAPABILITY_UNAVAILABLE");
      return session.visualSource(request.method, request.params, context);
    }
    if (isTeamVisualMobileMethod(request.method)) {
      const session = this.requireSession();
      if (!session.visualMobile) throw codedError("CAPABILITY_UNAVAILABLE");
      return session.visualMobile(request.method, request.params, context);
    }
    if (request.method === TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD) {
      const session = this.requireSession();
      if (!session.visualMobileDecisionDirectory) throw codedError("CAPABILITY_UNAVAILABLE");
      return session.visualMobileDecisionDirectory(request.params, context);
    }
    if (isTeamVisualMobileDecisionMethod(request.method)) {
      const session = this.requireSession();
      if (!session.visualMobileDecision) throw codedError("CAPABILITY_UNAVAILABLE");
      return session.visualMobileDecision(request.method, request.params, context);
    }
    switch (request.method) {
      case "session.open":
        return this.openSession(
          request.params as unknown as OpenDesktopSessionParamsV1,
          transportEpoch,
          context,
        );
      case "session.close":
        return this.closeSession(
          request.params as unknown as CloseDesktopSessionParamsV1,
          context,
        );
      case "capabilities.get":
        return this.decorateCapabilities(await this.requireSession().getCapabilities(
          request.params as Record<string, never>,
          context,
        ));
      case "snapshot.get":
        return this.requireSession().getSnapshot(
          request.params as unknown as GetSnapshotParamsV1,
          context,
        );
      case "project.list":
        return this.requireSession().projectList(request.params as unknown as ExpectedDesktopInstanceV1, context);
      case "thread.list":
        return this.requireSession().threadList(
          request.params as unknown as ThreadListParamsV1,
          context,
        );
      case "team.side_history.read": {
        const session = this.requireSession();
        if (!session.sideHistoryRead) throw codedError("CAPABILITY_UNAVAILABLE");
        return session.sideHistoryRead(request.params as unknown as TeamSideHistoryReadParamsV1, context);
      }
      case "team.side_history.content": {
        const session = this.requireSession();
        if (!session.sideHistoryContent) throw codedError("CAPABILITY_UNAVAILABLE");
        return session.sideHistoryContent(request.params as unknown as TeamSideHistoryContentParamsV1, context);
      }
      case "thread.read":
        return this.requireSession().threadRead(
          request.params as unknown as ThreadReadParamsV1,
          context,
        );
      case "thread.start":
        return this.requireSession().threadStart(
          request.params as unknown as ThreadStartParamsV1,
          context,
        );
      case "thread.rename":
        return this.requireSession().threadRename(
          request.params as unknown as ThreadRenameParamsV1,
          context,
        );
      case "thread.archive":
        return this.requireSession().threadArchive(
          request.params as unknown as ThreadArchiveParamsV1,
          context,
        );
      case "thread.goal.get":
        return this.requireSession().threadGoalGet(
          request.params as unknown as ThreadGoalGetParamsV1,
          context,
        );
      case "thread.goal.set":
        return this.requireSession().threadGoalSet(
          request.params as unknown as ThreadGoalSetParamsV1,
          context,
        );
      case "thread.goal.clear":
        return this.requireSession().threadGoalClear(
          request.params as unknown as ThreadGoalClearParamsV1,
          context,
        );
      case "scheduled_task.list":
        return this.requireSession().scheduledTaskList(
          request.params as unknown as ScheduledTaskListParamsV1,
          context,
        );
      case "scheduled_task.create":
        return this.requireSession().scheduledTaskCreate(
          request.params as unknown as ScheduledTaskCreateParamsV1,
          context,
        );
      case "scheduled_task.update":
        return this.requireSession().scheduledTaskUpdate(
          request.params as unknown as ScheduledTaskUpdateParamsV1,
          context,
        );
      case "scheduled_task.delete":
        return this.requireSession().scheduledTaskDelete(
          request.params as unknown as ScheduledTaskDeleteParamsV1,
          context,
        );
      case "turn.start":
        return this.requireSession().turnStart(
          request.params as unknown as TurnStartParamsV1,
          context,
        );
      case "terminal.model.get":
        return this.requireSession().terminalModelGet(
          request.params as unknown as TerminalModelGetParamsV1,
          context,
        );
      case "thread.model.get":
        return this.requireSession().threadModelGet(request.params as unknown as ThreadModelGetParamsV1, context);
      case "thread.model.set":
        return this.requireSession().threadModelSet(request.params as unknown as ThreadModelSetParamsV1, context);
      case "terminal.model.set":
        return this.requireSession().terminalModelSet(
          request.params as unknown as TerminalModelSetParamsV1,
          context,
        );
      case "event_stream.open":
        return this.openEventStream(
          request.params as unknown as OpenEventStreamParamsV1,
          transportEpoch,
          context,
          request.id,
        );
      case "turn.steer":
        return this.requireSession().steer(
          request.params as unknown as SteerParamsV1,
          context,
        );
      case "turn.interrupt":
        return this.requireSession().interrupt(
          request.params as unknown as InterruptParamsV1,
          context,
        );
      case "turn.control_batch":
        return this.requireSession().controlBatch(
          request.params as unknown as BatchControlParamsV1,
          context,
        );
      case "server_request.respond":
        return this.requireSession().respondServerRequest(
          request.params as unknown as ServerRequestRespondParamsV1,
          context,
        );
      case "command.result":
        return this.requireSession().commandResult(
          request.params as unknown as CommandResultQueryParamsV1,
          context,
        );
      default:
        throw codedError("INVALID_INPUT");
    }
  }

  private decorateCapabilities(capabilities: unknown): unknown {
    return this.options.decorateCapabilities
      ? this.options.decorateCapabilities(capabilities)
      : capabilities;
  }

  async dispose(reason: CloseDesktopSessionParamsV1["reason"] = "desktop_quit"): Promise<void> {
    if (this.disposed) return this.operation;
    this.disposed = true;
    this.activeTransportEpoch = null;
    const detachedStream = this.detachStream();
    await this.enqueue(async () => {
      await detachedStream?.close({ reason: "adapter_stop" }).catch(() => undefined);
      await this.resetSessionNow(reason);
    });
  }

  /**
   * Clears transport-owned session state without disposing the fixed
   * dispatcher. A newly authenticated Host must never inherit a previous
   * socket's session or event cursor.
   */
  resetSession(
    reason: CloseDesktopSessionParamsV1["reason"] = "host_stop",
  ): Promise<void> {
    const detachedStream = this.detachStream();
    return this.enqueue(async () => {
      await detachedStream?.close({
        reason: reason === "host_stop" ? "host_stop" : "adapter_stop",
      }).catch(() => undefined);
      await this.resetSessionNow(reason);
    });
  }

  activateTransport(connectionEpoch: bigint): Promise<void> {
    if (connectionEpoch <= 0n) return Promise.reject(codedError("INVALID_INPUT"));
    this.activeTransportEpoch = connectionEpoch;
    const detachedStream = this.detachStream();
    return this.enqueue(async () => {
      await detachedStream?.close({ reason: "host_stop" }).catch(() => undefined);
      await this.resetSessionNow("host_stop");
    });
  }

  deactivateTransport(connectionEpoch: bigint): Promise<void> {
    if (this.activeTransportEpoch !== connectionEpoch) {
      return Promise.resolve();
    }
    this.activeTransportEpoch = null;
    const detachedStream = this.detachStream();
    return this.enqueue(async () => {
      await detachedStream?.close({ reason: "host_stop" }).catch(() => undefined);
      await this.resetSessionNow("host_stop");
    });
  }

  private async openSession(
    params: OpenDesktopSessionParamsV1,
    transportEpoch: bigint,
    context: DesktopRuntimeLocalCallContextV1,
  ): Promise<{
    opened: true;
  }> {
    assertExactKeys(params, ["clientInstanceId", "clientName", "clientVersion"]);
    if (
      !UUID.test(params.clientInstanceId)
      || params.clientName !== "codex-mobile-host"
      || typeof params.clientVersion !== "string"
      || !SEMVER.test(params.clientVersion)
    ) {
      throw codedError("INVALID_INPUT");
    }
    if (this.session) throw codedError("SESSION_ALREADY_OPEN");
    const session = await this.options.api.openSession(params, context);
    try {
      this.assertTransport(transportEpoch);
    } catch (error) {
      await session.close({ reason: "host_stop" }).catch(() => undefined);
      throw error;
    }
    this.session = session;
    return { opened: true };
  }

  private async closeSession(
    params: CloseDesktopSessionParamsV1,
    context: DesktopRuntimeLocalCallContextV1,
  ): Promise<{
    closed: true;
  }> {
    assertExactKeys(params, ["reason"]);
    if (!["host_stop", "desktop_quit", "fatal_error"].includes(params.reason)) {
      throw codedError("INVALID_INPUT");
    }
    const session = this.session;
    if (!session) return { closed: true };
    await this.stopStream(params.reason === "host_stop" ? "host_stop" : "adapter_stop");
    await session.close(params, context);
    if (this.session === session) this.session = null;
    return { closed: true };
  }

  private async openEventStream(
    params: OpenEventStreamParamsV1,
    transportEpoch: bigint,
    context: DesktopRuntimeLocalCallContextV1,
    requestId: string,
  ): Promise<DesktopEventStreamV1["bootstrap"]> {
    if (this.stream) throw codedError("EVENT_STREAM_ALREADY_OPEN");
    const stream = await this.requireSession().openEventStream(params, context);
    try {
      this.assertTransport(transportEpoch);
    } catch (error) {
      await stream.close({ reason: "host_stop" }).catch(() => undefined);
      throw error;
    }
    const bootstrap = structuredClone(stream.bootstrap);
    if (!desktopRuntimeResponseFitsFrameV1(requestId, bootstrap)) {
      await stream.close({ reason: "resync" }).catch(() => undefined);
      throw codedError("RESPONSE_TOO_LARGE");
    }
    this.stream = stream;
    const generation = ++this.pumpGeneration;
    this.options.onEventStreamState?.("opened", {
      generation,
      transportEpoch: transportEpoch.toString(10),
      bootstrapMode: bootstrap.mode,
      firstExpectedSeq: bootstrap.firstExpectedSeq,
    });
    // Let the port enqueue the bootstrap response before replay/live events.
    this.schedule(() => {
      void this.pumpEvents(stream, generation, transportEpoch);
    });
    return bootstrap;
  }

  private async pumpEvents(
    stream: DesktopEventStreamV1,
    generation: number,
    transportEpoch: bigint,
  ): Promise<void> {
    this.options.onEventStreamState?.("pump_started", {
      generation,
      transportEpoch: transportEpoch.toString(10),
    });
    try {
      while (
        !this.disposed
        && this.stream === stream
        && this.pumpGeneration === generation
        && this.activeTransportEpoch === transportEpoch
      ) {
        const next = await stream.next();
        if (next.done) {
          throw codedError("EVENT_STREAM_CHANGED");
        }
        if (
          this.stream !== stream
          || this.pumpGeneration !== generation
          || this.activeTransportEpoch !== transportEpoch
        ) {
          return;
        }
        const accepted = await this.options.publishEvent(next.value, transportEpoch);
        this.options.onEventStreamState?.("event_published", {
          generation,
          transportEpoch: transportEpoch.toString(10),
          eventId: next.value.eventId,
          cursor: next.value.cursor,
          accepted,
        });
        if (!accepted) throw codedError("EVENT_STREAM_CHANGED");
      }
    } catch (error) {
      if (
        !this.disposed
        && this.stream === stream
        && this.pumpGeneration === generation
      ) {
        const code = (error as { code?: unknown })?.code;
        const failure = isDesktopControlErrorCodeV1(code)
          ? codedError(code)
          : codedError("INTERNAL_ERROR");
        this.options.onEventStreamState?.("failed", {
          generation,
          transportEpoch: transportEpoch.toString(10),
          code: (failure as Error & { code?: string }).code ?? "INTERNAL_ERROR",
        });
        this.options.onEventStreamFailure?.(failure);
      }
    } finally {
      if (this.stream === stream && this.pumpGeneration === generation) {
        this.stream = null;
        this.pumpGeneration += 1;
        await stream.close({ reason: "resync" }).catch(() => undefined);
      }
      this.options.onEventStreamState?.("closed", {
        generation,
        transportEpoch: transportEpoch.toString(10),
      });
    }
  }

  private async stopStream(
    reason: "adapter_stop" | "host_stop" | "resync",
  ): Promise<void> {
    const stream = this.stream;
    this.stream = null;
    this.pumpGeneration += 1;
    await stream?.close({ reason }).catch(() => undefined);
  }

  private detachStream(): DesktopEventStreamV1 | null {
    const stream = this.stream;
    this.stream = null;
    this.pumpGeneration += 1;
    return stream;
  }

  private requireSession(): DesktopRuntimeControlSessionV1 {
    if (!this.session) throw codedError("BRIDGE_NOT_READY");
    return this.session;
  }

  private async resetSessionNow(
    reason: CloseDesktopSessionParamsV1["reason"],
  ): Promise<void> {
    await this.stopStream(reason === "host_stop" ? "host_stop" : "adapter_stop");
    const session = this.session;
    this.session = null;
    await session?.close({ reason }).catch(() => undefined);
  }

  private assertTransport(transportEpoch: bigint): void {
    if (
      transportEpoch <= 0n
      || this.activeTransportEpoch !== transportEpoch
    ) {
      throw codedError("EVENT_STREAM_CHANGED");
    }
  }

  private assertDeadline(deadlineAtMs: number): void {
    if (
      !Number.isSafeInteger(deadlineAtMs)
      || deadlineAtMs <= this.now()
    ) {
      throw codedError("SOURCE_TIMEOUT");
    }
  }

  private enqueue<T>(operation: () => Promise<T>): Promise<T> {
    const task = this.operation.then(operation);
    this.operation = task.then(() => undefined, () => undefined);
    return task;
  }
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const SEMVER =
  /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/;

function assertExactKeys(value: unknown, expected: readonly string[]): void {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw codedError("INVALID_INPUT");
  }
  const actual = Object.keys(value).sort();
  const wanted = [...expected].sort();
  if (
    actual.length !== wanted.length
    || actual.some((key, index) => key !== wanted[index])
  ) {
    throw codedError("INVALID_INPUT");
  }
}

function codedError(code: DesktopControlErrorCodeV1): Error {
  return Object.assign(new Error(code), { code });
}
