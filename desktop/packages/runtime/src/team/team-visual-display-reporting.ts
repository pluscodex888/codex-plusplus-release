import type { TeamVisualDesignWindow, TeamVisualDisplayRecord } from "./team-visual-design-window";
import type { TeamVisualDisplayClient, TeamVisualDisplayReceipt } from "./team-visual-display-client";

/** One bounded report attempt per native viewer. Viewing remains independent
 * of network reporting. A committed server receipt is historical evidence;
 * closing/blur cannot retroactively undo that record or create approval. */
export function observeTeamVisualDisplay(viewer: Pick<TeamVisualDesignWindow, "observe" | "assertObservationCurrent" | "closed">,
  client: Pick<TeamVisualDisplayClient, "record" | "invalidateObservation" | "dispose">,
  report: (result: { receipt: TeamVisualDisplayReceipt } | { error: unknown }) => void): () => void {
  let observation: TeamVisualDisplayRecord | undefined, stopped = false;
  const notify = (result: Parameters<typeof report>[0]) => { try { report(result); } catch { /* Reporting cannot break the viewer. */ } };
  const unsubscribe = viewer.observe(record => {
    if (stopped) return;
    if (observation) {
      try { viewer.assertObservationCurrent(observation); } catch { client.invalidateObservation(); }
      return;
    }
    if (record.status !== "display_ready" || record.images.length < 1
      || record.presentedImages.length !== record.images.length) return;
    viewer.assertObservationCurrent(record);
    observation = structuredClone(record);
    void client.record(observation).then(receipt => notify({ receipt }), error => notify({ error }));
  });
  const stop = () => { if (!stopped) { stopped = true; unsubscribe(); client.dispose(); } };
  void viewer.closed.then(stop, stop);
  return stop;
}
