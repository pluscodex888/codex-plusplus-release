import { OFFICIAL_CLI_PROFILE } from './official-cli-profile.js';
type Json = Record<string, unknown>;
const object = (v: unknown): v is Json => v !== null && typeof v === "object" && !Array.isArray(v);
export const ASSISTANT_NO_RETRY_PROVIDER = "assistant_no_retry";
export type AssistantResponsesTransport = "websocket" | "http";
export function assistantResponsesTransport(value?: string): AssistantResponsesTransport {
  if (value === undefined || value === "" || value === "websocket") return "websocket";
  if (value === "http") return "http";
  throw new Error("assistant_responses_transport_invalid");
}
// The branch's pinned official EXE reports this Cargo version. Preserve the
// built-in provider's headers, auth and capabilities under a local config ID.
// This official version ignores overrides to the built-in "openai" entry.
export function withoutAutomaticRetries(params: Json, transport: AssistantResponsesTransport = "websocket", useCliHeaders = false): Json {
  const config = object(params.config) ? params.config : {};
  const providers = object(config.model_providers) ? config.model_providers : {};
  return { ...params, modelProvider: ASSISTANT_NO_RETRY_PROVIDER, config: {
    ...config,
    model_provider: ASSISTANT_NO_RETRY_PROVIDER,
    features: { ...(object(config.features) ? config.features : {}), unbounded_connection_retries: false },
    "features.unbounded_connection_retries": false,
    model_providers: { ...providers, [ASSISTANT_NO_RETRY_PROVIDER]: {
      name: "OpenAI",
      base_url: typeof config.openai_base_url === "string" ? config.openai_base_url : "https://chatgpt.com/backend-api/codex",
      wire_api: "responses",
      requires_openai_auth: true,
      supports_standalone_web_search: true,
      ...(useCliHeaders ? {} : {
        include_internal_metadata: true,
        http_headers: { version: OFFICIAL_CLI_PROFILE.cliVersion },
        env_http_headers: { "OpenAI-Organization": "OPENAI_ORGANIZATION", "OpenAI-Project": "OPENAI_PROJECT" },
      }),
      request_max_retries: 0,
      stream_max_retries: 0,
      // The actual DLL must confirm the WS no-redelivery fence before any
      // thread is created. HTTP remains an explicit comparison mode.
      supports_websockets: transport === "websocket",
    }},
  }};
}
