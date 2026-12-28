import type { HistoryImportIntent, TeamContextStore } from "./team-context-store";
import {
  TeamHistorySnapshotImportCoordinator,
  type TeamHistorySnapshotImportReceipt,
  type TeamHistorySnapshotImportRequest,
} from "./team-history-snapshot-import";
import { TeamSessionBridgeClient } from "./team-session-bridge-client";

/**
 * Explicit host-side entry point for team history recovery.
 *
 * This adapter is only constructed by a team host.  It is deliberately not
 * installed by the ordinary Responses path; callers must opt in through the
 * capability gate below.  The coordinator records an upload as unknown before
 * network I/O, so a failed upload can only be recovered by readHistory and is
 * never blindly replayed.
 */
export class TeamHistorySnapshotImportHostAdapter {
  readonly mode = "team" as const;
  private readonly coordinator: TeamHistorySnapshotImportCoordinator;

  constructor(store: TeamContextStore, bridge: TeamSessionBridgeClient) {
    this.coordinator = new TeamHistorySnapshotImportCoordinator(store, bridge.historySnapshotPort());
  }

  importSnapshot(input: TeamHistorySnapshotImportRequest, signal?: AbortSignal): Promise<{ local: HistoryImportIntent; remote: TeamHistorySnapshotImportReceipt }> {
    return this.coordinator.import(input, signal);
  }

  recoverSnapshot(input: TeamHistorySnapshotImportRequest, signal?: AbortSignal): Promise<{ local: HistoryImportIntent; remote: TeamHistorySnapshotImportReceipt }> {
    return this.coordinator.recover(input, signal);
  }
}

export interface TeamHistorySnapshotImportHostOptions {
  /** Team execution capability is fail-closed unless explicitly enabled. */
  enabled?: boolean;
}

/**
 * Construct the team-only history host adapter.  Returning undefined by
 * default makes accidental installation into direct model requests impossible.
 */
export function createTeamHistorySnapshotImportHostAdapter(
  store: TeamContextStore,
  bridge: TeamSessionBridgeClient,
  options: TeamHistorySnapshotImportHostOptions = {},
): TeamHistorySnapshotImportHostAdapter | undefined {
  if (options.enabled !== true) return undefined;
  return new TeamHistorySnapshotImportHostAdapter(store, bridge);
}
