import { testToken, testAuthorization, authenticatedFetch as fetch } from "./test-http-auth.js";
import test from "node:test";
import assert from "node:assert/strict";
import { createServer, request as httpRequest } from "node:http";
import { createHash } from "node:crypto";
import {
  OfficialAppServerResponsesAdapter,
  type OfficialAppServerResponsesTransport,
} from "./official-app-server-responses-adapter.js";
import type { JsonRpcNotification, JsonRpcServerRequest } from "./official-app-server-http-bridge.js";
import { OfficialAppServerResponsesHttpService } from "./official-app-server-responses-http-service.js";

class FakeTransport implements OfficialAppServerResponsesTransport {
  readonly calls: Array<{ method: string; params: Record<string, unknown> }> = [];
  private readonly notifications = new Set<(value: JsonRpcNotification) => void>();
  private readonly requests = new Set<(value: JsonRpcServerRequest) => void>();
  private turnCount = 0;
  toolRequestSent = false;
  holdCompletions = false;
  holdCompaction = false;
  readonly serverResponses: Array<{ id: string | number; result?: unknown; error?: Record<string, unknown> }> = [];

  subscribe(listener: (value: JsonRpcNotification) => void): () => void { this.notifications.add(listener); return () => this.notifications.delete(listener); }
  subscribeServerRequest(listener: (value: JsonRpcServerRequest) => void): () => void { this.requests.add(listener); return () => this.requests.delete(listener); }
  respondServerRequest(id: string | number, result?: unknown, error?: Record<string, unknown>): void { this.serverResponses.push({ id, result, error }); }

  async request(method: string, params: Record<string, unknown> = {}): Promise<unknown> {
    this.calls.push({ method, params });
    if (method === "account/read") return { account: { type: "chatgpt", planType: "pro", email: "alice@example.com" } };
    if (method === "model/list") return { data: [{ id: "gpt-test", displayName: "GPT Test", isDefault: true, inputModalities: ["text"] }] };
    if (method === "account/rateLimits/read") return {
      rateLimitsByLimitId: { codex: { primary: { usedPercent: 12, windowDurationMins: 300, resetsAt: 1_700_000_000 }, secondary: null, limitName: "codex" } },
      rateLimitResetCredits: { availableCount: 2 },
    };
    if (method === "thread/start") return { thread: { id: "thread-http" } };
    if (method === "turn/start") {
      const turnId = `turn-${++this.turnCount}`;
      if (this.turnCount === 1 && !this.toolRequestSent) {
        this.toolRequestSent = true;
        setImmediate(() => {
          for (const listener of this.requests) listener({ jsonrpc: "2.0", id: 91, method: "item/tool/call", params: { threadId: "thread-http", turnId, callId: "call-http", tool: "lookup", arguments: { q: "x" } } });
        });
      } else if (!this.holdCompletions) {
        setImmediate(() => {
          for (const listener of this.notifications) listener({ jsonrpc: "2.0", method: "turn/completed", params: { threadId: "thread-http", turnId, turn: { id: turnId, status: "completed" } } });
        });
      }
      return { turn: { id: turnId } };
    }
    if (method === "turn/interrupt") return { ok: true };
    if (method === "thread/compact/start") {
      setImmediate(() => {
        for (const listener of this.notifications) listener({ jsonrpc: "2.0", method: "turn/started", params: { threadId: "thread-http", turn: { id: "compact-turn", status: "inProgress" } } });
        if (this.holdCompaction) return;
        for (const listener of this.notifications) listener({ jsonrpc: "2.0", method: "turn/completed", params: { threadId: "thread-http", turn: { id: "compact-turn", status: "completed" } } });
      });
      return {};
    }
    return {};
  }

  emit(value: JsonRpcNotification): void { for (const listener of this.notifications) listener(value); }
}

test('flat live callback pair is registered under the caller owner before native admission', async () => {
  const transport=Object.assign(new FakeTransport(),{nativeToolDelegation:true,nativeRawToolCatalog:true});
  let admissions=0;
  const adapter=new OfficialAppServerResponsesAdapter(transport,{beforeAdmission:async()=>{admissions++;}});
  const service=new OfficialAppServerResponsesHttpService({ bearerToken: testToken, adapter});
  const base=await service.start();
  const tools=['wait','request_user_input'].map(name=>({type:'function',name,parameters:{type:'object'}}));
  const request={model:'gpt-6-astra',tools,input:'hello',metadata:{session_id:'local-regression'}};
  try {
    transport.toolRequestSent=true;
    const flatAccepted=await fetch(base+'/v1/responses',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(request)});
    const flatBody=await flatAccepted.text();
    assert.notEqual(flatAccepted.status,422,flatBody);
    assert.match(flatBody,/"status":"completed"/);
    assert.equal(admissions,1);
    assert.ok(transport.calls.some(call=>call.method==='thread/start'));
  } finally {await service.stop();}
});

test("completed legacy journals release execution closures and bound replay bytes without losing status", async () => {
  let now = 1000, sequence = 0, closes = 0;
  const adapter = { start: async () => {
    const id = `retention-${++sequence}`;
    const events = [{ type: "response.completed", response: { id, status: "completed", output: ["x".repeat(128 * 1024)] } }];
    return { threadId: "same-native-thread", turnId: id, nextEvent: async () => events.shift(), close: () => { closes++; } };
  } } as unknown as OfficialAppServerResponsesAdapter;
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter,
    legacyRetention: { now: () => now, maxBytes: 256 * 1024, maxRecords: 4, statusGraceMs: 1, sweepMs: 10 } });
  const base = await service.start();
  const retained = (service as any).legacyTurns as Map<string, any>;
  try {
    for (let i = 0; i < 40; i++) {
      now += 2;
      const admission = await fetch(base + "/codexpp/server-assistant/sessions/sync", { method: "POST",
        body: JSON.stringify({ targetModel: "gpt-test", context: { externalSessionId: "same-session", input: "next" } }) });
      assert.equal(admission.status, 200);
      const {turnId} = await admission.json();
      const events = await fetch(`${base}/codexpp/server-assistant/turns/${turnId}/events`);
      const body = await events.text();
      assert.match(body, /response.completed/);
      const status = await fetch(`${base}/codexpp/server-assistant/turns/${turnId}/status`);
      assert.equal(status.status, 200);
      assert.equal((await status.json()).bytes, Buffer.byteLength(body));
      const record = retained.get(turnId);
      assert.equal(record.turn, undefined);
      assert.equal(record.nextEvent, undefined);
      assert.equal(record.nativeCapture, undefined);
      assert.ok([...retained.values()].reduce((n, r) => n + (r.eventsExpired ? 0 : r.bytes), 0) <= 256 * 1024);
    }
    assert.ok(retained.size <= 4);
    const expired = [...retained.values()].find(r => r.eventsExpired);
    assert.ok(expired);
    assert.equal((await fetch(`${base}/codexpp/server-assistant/turns/${expired.turnId}/events`)).status, 410);
    assert.equal(closes, 0, "HTTP journal retirement must never cancel or close a native continuation");
    now += 31 * 60_000;
    await new Promise(resolve => setTimeout(resolve, 30));
    assert.equal(retained.size, 0, "idle services reclaim without another request");
  } finally { await service.stop(); }
});

test("retention protects open producers, readers and newly delivered status receipts", async () => {
  let now = 1000;
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter: new OfficialAppServerResponsesAdapter(new FakeTransport()),
    legacyRetention: { now: () => now, ttlMs: 100, maxBytes: 1, maxRecords: 1, statusGraceMs: 50, sweepMs: 10 } });
  const records = (service as any).legacyTurns as Map<string, any>;
  const make = (extra: object) => ({events: ["payload"], bytes: 7, waiters: new Set(), state: "completed", ...extra});
  const open = make({state: "open"});
  const collecting = make({}); // terminal observed, but producer/proof not settled
  const reader = make({settledAt: 0, deliveredAt: 0, readers: 1});
  const uncollected = make({settledAt: 1000});
  const delivered = make({settledAt: 1000, deliveredAt: 1000});
  records.set("open", open); records.set("proof", collecting); records.set("reader", reader);
  records.set("uncollected", uncollected); records.set("delivered", delivered);
  try {
    await new Promise(resolve => setTimeout(resolve, 25));
    assert.equal(records.size, 5);
    assert.deepEqual(open.events, ["payload"]); assert.deepEqual(collecting.events, ["payload"]);
    assert.deepEqual(reader.events, ["payload"]); assert.deepEqual(uncollected.events, ["payload"]);
    assert.deepEqual(delivered.events, []);
    now += 101;
    await new Promise(resolve => setTimeout(resolve, 25));
    assert.deepEqual([...records.keys()], ["open", "proof", "reader"]);
  } finally { await service.stop(); }
});

async function readUntil(reader: ReadableStreamDefaultReader<Uint8Array>, text: string): Promise<string> {
  const decoder = new TextDecoder();
  let output = "";
  while (!output.includes(text)) {
    const next = await reader.read();
    if (next.done) break;
    output += decoder.decode(next.value);
  }
  return output;
}

for (const legacy of [true, false]) {
  test(`large native image preserves bytes and terminal through ${legacy ? "legacy" : "Responses"} streaming`, { timeout: 15000 }, async () => {
    const transport = new FakeTransport();
    transport.toolRequestSent = true;
    transport.holdCompletions = true;
    const adapter = new OfficialAppServerResponsesAdapter(transport);
    const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter });
    const base = await service.start();
    const result = Buffer.alloc(1047778, 117).toString("base64");
    const expectedHash = createHash("sha256").update(result).digest("hex");
    const input = [{ type: "message", role: "user", content: "synthetic image transport regression" }];
    let turnId = "turn-1";
    try {
      let response: Response;
      if (legacy) {
        const admitted = await fetch(base + "/codexpp/server-assistant/sessions/sync", {
          method: "POST", headers: { "content-type": "application/json" },
          body: JSON.stringify({ targetModel: "gpt-test", executionMode: "raw", context: { externalSessionId: "large-image", input } }),
          signal: AbortSignal.timeout(10000),
        });
        assert.equal(admitted.status, 200);
        turnId = (await admitted.json() as { turnId: string }).turnId;
        response = await fetch(base + `/codexpp/server-assistant/turns/${turnId}/events?offset=0`, { signal: AbortSignal.timeout(10000) });
      } else {
        response = await fetch(base + "/v1/responses", {
          method: "POST", headers: { "content-type": "application/json" },
          body: JSON.stringify({ model: "gpt-test", stream: true, metadata: { session_id: "large-image" }, input }),
          signal: AbortSignal.timeout(10000),
        });
      }
      assert.equal(response.status, 200);
      assert.equal(response.headers.get("connection"), "close");
      // Consume the native Responses item, not the app-server UI projection.
      transport.emit({ method: "rawResponseItem/completed", params: { threadId: "thread-http", turnId,
        item: { type: "image_generation_call", id: "ig_large-image-item", status: "completed", result } } });
      const reader = response.body!.getReader();
      const chunks: Uint8Array[] = [];
      let imageCompletedBeforeTurn = false;
      for (;;) {
        const part = await reader.read();
        if (part.done) break;
        chunks.push(part.value);
        // The real native image tool finishes before its follow-up model turn.
        // Do not let turn/completed accidentally flush an otherwise held image.
        if (!imageCompletedBeforeTurn) {
          const received = Buffer.concat(chunks).toString("utf8");
          const doneStart = received.indexOf("event: response.output_item.done\n");
          const doneEnd = doneStart < 0 ? -1 : received.indexOf("\n\n", doneStart);
          if (doneEnd >= 0) {
            const done = JSON.parse(received.slice(doneStart, doneEnd).split("\ndata: ")[1]);
            assert.equal(done.item.type, "image_generation_call");
            assert.equal(createHash("sha256").update(done.item.result).digest("hex"), expectedHash);
            imageCompletedBeforeTurn = true;
            transport.emit({ method: "turn/completed", params: { threadId: "thread-http", turnId, turn: { id: turnId, status: "completed" } } });
          }
        }
        // Exercise a real socket with a slow consumer and payload above its
        // writable high-water mark, including the terminal's repeated output.
        await new Promise(resolve => setTimeout(resolve, 2));
      }
      const events = Buffer.concat(chunks).toString("utf8").split("\n")
        .filter(line => line.startsWith("data: ")).map(line => JSON.parse(line.slice(6)));
      assert.ok(events.every(event => !event.type.startsWith("app_server.")));
      assert.equal(imageCompletedBeforeTurn, true);
      const imageDone = events.filter(event => event.type === "response.output_item.done" && event.item.type === "image_generation_call");
      assert.equal(imageDone.length, 1);
      assert.equal(createHash("sha256").update(imageDone[0].item.result).digest("hex"), expectedHash);
      const terminals = events.filter(event => event.type === "response.completed");
      assert.equal(terminals.length, 1);
      assert.equal(terminals[0].response.output[0].result, result);
      assert.equal(transport.calls.filter(call => call.method === "turn/start").length, 1);
    } finally {
      await service.stop();
    }
  });
}

test("isolated Responses HTTP edge emits official-shaped SSE", async () => {
  const transport = new FakeTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter});
  const base = await service.start();
  try {
    const health = await fetch(`${base}/health`, { headers: { authorization: testAuthorization } });
    assert.equal(health.status, 200);
    const response = await fetch(`${base}/v1/responses`, {
      method: "POST",
      headers: { authorization: testAuthorization, "content-type": "application/json" },
      body: JSON.stringify({ stream: true, model: "gpt-test", metadata: { session_id: "http-session" }, input: [{ type: "message", role: "user", content: "hello" }] }),
    });
    assert.equal(response.status, 200);
    const reader = response.body!.getReader();
    const text = await readUntil(reader, "response.function_call_arguments.done");
    assert.match(text, /event: response\.function_call_arguments\.done/u);
    const control = await fetch(`${base}/control/server-request`, { method: "POST", headers: { authorization: testAuthorization, "content-type": "application/json" }, body: JSON.stringify({ session_id: "http-session", request_id: 91, result: { success: true, contentItems: [{ type: "inputText", text: "tool result" }] } }) });
    assert.equal(control.status, 200);
    assert.equal(transport.serverResponses[0]?.id, 91);
    await reader.cancel();
  } finally {
    await service.stop();
  }
});

test("legacy sync, event stream and status keep the installed request contract on the native adapter", async () => {
  const transport = new FakeTransport(); transport.toolRequestSent = true;
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter});
  const base = await service.start();
  try {
    const admission = await fetch(base + "/codexpp/server-assistant/sessions/sync", {
      method: "POST", headers: { "content-type": "application/json" },
      body: JSON.stringify({ targetModel: "gpt-test", executionMode: "raw", context: {
        externalSessionId: "legacy-session", input: [{ type: "message", role: "user", content: "exact input" }],
      } }),
    });
    assert.equal(admission.status, 200);
    const receipt = await admission.json() as { externalSessionId: string; threadId: string; turnId: string; status: string };
    assert.equal(receipt.externalSessionId, "legacy-session"); assert.equal(receipt.status, "accepted");
    const events = await fetch(base + `/codexpp/server-assistant/turns/${receipt.turnId}/events?offset=0`);
    assert.equal(events.status, 200); assert.match(await events.text(), /event: response\.completed/);
    const status = await fetch(base + `/codexpp/server-assistant/turns/${receipt.turnId}/status`);
    assert.equal(status.status, 200); assert.equal((await status.json()).state, "completed");
    assert.equal(transport.calls.filter(call => call.method === "turn/start").length, 1);
  } finally { await service.stop(); }
});

test("closing the admission receipt does not cancel a queued legacy turn", async () => {
  let release!: () => void;
  const ready = new Promise<void>(resolve => { release = resolve; });
  let signalAborted = false;
  const adapter = {
    start: async (_request: unknown, _native: unknown, signal: AbortSignal) => {
      signal.addEventListener("abort", () => { signalAborted = true; }, { once: true });
      await ready;
      return { threadId: "queued-thread", turnId: "queued-turn", nextEvent: async () => undefined };
    },
  } as unknown as OfficialAppServerResponsesAdapter;
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter });
  const base = await service.start();
  try {
    const request = httpRequest(new URL("/codexpp/server-assistant/sessions/sync", base), {
      method: "POST", headers: { authorization: testAuthorization, "content-type": "application/json", "content-length": "2" },
    });
    request.on("error", () => {});
    request.end("{}", () => request.destroy());
    await new Promise(resolve => setImmediate(resolve));
    release();
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(signalAborted, false);
  } finally {
    await service.stop();
  }
});

test("legacy status verifies exact stream identity and bytes after a proxy drops trailers", async () => {
  const transport = new FakeTransport(); transport.toolRequestSent = true;
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter: new OfficialAppServerResponsesAdapter(transport) });
  const upstream = await service.start();
  const proxy = createServer((request, response) => {
    const forwarded = httpRequest(new URL(request.url ?? "/", upstream), { method: request.method,
      headers: { ...request.headers, host: new URL(upstream).host } }, incoming => {
      const headers = { ...incoming.headers }; delete headers.trailer;
      response.writeHead(incoming.statusCode ?? 502, headers);
      incoming.pipe(response); // Deliberately do not forward incoming.trailers.
    });
    forwarded.on("error", () => { response.writeHead(502); response.end(); });
    request.pipe(forwarded);
  });
  await new Promise<void>(resolve => proxy.listen(0, "127.0.0.1", resolve));
  const address = proxy.address(); assert.ok(address && typeof address !== "string");
  const base = `http://127.0.0.1:${address.port}`;
  try {
    const admission = await fetch(base + "/codexpp/server-assistant/sessions/sync", {
      method: "POST", headers: { "content-type": "application/json" },
      body: JSON.stringify({ targetModel: "gpt-test", executionMode: "raw", context: {
        externalSessionId: "trailerless-session", input: [{ type: "message", role: "user", content: "exact input" }],
      } }),
    });
    assert.equal(admission.status, 200);
    const receipt = await admission.json() as { turnId: string };
    const events = await fetch(base + `/codexpp/server-assistant/turns/${receipt.turnId}/events?offset=0`);
    assert.equal(events.status, 200); assert.equal(events.headers.get("trailer"), null);
    const runId = events.headers.get("X-Codexpp-Raw-Run-Id"); assert.equal(runId, receipt.turnId);
    const bytes = Buffer.from(await events.arrayBuffer());
    assert.match(bytes.toString(), /event: response\.completed/);
    const status = await fetch(base + `/codexpp/server-assistant/turns/${receipt.turnId}/status`);
    assert.equal(status.status, 200);
    const snapshot = await status.json();
    // These are the existing CPA VerifyReplyCommit fallback joins. The header
    // must bind a nonempty runId before /status may authorize the held terminal.
    assert.ok(runId); assert.equal(snapshot.runId, runId); assert.equal(snapshot.turnId, receipt.turnId);
    assert.equal(snapshot.bytes, bytes.length); assert.equal(snapshot.state, "completed");
    assert.equal(transport.calls.filter(call => call.method === "turn/start").length, 1);
  } finally {
    proxy.closeAllConnections(); await new Promise<void>((resolve, reject) => proxy.close(error => error ? reject(error) : resolve()));
    await service.stop();
  }
});

test("legacy manual compaction timeout is an error and interrupts the matching native turn", async () => {
  const transport = new FakeTransport(); transport.toolRequestSent = true; transport.holdCompaction = true;
  const adapter = new OfficialAppServerResponsesAdapter(transport, { compactionTimeoutMs: 1000 });
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter });
  const base = await service.start();
  try {
    await fetch(base + "/v1/responses", { method: "POST", headers: { "content-type": "application/json" },
      body: JSON.stringify({ metadata: { session_id: "timeout-session" }, input: [{ type: "message", role: "user", content: "seed" }] }) });
    const response = await fetch(base + "/control/compact", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ session_id: "timeout-session" }) });
    assert.equal(response.status, 409); assert.match((await response.json()).error, /compaction_timeout/);
    assert.deepEqual(transport.calls.at(-1), { method: "turn/interrupt", params: { threadId: "thread-http", turnId: "compact-turn" } });
  } finally { await service.stop(); }
});

test("switching the service keeps large legacy and Responses bodies above the former 4 MiB default", async () => {
  for (const legacy of [true, false]) {
    const transport = new FakeTransport(); transport.toolRequestSent = true;
    const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter: new OfficialAppServerResponsesAdapter(transport) });
    const base = await service.start(), text = "large exact history ".repeat(240_000);
    try {
      const context = { externalSessionId: "large-session", metadata: { session_id: "large-session" }, model: "gpt-test",
        input: [{ type: "message", role: "user", content: text }] };
      const body = JSON.stringify(legacy ? { context, executionMode: "raw" } : context);
      assert.ok(Buffer.byteLength(body) > 4 * 1024 * 1024);
      const response = await fetch(base + (legacy ? "/codexpp/server-assistant/sessions/sync" : "/v1/responses"), {
        method: "POST", headers: { "content-type": "application/json" }, body,
      });
      assert.equal(response.status, 200); await response.json();
      assert.equal(transport.calls.filter(call => call.method === "turn/start").length, 1);
    } finally { await service.stop(); }
  }
});

test("tool receipt does not consume the original stream", async () => {
  const transport = new FakeTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter});
  const base = await service.start();
  const headers = { authorization: testAuthorization, "content-type": "application/json" };
  try {
    const stream = await fetch(`${base}/v1/responses`, { method: "POST", headers, body: JSON.stringify({ stream: true, metadata: { session_id: "tool-session" }, input: [{ type: "message", role: "user", content: "call" }] }) });
    const reader = stream.body!.getReader();
    const first = await readUntil(reader, "response.function_call_arguments.done");
    const createdLine = first.split("\n").find(line => line.startsWith("data: {") && line.includes('"response.created"'));
    const responseId = createdLine ? (JSON.parse(createdLine.slice(6)) as { response_id: string }).response_id : undefined;
    assert.ok(responseId);
    const receipt = await fetch(`${base}/v1/responses`, { method: "POST", headers, body: JSON.stringify({ stream: true, previous_response_id: responseId, input: [{ type: "function_call_output", call_id: "call-http", output: "ok" }] }) });
    assert.equal(receipt.status, 200);
    assert.equal((await receipt.json()).status, "in_progress");
    const rest = await readUntil(reader, "event: response.completed");
    assert.match(rest, /event: response\.completed/u);
    await reader.cancel();
  } finally {
    await service.stop();
  }
});

test("official compaction uses thread/compact/start and occupies the session FIFO", async () => {
  const transport = new FakeTransport();
  transport.toolRequestSent = true;
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter});
  const base = await service.start();
  const headers = { authorization: testAuthorization, "content-type": "application/json" };
  try {
    const seed = await fetch(`${base}/v1/responses`, {
      method: "POST", headers,
      body: JSON.stringify({ metadata: { session_id: "compact-session" }, input: [{ type: "message", role: "user", content: "seed" }] }),
    });
    assert.equal(seed.status, 200);
    const compact = await fetch(`${base}/control/compact`, {
      method: "POST", headers,
      body: JSON.stringify({ session_id: "compact-session" }),
    });
    assert.equal(compact.status, 200);
    assert.deepEqual((await compact.json()).result, {});
    assert.deepEqual(transport.calls.at(-1), { method: "thread/compact/start", params: { threadId: "thread-http" } });
  } finally {
    await service.stop();
  }
});

test("HTTP edge returns 429 when one session already has 16 active-or-queued requests", async () => {
  const transport = new FakeTransport();
  transport.toolRequestSent = true;
  transport.holdCompletions = true;
  const adapter = new OfficialAppServerResponsesAdapter(transport, { externalSessionId: "http-queue-limit" });
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter});
  const base = await service.start();
  const headers = { authorization: testAuthorization, "content-type": "application/json" };
  const turns = [await adapter.start({ input: [{ type: "message", role: "user", content: "request-1" }] })];
  const queued = Array.from({ length: 15 }, (_, index) => adapter.start({ input: [{ type: "message", role: "user", content: `request-${index + 2}` }] }));
  try {
    const overflow = await fetch(`${base}/v1/responses`, {
      method: "POST", headers,
      body: JSON.stringify({ metadata: { session_id: "http-queue-limit" }, input: [{ type: "message", role: "user", content: "request-17" }] }),
    });
    assert.equal(overflow.status, 429);
    assert.deepEqual(await overflow.json(), { error: "official_app_server_session_queue_full" });
  } finally {
    for (const pending of queued) {
      turns.at(-1)!.close();
      turns.push(await pending);
    }
    for (const turn of turns) turn.close();
    await service.stop();
  }
});

test("legacy server-assistant account routes preserve models and quota response shapes", async () => {
  const transport = new FakeTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, { accountOwner: "owner-digest" });
  const token = testToken;
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter});
  const base = await service.start();
  try {
    const headers = { authorization: `Bearer ${token}` };
    const models = await fetch(`${base}/codexpp/server-assistant/account/models`, { headers });
    assert.equal(models.status, 200);
    assert.equal(models.headers.get("content-type"), "application/json; charset=utf-8");
    assert.equal(models.headers.get("cache-control"), "no-store");
    const modelBody = await models.json() as Record<string, any>;
    assert.equal(modelBody.source, "server_assistant_native");
    assert.deepEqual(modelBody.account, { owner: "owner-digest", type: "chatgpt", plan_type: "pro", email_masked: "al***@example.com" });
    assert.equal(typeof modelBody.fetched_at, "string");
    assert.deepEqual(modelBody.models, [{ id: "gpt-test", display_name: "GPT Test", owned_by: "openai", type: "codex", hidden: false, is_default: true, input_modalities: ["text"] }]);
    const quota = await fetch(`${base}/codexpp/server-assistant/account/quota`, { headers });
    assert.equal(quota.status, 200);
    const quotaBody = await quota.json() as Record<string, any>;
    assert.equal(quotaBody.account.owner, "owner-digest");
    assert.equal(quotaBody.rate_limit.primary_window.used_percent, 12);
    assert.equal(quotaBody.rate_limit.primary_window.limit_window_seconds, 18_000);
    assert.deepEqual(transport.calls.filter(call => call.method === "account/read").length, 2);
    const unauthenticated = await globalThis.fetch(`${base}/codexpp/server-assistant/account/quota`);
    assert.equal(unauthenticated.status, 403);
    const legacyToken = await globalThis.fetch(`${base}/codexpp/server-assistant/account/quota`, { headers: { authorization: "Bearer wrong" } });
    assert.equal(legacyToken.status, 403);
  } finally {
    await service.stop();
  }
});

test("account routes require a stable authenticated owner and do not invent quota data", async () => {
  const transport = new FakeTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const token = testToken;
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter});
  const base = await service.start();
  try {
    const response = await fetch(`${base}/codexpp/server-assistant/account/quota`, { headers: { authorization: `Bearer ${token}` } });
    assert.equal(response.status, 503);
    assert.equal((await response.json() as any).error.code, "official_account_identity_unavailable");
  } finally {
    await service.stop();
  }
});
