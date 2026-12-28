import { ipcRenderer } from "electron";
import { installQuotaErrorRecharge } from "./quota-error-recharge";

const start = () => {
  const state = window as unknown as { __codexppQuotaErrorRechargeStop?: () => void };
  state.__codexppQuotaErrorRechargeStop?.();
  state.__codexppQuotaErrorRechargeStop = installQuotaErrorRecharge(document, () =>
    ipcRenderer.invoke("codexpp:open-aiopentool-benefit-relay-details"));
};
if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start, { once: true });
else start();
