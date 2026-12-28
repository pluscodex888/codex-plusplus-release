import type { TeamVisualReviewScope, TeamVisualReviewReceipt } from '@codex-mobile/protocol';
import type { TeamVisualOriginalImage, TeamVisualPresentationObservation } from './team-visual-presentation';
import { createTeamVisualOriginalSource, type TeamVisualOriginalTransferApi } from './team-visual-original-source';
import { createTeamVisualReviewClient } from './team-visual-review-client';
import type { TeamVisualReviewTransport } from './team-visual-route';
import type { TeamVisualDecisionReview } from './team-visual-decision-client';

const decisionReviews = new WeakSet<object>();
/** Only a live session that retained the actual Host open/receipt may supply
 * a decision context. A plain object or a download ACK is not that context. */
export function assertTeamVisualDecisionReview(review: TeamVisualDecisionReview): void {
  if (!review || !decisionReviews.has(review)) throw new Error('设计审阅来源无效');
  review.assertCurrent();
}

/** Provider-owned coordination of one review. UI gets no asset descriptor,
 * key unwrap, arbitrary URL, general transport, signer or approval method. */
export function createTeamVisualReviewSession(options: {
  transport: TeamVisualReviewTransport;
  scope: TeamVisualReviewScope;
  deviceId: string;
  ownerRevision: string;
  now(): number;
  eventId(): string;
  assets: TeamVisualOriginalTransferApi;
}) {
  const client = createTeamVisualReviewClient(options);
  type Original = ReturnType<typeof createTeamVisualOriginalSource>;
  let opened: Awaited<ReturnType<typeof client.open>> | null = null;
  let receipt: Readonly<TeamVisualReviewReceipt> | undefined;
  let displayed: TeamVisualPresentationObservation | undefined;
  let closed = false, displayStarted = false, originalFailed = false;
  let closing: Promise<void> | null = null;
  const originals = new Map<TeamVisualOriginalImage, Original>();
  const loading = new Map<TeamVisualOriginalImage, Promise<string>>();
  const check = () => {
    if (closed) throw new Error('设计稿审阅已关闭，请重新打开');
    client.assertCurrent();
  };
  const invalidateOriginal = (image: TeamVisualOriginalImage) => {
    check();
    if (!opened?.presentation.images.includes(image)) throw new Error('原图不属于当前审阅');
    // Byte/decode failure ends all display and approval capabilities, including
    // earlier observations. The verified open challenge can still be rejected
    // explicitly while the captured account/route/TTL remain current.
    originalFailed = true; receipt = undefined; displayed = undefined;
    opened.presentation.close();
  };
  return Object.freeze({
    assertCurrent: check,
    invalidateOriginal,
    async list(afterCandidateId = '') { check(); const result = await client.list(afterCandidateId); check(); return result; },
    async open(candidate: Parameters<typeof client.open>[0]) {
      check(); const result = await client.open(candidate); check(); opened = result; return result;
    },
    async loadOriginal(image: TeamVisualOriginalImage): Promise<string> {
      check();
      if (originalFailed) throw new Error('原图已失效，请重新打开后查看');
      if (!opened?.presentation.images.includes(image)) throw new Error('设计原图不属于当前展示');
      let pending = loading.get(image);
      if (!pending) {
        pending = (async () => {
          const access = await client.imageAccess(image.imageId); check();
          const original = createTeamVisualOriginalSource(access, options.assets);
          originals.set(image, original);
          const uri = await original.load(); check(); original.assertCurrent(); return uri;
        })();
        loading.set(image, pending);
      }
      try {
        const uri = await pending; check();
        if (originalFailed) throw new Error('原图已失效，请重新打开后查看');
        originals.get(image)!.assertCurrent(); return uri;
      } catch (error) { invalidateOriginal(image); throw error; }
    },
    async recordDisplayed(observation: TeamVisualPresentationObservation, assertSurfaceCurrent: () => void) {
      check(); assertSurfaceCurrent();
      if (displayStarted) return null;
      displayStarted = true; // One journal-owned write attempt, never auto retry.
      try {
        const result = await client.recordDisplayed(observation, assertSurfaceCurrent); check();
        if (originalFailed) return null;
        receipt = result; displayed = observation; return result;
      } catch (error) {
        check();
        // An original failure may cancel an in-flight display report. No receipt
        // is claimed. Owner/route/TTL failure still throws from check() above.
        if (originalFailed) return null;
        throw error;
      }
    },
    captureDecisionReview(decision: 'approve' | 'reject', assertSurfaceCurrent: () => void): TeamVisualDecisionReview {
      check(); assertSurfaceCurrent();
      const current = opened, originalReceipt = receipt, originalObservation = displayed;
      if (!current || (decision !== 'approve' && decision !== 'reject')
        || decision === 'approve' && (originalFailed || !originalReceipt || !originalObservation)) throw new Error('请完成原图展示回执后再采用');
      const assertCurrent = () => {
        check(); assertSurfaceCurrent();
        if (opened !== current) throw new Error('设计稿已更换');
        if (decision === 'approve') {
          if (receipt !== originalReceipt || displayed !== originalObservation) throw new Error('设计展示回执已变化');
          current.presentation.assertObservationCurrent(originalObservation!);
        }
      };
      assertCurrent();
      const result = Object.freeze({ gallery: current.gallery, ...(decision === 'approve' ? { receipt: originalReceipt } : {}), assertCurrent });
      decisionReviews.add(result); return result;
    },
    close(): Promise<void> {
      if (closing) return closing;
      closed = true;
      // Closing the client revokes every capability synchronously. Host close
      // is best effort on the old route; TTL handles a route already gone.
      const hostClose = client.close().catch(() => undefined);
      closing = (async () => {
        await Promise.allSettled(loading.values());
        const cleanup = await Promise.allSettled([...originals.values()].map(original => original.dispose()));
        originals.clear(); loading.clear();
        const failure = cleanup.find(result => result.status === 'rejected');
        if (failure?.status === 'rejected') throw failure.reason;
        await hostClose;
      })();
      return closing;
    },
  });
}

export type TeamVisualReviewSession = ReturnType<typeof createTeamVisualReviewSession>;
