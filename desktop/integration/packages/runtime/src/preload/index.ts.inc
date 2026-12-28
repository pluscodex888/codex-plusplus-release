// Integration excerpts from packages/runtime/src/preload/index.ts
// Keep each declaration or statement in its original host scope. Not a standalone module.

// L4 ImportDeclaration
import {startTeamSideHistory, stopTeamSideHistory} from "./team-side-history";

// L5 ImportDeclaration
import {startTeamProjectEntry, stopTeamProjectEntry} from "./team-project-entry";

// L1400 ExpressionStatement
void startTeamSideHistory().catch(e => fileLog("team side history unavailable", String((e as Error)?.message ?? e)));

// L1401 ExpressionStatement
void startTeamProjectEntry().catch(() => fileLog("team project entry unavailable"));

// L1416 ExpressionStatement
stopTeamSideHistory();

// L1417 ExpressionStatement
stopTeamProjectEntry();
