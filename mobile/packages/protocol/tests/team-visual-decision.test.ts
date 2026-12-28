import { describe, expect, it } from 'vitest';
import fixture from './fixtures/team-visual-decision.json';
import {
  TEAM_VISUAL_DECISION_ACTIONS, TeamVisualDecisionRequestSchemas, TeamVisualDecisionResponseSchemas,
  TeamVisualDecideInputSchema, TeamVisualRevokeInputSchema, TeamVisualDecisionRecordSchema,
} from '../src/team-visual-decision.js';
import { parseTeamVisualDecisionJSON, parseTeamVisualReviewJSON, TEAM_VISUAL_REVIEW_ACTIONS } from '../src/team-visual-review.js';
import { decodeUtf8Strict, encodeUtf8 } from '../src/utf8.js';

type Action = keyof typeof TeamVisualDecisionRequestSchemas;
type ObjectValue = Record<string, unknown>;
const actions = [
  'team.visual_review.prepare_decision', 'team.visual_review.decide',
  'team.visual_review.decision_get', 'team.visual_review.decision_lookup',
  'team.visual_review.prepare_revoke', 'team.visual_review.revoke',
] as const;
const example = (name: string): ObjectValue => {
  const row = fixture.cases.find(value => value.name === name);
  if (!row) throw new Error(`missing golden: ${name}`);
  return JSON.parse(row.raw) as ObjectValue;
};
const schemaFor = (action: string, direction: string) => {
  if (!actions.includes(action as Action)) throw new Error('unknown golden action');
  if (direction === 'request') return TeamVisualDecisionRequestSchemas[action as Action];
  if (direction === 'response') return TeamVisualDecisionResponseSchemas[action as Action];
  throw new Error('unknown golden direction');
};

describe('dedicated mobile visual decision wire golden', () => {
  it('defines six distinct contracts while preserving the five display contracts', () => {
    expect(TEAM_VISUAL_DECISION_ACTIONS).toEqual(actions);
    expect(Object.keys(TeamVisualDecisionRequestSchemas)).toEqual(actions);
    expect(Object.keys(TeamVisualDecisionResponseSchemas)).toEqual(actions);
    expect(TEAM_VISUAL_REVIEW_ACTIONS).toEqual([
      'team.visual_review.list', 'team.visual_review.open', 'team.visual_review.image_access',
      'team.visual_review.displayed', 'team.visual_review.close',
    ]);
    expect(new Set(fixture.cases.map(row => row.name)).size).toBe(fixture.cases.length);
    for (const action of actions) for (const direction of ['request', 'response']) {
      expect(fixture.cases.some(row => row.action === action && row.direction === direction && row.valid)).toBe(true);
      expect(fixture.cases.some(row => row.action === action && row.direction === direction && !row.valid)).toBe(true);
    }
  });

  // The raw JSON is the cross-language fixture. A Go consumer must run its
  // strict JSON checks before unmarshalling: json.Unmarshal alone replaces
  // malformed UTF-16 escapes and accepts duplicate decoded property names.
  it.each(fixture.cases)('$name (valid=$valid)', row => {
    const schema = schemaFor(row.action, row.direction);
    const read = () => schema.parse(parseTeamVisualDecisionJSON(row.raw));
    if (row.valid) expect(read()).toEqual(JSON.parse(row.raw));
    else expect(read).toThrow();
  });
});

describe('strict request/response structure', () => {
  it.each(actions)('%s requires every declared field and rejects opaque authority inputs', action => {
    const suffix = action.slice('team.visual_review.'.length);
    for (const direction of ['request', 'response']) {
      const value = example(`${suffix}-${direction}`), schema = schemaFor(action, direction);
      for (const key of Object.keys(value)) {
        const missing = { ...value }; delete missing[key];
        expect(schema.safeParse(missing).success, `missing ${direction}.${key}`).toBe(false);
      }
      for (const field of ['owner', 'owner_id', 'accountId', 'deviceId', 'device_public_key',
        'device_signature', 'signature', 'decisionRaw', 'requestRaw', 'raw', 'domain',
        'idempotency_key', 'client_turn_id', 'approval', 'grant', 'url', 'path']) {
        expect(schema.safeParse({ ...value, [field]: 'forged' }).success, `${direction}.${field}`).toBe(false);
      }
      for (const invalid of [null, [], JSON.stringify(value)]) expect(schema.safeParse(invalid).success).toBe(false);
    }
  });

  it.each(actions)('%s retains strict runtime/app-server/thread selectors', action => {
    const request = example(`${action.slice('team.visual_review.'.length)}-request`);
    for (const patch of [
      { expectedRuntimeInstanceId: null }, { expectedRuntimeInstanceId: 'a'.repeat(32) },
      { expectedAppServerInstanceId: 'not-a-uuid' }, { threadId: 'thread/other' },
      { threadId: '' }, { threadId: 'thread\n' }, { threadId: '线程' },
    ]) expect(TeamVisualDecisionRequestSchemas[action].safeParse({ ...request, ...patch }).success).toBe(false);
  });

  it.each(['decide', 'revoke'] as const)('%s obtains commandId from the existing journal, with a separate UI event', suffix => {
    const request = example(`${suffix}-request`);
    const { commandId, ...input } = request;
    const inputSchema = suffix === 'decide' ? TeamVisualDecideInputSchema : TeamVisualRevokeInputSchema;
    const requestSchema = TeamVisualDecisionRequestSchemas[`team.visual_review.${suffix}`];
    expect(inputSchema.parse(input)).toEqual(input);
    expect(inputSchema.safeParse(request).success).toBe(false);
    expect(requestSchema.safeParse(input).success).toBe(false);
    // No new command identifier is manufactured by the wire schema.
    expect(requestSchema.parse({ ...input, commandId }).commandId).toBe(commandId);
    expect(input.eventId).not.toBe(commandId);
    for (const field of ['commandId', 'eventId', 'actionNonce']) {
      expect(requestSchema.safeParse({ ...request, [field]: 'a'.repeat(32) }).success).toBe(false);
    }
    for (const field of ['tapAtMs', 'foregroundGeneration']) for (const value of [0, -1, 0.5, NaN, Infinity, Number.MAX_SAFE_INTEGER + 1, '1']) {
      expect(requestSchema.safeParse({ ...request, [field]: value }).success).toBe(false);
    }
  });

  it('accepts bounded registry identifiers, labels and CAS versions without case folding or coercion', () => {
    const ready = example('prepare_decision-response');
    const schema = TeamVisualDecisionResponseSchemas['team.visual_review.prepare_decision'];
    for (const field of ['projectId', 'candidateId', 'sourceRunId', 'challengeId', 'displayReceiptId']) {
      for (const invalid of ['A'.repeat(32), 'a'.repeat(31), 'a'.repeat(32) + '\n', 1]) {
        expect(schema.safeParse({ ...ready, [field]: invalid }).success).toBe(false);
      }
    }
    for (const field of ['challengeDigest', 'manifestDigest', 'galleryDigest']) {
      expect(schema.safeParse({ ...ready, [field]: 'A'.repeat(64) }).success).toBe(false);
      expect(schema.safeParse({ ...ready, [field]: 'a'.repeat(64) + '\n' }).success).toBe(false);
    }
    expect(schema.safeParse({ ...ready, expectedDecisionVersion: Number.MAX_SAFE_INTEGER - 1 }).success).toBe(true);
    for (const invalid of [-1, 0.5, '0', Number.MAX_SAFE_INTEGER]) {
      expect(schema.safeParse({ ...ready, expectedDecisionVersion: invalid }).success).toBe(false);
    }
    expect(schema.safeParse({ ...ready, stateIds: ['_state:detail-1.'], requirementIds: ['a'.repeat(128)] }).success).toBe(true);
    for (const values of [[], ['a'.repeat(129)], ['state/other'], ['state\n'], ['x', 'x']]) {
      expect(schema.safeParse({ ...ready, stateIds: values }).success).toBe(false);
      expect(schema.safeParse({ ...ready, requirementIds: values }).success).toBe(false);
    }
  });
});

describe('raw bytes and historical authority', () => {
  it('accepts a legal 32-state/128-requirement projection within 64 KiB without changing the old display parser budget', () => {
    const record = TeamVisualDecisionRecordSchema.parse(example('decide-response').record);
    const requirements = Array.from({ length: 128 }, (_, i) => `r${i}`);
    const ids = Array.from({ length: 32 }, (_, i) => `s${i}`);
    const value = { ...record, state_ids: ids, requirement_ids: requirements,
      effective_states: ids.map(state_id => ({ ...record.effective_states[0], state_id, requirement_ids: requirements })) };
    const raw = JSON.stringify(value);
    expect(encodeUtf8(raw).length).toBeLessThan(65536);
    expect(TeamVisualDecisionRecordSchema.parse(parseTeamVisualDecisionJSON(raw))).toEqual(value);
    expect(() => parseTeamVisualReviewJSON(raw)).toThrow();
    expect(() => parseTeamVisualDecisionJSON('[' + Array(16385).fill('0').join(',') + ']')).toThrow();
  });
  it('preserves exact text, whitespace and Unicode normalization form within 4096 UTF-8 bytes', () => {
    for (const suffix of ['decide', 'revoke'] as const) {
      const request = example(`${suffix}-request`), schema = TeamVisualDecisionRequestSchemas[`team.visual_review.${suffix}`];
      for (const text of ['  确认\r\n😀  ', 'é', 'e\u0301', '图'.repeat(1365) + 'x', '😀'.repeat(1024)]) {
        const parsed = schema.parse({ ...request, inputText: text });
        expect(parsed.inputText).toBe(text);
        expect(encodeUtf8(parsed.inputText)).toEqual(new Uint8Array(Buffer.from(text, 'utf8')));
      }
    }
  });

  it('rejects invalid Unicode directly as well as through strict JSON before replacement can hide it', () => {
    const request = example('decide-request');
    for (const inputText of ['\ud800', '\udc00', 'x\ud800y', '\udc00\ud800', '\ud800\ud800']) {
      expect(TeamVisualDecisionRequestSchemas['team.visual_review.decide'].safeParse({ ...request, inputText }).success).toBe(false);
      expect(() => parseTeamVisualReviewJSON(JSON.stringify({ ...request, inputText }))).toThrow();
    }
    for (const bytes of [[0xc0, 0x80], [0xed, 0xa0, 0x80], [0xf4, 0x90, 0x80, 0x80], [0xe4, 0xb8], [0x80]]) {
      expect(() => decodeUtf8Strict(Uint8Array.from(bytes))).toThrow();
    }
  });

  it.each(['decide', 'revoke'] as const)('%s rejects C0/C1 controls except explicit CR, LF and TAB', suffix => {
    const request = example(`${suffix}-request`), schema = TeamVisualDecisionRequestSchemas[`team.visual_review.${suffix}`];
    for (let code = 0; code <= 0x9f; code++) {
      if (code >= 0x20 && code < 0x7f || [9, 10, 13].includes(code)) continue;
      expect(schema.safeParse({ ...request, inputText: 'a' + String.fromCharCode(code) + 'b' }).success,
        `control U+${code.toString(16).padStart(4, '0')}`).toBe(false);
    }
    for (const inputText of ['a\tb', 'a\nb', 'a\r\nb']) expect(schema.parse({ ...request, inputText }).inputText).toBe(inputText);
  });

  it('bounds raw JSON bytes before schema parsing and rejects ambiguous numeric/key spellings', () => {
    const request = example('decide-request'), raw = JSON.stringify(request);
    const padded = raw + ' '.repeat(65536 - encodeUtf8(raw).length);
    expect(TeamVisualDecisionRequestSchemas['team.visual_review.decide'].parse(parseTeamVisualReviewJSON(padded))).toEqual(request);
    expect(() => parseTeamVisualReviewJSON(padded + ' ')).toThrow();
    const multibyte = JSON.stringify({ text: '图'.repeat(22000) });
    expect(multibyte.length).toBeLessThan(65536);
    expect(() => parseTeamVisualReviewJSON(multibyte)).toThrow();
    for (const invalid of [
      raw.replace('"foregroundGeneration":3', '"foregroundGeneration":3.0'),
      raw.replace('"foregroundGeneration":3', '"foregroundGeneration":9007199254740993'),
      raw.replace('"inputText":', '"\\u0069nputText":"forged","inputText":'),
      raw + '{}',
    ]) expect(() => parseTeamVisualReviewJSON(invalid)).toThrow();
  });

  it('preserves historical approval while separately exposing newer per-state rejection/revocation', () => {
    for (const name of ['historical-approve-new-reject-projection', 'historical-approve-new-revoke-projection']) {
      const response = TeamVisualDecisionResponseSchemas['team.visual_review.decision_get'].parse(example(name));
      expect(response.record.decision).toBe('approve');
      expect(response.record.recorded_version).toBe(1);
      expect(response.record.current_scope_version).toBe(2);
      expect(response.record.effective_states[0].decision_id).toBe(response.record.decision_id);
      expect(response.record.effective_states[1].decision_id).not.toBe(response.record.decision_id);
      expect(response.record.effective_states[1].state).not.toBe('approved');
    }
    const historical = example('decision_get-response').record;
    const record = TeamVisualDecisionRecordSchema.parse(historical);
    expect(TeamVisualDecisionRecordSchema.safeParse({ ...record, recorded_version: 3 }).success).toBe(false);
    for (const effective of record.effective_states) {
      expect(TeamVisualDecisionRecordSchema.safeParse({ ...record,
        effective_states: record.effective_states.map(row => row === effective ? { ...row, decision_version: 0 } : row),
      }).success).toBe(false);
    }
  });

  it('keeps lookup not_found distinct from a recorded result without granting a replay instruction', () => {
    const lookup = TeamVisualDecisionResponseSchemas['team.visual_review.decision_lookup'];
    const missing = lookup.parse(example('lookup-not-found-is-null'));
    expect(missing.outcome).toBe('not_found'); expect(missing.record).toBeNull();
    expect(lookup.safeParse({ ...missing, retry: 'post' }).success).toBe(false);
    expect(lookup.safeParse({ ...missing, approved: true }).success).toBe(false);
    const recorded = lookup.parse(example('decision_lookup-response'));
    expect(recorded.outcome).toBe('recorded'); expect(recorded.record).not.toBeNull();
  });
});
