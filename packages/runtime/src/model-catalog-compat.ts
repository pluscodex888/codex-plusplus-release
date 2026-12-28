import type { OfficialModelCatalogLoadPatchModeV1 } from "./official-client-runtime-fingerprints";
import { isolatedTeamCatalogEntry, teamModelMetadata } from "./team/team-model-metadata";

export interface ManagedCodexModelTarget {
  model: string;
  displayName?: string;
}

export interface ManagedCodexModelCatalogOptions {
  source: unknown;
  activeModel: string;
  managedModels?: readonly ManagedCodexModelTarget[];
  authoritativeManagedModelsOnly?: boolean;
  preferBaseToolRuntimeMetadata?: boolean;
  stripMaxReasoning?: boolean;
  supportedReasoningEfforts?: readonly string[] | null;
  autoCompactTokenLimit?: number;
  preferNativeGptAutoCompaction?: boolean;
}

export interface ManagedCodexModelCatalogResult {
  catalog: { models: Record<string, unknown>[] };
  baseModel: string;
  managedModels: string[];
}

export interface OfficialCodexModelCatalogSanitizationResult {
  result: unknown;
  removedModels: string[];
}

export interface SelectableReasoningEffort {
  reasoningEffort: string;
  description: string;
  [key: string]: unknown;
}

const LEGACY_DEFAULT_INSTRUCTIONS = "You are Codex, a coding agent helping the user in the current workspace.";

function isLegacyDefaultInstructions(value: unknown): boolean {
  if (typeof value !== "string") return false;
  const text = value.replace(/\r\n/g, "\n").trim();
  return text === LEGACY_DEFAULT_INSTRUCTIONS || text === `${LEGACY_DEFAULT_INSTRUCTIONS}\n\n{{ personality }}`;
}

// Only the leading developer instruction block is eligible. Never interpret
// user text, historical tool receipts or an assistant quotation as a template.
function legacyInstructionIndexes(request: Record<string, unknown>): number[] {
  if (!Array.isArray(request.input)) return [];
  const indexes: number[] = [];
  for (let i = 0; i < request.input.length; i++) {
    const item = asRecord(request.input[i]);
    if (item?.type === "additional_tools") continue;
    if (!item || item.role !== "developer" || (item.type && item.type !== "message")) break;
    const part = Array.isArray(item.content) && item.content.length === 1 ? asRecord(item.content[0]) : undefined;
    const text = typeof item.content === "string" ? item.content : part?.type === "input_text" ? part.text : undefined;
    if (isLegacyDefaultInstructions(text)) indexes.push(i);
  }
  return indexes;
}

export function hasLegacyManagedRequestInstructions(request: Record<string, unknown>): boolean {
  return isLegacyDefaultInstructions(request.instructions) || legacyInstructionIndexes(request).length > 0;
}

/** Upgrade a delivery copy only; the persisted thread and custom instructions stay intact. */
export function upgradeLegacyManagedRequestInstructions(
  request: Record<string, unknown>, catalog: unknown,
): Record<string, unknown> {
  if (!hasLegacyManagedRequestInstructions(request)) return request;
  const selected = typeof request.model === "string" ? request.model.trim().toLowerCase() : "";
  const model = modelRecords(catalog).find(entry => modelId(entry).toLowerCase() === selected);
  const messages = asRecord(model?.model_messages);
  let template = typeof messages?.instructions_template === "string" ? messages.instructions_template : model?.base_instructions;
  if (typeof template !== "string" || !template.trim() || isLegacyDefaultInstructions(template)) return request;
  // Legacy catalogs used a personality variable. Resolve only that contract;
  // examples such as {{plugin_id}} in the official prompt are literal text.
  if (/\{\{\s*personality\s*\}\}/.test(template)) {
    const personality = asRecord(messages?.instructions_variables)?.personality_default;
    if (typeof personality !== "string") return request;
    template = template.replace(/\{\{\s*personality\s*\}\}/g, () => personality);
  }
  const next = { ...request };
  if (isLegacyDefaultInstructions(request.instructions)) next.instructions = template;
  const indexes = legacyInstructionIndexes(request);
  if (indexes.length && Array.isArray(request.input)) {
    const input = request.input.slice();
    for (const index of indexes) {
      const item = input[index] as Record<string, unknown>;
      input[index] = { ...item, content: typeof item.content === "string" ? template
        : [{ ...(item.content as Record<string, unknown>[])[0], text: template }] };
    }
    next.input = input;
  }
  return next;
}

/** Backfill old desktop schema fields without replacing a usable catalog.
 * New official catalogs moved instructions into model_messages and omitted
 * legacy flags. A missing flag must not discard the model's behavior prompt.
 * Explicit model values (including false/null) and unknown extensions win. */
export function completeManagedCodexModelCatalogSchema(source: unknown, fallback: unknown): unknown {
  const models = modelRecords(source);
  const defaults = selectToolCapableBaseModel(modelRecords(fallback));
  if (!defaults || !selectToolCapableBaseModel(models)) return fallback;
  const completed = models.map(model => {
    if (!isToolCapableModel(model)) return cloneRecord(model);
    const next = { ...cloneRecord(defaults), ...cloneRecord(model) };
    const messages = asRecord(model.model_messages);
    if (!Object.prototype.hasOwnProperty.call(model, "base_instructions")
      && typeof messages?.instructions_template === "string") {
      next.base_instructions = messages.instructions_template;
    }
    if (!Object.prototype.hasOwnProperty.call(model, "model_messages")
      && typeof model.base_instructions === "string") {
      // Do not let a generic fallback template take priority over legacy text.
      next.model_messages = { instructions_template: model.base_instructions, instructions_variables: {} };
    }
    return next;
  });
  return Array.isArray(source) ? completed : { ...cloneRecord(asRecord(source)!), models: completed };
}

const MODEL_BASE_PREFERENCE = ["gpt-5.5", "gpt-5.4-mini", "gpt-5.4", "gpt-5.3-codex", "gpt-5.2"];
const REASONING_COLLECTION_KEYS = [
  "supportedReasoningEfforts",
  "supported_reasoning_efforts",
  "supportedReasoningLevels",
  "supported_reasoning_levels",
] as const;
const LEGACY_SAFE_REASONING_EFFORTS = ["none", "minimal", "low", "medium", "high", "xhigh"] as const;

/**
 * Return the reasoning levels that the desktop CLI may expose for a provider
 * model. The CLI enum is a client capability, while a bridged provider can
 * support a smaller set. GLM 5.3 (including Flash) is a thinking-enabled
 * model: the upstream Chat API does not accept the CLI's `low` effort token.
 * Exposing that token makes the first child turn fail before a tool call is
 * dispatched. Keep this adaptation in the catalog layer so the desktop cache
 * and the bridge share the same rule.
 */
export function providerReasoningEfforts(
  provider: string,
  model: string,
  fallback: readonly string[] | null | undefined,
): readonly string[] | null | undefined {
  if (
    provider.trim().toLowerCase() === "zhipu" &&
    /^glm-5\.3(?:[-_.]|$)/i.test(model.trim())
  ) {
    return ["high"];
  }
  return fallback;
}

export function ensureSelectableReasoningEfforts(
  entry: Record<string, unknown>,
  fallbackEntry?: Record<string, unknown>,
  fallbackValues: readonly unknown[] = [],
): Record<string, unknown> {
  const next = cloneRecord(entry);
  const choices = firstSelectableReasoningCollection(next) ??
    firstSelectableReasoningCollection(fallbackEntry) ??
    selectableReasoningCollection(fallbackValues);
  if (choices.length === 0) return next;

  next.supportedReasoningEfforts = choices;
  const allowed = new Set(choices.map((choice) => choice.reasoningEffort));
  const requestedDefault = [
    next.defaultReasoningEffort,
    next.default_reasoning_effort,
    next.defaultReasoningLevel,
    next.default_reasoning_level,
  ].map(reasoningId).find((value) => value && allowed.has(value));
  const selectedDefault = requestedDefault ??
    ["medium", "high", "low", "minimal", "none", "xhigh", "max", "ultra"]
      .find((value) => allowed.has(value)) ??
    choices[0].reasoningEffort;
  next.defaultReasoningEffort = selectedDefault;
  for (const key of [
    "default_reasoning_effort",
    "defaultReasoningLevel",
    "default_reasoning_level",
  ]) {
    if (key in next) next[key] = selectedDefault;
  }
  return next;
}

export function applyOfficialModelCatalogLoadReasoningPatch(
  entry: Record<string, unknown>,
  fallbackEntry: Record<string, unknown> | undefined,
  mode: OfficialModelCatalogLoadPatchModeV1,
  fallbackValues: readonly unknown[] = [],
): Record<string, unknown> {
  return mode === "ensure-selectable-reasoning-objects-v1"
    ? ensureSelectableReasoningEfforts(entry, fallbackEntry, fallbackValues)
    : cloneRecord(entry);
}

function firstSelectableReasoningCollection(
  entry: Record<string, unknown> | undefined,
): SelectableReasoningEffort[] | null {
  if (!entry) return null;
  for (const key of REASONING_COLLECTION_KEYS) {
    const values = entry[key];
    if (!Array.isArray(values)) continue;
    const choices = selectableReasoningCollection(values);
    if (choices.length > 0) return choices;
  }
  return null;
}

function selectableReasoningCollection(values: readonly unknown[]): SelectableReasoningEffort[] {
  const choices: SelectableReasoningEffort[] = [];
  const seen = new Set<string>();
  for (const value of values) {
    const effort = reasoningId(value);
    if (!effort || seen.has(effort)) continue;
    seen.add(effort);
    const record = asRecord(value);
    const description = catalogStringValue(record?.description) ?? effort;
    choices.push({
      ...(record ? cloneRecord(record) : {}),
      reasoningEffort: effort,
      description,
    });
  }
  return choices;
}

export function buildManagedCodexModelCatalog(
  options: ManagedCodexModelCatalogOptions,
): ManagedCodexModelCatalogResult | null {
  const sourceModels = modelRecords(options.source);
  if (sourceModels.length === 0) return null;

  const base = selectToolCapableBaseModel(sourceModels);
  if (!base) return null;

  const targets = dedupeTargets(options.authoritativeManagedModelsOnly === true
    ? [...(options.managedModels ?? [])]
    : [
        { model: options.activeModel },
        ...(options.managedModels ?? []),
      ]);
  if (targets.length === 0) return null;

  const supportedReasoningEfforts = buildSupportedReasoningEffortSet(options.supportedReasoningEfforts);
  const sanitizedSourceModels = sourceModels.map((entry) => sanitizeSourceModel(
    entry,
    options.stripMaxReasoning === true,
    supportedReasoningEfforts,
  ));
  const models = options.authoritativeManagedModelsOnly === true
    ? []
    : [...sanitizedSourceModels];
  for (const target of targets) {
    const index = models.findIndex((entry) => modelId(entry).toLowerCase() === target.model.toLowerCase());
    const existing = sanitizedSourceModels.find(
      (entry) => modelId(entry).toLowerCase() === target.model.toLowerCase(),
    );
    const managed = managedModelFromBase(
      base,
      existing,
      target,
      options.preferBaseToolRuntimeMetadata === true,
      options.stripMaxReasoning === true,
      supportedReasoningEfforts,
      options.autoCompactTokenLimit,
      options.preferNativeGptAutoCompaction === true,
    );
    if (index >= 0) models[index] = managed;
    else if (options.authoritativeManagedModelsOnly === true) models.push(managed);
    else models.unshift(managed);
  }

  return {
    catalog: { models },
    baseModel: modelId(base),
    managedModels: targets.map((target) => target.model),
  };
}

export function sanitizeOfficialCodexModelCatalog(
  source: unknown,
): OfficialCodexModelCatalogSanitizationResult {
  const sourceRecord = asRecord(source);
  const sourceModels = Array.isArray(source)
    ? source
    : Array.isArray(sourceRecord?.models)
      ? sourceRecord.models
      : null;
  if (!sourceModels) return { result: source, removedModels: [] };

  const removedModels: string[] = [];
  const models = sourceModels.filter((entry) => {
    const id = modelId(asRecord(entry) ?? {});
    if (!isClearlyThirdPartyCodexModel(id)) return true;
    if (!removedModels.includes(id)) removedModels.push(id);
    return false;
  });
  if (removedModels.length === 0) return { result: source, removedModels };
  if (Array.isArray(source)) return { result: models, removedModels };

  const fallbackModel = models.map(asRecord).find((entry): entry is Record<string, unknown> => Boolean(entry));
  const fallbackModelId = fallbackModel ? modelId(fallbackModel) : "";
  const result: Record<string, unknown> = {
    ...sourceRecord,
    models,
  };
  if (Object.prototype.hasOwnProperty.call(sourceRecord, "availableModels")) {
    result.availableModels = sanitizeOfficialAvailableModels(sourceRecord?.availableModels);
  }
  if (Object.prototype.hasOwnProperty.call(sourceRecord, "available_models")) {
    result.available_models = sanitizeOfficialAvailableModels(sourceRecord?.available_models);
  }
  if (Object.prototype.hasOwnProperty.call(sourceRecord, "defaultModel")) {
    result.defaultModel = sanitizeOfficialDefaultModel(sourceRecord?.defaultModel, fallbackModel, fallbackModelId);
  }
  if (Object.prototype.hasOwnProperty.call(sourceRecord, "default_model")) {
    result.default_model = sanitizeOfficialDefaultModel(sourceRecord?.default_model, fallbackModel, fallbackModelId);
  }
  return {
    result,
    removedModels,
  };
}

function sanitizeOfficialAvailableModels(value: unknown): unknown {
  if (!Array.isArray(value)) return value;
  return value.filter((entry) => {
    if (typeof entry === "string") return !isClearlyThirdPartyCodexModel(entry);
    const record = asRecord(entry);
    return !record || !isClearlyThirdPartyCodexModel(modelId(record));
  });
}

function sanitizeOfficialDefaultModel(
  value: unknown,
  fallbackModel: Record<string, unknown> | undefined,
  fallbackModelId: string,
): unknown {
  if (typeof value === "string") {
    return isClearlyThirdPartyCodexModel(value) ? fallbackModelId || null : value;
  }
  const record = asRecord(value);
  if (!record || !isClearlyThirdPartyCodexModel(modelId(record))) return value;
  return fallbackModel ? cloneRecord(fallbackModel) : null;
}

function isClearlyThirdPartyCodexModel(value: string): boolean {
  const id = value.trim();
  if (!id) return false;
  if (id === "codexpp-domestic-model-setup") return true;
  if (/^gpt-5\.6(?:[-_./:]|$)/i.test(id)) return true;
  return /^qwen(?:[-_./:]|\d|$)/i.test(id) ||
    /^(?:deepseek|qwq|glm|chatglm|codegeex|charglm|emohaa|cog|vidu|claude|gemini|grok|mistral|llama|moonshot|kimi|doubao|baichuan|ernie|hunyuan)(?:[-_./:]|$)/i.test(id);
}

function modelRecords(source: unknown): Record<string, unknown>[] {
  const record = asRecord(source);
  const values = Array.isArray(source) ? source : record?.models;
  if (!Array.isArray(values)) return [];
  return values
    .map(asRecord)
    .filter((entry): entry is Record<string, unknown> => Boolean(entry && modelId(entry)));
}

function selectToolCapableBaseModel(models: readonly Record<string, unknown>[]): Record<string, unknown> | undefined {
  const capable = models.filter(isToolCapableModel);
  for (const preferred of MODEL_BASE_PREFERENCE) {
    const match = capable.find((entry) => modelId(entry).toLowerCase() === preferred);
    if (match) return match;
  }
  return capable[0];
}

function isToolCapableModel(model: Record<string, unknown>): boolean {
  return typeof model.shell_type === "string" ||
    typeof model.shellType === "string" ||
    typeof model.apply_patch_tool_type === "string" ||
    typeof model.applyPatchToolType === "string";
}

function managedModelFromBase(
  base: Record<string, unknown>,
  existing: Record<string, unknown> | undefined,
  target: ManagedCodexModelTarget,
  preferBaseToolRuntimeMetadata: boolean,
  stripMaxReasoning: boolean,
  supportedReasoningEfforts: ReadonlySet<string> | null,
  autoCompactTokenLimit: number | undefined,
  preferNativeGptAutoCompaction: boolean,
): Record<string, unknown> {
  if (target.model.startsWith("team:")) return isolatedTeamCatalogEntry(target.model, target.displayName, teamModelMetadata(existing?.team));
  let next: Record<string, unknown> = {
    ...cloneRecord(base),
    ...(existing ? cloneRecord(existing) : {}),
    slug: target.model,
    display_name: target.displayName ?? catalogStringValue(existing?.display_name) ?? target.model,
    visibility: "list",
    supported_in_api: true,
  };
  if ("id" in next) next.id = target.model;
  if ("model" in next) next.model = target.model;
  if (preferBaseToolRuntimeMetadata) {
    next = applyBaseToolRuntimeMetadata(next, base);
  }
  delete next.codexpp_managed_model_cache;
  if (preferNativeGptAutoCompaction && usesNativeGptAutoCompaction(target.model)) {
    // Older bridge catalogs injected 140k for a byte-budget workaround. A
    // token threshold cannot enforce a byte budget, and repeatedly compacted
    // tool histories can remain just below it. Restore the CLI/model policy.
    // Keep an actual per-model/custom threshold, including an explicit null.
    if (next.auto_compact_token_limit === autoCompactTokenLimit) {
      const nativeLimit = base.auto_compact_token_limit;
      if (nativeLimit !== undefined && nativeLimit !== autoCompactTokenLimit) {
        next.auto_compact_token_limit = cloneJson(nativeLimit);
      } else {
        delete next.auto_compact_token_limit;
      }
    }
  } else if (Number.isSafeInteger(autoCompactTokenLimit) && (autoCompactTokenLimit ?? 0) > 0) {
    next.auto_compact_token_limit = autoCompactTokenLimit;
  }
  next = sanitizeReasoningOptions(next, stripMaxReasoning, supportedReasoningEfforts);
  return next;
}

export function usesNativeGptAutoCompaction(model: string): boolean {
  return /^gpt-(?!image(?:-|$))/i.test(model.trim());
}

const TOOL_RUNTIME_METADATA_KEYS = [
  "shell_type",
  "shellType",
  "apply_patch_tool_type",
  "applyPatchToolType",
  "supports_parallel_tool_calls",
  "supportsParallelToolCalls",
  "include_skills_usage_instructions",
  "web_search_tool_type",
  "supports_search_tool",
  "experimental_supported_tools",
  "use_responses_lite",
  "tool_mode",
  "multi_agent_version",
] as const;

function applyBaseToolRuntimeMetadata(
  model: Record<string, unknown>,
  base: Record<string, unknown>,
): Record<string, unknown> {
  const next = { ...model };
  for (const key of TOOL_RUNTIME_METADATA_KEYS) {
    if (Object.prototype.hasOwnProperty.call(base, key)) {
      next[key] = cloneJson(base[key]);
    } else {
      delete next[key];
    }
  }
  return next;
}

function sanitizeSourceModel(
  model: Record<string, unknown>,
  stripMaxReasoning: boolean,
  supportedReasoningEfforts: ReadonlySet<string> | null,
): Record<string, unknown> {
  let next = cloneRecord(model);
  delete next.codexpp_managed_model_cache;
  next = sanitizeReasoningOptions(next, stripMaxReasoning, supportedReasoningEfforts);
  return next;
}

function sanitizeReasoningOptions(
  model: Record<string, unknown>,
  stripMaxReasoning: boolean,
  supportedReasoningEfforts: ReadonlySet<string> | null,
): Record<string, unknown> {
  const next = { ...model };
  const retainedEfforts = new Set<string>();
  for (const key of REASONING_COLLECTION_KEYS) {
    const values = next[key];
    if (!Array.isArray(values)) continue;
    next[key] = values.filter((value) => {
      const effort = reasoningId(value);
      if (!effort) return true;
      if (stripMaxReasoning && (effort === "max" || effort === "ultra")) return false;
      if (supportedReasoningEfforts && !supportedReasoningEfforts.has(effort)) return false;
      retainedEfforts.add(effort);
      return true;
    });
  }
  for (const key of ["default_reasoning_level", "defaultReasoningLevel", "default_reasoning_effort", "defaultReasoningEffort"]) {
    const effort = reasoningId(next[key]);
    if (!effort) continue;
    const unsupported = (stripMaxReasoning && (effort === "max" || effort === "ultra")) ||
      (supportedReasoningEfforts !== null && !supportedReasoningEfforts.has(effort));
    if (!unsupported) continue;
    next[key] = selectReasoningFallback(retainedEfforts, supportedReasoningEfforts);
  }
  return next;
}

function buildSupportedReasoningEffortSet(
  values: readonly string[] | null | undefined,
): ReadonlySet<string> | null {
  if (values === null) return null;
  if (values === undefined) return new Set(LEGACY_SAFE_REASONING_EFFORTS);
  return new Set(values.map((value) => value.trim().toLowerCase()).filter(Boolean));
}

function selectReasoningFallback(
  retainedEfforts: ReadonlySet<string>,
  supportedReasoningEfforts: ReadonlySet<string> | null,
): string {
  for (const effort of ["high", "medium", "low", "minimal", "none", "xhigh"]) {
    if (retainedEfforts.has(effort)) return effort;
    if (retainedEfforts.size === 0 && supportedReasoningEfforts?.has(effort)) return effort;
  }
  return retainedEfforts.values().next().value ?? supportedReasoningEfforts?.values().next().value ?? "high";
}

function reasoningId(value: unknown): string {
  if (typeof value === "string") return value.trim().toLowerCase();
  const record = asRecord(value);
  const id = record?.effort ?? record?.level ?? record?.reasoning_effort ?? record?.reasoningEffort;
  return typeof id === "string" ? id.trim().toLowerCase() : "";
}

function dedupeTargets(targets: readonly ManagedCodexModelTarget[]): ManagedCodexModelTarget[] {
  const indexes = new Map<string, number>();
  const result: ManagedCodexModelTarget[] = [];
  for (const target of targets) {
    const model = target.model.trim();
    const key = model.toLowerCase();
    if (!model) continue;
    const existingIndex = indexes.get(key);
    if (existingIndex !== undefined) {
      if (target.displayName) result[existingIndex] = { ...result[existingIndex], displayName: target.displayName };
      continue;
    }
    indexes.set(key, result.length);
    result.push({ ...target, model });
  }
  return result;
}

function modelId(model: Record<string, unknown>): string {
  for (const value of [model.slug, model.model, model.id]) {
    if (typeof value === "string" && value.trim()) return value.trim();
  }
  return "";
}

function catalogStringValue(value: unknown): string | undefined {
  return typeof value === "string" && value.trim() ? value.trim() : undefined;
}

function cloneRecord(value: Record<string, unknown>): Record<string, unknown> {
  return cloneJson(value) as Record<string, unknown>;
}

function cloneJson(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(cloneJson);
  const record = asRecord(value);
  if (!record) return value;
  return Object.fromEntries(Object.entries(record).map(([key, nested]) => [key, cloneJson(nested)]));
}

function asRecord(value: unknown): Record<string, unknown> | undefined {
  return value && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : undefined;
}
