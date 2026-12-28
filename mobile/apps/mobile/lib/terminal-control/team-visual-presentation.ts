/** Local display observations only. This module cannot sign, approve, execute
 * tools or replace the Host's original-byte validation and display challenge. */
export interface TeamVisualOriginalImage {
  readonly imageId: string;
  readonly sha256: string;
  readonly widthPx: number;
  readonly heightPx: number;
}

export interface TeamVisualPresentedImage extends TeamVisualOriginalImage {
  readonly displayEventId: string;
  readonly presentedAtMs: number;
}

export interface TeamVisualPresentationObservation {
  readonly presentationId: string;
  readonly displayGeneration: number;
  readonly images: readonly TeamVisualPresentedImage[];
}

export class TeamVisualPresentationError extends Error {
  readonly code = 'team_visual_presentation_invalid';
  constructor(readonly reason: string) {
    super(`设计稿展示不可用：${reason}`);
    this.name = 'TeamVisualPresentationError';
  }
}

/** The dedicated native Image component keeps these callbacks in its own
 * closure. No mobile message or model tool accepts a lease or observation. */
export interface TeamVisualImagePresentation {
  loaded(width: number, height: number): void;
  layout(width: number, height: number): void;
  /** Capture after load + layout; invoke only from a later animation frame. */
  preparePaint(): (() => boolean) | null;
  failed(): void;
}

// Matches NA/Linux labels, including a leading dot, underscore, colon or dash.
const ID = /^[A-Za-z0-9._:-]{1,128}(?![\s\S])/;
const SHA = /^[0-9a-f]{64}(?![\s\S])/;
const validTime = (n: number) => Number.isSafeInteger(n) && n > 0;

export class TeamVisualPresentation {
  readonly images: readonly TeamVisualOriginalImage[];
  readonly #ports: { assertCurrent(): void; now(): number; eventId(): string };
  readonly #presentationId: string;
  readonly #generation: number;
  readonly #expiresAtMs: number;
  readonly #createdAtMs: number;
  readonly #presented = new Map<string, TeamVisualPresentedImage>();
  readonly #events = new Set<string>();
  #active: object | null = null;
  #activeReady = false;
  #visible = false;
  #failure: Error | null = null;

  constructor(input: {
    presentationId: string; displayGeneration: number; expiresAtMs: number;
    images: readonly TeamVisualOriginalImage[];
  }, ports: { assertCurrent(): void; now(): number; eventId(): string }) {
    this.#ports = ports;
    this.#presentationId = input.presentationId;
    this.#generation = input.displayGeneration;
    this.#expiresAtMs = input.expiresAtMs;
    this.#createdAtMs = ports.now();
    if (!ID.test(input.presentationId) || !Number.isSafeInteger(input.displayGeneration) || input.displayGeneration < 1
      || !validTime(input.expiresAtMs) || !validTime(this.#createdAtMs) || input.expiresAtMs <= this.#createdAtMs
      || input.images.length < 1 || input.images.length > 32) throw new TeamVisualPresentationError('invalid_gallery');
    const ids = new Set<string>();
    this.images = Object.freeze(input.images.map(image => {
      if (!ID.test(image.imageId) || ids.has(image.imageId) || !SHA.test(image.sha256)
        || !Number.isSafeInteger(image.widthPx) || !Number.isSafeInteger(image.heightPx)
        || image.widthPx < 1 || image.heightPx < 1 || image.widthPx > 16384 || image.heightPx > 16384
        || image.widthPx * image.heightPx > 16 * 1024 * 1024) throw new TeamVisualPresentationError('invalid_image');
      ids.add(image.imageId);
      return Object.freeze({ imageId: image.imageId, sha256: image.sha256, widthPx: image.widthPx, heightPx: image.heightPx });
    }));
    this.check();
    Object.freeze(this);
  }

  private fail(reason: string): never {
    this.#failure ??= new TeamVisualPresentationError(reason);
    this.#active = null;
    this.#presented.clear();
    throw this.#failure;
  }

  private check(): void {
    if (this.#failure) throw this.#failure;
    try { this.#ports.assertCurrent(); }
    catch (error) {
      this.#failure = error instanceof Error ? error : new TeamVisualPresentationError('route_changed');
      this.#active = null; this.#presented.clear(); throw this.#failure;
    }
    const now = this.#ports.now();
    if (!validTime(now) || now < this.#createdAtMs || now >= this.#expiresAtMs) this.fail('expired');
  }

  /** True only after modal onShow AND foreground/focus. Losing either closes
   * this observation permanently; reopening needs a fresh Host presentation. */
  setVisible(value: boolean): void {
    this.check();
    if (!value) this.fail('not_visible');
    this.#visible = true;
  }

  close(): void {
    if (!this.#failure) this.#failure = new TeamVisualPresentationError('closed');
    this.#active = null; this.#presented.clear();
  }

  select(imageId: string): TeamVisualImagePresentation {
    this.check();
    const image = this.images.find(row => row.imageId === imageId);
    if (!image) this.fail('unknown_image');
    const lease = {};
    this.#active = lease;
    this.#activeReady = false;
    let loaded = false, laidOut = false, revision = 0;
    const current = () => { this.check(); return this.#active === lease; };
    return Object.freeze({
      loaded: (width: number, height: number) => {
        if (!current()) return;
        if (width !== image.widthPx || height !== image.heightPx) this.fail('decode_mismatch');
        loaded = true; revision++; this.#activeReady = false;
      },
      layout: (width: number, height: number) => {
        if (!current()) return;
        laidOut = Number.isFinite(width) && Number.isFinite(height) && width > 0 && height > 0;
        revision++;
        this.#activeReady = false;
        // A zero-sized current view must not retain its earlier observation.
        this.#presented.delete(imageId);
      },
      preparePaint: () => {
        if (!current() || !this.#visible || !loaded || !laidOut) return null;
        const observedRevision = revision;
        let consumed = false;
        return () => {
          if (!current() || !this.#visible || consumed || revision !== observedRevision || !loaded || !laidOut) return false;
          consumed = true;
          const eventId = this.#ports.eventId();
          if (!ID.test(eventId) || this.#events.has(eventId)) this.fail('invalid_event');
          this.#events.add(eventId);
          // Keep memory bounded without reusing an old event ID.
          if (this.#events.size > 4096) this.fail('presentation_event_budget');
          this.check();
          this.#presented.set(imageId, Object.freeze({ ...image, displayEventId: eventId, presentedAtMs: this.#ports.now() }));
          this.#activeReady = true;
          return true;
        };
      },
      failed: () => { if (current()) this.fail('image_load_failed'); },
    });
  }

  observation(): TeamVisualPresentationObservation | null {
    this.check();
    if (!this.#visible || !this.#activeReady || this.#presented.size !== this.images.length) return null;
    return Object.freeze({ presentationId: this.#presentationId, displayGeneration: this.#generation,
      images: Object.freeze(this.images.map(row => this.#presented.get(row.imageId)!)) });
  }

  assertObservationCurrent(observation: TeamVisualPresentationObservation): void {
    const current = this.observation();
    if (!current || current.presentationId !== observation.presentationId || current.displayGeneration !== observation.displayGeneration
      || current.images.length !== observation.images.length || current.images.some((row, i) => row !== observation.images[i])) {
      throw new TeamVisualPresentationError('observation_changed');
    }
  }
}
