import { randomUUID } from 'node:crypto';
import { describe, expect, it } from 'vitest';
import { TeamVisualPresentation, type TeamVisualImagePresentation } from '../lib/terminal-control/team-visual-presentation';

function fixture(count = 2, eventId = randomUUID as () => string) {
  let now = 1000, owned = true;
  const input = { presentationId: 'presentation-1', displayGeneration: 1, expiresAtMs: 10000,
    images: Array.from({ length: count }, (_, i) => ({ imageId: `image-${i}`, sha256: String(i).repeat(64), widthPx: 300, heightPx: 200 })) };
  const display = new TeamVisualPresentation(input, { now: () => now, eventId,
    assertCurrent: () => { if (!owned) throw new Error('route_changed'); } });
  const ready = (lease: TeamVisualImagePresentation) => { lease.loaded(300, 200); lease.layout(390, 600); return lease.preparePaint()!; };
  return { display, input, ready, now: (value: number) => { now = value; }, owner: (value: boolean) => { owned = value; } };
}

describe('trusted mobile design presentation observations', () => {
  it('matches Host labels with leading punctuation while rejecting trailing newlines', () => {
    for (const imageId of ['.image', '_image', ':image', '-image']) {
      const display = new TeamVisualPresentation({ presentationId: ':presentation', displayGeneration: 1, expiresAtMs: 2000,
        images: [{ imageId, sha256: 'a'.repeat(64), widthPx: 1, heightPx: 1 }] },
      { now: () => 1000, eventId: () => ':event', assertCurrent() {} });
      display.setVisible(true); const image = display.select(imageId); image.loaded(1, 1); image.layout(100, 100); image.preparePaint()!();
      expect(display.observation()?.images[0].displayEventId).toBe(':event');
    }
    const h = fixture(1);
    expect(() => new TeamVisualPresentation({ ...h.input, images: [{ ...h.input.images[0], imageId: 'image\n' }] },
      { now: () => 1000, eventId: randomUUID, assertCurrent() {} })).toThrow('invalid_image');
    expect(() => new TeamVisualPresentation({ ...h.input, images: [{ ...h.input.images[0], sha256: 'a'.repeat(64) + '\n' }] },
      { now: () => 1000, eventId: randomUUID, assertCurrent() {} })).toThrow('invalid_image');
  });
  it('requires visible, decoded, laid out and a later painted event for every original', () => {
    const h = fixture();
    const first = h.display.select('image-0');
    expect(h.display.observation()).toBeNull();
    first.loaded(300, 200); first.layout(390, 600);
    expect(first.preparePaint()).toBeNull();
    h.display.setVisible(true);
    const commit = first.preparePaint()!;
    expect(h.display.observation()).toBeNull();
    expect(commit()).toBe(true);
    expect(commit()).toBe(false);
    expect(h.display.observation()).toBeNull();
    const second = h.display.select('image-1');
    expect(second.preparePaint()).toBeNull();
    second.loaded(300, 200);
    expect(second.preparePaint()).toBeNull();
    second.layout(390, 600);
    expect(second.preparePaint()!()).toBe(true);
    const observation = h.display.observation()!;
    expect(observation.images.map(row => row.imageId)).toEqual(['image-0', 'image-1']);
    expect(observation.images.map(row => row.sha256)).toEqual(['0'.repeat(64), '1'.repeat(64)]);
    expect(new Set(observation.images.map(row => row.displayEventId)).size).toBe(2);
    expect(observation.images.every(row => row.presentedAtMs === 1000)).toBe(true);
    expect(() => h.display.assertObservationCurrent(observation)).not.toThrow();
  });

  it('does not count stale Image callbacks or a preloaded neighbor after selection changes', () => {
    const h = fixture(); h.display.setVisible(true);
    const old = h.display.select('image-0'); const oldPaint = h.ready(old);
    const next = h.display.select('image-1'); h.ready(next)();
    expect(oldPaint()).toBe(false);
    old.loaded(300, 200); old.layout(390, 600); old.failed();
    expect(old.preparePaint()).toBeNull();
    expect(h.display.observation()).toBeNull();
    h.ready(h.display.select('image-0'))();
    expect(h.display.observation()?.images).toHaveLength(2);
  });

  it('invalidates a queued paint after layout changes and does not revive a zero-sized page', () => {
    const h = fixture(1); h.display.setVisible(true);
    const lease = h.display.select('image-0'), queued = h.ready(lease);
    lease.layout(300, 200);
    expect(queued()).toBe(false);
    lease.preparePaint()!();
    const before = h.display.observation()!;
    lease.layout(0, 200);
    expect(lease.preparePaint()).toBeNull();
    expect(h.display.observation()).toBeNull();
    expect(() => h.display.assertObservationCurrent(before)).toThrow('observation_changed');
  });

  it('requires repaint on revisiting a seen image and rejects a stale in-flight complete observation', () => {
    const h = fixture(1); h.display.setVisible(true);
    h.ready(h.display.select('image-0'))();
    const before = h.display.observation()!;
    const again = h.display.select('image-0');
    expect(h.display.observation()).toBeNull();
    expect(() => h.display.assertObservationCurrent(before)).toThrow('observation_changed');
    h.ready(again)();
    expect(() => h.display.assertObservationCurrent(before)).toThrow('observation_changed');
    expect(h.display.observation()?.images[0].displayEventId).not.toBe(before.images[0].displayEventId);
  });

  it.each(['visibility', 'route', 'expiry', 'close'])('permanently invalidates observations after %s changes', reason => {
    const h = fixture(1); h.display.setVisible(true);
    const paint = h.ready(h.display.select('image-0')); paint();
    const observation = h.display.observation()!;
    if (reason === 'visibility') expect(() => h.display.setVisible(false)).toThrow('not_visible');
    if (reason === 'route') { h.owner(false); expect(() => h.display.observation()).toThrow('route_changed'); }
    if (reason === 'expiry') { h.now(10000); expect(() => h.display.observation()).toThrow('expired'); }
    if (reason === 'close') h.display.close();
    h.owner(true); h.now(1000);
    expect(() => h.display.setVisible(true)).toThrow();
    expect(() => h.display.assertObservationCurrent(observation)).toThrow();
    expect(paint).toThrow();
  });

  it.each(['width', 'height', 'failed'])('rejects %s decoder evidence and permanently closes the whole gallery', kind => {
    const h = fixture(); h.display.setVisible(true); const lease = h.display.select('image-0');
    expect(() => kind === 'failed' ? lease.failed() : lease.loaded(kind === 'width' ? 299 : 300, kind === 'height' ? 199 : 200)).toThrow();
    expect(() => h.display.select('image-1')).toThrow();
  });

  it('takes immutable metadata snapshots before image loading and exposes immutable observations', () => {
    const h = fixture(1); h.input.images[0].widthPx = 1; h.input.images[0].sha256 = 'f'.repeat(64);
    h.display.setVisible(true); h.ready(h.display.select('image-0'))();
    const observation = h.display.observation()!;
    expect(observation.images[0].widthPx).toBe(300);
    expect(observation.images[0].sha256).toBe('0'.repeat(64));
    expect(Object.isFrozen(h.display)).toBe(true);
    expect(Object.isFrozen(observation)).toBe(true);
    expect(Object.isFrozen(observation.images)).toBe(true);
    expect(Object.isFrozen(observation.images[0])).toBe(true);
  });

  it('refuses duplicate display event IDs and a backwards clock', () => {
    const h = fixture(2, () => 'fixed-event'); h.display.setVisible(true);
    h.ready(h.display.select('image-0'))();
    expect(h.ready(h.display.select('image-1'))).toThrow('invalid_event');
    const other = fixture(1); other.now(999);
    expect(() => other.display.setVisible(true)).toThrow('expired');
  });

  it('rejects malformed, oversized or ambiguous galleries before rendering', () => {
    const h = fixture(1);
    const make = (changes: object) => () => new TeamVisualPresentation({ ...h.input, ...changes }, { now: () => 1000, eventId: randomUUID, assertCurrent() {} });
    expect(make({ images: [] })).toThrow('invalid_gallery');
    expect(make({ images: [...h.input.images, ...h.input.images] })).toThrow('invalid_image');
    expect(make({ displayGeneration: 0 })).toThrow('invalid_gallery');
    expect(make({ expiresAtMs: 1000 })).toThrow('invalid_gallery');
    expect(make({ images: [{ ...h.input.images[0], widthPx: 16384, heightPx: 16384 }] })).toThrow('invalid_image');
    expect(make({ images: [{ ...h.input.images[0], sha256: 'unknown' }] })).toThrow('invalid_image');
  });
});
