// Fixed bridge methods are shared with answergata and the credential-owning Go sidecar.
export function routingBridgeRequest(path: string, method: string, body: Buffer) {
  const prefix = "/answer/api/v1/cli-routing/";
  if (!path.startsWith(prefix)) return null;
  const url = new URL(path, "http://loopback.invalid");
  const operation = url.pathname.slice(prefix.length);
  const methods: Record<string, number> = { "GET capabilities":70, "GET me/level":71, "GET channels":72, "POST sessions/register":73, "POST sessions/restore":76, "GET events":77 };
  let rpc = methods[`${method} ${operation}`];
  let sessionID = "";
  const parts = operation.split("/");
  if (parts.length === 3 && parts[0] === "sessions") {
    sessionID = decodeURIComponent(parts[1]);
    if (!sessionID || Buffer.byteLength(sessionID) > 128 || /[/\\?#\0\r\n]/.test(sessionID)) throw new Error("INVALID_SESSION_ID");
    if (method === "GET" && parts[2] === "options") rpc = 74;
    if (method === "POST" && parts[2] === "admissions") rpc = 75;
  }
  if (!rpc || url.hash) throw new Error("INVALID_ROUTING_OPERATION");
  const query: Record<string,string> = {};
  for (const [key, value] of url.searchParams) {
    if (rpc !== 77 || !["cursor", "limit"].includes(key) || key in query) throw new Error("INVALID_ROUTING_QUERY");
    query[key] = value;
  }
  if (body.length > 512*1024 || method === "GET" && body.length) throw new Error("INVALID_ROUTING_BODY");
  const payload = method === "GET" ? null : JSON.parse(body.toString("utf8"));
  if (rpc === 73) {
    sessionID = payload?.session_id;
    if (typeof sessionID !== "string" || !sessionID || Buffer.byteLength(sessionID) > 128 || /[/\\?#\0\r\n]/.test(sessionID)) throw new Error("INVALID_SESSION_ID");
  }
  return { rpc, body: Buffer.from(JSON.stringify({session_id: sessionID, query, payload})) };
}
