export const MODEL_ROUTE_NOTICE = "codexpp.model_route.v1";
export const MODEL_ROUTE_STATE = "codexpp:model-route-state";
const SMART_STREAM_ACTIVITY_EVENT = "event: codexpp.smart_stream.activity";
export interface ModelRouteNotice {
  type: typeof MODEL_ROUTE_NOTICE; version: 1; request_id: string;
  requested_model: string; actual_model: string; stage_index: number;
  kind: "original" | "fallback" | "configured_prepend" | "configured_entry";
  reason: "" | "rate_limit" | "upstream_failure" | "channel_unavailable" | "configured_order";
  retry_at: number;
}
export function parseModelRouteNotice(value: unknown): ModelRouteNotice | null {
  const n = value as ModelRouteNotice;
  const text = (s: unknown) => typeof s === "string" && s.length > 0 && s.length <= 512 && !/[\x00-\x1f\x7f]/.test(s);
  if (!n || n.type !== MODEL_ROUTE_NOTICE || n.version !== 1 || !text(n.request_id)
    || !text(n.requested_model) || !text(n.actual_model) || !Number.isInteger(n.stage_index) || n.stage_index < 0 || n.stage_index > 16
    || !["original", "fallback", "configured_prepend", "configured_entry"].includes(n.kind)
    || !["", "rate_limit", "upstream_failure", "channel_unavailable", "configured_order"].includes(n.reason)
    || !Number.isSafeInteger(n.retry_at) || n.retry_at < 0) return null;
  return n;
}
export function modelRouteNoticeText(n: ModelRouteNotice, _now = Date.now()): string {
  if (n.kind === "original") return "";
  if (n.kind === "configured_entry") return `您选择的是【${n.requested_model}】，本次入口对应的实际模型是【${n.actual_model}】。`;
  if (n.kind === "configured_prepend") return `您选择的是【${n.requested_model}】，按已配置的优先渠道，本次实际使用【${n.actual_model}】。`;
  const reason = n.reason === "rate_limit" ? "偶遇限流，" : n.reason === "channel_unavailable" ? "当前渠道不可用，" : n.reason === "upstream_failure" ? "上游调用出现故障，" : "";
  return `${reason}为保持任务持续稳定，模型已从【${modelRouteDisplayName(n.requested_model)}】暂时回退为【${modelRouteDisplayName(n.actual_model)}】。当前启用了智能回退，可在设置 → 智能调度中关闭。`;
}

function modelRouteDisplayName(model: string): string {
  return model.replace(/^gpt-(\d+(?:\.\d+)?)-(astra|luna|sol)$/i,
    (_match, version: string, family: string) => `GPT-${version} ${family[0].toUpperCase()}${family.slice(1).toLowerCase()}`);
}

/** The request snapshot owns user intent; a route notice owns only execution metadata. */
export function bindModelRouteNoticeToRequest(n: ModelRouteNotice, requestedModel: string): ModelRouteNotice {
  return { ...n, requested_model: requestedModel };
}

// Run only after smart-stream commit decoding, and only for our authenticated
// aiopentool relay. Consume the sideband locally; never put it in model history.
export function observeModelRouteResponse(response: Response, receive: (n: ModelRouteNotice) => void): Response {
  if (!response.ok || !response.body || !/text\/event-stream/i.test(response.headers.get("content-type") ?? "")) return response;
  const reader = response.body.getReader();
  let pending = Buffer.alloc(0);
  let passthrough = false;
  const body = new ReadableStream<Uint8Array>({
    async pull(controller) {
      try {
        for (;;) {
          const next = await reader.read();
          if (next.done) { if (pending.length) controller.enqueue(pending); controller.close(); reader.releaseLock(); return; }
          if (passthrough) { controller.enqueue(next.value); return; }
          pending = Buffer.concat([pending, next.value]);
          // Status precedes provider output. Do not impose a new frame-size
          // limit or per-token JSON parsing cost on ordinary content/tools.
          const firstLine = pending.indexOf("\n");
          const firstText = firstLine >= 0 ? pending.subarray(0, firstLine).toString("utf8").trimEnd() : "";
          if (firstLine >= 0 && firstText && !firstText.startsWith(":") && firstText !== `event: ${MODEL_ROUTE_NOTICE}` && firstText !== SMART_STREAM_ACTIVITY_EVENT) {
            controller.enqueue(pending); pending = Buffer.alloc(0); passthrough = true; return;
          }
          let emitted = false;
          for (;;) {
            const lf = pending.indexOf("\n\n"), crlf = pending.indexOf("\r\n\r\n");
            const end = lf < 0 ? crlf : crlf < 0 ? lf : Math.min(lf, crlf);
            if (end < 0) break;
            const length = end + (end === crlf ? 4 : 2);
            const frame = pending.subarray(0, length); pending = pending.subarray(length);
            const lines = frame.toString("utf8").split(/\r?\n/);
            if (lines.some(line => line === `event: ${MODEL_ROUTE_NOTICE}`)) {
              try { const notice = parseModelRouteNotice(JSON.parse(lines.filter(l => l.startsWith("data:")).map(l => l.slice(5).trimStart()).join("\n"))); if (notice) receive(notice); } catch { /* Malformed status cannot fail a model turn. */ }
            } else {
              controller.enqueue(frame); emitted = true;
              // Smart-stream activity precedes the committed provider attempt.
              // Preserve it for the CLI idle deadline, but keep looking for the
              // route notice in the eventual committed body after any resets.
              passthrough = !lines.includes(SMART_STREAM_ACTIVITY_EVENT)
                && lines.some(line => line.startsWith("data:") || line.startsWith("event:"));
            }
            if (passthrough) { if (pending.length) controller.enqueue(pending); pending = Buffer.alloc(0); break; }
          }
          if (pending.length > 16 * 1024) { controller.enqueue(pending); pending = Buffer.alloc(0); passthrough = true; return; }
          if (emitted) return;
        }
      } catch (error) { await reader.cancel(error).catch(() => undefined); controller.error(error); }
    },
    async cancel(reason) { await reader.cancel(reason); },
  });
  const headers = new Headers(response.headers); headers.delete("content-length");
  return new Response(body, { status: response.status, statusText: response.statusText, headers });
}
