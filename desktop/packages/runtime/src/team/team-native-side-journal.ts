import { mkdirSync } from "node:fs";
import { isAbsolute, join } from "node:path";
import type { TeamOpenDatabase, TeamSqliteDatabase } from "./team-workspace-lock";

/** One host owns this journal across windows, accounts and connection changes.
 * The separate SQLite exclusive transaction is an OS-released process lock;
 * it never holds a transaction on the data database while executing work. */
export function openTeamNativeSideJournal(localAppData: string, openDatabase: TeamOpenDatabase): {
  database: TeamSqliteDatabase; close(): void;
} {
  if (!isAbsolute(localAppData)) throw new Error("team_local_app_data_unavailable");
  const directory = join(localAppData, "AiOpenTool", "team-context", "native-side");
  mkdirSync(directory, { recursive: true });
  const ownership = openDatabase(join(directory, "owner.sqlite"));
  let database: TeamSqliteDatabase | undefined, closed = false;
  try {
    // The ownership database must not use WAL: BEGIN EXCLUSIVE must prevent
    // a second process from running restart classification on the live journal.
    ownership.exec("PRAGMA busy_timeout=0; PRAGMA journal_mode=DELETE; BEGIN EXCLUSIVE;");
    database = openDatabase(join(directory, "messages.sqlite"));
  } catch {
    ownership.close();
    throw new Error("team_side_journal_owned_or_unavailable");
  }
  return {
    database,
    close() {
      if (closed) return;
      closed = true;
      try { database!.close(); }
      finally { ownership.close(); }
    },
  };
}
