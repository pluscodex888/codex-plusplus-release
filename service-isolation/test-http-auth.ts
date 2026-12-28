import { randomBytes } from "node:crypto";
export const testToken = randomBytes(32).toString("hex");
export const testAuthorization = "Bearer " + testToken;
export async function authenticatedFetch(url: string | URL, init: RequestInit = {}) {
  const target = new URL(url);
  if (target.hostname !== "127.0.0.1" || target.protocol !== "http:") throw new Error("Test requires a local mock service");
  const headers = new Headers(init.headers);
  if (!headers.has("authorization")) headers.set("authorization", testAuthorization);
  return globalThis.fetch(target, { ...init, redirect: "error", headers });
}
