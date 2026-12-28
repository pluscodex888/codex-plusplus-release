import { OFFICIAL_CLI_PROFILE } from './official-cli-profile.js';

/** Only the leading developer directory of a full Lite request can supply
 * current configuration. Every later directory belongs to the input history. */
export function leadingLiteToolCatalog(request: Record<string, unknown>,
  cliVersion: string = OFFICIAL_CLI_PROFILE.cliVersion): { tools: unknown[]; consume: boolean } | undefined {
  if (Object.hasOwn(request, 'tools') || request.previous_response_id != null || request.previousResponseId != null
    || cliVersion !== '0.169.0-alpha.11.1') return;
  const input = request.input;
  if (!Array.isArray(input)) return;
  const first = input[0];
  if (!first || typeof first !== 'object' || first.type !== 'additional_tools'
    || first.role !== 'developer' || !Array.isArray(first.tools)) return;
  // A registration can carry the tools, but not an item's opaque metadata.
  // Keep such items available to history processing in their original form.
  const consume = Object.keys(first).every(key =>
    ['type', 'role', 'id', 'tools'].includes(key));
  return { tools: first.tools, consume };
}

export function currentLiteToolCatalog(request: Record<string, unknown>, cliVersion?: string): unknown {
  return leadingLiteToolCatalog(request, cliVersion)?.tools ?? request.tools;
}

// These two callbacks may be supplied by the client or by the CLI. A flat
// pair carries no owner, so matching their schemas cannot authorize local
// execution. Names inside a caller-supplied namespace have a distinct identity.
function flatFunctionName(tool: {type?: unknown; name?: unknown; function?: {name?: unknown}} | null): unknown {
  return tool?.type === 'function' ? tool.name ?? tool.function?.name : undefined;
}

export function hasUnscopedCallbackPair(tools: unknown): boolean {
  if (!Array.isArray(tools)) return false;
  let wait = false, userInput = false;
  for (const tool of tools) {
    const name = flatFunctionName(tool);
    if (name === 'wait') wait = true;
    if (name === 'request_user_input') userInput = true;
    if (wait && userInput) return true;
  }
  return false;
}

export class LiteCallbackCatalogError extends Error {
  readonly statusCode = 422;
  readonly code = 'official_app_server_unscoped_callbacks_unsupported';
  readonly generation_outcome = 'not_started';
  constructor(readonly param: string) {
    super('Cannot register the unscoped wait and request_user_input callbacks without changing their owner.');
  }
  get clientError() {
    return {
      type: 'invalid_request_error', code: this.code, message: this.message, param: this.param,
      server_assistant: {
        family: 'server_assistant_failure', code: this.code, stage: 'admission',
        generation_outcome: this.generation_outcome,
      },
    };
  }
}

/** Normalize the delivery copy before admission. A historical declaration
 * cannot replace the current tool contract or change who receives a result. */
export function prepareLiteIngress(request: Record<string, unknown>): Record<string, unknown> {
  const leading = leadingLiteToolCatalog(request);
  const leadingFlatCallbacks = leading && hasUnscopedCallbackPair(leading.tools);
  const input = request.input;
  if (!Array.isArray(input)) {
    return leadingFlatCallbacks && request.tools === undefined
      ? { ...request, tools: structuredClone(leading.tools) } : request;
  }
  const promoteLeadingCallbacks = !!leadingFlatCallbacks && input.length > 1;
  let normalized: unknown[] | undefined;
  for (let i = 0; i < input.length; i++) {
    const item = input[i];
    if (item?.type !== 'additional_tools' || !hasUnscopedCallbackPair(item.tools)) continue;
    // Keep independently scoped declarations, item identity and later references.
    // An empty historical addition declares no tools. Current permissions come
    // from the separate active catalog validated above.
    const tools = (item.tools as Array<{type?: string; name?: string} | null>).filter(tool => {
      const name = flatFunctionName(tool);
      return name !== 'wait' && name !== 'request_user_input' && !(tool?.type === 'custom' && tool.name === 'exec')
        && tool?.type !== 'web_search' && tool?.type !== 'web_search_preview';
    });
    normalized ??= input.slice();
    normalized[i] = { ...item, tools };
  }
  if (!normalized && !promoteLeadingCallbacks) return request;
  return {
    ...request,
    ...(request.tools === undefined && promoteLeadingCallbacks ? { tools: structuredClone(leading.tools) } : {}),
    ...(normalized ? { input: normalized } : {}),
  };
}
