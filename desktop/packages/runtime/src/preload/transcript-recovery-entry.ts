import { ipcRenderer, webFrame } from "electron";
import { transcriptRecoveryScript } from "./transcript-recovery";

const report = (level: string, value: unknown) => {
  try { ipcRenderer.send("codexpp:preload-log", level, "transcript-recovery startup " + JSON.stringify(value)); } catch {}
};
const start = () => {
  report("info", { stage: "inject", ready: document.readyState });
  try {
    void webFrame.executeJavaScript(transcriptRecoveryScript()).then(
      result => report("info", result),
      error => report("error", { name: error?.name, message: String(error?.message ?? error).slice(0, 400) }),
    );
  } catch (error) { report("error", { name: (error as Error)?.name, message: String((error as Error)?.message).slice(0, 400) }); }
};
if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start, { once: true });
else start();
