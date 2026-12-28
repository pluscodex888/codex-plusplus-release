/** Display conversion only. The server quota ledger remains authoritative. */
export function aiOpenToolWalletPoints(
  balance: Record<string, unknown>,
  pricing: Record<string, unknown>,
): { pointsBalance: number; voucherBalance: number } {
  const finite = (value: unknown): number => {
    if ((typeof value !== "number" && typeof value !== "string")
      || (typeof value === "string" && !value.trim())) return Number.NaN;
    return Number(value);
  };
  const paid = finite(balance.paid_quota);
  const gift = finite(balance.gift_quota);
  const quotaPerUnit = finite(balance.quota_per_unit);
  const exchangeRate = finite(pricing.usd_exchange_rate);
  if (!Number.isSafeInteger(paid) || paid < 0 || !Number.isSafeInteger(gift) || gift < 0
    || !Number.isFinite(quotaPerUnit) || quotaPerUnit <= 0
    || !Number.isFinite(exchangeRate) || exchangeRate <= 0 || balance.currency !== "CNY") {
    throw new Error("积分余额暂时不可用，请稍后刷新。");
  }
  // The existing points ledger preserves 0.007 CNY of model-spend value per
  // point. Do not use the purchase price or cent-rounded legacy amounts.
  const quotaPerPoint = quotaPerUnit / exchangeRate * 0.007;
  const pointsBalance = paid / quotaPerPoint;
  const voucherBalance = gift / quotaPerPoint;
  if (!Number.isFinite(pointsBalance) || !Number.isFinite(voucherBalance)) {
    throw new Error("积分余额暂时不可用，请稍后刷新。");
  }
  return { pointsBalance, voucherBalance };
}

export function formatAiOpenToolPoints(value: unknown): string | null {
  if (typeof value !== "number" || !Number.isFinite(value) || value < 0) return null;
  return value.toLocaleString("zh-CN", { maximumFractionDigits: 2 });
}
