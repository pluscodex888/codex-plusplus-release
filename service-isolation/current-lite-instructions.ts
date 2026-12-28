import { OFFICIAL_CLI_PROFILE } from './official-cli-profile.js';

export interface CurrentInstructionConfig { baseInstructions: string }
type Json = Record<string, unknown>;
const object = (v: unknown): v is Json => !!v && typeof v === 'object' && !Array.isArray(v);

/** Responses Lite encodes current instructions in its leading developer
 * messages and leaves the root instructions empty. Give those messages to
 * the official thread configuration, which survives native compaction.
 * Never infer instructions from old messages after the first non-prefix item.
 * Only the first, single-part model template moves. User custom instructions
 * and every later developer item keep their original history path and bytes.
 */
export function currentLiteInstructions(request: Json, cliVersion = OFFICIAL_CLI_PROFILE.cliVersion):
  { config: CurrentInstructionConfig; indexes: number[] } | undefined {
  if (cliVersion !== '0.169.0-alpha.11.1' || request.instructions !== '' || !Array.isArray(request.input)) return;
  const input = request.input, directory = input[0];
  if (!object(directory) || directory.type !== 'additional_tools' || directory.role !== 'developer' || !Array.isArray(directory.tools)) return;
  const item = input[1];
  if (!object(item) || item.type !== 'message' || item.role !== 'developer'
    || Object.keys(item).some(k => !['type', 'id', 'role', 'content', 'internal_chat_message_metadata_passthrough'].includes(k))
    || !Array.isArray(item.content) || item.content.length !== 1) return;
  const part = item.content[0];
  if (!object(part) || part.type !== 'input_text' || typeof part.text !== 'string'
    || Object.keys(part).some(k => !['type', 'text'].includes(k))) return;
  return { config: { baseInstructions: part.text }, indexes: [1] };
}
