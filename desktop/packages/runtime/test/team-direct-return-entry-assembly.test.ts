import test from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {resolve} from "node:path";
const source=readFileSync(resolve(__dirname,"../src/main.ts"),"utf8");
function block(start:string,end:string){const at=source.indexOf(start),to=source.indexOf(end,at+start.length);assert.ok(at>=0&&to>at);return source.slice(at,to)}
test("desktop model binding precedes direct-return transaction and actual native queue send observation",()=>{
  const body=block("function wrapOfficialAppServerInvokeListener(","function normalizeOfficialAppServerPermissionDefaults(");
  assert.ok(body.indexOf("modelBinding.changed")<body.indexOf("withCurrentTeamDirectReturn"));
  assert.match(body,/onPrepare: \(\) => \{ prepared = true; \}/);
  assert.match(body,/if \(!prepared\) throw error/);
  assert.match(body,/\(\) => Promise.resolve\(listener\(event, \.\.\.args\)\)/);
  assert.match(body,/nativeResponseReported/);
});
test("ordinary direct admission reads only opaque local hint before owner network or runtime creation",()=>{
  const body=block("async function withCurrentTeamDirectReturn<","function wrapOfficialAppServerInvokeListener(");
  const hint=body.indexOf("if (!readTeamDirectReturnHint");
  // The old bridge accessor was removed. The current composition root must
  // still perform the local opaque hint read before resolving the team bridge
  // client or public runtime, so ordinary direct requests do not do team I/O.
  assert.ok(hint>=0&&hint<body.indexOf("currentTeamBridgeClient()"));
  assert.ok(hint<body.indexOf("currentPublicTeamRuntime()"));
  assert.match(body,/new sqlite.DatabaseSync\(path, \{ readOnly: true \}\)/);
  assert.match(body,/TEAM_CONTEXT_TRANSPORT_ENABLED \|\| isPublicTeamModel\(input.targetModel\)/);
  assert.match(body,/fence.withExclusiveThread\(input.threadId/);
  assert.match(body,/createTeamNativeHistoryHostPort/);
  assert.match(body,/fence.waitForDesktopDispatch/);
  assert.match(body,/readThread.call\(connection, input.threadId/);
  assert.doesNotMatch(body,/thread\/start|spawn\(|restart\(/);
});
test("mobile assembly uses the identical host preparation while feature-off leaves the hook absent",()=>{
  const body=block("const binding = createOfficialDesktopRuntimeBindingFromSelectionV1(selection, {","if (!binding) {");
  assert.match(body,/TEAM_CONTEXT_TRANSPORT_ENABLED \? \{ withPreparedDirectReturn/);
  assert.match(body,/withCurrentTeamDirectReturn\(input, dispatch\)/);
});
