/** Extract only local transport failure metadata; never persist raw stderr/headers. */
export function nativeTransportDiagnostic(line: string): Record<string, unknown> | undefined {
  if (line.length > 65536) return undefined;
  const text = line.replace(/\x1b\[[0-9;]*m/gu, "");
  let code: string;
  if (text.includes("Turn error: stream disconnected before completion: idle timeout waiting for SSE")) code = "native_sse_idle_timeout";
  else if (text.includes("Turn error: stream disconnected before completion: error sending request")) code = "native_http_send_failed";
  else return undefined;
  const uuid = "([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})";
  const threadId = new RegExp(`(?:thread_id|thread\\.id|conversation\\.id)=["']?${uuid}`, "u").exec(text)?.[1];
  const turnId = new RegExp(`(?:turn_id|turn\\.id)=["']?${uuid}`, "u").exec(text)?.[1];
  if (!threadId || !turnId) return undefined;
  const hints = ["ECONNRESET","ECONNREFUSED","ETIMEDOUT","ENOTFOUND","EAI_AGAIN","EPIPE",
    "connection reset","connection refused","certificate verify failed","invalid peer certificate","tls handshake"]
    .filter(value=>text.toLowerCase().includes(value.toLowerCase()));
  const osErrors=[...text.matchAll(/\bos error (\d{1,6})\b/gu)].slice(0,4).map(m=>Number(m[1]));
  return {schema:"assistant-native-transport/v1",event:"native_transport_failed",code,threadId,turnId,
    ...(hints.length?{networkHints:hints}:{}),...(osErrors.length?{osErrors}:{})};
}
