/** Optional display-only metadata. Pricing and normalization belong to New API. */
export interface ModelPriceMultiplier {
  price_multiplier?: number;
  price_multiplier_max?: number;
  price_multiplier_basis?: "input_1m_median" | "per_call_median";
}

export function readModelPriceMultiplier(value: unknown): ModelPriceMultiplier {
  if (!value || typeof value !== "object") return {};
  const row = value as Record<string, unknown>;
  const min = row.price_multiplier;
  const basis = row.price_multiplier_basis;
  if (typeof min !== "number" || !Number.isFinite(min) || min < 0 ||
      (basis !== "input_1m_median" && basis !== "per_call_median")) return {};
  const max = row.price_multiplier_max;
  return { price_multiplier: min, price_multiplier_basis: basis,
    ...(typeof max === "number" && Number.isFinite(max) && max >= min ? { price_multiplier_max: max } : {}) };
}

export function modelPriceMultiplierLabel(value: unknown): string | undefined {
  const price = readModelPriceMultiplier(value);
  if (price.price_multiplier === undefined) return undefined;
  const min = price.price_multiplier.toFixed(2);
  const max = price.price_multiplier_max?.toFixed(2);
  return max && max !== min ? `${min}–${max}x` : `${min}x`;
}

/** Persist optional prices beside legacy model IDs, in the same owner-scoped state. */
export function collectModelPriceMultipliers(models: readonly unknown[]): Record<string, ModelPriceMultiplier> {
  return Object.fromEntries(models.flatMap(value => {
    if (!value || typeof value !== "object" || typeof (value as { id?: unknown }).id !== "string") return [];
    const price = readModelPriceMultiplier(value);
    return price.price_multiplier === undefined ? [] : [[(value as { id: string }).id, price]];
  }));
}

/** Only enrich IDs present in the authorized catalog; never add models from the cache. */
export function restoreModelPriceMultipliers<T extends { id: string }>(models: readonly T[], prices: unknown): T[] {
  const saved = prices && typeof prices === "object" && !Array.isArray(prices) ? prices as Record<string, unknown> : {};
  return models.map(model => ({ ...model,
    ...readModelPriceMultiplier(Object.prototype.hasOwnProperty.call(saved, model.id) ? saved[model.id] : undefined) }));
}

/** Only decorate rows already identified by the existing fingerprint adapter. */
export function renderModelPriceMultipliers(document: Document, models: unknown): void {
  const catalog = new Map<string, unknown>();
  if (Array.isArray(models)) for (const model of models) {
    if (model && typeof model === "object" && typeof model.id === "string") catalog.set(model.id, model);
  }
  for (const row of Array.from(document.querySelectorAll<HTMLElement>('[data-codexpp-authoritative-model-id]'))) {
    if (row.hasAttribute("data-model-picker-view-toggle") || row.hasAttribute("data-reasoning-slider")) continue;
    const model = catalog.get(row.dataset.codexppAuthoritativeModelId ?? "");
    const text = modelPriceMultiplierLabel(model);
    let badge = row.querySelector<HTMLElement>('[data-codexpp-price-multiplier]');
    if (!text) { badge?.remove(); continue; }
    if (!badge) {
      badge = document.createElement("small");
      badge.setAttribute("data-codexpp-price-multiplier", "true");
      badge.style.cssText = "margin-left:auto;padding-left:16px;flex-shrink:0;font-size:12px;opacity:.65;font-variant-numeric:tabular-nums;pointer-events:none";
      const content = row.querySelector<HTMLElement>(":scope > .flex") ?? row;
      content.appendChild(badge);
    }
    if (badge.textContent !== text) badge.textContent = text;
    const price = readModelPriceMultiplier(model);
    const title = price.price_multiplier_basis === "per_call_median"
      ? "按次计费模型倍率（按次价格中位数为 1）"
      : "基础输入扣分倍率（文本模型中位数为 1）";
    if (badge.title !== title) badge.title = title;
  }
}
