import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { createContext, runInContext } from "node:vm";
import ts from "typescript";
import { TeamActiveSourceGuard, type TeamActiveSource } from "../src/team/team-active-source";
import { isPublicTeamModel } from "../src/team/public-team-turn-adapter";

// Execute the actual main-process HTTP handler, without booting Electron or
// loading credentials. Only its outside ports are controlled in this check.
const main = readFileSync(new URL("../src/main.ts", import.meta.url), "utf8");
const tree = ts.createSourceFile("main.ts", main, ts.ScriptTarget.Latest, true);
const declaration = tree.statements.find((node): node is ts.FunctionDeclaration =>
  ts.isFunctionDeclaration(node) && node.name?.text === "handleCodexModelBridgeRequest");
assert.ok(declaration);
const handlerCode = ts.transpileModule(declaration.getText(tree), {
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None },
}).outputText;
const teamModel = `team:${"a".repeat(32)}`;

test("actual local Responses handler refuses teams under local Zhipu despite an existing login", async () => {
  let state: TeamActiveSource = { source: "zhipu", provider: "zhipu", benefitRelay: false };
  const guard = new TeamActiveSourceGuard(() => state);
  let teamCalls = 0;
  const context = createContext({ URL, Buffer, AbortController,
    CODEXPP_MODEL_BRIDGE_URL: "http://127.0.0.1",
    isCodexPlusPlusHttpApiPath: () => false,
    readRequestBody: async (req: IncomingMessage) => {
      const chunks: Buffer[] = []; for await (const chunk of req) chunks.push(Buffer.from(chunk));
      return Buffer.concat(chunks).toString("utf8");
    },
    asRecord: (value: unknown) => value && typeof value === "object" ? value : undefined,
    isPublicTeamModel, currentTeamActiveSourceGuard: () => guard,
    sendJson: (res: ServerResponse, status: number, body: unknown) => {
      res.writeHead(status, { "content-type": "application/json" }); res.end(JSON.stringify(body));
    },
    publicTeamTurnAdapter: { handle: async () => {
      teamCalls++; return new Response("controlled-team-response", { status: 200, headers: { "content-type": "text/plain" } });
    } },
  });
  const handle = runInContext(`${handlerCode}\nhandleCodexModelBridgeRequest`, context) as
    (req: IncomingMessage, res: ServerResponse) => Promise<void>;
  const errors: unknown[] = [];
  const server = createServer((req, res) => void handle(req, res).catch(error => { errors.push(error); res.writeHead(500); res.end(); }));
  await new Promise<void>(resolve => server.listen(0, "127.0.0.1", resolve));
  const address = server.address(); assert.ok(address && typeof address !== "string");
  const send = () => fetch(`http://127.0.0.1:${address.port}/v1/responses`, {
    method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ model: teamModel, input: "continue" }),
  });
  try {
    const rejected = await send();
    assert.equal(rejected.status, 409);
    assert.equal((await rejected.json() as { error: { code: string } }).error.code, "team_aiopentool_required");
    assert.equal(teamCalls, 0);
    state = { source: "aiopentool-benefit", provider: "relay", benefitRelay: true }; guard.invalidate();
    const accepted = await send();
    assert.equal(accepted.status, 200);
    assert.equal(await accepted.text(), "controlled-team-response");
    assert.equal(teamCalls, 1);
    state = { source: "zhipu", provider: "zhipu", benefitRelay: false }; guard.invalidate();
    assert.equal((await send()).status, 409);
    assert.equal(teamCalls, 1);
    assert.deepEqual(errors, []);
  } finally { await new Promise<void>((resolve, reject) => server.close(error => error ? reject(error) : resolve())); }
});
