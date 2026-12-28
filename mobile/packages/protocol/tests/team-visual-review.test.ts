import { describe, expect, it } from 'vitest';
import fixture from './fixtures/team-visual-review.json';
import { parseTeamVisualReviewJSON, TeamVisualReviewRequestSchemas, TeamVisualReviewResponseSchemas,
  TeamVisualReviewOpenResponseSchema, TeamVisualReviewListResponseSchema, TeamVisualReviewImageAccessResponseSchema,
  TeamVisualReviewAvailabilitySchema,
} from '../src/team-visual-review';

describe('dedicated visual review wire', () => {
  it('requires an explicit strict positive availability hint without treating it as approval', () => {
    const hint = { schema: 'team-visual-review-availability/v1', available: true };
    expect(TeamVisualReviewAvailabilitySchema.parse(hint)).toEqual(hint);
    for (const value of [null, {}, { available: true }, { ...hint, available: false }, { ...hint, available: 'true' }, { ...hint, approval: 'approved' }]) {
      expect(TeamVisualReviewAvailabilitySchema.safeParse(value).success).toBe(false);
    }
  });
  it('decodes the five frozen Host responses and never accepts an approval', () => {
    for (const [suffix, data] of [['list', fixture.list], ['open', fixture.open], ['image_access', fixture.imageAccess], ['displayed', fixture.receipt], ['close', fixture.close]] as const) {
      const schema = TeamVisualReviewResponseSchemas[`team.visual_review.${suffix}`];
      expect(schema.parse(parseTeamVisualReviewJSON(JSON.stringify(data)))).toEqual(data);
      expect(schema.safeParse({ ...data, url: 'https://untrusted.invalid/' }).success).toBe(false);
      expect(schema.safeParse({ ...data, schema: null }).success).toBe(false);
    }
    expect(TeamVisualReviewOpenResponseSchema.safeParse({ ...fixture.open, approval: 'approved' }).success).toBe(false);
    expect(Object.keys(TeamVisualReviewRequestSchemas)).toHaveLength(5);
  });
  it('requires journal UUIDs only on open/displayed and exact instance selectors', () => {
    const inputs = {
      'team.visual_review.list': { ...fixture.scope, afterCandidateId: '' },
      'team.visual_review.open': { ...fixture.scope, commandId: fixture.open.presentationId, sourceRunId: fixture.open.sourceRunId, candidateId: fixture.open.candidateId },
      'team.visual_review.image_access': { ...fixture.scope, reviewSessionId: fixture.open.reviewSessionId, imageId: '_hero' },
      'team.visual_review.displayed': { ...fixture.scope, commandId: fixture.open.presentationId, reviewSessionId: fixture.open.reviewSessionId, displayGeneration: 1,
        images: [{ imageId: '_hero', displayEventId: ':event', decodedWidth: 300, decodedHeight: 200, displayedAtMs: 1700000000000 }] },
      'team.visual_review.close': { ...fixture.scope, reviewSessionId: fixture.open.reviewSessionId },
    };
    for (const action of Object.keys(inputs) as (keyof typeof inputs)[]) {
      const schema = TeamVisualReviewRequestSchemas[action]; const value = inputs[action];
      expect(schema.safeParse(value).success).toBe(true);
      expect(schema.safeParse({ ...value, expectedRuntimeInstanceId: null }).success).toBe(false);
      expect(schema.safeParse({ ...value, threadId: 'thread/other' }).success).toBe(false);
      expect(schema.safeParse({ ...value, owner: 'forged' }).success).toBe(false);
      if ('commandId' in value) expect(schema.safeParse({ ...value, commandId: undefined }).success).toBe(false);
      else expect(schema.safeParse({ ...value, commandId: fixture.open.presentationId }).success).toBe(false);
    }
  });
  it('bounds counts, bytes and decoded pixels without coercing timestamps or IDs', () => {
    expect(TeamVisualReviewListResponseSchema.safeParse({ ...fixture.list, candidates: [{ ...fixture.list.candidates[0], createdAt: '1700000000' }] }).success).toBe(false);
    expect(TeamVisualReviewListResponseSchema.safeParse({ ...fixture.list, candidates: [fixture.list.candidates[0], fixture.list.candidates[0]] }).success).toBe(false);
    const image = fixture.open.images[0];
    for (const patch of [{ sizeBytes: 60 * 1024 * 1024 + 1 }, { widthPx: 16385 }, { widthPx: 8192, heightPx: 8192 }, { sha256: 'F'.repeat(64) }, { sha256: 'f'.repeat(64) + '\n' }, { imageId: 'a/b' }, { imageId: 'a\n' }, { widthPx: 0 }]) {
      expect(TeamVisualReviewOpenResponseSchema.safeParse({ ...fixture.open, images: [{ ...image, ...patch }] }).success).toBe(false);
    }
    expect(TeamVisualReviewOpenResponseSchema.safeParse({ ...fixture.open, images: [ { ...image, sizeBytes: 60 * 1024 * 1024 } ] }).success).toBe(true);
    expect(TeamVisualReviewOpenResponseSchema.safeParse({ ...fixture.open, images: [ { ...image, sizeBytes: 60 * 1024 * 1024 }, { ...image, imageId: 'b', sizeBytes: 4 * 1024 * 1024 } ] }).success).toBe(true);
    expect(TeamVisualReviewOpenResponseSchema.safeParse({ ...fixture.open, images: [ { ...image, sizeBytes: 60 * 1024 * 1024 }, { ...image, imageId: 'b', sizeBytes: 4 * 1024 * 1024 + 1 } ] }).success).toBe(false);
    expect(TeamVisualReviewOpenResponseSchema.safeParse({ ...fixture.open, images: Array.from({ length: 33 }, (_, i) => ({ ...image, imageId: `i${i}` })) }).success).toBe(false);
    for (const patch of [{ filename: '../hero.png' }, { ciphertextSizeBytes: '101' }, { sizeBytes: '9007199254740992' }, { url: 'https://untrusted.invalid/' }]) {
      expect(TeamVisualReviewImageAccessResponseSchema.safeParse({ ...fixture.imageAccess, remoteAsset: { ...fixture.imageAccess.remoteAsset, ...patch } }).success).toBe(false);
    }
  });
  it('checks fixed descending keyset order and the bounded cursor', () => {
    const candidates = Array.from({ length: 20 }, (_, i) => ({ ...fixture.list.candidates[0], candidateId: (32 - i).toString(16).padStart(32, '0') }));
    const page = { ...fixture.list, candidates, nextCandidateId: candidates[19].candidateId };
    expect(TeamVisualReviewListResponseSchema.safeParse(page).success).toBe(true);
    expect(TeamVisualReviewListResponseSchema.safeParse({ ...page, candidates: [...candidates].reverse() }).success).toBe(false);
    expect(TeamVisualReviewListResponseSchema.safeParse({ ...page, nextCandidateId: candidates[0].candidateId }).success).toBe(false);
  });
  it.each(['{"a":1,"a":2}', '{"a":1,"\\u0061":2}', '{"nested":{"a":1,"a":2}}', '{"a":[{"x":1,"x":2}]}', '{"a":"\\ud800"}', '{"a":1} {}', '{"displayGeneration":1.0000000000000001}', '{"createdAt":9007199254740993}', '{"widthPx":1e0}', '{"revision":1.0}', '['.repeat(18) + '0' + ']'.repeat(18), ' '.repeat(65537)])('rejects ambiguous or unbounded raw JSON %#', raw => {
    expect(() => parseTeamVisualReviewJSON(raw)).toThrow('Invalid team visual review response');
  });
  it('requires original strings and permits valid escaped Unicode without rewriting', () => {
    expect(() => parseTeamVisualReviewJSON({ schema: 'already-parsed' })).toThrow();
    const rawNullWidth = JSON.stringify(fixture.open).replace('"widthPx":300', '"widthPx":null');
    expect(() => TeamVisualReviewOpenResponseSchema.parse(parseTeamVisualReviewJSON(rawNullWidth))).toThrow();
    expect(parseTeamVisualReviewJSON('{"a":"图\\ud83d\\ude00","b":[true,false,null,-150]}')).toEqual({ a: '图😀', b: [true, false, null, -150] });
  });
});
